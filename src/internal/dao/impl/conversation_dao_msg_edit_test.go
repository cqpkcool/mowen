package impl

import (
	"database/sql"
	"strconv"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件守护「上下文消息管理」族的两个写口（编辑原文 / 彻底删除）与那个轻列读口。
//
// 与软移出族（fold/restore）的分界必须钉住：
//  1. 编辑只改到**在上下文里**的行——已移出的行走「压缩前后对比」那一族，两族清单不许互相越界；
//  2. 编辑连 tokens 一起重算（调用方传）——留着旧估算，用量面板的「按行累加」口径就失真；
//  3. 硬删是真 DELETE（用户二次确认过的语义），且同一次 Exec 里尽力清展示副本——
//     副本不清，刷新后气泡还在而上下文没了，两份数据静默分叉。

// seedEditSession 播 n 条在上下文里的消息（首条走 AppendMessageTx，带出 chat_events 展示副本）。
// 返回 messages 行 id 清单。
func seedEditSession(t *testing.T, ds *DataStore, conv *ConversationDao, sid string, n int) []string {
	t.Helper()
	var have int
	if e := ds.DB().QueryRow("SELECT COUNT(*) FROM worker_sessions WHERE id=?", sid).Scan(&have); e != nil {
		t.Fatalf("查会话 %s 是否存在失败: %v", sid, e)
	}
	if have == 0 {
		if e := ds.Exec(func(db *sql.DB) error {
			_, err := db.Exec(
				"INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)",
				sid, "w-test", "t-"+sid, "agent", "active", 0, 1, 1)
			return err
		}); e != nil {
			t.Fatalf("播种会话 %s 失败: %v", sid, e)
		}
	}
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		id := sid + "-em" + strconv.Itoa(i)
		m := &services.MessageRow{
			ID: id, SessionID: sid, Role: "user", Content: "原文" + strconv.Itoa(i),
			InContext: true, CreatedAt: int64(500 + i),
		}
		if i == 0 {
			// 走事务口：messages + chat_events 同事务落齐，供展示副本同步断言用
			if err := conv.AppendMessageTx(m, 1); err != nil {
				t.Fatalf("AppendMessageTx 播种失败: %v", err)
			}
		} else {
			conv.AppendMessage(m)
		}
		ids = append(ids, id)
	}
	if got := conv.CountContext(sid); got != n {
		t.Fatalf("播种 %s 后上下文应是 %d 条，got %d", sid, n, got)
	}
	return ids
}

