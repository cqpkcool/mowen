package handler

// 历史分页这一族的归属格与装配格。
//
// 最硬的一格是**分页不许改变轨迹归属**：attachTraceRows 拿到的 rows 就是这一页，而它把轨迹行
// 挂到「该 task 的第 k 条 assistant」上。一页的行数有硬天花板（DAO ListHistoryTailPage），
// 一轮多到装不进一页时页边界就从中间把它切开 —— 于是「页内第 1 条 assistant」不再等于第 1 轮，
// 归属要靠时间锚点平移（roundBaseAt）。切错了不会报错，只会刷新后节点串轮（attach_trace.go
// 顶部那段注释反复防的那类错）。
//
// 这一族用例的比法都是「拿整段历史的归属当基准」而不是自己另算一遍期望值：基准与断言同源，
// 规范若错两边一起错，但至少不会因为分页而分叉。中切那一格另外用**显式写入的 CreatedAt** 造时间线
// —— 锚点比的是时间，拿 tight loop 里挤在同一毫秒的行当夹具，测的是时钟不是逻辑。
// 最后那格（TestHistoryQueryGateByWorkerSessionOwnership）不在这套比法里：它走真路由量读侧身份闸，
// 因为那条判据吃的是「路径 workerId + 查询 sessionId」两个来源，只有 HTTP 层能把它们配成不同 worker。

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	wsvc "github.com/mowen/mowen-go/src/internal/web/services"
)

// seedRoundTurn 造一轮：一句 user + 每轮模型调用各一条 assistant，并按 round 列落轨迹行。
// 行数 = 1 + rounds（与 loop_session.ModelStep 每轮 AppendAssistant 的生产形状一致）。
// 时间交给 DAO 自己填（同毫秒也无妨：这一族只有中切那格在意时间）。
func seedRoundTurn(t *testing.T, conv daosvc.IConversationDao, sid, taskID, runID string, rounds int) {
	t.Helper()
	seedRoundTurnTimed(t, conv, sid, taskID, runID, rounds, 0)
}

// seedRoundTurnTimed 与 seedRoundTurn 同一个形状，差别是时间由调用方给定（base<=0 时退回系统时钟）。
//
// 一轮内部按生产先后落行：节点行 → 输出行 → assistant（模型调用完成后才 AppendAssistant），
// 时间也按这个序递进：第 r 轮的锚点 a_r = base+1000r-500、它自己的 assistant c_r = base+1000r，
// 于是 a_r < c_r < a_{r+1} 成立（每轮相隔 1000，同轮内锚点早 500）。roundBaseAt 判的就是这个
// 不等式，夹具必须把它写成真的，不能指望同毫秒的巧合。
func seedRoundTurnTimed(t *testing.T, conv daosvc.IConversationDao, sid, taskID, runID string, rounds int, base int64) {
	t.Helper()
	ts := func(offs int64) int64 {
		if base <= 0 {
			return 0 // 交给 DAO 填当前时间（用例不比较时间时用这一支）
		}
		return base + offs
	}
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: taskID, Role: "user",
		Content: taskID + " 提问", CreatedAt: ts(0)})
	for r := 1; r <= rounds; r++ {
		g := nodeExecGuid(runID, "n-model", r)
		conv.AppendChatLogRow(&daosvc.MessageRow{
			SessionID: sid, TaskID: taskID, Role: daosvc.RoleTraceNode, Name: "模型思考", Guid: g,
			Status: daosvc.TraceDone, Round: r, CreatedAt: ts(int64(r)*1000 - 500),
		})
		conv.AppendChatLogRow(&daosvc.MessageRow{
			SessionID: sid, TaskID: taskID, Role: daosvc.RoleTraceOutput, Name: "模型思考", Guid: g + ":out",
			ParentID: g, Content: "产出" + strconv.Itoa(r), Status: daosvc.TraceDone, Round: r,
			CreatedAt: ts(int64(r)*1000 - 400),
		})
		conv.AppendMessage(&daosvc.MessageRow{
			SessionID: sid, TaskID: taskID, Role: "assistant", Content: taskID + " 第" + strconv.Itoa(r) + "轮答复",
			CreatedAt: ts(int64(r) * 1000),
		})
	}
}

