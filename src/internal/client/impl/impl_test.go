package impl

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ------------------------------------------------------------ 工厂

func TestModelClients_Factory(t *testing.T) {
	// 空配置走默认 openai → 未配置完整应返回错误
	if _, err := Create(config.ModelConfig{}); err == nil {
		t.Fatalf("空配置应返回 MODEL_NOT_CONFIGURED")
	}
	// mock 不校验配置
	mc, err := Create(config.ModelConfig{Provider: "mock"})
	if err != nil {
		t.Fatalf("mock 创建失败: %v", err)
	}
	if mc.Kind() != "mock" {
		t.Fatalf("kind 应为 mock, got=%s", mc.Kind())
	}
	// deepseek 完整配置
	dc, err := Create(config.ModelConfig{Provider: "deepseek", BaseURL: "http://x", Model: "d"})
	if err != nil {
		t.Fatalf("deepseek 创建失败: %v", err)
	}
	if dc.Kind() != "deepseek" {
		t.Fatalf("kind 应为 deepseek, got=%s", dc.Kind())
	}
	// 未知 kind 回落默认 openai（但需配置完整，否则报错）；这里给完整配置
	oc, err := CreateWithKind(config.ModelConfig{BaseURL: "http://x", Model: "m"}, "unknown")
	if err != nil {
		t.Fatalf("unknown 回落默认应成功: %v", err)
	}
	if oc.Kind() != "openai" {
		t.Fatalf("unknown 应回落 openai, got=%s", oc.Kind())
	}
}

// ------------------------------------------------------------ Mock 回声

func TestMock_ChatEcho(t *testing.T) {
	mc := NewMockModelClient(config.ModelConfig{Model: "mock"})
	resp, err := mc.Chat(&model.ChatRequest{Messages: []model.ChatMessage{model.UserMessage("世界")}})
	if err != nil {
		t.Fatalf("chat 失败: %v", err)
	}
	if resp.Content != "[mock] 收到：世界" {
		t.Fatalf("回声异常: %q", resp.Content)
	}
	if resp.FinishReason != "stop" || resp.TotalTokens != 2 {
		t.Fatalf("用量/结束原因异常: %+v", resp)
	}
}

func TestMock_ChatStream(t *testing.T) {
	mc := NewMockModelClient(config.ModelConfig{Model: "mock"})
	var pieces []string
	ls := &recListener{onContent: func(s string) { pieces = append(pieces, s) }}
	resp, err := mc.ChatStream(&model.ChatRequest{Messages: []model.ChatMessage{model.UserMessage("世界")}}, ls)
	if err != nil {
		t.Fatalf("chatStream 失败: %v", err)
	}
	if resp.Content != "[mock] 收到：世界" {
		t.Fatalf("内容异常: %q", resp.Content)
	}
	if strings.Join(pieces, "") != resp.Content {
		t.Fatalf("流式切片拼接 != 完整内容: %q vs %q", strings.Join(pieces, ""), resp.Content)
	}
}

// ------------------------------------------------------------ DeepSeek 归一化

func TestDeepSeek_ReasoningEffortNormalize(t *testing.T) {
	dc := NewDeepSeekClient(config.ModelConfig{})
	req := &model.ChatRequest{ReasoningEffort: "maximum"}
	dc.applyDefaults(req) // 配置为空 → 保留 maximum，再经 hook 归一化为 max
	if req.ReasoningEffort != "max" {
		t.Fatalf("maximum 应归一成 max, got=%s", req.ReasoningEffort)
	}
	// 未识别值降级为 medium
	dc2 := NewDeepSeekClient(config.ModelConfig{})
	req2 := &model.ChatRequest{ReasoningEffort: "weird"}
	dc2.applyDefaults(req2)
	if req2.ReasoningEffort != "medium" {
		t.Fatalf("未识别值应降级 medium, got=%s", req2.ReasoningEffort)
	}
	// 合法值保持
	dc3 := NewDeepSeekClient(config.ModelConfig{})
	req3 := &model.ChatRequest{ReasoningEffort: "high"}
	dc3.applyDefaults(req3)
	if req3.ReasoningEffort != "high" {
		t.Fatalf("high 应保持, got=%s", req3.ReasoningEffort)
	}
}

// ------------------------------------------------------------ 响应解析

func TestParseFull(t *testing.T) {
	body := `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"你好","reasoning_content":"思考中"}}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`
	resp, err := parseFull(body)
	if err != nil {
		t.Fatalf("parseFull 失败: %v", err)
	}
	if resp.Content != "你好" || resp.Reasoning != "思考中" || resp.FinishReason != "stop" {
		t.Fatalf("字段解析异常: %+v", resp)
	}
	if resp.PromptTokens != 1 || resp.CompletionTokens != 2 || resp.TotalTokens != 3 {
		t.Fatalf("usage 解析异常: %+v", resp)
	}
}

func TestParseFull_Error(t *testing.T) {
	body := `{"error":{"message":"bad key"},"choices":[]}`
	if _, err := parseFull(body); err == nil || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("应解析出模型错误, got=%v", err)
	}
}

