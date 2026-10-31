package impl

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// taskLog 任务表日志（项目统一走 common.LogOf，不用标准 log）。
var taskLog = common.LogOf("TaskStore")

const taskCols = "id,worker_id,session_id,user_text,images_json,attachments_json,mode,status,seq,created_at,started_at,ended_at,user_msg_id,parent_task_id,root_task_id,source,source_name"

// sourceNameUser 用户（真实使用者）提交时的角色名（需求 8.2：source=user 记「我」）。
const sourceNameUser = "我"

// deleteBatchSize 批量删除时单条 SQL 携带的 id 数量上限（SQLite 默认变量数 999，留足余量）。
const deleteBatchSize = 200

// TaskStore 任务表持久化实现（SQLite 单写者，复用 DataStore 的串行锁）。
type TaskStore struct {
	ds *DataStore
}

var _ services.ITaskDao = (*TaskStore)(nil)

// NewTaskStore 构造。
func NewTaskStore(ds *DataStore) *TaskStore { return &TaskStore{ds: ds} }

// Insert 提交即持久化一条待处理任务（status=pending），返回任务 id。
// 默认 source='user'、角色名「我」、parent_task_id=”（根任务，root_task_id=自身 id）。
func (d *TaskStore) Insert(workerID, sessionID, userText, imagesJSON, attachmentsJSON, mode string) string {
	return d.insertTask(workerID, sessionID, userText, imagesJSON, attachmentsJSON, mode, "", "user", sourceNameUser)
}

// InsertChild 新建一条「派生任务」（status=pending），parentTaskID 指向父任务、
// source/sourceName 为发起者身份（空串回落 user /「我」）。绝不覆写原任务行。
func (d *TaskStore) InsertChild(workerID, sessionID, userText, imagesJSON, attachmentsJSON, mode, parentTaskID, source, sourceName string) string {
	if parentTaskID == "" {
		// 防御：无父任务不应走子任务路径，退化为普通根任务插入。
		taskLog.Warn("InsertChild 调用但 parentTaskID 为空，退化为根任务插入")
		return d.Insert(workerID, sessionID, userText, imagesJSON, attachmentsJSON, mode)
	}
	src := source
	if src == "" {
		src = "user"
	}
	name := sourceName
	if name == "" {
		name = sourceNameUser
	}
	return d.insertTask(workerID, sessionID, userText, imagesJSON, attachmentsJSON, mode, parentTaskID, src, name)
}

// insertTask 底层插入：在「同一次 ds.Exec」内算 seq、解析 root 并插入，保证并发顺序正确。
//
// root_task_id 计算规则（需求 8.2/8.7）：
//   - 无父任务（用户原始提交）→ root = 自身 id，本任务即链头；
//   - 有父任务 → root = 父任务的 root_task_id；父任务缺失或其 root 为空（历史数据）时回退为父任务 id。
//
// 「读父 root → 算 seq → INSERT」三步必须落在同一次 ds.Exec 内：ds.mu 只保单个 Exec 原子，
// 拆成多次 Exec 会让并发提交算出相同 seq，任务执行顺序错乱（历史 bug，见 seq 注释）。
func (d *TaskStore) insertTask(workerID, sessionID, userText, imagesJSON, attachmentsJSON, mode, parentTaskID, source, sourceName string) string {
	id := common.IDOf("task")
	now := time.Now().UnixMilli()
	img := imagesJSON
	if img == "" {
		img = "[]"
	}
	atts := attachmentsJSON
	if atts == "" {
		atts = "[]"
	}
	m := mode
	if m == "" {
		m = "agent"
	}
	src := source
	if src == "" {
		src = "user"
	}
	name := sourceName
	if name == "" && src == "user" {
		name = sourceNameUser
	}
	parent := parentTaskID
	seq := 0
	root := ""
	if err := d.ds.Exec(func(db *sql.DB) error {
		if err := db.QueryRow(
			"SELECT COALESCE(MAX(seq),0) FROM tasks WHERE worker_id=? AND session_id=?",
			workerID, sessionID).Scan(&seq); err != nil {
			return fmt.Errorf("读取任务最大 seq 失败: %w", err)
		}
		seq++
		root = id
		if parent != "" {
			var parentRoot string
			// 父任务可能已被删除（ErrNoRows）或为历史数据（root 空串）：两种都退化为「父任务自身即根」。
			if err := db.QueryRow(
				"SELECT root_task_id FROM tasks WHERE id=?", parent).Scan(&parentRoot); err == nil && parentRoot != "" {
				root = parentRoot
			} else {
				root = parent
			}
		}
		if _, e := db.Exec(
			"INSERT INTO tasks("+taskCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			id, workerID, sessionID, orEmpty(userText), img, atts, m, services.TaskPending,
			seq, now, int64(0), int64(0), "", parent, root, src, name); e != nil {
			return e
		}
		return nil
	}); err != nil {
		taskLog.Error("任务落库失败 worker=" + workerID + " session=" + sessionID + ": " + err.Error())
		return ""
	}
	return id
}

