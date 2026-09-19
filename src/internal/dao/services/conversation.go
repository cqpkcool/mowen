package services

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// MessageRow 持久化层实体：一条对话消息，对应 messages 表。
type MessageRow struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionId"`
	TaskID    string `json:"taskId"` // 关联的任务 id（tasks.id）
	Role      string `json:"role"`
	Source    string `json:"source"` // 消息来源：user=用户原始提交；reviewer=评审委员会反馈（需求第八节）
	// SourceName 本条消息发起者的角色名（需求 8.2）：user 恒为「我」；reviewer 为具体评审员名
	// （多委员合并反馈时用「、」连接）。与 Source 配套——Source 只说「是评审员」，SourceName 才说清「是哪一个」。
	SourceName  string `json:"sourceName"`
	Content     string `json:"content"`
	Images      string `json:"images"`      // 随用户消息上传的图片引用 JSON 数组字符串（视觉模型使用）
	Attachments string `json:"attachments"` // 随用户消息上传的通用文件附件 JSON 数组字符串（文本类含 content，参照 grok-build）
	ToolCalls   string `json:"toolCalls"`   // 原始 tool_calls JSON 数组字符串（assistant 消息使用）
	ToolCallID  string `json:"toolCallId"`
	Name        string `json:"name"`
	Reasoning   string `json:"reasoning"` // DeepSeek thinking 模式下需原样回传的思维链
	// Trace 本轮 agent loop 执行轨迹（节点运行序列 + 条件分支命中），JSON 字符串。
	// 仅挂在「最终答复」所在的 assistant 消息上，供刷新/切会话后回看（前端以折叠轨迹渲染）。
	Trace string `json:"trace"`
	// ── 执行轨迹行专用字段（chat_log 的 trace_node / trace_output / trace_edge 行使用）──
	// Guid 本次节点执行的唯一标识（runId:nodeId:step）；输出子行以 parent_id 指向它。
	Guid string `json:"guid"`
	// ParentID 父 guid —— 输出子行指向它所属的「执行节点」guid（节点行自身为空）。
	ParentID string `json:"parentId"`
	// Status 执行状态：1 正在执行 / 0 执行完成（仅轨迹行有意义）。
	Status int `json:"status"`
	// Rendered chat_log 展示副本的预渲染内容（不出现在 model 上下文，也不对外输出）。
	Rendered  string `json:"-"`
	Tokens    int    `json:"tokens"`
	InContext bool   `json:"inContext"`
	Seq       int    `json:"seq"`
	// Round 执行轮次（仅 chat_log 轨迹行有意义）：一次 agent loop 每轮模型调用 = 一轮，
	// 对应 messages 表里一条 assistant 消息。刷新/切会话后据 round 把轨迹行归到「该轮」的
	// assistant 消息下，按轮渲染（与运行期实时轨迹的「第 N / M 轮」分隔对齐）。
	// 0 表示缺失轮次（历史数据 / 非 loop 路径），回退为「全部挂最后一条 assistant」的单块渲染。
	Round     int   `json:"round"`
	CreatedAt int64 `json:"createdAt"`
}

// 执行轨迹行角色（chat_log.role）：节点行 / 输出行 / 分支命中行。
// 这三类行只服务于「执行轨迹」展示与回看，不属于聊天消息，
// 所有既有聊天消费方（ListChatLog* / LoadChatLog / 评审上下文）都必须按 role 过滤掉它们。
const (
	RoleTraceNode   = "trace_node"   // 执行节点行：name + guid + status
	RoleTraceOutput = "trace_output" // 节点输出行：parent_id = 执行节点 guid，content = 输出内容
	RoleTraceEdge   = "trace_edge"   // 条件分支命中行：parent_id = 分支节点 guid，content = 已选分支
)

// TraceRoles 全部轨迹行角色（查询 / 过滤共用）。
var TraceRoles = []string{RoleTraceNode, RoleTraceOutput, RoleTraceEdge}

// IsTraceRole 是否为执行轨迹行。
func IsTraceRole(role string) bool {
	switch role {
	case RoleTraceNode, RoleTraceOutput, RoleTraceEdge:
		return true
	}
	return false
}

