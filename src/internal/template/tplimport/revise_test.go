package tplimport

// 「按提示词改模板」那一趟的用例（2026-10-24 新增，改模板页签那一颗「按提示词改」的后端）。
//
// 与 import_test.go 同一套夹具（stubChat 按剧本回话），只验三件与导入那趟**不同**的事：
//   1. 产出的模板是模型交的那一版，且**不收数据**（那一趟不该顺手改配套数据）；
//   2. 原模板语法解析不过时不报死，把那条错误贴进提示词让它顺手修好；
//   3. 改完的那一份要拿现有配套数据真渲一遍（语法合法但渲不出来＝面板上一个空页面）。

import (
	"errors"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
)

// darkTemplate 改完的那一份（演模型交上来的合格产出：比原模板多一条样式，字段引用一个没动）。
const darkTemplate = "<!doctype html><html><head><style>@page{size:A4;margin:0}" +
	".side{background:#222}</style></head><body><h1>{{.Basic.Name}}</h1>" +
	"<p>{{.Basic.Title}}</p></body></html>"

// reviseReq 一份改模板的入参（各测试按需覆盖字段）。
func reviseReq() ReviseRequest {
	return ReviseRequest{
		ID:     "我的模板",
		HTML:   goodTemplate,
		Prompt: "左侧栏改成深色",
		Data:   "{}",
		Model:  "fake-tpl",
	}
}

// mustRevise 跑一次并断言成功；失败当场 Fatalf（把 error 原文带上）。
func mustRevise(t *testing.T, cli *stubChat, req ReviseRequest) ReviseResult {
	t.Helper()
	res, err := Revise(cli, req)
	if err != nil {
		t.Fatalf("Revise 不该失败：%v", err)
	}
	return res
}

// TestReviseHappyPath 首轮即合格：产出、轮数、引用清单，以及那颗工具只收 template 一枚参数。
func TestReviseHappyPath(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolReviseTemplate, map[string]any{"template": darkTemplate}),
	}}
	res := mustRevise(t, cli, reviseReq())

	if res.Template != darkTemplate {
		t.Errorf("改完的模板应是模型交上来的那一份，实际 %q", res.Template)
	}
	if res.Attempts != 1 {
		t.Errorf("首轮即合格应只烧 1 次，实际 %d", res.Attempts)
	}
	if joined := strings.Join(res.Refs, ","); !strings.Contains(joined, "Basic") {
		t.Errorf("引用清单应含 Basic，实际 %v", res.Refs)
	}

	req := cli.last()
	if req.ToolChoice != "required" {
		t.Errorf("ToolChoice 应为 required，实际 %q", req.ToolChoice)
	}
	fn := toolSpecOf(t, req)
	if fn["name"] != toolReviseTemplate {
		t.Errorf("工具名应为 %s，实际 %v", toolReviseTemplate, fn["name"])
	}
	p := paramsOf(t, fn)
	props := p.Obj("properties")
	if props == nil || !props.Has(templateField) {
		t.Errorf("这颗工具必须有 %s 这一格：%v", templateField, props)
	}
	// 不收 data 是这一趟的口径：改模板不该顺手改写配套数据。
	if props.Has(dataField) {
		t.Errorf("这颗工具不许收 %s（改配色不该把简历里的经历也换掉）：%v", dataField, props)
	}
	required := p.Arr("required")
	if len(required) != 1 || required.Str(0) != templateField {
		t.Errorf("required 应只有 [%s]，实际 %v", templateField, required)
	}
	// 用户的那句要求与原模板都要进提示词。
	if !cli.hasMessage("左侧栏改成深色") {
		t.Error("提示词里没有用户那句要求：模型不知道要改成什么样")
	}
	if !cli.hasMessage("{{.Basic.Name}}") {
		t.Error("提示词里没有原模板：模型无从照着改")
	}
}

// TestReviseKeepsSyntaxErrorInPrompt 原模板语法解析不过时**不报死**：把那条错误贴进提示词，
// 让模型在改动的同时把语法修好（改不动的那一份正是「改」的合理对象）。
func TestReviseKeepsSyntaxErrorInPrompt(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolReviseTemplate, map[string]any{"template": goodTemplate}),
	}}
	req := reviseReq()
	req.HTML = brokenTemplate
	mustRevise(t, cli, req)

	if !cli.hasMessage("语法解析不过") {
		t.Error("原模板解析不过时提示词里没有那一条：模型不知道要顺手修语法")
	}
	// 点名的是 render.ParseTemplate 给的那一条（「模板语法错误（…）」那一句），
	// 不是笼统一句「语法解析不过」——模型对着笼统那句的反应通常是把整份重写一遍。
	if !strings.Contains(cli.messageAt(1).Content, "模板语法错误") {
		t.Errorf("提示词里没有点名那条语法错，实际：%s", cli.messageAt(1).Content)
	}
}

