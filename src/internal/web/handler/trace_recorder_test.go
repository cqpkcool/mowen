package handler

import (
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	impldao "github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// newRecorderTestConv 建一个带 schema 的临时库并播种 worker + 会话父行，返回会话 DAO 与会话 id。
func newRecorderTestConv(t *testing.T) (daosvc.IConversationDao, string) {
	t.Helper()
	dir := t.TempDir()
	ds, err := impldao.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	db := ds.DB()
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`, "w-tr", "t", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?)`, "s-tr", "w-tr", "t", "agent", "active", 0, now, now); err != nil {
		t.Fatal(err)
	}
	return impldao.NewConversationDao(ds), "s-tr"
}

// TestTraceRecorder_NodeRowsAndOutputs 覆盖执行轨迹落库的核心契约：
//   - 节点开始执行 → trace_node 行 status=1（正在执行），name 为执行节点名、guid 为执行 guid
//   - 模型流式产出 → trace_output 子行，parent_id = 执行该节点的 guid（「输出消息 parentId 指向执行节点」）
//   - 节点完成 → 节点行与输出子行 status 均变 0，输出内容为流式拼接全文
//   - 条件分支命中 → trace_edge 子行挂在分支节点 guid 下
//   - 轨迹行不混进聊天记录消费方
func TestTraceRecorder_NodeRowsAndOutputs(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec := newTraceRecorder(conv, sid, "t1")
	rec.flushEvery = 0 // 测试中禁用节流，逐帧落库

	modelGuid := nodeExecGuid("run-1", "n-model", 1)
	branchGuid := nodeExecGuid("run-1", "n-branch", 2)

	// 1) 模型节点开始执行
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "running", "step", 1))
	rec.awaitWrites() // 写库是异步的：读之前先过一道屏障
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("节点开始执行应写 1 条节点行，实际 %d", len(rows))
	}
	if rows[0].Role != daosvc.RoleTraceNode || rows[0].Name != "模型思考" ||
		rows[0].Guid != modelGuid || rows[0].Status != daosvc.TraceRunning {
		t.Fatalf("节点行不正确: %+v", rows[0])
	}

	// 2) 模型流式产出两帧
	rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", "我先创建", "nodeType", "model", "nodeId", "n-model", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", "文件。", "nodeType", "model", "nodeId", "n-model", "step", 1))
	rec.awaitWrites()
	rows, _ = conv.ListTraceRows(sid)
	if len(rows) != 2 {
		t.Fatalf("流式产出应生成输出子行，实际轨迹行数 %d", len(rows))
	}
	if rows[1].Role != daosvc.RoleTraceOutput || rows[1].ParentID != modelGuid {
		t.Fatalf("输出子行未挂到执行节点 guid 下: %+v", rows[1])
	}
	if rows[1].Content != "我先创建文件。" {
		t.Fatalf("流式产出应增量拼接，实际 %q", rows[1].Content)
	}

	// 3) 模型节点执行完成
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "done", "step", 1, "hasToolCalls", true, "output", ""))
	rec.awaitWrites()
	rows, _ = conv.ListTraceRows(sid)
	if len(rows) != 2 {
		t.Fatalf("完成事件不应新增行（输出子行复用），实际 %d", len(rows))
	}
	if rows[0].Status != daosvc.TraceDone || rows[1].Status != daosvc.TraceDone {
		t.Fatalf("完成后节点行与输出行 status 均应为 0，实际 %d/%d", rows[0].Status, rows[1].Status)
	}
	if rows[1].Content != "我先创建文件。" {
		t.Fatalf("完成时输出内容被破坏: %q", rows[1].Content)
	}

	// 4) 分支节点执行 + 条件分支命中
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-branch", "nodeType", "branch", "taskDesc", "是否调用工具",
		"status", "running", "step", 2))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-branch", "nodeType", "branch", "taskDesc", "是否调用工具",
		"status", "done", "step", 2))
	rec.OnEvent(agentsvc.Of(agentsvc.EDGE_TAKEN,
		"runId", "run-1", "fromNodeId", "n-branch", "fromNodeType", "branch", "fromDesc", "是否调用工具",
		"toNodeId", "n-e2e", "label", "无工具", "reason", "tool_calls===0"))
	rec.awaitWrites()
	rows, _ = conv.ListTraceRows(sid)
	var edge *daosvc.MessageRow
	for _, r := range rows {
		if r.Role == daosvc.RoleTraceEdge {
			edge = r
		}
	}
	if edge == nil {
		t.Fatal("分支命中应写 trace_edge 行")
	}
	if edge.ParentID != branchGuid {
		t.Fatalf("分支命中行 parent_id 应为分支节点执行 guid %q，实际 %q", branchGuid, edge.ParentID)
	}
	if edge.Content != "已选分支：无工具 tool_calls===0" {
		t.Fatalf("分支命中行内容不正确: %q", edge.Content)
	}

	// 5) 隔离：轨迹行不进入聊天记录消费方
	logs, err := conv.ListChatLog(sid)
	if err != nil {
		t.Fatalf("ListChatLog 失败: %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("轨迹行不得混进聊天记录，实际 %d 条", len(logs))
	}
}

