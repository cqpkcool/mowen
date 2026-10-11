package impl

// 阶段2：副仓配额的**执法点**判据。
//
// 配额本身（两个键、默认值、面板区间）在 config 侧有静态对账；这里钉的是「值真的动手」这件事，
// 因为这套治理最坏的失效形状是**静默不生效**——键名写错、执法点挂错、判据恒假，全都一路绿灯，
// 副仓照涨。八条测试各钉一件事：
//   ① 条数上限在写入侧动手，且**越界那一轮才动手**（第 50 条零操作、第 51 条才砍）：
//      钉的是阈值比较与「砍到 80%」那个保留量，不是只钉「最后变小了」；
//   ② 字节上限在缓存侧动手，且头部那条特别大时**必须真砍掉它**（后缀装得下、整体装不下时，
//      cut 要落在头部之后那一条上；放回头部号就是谁也砍不掉，会话永久停在预算之上）；
//   ③ 只剩一条且它超预算：一条都不许删，也**不许白跑那条 DELETE**（执法次数为 0 才是判据）；
//   ④ 上限读到 <=0（用户在 config.properties 里把这一栏写坏）＝不执法，绝不是「清零」——
//      宁可副仓继续涨，也不能因为一次坏配置把无损原文删光；
//   ⑤ 恰好等于上限＝没超：钉比较符的等号（写反了会让达标的会话每轮多挨一刀，配额偷偷变成 80%）；
//   ⑥ 淘汰落到 80% 而非刚好回到上限：钉那档余量，少了它配额就退化成每轮一条 DELETE；
//   ⑦ 最新那条自己就超预算：钉累加起点 `idx` 的初值（写成头部号就是每轮空砍，②⑥都测不出）；
//   ⑧ 头部淘汰后召回缓存必须失效：淘汰**不动 maxSeq**，旧缓存键会原样端回一段已被删除的原文。
//
// ①②都断言 seq 稠密（maxSeq−minSeq+1 == 行数）：写入侧的保留量整条推理都建立在「跨度即行数」上，
// 一旦哪天改成跳中间淘汰，这个形状会先崩。

import (
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// padRunes 恰好 n 个字符的原文（Size 列按 rune 计，所以夹具必须按 rune 造，否则字节预算对不上数）。
func padRunes(n int) string { return strings.Repeat("a", n) }

// dbStat/dbRows 绕过探针直达真 DAO：探针的计数格子是判据本身，不能拿来当被测读数用。
// 那个错误在这里必须动手就死：真库上的读数取不到＝夹具坏了，继续判下去只会把「判据没内容可判」
// 读成「实现有缺陷」，归因成本比多写三行高得多。
func dbStat(p *archiveProbe) (int, int, int) {
	mn, mx, cnt, err := p.IConversationDao.ArchiveStat(p.sid)
	if err != nil {
		panic(err)
	}
	return mn, mx, cnt
}

func dbSeqs(p *archiveProbe) []int {
	rows, err := p.IConversationDao.ListArchive(p.sid, 0)
	if err != nil {
		panic(err)
	}
	out := make([]int, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Seq)
	}
	return out
}

// setArchiveCaps 走真配置的 UpdateConfig 改上限——顺带把「面板字段名 → properties 键名」这条链跑通。
// 直接换成假 ConfigService 就证不了键名对不对，而键名写错正是最省事的失效形状。
func setArchiveCaps(t *testing.T, c config.ConfigService, rows, bytes int) {
	t.Helper()
	patch := jsonx.NewObject()
	if rows > 0 {
		patch.Put("contextArchiveMaxRows", rows)
	}
	if bytes > 0 {
		patch.Put("contextArchiveMaxBytes", bytes)
	}
	c.UpdateConfig(patch)
	if rows > 0 && c.ContextArchiveMaxRows() != rows {
		t.Fatalf("条数上限没写进去：读到 %d，期望 %d（键名或面板字段名对不上）", c.ContextArchiveMaxRows(), rows)
	}
	if bytes > 0 && c.ContextArchiveMaxBytes() != bytes {
		t.Fatalf("字节上限没写进去：读到 %d，期望 %d（键名或面板字段名对不上）", c.ContextArchiveMaxBytes(), bytes)
	}
}

// appendViaWritePath 走真实写入漏斗（archiveToolOutput 自己造行、自己取号、自己执法）。
func appendViaWritePath(a *DefaultAgent, sid string, i int, content string) {
	a.archiveToolOutput(sid, "call-"+strconv.Itoa(i), "run_terminal_cmd",
		`{"cmd":"step ` + strconv.Itoa(i) + `"}`, content, a.config)
}

