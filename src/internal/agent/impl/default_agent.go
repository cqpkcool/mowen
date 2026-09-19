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
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/agent/guard"
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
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

// disabledToolSet 把禁用名单转成 O(1) 查询集合（空名单返回 nil）。
func disabledToolSet(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	set := make(map[string]bool, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			set[n] = true
		}
	}
	return set
}

// computeToolSpecs 依据当前 req 的模式/工具策略/worker 能力配置（选中项）算出下发给模型的工具规格。
//
// 只有 worker.config（或画布节点覆盖）里【勾选】的工具会被注册，未勾选的一律不下发。
// 一旦发生收窄就输出一条日志，便于运行期直接确认「能力配置是否真的生效」。
func (a *DefaultAgent) computeToolSpecs(req *agentsvc.AgentRequest) jsonx.Array {
	var policy tsvc.ToolPolicy
	deniedN := 0
	if req.ToolPolicy != nil {
		policy = req.ToolPolicy
	} else {
		policy = tsvc.PolicyFull
		if req.ReadOnlyTools() {
			policy = tsvc.PolicyReadOnly
		}
		if dn := toolDisabledNames(req, a.tools); len(dn) > 0 {
			deniedN = len(dn)
			policy = tsvc.PolicyFilter(policy, dn)
		}
	}
	specs := a.tools.SpecsWithPolicy(policy)
	if deniedN > 0 {
		wid := ""
		if req.Worker != nil {
			wid = req.Worker.ID
		}
		log.Infof("[tool-specs] worker=%s mode=%s 按能力选中项收窄：拒绝 %d 个，注册 %d 个",
			wid, req.Mode, deniedN, specs.Size())
	}
	return specs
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

// handleToolCalls 依次执行本轮的工具调用，检测打转/停滞/取消；返回是否需终止本轮循环。
// denied 为当前生效的工具禁用黑名单（worker.config 的 tools/skills/mcp.disabled）；非空时命中工具
// 一律跳过执行并回告「已被禁用」，作为模型层已过滤后的第二道保险——即便模型仍产出被禁工具的调用，
// 也绝不会真正执行（避免「worker 没勾选却被调用」）。denied 为 nil 表示不拦截。
func (a *DefaultAgent) handleToolCalls(req *agentsvc.AgentRequest, result *agentsvc.ChatResult, out agentsvc.AgentListener, ctx *tsvc.ToolContext,
	messages *[]model.ChatMessage, toolCalls []model.ToolCall,
	fingerprints map[string]int, stagnation *guard.StagnationDetector,
	pausedTools map[string]bool, round int, denied map[string]bool,
	doom *guard.DoomLoopDetector) *roundOutcome {

	// worker 生效配置（全局默认叠加 workers.config 覆盖）：打转阈值 / 工具输出截断上限按此读取。
	effCfg := resolveContextConfig(a.config, req.Worker)
	o := &roundOutcome{}
	// 诊断日志统一 tag：AgentLoop（与引擎层 run:start / run:exit 同 tag，便于 grep 一条 run 的完整链路）。
	loopLog := common.LogOf("AgentLoop")
	wid := ""
	if req != nil && req.Worker != nil {
		wid = req.Worker.ID
	}
	// 温和终止：被暂停的工具数达到此上限仍无法推进，判定真卡死 → 硬终止（安全兜底）
	const pauseLimit = 3
	// 累计本轮回话中需要回传给 LLM 的非致命告警（在工具循环结束后统一追加）。
	feedback := []string{}
	for _, tc := range toolCalls {
		if out.Cancelled() {
			// 诊断：用户取消触发的终止。
			loopLog.Infof("[loop:guard] worker=%s session=%s reason=cancelled(用户取消) 终止本轮", wid, result.SessionID)
			o.Exit = agentsvc.EXIT_CANCELLED
			o.Cancelled = true
			break
		}
		// 工具禁用黑名单（worker 能力面板「停用项」）：命中则跳过执行，回告模型已被禁用。
		// 这是模型层过滤之外的兜底——worker 保存后立即生效，运行中任务下一轮即不会执行被停用的工具。
		if denied != nil && denied[tc.Name] {
			loopLog.Infof("[loop:skip-disabled] worker=%s session=%s tool=%s (工具已被 worker 配置禁用，跳过执行)", wid, result.SessionID, tc.Name)
			tip := "工具「" + tc.Name + "」已在 worker 配置中被禁用，本次跳过执行。如需启用请在 worker 设置中勾选该工具。"
			*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
			a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
			continue
		}
		// 温和终止：已被暂停的工具不再执行，直接返回「已暂停」结果，避免重入停滞死循环
		if pausedTools[tc.Name] {
			loopLog.Infof("[loop:skip-paused] worker=%s session=%s tool=%s (已被暂停，本轮跳过执行)", wid, result.SessionID, tc.Name)
			tip := "工具「" + tc.Name + "」因连续产出相同结果已被暂停，本轮跳过执行，请改用其他工具或直接给出结论。"
			*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
			a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
			continue
		}
		// 工具语义（只读/幂等 vs 变更型），用于决定「重复调用」是否构成打转。
		// 只读/幂等工具（如 browser_exec、网页读取）重复调用属正常重试，不应硬终止本轮。
		t := a.tools.Get(tc.Name)
		sem := tsvc.MUTATING
		if t != nil {
			sem = t.Semantics()
		}
		key := tc.Fingerprint()
		fingerprints[key]++
		seen := fingerprints[key]

		if seen >= effCfg.LoopThreshold() {
			if sem == tsvc.READ_ONLY {
				// 只读/幂等工具重复调用：跳过硬终止，照常执行该工具调用。
				// 停滞护栏已对只读工具豁免，循环收敛交给引擎自身的调用/时长上限，避免把
				// 浏览器类重试误判为「打转」而把整个 agent loop 中断。
			} else {
				// 诊断：变更型工具被以相同参数重复调用达到阈值 → 指纹硬护栏触发，终止本轮。
				loopLog.Warnf("[loop:guard] worker=%s session=%s reason=loop_detected(工具重复调用达护栏阈值) tool=%s count=%d threshold=%d fp=%s",
					wid, result.SessionID, tc.Name, seen, effCfg.LoopThreshold(), key)
				tip := "检测到重复调用「" + tc.Name + "」" + strconv.Itoa(seen) + " 次，已终止以避免打转。"
				a.notice(result.SessionID, out, tip)
				*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
				a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
				o.Exit = agentsvc.EXIT_LOOP_DETECTED
				o.Looped = true
				break
			}
		}
		r := a.execTool(result, out, ctx, messages, tc,
			effCfg.ToolOutputLimit(), effCfg.EventOutputLimit(), effCfg.ToolOutputMiddleRatio())
		// P0-4 doom-loop 护栏：签名 = 工具名 + 参数（**不含输出**），
		// 专抓「同参数反复重试但每次输出略有不同」的真打转——那类情况 StagnationDetector 永远命中不了。
		if doom != nil {
			if streak, hit := doom.Observe(tc, sem); hit {
				tip := doom.FeedbackMessage(tc, streak)
				loopLog.Infof("[loop:doom-loop] worker=%s session=%s tool=%s streak=%d action=%s",
					wid, result.SessionID, tc.Name, streak, doom.Action())
				if doom.IsPause() {
					// 与停滞暂停同构：暂停该工具，下一轮起跳过执行（本轮已执行，不重复回写 tool 结果）。
					pausedTools[tc.Name] = true
					tip = "⏸️ 工具「" + tc.Name + "」已暂时禁用：连续 " + strconv.Itoa(streak) +
						" 次用完全相同的参数调用，已给模型一次换路机会。"
					out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_PAUSED, "message", tip, "tool", tc.Name, "streak", streak))
					a.memory.AppendNotice(result.SessionID, tip)
				}
				feedback = append(feedback, tip)
			}
		}
		// 停滞护栏：使用 StagnationDetector 判定（签名含参数指纹+输出）。只读工具已在上游豁免。
		v := stagnation.Observe(tc, r, sem)

		// streak=2（首次检测到工具重复）：渲染前端可见告警（含工具/参数/输出预览），不再只写后端日志
		if v.DiagInfo != "" && !v.Skipped {
			tip := "⚠️ 工具停滞预警（第 " + strconv.Itoa(round) + " 轮）\n" + guard.FeedbackMessage(tc, v.Streak)
			out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_WARNING, "message", tip, "tool", tc.Name, "streak", v.Streak, "round", round))
			a.memory.AppendNotice(result.SessionID, tip)
		}

		if v.Stagnated {
			// 温和终止：优先「暂停该工具 + 给模型一次换路机会」，而非直接杀掉整个任务
			if guard.ShouldHardTerminateOnStagnation(len(pausedTools), pauseLimit) {
				// 诊断：多个工具已被暂停仍无法推进 → 停滞硬终止。
				loopLog.Warnf("[loop:guard] worker=%s session=%s reason=stagnation(工具连续相同结果停滞,硬终止) tool=%s streak=%d paused=%d",
					wid, result.SessionID, tc.Name, v.Streak, len(pausedTools))
				tip := "⛔ 工具停滞已终止：检测到连续 " + strconv.Itoa(v.Streak) + " 次工具「" + tc.Name +
					"」产出完全相同的结果，且已有多个工具被暂停仍无法推进，已终止本轮。"
				out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_ABORT, "message", tip, "tool", tc.Name, "streak", v.Streak))
				a.memory.AppendNotice(result.SessionID, tip)
				*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
				a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
				o.Exit = agentsvc.EXIT_STAGNATION
				o.Looped = true
				break
			}
			// 暂停该工具 + 注入换路提示，continue 给模型下一轮恢复机会（不终止任务）
			pausedTools[tc.Name] = true
			loopLog.Infof("[loop:stagnation-paused] worker=%s session=%s tool=%s streak=%d paused=%d (暂停该工具，给模型一次换路机会)",
				wid, result.SessionID, tc.Name, v.Streak, len(pausedTools))
			pauseTip := "⏸️ 工具「" + tc.Name + "」已暂时禁用：检测到连续 " + strconv.Itoa(v.Streak) +
				" 次调用产出完全相同的结果，已给模型一次换路机会（已暂停 " + strconv.Itoa(len(pausedTools)) + " 个工具）。"
			out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_PAUSED, "message", pauseTip, "tool", tc.Name, "streak", v.Streak))
			a.memory.AppendNotice(result.SessionID, pauseTip)
			*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, pauseTip))
			a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, pauseTip)
			feedback = append(feedback, pauseTip)
			continue
		} else if v.NeedsFeedback {
			// 尚未达硬阈值，但已连续重复 —— 注入可操作告警让 LLM 下一轮自愈（不终止）
			feedback = append(feedback, guard.FeedbackMessage(tc, v.Streak))
		}
	}
	// 工具循环结束后，把告警作为一条 user 消息追加（位于全部 tool 结果之后）。
	if len(feedback) > 0 && !o.Looped && !o.Cancelled {
		w := strings.Join(feedback, "\n\n")
		*messages = append(*messages, model.UserMessage(w))
		a.notice(result.SessionID, out, "触发停滞提前反馈（连续重复，已提示 LLM 自愈）："+w)
	}
	return o
}

