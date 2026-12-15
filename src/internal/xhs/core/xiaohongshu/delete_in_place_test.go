package xiaohongshu

import (
	"os"
	"strings"
	"testing"
)

func TestCollectMyCommentRefs(t *testing.T) {
	list := []Comment{
		{ID: "a", UserInfo: User{UserID: "ME"}, Content: "我的主评论", SubComments: []Comment{
			{ID: "b", UserInfo: User{UserID: "me", Nickname: "我"}, Content: "我的楼中楼（大小写 ID）"},
			{ID: "c", UserInfo: User{UserID: "OTHER"}, Content: "别人的楼中楼"},
		}},
		{ID: "d", UserInfo: User{Nickname: "我"}, Content: "仅昵称匹配"},
		{ID: "e", UserInfo: User{UserID: "OTHER"}, Content: "别人的"},
	}
	attempted := map[string]bool{"a": true} // a 上轮试过，不能重试
	var got []inPlaceRef
	collectMyCommentRefs(list, "ME", "我", attempted, map[string]bool{}, &got)

	var ids []string
	for _, r := range got {
		ids = append(ids, r.id)
	}
	// b：楼中楼 + 大小写 ID；d：昵称兜底。a 已试过跳过，c/e 是别人的。
	if len(ids) != 2 || ids[0] != "b" || ids[1] != "d" {
		t.Fatalf("收集自己的评论不对：%v（期望 [b d]）", ids)
	}
}

// 终检靠「状态树里所有自己的评论 - 已确认删除成功的 ID」算剩余。
// 页面删完不一定同步 __INITIAL_STATE__，所以已删 ID 必须被扣掉，否则复核永远报未删净。
func TestRemainingCommentRefs(t *testing.T) {
	all := []inPlaceRef{{id: "a"}, {id: "b"}, {id: "c"}}
	got := remainingCommentRefs(all, map[string]bool{"a": true})
	if len(got) != 2 || got[0].id != "b" || got[1].id != "c" {
		t.Fatalf("应只剩未删的 b/c，实际 %+v", got)
	}
	if n := len(remainingCommentRefs(all, map[string]bool{"a": true, "b": true, "c": true})); n != 0 {
		t.Fatalf("全部删完应剩 0，实际 %d", n)
	}
	if n := len(remainingCommentRefs(nil, nil)); n != 0 {
		t.Fatalf("评论树为空且无删除记录应剩 0，实际 %d", n)
	}
}

// 用户 2026-11-22 裁定：「要防止删到同一条记录」。补跑会重开页面、重建 attempted，
// 状态树又不一定同步移除已删评论——必须把上一次已删 ID 预置进两个集合：
// attempted 挡住重复下手，deletedIDs 让终检把陈旧条目扣掉（否则永远误报未删净）。
func TestSeedDeletedIDs(t *testing.T) {
	attempted, deleted := seedDeletedIDs([]string{" a ", "b", "a", "", "  "})
	if len(attempted) != 2 || !attempted["a"] || !attempted["b"] {
		t.Fatalf("账本应去重并 trim：%v", attempted)
	}
	if len(deleted) != 2 || !deleted["a"] || !deleted["b"] {
		t.Fatalf("终检差集也必须拿到同一批 ID：%v", deleted)
	}
	// 终检：账本里只有 a 时，状态树残留的 a 必须被扣掉，b 仍是未删。
	// （上面那本含 a+b 的账本会把两条都扣掉，剩 0 才是对的，别拿它验差集。）
	_, onlyA := seedDeletedIDs([]string{"a"})
	all := []inPlaceRef{{id: "a"}, {id: "b"}}
	if left := remainingCommentRefs(all, onlyA); len(left) != 1 || left[0].id != "b" {
		t.Fatalf("已删 ID 必须被终检扣掉，实际剩余 %+v", left)
	}
	if left := remainingCommentRefs(all, deleted); len(left) != 0 {
		t.Fatalf("a、b 都在账本里时应剩 0，实际 %+v", left)
	}
	// 空账本不应污染两个集合。
	a0, d0 := seedDeletedIDs(nil)
	if len(a0) != 0 || len(d0) != 0 {
		t.Fatalf("空账本不该预置任何 ID：%v %v", a0, d0)
	}
}

