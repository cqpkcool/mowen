package handler

// 「工具调用」自检端点 /api/tools/call-protocol 的用例。
//
// 这一页每一格判的都是**出站协议现场**，不是工具本身跑不跑得动（那是 /api/tools/execute 的事）：
//   ① 出站体里 tools 与 parallel_tool_calls=false 真的在（本仓执行侧逐条串行，协议必须声明串行）；
//   ② 模型给的 tool_calls 按**它给的顺序**逐枚执行（与主循环 handleToolCalls 同形）；
//   ③ 「自报调工具却没交可执行调用」的判定与主循环同序：先摘残缺调用，再判，且 dropped>0 时
//      不再补提醒（全部调用都残缺时两条判据同时成立，不设闸就会多一条自相矛盾的提醒）。
//
// 假模型端点：真起一个 httptest 服务器、真走 impl.Create(openai)，这样 ① 那条判的是
// 「序列化之后真的发出去的字节」，而不是我们自己手上那个 req 结构体的字段。

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// probeChatStub 假模型端点：只记请求体、回一份预设响应。
type probeChatStub struct {
	reply string
	calls int
	got   string
	srv   *httptest.Server
}

func newProbeChatStub(t *testing.T, reply string) *probeChatStub {
	t.Helper()
	st := &probeChatStub{reply: reply}
	st.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		st.got = string(b)
		st.calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(st.reply))
	}))
	t.Cleanup(st.srv.Close)
	return st
}

// probeModelDao 只实现本端点吃到的两条读：FindByID 与 GetGlobalDefault。
type probeModelDao struct {
	rows   map[string]*daosvc.ModelConfigRow
	global *daosvc.GlobalDefaultModelRow
}

func (d *probeModelDao) Create(r *daosvc.ModelConfigRow) (*daosvc.ModelConfigRow, error) {
	return r, nil
}
func (d *probeModelDao) FindByID(id string) (*daosvc.ModelConfigRow, error) { return d.rows[id], nil }
func (d *probeModelDao) List() ([]*daosvc.ModelConfigRow, error)            { return nil, nil }
func (d *probeModelDao) Update(r *daosvc.ModelConfigRow) (*daosvc.ModelConfigRow, error) {
	return r, nil
}
func (d *probeModelDao) Delete(id string) error { return nil }
func (d *probeModelDao) EnsureBuiltIns()        {}
func (d *probeModelDao) GetGlobalDefault() (*daosvc.GlobalDefaultModelRow, error) {
	return d.global, nil
}
func (d *probeModelDao) SaveGlobalDefault(r *daosvc.GlobalDefaultModelRow) error { return nil }

// probeTool 假工具：Execute 只把「被调到的次序 + 参数」记进共享切片，返回值可预期。
type probeTool struct {
	*tsvc.BaseTool
	seen *[]string
}

func (t probeTool) Execute(args jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
	*t.seen = append(*t.seen, t.Name()+"|"+args.JSON())
	return "ok:" + t.Name(), nil
}

// probeRegistry 假注册表：只支持 Get / Invoke / List（本端点用到的三样）。
type probeRegistry struct {
	tools map[string]tsvc.Tool
	seen  []string
}