// 轨迹行执行状态。
const (
	TraceRunning = 1 // 正在执行
	TraceDone    = 0 // 执行完成
)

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
	if m.Trace != "" {
		o.Put("trace", m.Trace)
	}
	// 执行轨迹行字段：仅轨迹行（trace_*）会带值，普通聊天消息不受影响。
	if m.Guid != "" {
		o.Put("guid", m.Guid)
	}
	if m.ParentID != "" {
		o.Put("parentId", m.ParentID)
	}
	if IsTraceRole(m.Role) {
		o.Put("status", m.Status)
		o.Put("round", m.Round)
		// 模型节点的思维链（reasoning 事件增量累积），刷新/切会话后据此重建「推理」折叠行。
		if m.Reasoning != "" {
			o.Put("reasoning", m.Reasoning)
		}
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
	ID                   string `json:"id"`
	SessionID            string `json:"sessionId"`
	TraceID              string `json:"traceId"`
	TaskID               string `json:"taskId"` // 关联的任务 id（tasks.id），按任务查看逐轮明细用
	Round                int    `json:"round"`
	Seq                  int    `json:"seq"`
	SubmittedMessages    string `json:"submittedMessages"` // JSON 数组，每条带 role+content+source
	SubmittedConfig      string `json:"submittedConfig"`   // 模型配置 JSON（model/temp/maxTokens/tools 数量等）
	SubmittedTools       string `json:"submittedTools"`    // JSON 数组，本轮提交给模型的工具定义
	ReturnedContent      string `json:"returnedContent"`
	ReturnedReasoning    string `json:"returnedReasoning"`
	ReturnedToolCalls    string `json:"returnedToolCalls"` // JSON 数组
	ReturnedFinishReason string `json:"returnedFinishReason"`
	ReturnedTokens       string `json:"returnedTokens"` // JSON {prompt,completion,total}
	LoopDetected         bool   `json:"loopDetected"`
	LoopStreak           int    `json:"loopStreak"`
	LoopPrevContent      string `json:"loopPrevContent"` // 上一轮 content（对比基准）
	LoopCurContent       string `json:"loopCurContent"`  // 本轮 content
	ToolsExecuted        string `json:"toolsExecuted"`   // JSON 数组（本轮执行的工具名）
	DurationMs           int64  `json:"durationMs"`
	CreatedAt            int64  `json:"createdAt"`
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
	subTools := jsonx.NewArray()
	if a := jsonx.ParseArray(t.SubmittedTools); a != nil {
		subTools = a
	}
	o.Put("submittedTools", subTools)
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
	ID               string `json:"id"`
	SessionID        string `json:"sessionId"`
	Seq              int    `json:"seq"`
	CreatedAt        int64  `json:"createdAt"`
	Provider         string `json:"provider"` // 供应商标识（openai / deepseek / mock）
	Model            string `json:"model"`
	BaseURL          string `json:"baseUrl"`
	Kind             string `json:"kind"` // chat（非流式）/ stream（流式）
	PromptTokens     int    `json:"promptTokens"`
	CompletionTokens int    `json:"completionTokens"`
	TotalTokens      int    `json:"totalTokens"`
	FirstTokenMs     int64  `json:"firstTokenMs"` // 首 token 延迟；非流式为 -1
	LatencyMs        int64  `json:"latencyMs"`
	FinishReason     string `json:"finishReason"`
	Success          bool   `json:"success"`
	Error            string `json:"error"`
	Request          string `json:"request"`  // 请求体摘要
	Response         string `json:"response"` // 响应摘要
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
	SessionID          string `json:"sessionId"`
	Compressed         bool   `json:"compressed"`
	Count              int    `json:"count"`
	LastDropped        int    `json:"lastDropped"`
	LastShrunk         int    `json:"lastShrunk"`
	LastCompacted      int    `json:"lastCompacted"`
	LastEstimatedChars int    `json:"lastEstimatedChars"`
	LastBudgetChars    int    `json:"lastBudgetChars"`
	LastAt             int64  `json:"lastAt"`
}

// ArchiveKind 上下文副仓的内容类别（当前仅 tool；预留 user/assistant 以备后续扩展）。
type ArchiveKind = string

// 上下文副仓类别常量。
const (
	ArchiveKindTool = "tool"
)