// traceShape 把一组消息行里每条 assistant 的轨迹归属抽成可比较的指纹：task + 首轮号/总轮数/轨迹行数。
// seq 不进指纹：分页本来就会换掉页内行的起点，要比的是归属不是位置。
func traceShape(arr jsonx.Array) []string {
	var out []string
	for _, o := range arr.Objects() {
		if o.Str("role") != "assistant" {
			continue
		}
		out = append(out, o.Str("taskId")+":r"+strconv.Itoa(o.Int("round"))+"/"+strconv.Itoa(o.Int("roundTotal"))+
			"×"+strconv.Itoa(o.Arr("traceRows").Size()))
	}
	return out
}

// wholeHistoryShape 整段一次装配时的归属基准（今天线上刷新之前的行为）。
func wholeHistoryShape(t *testing.T, h *WorkerHandler, conv daosvc.IConversationDao, sid string) []string {
	t.Helper()
	base := jsonx.NewArray()
	rows, err := conv.ListHistory(sid, 0, 0)
	if err != nil {
		t.Fatalf("基准取数失败: %v", err)
	}
	for _, r := range rows {
		base.Add(r.ToJSON())
	}
	h.attachTraceRows(sid, rows, base)
	return traceShape(base)
}

func TestHistoryPageKeepsTraceRoundAnchors(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	seedRoundTurn(t, conv, sid, "t1", "run-1", 2)
	seedRoundTurn(t, conv, sid, "t2", "run-2", 2)

	want := wholeHistoryShape(t, h, conv, sid)
	if len(want) != 4 {
		t.Fatalf("基准应有 4 条 assistant（两转 × 两轮），实际 %v", want)
	}

	// 分页侧：limit=3 正好罩住 t2 那一轮（1 user + 2 assistant），t1 整轮在页外。
	page, hasOlder := h.historyJsonPage(sid, 0, 3)
	if !hasOlder {
		t.Fatal("t1 整轮还在页外，hasOlder 必须为真")
	}
	got := traceShape(page)
	if len(got) != 2 {
		t.Fatalf("页内应只有 t2 的两条 assistant，实际 %v", got)
	}
	for i := range got {
		if got[i] != want[2+i] {
			t.Fatalf("分页后轨迹归属与整段历史不一致：页内第 %d 条 = %s，基准同位 = %s（轮次串到别的消息底下了）",
				i, got[i], want[2+i])
		}
	}

	// 第二页：拿第一页的游标往回取，t1 的归属也必须与基准逐条相同。
	olderThan := historyPageEnvelope(page, hasOlder, sid).Int("olderThan")
	if olderThan <= 0 {
		t.Fatalf("信封没给出可用游标：olderThan=%d", olderThan)
	}
	page2, hasOlder2 := h.historyJsonPage(sid, olderThan, 3)
	if hasOlder2 {
		t.Fatal("翻到第二页已经没有更旧的了，还报 hasOlder 前端就会一直撞空页")
	}
	got2 := traceShape(page2)
	for i := range got2 {
		if got2[i] != want[i] {
			t.Fatalf("第二页轨迹归属与基准不一致：%s ≠ %s", got2[i], want[i])
		}
	}
}

// TestHistoryPageMidTurnCutKeepsRoundAnchors 页边界从一轮**中间**切开时的归属格。
//
// 这是硬天花板换来的新形状，也是整族最容易静默错的一格：一轮 4 轮模型调用、limit=2，
// 尾页只剩第 3、4 轮的 assistant。少平移量的两种错法都不报错：
//   · 照旧按「页内第 k 条 = 第 k 轮」挂 ⇒ 第 3 轮的轨迹挂到第 4 轮底下、第 1、2 轮的行无处可去；
//   · 把页外的轮次也算进分母 ⇒ roundTotal 与实时轨迹的「第 N / M 轮」对不上。
// 两页分别比基准，且第 2 页（含第 1、2 轮）也必须与基准相同 —— 只比尾页那一页判不出「平移量算反」。
func TestHistoryPageMidTurnCutKeepsRoundAnchors(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	// 一整轮 4 次模型调用，时间线显式写开（base=1_000_000：a_r < c_r < a_{r+1} 由 seedRoundTurnTimed 保证）。
	seedRoundTurnTimed(t, conv, sid, "t1", "run-1", 4, 1_000_000)
	want := wholeHistoryShape(t, h, conv, sid)
	if len(want) != 4 {
		t.Fatalf("基准应有 4 条 assistant，实际 %v", want)
	}

	page, hasOlder := h.historyJsonPage(sid, 0, 2)
	if !hasOlder {
		t.Fatal("4 条 assistant 只给 2 条，hasOlder 必须为真")
	}
	got := traceShape(page)
	if len(got) != 2 {
		t.Fatalf("天花板下尾页应只有第 3、4 轮两条 assistant，实际 %v", got)
	}
	for i := range got {
		if got[i] != want[2+i] {
			t.Fatalf("切开一轮后尾页的归属与基准不一致：页内第 %d 条 = %s，基准同位 = %s", i, got[i], want[2+i])
		}
	}

	before := historyPageEnvelope(page, hasOlder, sid).Int("olderThan")
	page2, hasOlder2 := h.historyJsonPage(sid, before, 2)
	if !hasOlder2 {
		t.Fatal("第二页页外还留着提问那一行，hasOlder 必须为真（天花板下页数与 limit 一致，报假就是跳行）")
	}
	got2 := traceShape(page2)
	if len(got2) != 2 {
		t.Fatalf("第二页应有第 1、2 轮两条 assistant，实际 %v", got2)
	}
	for i := range got2 {
		if got2[i] != want[i] {
			t.Fatalf("第二页的归属与基准不一致：%s ≠ %s", got2[i], want[i])
		}
	}
}