func TestConversationDao_UpdateMessageContentRoundTrip(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := seedEditSession(t, ds, conv, "s-test", 3)

	changed, err := conv.UpdateMessageContent("s-test", ids[1], "改后的正文", 42)
	if err != nil {
		t.Fatalf("UpdateMessageContent 失败: %v", err)
	}
	if changed != 1 {
		t.Fatalf("应恰好改到 1 行，got %d", changed)
	}
	rows, err := conv.ListInContextRows("s-test")
	if err != nil {
		t.Fatalf("ListInContextRows 失败: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("编辑不改变条数：应 3 条，got %d", len(rows))
	}
	if rows[1].Content != "改后的正文" || rows[1].Tokens != 42 {
		t.Fatalf("第 2 条应已更新 content/tokens，got %q/%d", rows[1].Content, rows[1].Tokens)
	}
	if rows[0].Content != "原文0" || rows[2].Content != "原文2" {
		t.Fatalf("邻行不得被波及：got %q / %q", rows[0].Content, rows[2].Content)
	}
}

func TestConversationDao_UpdateMessageContentScope(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := seedEditSession(t, ds, conv, "s-test", 3)
	// 折掉第 3 条：已移出的行归压缩前后对比那族管，编辑口碰不到它
	if n, e := conv.FoldOutOfContext("s-test", ids[2:3]); e != nil || n != 1 {
		t.Fatalf("播种折叠失败: n=%d err=%v", n, e)
	}

	if changed, _ := conv.UpdateMessageContent("s-test", ids[2], "越界改", 1); changed != 0 {
		t.Fatalf("已移出的行不许被编辑口改到，changed=%d", changed)
	}
	if changed, _ := conv.UpdateMessageContent("s-other", ids[0], "跨会话改", 1); changed != 0 {
		t.Fatalf("跨会话的 id 不许改到，changed=%d", changed)
	}
	if changed, _ := conv.UpdateMessageContent("s-test", "no-such-row", "幻影改", 1); changed != 0 {
		t.Fatalf("不存在的行应改到 0 条，changed=%d", changed)
	}
	rows, _ := conv.ListInContextRows("s-test")
	if rows[0].Content != "原文0" {
		t.Fatalf("越界尝试不得落库，got %q", rows[0].Content)
	}
}

func TestConversationDao_UpdateMessageContentSyncsDisplayCopy(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := seedEditSession(t, ds, conv, "s-test", 3)

	if _, err := conv.UpdateMessageContent("s-test", ids[0], "新正文", 7); err != nil {
		t.Fatalf("UpdateMessageContent 失败: %v", err)
	}
	var n int
	if e := ds.DB().QueryRow(
		"SELECT COUNT(*) FROM chat_events WHERE session_id='s-test' AND role='user' AND content='新正文'").Scan(&n); e != nil {
		t.Fatalf("查展示副本失败: %v", e)
	}
	if n != 1 {
		t.Fatalf("chat_events 展示副本应同步为新正文，命中 %d 条", n)
	}
}

func TestConversationDao_DeleteMessagesHard(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := seedEditSession(t, ds, conv, "s-test", 3)

	// 单条（[]string{id}）与多选走同一个口子：先删一条，再删剩下的两条。
	n, err := conv.DeleteMessagesHard("s-test", ids[:1])
	if err != nil || n != 1 {
		t.Fatalf("删除应命中 1 行: n=%d err=%v", n, err)
	}
	if got := conv.CountContext("s-test"); got != 2 {
		t.Fatalf("删除后上下文应剩 2 条，got %d", got)
	}
	var n0 int
	if e := ds.DB().QueryRow(
		"SELECT COUNT(*) FROM chat_events WHERE session_id='s-test' AND role='user' AND content='原文0'").Scan(&n0); e != nil {
		t.Fatalf("查展示副本失败: %v", e)
	}
	if n0 != 0 {
		t.Fatalf("展示副本应一并清理，仍剩 %d 条", n0)
	}
	// 多选：一次点名两条，逐条累计的返回值必须是 2（不是「删到了就返回 true」）
	if n2, e := conv.DeleteMessagesHard("s-test", ids[1:]); e != nil || n2 != 2 {
		t.Fatalf("多选应删到 2 行: n=%d err=%v", n2, e)
	}
	if got := conv.CountContext("s-test"); got != 0 {
		t.Fatalf("多选删完上下文应空，got %d", got)
	}

	// 重复删 / 删别会话的 id / 删已移出的行：一律 0，不报错
	again := seedEditSession(t, ds, conv, "s-test", 3)
	if n3, _ := conv.DeleteMessagesHard("s-test", again[:1]); n3 != 1 {
		t.Fatalf("重新播种后删除应命中 1 行，got %d", n3)
	}
	if n4, _ := conv.DeleteMessagesHard("s-test", again[:1]); n4 != 0 {
		t.Fatalf("重复删除应返回 0（而不是报错或重复计数），got %d", n4)
	}
	if n5, _ := conv.DeleteMessagesHard("s-other", again[1:2]); n5 != 0 {
		t.Fatal("跨会话 id 不许删到")
	}
	// 同一批里混入「不存在 + 已移出 + 可删」：只算真删到的那一条，其余静默跳过
	if n6, e := conv.FoldOutOfContext("s-test", again[2:3]); e != nil || n6 != 1 {
		t.Fatalf("播种折叠失败: n=%d err=%v", n6, e)
	}
	if n7, e := conv.DeleteMessagesHard("s-test", []string{"no-such-row", again[2], again[1]}); e != nil || n7 != 1 {
		t.Fatalf("混合点名只应删到唯一在上下文里的那条: n=%d err=%v", n7, e)
	}
}
