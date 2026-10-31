package handler

// 代发模型调用的测试替身：把 modelClientFactory 换成可编程的 stub。
//
// mock provider 只回声、无法产生 tool_calls，所以凡是要走「function calling 一次 LLM 调用」
// 的处理器（角色预设自动生成、仓库初始化建议）在测试里都必须用 stub。

import (
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// stubLLMClient 替换 modelClientFactory 用的 fake client：返回预设的 ChatResponse。
type stubLLMClient struct {
	Resp *clientmodel.ChatResponse
	Err  error
	// Captured 请求，便于断言工具 schema 真的传到 LLM。
	CapturedReq *clientmodel.ChatRequest
}

func (s *stubLLMClient) Kind() string  { return "stub" }
func (s *stubLLMClient) Model() string { return "stub-model" }
func (s *stubLLMClient) Chat(req *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
	s.CapturedReq = req
	return s.Resp, s.Err
}
func (s *stubLLMClient) ChatStream(req *clientmodel.ChatRequest, l spi.StreamListener) (*clientmodel.ChatResponse, error) {
	return nil, nil
}
func (s *stubLLMClient) ListModels() (jsonx.Object, error) { return nil, nil }

// withStubLLM 临时替换 modelClientFactory 为 stub，测试结束恢复。
func withStubLLM(t *testing.T, stub *stubLLMClient) {
	t.Helper()
	orig := modelClientFactory
	modelClientFactory = func(mc cfg.ModelConfig) (spi.ModelClient, error) {
		return stub, nil
	}
	t.Cleanup(func() { modelClientFactory = orig })
}
