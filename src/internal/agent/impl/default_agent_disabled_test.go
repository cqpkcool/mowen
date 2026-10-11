package impl

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/agent/guard"
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// noopMemory 测试用记忆层空实现（禁用兜底测试仅需 AppendTool 不 panic）。
type noopMemory struct{}

func (noopMemory) LoadContext(string) []model.ChatMessage                             { return nil }
func (noopMemory) LoadContextRows(string) ([]model.ChatMessage, []string)             { return nil, nil }
func (noopMemory) LoadChatLog(string) []model.ChatMessage                             { return nil }
func (noopMemory) AppendUser(string, string, []model.ImageRef, []jsonx.Object) string { return "" }
func (noopMemory) AppendAssistant(string, *model.ChatResponse)                        {}
func (noopMemory) AppendTool(string, string, string, string)                          {}
func (noopMemory) AppendNotice(string, string)                                        {}
func (noopMemory) AppendError(string, string)                                         {}
func (noopMemory) Clear(string)                                                       {}
func (noopMemory) ContextSize(string) int                                             { return 0 }
func (noopMemory) SetTaskID(string, string)                                           {}
func (noopMemory) TaskIDFor(string) string                                            { return "" }
func (noopMemory) UpdateLastAssistantContent(string, string)                          {}

var _ msvc.MemoryStore = noopMemory{}

// simpleTool 满足 tsvc.Tool 的最小工具桩（仅供 handleToolCalls 取 Semantics 用）。
type simpleTool struct{ *tsvc.BaseTool }

func (simpleTool) Execute(args jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
	return "ok", nil
}

// TestHandleToolCallsSkipsDisabled 验证「worker 配置中已禁用」的工具在工具执行期被兜底拦截，
// 即使模型仍产出了该工具调用，也绝不真正执行（双保险：模型层已过滤 + 执行期再拦）。
// 这是「worker 没勾选却在运行中被执行」的根因闭环——worker 保存后下一轮立即生效。
func TestHandleToolCallsSkipsDisabled(t *testing.T) {
	reg := &recordingRegistry{}
	a := &DefaultAgent{tools: reg, memory: noopMemory{}, config: config.Create(t.TempDir())}

	// worker 配置：禁用 browser_navigate，保留 read_file。
	cfg := jsonx.ParseObject(`{"tools":{"disabled":["browser_navigate"]}}`)
	req := &agentsvc.AgentRequest{
		Worker:  &daosvc.Worker{Config: jsonx.ToString(cfg)},
		Session: &daosvc.WorkerSession{ID: "s1"},
		Model:   config.DefaultModelConfig(),
		Mode:    "assistant",
	}
	result := &agentsvc.ChatResult{SessionID: "s1"}
	ctx := tsvc.New(t.TempDir(), "w1", "s1", nil, nil, func() bool { return false })

	calls := []model.ToolCall{
		{ID: "c1", Name: "browser_navigate", Arguments: `{}`},
		{ID: "c2", Name: "read_file", Arguments: `{}`},
	}

	a.handleToolCalls(req, result, agentsvc.NOOP, ctx, &[]model.ChatMessage{}, calls,
		map[string]int{}, guard.NewStagnationDetector(0, 0, false),
		map[string]bool{}, 1, disabledToolSet(toolDisabledNames(req, a.tools)),
		guard.NewDoomLoopDetector(3, "warn"))

	// 被禁工具绝不应被执行；其余工具正常执行。
	for _, n := range reg.invoked {
		if n == "browser_navigate" {
			t.Fatalf("被禁工具 browser_navigate 被执行了，禁用兜底失效")
		}
	}
	if len(reg.invoked) != 1 || reg.invoked[0] != "read_file" {
		t.Fatalf("期望仅执行 read_file，实际执行=%v", reg.invoked)
	}
}

// TestToolDisabledNames_WhitelistSelected 验证白名单语义：运行期只读取 worker.config 的
// selected 数组，仅 selected 中的工具被允许下发给模型，其余（含注册表里存在但不在 selected
// 的工具）一律拒绝——即「只按选中项构建注册数据」。运行期不再读取全局 ai.worker.defaults。
func TestToolDisabledNames_WhitelistSelected(t *testing.T) {
	a := &DefaultAgent{
		config: config.Create(t.TempDir()),
		tools: &recordingRegistry{list: []tsvc.Tool{
			simpleTool{tsvc.NewBaseTool("browser_navigate", "", false, "browser", nil)},
			simpleTool{tsvc.NewBaseTool("read_file", "", true, "file", nil)},
			simpleTool{tsvc.NewBaseTool("write_file", "", false, "file", nil)},
			simpleTool{tsvc.NewBaseTool("search_web", "", false, "search", nil)},
			simpleTool{tsvc.NewBaseTool("skill_demo", "", false, "skill", nil)},
			simpleTool{tsvc.NewBaseTool("mcp__x__y", "", false, "mcp", nil)},
		}},
	}
	// 仅选中 read_file / write_file；其余 tools 类别工具应被拒绝。
	req := &agentsvc.AgentRequest{Worker: &daosvc.Worker{Config: `{"tools":{"enabled":true,"selected":["read_file","write_file"]}}`}}
	denied := toolDisabledNames(req, a.tools)
	if !sliceContains(denied, "browser_navigate") {
		t.Fatalf("白名单未选中的 browser_navigate 应被拒绝，denied=%v", denied)
	}
	if !sliceContains(denied, "search_web") {
		t.Fatalf("白名单未选中的 search_web 应被拒绝，denied=%v", denied)
	}
	if sliceContains(denied, "read_file") || sliceContains(denied, "write_file") {
		t.Fatalf("白名单选中的 read_file/write_file 不应被拒绝，denied=%v", denied)
	}
	// skills / mcp 未配置（无 selected 且无 disabled）：向后兼容全部允许。
	if sliceContains(denied, "skill_demo") || sliceContains(denied, "mcp__x__y") {
		t.Fatalf("skills/mcp 未配置时应全部允许，denied=%v", denied)
	}
}

