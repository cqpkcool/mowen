package impl

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// AppendMessage 只追加一条模型上下文消息（不产生展示行、不触碰会话行）。
// 记忆层的落库路径是 AppendMessageTx；这里留给「只要 messages 行」的场合。
//
// 并发契约（重要）：「父行校验 → 取 MAX(seq) → INSERT」必须在**同一次** ds.Exec 内完成。
// 早期实现是三次独立 ds.Exec，而 ds.mu 只保证单个 Exec 原子、不覆盖「读-算-写」整体，
// 并发追加会算出相同 seq（messages.seq 无唯一约束）→ 静默产生乱序消息。
func (d *ConversationDao) AppendMessage(m *services.MessageRow) {
	if m.ID == "" {
		m.ID = common.IDMessage()
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().UnixMilli()
	}
	appendErr := d.ds.Exec(func(db *sql.DB) error { return appendMessageOn(db, m) })
	switch {
	case appendErr == nil:
		return
	case errors.Is(appendErr, errSkipNoParent):
		d.log.Warn("跳过消息落库：会话父行不存在 sessionId=" + m.SessionID)
	default:
		d.log.Error("消息落库失败 sessionId=" + m.SessionID + " role=" + m.Role + ": " + appendErr.Error())
	}
}

// appendMessageOn 在 x 上执行「父行校验 → 取 MAX(seq) → INSERT」三步，不做默认值填充。
//
// x 可以是 *sql.DB（单次 Exec）或 *sql.Tx（事务）——三条写要走同一次事务，
// 而事务句柄和 DB 句柄不是同一个类型，所以这里只依赖两者共同的最小接口。
// 三条写必须在同一个 x 内完成（见 AppendMessage / AppendMessageTx 的并发契约）。
func appendMessageOn(x execer, m *services.MessageRow) error {
	// 1. 父行存在性校验（软删保留父行，写入仍安全）
	var exists int
	if err := x.QueryRow(
		"SELECT 1 FROM worker_sessions WHERE id=? LIMIT 1", m.SessionID).Scan(&exists); err != nil {
		if err == sql.ErrNoRows {
			return errSkipNoParent
		}
		// 非「不存在」的 DB 故障不得被当成「父行不存在」——否则会静默丢弃消息
		return fmt.Errorf("校验会话父行失败: %w", err)
	}
	// 2. seq 分配（同一临界区内，杜绝并发重复 seq）
	if m.Seq <= 0 {
		var mx int
		if err := x.QueryRow(
			"SELECT COALESCE(MAX(seq),0) FROM messages WHERE session_id=?", m.SessionID).Scan(&mx); err != nil {
			return fmt.Errorf("读取最大 seq 失败: %w", err)
		}
		m.Seq = mx + 1
	}
	// 3. 插入
	src := m.Source
	if src == "" {
		src = "user" // 默认 user；外部渠道（wechat）由调用方显式置 source
	}
	// 角色名兜底：user 恒记「我」；其他渠道由调用方保证带上名字。
	name := m.SourceName
	if name == "" {
		name = "我"
	}
	_, e := x.Exec(
		"INSERT INTO messages("+messageCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		m.ID, m.SessionID, orEmpty(m.TaskID), m.Role, src, name, m.Content, orEmpty(m.Images), orEmpty(m.Attachments), orEmpty(m.ToolCalls),
		orEmpty(m.ToolCallID), orEmpty(m.Name), orEmpty(m.Reasoning), orEmpty(m.Trace), orEmptyDefault(m.Files, "[]"), m.Tokens,
		boolToInt(m.InContext), m.Seq, m.CreatedAt)
	return e
}

// errSkipNoParent 内部哨兵：父行不存在，跳过本次写入（不是故障，不记 Error）。
var errSkipNoParent = errors.New("session parent row not found")

