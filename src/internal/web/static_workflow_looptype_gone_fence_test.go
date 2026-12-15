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

// TestWorkflowBindRowHasOneSelect 员工这一格的当且仅当形状（批次 11 换形，2026-11-06）。
//
// 旧形状是编辑器顶上一枚常驻下拉；用户裁定基础数据只在「新建工作流」弹出的那一扇窗里录，
// 于是绑定行整族删除。这一条跟着换成两问，仍然按「数枚数」而不是「找某个 id 不在」——
// 上一族（删干净）与下一族（又长回来）都由它兜，换成另一枚名字不同的控件同样躲不过。
//  ① 编辑器静态标记里一枚 select 都没有：留着就是第二把写者，窗里改了、保存用的还是表单那一份；
//  ② 那一扇窗只构造唯一一枚 #wfDlgWorker：两枚下拉各选各的，历史上被点过名（预览窗里那枚版式下拉同因）。
func TestWorkflowBindRowHasOneSelect(t *testing.T) {
	html := readSplitShard(t, wfBindHTMLShard)
	if c := strings.Count(html, "<select"); c != 0 {
		t.Errorf("工作流编辑器的静态标记里有 %d 枚 select，应为 0：员工这一格只住在那一扇窗里", c)
	}
	if c := strings.Count(html, `id="wfName"`); c != 0 {
		t.Errorf("编辑器里又出现 id=\"wfName\"（%d 处）：改名字只有左栏右键「重命名」一把，"+
			"两处都能改姓名就是串台的起点", c)
	}
	tree := readSplitShard(t, "static/split/app.js/16k-workflow-tree.js")
	if c := strings.Count(tree, `<select id="wfDlgWorker"`); c != 1 {
		t.Errorf("窗里那枚员工下拉构造 %d 处，应为 1（多一处就是两把写者，少一处窗开起来是空的）", c)
	}
	if c := strings.Count(tree, `<input id="wfDlgName"`); c != 1 {
		t.Errorf("窗里那枚名称输入构造 %d 处，应为 1（只在 mode=new 那一支画）", c)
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
