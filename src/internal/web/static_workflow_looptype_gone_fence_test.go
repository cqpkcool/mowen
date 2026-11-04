package web

import (
	"strings"
	"testing"
)

// 绑定行砍掉第二枚下拉之后，「AgentLoop 类型」这一族在全仓的落点。
//
// 为什么钉这一族（2026-11-05 用户裁定「按方案 1 砍掉」而不是把它做成真的）：
// agentloop 画布是员工（worker）名下那张，引擎按 workerID 取画布，RunOptions 里根本没有
// LoopType 这一维——工作流上再挂一枚「agentloop 类型」选了不改变任何事，界面上是一个
// 按得动、存得下、回显得出，但运行期没人读的旋钮。这种旋钮最容易复活：补一个下拉、
// 存一列、回显一次，三处各自都不起眼，围栏只能整族盯。
const (
	wfBindHTMLShard  = "static/split/index.html/01d-workflow-modal"
	wfTreeShardFence = "static/split/app.js/16k-workflow-tree.js"
	wfFlowJSShard    = "static/split/app.js/16j-workflow-siteflow.js"
	wfGoStore        = "../workflow/store.go"
	wfGoHandler      = "handler/workflow_handler.go"
)

// loopFamilyNeedles 这一族的全部名字：JS 里的键、DOM 的 id、后端的字段、库里的列。
// 中文那句「AgentLoop 覆盖」是节点属性窗里那一格的标题，也算名字——只删控件留标题，
// 用户会看见一句没有对应旋钮的说明。
var loopFamilyNeedles = []string{"loopType", "LoopType", "loop_type", "wfBindHint", "AgentLoop 覆盖"}

// TestWorkflowLoopTypeGone_Frontend 前端五枚分片里这一族一个名字都不许留。
func TestWorkflowLoopTypeGone_Frontend(t *testing.T) {
	for _, rel := range []string{
		wfBindHTMLShard, wfDropdownShard, wfTreeShardFence, wfFlowJSShard,
		"static/split/style.css/23-workflow.css",
	} {
		src := readSplitShard(t, rel)
		for _, n := range loopFamilyNeedles {
			if c := strings.Count(src, n); c != 0 {
				t.Errorf("%s 里又出现了 %q（%d 处）：这一族已经整族删掉，引擎没有这一维，加了就是第二枚没人读的旋钮", rel, n, c)
			}
		}
	}
}

// TestWorkflowBindRowHasOneSelect 绑定行的当且仅当形状：一枚 select，id 是 wfWorker。
//
// 上一族（删干净）与下一族（又长回来）都由这一条兜：数 select 的枚数而不是找某个 id 不在，
// 因为「换成另一枚名字不同的下拉」同样违反裁定，却躲得过按名字找的判据。
func TestWorkflowBindRowHasOneSelect(t *testing.T) {
	html := readSplitShard(t, wfBindHTMLShard)
	// 终点锚取绑定行下面那一格保存提示（整份 HTML 里唯一）：这行内没有嵌套 div，
	// 但 `</div>` 有 47 处，拿它当锚会被 wfBetweenN67 的唯一性闸直接拦下。
	row := wfBetweenN67(t, html, `<div class="wf-form wf-form-bind">`, `<div class="wf-save-hint" id="wfSaveHint"`)
	if c := strings.Count(row, "<select"); c != 1 {
		t.Errorf("绑定行有 %d 枚 select，应为 1（只留员工那一格）", c)
	}
	if !strings.Contains(row, `id="wfWorker"`) {
		t.Error("绑定行那唯一一枚不是 #wfWorker：员工这一格才是运行期真正有人读的那一格")
	}
}

// TestWorkflowLoopTypeGone_Backend Go 侧同一条口径：入参、出参、字段都没有这一维；
// 库上那一列只剩「删它」这一处用途（迁移清单里恰好两次点名：一行注释 + 一行清单）。
func TestWorkflowLoopTypeGone_Backend(t *testing.T) {
	h := readRepoFile(t, wfGoHandler)
	for _, n := range []string{"loopType", "LoopType"} {
		if c := strings.Count(h, n); c != 0 {
			t.Errorf("handler 里还有 %q（%d 处）：接口不再收也不再回显这一格", n, c)
		}
	}
	s := readRepoFile(t, wfGoStore)
	if !strings.Contains(s, `var wfDefDropCols = []string{"loop_type"}`) {
		t.Error("store.go 里那条 DROP COLUMN 迁移没了：老库上的 workflow_defs.loop_type 会永远留着")
	}
	if c := strings.Count(s, "loop_type"); c != 2 {
		t.Errorf("store.go 点名 loop_type %d 次，应为 2（迁移注释 + 删除清单）：多一处就是有人把它读回来或写回去了", c)
	}
}