func TestSalvageXmlToolCalls(t *testing.T) {
	resp := &model.ChatResponse{Content: `请执行<tool_call>{"name":"fs_read","arguments":{"path":"a.txt"}}</tool_call>完毕`}
	salvageXmlToolCalls(resp)
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("应兜底解析出 1 个工具调用, got=%d", len(resp.ToolCalls))
	}
	if resp.ToolCalls[0].Name != "fs_read" {
		t.Fatalf("工具名异常: %s", resp.ToolCalls[0].Name)
	}
	if !strings.Contains(resp.Content, "请执行") || strings.Contains(resp.Content, "<tool_call>") {
		t.Fatalf("正文应剔除 tool_call 片段: %q", resp.Content)
	}
}

// ------------------------------------------------------------ 流式累积器（工具调用按 index 合并）

func TestStreamAccumulator_ToolCallMerge(t *testing.T) {
	acc := newStreamAccumulator(spi.NopStreamListener{})
	chunks := []string{
		`{"choices":[{"delta":{"content":"He"}}]}`,
		`{"choices":[{"delta":{"content":"llo","tool_calls":[{"index":0,"id":"c1","function":{"name":"fs","arguments":"{\"path\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]}}]}`,
		`{"choices":[{"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":5,"completion_tokens":6,"total_tokens":11}}`,
	}
	for _, c := range chunks {
		acc.accept(jsonx.ParseObject(c))
	}
	resp := acc.toResponse()
	if resp.Content != "Hello" {
		t.Fatalf("内容累积异常: %q", resp.Content)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("工具调用数量异常: %d", len(resp.ToolCalls))
	}
	tc := resp.ToolCalls[0]
	if tc.Name != "fs" || tc.ID != "c1" {
		t.Fatalf("工具调用元信息异常: %+v", tc)
	}
	if tc.Arguments != `{"path":"a.txt"}` {
		t.Fatalf("工具参数累积异常: %q", tc.Arguments)
	}
	if resp.FinishReason != "tool_calls" || resp.CompletionTokens != 6 {
		t.Fatalf("结束原因/用量异常: %+v", resp)
	}
}

// ------------------------------------------------------------ 测试辅助

// recListener 记录流式回调的监听器。
type recListener struct {
	spi.NopStreamListener
	onContent func(string)
}

func (r *recListener) OnContent(s string) {
	if r.onContent != nil {
		r.onContent(s)
	}
}

// TestOpenAiCompatClient_StreamIdleTimeout_RealHTTP 验证「内容感知空闲超时」在真实 HTTP
// 流式链路（httptest 提供真实 TCP + chunked 传输，底层的 *http.body 不实现 SetReadDeadline）
// 上确实生效：模型端点只发 keepalive 心跳、不发真实 content 时，ChatStream 必须返回 idle timeout 错误。
//
// 这是 net.Pipe 单测之上更贴近生产的关键验证——它同时能暴露「deadline 依赖 resp.Body
// 实现 SetReadDeadline」这种在真实 HTTP 下恒为 nil 的隐藏失效路径。
func TestOpenAiCompatClient_StreamIdleTimeout_RealHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		// 只发 keepalive 注释行，永不发真实 data content
		end := time.Now().Add(3 * time.Second)
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for time.Now().Before(end) {
			<-ticker.C
			_, _ = fmt.Fprintf(w, ": keep-alive\n\n")
			flusher.Flush()
		}
		// 不发送 [DONE]，直接等连接自然结束
	}))
	defer server.Close()

	client := NewOpenAiCompatClient(config.ModelConfig{
		Provider:  "openai",
		BaseURL:   server.URL,
		Model:     "m",
		SseIdleMs: 800, // 流式空闲容忍 800ms（sseIdleMs 独立维度，对齐 grok-build idle_timeout_secs）
	})
	t0 := time.Now()
	_, err := client.ChatStream(&model.ChatRequest{}, spi.NopStreamListener{})
	elapsed := time.Since(t0)
	t.Logf("ChatStream elapsed=%v err=%v", elapsed, err)
	if err == nil {
		t.Fatalf("真实 HTTP 下 readSSE 未触发 idle timeout（elapsed=%v，说明超时机制在真实 HTTP 下失效）", elapsed)
	}
	if !strings.Contains(err.Error(), "idle timeout") {
		t.Fatalf("期望 idle timeout 错误，got: %v", err)
	}
}

// ------------------------------------------------------------ 内容感知空闲超时（readSSE）

