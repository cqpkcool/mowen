package web

// Function Graph 内置模板围栏（2026-11-09）。
//
// 为什么模板数据要能被 Go 直接解析：app.js/17-function-graph-presets.js 里的 FG_PRESETS
// 是**合法 JSON**，界面用它、测试也用它，不存在「测试里抄一份清单、界面里另一份」的漂移。
// 这里走 readStatic(t,"app.js") 读的是 webstatic 拼合后浏览器真正拿到的那份，
// 顺带钉住新分片确实进了服务；真实工具名 / 参数键与 /api/tools 的全量比对在真机烟测里做
// （运行期注册表含插件扩展，静态构造 CreateDefault 会起 UIA/浏览器常驻线程，不适合单测）。

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

type fgPresetNode struct {
	Kind   string            `json:"kind"`
	Label  string            `json:"label"`
	Ref    string            `json:"ref"`
	Value  string            `json:"value"`
	Params map[string]string `json:"params"`
	System string            `json:"system"`
	Prompt string            `json:"prompt"`
	Field  string            `json:"field"`
	Op     string            `json:"op"`
}

type fgPreset struct {
	ID    string         `json:"id"`
	Group string         `json:"group"`
	Name  string         `json:"name"`
	Desc  string         `json:"desc"`
	Input string         `json:"input"`
	Nodes []fgPresetNode `json:"nodes"`
	Edges [][]int        `json:"edges"`
}

var (
	fgPresetArrayRe = regexp.MustCompile(`(?s)var FG_PRESETS = (\[.*?\n  \]);`)
	fgPresetIDRe    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	fgToolRefRe     = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	fgParamKeyRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	fgTemplateRefRe = regexp.MustCompile(`^\$\{(input|upstream|prev|input\.[A-Za-z_][A-Za-z0-9_]*|step\.[0-9]+)\}$`)
	fgTemplateAnyRe = regexp.MustCompile(`\$\{[^}]*\}`)
	fgCondOpRe      = regexp.MustCompile(`^(contains|equals|not_empty|gt|lt|regex|truthy)$`)
)

func fgReadPresets(t *testing.T) []fgPreset {
	t.Helper()
	app := readStatic(t, "app.js")
	m := fgPresetArrayRe.FindStringSubmatch(app)
	if len(m) < 2 {
		t.Fatal("拼合后的 app.js 里找不到 FG_PRESETS 的 JSON 数组（结尾须是独立一行 `  ];`）")
	}
	var out []fgPreset
	if err := json.Unmarshal([]byte(m[1]), &out); err != nil {
		t.Fatalf("FG_PRESETS 不是合法 JSON：%v", err)
	}
	return out
}

// 用户硬指标：内置至少 18 种，且点开就能跑。
func TestFGraphPresetsAtLeast18(t *testing.T) {
	ps := fgReadPresets(t)
	if len(ps) < 18 {
		t.Errorf("内置模板只有 %d 张，用户要求至少 18 张", len(ps))
	}
	t.Logf("内置模板 %d 张", len(ps))
}

func TestFGraphPresetsHaveUniqueWellFormedIDs(t *testing.T) {
	ps := fgReadPresets(t)
	seen := map[string]bool{}
	for _, p := range ps {
		if !fgPresetIDRe.MatchString(p.ID) {
			t.Errorf("模板 id 不合法：%q", p.ID)
		}
		if seen[p.ID] {
			t.Errorf("模板 id 重复：%s", p.ID)
		}
		seen[p.ID] = true
		if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Desc) == "" ||
			strings.TrimSpace(p.Group) == "" || strings.TrimSpace(p.Input) == "" {
			t.Errorf("模板 %s 的 name/desc/group/input 有空值", p.ID)
		}
	}
}

