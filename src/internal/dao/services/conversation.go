package services

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// MessageRow 持久化层实体：一条对话消息，对应 messages 表。
type MessageRow struct {
	ID         string `json:"id"`
	SessionID  string `json:"sessionId"`
	TaskID     string `json:"taskId"`     // 关联的任务 id（tasks.id）
	Role       string `json:"role"`
	Source     string `json:"source"`     // 消息来源：user=用户原始提交；reviewer=评审委员会反馈（需求第八节）
	// SourceName 本条消息发起者的角色名（需求 8.2）：user 恒为「我」；reviewer 为具体评审员名
	// （多委员合并反馈时用「、」连接）。与 Source 配套——Source 只说「是评审员」，SourceName 才说清「是哪一个」。
	SourceName string `json:"sourceName"`
	Content     string `json:"content"`
	Images      string `json:"images"`      // 随用户消息上传的图片引用 JSON 数组字符串（视觉模型使用）
	Attachments string `json:"attachments"` // 随用户消息上传的通用文件附件 JSON 数组字符串（文本类含 content，参照 grok-build）
	ToolCalls   string `json:"toolCalls"`   // 原始 tool_calls JSON 数组字符串（assistant 消息使用）
	ToolCallID string `json:"toolCallId"`
	Name       string `json:"name"`
	Reasoning  string `json:"reasoning"` // DeepSeek thinking 模式下需原样回传的思维链
	Tokens     int    `json:"tokens"`
	InContext  bool   `json:"inContext"`
	Seq        int    `json:"seq"`
	CreatedAt  int64  `json:"createdAt"`
}

// ImagesJSON 解析图片引用数组（解析失败返回空数组）。
func (m *MessageRow) ImagesJSON() jsonx.Array {
	if a := jsonx.ParseArray(m.Images); a != nil {
		return a
	}
	return jsonx.NewArray()
}

// AttachmentsJSON 解析通用文件附件数组（解析失败返回空数组）。
func (m *MessageRow) AttachmentsJSON() jsonx.Array {
	if a := jsonx.ParseArray(m.Attachments); a != nil {
		return a
	}
	return jsonx.NewArray()
}

// ToolCallsJSON 解析原始 tool_calls 数组（解析失败返回空数组）。
func (m *MessageRow) ToolCallsJSON() jsonx.Array {
	if a := jsonx.ParseArray(m.ToolCalls); a != nil {
		return a
	}
	return jsonx.NewArray()
}

// ToJSON 对外 JSON。
func (m *MessageRow) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", m.ID)
	o.Put("sessionId", m.SessionID)
	if m.TaskID != "" {
		o.Put("taskId", m.TaskID)
	}
	o.Put("role", m.Role)
	if m.Source != "" {
		o.Put("source", m.Source)
	}
	if m.SourceName != "" {
		o.Put("sourceName", m.SourceName)
	}
	o.Put("content", m.Content)
	imgs := m.ImagesJSON()
	if len(imgs) > 0 {
		o.Put("images", imgs)
	}
	atts := m.AttachmentsJSON()
	if len(atts) > 0 {
		o.Put("attachments", atts)
	}
	tc := m.ToolCallsJSON()
	if len(tc) > 0 {
		o.Put("tool_calls", tc)
	}
	if m.ToolCallID != "" {
		o.Put("tool_call_id", m.ToolCallID)
	}
	if m.Name != "" {
		o.Put("name", m.Name)
	}
	if m.Reasoning != "" {
		o.Put("reasoning_content", m.Reasoning)
	}
	o.Put("tokens", m.Tokens)
	o.Put("inContext", m.InContext)
	o.Put("seq", m.Seq)
	o.Put("createdAt", m.CreatedAt)
	return o
}

