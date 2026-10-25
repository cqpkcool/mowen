package tplimport

// import_test.go：这条「上传 HTML → 模板 + 配套数据」导入循环的判据。
//
// 这一族测试量的不是模型聪不聪明（假模型只会按剧本回话），而是**闸门本身**：
//  1. 档位判得对不对（Classify 三条路，以及「正文里出现 basic 这个词」不许被当成模板引用）；
//  2. 模板档下模型交的 template 一律被丢弃、落盘的是上传原文（口径 2，防「顺手优化掉用户版式」）；
//  3. 不合格清单真的被当工具结果回灌，且轮数烧完就报死、绝不回落存原文（口径 4）；
//  4. 每道判据都能被一份「语法合法但语义残缺」的产出触发（最典型的是页面里一处数据都没印出来）；
//  5. 提示词里没有一份固定栏目清单，且说明书那一格改得动（2026-10-25 泛化的两条正面判据，
//     见 TestSystemPromptHasNoFixedSectionList 与 TestSystemPromptSpecIsUserOverridable）。
//
// 假模型只实现 Chat 一个方法（见 import.go 的 Chat 接口），所以这一族不需要 provider/baseUrl；
// 只有验「版式参照不许再从库里读出厂件」那一条要一枚临时目录当模板库
// （见 TestSystemPromptFormatSampleComesFromUpload）。

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// ───────────────────────────────────────────────────────── 夹具

// tplName 配套数据里的姓名：验收闸最后那一条语义判据（渲染结果必须含它）就靠这个名字。
const tplName = "张三"

// goodTemplate 一份能解析、能渲染出姓名的最小模板（演「模型交上来合格的那一份」）。
const goodTemplate = "<!doctype html><html><head><style>@page{size:A4;margin:0}</style></head>" +
	"<body><h1>{{.Basic.Name}}</h1><p>{{.Basic.Title}}</p></body></html>"

// plainHTML 一份成品文档：里面是某个人的真实内容，一处模板引用都没有 ⇒ 走 convert 档。
//
// 刻意带上 class="basic-info"：正文里出现「basic」这个词，但那是 CSS 类名不是字段引用，
// render.TemplateRefs 的 ident 守卫要把它挡在门外（挡不住就会把成品文档误判成模板）。
const plainHTML = `<!doctype html><html><body><div class="basic-info">` +
	`<h1>` + tplName + `</h1><p>后端工程师</p></div></body></html>`

// brokenTemplate 一份语法解析不过的模板：{{if}} 少了 {{end}} ⇒ 走 repair 档。
const brokenTemplate = `<h1>{{if .Basic.Title}}后端工程师</h1>`

// blankTemplate 一份语法合法、也引用了字段，但引用的是**数据里没有的那一格**
// （.Basic.Nickname），于是渲染出来的页面里一处数据内容都看不到：这是本闸唯一那条
// 语义判据要拦的形状。
//
// 2026-10-24 通用化之前这里用的是「只引 .Basic.Title、不渲姓名」——那一条是简历业务的判据
// （简历没有抬头就是一张空纸），模板库通用之后它不再是错：一份 PPT 整理出来的模板
// 本就没有姓名，而它印出了标题就是一份可用的模板。换掉的是判据，不是这条测试的意图——
// 「语法合法却渲出空页面」仍然必须拦下。
const blankTemplate = `<!doctype html><html><body><p>{{.Basic.Nickname}}</p></body></html>`

// goodData 一份能过 render.ValidateDocData 且不留 Notes 的最小配套数据
// （skillContent 与 selfEvaluationContent 都给了值：空着会被记成「这一栏渲出来是空的」）。
func goodData() map[string]any {
	return map[string]any{
		"basic":                 map[string]any{"name": tplName, "title": "后端工程师"},
		"skillContent":          "Go、MySQL",
		"selfEvaluationContent": "八年后端经验。",
	}
}

// stubChat 按剧本回话的假模型出口。
type stubChat struct {
	// replies 剧本：第 n 次调用回第 n 条；用尽之后一直回最后一条
	// （轮数是不是超了由断言侧数 reqs，剧本这边不负责拦）。
	replies []clientmodel.ChatResponse
	// err 非空＝每次调用都失败（演「模型不可用」）。
	err error
	// reqs 收到的每一次请求原文：提示词、工具清单、采样参数都从这里回看。
	reqs []clientmodel.ChatRequest
}

// Chat 实现 tplimport.Chat：记账后按剧本回一条。
func (s *stubChat) Chat(req *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
	s.reqs = append(s.reqs, *req)
	if s.err != nil {
		return nil, s.err
	}
	if len(s.replies) == 0 {
		return &clientmodel.ChatResponse{Content: "（剧本是空的）"}, nil
	}
	i := len(s.reqs) - 1
	if i >= len(s.replies) {
		i = len(s.replies) - 1
	}
	r := s.replies[i]
	return &r, nil
}

// calls 烧掉几次模型调用。
func (s *stubChat) calls() int { return len(s.reqs) }

// last 最后一次请求（reqs 为空时返回零值，由断言侧先查 calls）。
func (s *stubChat) last() clientmodel.ChatRequest {
	if len(s.reqs) == 0 {
		return clientmodel.ChatRequest{}
	}
	return s.reqs[len(s.reqs)-1]
}

// lastToolResult 最后一次请求里那条 tool 角色消息的正文（＝回灌给模型的不合格清单）。
func (s *stubChat) lastToolResult() string {
	return s.lastMessageWithRole(clientmodel.RoleTool)
}

// lastMessageWithRole 从最后一次请求的尾部往前找某角色的那条消息正文。
func (s *stubChat) lastMessageWithRole(role string) string {
	msgs := s.last().Messages
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == role {
			return msgs[i].Content
		}
	}
	return ""
}