// TestTraceRecorder_FinishMarksRunning 覆盖中断收尾：未收到完成事件的节点在 Finish 后被置为完成，
// 补齐流式尾段（避免刷新后看到永远「正在执行」的节点）。
func TestTraceRecorder_FinishMarksRunning(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec := newTraceRecorder(conv, sid, "t1")
	rec.flushEvery = time.Hour // 抑制中途落库，验证 Finish 兜底

	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-2", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "running", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", "半截产出", "nodeType", "model", "nodeId", "n-model", "step", 1))

	rec.Finish()

	rec.awaitWrites()
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("Finish 应补齐输出子行，实际 %d 条", len(rows))
	}
	if rows[0].Status != daosvc.TraceDone {
		t.Fatalf("Finish 后节点行应为完成，实际 %d", rows[0].Status)
	}
	if rows[1].Content != "半截产出" || rows[1].ParentID != nodeExecGuid("run-2", "n-model", 1) {
		t.Fatalf("Finish 未补齐尾段产出: %+v", rows[1])
	}
}

// TestTraceRecorder_ReasoningPersisted 覆盖 chat_events 单一来源：模型节点的思维链（reasoning 事件）
// 增量累积后落库到其 trace_node 行的 reasoning 列，刷新/切会话后前端据此重建「推理」折叠行。
// 不再依赖 messages.trace JSON 冗余落库。
func TestTraceRecorder_ReasoningPersisted(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec := newTraceRecorder(conv, sid, "t1")
	rec.flushEvery = 0 // 测试中禁用节流，逐帧落库

	modelGuid := nodeExecGuid("run-3", "n-model", 1)

	// 模型节点开始执行（记录为最近模型节点，后续 reasoning 据此归属）
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-3", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "running", "step", 1))
	// 思维链两帧（与 delta 同源的 nodeId/step 标签）
	rec.OnEvent(agentsvc.Of(agentsvc.REASONING, "text", "先分析需求：", "nodeType", "model", "nodeId", "n-model", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.REASONING, "text", "需要创建文件。", "nodeType", "model", "nodeId", "n-model", "step", 1))
	// 模型流式产出（验证 reasoning 与 output 互不串写）
	rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", "好的，", "nodeType", "model", "nodeId", "n-model", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", "已创建。", "nodeType", "model", "nodeId", "n-model", "step", 1))

	// 推理应在节点完成时才回写节点行 reasoning 列（done / Finish 兜底）
	rec.awaitWrites()
	rows, _ := conv.ListTraceRows(sid)
	if rows[0].Reasoning != "" {
		t.Fatalf("节点完成前 reasoning 不应提前落库，实际 %q", rows[0].Reasoning)
	}

	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-3", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "done", "step", 1, "hasToolCalls", true, "output", ""))
	rec.awaitWrites()
	rows, _ = conv.ListTraceRows(sid)
	var nodeRow *daosvc.MessageRow
	for _, r := range rows {
		if r.Role == daosvc.RoleTraceNode {
			nodeRow = r
		}
	}
	if nodeRow == nil {
		t.Fatal("应存在 trace_node 行")
	}
	if nodeRow.Reasoning != "先分析需求：需要创建文件。" {
		t.Fatalf("reasoning 未正确落库到节点行: %q", nodeRow.Reasoning)
	}
	if nodeRow.Guid != modelGuid {
		t.Fatalf("节点行 guid 应为 %q，实际 %q", modelGuid, nodeRow.Guid)
	}
	// 各列互不污染：输出行 content 不含推理文本
	for _, r := range rows {
		if r.Role == daosvc.RoleTraceOutput && r.Content == nodeRow.Reasoning {
			t.Fatal("输出行 content 不应与 reasoning 串写")
		}
	}

	// ToJSON 应对轨迹角色输出 reasoning 字段，前端 buildFromRows 据此重建推理卡
	jo := nodeRow.ToJSON()
	if jo.Str("reasoning") != nodeRow.Reasoning {
		t.Fatalf("ToJSON 未输出 reasoning 字段: %v", jo.Str("reasoning"))
	}
}