// buildChatRequest 按当前请求、上下文与工具清单构造一次模型调用参数。
func (a *DefaultAgent) buildChatRequest(req *agentsvc.AgentRequest, systemPrompt string, messages []model.ChatMessage, toolSpecs jsonx.Array) (*model.ChatRequest, error) {
	// 视觉模型：把用户消息里的图片引用读成 base64 data URL（无论模型能否访问本机地址都能识别）
	a.fillVisionDataUrls(messages, req.Model.ImageURLEnabled)
	// 统计消息中的图片数量（用于诊断）
	imgCount := 0
	for _, m := range messages {
		imgCount += len(m.Images)
	}
	if imgCount > 0 {
		log.Info("模型请求包含 " + strconv.Itoa(imgCount) + " 张图片, imageUrlEnabled=" + strconv.FormatBool(req.Model.ImageURLEnabled) +
			", model=" + req.Model.Model)
		for _, m := range messages {
			for _, im := range m.Images {
				if im.DataURL != "" {
					log.Info("  图片 dataUrl 前80字=" + firstN(im.DataURL, 80) + "... 总长度=" + strconv.Itoa(len(im.DataURL)))
				} else {
					log.Info("  图片无dataUrl! url=" + im.URL + " mime=" + im.MIME)
				}
			}
		}
	}
	// 最优 buildmessage 算法：轻量归一化（孤儿工具对修复 / 合并 user / 多模态降级）+ 系统提示缓存注入 + 组装。
	// systemPrompt 由调用方确定（worker 默认提示词，或画布节点逐节点覆盖后的提示词）。
	cr, err := a.builder.BuildRequest(messages, buildmessage.Request{
		SystemPrompt: systemPrompt,
		Model: buildmessage.ModelSpec{
			Model:           req.Model.Model,
			Temperature:     req.Model.Temperature,
			MaxTokens:       req.Model.MaxTokens,
			Thinking:        req.Model.Thinking,
			ReasoningEffort: req.Model.ReasoningEffort,
			ImageURLEnabled: req.Model.ImageURLEnabled,
			SupportsImages:  req.Model.ImageURLEnabled,
			Stream:          req.Stream,
		},
		ToolSpecs: toolSpecs,
	})
	if err != nil || cr == nil {
		return cr, err
	}
	// 防失忆 C2/C3/C4：注入 [召回记忆] + [长期记忆] 两块。
	//
	// 这里是**唯一注入点**（buildChatRequest 是所有模型调用的共同漏斗：
	// Agent.Run 主循环与 loopSessionState.ModelStep 都走这里），且只改本次请求、
	// **不写回 messages**——写回会导致：①同一轮的第 2、3…次模型调用各自再注一次，逐轮膨胀；
	// ②随 messages 落进 chat_log，污染历史展示；③在下一次压缩里被二次摘要。
	a.injectAntiAmnesia(req, cr, messages)
	return cr, nil
}