// hasMessage 最后一次请求里是否有任何一条消息带上这段文本（重问那一句排第几不定，按内容找）。
func (s *stubChat) hasMessage(substr string) bool {
	for _, m := range s.last().Messages {
		if strings.Contains(m.Content, substr) {
			return true
		}
	}
	return false
}

// messageAt 最后一次请求里第 i 条消息（越界返回零值）。
func (s *stubChat) messageAt(i int) clientmodel.ChatMessage {
	msgs := s.last().Messages
	if i < 0 || i >= len(msgs) {
		return clientmodel.ChatMessage{}
	}
	return msgs[i]
}

// toolResp 一条「按要求调了那颗强制工具」的响应。
func toolResp(name string, args map[string]any) clientmodel.ChatResponse {
	raw, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return rawToolResp(name, string(raw), "stop")
}

// rawToolResp 一条 arguments 原样给定的响应（演「参数不是合法 JSON」那种形状）。
func rawToolResp(name, rawArgs, finish string) clientmodel.ChatResponse {
	return clientmodel.ChatResponse{
		FinishReason: finish,
		ToolCalls: []clientmodel.ToolCall{{
			ID: "call_1", Type: "function", Name: name, Arguments: rawArgs,
		}},
	}
}

// proseResp 一条只有正文、没有工具调用的响应（演「模型不听话」）。
func proseResp(text string) clientmodel.ChatResponse {
	return clientmodel.ChatResponse{Content: text, FinishReason: "stop"}
}

// convertReq 一份 convert 档的入参（各测试按需覆盖字段）。
func convertReq() Request {
	return Request{ID: "我的模板", HTML: plainHTML, Prompt: "保留单栏版式", Model: "fake-tpl", Temperature: 0.3}
}

// mustRun 跑一次并断言成功；失败当场 Fatalf（把 error 原文带上，省得每个用例重写一遍）。
func mustRun(t *testing.T, cli Chat, req Request) Result {
	t.Helper()
	res, err := Run(cli, req)
	if err != nil {
		t.Fatalf("Run 出错：%v", err)
	}
	return res
}

// toolSpecOf 从请求的工具清单里取那一颗（本循环只下发一颗），返回它的 function 段。
func toolSpecOf(t *testing.T, req clientmodel.ChatRequest) jsonx.Object {
	t.Helper()
	if len(req.Tools) != 1 {
		t.Fatalf("工具清单应当只有一颗，实际 %d：%s", len(req.Tools), req.Tools.JSON())
	}
	one := jsonx.ToObject(req.Tools[0])
	if one == nil {
		t.Fatalf("工具清单第 0 项不是对象：%s", req.Tools.JSON())
	}
	fn := one.Obj("function")
	if fn == nil {
		t.Fatalf("工具清单第 0 项没有 function 段：%s", req.Tools.JSON())
	}
	return fn
}

// paramsOf 那颗工具的 parameters 段。
func paramsOf(t *testing.T, fn jsonx.Object) jsonx.Object {
	t.Helper()
	p := fn.Obj("parameters")
	if p == nil {
		t.Fatalf("工具没有 parameters 段：%v", fn)
	}
	return p
}

// ───────────────────────────────────────────────────────── 1. 档位判定

// TestClassify 三条档位 + 「正文里出现 basic 这个词」不算模板引用。
func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		html string
		want Mode
	}{
		{"成品文档（一处引用都没有）", plainHTML, ModeConvert},
		{"已经是一份能解析的模板", goodTemplate, ModeTemplate},
		{"像模板但语法解析不过", brokenTemplate, ModeRepair},
		{"空文档按成品文档处理", "<html></html>", ModeConvert},
	}
	for _, c := range cases {
		if got := Classify(c.html); got != c.want {
			t.Errorf("%s：档位应为 %s，实际 %s", c.name, c.want, got)
		}
	}
	// 反向一条：CSS 类名里的 basic-info 不算字段引用（否则成品文档会被误判成模板，
	// 于是模板档下模型交的 template 被丢弃、落盘的是那份根本不是模板的原文）。
	if render.LooksLikeTemplate(plainHTML) {
		t.Fatal("class=\"basic-info\" 被当成了模板引用")
	}
	if !render.LooksLikeTemplate(brokenTemplate) {
		t.Fatal("{{if .Basic.Title}} 没被认成模板引用")
	}
}

// TestModeString 档位字面值（进回包与日志，别让它悄悄变成中文）。
func TestModeString(t *testing.T) {
	if ModeConvert.String() != "convert" || ModeTemplate.String() != "template" ||
		ModeRepair.String() != "repair" {
		t.Fatalf("档位字面值变了：%s/%s/%s", ModeConvert, ModeTemplate, ModeRepair)
	}
}

// ───────────────────────────────────────────────────────── 2. 成品文档档（convert）

