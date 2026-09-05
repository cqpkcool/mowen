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
// 并发调用。早期版本把 taskID 当普通字段裸读写，多个会话并发执行时会互相覆盖，
// 出现「A 会话的消息被归到 B 的 task 上」的串号，同时触发 data race。
type SqliteMemoryStore struct {
	conversationDao daosvc.IConversationDao
	sessionDao      daosvc.IWorkerSessionDao

	mu     sync.RWMutex
	taskID string         // 当前任务 id（由 runOne 在执行前设置）
	counts map[string]int // sessionID → 已落库消息数（增量计数，避免每条消息一次 COUNT）
}

// NewSqliteMemoryStore 构造。
func NewSqliteMemoryStore(cd daosvc.IConversationDao, sd daosvc.IWorkerSessionDao) *SqliteMemoryStore {
	return &SqliteMemoryStore{conversationDao: cd, sessionDao: sd, counts: map[string]int{}}
}

var _ services.MemoryStore = (*SqliteMemoryStore)(nil)

// LoadContext 读取进入模型上下文的历史消息（按 seq 升序）。
// 始终全量加载：下游 buildmessage 的 head-protect 需保留最旧消息，加 LIMIT 会破坏该语义，故 limit=0。
func (s *SqliteMemoryStore) LoadContext(sessionID string) []model.ChatMessage {
	out := make([]model.ChatMessage, 0)
	rows, _ := s.conversationDao.ListContext(sessionID, 0, 0)
	for _, r := range rows {
		out = append(out, toMessage(r))
	}
	return out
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

// AppendUser 落库用户消息，返回该消息的行 id。
func (s *SqliteMemoryStore) AppendUser(sessionID, content string, images []model.ImageRef, attachments []jsonx.Object) string {
	r := base(sessionID, model.RoleUser)
	r.Content = content
	r.Images = imagesToJSON(images)
	r.Attachments = attachmentsToJSON(attachments)
	if r.ID == "" {
		r.ID = common.IDMessage()
	}
	s.persist(r)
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
func (s *SqliteMemoryStore) Clear(sessionID string) {
	s.conversationDao.ClearSession(sessionID)
	s.mu.Lock()
	delete(s.counts, sessionID)
	s.mu.Unlock()
	if err := s.sessionDao.Touch(sessionID, 0); err != nil {
		memLog.Warn("Clear 后更新会话时间失败 session=" + sessionID + ": " + err.Error())
	}
}

// SetTaskID 设置当前任务 id。
func (s *SqliteMemoryStore) SetTaskID(taskID string) {
	s.mu.Lock()
	s.taskID = taskID
	s.mu.Unlock()
}

// CurrentTaskID 返回当前任务 id。
func (s *SqliteMemoryStore) CurrentTaskID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.taskID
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

func (s *SqliteMemoryStore) persist(r *daosvc.MessageRow) {
	s.mu.RLock()
	r.TaskID = s.taskID
	s.mu.RUnlock()
	s.conversationDao.AppendMessage(r)
	s.conversationDao.AppendChatLog(r.SessionID, r.TaskID, r.Role, r.Content, "", r.Seq)
	// nextCount 用增量计数替代「每条消息一次全表 COUNT」的 N+1（一轮对话上百条消息即上百次 COUNT）。
	// Touch 的失败原先被 `_ =` 静默吞掉，会话 updated_at 更新失败完全不可见，这里补上日志。
	if err := s.sessionDao.Touch(r.SessionID, s.nextCount(r.SessionID)); err != nil {
		memLog.Warn("更新会话时间失败 session=" + r.SessionID + ": " + err.Error())
	}
}

// nextCount 返回该会话落库后的消息总数（首次调用查库建立基线，之后走内存增量）。
func (s *SqliteMemoryStore) nextCount(sessionID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.counts == nil {
		s.counts = map[string]int{}
	}
	if n, ok := s.counts[sessionID]; ok {
		n++
		s.counts[sessionID] = n
		return n
	}
	n := s.conversationDao.CountBySession(sessionID)
	s.counts[sessionID] = n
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