// TodoRow 持久化层实体：todos 一行（会话级任务清单）。
type TodoRow struct {
	ID          string `json:"id"`
	SessionID   string `json:"sessionId"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
	ActiveForm  string `json:"activeForm"`
	Metadata    string `json:"metadata"`
	Seq         int    `json:"seq"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// Todo 状态常量。
const (
	TodoPending    = "pending"
	TodoInProgress = "in_progress"
	TodoCompleted  = "completed"
)

// ToJSON 对外 JSON。
func (t *TodoRow) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", t.ID)
	o.Put("sessionId", t.SessionID)
	o.Put("title", t.Title)
	o.Put("description", t.Description)
	o.Put("status", t.Status)
	o.Put("activeForm", t.ActiveForm)
	o.Put("seq", t.Seq)
	o.Put("createdAt", t.CreatedAt)
	o.Put("updatedAt", t.UpdatedAt)
	return o
}

// RoundTrace 持久化层实体：一次 Run（call_trace）内单轮模型调用的细粒度追踪。
//
// submitted_messages 是 JSON 数组，每条元素形如 {role, content, source}，source 标注该消息的构建来源：
//   - "config:system_prompt"  worker 系统提示（来自配置）
//   - "input:user_text"       本轮用户输入（来自请求体）
//   - "session:history"       会话历史（来自 DB，Run 开始前已存在）
//   - "loop:generated"        本次 Run 循环内新生成的 assistant / tool 消息
// loop_prev_content / loop_cur_content 在检测到文本空转（content 连续重复）时填入，供前端逐字对比。
type RoundTrace struct {
	ID                 string `json:"id"`
	SessionID          string `json:"sessionId"`
	TraceID            string `json:"traceId"`
	TaskID             string `json:"taskId"` // 关联的任务 id（tasks.id），按任务查看逐轮明细用
	Round              int    `json:"round"`
	Seq                int    `json:"seq"`
	SubmittedMessages  string `json:"submittedMessages"` // JSON 数组，每条带 role+content+source
	SubmittedConfig    string `json:"submittedConfig"`   // 模型配置 JSON（model/temp/maxTokens/tools 数量等）
	ReturnedContent    string `json:"returnedContent"`
	ReturnedReasoning  string `json:"returnedReasoning"`
	ReturnedToolCalls  string `json:"returnedToolCalls"` // JSON 数组
	ReturnedFinishReason string `json:"returnedFinishReason"`
	ReturnedTokens     string `json:"returnedTokens"` // JSON {prompt,completion,total}
	LoopDetected       bool   `json:"loopDetected"`
	LoopStreak         int    `json:"loopStreak"`
	LoopPrevContent    string `json:"loopPrevContent"` // 上一轮 content（对比基准）
	LoopCurContent     string `json:"loopCurContent"`  // 本轮 content
	ToolsExecuted      string `json:"toolsExecuted"`   // JSON 数组（本轮执行的工具名）
	DurationMs         int64  `json:"durationMs"`
	CreatedAt          int64  `json:"createdAt"`
}

// ToJSON 对外 JSON。
func (t *RoundTrace) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", t.ID)
	o.Put("sessionId", t.SessionID)
	o.Put("traceId", t.TraceID)
	o.Put("taskId", t.TaskID)
	o.Put("round", t.Round)
	o.Put("seq", t.Seq)
	// submittedMessages / submittedConfig / returnedTokens 在库里是 JSON 文本，
	// 对外统一解析成结构化数组/对象，避免前端把字符串当数组遍历（历史 bug）。
	subMsgs := jsonx.NewArray()
	if a := jsonx.ParseArray(t.SubmittedMessages); a != nil {
		subMsgs = a
	}
	o.Put("submittedMessages", subMsgs)
	subCfg := jsonx.NewObject()
	if c := jsonx.ParseObject(t.SubmittedConfig); c != nil {
		subCfg = c
	}
	o.Put("submittedConfig", subCfg)
	o.Put("returnedContent", t.ReturnedContent)
	o.Put("returnedReasoning", t.ReturnedReasoning)
	submittedCalls := jsonx.NewArray()
	if a := jsonx.ParseArray(t.ReturnedToolCalls); a != nil {
		submittedCalls = a
	}
	o.Put("returnedToolCalls", submittedCalls)
	o.Put("returnedFinishReason", t.ReturnedFinishReason)
	tokens := jsonx.NewObject()
	if c := jsonx.ParseObject(t.ReturnedTokens); c != nil {
		tokens = c
	}
	o.Put("returnedTokens", tokens)
	o.Put("loopDetected", t.LoopDetected)
	o.Put("loopStreak", t.LoopStreak)
	o.Put("loopPrevContent", t.LoopPrevContent)
	o.Put("loopCurContent", t.LoopCurContent)
	executed := jsonx.NewArray()
	if a := jsonx.ParseArray(t.ToolsExecuted); a != nil {
		executed = a
	}
	o.Put("toolsExecuted", executed)
	o.Put("durationMs", t.DurationMs)
	o.Put("createdAt", t.CreatedAt)
	return o
}

