package impl

// T-21：每轮把整个副仓重读一遍、整档重新分词 —— 改成只并新行。
//
// 这条挂在 buildChatRequest 的唯一漏斗上，代价随会话长度平方增长。要抓住它，「索引条数等于几」
// 是没有判别力的：一轮 1 条、两轮 2 条时，整档重算和增量追加**同形**。所以这里钉六件事：
//   ① 向 DAO 要行时给的窗口参数（第二轮必须是 since=1，不是 since=0）；
//   ② 旧的那几条 IndexedDoc 的**指针**还在原位（整档重算必然重新 new 一遍）；
//   ③ 副仓没动的那一轮一次行都不读（只剩 ArchiveStat 那一次廉价读数）；
//   ④ 行数掉了 → 必须重建，且消失的那条不许留在索引里（只看 seq 的旧短路看不见删行）；
//   ⑤ 头部被配额淘汰（minSeq 上移、maxSeq 不变）→ 只丢头，不整档重读：这是「先改判据再上清理」
//      里那条判据本身，清理策略（archive_max_rows / archive_max_bytes）全依赖它才不致反向放大；
//   ⑥ 头部淘汰与尾部追加**同一轮**都发生时，仍走增量（真实形状：写路径每轮都在淘汰头部）。
//
// 夹具走 newAmnesiaFixture 那条真链路（真 SQLite、真配置），探针只包住召回用到的那几个读口，
// 为的是把「读了多少行、从哪个 seq 之后读」记下来 —— 换个纯假 DAO 就证不了 seq 是真分配的。