// 静态围栏：单篇批删必须真的使用账本，不许只加字段不接线。
func TestStatic_InPlaceUsesDeletedLedger(t *testing.T) {
	b, err := os.ReadFile("delete_in_place.go")
	if err != nil {
		t.Fatalf("读取 delete_in_place.go 失败: %v", err)
	}
	s := string(b)
	for _, frag := range []string{
		"AlreadyDeletedIDs []string",
		"seedDeletedIDs(cfg.AlreadyDeletedIDs)",
		"collectMyCommentRefs(detail.Comments.List, myID, myName, attempted",
		"verifyNoMyCommentsLeft(ctx, page, detailAction, feedID, myID, myName, deletedIDs)",
	} {
		if !strings.Contains(s, frag) {
			t.Errorf("已删评论账本没接进单篇批删：缺少 %q", frag)
		}
	}
	if strings.Contains(s, "attempted := map[string]bool{} // 真正下手删过的 ID") {
		t.Error("检测到旧的无账本初始化回退：补跑会重复删同一条评论")
	}
}

// 2026-11-23 真实账号围栏：状态树只留首屏 10 条，滚进 DOM 的楼中楼回复不在状态树。
// 合并必须取并集（按 ID 去重）、评论数取两者最大值，否则深处评论永远删不到。
func TestMergeCommentRefs_UnionAndMaxCount(t *testing.T) {
	state := []inPlaceRef{
		{id: "a", content: "状态树里的我的评论"},
		{id: "shared", content: "状态树和DOM都有"},
	}
	dom := []inPlaceRef{
		{id: "shared", content: "状态树和DOM都有"}, // 重复，必须去重
		{id: "deep", content: "滚到第46轮才进DOM的楼中楼"},
		{id: "", content: "无ID脏数据"}, // 无 ID 必须丢弃
	}
	refs, loaded := mergeCommentRefs(state, dom, 10, 233)
	if len(refs) != 3 {
		t.Fatalf("并集应去重后剩 3 条（a/shared/deep），实际 %d: %+v", len(refs), refs)
	}
	ids := map[string]bool{}
	for _, r := range refs {
		ids[r.id] = true
	}
	for _, want := range []string{"a", "shared", "deep"} {
		if !ids[want] {
			t.Errorf("并集缺少 %q", want)
		}
	}
	if ids[""] {
		t.Error("无 ID 的脏数据不应进入并集")
	}
	if loaded != 233 {
		t.Errorf("评论数应取状态树10与DOM233的最大值=233，实际 %d", loaded)
	}
	// DOM 比状态树少时也要取状态树的值，不能倒退。
	_, loaded2 := mergeCommentRefs(state, nil, 10, 0)
	if loaded2 != 10 {
		t.Errorf("DOM 无数据时评论数应保持状态树的 10，实际 %d", loaded2)
	}
}

func TestInPlaceDeleteConfigNormalize(t *testing.T) {
	got := InPlaceDeleteConfig{}.normalize()
	if got.MaxComments <= 0 || got.MaxScrollRounds <= 0 || got.ScrollSpeed == "" {
		t.Fatalf("零值配置应填回默认值，实际 %+v", got)
	}
	custom := InPlaceDeleteConfig{MaxComments: 5, MaxScrollRounds: 9, ScrollSpeed: "slow"}.normalize()
	if custom.MaxComments != 5 || custom.MaxScrollRounds != 9 || custom.ScrollSpeed != "slow" {
		t.Fatalf("显式配置不应被覆盖，实际 %+v", custom)
	}
}
