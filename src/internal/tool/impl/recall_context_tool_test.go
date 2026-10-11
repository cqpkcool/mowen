package impl

import (
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件锁定 recall_context（副仓召回工具）的契约。
//
// 它要解决的根因：上下文里被清理/截断的旧工具输出，此前唯一的指引是「用相同参数重新调用该工具」。
// 对 npm test / git commit / write_file 这类不幂等调用，重放要么改动状态、要么复现不出同样输出。
// 副仓（context_archives）在截断**之前**就存了原文，此前只有「每轮按用户提问被动注入」这一个出口，
// 模型自己发现「我看到的这条是残缺的」时无路可走。本工具把那段原文变成**可寻址**的纯读取。
//
// 因此下面这组断言分两类：
//   - 寻址：模型已经看到的三种标识（call_id / seq / tool_name / query）都必须能落到同一条原文上；
//   - 不伤害：只读（不得重新执行任何东西）、且**不得**因为召回把刚省下的窗口再吃回去（预算必夹）。

const recallSecretTail = "FATAL: ECONNREFUSED 127.0.0.1:6391"

// recallFixture 起一个真实 SQLite 副仓（走 dao.Factory，不 mock DAO）。
//
// 为什么用真库而不是 stub：本工具的全部价值都在于「读到的确实是截断前那份原文」，
// 而 seq 由 DAO 在插入临界区内分配、ListArchive 按 seq 升序返回。mock 掉这两点，
// 测试就变成了自证——把 row.Seq 当成入参喂回去，永远测不出寻址错位。
type recallFixture struct {
	ctx *tsvc.ToolContext
	sid string
}

func newRecallFixture(t *testing.T, rows ...*daosvc.ContextArchiveRow) *recallFixture {
	t.Helper()
	dir := t.TempDir()
	f, err := dao.NewFactory(dir + "/worker.db")
	if err != nil {
		t.Fatalf("NewFactory 失败: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })

	w, err := f.Workers.Create(&daosvc.Worker{Name: "recall-" + strings.ReplaceAll(t.Name(), "/", "_"), WorkingDir: dir})
	if err != nil {
		t.Fatalf("create worker 失败: %v", err)
	}
	sid := "sess-" + strings.ReplaceAll(t.Name(), "/", "_")
	if _, err = f.Sessions.Ensure(sid, w.ID, "召回契约", "agent"); err != nil {
		t.Fatalf("ensure session 失败: %v", err)
	}
	for i, r := range rows {
		r.SessionID = sid
		if r.Kind == "" {
			r.Kind = "tool"
		}
		if r.ToolCallID == "" {
			r.ToolCallID = "call-fixture-" + strconv.Itoa(i+1)
		}
		if r.Size == 0 {
			r.Size = len([]rune(r.Content))
		}
		f.Conversations.AppendArchive(r)
	}
	// 副仓的 seq 由 DAO 在取号临界区里分配（夹具这些行没带 seq），按插入顺序应为 1..n。
	// 三个读数一起核：minSeq 必须是 1、maxSeq 必须等于行数——这正是「seq 稠密且同号唯一」，
	// 写入侧的条数上限靠这一个性质把「允许存活的跨度」当成「存活的条数」。
	// 空档那一例三条读数都应是 0（ArchiveStat 用 COALESCE 兜空表），不是 1/0/0 那种半吊子。
	wantMin := 1
	if len(rows) == 0 {
		wantMin = 0
	}
	minSeq, maxSeq, cnt, err := f.Conversations.ArchiveStat(sid)
	if err != nil {
		t.Fatalf("夹具自证用的状态读数取不到（sid=%s）：%v", sid, err)
	}
	if cnt != len(rows) || maxSeq != len(rows) || minSeq != wantMin {
		t.Fatalf("夹具落库不完整或 seq 不稠密：行数=%d 最大 seq=%d 最小 seq=%d，期望最小 %d、号段 1..%d",
			cnt, maxSeq, minSeq, wantMin, len(rows))
	}
	return &recallFixture{ctx: tsvc.New(dir, w.ID, sid, f.Conversations, nil, nil), sid: sid}
}

func (fx *recallFixture) run(t *testing.T, args jsonx.Object) string {
	t.Helper()
	out, err := NewRecallContextTool(nil).Execute(args, fx.ctx)
	if err != nil {
		t.Fatalf("召回工具不应返回 error（软失败走文本），实际 err=%v", err)
	}
	return out
}

// logOutput 造 n 行日志，末行是关键失败原因（截断最容易被砍掉的就是它）。
func logOutput(n int) string {
	var sb strings.Builder
	for i := 1; i <= n; i++ {
		sb.WriteString("step-" + strconv.Itoa(i) + " ok\n")
	}
	sb.WriteString(recallSecretTail + "\n")
	return sb.String()
}

// ------------------------------------------------------------ 寻址

func TestRecallContext_ByCallIDReturnsFullOriginal(t *testing.T) {
	fx := newRecallFixture(t,
		&daosvc.ContextArchiveRow{ToolName: "run_terminal_cmd", Content: logOutput(3), ArgsBrief: `{"command":"npm test"}`},
		&daosvc.ContextArchiveRow{ToolName: "grep", Content: "另一条无关的输出\n"},
	)
	rows := mustListArchive(t, fx)
	out := fx.run(t, jsonx.NewObject().Put("call_id", rows[0].ToolCallID))

	if !strings.Contains(out, recallSecretTail) {
		t.Fatalf("按 call_id 必须取回**完整**原文（含末行失败原因），got:\n%s", out)
	}
	if !strings.Contains(out, "第 "+strconv.Itoa(rows[0].Seq)+" 次工具调用") {
		t.Fatalf("必须回显副仓 seq，让模型知道这是第几次调用，got:\n%s", firstRunies(out, 200))
	}
	if !strings.Contains(out, "run_terminal_cmd") || !strings.Contains(out, `{"command":"npm test"}`) {
		t.Fatalf("必须带上工具名与当时的参数预览，got:\n%s", firstRunies(out, 200))
	}
	// 时序标注：模型必须能分辨「这是历史存档」而不是「刚执行完」。
	if !strings.Contains(out, "历史") || !strings.Contains(out, "不是本轮新执行") {
		t.Fatalf("必须显式标注这是历史存档而非本轮新结果，got:\n%s", firstRunies(out, 300))
	}
	if strings.Contains(out, "另一条无关的输出") {
		t.Fatalf("按 call_id 精确取回时不得混入其它存档")
	}
}

func TestRecallContext_BySeq(t *testing.T) {
	fx := newRecallFixture(t,
		&daosvc.ContextArchiveRow{ToolName: "read_file", Content: "第一条内容\n"},
		&daosvc.ContextArchiveRow{ToolName: "list_dir", Content: "第二条内容-with-marker\n"},
	)
	out := fx.run(t, jsonx.NewObject().Put("seq", 2))
	if !strings.Contains(out, "第二条内容-with-marker") || strings.Contains(out, "第一条内容") {
		t.Fatalf("seq=2 必须命中第 2 条存档，got:\n%s", out)
	}
	if !strings.Contains(out, "list_dir") {
		t.Fatalf("应回显命中条目的工具名，got:\n%s", firstRunies(out, 200))
	}
}

func TestRecallContext_ByToolNameTakesLatest(t *testing.T) {
	fx := newRecallFixture(t,
		&daosvc.ContextArchiveRow{ToolName: "run_terminal_cmd", Content: "旧的一次 npm test\n"},
		&daosvc.ContextArchiveRow{ToolName: "grep", Content: "无关\n"},
		&daosvc.ContextArchiveRow{ToolName: "run_terminal_cmd", Content: "新的一次 npm test，末行:" + recallSecretTail + "\n"},
	)
	out := fx.run(t, jsonx.NewObject().Put("tool_name", "run_terminal_cmd"))
	if !strings.Contains(out, "新的一次") || strings.Contains(out, "旧的一次") {
		t.Fatalf("单独给 tool_name 应取该工具**最近**一次（seq 最大），got:\n%s", out)
	}
}

func TestRecallContext_ByQueryReusesRecallEngine(t *testing.T) {
	fx := newRecallFixture(t,
		&daosvc.ContextArchiveRow{ToolName: "run_terminal_cmd", Content: "redis 连接被拒绝 127.0.0.1:6391 " + strings.Repeat("padding ", 200) + recallSecretTail},
		&daosvc.ContextArchiveRow{ToolName: "list_dir", Content: "目录清单 a.go b.go"},
	)
	out := fx.run(t, jsonx.NewObject().Put("query", "redis 连接被拒绝 6391"))
	if !strings.Contains(out, "[召回记忆") {
		t.Fatalf("query 路径应与每轮被动注入用同一套块文案，got:\n%s", firstRunies(out, 200))
	}
	if !strings.Contains(out, "run_terminal_cmd") {
		t.Fatalf("召回块应标出命中条目的工具名，got:\n%s", firstRunies(out, 300))
	}
	// 主动召回不做「窗口里已有就不注入」的去重：visible 必须传空。
	if strings.Contains(out, "目录清单") {
		t.Fatalf("与 query 无关的另一条存档不应出现在片段正文里")
	}
}

func TestRecallContext_UnknownIdentifiersAreSoftFailures(t *testing.T) {
	fx := newRecallFixture(t, &daosvc.ContextArchiveRow{ToolName: "grep", Content: "x\n"})
	if out := fx.run(t, jsonx.NewObject().Put("call_id", "call-not-exist")); !strings.Contains(out, "未找到") {
		t.Fatalf("未知 call_id 应给出「未找到」并引导改用 query，got:\n%s", out)
	}
	if out := fx.run(t, jsonx.NewObject().Put("seq", 99)); !strings.Contains(out, "未找到") {
		t.Fatalf("未知 seq 应给出「未找到」，got:\n%s", out)
	}
	if out := fx.run(t, jsonx.NewObject().Put("tool_name", "nope")); !strings.Contains(out, "未找到") {
		t.Fatalf("未知 tool_name 应给出「未找到」，got:\n%s", out)
	}
	if out := fx.run(t, jsonx.NewObject()); !strings.Contains(out, "call_id") || !strings.Contains(out, "seq") {
		t.Fatalf("一个键都没给时必须回显可用寻址方式与存档规模，got:\n%s", out)
	}
}

// ------------------------------------------------------------ 行窗口

func TestRecallContext_LineWindow(t *testing.T) {
	var sb strings.Builder
	for i := 1; i <= 600; i++ {
		sb.WriteString("L" + strconv.Itoa(i) + "\n")
	}
	fx := newRecallFixture(t, &daosvc.ContextArchiveRow{ToolName: "read_file", Content: sb.String()})

	out := fx.run(t, jsonx.NewObject().Put("seq", 1).Put("offset_line", 500).Put("max_lines", 10))
	if !strings.Contains(out, "L500\n") || !strings.Contains(out, "L509") {
		t.Fatalf("应返回第 500-509 行，got:\n%s", firstRunies(out, 400))
	}
	if strings.Contains(out, "L499\n") || strings.Contains(out, "L510\n") {
		t.Fatalf("行窗口越界（含上了界外或下界外的行），got:\n%s", firstRunies(out, 400))
	}
	if !strings.Contains(out, "offset_line=510") {
		t.Fatalf("必须给出续读指引（下一段从第几行），got:\n%s", firstRunies(out, 400))
	}
	// offset 越过文件末尾：软失败并告知总行数。
	if o := fx.run(t, jsonx.NewObject().Put("seq", 1).Put("offset_line", 10000)); !strings.Contains(o, "共 601 行") {
		t.Fatalf("offset 越界应回显总行数，got:\n%s", o)
	}
}

func TestRecallContext_MaxLinesIsCapped(t *testing.T) {
	var sb strings.Builder
	for i := 1; i <= recallMaxLinesCap+50; i++ {
		sb.WriteString("V" + strconv.Itoa(i) + "\n")
	}
	fx := newRecallFixture(t, &daosvc.ContextArchiveRow{ToolName: "read_file", Content: sb.String()})
	// 模型传一个天文数字的 max_lines：必须夹到上限，否则「召回」就成了窗口泄漏口。
	out := fx.run(t, jsonx.NewObject().Put("seq", 1).Put("max_lines", 1_000_000_000))
	if !strings.Contains(out, "-"+strconv.Itoa(recallMaxLinesCap)+" 行") {
		t.Fatalf("max_lines 未夹到上限 %d，got:\n%s", recallMaxLinesCap, firstRunies(out, 300))
	}
	if strings.Contains(out, "V"+strconv.Itoa(recallMaxLinesCap+1)+"\n") {
		t.Fatalf("夹取后不得出现上限之后的行")
	}
}

// ------------------------------------------------------------ 预算

func TestRecallContext_RespectsTokenBudget(t *testing.T) {
	// 400 行 × 每行约 1KB，单次召回若原样返回就是 ~40 万字符（约 40 万 token）。
	var line strings.Builder
	for i := 0; i < 120; i++ {
		line.WriteString("连接超时排查日志 connection refused retrying ")
	}
	var sb strings.Builder
	for i := 1; i <= 400; i++ {
		sb.WriteString("row" + strconv.Itoa(i) + ":" + line.String() + "\n")
	}
	full := sb.String()
	fx := newRecallFixture(t, &daosvc.ContextArchiveRow{ToolName: "run_terminal_cmd", Content: full})

	out := fx.run(t, jsonx.NewObject().Put("seq", 1))
	got := buildmessage.EstimateTokens(out)
	if got > defaultRecallMaxTokens+500 {
		t.Fatalf("召回正文未夹进 token 预算：got=%d budget=%d", got, defaultRecallMaxTokens)
	}
	if got < 500 {
		t.Fatalf("预算夹取不应把召回压成几乎空（说明裁剪写错了），got=%d", got)
	}
	if !strings.Contains(out, "原始共") {
		t.Fatalf("裁剪后必须回显原始规模，让模型知道看到的是残缺版本，got:\n%s", firstRunies(out, 300))
	}
	// 召回侧的裁剪口径必须与回喂截断同源：日志类要保尾（尾部才是失败原因）。
	if !strings.Contains(out, "row400:") && !strings.Contains(out, "row39") {
		t.Fatalf("日志类存档被裁剪时必须保住尾部（保头丢尾正是被根治的失效模式），got:\n%s", firstRunies(out, 300))
	}
}

// ------------------------------------------------------------ 环境缺失时的软失败

func TestRecallContext_NoPersistenceLayerDegrades(t *testing.T) {
	ctx := tsvc.Of(t.TempDir()) // Of: 无 DAO、无会话
	out, err := NewRecallContextTool(nil).Execute(jsonx.NewObject().Put("seq", 1), ctx)
	if err != nil {
		t.Fatalf("未接持久层应是软失败（不能让一次召回把该轮工具调用判死），err=%v", err)
	}
	if !strings.Contains(out, "召回不可用") || !strings.Contains(out, "重新调用") {
		t.Fatalf("必须告诉模型退路（改回重新调用原工具），got:\n%s", out)
	}
}

func TestRecallContext_EmptySessionIDDegrades(t *testing.T) {
	fx := newRecallFixture(t, &daosvc.ContextArchiveRow{ToolName: "grep", Content: "x\n"})
	blank := tsvc.New(fx.ctx.WorkingDir(), "", "   ", fx.ctx.ConversationDao(), nil, nil)
	out, err := NewRecallContextTool(nil).Execute(jsonx.NewObject().Put("seq", 1), blank)
	if err != nil || !strings.Contains(out, "会话 id 为空") {
		t.Fatalf("会话 id 为空应软失败并说明原因，out=%q err=%v", firstRunies(out, 120), err)
	}
}

func TestRecallContext_NoArchivesYet(t *testing.T) {
	fx := newRecallFixture(t)
	out := fx.run(t, jsonx.NewObject().Put("query", "任意关键词"))
	if !strings.Contains(out, "没有历史存档") {
		t.Fatalf("尚无存档时应说明原因（含开关被关闭的可能），got:\n%s", out)
	}
}

// ------------------------------------------------------------ 策略可见性

func TestRecallContext_IsReadOnlyVisibleInAskMode(t *testing.T) {
	tool := NewRecallContextTool(nil)
	if tool.Name() != "recall_context" {
		t.Fatalf("工具名漂移: %s", tool.Name())
	}
	// 只读是硬性契约：召回绝不能重新执行任何命令（不幂等调用重放会改动状态）。
	if !tool.ReadOnly() {
		t.Fatalf("recall_context 必须是只读工具，否则 ask/plan 模式下会真的重跑历史命令")
	}
	if !tsvc.PolicyReadOnly.Allow(tool) {
		t.Fatalf("只读策略下必须可见，否则 ask 模式拿不到召回能力")
	}
	// 参数规格齐备且全部可选（三选一定位，不能把某个键设成 required）。
	spec := tool.Spec()
	fn := spec.Obj("function")
	if fn == nil {
		t.Fatalf("Spec 缺少 function: %s", spec.String())
	}
	params := fn.Obj("parameters")
	if got := params.Arr("required"); got.Size() != 0 {
		names := make([]string, 0, got.Size())
		for i := 0; i < got.Size(); i++ {
			names = append(names, got.Str(i))
		}
		t.Fatalf("召回参数不应有必填项（任一寻址键即可），required=%v", names)
	}
	props := params.Obj("properties")
	for _, k := range []string{"call_id", "seq", "query", "tool_name", "offset_line", "max_lines"} {
		if props.Obj(k) == nil {
			t.Fatalf("参数规格缺少 %s，模型将无法用该寻址键", k)
		}
	}
	if !strings.Contains(fn.Str("description"), "不会重新执行") {
		t.Fatalf("描述必须点明「纯读取、不会重新执行」，否则模型仍会优先选择重跑命令")
	}
}

// mustListArchive 取回夹具里的存档行（拿 DAO 分配的 seq / call_id 作为寻址入参）。
func mustListArchive(t *testing.T, fx *recallFixture) []*daosvc.ContextArchiveRow {
	t.Helper()
	rows, err := fx.ctx.ConversationDao().ListArchive(fx.sid, 0)
	if err != nil {
		t.Fatalf("ListArchive 失败: %v", err)
	}
	if len(rows) == 0 {
		t.Fatalf("夹具未落任何存档")
	}
	return rows
}

func firstRunies(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