import (
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// archiveProbe 包住真 DAO，只为了记下「取了几次行、每次的窗口是多少、淘汰过哪几刀」。
// 其余方法照旧透传：本用例钉的是 loadArchive 的取数形状，不是替身的返回值。
type archiveProbe struct {
	daosvc.IConversationDao
	sid       string
	statCalls int
	windows   []int
	pruneCuts []int
	// ownRows/ownStat 非 nil 时由测试供给行集 —— 「中间删一条」这种形状真 DAO 给不出来
	//（副仓只有 PruneArchiveBefore 这一个按 seq 删的口子，且它只删连续头部）。
	ownRows func(since int) []*daosvc.ContextArchiveRow
	ownStat func() (int, int, int, error)
	err     error
}

var errProbeRead = errors.New("副仓读取故障（用例注入）")

// errProbeStat 注入给 ArchiveStat 的故障。它和 errProbeRead 是两件事，必须分开：
// 前者量「状态读数取不到」（本轮就不许再动缓存），后者量「行取不到」（重建支的那一支）。
var errProbeStat = errors.New("副仓状态读数故障（用例注入）")

func (p *archiveProbe) ArchiveStat(string) (int, int, int, error) {
	p.statCalls++
	if p.ownStat != nil {
		return p.ownStat()
	}
	return p.IConversationDao.ArchiveStat(p.sid)
}

func (p *archiveProbe) PruneArchiveBefore(sessionID string, cutSeq int) (int, error) {
	p.pruneCuts = append(p.pruneCuts, cutSeq)
	return p.IConversationDao.PruneArchiveBefore(sessionID, cutSeq)
}

func (p *archiveProbe) ListArchiveAfter(_ string, since int) ([]*daosvc.ContextArchiveRow, error) {
	p.windows = append(p.windows, since)
	if p.err != nil {
		return nil, p.err
	}
	if p.ownRows != nil {
		return p.ownRows(since), nil
	}
	return p.IConversationDao.ListArchiveAfter(p.sid, since)
}

// newArchiveProbeAgent 真链路夹具 + 探针替换召回用的 DAO。夹具的 f.Close 已由 t.Cleanup 挂好。
func newArchiveProbeAgent(t *testing.T, tag string) (*DefaultAgent, *archiveProbe) {
	t.Helper()
	fx := newAmnesiaFixture(t, tag)
	probe := &archiveProbe{IConversationDao: fx.f.Conversations, sid: fx.sid}
	fx.a.conversationDao = probe
	return fx.a, probe
}

// roundFor 走一轮真实注入漏斗：buildMemoryMessages 里的 recallBlock 必然先 loadArchive 一次。
func roundFor(a *DefaultAgent, sid string) {
	a.buildMemoryMessages(sid, []model.ChatMessage{
		{Role: model.RoleUser, Content: "刚才那个报错的端口是多少"},
	}, a.config, nil)
}

func archRow(sid string, content, entities string) *daosvc.ContextArchiveRow {
	return &daosvc.ContextArchiveRow{
		SessionID: sid, Kind: "tool", ToolName: "run_terminal_cmd",
		Content: content, Entities: entities, Size: len([]rune(content)),
	}
}

// TestLoadArchiveOnlyAsksForNewRows 判据①②③：真库上跑三轮，第二轮只多一条归档。
func TestLoadArchiveOnlyAsksForNewRows(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "t21-inc")
	sid := probe.sid
	e := a.rt().get(sid)

	a.conversationDao.AppendArchive(archRow(sid, "第一次输出：连接 127.0.0.1:6379 失败", "port 6379"))
	roundFor(a, sid)
	if len(e.indexed) != 1 {
		t.Fatalf("第一轮应索引 1 条，实际 %d", len(e.indexed))
	}
	first := e.indexed[0]
	if len(probe.windows) != 1 || probe.windows[0] != 0 {
		t.Fatalf("首轮是空缓存，必须整档取一次（窗口 0），实际 %v", probe.windows)
	}

	a.conversationDao.AppendArchive(archRow(sid, "第二次输出：改端口为 6380 后重试", "port 6380"))
	roundFor(a, sid)
	if len(e.indexed) != 2 {
		t.Fatalf("第二轮索引应有 2 条，实际 %d", len(e.indexed))
	}
	if len(probe.windows) != 2 || probe.windows[1] != 1 {
		t.Fatalf("第二轮只该要 seq>1 的新行，实际窗口序列 %v（出现 0 = 又把整档读了一遍）", probe.windows)
	}
	if e.indexed[0] != first {
		t.Fatal("旧行被重新分词了一遍：增量追加必须复用已有的 IndexedDoc，否则平方增长没治掉")
	}
	if e.docs[0].Content != first.Doc.Content {
		t.Fatal("docs 与 indexed 串位了：两者必须一一对应")
	}

	// 副仓没动的第三轮：一次行都不该读，只问一次状态。
	windows, stats := len(probe.windows), probe.statCalls
	roundFor(a, sid)
	if len(probe.windows) != windows {
		t.Fatalf("副仓没动的一轮仍然去读了行（窗口序列 %v）", probe.windows)
	}
	if probe.statCalls != stats+1 {
		t.Fatalf("每轮该有一次廉价状态读数，实际 %d → %d", stats, probe.statCalls)
	}
	if len(e.indexed) != 2 {
		t.Fatalf("没动的一轮不该改动索引，实际 %d", len(e.indexed))
	}
}