// AppendMessageTx 一次事务落齐「messages 行 + chat_events 展示行 + 触碰会话行」。
//
// 为什么必须是同一次事务：三条写原先是三次独立 ds.Exec，而 ds.mu 只锁住**每一次** Exec，
// 中间任何一条失败都会留下半套数据 —— 最典型的是 messages 落了、chat_events 没落，
// 于是「模型看到的上下文」和「用户看到的聊天记录」从此分叉，而这两条链路各自查询，没有任何一处能发现。
//
// 顺序 messages → chat_events → touch 不可调换：messages 的父行校验是全链的门卫
// （父行不存在时三条写一条都不做）；touch 必须排在后两条之后，否则会把不含本条的旧值写进 message_count。
//
// messageCount 由调用方给出：DAO 不猜计数。事务内再 COUNT 一次等于把记忆层
// 「用增量计数器替代每条消息一次全表 COUNT」的优化原样退回去。
//
// 返回错误即代表三条写已整体回滚。日志分工：故障由本方法记 Error；
// 「会话父行不存在」翻译成 NOT_FOUND 业务错**静默**返回，由调用方按自己的口径记 Warn
// —— 记忆层的跳过是业务判断（会话可能刚被用户删掉），DAO 层不该替它定性。
func (d *ConversationDao) AppendMessageTx(m *services.MessageRow, messageCount int) error {
	if m == nil || m.SessionID == "" {
		return common.ErrNotFound("消息缺少会话 id，跳过落库")
	}
	if m.ID == "" {
		m.ID = common.IDMessage()
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().UnixMilli()
	}
	// 展示行必须**新建**：绝不能把 messages 的 seq 带进 chat_events —— 两套序号空间不同
	// （chat_events 还承载轨迹行），沿用会让聊天行插到已有轨迹行之前（红线见 AppendChatLogRow）。
	logRow := &services.MessageRow{
		ID:        common.IDOf("cl"),
		SessionID: m.SessionID,
		TaskID:    m.TaskID,
		Role:      m.Role,
		Content:   m.Content,
		Status:    services.TraceDone,
		CreatedAt: m.CreatedAt,
	}
	err := d.ds.ExecTx(func(tx *sql.Tx) error {
		if e := appendMessageOn(tx, m); e != nil {
			return e
		}
		if e := appendChatLogRowOn(tx, logRow); e != nil {
			return e
		}
		return touchSessionOn(tx, m.SessionID, messageCount)
	})
	if errors.Is(err, errSkipNoParent) {
		return common.ErrNotFound("会话不存在: " + m.SessionID)
	}
	if err != nil {
		d.log.Error("消息落库失败（三条写已整体回滚）sessionId=" + m.SessionID + " role=" + m.Role + ": " + err.Error())
	}
	return err
}

func (d *ConversationDao) queryMessages(query string, args ...any) ([]*services.MessageRow, error) {
	var out []*services.MessageRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(query, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			msg, e2 := mapMessage(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, msg)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListContext 模型上下文消息（in_context=1），按 seq 升序。
// limit<=0 返回全部（注入路径默认，保留 head-protect 所需最旧消息）；offset>=0 用于展示分页。
func (d *ConversationDao) ListContext(sessionID string, limit, offset int) ([]*services.MessageRow, error) {
	q := "SELECT " + messageCols + " FROM messages WHERE session_id=? AND in_context=1 ORDER BY seq ASC"
	args := []any{sessionID}
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
		if offset > 0 {
			q += " OFFSET ?"
			args = append(args, offset)
		}
	}
	return d.queryMessages(q, args...)
}

// ListHistory 全部消息（含 in_context=0），按 seq 升序。
// limit<=0 返回全部；offset>=0 用于展示分页。
func (d *ConversationDao) ListHistory(sessionID string, limit, offset int) ([]*services.MessageRow, error) {
	q := "SELECT " + messageCols + " FROM messages WHERE session_id=? ORDER BY seq ASC"
	args := []any{sessionID}
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
		if offset > 0 {
			q += " OFFSET ?"
			args = append(args, offset)
		}
	}
	return d.queryMessages(q, args...)
}

