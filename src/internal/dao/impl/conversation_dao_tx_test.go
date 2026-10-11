package impl

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件覆盖 T-16：messages / chat_events / worker_sessions 三条写打包进一次事务。
//
// 为什么值得单独测：三条写各自成功过，所以「中途失败留半套数据」在真实负载下几乎不出现，
// 也就永远不会被现有用例抓到。这里用测试期临时挂上的 RAISE(ABORT) 触发器**强制**后两条失败，
// 再回库看前一条有没有留下 —— 这是唯一能让「忘了回滚」变红的办法。

func txExec(t *testing.T, ds *DataStore, q string, args ...any) {
	t.Helper()
	if e := ds.Exec(func(db *sql.DB) error {
		_, err := db.Exec(q, args...)
		return err
	}); e != nil {
		t.Fatalf("执行 SQL 失败 [%s]: %v", q, e)
	}
}

func txCount(t *testing.T, ds *DataStore, table string) int {
	t.Helper()
	var n int
	if e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n)
	}); e != nil {
		t.Fatalf("统计 %s 失败: %v", table, e)
	}
	return n
}

// txStamp 读回会话行的 message_count / updated_at。播种值是 (0, 1)，
// 所以「两条都没动」和「只动了消息表」在这对读数下区分得开。
func txStamp(t *testing.T, ds *DataStore) (int, int64) {
	t.Helper()
	var mc int
	var ua int64
	if e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT message_count, updated_at FROM worker_sessions WHERE id='s-test'").Scan(&mc, &ua)
	}); e != nil {
		t.Fatalf("读会话行失败: %v", e)
	}
	return mc, ua
}

// TestAppendMessageTx_WritesAllThreeTargets 成功路径：三条写一次落地，且展示行内容与消息行一致。
func TestAppendMessageTx_WritesAllThreeTargets(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	if err := conv.AppendMessageTx(&services.MessageRow{
		SessionID: "s-test", TaskID: "t1", Role: "assistant", Content: "好了",
	}, 9); err != nil {
		t.Fatalf("AppendMessageTx 失败: %v", err)
	}

	if n := txCount(t, ds, "messages"); n != 1 {
		t.Fatalf("messages 应落 1 行，实际 %d", n)
	}
	if n := txCount(t, ds, "chat_events"); n != 1 {
		t.Fatalf("chat_events 应落 1 行，实际 %d（少了展示行＝聊天记录与上下文分叉）", n)
	}
	mc, ua := txStamp(t, ds)
	if mc != 9 {
		t.Fatalf("message_count 应写入调用方给的 9，实际 %d", mc)
	}
	if ua == 1 {
		t.Fatal("updated_at 没被触碰：会话列表的排序不会反映这条消息")
	}

	var role, content string
	var seq, status int
	if e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT role, content, seq, status FROM chat_events WHERE session_id='s-test'").
			Scan(&role, &content, &seq, &status)
	}); e != nil {
		t.Fatalf("读 chat_events 失败: %v", e)
	}
	if role != "assistant" || content != "好了" {
		t.Fatalf("展示行内容错: role=%q content=%q", role, content)
	}
	if seq != 1 {
		t.Fatalf("chat_events.seq 应自己分配为 1，实际 %d", seq)
	}
	if status != services.TraceDone {
		t.Fatalf("聊天行 status 应为完成(%d)，实际 %d（否则前端一直转圈）", services.TraceDone, status)
	}
}

// TestAppendMessageTx_RollsBackWhenChatEventsFails 展示行写不进去 ⇒ 消息行也必须消失。
//
// 触发器只拦 chat_events。若实现忘了回滚（或仍是三次独立 Exec），messages 会留下一行，
// 于是「模型看得见、用户看不见」。
func TestAppendMessageTx_RollsBackWhenChatEventsFails(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	txExec(t, ds, `CREATE TRIGGER trg_boom_cl AFTER INSERT ON chat_events
		BEGIN SELECT RAISE(ABORT, '测试触发器：chat_events 不许写'); END`)

	err := conv.AppendMessageTx(&services.MessageRow{
		SessionID: "s-test", Role: "user", Content: "在吗",
	}, 1)
	if err == nil {
		t.Fatal("触发器已拦下展示行，AppendMessageTx 却报成功")
	}
	assertNothingPersisted(t, ds)
}

// TestAppendMessageTx_RollsBackWhenTouchFails 第三条写（触碰会话）失败也要回滚前两条。
// 这条最容易被漏：touch 只改一行元数据，「失败就失败」的直觉留着它就是半套数据。
func TestAppendMessageTx_RollsBackWhenTouchFails(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	txExec(t, ds, `CREATE TRIGGER trg_boom_s BEFORE UPDATE ON worker_sessions
		BEGIN SELECT RAISE(ABORT, '测试触发器：worker_sessions 不许改'); END`)

	if err := conv.AppendMessageTx(&services.MessageRow{
		SessionID: "s-test", Role: "user", Content: "在吗",
	}, 1); err == nil {
		t.Fatal("触发器已拦下 touch，AppendMessageTx 却报成功")
	}
	assertNothingPersisted(t, ds)
}

