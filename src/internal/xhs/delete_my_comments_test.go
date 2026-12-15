package xhs

import (
	"reflect"
	"strings"
	"testing"

	corexhs "github.com/mowen/mowen-go/src/internal/xhs/core/xiaohongshu"
)

func TestCollectMyCommentsRecursive(t *testing.T) {
	list := []corexhs.Comment{
		{ID: "a", UserInfo: corexhs.User{UserID: "ME", Nickname: "我"}, SubComments: []corexhs.Comment{
			{ID: "b", UserInfo: corexhs.User{UserID: "ME", Nickname: "我"}},
			{ID: "b2", UserInfo: corexhs.User{UserID: "OTHER"}},
		}},
		{ID: "c", UserInfo: corexhs.User{UserID: "ME"}},
	}
	// a 在上一轮已经试过（哪怕失败），本轮不能重试；b 是楼中楼，必须递归捞出来。
	attempted := map[string]bool{"a": true}
	var got []corexhs.Comment
	collectMyComments(list, "me", "", attempted, map[string]bool{}, &got)
	var ids []string
	for _, c := range got {
		ids = append(ids, c.ID)
	}
	if !reflect.DeepEqual(ids, []string{"b", "c"}) {
		t.Fatalf("收集自己的评论不对：%v（期望 [b c]，不能重试 a，也不能漏楼中楼 b）", ids)
	}
}

func TestIsPlaceholderArg(t *testing.T) {
	// 模板占位符必须被识别，否则用户直接点运行会带假值去查评论、静默失败。
	for _, v := range []string{
		"从搜索结果复制 xsec_token",
		"填笔记 feed_id（从搜索结果复制）",
		"填要删除的评论 ID（从笔记详情获取）",
		"请替换 xxx",
	} {
		if !isPlaceholderArg(v) {
			t.Errorf("应识别为占位符: %q", v)
		}
	}
	// 真值不能误伤：feed_id 是 24 位十六进制，xsec_token 是无中文的令牌串。
	for _, v := range []string{
		"6afd4f19000000002301210e",
		"LBndgyLvWAXw6-IkW1jAV6fmtDBP7pNOziuXidw6i-PKM=",
		"",
	} {
		if isPlaceholderArg(v) {
			t.Errorf("真值被误判为占位符: %q", v)
		}
	}
}

func TestDeleteRunFailed(t *testing.T) {
	cases := []struct {
		name string
		res  *DeleteMyCommentsResult
		want bool
	}{
		{"一条没删", &DeleteMyCommentsResult{Found: 1, Done: true, StopReason: "没有发现自己的评论"}, true},
		{"有失败项", &DeleteMyCommentsResult{Deleted: 2, Failed: 1, Done: true}, true},
		{"有剩余", &DeleteMyCommentsResult{Deleted: 1, Remaining: 2, Done: false}, true},
		{"全删成功", &DeleteMyCommentsResult{Found: 3, Deleted: 3, Remaining: 0, Done: true}, false},
		{"nil", nil, true},
	}
	for _, tc := range cases {
		if got := deleteRunFailed(tc.res); got != tc.want {
			t.Errorf("%s: deleteRunFailed=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDeleteFailureDetailHasReason(t *testing.T) {
	res := &DeleteMyCommentsResult{Items: []DeleteMyCommentsItem{
		{Round: 1, Content: "测试评论内容", Reason: "菜单里未找到删除项"},
	}}
	got := deleteFailureDetail(res)
	for _, kw := range []string{"第1轮", "测试评论内容", "菜单里未找到删除项"} {
		if !strings.Contains(got, kw) {
			t.Errorf("失败明细缺少 %q: %s", kw, got)
		}
	}
}

func TestIsMyCommentNicknameFallback(t *testing.T) {
	// 登录态只拿到昵称时也能认出自己的评论；大小写不同的 userID 也算同一个。
	c1 := corexhs.Comment{UserInfo: corexhs.User{UserID: "ABC", Nickname: "小李"}}
	if !isMyComment(c1, "abc", "") {
		t.Error("userID 大小写不同应视为同一账号")
	}
	c2 := corexhs.Comment{UserInfo: corexhs.User{UserID: "OTHER", Nickname: "小李"}}
	if !isMyComment(c2, "", "小李") {
		t.Error("没有 userID 时应按昵称兜底识别自己的评论")
	}
	c3 := corexhs.Comment{UserInfo: corexhs.User{UserID: "OTHER", Nickname: "别人"}}
	if isMyComment(c3, "ME", "小李") {
		t.Error("别人的评论不能被删")
	}
}
