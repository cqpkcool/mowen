// Package impl agent 主循环实现。
//
// 一次 Run 覆盖「模型回复 → 工具执行 → 把工具结果回喂模型」的完整多轮过程，
// 直到模型不再请求工具、用户取消、判定打转，或达到最大轮数。
//
// 三条硬约束：
//  1. 绝不抛异常——任何失败都收敛成 success=false 的 *ChatResult，并派发 ERROR 事件；
//     SSE 通道必须始终收到 DONE 收尾，否则前端会一直转圈。
//  2. 先落库再调模型——用户消息在调用模型之前入库，模型挂掉也不会丢用户输入。
//  3. 截断不等于结束——finish_reason=length 时自动续写，参数被截断的工具调用直接丢弃并提示模型重来。
package impl

import (
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

var log = common.LogOf("DefaultAgent")

// DefaultAgent agent 主循环实现。
type DefaultAgent struct {
	config          cfg.ConfigService
	conversationDao daosvc.IConversationDao
	memory          msvc.MemoryStore
	tools           tsvc.ToolRegistry
	dbg             *common.DebugLog
	// workerReloader 可选：运行中重新拉取某 worker 最新配置（worker 保存后缓存失效 → 拿到新行）。
	// 由 WorkerHandler 注入（读穿缓存 + 保存失效），使正在跑的 agent loop 每轮重新读取最新 worker 配置
	//（如工具禁用列表、运行参数），保存后立即生效而无需新会话/重启。空则为 no-op。
	workerReloader func(workerID string) *daosvc.Worker
	// builder buildmessage 算法（最优实现）：负责历史压缩 + 消息组装，由工厂创建。
	builder buildmessage.MessageBuilder
	// rr / rrOnce 防失忆能力的会话级缓存（无损副仓索引 + 召回/锚点块缓存）。
	// 见 recall.go：这里必须是惰性初始化——既有构造方式与测试桩大量使用字面量构造 DefaultAgent。
	rr     *recallRuntime
	rrOnce sync.Once
}

// NewDefaultAgent 构造。
func NewDefaultAgent(config cfg.ConfigService,
	conversationDao daosvc.IConversationDao,
	memory msvc.MemoryStore,
	tools tsvc.ToolRegistry) *DefaultAgent {
	return &DefaultAgent{
		config:          config,
		conversationDao: conversationDao,
		memory:          memory,
		tools:           tools,
		dbg:             common.NewDebugLog(config.DebugLogEnabled(), config.RootDir()),
		builder:         buildmessage.Default(),
	}
}

// SetWorkerReloader 注入 worker 配置刷新器（由 WorkerHandler 提供，读穿缓存 + 保存失效）。
// 注入后，正在跑的 agent loop 会在每一轮重新拉取最新 worker 配置，使 worker 保存后立即生效。
func (a *DefaultAgent) SetWorkerReloader(fn func(workerID string) *daosvc.Worker) {
	a.workerReloader = fn
}

// reloadWorker 运行中重新拉取最新 worker 配置并写回 req.Worker（若刷新器可用）。
// 使正在跑的 agent loop 在每轮重新读取最新 worker 配置（如工具禁用列表、模式、工作目录），
// worker 保存后立即生效，无需新会话/重启。刷新覆盖与该 worker 相关的全部运行期配置，
// 而非单个字段：工具规格由 computeToolSpecs 据此重算，模式与工作目录在此同步，
// 工具执行期再由 handleToolCalls 的禁用黑名单兜底拦截（双保险）。
func (a *DefaultAgent) reloadWorker(req *agentsvc.AgentRequest) {
	if a.workerReloader == nil || req == nil || req.Worker == nil {
		return
	}
	if w := a.workerReloader(req.Worker.ID); w != nil {
		req.Worker = w
		// 模式：worker 弹窗改了 Mode（如 assistant↔ask）后，下一轮的只读策略随之生效。
		if w.Mode != "" {
			req.Mode = w.Mode
		}
	}
}

// roundOutcome 一轮主循环的结果：结束原因 exit，以及是否需要 break（stop / cancelled / looped）。
//
// 注：内置 Run 主循环已移除（全部走 agentloop 画布），但本类型仍由 handleToolCalls 返回，
// 供 loop 会话的 ToolStep 判定本轮是否终止，属于画布路径的公共结构，不可删。
type roundOutcome struct {
	Exit      string
	Stop      bool
	Cancelled bool
	Looped    bool
	Err       string // 原始错误文案（如 "Client.Timeout exceeded while reading body"），EXIT_ERROR 时透传给前端
}

// runErrStr 从 roundOutcome 中提取人类可读的错误描述。EXIT_ERROR 优先透传原始 error 文案，
// 让前端能区分"超时/网络/服务端错误"，而非永远显示泛化文案。
func runErrStr(o *roundOutcome) string {
	if o == nil || o.Exit == "" {
		return "未知错误"
	}
	switch o.Exit {
	case agentsvc.EXIT_ERROR:
		if o.Err != "" {
			return "模型调用失败（" + o.Err + "）"
		}
		return "模型调用失败（超时/网络/服务端错误）"
	default:
		return o.Exit
	}
}

// handleRunError 统一收尾异常：按类型补全错误信息并走 fail 收尾。
func (a *DefaultAgent) handleRunError(result *agentsvc.ChatResult, out agentsvc.AgentListener, err error) {
	if be := common.AsBizError(err); be != nil {
		a.fail(result, out, be.Code+": "+be.Msg)
		return
	}
	log.Errorf("agent 主循环异常 session=%s err=%v", result.SessionID, err)
	a.fail(result, out, "模型调用失败: "+common.Brief(err))
}

// finalizeResult 收尾：填耗时、派发 DONE 事件（SSE 必须有 DONE 收尾）；不再写一级调用追踪。
func (a *DefaultAgent) finalizeResult(result *agentsvc.ChatResult, req *agentsvc.AgentRequest,
	messages []model.ChatMessage, start time.Time, out agentsvc.AgentListener) {
	result.DurationMs = time.Since(start).Milliseconds()
	a.dbg.Event(result.SessionID, "run_end",
		"exit", result.ExitCondition, "success", result.Success,
		"rounds", result.Rounds, "durationMs", result.DurationMs,
		"tools", len(result.ToolsCalled))
	out.OnEvent(agentsvc.NewAgentEvent(agentsvc.DONE, result.ToJSON()))
}

// ------------------------------------------------------------ 工具执行

// notice 发一条系统提示（展示 + 落库）。
func (a *DefaultAgent) notice(sessionID string, out agentsvc.AgentListener, text string) {
	a.memory.AppendNotice(sessionID, text)
	out.OnEvent(agentsvc.Of(agentsvc.NOTICE, "text", text))
}

// fail 收尾：填失败信息、写中断提示、派发 ERROR 事件。
func (a *DefaultAgent) fail(result *agentsvc.ChatResult, out agentsvc.AgentListener, message string) {
	result.Success = false
	result.ExitCondition = agentsvc.EXIT_ERROR
	result.Error = message
	// 失败原因以「异常消息」落库（role=error），刷新页面后仍以红色 error 气泡呈现，而非仅隐藏在日志里
	if result.SessionID != "" {
		func() {
			defer func() { _ = recover() }()
			a.memory.AppendError(result.SessionID, result.Error)
		}()
	}
	out.OnEvent(agentsvc.Of(agentsvc.ERROR, "message", result.Error))
	a.dbg.Event(result.SessionID, "error", "message", result.Error)
}
