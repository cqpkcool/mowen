// Package impl 记忆层实现：以 SQLite 会话子表为后端。
package impl

import (
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/memory/services"
)

// memLog 包级日志。
var memLog = common.LogOf("SqliteMemoryStore")

// SqliteMemoryStore 记忆层实现：以 SQLite 会话子表为后端。
//
// 并发契约：本类是**进程级单例**（cmd/server/main.go 只建一个），会被多个 drain goroutine
// 并发调用。闸门只到 worker 一级（同 worker 串行、跨 worker 并发），所以所有按会话的状态
// （任务登记 taskIDs、增量计数 counts）都必须是 map[string]X 而不是裸字段 ——
// 单一字段在两会话并发时会互相覆盖，出现「A 会话的消息被归到 B 的 task 上」的串号，同时触发 data race。
type SqliteMemoryStore struct {
	conversationDao daosvc.IConversationDao
	sessionDao      daosvc.IWorkerSessionDao

	mu      sync.RWMutex
	coldMu  sync.Mutex        // 只串行化「冷启动那一次 COUNT」，见 nextCount
	taskIDs map[string]string // sessionID → 该会话当前任务 id（空 = 未登记，见 SetTaskID）
	counts  map[string]int    // sessionID → 已落库消息数（增量计数，避免每条消息一次 COUNT）
}

// NewSqliteMemoryStore 构造。
func NewSqliteMemoryStore(cd daosvc.IConversationDao, sd daosvc.IWorkerSessionDao) *SqliteMemoryStore {
	return &SqliteMemoryStore{conversationDao: cd, sessionDao: sd, taskIDs: map[string]string{}, counts: map[string]int{}}
}

var _ services.MemoryStore = (*SqliteMemoryStore)(nil)

// LoadContext 读取进入模型上下文的历史消息（按 seq 升序）。
// 始终全量加载：下游 buildmessage 的 head-protect 需保留最旧消息，加 LIMIT 会破坏该语义，故 limit=0。
func (s *SqliteMemoryStore) LoadContext(sessionID string) []model.ChatMessage {
	out, _ := s.LoadContextRows(sessionID)
	return out
}

// LoadContextRows 一次读取同时带出行 id：两个出口共用这一条查询，不存在「消息列表与 id 列表
// 来自两次读、长度恰好相等」这种需要竞争的假设。
func (s *SqliteMemoryStore) LoadContextRows(sessionID string) ([]model.ChatMessage, []string) {
	out := make([]model.ChatMessage, 0)
	ids := make([]string, 0)
	rows, _ := s.conversationDao.ListContext(sessionID, 0, 0)
	for _, r := range rows {
		out = append(out, toMessage(r))
		ids = append(ids, r.ID)
	}
	return out, ids
}

// LoadChatLog 展示用完整聊天记录（含 notice）。
func (s *SqliteMemoryStore) LoadChatLog(sessionID string) []model.ChatMessage {
	out := make([]model.ChatMessage, 0)
	rows, _ := s.conversationDao.ListHistory(sessionID, 0, 0)
	for _, r := range rows {
		out = append(out, toMessage(r))
	}
	return out
}

// AppendUser 落库用户消息，返回该消息的行 id；**写失败返回空串**。
//
// 空串这个语义是上游唯一的落库读数：chat_session_manager.runOne 与 web/handler.persistSyncUserMessage
// 都据它置 UserPersisted（「已落库 ⇒ model 节点不再注入任务文本」）。这里若回一个自己生成的 id，
// 上游就把「没写进去」读成「写好了」，于是本轮提问既不在库里、也不会被补回上下文 —— 整句静默消失。
// （会话侧的兜底判据已改成按正文核，见 agent/impl.historyCarriesUserTurn；两条一起才闭合。）
func (s *SqliteMemoryStore) AppendUser(sessionID, content string, images []model.ImageRef, attachments []jsonx.Object) string {
	r := base(sessionID, model.RoleUser)
	r.Content = content
	r.Images = imagesToJSON(images)
	r.Attachments = attachmentsToJSON(attachments)
	if r.ID == "" {
		r.ID = common.IDMessage()
	}
	if err := s.persist(r); err != nil {
		return ""
	}
	return r.ID
}