func TestHistoryPageEnvelopeShape(t *testing.T) {
	arr := jsonx.NewArray()
	arr.Add(jsonx.ParseObject(`{"role":"user","seq":7}`))
	arr.Add(jsonx.ParseObject(`{"role":"assistant","seq":9}`))

	env := historyPageEnvelope(arr, true, "s-env")
	if env.Arr("items").Size() != 2 || env.Int("olderThan") != 7 {
		t.Fatalf("信封必须带 items 与页内最小 seq 作游标，实际 %s", env.JSON())
	}
	if !env.Bool("hasOlder") {
		t.Fatal("hasOlder 原样透传")
	}
	// sessionId 是这一族新加的那半边：前端「这页属不属于当前会话」只能吃这个键，
	// 键没了不报错，只是那条判据当场退化成放行（详见前端 historyPageIsMine）。
	if env.Str("sessionId") != "s-env" {
		t.Fatalf("信封必须点名会话，实际 %s", env.JSON())
	}
	// 没有更旧的一页时游标必须归零：留着它，前端会拿一枚已在屏上的 seq 再拉一页重复内容。
	closed := historyPageEnvelope(arr, false, "s-env")
	if closed.Int("olderThan") != 0 || closed.Bool("hasOlder") {
		t.Fatalf("关门那半必须把游标抹掉，实际 %s", closed.JSON())
	}
}

// TestHistoryPageFrameCarriesSession 内嵌帧（同步 /chat、DONE、泵尾合成）那一路的装配。
//
// sessionId 这一格看着小，其实是前端整条判据的地基：分页后「页里找不到屏上那句更旧的话」是常态，
// 旧的正文子串判据会天天把合法重建拦掉，替换它的两条判据里「这页属不属于当前会话」只能靠这个字段。
func TestHistoryPageFrameCarriesSession(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}
	seedRoundTurn(t, conv, sid, "t1", "run-1", 2)

	frame := h.historyPageFrame(sid)
	if frame.Str("sessionId") != sid {
		t.Fatalf("帧必须点名自己属于哪个会话，实际 %s", frame.JSON())
	}
	if frame.Arr("items").Size() == 0 {
		t.Fatal("items 为空：会话里有消息，帧却没带上")
	}
	if frame.Bool("hasOlder") {
		t.Fatal("全装进一页里了还报 hasOlder，前端会多问一次空页")
	}
	// 空会话也要给一个形状完整的信封（items 是空数组而不是 null）：前端按 page.items.length 判，
	// 缺键与空数组都得走「不重建」，但不能因为装配缺一半而静默走到别的分支。
	empty := h.historyPageFrame("s-nope")
	if empty.Arr("items") == nil || empty.Arr("items").Size() != 0 {
		t.Fatalf("空会话的信封也必须带 items 数组，实际 %s", empty.JSON())
	}
}

