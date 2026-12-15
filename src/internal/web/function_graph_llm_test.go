package web

// Function Graph · LLM 节点围栏（2026-11-09 第三轮）。
//
// 用户这一轮的要求是「把调用 llm 也做成一个节点，能够定义系统角色，提示+上个节点产出」。
// 这里全部走 readStatic 读**拼合后**的产物，钉住四件容易悄悄漂掉的事：
//  ① 角色预设是合法 JSON，每个都有系统角色，提示词真的引用 ${upstream}；
//  ② 节点从树/工具栏/检视器/执行器到参数 JSON 预览的接线都在浏览器拿到的那份里；
//  ③ 内置「大模型链路」模板的 LLM 格，上游必须是一枚真工具（否则 ${upstream} 是空的）；
//  ④ 后端那条 /api/ai/fgraph/llm 注册了、system 排在 prompt 前、且同样走 20s 硬超时。

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

var fgLLMRolesRe = regexp.MustCompile(`(?s)var FG_LLM_ROLES = (\[.*?\n  \]);`)

type fgLLMRole struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Desc   string `json:"desc"`
	System string `json:"system"`
	Prompt string `json:"prompt"`
}

func fgReadLLMRoles(t *testing.T) []fgLLMRole {
	t.Helper()
	app := readStatic(t, "app.js")
	m := fgLLMRolesRe.FindStringSubmatch(app)
	if len(m) < 2 {
		t.Fatal("拼合后的 app.js 里找不到 FG_LLM_ROLES 的 JSON 数组（结尾须是独立一行 `  ];`）")
	}
	var out []fgLLMRole
	if err := json.Unmarshal([]byte(m[1]), &out); err != nil {
		t.Fatalf("FG_LLM_ROLES 不是合法 JSON：%v", err)
	}
	return out
}

func TestFGraphLLMRolesDefineSystemAndUpstreamPrompt(t *testing.T) {
	roles := fgReadLLMRoles(t)
	if len(roles) < 4 {
		t.Errorf("LLM 角色预设只有 %d 个，至少要有通用/摘要/抽取/改写四枚", len(roles))
	}
	seen := map[string]bool{}
	for _, r := range roles {
		if r.ID == "" || seen[r.ID] {
			t.Errorf("角色 id 为空或重复：%q", r.ID)
		}
		seen[r.ID] = true
		if strings.TrimSpace(r.System) == "" {
			t.Errorf("角色 %s 没定义系统角色", r.ID)
		}
		if strings.TrimSpace(r.Label) == "" || strings.TrimSpace(r.Desc) == "" {
			t.Errorf("角色 %s 缺名称或说明", r.ID)
		}
		if !strings.Contains(r.Prompt, "${upstream}") {
			t.Errorf("角色 %s 的提示词没引用 ${upstream}，上个节点产出进不了提示", r.ID)
		}
	}
}

func TestFGraphLLMNodeWiringIsServed(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, want := range []string{
		"function fgLlmDefaults(", "function fgLlmLeavesHtml(", "function fgLlmInspectorHtml(",
		"function fgLlmPreviewArgs(", "function fgLlmRequest(", "function fgSimulateLLM(",
		"function fgCallLLM(", "function fgExecLLM(", "function fgTestLLMNode(",
		"function fgLlmInsertUpstream(", "kind === 'llm'", "fgLlmDefaults(ref)",
		"group('cap_llm', '大模型节点'", "data-fg-add=\"llm\"", "data-fg-insert-upstream=\"1\"",
		"data-fg-run-llm=\"1\"", "#fgAddLLM", "fgExecLLM(n, innerCtx)", "fgLlmPreviewArgs(n)",
		"llm.chat", "POST', '/api/ai/fgraph/llm'", "fgResolveVal(String(n.prompt",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了 LLM 节点接线：%s", want)
		}
	}
	html := readStatic(t, "index.html")
	for _, want := range []string{`id="fgAddLLM"`, "✦ LLM 节点", "/api/ai/fgraph/llm", "能力 → 大模型节点"} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 少了 LLM 节点入口：%s", want)
		}
	}
	css := readStatic(t, "style.css")
	for _, want := range []string{".fg-node-llm", ".fg-llm-leaf", ".fg-llm-badge", ".fg-llm-grid", ".fg-llm-insert"} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 少了 LLM 节点样式：%s", want)
		}
	}
	routes := readRepoFile(t, "routes.go")
	if !strings.Contains(routes, `{"POST", "/api/ai/fgraph/llm", "fgraph"}`) {
		t.Error("RouteTable 没登记 /api/ai/fgraph/llm：前端点运行会静默 404")
	}
	handler := readRepoFile(t, "handler/function_graph_handler.go")
	for _, want := range []string{
		`r.Post("/api/ai/fgraph/llm", h.llm)`, "func fgraphLLMRequest(",
		"model.SystemMessage(system)", "model.UserMessage(prompt)",
		"fgraphChatWithin(client, req, fgraphChatBudget)",
	} {
		if !strings.Contains(handler, want) {
			t.Errorf("后端少了 LLM 出口接线：%s", want)
		}
	}
}

// 内置模板里凡是带 LLM 格的，都要有「工具 → LLM」的入边；否则载入即跑时 ${upstream}
// 解出来是空字符串，用户会以为系统角色 / 提示词没接上。
func TestFGraphLLMPresetChainsStartFromToolOutput(t *testing.T) {
	chains := 0
	for _, p := range fgReadPresets(t) {
		for i, nd := range p.Nodes {
			if nd.Kind != "llm" {
				continue
			}
			chains++
			fromTool := false
			for _, e := range p.Edges {
				if len(e) == 2 && e[1] == i && e[0] >= 0 && e[0] < len(p.Nodes) && p.Nodes[e[0]].Kind == "tool" {
					fromTool = true
				}
			}
			if !fromTool {
				t.Errorf("模板 %s 的第 %d 格 LLM 没有来自工具格的入边", p.ID, i)
			}
		}
	}
	if chains < 3 {
		t.Errorf("内置模板里只有 %d 格 LLM 节点，至少 3 张「工具产出 → 模型」链路", chains)
	}
	t.Logf("内置模板含 %d 格 LLM 节点", chains)
}

// 参数 JSON 预览照 jsonflow 最小集：LLM 格只把 system/prompt/模型超参当 args，
// 不许把推理过程、统计数字塞回预览。
func TestFGraphLLMPreviewArgsStayMinimal(t *testing.T) {
	app := readStatic(t, "app.js")
	re := regexp.MustCompile(`(?s)function fgLlmPreviewArgs\(.*?\n  \}`)
	body := re.FindString(app)
	if body == "" {
		t.Fatal("拼合后的 app.js 里找不到 fgLlmPreviewArgs 函数体")
	}
	for _, want := range []string{"system", "prompt", "modelId", "temperature", "maxTokens"} {
		if !strings.Contains(body, want) {
			t.Errorf("LLM 单格预览少字段：%s", want)
		}
	}
	for _, banned := range []string{"thoughts", "finalAnswer", "reason", "stats", "hasModelData"} {
		if strings.Contains(body, banned) {
			t.Errorf("LLM 单格预览混进了推理/统计字段：%s", banned)
		}
	}
}
