package handler

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/chat"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	mem "github.com/mowen/mowen-go/src/internal/memory"
	revdao "github.com/mowen/mowen-go/src/internal/reviewer/dao"
	revmodel "github.com/mowen/mowen-go/src/internal/reviewer/model"
	reviewimpl "github.com/mowen/mowen-go/src/internal/review/impl"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// stubLLMClient 替换 modelClientFactory 用的 fake client：返回预设的 ChatResponse。
// mock provider 只回声无法产生 tool_calls，所以这条路径必须用 stub。
type stubLLMClient struct {
	Resp *clientmodel.ChatResponse
	Err  error
	// Captured 请求，便于断言工具 schema 真的传到 LLM。
	CapturedReq *clientmodel.ChatRequest
}

func (s *stubLLMClient) Kind() string                              { return "stub" }
func (s *stubLLMClient) Model() string                             { return "stub-model" }
func (s *stubLLMClient) Chat(req *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
	s.CapturedReq = req
	return s.Resp, s.Err
}
func (s *stubLLMClient) ChatStream(req *clientmodel.ChatRequest, l spi.StreamListener) (*clientmodel.ChatResponse, error) {
	return nil, nil
}
func (s *stubLLMClient) ListModels() (jsonx.Object, error) { return nil, nil }

// newRouterWithOwner 构造一个绑定 owner（带 workers DAO）的 studio handler 测试路由。
// 评审员直接归属员工，autoGenerateReviewers / clearReviewers 均按 workerId 寻址。
func newRouterWithOwner(t *testing.T) (router *services.Router, factory *dao.Factory, revDao revdao.ReviewerDao, cleanup func()) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "studio.db")
	f, err := dao.NewFactory(dbPath)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	owner := &WorkerHandler{workers: f.Workers}
	rDao, revRunDao, revMsgDao, revDecDao := revdao.NewSqliteReviewerDaos(f.DB())
	svc := reviewimpl.NewReviewService(reviewimpl.Deps{
		Agent:       &fakeAgent{content: "pass"},
		Dispatcher:  &chat.ChatSessionManager{},
		Memory:      mem.NewMemoryStore(f.Conversations, f.Sessions),
		Config:      cfg.CreateFromArgs([]string{"--rootDir", dir}),
		Cycles:      f.Cycles,
		Verdicts:    f.Verdicts,
		Artifacts:   f.Artifacts,
		Tasks:       f.Tasks,
		ReviewerRun: &fakeReviewerRunService{decision: "pass"},
		ReviewerDao: rDao,
	})
	router2 := services.NewRouter()
	NewReviewHandler(svc, owner, rDao, revRunDao, revDecDao, revMsgDao).Register(router2)
	cleanup = func() { f.Close() }
	return router2, f, rDao, cleanup
}

// servicesRouter 是 *services.Router 的局部别名（与同包 _test.go 内的 alias 风格保持一致）。
type servicesRouter = services.Router

// withStubLLM 临时替换 modelClientFactory 为 stub，测试结束恢复。
func withStubLLM(t *testing.T, stub *stubLLMClient) {
	t.Helper()
	orig := modelClientFactory
	modelClientFactory = func(mc cfg.ModelConfig) (spi.ModelClient, error) {
		return stub, nil
	}
	t.Cleanup(func() { modelClientFactory = orig })
}

func TestClearReviewers_OK(t *testing.T) {
	router, factory, revDao, cleanup := newRouterWithOwner(t)
	defer cleanup()

	workerID := "w-clear"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("create worker: %v", err)
	}

	// 先添加 2 名评审员（直接归属员工）
	for i, name := range []string{"r1", "r2"} {
		code, resp := doReq(t, router, "POST", "/api/ai/workers/"+workerID+"/reviewers",
			`{"name":"`+name+`","role":"r","systemPrompt":"x"}`)
		if code != 200 || resp["ok"] != true {
			t.Fatalf("add reviewer #%d 失败 code=%d resp=%v", i, code, resp)
		}
	}

	// 清空（无工作室化：直接删除本员工名下评审员本体）
	code, resp := doReq(t, router, "DELETE", "/api/ai/workers/"+workerID+"/reviewers", "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("清空应 200 ok，实际 code=%d resp=%v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	if got, _ := data["deleted"].(float64); int(got) != 2 {
		t.Fatalf("deleted 应为 2，实际 %v", data["deleted"])
	}

	// 评审员本体应已被删除（不再有归属关系，直接查不到）
	bound, _ := revDao.ListByWorker(workerID)
	if len(bound) != 0 {
		t.Fatalf("本员工应无评审员，实际 %d", len(bound))
	}
}

