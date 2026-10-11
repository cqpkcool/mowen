package impl

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/config"
	bginmem "github.com/mowen/mowen-go/src/internal/bg/impl"
	"github.com/mowen/mowen-go/src/internal/reviewer/model"
	"github.com/mowen/mowen-go/src/internal/reviewer/services"
	toolimpl "github.com/mowen/mowen-go/src/internal/tool/impl"
)

// TestReview_CapturesURLRequestAndToolCalls 验证评审员节点明细「内容不对」的三处缺失已被补齐：
//  1. result.RequestURL 必须记录真实请求端点（<baseUrl>/chat/completions）；
//  2. 每轮必须落一条 role="request" 消息（提交数据来源 = 发给模型的 messages）；
//  3. 模型返回的工具调用必须写进 assistant 消息的 toolCalls（调用了什么工具），而非被丢弃。
//
// 用 httptest 假模型：第 1 次返回 tool_calls（read_file），第 2 次返回 VERDICT: PASS。
func TestReview_CapturesURLRequestAndToolCalls(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			// 第 1 轮：模型请求调用 read_file（验证「调用了什么工具」落库）
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"",` +
				`"tool_calls":[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"target_file\":\"src/main.go\"}"}}]},` +
				`"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
			return
		}
		// 第 2 轮：终态 VERDICT: PASS（验证模型返回内容落库）
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant",` +
			`"content":"VERDICT: PASS\nREASON: 达标","tool_calls":[]},"finish_reason":"stop"}],` +
			`"usage":{"prompt_tokens":20,"completion_tokens":3,"total_tokens":23}}`))
	}))
	defer server.Close()

	tmp, err := os.MkdirTemp("", "revagent")
	if err != nil {
		t.Fatalf("建临时目录失败: %v", err)
	}
	defer os.RemoveAll(tmp)

	ag := &DefaultReviewerAgent{
		reviewer: &model.Reviewer{
			SystemPrompt: "你是评审委员。",
			ModelConfig:  config.ModelConfig{Provider: "openai", BaseURL: server.URL, Model: "m"}.ToJSON().String(),
		},
		config: config.Create(tmp),
		tools:  toolimpl.NewDefaultToolRegistry(),
		convDao: &fakeConvDao{rows: []*daosvc.MessageRow{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "你好，我是 AI 员工。"},
		}},
		bg: bginmem.NewInMemoryBackgroundStore(),
	}
	ctx := &services.ReviewerContext{SessionID: "s1", TaskID: "t1", RunID: "rr-test", ReviewerID: "rev-test"}

	result, err := ag.Review(ctx)
	if err != nil {
		t.Fatalf("Review 不应出错: %v", err)
	}

	// 1) 请求端点 URL 必须记录
	wantURL := strings.TrimRight(server.URL, "/") + "/chat/completions"
	if result.RequestURL != wantURL {
		t.Fatalf("RequestURL 应=%s，实际=%s", wantURL, result.RequestURL)
	}

	// 2) 必须存在 role="request" 的「提交数据来源」消息，且内容含发给模型的会话数据
	var hasRequest bool
	for _, m := range result.Messages {
		if m.Role == "request" {
			hasRequest = true
			// cr.ToJSON().Arr("messages").JSON() 应是提交给模型的 messages 数组（含会话数据 hello）
			if !strings.Contains(m.Content, "hello") {
				t.Fatalf("request 消息应含提交数据(hello)，实际=%s", m.Content)
			}
		}
	}
	if !hasRequest {
		t.Fatalf("应落一条 role=request 的「提交数据来源」消息，实际 roles=%v", msgRoles(result.Messages))
	}

	// 3) 模型返回的工具调用必须写进 assistant 消息的 toolCalls（调用了什么工具）
	var toolCallCaptured bool
	for _, m := range result.Messages {
		if m.Role != "assistant" || m.ToolCalls == "" || m.ToolCalls == "[]" {
			continue
		}
		if strings.Contains(m.ToolCalls, "read_file") {
			toolCallCaptured = true
		}
	}
	if !toolCallCaptured {
		t.Fatalf("assistant 消息应记录工具调用 read_file，实际 messages=%v", msgRoles(result.Messages))
	}

	// 4) 终态决策应正确解析为 pass（验证整条链路）
	if result.Decision != "pass" {
		t.Fatalf("Decision 应=pass，实际=%s", result.Decision)
	}
}

func msgRoles(msgs []*model.ReviewerMessage) []string {
	var rs []string
	for _, m := range msgs {
		rs = append(rs, m.Role)
	}
	return rs
}