// 每格都要是能载入即跑的图：一入口、一出口、至少一枚工具，连线端点合法、连通且无环。
func TestFGraphPresetGraphsAreRunnable(t *testing.T) {
	ps := fgReadPresets(t)
	for _, p := range ps {
		n := len(p.Nodes)
		if n < 3 {
			t.Errorf("%s 只有 %d 个节点，至少要有 输入/工具/输出 三格", p.ID, n)
			continue
		}
		var ins, outs, tools, llms, conds int
		for i, nd := range p.Nodes {
			switch nd.Kind {
			case "input":
				ins++
				if strings.TrimSpace(nd.Value) == "" {
					t.Errorf("%s 的第 %d 格是输入但没给示例值", p.ID, i)
				}
			case "output":
				outs++
			case "tool", "func":
				tools++
				if !fgToolRefRe.MatchString(nd.Ref) {
					t.Errorf("%s 的第 %d 格工具名不合法：%q", p.ID, i, nd.Ref)
				}
				if strings.TrimSpace(nd.Label) == "" {
					t.Errorf("%s 的第 %d 格没给节点标题", p.ID, i)
				}
				for k, v := range nd.Params {
					if !fgParamKeyRe.MatchString(k) {
						t.Errorf("%s 的第 %d 格参数键不合法：%q", p.ID, i, k)
					}
					for _, hit := range fgTemplateAnyRe.FindAllString(v, -1) {
						if !fgTemplateRefRe.MatchString(hit) {
							t.Errorf("%s 的第 %d 格参数 %s 用了不认识的模板变量 %s", p.ID, i, k, hit)
						}
					}
				}
			case "condition":
				// 条件格：必须给出合法运算符与标题，且出边由下面统一判成两条分支。
				conds++
				if strings.TrimSpace(nd.Label) == "" {
					t.Errorf("%s 的第 %d 格条件没给节点标题", p.ID, i)
				}
				if !fgCondOpRe.MatchString(nd.Op) {
					t.Errorf("%s 的第 %d 格条件运算符不合法：%q", p.ID, i, nd.Op)
				}
				for _, hit := range fgTemplateAnyRe.FindAllString(nd.Value, -1) {
					if !fgTemplateRefRe.MatchString(hit) {
						t.Errorf("%s 的第 %d 格条件比较值用了不认识的模板变量 %s", p.ID, i, hit)
					}
				}
			case "llm":
				// 用户这一轮的硬指标：LLM 格必须定义系统角色，且提示词真的带上个节点产出。
				llms++
				if strings.TrimSpace(nd.Label) == "" {
					t.Errorf("%s 的第 %d 格 LLM 没给节点标题", p.ID, i)
				}
				if strings.TrimSpace(nd.System) == "" || strings.TrimSpace(nd.Prompt) == "" {
					t.Errorf("%s 的第 %d 格 LLM 缺系统角色或提示词", p.ID, i)
				}
				if !strings.Contains(nd.Prompt, "${upstream}") {
					t.Errorf("%s 的第 %d 格 LLM 提示词没引用 ${upstream}（提示+上个节点产出）", p.ID, i)
				}
				for _, hit := range fgTemplateAnyRe.FindAllString(nd.Prompt, -1) {
					if !fgTemplateRefRe.MatchString(hit) {
						t.Errorf("%s 的第 %d 格 LLM 提示词用了不认识的模板变量 %s", p.ID, i, hit)
					}
				}
			default:
				t.Errorf("%s 的第 %d 格 kind 未知：%q", p.ID, i, nd.Kind)
			}
		}
		if ins != 1 || outs != 1 || tools < 1 {
			t.Errorf("%s 的形状不对：input=%d output=%d tool=%d（要 1/1/≥1；LLM 模板的上游也必须有真工具）", p.ID, ins, outs, tools)
		}
		if llms > 0 && tools < 1 {
			t.Errorf("%s 的 LLM 格前面没有工具产出，${upstream} 会是空的", p.ID)
		}
		if conds > 0 {
			t.Logf("%s 含 %d 格条件节点", p.ID, conds)
		}
		if len(p.Edges) < n-1 {
			t.Errorf("%s 只有 %d 条边，%d 个节点至少要 %d 条才连得起来", p.ID, len(p.Edges), n, n-1)
		}
		indeg := make([]int, n)
		outdeg := make([]int, n)
		adj := make([][]int, n)
		for _, e := range p.Edges {
			if len(e) != 2 {
				t.Errorf("%s 有形状不对的边：%v", p.ID, e)
				continue
			}
			if e[0] < 0 || e[1] < 0 || e[0] >= n || e[1] >= n || e[0] == e[1] {
				t.Errorf("%s 的边端点越界或自环：%v", p.ID, e)
				continue
			}
			indeg[e[1]]++
			outdeg[e[0]]++
			adj[e[0]] = append(adj[e[0]], e[1])
		}
		// Kahn：能排完所有节点才叫无环；顺带钉住除输出外每格都有出边、除输入外每格都有入边。
		deg := append([]int(nil), indeg...)
		queue := []int{}
		for i := 0; i < n; i++ {
			if deg[i] == 0 {
				queue = append(queue, i)
			}
		}
		visited := 0
		for len(queue) > 0 {
			u := queue[0]
			queue = queue[1:]
			visited++
			for _, v := range adj[u] {
				deg[v]--
				if deg[v] == 0 {
					queue = append(queue, v)
				}
			}
		}
		if visited != n {
			t.Errorf("%s 的连线有环（拓扑只排出 %d/%d 格）", p.ID, visited, n)
		}
		for i := 0; i < n; i++ {
			if p.Nodes[i].Kind != "output" && outdeg[i] == 0 {
				t.Errorf("%s 的第 %d 格是断头路，没有出边", p.ID, i)
			}
			if p.Nodes[i].Kind != "input" && indeg[i] == 0 {
				t.Errorf("%s 的第 %d 格没有上游入边", p.ID, i)
			}
			if p.Nodes[i].Kind == "input" && indeg[i] != 0 {
				t.Errorf("%s 的输入格不该有入边", p.ID)
			}
			if p.Nodes[i].Kind == "output" && outdeg[i] != 0 {
				t.Errorf("%s 的输出格不该有出边", p.ID)
			}
			if p.Nodes[i].Kind == "condition" && outdeg[i] < 2 {
				t.Errorf("%s 的第 %d 格条件只有 %d 条出边，至少要「是 / 否」两条", p.ID, i, outdeg[i])
			}
		}
	}
}