// TestRunConvertHappyPath 首轮即合格：产出、轮数、引用清单、以及下发给模型的那份请求形状。
func TestRunConvertHappyPath(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()}),
	}}
	res := mustRun(t, cli, convertReq())

	if res.Mode != ModeConvert {
		t.Errorf("档位应为 convert，实际 %s", res.Mode)
	}
	if res.ModeDesc != modeDescConvert {
		t.Errorf("档位说明不对：%q", res.ModeDesc)
	}
	if res.Template != goodTemplate {
		t.Errorf("模板应是模型交上来的那一份，实际 %q", res.Template)
	}
	if res.Attempts != 1 {
		t.Errorf("首轮即合格应只烧 1 次，实际 %d", res.Attempts)
	}
	var back map[string]any
	if err := json.Unmarshal(res.Data, &back); err != nil {
		t.Fatalf("配套数据不是合法 JSON：%v（%s）", err, res.Data)
	}
	basic, _ := back["basic"].(map[string]any)
	if basic == nil || basic["name"] != tplName {
		t.Fatalf("配套数据里没有姓名：%s", res.Data)
	}
	// 引用清单要能从模板上现推出来（进回包，用户看得见这份模板动了哪些栏目）。
	joined := strings.Join(res.Refs, ",")
	if !strings.Contains(joined, "Basic") {
		t.Errorf("引用清单应含 Basic，实际 %v", res.Refs)
	}
	if len(res.Notes) != 0 {
		t.Errorf("这份数据不该留下扶正记录，实际 %v", res.Notes)
	}

	// 请求形状：只有一颗工具、必须调它、模型与采样参数照入参走。
	req := cli.last()
	if req.ToolChoice != "required" {
		t.Errorf("ToolChoice 应为 required（强制走工具那一通道），实际 %q", req.ToolChoice)
	}
	if req.Model != "fake-tpl" || req.Temperature != 0.3 {
		t.Errorf("模型/温度没照入参走：%q / %v", req.Model, req.Temperature)
	}
	fn := toolSpecOf(t, req)
	if fn["name"] != toolSaveTemplate {
		t.Errorf("工具名应为 %s，实际 %v", toolSaveTemplate, fn["name"])
	}
	p := paramsOf(t, fn)
	props := p.Obj("properties")
	if props == nil || !props.Has(templateField) {
		t.Errorf("convert 档的工具必须有 %s 这一格：%v", templateField, props)
	}
	required := p.Arr("required")
	if len(required) != 2 {
		t.Fatalf("convert 档应把 template 与 data 都列成必交，实际 %v", required)
	}
	if p.Get("additionalProperties") != false {
		t.Errorf("工具参数应关掉 additionalProperties，实际 %v", p.Get("additionalProperties"))
	}

	// 提示词：系统那条要**逐字带上那份说明书**（页面上显示的那一份就是发出去的那一份），
	// 版式参照那一节装的是上传那份自己的字节；用户那条要把原文放最后。
	sys := cli.messageAt(0)
	if sys.Role != clientmodel.RoleSystem {
		t.Fatalf("第 0 条应是 system，实际 %q", sys.Role)
	}
	if !strings.Contains(sys.Content, DefaultSpec()) {
		t.Error("系统提示词里没有那份说明书——这一趟入参没改它，就该原样发出（另拼一份就会与页面上显示的分叉）")
	}
	if !strings.Contains(sys.Content, plainHTML) {
		t.Error("系统提示词里没有上传那份文档的开头（版式参照那一节的出处不对，模型就没有「照这一份排」的东西可看）")
	}
	user := cli.messageAt(1)
	if user.Role != clientmodel.RoleUser {
		t.Fatalf("第 1 条应是 user，实际 %q", user.Role)
	}
	if !strings.HasSuffix(strings.TrimSpace(user.Content), "</html>") {
		t.Error("上传的原文应排在用户消息的最后（长 prompt 尾部才是注意力最差的位置，反了就被说明挤掉）")
	}
	if !strings.Contains(user.Content, plainHTML) {
		t.Error("用户消息里没有上传的原文")
	}
	if !strings.Contains(user.Content, "保留单栏版式") {
		t.Error("用户消息里没有面板上写的那句提示词")
	}
	if !strings.Contains(user.Content, "字节") {
		t.Error("用户消息里没标出原文体量（模型要靠它判断能不能整份交回来）")
	}
}

// TestRunConvertRejectsTemplateWithoutRefs convert 档下模型把原文照抄回来 ⇒ 回灌「那还是原来那份文档」。
func TestRunConvertRejectsTemplateWithoutRefs(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": plainHTML, "data": goodData()}),
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()}),
	}}
	res := mustRun(t, cli, convertReq())
	if res.Attempts != 2 {
		t.Fatalf("应当重问一次后收下，实际烧了 %d 次", res.Attempts)
	}
	if !strings.Contains(cli.lastToolResult(), "没有引用任何数据字段") {
		t.Fatalf("第一次的不合格清单没点名「没有引用字段」：%q", cli.lastToolResult())
	}
}

// TestRunRejectsTemplateThatRendersNothing 语法合法却渲不出任何数据内容 ⇒ 拦下（本闸唯一的语义判据）。
func TestRunRejectsTemplateThatRendersNothing(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": blankTemplate, "data": goodData()}),
	}}
	_, err := Run(cli, Request{ID: "x", HTML: plainHTML, MaxRepair: 0})
	var ie *ImportError
	if !errors.As(err, &ie) {
		t.Fatalf("应报 *ImportError，实际 %v", err)
	}
	if !strings.Contains(ie.Fatals, "看不到数据里的任何内容") {
		t.Fatalf("不合格清单应点名渲不出数据内容：%q", ie.Fatals)
	}
}

// TestRunRejectsUnparsableTemplate 模型交上来的模板语法坏了 ⇒ 回灌解析错误原文。
func TestRunRejectsUnparsableTemplate(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": brokenTemplate, "data": goodData()}),
	}}
	_, err := Run(cli, Request{ID: "x", HTML: plainHTML, MaxRepair: 0})
	var ie *ImportError
	if !errors.As(err, &ie) {
		t.Fatalf("应报 *ImportError，实际 %v", err)
	}
	if !strings.Contains(ie.Fatals, "模板语法错误") || !strings.Contains(ie.Fatals, "修正模板语法") {
		t.Fatalf("不合格清单应带上解析错误与修法：%q", ie.Fatals)
	}
}

// ───────────────────────────────────────────────────────── 3. 模板档（template）