// ListHistoryTailPage 取会话「最新的一页」消息，按 seq 升序返回，并如实告知页外是否还有更旧的消息。
//
// 返回行数有硬天花板：len(page) <= limit（limit<=0 不设限，退化为整段历史）。因此页边界**可以切在
// 一轮中间** —— 一轮的行数由模型轮次决定，实测能上千行（docs/chat-history-paging.md 第 4 节那组数），
// 「封顶」与「对齐整轮」两件事不可能同时成立，这里选封顶：分页要解决的就是长会话刷新仍旧整段加载。
//
// 切开一轮后，轨迹轮次归属不再靠「页内该 task 的第 k 条 assistant」这个等式，改由时间锚点兜
// （attach_trace.go 的 roundBaseAt）：页内第一条 assistant 在全局是第 r0 条，映射整体平移 r0-1。
// 没有切开的页 r0 恒为 1，与对齐整轮时代的归属逐字相同。
//
// beforeSeq>0 时只往回取 seq<beforeSeq 的行（上翻取更旧的一页），<=0 表示从最新一条往回数。
// hasOlder 由 limit+1 探针判定：多取到那一行就是页外还有 —— 判据与最终行数同口径，不必再补问一次。
func (d *ConversationDao) ListHistoryTailPage(sessionID string, beforeSeq, limit int) ([]*services.MessageRow, bool, error) {
	if sessionID == "" {
		return nil, false, nil
	}
	if limit <= 0 {
		rows, err := d.ListHistory(sessionID, 0, 0)
		return rows, false, err
	}
	probe, err := d.queryMessages(
		"SELECT "+messageCols+" FROM messages WHERE session_id=? AND (?<=0 OR seq<?) ORDER BY seq DESC LIMIT ?",
		sessionID, beforeSeq, beforeSeq, limit+1)
	if err != nil {
		return nil, false, err
	}
	hasOlder := len(probe) > limit
	if hasOlder {
		probe = probe[:limit] // 丢掉探针多取的那一行（它就是页外的第一行）
	}
	page := make([]*services.MessageRow, 0, len(probe))
	for i := len(probe) - 1; i >= 0; i-- { // DESC → ASC：与整段历史同序，调用方不必再倒一次
		page = append(page, probe[i])
	}
	return page, hasOlder, nil
}

// LastUserSeq 该会话最后一条 user 消息的 seq，没有 user 行时为 0。
//
// 为什么只要一个数而不是把那一行读出来：重连帧要取「以最后一条提问收尾的那一页」
// （handler.historyForReconnect），锚点就是这条的 seq，而那一页本来就会把这一行取回来。
// 走 (session_id, seq) 索引倒序扫到第一条命中即停，不为它多读 content 那些 JSON 列。
func (d *ConversationDao) LastUserSeq(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT seq FROM messages WHERE session_id=? AND role='user' ORDER BY seq DESC LIMIT 1",
			sessionID).Scan(&n)
	})
	return n
}

// CountBySession 某会话消息条数（SELECT COUNT(*)）。
func (d *ConversationDao) CountBySession(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM messages WHERE session_id=?", sessionID).Scan(&n)
	})
	return n
}

// CountContext 某会话「进入模型上下文」的消息条数（in_context=1）。
// 仅 COUNT 不加载整表，供 ContextSize 拿条数时使用，避免为计数反序列化全部消息。
func (d *ConversationDao) CountContext(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM messages WHERE session_id=? AND in_context=1", sessionID).Scan(&n)
	})
	return n
}

// ListByWorker 某 worker 全部会话的消息（跨会话历史）。
func (d *ConversationDao) ListByWorker(workerID string, limit int) ([]*services.MessageRow, error) {
	lim := limit
	if lim <= 0 {
		lim = 500
	}
	return d.queryMessages(
		"SELECT "+prefixCols("m", messageCols)+" FROM messages m "+
			"JOIN worker_sessions s ON s.id=m.session_id "+
			"WHERE s.worker_id=? AND s.status<>'deleted' "+
			"ORDER BY m.created_at ASC, m.seq ASC LIMIT ?", workerID, lim)
}