// injectAntiAmnesia 把记忆块插入模型请求（紧跟系统提示之后）。
//
// 位置选择：索引 1（系统提示之后、历史之前）。
//   - 不挤掉 conv[0]：ensureSystemPrefix 依赖 conv[0] 可能是 [历史摘要] 的语义；
//   - 紧跟系统提示：使「长期事实」处在模型阅读路径的最前段，不会被长历史淹没。
//
// 失败语义：任何情况下都不改变原有请求（nil 守卫 + 无块则直接返回）。
func (a *DefaultAgent) injectAntiAmnesia(req *agentsvc.AgentRequest, cr *model.ChatRequest, messages []model.ChatMessage) {
	if a == nil || cr == nil || req == nil || req.Session == nil {
		return
	}
	c := resolveContextConfig(a.config, req.Worker)
	blocks := a.buildMemoryMessages(req.Session.ID, messages, c)
	if len(blocks) == 0 {
		return
	}
	out := make([]model.ChatMessage, 0, len(cr.Messages)+len(blocks))
	at := 1
	if len(cr.Messages) == 0 {
		at = 0
	}
	out = append(out, cr.Messages[:min(at, len(cr.Messages))]...)
	out = append(out, blocks...)
	out = append(out, cr.Messages[min(at, len(cr.Messages)):]...)
	cr.Messages = out
}

// fillVisionDataUrls 视觉模型：把用户消息里的图片引用读成 base64 data URL，供模型直接识别。
func (a *DefaultAgent) fillVisionDataUrls(messages []model.ChatMessage, vision bool) {
	if !vision {
		for _, m := range messages {
			if m.Role == model.RoleUser && len(m.Images) > 0 {
				log.Warn("消息含 " + strconv.Itoa(len(m.Images)) + " 张图片但 imageUrlEnabled=false，图片将以 URL 形式发送（模型可能无法识别）")
				break
			}
		}
		return
	}
	uploads := filepath.Join(a.config.RootDir(), "uploads")
	filled, skipped, failed := 0, 0, 0
	for i := range messages {
		m := &messages[i]
		if m.Role != model.RoleUser || len(m.Images) == 0 {
			continue
		}
		for j := range m.Images {
			im := &m.Images[j]
			if im.DataURL != "" {
				skipped++
				continue
			}
			du := readImageDataUrl(uploads, *im)
			if du != "" {
				im.DataURL = du
				filled++
			} else {
				failed++
			}
		}
	}
	if filled > 0 || failed > 0 {
		log.Info("视觉图片处理: 成功转base64=" + strconv.Itoa(filled) + " 跳过(已有)=" + strconv.Itoa(skipped) + " 读取失败=" + strconv.Itoa(failed))
	}
}

