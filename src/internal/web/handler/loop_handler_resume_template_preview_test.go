package handler

// 模板面板「预览」那一枚出口（POST /template-library/preview）的用例（2026-10-26 从
// loop_handler_resume_template_test.go 拆出，同日用户裁定「不进行空数据预览渲染。预览模板原有样式」）。
//
// 这一本盯的三件事：① 回的是模板字节**原样**（占位引用按字面在场，任何数据都不被执行）；
// ② 坏模板（{{ 没配对）当场 400——保存代码那一趟刻意不拦，报错的唯一出口就是这一枚；
// ③ dataUsed 那格回执随示例数据整族退场，不许回来。
// 公用夹具（rtSetup / rtReq / rtUpload / rtUserDir / rtPath / rtAnswerWith 等）仍住在主文件：同包，不复制。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
)

// TestResumeTemplatePreviewRenders 预览内置 classic：回的是**模板原有样式**（模板字节原样），
// 带不带 data 都不执行（2026-10-26 用户裁定「不进行空数据预览渲染。预览模板原有样式」）。
func TestResumeTemplatePreviewRenders(t *testing.T) {
	env := rtSetup(t)
	payload, _ := json.Marshal(map[string]string{
		"template": "classic",
		"data":     `{"basic":{"name":"张三","title":"后端工程师"}}`,
	})
	code, data, msg := rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/preview"),
		bytes.NewReader(payload), "application/json")
	if code != 200 {
		t.Fatalf("preview code=%d message=%q", code, msg)
	}
	html, _ := data["html"].(string)
	// 占位引用必须按字面在场——那才是「模板原有样式」的身份（截图批注 2026-10-26）。
	if !strings.Contains(html, "<html") || !strings.Contains(html, "{{.Basic.Name}}") {
		t.Fatalf("预览没交回模板原有那份（缺 <html 或字面占位引用）：%q", html[:min(120, len(html))])
	}
	// 反向一条：给了 data 也不许执行——数据里的值一旦渲进去，占位符就被换掉，
	// 界面看到的就不再是模板自己那张纸。
	if strings.Contains(html, "张三") {
		t.Fatal("预览把 data 执行进去了：这一枚只该回模板原有样式")
	}
	// dataUsed 那格回执随示例数据整族退场，不许回来。
	if _, ok := data["dataUsed"]; ok {
		t.Fatalf("预览不该再回 dataUsed 这一格：%v", data["dataUsed"])
	}
}

// TestResumeTemplatePreviewKeepsOriginalStyle 预览回模板**原有样式**：不执行、占位引用按字面在场、
// 任何数据里的值都不许出现（带 data 也一样不执行）。没有 dataUsed。
//
// 2026-10-26 用户裁定（截图批注）「预览效果保证与这个一样。不进行空数据预览渲染。预览模板原有样式」：
// 旧形状是按空数据 Execute——`{{if .栏目}}` 整段消失、`{{.占位}}` 抹成空串，界面拿到的是骨架
// 而不是模板自己那张纸。这一格还留着的原因是它顺手量了「模板语法解不解得开」：坏模板当场 400。
func TestResumeTemplatePreviewKeepsOriginalStyle(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}, nil)
	if code, _, msg := rtUpload(t, env, [][2]string{{"原有样式预览.html", rtPlainDoc}}, ""); code != 200 {
		t.Fatalf("上传失败 code=%d message=%q", code, msg)
	}
	code, data, msg := rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/preview"),
		bytes.NewReader([]byte(`{"template":"原有样式预览"}`)), "application/json")
	if code != 200 {
		t.Fatalf("preview code=%d message=%q", code, msg)
	}
	html, _ := data["html"].(string)
	// 模板原有那份：标记串、h1、字面占位引用逐一在场；配套数据里的值一个都不许出现。
	if !strings.Contains(html, "<h1>") || !strings.Contains(html, "RT-AGENT-8842") ||
		!strings.Contains(html, "{{.Basic.Name}}") {
		t.Fatalf("预览没交回模板原有样式：%q", html[:min(160, len(html))])
	}
	if strings.Contains(html, "李四") {
		t.Fatalf("预览被执行了（配套数据里的值出现在回包里）：%q", html[:min(160, len(html))])
	}
	if _, ok := data["dataUsed"]; ok {
		t.Error("示例数据整族撤掉之后不该再有 dataUsed 这一格回执")
	}

	// 反向一条：显式给了 data 也不执行——回包与不带 data 那一趟逐字相同（那一格已经没有读者）。
	payload2, _ := json.Marshal(map[string]string{
		"template": "原有样式预览",
		"data":     `{"basic":{"name":"赵六","title":"测试"},"skillContent":"x","selfEvaluationContent":"y"}`,
	})
	code, data, msg = rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/preview"),
		bytes.NewReader(payload2), "application/json")
	if code != 200 {
		t.Fatalf("带 data 的预览失败 code=%d message=%q", code, msg)
	}
	if html2, _ := data["html"].(string); html2 != html {
		t.Error("带 data 的回包与不带的不同：预览不该再看 data 那一格")
	}
}

// TestResumeTemplatePreviewRejectsBrokenTemplate 模板写坏了（动作没配对）⇒ 预览当场 400。
//
// 保存代码那一趟刻意不拦（改出一版解析不过的模板也该让他存下去，见 saveResumeTemplateSource 的注释），
// 报错的唯一出口就是这一枚预览——这条用例钉住「这一格还在那里验语法」这最后一条价值。
func TestResumeTemplatePreviewRejectsBrokenTemplate(t *testing.T) {
	env := rtSetup(t)
	payload, _ := json.Marshal(map[string]string{
		"template": "坏模板",
		"html":     `<!doctype html><html><body>{{if .Basic.Name}}<h1></body></html>`,
	})
	if code, _, msg := rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/source"),
		bytes.NewReader(payload), "application/json"); code != 200 {
		t.Fatalf("保存坏模板应成功 code=%d message=%q", code, msg)
	}
	code, _, msg := rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/preview"),
		bytes.NewReader([]byte(`{"template":"坏模板"}`)), "application/json")
	if code != http.StatusBadRequest {
		t.Fatalf("坏模板的预览应 400，实际 %d message=%q", code, msg)
	}
	if !strings.Contains(msg, "模板语法错误") {
		t.Errorf("400 的话应点名是语法错，实际 %q", msg)
	}
}