// TestReviseRejectsNonTemplate 改完的那一份退化成成品文档（一处字段引用都没有）必须退回重问。
//
// 少了这一道，用户一句「换个配色」换回来的是一整份写死的 HTML：语法完全合法、
// 面板上渲染得好好的，下一轮画布跑起来却是张三那份内容——而账面上没有一处报错。
func TestReviseRejectsNonTemplate(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolReviseTemplate, map[string]any{"template": plainHTML}),
		toolResp(toolReviseTemplate, map[string]any{"template": darkTemplate}),
	}}
	res := mustRevise(t, cli, reviseReq())

	if res.Attempts != 2 {
		t.Errorf("第一份不合格应退回重问（共 2 次），实际 %d", res.Attempts)
	}
	if res.Template != darkTemplate {
		t.Errorf("最终产出应是重问后那一份，实际 %q", res.Template)
	}
	if !strings.Contains(cli.lastToolResult(), "{{.字段}}") {
		t.Errorf("回灌给模型的不合格清单要点名「不许把字段引用换成写死的内容」，实际：%s",
			cli.lastToolResult())
	}
}

// TestReviseRejectsUnparsable 改完语法解析不过 ⇒ 退回重问，且清单里带那条语法错。
func TestReviseRejectsUnparsable(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolReviseTemplate, map[string]any{"template": brokenTemplate}),
		toolResp(toolReviseTemplate, map[string]any{"template": darkTemplate}),
	}}
	res := mustRevise(t, cli, reviseReq())

	if res.Attempts != 2 {
		t.Errorf("解析不过应退回重问（共 2 次），实际 %d", res.Attempts)
	}
	if !strings.Contains(cli.lastToolResult(), "语法") {
		t.Errorf("回灌的清单要带那条语法错，实际：%s", cli.lastToolResult())
	}
}

// TestReviseRendersWithCompanionData 验收最后那道「真渲一遍」用的是**这份模板现有的配套数据**。
//
// 这一道是这一趟独有的：语法合法但渲不出来（例如 {{range}} 套在非列表字段上）的模板
// 落盘之后，面板上选中它就是一个空页面。
func TestReviseRendersWithCompanionData(t *testing.T) {
	// typeBad：语法合法、也引了字段，但往一段文本下面再取一层 ⇒ 渲染时报错。
	//
	// 2026-10-24 通用化之后这里换了构造：原先用的是「把 .Basic.Name 当列表 range」，
	// 而数据侧切到 map 之后**模板引用到、数据里却没有的根名会被补成一枚空对象**
	// （render.RenderBytes 顶部那一句，为的是不让 .Basic 取到 nil 而整份执行中断），
	// 于是 .Basic.Name 落成空串、range 空串是合法的，渲得出来——那一发就成了空放。
	// 「对一段文本再取一层」不受补根影响，仍是要挡的那一种：语法合法但渲不出。
	const typeBad = "<!doctype html><html><body>{{.Basic.Name.First}}" +
		"<h1>{{.Basic.Name}}</h1></body></html>"
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		toolResp(toolReviseTemplate, map[string]any{"template": typeBad}),
		toolResp(toolReviseTemplate, map[string]any{"template": darkTemplate}),
	}}
	res := mustRevise(t, cli, reviseReq())

	if res.Attempts != 2 {
		t.Errorf("渲不过应退回重问（共 2 次），实际 %d", res.Attempts)
	}
	if !strings.Contains(cli.lastToolResult(), "渲染不过") {
		t.Errorf("回灌的清单要点名「渲染不过」，实际：%s", cli.lastToolResult())
	}
}

// TestReviseRequiresSourceAndClient 没有模型客户端、或源码是空的 ⇒ 当场报死（不跑模型）。
func TestReviseRequiresSourceAndClient(t *testing.T) {
	if _, err := Revise(nil, reviseReq()); err == nil {
		t.Error("没有模型客户端时报死：不然「模型没配」会静默变成「改了但没变化」")
	}
	cli := &stubChat{}
	if _, err := Revise(cli, ReviseRequest{ID: "x", Model: "m"}); err == nil {
		t.Error("源码是空的时报死：拿一份空模板去改没有意义")
	}
	if cli.calls() != 0 {
		t.Errorf("不该发请求却发了 %d 次", cli.calls())
	}
}

// TestReviseReportsLastFatals 跑满轮数仍不合规 ⇒ 出 *ReviseError 且带着最后一轮的不合格清单。
func TestReviseReportsLastFatals(t *testing.T) {
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		proseResp("我改好了：把左侧栏改成了深色。"),
	}}
	_, err := Revise(cli, reviseReq())
	var re *ReviseError
	if !errors.As(err, &re) {
		t.Fatalf("跑满轮数应出 *ReviseError，实际 %T %v", err, err)
	}
	if re.Attempts != DefaultMaxRepair+1 {
		t.Errorf("Attempts 应为 %d，实际 %d", DefaultMaxRepair+1, re.Attempts)
	}
	if !strings.Contains(re.Fatals, toolReviseTemplate) {
		t.Errorf("不合格清单要点名「没按要求调用 %s」，实际：%s", toolReviseTemplate, re.Fatals)
	}
	if !strings.Contains(err.Error(), "次仍没得到一份可用的模板") {
		t.Errorf("报错要念清「改了几次仍不合格」，实际：%s", err.Error())
	}
}