// TestHistoryReconnectFrameEndsAtNewestQuestion 重连帧必须**以最新那句提问收尾**，在飞那轮的行一格都不许带。
//
// 旧写法是「取最新一页 → 页内找最后一条 user → 砍掉它之后的行」。页有硬天花板之后这条路会静默失效：
// 夹具故意让在飞那一轮的 assistant 数超过一整页（1 句提问 + 20 条 assistant，historyTailPage=13），
// 于是最新那一页里一条 user 都没有 ⇒ lastUser=-1 ⇒ 一格都不截 ⇒ 在飞那轮被整帧下发，
// 随后 delta 帧再画一遍（同一轮两串气泡）。新写法把窗口直接锚在 LastUserSeq+1 上，那些行天然在页外。
// 上面那句「最新一页里没有 user」也用断言钉住：它是旧写法失效的前提，前提没了这格就白测。
func TestHistoryReconnectFrameEndsAtNewestQuestion(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	seedRoundTurn(t, conv, sid, "t1", "run-1", 2)
	seedRoundTurn(t, conv, sid, "t2", "run-2", 20) // 在飞那一轮：21 行 > 一页 13 行

	full := h.historyPageFrame(sid)
	if full.Arr("items").Size() > historyTailPage {
		t.Fatalf("内嵌帧没吃到硬天花板：limit=%d 却给了 %d 行", historyTailPage, full.Arr("items").Size())
	}
	sawUser := false
	for _, o := range full.Arr("items").Objects() {
		if o.Str("role") == "user" {
			sawUser = true
		}
	}
	if sawUser {
		t.Fatal("夹具不成立：最新那一页本该一条 user 都没有（旧写法正是被这种页判成「不用截断」）")
	}

	rec := h.historyForReconnect(sid)
	items := rec.Arr("items")
	if items.Size() == 0 {
		t.Fatal("重连帧给了空页：会话里明明有提问")
	}
	if items.Obj(items.Size()-1).Str("role") != "user" {
		t.Fatalf("重连帧必须以最新那句提问收尾（其后由 delta 重建），实际末行 role=%s，共 %d 行",
			items.Obj(items.Size()-1).Str("role"), items.Size())
	}
	for _, o := range items.Objects() {
		if o.Str("taskId") == "t2" && o.Str("role") != "user" {
			t.Fatalf("在飞那轮的 assistant 混进了重连帧（%s），随后 delta 会把它再画一遍", o.Str("content"))
		}
	}
	if rec.Bool("hasOlder") {
		t.Fatal("提问之前只剩 t1 那 3 行、全在一页里，不许报还有更旧的")
	}
	if rec.Int("olderThan") != 0 {
		t.Fatalf("关门那半必须把游标抹掉，实际 %d", rec.Int("olderThan"))
	}
	if rec.Str("sessionId") != sid {
		t.Fatal("重连帧也必须点名会话：它是唯一会「比屏上更旧」的那一帧，判据全靠这一格")
	}
}

// TestHistoryReconnectFramePagesBackLikeAnyFrame 长会话下的重连帧：仍旧是一页，游标与 hasOlder 照给。
//
// 锚点前移不等于这帧不再分页：提问之前还有一大段历史时，必须报 hasOlder 并给出可用游标，
// 否则用户在重连后根本翻不到更早的会话内容。
func TestHistoryReconnectFramePagesBackLikeAnyFrame(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	for i := 1; i <= 20; i++ {
		seedRoundTurn(t, conv, sid, "t"+strconv.Itoa(i), "run-"+strconv.Itoa(i), 2)
	}
	rec := h.historyForReconnect(sid)
	items := rec.Arr("items")
	if items.Size() != historyTailPage {
		t.Fatalf("60 行里以提问收尾的一页应正好 %d 行，实际 %d", historyTailPage, items.Size())
	}
	if items.Obj(items.Size()-1).Str("role") != "user" {
		t.Fatal("末行必须是提问：这帧的语义就是「到此为止，其后由 delta 重建」")
	}
	if !rec.Bool("hasOlder") {
		t.Fatal("提问之前还有整段会话，hasOlder 必须为真")
	}
	if rec.Int("olderThan") != items.Obj(0).Int("seq") {
		t.Fatalf("游标必须等于页首 seq，实际 olderThan=%d 页首=%d",
			rec.Int("olderThan"), items.Obj(0).Int("seq"))
	}
}