// TestArchiveRowCapEvictsHeadAtWritePath 判据①：条数上限只在越界那一轮动手，且砍到 80%。
func TestArchiveRowCapEvictsHeadAtWritePath(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "caps-rows")
	sid := probe.sid
	// 50 是面板下界：再小就会被 UpdateConfig 夹上去，那样测的是夹取而不是执法。
	setArchiveCaps(t, a.config, 50, 0)

	for i := 1; i <= 50; i++ {
		appendViaWritePath(a, sid, i, "第"+strconv.Itoa(i)+"条原文：连接 127.0.0.1:"+strconv.Itoa(9000+i)+" 失败")
	}
	if mn, mx, cnt := dbStat(probe); mn != 1 || mx != 50 || cnt != 50 {
		t.Fatalf("恰好到上限（50 条）时一条都不该动，实际 (min,max,行数)=(%d,%d,%d)", mn, mx, cnt)
	}
	if len(probe.pruneCuts) != 0 {
		t.Fatalf("没越界就淘汰了：%v", probe.pruneCuts)
	}

	// 第 51 条：cut = 51 − 50×80% = 11 → 砍掉 seq 1..10，留 41 条。
	appendViaWritePath(a, sid, 51, "第51条原文：改端口为 9051 后重试成功")
	if len(probe.pruneCuts) != 1 || probe.pruneCuts[0] != 11 {
		t.Fatalf("第 51 条应且只应砍一刀 cut=11（保留 80%%），实际 %v", probe.pruneCuts)
	}
	mn, mx, cnt := dbStat(probe)
	if mn != 11 || mx != 51 || cnt != 41 {
		t.Fatalf("淘汰后应为 (11,51,41)，实际 (%d,%d,%d)", mn, mx, cnt)
	}
	if mx-mn+1 != cnt {
		t.Fatalf("seq 不再稠密（跨度 %d，行数 %d）：写入侧的保留量推理全靠跨度即行数", mx-mn+1, cnt)
	}
	seqs := dbSeqs(probe)
	if seqs[0] != 11 || seqs[len(seqs)-1] != 51 {
		t.Fatalf("淘汰必须从头部连续砍：实际首=%d 尾=%d", seqs[0], seqs[len(seqs)-1])
	}
}

// TestEnforceArchiveBytesEvictsOversizedHead 判据②：头部那条太大时，必须真把它砍掉。
func TestEnforceArchiveBytesEvictsOversizedHead(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "caps-bytes-head")
	sid := probe.sid
	setArchiveCaps(t, a.config, 0, 50000) // target = 40000；条数上限留默认，确保只有字节这一半会动

	// 形状刻意选成「后缀三条装得下、四条一起装不下」：这正是砍不砍头部那条的分水岭。
	for i, n := range []int{15000, 12000, 12000, 12000} {
		appendViaWritePath(a, sid, i+1, padRunes(n))
	}
	if mn, mx, cnt := dbStat(probe); cnt != 4 || mx != 4 {
		t.Fatalf("夹具入库不完整：(%d,%d,%d)", mn, mx, cnt)
	}

	roundFor(a, sid) // buildMemoryMessages → loadArchive → enforceArchiveBytes
	if len(probe.pruneCuts) != 1 || probe.pruneCuts[0] != 2 {
		t.Fatalf("总量 51000>50000 应砍一刀 cut=2（丢掉那条 15000 的头部），实际 %v", probe.pruneCuts)
	}
	mn, mx, cnt := dbStat(probe)
	if mn != 2 || mx != 4 || cnt != 3 {
		t.Fatalf("库应剩 (2,4,3)，实际 (%d,%d,%d)", mn, mx, cnt)
	}
	e := a.rt().get(sid)
	if len(e.docs) != 3 || e.minSeq != 2 || e.totalRun != 36000 {
		t.Fatalf("缓存没跟着缩：docs=%d minSeq=%d totalRun=%d（应 3/2/36000）——下一轮必然整档重读",
			len(e.docs), e.minSeq, e.totalRun)
	}

	// 第二轮必须彻底安静：既不重读行，也不再淘汰（配额是「到 80% 停手」，不是每轮砍一刀）。
	windows, cuts := len(probe.windows), len(probe.pruneCuts)
	roundFor(a, sid)
	if len(probe.windows) != windows {
		t.Fatalf("淘汰后的第二轮又去读了一遍行（窗口序列 %v）：缓存与库没对齐", probe.windows)
	}
	if len(probe.pruneCuts) != cuts {
		t.Fatalf("预算内的一轮仍在淘汰：%v", probe.pruneCuts)
	}
}