// SamplingLog 持久化层实体：一次 LLM 采样记录，对应 sampling 表。
type SamplingLog struct {
	ID            string `json:"id"`
	SessionID     string `json:"sessionId"`
	Seq           int    `json:"seq"`
	CreatedAt     int64  `json:"createdAt"`
	Provider      string `json:"provider"` // 供应商标识（openai / deepseek / mock）
	Model         string `json:"model"`
	BaseURL       string `json:"baseUrl"`
	Kind          string `json:"kind"` // chat（非流式）/ stream（流式）
	PromptTokens  int    `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	TotalTokens   int    `json:"totalTokens"`
	FirstTokenMs  int64  `json:"firstTokenMs"` // 首 token 延迟；非流式为 -1
	LatencyMs     int64  `json:"latencyMs"`
	FinishReason  string `json:"finishReason"`
	Success       bool   `json:"success"`
	Error         string `json:"error"`
	Request       string `json:"request"`  // 请求体摘要
	Response      string `json:"response"` // 响应摘要
}

// ToJSON 对外 JSON。
func (s *SamplingLog) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", s.ID)
	o.Put("sessionId", s.SessionID)
	o.Put("seq", s.Seq)
	o.Put("createdAt", s.CreatedAt)
	o.Put("provider", s.Provider)
	o.Put("model", s.Model)
	o.Put("baseUrl", s.BaseURL)
	o.Put("kind", s.Kind)
	o.Put("promptTokens", s.PromptTokens)
	o.Put("completionTokens", s.CompletionTokens)
	o.Put("totalTokens", s.TotalTokens)
	o.Put("firstTokenMs", s.FirstTokenMs)
	o.Put("latencyMs", s.LatencyMs)
	o.Put("finishReason", s.FinishReason)
	o.Put("success", s.Success)
	o.Put("error", s.Error)
	o.Put("request", s.Request)
	o.Put("response", s.Response)
	return o
}

// ContextCompression 会话级上下文压缩快照（持久化，进程重启不丢）。
// 每次 BuildContext 截断时由 compression.Record 落库，供 /context-usage 面板展示
// 「自动压缩 N 次 / 压缩后体量」。LastEstimatedChars 为该次压缩后上下文尺寸
// （token 模式为 token 数、字符模式为字符数），即「实际发送体量」的可靠来源。
type ContextCompression struct {
	SessionID        string `json:"sessionId"`
	Compressed       bool   `json:"compressed"`
	Count            int    `json:"count"`
	LastDropped      int    `json:"lastDropped"`
	LastShrunk       int    `json:"lastShrunk"`
	LastCompacted    int    `json:"lastCompacted"`
	LastEstimatedChars int  `json:"lastEstimatedChars"`
	LastBudgetChars  int    `json:"lastBudgetChars"`
	LastAt           int64  `json:"lastAt"`
}

// IConversationDao 持久化层契约：会话子表 messages / chat_log / call_trace / todos。
//
// 所有写入都做「父行存在性」前置校验：会话可能在对话进行中被删除，此时静默跳过而不是抛外键异常
// ——对话主链路的健壮性优先于这条落库记录。查询方法在数据库异常时返回 error。
type IConversationDao interface {
	// AppendMessage 追加一条模型上下文消息。会话父行不存在时静默跳过。
	AppendMessage(m *MessageRow)
	// MaxSeq 当前会话最大 seq，空会话返回 0。
	MaxSeq(sessionID string) int
	// ListContext 模型上下文消息（in_context=1），按 seq 升序。
	// limit<=0 表示不限（返回全部，供上下文注入时保留 head-protect 截断所需的最旧消息）；
	// offset>=0 表示从第 offset 条起取（展示分页用）。
	ListContext(sessionID string, limit, offset int) ([]*MessageRow, error)
	// ListHistory 全部消息（含 in_context=0），按 seq 升序。
	// limit<=0 表示不限（返回全部）；offset>=0 用于展示分页。
	ListHistory(sessionID string, limit, offset int) ([]*MessageRow, error)
	// CountBySession 某会话消息条数（SELECT COUNT(*)）。
	CountBySession(sessionID string) int
	// CountContext 某会话「进入模型上下文」的消息条数（in_context=1）。
	// 仅 COUNT 不加载整表，供 ContextSize 拿条数时使用，避免为计数反序列化全部消息。
	CountContext(sessionID string) int
	// ListByWorker 某 worker 全部会话的消息（跨会话历史）。
	ListByWorker(workerID string, limit int) ([]*MessageRow, error)
	// AppendChatLog 展示用聊天记录（含 notice 等不入上下文的消息）。会话父行不存在时静默跳过。
	AppendChatLog(sessionID, taskID, role, content, rendered string, seq int)
	ListChatLog(sessionID string) ([]*MessageRow, error)
	// ListChatLogByTask 按 session + task 过滤的聊天记录（评审员严格读 worker 当前 task 的 messages）。
	ListChatLogByTask(sessionID, taskID string) ([]*MessageRow, error)
	// ListChatLogByTasks 按 session + 多个 task 过滤的聊天记录，按 seq 升序。
	// 用于评审上下文按任务链聚合（根任务原始请求 + 各轮修订反馈与产出，需求第八节）。
	ListChatLogByTasks(sessionID string, taskIDs []string) ([]*MessageRow, error)
	// SetMessageSource 更新单条消息的来源与角色名（user/reviewer + 具体评审员名），
	// 用于把评审反馈子任务的用户消息标注为 reviewer（需求第八节 / 8.2）。
	SetMessageSource(id, source, sourceName string)
	// ClearSession 清空某会话全部子数据，保留会话行本身。
	ClearSession(sessionID string)
	// DeleteOldestMessages 删除某会话最旧的 N 条消息（按 seq 升序），返回实际删除条数。
	DeleteOldestMessages(sessionID string, count int) int
	// DeleteByTaskID 按 task_id 删除 messages 和 chat_log 中关联记录，返回 (messagesDeleted, chatLogDeleted)。
	DeleteByTaskID(taskID string) (int, int)
	// ReplaceTodos 整表替换某会话的任务清单（todo_write 语义是「提交完整清单」）。
	ReplaceTodos(sessionID string, todos []*TodoRow)
	ListTodos(sessionID string) ([]*TodoRow, error)
	// AppendRoundTrace 追加一条逐轮调用追踪记录（细粒度，始终记录）。
	AppendRoundTrace(t *RoundTrace)
	ListRoundTraces(sessionID, traceID, taskID string, limit int) ([]*RoundTrace, error)
	MaxRoundTraceSeq(sessionID string) int
	// AppendSampling 追加一条 LLM 采样记录。
	AppendSampling(s *SamplingLog)
	ListSampling(sessionID string, limit int) ([]*SamplingLog, error)
	MaxSamplingSeq(sessionID string) int
	// UpsertCompression 写入/更新会话级上下文压缩快照（会话父行不存在时静默跳过）。
	UpsertCompression(c *ContextCompression)
	// GetCompression 读取会话级上下文压缩快照，无记录时返回 nil。
	GetCompression(sessionID string) *ContextCompression
	// UpdateLastAssistantContent 原地替换某会话最后一条 assistant 消息的内容（不新增行）。
	// 返回 true 表示找到并更新了；false 表示该会话无 assistant 消息，静默跳过。
	UpdateLastAssistantContent(sessionID, content string) bool
}
