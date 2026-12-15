package xhs

import (
	"fmt"
	"os"
	"strings"
	"testing"

	corexhs "github.com/mowen/mowen-go/src/internal/xhs/core/xiaohongshu"
)

func TestCollectMyCommentedFeeds(t *testing.T) {
	items := []corexhs.NotificationItem{
		{FeedID: "feedA", FeedXsecToken: "tokA", FeedTitle: "笔记A"},
		{FeedID: "feedA", FeedXsecToken: "tokA", FeedTitle: "笔记A"}, // 重复，去重
		{FeedID: "feedB", FeedXsecToken: "tokB"},
		{FeedID: "feedC", FeedXsecToken: "", FeedTitle: "笔记C"}, // 无令牌，跳过
		{FeedID: "", FeedXsecToken: "tokX"},                    // 无 feed_id，忽略
		{FeedID: " feedD ", FeedXsecToken: " tokD "},           // 带空白，应 trim
	}
	refs, skipped := collectMyCommentedFeeds(items)

	if len(refs) != 3 {
		t.Fatalf("期望 3 篇可处理笔记（A/B/D），实际 %d: %+v", len(refs), refs)
	}
	wantIDs := map[string]bool{"feedA": true, "feedB": true, "feedD": true}
	for _, r := range refs {
		if !wantIDs[r.id] {
			t.Errorf("意外的笔记 ID: %q", r.id)
		}
		if r.id == "feedD" && (r.token != "tokD") {
			t.Errorf("令牌未 trim: %q", r.token)
		}
	}
	if len(skipped) != 1 {
		t.Fatalf("期望 1 篇被跳过（笔记C 无令牌），实际 %d: %v", len(skipped), skipped)
	}
	if !containsSub(skipped[0], "笔记C") || !containsSub(skipped[0], "xsec_token") {
		t.Errorf("跳过说明应点明是哪篇、缺什么: %q", skipped[0])
	}
}

func containsSub(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// 用户 2026-11-22 裁定：「没有删完怎么就结束了」。旧版 fr.OK = Deleted>0，
// 删到一条就把超时/加载失败/漏删全吞成绿色成功。现在只有终检真删净才算 OK。
func TestCleanFeedOKRequiresVerifiedClean(t *testing.T) {
	clean := &corexhs.InPlaceDeleteResult{Done: true, Deleted: 2}
	cases := []struct {
		name string
		one  OneFeedClean
		want bool
	}{
		{"终检删净", OneFeedClean{Result: clean}, true},
		{"还有剩余", OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Done: true, Deleted: 2, Remaining: 1}}, false},
		{"删失败过", OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Done: true, Deleted: 2, Failed: 1}}, false},
		{"没走到终检", OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Deleted: 2}}, false},
		{"超时无结果", OneFeedClean{Err: fmt.Errorf("单篇超时")}, false},
		{"删到但带 error", OneFeedClean{Result: clean, Err: fmt.Errorf("未到底")}, false},
		{"结果为空", OneFeedClean{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cleanFeedOK(c.one); got != c.want {
				t.Fatalf("期望 %v，实际 %v（%+v）", c.want, got, c.one)
			}
		})
	}
}

// 补跑只挑未删净的篇；合并时按评论 ID 去重，完成态/剩余/原因以补跑为准。
func TestUnfinishedCleanIndexesAndMerge(t *testing.T) {
	it := func(id string, ok bool) corexhs.InPlaceDeleteItem {
		return corexhs.InPlaceDeleteItem{ID: id, Content: id, OK: ok}
	}
	clean := OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Done: true, Deleted: 3,
		Items: []corexhs.InPlaceDeleteItem{it("a", true), it("b", true), it("c", true)}}}
	bad := OneFeedClean{
		Result: &corexhs.InPlaceDeleteResult{Done: false, Deleted: 1, Remaining: 2, Failed: 1,
			Items: []corexhs.InPlaceDeleteItem{it("a", true), it("d", false)}},
		Err: fmt.Errorf("单篇超时"),
	}
	batch := []OneFeedClean{clean, bad, clean}
	idx := unfinishedCleanIndexes(batch)
	if len(idx) != 1 || idx[0] != 1 {
		t.Fatalf("应只补跑第 1 篇（下标从 0 起），实际 %v", idx)
	}
	// 补跑终检删净：a 已删（账本跳过）、把首次失败的 d 救回来、再新删 e。
	again := OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Done: true, Deleted: 2,
		Items: []corexhs.InPlaceDeleteItem{it("d", true), it("e", true)}}}
	merged := mergeCleanAttempts(bad, again)
	if !cleanFeedOK(merged) {
		t.Fatalf("补跑删净后应判 OK，实际 %+v", merged)
	}
	if merged.Result.Deleted != 3 {
		t.Errorf("去重后应为 a/d/e 共 3 条，实际 %d", merged.Result.Deleted)
	}
	if merged.Result.Failed != 0 {
		t.Errorf("首次失败的 d 被补跑救回后不该再算失败，实际 %d", merged.Result.Failed)
	}
	if merged.Result.Remaining != 0 {
		t.Errorf("补跑结论不许沿用首次的剩余：%+v", merged.Result)
	}
	if len(merged.Result.Items) != 3 {
		t.Errorf("明细应按 ID 去重成 3 条，实际 %+v", merged.Result.Items)
	}
}