// TestTraceRecorder_ToolEndOutput 覆盖工具节点产出的持久化形态（_tv 信封，渲染一致性 P0）：
// TOOL_START 的参数原文与 TOOL_END 的成败/耗时/结果必须一起落到当前 tools 节点的
// trace_output 行，刷新侧据此用与实时同一个构建函数重建折叠卡；tools 节点 done 时
// 追加的节点产出作为 text 段排在工具段之后，不覆盖已累积内容。
func TestTraceRecorder_ToolEndOutput(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec := newTraceRecorder(conv, sid, "t1")

	toolGuid := nodeExecGuid("run-1", "n-tool", 1)

	// tools 节点开始执行
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-tool", "nodeType", "tools", "taskDesc", "执行工具",
		"status", "running", "step", 1))

	// 工具调用开始：参数原文只有这一帧携带（TOOL_END 不带 args）
	rec.OnEvent(agentsvc.Of(agentsvc.TOOL_START,
		"id", "call-1", "name", "create_files", "args", `{"files":[{"path":"a.txt"}]}`))

	// 单个工具调用结束：结果应挂到 tools 节点名下
	rec.OnEvent(agentsvc.Of(agentsvc.TOOL_END,
		"id", "call-1", "name", "create_files", "ok", true, "durationMs", 42,
		"output", "create_files 批量创建完成：新建 1"))

	// tools 节点完成：节点自身产出追加到工具结果之后，不被覆盖
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-tool", "nodeType", "tools", "taskDesc", "执行工具",
		"status", "done", "step", 1, "output", "节点兜底说明"))

	rec.awaitWrites()
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("应落 2 条轨迹行（工具节点+工具输出），实际 %d", len(rows))
	}
	if rows[0].Role != daosvc.RoleTraceNode || rows[0].Guid != toolGuid {
		t.Fatalf("节点行不正确: %+v", rows[0])
	}
	if rows[1].Role != daosvc.RoleTraceOutput || rows[1].ParentID != toolGuid {
		t.Fatalf("工具输出行未挂到 tools 节点下: %+v", rows[1])
	}
	env := jsonx.ParseObject(rows[1].Content)
	if env == nil || env.Int("_tv") != 1 {
		t.Fatalf("工具输出行应为 _tv 信封，实际 %q", rows[1].Content)
	}
	items := env.Arr("items")
	if items.Size() != 2 {
		t.Fatalf("信封应含 2 段（tool+text），实际 %d", items.Size())
	}
	tool := items.Obj(0)
	if tool.Str("kind") != "tool" || tool.Str("name") != "create_files" ||
		tool.Str("args") != `{"files":[{"path":"a.txt"}]}` ||
		!tool.Bool("ok") || tool.Long("ms") != 42 ||
		tool.Str("output") != "create_files 批量创建完成：新建 1" {
		t.Fatalf("tool 段字段不完整/不正确: %s", tool.JSON())
	}
	txt := items.Obj(1)
	if txt.Str("kind") != "text" || txt.Str("text") != "节点兜底说明" {
		t.Fatalf("done 追加的节点产出应为 text 段，实际 %s", txt.JSON())
	}
}