// TestRoundBaseAtUsesStrictLessThan 钉住 roundBaseAt 的比较符、「每轮只认首枚锚点」与零时间兜底。
//
// 写成 <= 会把「与这条 assistant 同一毫秒开跑的下一轮」也算进已完成轮次，于是平移多走一格、
// 轨迹整轮往后错一位挂到下一条消息上（不报错，只有刷新后节点串轮）。这一格刻意让第 2 轮的锚点
// 与传入的 assistant 时间同值：只有严格小于才给出 1，<= 给出 2。
func TestRoundBaseAtUsesStrictLessThan(t *testing.T) {
	mk := func(times ...int64) []*daosvc.MessageRow {
		rows := make([]*daosvc.MessageRow, 0, len(times))
		for _, ts := range times {
			rows = append(rows, &daosvc.MessageRow{Role: "assistant", CreatedAt: ts})
		}
		return rows
	}
	seg := mk(1000, 1100, 2000) // 第 1 轮两枚轨迹行（1000 起点、1100 第二次调用），第 2 轮起点 2000
	rounds := []int{1, 1, 2}
	if got := roundBaseAt(seg, rounds, 2000); got != 1 {
		t.Fatalf("同毫秒开跑的下一轮不该计入平移量：期望 1，实际 %d（比较符写成 <= 就是 2）", got)
	}
	if got := roundBaseAt(seg, rounds, 1000); got != 0 {
		t.Fatalf("窗口首条 assistant 就是第 1 轮时不该平移：期望 0，实际 %d", got)
	}
	if got := roundBaseAt(seg, rounds, 1101); got != 1 {
		t.Fatalf("第 1 轮起点 1000 在首条 assistant(1101) 之前，平移应为 1：实际 %d", got)
	}
	// 同一轮的多枚轨迹行只计一个锚点：第二次调用的时间再早也只算一轮。
	if got := roundBaseAt(mk(10, 20, 30), []int{1, 1, 1}, 100); got != 1 {
		t.Fatalf("同轮多枚轨迹行应只计一次：期望 1，实际 %d", got)
	}
	// CreatedAt=0（老行没写时间）不许当成「比谁都早」：否则平移量虚增，轨迹整体前错一位。
	if got := roundBaseAt(mk(0, 5), []int{1, 2}, 100); got != 1 {
		t.Fatalf("零时间锚点必须跳过：期望 1，实际 %d", got)
	}
	// rounds 短于 segRows（调用方切片不一致时的兜底）：只认已有的轮次，不越界。
	if got := roundBaseAt(mk(1, 2), []int{1}, 100); got != 1 {
		t.Fatalf("rounds 短于 rows 时应只认已有轮次：期望 1，实际 %d", got)
	}
}