// ClaimOldest 原子取出某会话最早一条 pending 任务并置为 running；无则返回 nil。
func (d *TaskStore) ClaimOldest(workerID, sessionID string) *services.TaskRow {
	var result *services.TaskRow
	// claim 失败（含 running 翻转那一步写不进去）必须出声：静默 nil 与「无 pending」不可分，
	// drain 会判定本批结束、交还归属，任务却永远停在 pending/running 的半途状态。
	if err := d.ds.Exec(func(db *sql.DB) error {
		var id string
		row := db.QueryRow(
			"SELECT id FROM tasks WHERE worker_id=? AND session_id=? AND status='pending' "+
				"ORDER BY seq ASC, created_at ASC, id ASC LIMIT 1", workerID, sessionID)
		if err := row.Scan(&id); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return err
		}
		now := time.Now().UnixMilli()
		if _, e := db.Exec(
			"UPDATE tasks SET status='running', started_at=? WHERE id=? AND status='pending'", now, id); e != nil {
			return e
		}
		t, e := selectTaskByID(db, id)
		if e != nil {
			return e
		}
		result = t
		return nil
	}); err != nil {
		taskLog.Error("任务 claim 失败 worker=" + workerID + " session=" + sessionID + ": " + err.Error())
	}
	return result
}

// MarkDone 置任务为完成。
func (d *TaskStore) MarkDone(id string) { d.setStatus(id, services.TaskDone) }

// MarkCancelled 置任务为已取消。
func (d *TaskStore) MarkCancelled(id string) { d.setStatus(id, services.TaskCancelled) }

// Reopen 已被移除：续跑不再「覆写原任务行」，改为 InsertChild 新建派生任务（parent_task_id），
// 保证用户原始任务（根任务）永不被后续轮次覆盖。

// write 写路径统一收口：Exec 的错误必须当场进日志。
// 任务状态写失败是**有后续后果**的静默 —— 终态没落库的任务会以 running 留在表里，
// 下次启动被 ResumeAll 当「被打断的任务」重放，用户看到同一句话又跑一遍。
// （旧实现一律「下划线丢弃 Exec 返回值」，与 DeleteByID 整改前同一个毛病：失败与无操作不可分。）
func (d *TaskStore) write(op string, fn func(*sql.DB) error) {
	if err := d.ds.Exec(fn); err != nil {
		taskLog.Error("任务写库失败 op=" + op + ": " + err.Error())
	}
}

func (d *TaskStore) setStatus(id, status string) {
	d.write("setStatus:"+status, func(db *sql.DB) error {
		_, e := db.Exec("UPDATE tasks SET status=?, ended_at=? WHERE id=?",
			status, time.Now().UnixMilli(), id)
		return e
	})
}

// MarkUserPersisted 记录本任务已落库的用户消息 id（runOne 落库后置位）。
func (d *TaskStore) MarkUserPersisted(id, msgID string) {
	d.write("MarkUserPersisted", func(db *sql.DB) error {
		_, e := db.Exec("UPDATE tasks SET user_msg_id=? WHERE id=?", msgID, id)
		return e
	})
}