// AppendAssistant 落库 assistant 回复；含 reasoning 与 tool_calls，供 thinking 模式回传。
func (s *SqliteMemoryStore) AppendAssistant(sessionID string, resp *model.ChatResponse) {
	r := base(sessionID, model.RoleAssistant)
	r.Content = resp.Content
	r.Reasoning = resp.Reasoning
	r.Tokens = resp.CompletionTokens
	if resp.HasToolCalls() {
		arr := jsonx.NewArray()
		for _, c := range resp.ToolCalls {
			arr.Add(c.ToJSON())
		}
		r.ToolCalls = arr.JSON()
	}
	s.persist(r)
}

// AppendTool 落库工具结果消息。
func (s *SqliteMemoryStore) AppendTool(sessionID, toolCallID, toolName, content string) {
	r := base(sessionID, model.RoleTool)
	r.ToolCallID = toolCallID
	r.Name = toolName
	r.Content = content
	s.persist(r)
}

// AppendNotice 仅展示、不进模型上下文的系统提示。
func (s *SqliteMemoryStore) AppendNotice(sessionID, content string) {
	r := base(sessionID, model.RoleNotice)
	r.Content = content
	// notice 只用于展示：不进模型上下文
	r.InContext = false
	s.persist(r)
}

// AppendError 仅展示、不进模型上下文的异常终止信息（模型调用失败 / 上下文准备失败等）。
// 落库为 role=error，前端以 .tmsg.error 红色气泡呈现，且随 history 重建持久可见。
func (s *SqliteMemoryStore) AppendError(sessionID, content string) {
	r := base(sessionID, model.RoleError)
	r.Content = content
	r.InContext = false // 与 notice 一致：不进模型上下文
	s.persist(r)
}

// Clear 清空会话的全部消息与追踪，保留会话本身。
// 两个 map 都要按会话回收：counts 留着会让新消息的 message_count 从一个不存在的基线往上加，
// taskIDs 留着则指向一批已被删掉的行。
func (s *SqliteMemoryStore) Clear(sessionID string) {
	s.conversationDao.ClearSession(sessionID)
	s.mu.Lock()
	delete(s.counts, sessionID)
	delete(s.taskIDs, sessionID)
	s.mu.Unlock()
	if err := s.sessionDao.Touch(sessionID, 0); err != nil {
		memLog.Warn("Clear 后更新会话时间失败 session=" + sessionID + ": " + err.Error())
	}
}

// SetTaskID 登记该会话当前任务 id；taskID 为空串表示撤销登记。
func (s *SqliteMemoryStore) SetTaskID(sessionID, taskID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taskIDs == nil {
		s.taskIDs = map[string]string{}
	}
	if taskID == "" {
		delete(s.taskIDs, sessionID) // 真删而不是置空串：留在表里就是个无人读的键
		return
	}
	s.taskIDs[sessionID] = taskID
}

// TaskIDFor 返回该会话当前登记的任务 id；未登记为空串。
func (s *SqliteMemoryStore) TaskIDFor(sessionID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.taskIDs[sessionID]
}

// ContextSize 当前上下文消息条数（仅 in_context=1）。
//
// 改用 CountContext 的 COUNT 查询，避免为拿条数而全量加载并反序列化整段会话消息
// （此前 ListContext + len 在长会话下无意义地拉满内存；本文件已用 nextCount 消除同类 N+1，这里补齐）。
func (s *SqliteMemoryStore) ContextSize(sessionID string) int {
	return s.conversationDao.CountContext(sessionID)
}

// UpdateLastAssistantContent 原地替换该会话最后一条 assistant 消息的内容（反思接力专用）。
func (s *SqliteMemoryStore) UpdateLastAssistantContent(sessionID, content string) {
	s.conversationDao.UpdateLastAssistantContent(sessionID, content)
}

// ------------------------------------------------------------ 内部

func base(sessionID, role string) *daosvc.MessageRow {
	r := &daosvc.MessageRow{}
	r.SessionID = sessionID
	r.Role = role
	r.InContext = true // 对齐 Java MessageRow.inContext=true 默认
	r.CreatedAt = time.Now().UnixMilli()
	return r
}

