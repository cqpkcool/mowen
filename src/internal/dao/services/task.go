package services

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 任务状态常量。
const (
	TaskPending   = "pending"
	TaskRunning   = "running"
	TaskDone      = "done"
	TaskCancelled = "cancelled"
	// TaskFailed 异常结束（模型调用失败 / 节点错误等非用户停止、非正常完成）。
	// 与 done 严格区分：失败任务不被 stopped 覆写。
	TaskFailed = "failed"
)

// TaskRow 持久化任务记录（会话消息提交的「任务表」实体）。
//
// 提交即落库为一条 pending 任务，调度器按 seq / created_at 顺序 claim 为 running 并消费；
// 消费完成置 done。进程重启时 pending / running 任务可扫描续跑，避免提交丢失。
type TaskRow struct {
	ID         string `json:"id"`
	WorkerID   string `json:"workerId"`
	SessionID  string `json:"sessionId"`
	UserText   string `json:"userText"`
	ImagesJS   string `json:"imagesJson"` // 随消息上传的图片引用（JSONArray 字符串）
	// AttachmentsJS 随消息上传的通用文件附件（JSONArray 字符串，元素含 url/name/kind/content）。
	// 与 ImagesJS 分开两列而不是塞一起：图片走视觉通道、文件走正文折叠，两条配送路线不同。
	AttachmentsJS string `json:"attachmentsJson"`
	Mode          string `json:"mode"` // agent / ask / plan
	Status     string `json:"status"`     // pending / running / done / failed / cancelled / stopped
	Seq        int    `json:"seq"`
	CreatedAt  int64  `json:"createdAt"`
	StartedAt  int64  `json:"startedAt"`
	FinishedAt int64  `json:"finishedAt"`
	// UserMsgID runOne 已落库的用户消息 id（重启续跑时据此免重插）；空串=尚未落库。
	UserMsgID string `json:"userMsgId"`
	// ParentTaskID 任务链父任务 id；根任务（用户原始提交）为空串。派生任务（如回退后续跑）
	// 是独立子任务，parent 指向上一轮任务。
	ParentTaskID string `json:"parentTaskId"`
	// RootTaskID 本条任务链的根任务 id（用户原始提交），冗余列。
	// 有了它，「查整条链」只需一次 WHERE root_task_id=? 排序，不必沿 parent_task_id 层层回溯（需求 8.7）。
	// 根任务自身的 root_task_id = 自身 id。
	RootTaskID string `json:"rootTaskId"`
	// Source 任务来源：user=用户原始提交（派生任务目前同样由用户发起）。
	Source string `json:"source"`
	// SourceName 本环发起者的角色名：user 恒为「我」。空串仅见于历史数据。
	SourceName string `json:"sourceName"`
}

// ToJSON 对外 JSON。
//
// **不带 AttachmentsJS**：那一列可能装着整份附件正文（PDF 转出来可到 5 万字），
// 而任务列表是每点一次会话就拉一遍的。它唯一的读者是 RequestFromTask（读字段，不走 JSON）。
func (t *TaskRow) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", t.ID)
	o.Put("workerId", t.WorkerID)
	o.Put("sessionId", t.SessionID)
	o.Put("userText", t.UserText)
	o.Put("imagesJson", t.ImagesJS)
	o.Put("mode", t.Mode)
	o.Put("status", t.Status)
	o.Put("seq", t.Seq)
	o.Put("createdAt", t.CreatedAt)
	o.Put("startedAt", t.StartedAt)
	o.Put("finishedAt", t.FinishedAt)
	o.Put("userMsgId", t.UserMsgID)
	o.Put("parentTaskId", t.ParentTaskID)
	o.Put("rootTaskId", t.RootTaskID)
	o.Put("source", t.Source)
	o.Put("sourceName", t.SourceName)
	return o
}

