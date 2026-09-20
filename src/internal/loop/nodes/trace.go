package nodes

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// traceLog agent loop 节点级详细日志：记录每次模型/工具调用「提交给 LLM 的参数 / LLM 返回的参数」，
// 自动镜像到 server.log（由 common.SetLogDir 开启），便于事后排查：
// ① 节点改了 model/系统提示/模式后是否真正生效；② 模型到底收到了什么、回了什么；
// ③ 工具调用提交了哪些、是否触发停滞。引擎层（runGraph）的循环退出条件单独记录，见 engine.go。
var traceLog = common.LogOf("AgentLoop")

// lastRequestExposer 读取最近一次 ModelStep 组装出的请求（底层 loopSessionState 实现）。
// 故意在 nodes 包内重新声明该小接口，避免反向依赖 agent/impl（且 agent/impl 并不 import nodes，无循环风险）。
type lastRequestExposer interface {
	LastRequest() *model.ChatRequest
}

// modelSubmitHookable 可注册「模型请求组装完成、尚未提交下游」回调的 LoopSession（底层 loopSessionState 实现）。
// model 节点借此把 request_json 在提交前即时落库，使调试面板在模型生成期间即可查到，而非等返回后。
// 同样在 nodes 包内声明，避免反向依赖 agent/impl。
type modelSubmitHookable interface {
	SetOnModelSubmit(func(*model.ChatRequest))
}

const (
	previewSys  = 1500 // 系统提示截断阈值（节点覆盖的 worker 配置，对排查 override 最有价值）
	previewText = 1000 // 用户文本 / 模型回复截断阈值
	previewArgs = 400  // 单个工具调用参数截断阈值
)

// preview 截断超长文本，避免日志膨胀（同时保留前 n 个 rune 供排查）。
func preview(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + fmt.Sprintf("…(+%d字)", len(r)-n)
}