// UserMsgID 读取本任务已落库的用户消息 id（空串=尚未落库）。
func (d *TaskStore) UserMsgID(id string) string {
	var v string
	// 读失败也要出声：这个值是「用户消息是否已落库」的幂等判据，
	// 静默返回空串会让 runOne 对同一任务重插一条用户消息（历史里出现两句同样的话）。
	if err := d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT user_msg_id FROM tasks WHERE id=?", id).Scan(&v)
	}); err != nil {
		taskLog.Error("UserMsgID 查询失败 task=" + id + ": " + err.Error())
	}
	return v
}

// CancelPending 取消某会话所有 pending（停止按钮清队列）。
func (d *TaskStore) CancelPending(workerID, sessionID string) {
	d.write("CancelPending", func(db *sql.DB) error {
		_, e := db.Exec(
			"UPDATE tasks SET status='cancelled', ended_at=? "+
				"WHERE worker_id=? AND session_id=? AND status='pending'",
			time.Now().UnixMilli(), workerID, sessionID)
		return e
	})
}

// MarkStoppedBySession 把该会话「未完成且非异常结束」的任务置为 stopped。
// failed（异常结束）保持原状，不被 stopped 覆写。
func (d *TaskStore) MarkStoppedBySession(workerID, sessionID string) {
	d.write("MarkStoppedBySession", func(db *sql.DB) error {
		_, e := db.Exec(
			"UPDATE tasks SET status='stopped', ended_at=? "+
				"WHERE worker_id=? AND session_id=? AND status NOT IN ('done','cancelled','failed')",
			time.Now().UnixMilli(), workerID, sessionID)
		return e
	})
}

// MarkStoppedByID 单条任务置为 stopped（运行循环取消时精确置位）。
func (d *TaskStore) MarkStoppedByID(id string) {
	d.write("MarkStoppedByID", func(db *sql.DB) error {
		_, e := db.Exec(
			"UPDATE tasks SET status='stopped', ended_at=? "+
				"WHERE id=? AND status NOT IN ('done','cancelled','failed')",
			time.Now().UnixMilli(), id)
		return e
	})
}

// MarkFailed 单条任务置为 failed（异常结束：模型调用失败 / 节点错误等非用户停止、非正常完成）。
// 不覆写已终态（done/cancelled/failed/stopped）的任务。
func (d *TaskStore) MarkFailed(id string) {
	d.write("MarkFailed", func(db *sql.DB) error {
		_, e := db.Exec(
			"UPDATE tasks SET status='failed', ended_at=? "+
				"WHERE id=? AND status NOT IN ('done','cancelled','failed','stopped')",
			time.Now().UnixMilli(), id)
		return e
	})
}

// DeleteBySession 物理删除某会话的全部任务记录（不论状态）。
func (d *TaskStore) DeleteBySession(workerID, sessionID string) {
	d.write("DeleteBySession", func(db *sql.DB) error {
		_, e := db.Exec("DELETE FROM tasks WHERE worker_id=? AND session_id=?", workerID, sessionID)
		return e
	})
}

// SessionUploadFiles 收集某会话全部任务里引用到的上传文件（/uploads/<name> 形状）文件名。
//
// 与 ConversationDao.SessionUploadFiles 同一个目的：清空会话时任务侧引用的附件物理文件也要删。
// 任务在 clear 流程里随后被 DeleteBySession 物理删除，所以这一查必须排在它之前；重复引用的文件名
// 已由本方法去重，跨 messages/tasks 的去重交给 clear 处理器统一做。
func (d *TaskStore) SessionUploadFiles(workerID, sessionID string) []string {
	if sessionID == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	d.write("SessionUploadFiles", func(db *sql.DB) error {
		rows, e := db.Query("SELECT attachments_json FROM tasks WHERE worker_id=? AND session_id=?", workerID, sessionID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var raw sql.NullString
			if e2 := rows.Scan(&raw); e2 != nil {
				taskLog.Warn("SessionUploadFiles 读取 attachments_json 失败 worker=" + workerID + " session=" + sessionID + ": " + e2.Error())
				continue
			}
			for _, n := range uploadNamesFromAttachmentJSON(raw.String) {
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
				}
			}
		}
		return rows.Err()
	})
	return out
}