// ITaskDao 任务表持久化接口：会话消息提交的「任务表」存储。
//
// 单一真相来源（取代原内存 Inbox 队列）：提交即写 pending，调度器按序 claim 为 running 消费，
// 消费完置 done。进程重启后扫描 pending / running 续跑。
type ITaskDao interface {
	// Insert 提交即持久化一条待处理任务（status=pending），返回任务 id。
	//
	// imagesJSON 与 attachmentsJSON 都是落库的「随这条消息上传的东西」：附件**必须**跟着存，
	// 因为任务被 claim 之后请求是由这一行重建的（RequestFromTask）——只存图片的话，
	// 排队/流式那条路上用户传的文件到不了模型，模型看到的就是一句没有任何附件的提问。
	Insert(workerID, sessionID, userText, imagesJSON, attachmentsJSON, mode string) string
	// InsertChild 新建一条「派生任务」（status=pending），parentTaskID 指向父任务、
	// source/sourceName 为发起者身份（空串回落 user /「我」）。绝不覆写原任务行。返回任务 id。
	InsertChild(workerID, sessionID, userText, imagesJSON, attachmentsJSON, mode, parentTaskID, source, sourceName string) string
	// ParentTaskID 读取某任务的父任务 id（空串=根任务）。
	ParentTaskID(id string) string
	// RootTaskID 读取某任务所在链的根任务 id（空串=历史数据，未回填）。
	RootTaskID(id string) string
	// ChainFromRoot 从当前任务向上回溯到根任务，返回 [根任务 … 当前任务] 的完整链（含两端）。
	ChainFromRoot(taskID string) []string
	// ListChain 按根任务 id 一次取出整条链的任务 id（按 seq 升序，含根任务与当前任务）。
	// 依赖 tasks.root_task_id 冗余列（需求 8.7：一次查全链，不再层层回溯）。
	ListChain(rootTaskID string) []string
	// ClaimOldest 原子取出某会话最早一条 pending 任务并置为 running；无则返回 nil。
	// 顺序：seq ASC, created_at ASC, id ASC。整个取+置位在 DB 串行锁内完成。
	ClaimOldest(workerID, sessionID string) *TaskRow
	// MarkDone 置任务为完成。
	MarkDone(id string)
	// MarkUserPersisted 记录本任务已落库的用户消息 id（runOne 落库后置位）。
	MarkUserPersisted(id, msgID string)
	// UserMsgID 读取本任务已落库的用户消息 id（空串=尚未落库）。
	UserMsgID(id string) string
	// MarkCancelled 置任务为已取消（失败 / 停止清队列用）。
	MarkCancelled(id string)
	// CancelPending 取消某会话所有 pending（停止按钮清队列）。
	CancelPending(workerID, sessionID string)
	// MarkStoppedBySession 把该会话「未完成且非异常结束」的任务置为 stopped。
	MarkStoppedBySession(workerID, sessionID string)
	// MarkStoppedByID 单条任务置为 stopped（运行循环取消时精确置位）。
	MarkStoppedByID(id string)
	// MarkFailed 单条任务置为 failed（异常结束：模型调用失败 / 节点错误等）。
	// 不覆写已终态（done/cancelled/failed/stopped）的任务。
	MarkFailed(id string)
	// DeleteBySession 物理删除某会话的全部任务记录（不论状态）。
	DeleteBySession(workerID, sessionID string)
	// SessionUploadFiles 收集某会话全部任务引用到的上传文件（/uploads/<name>）文件名，
	// 供清空会话时一并删除磁盘上的孤儿附件。
	SessionUploadFiles(workerID, sessionID string) []string
	// UploadFiles 收集单条任务自身 attachments_json 引用到的上传文件（/uploads/<name>）文件名，
	// 供删除单条任务时一并删除磁盘上的孤儿附件。
	UploadFiles(taskID string) []string
	// DeleteByWorker 物理删除某 worker 的全部任务记录（不论状态）。
	DeleteByWorker(workerID string)
	// TaskIDsWithOutput 返回某会话中「已产生实际产出」的任务 id 集合
	// （有 assistant 回复消息，或有任意 chat_events 行）。
	// 用途：发送前的清理只允许删「空壳任务」，避免把真实对话连同会话上下文一起删掉。
	// 返回 nil 表示「这次读不出来」（区别于真·无产出的空 map）：调用方必须据此不下发判据，
	// 不能把读失败读成「所有任务都没有产出」。
	TaskIDsWithOutput(sessionID string) map[string]bool
	// DeleteByID 物理删除单条任务及其关联数据（messages + chat_events）。
	// 返回 (taskDeleted, messagesDeleted, chatLogDeleted)。
	DeleteByID(id string) (int, int, int)
	// PendingCount 该会话当前 pending 数（排队上限判断）。
	PendingCount(workerID, sessionID string) int
	// ListPending 该 worker 下所有 pending 任务（前端待处理队列展示），按序。
	ListPending(workerID string) []*TaskRow
	// ListRunning 该 worker 下所有正在运行（status='running'）的任务，按序。
	ListRunning(workerID string) []*TaskRow
	// ListBySession 某会话全部任务（按 seq 升序，含所有状态）。
	ListBySession(workerID, sessionID string) []*TaskRow
	// FindByID 按 id 查找任务，不存在返回 nil（数据库异常返回 error）。
	FindByID(id string) (*TaskRow, error)
	// ListInterrupted 重启恢复：返回所有 status IN (pending, running) 的任务。
	ListInterrupted() []*TaskRow
	// ResetRunningToPending 重启恢复：把残留 running 重置为 pending。
	ResetRunningToPending()
}