// TestTraceRecorder_ToolEndTriState 钉 ok 三态：帧缺 ok 字段 ⇒ 段里不写 ok（缺=成功口径，
// 与实时 toolEnd 的 `d.ok === false` 判据一致）；帧显式 ok=false ⇒ 段写 false（刷新后仍是红卡）。
func TestTraceRecorder_ToolEndTriState(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec := newTraceRecorder(conv, sid, "t1")

	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-tool", "nodeType", "tools", "taskDesc", "执行工具",
		"status", "running", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.TOOL_END, "id", "c-a", "name", "t", "output", "无 ok 帧"))
	rec.OnEvent(agentsvc.Of(agentsvc.TOOL_END, "id", "c-b", "name", "t", "ok", false, "output", "失败帧"))
	rec.awaitWrites()
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	var out *daosvc.MessageRow
	for _, r := range rows {
		if r.Role == daosvc.RoleTraceOutput {
			out = r
		}
	}
	if out == nil {
		t.Fatal("缺 trace_output 行")
	}
	items := jsonx.ParseObject(out.Content).Arr("items")
	if items.Size() != 2 {
		t.Fatalf("应落 2 个 tool 段，实际 %d", items.Size())
	}
	if items.Obj(0).Has("ok") {
		t.Fatalf("帧缺 ok ⇒ 段不得伪造 false: %s", items.Obj(0).JSON())
	}
	if items.Obj(1).Has("ok") != true || items.Obj(1).Bool("ok") != false {
		t.Fatalf("帧显式 ok=false ⇒ 段必须带 false: %s", items.Obj(1).JSON())
	}
}

// TestTraceRecorder_PreviousRoundModelDone 覆盖「刷新后只有当前节点应显示执行中」：
// 第 1 轮最终模型节点已完成，第 2 轮模型节点正在执行；刷新时 buildFromRows 应只给第 2 轮节点加呼吸动效。
func TestTraceRecorder_PreviousRoundModelDone(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec := newTraceRecorder(conv, sid, "t1")
	rec.flushEvery = 0

	// 第 1 轮：模型节点完成（无工具调用，最终答复）
	rec.OnEvent(agentsvc.Of(agentsvc.ROUND, "round", 1, "max", 3))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "running", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "done", "step", 1, "hasToolCalls", false, "output", "最终答复"))

	// 第 2 轮：模型节点正在执行（尚未 done）
	rec.OnEvent(agentsvc.Of(agentsvc.ROUND, "round", 2, "max", 3))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "running", "step", 2))

	rec.awaitWrites()
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	var firstDone, secondRunning *daosvc.MessageRow
	for _, r := range rows {
		if r.Role != daosvc.RoleTraceNode {
			continue
		}
		if r.Guid == nodeExecGuid("run-1", "n-model", 1) {
			firstDone = r
		}
		if r.Guid == nodeExecGuid("run-1", "n-model", 2) {
			secondRunning = r
		}
	}
	if firstDone == nil {
		t.Fatal("缺少第 1 轮模型节点行")
	}
	if secondRunning == nil {
		t.Fatal("缺少第 2 轮模型节点行")
	}
	if firstDone.Status != daosvc.TraceDone {
		t.Fatalf("第 1 轮已完成模型节点 status 应为 done(0)，实际 %d", firstDone.Status)
	}
	if secondRunning.Status != daosvc.TraceRunning {
		t.Fatalf("第 2 轮执行中模型节点 status 应为 running(1)，实际 %d", secondRunning.Status)
	}
}

