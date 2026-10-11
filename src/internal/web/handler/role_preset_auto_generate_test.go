package handler

// 「AI 新建角色预设」处理器测试：整条链路用 stubLLMClient 替掉真模型，
// 只验处理器自己的判断（重名前置拦截、name 以用户输入为准、工具名求交的三种落库形状、
// 生成物不合格时一行都不落库）。

import (
	"path/filepath"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// presetFakeTool 只带分组元数据的占位工具，用来验 visiblePresetTools 的剔组规则。
type presetFakeTool struct{ *tsvc.BaseTool }

func (presetFakeTool) Execute(args jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
	return "", nil
}

// newPresetGenRouter 装配一条带真注册表的路由。withTools=false 模拟「扩展未装配」。
// 注册表必须来自 tool.Create 且带 rolePresets DAO：强制 function calling 要拿那颗
// create_role_preset 自己的 Spec()，拿假 spec 凑数会让测试通过、真链路 500。
func newPresetGenRouter(t *testing.T, withTools bool) (*services.Router, *dao.Factory, *stubLLMClient, func()) {
	t.Helper()
	dir := t.TempDir()
	f, err := dao.NewFactory(filepath.Join(dir, "gen.db"))
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	owner := &WorkerHandler{workers: f.Workers, modelConfigs: f.ModelConfigs}
	if err := f.ModelConfigs.SaveGlobalDefault(&daosvc.GlobalDefaultModelRow{
		ID: "gm", Provider: "openai", Model: "stub-model", BaseURL: "http://127.0.0.1:1/v1", APIKey: "sk-x",
	}); err != nil {
		f.Close()
		t.Fatalf("SaveGlobalDefault: %v", err)
	}
	var reg tsvc.ToolRegistry = tool.Create(nil, nil, nil, f.RolePresets)
	if !withTools {
		reg = nil
	}
	r := services.NewRouter()
	NewRolePresetHandler(f.RolePresets, owner, reg).Register(r)
	stub := &stubLLMClient{}
	withStubLLM(t, stub)
	return r, f, stub, func() { f.Close() }
}

const presetGoodPrompt = "你是一名资深后端工程师。职责：设计与实现服务接口。风格：先读现有代码再动手，改动最小。边界：不擅自引入新依赖。"

// presetReply 拼一次 create_role_preset 的 tool_call 响应。args 里 name 故意与用户输入不同。
func presetReply(arguments string) *clientmodel.ChatResponse {
	return &clientmodel.ChatResponse{
		FinishReason: "tool_calls",
		ToolCalls: []clientmodel.ToolCall{
			{Type: "function", Name: "create_role_preset", Arguments: arguments},
		},
	}
}

func presetArgs(toolsJSON string) string {
	return `{"name":"模型自己起的名字","role":"后端性能调优","systemPrompt":"` + presetGoodPrompt +
		`","mode":"plan","defaultTools":` + toolsJSON + `}`
}

func findPresetByName(t *testing.T, f *dao.Factory, name string) *daosvc.RolePreset {
	t.Helper()
	list, err := f.RolePresets.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, p := range list {
		if p.Name == name {
			return p
		}
	}
	return nil
}

func lastPrompt(req *clientmodel.ChatRequest) string {
	if req == nil || len(req.Messages) == 0 {
		return ""
	}
	return req.Messages[len(req.Messages)-1].Content
}

// TestPresetAutoGenerate_Success 验四件事：下发的是一颗粒 create_role_preset + required、
// name 用用户的而非模型的、工具名求交（去空白/去重/排序）后只留真的、幻觉名回传前端。
func TestPresetAutoGenerate_Success(t *testing.T) {
	router, f, stub, cleanup := newPresetGenRouter(t, true)
	defer cleanup()
	stub.Resp = presetReply(presetArgs(`["read_file","totally_made_up_tool"," write_file ","read_file"]`))

	code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate",
		`{"name":"性能调优专家","hint":"偏 MySQL"}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("应 200 ok，实际 code=%d resp=%v", code, resp)
	}
	if stub.CapturedReq == nil {
		t.Fatal("stub 未收到请求：LLM 调用链没接上")
	}
	if stub.CapturedReq.ToolChoice != "required" {
		t.Errorf("ToolChoice 应为 required，实际=%q", stub.CapturedReq.ToolChoice)
	}
	if stub.CapturedReq.Tools == nil || len(stub.CapturedReq.Tools) != 1 {
		t.Fatalf("应只下发 1 颗粒工具，实际=%v", stub.CapturedReq.Tools)
	}
	spec, _ := stub.CapturedReq.Tools[0].(jsonx.Object)
	if spec == nil || spec.Obj("function").Str("name") != "create_role_preset" {
		t.Fatalf("下发的不是注册表里的 create_role_preset：%v", stub.CapturedReq.Tools[0])
	}
	// 重名检查与 name 来源都依赖 user prompt 里原样带上用户输入。
	if !strings.Contains(lastPrompt(stub.CapturedReq), "性能调优专家") {
		t.Error("用户给的角色名没有原样进 user prompt")
	}

	p := findPresetByName(t, f, "性能调优专家")
	if p == nil {
		t.Fatal("未落库")
	}
	if p.Name != "性能调优专家" {
		t.Errorf("name 应为用户输入而非模型起的，实际=%q", p.Name)
	}
	if got := strings.Join(p.DefaultTools, ","); got != "read_file,write_file" {
		t.Errorf("DefaultTools 应为 read_file,write_file（去空白+去重+排序），实际=%q", got)
	}
	if p.Mode != "plan" {
		t.Errorf("mode 应透传 plan，实际=%q", p.Mode)
	}
	if p.SystemPrompt != presetGoodPrompt {
		t.Errorf("systemPrompt 未原样落库：%q", p.SystemPrompt)
	}
	data, _ := resp["data"].(map[string]any)
	dropped, _ := data["droppedTools"].([]any)
	if len(dropped) != 1 || dropped[0] != "totally_made_up_tool" {
		t.Errorf("droppedTools 应回传 1 个幻觉名，实际=%v", data["droppedTools"])
	}
}

// TestPresetAutoGenerate_DuplicateNameSkipsLLM 重名必须在调模型前拦下：
// 否则为一个必然失败的请求白等一次生成。
func TestPresetAutoGenerate_DuplicateNameSkipsLLM(t *testing.T) {
	router, f, stub, cleanup := newPresetGenRouter(t, true)
	defer cleanup()
	if _, err := f.RolePresets.Create(&daosvc.RolePreset{Name: "文案写手", Mode: "assistant"}); err != nil {
		t.Fatalf("seed preset: %v", err)
	}
	code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate", `{"name":" 文案写手 "}`)
	if code != 409 {
		t.Fatalf("重名应 409，实际 code=%d resp=%v", code, resp)
	}
	if stub.CapturedReq != nil {
		t.Error("重名时仍调了模型：白烧一次生成")
	}
}

// TestPresetAutoGenerate_NoPresetOnBadGeneration 三种「模型没好好产出」都不许落库。
func TestPresetAutoGenerate_NoPresetOnBadGeneration(t *testing.T) {
	cases := []struct {
		desc string
		resp *clientmodel.ChatResponse
	}{
		{"没有 tool_call", &clientmodel.ChatResponse{FinishReason: "stop", Content: "好的，我来帮你设计这个角色。"}},
		{"参数断成非法 JSON", presetReply(`{"name":"x","systemPrompt":"` + presetGoodPrompt)},
		{"提示词过短", presetReply(`{"name":"x","role":"r","systemPrompt":"太短了","mode":"plan","defaultTools":[]}`)},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			router, f, stub, cleanup := newPresetGenRouter(t, true)
			defer cleanup()
			stub.Resp = tc.resp
			code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate", `{"name":"临时角色"}`)
			if code == 200 {
				t.Fatalf("坏产出应失败，实际 code=%d resp=%v", code, resp)
			}
			if m, _ := resp["message"].(string); strings.TrimSpace(m) == "" {
				t.Errorf("错误没有可见说明：resp=%v", resp)
			}
			if p := findPresetByName(t, f, "临时角色"); p != nil {
				t.Fatalf("坏产出却落库了：id=%s prompt=%q", p.ID, p.SystemPrompt)
			}
		})
	}
}

