package web

// 第 11 轮 · ⑦ 的前端那一半：后端回 200 + readPartial 时，页面不许再吃 total 那个数。
//
// 为什么钉盘上原文：这一支没有别的出口——`readPartial` 是嵌进二进制的 JS 里的判断，
// Go 侧只能证明回包带了病因，证不到页面上有没有把它画出来、有没有停掉按总数走的翻页。
//
// 每条判据都钉**谓词**（`!partial &&` 这一眼），不钉整段文案的字节半径：文案改字不该让围栏红，
// 但把闸门拆掉（只看 list、只看 total）必须红。

import (
	"strings"
	"testing"
)

// wfShardWindow 从 from 处起切出到下一个「缩进两格的花括号收尾」为止的函数体。
func wfShardWindow(t *testing.T, src, from, what string) string {
	t.Helper()
	i := strings.Index(src, from)
	if i < 0 {
		t.Fatalf("%s 里找不到 %s 的起点 %q：分片被拆走了？", wfReviewsShard, what, from)
	}
	end := strings.Index(src[i:], "\n  }\n")
	if end < 0 {
		t.Fatalf("%s 的 %s 找不到函数结尾，切不出函数体", wfReviewsShard, what)
	}
	return src[i : i+end]
}

// TestStatic_ReviewBarStopsTrustingTotalOnPartialRead 部分读数那一支的四道闸门。
func TestStatic_ReviewBarStopsTrustingTotalOnPartialRead(t *testing.T) {
	src := readSplitShard(t, wfReviewsShard)

	load := wfShardWindow(t, src, "function wfLoadReviews", "wfLoadReviews")
	bar := wfShardWindow(t, src, "function wfRenderReviewBar", "wfRenderReviewBar")

	// ① 病因要从回包里接出来，且必须排在两处闸门之前（先拿到 partial，再谈信不信 total）。
	iPartial := strings.Index(load, "var partial = (d && d.readPartial) || '';")
	if iPartial < 0 {
		t.Fatalf("没有把回包里的 readPartial 接出来：部分读数会被当成完全可信的一页")
	}
	// ② 退回末页那一眼必须被 partial 挡住：total 是坏查询留下的 0，按它算末页会跳进凭空的页码。
	if got := strings.Count(load, "if (!partial && !list.length && wfReviewOffset > 0) {"); got != 1 {
		t.Errorf("抽空退回末页那支没被 partial 闸门挡住：谓词出现 %d 次，应为 1", got)
	}
	if strings.Contains(load, "if (!list.length && wfReviewOffset > 0) {") {
		t.Errorf("退回末页又回到只看 list/offset 的旧谓词（部分读数时会按不可信的 total 跳页）")
	}
	// ③ 计数徽标那枚「N 条」同样要挂闸门，否则「待操作 0 条」和眼前十几行并存。
	if got := strings.Count(load, "(wfReviewFilter === '' && total && !partial)"); got != 1 {
		t.Errorf("计数徽标没挂 partial 闸门：谓词出现 %d 次，应为 1", got)
	}
	if strings.Contains(load, "(wfReviewFilter === '' && total) ?") {
		t.Errorf("计数徽标又回到只看 total 的旧谓词（部分读数时会写一个凭空的条数）")
	}
	// ④ 一条也没读到但这一页不完整：不许画成「暂无待审核的投递」那种正常空态。
	if got := strings.Count(load, "('这一页没读到完整记录：' + esc(partial))"); got != 1 {
		t.Errorf("空态那一支没先问 partial：出现 %d 次，应为 1（读不出来会被画成「这一轮没投过」）", got)
	}
	// ⑤ 三处闸门都排在接出病因之后。
	for _, needle := range []string{"if (!partial && !list.length", "total && !partial)", "('这一页没读到完整记录：'"} {
		if j := strings.Index(load, needle); j >= 0 && j < iPartial {
			t.Errorf("闸门 %q 排在接出 readPartial 之前，读到的会是上一轮的旧值", needle)
		}
	}
	// ⑥ 翻页条：partial 先判，且不画任何 data-wfpage（总数按不住就不该给翻页钮）。
	if got := strings.Count(bar, "function wfRenderReviewBar(total, shown, partial) {"); got != 1 {
		t.Errorf("翻页条签名没接 partial：出现 %d 次，应为 1", got)
	}
	if got := strings.Count(bar, "if (partial) {"); got != 1 {
		t.Errorf("翻页条没有 partial 这一眼：出现 %d 次，应为 1", got)
	}
	if got := strings.Count(bar, "} else if (total > WF_REVIEW_PAGE) {"); got != 1 {
		t.Errorf("总数那支没有排在 partial 之后：出现 %d 次，应为 1", got)
	}
	iIf := strings.Index(bar, "if (partial) {")
	iElse := strings.Index(bar, "} else if (total > WF_REVIEW_PAGE) {")
	if iIf < 0 || iElse < 0 || iElse < iIf {
		t.Fatalf("翻页条没有「先判 partial、再判 total」这一眼（iIf=%d iElse=%d）：部分读数会照旧按不可信的 total 画页码", iIf, iElse)
	}
	branch := bar[iIf:iElse]
	if strings.Contains(branch, "data-wfpage") {
		t.Errorf("部分读数那一支里还画了翻页钮（data-wfpage）：按不可信的总数翻页会把人带进空页")
	}
	if !strings.Contains(branch, "esc(partial)") {
		t.Errorf("部分读数那一支没把后端点名的病因画上页：只剩一句「读数不完整」读不出是哪里坏")
	}
	// ⑦ 那句话本身不许反过来写：把「不完整」画成「正常」是对系统状态的假断言，比不说更糟。
	if !strings.Contains(branch, "不完整") {
		t.Errorf("部分读数那一支没写「不完整」：页面上读不出这一页到底可不可信")
	}
	if strings.Contains(bar, "这一页读数正常") {
		t.Errorf("翻页条里出现「这一页读数正常」：部分读数被说成正常读数")
	}
}