// TestLoadArchiveRebuildsWhenRowsDisappear 判据④：删掉的归档不得留在索引里。
func TestLoadArchiveRebuildsWhenRowsDisappear(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "t21-del")
	sid := probe.sid
	e := a.rt().get(sid)

	rows := []*daosvc.ContextArchiveRow{
		archRow(sid, "第一条：端口 6379", "port"),
		archRow(sid, "第二条：中间那条要消失", "gone"),
		archRow(sid, "第三条：端口 6380", "port"),
	}
	for i, r := range rows {
		r.Seq = i + 1
	}
	// 中间那条被删：MIN/MAX(seq) 都不变（还是 1 和 3），只有行数会掉 ⇒ 旧短路会漏。
	// 三个读数一律从 rows 现算，别把数字抄成字面量——用例后面会改这个切片。
	probe.ownStat = statOf(&rows)
	probe.ownRows = func(since int) []*daosvc.ContextArchiveRow {
		return after(rows, since)
	}

	roundFor(a, sid)
	if len(e.indexed) != 3 {
		t.Fatalf("首轮应索引 3 条，实际 %d", len(e.indexed))
	}
	rows = []*daosvc.ContextArchiveRow{rows[0], rows[2]}
	roundFor(a, sid)
	if len(e.indexed) != 2 {
		t.Fatalf("删掉中间一条后重建应剩 2 条，实际 %d", len(e.indexed))
	}
	for _, d := range e.indexed {
		if strings.Contains(d.Doc.Content, "消失") {
			t.Fatalf("已删除的归档仍留在索引里：%q", d.Doc.Content)
		}
	}
	if len(e.docs) != 2 {
		t.Fatalf("docs 也得跟着重建，实际 %d", len(e.docs))
	}
	// 实体是增量累积的：重建时必须整个清空重算，不能留旧集（seenEnt 不在重建时被清 = 双份）。
	if n := strings.Count(strings.Join(e.entities, " "), "port"); n != 1 {
		t.Fatalf("重建后实体集应重算（port 只出现一次），实际 %v", e.entities)
	}

	// 上一次重建已经把「中间少一条」吸收了，此刻缓存 {1,3} 与库 {1,3} 对齐；再追加一条 4。
	// 这一形状必须走增量：窗口参数是 3 而不是 0，且头两条不许被重新分词。
	added := archRow(sid, "第四条", "port2")
	added.Seq = 4
	rows = append(rows, added)
	before := e.indexed[0]
	roundFor(a, sid)
	if len(e.indexed) != 3 {
		t.Fatalf("第四轮应索引 3 条，实际 %d", len(e.indexed))
	}
	if e.indexed[2].Doc.Seq != 4 {
		t.Fatalf("新行没并进索引，实际尾条 seq=%d", e.indexed[2].Doc.Seq)
	}
	if e.indexed[0] != before {
		t.Fatal("纯追加的一轮又整档重算了：判据把已吸收过的中间缺口当成新异常")
	}
}

func after(rows []*daosvc.ContextArchiveRow, since int) []*daosvc.ContextArchiveRow {
	var out []*daosvc.ContextArchiveRow
	for _, r := range rows {
		if r.Seq > since {
			out = append(out, r)
		}
	}
	return out
}

// TestLoadArchiveDoesNotAdvanceOnFailure 取数失败不许推进 maxSeq：推进了这批行永远进不了索引。
func TestLoadArchiveDoesNotAdvanceOnFailure(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "t21-err")
	sid := probe.sid
	e := a.rt().get(sid)

	all := []*daosvc.ContextArchiveRow{archRow(sid, "第一条", "a"), archRow(sid, "第二条", "b")}
	for i, r := range all {
		r.Seq = i + 1
	}
	probe.ownStat = statOf(&all)
	probe.ownRows = func(since int) []*daosvc.ContextArchiveRow { return after(all, since) }
	probe.err = errProbeRead
	roundFor(a, sid)
	if e.maxSeq != 0 || len(e.indexed) != 0 {
		t.Fatalf("读失败时缓存状态必须原样不动，实际 maxSeq=%d indexed=%d", e.maxSeq, len(e.indexed))
	}

	probe.err = nil
	roundFor(a, sid)
	if len(e.indexed) != 2 {
		t.Fatalf("故障恢复后这批行必须补进索引，实际 %d（0 = 失败那一次把 maxSeq 推进了）", len(e.indexed))
	}
}