// readImageDataUrl 读图片文件转 base64 data URL。
func readImageDataUrl(uploads string, im model.ImageRef) string {
	file := resolveUploadFile(uploads, im.URL)
	if file == "" {
		log.Warn("图片文件不存在: url=" + im.URL + " uploadsDir=" + uploads)
		return ""
	}
	data, err := os.ReadFile(file)
	if err != nil {
		log.Warn("图片文件读取失败: path=" + file + " error=" + err.Error())
		return ""
	}
	mime := im.MIME
	if mime == "" {
		mime = probeMime(file)
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// resolveUploadFile 从 url 解析出 uploads 目录下的真实文件路径，越界或非常规文件返回 ""。
func resolveUploadFile(uploads, url string) string {
	if url == "" {
		return ""
	}
	var name string
	if idx := strings.Index(url, "/uploads/"); idx >= 0 {
		name = url[idx+len("/uploads/"):]
	} else if strings.HasPrefix(url, "/") {
		name = url[1:]
	} else {
		name = url
	}
	if q := strings.Index(name, "?"); q >= 0 {
		name = name[:q]
	}
	p := filepath.Clean(filepath.Join(uploads, name))
	if !common.IsWithin(uploads, p) || !isRegularFile(p) {
		return ""
	}
	return p
}

// probeMime 按扩展名探测 MIME。
func probeMime(file string) string {
	n := strings.ToLower(filepath.Base(file))
	switch {
	case strings.HasSuffix(n, ".png"):
		return "image/png"
	case strings.HasSuffix(n, ".jpg"), strings.HasSuffix(n, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(n, ".gif"):
		return "image/gif"
	case strings.HasSuffix(n, ".webp"):
		return "image/webp"
	case strings.HasSuffix(n, ".bmp"):
		return "image/bmp"
	default:
		return "application/octet-stream"
	}
}

// injectAttachments 把通用文件附件折叠进用户正文（参照 grok-build <file_contents> 模式）。
func (a *DefaultAgent) injectAttachments(text string, atts []jsonx.Object, attachTextCap int) string {
	if len(atts) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(text)
	touched := false
	for _, at := range atts {
		if at == nil {
			continue
		}
		kind := at.Str("kind")
		if kind == "image" {
			continue // 图片由视觉通道单独处理
		}
		name := at.Str("name")
		url := at.Str("url")
		content := at.Str("content")
		if content != "" {
			rc := []rune(content)
			body := content
			if len(rc) > attachTextCap {
				body = string(rc[:attachTextCap]) + "\n…（附件内容已截断，最大 " + strconv.Itoa(attachTextCap) + " 字符）"
			}
			// 按 grok-build 格式：逐行加行号前缀，包裹在 <file_contents> 标签中
			sb.WriteString("\n\n<file_contents name=\"")
			sb.WriteString(name)
			if url != "" {
				sb.WriteString("\" url=\"")
				sb.WriteString(url)
			}
			sb.WriteString("\">\n")
			lines := strings.Split(body, "\n")
			for i, line := range lines {
				if i > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(strconv.Itoa(i + 1))
				sb.WriteString("→")
				sb.WriteString(line)
			}
			sb.WriteString("\n</file_contents>")
			touched = true
		} else if url != "" {
			sb.WriteString("\n[附件文件 ")
			sb.WriteString(name)
			sb.WriteString("](")
			sb.WriteString(url)
			sb.WriteString(")")
			touched = true
		}
	}
	if !touched {
		return ""
	}
	return sb.String()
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

// execTool 执行一次工具调用并回喂模型上下文。
//
// middleRatio 中段截断时「头部占比」的生效值（0 = 退回纯头部截断，等价旧 clip 行为）；
// 取 worker 生效配置（全局默认叠加 workers.config 覆盖），与 toolOutputLimit 同口径。
func (a *DefaultAgent) execTool(result *agentsvc.ChatResult, out agentsvc.AgentListener, ctx *tsvc.ToolContext,
	messages *[]model.ChatMessage, tc model.ToolCall, toolOutputLimit, eventOutputLimit, middleRatio int) tsvc.ToolResult {
	args := tc.Args()
	out.OnEvent(agentsvc.Of(agentsvc.TOOL_START, "id", tc.ID, "name", tc.Name, "args", args))
	a.dbg.Event(result.SessionID, "tool_start", "id", tc.ID, "name", tc.Name)

	r := a.tools.Invoke(tc.Name, args, ctx)
	result.ToolsCalled = append(result.ToolsCalled, tc.Name)

	// 防失忆 C1：把**完整原文**写入无损副仓，必须在截断之前。
	// 一旦用截断后的版本入库，被砍掉的部分就永久拿不回来了——后续「按意图召回」因此失去意义。
	// 配置取全局值（ai.context.archiveEnabled）：本调用点拿不到 worker 句柄，
	// 且「是否存档」属运维开关而非每员工差异化调参项，用全局配置语义更清晰。
	a.archiveToolOutput(result.SessionID, tc.ID, tc.Name, tc.Arguments, r.Output, a.config)

	// 工具结果截断取 worker 生效值（全局默认叠加 workers.config 覆盖），使 worker 弹窗配置生效。
	// P0-1：按工具语义分类型截断——终端/日志类保头 + 保尾（尾部是失败原因），
	// 代码/文档类保头。旧实现 clip() 一律保头丢尾，模型永远看不到错误堆栈，只能反复重跑同一条命令。
	forModel := truncateOutput(r.Output, toolOutputLimit, modeOfTool(tc.Name), middleRatio)
	a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, forModel)
	*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, forModel))

	out.OnEvent(agentsvc.Of(agentsvc.TOOL_END,
		"id", tc.ID,
		"name", tc.Name,
		"ok", r.Ok,
		"durationMs", r.DurationMs,
		"output", clip(r.Output, eventOutputLimit)))
	a.dbg.Event(result.SessionID, "tool_end", "id", tc.ID, "name", tc.Name,
		"ok", r.Ok, "durationMs", r.DurationMs)
	return r
}

// callSync 非流式调用：补发一次 delta，保证前端渲染路径与流式一致。
func (a *DefaultAgent) callSync(client spi.ModelClient, cr *model.ChatRequest, out agentsvc.AgentListener) (*model.ChatResponse, error) {
	resp, err := client.Chat(cr)
	if err != nil {
		return nil, err
	}
	if resp.Reasoning != "" {
		out.OnEvent(agentsvc.Reasoning(resp.Reasoning))
	}
	if resp.Content != "" {
		out.OnEvent(agentsvc.Delta(resp.Content))
	}
	return resp, nil
}

// adapt 把 AgentListener 包裹成流式监听器。
func adapt(out agentsvc.AgentListener) spi.StreamListener {
	return agentStreamListener{out: out}
}

// agentStreamListener AgentListener → spi.StreamListener 适配器。
type agentStreamListener struct {
	out agentsvc.AgentListener
}

func (l agentStreamListener) OnContent(delta string) {
	if delta != "" {
		l.out.OnEvent(agentsvc.Delta(delta))
	}
}

func (l agentStreamListener) OnReasoning(delta string) {
	if delta != "" {
		l.out.OnEvent(agentsvc.Reasoning(delta))
	}
}

func (l agentStreamListener) OnToolCallDelta(index int, snapshot model.ToolCall) {
	l.out.OnEvent(agentsvc.Of(agentsvc.TOOL_DELTA,
		"index", index, "id", snapshot.ID, "name", snapshot.Name, "arguments", snapshot.Arguments))
}

func (l agentStreamListener) Cancelled() bool {
	return l.out.Cancelled()
}

// firstTokenTimer 流式首 token 计时器：包裹真实 listener，记录首个内容分片相对请求发起的延迟。
type firstTokenTimer struct {
	delegate     spi.StreamListener
	base         time.Time
	mu           sync.Mutex
	firstTokenMs int64
}

func newFirstTokenTimer(delegate spi.StreamListener) *firstTokenTimer {
	if delegate == nil {
		delegate = spi.NopStreamListener{}
	}
	return &firstTokenTimer{delegate: delegate, base: time.Now(), firstTokenMs: -1}
}

func (f *firstTokenTimer) mark() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.firstTokenMs < 0 {
		f.firstTokenMs = time.Since(f.base).Milliseconds()
	}
}