// TestRunTemplateModeForcesUploadedBytes 口径 2：模型交的 template 一律丢弃，落盘的是上传原文。
func TestRunTemplateModeForcesUploadedBytes(t *testing.T) {
	// 上传的已经是一份能解析的模板，而且带一处只有原文才有的标记（模型改写就会丢）。
	uploaded := `<!doctype html><html><body><!-- MY-LAYOUT -->` +
		`<h1>{{.Basic.Name}}</h1>{{range .Experience}}<p>{{.Company}}</p>{{end}}</body></html>`
	const rewritten = "<html><body><h1>{{.Basic.Name}}</h1></body></html>"
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveData, map[string]any{"template": rewritten, "data": goodData()}),
	}}
	res := mustRun(t, cli, Request{ID: "我的模板", HTML: uploaded, Model: "fake-tpl"})
	if res.Mode != ModeTemplate {
		t.Errorf("档位应为 template，实际 %s", res.Mode)
	}
	if res.Template != uploaded {
		t.Fatalf("模板档下落盘的必须是上传原文（模型交的那份要被丢弃），实际 %q", res.Template)
	}
	if res.ModeDesc != modeDescTemplate {
		t.Errorf("档位说明不对：%q", res.ModeDesc)
	}
	// 系统提示词要说破「模板会被原样保留」，且不再讲模板侧那套写法规矩（讲了它就会去交模板）。
	sys := cli.messageAt(0).Content
	if !strings.Contains(sys, "原样保留") {
		t.Error("系统提示词没说破模板原样保留")
	}
	if strings.Contains(sys, "模板侧的写法") {
		t.Error("模板档不该下发模板侧的写法规矩")
	}
}

// TestRunTemplateModeToolSpecHasNoTemplateField 模板档的工具只有一格 data，且必交。
func TestRunTemplateModeToolSpecHasNoTemplateField(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveData, map[string]any{"data": goodData()}),
	}}
	mustRun(t, cli, Request{ID: "x", HTML: goodTemplate, Model: "fake-tpl"})
	fn := toolSpecOf(t, cli.last())
	if fn["name"] != toolSaveData {
		t.Fatalf("模板档的工具名应为 %s，实际 %v", toolSaveData, fn["name"])
	}
	p := paramsOf(t, fn)
	props := p.Obj("properties")
	if props != nil && props.Has(templateField) {
		t.Errorf("模板档不该下发 %s 这一格：%v", templateField, props)
	}
	required := p.Arr("required")
	if len(required) != 1 || required[0] != dataField {
		t.Errorf("模板档只该必交 %s，实际 %v", dataField, required)
	}
}

// TestRunTemplateModeRejectsBadData 模板档照样要过数据校验（模板不动，数据不合格仍要回炉）。
//
// 2026-10-24 通用化之后「不合格」的含义变了：不再卡 basic.name 那一类简历必填项
// （一份 PPT 的配套数据本就没有姓名），卡的是**结构级**问题——这里用「一个非空值都没有」
// 这一条，它在任何文档类型下都是真的不合格（渲出来是一张空页面）。
func TestRunTemplateModeRejectsBadData(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveData, map[string]any{"data": map[string]any{"basic": map[string]any{}}}),
	}}
	_, err := Run(cli, Request{ID: "x", HTML: goodTemplate, MaxRepair: 0})
	var ie *ImportError
	if !errors.As(err, &ie) {
		t.Fatalf("应报 *ImportError，实际 %v", err)
	}
	if ie.Mode != ModeTemplate || !strings.Contains(ie.Fatals, "一个非空的值都没有") {
		t.Fatalf("应点名「一个非空的值都没有」：%v / %q", ie.Mode, ie.Fatals)
	}
}

// ───────────────────────────────────────────────────────── 4. 修语法档（repair）

// TestRunRepairModePastesParseError 修语法档要把**具体哪一处解析不过**贴给模型。
func TestRunRepairModePastesParseError(t *testing.T) {
	fixed := `<!doctype html><html><body><h1>{{if .Basic.Title}}{{.Basic.Title}}{{end}}</h1>` +
		`<h2>{{.Basic.Name}}</h2></body></html>`
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": fixed, "data": goodData()}),
	}}
	res := mustRun(t, cli, Request{ID: "x", HTML: brokenTemplate, Model: "fake-tpl"})
	if res.Mode != ModeRepair || res.ModeDesc != modeDescRepair {
		t.Fatalf("档位应为 repair，实际 %s / %q", res.Mode, res.ModeDesc)
	}
	user := cli.messageAt(1).Content
	// 判据：解析错误原文进了提示词（只说「语法不过」模型就会整份重写，那正是要防的改写）。
	if !strings.Contains(user, "模板语法错误") {
		t.Errorf("用户消息里没有解析错误原文：%q", user)
	}
	if !strings.Contains(user, "尽量少改") {
		t.Errorf("用户消息里没有「尽量少改」那一句：%q", user)
	}
	// 修语法档下模型交的模板**是**被采用的（与模板档相反），所以这里要等于 fixed。
	if res.Template != fixed {
		t.Errorf("修语法档应收下模型修好的那份，实际 %q", res.Template)
	}
}

// TestRunRepairModeToolSpecAllowsTemplate 修语法档的工具名与 convert 同一颗，且带 template 格。
func TestRunRepairModeToolSpecAllowsTemplate(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()}),
	}}
	mustRun(t, cli, Request{ID: "x", HTML: brokenTemplate, Model: "fake-tpl"})
	fn := toolSpecOf(t, cli.last())
	if fn["name"] != toolSaveTemplate {
		t.Fatalf("修语法档的工具名应为 %s，实际 %v", toolSaveTemplate, fn["name"])
	}
	props := paramsOf(t, fn).Obj("properties")
	if props == nil || !props.Has(templateField) {
		t.Fatalf("修语法档必须有 %s 这一格：%v", templateField, props)
	}
}

// ───────────────────────────────────────────────────────── 5. 重问与轮数