// TestEnforceArchiveBytesKeepsSingleOversizedRow 判据③：只剩一条时不删、也不白跑 DELETE。
func TestEnforceArchiveBytesKeepsSingleOversizedRow(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "caps-bytes-single")
	sid := probe.sid
	setArchiveCaps(t, a.config, 0, 50000)

	appendViaWritePath(a, sid, 1, padRunes(60000)) // 单条就超预算：上限是「别无限涨」，不是「把原文清光」
	roundFor(a, sid)
	if len(probe.pruneCuts) != 0 {
		t.Fatalf("只剩一条却仍然去淘汰（%v）：那一刀砍的是不存在的更旧区间，纯白跑", probe.pruneCuts)
	}
	if mn, mx, cnt := dbStat(probe); mn != 1 || mx != 1 || cnt != 1 {
		t.Fatalf("唯一那条原文必须还在，实际 (%d,%d,%d)", mn, mx, cnt)
	}
	if e := a.rt().get(sid); e.totalRun != 60000 || len(e.docs) != 1 {
		t.Fatalf("缓存体量读数错了：docs=%d totalRun=%d", len(e.docs), e.totalRun)
	}
}

// zeroCapConfig 模拟用户在 config.properties 里把上限写成 0：值原样读出来，不经面板夹取。
type zeroCapConfig struct {
	config.ConfigService
}

func (z *zeroCapConfig) ContextArchiveMaxRows() int  { return 0 }
func (z *zeroCapConfig) ContextArchiveMaxBytes() int { return 0 }

// TestEnforceArchiveBytesBoundaryAtBudget 判据⑤：恰好等于上限＝没超，一条都不动。
//
// 这条钉的是比较符本身（`<=` 而非 `<`）。等号上写反的代价不是「少删一条」，是**每一轮都多挨一刀**：
// 恰好达标的会话会被持续砍到 80%，配额形同把上限偷偷下调了两成。
func TestEnforceArchiveBytesBoundaryAtBudget(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "caps-bytes-boundary")
	sid := probe.sid
	setArchiveCaps(t, a.config, 0, 50000)

	for i := 1; i <= 2; i++ {
		appendViaWritePath(a, sid, i, padRunes(25000)) // 两条恰好 50000
	}
	roundFor(a, sid)
	if e := a.rt().get(sid); e.totalRun != 50000 {
		t.Fatalf("夹具体量应为 50000，实际 %d", e.totalRun)
	}
	if len(probe.pruneCuts) != 0 {
		t.Fatalf("恰好达标的会话被砍了一刀（%v）：等号写反就是每轮多砍一次", probe.pruneCuts)
	}
	if mn, mx, cnt := dbStat(probe); mn != 1 || mx != 2 || cnt != 2 {
		t.Fatalf("预算内不该有行消失，实际 (%d,%d,%d)", mn, mx, cnt)
	}
}

// TestEnforceArchiveBytesEvictsToEightyPercentBand 判据⑥：淘汰落在 80% 处，不是「刚好回到上限」。
//
// 形状刻意选成「回到上限只需砍 2 条、回到 80% 要砍 3 条」：只断言「变小了」的测试对这两种策略同形，
// 而余量这一档才是「别每一轮都动手」的依据——少了它，配额会退化成每轮一条 DELETE。
func TestEnforceArchiveBytesEvictsToEightyPercentBand(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "caps-bytes-band")
	sid := probe.sid
	setArchiveCaps(t, a.config, 0, 50000) // target = 40000

	sizes := []int{10000, 10000, 10000, 10000, 20001} // 合计 60001
	for i, n := range sizes {
		appendViaWritePath(a, sid, i+1, padRunes(n))
	}
	roundFor(a, sid)
	if len(probe.pruneCuts) != 1 || probe.pruneCuts[0] != 4 {
		t.Fatalf("应砍到后缀 ≤40000（cut=4），实际 %v", probe.pruneCuts)
	}
	mn, mx, cnt := dbStat(probe)
	if mn != 4 || mx != 5 || cnt != 2 {
		t.Fatalf("库应剩 (4,5,2)，实际 (%d,%d,%d)", mn, mx, cnt)
	}
	if e := a.rt().get(sid); e.totalRun != 30001 || len(e.docs) != 2 {
		t.Fatalf("缓存应缩到 2 条 / 30001 字符，实际 %d 条 / %d", len(e.docs), e.totalRun)
	}
}