// DeleteByWorker 物理删除某 worker 的全部任务记录（不论状态）。
func (d *TaskStore) DeleteByWorker(workerID string) {
	d.write("DeleteByWorker", func(db *sql.DB) error {
		_, e := db.Exec("DELETE FROM tasks WHERE worker_id=?", workerID)
		return e
	})
}

// UploadFiles 收集单条任务自身 attachments_json 里引用到的上传文件（/uploads/<name> 形状）文件名。
//
// 用途：删除单条任务时，任务行自身携带的附件（工具产出 / 用户随任务上传）引用的物理文件必须跟着删。
// 只返回文件名（up_xxx.ext），不带目录。与 SessionUploadFiles 同口径。
// 注意：任务消息里的附件由 ConversationDao.UploadFilesByTask 收集，本方法只管任务行这一截。
func (d *TaskStore) UploadFiles(taskID string) []string {
	if taskID == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	d.write("UploadFiles", func(db *sql.DB) error {
		rows, e := db.Query("SELECT attachments_json FROM tasks WHERE id=?", taskID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var raw sql.NullString
			if e2 := rows.Scan(&raw); e2 != nil {
				taskLog.Warn("UploadFiles 读取 attachments_json 失败 task=" + taskID + ": " + e2.Error())
				continue
			}
			for _, n := range uploadNamesFromAttachmentJSON(raw.String) {
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
				}
			}
		}
		return rows.Err()
	})
	return out
}

// TaskIDsWithOutput 返回某会话中「已产生实际产出」的任务 id 集合。
//
// 判定口径：存在 role='assistant' 的 messages，或存在任意 chat_events 行（均按 task_id 归属）。
// 用途：发送前的清理只允许删「空壳任务」（无任何产出），
// 否则每发一条新消息就会把上一轮的 messages（会话上下文）与 chat_events（气泡）一并删掉。
//
// 返回 nil（不是空 map）= 「这次读不出来」。两者必须可分：调用方拿到空 map 会把每条任务都标成
// 无产出，前端据此在发送前删任务并级联删掉 messages/chat_events —— 一次 DB 抖动因此会变成
// 「删掉整个会话的历史」。nil 则让 hasOutput 这个键整个不下发，前端的口径是字段缺失保守视为
// 有产出、宁可不删（见 static/split/app.js/08-files-trace.js 的 deleteNonRunningSessionTasks）。
func (d *TaskStore) TaskIDsWithOutput(sessionID string) map[string]bool {
	if sessionID == "" {
		return map[string]bool{}
	}
	out := map[string]bool{}
	anyFailure := false
	if err := d.ds.Exec(func(db *sql.DB) error {
		collect := func(q string) {
			rows, e := db.Query(q, sessionID)
			if e != nil {
				taskLog.Error("TaskIDsWithOutput 查询失败 sql=" + q + " err=" + e.Error())
				anyFailure = true
				return
			}
			defer rows.Close()
			for rows.Next() {
				var tid string
				if err := rows.Scan(&tid); err != nil {
					// 单行读不动同样算「读不出来」：少一个 task_id 就等于把它判成空壳。
					taskLog.Error("TaskIDsWithOutput 扫描失败 err=" + err.Error())
					anyFailure = true
					continue
				}
				if tid != "" {
					out[tid] = true
				}
			}
			if e := rows.Err(); e != nil {
				taskLog.Error("TaskIDsWithOutput 迭代失败 err=" + e.Error())
				anyFailure = true
			}
		}
		// 1) 有过模型回复（assistant 消息）
		collect("SELECT DISTINCT task_id FROM messages WHERE session_id=? AND role='assistant' AND COALESCE(task_id,'')<>''")
		// 2) 渲染过气泡（chat_events）
		collect("SELECT DISTINCT task_id FROM chat_events WHERE session_id=? AND COALESCE(task_id,'')<>''")
		return nil
	}); err != nil {
		taskLog.Error("TaskIDsWithOutput 执行失败 session=" + sessionID + ": " + err.Error())
		anyFailure = true
	}
	if anyFailure {
		return nil
	}
	return out
}