// TestFence_LoadArchiveHasNoUnboundedRead 判据①（形状围栏）。
//
// 为什么不钉字面量 `ListArchive(sessionID, 0)`：换个方法名（比如这里新增的 ListArchiveAfter）
// 就绕开了，钉它等于一条假围栏。这里钉的是**真约束**：每轮取数必须带窗口参数，且判断「副仓没动」
// 必须同时看 seq 与行数。
func TestFence_LoadArchiveHasNoUnboundedRead(t *testing.T) {
	src := readImplSource(t, "recall.go")
	body := implFuncBody(t, src, "func (a *DefaultAgent) loadArchive(")

	if strings.Contains(body, ".ListArchive(") {
		t.Fatal("loadArchive 又回到无窗口的 ListArchive：整档重读就是本条缺陷本身")
	}
	for _, want := range []string{"ArchiveStat(", "ListArchiveAfter("} {
		if !strings.Contains(body, want) {
			t.Fatalf("loadArchive 里缺少 %s：增量口与 (seq,行数) 双读数缺一不可", want)
		}
	}
	if !strings.Contains(body, "cnt == len(e.docs)") {
		t.Fatal("短路条件没把行数算进去：只看 seq 的话，删掉的行会永远留在索引里")
	}
	// 判据⑤的形状：认出「掉的是头」并把缓存同步缩回去。少了这条路，配额淘汰只会有一种结局——
	// 每轮整档重读，把 T-21 治掉的平方开销请回来。
	if !strings.Contains(body, "archiveHeadCount(") {
		t.Fatal("没数「头部掉了几条」：增量只能处理头清+尾加，其余形状一律重建")
	}
	if !strings.Contains(body, "a.trimArchiveHead(e, minCur)") {
		t.Fatal("没把缓存的头部缩回去：只丢 docs 不丢 indexed，召回会拿旧文档配新分数")
	}
	if strings.Contains(src, "MaxArchiveSeq(") {
		t.Fatal("recall.go 还在用 MaxArchiveSeq：那个单读数看不出删行，已随本条改动退场")
	}
	// 重建路径必须是「先清空再追加」，否则增量字段会和新读到的行叠成双份。
	// 清空动作收成 e.resetArchive() 一个方法调用：字段清单由
	// TestFence_ResetArchiveCoversEveryStateField 逐条核对，漏一个字段那条测试就红。
	rebuild := body[strings.Index(body, "ListArchiveAfter(sessionID, 0)"):]
	if !strings.Contains(rebuild, "e.resetArchive()") {
		t.Fatal("整档重建前没调 e.resetArchive()：漏掉的字段会把已消失的原文留在索引里")
	}
	if n := strings.Count(src, "buildmessage.IndexArchive("); n != 1 {
		t.Fatalf("IndexArchive 在 recall.go 里出现 %d 次，期望 1（分词只能有一个出口）", n)
	}
}

// readImplSource / implFuncBody 本包围栏专用的读盘与切段 helper（行尾先归一再定位）。
func readImplSource(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", name, err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

func implFuncBody(t *testing.T, src, sig string) string {
	t.Helper()
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("源码里找不到 %s：本围栏的定位需要更新", sig)
	}
	rest := src[i:]
	j := strings.Index(rest, "\n}\n")
	if j < 0 {
		t.Fatalf("%s 的函数体没封口", sig)
	}
	return rest[:j]
}

// statOf 从测试手里的行集现算三个读数 (minSeq, maxSeq, count)；错误位恒 nil（本夹具不造故障，
// 故障由 TestLoadArchiveKeepsItsCacheWhenStatFails 直接给一个回 errProbeStat 的闭包）。
// 收指针是必需的：用例后面会重新赋值那个切片，按值捕获的闭包会一直报旧数。
func statOf(rows *[]*daosvc.ContextArchiveRow) func() (int, int, int, error) {
	return func() (int, int, int, error) {
		if len(*rows) == 0 {
			return 0, 0, 0, nil
		}
		mn, mx := (*rows)[0].Seq, (*rows)[0].Seq
		for _, r := range *rows {
			if r.Seq < mn {
				mn = r.Seq
			}
			if r.Seq > mx {
				mx = r.Seq
			}
		}
		return mn, mx, len(*rows), nil
	}
}