// LastContentByWorker 某 worker 最近一条**非空**正文，只选 content 这一列。
//
// 为什么单开一条读数：上下文用量面板按 1.5 秒节流轮询，而它只要「最新那条气泡长什么样」这一句
// 300 字预览。旧写法是 ListByWorker(id, 500) 把 500 条**整行**读出来（content / tool_calls /
// reasoning / trace_json / files_json 五坨 JSON 都在列里），而单连接 SQLite 上这次读要排在模型
// 自己的写后面 —— 等于整个流式期间每 1.5 秒插一次队。
//
// 「最后一条非空」这个语义原样保住（直接 LIMIT 1 不判空会拿到工具行那种空气泡）；两点与旧循环
// 刻意不同：① 不受条数上限影响，② content 为 NULL 的行被 `<> ''` 天然排除（SQL 里 NULL 的比较不为真）。
func (d *ConversationDao) LastContentByWorker(workerID string) string {
	if workerID == "" {
		return ""
	}
	var s string
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT m.content FROM messages m "+
				"JOIN worker_sessions s ON s.id=m.session_id "+
				"WHERE s.worker_id=? AND s.status<>'deleted' AND m.content<>'' "+
				"ORDER BY m.created_at DESC, m.seq DESC LIMIT 1", workerID).Scan(&s)
	})
	return s
}

// SetMessageSource 更新单条消息的来源与角色名，用于把外部渠道消息标注成真实来源（如 wechat + 客户昵称）。
// sourceName 可为空（此时只更新 source，保留库中已有角色名）。
func (d *ConversationDao) SetMessageSource(id, source, sourceName string) {
	if id == "" || source == "" {
		return
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		if sourceName != "" {
			_, e := db.Exec("UPDATE messages SET source=?, source_name=? WHERE id=?", source, sourceName, id)
			return e
		}
		_, e := db.Exec("UPDATE messages SET source=? WHERE id=?", source, id)
		return e
	})
}

// SessionUploadFiles 收集某会话全部消息里引用到的上传文件（/uploads/<name> 形状）文件名。
//
// 用途：清空会话时这些物理文件必须跟着删，否则 uploads/ 目录只增不减，堆出一批指向已删会话的孤儿文件。
// 只返回文件名（up_xxx.ext），不带目录——调用方负责拼 uploads 目录并做路径兜底校验。
// 查不到或某行 attachments_json 解析失败都不致命：返回已收集到的那部分，失败记日志，不影响清场主流程。
func (d *ConversationDao) SessionUploadFiles(sessionID string) []string {
	if sessionID == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	_ = d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT attachments_json FROM messages WHERE session_id=?", sessionID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var raw sql.NullString
			if e2 := rows.Scan(&raw); e2 != nil {
				convLog.Warn("SessionUploadFiles 读取 attachments_json 失败 session=" + sessionID + ": " + e2.Error())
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

// UploadFilesByTask 收集某任务关联的消息里引用到的上传文件（/uploads/<name> 形状）文件名。
//
// 用途：删除单条任务时，该任务消息（用户上传 / 工具落盘附件）引用的物理文件必须跟着删，
// 否则 uploads/ 里留下指向已删任务的孤儿文件。只返回文件名（up_xxx.ext），不带目录。
// 与 SessionUploadFiles 同口径：查不到或解析失败都不致命，返回已收集到的那部分。
func (d *ConversationDao) UploadFilesByTask(taskID string) []string {
	if taskID == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	_ = d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT attachments_json FROM messages WHERE task_id=?", taskID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var raw sql.NullString
			if e2 := rows.Scan(&raw); e2 != nil {
				convLog.Warn("UploadFilesByTask 读取 attachments_json 失败 task=" + taskID + ": " + e2.Error())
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

// ClearSession 清空某会话的全部子数据行，保留会话行本身。
//
// 注意历史缺陷：表清单里曾有 `call_trace`（该表已移除），DELETE 报 no such table 后直接 return，
// 导致其后的逐轮追踪 / 副仓永远清不掉，且外层 `_ =` 又把错误吞掉，问题完全不可见。
// 因此改为「逐表删除、记录错误、继续下一张」，单表失败不影响其余表清理。
func (d *ConversationDao) ClearSession(sessionID string) {
	_ = d.ds.Exec(func(db *sql.DB) error {
		for _, t := range []string{"messages", "chat_events", "round_traces", "context_archives", "context_compactions", "messages_compactions"} {
			if _, e := db.Exec("DELETE FROM "+t+" WHERE session_id=?", sessionID); e != nil {
				convLog.Error("ClearSession 清理表失败 table=" + t + " session=" + sessionID + " err=" + e.Error())
			}
		}
		return nil
	})
}

// DeleteByTaskID 按 task_id 删除 messages 和 chat_events 中关联记录。
func (d *ConversationDao) DeleteByTaskID(taskID string) (int, int) {
	var mDel, cDel int
	if taskID == "" {
		return 0, 0
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		if res, e := db.Exec("DELETE FROM messages WHERE task_id=?", taskID); e == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				mDel = int(n)
			}
		}
		if res, e := db.Exec("DELETE FROM chat_events WHERE task_id=?", taskID); e == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				cDel = int(n)
			}
		}
		return nil
	})
	return mDel, cDel
}