// TestPresetAutoGenerate_ToolShapesAreThreeWays 三态落库形状：
// 没表达 → 不限制（nil）；给了全假名字 → 不限制（绝不能是零工具）；给了 [] → 零工具。
func TestPresetAutoGenerate_ToolShapesAreThreeWays(t *testing.T) {
	cases := []struct {
		tools   string
		name    string
		wantNil bool
		wantLen int
		desc    string
	}{
		{`null`, "甲", true, 0, "null 视为没表达"},
		{`"read_file"`, "乙", true, 0, "非数组视为没表达"},
		{`["no_such_a"]`, "丙", true, 0, "全幻觉名回落不限制"},
		{`[]`, "丁", false, 0, "显式空数组 = 零工具"},
		{`["read_file"]`, "戊", false, 1, "正常一名"},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			router, f, stub, cleanup := newPresetGenRouter(t, true)
			defer cleanup()
			stub.Resp = presetReply(presetArgs(tc.tools))
			code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate",
				`{"name":"形状`+tc.name+`"}`)
			if code != 200 || resp["ok"] != true {
				t.Fatalf("应 200 ok，实际 code=%d resp=%v", code, resp)
			}
			p := findPresetByName(t, f, "形状"+tc.name)
			if p == nil {
				t.Fatal("未落库")
			}
			if gotNil := p.DefaultTools == nil; gotNil != tc.wantNil {
				t.Fatalf("DefaultTools 是否 nil：期望=%v 实际=%v（值=%q）", tc.wantNil, gotNil, p.DefaultTools)
			}
			if !tc.wantNil && len(p.DefaultTools) != tc.wantLen {
				t.Fatalf("工具数期望=%d 实际=%q", tc.wantLen, p.DefaultTools)
			}
			// 不限制必须下发 JSON null，而不是 []：前端靠这个区分两种语义。
			obj := p.ToJSON()
			if tc.wantNil != (obj.Get("defaultTools") == nil) {
				t.Errorf("ToJSON 的 defaultTools 与 nil 态不一致：%v", obj.Get("defaultTools"))
			}
		})
	}
}

