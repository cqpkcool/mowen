package services

import (
	"encoding/json"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// MessageRow 持久化层实体：一条对话消息，对应 messages 表。
type MessageRow struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionId"`
	TaskID    string `json:"taskId"` // 关联的任务 id（tasks.id）
	Role      string `json:"role"`
	Source    string `json:"source"` // 消息来源：user=用户原始提交；wechat=微信客户消息
	// SourceName 本条消息发起者的角色名：user 恒为「我」；wechat 为客户昵称。
	// 与 Source 配套——Source 只说「从哪来」，SourceName 才说清「是谁」。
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
	// Files 本轮对该 worker 工作区的**净**改动清单（filesnap.Change 数组的 JSON 字符串）。
	// 与 Trace 一样只挂在最终答复所在的 assistant 消息上。空 / '[]' 都不显示芯片：
	// 「本机没 git 没拍快照」与「拍了但一个文件也没动」对用户是同一种可见行为，不编造区别。
	Files string `json:"files"`
	// ── 执行轨迹行专用字段（chat_events 的 trace_node / trace_output / trace_edge 行使用）──
	// Guid 本次节点执行的唯一标识（runId:nodeId:step）；输出子行以 parent_id 指向它。
	Guid string `json:"guid"`
	// ParentID 父 guid —— 输出子行指向它所属的「执行节点」guid（节点行自身为空）。
	ParentID string `json:"parentId"`
	// Status 执行状态：1 正在执行 / 0 执行完成（仅轨迹行有意义）。
	Status int `json:"status"`
	// Rendered chat_events 展示副本的预渲染内容（不出现在 model 上下文，也不对外输出）。
	Rendered  string `json:"-"`
	Tokens    int    `json:"tokens"`
	InContext bool   `json:"inContext"`
	Seq       int    `json:"seq"`
	// Round 执行轮次（仅 chat_events 轨迹行有意义）：一次 agent loop 每轮模型调用 = 一轮，
	// 对应 messages 表里一条 assistant 消息。刷新/切会话后据 round 把轨迹行归到「该轮」的
	// assistant 消息下，按轮渲染（与运行期实时轨迹的「第 N / M 轮」分隔对齐）。
	// 0 表示缺失轮次（历史数据 / 非 loop 路径），回退为「全部挂最后一条 assistant」的单块渲染。
	Round     int   `json:"round"`
	CreatedAt int64 `json:"createdAt"`
}

// 执行轨迹行角色（chat_events.role）：节点行 / 输出行 / 分支命中行。
// 这三类行只服务于「执行轨迹」展示与回看，不属于聊天消息，
// 所有既有聊天消费方（ListChatLog* / LoadChatLog）都必须按 role 过滤掉它们。
const (
	RoleTraceNode   = "trace_node"   // 执行节点行：name + guid + status
	RoleTraceOutput = "trace_output" // 节点输出行：parent_id = 执行节点 guid，content = 输出内容
	RoleTraceEdge   = "trace_edge"   // 条件分支命中行：parent_id = 分支节点 guid，content = 已选分支
)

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