// foldChunk 一条 IN 子句最多带多少个 id。SQLite 的变量上限按编译配置在 999~32766 之间，
// 取一个两边都安全的常数，而不是「本机跑得动就算数」。
const foldChunk = 500

// FoldOutOfContext 把指定消息行**软移出**模型上下文（in_context=1 → 0），返回真正改到的条数。
//
// 三个刻意的形状：
//   - **带 session_id 一起判**：调用方给的是它自己配对出来的 id 清单，配对若出错（拿错会话的
//     一份清单）时，不加这道约束就会静默改掉别人的上下文。改不到就是 0，不是事故。
//   - **只改 in_context，不删行**：`ListHistory` 仍返回它，聊天气泡一条不少；被折掉的原文留在
//     库里，需要时可整批置回 1。这是「手动压缩」与 ClearSession 那条 DELETE 的分界。
//   - **条件里带 in_context=1**：重复点按钮时第二次改到 0 条，读数如实反映「这次没再移出东西」，
//     而不是把同一批消息数两遍。
func (d *ConversationDao) FoldOutOfContext(sessionID string, ids []string) (int, error) {
	if sessionID == "" || len(ids) == 0 {
		return 0, nil
	}
	folded := 0
	for start := 0; start < len(ids); start += foldChunk {
		end := start + foldChunk
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		ph := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, sessionID)
		for i, id := range chunk {
			ph[i] = "?"
			args = append(args, id)
		}
		q := "UPDATE messages SET in_context=0 WHERE session_id=? AND in_context=1 AND id IN (" +
			strings.Join(ph, ",") + ")"
		if err := d.ds.Exec(func(db *sql.DB) error {
			res, e := db.Exec(q, args...)
			if e != nil {
				return e
			}
			n, _ := res.RowsAffected()
			folded += int(n)
			return nil
		}); err != nil {
			return folded, err
		}
	}
	return folded, nil
}

// outOfContextCols 「已移出的行」那一读用的列集。
//
// 与 messageCols 差在没捞 images_json / attachments_json / tool_calls / reasoning / trace_json /
// files_json 那六坨：这个列表要的是**原文**（content）加身份与体积，其余列一个格子都不显示。
// 长会话折掉几百条时，按 messageCols 整行读就是把六份没人看的 JSON 搬进内存 ——
// 与 LastContentByWorker 那条同一个理由（见它的注释）。
//
// 必须是 mapMessage 认得的名字子集：它按列名取值（scanRow），不按位置，所以少 SELECT 的列
// 落成零值而不是错位。
const outOfContextCols = "id,session_id,task_id,role,source,source_name,content,name,tool_call_id,tokens,in_context,seq,created_at"