func (f *firstTokenTimer) OnContent(delta string) {
	f.mark()
	f.delegate.OnContent(delta)
}

func (f *firstTokenTimer) OnReasoning(delta string) {
	f.mark()
	f.delegate.OnReasoning(delta)
}

func (f *firstTokenTimer) OnToolCallDelta(index int, snapshot model.ToolCall) {
	f.mark()
	f.delegate.OnToolCallDelta(index, snapshot)
}

func (f *firstTokenTimer) Cancelled() bool {
	return f.delegate.Cancelled()
}

func (f *firstTokenTimer) FirstTokenMs() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.firstTokenMs
}

// ------------------------------------------------------------ 内部

// workingDirOf worker 的工作目录；未指定时按 worker 名分配 ./.mowen/workspace/<拼音大写>。
func (a *DefaultAgent) workingDirOf(w *daosvc.Worker) string {
	var raw, name string
	if w != nil {
		raw = w.WorkingDir
		name = w.Name
	}
	return common.ResolveWorkerWorkingDir(raw, name, a.config.Workspace())
}

// toolDisabledNames 返回当前 worker（或画布节点）不应下发给模型的工具清单。
//
// 白名单语义（只按选中项注册）：运行期只读取 worker.config / 节点覆盖里保存的能力配置，
// 不再读取全局 ai.worker.defaults。能力配置解析为「拒绝清单」逻辑见
// effectiveWorkerCapabilityConfig：
//   - 含 selected 数组（白名单）：仅 selected 中的工具允许，其余（含注册表里存在但不在
//     selected 的工具）一律拒绝——即「只按选中项构建注册数据」。
//   - 兼容旧黑名单 disabled 数组：disabled 中的工具拒绝。
//   - enabled=false：该类别全部拒绝。
//   - 类别未配置（无 selected 也无 disabled）：向后兼容，全部允许。
func toolDisabledNames(req *agentsvc.AgentRequest, tools tsvc.ToolRegistry) []string {
	if req == nil || req.Worker == nil {
		return nil
	}
	cfg := effectiveWorkerCapabilityConfig(req.Worker.ConfigJSON(), tools)
	denied := make([]string, 0)
	for _, key := range []string{"tools", "skills", "mcp"} {
		arr := cfg.Obj(key).Arr("disabled")
		for i := 0; i < arr.Size(); i++ {
			if n := strings.TrimSpace(arr.Str(i)); n != "" {
				denied = append(denied, n)
			}
		}
	}
	return denied
}