// TestReadSSE_ContentAwareIdleTimeout 验证 grok-build 风格的「内容感知」idle 超时：
// 只有真实内容分片才刷新空闲计时，keepalive 心跳 / 空 data / 纯 role / usage 不刷新。
//
// 用 net.Pipe 提供带 SetReadDeadline 语义的 net.Conn（同步内存管道），
// 其 Read 在 deadline 前无数据可读时会返回 timeout 错误，可真实触发 readSSE 的超时分支。
func TestReadSSE_ContentAwareIdleTimeout(t *testing.T) {
	// 场景1：只发 keepalive 心跳、不发任何真实内容。
	// server 在 idle 之后才写，使 pipe 在 idle 窗口内为空，client Read 因 deadline 超时。
	// 旧逻辑（每行重置 deadline）下 keepalive 会刷新 deadline 永不超时，此处必须超时。
	t.Run("keepalive_only_times_out", func(t *testing.T) {
		acc := newStreamAccumulator(spi.NopStreamListener{})
		server, client := net.Pipe()
		idle := 300 * time.Millisecond
		done := make(chan error, 1)
		go func() {
			defer client.Close()
			done <- readSSE(client, acc, int(idle.Milliseconds()), 0, nil)
		}()
		go func() {
			time.Sleep(idle + 200*time.Millisecond) // 首字节延迟 > idle，期间 pipe 为空
			server.Write([]byte(": keep-alive\n\n"))
			time.Sleep(300 * time.Millisecond)
			server.Close()
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("期望 idle timeout 错误，但 readSSE 返回 nil（疑似假活永不超时）")
			}
			if !strings.Contains(err.Error(), "idle timeout") {
				t.Fatalf("期望 idle timeout 错误，got: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("readSSE 未在预期内返回（疑似假活永不超时）")
		}
	})

	// 场景2：真实内容分片刷新空闲计时。0/200/400ms 处各发一个 content 分片（间隔 < idle），
	// 末次内容后静默 500ms（> idle）。因每次 content 重置计时，应在 ~700ms 才超时，
	// 总耗时明显大于单倍 idle（300ms），证明重置生效；若未重置会在 300ms 即超时。
	t.Run("content_resets_idle", func(t *testing.T) {
		acc := newStreamAccumulator(spi.NopStreamListener{})
		server, client := net.Pipe()
		idle := 300 * time.Millisecond
		done := make(chan error, 1)
		t0 := time.Now()
		go func() {
			defer client.Close()
			done <- readSSE(client, acc, int(idle.Milliseconds()), 0, nil)
		}()
		go func() {
			writeChunk := func(s string) { server.Write([]byte("data: " + s + "\n\n")) }
			writeChunk(`{"choices":[{"delta":{"content":"a"}}]}`)
			time.Sleep(200 * time.Millisecond)
			writeChunk(`{"choices":[{"delta":{"content":"b"}}]}`)
			time.Sleep(200 * time.Millisecond)
			writeChunk(`{"choices":[{"delta":{"content":"c"}}]}`)
			time.Sleep(500 * time.Millisecond) // 末次内容后静默 > idle
			server.Close()
		}()
		select {
		case err := <-done:
			elapsed := time.Since(t0)
			if err == nil || !strings.Contains(err.Error(), "idle timeout") {
				t.Fatalf("期望 idle timeout 错误，got: %v", err)
			}
			if elapsed < idle {
				t.Fatalf("空闲计时未被内容重置：耗时 %v < 单倍 idle %v（应 > 单倍 idle）", elapsed, idle)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("readSSE 未在预期内返回")
		}
	})

	// 场景3：纯 role / usage 分片不刷新空闲计时，应同 keepalive 一样超时。
	t.Run("role_and_usage_do_not_reset", func(t *testing.T) {
		acc := newStreamAccumulator(spi.NopStreamListener{})
		server, client := net.Pipe()
		idle := 300 * time.Millisecond
		done := make(chan error, 1)
		go func() {
			defer client.Close()
			done <- readSSE(client, acc, int(idle.Milliseconds()), 0, nil)
		}()
		go func() {
			time.Sleep(idle + 200*time.Millisecond)
			server.Write([]byte("data: " + `{"choices":[{"delta":{"role":"assistant"}}]}` + "\n\n"))
			server.Write([]byte("data: " + `{"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}` + "\n\n"))
			time.Sleep(300 * time.Millisecond)
			server.Close()
		}()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "idle timeout") {
				t.Fatalf("期望 idle timeout 错误，got: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("readSSE 未在预期内返回")
		}
	})

	// 场景4：整条连接彻底静默（无任何字节）时，独立的「线路静默」看门狗应触发
	// "wire idle timeout"。此处 content idle 设得很大（1s）、wire 设得很小（300ms），
	// 因此应是 wire 看门狗先到期——证明两时钟相互独立、且真死连接会被收尸，
	// 而非等到 content idle（1s）才超时（那时早已挂起过久）。
	t.Run("wire_silent_times_out", func(t *testing.T) {
		acc := newStreamAccumulator(spi.NopStreamListener{})
		server, client := net.Pipe()
		idle := 1000 * time.Millisecond
		wire := 300 * time.Millisecond
		done := make(chan error, 1)
		go func() {
			defer client.Close()
			done <- readSSE(client, acc, int(idle.Milliseconds()), int(wire.Milliseconds()), nil)
		}()
		go func() {
			time.Sleep(wire + 400*time.Millisecond) // 期间 pipe 完全静默，无任何字节
			server.Close()
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("期望 wire idle timeout 错误，但 readSSE 返回 nil（真死连接未被收尸）")
			}
			if !strings.Contains(err.Error(), "wire idle timeout") {
				t.Fatalf("期望 wire idle timeout 错误，got: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("readSSE 未在预期内返回（wire 看门狗未生效）")
		}
	})
}