// TestStatic_ReviewActionKeysStayLiveOnPartialRead 「读数坏了」不许带走「已读到的行」。
// 动作键的唯一闸门是 wfReviewActionable(这条状态还能不能被操作)：一旦让它去读 partial
// 或当前档，部分读数那一页里明明能操作的记录会没有「通过并投递」——人只看见按钮没了，
// 看不出是没读到还是读到了但不许动，这一刀会把审核队列变成哑巴。
func TestStatic_ReviewActionKeysStayLiveOnPartialRead(t *testing.T) {
	src := readSplitShard(t, wfReviewsShard)
	load := wfShardWindow(t, src, "function wfLoadReviews", "wfLoadReviews")

	const gate = "var acts = wfReviewActionable(a.status)"
	if got := strings.Count(load, gate); got != 1 {
		t.Errorf("动作键的闸门变形或丢了：出现 %d 次，应为 1", got)
	}
	iGate := strings.Index(load, gate)
	if iGate < 0 {
		t.Fatalf("找不到动作键那一眼，切不出它的取值范围")
	}
	// 从闸门到那一行画完为止，整段里不许出现 partial：出现即说明按钮的生死被读数标记接管。
	rowEnd := strings.Index(load[iGate:], "</div>' + acts")
	if rowEnd < 0 {
		t.Fatalf("找不到行尾的 acts 拼接处：这一行的画法变了，围栏要跟着重抄")
	}
	span := load[iGate : iGate+rowEnd]
	if strings.Contains(span, "partial") {
		t.Errorf("动作键那一支读了 partial：部分读数会把已读到、仍可操作的记录画成没有按钮")
	}
	// 两枚键都要在（只留一枚等于悄悄砍掉一条动作）；终态为什么没键归 wfReviewActionable 判，不靠这里。
	for _, needle := range []string{`data-wfact="approve"`, `data-wfact="skip"`} {
		if !strings.Contains(span, needle) {
			t.Errorf("动作键那一支少了 %s：审核队列少一条能做的动作", needle)
		}
	}
}

// TestStatic_ReviewLoadStillPassesPartialToBar 调用点必须把 partial 传进翻页条：
// 只在函数里判、调用点少传一枚参数，栏位就永远走「可信」那一支。
func TestStatic_ReviewLoadStillPassesPartialToBar(t *testing.T) {
	src := readSplitShard(t, wfReviewsShard)
	load := wfShardWindow(t, src, "function wfLoadReviews", "wfLoadReviews")
	if got := strings.Count(load, "wfRenderReviewBar(total, list.length, partial);"); got != 1 {
		t.Errorf("成功支没把 partial 交给翻页条：出现 %d 次，应为 1", got)
	}
	// 读失败那一支仍走 (0, 0)：它没有回包，也不该凭空多出第三枚参数（那条判据在 fail_cause 那份里）。
	if got := strings.Count(load, "wfRenderReviewBar(0, 0);"); got != 1 {
		t.Errorf("读失败支的清零调用变了形：出现 %d 次，应为 1", got)
	}
}