// TestRunRepairsAfterRejectedData 首轮数据不合格 ⇒ 不合格清单以工具结果回灌，第二轮收下。
func TestRunRepairsAfterRejectedData(t *testing.T) {
	// 首轮交一份「结构合法但没有内容」的数据（通用校验会判它渲出来是空页面）；
	// 通用化之后不再拿「缺 company」这一类简历必填项当退回理由——那是简历业务的要求。
	empty := map[string]any{"basic": map[string]any{"name": ""}}
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": empty}),
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()}),
	}}
	res := mustRun(t, cli, convertReq())
	if res.Attempts != 2 || cli.calls() != 2 {
		t.Fatalf("应烧 2 次，实际 %d / %d", res.Attempts, cli.calls())
	}
	feedback := cli.lastToolResult()
	if !strings.Contains(feedback, "一个非空的值都没有") {
		t.Errorf("回灌清单应点名「一个非空的值都没有」：%q", feedback)
	}
	if !strings.Contains(feedback, "其余内容原样保留") {
		t.Errorf("回灌清单应要求只改被点名的地方：%q", feedback)
	}
	// 回灌那条必须是 tool 角色、且挂在同名工具上（否则下一轮请求里的工具对会被拆散）。
	msgs := cli.last().Messages
	var tool clientmodel.ChatMessage
	for _, m := range msgs {
		if m.Role == clientmodel.RoleTool {
			tool = m
		}
	}
	if tool.Name != toolSaveTemplate || tool.ToolCallID == "" {
		t.Fatalf("回灌那条应是 %s 的工具结果且带 call id，实际 name=%q id=%q",
			toolSaveTemplate, tool.Name, tool.ToolCallID)
	}
}

// TestRunExhaustsRoundsAndReportsImportError 一直不合格 ⇒ 跑满 1+DefaultMaxRepair 次后报死，不回落。
func TestRunExhaustsRoundsAndReportsImportError(t *testing.T) {
	bad := goodData()
	delete(bad, "basic")
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": bad}),
	}}
	_, err := Run(cli, convertReq())
	if cli.calls() != DefaultMaxRepair+1 {
		t.Fatalf("应烧 %d 次，实际 %d", DefaultMaxRepair+1, cli.calls())
	}
	var ie *ImportError
	if !errors.As(err, &ie) {
		t.Fatalf("应报 *ImportError，实际 %v", err)
	}
	if ie.Attempts != DefaultMaxRepair+1 {
		t.Errorf("ImportError 应记下实际轮数 %d，实际 %d", DefaultMaxRepair+1, ie.Attempts)
	}
	if ie.Mode != ModeConvert {
		t.Errorf("ImportError 应记下档位，实际 %s", ie.Mode)
	}
	if strings.TrimSpace(ie.Fatals) == "" {
		t.Error("ImportError 应带上最后一轮的不合格清单")
	}
	if !strings.Contains(ie.Error(), "不合格") {
		t.Errorf("Error() 应是人话：%q", ie.Error())
	}
}

// TestRunHonoursMaxRepair 入参给的 MaxRepair 覆盖缺省值（同步等着的一格，轮数是等待时长）。
func TestRunHonoursMaxRepair(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{proseResp("我整理好了。")}}
	_, err := Run(cli, Request{ID: "x", HTML: plainHTML, MaxRepair: 1})
	if cli.calls() != 2 {
		t.Fatalf("MaxRepair=1 应烧 2 次，实际 %d", cli.calls())
	}
	if err == nil {
		t.Fatal("应当报死")
	}
}

// TestRunRejectsProseOnlyReply 模型只吐正文 ⇒ 这一轮不算产出，把「只认工具调用」说破后重问。
func TestRunRejectsProseOnlyReply(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		proseResp("好的，我已经把模板整理好了，请查看。"),
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()}),
	}}
	res := mustRun(t, cli, convertReq())
	if res.Attempts != 2 {
		t.Fatalf("应烧 2 次，实际 %d", res.Attempts)
	}
	nudge := cli.lastMessageWithRole(clientmodel.RoleUser)
	if !strings.Contains(nudge, "只认工具调用") {
		t.Fatalf("第二轮应带一句「只认工具调用」，实际 %q", nudge)
	}
	if !strings.Contains(nudge, "我已经把模板整理好了") {
		t.Errorf("重问里应回贴它上次那段正文（否则它会把同一段再讲一遍）：%q", nudge)
	}
}

// TestRunRejectsWrongToolName 调了清单外的名字等同没调，且重问里点名那颗错名字。
func TestRunRejectsWrongToolName(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp("write_file", map[string]any{"path": "a.html"}),
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()}),
	}}
	res := mustRun(t, cli, convertReq())
	if res.Attempts != 2 {
		t.Fatalf("应烧 2 次，实际 %d", res.Attempts)
	}
	nudge := cli.lastMessageWithRole(clientmodel.RoleUser)
	if !strings.Contains(nudge, "write_file") || !strings.Contains(nudge, "清单里没有它") {
		t.Fatalf("重问里应点名那颗错名字：%q", nudge)
	}
}

// TestRunNamesTruncatedArguments 参数不是合法 JSON 且这一次被 max_tokens 截断 ⇒ 单独点名截断。
func TestRunNamesTruncatedArguments(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		rawToolResp(toolSaveTemplate, `{"template":"<!doctype html><h1>{{.Basic.Na`, "length"),
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()}),
	}}
	res := mustRun(t, cli, convertReq())
	if res.Attempts != 2 {
		t.Fatalf("应烧 2 次，实际 %d", res.Attempts)
	}
	feedback := cli.lastToolResult()
	if !strings.Contains(feedback, "max_tokens") || !strings.Contains(feedback, "length") {
		t.Errorf("回灌清单应点名截断（否则模型对着「不是合法 JSON」瞎猜，下一轮还切在同一处）：%q", feedback)
	}
}

