package handler

// 「AI 新建角色预设」处理器测试：整条链路用 stubLLMClient 替掉真模型，
// 只验处理器自己的判断（重名前置拦截、name 以用户输入为准、工具名求交的三种落库形状、
// 生成物不合格时一行都不落库、loopType 落库与画布一致性闸补齐/不改写/认不出时落不表态）。

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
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

// presetArgsLoop 在同一份产出上再加 loopType 那一格（AI 自主选了画布）。
func presetArgsLoop(toolsJSON, loopType string) string {
	return strings.TrimSuffix(presetArgs(toolsJSON), "}") + `,"loopType":"` + loopType + `"}`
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

// presetReqInCatalog 取出「画布白名单里、当前注册表确实注册了」的那几枚，
// 也就是闸应当补进预设的部分。按契约表现推、不手抄工具名：手抄的名单一旦和画布模板分叉，
// 这条对账只会红在无关改动上。
func presetReqInCatalog(t *testing.T, loopType string) []string {
	t.Helper()
	reg := tool.Create(nil, nil, nil, nil)
	in := map[string]bool{}
	for _, e := range visiblePresetTools(reg) {
		in[e.Name] = true
	}
	var out []string
	for _, n := range loopdao.CanvasToolContractOf(loopType).Required {
		if in[n] {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func presetHasStr(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// TestPresetAutoGenerate_LoopTypeAndCanvasGate 模型只给了两枚读写工具却选了 ps-designer：
// 运行期取的是「预设勾选 ∩ 画布节点白名单」的交集，照原样存下就是一个列表写着 2 个、
// 一个工具都调不动的静默废角色。所以这一格必须补齐，并把补了哪几枚如实报回前端。
func TestPresetAutoGenerate_LoopTypeAndCanvasGate(t *testing.T) {
	router, f, stub, cleanup := newPresetGenRouter(t, true)
	defer cleanup()
	stub.Resp = presetReply(presetArgsLoop(`["read_file","write_file"]`, loopdao.LoopTypePSDesigner))

	code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate", `{"name":"出图的架构师"}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("应 200 ok，实际 code=%d resp=%v", code, resp)
	}
	// 13 类画布得真进 prompt：模型只能按字面值填 loopType，看不见就选不了。
	if !strings.Contains(lastPrompt(stub.CapturedReq), "- "+loopdao.LoopTypePSDesigner+"：") {
		t.Error("可选画布类型清单没进 user prompt")
	}

	p := findPresetByName(t, f, "出图的架构师")
	if p == nil {
		t.Fatal("未落库")
	}
	if p.LoopType != loopdao.LoopTypePSDesigner {
		t.Fatalf("loopType 应落库为 ps-designer，实际=%q", p.LoopType)
	}
	want := presetReqInCatalog(t, loopdao.LoopTypePSDesigner)
	if len(want) == 0 {
		t.Fatal("夹具退化：注册表里一枚 ps-designer 白名单工具都没有，这条判据抓不到东西")
	}
	for _, n := range want {
		if !presetHasStr(p.DefaultTools, n) {
			t.Errorf("画布白名单里的 %s 没被补进预设（存下去就是交集为空的废角色）", n)
		}
	}
	data, _ := resp["data"].(map[string]any)
	added, _ := data["addedTools"].([]any)
	if len(added) == 0 {
		t.Fatalf("addedTools 必须点名补了哪几枚，实际=%v", data["addedTools"])
	}
	for _, a := range added {
		name, _ := a.(string)
		if name == "read_file" || name == "write_file" {
			t.Errorf("addedTools 里出现了模型本来就给过的 %s（那是重复报功）", name)
		}
		if !presetHasStr(want, name) {
			t.Errorf("addedTools 里的 %s 既不属于画布白名单、也不该被补进去", name)
		}
	}
	// ToJSON 的 loopType 三态：不表态必须是不存在的键，不能被顺手填成 standard。
	if p.ToJSON().StrOr("loopType", "") != loopdao.LoopTypePSDesigner {
		t.Errorf("ToJSON 没带 loopType：%v", p.ToJSON().Get("loopType"))
	}
}

// TestPresetAutoGenerate_RejectedLoopTypeStoresUnset 模型现编了一个画布类型：
// 既不回落 standard（那是替用户做他没做过的决定），也不整单失败（那让他白等一次生成）；
// 落成不表态 + 把原值报回前端。
func TestPresetAutoGenerate_RejectedLoopTypeStoresUnset(t *testing.T) {
	router, f, stub, cleanup := newPresetGenRouter(t, true)
	defer cleanup()
	stub.Resp = presetReply(presetArgsLoop(`["read_file"]`, "photoshop-loop"))

	code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate", `{"name":"画布瞎编的角色"}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("认不出的画布类型不该打断生成，实际 code=%d resp=%v", code, resp)
	}
	p := findPresetByName(t, f, "画布瞎编的角色")
	if p == nil {
		t.Fatal("未落库")
	}
	if p.LoopType != "" {
		t.Errorf("认不出的 loopType 必须落成空（不表态），实际=%q", p.LoopType)
	}
	data, _ := resp["data"].(map[string]any)
	if data["rejectedLoopType"] != "photoshop-loop" {
		t.Errorf("rejectedLoopType 应把原值报回前端，实际=%v", data["rejectedLoopType"])
	}
	// 不表态 ⇒ 契约是 follow 型 ⇒ 闸一枚都不许补。
	if len(p.DefaultTools) != 1 || p.DefaultTools[0] != "read_file" {
		t.Errorf("没选画布时不该按任何画布名单补工具，实际=%q", p.DefaultTools)
	}
}

// TestPresetAutoGenerate_DisabledCanvasKeepsTools 关工具型画布（simple）只提示不改写：
// defaultTools 是「这个角色的能力」，画布是「这一轮怎么跑」，用户日后把画布换回 standard 时，
// 那几枚勾选必须照旧在。
func TestPresetAutoGenerate_DisabledCanvasKeepsTools(t *testing.T) {
	router, f, stub, cleanup := newPresetGenRouter(t, true)
	defer cleanup()
	stub.Resp = presetReply(presetArgsLoop(`["read_file","write_file"]`, loopdao.LoopTypeSimple))

	code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate", `{"name":"纯问答的角色"}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("应 200 ok，实际 code=%d resp=%v", code, resp)
	}
	p := findPresetByName(t, f, "纯问答的角色")
	if p == nil {
		t.Fatal("未落库")
	}
	if got := strings.Join(p.DefaultTools, ","); got != "read_file,write_file" {
		t.Errorf("关工具型画布不该抹掉勾选，实际=%q", got)
	}
	data, _ := resp["data"].(map[string]any)
	if n, _ := data["canvasDisabledTools"].(float64); n != 2 {
		t.Errorf("canvasDisabledTools 应报出「2 枚勾选在这张画布下不会生效」，实际=%v", data["canvasDisabledTools"])
	}
}

// TestPresetAutoGenerate_AllHallucinatedNamesStayUnlimited 模型给了一串全是编造的名字、
// 又选了白名单型画布：这一格「不限制」必须赢过画布闸。
//
// 递给闸的 present 刻意取 kept != nil 而不是「模型有没有给这个键」，就是为了这一格。
// 要是那里按 present 递 true，AI 瞎编一串名字的角色就会被悄悄铺成整份画布名单——
// 那等于改掉「全幻觉名 → 按不限制存」这条既有口径，而且用户看到的是一串他从未要过的工具。
func TestPresetAutoGenerate_AllHallucinatedNamesStayUnlimited(t *testing.T) {
	router, f, stub, cleanup := newPresetGenRouter(t, true)
	defer cleanup()
	// 夹具前提：这张画布在注册表里确有放行工具，否则「闸不动手」是空集真，抓不到任何东西。
	want := presetReqInCatalog(t, loopdao.LoopTypePSDesigner)
	if len(want) == 0 {
		t.Fatal("夹具退化：ps-designer 的白名单在注册表里一枚都没有，这条判据抓不到东西")
	}
	stub.Resp = presetReply(presetArgsLoop(`["no_such_a","no_such_b"]`, loopdao.LoopTypePSDesigner))

	code, resp := doReq(t, router, "POST", "/api/ai/role-presets/auto-generate", `{"name":"全编名字的角色"}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("应 200 ok，实际 code=%d resp=%v", code, resp)
	}
	p := findPresetByName(t, f, "全编名字的角色")
	if p == nil {
		t.Fatal("未落库")
	}
	if p.DefaultTools != nil {
		t.Errorf("全幻觉名必须按「不限制」（nil）存，不能被画布名单铺成 %q", p.DefaultTools)
	}
	if p.ToJSON().Get("defaultTools") != nil {
		t.Errorf("ToJSON 应下发 null 而不是数组：前端靠它分「不限制」与「零工具」，实际=%v", p.ToJSON().Get("defaultTools"))
	}
	data, _ := resp["data"].(map[string]any)
	if added, _ := data["addedTools"].([]any); len(added) != 0 {
		t.Errorf("addedTools 必须是空的（一枚都不该替 AI 编的名字补），实际=%v", data["addedTools"])
	}
	// 那两枚编造的名字仍要逐枚报回：只报「补了什么」不报「丢了什么」，用户就看到一个没工具的角色而不知为什么。
	if dropped, _ := data["droppedTools"].([]any); len(dropped) != 2 {
		t.Errorf("droppedTools 应逐枚报出那 2 个编造的名字，实际=%v", data["droppedTools"])
	}
}