// DeleteByID 物理删除单条任务及其关联数据（messages + chat_events）。
// 返回 (taskDeleted, messagesDeleted, chatLogDeleted)。
func (d *TaskStore) DeleteByID(id string) (int, int, int) {
	var tDel, mDel, cDel int
	// delExec 统一记账：删除失败必须可见（原实现 `if res, e := ...; e == nil` 把失败与「无匹配行」混为一谈）
	delExec := func(db *sql.DB, sqlText string, args ...any) int {
		res, err := db.Exec(sqlText, args...)
		if err != nil {
			taskLog.Error("DeleteByID 删除失败 task=" + id + " sql=" + sqlText + " err=" + err.Error())
			return 0
		}
		n, _ := res.RowsAffected()
		return int(n)
	}
	if err := d.ds.Exec(func(db *sql.DB) error {
		// 1. 查出任务的 status、user_msg_id 和 session_id
		var status, userMsgID, sessionID string
		row := db.QueryRow("SELECT status, user_msg_id, session_id FROM tasks WHERE id=?", id)
		if err := row.Scan(&status, &userMsgID, &sessionID); err != nil {
			if err != sql.ErrNoRows {
				taskLog.Error("DeleteByID 查询任务失败 id=" + id + " err=" + err.Error())
			}
			return nil // 任务不存在（或查询失败），静默返回
		}

		// 2. 【顺序要求】先读出 user 消息的 seq，必须在任何删除之前。
		//    早期实现把这一步放在「按 task_id 删除」之后，而那时 user 消息本身已被删掉，
		//    Scan 恒为 ErrNoRows → msgSeq=0 → 第 4 步的旧数据兼容清理**永远不生效**（死代码）。
		var msgSeq int
		if sessionID != "" && userMsgID != "" {
			srow := db.QueryRow("SELECT seq FROM messages WHERE id=? AND session_id=?", userMsgID, sessionID)
			if err := srow.Scan(&msgSeq); err != nil && err != sql.ErrNoRows {
				taskLog.Error("DeleteByID 查询 user_msg_id 的 seq 失败: " + err.Error())
			}
		}

		// 3. 删除任务记录
		tDel += delExec(db, "DELETE FROM tasks WHERE id=?", id)

		// 4. 用 task_id 精确删除关联的 messages 和 chat_events（主路径）
		//    通过 conversationDao.DeleteByTaskID 统一处理
		// （注意：TaskStore 没有直接引用 ConversationDao，这里用原生 SQL）
		mDel += delExec(db, "DELETE FROM messages WHERE task_id=?", id)
		cDel += delExec(db, "DELETE FROM chat_events WHERE task_id=?", id)

		// 5. 兼容旧数据（task_id 为空的行）：按 session_id + seq 区间清理
		//    以第 2 步拿到的 seq 为起点，删到下一个 user 消息为止
		if sessionID != "" && userMsgID != "" {
			// 5a. 删除用户消息本身（user_msg_id 指向的行）
			mDel += delExec(db, "DELETE FROM messages WHERE id=?", userMsgID)
			// 5b. 删除该用户消息对应的 chat_events（按 session+seq 定位，id 前缀与 messages 不同）
			if msgSeq > 0 {
				cDel += delExec(db,
					"DELETE FROM chat_events WHERE session_id=? AND seq=? AND (task_id='' OR task_id IS NULL)",
					sessionID, msgSeq)
			}

			if msgSeq > 0 {
				// 【关键】先把待清理区间一次性缓冲进内存，rows 关闭后再发起删除。
				// 早期实现是 `defer rows.Close()` + 循环内 db.Exec：连接池 SetMaxOpenConns(1)，
				// rows 未归还连接前内层 Exec 永远取不到连接 → 整个 DB 层永久挂死（且此时已持 ds.mu）。
				maxSeq, replyIDs, e := collectLegacyReplies(db, sessionID, msgSeq)
				if e != nil {
					taskLog.Error("DeleteByID 扫描旧数据回复行失败 task=" + id + " err=" + e.Error())
				}
				// 批量删除（分批避免 SQL 变量数超限），替代原先逐条 Exec 的 N 次往返
				for i := 0; i < len(replyIDs); i += deleteBatchSize {
					end := i + deleteBatchSize
					if end > len(replyIDs) {
						end = len(replyIDs)
					}
					if n, e2 := deleteMessagesByIDs(db, replyIDs[i:end]); e2 != nil {
						taskLog.Error("DeleteByID 删除旧回复消息失败: " + e2.Error())
					} else {
						mDel += n
					}
				}
				// 清理同区间内 task_id 为空的 chat_events（回复行）
				if maxSeq > msgSeq {
					if res, e2 := db.Exec(
						"DELETE FROM chat_events WHERE session_id=? AND seq>? AND seq<=? AND (task_id='' OR task_id IS NULL)",
						sessionID, msgSeq, maxSeq); e2 != nil {
						taskLog.Error("DeleteByID 删除旧 chat_events 失败: " + e2.Error())
					} else if n, _ := res.RowsAffected(); n > 0 {
						cDel += int(n)
					}
				}
			}
		}
		return nil
	}); err != nil {
		taskLog.Error("DeleteByID 整笔删除失败 task=" + id + ": " + err.Error())
	}
	return tDel, mDel, cDel
}

