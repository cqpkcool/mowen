package impl

import (
	"database/sql"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// TestSettleStaleTraceRunning_OnReopen 覆盖「进程被杀留下的 running 轨迹行，重开库后被清扫」：
// 正常收尾由 traceRecorder.Finish 负责，只有杀进程才会把 status=1 留在库里 —— 前端刷新据此画
// 呼吸动效，表现为「任务早停了节点还在呼吸」。迁移链里的 settleStaleTraceRunning 在启动时
// 把两类轨迹行统一置完成；边界：trace_edge 行本就完成态、聊天行（role=user/assistant）即使
// 误带 status=1 也不该被它碰。
func TestSettleStaleTraceRunning_OnReopen(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"

	conv.AppendChatLogRow(&services.MessageRow{SessionID: sid, Role: services.RoleTraceNode, Name: "模型思考", Guid: "r1:n1:1", Status: services.TraceRunning})
	conv.AppendChatLogRow(&services.MessageRow{SessionID: sid, Role: services.RoleTraceOutput, Guid: "r1:n1:1:out", ParentID: "r1:n1:1", Status: services.TraceRunning, Content: "半句"})
	conv.AppendChatLogRow(&services.MessageRow{SessionID: sid, Role: services.RoleTraceEdge, Guid: "r1:n2:1:edge", ParentID: "r1:n2:1", Status: services.TraceDone, Content: "已选分支：x"})
	// 干扰行：chat_events 里的聊天展示副本行误带 status=1（正常不该发生，但清扫不许越出轨迹 role 白名单）
	conv.AppendChatLogRow(&services.MessageRow{SessionID: sid, Role: "assistant", Content: "答", Status: services.TraceRunning})

	path := ds.DBPath()
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	reopened := openV10Again(t, path)

	var stillRunning int
	e := reopened.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COUNT(1) FROM chat_events WHERE status=1 AND role IN ('trace_node','trace_output')").Scan(&stillRunning)
	})
	if e != nil {
		t.Fatalf("计数失败: %v", e)
	}
	if stillRunning != 0 {
		t.Fatalf("重开后残留 running 轨迹行应为 0，实际 %d", stillRunning)
	}
	// 内容不许丢：清扫只改状态，输出行尾段仍在
	var content string
	e = reopened.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT content FROM chat_events WHERE guid='r1:n1:1:out'").Scan(&content)
	})
	if e != nil || content != "半句" {
		t.Fatalf("清扫不得丢内容，实际 content=%q err=%v", content, e)
	}
	// 越界检查：清扫只认轨迹 role 白名单，chat_events 里的聊天行即使误带 status=1 也不该被它碰
	var chatStatus int
	e = reopened.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT status FROM chat_events WHERE role='assistant'").Scan(&chatStatus)
	})
	if e != nil {
		t.Fatalf("读聊天行 status 失败: %v", e)
	}
	if chatStatus != services.TraceRunning {
		t.Fatalf("清扫不得动非轨迹行（应保持 1），实际 %d", chatStatus)
	}
}