// TestHistoryQueryGateByWorkerSessionOwnership 刷新/翻页查询的身份闸（走真路由，HTTP 层）。
//
// 用户点名的那条：翻页要带 workerId + 会话 id、每次从服务上取，且不许把别的 worker 的会话画进来。
// 前一半（URL 带两个身份）本来就在；这一格量的是后一半：服务端拿到「A 的 workerId + B 的 sid」
// 到底认不认。只能走真路由 —— 判据吃的是路径参数与查询参数两个来源，单元装配里它们来自
// 同一个手造 worker，越权那一条根本喂不进去。
//
// 四条读数各量一条，且都要点名取值域，否则夹具退化时会静默变成假通过：
//   · 自己的会话 ⇒ 200 + 有行 + 信封点名会话（前端那条归属判据唯一的输入）；
//   · 别人的会话 ⇒ 403，且回包里不许漏出对方会话的正文；
//   · 会话**已软删而消息行还在库里** ⇒ 200 空页。这一格必须造出「行还在」的形状：
//     库里 0 行时「闸门放行」和「闸门拦下」两种读法回包逐字相同，判据当场没有牙齿
//     （台账 H6 第一轮就是这么活下来的）；
//   · 会话行根本不存在 ⇒ 同样 200 空页而不是 404（「刷新一个刚被清掉的会话」是正常操作）。
func TestHistoryQueryGateByWorkerSessionOwnership(t *testing.T) {
	dir := t.TempDir()
	factory, err := dao.NewFactory(filepath.Join(dir, "gate.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	defer factory.Close()

	for _, w := range []struct{ id, name string }{{"w-mine", "本机员工"}, {"w-other", "别人家员工"}} {
		if _, err := factory.Workers.Create(&daosvc.Worker{ID: w.id, Name: w.name}); err != nil {
			t.Fatalf("创建 worker %s 失败: %v", w.id, err)
		}
	}
	for _, s := range []struct{ id, wid, mark string }{
		{"s-mine", "w-mine", "我自己的一句话"},
		{"s-other", "w-other", "PEER-SECRET-不许出现在回包里"},
		{"s-dead", "w-mine", "DEAD-SECRET-会话删了就不许再画"},
	} {
		if _, err := factory.Sessions.Ensure(s.id, s.wid, "闸测会话", "chat"); err != nil {
			t.Fatalf("建会话 %s 失败: %v", s.id, err)
		}
		// AppendMessage 不报返回值（与 seedRoundTurn 同一口径），落没落由下面的行数断言量。
		factory.Conversations.AppendMessage(&daosvc.MessageRow{
			SessionID: s.id, TaskID: "t-" + s.id, Role: "user", Content: s.mark})
	}
	// s-dead 走真软删：Sessions.Delete 只翻 worker_sessions.status，消息行原样留着（没有级联删）。
	// 这一格要的就是那个形状——它属于本 worker，所以闸门只剩「会话可见与否」这一半可判。
	if err := factory.Sessions.Delete("s-dead"); err != nil {
		t.Fatalf("软删会话 s-dead 失败: %v", err)
	}
	// 夹具形状闸：软删只翻 status，消息行必须还在库里。行没了下面那两条读数就退化成
	// 「放行也是 0 行、拦下也是 0 行」的恒真，判据当场失去牙齿（变异台账 H6 第一轮就因此存活）。
	deadRows, err := factory.Conversations.ListHistory("s-dead", 0, 0)
	if err != nil || len(deadRows) == 0 {
		t.Fatalf("软删后 s-dead 的消息行应还在库里（这一格量的就是闸门别把它们画回来），实际 err=%v 行数=%d",
			err, len(deadRows))
	}

	owner := NewWorkerHandler(nil, cfg.Create(dir), nil, factory.Workers, factory.Sessions,
		factory.Conversations, nil, nil, factory.Tasks, nil)
	router := wsvc.NewRouter()
	NewWorkerQueryHandler(owner).register(router)

	// get 拆 {ok,data} 信封：越权那一路 data 缺席，统一给一个空 items 的形状，
	// 好让下面几条都只比「行有多少」这一件事。
	get := func(path string) (int, map[string]any) {
		code, resp := doReq(t, router, "GET", path, "")
		data, _ := resp["data"].(map[string]any)
		if data == nil {
			return code, map[string]any{"items": []any{}}
		}
		return code, data
	}
	rowCount := func(data map[string]any) int {
		arr, _ := data["items"].([]any)
		return len(arr)
	}

	code, mine := get("/api/ai/workers/w-mine/chat-history?sessionId=s-mine&limit=5")
	if code != 200 || rowCount(mine) == 0 {
		t.Fatalf("本 worker 读自己的会话应 200 且有行，实际 code=%d data=%v", code, mine)
	}
	if mine["sessionId"] != "s-mine" {
		t.Fatalf("翻页信封必须点名会话（前端归属判据的唯一输入），实际 %v", mine["sessionId"])
	}

	code, denied := get("/api/ai/workers/w-mine/chat-history?sessionId=s-other&limit=5")
	if code != 403 {
		t.Fatalf("拿 A 的 workerId 读 B 的会话必须 403，实际 code=%d data=%v", code, denied)
	}
	if strings.Contains(fmt.Sprint(denied), "PEER-SECRET") {
		t.Fatalf("拒绝的同时还把对方会话的正文带了出来：%v", denied)
	}

	// 已软删的会话：消息行还在库里，闸门放行就会把「已经删掉的那段对话」原样画回聊天区。
	code, dead := get("/api/ai/workers/w-mine/chat-history?sessionId=s-dead&limit=5")
	if code != 200 || rowCount(dead) != 0 {
		t.Fatalf("会话已软删应回 200 空页（它的行还在库里，这一格量的正是闸门放不放行），实际 code=%d 行数=%d",
			code, rowCount(dead))
	}
	if strings.Contains(fmt.Sprint(dead), "DEAD-SECRET") {
		t.Fatalf("已删会话的正文被画回来了：%v", dead)
	}
	if dead["hasOlder"] != false || dead["olderThan"] != float64(0) {
		t.Fatalf("空页必须同时关门，否则前端会拿一枚游标循环上翻：%v", dead)
	}

	// 会话行根本不存在：同样 200 空页，不许 404（404 会让聊天区整块空白，前端分不清「没历史」与「取失败」）。
	code, ghost := get("/api/ai/workers/w-mine/chat-history?sessionId=s-gone&limit=5")
	if code != 200 || rowCount(ghost) != 0 {
		t.Fatalf("会话行不存在应回 200 空页，实际 code=%d data=%v", code, ghost)
	}
	if ghost["hasOlder"] != false || ghost["olderThan"] != float64(0) {
		t.Fatalf("空页必须同时关门，否则前端会拿一枚游标循环上翻：%v", ghost)
	}
}