// PendingCount 该会话当前 pending 数（排队上限判断）。
func (d *TaskStore) PendingCount(workerID, sessionID string) int {
	var n int
	// 查询失败必须出声：它顶着 Submit 的 QueueMaxPerSession 闸门，
	// 静默返回 0 等于当场关掉排队上限（后续每条提交都直接落库排队）。
	if err := d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COUNT(*) FROM tasks WHERE worker_id=? AND session_id=? AND status='pending'",
			workerID, sessionID).Scan(&n)
	}); err != nil {
		taskLog.Error("PendingCount 查询失败 worker=" + workerID + " session=" + sessionID + ": " + err.Error())
	}
	return n
}

func (d *TaskStore) queryTasks(query string, args ...any) []*services.TaskRow {
	var out []*services.TaskRow
	// 查询失败要出声：静默返回空表会把「库坏了」粉饰成「队列为空」——前端的待处理列表
	// 与「停止」弹窗的数据源都是这里。
	if err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(query, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			t, e2 := mapTask(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, t)
		}
		return rows.Err()
	}); err != nil {
		taskLog.Error("任务查询失败 sql=" + query + ": " + err.Error())
	}
	return out
}

// ListPending 该 worker 下所有 pending 任务（前端待处理队列展示），按序。
func (d *TaskStore) ListPending(workerID string) []*services.TaskRow {
	return d.queryTasks(
		"SELECT "+taskCols+" FROM tasks WHERE worker_id=? AND status='pending' "+
			"ORDER BY seq ASC, created_at ASC, id ASC", workerID)
}

// ListRunning 该 worker 下所有正在运行（status='running'）的任务，按序。
func (d *TaskStore) ListRunning(workerID string) []*services.TaskRow {
	return d.queryTasks(
		"SELECT "+taskCols+" FROM tasks WHERE worker_id=? AND status='running' "+
			"ORDER BY seq ASC, created_at ASC, id ASC", workerID)
}

