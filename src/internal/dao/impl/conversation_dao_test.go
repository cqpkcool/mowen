package impl

import (
	"database/sql"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// newConvTestStore 构造带 schema + 迁移（含 messages.trace 列）的临时库，并播种一条
// worker + worker_sessions 父行——AppendMessage 会做会话父行存在性前置校验。
func newConvTestStore(t *testing.T) *DataStore {
	t.Helper()
	ds, err := NewDataStore(t.TempDir() + "/conv_test.db")
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	// 播种 worker + session（满足外键与 AppendMessage 父行校验）
	if e := ds.Exec(func(db *sql.DB) error {
		if _, err := db.Exec("INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)", "w-test", "w", 1, 1); err != nil {
			return err
		}
		if _, err := db.Exec(
			"INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)",
			"s-test", "w-test", "t", "agent", "active", 0, 1, 1); err != nil {
			return err
		}
		return nil
	}); e != nil {
		t.Fatalf("播种父行失败: %v", e)
	}
	return ds
}

// TestConversationDao_TraceColumnRoundTrip 覆盖 messages.trace 列的「新增→查询→更新→再查询」全链路，
// 落实项目 SQLite 红线：加列必须在 SELECT/INSERT/UPDATE/扫描四处联动并配 DAO round-trip 测试。
func TestConversationDao_TraceColumnRoundTrip(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"

	// 1) 新增一条 user + 一条 assistant（带 trace）
	conv.AppendMessage(&services.MessageRow{SessionID: sid, Role: "user", Content: "你好"})
	conv.AppendMessage(&services.MessageRow{
		SessionID: sid, Role: "assistant", Content: "我先创建文件。",
		Trace: `[{"nodeId":"n-mid","nodeType":"model","taskDesc":"模型思考","status":"done","hasToolCalls":true,"output":"我先创建文件。"}]`,
	})

	// 2) 查询：trace 应随消息一起回读（SELECT 列已含 trace）
	rows, err := conv.ListHistory(sid, 10, 0)
	if err != nil {
		t.Fatalf("ListHistory 失败: %v", err)
	}
	var asst *services.MessageRow
	for _, r := range rows {
		if r.Role == "assistant" {
			asst = r
		}
	}
	if asst == nil {
		t.Fatal("应查到 assistant 消息")
	}
	if asst.Trace == "" {
		t.Fatal("trace 列落库后回读为空——SELECT/扫描未含 trace 列")
	}

	// 3) 更新：把本轮轨迹（含分支命中）挂到最后的 assistant 消息
	newTrace := `[{"nodeId":"n-mid","nodeType":"model","taskDesc":"模型思考","status":"done","hasToolCalls":true,"output":"我先创建文件。"},` +
		`{"nodeId":"n-branch","nodeType":"branch","taskDesc":"是否调用工具","status":"done","label":"有工具","reason":"tool_calls>0"}]`
	if !conv.UpdateLastAssistantTrace(sid, newTrace) {
		t.Fatal("UpdateLastAssistantTrace 应返回 true（找到 assistant 消息）")
	}

	// 4) 再查询：trace 应为更新后内容
	rows2, err := conv.ListHistory(sid, 10, 0)
	if err != nil {
		t.Fatalf("ListHistory(2) 失败: %v", err)
	}
	var asst2 *services.MessageRow
	for _, r := range rows2 {
		if r.Role == "assistant" {
			asst2 = r
		}
	}
	if asst2 == nil {
		t.Fatal("再查询应仍查到 assistant 消息")
	}
	if asst2.Trace != newTrace {
		t.Fatalf("更新后 trace 未回读，期望 %q，实际 %q", newTrace, asst2.Trace)
	}

	// 5) 无 assistant 消息的会话 → 静默跳过返回 false
	if conv.UpdateLastAssistantTrace("no-such-session", `[{"x":1}]`) {
		t.Fatal("无 assistant 消息时应返回 false")
	}
}

// TestConversationDao_FilesColumnRoundTrip 覆盖 messages.files_json（v7）的
// 「新增→查询→更新→再查询」全链路。项目红线：加列必须 SELECT / INSERT / UPDATE / 扫描四处联动，
// 少一处不会编译报错，只会让芯片永远不出现（或刷新后消失）。
func TestConversationDao_FilesColumnRoundTrip(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"

	conv.AppendMessage(&services.MessageRow{SessionID: sid, Role: "user", Content: "改一下"})
	// 入库时空 Files 必须落成 '[]'，不能是空串——列声明是 NOT NULL DEFAULT '[]'。
	conv.AppendMessage(&services.MessageRow{SessionID: sid, Role: "assistant", Content: "好了"})

	rows, err := conv.ListHistory(sid, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	var asst *services.MessageRow
	for _, r := range rows {
		if r.Role == "assistant" {
			asst = r
		}
	}
	if asst == nil {
		t.Fatal("应查到 assistant 消息")
	}
	if asst.Files != "[]" {
		t.Fatalf("空改动应落成 '[]'，实际=%q", asst.Files)
	}
	// '[]' 不是「一个文件都没改」的证据，对外一律不输出 files 字段。
	if o := asst.ToJSON(); o.Has("files") {
		t.Fatalf("空清单不应输出 files 字段：%v", o)
	}

	const files = `[{"path":"a.go","additions":3,"deletions":1,"kind":"modified"}]`
	if !conv.UpdateLastAssistantRound(sid, files, "tree-from-40", "tree-to-40") {
		t.Fatal("UpdateLastAssistantRound 应返回 true（找到 assistant 消息）")
	}
	rows2, err := conv.ListHistory(sid, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got *services.MessageRow
	for _, r := range rows2 {
		if r.Role == "assistant" {
			got = r
		}
	}
	if got == nil {
		t.Fatal("再查询应仍查到 assistant 消息")
	}
	if got.Files != files {
		t.Fatalf("files_json 未回读，期望 %q 实际 %q", files, got.Files)
	}
	if fl := got.FilesJSON(); len(fl) != 1 {
		t.Fatalf("FilesJSON 应解析出 1 条，实际=%d", len(fl))
	}
	if o := got.ToJSON(); !o.Has("files") {
		t.Fatalf("非空清单必须随消息输出 files 字段：%v", o)
	}
	// 两张 tree 与清单一次写完、按消息 id 读得回来（逐行 diff 唯一的定位手段）。
	if s2, from, to, ok := conv.MessageSnap(got.ID); !ok || s2 != sid || from != "tree-from-40" || to != "tree-to-40" {
		t.Fatalf("MessageSnap 未回读那一轮的两张 tree：sid=%q from=%q to=%q ok=%v", s2, from, to, ok)
	}
	// 消息 id 不存在 → ok=false，绝不回一份「空但看起来合法」的端点对。
	if _, from, to, ok := conv.MessageSnap("no-such-message"); ok || from != "" || to != "" {
		t.Fatalf("不存在的消息应 ok=false 且不给哈希：from=%q to=%q ok=%v", from, to, ok)
	}
	// 清单有、快照没有（本机当时没 git / 开工前就失败）：芯片照样出，但点不开逐行差异。
	// 这是 v14 之前所有存量轮次的形状，也是老库补列后的默认值，必须能被认出来。
	if !conv.UpdateLastAssistantRound(sid, files, "", "") {
		t.Fatal("快照为空时清单仍要写，返回 true")
	}
	if _, _, _, ok := conv.MessageSnap(got.ID); ok {
		t.Fatal("两张 tree 有一张为空就该报「看不了」，不能回 ok=true")
	}
	// 无 assistant 消息的会话 → 静默跳过（与 trace 同一条路径）。
	if conv.UpdateLastAssistantRound("no-such-session", files, "f", "t") {
		t.Fatal("无 assistant 消息时应返回 false")
	}
	// 空值不写：调用方给空串表示「本轮没拍出东西」，不该把已有的清单擦成 '[]'。
	if conv.UpdateLastAssistantRound(sid, "", "f", "t") {
		t.Fatal("空值应直接返回 false，不动已有清单")
	}
	if r := reloadAssistant(t, conv, sid); r.Files != files {
		t.Fatalf("空值调用把清单擦掉了：%q", r.Files)
	}
}

func reloadAssistant(t *testing.T, conv *ConversationDao, sid string) *services.MessageRow {
	t.Helper()
	rows, err := conv.ListHistory(sid, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	var last *services.MessageRow
	for _, r := range rows {
		if r.Role == "assistant" {
			last = r
		}
	}
	if last == nil {
		t.Fatal("应查到 assistant 消息")
	}
	return last
}

// TestConversationDao_TraceRowsRoundTrip 覆盖 chat_events 执行轨迹行（name/guid/parent_id/status）
// 的「新增→查询→更新→再查询」全链路，并验证轨迹行不会混进聊天记录消费方。
func TestConversationDao_TraceRowsRoundTrip(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"
	const nodeGuid = "run1:model:1"

	// 1) 聊天记录行（不带轨迹字段）
	conv.AppendChatLogRow(&services.MessageRow{
		SessionID: sid, TaskID: "t1", Role: "assistant",
		Content: "你好，我是助手。", Status: services.TraceDone,
	})

	// 2) 节点开始执行：写节点行，status=1（正在执行）
	nodeID := conv.AppendChatLogRow(&services.MessageRow{
		SessionID: sid, TaskID: "t1", Role: services.RoleTraceNode,
		Name: "模型思考", Guid: nodeGuid, Status: services.TraceRunning,
	})
	if nodeID == "" {
		t.Fatal("AppendChatLogRow 应返回行 id")
	}
	// 3) 模型输出作为子行落库，parent_id 指向执行节点 guid
	conv.AppendChatLogRow(&services.MessageRow{
		SessionID: sid, TaskID: "t1", Role: services.RoleTraceOutput,
		Name: "模型思考", Guid: nodeGuid + ":out", ParentID: nodeGuid,
		Content: "我来创建文件。", Status: services.TraceRunning,
	})
	// 4) 条件分支命中行，同样挂到分支节点 guid 下
	conv.AppendChatLogRow(&services.MessageRow{
		SessionID: sid, TaskID: "t1", Role: services.RoleTraceEdge,
		Name: "是否调用工具", Guid: "run1:branch:2:edge", ParentID: "run1:branch:2",
		Content: "已选分支：无工具", Status: services.TraceDone,
	})

	// 5) 回读：节点行 status 应为「正在执行」，输出行 parent_id 必须回读到节点 guid
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("应查到 3 条轨迹行，实际 %d", len(rows))
	}
	if rows[0].Role != services.RoleTraceNode || rows[0].Guid != nodeGuid ||
		rows[0].Name != "模型思考" || rows[0].Status != services.TraceRunning {
		t.Fatalf("节点行回读不正确: %+v", rows[0])
	}
	if rows[1].ParentID != nodeGuid || rows[1].Content != "我来创建文件。" {
		t.Fatalf("输出行未挂到执行节点 guid 下或内容丢失: %+v", rows[1])
	}
	if rows[2].Role != services.RoleTraceEdge || rows[2].ParentID != "run1:branch:2" {
		t.Fatalf("分支命中行回读不正确: %+v", rows[2])
	}

	// 6) 更新：节点执行完成 → status=0
	if !conv.UpdateChatLogRow(nodeID, services.TraceDone, "") {
		t.Fatal("UpdateChatLogRow 应命中节点行")
	}
	rows2, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows(2) 失败: %v", err)
	}
	if rows2[0].Status != services.TraceDone {
		t.Fatalf("节点行 status 未更新为完成，实际 %d", rows2[0].Status)
	}
	if rows2[0].Name != "模型思考" || rows2[0].Guid != nodeGuid {
		t.Fatal("状态更新不应影响节点名 / guid（UPDATE 漏列会静默清空）")
	}

	// 7) 隔离：轨迹行绝不混进聊天记录消费方（否则轨迹会进评审上下文 / 历史消息流）
	logs, err := conv.ListChatLog(sid)
	if err != nil {
		t.Fatalf("ListChatLog 失败: %v", err)
	}
	if len(logs) != 1 || logs[0].Role != "assistant" {
		t.Fatalf("ListChatLog 应只返回 1 条聊天记录，实际 %d 条: %+v", len(logs), logs)
	}
}

// TestConversationDao_ChatLogSeqRenumber 锁定 v27b 迁移：历史库中轨迹行 seq 恒为 0、聊天行沿用
// messages.seq（5/8），二者交错导致 ORDER BY seq 错乱。重编号后须按 rowid（真实执行先后）归为
// 会话内 1..N 连续序，且聊天消费方与轨迹消费方都得到正确先后。
func TestConversationDao_ChatLogSeqRenumber(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"

	// 1) 播种「旧数据」：rowid 顺序 = 真实执行先后（user → 模型节点 → 模型输出 → assistant 总结），
	//    但 seq 故意错乱（聊天行用 messages.seq 的 5/8，轨迹行一律 0）。
	if e := ds.Exec(func(db *sql.DB) error {
		rows := [][]any{
			{"cl-u", sid, "t1", "user", "你好", 5},
			{"cl-n", sid, "t1", "trace_node", "模型思考", 0},
			{"cl-o", sid, "t1", "trace_output", "我来创建文件", 0},
			{"cl-a", sid, "t1", "assistant", "已完成", 8},
		}
		for _, r := range rows {
			if _, err := db.Exec(
				"INSERT INTO chat_events(id,session_id,task_id,role,content,seq,created_at) VALUES(?,?,?,?,?,?,?)",
				r[0], r[1], r[2], r[3], r[4], r[5], 1); err != nil {
				return err
			}
		}
		return nil
	}); e != nil {
		t.Fatalf("播种旧 chat_events 失败: %v", e)
	}

	// 2) 触发重编号（NewDataStore 时这些 seq<=0 行还不存在，这里手动再跑 migrate 的子步骤）
	ds.backfillChatEventSeq()

	// 3) 聊天记录消费方：user → assistant（真序），seq 重编号为 1 / 4
	logs, err := conv.ListChatLog(sid)
	if err != nil {
		t.Fatalf("ListChatLog 失败: %v", err)
	}
	if len(logs) != 2 || logs[0].Role != "user" || logs[1].Role != "assistant" {
		t.Fatalf("ListChatLog 顺序错误（应 user→assistant）: %+v", logs)
	}
	if logs[0].Seq != 1 || logs[1].Seq != 4 {
		t.Fatalf("聊天行 seq 重编号错误: 期望 1/4，实际 %d/%d", logs[0].Seq, logs[1].Seq)
	}

	// 4) 轨迹消费方：trace_node → trace_output（真序），seq 重编号为 2 / 3
	tr, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	if len(tr) != 2 || tr[0].Role != "trace_node" || tr[1].Role != "trace_output" {
		t.Fatalf("ListTraceRows 顺序错误（应 trace_node→trace_output）: %+v", tr)
	}
	if tr[0].Seq != 2 || tr[1].Seq != 3 {
		t.Fatalf("轨迹行 seq 重编号错误: 期望 2/3，实际 %d/%d", tr[0].Seq, tr[1].Seq)
	}

	// 5) 幂等：再次重编号不影响已正确的行
	ds.backfillChatEventSeq()
	tr2, _ := conv.ListTraceRows(sid)
	if tr2[0].Seq != 2 || tr2[1].Seq != 3 {
		t.Fatalf("重编号非幂等，二次执行改变了 seq: %+v", tr2)
	}
}