// TestTraceRecorder_OnlyLatestToolsNodeRunning 覆盖「刷新后只有当前节点呼吸」的不变量：
// 若某轮 tools 节点的 done 事件丢失（done 事件未到达 / 中途异常），该节点会残留 status=1。
// 当新一轮 tools 节点开始执行时，录制器须把残留 running 的旧节点置为完成，保证任意时刻
// chat_events 里至多一个「正在执行」节点——刷新后旧轮次节点不再与当前节点同时高亮呼吸。
func TestTraceRecorder_OnlyLatestToolsNodeRunning(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec := newTraceRecorder(conv, sid, "t1")
	rec.flushEvery = 0

	tool1 := nodeExecGuid("run-1", "n-tool", 1)
	tool2 := nodeExecGuid("run-1", "n-tool", 3) // step 取不同值（与引擎全局 execCount 同口径）

	// 第 1 轮 tools 节点开始执行，但 done 事件 NEVER 到达（模拟丢失）
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-tool", "nodeType", "tools", "taskDesc", "执行工具",
		"status", "running", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.TOOL_END, "id", "c1", "name", "create_files", "output", "工具结果1"))

	// 第 2 轮 tools 节点开始执行（此时第 1 轮残留 running 应被收尾）
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-tool", "nodeType", "tools", "taskDesc", "执行工具",
		"status", "running", "step", 3))

	rec.awaitWrites()
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	var first, second *daosvc.MessageRow
	for _, r := range rows {
		if r.Role != daosvc.RoleTraceNode {
			continue
		}
		if r.Guid == tool1 {
			first = r
		}
		if r.Guid == tool2 {
			second = r
		}
	}
	if first == nil {
		t.Fatal("缺少第 1 轮 tools 节点行")
	}
	if second == nil {
		t.Fatal("缺少第 2 轮 tools 节点行")
	}
	// 关键断言：第 1 轮残留 running 的旧节点被新节点开始执行时收尾为 done(0)，
	// 第 2 轮新节点保持 running(1) —— 刷新后只有第 2 轮节点呼吸。
	if first.Status != daosvc.TraceDone {
		t.Fatalf("第 1 轮残留 running 的节点应被收尾为 done(0)，实际 %d", first.Status)
	}
	if second.Status != daosvc.TraceRunning {
		t.Fatalf("第 2 轮执行中节点应仍 running(1)，实际 %d", second.Status)
	}
}

// TestTraceRecorder_RoundStamping 覆盖按轮归组的前置条件：录制器随 ROUND 事件记录当前轮次，
// 该轮所有轨迹行（节点/输出/分支）都打上同一 round，供刷新/切会话后按轮渲染对齐实时「第 N / M 轮」。
// 轮次切换后新节点行 round 应更新，且不与上一轮串写。
func TestTraceRecorder_RoundStamping(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec := newTraceRecorder(conv, sid, "t1")
	rec.flushEvery = 0

	// 第 1 轮
	rec.OnEvent(agentsvc.Of(agentsvc.ROUND, "round", 1, "max", 3))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "running", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "done", "step", 1, "hasToolCalls", true))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-tool", "nodeType", "tools", "taskDesc", "执行工具",
		"status", "running", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-tool", "nodeType", "tools", "taskDesc", "执行工具",
		"status", "done", "step", 1, "output", "工具结果"))

	// 第 2 轮
	rec.OnEvent(agentsvc.Of(agentsvc.ROUND, "round", 2, "max", 3))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "running", "step", 2))
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-1", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "done", "step", 2, "hasToolCalls", false, "output", "最终答复"))

	rec.awaitWrites()
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("两轮共应落 5 条轨迹行（轮1: 模型节点+工具节点+工具输出；轮2: 模型节点+最终输出），实际 %d", len(rows))
	}
	// 按轮统计：第 1 轮 3 行、第 2 轮 2 行
	r1, r2 := 0, 0
	for _, r := range rows {
		switch r.Round {
		case 1:
			r1++
		case 2:
			r2++
		default:
			t.Fatalf("轨迹行 round 应为 1 或 2，实际 %d", r.Round)
		}
	}
	if r1 != 3 || r2 != 2 {
		t.Fatalf("按轮分布应为 第1轮3行/第2轮2行，实际 %d/%d", r1, r2)
	}
}

