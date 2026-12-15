package handler

// Function Graph 生成出口的单测。这里不连真模型，钉的是三件「静默出错」的形状：
//   ① modelConfigs 未装配时回 200 + ok=false + cause（前端据此走启发式，不能抛异常砸画布）；
//   ② 缺 description 直接 400；
//   ③ normalizeFgraphFunction 只留四样字段、丢掉空壳步骤/参数、steps 为空则整份作废。

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

func fgCtx(body string) (*services.Ctx, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/ai/fgraph/generate", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return services.NewCtx(rec, r, "/api/ai/fgraph/generate", nil), rec
}

func fgData(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var env struct {
		OK   bool           `json:"ok"`
		Data map[string]any `json:"data"`
		Code string         `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("回包不是 JSON：%v；原文=%s", err, rec.Body.String())
	}
	if !env.OK {
		t.Fatalf("请求失败：%s / %v", env.Code, rec.Body.String())
	}
	return env.Data
}

func TestFGraphGenerateDegradesWhenModelConfigsMissing(t *testing.T) {
	h := &FunctionGraphHandler{} // modelConfigs / config 全 nil，与 route_table_test 的降级装配同形
	c, rec := fgCtx(`{"description":"输入城市查天气","toolNames":["echo"]}`)
	if err := h.generate(c); err != nil {
		t.Fatalf("generate 不该返回 error：%v", err)
	}
	d := fgData(t, rec)
	if d["ok"] != false {
		t.Errorf("未装配时 ok 应为 false，实际 %v", d["ok"])
	}
	cause, _ := d["cause"].(string)
	if !strings.Contains(cause, "模型配置值表未装配") {
		t.Errorf("降级病因没带给页面：%q", cause)
	}
	if _, has := d["latencyMs"]; !has {
		t.Error("降级回包缺 latencyMs：页面那一格会显示 undefined")
	}
}

func TestFGraphGenerateRequiresDescription(t *testing.T) {
	h := &FunctionGraphHandler{}
	c, rec := fgCtx(`{"description":"   "}`)
	if err := h.generate(c); err != nil {
		t.Fatalf("generate 不该返回 error：%v", err)
	}
	if rec.Code != 400 {
		t.Errorf("空描述应回 400，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func TestFGraphNormalizeKeepsOnlyFourFields(t *testing.T) {
	raw := jsonx.NewObject().
		Put("name", "fetch_weather").
		Put("description", "查天气").
		Put("thoughts", "不该进画布的推理").
		Put("parameters", jsonx.Array{
			jsonx.NewObject().Put("name", "city").Put("type", "string").Put("required", true),
			jsonx.NewObject().Put("type", "string"), // 无 name，应被丢掉
		}).
		Put("steps", jsonx.Array{
			jsonx.NewObject().Put("tool", "echo").Put("args", jsonx.NewObject().Put("text", "${input.city}")),
			jsonx.NewObject().Put("tool", "  ").Put("args", jsonx.NewObject()), // 空工具名，应被丢掉
		})
	fn := normalizeFgraphFunction(raw, "兜底描述")
	if fn == nil {
		t.Fatal("合法定义被判作废")
	}
	if _, has := fn["thoughts"]; has {
		t.Error("推理字段混进了函数定义：jsonflow 最小生成集的口径被破坏")
	}
	if fn.Str("name") != "fetch_weather" || fn.Str("description") != "查天气" {
		t.Errorf("name/description 丢失：%s", fn.JSON())
	}
	if fn.Arr("parameters").Size() != 1 || fn.Arr("steps").Size() != 1 {
		t.Errorf("空壳参数/步骤没被剔干净：parameters=%d steps=%d", fn.Arr("parameters").Size(), fn.Arr("steps").Size())
	}
	step := fn.Arr("steps").Obj(0)
	if step.Str("tool") != "echo" || step.Obj("args").Str("text") != "${input.city}" {
		t.Errorf("步骤内容丢失：%s", step.JSON())
	}
}

func TestFGraphNormalizeRejectsEmptyShells(t *testing.T) {
	for _, raw := range []jsonx.Object{
		jsonx.NewObject().Put("description", "缺 name").Put("steps", jsonx.Array{jsonx.NewObject().Put("tool", "echo")}),
		jsonx.NewObject().Put("name", "no_steps").Put("steps", jsonx.Array{}),
		jsonx.NewObject().Put("name", "bad_steps").Put("steps", jsonx.Array{jsonx.NewObject().Put("args", jsonx.NewObject())}),
		nil,
	} {
		if got := normalizeFgraphFunction(raw, "x"); got != nil {
			t.Errorf("空壳定义应该作废，却收下了：%s", got.JSON())
		}
	}
	// description 缺失时要用兜底，不能留空字符串让画布显示一列空白
	fn := normalizeFgraphFunction(jsonx.NewObject().Put("name", "run_task").
		Put("steps", jsonx.Array{jsonx.NewObject().Put("tool", "echo")}), "用户原始描述")
	if fn.Str("description") != "用户原始描述" {
		t.Errorf("description 没走兜底：%q", fn.Str("description"))
	}
}

func TestFGraphToolSpecForcesFunctionCalling(t *testing.T) {
	spec := fgraphToolSpec()
	fn := spec.Obj("function")
	if spec.Str("type") != "function" || fn.Str("name") != fgraphToolName {
		t.Errorf("工具声明形状不对：%s", spec.JSON())
	}
	props := fn.Obj("parameters").Obj("properties")
	for _, k := range []string{"name", "description", "parameters", "steps"} {
		if _, has := props[k]; !has {
			t.Errorf("schema 少字段 %s", k)
		}
	}
	prompt := fgraphPrompt("查天气", jsonx.Array{"echo", "string_upper"})
	if !strings.Contains(prompt, "查天气") || !strings.Contains(prompt, "- echo") || !strings.Contains(prompt, fgraphToolName) {
		t.Errorf("提示词没带上可用工具与创建工具名：%s", prompt)
	}
}

// fgFakeChatter 只实现 Chat：真机那次「模型端点不可达 → 请求挂 600s → 前端永远
// 停在正在调用模型」就是靠这一层硬超时收口的。
type fgFakeChatter struct {
	delay time.Duration
	resp  *model.ChatResponse
	err   error
}

func (f fgFakeChatter) Chat(_ *model.ChatRequest) (*model.ChatResponse, error) {
	time.Sleep(f.delay)
	return f.resp, f.err
}

func TestFGraphChatWithinReturnsRealResponse(t *testing.T) {
	want := &model.ChatResponse{}
	got, err := fgraphChatWithin(fgFakeChatter{resp: want}, &model.ChatRequest{}, time.Second)
	if err != nil || got != want {
		t.Errorf("正常一轮不该被超时改写：resp=%p err=%v", got, err)
	}
}

func TestFGraphChatWithinTimesOutOnUnreachableModel(t *testing.T) {
	start := time.Now()
	got, err := fgraphChatWithin(fgFakeChatter{delay: 300 * time.Millisecond}, &model.ChatRequest{}, 20*time.Millisecond)
	if err == nil {
		t.Fatal("模型挂住时必须返回错误，否则前端会一直等")
	}
	if got != nil {
		t.Error("超时不该交出半截响应")
	}
	if !strings.Contains(err.Error(), "模型响应超时") || !strings.Contains(err.Error(), "20ms") {
		t.Errorf("超时病因要能直接给页面看：%q", err.Error())
	}
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Errorf("硬超时没生效，等了 %v（应约 20ms）", elapsed)
	}
}

func TestFGraphGenerateGoesThroughChatTimeout(t *testing.T) {
	// 静态钉：generate 里那次 Chat 必须走带预算的包装，别被改回裸调用。
	body, err := os.ReadFile("function_graph_handler.go")
	if err != nil {
		t.Fatalf("读不到 handler 源码：%v", err)
	}
	src := string(body)
	if !strings.Contains(src, "fgraphChatWithin(client, req, fgraphChatBudget)") {
		t.Error("generate 绕过了硬超时：模型不可达时前端会永久停在「正在调用模型…」")
	}
	if strings.Contains(src, "resp, chatErr := client.Chat(req)") {
		t.Error("generate 里还有裸 Chat 调用")
	}
}

// ─────────────────────────── LLM 节点出口 ───────────────────────────

func TestFGraphLLMRequiresPrompt(t *testing.T) {
	h := &FunctionGraphHandler{}
	c, rec := fgCtx(`{"system":"你是分析师","prompt":"   "}`)
	if err := h.llm(c); err != nil {
		t.Fatalf("llm 不该返回 error：%v", err)
	}
	if rec.Code != 400 {
		t.Errorf("提示词为空应回 400，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func TestFGraphLLMDegradesWhenModelConfigsMissing(t *testing.T) {
	h := &FunctionGraphHandler{}
	c, rec := fgCtx(`{"system":"你是分析师","prompt":"请总结：${upstream}"}`)
	if err := h.llm(c); err != nil {
		t.Fatalf("llm 不该返回 error：%v", err)
	}
	d := fgData(t, rec)
	if d["ok"] != false {
		t.Errorf("未装配时 ok 应为 false，实际 %v", d["ok"])
	}
	cause, _ := d["cause"].(string)
	if !strings.Contains(cause, "模型配置值表未装配") {
		t.Errorf("降级病因没带给页面：%q", cause)
	}
	if _, has := d["latencyMs"]; !has {
		t.Error("降级回包缺 latencyMs")
	}
}

func TestFGraphLLMRejectsOversizedPrompt(t *testing.T) {
	h := &FunctionGraphHandler{}
	body := `{"prompt":"` + strings.Repeat("x", fgraphLLMMaxPromptBytes+1) + `"}`
	c, rec := fgCtx(body)
	if err := h.llm(c); err != nil {
		t.Fatalf("llm 不该返回 error：%v", err)
	}
	if rec.Code != 400 {
		t.Errorf("超长提示词应回 400，实际 %d", rec.Code)
	}
}

func TestFGraphLLMRequestPlacesSystemBeforePrompt(t *testing.T) {
	mc := cfg.ModelConfig{Model: "demo-1", Temperature: 0.7, MaxTokens: 2048}
	req := fgraphLLMRequest("你是分析师", "上游产出：ABC", mc, nil, 0)
	if len(req.Messages) != 2 || req.Messages[0].Role != model.RoleSystem || req.Messages[1].Role != model.RoleUser {
		t.Fatalf("消息顺序应是 system → user：%+v", req.Messages)
	}
	if req.Messages[0].Content != "你是分析师" || req.Messages[1].Content != "上游产出：ABC" {
		t.Errorf("系统角色 / 提示词内容被改写：%+v", req.Messages)
	}
	if req.Tools != nil || req.ToolChoice != "" {
		t.Error("LLM 节点不该带 function calling 的工具声明：模型只回 tool_calls 时正文会是空的")
	}
	if req.Temperature != 0.7 || req.MaxTokens != 2048 || req.Model != "demo-1" {
		t.Errorf("未指定时没回落模型配置：%+v", req)
	}
	temp := 0.2
	over := fgraphLLMRequest("", "只要回答", mc, &temp, 512)
	if len(over.Messages) != 1 || over.Messages[0].Role != model.RoleUser {
		t.Errorf("系统角色留空时不该多塞一条空 system：%+v", over.Messages)
	}
	if over.Temperature != 0.2 || over.MaxTokens != 512 {
		t.Errorf("节点级温度 / max_tokens 没生效：%+v", over)
	}
	bad := 9.0
	clamped := fgraphLLMRequest("角色", "提示", mc, &bad, -1)
	if clamped.Temperature != 0.7 || clamped.MaxTokens != 2048 {
		t.Errorf("越界温度 / 非正 max_tokens 应回落模型配置：%+v", clamped)
	}
}

func TestFGraphLLMChatGoesThroughTimeout(t *testing.T) {
	body, err := os.ReadFile("function_graph_handler.go")
	if err != nil {
		t.Fatalf("读不到 handler 源码：%v", err)
	}
	src := string(body)
	re := regexp.MustCompile(`(?s)func \(h \*FunctionGraphHandler\) llm\(.*?\n\}`)
	fn := re.FindString(src)
	if fn == "" {
		t.Fatal("找不到 llm handler 函数体")
	}
	if !strings.Contains(fn, "fgraphChatWithin(client, req, fgraphChatBudget)") {
		t.Error("LLM 节点绕过了 20s 硬超时：模型不可达时这一格会永远转圈")
	}
	if strings.Contains(fn, "client.Chat(req)") {
		t.Error("LLM 节点里还有裸 Chat 调用")
	}
}