// 用户点名的那张：读取图片进行 OCR 识别，必须真的走 image_ocr 且把入口路径递给 path。
func TestFGraphPresetOCRIsBuiltIn(t *testing.T) {
	ps := fgReadPresets(t)
	for _, p := range ps {
		if p.ID != "ocr_image" {
			continue
		}
		if !strings.Contains(p.Name, "OCR") || !strings.Contains(p.Desc, "图片") {
			t.Errorf("ocr_image 的名称/说明没写清是图片 OCR：%s / %s", p.Name, p.Desc)
		}
		found := false
		for _, nd := range p.Nodes {
			if nd.Kind == "tool" && nd.Ref == "image_ocr" {
				found = true
				if nd.Params["path"] != "${input.text}" {
					t.Errorf("image_ocr 的 path 应接 ${input.text}，实际 %q", nd.Params["path"])
				}
			}
		}
		if !found {
			t.Error("ocr_image 里没有 image_ocr 工具格")
		}
		return
	}
	t.Error("内置模板里找不到 ocr_image")
}

func TestFGraphPresetGroupsCoverSix(t *testing.T) {
	ps := fgReadPresets(t)
	by := map[string]int{}
	for _, p := range ps {
		by[p.Group]++
	}
	if len(by) < 6 {
		t.Errorf("内置模板只覆盖 %d 类场景，至少 6 类", len(by))
	}
	for g, n := range by {
		if n < 1 {
			t.Errorf("分类 %s 是空的", g)
		}
	}
	t.Logf("覆盖 %d 类场景", len(by))
}

// 数据齐了但界面没接上，一样是没交付：钉住四处接线都在拼合产物里。
func TestFGraphPresetUIWiringIsServed(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, want := range []string{
		"function fgPresetDialog()", "function fgLoadPreset(", "function fgPresetGraph(",
		"parent('preset', '模板'", "data-fg-preset-load", "fgConfirmReplace(",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了内置模板接线：%s", want)
		}
	}
	html := readStatic(t, "index.html")
	for _, want := range []string{`id="fgPresets"`, `id="fgRunNow"`, `data-fg-run="1"`, `▤ 模板库`} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 少了内置模板入口：%s", want)
		}
	}
	css := readStatic(t, "style.css")
	for _, want := range []string{".fg-preset-card", ".fg-preset-grid", ".fg-preset-leaf", ".fg-preset-chain"} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 少了内置模板样式：%s", want)
		}
	}
}

// 2026-11-22 用户裁定：「开几个 page 由节点配置，默认 5 个」。
// 全量删除模板必须把 concurrency 写进工具节点 params，否则节点属性窗体里只会显示
// ${upstream}（上游一大段汇总文本被当数字解析），用户根本无从配置、默认路数还会漂移。
func TestFGraphPresetXhsDeleteConcurrencyIsConfigurable(t *testing.T) {
	ps := fgReadPresets(t)
	for _, p := range ps {
		if p.ID != "xhs_delete_all_my_comments" {
			continue
		}
		found := false
		for _, nd := range p.Nodes {
			if nd.Kind != "tool" || nd.Ref != "xhs_delete_all_my_comments" {
				continue
			}
			found = true
			if nd.Params["concurrency"] != "5" {
				t.Errorf("全量删除节点的 concurrency 默认是 %q，用户要求默认 5 个 page", nd.Params["concurrency"])
			}
			if nd.Params["max_feeds"] == "" || nd.Params["max_rounds_per_feed"] == "" {
				t.Errorf("节点另外两项参数不该被挤掉：%v", nd.Params)
			}
		}
		if !found {
			t.Error("模板里没有 xhs_delete_all_my_comments 工具格")
		}
		schema := readRepoFile(t, "../tool/impl/xhs_tools_mutating.go")
		if !strings.Contains(schema, `concurrency", tsvc.Num(`) || !strings.Contains(schema, "默认 5") {
			t.Error("工具 schema 必须把 concurrency 暴露成可配参数，且默认写成 5")
		}
		return
	}
	t.Error("内置模板里找不到 xhs_delete_all_my_comments")
}