// effectiveWorkerCapabilityConfig 仅按局部覆盖（worker.config 或画布节点覆盖）解析运行期
// 生效的能力配置，运行期不再读取全局 ai.worker.defaults。
//
// 解析结果以「拒绝清单」写入返回的 cfg.<cat>.disabled，供下游 PolicyFilter 直接使用：
//   - enabled=false：拒绝该类别所有已知工具。
//   - 含 selected 数组（白名单）：仅 selected 中的工具允许，其余（含注册表里存在但不在
//     selected 的工具）全部拒绝——实现「只按选中项注册」。
//   - 仅含 disabled 数组（兼容旧黑名单）：disabled 中的工具拒绝。
//   - 类别未配置（无 selected 且无 disabled）：全部允许（向后兼容已存在、未单独配置的 worker）。
//
// 白名单需要注册表才能把「未选中的已知工具」列入拒绝，故 tools 必须非 nil；为 nil 时退化：
// selected 存在但无法推导拒绝集，仅当 disabled 存在时按 disabled 拒绝。
//
// 工具类别判定与前端能力面板一致：
//   - tools：group 不为 "skill" / "mcp" 的内置工具；
//   - skills：group == "skill"；
//   - mcp：group == "mcp"。
//
// 条目粒度与前端能力面板一致：
//   - tools / skills：条目是工具名 / 技能名，精确匹配；
//   - mcp：条目是「服务器 id」（前端 MCP 面板按服务器勾选），匹配该服务器下的全部工具名
//     mcp__<serverId>__<toolName>；同时兼容直接写工具全名。
// mergeCapabilityConfig 把 worker.config 与「画布节点覆盖」里能力相关的三个键
// (tools/skills/mcp) 合成一份 override，供 effectiveWorkerCapabilityConfig 计算拒绝清单。
//
// 背景（线上真实故障）：worker 一旦启用 agentloop 画布，任务就走 loop 会话而非 DefaultAgent.Run。
// 画布每个节点都有自己的 work_config_json（上下文预算等运行参数），节点执行前会被整体注入为
// effConfig。若直接用节点 config 替代 worker.config，而节点并未声明 tools/skills/mcp，
// worker 能力面板勾选的 selected 就整体丢失 → effectiveWorkerCapabilityConfig 判定
// 「类别未配置」→ 全部允许 → 79 个工具全量注册给模型。
//
// 合并规则（按需注册，宁严不松）：
//   - 某能力键节点未声明（缺省或空对象）：保留 worker 的声明。
//   - 两者都声明：enabled 任一为 false 即 false；selected 取交集；旧 disabled 取并集。
func mergeCapabilityConfig(workerCfg, nodeCfg jsonx.Object) jsonx.Object {
	out := jsonx.NewObject()
	if workerCfg != nil {
		out = workerCfg.Copy()
	}
	if nodeCfg == nil || len(nodeCfg) == 0 {
		return out
	}
	for _, key := range []string{"tools", "skills", "mcp"} {
		nb := nodeCfg.Obj(key)
		if nb == nil || len(nb) == 0 {
			// 节点未声明该能力 → 保留 worker 的（关键修复点）
			continue
		}
		ob := out.Obj(key)
		if ob == nil || len(ob) == 0 {
			out.Put(key, nb.Copy())
			continue
		}
		out.Put(key, andCapability(ob, nb))
	}
	return out
}

// andCapability 合并两份能力声明，取更严格的一侧（按需注册语义）。
func andCapability(a, b jsonx.Object) jsonx.Object {
	out := jsonx.NewObject()

	// enabled：任一显式 false 即关闭。
	ea, okA := jsonx.TryBool(a.Get("enabled"))
	eb, okB := jsonx.TryBool(b.Get("enabled"))
	on := true
	if (okA && !ea) || (okB && !eb) {
		on = false
	}
	out.Put("enabled", on)

	names := func(o jsonx.Object, key string) []string {
		arr := o.Arr(key)
		if arr == nil {
			return nil
		}
		res := make([]string, 0, arr.Size())
		for i := 0; i < arr.Size(); i++ {
			if s := strings.TrimSpace(arr.Str(i)); s != "" {
				res = append(res, s)
			}
		}
		return res
	}

	// selected：白名单取交集（一方缺省时用另一方的完整集合）。
	hasA, hasB := a.Has("selected"), b.Has("selected")
	if hasA || hasB {
		selA, selB := names(a, "selected"), names(b, "selected")
		var inter []string
		switch {
		case hasA && hasB:
			setB := make(map[string]bool, len(selB))
			for _, n := range selB {
				setB[n] = true
			}
			for _, n := range selA {
				if setB[n] {
					inter = append(inter, n)
				}
			}
		case hasA:
			inter = selA
		default:
			inter = selB
		}
		arr := jsonx.NewArray()
		for _, n := range inter {
			arr.Add(n)
		}
		out.Put("selected", arr)
	}

	// disabled：兼容旧黑名单，取并集。
	if a.Has("disabled") || b.Has("disabled") {
		dis := jsonx.NewArray()
		seen := make(map[string]bool)
		for _, src := range [][]string{names(a, "disabled"), names(b, "disabled")} {
			for _, n := range src {
				if !seen[n] {
					seen[n] = true
					dis.Add(n)
				}
			}
		}
		out.Put("disabled", dis)
	}
	return out
}

