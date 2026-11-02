package web

import (
	"strings"
	"testing"
)

// 两处「读不出来」的前端那一半：后端点了名，页面上必须把那句话画出来。
//
// 判据全部钉在「形状」上（不钉字节半径）：退化形状一处都不许留，点名形状必须挂在读失败的那一支上。

// 审核队列那一片的分片名沿用 static_workflow_review_fail_cause_test.go 里的 wfReviewsShard。
const wfCanvasShard = "static/split/app.js/16f-workflow.js"

// TestStatic_QueueRowRendersMissingJobCause 钉住队列行：职位快照整条查不到时，
// 光一句「（职位标题缺失）」会把账算在「这一轮没抓到职位标题」上——病因（哪条 jobId、为什么查不到）
// 必须来自后端的 jobMissing，并且仍只走 esc() 这一道出口。
func TestStatic_QueueRowRendersMissingJobCause(t *testing.T) {
	src := readSplitShard(t, wfReviewsShard)
	// 退化形状：不问病因、只挂一句「标题缺失」的写法必须一处都不在。
	if n := strings.Count(src, "esc(j.title || '（职位标题缺失）')"); n != 0 {
		t.Fatalf("职位缺失那一行又退回不问病因的写法（命中 %d 处）", n)
	}
	i := strings.Index(src, "var jt = j.title || (a.jobMissing")
	if i < 0 {
		t.Fatal("页面上没有「先看后端病因、再看标题」的那一句——jobMissing 根本没被读")
	}
	seg := src[i:]
	if end := strings.Index(seg, "\n"); end > 0 {
		seg = seg[:end+strings.Index(seg[end+1:], "\n")]
	}
	if !strings.Contains(seg, "职位读不出来：") {
		t.Fatalf("病因那句没拼进标题位（实得 %q）", seg)
	}
	if !strings.Contains(src, "esc(jt)") {
		t.Fatal("标题位没走 esc()——服务端原文直接进 innerHTML")
	}
	// 「职位查得到但快照没标题」仍要有一句回落，代码里只能有那一处（注释里引用它不算）。
	if n := strings.Count(src, ": '（职位标题缺失）');"); n != 1 {
		t.Fatalf("回落那一句代码里应恰好一处，实得 %d 处", n)
	}
}

// TestStatic_CanvasNamesUnreadableGraph 钉住画布详情：库里那份 graph_json 解析不出来时
// nodes/edges 是空数组，画布与「用户还没画」一模一样。选中那一条必须按 graphUnreadable 分支
// 点名病因（还要提醒保存会覆盖盘上原文），不能默默画一张空图。
func TestStatic_CanvasNamesUnreadableGraph(t *testing.T) {
	src := readSplitShard(t, wfCanvasShard)
	// 闸门必须挂在后端那个标记上：写成常量 true 就等于永远点名，也等于永远不点名。
	if n := strings.Count(src, "if (t && t.graphUnreadable) {"); n != 1 {
		t.Fatalf("空画布点名的闸门应恰好一条（挂在 t.graphUnreadable 上），实得 %d 处", n)
	}
	i := strings.Index(src, "if (t && t.graphUnreadable) {")
	head := src[:i]
	load := strings.LastIndex(head, "wfEdit = wfParseFromWf(t);")
	if load < 0 {
		t.Fatal("找不到选中工作流那一段（wfParseFromWf）——这条点名大概挂在了别处")
	}
	if strings.Index(src[load:], "wfRenderEditor();") < 0 {
		t.Fatal("点名没排在渲染之后：提示会被重画抹掉")
	}
	seg := src[i : i+400]
	if !strings.Contains(seg, "wfShowHint('这份画布在库里读不出来：'") {
		t.Fatalf("点名句没走 wfShowHint（实得 %q）", seg)
	}
	if !strings.Contains(seg, "t.graphErr") {
		t.Fatal("后端点名的病因 graphErr 没拼进文案")
	}
	if !strings.Contains(seg, "覆盖") {
		t.Fatal("没提醒「保存会覆盖盘上原文」——这正是坏画布最怕的一次误点")
	}
}