// TestVisiblePresetToolsShape 下发清单的构造规则：剔掉面板勾不出的组、按名排序、描述截断。
func TestVisiblePresetToolsShape(t *testing.T) {
	reg := tool.Create(nil, nil, nil, nil)
	// 前提：基线注册表非空，否则下面「不含被剔组」是空集真。
	base := visiblePresetTools(reg)
	if len(base) == 0 {
		t.Fatal("基线清单为空：本用例失去意义")
	}
	long := strings.Repeat("长", presetToolDescRunes+40)
	reg.Register(presetFakeTool{tsvc.NewBaseTool("a_skill_loader", long, false, "skill", jsonx.NewObject())})
	reg.Register(presetFakeTool{tsvc.NewBaseTool("b_mcp_thing", "外部 MCP 工具", true, "mcp", jsonx.NewObject())})
	// 故意再挂一条「留在清单里」的超长描述工具：截断只在被剔的组上试，等于从没试过。
	reg.Register(presetFakeTool{tsvc.NewBaseTool("z_long_tool", long, false, "file", jsonx.NewObject())})
	cat := visiblePresetTools(reg)
	// 被剔的两组不进清单，留下的那条超长工具算 base+1 的唯一增量。
	if len(cat) != len(base)+1 {
		t.Fatalf("剔组/留组数量不对：基线 %d 条，现清单 %d 条（只应多出 z_long_tool 一条）", len(base), len(cat))
	}
	for i := 1; i < len(cat); i++ {
		if cat[i-1].Name > cat[i].Name {
			t.Fatalf("清单未按名字排序：%s 在 %s 之前", cat[i-1].Name, cat[i].Name)
		}
	}
	var cut presetToolEntry
	for _, e := range cat {
		// 正文上界是 presetToolDescRunes，省略号另计一个字符，所以总长最多 n+1。
		if utf8Len(e.Desc) > presetToolDescRunes+1 {
			t.Errorf("工具 %s 的描述没截断：%d 字（正文上界 %d + 省略号）", e.Name, utf8Len(e.Desc), presetToolDescRunes)
		}
		if e.Name == "z_long_tool" {
			cut = e
		}
	}
	if cut.Name != "z_long_tool" {
		t.Fatal("超长描述的留组工具没出现在清单里，截断无从证明")
	}
	if utf8Len(cut.Desc) != presetToolDescRunes+1 || !strings.HasSuffix(cut.Desc, "…") {
		t.Errorf("截断形状不对：期望 %d 字且以省略号收尾，实际 %d 字 %q", presetToolDescRunes+1, utf8Len(cut.Desc), cut.Desc)
	}
	if strings.ContainsAny(cut.Desc, "\n\t") {
		t.Errorf("下发清单的一行里出现了换行/制表，会把候选工具撑成多行：%q", cut.Desc)
	}
	// 剔组的筛子本身不能是空集，否则上面的断言永远真。
	if !presetToolExcludedGroups["skill"] || !presetToolExcludedGroups["mcp"] {
		t.Error("presetToolExcludedGroups 缺 skill/mcp，剔组逻辑名存实亡")
	}
}

func utf8Len(s string) int { return len([]rune(s)) }

// TestPresetAutoGenerate_BadName 空名 / 超长名都在调模型前挡掉。
func TestPresetAutoGenerate_BadName(t *testing.T) {
	router, _, stub, cleanup := newPresetGenRouter(t, true)
	defer cleanup()
	for _, body := range []string{`{"name":"   "}`, `{"name":` + strings.Repeat("字", presetNameMaxRunes+1) + `"}`} {
		code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate", body)
		if code != 400 {
			t.Fatalf("body=%.20s… 应 400，实际 code=%d resp=%v", body, code, resp)
		}
	}
	if stub.CapturedReq != nil {
		t.Error("非法名字时仍调了模型")
	}
}

// TestPresetAutoGenerate_NoRegistryIsVisibleError 注册表未装配时报可见错误，不是空转。
func TestPresetAutoGenerate_NoRegistryIsVisibleError(t *testing.T) {
	router, _, stub, cleanup := newPresetGenRouter(t, false)
	defer cleanup()
	code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate", `{"name":"无工具环境"}`)
	if code == 200 {
		t.Fatalf("无注册表不该成功：resp=%v", resp)
	}
	if m, _ := resp["message"].(string); !strings.Contains(m, "工具注册表") {
		t.Errorf("错误信息没点明工具注册表：=%q", m)
	}
	if stub.CapturedReq != nil {
		t.Error("环境不全时仍调了模型")
	}
}

// TestNormalizePresetMode 只认三档，其余回落 assistant。
func TestNormalizePresetMode(t *testing.T) {
	for in, want := range map[string]string{
		"plan": "plan", " Ask ": "ask", "assistant": "assistant", "Auto": "assistant", "": "assistant",
	} {
		if got := normalizePresetMode(in); got != want {
			t.Errorf("normalizePresetMode(%q)=%q 期望 %q", in, got, want)
		}
	}
}