func effectiveWorkerCapabilityConfig(override jsonx.Object, tools tsvc.ToolRegistry) jsonx.Object {
	out := jsonx.NewObject()
	for _, key := range []string{"tools", "skills", "mcp"} {
		var cfg jsonx.Object
		if wo := override.Obj(key); wo != nil && len(wo) > 0 {
			cfg = wo.Copy()
		} else {
			cfg = jsonx.NewObject().Put("enabled", true).Put("disabled", jsonx.NewArray())
		}
		if !cfg.Has("enabled") {
			cfg.Put("enabled", true)
		}
		if cfg.Arr("disabled") == nil {
			cfg.Put("disabled", jsonx.NewArray())
		}

		denied := jsonx.NewArray()
		seen := make(map[string]bool)
		addDeny := func(n string) {
			n = strings.TrimSpace(n)
			if n != "" && !seen[n] {
				seen[n] = true
				denied.Add(n)
			}
		}

		// 注意 jsonx.TryBool 返回 (值, ok)：启用当且仅当「未配置」或「显式 true」。
		enVal, enOK := jsonx.TryBool(cfg.Get("enabled"))
		on := !enOK || enVal
		if !on {
			// 主开关关闭：拒绝该类别全部已知工具
			if tools != nil {
				for _, t := range tools.List() {
					if toolBelongsToCategory(t, key) {
						addDeny(t.Name())
					}
				}
			}
		} else {
			// 能力面板条目的粒度：tools/skills 为工具名 / 技能名；mcp 为「服务器 id」
			// （MCP 工具名为 mcp__<serverId>__<toolName>，见 mcp/impl.NewMcpTool）。
			entriesOf := func(arr jsonx.Array) []string {
				if arr == nil {
					return nil
				}
				out := make([]string, 0, arr.Size())
				for i := 0; i < arr.Size(); i++ {
					if s := strings.TrimSpace(arr.Str(i)); s != "" {
						out = append(out, s)
					}
				}
				return out
			}
			// matchEntry 判断条目是否覆盖工具 t：先精确匹配工具名；mcp 类别额外支持
			// 「服务器 id」粒度，否则勾选某 MCP 服务器后其工具仍会被全量误禁。
			matchEntry := func(entry string, t tsvc.Tool) bool {
				if entry == t.Name() {
					return true
				}
				return key == "mcp" && strings.HasPrefix(t.Name(), "mcp__"+entry+"__")
			}

			if cfg.Has("selected") {
				// 白名单（selected 键存在即生效；为空数组表示「未选中任何项」→ 全部拒绝）。
				allowed := entriesOf(cfg.Arr("selected"))
				if tools != nil {
					for _, t := range tools.List() {
						if !toolBelongsToCategory(t, key) {
							continue
						}
						ok := false
						for _, e := range allowed {
							if matchEntry(e, t) {
								ok = true
								break
							}
						}
						if !ok {
							addDeny(t.Name())
						}
					}
				}
			} else if dis := entriesOf(cfg.Arr("disabled")); len(dis) > 0 {
				// 兼容旧黑名单：条目本身一律拒绝（含未在注册表中的名字）。
				for _, e := range dis {
					addDeny(e)
				}
				// mcp 服务器 id 粒度：展开为该服务器下的全部工具名。
				if key == "mcp" && tools != nil {
					for _, t := range tools.List() {
						if !toolBelongsToCategory(t, key) {
							continue
						}
						for _, e := range dis {
							if matchEntry(e, t) {
								addDeny(t.Name())
								break
							}
						}
					}
				}
			}
			// 否则（无 selected 且无 disabled）：全部允许，denied 保持空
		}
		// 把解析出的拒绝清单写回 cfg（jsonx.Array 为值类型，Add 后必须写回）。
		cfg.Put("disabled", denied)
		out.Put(key, cfg)
	}
	return out
}

func toolBelongsToCategory(t tsvc.Tool, cat string) bool {
	switch cat {
	case "tools":
		return t.Group() != "skill" && t.Group() != "mcp"
	case "skills":
		return t.Group() == "skill"
	case "mcp":
		return t.Group() == "mcp"
	}
	return false
}

func arrayContainsStr(arr jsonx.Array, s string) bool {
	for i := 0; i < arr.Size(); i++ {
		if arr.Str(i) == s {
			return true
		}
	}
	return false
}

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

// recordSampling 录制一次 LLM 采样。任何写入异常静默吞掉，不阻断主链路。
func (a *DefaultAgent) recordSampling(result *agentsvc.ChatResult, req *agentsvc.AgentRequest, cr *model.ChatRequest,
	resp *model.ChatResponse, stream bool, firstTokenMs int64) {
	if result.SessionID == "" {
		return
	}
	defer func() { _ = recover() }()
	s := &daosvc.SamplingLog{}
	s.ID = common.IDOf("sm")
	s.SessionID = result.SessionID
	s.Seq = a.conversationDao.MaxSamplingSeq(result.SessionID) + 1
	s.CreatedAt = time.Now().UnixMilli()
	s.Provider = nz(req.Model.Provider)
	s.Model = nz(req.Model.Model)
	s.BaseURL = nz(req.Model.BaseURL)
	if stream {
		s.Kind = "stream"
	} else {
		s.Kind = "chat"
	}
	s.PromptTokens = resp.PromptTokens
	s.CompletionTokens = resp.CompletionTokens
	s.TotalTokens = resp.TotalTokens
	s.FirstTokenMs = firstTokenMs
	s.LatencyMs = resp.LatencyMs
	s.FinishReason = nz(resp.FinishReason)
	s.Success = true
	s.Error = ""
	s.Request = clip(cr.ToJSON().JSON(), 20000)
	s.Response = clip(resp.ToJSON().JSON(), 20000)
	a.conversationDao.AppendSampling(s)
}

