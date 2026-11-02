package impl

import (
	"sort"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// 生产真实数据回归（2026-09-12 抓自 .mowen/worker.db 的 worker w-mtqovr769d2914f）。
//
// 背景：用户在能力面板只勾选了 11 个文件/终端/任务类工具 + 1 个 find-skills 技能，
// 但「节点执行明细 → 注册提交的工具」仍显示 79 个（全量）。该 79 条 trace 实际产生于
// 配置保存之前（msg ts 13:39:57 < worker.updated_at 13:40:29），属于历史记录；
// 本测试用同一份生产配置直接驱动完整过滤链，证明「只按选中项注册」确实生效。
//
// 覆盖链路：computeToolSpecs → toolDisabledNames → effectiveWorkerCapabilityConfig
//          → tsvc.PolicyFilter → SpecsWithPolicy(policy.Allow)。

// prodTools78 是抓取时刻注册表里的全部工具名（78 个；browser_snapshot 已于 2026-11-02
// 从注册表移除，故夹具同步摘除）。除 find-skills 属 skill 分组外，
// 其余均为内置 core 工具（当时无 MCP 工具）。
var prodTools78 = []string{
	"audio_convert", "browser_back", "browser_click", "browser_close",
	"browser_cookies_get", "browser_cookies_set", "browser_drag_files", "browser_evaluate",
	"browser_exec", "browser_extract", "browser_forward", "browser_import_cookies",
	"browser_list_downloads", "browser_list_tabs", "browser_navigate", "browser_new_tab",
	"browser_press", "browser_screenshot", "browser_scroll",
	"browser_switch_tab", "browser_type", "browser_upload", "browser_wait_for",
	"create_dirs", "create_files", "create_role_preset", "create_worker",
	"desktop_clipboard_clean", "desktop_clipboard_write", "desktop_input", "desktop_mouse",
	"desktop_mouse_drag", "desktop_ocr", "desktop_perceive", "desktop_screen_size",
	"desktop_screenshot", "desktop_vision", "desktop_window_activate", "desktop_window_info",
	"desktop_window_move", "desktop_window_resize", "desktop_window_screenshot", "desktop_windows_list",
	"doc_extract_text", "get_task_output", "grep",
	"image_compress", "image_compress_batch", "image_convert", "image_convert_batch",
	"image_info", "image_ocr", "image_resize", "image_resize_batch", "image_stitch",
	"kill_task", "list_dir", "list_tasks",
	"pdf_compress", "pdf_extract_pages", "pdf_extract_text", "pdf_images_to_pdf",
	"pdf_merge", "pdf_page_count", "pdf_rotate",
	"read_file", "run_terminal_cmd", "search_replace", "semantic_search",
	"todo_write", "video_compress", "video_cut", "video_extract_audio",
	"video_extract_frames", "video_info", "video_to_gif", "write_file",
}

// prodSkillTool 抓取时刻唯一的技能类工具（group=skill）。
const prodSkillTool = "find-skills"

// prodWorkerConfig 抓取时刻该 worker 的 config（能力部分），白名单 selected 语义。
const prodWorkerConfig = `{
  "skills": {"enabled": true, "selected": ["find-skills"]},
  "mcp": {"enabled": true, "selected": []},
  "tools": {"enabled": true, "selected": [
    "get_task_output", "search_replace", "list_tasks", "kill_task", "read_file",
    "create_files", "write_file", "grep", "list_dir", "run_terminal_cmd", "create_dirs"
  ]}
}`

// prodExpectedAllowed 期望最终注册给模型的工具集：11 个选中工具 + 1 个选中技能 = 12。
var prodExpectedAllowed = []string{
	"create_dirs", "create_files", "find-skills", "get_task_output", "grep",
	"kill_task", "list_dir", "list_tasks", "read_file", "run_terminal_cmd",
	"search_replace", "write_file",
}

// policyRegistry 忠实镜像生产 DefaultToolRegistry.SpecsWithPolicy 的实现
// （internal/tool/impl/registry.go：`if !policy.Allow(t) { continue }`），
// 使本测试能端到端验证「策略收窄后真正下发的工具规格」。
type policyRegistry struct {
	list []tsvc.Tool
}

func (r *policyRegistry) Register(tsvc.Tool)                   {}
func (r *policyRegistry) Get(string) tsvc.Tool                 { return nil }
func (r *policyRegistry) List() []tsvc.Tool                    { return r.list }
func (r *policyRegistry) ReplaceGroup(string, []tsvc.Tool) int { return 0 }
func (r *policyRegistry) Specs(bool) jsonx.Array               { return jsonx.NewArray() }
func (r *policyRegistry) Invoke(string, jsonx.Object, *tsvc.ToolContext) tsvc.ToolResult {
	return tsvc.NewToolResult("", true, "", 0)
}

func (r *policyRegistry) SpecsWithPolicy(policy tsvc.ToolPolicy) jsonx.Array {
	if policy == nil {
		policy = tsvc.PolicyFull
	}
	arr := jsonx.NewArray()
	for _, t := range r.List() {
		if !policy.Allow(t) {
			continue
		}
		arr.Add(t.Spec())
	}
	return arr
}

func buildProdRegistry() *policyRegistry {
	tools := make([]tsvc.Tool, 0, len(prodTools78)+1)
	for _, n := range prodTools78 {
		tools = append(tools, simpleTool{tsvc.NewBaseTool(n, "tool "+n, false, "core", nil)})
	}
	tools = append(tools, simpleTool{tsvc.NewBaseTool(prodSkillTool, "skill "+prodSkillTool, false, "skill", nil)})
	return &policyRegistry{list: tools}
}

// TestComputeToolSpecs_ProdWhitelistOnlySelected 用生产真实配置驱动 computeToolSpecs，
// 断言最终注册给模型的工具规格恰好是用户勾选的那 12 个（11 工具 + 1 技能），
// 而不是注册表里的 78 个。
func TestComputeToolSpecs_ProdWhitelistOnlySelected(t *testing.T) {
	reg := buildProdRegistry()
	a := &DefaultAgent{tools: reg}

	req := &agentsvc.AgentRequest{
		Worker:  &daosvc.Worker{ID: "w-mtqovr769d2914f", Config: prodWorkerConfig},
		Mode:    "assistant",
		Session: &daosvc.WorkerSession{ID: "default-w-mtqovr769d2914f"},
	}

	// 注册表本身有 79 个（78 core + 1 skill），确认基线不是空集。
	if got := len(reg.List()); got != len(prodTools78)+1 {
		t.Fatalf("测试基线注册表大小 = %d，期望 %d", got, len(prodTools78)+1)
	}

	specs := a.computeToolSpecs(req)
	gotNames := make([]string, 0, specs.Size())
	for i := 0; i < specs.Size(); i++ {
		fn := specs.Obj(i).Obj("function")
		if fn == nil {
			t.Fatalf("第 %d 个工具规格缺少 function 字段", i)
		}
		gotNames = append(gotNames, fn.Str("name"))
	}
	sort.Strings(gotNames)

	want := append([]string(nil), prodExpectedAllowed...)
	sort.Strings(want)

	if len(gotNames) != len(want) {
		t.Fatalf("注册工具数 = %d，期望 %d\n实际=%v\n期望=%v", len(gotNames), len(want), gotNames, want)
	}
	for i := range want {
		if gotNames[i] != want[i] {
			t.Fatalf("注册工具集不匹配：实际=%v 期望=%v", gotNames, want)
		}
	}
	if len(gotNames) >= len(prodTools78) {
		t.Fatalf("仍在全量注册（%d 个），白名单未生效", len(gotNames))
	}
}

// TestToolDisabledNames_ProdWhitelistDeniesRest 断言拒绝清单恰好是「注册表 − 选中项」，
// 且选中项一个都不在拒绝清单里；这是 PolicyFilter 的输入，直接决定注册集合。
func TestToolDisabledNames_ProdWhitelistDeniesRest(t *testing.T) {
	reg := buildProdRegistry()
	a := &DefaultAgent{tools: reg}
	req := &agentsvc.AgentRequest{
		Worker: &daosvc.Worker{ID: "w-mtqovr769d2914f", Config: prodWorkerConfig},
		Mode:   "assistant",
	}

	denied := toolDisabledNames(req, a.tools)
	deniedSet := make(map[string]bool, len(denied))
	for _, n := range denied {
		deniedSet[n] = true
	}

	// 选中项绝不能被拒绝。
	for _, n := range prodExpectedAllowed {
		if deniedSet[n] {
			t.Fatalf("选中项 %s 不应被拒绝，denied=%v", n, denied)
		}
	}
	// 未选中的内置工具必须被拒绝。
	for _, n := range []string{"browser_navigate", "desktop_vision", "semantic_search", "image_ocr", "todo_write"} {
		if !deniedSet[n] {
			t.Fatalf("未选中的 %s 应被拒绝，denied=%v", n, denied)
		}
	}
	// 拒绝数 = 79 core − 11 选中 = 68；mcp 选中为空 → 无 mcp 工具可拒绝。
	if len(denied) != len(prodTools78)-11 {
		t.Fatalf("拒绝清单大小 = %d，期望 %d，denied=%v", len(denied), len(prodTools78)-11, denied)
	}
}

// TestToolDisabledNames_MCPServerIDGranularity 验证 mcp 类别按「服务器 id」粒度匹配。
//
// MCP 工具名为 mcp__<serverId>__<toolName>（见 mcp/impl.NewMcpTool），而前端 MCP 面板
// 勾选/禁用的粒度是服务器 id。若只做精确工具名匹配，勾选某 MCP 服务器后其工具仍会被
// 全量误禁 —— 这是白名单化后新暴露的缺口，本测试锁住修复。
func TestToolDisabledNames_MCPServerIDGranularity(t *testing.T) {
	a := &DefaultAgent{
		tools: &recordingRegistry{list: []tsvc.Tool{
			simpleTool{tsvc.NewBaseTool("mcp__github__create_issue", "", false, "mcp", nil)},
			simpleTool{tsvc.NewBaseTool("mcp__github__list_repos", "", false, "mcp", nil)},
			simpleTool{tsvc.NewBaseTool("mcp__fs__read", "", false, "mcp", nil)},
			simpleTool{tsvc.NewBaseTool("read_file", "", true, "file", nil)},
		}},
	}

	// 白名单只勾选 github 服务器：其工具保留，fs 服务器的工具被拒；
	// tools 类别未配置（无 selected 无 disabled）→ 全部允许。
	req := &agentsvc.AgentRequest{Worker: &daosvc.Worker{
		Config: `{"mcp":{"enabled":true,"selected":["github"]}}`,
	}}
	denied := toolDisabledNames(req, a.tools)
	if sliceContains(denied, "mcp__github__create_issue") || sliceContains(denied, "mcp__github__list_repos") {
		t.Fatalf("已勾选的 github 服务器工具不应被拒，denied=%v", denied)
	}
	if !sliceContains(denied, "mcp__fs__read") {
		t.Fatalf("未勾选的 fs 服务器工具应被拒，denied=%v", denied)
	}
	if sliceContains(denied, "read_file") {
		t.Fatalf("tools 类别未配置时应全部允许，denied=%v", denied)
	}

	// 旧黑名单兼容：禁用 fs 服务器 id → 该服务器全部工具被拒，其它服务器不受影响。
	req.Worker.Config = `{"mcp":{"enabled":true,"disabled":["fs"]}}`
	denied = toolDisabledNames(req, a.tools)
	if !sliceContains(denied, "mcp__fs__read") {
		t.Fatalf("黑名单禁用 fs 服务器应拒其全部工具，denied=%v", denied)
	}
	if sliceContains(denied, "mcp__github__create_issue") {
		t.Fatalf("未禁用的 github 工具不应被拒，denied=%v", denied)
	}
}

// TestLoopSession_NodeConfigWithoutCapabilityKeepsWorkerWhitelist 复现线上真实故障：
// worker 启用了 agentloop 画布（agentloop_graphs.enabled=1, mode=strict），任务走 loop 会话
// 而非 DefaultAgent.Run。画布节点的 work_config_json 只有上下文预算等运行参数、不含
// tools/skills/mcp；旧实现用节点 config 整体替换 worker.config，worker 能力面板勾选的
// selected 就整体丢失 → 判定「类别未配置」→ 79 个工具全量注册。本测试锁住修复。
func TestLoopSession_NodeConfigWithoutCapabilityKeepsWorkerWhitelist(t *testing.T) {
	reg := buildProdRegistry()
	a := &DefaultAgent{tools: reg}

	// 线上真实的节点配置片段（agentloop_nodes.work_config_json）。
	nodeCfg := jsonx.ParseObject(`{
      "attachTextCap": 50000,
      "contextCharBudget": 48000,
      "contextHeadProtect": 3,
      "contextMaxTokens": 128000,
      "contextTailRatio": 16
    }`)

	s := &loopSessionState{
		agent: a,
		req: &agentsvc.AgentRequest{
			Worker: &daosvc.Worker{ID: "w-mtqovr769d2914f", Config: prodWorkerConfig},
			Mode:   "assistant",
		},
		effConfig: nodeCfg,
	}

	denied := s.disabledToolNames()
	if len(denied) != len(prodTools78)-11 {
		t.Fatalf("节点未声明能力时 worker 白名单丢失：拒绝 %d 个，期望 %d（注册表 %d 工具）",
			len(denied), len(prodTools78)-11, len(prodTools78))
	}
	deniedSet := make(map[string]bool, len(denied))
	for _, n := range denied {
		deniedSet[n] = true
	}
	for _, n := range prodExpectedAllowed {
		if deniedSet[n] {
			t.Fatalf("选中项 %s 被节点配置误拒", n)
		}
	}
	for _, n := range []string{"browser_navigate", "desktop_vision", "semantic_search"} {
		if !deniedSet[n] {
			t.Fatalf("未选中的 %s 应被拒绝", n)
		}
	}

	// 端到端：重算后的工具规格必须仍是 12 个。
	s.recomputeToolSpecs()
	if got := s.toolSpecs.Size(); got != len(prodExpectedAllowed) {
		t.Fatalf("loop 路径注册工具数 = %d，期望 %d（worker 仅勾选 12 项）", got, len(prodExpectedAllowed))
	}
}

// TestLoopSession_NodeCapabilityIntersectsWithWorker 验证节点显式声明能力时与 worker 取交集
// （按需注册，宁严不松）：节点不能把注册集「放大」到 worker 未勾选的工具。
func TestLoopSession_NodeCapabilityIntersectsWithWorker(t *testing.T) {
	reg := buildProdRegistry()
	a := &DefaultAgent{tools: reg}

	nodeCfg := jsonx.ParseObject(`{"tools":{"enabled":true,"selected":["read_file","browser_navigate"]}}`)
	s := &loopSessionState{
		agent: a,
		req: &agentsvc.AgentRequest{
			Worker: &daosvc.Worker{ID: "w-1", Config: prodWorkerConfig},
			Mode:   "assistant",
		},
		effConfig: nodeCfg,
	}
	s.recomputeToolSpecs()

	got := make([]string, 0, s.toolSpecs.Size())
	for i := 0; i < s.toolSpecs.Size(); i++ {
		fn := s.toolSpecs.Obj(i).Obj("function")
		if fn == nil {
			t.Fatalf("第 %d 个工具规格缺少 function 字段", i)
		}
		got = append(got, fn.Str("name"))
	}
	// worker 勾选 ∩ 节点勾选 = read_file（browser_navigate 不在 worker 选中项里被剔除）；
	// skills 节点未声明 → 保留 worker 的 find-skills。
	want := map[string]bool{"read_file": true, "find-skills": true}
	if len(got) != len(want) {
		t.Fatalf("交集后注册工具 = %v，期望恰好 %v", got, want)
	}
	for _, n := range got {
		if !want[n] {
			t.Fatalf("工具 %s 不应被注册（未同时被 worker 与节点允许）", n)
		}
	}
}