// TestLoadArchiveHeadEvictionDoesNotRebuild 判据⑤：配额淘汰头部 → 只丢头，不整档重读。
//
// 这条是「先改判据再上清理」里的判据本身。真库上走一遍：写三条 → 加载一轮 → 删掉最旧两条 →
// 再加载一轮。要钉死的不是「条数对不对」（重建也能对），而是**第二轮有没有把整档再读一遍**：
//   - 取数窗口必须是新的 maxSeq 那一档，一轮里不许出现窗口 0（那是整档重读的形状）；
//   - 活下来的那条 IndexedDoc 必须还是**同一个指针**（整档重算必然重新分词，指针会换）。
//
// 少了这一条，上限一开就等于把 T-21 的平方开销请回来：每轮淘汰一行 → 每轮整档重读一遍。
func TestLoadArchiveHeadEvictionDoesNotRebuild(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "t21-head")
	sid := probe.sid
	e := a.rt().get(sid)

	for i := 1; i <= 3; i++ {
		a.conversationDao.AppendArchive(archRow(sid, "第"+strconv.Itoa(i)+"条：端口 637"+strconv.Itoa(i), "port"))
	}
	roundFor(a, sid)
	if len(e.indexed) != 3 {
		t.Fatalf("首轮应索引 3 条，实际 %d", len(e.indexed))
	}
	if e.minSeq != 1 || e.maxSeq != 3 {
		t.Fatalf("首轮读数应为 (1,3)，实际 (%d,%d)", e.minSeq, e.maxSeq)
	}
	kept := e.indexed[2]
	readsBefore := len(probe.windows)

	// 配额淘汰：删掉 seq<3 的那两条（真 DAO，真 DELETE，不是替身报数）
	n, err := probe.IConversationDao.PruneArchiveBefore(sid, 3)
	if err != nil || n != 2 {
		t.Fatalf("头部淘汰应删 2 行，实际删 %d 行 err=%v", n, err)
	}

	roundFor(a, sid)
	if len(e.indexed) != 1 || e.docs[0].Seq != 3 {
		t.Fatalf("淘汰后缓存应只剩 seq=3 那条，实际 %d 条", len(e.indexed))
	}
	if e.indexed[0] != kept {
		t.Fatal("头部淘汰把剩下的原文重新分词了一遍：这就是「清理反向放大整档重读」的形状")
	}
	for _, w := range probe.windows[readsBefore:] {
		if w == 0 {
			t.Fatalf("头部淘汰那一轮又整档读了一遍（窗口 0），实际窗口序列 %v", probe.windows)
		}
	}
	if e.minSeq != 3 {
		t.Fatalf("minSeq 没跟着上移，实际 %d", e.minSeq)
	}
	if want := len([]rune("第3条：端口 6373")); e.totalRun != want {
		t.Fatalf("totalRun 没跟着缩：期望 %d，实际 %d", want, e.totalRun)
	}
	// 已经消失的原文不许还能被召回（trim 只缩 docs 不缩 indexed 的话，这条会漏过去）
	if block := a.recallBlock(sid, []model.ChatMessage{{Role: model.RoleUser, Content: "第一条的端口"}},
		a.config, e, 0); strings.Contains(block, "第1条") {
		t.Fatalf("被淘汰的原文仍出现在召回块里：\n%s", block)
	}
}