// TestTraceRecorder_RoundFromNodeRunFrame 锁定「node_run 帧自带 round 时以帧为准」：
// 引擎的 ROUND 帧要等 ModelStep 开头才发，比本轮模型节点的 running 帧晚一个模型往返。
// 只靠 ROUND 事件推 round，就会把同一次执行拆成「节点行 round=0 / 输出行 round=1」，
// 刷新按轮归位因此错位（用户截图：画布 run 刷新后所有轮次挤进一条回复）。
// 这里刻意**不发任何 ROUND 帧**，只喂带 round 的 node_run，复现新引擎的下发顺序。
func TestTraceRecorder_RoundFromNodeRunFrame(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec := newTraceRecorder(conv, sid, "t1")
	rec.flushEvery = 0

	node := func(id, typ, name, status string, step, round int) {
		rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
			"runId", "run-1", "nodeId", id, "nodeType", typ, "taskDesc", name,
			"status", status, "step", step, "round", round))
	}
	// 第 1 轮：意图识别（首个模型调用之前，引擎给 round=0）→ 任务处理（round=1）
	node("n-intent", "intent", "意图识别", "running", 1, 0)
	node("n-intent", "intent", "意图识别", "done", 1, 0)
	node("n-model", "model", "任务处理", "running", 2, 1)
	node("n-model", "model", "任务处理", "done", 2, 1)
	// 第 2 轮：同一个模型节点再次执行，帧里的 round 递增
	node("n-model", "model", "任务处理", "running", 3, 2)
	node("n-model", "model", "任务处理", "done", 3, 2)

	rec.awaitWrites()
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	byExec := map[string]int{} // 一次执行（节点行 guid）→ 该行族的 round
	for _, r := range rows {
		k := r.Guid
		if r.ParentID != "" {
			k = r.ParentID
		}
		if prev, ok := byExec[k]; ok && prev != r.Round {
			t.Fatalf("同一次执行 %s 的轨迹行 round 不一致（%d vs %d）：节点行与输出行会被拆到两条消息下", k, prev, r.Round)
		}
		byExec[k] = r.Round
	}
	if got := byExec[nodeExecGuid("run-1", "n-model", 2)]; got != 1 {
		t.Fatalf("第 1 轮模型节点整次执行应打 round=1，实际 %d", got)
	}
	if got := byExec[nodeExecGuid("run-1", "n-model", 3)]; got != 2 {
		t.Fatalf("第 2 轮模型节点整次执行应打 round=2，实际 %d", got)
	}
	// 意图识别在首个模型调用之前，帧内 round=0：留 0 即可（刷新侧归入第 1 轮），不得被后续轮次污染
	if got := byExec[nodeExecGuid("run-1", "n-intent", 1)]; got != 0 {
		t.Fatalf("意图识别应留在 round=0（刷新侧归第 1 轮），实际 %d", got)
	}
}

// TestJudgeTextIntentNotPrintedAsFail 意图分流节点的 judge_json 里只有分类标签
// （`{"intent":"…","raw":…}`，压根没有 pass 字段）。judgeText 若不看 intent，
// `j.Bool("pass")` 会把缺失字段读成 false，于是每个意图节点都被印成「判定：未通过」——
// 而它实际 Pass=true、路由正常命中，用户据此以为分类失败。
func TestJudgeTextIntentNotPrintedAsFail(t *testing.T) {
	cases := []struct{ judge, want string }{
		{`{"intent":"问答","raw":"{\"intent\":\"问答\"}"}`, "识别意图：问答"},
		{`{"intent":"","raw":"看不懂"}`, "意图未识别（走默认走向）"},
		{`{"intent":"   "}`, "意图未识别（走默认走向）"},
		// 判定类节点保持原口径。
		{`{"pass":true,"score":92,"issues":["缺索引","超时"]}`, "判定：通过 · 分数 92 · 缺索引；超时"},
		{`{"pass":false,"score":30}`, "判定：未通过 · 分数 30"},
		{`{"pass":true}`, "判定：通过"},
		// 空/非 JSON 交给上层回落（错误原因或「已生成最终回复」）。
		{"", ""},
		{"不是 JSON", ""},
	}
	for _, c := range cases {
		if got := judgeText(c.judge); got != c.want {
			t.Fatalf("judgeText(%s) = %q，期望 %q", c.judge, got, c.want)
		}
	}
	// intent 分支绝不能漏进 pass 口径（回归防线：把 intent 判断删掉即复现原缺陷）。
	if s := judgeText(`{"intent":"代码"}`); strings.Contains(s, "判定") || strings.Contains(s, "未通过") {
		t.Fatalf("意图节点被印成判定文案：%q", s)
	}
}