// TestRunRejectsCorruptArguments 参数不是合法 JSON、也没被截断 ⇒ 只说「不是合法 JSON」。
func TestRunRejectsCorruptArguments(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		rawToolResp(toolSaveTemplate, `{不是 JSON`, "stop"),
	}}
	_, err := Run(cli, Request{ID: "x", HTML: plainHTML, MaxRepair: 0})
	var ie *ImportError
	if !errors.As(err, &ie) {
		t.Fatalf("应报 *ImportError，实际 %v", err)
	}
	if !strings.Contains(ie.Fatals, "不是合法 JSON") || strings.Contains(ie.Fatals, "max_tokens") {
		t.Fatalf("不合格清单不该提截断：%q", ie.Fatals)
	}
}

// TestRunRejectsMissingData 没交 data ⇒ 点名这一格必交。
func TestRunRejectsMissingData(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate}),
	}}
	_, err := Run(cli, Request{ID: "x", HTML: plainHTML, MaxRepair: 0})
	var ie *ImportError
	if !errors.As(err, &ie) || !strings.Contains(ie.Fatals, "没有交 "+dataField) {
		t.Fatalf("应点名缺 data，实际 %v", err)
	}
}

// TestRunRejectsNonObjectData data 交成正文/数组 ⇒ 点名「必须是一份对象」。
func TestRunRejectsNonObjectData(t *testing.T) {
	for _, v := range []any{"内容都在上面那段正文里", []any{}} {
		cli := &stubChat{replies: []clientmodel.ChatResponse{
			toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": v}),
		}}
		_, err := Run(cli, Request{ID: "x", HTML: plainHTML, MaxRepair: 0})
		var ie *ImportError
		if !errors.As(err, &ie) || !strings.Contains(ie.Fatals, "必须是一份对象") {
			t.Fatalf("data=%#v 应点名必须是对象，实际 %v", v, err)
		}
	}
}

// TestRunAcceptsStringifiedDataObject 模型把整份数据塞成 JSON 字符串是常见写法：解一遍收下，别白重问。
//
// 这条钉的是 jsonx.ToObject 对字符串会再解析一次这一手。把它改成严格拒收的话，
// 一份本来合格的数据会被打成「必须是一份对象」，模型下一轮多半还是这么交。
func TestRunAcceptsStringifiedDataObject(t *testing.T) {
	raw, err := json.Marshal(goodData())
	if err != nil {
		t.Fatal(err)
	}
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": string(raw)}),
	}}
	res := mustRun(t, cli, convertReq())
	if !strings.Contains(string(res.Data), tplName) {
		t.Errorf("字符串里的 JSON 应被解开收下，实际 %s", res.Data)
	}
}

// TestRunRejectsMissingTemplate 交了 data 没交模板（convert 档）⇒ 点名模板必交。
func TestRunRejectsMissingTemplate(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"data": goodData()}),
	}}
	_, err := Run(cli, Request{ID: "x", HTML: plainHTML, MaxRepair: 0})
	var ie *ImportError
	if !errors.As(err, &ie) || !strings.Contains(ie.Fatals, "没有交 "+templateField) {
		t.Fatalf("应点名缺模板，实际 %v", err)
	}
}

// TestRunPropagatesNotes 数据形状歪但已自动扶正（电话写成数字）⇒ 收下，并把扶正位置如实带出来。
func TestRunPropagatesNotes(t *testing.T) {
	d := goodData()
	d["basic"] = map[string]any{"name": tplName, "phone": 13800000000}
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": d}),
	}}
	res := mustRun(t, cli, convertReq())
	if len(res.Notes) == 0 {
		t.Fatal("应带出扶正记录")
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "phone") {
		t.Errorf("扶正记录应点名 phone：%v", res.Notes)
	}
	// 扶正后的那份字节才是落盘的（数字已被收成字符串）。
	if !strings.Contains(string(res.Data), `"13800000000"`) {
		t.Errorf("落盘的数据应是扶正后的那份：%s", res.Data)
	}
}

// TestRunKeepsLongDigitsVerbatim 超出 float64 精确整数区间的数字（18 位那种）必须按原文留下。
//
// 这一条与上一条分开写，因为上一条量不到：11 位电话在 float64 里是精确的，而且 Go 的 JSON 编码器
// 对 1e21 以下的数用的是定点格式，绕一圈 float64 回来的字节与原文一模一样——「按原文解」有没有生效
// 在那一格上是看不出来的。身份证 / 长学号那一类才分得出：绕一遍会把末几位改掉，
// 落在简历上就是一串看着没错、核一遍就错的号码，而且没有任何回执。
func TestRunKeepsLongDigitsVerbatim(t *testing.T) {
	const longDigits = "110101199001011234"
	d := goodData()
	d["basic"] = map[string]any{"name": tplName, "phone": json.Number(longDigits)}
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": d}),
	}}
	res := mustRun(t, cli, convertReq())
	if !strings.Contains(string(res.Data), `"`+longDigits+`"`) {
		t.Errorf("那串 18 位号码被改写了（多半是过了一遍 float64）：%s", res.Data)
	}
}

// ───────────────────────────────────────────────────────── 6. 入参与模型故障

// TestRunGuardsInput 三条入参闸：没有客户端、空文档、超大文档。
func TestRunGuardsInput(t *testing.T) {
	if _, err := Run(nil, convertReq()); err == nil ||
		!strings.Contains(err.Error(), "模型客户端") {
		t.Errorf("没有客户端应报死，实际 %v", err)
	}
	cli := &stubChat{}
	if _, err := Run(cli, Request{ID: "x", HTML: "   "}); err == nil ||
		!strings.Contains(err.Error(), "空的") {
		t.Errorf("空文档应报死，实际 %v", err)
	}
	if cli.calls() != 0 {
		t.Errorf("入参不合格时不该调用模型，实际 %d 次", cli.calls())
	}
	// 超大文档：报死并点名 KB 与根因（多半是内联了 base64 图片），
	// 否则失败形状是「输出被截断」，用户读不出是文档太大。
	big := strings.Repeat("a", MaxHTMLBytes+1)
	_, err := Run(cli, Request{ID: "x", HTML: big})
	if err == nil || !strings.Contains(err.Error(), "KB") || !strings.Contains(err.Error(), "base64") {
		t.Fatalf("超大文档应报死并点名体量与根因，实际 %v", err)
	}
	if cli.calls() != 0 {
		t.Errorf("超大文档不该送进模型，实际 %d 次", cli.calls())
	}
}