// 用户 2026-11-22 裁定：「要防止删到同一条记录」。
// 同一条评论若在首次与补跑里都被记成功，合并后只能算 1 条，绝不能出现「删了 2 条」。
func TestMergeCleanAttemptsDedupesSameComment(t *testing.T) {
	first := OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Deleted: 2,
		Items: []corexhs.InPlaceDeleteItem{{ID: "x", OK: true}, {ID: "x", OK: true}}}}
	again := OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Done: true, Deleted: 2,
		Items: []corexhs.InPlaceDeleteItem{{ID: "x", OK: true}, {ID: "y", OK: true}}}}
	merged := mergeCleanAttempts(first, again)
	if merged.Result.Deleted != 2 || len(merged.Result.Items) != 2 {
		t.Fatalf("同一条评论只应算 1 次：deleted=%d items=%+v", merged.Result.Deleted, merged.Result.Items)
	}
	// 无 ID 的失败明细也不能被互相吞掉。
	withNoID := mergeCleanAttempts(
		OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Items: []corexhs.InPlaceDeleteItem{{Content: "甲", OK: false}}}},
		OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Done: true, Items: []corexhs.InPlaceDeleteItem{{Content: "乙", OK: false}}}},
	)
	if len(withNoID.Result.Items) != 2 {
		t.Fatalf("无 ID 明细应各自保留，实际 %+v", withNoID.Result.Items)
	}
}

// 补跑必须携带「首次已删成功的评论 ID」，否则重开页面会重复删同一条。
func TestDeletedIDsFromCleanAndRetryLedger(t *testing.T) {
	first := OneFeedClean{Result: &corexhs.InPlaceDeleteResult{Items: []corexhs.InPlaceDeleteItem{
		{ID: " a ", OK: true}, {ID: "b", OK: false}, {ID: "a", OK: true}, {ID: "  ", OK: true}, {ID: "c", OK: true},
	}}}
	got := deletedIDsFromClean(first)
	if len(got) != 2 || got[0] != "a" || got[1] != "c" {
		t.Fatalf("应只取成功且非空的 ID、trim 后按出现顺序去重，实际 %v", got)
	}
	if got := deletedIDsFromClean(OneFeedClean{Err: fmt.Errorf("超时")}); len(got) != 0 {
		t.Fatalf("超时无结果时账本应为空，实际 %v", got)
	}
	base := []FeedToClean{{FeedID: "f0", XsecToken: "t0"}, {FeedID: "f1", XsecToken: "t1"}}
	batch := []OneFeedClean{{Result: &corexhs.InPlaceDeleteResult{Done: true}}, first}
	feeds := retryFeedsFor(batch, []int{1}, base)
	if len(feeds) != 1 || feeds[0].FeedID != "f1" || feeds[0].XsecToken != "t1" {
		t.Fatalf("补跑目标应对准未删净的那篇：%+v", feeds)
	}
	if len(feeds[0].AlreadyDeletedIDs) != 2 {
		t.Fatalf("补跑丢了已删 ID 账本：%+v", feeds[0])
	}
	if len(retryFeedsFor(batch, []int{9}, base)) != 0 {
		t.Fatal("越界下标不该构造出补跑目标")
	}
}

// 静态围栏：汇总层不许再出现「删到几条就返回 nil」的旧判定。
func TestStatic_EverywhereNeverReportsSuccessWhenUnfinished(t *testing.T) {
	src, err := os.ReadFile("delete_my_comments_everywhere.go")
	if err != nil {
		t.Fatalf("读取 delete_my_comments_everywhere.go 失败: %v", err)
	}
	s := string(src)
	for _, frag := range []string{
		"cleanFeedOK", "unfinishedCleanIndexes", "mergeCleanAttempts",
		"everywhereMaxRetry", "DeleteMyCommentsAcrossFeeds(ctx, againFeeds",
		"FeedsUnfinished", "res.Remaining > 0", "未删净：",
		// 防止重复删到同一条记录：补跑带账本 + 合并去重 + 全局计数去重
		"retryFeedsFor(batch, todo, toClean)", "deletedIDsFromClean",
		"AlreadyDeletedIDs", "dedupDeleteItems", "globalDeleted",
	} {
		if !strings.Contains(s, frag) {
			t.Errorf("可靠性围栏失败：缺少 %q", frag)
		}
	}
	for _, bad := range []string{
		"fr.OK = one.Result.Deleted > 0",              // 删到一条就当成功
		"if res.Deleted == 0 {",                       // 只要总共删到就吞掉其它篇的失败
		"merged.Deleted += first.Result.Deleted",      // 两轮直接相加会把同一条算成 2 条
		"againFeeds = append(againFeeds, toClean[i])", // 补跑不带已删账本＝重复删
	} {
		if strings.Contains(s, bad) {
			t.Errorf("检测到已推翻的旧汇总逻辑回退：%q", bad)
		}
	}
}

// 笔记本身 404（已被作者删除/失效）不是"没删净"：网页端连评论区都没有，
// 补跑一万次也不会有结果。必须跳过，不能让一篇死笔记拖累整批报错。
func TestUnfinishedCleanIndexesSkipsGoneFeed(t *testing.T) {
	batch := []OneFeedClean{
		{Err: fmt.Errorf("包装一下: %w", corexhs.ErrFeedGone)},
		{Err: fmt.Errorf("单篇超时")},
		{Result: &corexhs.InPlaceDeleteResult{Done: true}},
	}
	got := unfinishedCleanIndexes(batch)
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("只有超时篇需要补跑，404 篇应跳过；实际 %v", got)
	}
}