// persist 落一条消息，并把 DAO 的错误**原样回传**给调用方。
//
// 回传不是形式主义：AppendUser 的返回值是上游判断「本轮这句已落库」的唯一读数（其余三条写没有这类读者，
// 它们继续忽略返回值）。日志仍只补 DAO 无法定性的那一条 —— 会话已不存在。
func (s *SqliteMemoryStore) persist(r *daosvc.MessageRow) error {
	r.TaskID = s.TaskIDFor(r.SessionID)
	// nextCount 必须在事务**之前**取：它给的是「本条落库后」的总数（无基线时查库再 +1）。
	// 事务里不能再回查库 —— 单连接 + 同一把 ds.mu，重入即自锁。
	// 故障类错误不在这里重复记（DAO 层已记 Error，且带 session/role），这里只补
	// DAO 无法定性的那条：会话已不存在 ⇒ 跳过。
	err := s.conversationDao.AppendMessageTx(r, s.nextCount(r.SessionID))
	if common.ErrCode(err) == common.CodeNotFound {
		memLog.Warn("跳过消息落库：会话不存在 session=" + r.SessionID)
	}
	return err
}

// nextCount 返回该会话「本条消息落库后」的消息总数（增量计数替代「每条消息一次全表 COUNT」的 N+1）。
//
// 调用时机变了：三条写打包进一次事务后，本方法必须在**事务之前**调用（事务内不能回查库）。
// 所以无基线分支要 +1 —— 原先它是在消息已落库之后查的，天然含本条；现在含本条得自己补。
// 有基线分支不变：内存增量本来就多算这一条。
//
// 冷启动那一次 COUNT **不能抱着 s.mu**：本类是进程级单例，而 CountBySession 是一次 SQLite 读，
// 要排单连接的 ds.mu（最长 busy_timeout 8 秒）。锁跨过去，别的会话的 SetTaskID/TaskIDFor 就跟着
// 一起 Freeze 几秒 —— 症状出现在**另一条**会话上，最难归因的就是这种。
// 串行化改由 coldMu 承担：同会话并发冷启动仍只探一次库（否则两条并发写各算一次基线，
// message_count 会少算一条，那是 §3.4 认过的老口径，不该由这条新引回来），别的会话不受影响。
func (s *SqliteMemoryStore) nextCount(sessionID string) int {
	s.mu.Lock()
	if n, ok := s.counts[sessionID]; ok {
		n++
		s.counts[sessionID] = n
		s.mu.Unlock()
		return n
	}
	s.mu.Unlock()

	s.coldMu.Lock()
	defer s.coldMu.Unlock()

	s.mu.Lock()
	// 双检：探库要排队，等我们拿到 coldMu 时，同一会话可能已经由别人建好基线了。
	if n, ok := s.counts[sessionID]; ok {
		n++
		s.counts[sessionID] = n
		s.mu.Unlock()
		return n
	}
	s.mu.Unlock()

	// 这一次 COUNT **不在任何锁里**：抱着 s.mu 等 SQLite 排队，等于让别的会话跟着 Freeze。
	// 同会话的并发已被 coldMu 串行掉，所以探到的基线不会在半路被别人改写。
	n := s.conversationDao.CountBySession(sessionID) + 1

	s.mu.Lock()
	if s.counts == nil {
		s.counts = map[string]int{}
	}
	s.counts[sessionID] = n // 必须写回：不写就把「每条一次 COUNT」的优化退回去（见上面注释）
	s.mu.Unlock()
	return n
}

func toMessage(r *daosvc.MessageRow) model.ChatMessage {
	m := model.NewChatMessage(r.Role, r.Content)
	m.ToolCallID = r.ToolCallID
	m.Name = r.Name
	m.Reasoning = r.Reasoning
	m.CreatedAt = r.CreatedAt
	for _, o := range r.ToolCallsJSON().Objects() {
		m.ToolCalls = append(m.ToolCalls, model.ToolCallFromJSON(o))
	}
	for _, o := range r.ImagesJSON().Objects() {
		m.Images = append(m.Images, model.ImageRefFromJSON(o))
	}
	for _, o := range r.AttachmentsJSON().Objects() {
		m.Attachments = append(m.Attachments, o)
	}
	return m
}

func imagesToJSON(images []model.ImageRef) string {
	if len(images) == 0 {
		return "[]"
	}
	arr := jsonx.NewArray()
	for _, im := range images {
		arr.Add(im.ToJSON())
	}
	if len(arr) == 0 {
		return "[]"
	}
	return arr.JSON()
}

// attachmentsToJSON 将通用文件附件数组序列化为 JSON 字符串（空数组返回 "[]"）。
func attachmentsToJSON(attachments []jsonx.Object) string {
	if len(attachments) == 0 {
		return "[]"
	}
	arr := jsonx.NewArray()
	for _, att := range attachments {
		if att != nil {
			arr.Add(att)
		}
	}
	if len(arr) == 0 {
		return "[]"
	}
	return arr.JSON()
}