// outOfContextPred 「这一行是被移出去的」那一道判据，读、数、放回三处共用同一个字符串。
//
// 为什么不能只写 in_context=0：`notice` / `error` 两类**天生**就是 0 —— 它们只给人看，
// 组装请求时在 buildmessage.Normalize 第一步就被整条跳过（normalize.go:20「notice 永不进上下文」），
// 从来没有「进去过」这一步。只按那一列筛，每一次压缩通知都会以「被压缩移走的记录」的身份
// 出现在弹窗里，于是回包自相矛盾（「共 5 条 · 约 +0 tokens」——那些行一个 token 都不占），
// 而「恢复所选」会把系统提示塞回模型上下文。
// 这一族真正在问的从来不是「哪几行 in_context=0」，而是「哪几行**本来会进**上下文、现在不进了」。
//
// 三个读者必须共用它：清单、计数、放回。少共用任何一个，就会出现「列得出来却放不回」
// 或「数得对却列不全」这种两份答案分叉的形态 —— 而它们各自看着都像对的。
const outOfContextPred = "in_context=0 AND role NOT IN ('notice','error')"

// ListOutOfContext 列出这个会话已被软移出模型上下文的行，按 seq 升序。
//
// 它是 FoldOutOfContext 那一侧唯一的读口：手动压缩把「哪几条不进了」写成 in_context=0，
// 这一支把它们连同**未截断的原文**读回来，供人逐条挑着放回上下文。判据见 outOfContextPred。
// 刻意不设条数上限：对话框里列不全就等于「全部恢复」只能恢复看得见的那部分，
// 那是一次静默的漏操作。要一个便宜的计数走 CountOutOfContext，别拿这一支数行数。
func (d *ConversationDao) ListOutOfContext(sessionID string) ([]*services.MessageRow, error) {
	if sessionID == "" {
		return nil, nil
	}
	return d.queryMessages(
		"SELECT "+outOfContextCols+" FROM messages WHERE session_id=? AND "+outOfContextPred+" ORDER BY seq ASC",
		sessionID)
}

// CountOutOfContext 某会话已移出上下文的行数（只 COUNT，不读任何原文列）。
//
// 用量弹层那一行「已移出 N 条」用的就是它：那一行按 1.5s 轮询，为它搬整段原文
// 与 LastContentByWorker 点名的是同一个毛病。要逐条原文走 ListOutOfContext，只在弹窗打开时读。
// 判据与 ListOutOfContext 同一个常量：面板那一行的数字和弹窗里那份清单必须是同一批行。
func (d *ConversationDao) CountOutOfContext(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COUNT(*) FROM messages WHERE session_id=? AND "+outOfContextPred, sessionID).Scan(&n)
	})
	return n
}

