package web

// Function Graph · 条件分支围栏（2026-11-09 第四轮）。
//
// 这一轮把「所有边无条件执行」的线性流水线改成真会分叉的图。静态围栏钉四件事：
//  ① 角色预设是合法 JSON，运算符都在实现认得的白名单里；
//  ② 从能力树 / 画布按钮 / 检视器 / 连线标签 / 执行器 / 整图预览的接线都在拼合产物里；
//  ③ 分支可达性按「已作出的决策」算，且条件格透传上游（不能被结果回显覆写）；
//  ④ 内置「条件分支」模板真的分叉再汇聚，分支是在生成运行时图时补的，模板数据保持纯下标边。
// 运行期行为（命中/未命中、跳过格数、标签切换）由系统 Chrome 真机烟测覆盖。

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

var fgCondRolesRe = regexp.MustCompile(`(?s)var FG_COND_ROLES = (\[.*?\n  \]);`)

type fgCondRole struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Desc  string `json:"desc"`
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

func fgReadCondRoles(t *testing.T) []fgCondRole {
	t.Helper()
	app := readStatic(t, "app.js")
	m := fgCondRolesRe.FindStringSubmatch(app)
	if len(m) < 2 {
		t.Fatal("拼合后的 app.js 里找不到 FG_COND_ROLES 的 JSON 数组（结尾须是独立一行 `  ];`）")
	}
	var out []fgCondRole
	if err := json.Unmarshal([]byte(m[1]), &out); err != nil {
		t.Fatalf("FG_COND_ROLES 不是合法 JSON：%v", err)
	}
	return out
}

func TestFGraphCondRolesAreWellFormed(t *testing.T) {
	roles := fgReadCondRoles(t)
	if len(roles) < 4 {
		t.Errorf("条件角色只有 %d 枚，至少要有包含/非空/数值阈值/正则四枚", len(roles))
	}
	seen := map[string]bool{}
	for _, r := range roles {
		if r.ID == "" || seen[r.ID] {
			t.Errorf("条件角色 id 为空或重复：%q", r.ID)
		}
		seen[r.ID] = true
		if strings.TrimSpace(r.Label) == "" || strings.TrimSpace(r.Desc) == "" {
			t.Errorf("条件角色 %s 缺名称或说明", r.ID)
		}
		if !fgCondOpRe.MatchString(r.Op) {
			t.Errorf("条件角色 %s 的运算符 %q 不在实现认得的白名单里", r.ID, r.Op)
		}
	}
}

// 数据齐了但界面没接上等于没交付：树、按钮、检视器、单格试跑、边标签、样式都算接线。
func TestFGraphCondNodeWiringIsServed(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, want := range []string{
		"function fgCondDefaults(", "function fgCondLeavesHtml(", "function fgCondInspectorHtml(",
		"function fgCondPreviewArgs(", "function fgCondBranchArgs(", "function fgCondEvaluate(",
		"function fgTestCondNode(", "function fgNormalizeBranches(", "function fgBranchForNewEdge(",
		"function fgEdgeBranchTag(", "function fgToggleBranch(", "function fgBranchEnabled(",
		"function fgUpstreamFor(", "function fgSkipNote(",
		"group('cap_cond', '条件分支'", "data-fg-add=\"condition\"", "data-fg-run-cond=\"1\"",
		"data-fg-val=\"op\"", "data-fg-branch=", "#fgAddCond", "#fgAddLLM",
		"kind === 'condition'", "fgCondDefaults(ref)", "fgCondSummary(n)",
		"fgCondInspectorHtml(n)", "fgCondPreviewArgs(n)", "condition.check",
		"fgEdgeBranchTag(e, i, mx", "fgToggleBranch(+br.getAttribute",
		"fgNormalizeBranches();", "fgBranchForNewEdge(from)",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了条件分支接线：%s", want)
		}
	}
	html := readStatic(t, "index.html")
	for _, want := range []string{
		`id="fgAddCond"`, "◇ 条件节点", "第一条边是「是」", "29 张内置图",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 少了条件分支入口 / 用法：%s", want)
		}
	}
	css := readStatic(t, "style.css")
	for _, want := range []string{
		".fg-node-cond", ".fg-cond-leaf", ".fg-cond-badge", ".fg-cond-grid",
		".fg-field select", ".fg-edge-label", ".fg-edge-label-box",
		".fg-edge-label-no", ".fg-edge-label-txt", ".fg-skip",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 少了条件分支样式：%s", want)
		}
	}
}

