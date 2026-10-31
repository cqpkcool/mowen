package impl

// 本文件盯的是「请求侧声明的并行性」与「执行侧真实的并行性」必须同源。
//
// 病形状：OpenAI 兼容协议把 parallel_tool_calls 的缺省定成**允许并行**，而本仓的执行侧
// （DefaultAgent.handleToolCalls 那个 for range toolCalls）是逐条串行、每条跑完才回喂一次结果。
// 于是模型以为「这组调用同时在发生」，把「先看再点」写成同一轮里的两枚调用，实际执行时
// 后一枚看到的是前一枚动作**之前**的画面——桌面那一路（移动→点击、截图→判坐标）正是这个形状。
// 修法只有一条：把真实形状告诉模型。所以这里钉的是「带工具的请求必须带上那一句」。

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// toolSpecForTest 拼一枚 OpenAI tools 数组条目（只要名字，形状照 BaseTool.Spec）。
func toolSpecForTest(name string) jsonx.Object {
	fn := jsonx.NewObject().Put("name", name).Put("description", "d").
		Put("parameters", jsonx.NewObject().Put("type", "object"))
	return jsonx.NewObject().Put("type", "function").Put("function", fn)
}

// TestSerialToolExecutionIsDeclared 带工具 ⇒ 序列化必须发 parallel_tool_calls=false。
//
// 三形各杀一种退化：
//   - 置了位却没工具 ⇒ 不许发（无工具的请求带上它，严格的端点当成无效参数，整轮 400）。
//   - 有工具没置位 ⇒ 不许发（这是「协议缺省＝允许并行」那一支，本仓现在不走）。
//   - 两样都齐 ⇒ 必须发，且值必须是 false（写成 true 等于把开关拨回病态）。
func TestSerialToolExecutionIsDeclared(t *testing.T) {
	tools := jsonx.NewArray()
	tools.Add(toolSpecForTest("desktop_click"))

	cases := []struct {
		tag    string
		tools  jsonx.Array
		serial bool
		want   string // 期望 body 里出现的片段；空串＝期望整个键都不出现
	}{
		{"声明串行 + 带工具", tools, true, `"parallel_tool_calls":false`},
		{"没声明 + 带工具", tools, false, ""},
		{"声明串行 + 无工具", nil, true, ""},
	}
	for _, c := range cases {
		r := model.ChatRequest{Model: "m", Messages: []model.ChatMessage{model.UserMessage("问")},
			Tools: c.tools, SerialToolExecution: c.serial}
		body := r.ToJSON().JSON()
		if c.want == "" {
			if strings.Contains(body, "parallel_tool_calls") {
				t.Errorf("%s：不该发这个键，实际 body=%s", c.tag, body)
			}
			continue
		}
		if !strings.Contains(body, c.want) {
			t.Errorf("%s：应发 %s，实际 body=%s", c.tag, c.want, body)
		}
	}
}

// TestSerialToolExecutionValueIsBoolFalse 钉的是「发出去的那个值是布尔 false」，不是字符串 "false"。
//
// 上一格只做了子串包含：`"parallel_tool_calls":"false"` 也能过，而服务端会把非布尔值判成
// 参数类型错（或在宽松端把字符串 "false" 当真值，方向正好反了）。所以这一格解成 JSON 现量类型。
func TestSerialToolExecutionValueIsBoolFalse(t *testing.T) {
	tools := jsonx.NewArray()
	tools.Add(toolSpecForTest("desktop_move"))
	var parsed map[string]any
	if err := json.Unmarshal([]byte(model.ChatRequest{Tools: tools, SerialToolExecution: true}.ToJSON().JSON()), &parsed); err != nil {
		t.Fatalf("请求体不是合法 JSON：%v", err)
	}
	v, ok := parsed["parallel_tool_calls"]
	if !ok {
		t.Fatal("带工具且声明串行的请求里没有 parallel_tool_calls 键")
	}
	if b, isBool := v.(bool); !isBool || b {
		t.Fatalf("值应是布尔 false，实际 %T=%v", v, v)
	}
}

// TestSerialFlagSurvivesRealHTTPPost 端到端出站：真的落到 HTTP body 上，不只是对象里。
//
// 前面几格读的是 ToJSON 的产物；这一格起 httptest 替身**读回出站 body**，
// 打穿中间任何一层「重新拼请求」的改写（如归一化钩子把字段抹掉）。
func TestSerialFlagSurvivesRealHTTPPost(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	c := NewOpenAiCompatClient(config.ModelConfig{Provider: "openai", BaseURL: srv.URL, Model: "m"})
	tools := jsonx.NewArray()
	tools.Add(toolSpecForTest("desktop_click"))
	if _, err := c.Chat(&model.ChatRequest{Messages: []model.ChatMessage{model.UserMessage("问")},
		Tools: tools, SerialToolExecution: true}); err != nil {
		t.Fatalf("调用失败：%v", err)
	}
	if !strings.Contains(got, `"parallel_tool_calls":false`) {
		t.Errorf("出站 body 里没有那句声明（模型仍按「允许并行」的缺省行事）：%s", snippet(got))
	}
}