func TestClearReviewers_EmptyWorker(t *testing.T) {
	router, factory, revDao, cleanup := newRouterWithOwner(t)
	defer cleanup()

	workerID := "w-empty"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "空员工", Enabled: true}); err != nil {
		t.Fatalf("create worker: %v", err)
	}

	// 清空一个没有任何评审员的员工：应 200 且 deleted=0
	code, resp := doReq(t, router, "DELETE", "/api/ai/workers/"+workerID+"/reviewers", "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("清空空员工应 200 ok，实际 code=%d resp=%v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	if got, _ := data["deleted"].(float64); int(got) != 0 {
		t.Fatalf("deleted 应为 0，实际 %v", data["deleted"])
	}
	if list, _ := revDao.ListByWorker(workerID); len(list) != 0 {
		t.Fatalf("应无评审员，实际 %d", len(list))
	}
}

func TestAutoGenerateReviewers_WorkerNotFound(t *testing.T) {
	router, _, _, cleanup := newRouterWithOwner(t)
	defer cleanup()

	code, resp := doReq(t, router, "POST", "/api/ai/workers/st-nope/reviewers/auto-generate", "")
	if code != 404 || resp["ok"] != false {
		t.Fatalf("不存在员工应 404，实际 code=%d resp=%v", code, resp)
	}
}