// 分支不是「画两条线」就算数：执行器必须按决策裁掉未命中的分支，且条件格透传上游。
func TestFGraphCondRuntimeSemanticsAreServed(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, want := range []string{
		"var order = fgTopo(), branchDecisions = {};",
		"fgBranchEnabled(id, branchDecisions)", "fgUpstreamFor(id, upstream, branchDecisions)",
		"fgSkipNote(n, box)", "branchDecisions[id] = cd.hit", "upstream[id] = ctx.prev",
		"fgCondEvaluate(n, ctx.prev, innerCtx)", "fgSkipped = 0",
		"跳过 ' + fgSkipped + ' 格", "fgLastRun = []; fgSkipped = 0",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了分支执行语义：%s", want)
		}
	}
	// fgAppendResult 的尾行会把 upstream[nodeId] 覆写成展示用的 data。条件格必须不传
	// nodeId，否则命中分支第一格的 ${upstream} 吃到的是「判定说明」而不是原产出。
	re := regexp.MustCompile(`(?s)if \(n\.kind === 'condition'\) \{\n          var cd = fgCondEvaluate.*?\n        \}`)
	body := re.FindString(app)
	if body == "" {
		t.Fatal("拼合后的 app.js 里找不到条件格执行分支")
	}
	for _, want := range []string{"upstream[id] = ctx.prev", "null, null, cd.args", "branchDecisions[id]"} {
		if !strings.Contains(body, want) {
			t.Errorf("条件格执行分支少了 %s（透传会被结果回显覆盖）", want)
		}
	}
	if strings.Contains(body, "true, id, upstream, cd.args") {
		t.Error("条件格把 nodeId 传给了 fgAppendResult，上游透传会被覆写")
	}
}

// 整图预览照 jsonflow 最小生成集：分支去向塞在 args 里，不往 step 上加第六个字段。
func TestFGraphCondPreviewKeepsMinimalSet(t *testing.T) {
	app := readStatic(t, "app.js")
	re := regexp.MustCompile(`(?s)function fgCondPreviewArgs\(.*?\n  \}`)
	body := re.FindString(app)
	if body == "" {
		t.Fatal("拼合后的 app.js 里找不到 fgCondPreviewArgs 函数体")
	}
	for _, want := range []string{"field", "op", "value"} {
		if !strings.Contains(body, want) {
			t.Errorf("条件格单格预览少字段：%s", want)
		}
	}
	for _, banned := range []string{"thoughts", "finalAnswer", "reason", "stats", "hasModelData"} {
		if strings.Contains(body, banned) {
			t.Errorf("条件格单格预览混进了推理/统计字段：%s", banned)
		}
	}
	whole := regexp.MustCompile(`(?s)function fgPreviewGraphData\(\) \{.*?\n  \}`).FindString(app)
	if whole == "" {
		t.Fatal("拼合后的 app.js 里找不到 fgPreviewGraphData 函数体")
	}
	for _, want := range []string{"fgCondBranchArgs(n)", "condition.check", "trueBranch", "falseBranch"} {
		if !strings.Contains(app, want) {
			t.Errorf("整图预览少了条件分支表达：%s", want)
		}
	}
	for _, banned := range []string{"thoughts", "dropped", "finalAnswer", "stats", "hasModelData"} {
		if strings.Contains(whole, banned) {
			t.Errorf("整图预览不该出现 jsonflow 已裁掉的字段：%s", banned)
		}
	}
}

// 内置分支模板：分叉后必须再汇聚到唯一出口，否则「命中/未命中」总有一路是断头。
func TestFGraphCondPresetsSplitAndMerge(t *testing.T) {
	ps := fgReadPresets(t)
	found := 0
	for _, p := range ps {
		if p.Group != "条件分支" {
			continue
		}
		found++
		cond := -1
		for i, n := range p.Nodes {
			if n.Kind == "condition" {
				cond = i
			}
		}
		if cond < 0 {
			t.Errorf("模板 %s 归在「条件分支」却没有条件格", p.ID)
			continue
		}
		// 条件格出边 ≥2 已由 TestFGraphPresetGraphsAreRunnable 钉住；这里看两条分支是否
		// 最终都连到输出格（分叉 + 汇聚），以及整图边数大于最小生成树。
		if len(p.Edges) < len(p.Nodes) {
			t.Errorf("模板 %s 只有 %d 条边 / %d 格，看不出分叉再汇聚", p.ID, len(p.Edges), len(p.Nodes))
		}
		out := len(p.Nodes) - 1
		if p.Nodes[out].Kind != "output" {
			t.Errorf("模板 %s 的最后一格不是输出", p.ID)
		}
		toOut := 0
		for _, e := range p.Edges {
			if len(e) == 2 && e[1] == out {
				toOut++
			}
		}
		if toOut < 2 {
			t.Errorf("模板 %s 的输出格只有 %d 条入边，两条分支没有汇聚", p.ID, toOut)
		}
	}
	if found < 3 {
		t.Errorf("内置「条件分支」模板只有 %d 张，至少 3 张", found)
	}
	// 模板数据保持纯下标边（Go 侧 [][]int 能解析），分支是生成运行时图时补的。
	app := readStatic(t, "app.js")
	if !strings.Contains(app, "edge.branch = branchSeen[e[0]]++ === 0 ? 'true' : 'false'") {
		t.Error("fgPresetGraph 没给条件出边补「是 / 否」分支")
	}
}