// TestToolDisabledNames_NoGlobalInjected 验证：worker 未配置工具能力（空 config）时，运行期
// 不再从全局 ai.worker.defaults 注入任何工具，向后兼容为全部允许；且 worker 的 selected 选择
// 是唯一生效来源，全局默认不再参与合并。
func TestToolDisabledNames_NoGlobalInjected(t *testing.T) {
	a := &DefaultAgent{
		config: config.Create(t.TempDir()),
		tools: &recordingRegistry{list: []tsvc.Tool{
			simpleTool{tsvc.NewBaseTool("browser_navigate", "", false, "browser", nil)},
			simpleTool{tsvc.NewBaseTool("read_file", "", true, "file", nil)},
		}},
	}
	// worker 空配置：全部允许（denied 为空）。
	req := &agentsvc.AgentRequest{Worker: &daosvc.Worker{Config: `{}`}}
	denied := toolDisabledNames(req, a.tools)
	if len(denied) != 0 {
		t.Fatalf("worker 未配置工具能力时应全部允许，denied=%v", denied)
	}

	// worker 显式 selected 为空数组：白名单语义下「未选中任何项」→ 全部拒绝。
	req.Worker.Config = `{"tools":{"enabled":true,"selected":[]}}`
	denied = toolDisabledNames(req, a.tools)
	if !sliceContains(denied, "browser_navigate") || !sliceContains(denied, "read_file") {
		t.Fatalf("白名单 selected=[] 应拒绝全部 tools 类别，denied=%v", denied)
	}
}

// TestToolDisabledNames_EnabledFalseBlocksCategory 验证：某能力 enabled=false 时，
// 该类别的全部工具都会被加入禁用名单，确保主开关关闭时无任何工具可被执行。
func TestToolDisabledNames_EnabledFalseBlocksCategory(t *testing.T) {
	a := &DefaultAgent{
		config: config.Create(t.TempDir()),
		tools: &recordingRegistry{
			// List 返回模拟的工具列表，按 group 分类。
			list: []tsvc.Tool{
				simpleTool{tsvc.NewBaseTool("browser_navigate", "", false, "browser", nil)},
				simpleTool{tsvc.NewBaseTool("browser_screenshot", "", false, "browser", nil)},
				simpleTool{tsvc.NewBaseTool("read_file", "", true, "file", nil)},
				simpleTool{tsvc.NewBaseTool("skill_demo", "", false, "skill", nil)},
				simpleTool{tsvc.NewBaseTool("mcp__x__y", "", false, "mcp", nil)},
			},
		},
	}
	req := &agentsvc.AgentRequest{
		Worker: &daosvc.Worker{Config: `{"tools":{"enabled":false}}`},
	}

	denied := toolDisabledNames(req, a.tools)
	// tools 类别包含所有非 skill/mcp 工具（browser / file / ...），主开关关闭时全部禁用。
	if !sliceContains(denied, "browser_navigate") || !sliceContains(denied, "browser_screenshot") || !sliceContains(denied, "read_file") {
		t.Fatalf("tools.enabled=false 应禁用全部 tools 类别，denied=%v", denied)
	}
	// skills / mcp 是独立类别，不受 tools 主开关影响。
	if sliceContains(denied, "skill_demo") || sliceContains(denied, "mcp__x__y") {
		t.Fatalf("skills/mcp 不应受 tools.enabled=false 影响，denied=%v", denied)
	}
}

func sliceContains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

// recordingRegistry 记录被 Invoke 的工具名（禁用兜底测试用）。
type recordingRegistry struct {
	invoked []string
	list    []tsvc.Tool
}

func (r *recordingRegistry) Register(tsvc.Tool) {}
func (r *recordingRegistry) Get(name string) tsvc.Tool {
	return simpleTool{tsvc.NewBaseTool(name, "", false, "core", nil)}
}
func (r *recordingRegistry) List() []tsvc.Tool                           { return r.list }
func (r *recordingRegistry) ReplaceGroup(string, []tsvc.Tool) int        { return 0 }
func (r *recordingRegistry) Specs(bool) jsonx.Array                      { return jsonx.NewArray() }
func (r *recordingRegistry) SpecsWithPolicy(tsvc.ToolPolicy) jsonx.Array { return jsonx.NewArray() }
func (r *recordingRegistry) Invoke(name string, args jsonx.Object, ctx *tsvc.ToolContext) tsvc.ToolResult {
	r.invoked = append(r.invoked, name)
	return tsvc.NewToolResult(name, true, "ok", 0)
}