// TestLoadArchiveHeadEvictionPlusAppendIsStillIncremental 判据⑥：头清 + 尾加同一轮发生，仍走增量。
//
// 这不是边角形状，而是上限生效后的**常态**：写路径每落一条就可能淘汰一条头，
// 而加载发生在下一轮开头。若判据只认「纯头清」，那么副仓一旦进入配额状态就每轮整档重读。
func TestLoadArchiveHeadEvictionPlusAppendIsStillIncremental(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "t21-head2")
	sid := probe.sid
	e := a.rt().get(sid)

	for i := 1; i <= 3; i++ {
		a.conversationDao.AppendArchive(archRow(sid, "第"+strconv.Itoa(i)+"条", "port"))
	}
	roundFor(a, sid)
	readsBefore := len(probe.windows)
	// 头部那条走掉后，原来排在 1、2 的两条会前移到 0、1；逐指针核对才分得清「前移」和「重算」。
	keptSeq2, keptSeq3 := e.indexed[1], e.indexed[2]

	if _, err := probe.IConversationDao.PruneArchiveBefore(sid, 2); err != nil { // 最旧那条走掉
		t.Fatal(err)
	}
	a.conversationDao.AppendArchive(archRow(sid, "第4条：新追加的", "port4")) // 尾部又来一条
	roundFor(a, sid)

	if len(e.indexed) != 3 {
		t.Fatalf("头清+尾加之后应有 3 条，实际 %d", len(e.indexed))
	}
	if e.indexed[0].Doc.Seq != 2 || e.indexed[2].Doc.Seq != 4 {
		t.Fatalf("应剩 seq 2/3/4，实际 %d/%d/%d",
			e.indexed[0].Doc.Seq, e.indexed[1].Doc.Seq, e.indexed[2].Doc.Seq)
	}
	if e.indexed[0] != keptSeq2 || e.indexed[1] != keptSeq3 {
		t.Fatal("中间那两条被重新分词了：混合形状没走增量")
	}
	for _, w := range probe.windows[readsBefore:] {
		if w == 0 {
			t.Fatalf("混合形状触发整档重读，实际窗口序列 %v", probe.windows)
		}
	}
	if e.minSeq != 2 || e.maxSeq != 4 {
		t.Fatalf("读数应更新为 (2,4)，实际 (%d,%d)", e.minSeq, e.maxSeq)
	}
}

// TestFence_ResetArchiveCoversEveryStateField 重建前的清空动作必须覆盖每一个状态字段。
//
// 这条防的是「加了字段忘了清」——那是本族最难抓的一类缺陷：新增一个增量累积字段（像这次的
// totalRun），漏在 resetArchive 之外照样编译、照样跑，只是重建时把旧值叠上去。
// 所以按**反射**逐条核：清单 archiveStateFields 与结构体字段双向对齐，且方法体里每个都赋了值。
func TestFence_ResetArchiveCoversEveryStateField(t *testing.T) {
	typ := reflect.TypeOf(sessionRecall{})
	if typ.Kind() != reflect.Struct {
		t.Fatalf("sessionRecall 不是结构体，本围栏的定位需要更新")
	}
	body := implFuncBody(t, readImplSource(t, "recall.go"), "func (e *sessionRecall) resetArchive()")

	// 下限闸：清单缩水（比如整段被删空）会让下面两个循环都空转 = 假绿。
	if len(archiveStateFields) < 7 {
		t.Fatalf("archiveStateFields 只剩 %d 条，副仓状态字段不止这么少", len(archiveStateFields))
	}
	inStruct := map[string]bool{}
	for i := 0; i < typ.NumField(); i++ {
		inStruct[typ.Field(i).Name] = true
	}
	for _, f := range archiveStateFields {
		if !inStruct[f] {
			t.Fatalf("清单里的 %s 在 sessionRecall 上已不存在：清单本身陈旧了", f)
		}
		if !strings.Contains(body, "e."+f+" =") {
			t.Fatalf("resetArchive 没清 %s：整档重建会把它的旧值叠上去", f)
		}
	}
	// 反向：结构体里新增的副仓状态字段必须进清单（块缓存 recallKey/recallBlock 是例外，
	// 它们由键命中，键里带了 maxSeq 与条数）。
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		if name == "recallKey" || name == "recallBlock" {
			continue
		}
		found := false
		for _, f := range archiveStateFields {
			if f == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("sessionRecall.%s 没进 archiveStateFields：新加的增量字段要在重建时清空", name)
		}
	}
}