func TestAutoGenerateReviewers_Success(t *testing.T) {
	router, factory, revDao, cleanup := newRouterWithOwner(t)
	defer cleanup()

	workerID := "w-auto"
	if _, err := factory.Workers.Create(&daosvc.Worker{
		ID: workerID, Name: "前端开发", Role: "frontend dev",
		SystemPrompt: "你是前端开发工程师，输出 React + TS 组件。",
		Mode:         "assistant", Enabled: true,
		ModelConfig:  `{"provider":"openai","model":"Qwen3.6-35B-A3B-8bit","baseUrl":"http://x:80/v1","apiKey":"sk-test"}`,
		WorkingDir:   "/data/frontend",
	}); err != nil {
		t.Fatalf("create worker: %v", err)
	}

	// 已存在一名 r1，验证自动生成前会先清空（cleared 计数）
	if _, err := revDao.Create(&revmodel.Reviewer{
		ID: "rv-seed-1", WorkerID: workerID, Name: "r1", Role: "existing", SystemPrompt: "已有评审员",
		Enabled: true, CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatalf("seed reviewer: %v", err)
	}

	// 调 LLM（真 function calling）：新版使用 propose_reviewers 工具，一次性返回 reviewers 数组
	stub := &stubLLMClient{Resp: &clientmodel.ChatResponse{
		FinishReason: "tool_calls",
		Content:      "",
		ToolCalls: []clientmodel.ToolCall{
			{Type: "function", Name: "propose_reviewers", Arguments: `{"reviewers":[{"name":"r1","role":"补充","systemPrompt":"` + strings.Repeat("a", 100) + `"},{"name":"r2","role":"性能","systemPrompt":"` + strings.Repeat("b", 100) + `"},{"name":"Bad-Name","role":"安全","systemPrompt":"` + strings.Repeat("c", 100) + `"}]}`},
		},
	}}
	withStubLLM(t, stub)

	code, resp := doReq(t, router, "POST", "/api/ai/workers/"+workerID+"/reviewers/auto-generate", "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("auto-generate 失败 code=%d resp=%v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	created, _ := data["created"].([]any)
	failed, _ := data["failed"].([]any)

	// 期望：r1、r2 创建；Bad-Name → failed。自动生成前已清空 seed r1，因此不应再出现 r1_2。
	if len(created) != 2 {
		t.Fatalf("created 应为 2，实际 %d :: %v", len(created), created)
	}
	if len(failed) != 1 {
		t.Fatalf("failed 应为 1，实际 %d :: %v", len(failed), failed)
	}
	// 自动生成前应先清空已有评审员（seed r1 被删除）
	if got, _ := data["cleared"].(float64); int(got) != 1 {
		t.Fatalf("cleared 应为 1，实际 %v", data["cleared"])
	}
	names := map[string]bool{}
	for _, c := range created {
		m, _ := c.(map[string]any)
		names[m["name"].(string)] = true
	}
	if !names["r1"] || !names["r2"] {
		t.Fatalf("r1/r2 都应创建，实际 created=%v", created)
	}

	// 断言 stub 收到的请求确实带了 tools schema
	if stub.CapturedReq == nil || len(stub.CapturedReq.Tools) == 0 {
		t.Fatalf("LLM 请求应携带 tools schema，实际 %+v", stub.CapturedReq)
	}
	toolObj, ok := stub.CapturedReq.Tools[0].(jsonx.Object)
	if !ok {
		t.Fatalf("tools[0] 应为 jsonx.Object，实际 %T", stub.CapturedReq.Tools[0])
	}
	if name := toolObj.Obj("function").Str("name"); name != "propose_reviewers" {
		t.Fatalf("tool name 应 propose_reviewers，实际 %s", name)
	}

	// 落库断言：自动生成前已清空 seed，因此最终只绑定新建的 2 名评审员。
	bound, _ := revDao.ListByWorker(workerID)
	if len(bound) != 2 {
		t.Fatalf("本员工应绑定 2 名评审员（seed 已被清空），实际 %d", len(bound))
	}
	// 关键回归：自动生成的评审员应直接复制 worker 的 modelConfig + workingDir，
	// 而不是继承可能为空的全局默认 —— 否则评审员跑起来「未配置可用模型」会报错。
	for _, r := range bound {
		if !strings.Contains(r.ModelConfig, `"openai"`) || !strings.Contains(r.ModelConfig, "Qwen3.6-35B-A3B-8bit") {
			t.Fatalf("自动生成的评审员 %s (id=%s) 应复制 worker modelConfig（openai/Qwen3.6），实际: %s", r.Name, r.ID, r.ModelConfig)
		}
		if r.WorkingDir != "/data/frontend" {
			t.Fatalf("自动生成的评审员 %s 应继承 worker workingDir=/data/frontend，实际: %s", r.Name, r.WorkingDir)
		}
	}
}

// TestAutoGenerateReviewers_ErrorMessageContainsExecutor 关键 UX 回归：
// 错误 message 必带「执行员工=名字/ID」上下文——避免用户配错 worker 时，toast 仍只说
// "模型未配置"，结果用户又去编辑另一个无关的 worker。worker.ModelConfig="{}"（无模型）触发。
func TestAutoGenerateReviewers_ErrorMessageContainsExecutor(t *testing.T) {
	router, factory, _, cleanup := newRouterWithOwner(t)
	defer cleanup()

	workerID := "w-no-model"
	if _, err := factory.Workers.Create(&daosvc.Worker{
		ID: workerID, Name: "未配模型员工", Enabled: true,
		ModelConfig: "{}", // 关键：worker 自己的 modelConfig 是空的
	}); err != nil {
		t.Fatalf("create worker: %v", err)
	}

	// 不注入 stub LLM：让 modelClientFactory 真的走 client.Create → 走真 provider 工厂
	// → 拿到 MODEL_NOT_CONFIGURED BizError。需先确保 modelClientFactory 是默认实现。
	code, resp := doReq(t, router, "POST", "/api/ai/workers/"+workerID+"/reviewers/auto-generate", "")
	if code != 409 {
		t.Fatalf("worker 无模型时 auto-generate 应 409，实际 code=%d resp=%v", code, resp)
	}
	if resp["ok"] != false {
		t.Fatalf("应 ok=false，实际 %v", resp["ok"])
	}
	if resp["code"] != "MODEL_NOT_CONFIGURED" {
		t.Fatalf("应 code=MODEL_NOT_CONFIGURED，实际 %v", resp["code"])
	}
	msg, _ := resp["message"].(string)
	if msg == "" {
		t.Fatalf("message 不应为空")
	}
	// 关键断言：message 必带 worker 名字 + ID（让用户一眼看到要编辑的是哪个 worker）
	if !strings.Contains(msg, "未配模型员工") || !strings.Contains(msg, workerID) {
		t.Fatalf("错误 message 必含「执行员工=名字/ID」（避免用户配错 worker），实际: %s", msg)
	}
}