// roleBreakdown 统计 messages 各角色条数，便于快速判断上下文构成（system/user/assistant/tool）。
func roleBreakdown(msgs []model.ChatMessage) string {
	c := map[string]int{}
	for _, m := range msgs {
		c[m.Role]++
	}
	order := []string{model.RoleSystem, model.RoleUser, model.RoleAssistant, model.RoleTool}
	parts := make([]string, 0, len(c))
	for _, role := range order {
		if c[role] > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", role, c[role]))
		}
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// toolCount 工具声明数量（jsonx.Array 长度，空时记 0）。
func toolCount(tools jsonx.Array) int {
	if tools == nil {
		return 0
	}
	return tools.Size()
}

// logModelSubmit 记录一次模型调用提交给 LLM 的参数（phase="model" 为主会话，"eval" 为 judge/validate 独立评估会话）。
func logModelSubmit(phase string, node *loopdao.LoopNode, run *loopdao.LoopRun, userText string, req *model.ChatRequest) {
	if req == nil {
		return
	}
	sys := ""
	for _, m := range req.Messages {
		if m.Role == model.RoleSystem {
			sys = m.Content
			break
		}
	}
	traceLog.Infof("[%s→提交] worker=%s run=%s node=%s(%s) model=%s temp=%.2f maxTokens=%d stream=%v thinking=%v reason=%q msgs=%s tools=%d sysPrompt=%q userText=%q",
		phase, run.WorkerID, run.ID, node.ID, node.Type, req.Model, req.Temperature, req.MaxTokens,
		req.Stream, req.Thinking, req.ReasoningEffort, roleBreakdown(req.Messages), toolCount(req.Tools),
		preview(sys, previewSys), preview(userText, previewText))
}

// logModelReturn 记录一次模型调用的返回参数。
func logModelReturn(phase string, node *loopdao.LoopNode, run *loopdao.LoopRun, resp *model.ChatResponse, err error) {
	if err != nil {
		traceLog.Errorf("[%s←返回] worker=%s run=%s node=%s(%s) ERR=%v", phase, run.WorkerID, run.ID, node.ID, node.Type, err)
		return
	}
	if resp == nil {
		traceLog.Warnf("[%s←返回] worker=%s run=%s node=%s(%s) 响应为空", phase, run.WorkerID, run.ID, node.ID, node.Type)
		return
	}
	tcs := make([]string, 0, len(resp.ToolCalls))
	for _, tc := range resp.ToolCalls {
		tcs = append(tcs, fmt.Sprintf("%s(args=%d字)", tc.Name, len([]rune(tc.Arguments))))
	}
	traceLog.Infof("[%s←返回] worker=%s run=%s node=%s(%s) finish=%q content=%q toolCalls=[%s] tokens{prompt=%d,completion=%d,total=%d,latency=%dms}",
		phase, run.WorkerID, run.ID, node.ID, node.Type, resp.FinishReason, preview(resp.Content, previewText),
		strings.Join(tcs, ","), resp.PromptTokens, resp.CompletionTokens, resp.TotalTokens, resp.LatencyMs)
}

// logToolsSubmit 记录工具节点提交执行的工具调用。
func logToolsSubmit(node *loopdao.LoopNode, run *loopdao.LoopRun, calls []model.ToolCall) {
	names := make([]string, 0, len(calls))
	for _, c := range calls {
		names = append(names, fmt.Sprintf("%s(args=%d字)", c.Name, len([]rune(c.Arguments))))
	}
	traceLog.Infof("[tools→提交] worker=%s run=%s node=%s(%s) calls=[%s]", run.WorkerID, run.ID, node.ID, node.Type, strings.Join(names, ","))
}

// logToolsReturn 记录工具节点执行结果（stop=true 表示停滞/取消，应终止本轮 loop；reason 为具体终止原因）。
func logToolsReturn(node *loopdao.LoopNode, run *loopdao.LoopRun, stop bool, reason string, err error) {
	if err != nil {
		traceLog.Errorf("[tools←返回] worker=%s run=%s node=%s(%s) ERR=%v", run.WorkerID, run.ID, node.ID, node.Type, err)
		return
	}
	if stop {
		traceLog.Infof("[tools←返回] worker=%s run=%s node=%s(%s) stop=true reason=%s (触发停滞/取消，终止本轮)", run.WorkerID, run.ID, node.ID, node.Type, reason)
		return
	}
	traceLog.Infof("[tools←返回] worker=%s run=%s node=%s(%s) stop=false 完成", run.WorkerID, run.ID, node.ID, node.Type)
}

// toolStopCause 把 ToolStep 透传的终止原因常量（EXIT_*）翻译成可读中文，作为「agent loop 中断原因」落库与日志。
func toolStopCause(reason string) string {
	switch reason {
	case "loop_detected":
		return "工具重复调用达护栏阈值(loop_detected)"
	case "stagnation":
		return "工具连续产出相同结果停滞(stagnation)"
	case "cancelled":
		return "工具执行被用户取消(cancelled)"
	}
	if reason == "" {
		return "工具执行触发停滞/取消，已终止"
	}
	return reason
}

// logJudgeReturn 记录 judge/validate 评估判定结果。
func logJudgeReturn(node *loopdao.LoopNode, run *loopdao.LoopRun, phase string, j *Judgment, err error) {
	if err != nil {
		traceLog.Errorf("[%s←判定] worker=%s run=%s node=%s(%s) ERR=%v", phase, run.WorkerID, run.ID, node.ID, node.Type, err)
		return
	}
	if j == nil {
		return
	}
	if j.Intent != "" {
		traceLog.Infof("[%s←判定] worker=%s run=%s node=%s(%s) intent=%q", phase, run.WorkerID, run.ID, node.ID, node.Type, j.Intent)
		return
	}
	traceLog.Infof("[%s←判定] worker=%s run=%s node=%s(%s) pass=%v score=%d issues=%v", phase, run.WorkerID, run.ID, node.ID, node.Type, j.Pass, j.Score, j.Issues)
}