// TestRunPropagatesChatError 模型调用失败 ⇒ 原样报死（口径 4：不回落存原文），并点名第几次。
func TestRunPropagatesChatError(t *testing.T) {
	cli := &stubChat{err: errors.New("connection refused")}
	_, err := Run(cli, convertReq())
	if err == nil {
		t.Fatal("模型不可用应报死")
	}
	if !strings.Contains(err.Error(), "connection refused") || !strings.Contains(err.Error(), "第 1 次") {
		t.Fatalf("报错应带上模型那边的原因与轮次：%v", err)
	}
	if cli.calls() != 1 {
		t.Errorf("模型调用失败不该重试（重试只是把同一条错误再烧一遍），实际 %d 次", cli.calls())
	}
}

// TestRunDefaultID 没给 id 时用缺省名：它出现在模板解析/渲染的报错里，空着会剩一条读不出的错。
func TestRunDefaultID(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": brokenTemplate, "data": goodData()}),
	}}
	_, err := Run(cli, Request{HTML: plainHTML, MaxRepair: 0})
	var ie *ImportError
	if !errors.As(err, &ie) {
		t.Fatalf("语法坏的那一份应当被退回，实际 %v", err)
	}
	if !strings.Contains(ie.Fatals, "resume-template") {
		t.Errorf("报错里的模板名应是缺省那个：%q", ie.Fatals)
	}
}

// TestRunPassesMaxTokens MaxTokens>0 时照入参下发（0 表示交给服务端缺省，不许乱填）。
func TestRunPassesMaxTokens(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()}),
	}}
	r := convertReq()
	r.MaxTokens = 8000
	mustRun(t, cli, r)
	if cli.last().MaxTokens != 8000 {
		t.Errorf("MaxTokens 应照入参下发，实际 %d", cli.last().MaxTokens)
	}
	cli2 := &stubChat{replies: cli.replies}
	mustRun(t, cli2, convertReq())
	if cli2.last().MaxTokens != 0 {
		t.Errorf("没给 MaxTokens 时应留 0（由服务端缺省），实际 %d", cli2.last().MaxTokens)
	}
}

// ───────────────────────────────────────────────────────── 7. 提示词自身

// TestSystemPromptHasNoFixedSectionList 提示词里**不许再有任何一份固定栏目清单**
// （2026-10-25 用户裁定：「基本信息 / 教育经历 / 工作经历 / 项目 / 证书 这种信息默认从文档结构中抽取，
// 不要写死，现在是泛化成模板 schema，不是死的」）。
//
// 这一条是负判据，而且要整族点名：旧形状是从 render 反射三样塞进系统提示词
// （SchemaHelp 那份 JSON 骨架、BuiltinSections 那 10 枚顶层键、TemplateRoots 那批 Go 字段名）。
// 留一份清单在提示词里，模型就照清单编内容——上传一份接口文档它会凑出「工作经历」。
func TestSystemPromptHasNoFixedSectionList(t *testing.T) {
	// 说明书与上传原文都传空串：这一趟只验「清单有没有长回来」，不受 plainHTML 里那些类名干扰。
	sys := SystemPrompt(ModeConvert, "", "")
	if strings.Contains(sys, render.SchemaHelp()) {
		t.Error("系统提示词里还有 render.SchemaHelp() 那份反射骨架")
	}
	for _, key := range render.BuiltinSections() {
		if strings.Contains(sys, key) {
			t.Errorf("系统提示词里还点名了简历契约的顶层键 %q（那一族清单没删干净）", key)
		}
	}
	for _, root := range render.TemplateRoots() {
		if strings.Contains(sys, root) {
			t.Errorf("系统提示词里还点名了简历契约的模板根名 %q", root)
		}
	}
	if !strings.Contains(sys, toolSaveTemplate) {
		t.Error("系统提示词没点名要调的那颗工具")
	}
	// 模板档那颗工具名不同，提示词要跟着换（说错名字＝模型调了也没人收）。
	if !strings.Contains(SystemPrompt(ModeTemplate, "", ""), toolSaveData) {
		t.Error("模板档的系统提示词应点名 " + toolSaveData)
	}
}

// TestSystemPromptSpecIsUserOverridable 说明书那一格：改了就发他那一份，整格清空回落缺省。
//
// 页面上那一格是「默认显示 + 可手动修改」（用户裁定），所以这两态都得有牙：
// 回落缺省的理由见 prompt.go 的 specText——里面那几条各挡一种静默失败，整格清空多半是误操作。
func TestSystemPromptSpecIsUserOverridable(t *testing.T) {
	const edited = "【这一份由用户改写】只要两条：栏目照文档抽、值都写成文本。"
	got := SystemPrompt(ModeConvert, edited, "<h1>x</h1>")
	if !strings.Contains(got, edited) {
		t.Error("用户改写的那一份没进系统提示词")
	}
	if strings.Contains(got, DefaultSpec()) {
		t.Error("用户已经改过说明书，缺省那一份还在同时下发（两份规矩＝模型不知道听谁的）")
	}
	for _, blank := range []string{"", "   ", "\n\t "} {
		if !strings.Contains(SystemPrompt(ModeConvert, blank, "<h1>x</h1>"), DefaultSpec()) {
			t.Errorf("说明书传 %q 时应回落缺省那一份", blank)
		}
	}
}