// ContextArchiveRow 持久化层实体：context_archive 一行（上下文无损副仓）。
//
// 用途：工具结果的**原文**（未经 ai.agent.toolOutputLimit 截断）在此存一份，
// 供「意图感知召回」在后续轮次按用户提问重新检索回来，根治多轮失忆
// （详见 docs/anti-amnesia-recall-design.md 的 C1 承诺）。
//
// 与 messages 表的关系：messages.content 存的是**截断版**（送进模型窗口的那份），
// 本表 content 存**完整版**。二者不是冗余——当一个工具输出超过回喂上限时，
// 只有本表能让「被砍掉的那部分」在第 N 轮之后仍然可取。
type ContextArchiveRow struct {
	ID         string `json:"id"`
	SessionID  string `json:"sessionId"`
	Seq        int    `json:"seq"`  // 会话内第几次工具调用（单调）
	Kind       string `json:"kind"` // tool
	ToolCallID string `json:"toolCallId"`
	ToolName   string `json:"toolName"`
	// ArgsBrief 工具参数预览（≤200 字符）：既供软召回参与打分，
	// 也在召回片段里告诉模型「怎么重新拿到这段内容」。
	ArgsBrief string `json:"argsBrief"`
	Content   string `json:"content"`  // 原文，未截断
	Entities  string `json:"entities"` // 抽取出的关键实体，空格分隔（供实体级硬召回）
	IsError   bool   `json:"isError"`  // 原文含失败/错误信号
	Size      int    `json:"size"`     // 原文字符数（不含的长度信息要能回显给模型）
	CreatedAt int64  `json:"createdAt"`
}

// ToJSON 对外 JSON。
func (a *ContextArchiveRow) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", a.ID)
	o.Put("sessionId", a.SessionID)
	o.Put("seq", a.Seq)
	o.Put("kind", a.Kind)
	o.Put("toolCallId", a.ToolCallID)
	o.Put("toolName", a.ToolName)
	o.Put("argsBrief", a.ArgsBrief)
	o.Put("content", a.Content)
	o.Put("entities", a.Entities)
	o.Put("isError", a.IsError)
	o.Put("size", a.Size)
	o.Put("createdAt", a.CreatedAt)
	return o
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
	// seq 由实现层在插入同一临界区内统一分配（会话内连续序），调用方不传 seq，
	// 以免聊天行与轨迹行共用序号空间时出现串号（详见 conversation_dao.go AppendChatLogRow）。
	AppendChatLog(sessionID, taskID, role, content, rendered string)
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
	// ListRoundTracesByTasks 按 session + 任务链（多个 task_id）过滤逐轮追踪，按 seq 升序。
	// 用于任务行「明细」按 root_task_id 展开整链查看（根任务 + 评审修订子任务，需求 8.7）。
	ListRoundTracesByTasks(sessionID, traceID string, taskIDs []string, limit int) ([]*RoundTrace, error)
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
	// UpdateLastAssistantTrace 把本轮 agent loop 执行轨迹（JSON）挂到某会话最后一条 assistant 消息上。
	UpdateLastAssistantTrace(sessionID, traceJSON string) bool

	// ── 执行轨迹行（chat_log 的 trace_node / trace_output / trace_edge）──
	//
	// AppendChatLogRow 追加一条展示记录（轨迹行：节点名 / 执行 guid / 父 guid / 状态）。
	// 返回落库行 id（父行不存在时返回空串并静默跳过）。
	AppendChatLogRow(r *MessageRow) string
	// UpdateChatLogRow 按行 id 更新状态与内容（轨迹行：执行中 → 完成时回填输出内容）。
	UpdateChatLogRow(id string, status int, content string) bool
	// UpdateChatLogRowReasoning 按行 id 回填模型节点的思维链（reasoning 增量累积后落库）。
	UpdateChatLogRowReasoning(id, reasoning string) bool
	// ListTraceRows 某会话全部执行轨迹行，按插入顺序（rowid）升序返回，供历史回看重建轨迹树。
	ListTraceRows(sessionID string) ([]*MessageRow, error)
	// ListTraceRowsByTasks 按 session + 任务链过滤执行轨迹行（与 ListTraceRows 同序）。
	// 用于任务行「明细」按 root_task_id 展开整链查看。
	ListTraceRowsByTasks(sessionID string, taskIDs []string) ([]*MessageRow, error)

	// ── 上下文无损副仓（context_archive，防失忆 C1）──
	//
	// AppendArchive 落一份工具输出**原文**（未经截断）到副仓。会话父行不存在时静默跳过。
	// seq 由实现层在插入同一临界区内分配（MAX+1），调用方不传，避免并发重复 seq。
	AppendArchive(r *ContextArchiveRow)
	// ListArchive 读取某会话的副仓条目，按 seq 升序。limit<=0 表示不限。
	// 由意向召回在每轮按需调用（规模受 ai.context.recallMaxTokens 间接约束）。
	ListArchive(sessionID string, limit int) ([]*ContextArchiveRow, error)
	// MaxArchiveSeq 某会话副仓最大 seq，空会话返回 0。
	MaxArchiveSeq(sessionID string) int
}