// TestEnforceArchiveBytesKeepsNewestWhenItAloneExceedsTarget 判据⑦：最新那条自己就超预算时，
// 累加一次都没加分，cut 必须落在它身上（只砍更旧的），而不是落回头部号上空转。
//
// 这条钉的是 `idx` 的**初值**。初值一旦被写成头部位置（0），这里就是 cut=1 → DELETE 砍不到任何行
// → 会话永久停在预算之上、每轮白挨一刀；而「砍掉一部分」的常见形状（判据②⑥）全都测不出它，
// 因为那些形状里循环至少加得动一次分。
func TestEnforceArchiveBytesKeepsNewestWhenItAloneExceedsTarget(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "caps-bytes-newest-only")
	sid := probe.sid
	setArchiveCaps(t, a.config, 0, 50000) // target = 40000

	// 最新一条 45000 就已经超过 target：后缀一条都装不下，只能保留它、砍掉它前面那条。
	for i, n := range []int{10000, 45000} {
		appendViaWritePath(a, sid, i+1, padRunes(n))
	}
	roundFor(a, sid)
	if len(probe.pruneCuts) != 1 || probe.pruneCuts[0] != 2 {
		t.Fatalf("cut 应落在最新那条（seq=2）上，实际 %v —— 落回头部号就是每轮空砍", probe.pruneCuts)
	}
	mn, mx, cnt := dbStat(probe)
	if mn != 2 || mx != 2 || cnt != 1 {
		t.Fatalf("库应只剩最新那条 (2,2,1)，实际 (%d,%d,%d)", mn, mx, cnt)
	}
	e := a.rt().get(sid)
	if len(e.docs) != 1 || e.totalRun != 45000 {
		t.Fatalf("缓存应缩到 1 条 / 45000，实际 %d 条 / %d", len(e.docs), e.totalRun)
	}
	// 缩完之后必须真的安静下来（否则「空砍」会每轮重复）
	windows, cuts := len(probe.windows), len(probe.pruneCuts)
	roundFor(a, sid)
	if len(probe.pruneCuts) != cuts || len(probe.windows) != windows {
		t.Fatalf("第二轮又动手或又读行了：%v / %v", probe.pruneCuts, probe.windows)
	}
}

// TestRecallBlockDropsEvictedTextAcrossRounds 淘汰之后，召回缓存必须失效。
//
// 这条钉的是缓存键里的「候选集大小」那一格。头部淘汰**不动 maxSeq**（号段只涨不落），
// 所以只比 maxSeq 的旧键会在下一轮原样端回上一轮的块——里面的原文此时已经不在库里了。
// 「模型引用了一段已被删除的历史」这种缺陷盘上无痕迹，只有按轮次对照召回文本才抓得住。
func TestRecallBlockDropsEvictedTextAcrossRounds(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "recall-key-evict")
	sid := probe.sid
	e := a.rt().get(sid)
	for _, txt := range []string{
		"第一条：连接 6379 被拒绝",
		"第二条：改用 6380 重试成功",
		"第三条：6379 这条线已彻底下线",
	} {
		a.conversationDao.AppendArchive(archRow(sid, txt, "6379 6380"))
	}
	a.loadArchive(sid, e)
	q := []model.ChatMessage{{Role: model.RoleUser, Content: "端口 6379 后来怎么样了"}}
	first := a.recallBlock(sid, q, a.config, e, 100)
	if !strings.Contains(first, "第一条") {
		t.Fatalf("夹具本身召不回第一条，本用例无从判别（块内容：%q）", first)
	}

	if _, err := probe.IConversationDao.PruneArchiveBefore(sid, 2); err != nil {
		t.Fatal(err)
	}
	a.loadArchive(sid, e) // 下一轮开头：maxSeq 不变，只有候选集缩了
	if e.maxSeq != 3 || len(e.indexed) != 2 {
		t.Fatalf("淘汰后的读数应为 maxSeq=3、候选 2 条，实际 %d/%d", e.maxSeq, len(e.indexed))
	}
	second := a.recallBlock(sid, q, a.config, e, 100)
	if strings.Contains(second, "第一条") {
		t.Fatalf("被淘汰的原文仍从召回缓存里端了出来（maxSeq 没变 ⇒ 缓存没失效）：\n%s", second)
	}
}

// TestZeroCapsMeanNoEviction 判据④：<=0 是「不执法」，不是「把原文删光」。
func TestZeroCapsMeanNoEviction(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "caps-zero")
	sid := probe.sid
	c := &zeroCapConfig{ConfigService: a.config}

	for i := 1; i <= 3; i++ {
		a.archiveToolOutput(sid, "call-zero-"+strconv.Itoa(i), "run_terminal_cmd",
			`{"cmd":"step"}`, padRunes(30000*i), c)
	}
	// 字节那一半挂在注入漏斗上，所以也要走一轮（传同一个 0 上限配置）。
	a.buildMemoryMessages(sid, []model.ChatMessage{
		{Role: model.RoleUser, Content: "刚才那个端口是多少"},
	}, c, nil)

	if len(probe.pruneCuts) != 0 {
		t.Fatalf("上限为 0 却动了手（%v）：把缺陷值当成分支目标是危险的", probe.pruneCuts)
	}
	if mn, mx, cnt := dbStat(probe); mn != 1 || mx != 3 || cnt != 3 {
		t.Fatalf("上限为 0 应一条不删，实际 (%d,%d,%d)", mn, mx, cnt)
	}
	if e := a.rt().get(sid); e.totalRun != 180000 {
		t.Fatalf("上限为 0 时缓存体量不该缩，实际 totalRun=%d", e.totalRun)
	}
}