// RestoreIntoContext 把指定消息行**放回**模型上下文（in_context=0 → 1），返回真正改到的条数。
//
// 为什么是独立一个方法，而不是给 FoldOutOfContext 加个方向参数：
//   - 那条 SQL 被文本级围栏钉死了只许赋值 in_context=0（TestConversationDao_FoldSQLShape），
//     一个方法两种方向就得靠调用方传对参数，传反了是一次静默的批量失忆/批量塞回；
//   - 幂等条件正好相反（一个要求 in_context=1，一个要求 =0），合成一个就要拼字符串。
//
// 与 FoldOutOfContext 同三条边界：带 session_id 圈定、分片走同一个 foldChunk、只改 in_context 这一列。
// 另外它读的是**同一道判据** outOfContextPred：点名一条 notice 想把它放回上下文，改不到就是 0，
// 而不是把一条只给人看的系统提示塞进下一份请求里发给模型。
// 空 ids 就是 0 条，**不**解释成「全部」——那会把一次配对失败的空调用变成整会话批量置回。
func (d *ConversationDao) RestoreIntoContext(sessionID string, ids []string) (int, error) {
	if sessionID == "" || len(ids) == 0 {
		return 0, nil
	}
	restored := 0
	for start := 0; start < len(ids); start += foldChunk {
		end := start + foldChunk
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		ph := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, sessionID)
		for i, id := range chunk {
			ph[i] = "?"
			args = append(args, id)
		}
		q := "UPDATE messages SET in_context=1 WHERE session_id=? AND " + outOfContextPred +
			" AND id IN (" + strings.Join(ph, ",") + ")"
		if err := d.ds.Exec(func(db *sql.DB) error {
			res, e := db.Exec(q, args...)
			if e != nil {
				return e
			}
			n, _ := res.RowsAffected()
			restored += int(n)
			return nil
		}); err != nil {
			return restored, err
		}
	}
	return restored, nil
}