// FindByID 按 id 查找任务，不存在返回 nil（数据库异常返回 error）。
func (d *TaskStore) FindByID(id string) (*services.TaskRow, error) {
	var result *services.TaskRow
	var err error
	// 外层 Exec 的 error 也要并入返回：注释承诺「数据库异常返回 error」，
	// 旧实现却 `_ =` 丢掉它 —— 连接层出错时只会得到 (nil, nil)，与「任务不存在」不可分
	// （调用方据此判断 lastTask 状态，读到「不存在」就直接跳过）。
	if execErr := d.ds.Exec(func(db *sql.DB) error {
		result, err = selectTaskByID(db, id)
		return nil
	}); execErr != nil && err == nil {
		return nil, execErr
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ListBySession 某会话全部任务（按 seq 升序，含所有状态）。
func (d *TaskStore) ListBySession(workerID, sessionID string) []*services.TaskRow {
	return d.queryTasks(
		"SELECT "+taskCols+" FROM tasks WHERE worker_id=? AND session_id=? "+
			"ORDER BY seq ASC, created_at ASC, id ASC", workerID, sessionID)
}

// ListInterrupted 重启恢复：返回所有 status IN (pending, running) 的任务。
func (d *TaskStore) ListInterrupted() []*services.TaskRow {
	return d.queryTasks(
		"SELECT " + taskCols + " FROM tasks WHERE status='pending' OR status='running' " +
			"ORDER BY worker_id, session_id, seq ASC, created_at ASC, id ASC")
}

// ResetRunningToPending 重启恢复：把残留 running 重置为 pending。
func (d *TaskStore) ResetRunningToPending() {
	d.write("ResetRunningToPending", func(db *sql.DB) error {
		_, e := db.Exec("UPDATE tasks SET status='pending', started_at=0 WHERE status='running'")
		return e
	})
}

// selectTaskByID 在已有连接上按 id 取任务行。
func selectTaskByID(db *sql.DB, id string) (*services.TaskRow, error) {
	rows, e := db.Query("SELECT "+taskCols+" FROM tasks WHERE id=?", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	return mapTask(rows)
}

// collectLegacyReplies 扫描「task_id 为空」的旧数据回复行，返回 (最大 seq, 待删 id 列表, error)。
//
// 契约（重要）：必须在 rows 完全关闭后才允许在同一连接上发起新查询/写入。
// 本连接池 SetMaxOpenConns(1)，任何「rows 未关即内层 Exec」都会永久挂死整个 DB 层。
func collectLegacyReplies(db *sql.DB, sessionID string, msgSeq int) (int, []string, error) {
	rows, err := db.Query(
		"SELECT id, role, seq FROM messages "+
			"WHERE session_id=? AND seq > ? AND (task_id='' OR task_id IS NULL) "+
			"ORDER BY seq ASC", sessionID, msgSeq)
	if err != nil {
		return 0, nil, err
	}
	var ids []string
	maxSeq := 0
	for rows.Next() {
		var rid, role string
		var rseq int
		if e2 := rows.Scan(&rid, &role, &rseq); e2 != nil {
			break
		}
		if role == "user" {
			break // 遇到下一条用户消息即停（属于下一个任务）
		}
		ids = append(ids, rid)
		if rseq > maxSeq {
			maxSeq = rseq
		}
	}
	if err := rows.Close(); err != nil {
		return 0, nil, err
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	return maxSeq, ids, nil
}

// deleteMessagesByIDs 按主键批量删除 messages，返回影响行数。
//
// 表名写死在语句里、不收参数：调用方只有「删 messages」这一种。一旦开一个 table 参数，
// 拼进 SQL 的就得靠白名单兜，而白名单里其余那几项从来没人传过。
func deleteMessagesByIDs(db *sql.DB, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	res, err := db.Exec("DELETE FROM messages WHERE id IN ("+strings.Join(ph, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// mapTask tasks 行 → 实体。
func mapTask(rows *sql.Rows) (*services.TaskRow, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	t := &services.TaskRow{}
	t.ID = str(m, "id")
	t.WorkerID = str(m, "worker_id")
	t.SessionID = str(m, "session_id")
	t.UserText = str(m, "user_text")
	t.ImagesJS = str(m, "images_json")
	t.AttachmentsJS = str(m, "attachments_json")
	t.Mode = str(m, "mode")
	t.Status = str(m, "status")
	t.Seq = intv(m, "seq")
	t.CreatedAt = int64v(m, "created_at")
	t.StartedAt = int64v(m, "started_at")
	t.FinishedAt = int64v(m, "ended_at")
	t.UserMsgID = str(m, "user_msg_id")
	t.ParentTaskID = str(m, "parent_task_id")
	t.RootTaskID = str(m, "root_task_id")
	t.Source = str(m, "source")
	t.SourceName = str(m, "source_name")
	// 历史数据兜底：root_task_id 为空（v18 迁移前建的行）时按「自身即根」处理，
	// 保证上游「查整条链」逻辑对这些任务依然成立。
	if t.RootTaskID == "" {
		t.RootTaskID = t.ID
	}
	return t, nil
}

// ParentTaskID 读取某任务的父任务 id（空串=根任务）。
func (d *TaskStore) ParentTaskID(id string) string {
	var v string
	// 空串同时是「根任务」和「查不到」的返回值，所以读失败必须出声，
	// 否则一次 DB 抖动会把子任务当根任务展示（任务链的层级就此消失）。
	if err := d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT parent_task_id FROM tasks WHERE id=?", id).Scan(&v)
	}); err != nil && err != sql.ErrNoRows {
		taskLog.Error("ParentTaskID 查询失败 task=" + id + ": " + err.Error())
	}
	return v
}

// RootTaskID 读取某任务所在链的根任务 id（空串=任务不存在）。
// 空值兜底为 taskID 自身，与 mapTask 的行为保持一致。
func (d *TaskStore) RootTaskID(id string) string {
	var v string
	// 兜底成 id 意味着「把这条链当成只有一节」——读失败时必须留下证据，
	// 否则 ListChain 只会取到自身一节，链上其余任务的产出在界面上凭空消失。
	if err := d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT root_task_id FROM tasks WHERE id=?", id).Scan(&v)
	}); err != nil && err != sql.ErrNoRows {
		taskLog.Error("RootTaskID 查询失败 task=" + id + ": " + err.Error())
	}
	if v == "" {
		return id
	}
	return v
}

// ListChain 按根任务 id 一次取出整条链的任务 id（按 seq 升序，含根任务与所有子任务）。
//
// 依赖 tasks.root_task_id 冗余列（需求 8.7）：一次查询拿全链，取代 ChainFromRoot 的层层回溯。
// 查询不到任何行时返回空切片（调用方应判空后回退到 ChainFromRoot）。
func (d *TaskStore) ListChain(rootTaskID string) []string {
	if rootTaskID == "" {
		return nil
	}
	out := make([]string, 0, 8)
	// 返回空切片是调用方「回退到 ChainFromRoot」的信号，因此查询失败也要出声：
	// 否则回退链与真·无子任务不可分，链视图可能静默缺一节。
	if err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT id FROM tasks WHERE root_task_id=? ORDER BY seq ASC, created_at ASC, id ASC",
			rootTaskID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if e2 := rows.Scan(&id); e2 != nil {
				return e2
			}
			out = append(out, id)
		}
		return rows.Err()
	}); err != nil {
		taskLog.Error("ListChain 查询失败 root=" + rootTaskID + ": " + err.Error())
	}
	return out
}

// ChainFromRoot 从当前任务向上回溯到根任务，返回 [根任务 … 当前任务] 的完整链（含两端）。
// 带深度上限防御（避免异常数据形成环导致死循环）。
func (d *TaskStore) ChainFromRoot(taskID string) []string {
	chain := []string{taskID}
	cur := taskID
	seen := map[string]bool{taskID: true}
	for i := 0; i < 64; i++ {
		parent := d.ParentTaskID(cur)
		if parent == "" || seen[parent] {
			break
		}
		seen[parent] = true
		chain = append([]string{parent}, chain...) // 插到链首，保持 根→当前 顺序
		cur = parent
	}
	return chain
}