func assertNothingPersisted(t *testing.T, ds *DataStore) {
	t.Helper()
	if n := txCount(t, ds, "messages"); n != 0 {
		t.Fatalf("事务失败后 messages 残留 %d 行（回滚没做）", n)
	}
	if n := txCount(t, ds, "chat_events"); n != 0 {
		t.Fatalf("事务失败后 chat_events 残留 %d 行", n)
	}
	mc, ua := txStamp(t, ds)
	if mc != 0 || ua != 1 {
		t.Fatalf("事务失败后会话行仍被改动: message_count=%d updated_at=%d", mc, ua)
	}
}

// TestAppendMessageTx_NoParentIsSkipNotFault 会话不存在 → NOT_FOUND 业务错（属跳过），不是故障。
// 调用方靠这个区分决定记 Warn 还是 Error；记错的代价是把正常并发删除当成告警。
func TestAppendMessageTx_NoParentIsSkipNotFault(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	err := conv.AppendMessageTx(&services.MessageRow{
		SessionID: "ghost-session", Role: "user", Content: "在吗",
	}, 1)
	if err == nil {
		t.Fatal("父行不存在应返回错误")
	}
	if code := common.ErrCode(err); code != common.CodeNotFound {
		t.Fatalf("应翻译为 %s（跳过），实际 %s: %v", common.CodeNotFound, code, err)
	}
	assertNothingPersisted(t, ds)
}

// TestAppendMessageTx_ChatEventsKeepsItsOwnSeq 【红线】展示行绝不能沿用 messages.seq。
// 两套序号空间不同（chat_events 还承载轨迹行），沿用会让聊天行插到已有轨迹行之前。
// 这条专门盯「复用了消息行的 seq」这个最容易犯的写法。
func TestAppendMessageTx_ChatEventsKeepsItsOwnSeq(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	conv.AppendChatLogRow(&services.MessageRow{SessionID: "s-test", Role: services.RoleTraceNode, Guid: "g1", Name: "模型思考"})
	conv.AppendChatLogRow(&services.MessageRow{SessionID: "s-test", Role: services.RoleTraceOutput, Guid: "g1:out", ParentID: "g1"})
	if err := conv.AppendMessageTx(&services.MessageRow{
		SessionID: "s-test", Role: "assistant", Content: "答", Seq: 42,
	}, 3); err != nil {
		t.Fatalf("AppendMessageTx 失败: %v", err)
	}

	var seqs []int
	if e := ds.Exec(func(db *sql.DB) error {
		rows, err := db.Query("SELECT seq FROM chat_events WHERE session_id='s-test' ORDER BY seq ASC")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s int
			if err := rows.Scan(&s); err != nil {
				return err
			}
			seqs = append(seqs, s)
		}
		return rows.Err()
	}); e != nil {
		t.Fatalf("读 chat_events seq 失败: %v", e)
	}
	if len(seqs) != 3 || seqs[0] != 1 || seqs[1] != 2 || seqs[2] != 3 {
		t.Fatalf("chat_events 会话内序应为 [1 2 3]，实际 %v（出现 42 ＝ 把 messages.seq 带进了展示表）", seqs)
	}
}

// TestFence_AppendMessageTxIsOneTransaction 源码形状：三条写必须在**同一个** ExecTx 里、按固定顺序。
//
// 上面的行为用例已经能变红，这条钉结构：把 touch 挪到 ExecTx 之后（仍然「看起来能用」，
// 且 touch 极少失败，行为用例抓不到）在这条下一眼露形。
func TestFence_AppendMessageTxIsOneTransaction(t *testing.T) {
	raw, err := os.ReadFile("conversation_dao_message.go")
	if err != nil {
		t.Fatalf("读源码失败: %v", err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := strings.Index(src, "func (d *ConversationDao) AppendMessageTx(")
	if start < 0 {
		t.Fatal("找不到 AppendMessageTx")
	}
	end := strings.Index(src[start:], "\n}\n")
	if end < 0 {
		t.Fatal("AppendMessageTx 没有正常收尾")
	}
	body := src[start : start+end+3]

	if strings.Contains(body, "d.ds.Exec(") {
		t.Fatal("AppendMessageTx 里还混着独立 Exec —— 那条写不在事务内，失败就是半套数据")
	}
	if n := strings.Count(body, "d.ds.ExecTx("); n != 1 {
		t.Fatalf("事务必须只有一个入口，ExecTx 出现 %d 次", n)
	}
	// 三条写都要在，且顺序固定：touch 排在两条插入之后，否则 message_count 写的是不含本条的旧值。
	writes := []string{"appendMessageOn(tx,", "appendChatLogRowOn(tx,", "touchSessionOn(tx,"}
	prev := -1
	for i, want := range writes {
		at := strings.Index(body, want)
		if at < 0 {
			t.Fatalf("事务里缺第 %d 条写（或以事务外句柄执行）：%s", i+1, want)
		}
		if at < prev {
			t.Fatalf("第 %d 条写 %s 顺序错了：见上面的注释", i+1, want)
		}
		prev = at
	}
}
