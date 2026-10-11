package impl

// T-20：`/context-usage` 的预览格改读「最后一条非空正文」，不再拉 500 条整行。
//
// 这一格的语义很容易被换成看着更短的写法（`ORDER BY ... DESC LIMIT 1` 不判空），
// 而那恰好会拿到工具行/空气泡 —— 面板上就是「预览永远是一片空白」。所以判据要打在
// 「尾条是空正文」这一格上，而不是只测「有正文时能读到」。

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// seedSession 在测试库里补一条 worker + 会话行（可指定软删状态），
// 用于跨 worker / 已删会话两种排除条件（worker_sessions 对 workers 有外键，会话不能凭空插）。
func seedSession(t *testing.T, ds *DataStore, id, workerID, status string) {
	t.Helper()
	if e := ds.Exec(func(db *sql.DB) error {
		if _, err := db.Exec("INSERT OR IGNORE INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)",
			workerID, workerID, 1, 1); err != nil {
			return err
		}
		_, err := db.Exec(
			"INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)",
			id, workerID, "t", "agent", status, 0, 1, 1)
		return err
	}); e != nil {
		t.Fatalf("播种会话 %s 失败：%v", id, e)
	}
}

func TestLastContentByWorkerPicksNewestNonEmpty(t *testing.T) {
	ds := newConvTestStore(t) // 已含 w-test / s-test(active)
	conv := NewConversationDao(ds)
	seedSession(t, ds, "s-old", "w-test", "active")
	seedSession(t, ds, "s-dead", "w-test", "deleted")
	seedSession(t, ds, "s-other", "w-other", "active")

	// 会话内三条：最新的那条是工具行（空正文），旧实现靠循环跳过它。
	conv.AppendMessage(&services.MessageRow{SessionID: "s-test", Role: "user", Content: "最早的一条", CreatedAt: 10})
	conv.AppendMessage(&services.MessageRow{SessionID: "s-test", Role: "assistant", Content: "要被预览到的这条", CreatedAt: 20})
	conv.AppendMessage(&services.MessageRow{SessionID: "s-test", Role: "tool", Content: "", CreatedAt: 30})
	// 更晚但属于别的 worker / 已删会话的，都不能算进来。
	conv.AppendMessage(&services.MessageRow{SessionID: "s-old", Role: "assistant", Content: "同 worker 早先会话的一条", CreatedAt: 15})
	conv.AppendMessage(&services.MessageRow{SessionID: "s-dead", Role: "assistant", Content: "已删会话里的正文", CreatedAt: 40})
	conv.AppendMessage(&services.MessageRow{SessionID: "s-other", Role: "assistant", Content: "别的 worker 的正文", CreatedAt: 50})

	if got := conv.LastContentByWorker("w-test"); got != "要被预览到的这条" {
		t.Fatalf("预览应是该 worker 最新一条非空正文，实际 %q", got)
	}
	if got := conv.LastContentByWorker("w-other"); got != "别的 worker 的正文" {
		t.Fatalf("跨 worker 串了，实际 %q", got)
	}
	// 尾条为空、且整库只有空正文：必须回空串而不是把空气泡当成读数写进面板。
	seedSession(t, ds, "s-new", "w-empty", "active")
	conv.AppendMessage(&services.MessageRow{SessionID: "s-new", Role: "tool", Content: "", CreatedAt: 60})
	if got := conv.LastContentByWorker("w-empty"); got != "" {
		t.Fatalf("只有空气泡的会话应回空串，实际 %q", got)
	}
	if got := conv.LastContentByWorker(""); got != "" {
		t.Fatalf("空 workerID 不该去问库，实际 %q", got)
	}
}

// TestLastContentByWorkerIgnoresEverythingButContent 判据③的一半：这条读数只碰 content 列。
//
// 五坨 JSON 列（tool_calls / reasoning / trace_json / files_json）与 images/attachments 都不必为
// 一条 300 字预览付反序列化的钱；这里把 trace 塞成畸形 JSON 也要能读出来 —— 旧路径在扫描整行时
// 会被这些数据形状牵住。
func TestLastContentByWorkerIgnoresEverythingButContent(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	conv.AppendMessage(&services.MessageRow{
		SessionID: "s-test", Role: "assistant", Content: "正文在这里", CreatedAt: 99,
		Trace: "不是合法 JSON", Reasoning: strings.Repeat("想", 5000), Files: "{坏掉的 files_json",
	})
	if got := conv.LastContentByWorker("w-test"); got != "正文在这里" {
		t.Fatalf("只该读 content 一列，实际 %q", got)
	}
}