// UpdateLastAssistantContent 原地替换某会话最后一条 assistant 消息的内容。
func (d *ConversationDao) UpdateLastAssistantContent(sessionID, content string) bool {
	var updated bool
	_ = d.ds.Exec(func(db *sql.DB) error {
		row := db.QueryRow(
			"SELECT id FROM messages WHERE session_id=? AND role='assistant' ORDER BY seq DESC LIMIT 1",
			sessionID,
		)
		var id string
		if err := row.Scan(&id); err != nil {
			return nil // 无 assistant 消息，静默跳过
		}
		res, err := db.Exec("UPDATE messages SET content=? WHERE id=?", content, id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		updated = n > 0
		// 同步更新 chat_events 展示副本（chat_events.content 供 LoadChatLog / history API 使用）。
		// 限定 role='assistant'：chat_events 里同时有 error/notice/轨迹行，不加角色过滤会误改最后一条非 assistant 行。
		// 【红线：2026-09-16】必须用 chat_events 自身的序定位最后一条 assistant，绝不能再用 messages.seq——
		// chat_events.seq 已改为「会话内统一连续序」（聊天行与轨迹行共用），与 messages.seq 不再相等，
		// 沿用旧写法会按 messages 的 seq 命中错误行甚至命中轨迹行。
		db.Exec("UPDATE chat_events SET content=?, rendered=? WHERE id=(SELECT id FROM chat_events WHERE session_id=? AND role='assistant' ORDER BY seq DESC LIMIT 1)",
			content, content, sessionID)
		return nil
	})
	return updated
}

// UpdateLastAssistantTrace 把本轮 agent loop 执行轨迹（JSON）挂到某会话最后一条 assistant 消息上，
// 供刷新/切会话后前端回看（前端以折叠轨迹渲染，与运行期实时轨迹同构）。静默跳过无 assistant 消息的会话。
func (d *ConversationDao) UpdateLastAssistantTrace(sessionID, traceJSON string) bool {
	return d.setLastAssistantColumn(sessionID, "trace_json", traceJSON)
}

// UpdateLastAssistantRound 把本轮的工作区改动清单，连同**那一轮**开工/收尾两张影子快照的
// tree 哈希，一次挂到会话最后一条 assistant 消息上。
//
// 为什么三个值必须同一条 UPDATE（而不是先写清单、事后补哈希）：分开写就存在一个中间态
// ——「芯片上有 +A −M，点开却说无法回放」，而进程在两条语句之间被终止时必然落在那个中间态里。
// 两个哈希为空是合法的（本轮快照失败）：那时清单照样要写，芯片照样要出，只是点不开明细。
func (d *ConversationDao) UpdateLastAssistantRound(sessionID, filesJSON, fromTree, toTree string) bool {
	if sessionID == "" || filesJSON == "" {
		return false
	}
	var updated bool
	_ = d.ds.Exec(func(db *sql.DB) error {
		var id string
		row := db.QueryRow(
			"SELECT id FROM messages WHERE session_id=? AND role='assistant' ORDER BY seq DESC LIMIT 1",
			sessionID,
		)
		if err := row.Scan(&id); err != nil {
			return nil // 无 assistant 消息，静默跳过
		}
		res, err := db.Exec("UPDATE messages SET files_json=?, snap_from=?, snap_to=? WHERE id=?",
			filesJSON, fromTree, toTree, id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		updated = n > 0
		return nil
	})
	return updated
}

// MessageSnap 取某条消息那一轮的两张影子快照 tree 哈希，连同它所属会话（调用方要用会话核对归属，
// 不能信「消息 id 是客户端给的」）。
//
// ok=false 的三种情况合并成一种：行不存在、两列任一为空（那一轮没拍下快照）。它们对用户的答复
// 是同一句「这一轮的改动快照没记下来，看不了逐行差异」——**绝不回一份空 diff**，
// 空 diff 会被读成「这一轮这个文件什么都没改」，而那是个假结论。
func (d *ConversationDao) MessageSnap(messageID string) (sessionID, from, to string, ok bool) {
	if messageID == "" {
		return "", "", "", false
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		row := db.QueryRow("SELECT session_id, snap_from, snap_to FROM messages WHERE id=?", messageID)
		var s, f, t string
		if err := row.Scan(&s, &f, &t); err != nil {
			return nil // 行不存在：ok 保持 false
		}
		if f == "" || t == "" {
			return nil
		}
		sessionID, from, to, ok = s, f, t, true
		return nil
	})
	return
}

// ListRoundSnaps 一次取某会话全部「有回退原料」的轮次，按 seq 升序。
//
// 只读五列、只挑 snap_from 非空的行，两个条件各自挡掉一类假象：
//   - 不带 snap_from 过滤会把「清单有、快照没拍成」的轮次交给调用方，那条清单在回退时
//     既没有基准可比、又会被并进候选集 —— 结果是回退一个任务时把它前后几轮的文件也带上，
//     却对着一个不存在的 tree 报错。
//   - 不 SELECT content 是为了这条能放在列表接口的关键路径上跑（一个长会话几百轮正文，
//     读出来只为判「能不能回退」是纯浪费）。
//
// role='assistant'：清单与快照只挂在 assistant 行上（见 UpdateLastAssistantRound），
// user 行那两列恒空，加上这个条件只是让优化器少扫一半。
func (d *ConversationDao) ListRoundSnaps(sessionID string) []services.RoundSnap {
	if sessionID == "" {
		return nil
	}
	var out []services.RoundSnap
	_ = d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT id, task_id, seq, snap_from, files_json FROM messages"+
				" WHERE session_id=? AND role='assistant' AND snap_from<>'' ORDER BY seq ASC",
			sessionID,
		)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var r services.RoundSnap
			if e2 := rows.Scan(&r.MessageID, &r.TaskID, &r.Seq, &r.SnapFrom, &r.FilesJSON); e2 != nil {
				return e2
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out
}

// setLastAssistantColumn 给会话最后一条 assistant 消息写一列。列名只接受本文件内的常量，
// 不来自调用方或用户输入（拼进 SQL 的东西不能有第三种来源）。
func (d *ConversationDao) setLastAssistantColumn(sessionID, column, value string) bool {
	if sessionID == "" || value == "" {
		return false
	}
	var updated bool
	_ = d.ds.Exec(func(db *sql.DB) error {
		row := db.QueryRow(
			"SELECT id FROM messages WHERE session_id=? AND role='assistant' ORDER BY seq DESC LIMIT 1",
			sessionID,
		)
		var id string
		if err := row.Scan(&id); err != nil {
			return nil // 无 assistant 消息，静默跳过
		}
		res, err := db.Exec("UPDATE messages SET "+column+"=? WHERE id=?", value, id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		updated = n > 0
		return nil
	})
	return updated
}

// ------------------------------------------------------------ 上下文无损副仓（context_archives）
