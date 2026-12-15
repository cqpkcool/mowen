package web

// jsonflow「数据浏览」窗的接线围栏（2026-11-09）。
//
// 这一族故障都是静默的：按钮点了没反应（委托掉了）、树里类型徽标全黑（CSS 漏了类）、
// 或者有人顺手给预览加了一次 POST（「预览只算不写、不调模型」被破坏）。
// 这里钉住：两枚入口 → 同一个只读浏览窗 → 每个动态拼出来的 class 都有样式。

import (
	"strings"
	"testing"
)

func TestStatic_JSONFlowExplorerEntriesAndShellAreWired(t *testing.T) {
	ui := readSplitShard(t, "static/split/app.js/16y-json-explorer.js")
	countNeedle(t, ui, "function wfJsonExplorer(data, opts) {", 1)
	countNeedle(t, ui, "wfDialog(opts.title", 1) // 复用系统那扇居中卡片壳
	countNeedle(t, ui, "wjxFlowOfEdit()", 2)     // 定义 + 生成后工作流那一枚入口
	countNeedle(t, ui, "JSON.stringify(root, null, 2)", 1) // 复制 / 原始视图同源
	countNeedle(t, ui, "api('", 0)                        // 只读浏览窗：不新增接口、不写库、不调模型
	for _, needle := range []string{
		"data-wjx-open", "wjxSetPreviewFlow", "JSON.parse(data)",
		"data-wjx-act=\"expand\"", "data-wjx-act=\"collapse\"",
		"data-wjx-act=\"copy\"", "data-wjx-act=\"view\"",
		"data-wjx-more=", "data-wjx-copy=", "data-wjx-children=",
		"wjx-hit", "wjx-hide", "wjx-raw",
	} {
		if !strings.Contains(ui, needle) {
			t.Errorf("数据浏览窗少了 %s：交互或样式会静默失效", needle)
		}
	}

	exp := readSplitShard(t, expShard)
	countNeedle(t, exp, "wjxSetPreviewFlow(flow);", 1)
	countNeedle(t, exp, "data-wjx-open=\"preview\"", 1)
	countNeedle(t, exp, "data-wjx-open=\"flow\"", 1)
	countNeedle(t, exp, "wjxFlowOfEdit()", 1)
	countNeedle(t, exp, "jsonflow · 执行步骤与参数", 1) // 与既有围栏同口径，仍只有一处
}

func TestStatic_JSONFlowExplorerClassesHaveCSS(t *testing.T) {
	css := readSplitShard(t, "static/split/style.css/34-json-explorer.css")
	// 类型 / 值这两组类名是运行时按 typeof 拼出来的，漏一条的表现是整类节点变黑字。
	for _, cls := range []string{
		".wjx-overlay > .modal-box > .wjx-body", // 顶掉 .wf-boot-body 的 62vh 上限
		".wjx-intro", ".wjx-intro-main", ".wjx-tag",
		".wjx-tools", ".wjx-search", ".wjx-search-ico", ".wjx-stats", ".wjx-status", ".wjx-crumb",
		".wjx-view", ".wjx-tree", ".wjx-raw",
		".wjx-node", ".wjx-row", ".wjx-toggle", ".wjx-key", ".wjx-colon", ".wjx-root",
		".wjx-type", ".wjx-summary", ".wjx-val", ".wjx-more", ".wjx-acts", ".wjx-mini",
		".wjx-children", ".wjx-hide", ".wjx-hit", ".wjx-empty", ".wjx-empty-ico", ".wjx-clip",
		".wjx-entry", ".wjx-entry-note",
		".wjx-t-object", ".wjx-t-array", ".wjx-t-string", ".wjx-t-number", ".wjx-t-boolean", ".wjx-t-null",
		".wjx-v-string", ".wjx-v-number", ".wjx-v-boolean", ".wjx-v-null",
	} {
		if !strings.Contains(css, cls) {
			t.Errorf("style.css/34 少了 %s：新 class 必须有 CSS", cls)
		}
	}
}
