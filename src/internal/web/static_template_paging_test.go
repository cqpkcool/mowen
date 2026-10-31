package web

// 模板预览「分页」那一处的接线围栏（2026-10-27）。
//
// 它钉的是三处**跨两个 bundle 的接线**，不是版式好不好看（那要真浏览器，见 e2e）：
//  1. 预览注入的那段样式里有没有给排版引擎直出的 .wp-sec 补上纸样（白底 + 影 + 居中）；
//  2. 预览 iframe 拿回 srcdoc 之后有没有跑翻页，且是在 load 之后跑（没排完就量，几何全是 0）；
//  3. 翻页算法有没有从 app.js 那个 IIFE 里开一个跨 bundle 的出口。
//
// 为什么值得单立一本：这三处是「同一套算法在两个 IIFE 之间过桥」的接线，
// 任一侧改名/被误删，前端不会报错、也不会有任何单元测试红——只有用户打开预览才看见
// 「一条没有纸边的长页面」，而那一格正是这一栏唯一给人看的东西。
// 真页几只能由 e2e 量；这里只挡「桥断了」这一类回归。

import (
	"strings"
	"testing"
)

// TestTemplatePreviewPagingIsWired 模板预览那一格：纸样在、翻页在、跨 bundle 出口在。
func TestTemplatePreviewPagingIsWired(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	app := readStatic(t, "app.js")

	// 1. 纸样：只给 .wp-sec，不给 body>* 之外的地方加（内置九套与模型写的模板自带 .page，
	//    它们不会被切，也不该被这一层糊上第二层纸）。
	for _, want := range []string{
		"div.wp-doc>section.wp-sec", // 排版引擎那一版：`div.wp-doc > section.wp-sec`
		"body>section.wp-sec",       // 分节符之后新节直接排在 body 下的那一版
		"background:#fff!important", // 纸必须是白的：桌面是深色的，没白底就是一张透明的框
	} {
		if !contains(al, want) {
			t.Errorf("预览注入的桌面样式里少了「%s」：那一层纸就没有纸样，预览是一条没有纸边的长页面", want)
		}
	}

	// 2. 翻页要在 iframe load 之后跑：算法读的是 offsetTop/scrollHeight，
	//    srcdoc 刚赋进去、内容还没排完时量出来的全是 0，判据会认为「全都装得下」而一张纸都不切。
	for _, want := range []string{"frame.onload", "alRtpPaginate(frame)", "frame.srcdoc"} {
		if !contains(al, want) {
			t.Errorf("预览那一处少了「%s」：翻页要么不跑、要么跑在排完之前", want)
		}
	}

	// 3. 跨 bundle 出口：翻页算法住在 app.js 那个 IIFE 里，预览在 agentloop 那个 IIFE 里。
	if !contains(app, "window.mowenPaginateDocSection = paginateDocSection") {
		t.Error("app.js 没有把 paginateDocSection 开到 window 上：预览那一枚 iframe 取不到它，翻页永远不生效")
	}
	if !contains(al, "window.mowenPaginateDocSection") {
		t.Error("预览这一侧没取 window.mowenPaginateDocSection：翻页算法没有过桥")
	}
}

// TestTemplatePreviewPagingLeavesOtherTemplatesAlone 翻页只认排版引擎那一版，不认模型写的模板。
//
// 挡的是「一有预览就把 body 下所有东西都切一遍」：内置九套与模型交回的模板本身就算一张纸
// （它们自带 .page），里面没有「长到几十页的一节」这个概念，硬切只会把它们一刀劈成两半。
func TestTemplatePreviewPagingLeavesOtherTemplatesAlone(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	body := regionBetween(t, al, "function alRtpPaginate(frame)", "\n  }")
	if body == "" {
		t.Fatal("agentloop.js 里找不到 alRtpPaginate：翻页那一处整个被摘掉了")
	}
	if !contains(body, "section.wp-sec") {
		t.Errorf("翻页的选择器里没有 section.wp-sec：它会拿 body 下的东西乱切\n%s", body)
	}
	// 只切排版引擎那一族，不许出现按 .page 或通配切片的写法。
	for _, bad := range []string{".page", "querySelectorAll('*')", "body > *"} {
		if contains(body, bad) {
			t.Errorf("翻页命中了「%s」：那会把自带 .page 的模板也劈开\n%s", bad, body)
		}
	}
}

// regionBetween 取 from 之后、to 之前的那一段（to 用第一个匹配，from 找不到时返回空）。
func regionBetween(t *testing.T, src, from, to string) string {
	t.Helper()
	i := strings.Index(src, from)
	if i < 0 {
		return ""
	}
	rest := src[i+len(from):]
	j := strings.Index(rest, to)
	if j < 0 {
		return rest
	}
	return rest[:j]
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