// recordRoundTrace 录制一轮细粒度调用追踪（始终记录，不受采样日志开关控制）。
// 任何写入异常静默吞掉，不阻断主链路。
// out 用于在落库后向前端推送 round_ready SSE 事件，供「逐轮追踪」面板自动刷新；可能为 nil（兼容旧调用点）。
func (a *DefaultAgent) recordRoundTrace(req *agentsvc.AgentRequest, result *agentsvc.ChatResult,
	round, preLoopCount int, messages []model.ChatMessage, cr *model.ChatRequest,
	resp *model.ChatResponse, tv *guard.TextLoopVerdict, loopPrev string, out agentsvc.AgentListener) {
	if result.SessionID == "" {
		return
	}
	defer func() { _ = recover() }()

	// 1) 提交消息（带来源标注）：session 历史 / 配置 system_prompt / 本轮输入 / 循环内生成
	subArr := jsonx.NewArray()
	for i, m := range messages {
		elm := jsonx.NewObject()
		elm.Put("role", m.Role)
		elm.Put("content", m.Content)
		elm.Put("source", annotateSource(m, i, preLoopCount, req))
		subArr.Add(elm)
	}
	// 2) 模型配置
	cfg := jsonx.NewObject()
	cfg.Put("model", cr.Model)
	cfg.Put("temperature", cr.Temperature)
	cfg.Put("maxTokens", cr.MaxTokens)
	cfg.Put("thinking", cr.Thinking)
	cfg.Put("reasoningEffort", cr.ReasoningEffort)
	cfg.Put("stream", cr.Stream)
	cfg.Put("toolsCount", toolSpecsCount(cr.Tools))
	// 3) 模型返回的工具调用
	tcArr := jsonx.NewArray()
	for _, tc := range resp.ToolCalls {
		tcObj := jsonx.NewObject()
		tcObj.Put("name", tc.Name)
		tcObj.Put("arguments", tc.Arguments)
		tcArr.Add(tcObj)
	}
	// 4) token 用量
	tok := jsonx.NewObject()
	tok.Put("prompt", resp.PromptTokens)
	tok.Put("completion", resp.CompletionTokens)
	tok.Put("total", resp.TotalTokens)

	loopDetected := false
	loopStreak := 0
	if tv != nil {
		loopDetected = tv.Streak >= 2
		loopStreak = tv.Streak
	}

	rt := &daosvc.RoundTrace{}
	rt.ID = common.IDOf("rt")
	rt.SessionID = result.SessionID
	rt.TraceID = result.TraceID
	// 关联当前任务：runOne 已通过 Memory().SetTaskID(task.ID) 设置；chatHandler 直连路径无任务则为空
	rt.TaskID = a.memory.CurrentTaskID()
	rt.Round = round
	rt.SubmittedMessages = subArr.JSON()
	rt.SubmittedConfig = cfg.JSON()
	rt.SubmittedTools = cr.Tools.JSON()
	rt.ReturnedContent = resp.Content
	rt.ReturnedReasoning = resp.Reasoning
	rt.ReturnedToolCalls = tcArr.JSON()
	rt.ReturnedFinishReason = resp.FinishReason
	rt.ReturnedTokens = tok.JSON()
	rt.LoopDetected = loopDetected
	rt.LoopStreak = loopStreak
	rt.LoopPrevContent = loopPrev
	rt.LoopCurContent = resp.Content
	// 本轮模型请求的工具（请求的而非已执行的；工具执行在 processResponse 后续进行）
	execArr := jsonx.NewArray()
	for _, tc := range resp.ToolCalls {
		execArr.Add(tc.Name)
	}
	rt.ToolsExecuted = execArr.JSON()
	rt.DurationMs = resp.LatencyMs
	rt.CreatedAt = time.Now().UnixMilli()
	a.conversationDao.AppendRoundTrace(rt)
	// 通知前端「逐轮追踪」面板自动刷新：每轮模型调用结束立即落库与推送，避免 round 数据被下一轮 SSE 淹没。
	if out != nil {
		out.OnEvent(agentsvc.Of(agentsvc.ROUND_READY,
			"traceId", rt.TraceID, "sessionId", rt.SessionID, "round", rt.Round))
	}
}

// annotateSource 标注单条提交消息的构建来源，用于逐轮追踪中区分「session 历史 / 配置 / 输入 / 循环生成」。
func annotateSource(m model.ChatMessage, idx, preLoopCount int, req *agentsvc.AgentRequest) string {
	switch m.Role {
	case model.RoleSystem:
		return "config:system_prompt"
	case model.RoleTool:
		return "loop:tool_result"
	}
	if idx < preLoopCount {
		if m.Role == model.RoleUser && m.Content == req.UserText {
			return "input:user_text"
		}
		return "session:history"
	}
	if m.Role == model.RoleUser {
		// 循环内追加的用户消息（工具结果回喂除外）极少见，归入循环生成
		return "loop:generated"
	}
	return "loop:generated"
}

// toolSpecsCount 统计工具声明数量。
func toolSpecsCount(tools jsonx.Array) int {
	if tools == nil {
		return 0
	}
	return tools.Size()
}

// clip 超过 limit 字符（按 rune 数）则截断，附上「已截断」中文标记，避免返回巨大原文把 SSE 卡死。
func clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "\n…（已截断 " + strconv.Itoa(len(r)-limit) + " 字符）"
}

func nz(s string) string { return s }

func firstN(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func isRegularFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// accumulateUsage 累计 token 用量。
func accumulateUsage(r *agentsvc.ChatResult, resp *model.ChatResponse) {
	r.PromptTokens += resp.PromptTokens
	r.CompletionTokens += resp.CompletionTokens
	r.TotalTokens += resp.TotalTokens
}

// appendText 续写场景直接拼接，否则空行分段。
func appendText(sb *strings.Builder, text string, continuation bool) {
	if text == "" {
		return
	}
	if sb.Len() > 0 {
		if continuation {
			sb.WriteString(text)
			return
		}
		sb.WriteString("\n\n")
	}
	sb.WriteString(text)
}

func hasUserMessage(history []model.ChatMessage) bool {
	for _, m := range history {
		if m.Role == model.RoleUser && strings.TrimSpace(m.Content) != "" {
			return true
		}
	}
	return false
}

func maxIntLocal(a, b int) int {
	if a > b {
		return a
	}
	return b
}