// TestSystemPromptFormatSampleComesFromUpload 版式参照那一节装的是**上传那份自己**的字节。
//
// 2026-10-25 用户裁定把出厂范例（库根那一份 classic.html）整节换掉：范例越具体，模型越会抄范例
// 而不是抄用户上传的那份。这里两头都验——出厂那份不许再出现，上传那份必须出现。
// 与「读的是盘上那一份」旧口径的区别：现在提示词根本不读库，读的是这一趟的入参。
func TestSystemPromptFormatSampleComesFromUpload(t *testing.T) {
	dir := t.TempDir()
	if _, err := render.ReleaseBuiltinTemplates(dir); err != nil {
		t.Fatalf("释放出厂模板失败：%v", err)
	}
	classic, err := render.BuiltinBytes(dir, "classic")
	if err != nil {
		t.Fatalf("读盘上的「经典」失败：%v", err)
	}
	const uploaded = `<!doctype html><html><body><h1>智能看护系统开放接口</h1></body></html>`
	sys := SystemPrompt(ModeConvert, "", uploaded)
	if strings.Contains(sys, string(classic)) {
		t.Error("系统提示词里还装着出厂范例 classic（那一节该整段换成上传那份）")
	}
	if !strings.Contains(sys, uploaded) {
		t.Error("系统提示词里没有上传那份的原文")
	}
	// 模板档不发这一节：那一档的模板原样保留，没有版式要照抄的东西，再贴一遍只是白烧 token。
	if strings.Contains(SystemPrompt(ModeTemplate, "", uploaded), "版式参照") {
		t.Error("模板档不该有版式参照那一节")
	}
	// 改模板那一趟同源：吃的是在用的那一份模板，也不是出厂件。
	rev := ReviseSystemPrompt(uploaded)
	if !strings.Contains(rev, uploaded) || strings.Contains(rev, string(classic)) {
		t.Error("改模板那趟的版式参照没换成在用的那一份")
	}
}

// TestSystemPromptFormatSampleTruncatesCleanly 超长上传件那一大截的截断形状。
//
// 截断本身不是判据，**截在哪**才是：按字节砍会切出一条残标签或半个汉字，
// 模型会把那半截残字节当成「文档本身坏了」（表现为整理出一份缺后半段的模板，且没有回执）。
func TestSystemPromptFormatSampleTruncatesCleanly(t *testing.T) {
	long := "<style>" + strings.Repeat("a", specExcerptBytes) + "</style><h1>HEAD-MUST-NOT-APPEAR</h1>"
	sys := SystemPrompt(ModeConvert, "", long)
	if strings.Contains(sys, "HEAD-MUST-NOT-APPEAR") {
		t.Error("超长上传件没截断：整份原文被第二次塞进提示词")
	}
	if !strings.Contains(sys, "只截到开头") {
		t.Error("截断处没点名「整份在最后」——模型会以为文档就这么长，把后面的栏目当成文档里没有")
	}
	// 全汉字那一路：6000 字节必然落在一个三字节汉字的中间，退到完整字符边界是唯一出路。
	cn := strings.Repeat("床", specExcerptBytes*2)
	if got := SystemPrompt(ModeConvert, "", cn); !utf8.ValidString(got) {
		t.Error("截断砍断了汉字：提示词里留下了非法 UTF-8")
	}
}

// TestUserPromptPlacesHintAndHTML 用户消息的三段都在，且原文在最后。
func TestUserPromptPlacesHintAndHTML(t *testing.T) {
	got := UserPrompt(ModeConvert, "  双栏  ", "<p>x</p>", "")
	if !strings.Contains(got, "双栏") {
		t.Error("没有带上用户的提示词")
	}
	if idx := strings.Index(got, "<p>x</p>"); idx < 0 || idx < strings.Index(got, "双栏") {
		t.Error("上传的原文应排在用户提示词之后")
	}
	if !strings.Contains(UserPrompt(ModeConvert, "  ", "<p>x</p>", ""), "没写") {
		t.Error("提示词为空时应说破「没写」，别留一个空标题给模型猜")
	}
	// 修语法档要把解析错误原文贴进去。
	if !strings.Contains(UserPrompt(ModeRepair, "", "<p>x</p>", "模板语法错误：unclosed"), "unclosed") {
		t.Error("修语法档没把解析错误贴进提示词")
	}
}

// TestParseErrOfOnlyForRepair 解析错误只在修语法档贴（其余档贴了会误导模型去改本来能用的模板）。
func TestParseErrOfOnlyForRepair(t *testing.T) {
	if got := parseErrOf(brokenTemplate, ModeRepair); !strings.Contains(got, "模板语法错误") {
		t.Errorf("修语法档应给出解析错误，实际 %q", got)
	}
	if got := parseErrOf(brokenTemplate, ModeConvert); got != "" {
		t.Errorf("成品文档档不该带解析错误，实际 %q", got)
	}
	if got := parseErrOf(goodTemplate, ModeTemplate); got != "" {
		t.Errorf("模板档不该带解析错误，实际 %q", got)
	}
}

// TestToolSpecsOneToolOnly 三档都只下发一颗工具（清单里多一颗，「强制调用」就变成「二选一」）。
func TestToolSpecsOneToolOnly(t *testing.T) {
	for _, m := range []Mode{ModeConvert, ModeTemplate, ModeRepair} {
		specs := ToolSpecs(m)
		if len(specs) != 1 {
			t.Fatalf("%s 档应只有一颗工具，实际 %d", m, len(specs))
		}
		if ToolName(m) == "" {
			t.Fatalf("%s 档的工具名是空的", m)
		}
	}
}
