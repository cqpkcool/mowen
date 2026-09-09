package services

import "github.com/mowen/mowen-go/src/internal/jsonx"

// ChatResult agent 层值对象：一轮完整对话（含多轮工具调用）的最终结果。
//
// 对应 Java ChatResult。
type ChatResult struct {
	// SessionID 会话 id。
	SessionID string
	// Content 模型最终回复正文（已 trim）。
	Content string
	// Reasoning 思维链（已 trim）。
	Reasoning string
	// Rounds 实际跑了几轮。
	Rounds int
	// ExitCondition 结束原因，取下面 EXIT_* 常量之一。
	ExitCondition string
	// Success 是否成功（任何异常收敛为 false）。
	Success bool
	// Error 失败原因（success=false 时填充）。
	Error string
	// ToolsCalled 本轮调用过的工具名（按调用顺序，含重复）。
	ToolsCalled []string
	// 用量
	PromptTokens    int
	CompletionTokens int
	TotalTokens     int
	// DurationMs 耗时（毫秒）。
	DurationMs int64
	// TraceID 调用追踪 id。
	TraceID string
	// AgentLoopRunID 若本次对话是由 worker 的 agent loop 画布驱动的，则记录对应的运行 id；
	// 为空表示走内置 loop（DefaultAgent.Run）。前端可据此跳转到画布的运行详情。
	AgentLoopRunID string
	// CompactCount 本次 Run 请求内「运行期压缩」次数（不含启动时的首次 BuildContext），可观测用（P5）。
	CompactCount int
	// CompactReasons 本次运行内压缩触发原因分布（overBudget / periodic / overBudget+periodic）。
	CompactReasons map[string]int
}

// 结束原因常量。
const (
	// EXIT_STOP 正常结束：模型不再请求工具。
	EXIT_STOP = "stop"
	// EXIT_MAX_ROUNDS 达到最大循环轮数被强制收尾。
	EXIT_MAX_ROUNDS = "max_rounds"
	// EXIT_CANCELLED 用户点了停止。
	EXIT_CANCELLED = "cancelled"
	// EXIT_LOOP_DETECTED 模型连续重复同一工具调用，判定打转并终止。
	EXIT_LOOP_DETECTED = "loop_detected"
	// EXIT_STAGNATION 连续多次「不同调用却产出完全相同的结果」，判定停滞、毫无进展并终止。
	EXIT_STAGNATION = "stagnation"
	// EXIT_ERROR 主链路异常。
	EXIT_ERROR = "error"
)

// ToJSON 对外 JSON。
func (r *ChatResult) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("sessionId", r.SessionID)
	o.Put("content", r.Content)
	o.Put("reasoning", r.Reasoning)
	o.Put("rounds", r.Rounds)
	o.Put("exitCondition", r.ExitCondition)
	o.Put("success", r.Success)
	o.Put("error", r.Error)
	tools := jsonx.NewArray()
	for _, t := range r.ToolsCalled {
		tools.Add(t)
	}
	o.Put("toolsCalled", tools)
	usage := jsonx.NewObject()
	usage.Put("promptTokens", r.PromptTokens)
	usage.Put("completionTokens", r.CompletionTokens)
	usage.Put("totalTokens", r.TotalTokens)
	o.Put("usage", usage)
	o.Put("durationMs", r.DurationMs)
	o.Put("traceId", r.TraceID)
	o.Put("agentLoopRunId", r.AgentLoopRunID)
	o.Put("compactCount", r.CompactCount)
	if len(r.CompactReasons) > 0 {
		rc := jsonx.NewObject()
		for k, v := range r.CompactReasons {
			rc.Put(k, v)
		}
		o.Put("compactReasons", rc)
	}
	return o
}