func (r *probeRegistry) Register(t tsvc.Tool) { r.tools[t.Name()] = t }
func (r *probeRegistry) Get(name string) tsvc.Tool {
	return r.tools[name]
}
func (r *probeRegistry) List() []tsvc.Tool {
	out := make([]tsvc.Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	return out
}
func (r *probeRegistry) ReplaceGroup(string, []tsvc.Tool) int { return 0 }
func (r *probeRegistry) Specs(bool) jsonx.Array {
	arr := jsonx.NewArray()
	for _, t := range r.tools {
		arr.Add(t.Spec())
	}
	return arr
}
func (r *probeRegistry) SpecsWithPolicy(tsvc.ToolPolicy) jsonx.Array { return r.Specs(false) }
func (r *probeRegistry) Invoke(name string, args jsonx.Object, ctx *tsvc.ToolContext) tsvc.ToolResult {
	t := r.tools[name]
	if t == nil {
		return tsvc.NewToolResult(name, false, "未知工具: "+name, 0)
	}
	out, err := t.Execute(args, ctx)
	if err != nil {
		return tsvc.NewToolResult(name, false, err.Error(), 0)
	}
	return tsvc.NewToolResult(name, true, out, 1)
}

// newProbeTools 造两枚假工具（probe_a / probe_b），并把「被调到的次序」挂在返回的切片上。
func newProbeTools() (*probeRegistry, *[]string) {
	reg := &probeRegistry{tools: map[string]tsvc.Tool{}}
	seen := &[]string{}
	for _, n := range []string{"probe_a", "probe_b"} {
		params := tsvc.Schema(jsonx.NewObject().Put("n", tsvc.Obj("type", "integer")))
		reg.tools[n] = probeTool{BaseTool: tsvc.NewBaseTool(n, n+" 说明", true, "core", params), seen: seen}
	}
	return reg, seen
}

// doProbe 走一遍端点：panic（BizError）也收成响应体，与 Router 的兜底同形。
func doProbe(t *testing.T, h *ToolCallProbeHandler, body string) (int, jsonx.Object, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/tools/call-protocol", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := services.NewCtx(rec, r, "/api/tools/call-protocol", nil)
	var raw string
	func() {
		defer func() {
			if p := recover(); p != nil {
				be, ok := p.(*common.BizError)
				if !ok {
					t.Fatalf("端点 panic 了非 BizError 的值：%#v", p)
				}
				rec.Code = common.HTTPStatus(be.Code)
				b, _ := json.Marshal(map[string]any{"ok": false, "code": be.Code, "message": be.Msg})
				raw = string(b)
			}
		}()
		if err := h.probe(c); err != nil {
			t.Fatalf("handler 不该返回 err：%v", err)
		}
		raw = rec.Body.String()
	}()
	var env struct {
		OK      bool           `json:"ok"`
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if e := json.Unmarshal([]byte(raw), &env); e != nil {
		t.Fatalf("响应不是 JSON：%s", raw)
	}
	if env.Data == nil {
		env.Data = map[string]any{}
	}
	return rec.Code, jsonx.Object(env.Data), raw
}

// probeHandler 造一份「模型打向假端点」的装配。
func probeHandler(t *testing.T, reply string) (*ToolCallProbeHandler, *probeRegistry, *[]string, *probeChatStub) {
	t.Helper()
	st := newProbeChatStub(t, reply)
	reg, seen := newProbeTools()
	dao := &probeModelDao{rows: map[string]*daosvc.ModelConfigRow{
		"m1": {ID: "m1", Name: "本地假模型", Provider: "openai", Model: "fake-model",
			BaseURL: st.srv.URL, Temperature: 0.3, MaxTokens: 512},
	}}
	h := NewToolCallProbeHandler(reg, dao, nil, func(string) string { return t.TempDir() })
	return h, reg, seen, st
}

// twoCallReply 两枚调用：先 probe_b 后 probe_a。顺序刻意与工具名序相反——
// 按名字排的话「执行次序」这条判据永远绿。
const twoCallReply = `{"choices":[{"finish_reason":"tool_calls","message":{"content":"","tool_calls":[` +
	`{"id":"c1","type":"function","function":{"name":"probe_b","arguments":"{\"n\":2}"}},` +
	`{"id":"c2","type":"function","function":{"name":"probe_a","arguments":"{\"n\":1}"}}]}}],` +
	`"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`

// announcedNoCallReply 自报 tool_calls 却一枚调用都没交：主循环会补那条提醒。
const announcedNoCallReply = `{"choices":[{"finish_reason":"tool_calls","message":{"content":"我这就去调用工具"}}]}`

// TestToolCallProbeSendsSerialDeclaration 出站体里必须有 tools 与 parallel_tool_calls=false。
// 判的是真发出去的字节：序列化之后 `parallel_tool_calls` 若被漏在 ChatRequest.ToJSON 之外，
// 这一页仍会自我报告「已声明串行」——那正是本仓执行侧（逐条串行）与协议（缺省允许并行）打架的老坑。
func TestToolCallProbeSendsSerialDeclaration(t *testing.T) {
	h, _, _, st := probeHandler(t, twoCallReply)
	code, data, raw := doProbe(t, h, `{"modelId":"m1","toolNames":["probe_a","probe_b"],"prompt":"调用工具"}`)
	if code != 200 || data.Bool("ok") != true {
		t.Fatalf("正常一轮应 200 + ok=true，实际 %d / %s", code, raw)
	}
	if st.calls != 1 {
		t.Fatalf("应只发一次模型请求，实际 %d 次", st.calls)
	}
	if !strings.Contains(st.got, `"parallel_tool_calls":false`) {
		t.Fatalf("出站体必须声明串行（parallel_tool_calls=false），实际：%s", st.got)
	}
	sent := jsonx.ParseObject(st.got)
	if sent == nil {
		t.Fatalf("出站体不是合法 JSON：%s", st.got)
	}
	tools := sent.Arr("tools")
	if tools == nil || tools.Size() != 2 {
		t.Fatalf("勾了两枚工具，出站体里应有两枚，实际：%s", st.got)
	}
	got := []string{}
	for _, o := range tools.Objects() {
		got = append(got, o.Obj("function").Str("name"))
	}
	if strings.Join(got, ",") != "probe_a,probe_b" {
		t.Fatalf("tools 顺序应与勾选顺序一致，实际 %v", got)
	}
	if sent.Str("tool_choice") != "auto" {
		t.Fatalf("tool_choice 缺省应为 auto，实际 %q", sent.Str("tool_choice"))
	}
	if data.Bool("declaredSerial") != true {
		t.Fatalf("响应里 declaredSerial 应取真发出去那一份的读数，实际 %v", data.Get("declaredSerial"))
	}
}

// TestToolCallProbeExecutesInModelOrder 模型给的调用必须按**它给的顺序**逐枚执行。
func TestToolCallProbeExecutesInModelOrder(t *testing.T) {
	h, _, seen, _ := probeHandler(t, twoCallReply)
	code, data, raw := doProbe(t, h, `{"modelId":"m1","toolNames":["probe_a","probe_b"],"prompt":"调用工具"}`)
	if code != 200 || data.Bool("ok") != true {
		t.Fatalf("正常一轮应 200 + ok=true，实际 %d / %s", code, raw)
	}
	want := []string{`probe_b|{"n":2}`, `probe_a|{"n":1}`}
	if strings.Join(*seen, " ; ") != strings.Join(want, " ; ") {
		t.Fatalf("执行次序应与模型给的次序一致，want %v，got %v", want, *seen)
	}
	if n := data.Arr("executed").Size(); n != 2 {
		t.Fatalf("executed 应逐枚列两条，实际 %d", n)
	}
	if n := data.Arr("toolCalls").Size(); n != 2 {
		t.Fatalf("toolCalls 应原样列两条，实际 %d", n)
	}
	if data.Str("finishReason") != "tool_calls" {
		t.Fatalf("finishReason 应原样透出，实际 %q", data.Str("finishReason"))
	}
	if data.Bool("nudged") != false {
		t.Fatalf("交出两枚可执行调用时不该补提醒")
	}
}

// TestToolCallProbeNudgesWhenAnnouncedWithoutCall 声明了 tool_calls 却一枚调用都没交 ⇒ 会补提醒。
func TestToolCallProbeNudgesWhenAnnouncedWithoutCall(t *testing.T) {
	h, _, seen, _ := probeHandler(t, announcedNoCallReply)
	code, data, raw := doProbe(t, h, `{"modelId":"m1","toolNames":["probe_a"],"prompt":"调用工具"}`)
	if code != 200 || data.Bool("ok") != true {
		t.Fatalf("这一形也是正常返回（模型答完了），实际 %d / %s", code, raw)
	}
	if data.Bool("announced") != true {
		t.Fatalf("finish_reason=tool_calls 且无调用 ⇒ announced 应为 true")
	}
	if data.Bool("nudged") != true {
		t.Fatalf("没有残缺调用被丢弃时，这一形必须判为会补提醒")
	}
	if len(*seen) != 0 {
		t.Fatalf("没有任何调用可执行，实际跑了 %v", *seen)
	}
	if n := data.Arr("executed").Size(); n != 0 {
		t.Fatalf("executed 应为空，实际 %d 条", n)
	}
}

// TestToolCallProbeCorruptOnlyDoesNotNudge 全部调用都残缺（撞 max_tokens）时只走「丢弃」这一支，
// 不再补那条提醒 —— 与主循环的 dropped==0 闸门同一口径。
//
// 这一格必须自己造：产出是「同一份响应下 nudged 的取值」。它同时钉住两件事：
// ① 残缺调用不许执行；② 判据顺序是先摘后判（摘完再判的话 announced 才是 true）。
func TestToolCallProbeCorruptOnlyDoesNotNudge(t *testing.T) {
	const corruptReply = `{"choices":[{"finish_reason":"tool_calls","message":{"content":"","tool_calls":[` +
		`{"id":"c1","type":"function","function":{"name":"probe_a","arguments":"{\"n\":"}}]}}]}`
	h, _, seen, _ := probeHandler(t, corruptReply)
	code, data, raw := doProbe(t, h, `{"modelId":"m1","toolNames":["probe_a"],"prompt":"调用工具"}`)
	if code != 200 || data.Bool("ok") != true {
		t.Fatalf("正常一轮应 200 + ok=true，实际 %d / %s", code, raw)
	}
	if n := data.Int("droppedCorrupt"); n != 1 {
		t.Fatalf("应记下 1 枚残缺调用被丢弃，实际 %d", n)
	}
	if len(*seen) != 0 {
		t.Fatalf("残缺调用不许执行，实际跑了 %v", *seen)
	}
	if data.Bool("announced") != true {
		t.Fatalf("摘完之后「结束原因说了 tool_calls、可执行调用为空」仍成立 ⇒ announced 应为 true")
	}
	if data.Bool("nudged") != false {
		t.Fatalf("dropped>0 时不该再补那条提醒（两条判据同时成立会发出自相矛盾的指示）")
	}
}

// TestToolCallProbeRejectsUnknownTool 勾了注册表里没有的工具必须整条拒掉、一枚都不发。
func TestToolCallProbeRejectsUnknownTool(t *testing.T) {
	h, _, _, st := probeHandler(t, twoCallReply)
	code, _, raw := doProbe(t, h, `{"modelId":"m1","toolNames":["probe_a","nope_tool"],"prompt":"调用工具"}`)
	if code != 400 {
		t.Fatalf("未知工具应 400，实际 %d / %s", code, raw)
	}
	if !strings.Contains(raw, "nope_tool") {
		t.Fatalf("报错要点名那一枚，实际：%s", raw)
	}
	if st.calls != 0 {
		t.Fatalf("请求参数不合法时不该打模型，实际发了 %d 次", st.calls)
	}
}

// TestToolCallProbeRequiresPromptAndTools 缺提示词 / 一枚工具都没勾都 400。
func TestToolCallProbeRequiresPromptAndTools(t *testing.T) {
	h, _, _, st := probeHandler(t, twoCallReply)
	if code, _, raw := doProbe(t, h, `{"modelId":"m1","toolNames":["probe_a"],"prompt":"  "}`); code != 400 {
		t.Fatalf("空提示词应 400，实际 %d / %s", code, raw)
	}
	if code, _, raw := doProbe(t, h, `{"modelId":"m1","toolNames":[],"prompt":"调用工具"}`); code != 400 {
		t.Fatalf("没勾工具应 400，实际 %d / %s", code, raw)
	}
	if st.calls != 0 {
		t.Fatalf("请求参数不合法时不该打模型，实际发了 %d 次", st.calls)
	}
}

// TestToolCallProbeModelNotConfigured 模型没配好时回 200 + ok=false + error。
//
// 用 200 的理由与 /api/ai/config/probe 一致：这一页要显示的就是「为什么调不通」，
// 让 HTTP 层把它吞成一句 500 只会丢掉那句话。
func TestToolCallProbeModelNotConfigured(t *testing.T) {
	reg, _ := newProbeTools()
	dao := &probeModelDao{global: &daosvc.GlobalDefaultModelRow{Provider: "openai"}}
	h := NewToolCallProbeHandler(reg, dao, nil, func(string) string { return t.TempDir() })
	code, data, raw := doProbe(t, h, `{"toolNames":["probe_a"],"prompt":"调用工具"}`)
	if code != 200 {
		t.Fatalf("模型未配置应 200 + ok=false，实际 %d / %s", code, raw)
	}
	if data.Bool("ok") != false {
		t.Fatalf("ok 应为 false，实际：%s", raw)
	}
	if strings.TrimSpace(data.Str("error")) == "" {
		t.Fatalf("要把「为什么调不通」原样交回页面，实际：%s", raw)
	}
}

// TestToolCallProbeMissingModelIDFallsBackToGlobal 不指定 modelId 时取全局默认那一行。
func TestToolCallProbeMissingModelIDFallsBackToGlobal(t *testing.T) {
	st := newProbeChatStub(t, twoCallReply)
	reg, _ := newProbeTools()
	dao := &probeModelDao{global: &daosvc.GlobalDefaultModelRow{
		Provider: "openai", Model: "global-model", BaseURL: st.srv.URL,
	}}
	h := NewToolCallProbeHandler(reg, dao, nil, func(string) string { return t.TempDir() })
	code, data, raw := doProbe(t, h, `{"toolNames":["probe_a"],"prompt":"调用工具"}`)
	if code != 200 || data.Bool("ok") != true {
		t.Fatalf("全局默认齐备时应能跑一轮，实际 %d / %s", code, raw)
	}
	if !strings.Contains(st.got, `"model":"global-model"`) {
		t.Fatalf("出站模型名应取自全局默认那一行，实际：%s", st.got)
	}
}

// TestToolCallProbeUnknownModelID 指定了值表里不存在的 modelId 必须 400 且一枚请求都不发。
//
// 与「留空取全局默认」是两条不同分支：那条走 GetGlobalDefault，这条是 FindByID 回 nil。
// 两者都不许悄悄回落到另一条 —— 用户点名了哪条配置，就跑哪条；跑不了就直说。
func TestToolCallProbeUnknownModelID(t *testing.T) {
	h, _, _, st := probeHandler(t, twoCallReply)
	code, _, raw := doProbe(t, h, `{"modelId":"nope","toolNames":["probe_a"],"prompt":"调用工具"}`)
	if code != 400 {
		t.Fatalf("不存在的 modelId 应 400，实际 %d / %s", code, raw)
	}
	if !strings.Contains(raw, "模型配置不存在") || !strings.Contains(raw, "nope") {
		t.Fatalf("报错要点明「模型配置不存在」与那一枚 id，实际：%s", raw)
	}
	if st.calls != 0 {
		t.Fatalf("配置没找到时不该打模型，实际发了 %d 次", st.calls)
	}
}

// probeFailTool 假工具：Execute 恒失败，用来判「执行失败」这一形会不会被页面吞成成功。
type probeFailTool struct{ *tsvc.BaseTool }

func (t probeFailTool) Execute(jsonx.Object, *tsvc.ToolContext) (string, error) {
	return "", errors.New("盘上没有这个文件")
}

// TestToolCallProbeSurfacesToolFailure 工具执行失败必须逐枚透出 ok=false 与那句错，
// 整轮仍然 ok=true（模型这一轮是跑通的，失败的是工具）。
//
// 硬把 executed 的 ok 写成 true 正是这一页最坏的退化：页面会报「本仓执行成功」，
// 而模型拿到的其实是 error 文本，两边读数对不上。
func TestToolCallProbeSurfacesToolFailure(t *testing.T) {
	const failReply = `{"choices":[{"finish_reason":"tool_calls","message":{"content":"","tool_calls":[` +
		`{"id":"c1","type":"function","function":{"name":"probe_fail","arguments":"{}"}}]}}]}`
	st := newProbeChatStub(t, failReply)
	reg, _ := newProbeTools()
	reg.tools["probe_fail"] = probeFailTool{BaseTool: tsvc.NewBaseTool("probe_fail", "恒失败", true, "core", tsvc.Schema(jsonx.NewObject()))}
	dao := &probeModelDao{rows: map[string]*daosvc.ModelConfigRow{
		"m1": {ID: "m1", Provider: "openai", Model: "fake-model", BaseURL: st.srv.URL},
	}}
	h := NewToolCallProbeHandler(reg, dao, nil, func(string) string { return t.TempDir() })
	code, data, raw := doProbe(t, h, `{"modelId":"m1","toolNames":["probe_fail"],"prompt":"调用工具"}`)
	if code != 200 || data.Bool("ok") != true {
		t.Fatalf("工具失败不该把整轮判成失败，实际 %d / %s", code, raw)
	}
	execs := data.Arr("executed")
	if execs.Size() != 1 {
		t.Fatalf("executed 应恰好一条，实际 %d / %s", execs.Size(), raw)
	}
	e := execs.Obj(0)
	if e.Bool("ok") != false {
		t.Fatalf("工具挂了的这一枚 ok 必须为 false，实际：%s", raw)
	}
	if !strings.Contains(e.Str("output"), "盘上没有这个文件") {
		t.Fatalf("失败原因要原样透回页面，实际：%s", raw)
	}
	if e.Str("id") != "c1" {
		t.Fatalf("executed 要带上模型给的调用 id，实际 %q", e.Str("id"))
	}
}

// TestToolCallProbeUsagePassthrough 模型的用量必须原样回给页面（这一页每次点击都是一次真推理，
// 用户要看见花了多少 token）。数值取自 twoCallReply 的 usage 3/4/7。
func TestToolCallProbeUsagePassthrough(t *testing.T) {
	h, _, _, _ := probeHandler(t, twoCallReply)
	_, data, raw := doProbe(t, h, `{"modelId":"m1","toolNames":["probe_a","probe_b"],"prompt":"调用工具"}`)
	u := data.Obj("usage")
	if u.Int("promptTokens") != 3 || u.Int("completionTokens") != 4 || u.Int("totalTokens") != 7 {
		t.Fatalf("用量应取模型回的那一份（3/4/7），实际：%s", raw)
	}
}

// probeCtxTool 假工具：把执行时看到的工具上下文记下来（工作目录）。
type probeCtxTool struct {
	*tsvc.BaseTool
	got *string
}

func (t probeCtxTool) Execute(_ jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
	*t.got = ctx.WorkingDir()
	return "ok", nil
}

// TestToolCallProbeUsesWorkerWorkdir 请求里的 workerId 必须经 workdirOf 变成工具执行目录。
//
// 这一条与 /api/tools/execute 同一份口径：工具在哪份目录里跑不能因页面不同而不同。
// 反向判据（看见的是**另一份**临时目录就红）用来防「干脆不走 workdirOf、直接给全局工作区」。
func TestToolCallProbeUsesWorkerWorkdir(t *testing.T) {
	const oneCallReply = `{"choices":[{"finish_reason":"tool_calls","message":{"content":"","tool_calls":[` +
		`{"id":"c1","type":"function","function":{"name":"probe_dir","arguments":"{}"}}]}}]}`
	st := newProbeChatStub(t, oneCallReply)
	reg, _ := newProbeTools()
	var sawDir string
	reg.tools["probe_dir"] = probeCtxTool{BaseTool: tsvc.NewBaseTool("probe_dir", "读工作目录", true, "core", tsvc.Schema(jsonx.NewObject())), got: &sawDir}
	wantDir := t.TempDir()
	otherDir := t.TempDir()
	var sawWorkerID string
	dao := &probeModelDao{rows: map[string]*daosvc.ModelConfigRow{
		"m1": {ID: "m1", Provider: "openai", Model: "fake-model", BaseURL: st.srv.URL},
	}}
	h := NewToolCallProbeHandler(reg, dao, nil, func(workerID string) string {
		sawWorkerID = workerID
		if workerID == "w9" {
			return wantDir
		}
		return otherDir
	})
	code, data, raw := doProbe(t, h, `{"modelId":"m1","toolNames":["probe_dir"],"prompt":"调用工具","workerId":"w9"}`)
	if code != 200 || data.Bool("ok") != true {
		t.Fatalf("正常一轮应 200 + ok=true，实际 %d / %s", code, raw)
	}
	if sawWorkerID != "w9" {
		t.Fatalf("workerId 要原样交给 workdirOf，实际 %q", sawWorkerID)
	}
	// 期望值用产品自己的归一化算（resolveWorkingDir 会 EvalSymlinks），判的是「指到哪一份」而不是路径拼法。
	want := tsvc.OfConfig(wantDir, nil).WorkingDir()
	if sawDir != want {
		t.Fatalf("工具应在 worker 那份工作目录里执行：want %q，got %q", want, sawDir)
	}
	if sawDir == tsvc.OfConfig(otherDir, nil).WorkingDir() {
		t.Fatalf("工具跑到了另一份目录里：%q", sawDir)
	}
}