// FilesJSON 解析本轮工作区净改动清单（解析失败返回空数组）。
func (m *MessageRow) FilesJSON() jsonx.Array {
	if a := jsonx.ParseArray(m.Files); a != nil {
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
	// files：本轮净改动清单。空数组不输出，前端因此「无字段 = 不显示芯片」，
	// 而不是渲染一个写着「0 个文件」的芯片。
	if fl := m.FilesJSON(); len(fl) > 0 {
		o.Put("files", fl)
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

// RoundTrace 持久化层实体：一次 Run（call_trace）内单轮模型调用的细粒度追踪。
//
// submitted_messages 是 JSON 数组，每条元素形如 {role, content, source}，source 标注该消息的构建来源。
// 判据的出处是 buildmessage.MessageSource（按角色 + 块头部）与 annotateSource（按位置），两侧合起来：
//   - "config:system_prompt"   worker 系统提示（来自配置）
//   - "memory:user_setting"    [用户记忆] 注入块（长期记忆层）
//   - "memory:anchor"          [长期记忆] 锚点块
//   - "memory:recall"          [召回记忆] 原文片段块
//   - "compact:summary"        [历史摘要]，"compact:ledger" [工作台账]，"compact:reads" [已读文件]，
//     "compact:queries" [原始需求]，"compact:todo" [任务进度]，"compact:constraints" [关键约束]，
//     "compact:reminder" [上下文已压缩] —— 压缩自己造的确定性块
//   - "loop:tool_result"       工具结果回喂
//   - "input:user_text"        本轮用户输入（来自请求体）
//   - "session:history"        会话历史（来自 DB，Run 开始前已存在）
//   - "loop:generated"         本次 Run 循环内新生成的 assistant / tool 消息
//
// 前三族不许合并成一句「system 角色的都算配置」：记忆块与压缩块也是 system，
// 贴成 config:system_prompt 后面板上就看不出「哪一轮又造了哪块」。
//
// loop_prev_content / loop_cur_content 在检测到文本空转（content 连续重复）时填入，供前端逐字对比。
type RoundTrace struct {
	ID                   string `json:"id"`
	SessionID            string `json:"sessionId"`
	TraceID              string `json:"traceId"`
	TaskID               string `json:"taskId"` // 关联的任务 id（tasks.id），按任务查看节点执行明细用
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
	// CompactionJSON 本轮两条压缩路径的**读数**（不是前后两份全量，那份只在 context_compactions 一处）。
	// 形如 {"history":{...},"submit":{...}}：键缺席 = 那一条路本轮没跑；空串/空对象 = 本轮没有任何压缩判定。
	CompactionJSON string `json:"compactionJson"`
	CreatedAt      int64  `json:"createdAt"`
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
	// compaction 与上面几列同一口径：库里存 JSON 文本，对外给结构。
	// 旧行（那列还没建时的记录）与「本轮没跑压缩」在这一格里都是空对象，前端不必区分。
	reading := jsonx.NewObject()
	if c := jsonx.ParseObject(t.CompactionJSON); c != nil {
		reading = c
	}
	o.Put("compaction", reading)
	o.Put("durationMs", t.DurationMs)
	o.Put("createdAt", t.CreatedAt)
	return o
}

// ContextUsageRow 持久化层实体：messages_compactions 一行（会话级「上下文用量」，一行一个会话）。
//
// 它就是「上下文用量」面板的那几格读数，不是压缩流水：每次提交覆盖写读数，只有真压过时才动
// 压缩那五列（见 IConversationDao.UpsertContextUsage 的两组列）。字段与列一一对应，
// 面板没有的一律不加——多一个列就多一处与 agentloop_node_runs / round_traces 漂移的可能。
//
// 两份整份请求 JSON 是**内存里的瞬时数据**（run 一结束就永久消失），只有这里是它们的落点；
// 「哪一轮、哪个节点」不归它管（那些事实在 agentloop_node_runs 里已经是持久的）。
type ContextUsageRow struct {
	SessionID string `json:"sessionId"`
	// CompressCount 该会话累计压过几次；0 就是面板上「自动压缩未触发」那一格。
	CompressCount int `json:"compressCount"`
	// LastStage 最近一次压到哪一级：clip_tool / prune_tool / drop_mid / summarize_all。
	LastStage string `json:"lastStage"`
	// SentTokens 上一次**真实提交**的 promptTokens（provider 回传）：面板顶部的分子，
	// 也是下一次 CompressForSubmit 的判据锚点。两处同源，所以两格读数永远不可能各说各话。
	SentTokens int `json:"sentTokens"`
	// WindowTokens 当次生效的窗口分母（ai.context.maxTokens）。必须落库：事后换模型或改配置，
	// 拿现读配置去解释历史读数会得出另一个百分比。
	WindowTokens int    `json:"windowTokens"`
	EstBefore    int    `json:"estBefore"`
	EstAfter     int    `json:"estAfter"`
	Threshold    int    `json:"threshold"`
	SegmentsJSON string `json:"segmentsJson"`
	BeforeJSON   string `json:"beforeJson"`
	AfterJSON    string `json:"afterJson"`
	// Truncated 1 = 触发过体积闸，两份 JSON 里的消息条目已被摘要化（不是原文）。
	Truncated bool  `json:"truncated"`
	UpdatedAt int64 `json:"updatedAt"`
}


// 上下文副仓类别常量。
const (
	ArchiveKindTool = "tool"
)

// ContextArchiveRow 持久化层实体：context_archives 一行（上下文无损副仓）。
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

// CompactTarget 一次压缩动的到底是哪份数据（context_compactions.target）。
const (
	// CompactTargetHistory 会话消息（s.messages）：ModelStep 自动路径与模型节点压缩入口的第一职责。
	CompactTargetHistory = "history"
	// CompactTargetInput 本轮那份要交给模型的上游投递（pendingInject）：压完模型读的就是压缩后的文本，
	// 不碰会话历史。v10 之前这一格记的是独立压缩节点压的那份产出。
	CompactTargetInput = "input"
)

// ContextCompactionRow 持久化层实体：context_compactions 一行（压缩审计）。
//
// 与相邻两张表的分工：context_archives 存**未截断的工具原文**（供召回），messages_compactions 存
// **会话级最后一眼的水位**（供面板），本表存**逐次压缩的前后两份数据 + 当时的生效参数**。
// 只有本表能回答「模型这一轮突然不记得的东西，压缩前到底是什么样」。
//
// ⚠️ messages 表全量不动是本表存在的前提：压缩只改内存里的会话消息，落库历史一条不删，
// 因此「压掉的内容」永远能从 messages 找回；本表额外记录的是**压缩这个动作本身**的现场。
//
// 两套长度口径都要：len_* 是字符数（用户在那份数据里数得出来的），est_* 是 token 估算（判据用的）。
type ContextCompactionRow struct {
	ID        string `json:"id"`
	WorkerID  string `json:"workerId"`
	SessionID string `json:"sessionId"`
	// RunID / NodeID 画布来源时填写；ModelStep 自动路径为空（它不属于任何节点执行）。
	RunID      string `json:"runId"`
	NodeID     string `json:"nodeId"`
	Round      int    `json:"round"`
	Target     string `json:"target"`
	Mode       string `json:"mode"`
	ParamsJSON string `json:"paramsJson"` // 本次真正生效的参数快照（含节点级覆盖）
	BeforeJSON string `json:"beforeJson"`
	AfterJSON  string `json:"afterJson"` // 未动手时为空
	LenBefore  int    `json:"lenBefore"`
	LenAfter   int    `json:"lenAfter"`
	// Ratio 压缩后/压缩前（0.35 = 压到原来的 35%）。before 为 0 时记 0。
	Ratio     float64 `json:"ratio"`
	EstBefore int     `json:"estBefore"`
	EstAfter  int     `json:"estAfter"`
	Threshold int     `json:"threshold"`
	Acted     bool    `json:"acted"`
	Blocked   string  `json:"blocked"`
	Reason    string  `json:"reason"`
	// FoldedIDsJSON 这一次真的软移出了 messages 的哪几行（JSON 字符串数组，v16）。
	// 只有手动压缩那一路填：自动链路不碰 messages，没有「移出」这个动作。空串 = 一条都没移出。
	// 与 BeforeJSON/AfterJSON 的分工：那两份是**按内容**截过断的现场快照（看用了），
	// 这一列是**行主键**清单（点名撤销），两者不可互相推出。
	FoldedIDsJSON string `json:"foldedIdsJson"`
	CreatedAt     int64  `json:"createdAt"`
}

// FoldedIDs 这一次压缩移出了哪几行 messages（解析 FoldedIDsJSON）。
//
// 读的全部错误都归成 nil：这一列是审计的附属信息，解析不出来就是「名单不可用」，
// 界面上显示「这次没记名单」，而不是让整份压缩列表读失败。
// 空串（含 v16 之前的全部存量行）与 "[]" 都落在这里，两者本来就说同一件事。
func (r *ContextCompactionRow) FoldedIDs() []string {
	if r == nil || r.FoldedIDsJSON == "" {
		return nil
	}
	var ids []string
	if json.Unmarshal([]byte(r.FoldedIDsJSON), &ids) != nil {
		return nil
	}
	return ids
}

// RoundSnap 一轮的「回退原料」：那一轮开工时的影子快照 tree，加它声称动过哪些文件。
//
// 只有四个字段是回退用得上的，刻意不去复用 MessageRow：那一族列把 content/reasoning 也读出来，
// 而一个长会话可能有上百轮 —— 为了拿两列短哈希把每轮正文全捞进内存，是一次纯粹浪费的
// 几千倍放大（列表接口在关键路径上，见 handler.sessionTasks）。
//
// FilesJSON 是那一轮 diff 出来的清单原文（`[{path,kind,additions,deletions}]`）。它是**候选集**
// 不是**处置单**：真正 restore 还是 delete 由 filesnap.PlanRestore 拿基准 tree 裁决，这里不解析。
// SnapFrom 为空 = 那一轮快照没拍成，这一轮对回退不存在（不是「回退到空目录」）。
type RoundSnap struct {
	MessageID string `json:"messageId"`
	TaskID    string `json:"taskId"`
	Seq       int    `json:"seq"`
	SnapFrom  string `json:"snapFrom"`
	FilesJSON string `json:"filesJson"`
}

// IConversationDao 持久化层契约：会话子表 messages / chat_events / round_traces / 用量与审计表。
//
// 所有写入都做「父行存在性」前置校验：会话可能在对话进行中被删除，此时静默跳过而不是抛外键异常
// ——对话主链路的健壮性优先于这条落库记录。查询方法在数据库异常时返回 error。
type IConversationDao interface {
	// AppendMessage 只落一条 messages 行：不产生 chat_events 展示行、不触碰会话行。
	// 记忆层的正常落库路径是 AppendMessageTx；本方法留给「只要 messages 行」的场合（测试夹具）。
	AppendMessage(m *MessageRow)
	// AppendMessageTx 在**一次事务**里落齐 messages 行 + chat_events 展示行 + 触碰会话行，
	// 三条写要么全成要么全无；messageCount 写进 worker_sessions.message_count（调用方给，DAO 不猜）。
	// 返回错误时已整体回滚：会话父行不存在返回 NOT_FOUND 业务错（属跳过，不是故障），其余为原样故障。
	// 记忆层追加消息必须走这条，而不是自己在外面排三条
	// （AppendMessage + AppendChatLogRow + Touch）—— 三条独立写中途失败会留下
	// 「消息进了上下文、聊天记录里没有」的分叉数据，且无人能发现。
	AppendMessageTx(m *MessageRow, messageCount int) error
	// ListContext 模型上下文消息（in_context=1），按 seq 升序。
	// limit<=0 表示不限（返回全部，供上下文注入时保留 head-protect 截断所需的最旧消息）；
	// offset>=0 表示从第 offset 条起取（展示分页用）。
	ListContext(sessionID string, limit, offset int) ([]*MessageRow, error)
	// ListHistory 全部消息（含 in_context=0），按 seq 升序。
	// limit<=0 表示不限（返回全部）；offset>=0 用于展示分页。
	ListHistory(sessionID string, limit, offset int) ([]*MessageRow, error)
	// ListHistoryTailPage 取会话最新的一页（按 seq 升序返回），并告知页外是否还有更旧的消息。
	// beforeSeq>0 时只往回取 seq<beforeSeq 的行。返回行数有硬天花板（<=limit），所以页边界**可以切在
	// 一轮中间**；轨迹轮次归属靠时间锚点兜住切开的那一页（handler.roundBaseAt）。limit<=0 退化为整段历史。
	ListHistoryTailPage(sessionID string, beforeSeq, limit int) ([]*MessageRow, bool, error)
	// LastUserSeq 该会话最后一条 user 消息的 seq，没有 user 行时为 0。
	// 热重连帧用它把窗口锚在「提问收尾」上，而不是先把在飞那轮的行读进页里再截掉。
	LastUserSeq(sessionID string) int
	// CountBySession 某会话消息条数（SELECT COUNT(*)）。
	CountBySession(sessionID string) int
	// CountContext 某会话「进入模型上下文」的消息条数（in_context=1）。
	// 仅 COUNT 不加载整表，供 ContextSize 拿条数时使用，避免为计数反序列化全部消息。
	CountContext(sessionID string) int
	// FoldOutOfContext 把这些消息行**软移出**模型上下文（in_context 1→0），返回真正改到的条数。
	//
	// 它是「手动压缩」唯一的落库动作，也是全仓第一条会改 messages 行的压缩写口 —— 边界很窄：
	// 只动 in_context 这一列、只按 session_id 圈定的行动，**绝不删行**（原文留在库里，
	// ListHistory 与聊天气泡照旧全量可见，需要时可整批置回 1）。自动压缩链路仍然不碰 messages，
	// 那条口径（每轮从原始行重组、只在内存里折一次）没有变。
	FoldOutOfContext(sessionID string, ids []string) (int, error)
	// ListOutOfContext 列出这个会话已被软移出上下文的行（in_context=0），按 seq 升序，带未截断原文。
	// 不设条数上限（理由见实现）；只要个数的场合走 CountOutOfContext。
	ListOutOfContext(sessionID string) ([]*MessageRow, error)
	// CountOutOfContext 某会话已移出上下文的行数（只 COUNT，供用量弹层那一行轮询）。
	CountOutOfContext(sessionID string) int
	// RestoreIntoContext 把这些行放回模型上下文（in_context 0→1），返回真正改到的条数。
	//
	// 它是 FoldOutOfContext 的**逆操作**，刻意不合成一个方法：那条 SQL 被围栏钉死只许赋值
	// in_context=0，而两者的幂等条件正好相反（=1 / =0）。空 ids 返回 0，不解释成「全部」。
	// 调用方改完必须同批重算读数——这一列变了，面板那个数就变了（见 agent 层 RestoreContextRows）。
	RestoreIntoContext(sessionID string, ids []string) (int, error)
	// ListInContextRows 列出这个会话当前在上下文里的行（in_context=1），轻列集，带未截断原文，
	// 按 seq 升序。服务「上下文消息管理」弹窗的清单与逐条编辑，不服务组装请求（那走 ListContext 整行）。
	ListInContextRows(sessionID string) ([]*MessageRow, error)
	// UpdateMessageContent 编辑某条**在上下文里**的消息原文并重算该行 tokens（调用方按统一口径算好传入）。
	// 范围按 (session_id, id, in_context=1) 三重圈定，改不到返回 0；同一次 Exec 内 best-effort
	// 同步 chat_events 展示副本。返回真正改到的行数。
	UpdateMessageContent(sessionID, id, content string, tokens int) (int64, error)
	// DeleteMessagesHard 彻底删除点名的那些**在上下文里**的消息行（真 DELETE，界面侧二次确认），
	// 同一次 Exec 内 best-effort 清掉各自的 chat_events 展示副本。返回真正删到的行数。
	// 单条走 []string{id}，不另开单条口子（多选删除只是把同一件事做 N 次）。
	DeleteMessagesHard(sessionID string, ids []string) (int, error)
	// ListByWorker 某 worker 全部会话的消息（跨会话历史）。
	ListByWorker(workerID string, limit int) ([]*MessageRow, error)
	// LastContentByWorker 某 worker 最近一条非空正文（只读 content 一列，供用量面板的预览格）。
	// 需要「一条预览」时不要退回去用 ListByWorker 拉整行。
	LastContentByWorker(workerID string) string
	ListChatLog(sessionID string) ([]*MessageRow, error)
	// ListChatLogByTasks 按 session + 多个 task 过滤的聊天记录，按 seq 升序。
	// 用于按任务链聚合（根任务原始请求 + 派生任务产出）。
	ListChatLogByTasks(sessionID string, taskIDs []string) ([]*MessageRow, error)
	// SetMessageSource 更新单条消息的来源与角色名，
	// 用于把外部渠道消息标注成真实来源（如 wechat + 客户昵称）。
	SetMessageSource(id, source, sourceName string)
	// ClearSession 清空某会话全部子数据，保留会话行本身。
	ClearSession(sessionID string)
	// SessionUploadFiles 收集某会话全部消息引用到的上传文件（/uploads/<name>）文件名，
	// 供清空会话时一并删除磁盘上的孤儿附件。
	SessionUploadFiles(sessionID string) []string
	// UploadFilesByTask 收集某任务关联消息引用到的上传文件（/uploads/<name>）文件名，
	// 供删除单条任务时一并删除磁盘上的孤儿附件。
	UploadFilesByTask(taskID string) []string
	// DeleteByTaskID 按 task_id 删除 messages 和 chat_events 中关联记录，返回 (messagesDeleted, chatLogDeleted)。
	DeleteByTaskID(taskID string) (int, int)
	// AppendRoundTrace 追加一条逐轮调用追踪记录（细粒度，始终记录）。
	AppendRoundTrace(t *RoundTrace)
	ListRoundTraces(sessionID, traceID, taskID string, limit int) ([]*RoundTrace, error)
	// ListRoundTracesByTasks 按 session + 任务链（多个 task_id）过滤逐轮追踪，按 seq 升序。
	// 用于任务行「明细」按 root_task_id 展开整链查看（根任务 + 派生子任务）。
	ListRoundTracesByTasks(sessionID, traceID string, taskIDs []string, limit int) ([]*RoundTrace, error)
	MaxRoundTraceSeq(sessionID string) int
	// ── 会话级「上下文用量」（messages_compactions，一行一个会话，供 /context-usage 面板）──
	//
	// UpsertContextUsage 覆盖写这一行的**读数**（window_tokens / est_before / threshold /
	// segments_json / truncated / updated_at）：
	// 无论有没有压，每次提交都写，所以面板打开时一次主键查询就拿到当前水位。
	// sent_tokens 不在这一组里：它是 provider 响应回来才知道的数，走 SetContextUsageSentTokens。
	// acted=false 时压缩那五列（compress_count / last_stage / est_after / before_json / after_json）
	// **一个都不动** —— 未动手的那次没有「压前 / 压后」可言，把这一格写坏就等于把
	// 「这个会话压过没有」这句实话覆盖掉。acted=true 时 compress_count 由 SQL 自增，
	// 不在读改写里算（否则并发提交会互相吞计数）。
	// 会话父行不存在时静默跳过（与其它子表同一 fail-open 口径）。
	UpsertContextUsage(u *ContextUsageRow, acted bool)
	// SetContextUsageSentTokens 回写真实 promptTokens（provider 响应回来后才知道的数）。
	// 它与 threshold 一起构成判据锚点，因此必须在**响应**侧单列一个写口，不能塞进提交时那次 upsert。
	SetContextUsageSentTokens(sessionID string, tokens int)
	// ClearContextUsageSentTokens 把 sent_tokens 归零：那一条读数已经不再描述当前上下文了。
	//
	// 只有一个调用方 —— 手动压缩。它把若干条消息移出上下文之后，上一轮那次真实发送量量的是
	// **压之前**的那份请求，继续挂在面板顶部就是把旧读数当新的卖（顶部百分比会停在 98.6% 不动）。
	// 归零之后面板如实显示「— · 尚无回传」，等下一次真提交由 provider 重新填回真数。
	//
	// 刻意不并进 SetContextUsageSentTokens：那个写口的 `tokens<=0 直接返回` 是有语义的
	// （provider 没报 usage 时不要拿 0 去覆盖上一轮的真数），把「归零」塞进同一个条件就互相抵消了。
	ClearContextUsageSentTokens(sessionID string)
	// GetContextUsage 读取会话级用量行，无记录时返回 nil（首轮还没提交过就是 nil）。
	GetContextUsage(sessionID string) *ContextUsageRow
	// UpdateLastAssistantContent 原地替换某会话最后一条 assistant 消息的内容（不新增行）。
	// 返回 true 表示找到并更新了；false 表示该会话无 assistant 消息，静默跳过。
	UpdateLastAssistantContent(sessionID, content string) bool
	// UpdateLastAssistantTrace 把本轮 agent loop 执行轨迹（JSON）挂到某会话最后一条 assistant 消息上。
	UpdateLastAssistantTrace(sessionID, traceJSON string) bool
	// UpdateLastAssistantRound 把本轮净改动清单 + 那一轮开工/收尾两张影子快照的 tree 哈希
	// 一次挂到最后一条 assistant 消息（三个值同一条 UPDATE，理由见实现）。
	UpdateLastAssistantRound(sessionID, filesJSON, fromTree, toTree string) bool
	// MessageSnap 按消息 id 取那一轮的两张影子快照，并回报它属于哪个会话；没记下来就 ok=false。
	MessageSnap(messageID string) (sessionID, fromTree, toTree string, ok bool)
	// ListRoundSnaps 一次取某会话全部「有回退原料」的轮次（messages 里 snap_from 非空的行），
	// 按 seq 升序。供任务级回退用：一个任务链的净变化 = 各轮清单的并集，基准 = 链里 seq 最小那轮的 snap_from。
	//
	// 为什么给整会话而不是按任务链过滤：任务列表要为**每一行**判「能不能回退」，按链查就是每行一次
	// 查询（N+1）；一次读全会话、在内存里按链分桶，列表和详情共用同一份读法。
	// 只返回 snap_from 非空的行 = 「这个会话一次快照都没成」时返回空切片，调用方据此什么都不显示。
	ListRoundSnaps(sessionID string) []RoundSnap

	// ── 执行轨迹行（chat_events 的 trace_node / trace_output / trace_edge）──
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

	// ── 上下文无损副仓（context_archives，防失忆 C1）──
	//
	// AppendArchive 落一份工具输出**原文**（未经截断）到副仓。会话父行不存在时静默跳过。
	// seq 由实现层在插入同一临界区内分配（MAX+1），调用方不传，避免并发重复 seq；
	// (session_id, seq) 已有唯一索引，撞号时实现层会重新取号重试，绝不静默丢行。
	// 返回后 r.Seq 是实际占用的号（没写成则为 0），调用方据此判断配额，不必再问一次库。
	AppendArchive(r *ContextArchiveRow)
	// ListArchive 读取某会话的副仓条目，按 seq 升序。limit<=0 表示不限。
	// 由「按需回捞整段历史」的工具调用；每轮注入那条路请用 ListArchiveAfter，别为增量读把整档搬出来。
	ListArchive(sessionID string, limit int) ([]*ContextArchiveRow, error)
	// ListArchiveAfter 只取 seq > sinceSeq 的条目（召回缓存的增量口；sinceSeq<=0 = 全档重建）。
	ListArchiveAfter(sessionID string, sinceSeq int) ([]*ContextArchiveRow, error)
	// ArchiveStat 副仓的 (最小 seq, 最大 seq, 行数) 三个读数；取不到时回错误、三个数全 0。分工：
	// (最大 seq, 行数) 判断「副仓动没动」——只看 seq 的话中间删掉的行会永远留在调用方缓存里；
	// minSeq 判断「动的是哪种形状」——掉的是头（配额淘汰，可以增量）还是中间（必须重建）。
	// 空会话返回 (0,0,0,nil)。三个数都只走 (session_id, seq) 索引，不碰 content。
	//
	// 为什么非回错误不可：(0,0,0) 是库里的一个合法状态（这个会话一条归档都没有），
	// 「读不出来」若也返回它，调用方那句「副仓一个字没动」的短路就会把故障当成没变化——
	// 那一轮整块 [召回记忆] 静默缺席。调用方拿到错误时有第三条路可走：缓存原样留着、本轮不动。
	ArchiveStat(sessionID string) (minSeq, maxSeq, count int, err error)
	// PruneArchiveBefore 淘汰该会话副仓 seq < cutSeq 的**连续头部**，返回删掉的行数（cutSeq<=1 不动手）。
	// 只能删连续头部：增量加载的判据靠 minSeq 认「头被清掉了」，跳过中间行会让它退化成每轮整档重读。
	PruneArchiveBefore(sessionID string, cutSeq int) (int, error)
	// DropArchiveSession 清掉该会话的**全部**副仓行，返回删掉的行数（空 sessionID 不动手）。
	// 这是「删除会话」那一侧唯一的副仓出口：会话是软删（父行留着）、默认会话 id 又是确定性的且会被
	// Ensure 复活，不清的话下一次聊天能召回「已删会话」的工具输出原文。
	// 它**不**等于 ClearSession——那支连 messages / 用量行一起清，是「原地清空会话」的口径。
	DropArchiveSession(sessionID string) (int, error)

	// ── 压缩审计（context_compactions）──
	//
	// AppendCompaction 落一次压缩的前后现场（target=history 压会话 / target=input 压节点数据）。
	// 会话父行不存在时静默跳过；任何 DB 故障都不得打断压缩主流程（与 AppendArchive 同 fail-open 口径）。
	AppendCompaction(r *ContextCompactionRow)
	// ListCompactions 列出一个会话压过哪几次（新→旧，上限 100 次），带每一次的前后读数、
	// 走到的阶梯层级与**这一次移出了哪几行**（FoldedIDsJSON）。
	//
	// 返回的行刻意不填 BeforeJSON/AfterJSON：那两列单行可达 2 MiB，列表界面一格都不显示它们，
	// 体积读 len_before/len_after。要读那两份现场，另开一条按 id 取单行的路，别把列表改成全量。
	ListCompactions(sessionID string, limit int) ([]*ContextCompactionRow, error)
	// CountCompactions 某会话落过几条压缩审计（只 COUNT）。
	// 用量弹层判断「要不要露出压缩记录这个入口」用它：压过很多次而当前一条都没移出的会话，
	// 只看已移出的条数会摸不到入口。
	CountCompactions(sessionID string) int
}
