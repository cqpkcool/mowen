package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/chat"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	mem "github.com/mowen/mowen-go/src/internal/memory"
	revdao "github.com/mowen/mowen-go/src/internal/reviewer/dao"
	revmodel "github.com/mowen/mowen-go/src/internal/reviewer/model"
	revsvc "github.com/mowen/mowen-go/src/internal/reviewer/services"
	reviewimpl "github.com/mowen/mowen-go/src/internal/review/impl"
	reviewsvc "github.com/mowen/mowen-go/src/internal/review/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// fakeAgent 同 impl 包：返回确定性评审结论，不依赖真实模型端点。
type fakeAgent struct{ content string }

func (f *fakeAgent) NewLoopSession(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sessionID string) (agentsvc.LoopSession, error) {
	return nil, nil
}

func (f *fakeAgent) Run(req *agentsvc.AgentRequest, l agentsvc.AgentListener) *agentsvc.ChatResult {
	return &agentsvc.ChatResult{
		Content:       f.content,
		Success:       true,
		ExitCondition: agentsvc.EXIT_STOP,
		SessionID:     req.SessionID(),
	}
}

// fakeReviewerRunService 评审调度服务的测试替身：返回确定性决策（不触达真实 LLM / 独立存储）。
type fakeReviewerRunService struct{ decision string } // "pass" / "fail"

// 编译期断言：fake 满足评审调度服务契约。
var _ revsvc.ReviewerRunService = (*fakeReviewerRunService)(nil)

// OnReviewerCompleted 单评审员入口：本 fake 单决策型，直接返回一条决策。
func (f *fakeReviewerRunService) OnReviewerCompleted(reviewerID, workerID, sessionID, taskID string, round int) (*revmodel.ReviewerDecision, error) {
	dec := "pass"
	if f.decision != "" {
		dec = f.decision
	}
	return &revmodel.ReviewerDecision{
		ID: "rd-fake", ReviewerID: reviewerID, WorkerID: workerID, TaskID: taskID,
		Decision: dec, Comments: "fake decision", EvidenceJSON: "[]",
	}, nil
}

// newTestReviewRouter 用临时库 + 假 agent 装配评审服务并注册 HTTP 路由（owner 传 nil：handler 内未解引用）。
func newTestReviewRouter(t *testing.T, content string) (*services.Router, *dao.Factory, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "mowen-review-http")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	dbPath := filepath.Join(dir, "review.db")
	factory, err := dao.NewFactory(dbPath)
	if err != nil {
		os.RemoveAll(dir)
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	config := cfg.CreateFromArgs([]string{"--rootDir", dir})
	memory := mem.NewMemoryStore(factory.Conversations, factory.Sessions)
	revDao, revRunDao, revMsgDao, revDecDao := revdao.NewSqliteReviewerDaos(factory.DB())
	svc := reviewimpl.NewReviewService(reviewimpl.Deps{
		Agent:      &fakeAgent{content: content},
		Dispatcher: &chat.ChatSessionManager{}, // PASS 路径不触达调度器
		Memory:     memory,
		Config:     config,
		Cycles:     factory.Cycles,
		Verdicts:   factory.Verdicts,
		Artifacts:  factory.Artifacts,
		Tasks:      factory.Tasks,
		// 评审调度服务（深抽）：注入确定性 fake，使触发链路经独立决策 → approved。
		ReviewerRun:       &fakeReviewerRunService{decision: "pass"},
		ReviewerDao:       revDao,
		ReviewerRuns:      revRunDao,
		ReviewerDecisions: revDecDao,
	})
	router := services.NewRouter()
	NewReviewHandler(svc, nil, revDao, revRunDao, revDecDao, revMsgDao).Register(router)
	cleanup := func() { factory.Close(); os.RemoveAll(dir) }
	return router, factory, cleanup
}

// doReq 同步驱动一次 HTTP 请求，返回状态码与解析后的响应包络。
func doReq(t *testing.T, router *services.Router, method, path, body string) (int, map[string]any) {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	var resp map[string]any
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("响应 JSON 解析失败 code=%d body=%s: %v", w.Code, w.Body.String(), err)
		}
	}
	return w.Code, resp
}

// TestReviewHandler_CRUDCommitteeTrigger_E2E 覆盖无工作室化后的端到端链路：
// 建员工 → 加评审员 → 委员会面板初始态 → 手动触发（fakeAgent 返回 PASS → approved）→ 删除评审员。
func TestReviewHandler_CRUDCommitteeTrigger_E2E(t *testing.T) {
	router, factory, cleanup := newTestReviewRouter(t, "VERDICT: PASS\nREASON: 代码通过。\nFINDINGS:\n- src/main.go:12 变量命名可优化\n- src/util.go:45 缺错误处理")
	defer cleanup()

	workerID := "worker-http-pass"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}

	// 1) 缺评审员 name → 400 包络（addReviewer 的 Require 校验）。
	code, resp := doReq(t, router, "POST", "/api/ai/workers/"+workerID+"/reviewers", `{"role":"reviewer"}`)
	if code != 400 || resp["ok"] != false {
		t.Fatalf("缺 name 应 400，实际 code=%d resp=%v", code, resp)
	}

	// 2) 添加评审员（取代旧「建工作室 + 加委员」）。
	code, resp = doReq(t, router, "POST", "/api/ai/workers/"+workerID+"/reviewers",
		`{"name":"审查员A","role":"reviewer","systemPrompt":"请审查代码","modelConfig":{"provider":"mock","model":"mock"},"enabled":true}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("添加评审员失败 code=%d resp=%v", code, resp)
	}
	rid, _ := resp["data"].(map[string]any)["id"].(string)
	if rid == "" {
		t.Fatal("添加评审员未返回 id")
	}

	// 3) 委员会面板（按 worker）初始应有 worker 容器态但无轮次。
	code, resp = doReq(t, router, "GET", "/api/ai/workers/"+workerID+"/committee", "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("委员会面板失败 code=%d resp=%v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	if data["worker"] == nil {
		t.Fatal("委员会面板缺少 worker")
	}
	rounds0, _ := data["rounds"].([]any)
	if len(rounds0) != 0 {
		t.Fatalf("初始不应有轮次，实际 %d", len(rounds0))
	}

	// 4) 手动触发评审（同步执行，fakeAgent 返回 PASS → approved）。
	code, resp = doReq(t, router, "POST", "/api/ai/workers/"+workerID+"/trigger",
		`{"taskId":"task-http","sessionId":"sess-http","workerId":"`+workerID+`"}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("触发评审失败 code=%d resp=%v", code, resp)
	}

	// 5) 轮询直到观测到 approved 周期（最多 3s，兼容潜在的异步执行）。
	var finalRounds []any
	approved := false
	for i := 0; i < 60; i++ {
		_, resp = doReq(t, router, "GET", "/api/ai/workers/"+workerID+"/committee", "")
		d, _ := resp["data"].(map[string]any)
		finalRounds, _ = d["rounds"].([]any)
		if len(finalRounds) > 0 {
			status, _ := finalRounds[0].(map[string]any)["status"].(string)
			if status == reviewsvc.CycleApproved {
				approved = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !approved {
		t.Fatalf("触发后未观测到 approved 周期, rounds=%v", finalRounds)
	}
	r0, _ := finalRounds[0].(map[string]any)
	verdicts, _ := r0["verdicts"].([]any)
	if len(verdicts) != 1 {
		t.Fatalf("期望 1 条裁决，实际 %d", len(verdicts))
	}
	v0, _ := verdicts[0].(map[string]any)
	if v0["verdict"] != reviewsvc.VerdictPass {
		t.Fatalf("期望裁决 pass，实际 %v", v0["verdict"])
	}

	// 6) 删除评审员（取代旧 delete studio）。
	code, resp = doReq(t, router, "DELETE", "/api/ai/workers/"+workerID+"/reviewers/"+rid, "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("删除评审员失败 code=%d resp=%v", code, resp)
	}
	code, resp = doReq(t, router, "GET", "/api/ai/workers/"+workerID+"/reviewers", "")
	arr, _ := resp["data"].([]any)
	if len(arr) != 0 {
		t.Fatalf("删除后期望 0 个评审员，实际 %d", len(arr))
	}
}

// TestReviewHandler_ReviewerCRUD 覆盖评审员独立实体的 CRUD 子 API（深抽：src/internal/reviewer）。
// 无工作室化后全部走 /api/ai/workers/:workerId/reviewers 前缀。
func TestReviewHandler_ReviewerCRUD(t *testing.T) {
	router, factory, cleanup := newTestReviewRouter(t, "VERDICT: PASS")
	defer cleanup()

	workerID := "worker-revcrud"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}

	// 1) 添加评审员（含 modelConfig 对象）。
	code, resp := doReq(t, router, "POST", "/api/ai/workers/"+workerID+"/reviewers",
		`{"name":"审查员X","role":"reviewer","systemPrompt":"请审查","modelConfig":{"provider":"mock","model":"mock"},"enabled":true}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("添加评审员失败 code=%d resp=%v", code, resp)
	}
	rid, _ := resp["data"].(map[string]any)["id"].(string)
	if rid == "" {
		t.Fatal("添加评审员未返回 id")
	}

	// 2) 列出（应有 1 个，orderNo=1）。
	code, resp = doReq(t, router, "GET", "/api/ai/workers/"+workerID+"/reviewers", "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("列出评审员失败 code=%d resp=%v", code, resp)
	}
	arr, _ := resp["data"].([]any)
	if len(arr) != 1 {
		t.Fatalf("期望 1 个评审员，实际 %d", len(arr))
	}
	if arr[0].(map[string]any)["orderNo"].(float64) != 1 {
		t.Fatalf("期望 orderNo=1，实际 %v", arr[0].(map[string]any)["orderNo"])
	}

	// 3) 更新（改名 + 关闭启用）。
	code, resp = doReq(t, router, "PUT", "/api/ai/workers/"+workerID+"/reviewers/"+rid,
		`{"name":"审查员X改","enabled":false}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("更新评审员失败 code=%d resp=%v", code, resp)
	}
	if resp["data"].(map[string]any)["name"] != "审查员X改" {
		t.Fatalf("更新后名称不符: %v", resp["data"])
	}

	// 4) 重新启用（无工作室化后无独立 toggle 端点，复用 PUT 写入 enabled）。
	code, resp = doReq(t, router, "PUT", "/api/ai/workers/"+workerID+"/reviewers/"+rid,
		`{"enabled":true}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("重新启用评审员失败 code=%d resp=%v", code, resp)
	}
	code, resp = doReq(t, router, "GET", "/api/ai/workers/"+workerID+"/reviewers", "")
	enabled := resp["data"].([]any)[0].(map[string]any)["enabled"].(bool)
	if !enabled {
		t.Fatalf("重新启用后期望 enabled=true，实际 %v", enabled)
	}

	// 5) reviewer-runs 历史接口可用（初始空）。
	code, resp = doReq(t, router, "GET", "/api/ai/workers/"+workerID+"/reviewer-runs", "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("评审历史失败 code=%d resp=%v", code, resp)
	}
	if _, ok := resp["data"].(map[string]any)["runs"]; !ok {
		t.Fatal("reviewer-runs 响应缺少 runs 字段")
	}

	// 6) 删除后列表归零。
	code, resp = doReq(t, router, "DELETE", "/api/ai/workers/"+workerID+"/reviewers/"+rid, "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("删除评审员失败 code=%d resp=%v", code, resp)
	}
	code, resp = doReq(t, router, "GET", "/api/ai/workers/"+workerID+"/reviewers", "")
	arr, _ = resp["data"].([]any)
	if len(arr) != 0 {
		t.Fatalf("删除后期望 0 个评审员，实际 %d", len(arr))
	}
}

// TestReviewHandler_ReviewerRunDetail 校验「历史」单跑次明细接口：
// 返回模型构建参数（脱敏）+ 消息时间线 + 决策卡；并校验越权/不存在的 404。
// 无工作室化后走 /api/ai/workers/:workerId/reviewer-runs/:runId，run 按 worker_id 归属（无 studio 容器外键）。
func TestReviewHandler_ReviewerRunDetail(t *testing.T) {
	router, factory, cleanup := newTestReviewRouter(t, "pass")
	defer cleanup()
	revDao, revRunDao, revMsgDao, revDecDao := revdao.NewSqliteReviewerDaos(factory.DB())

	const workerID = "worker-detail"
	rev, err := revDao.Create(&revmodel.Reviewer{Name: "评审A", Role: "安全", WorkerID: workerID})
	if err != nil {
		t.Fatalf("create reviewer: %v", err)
	}
	run, err := revRunDao.Create(&revmodel.ReviewerRun{
		WorkerID: workerID, ReviewerID: rev.ID, SessionID: "s1", TaskID: "t1",
		Round: 1, Status: "done",
		ModelConfigJSON: `{"provider":"openai","model":"gpt-4o","apiKey":"sk-secret12345678","temperature":0.3,"maxTokens":8192}`,
		ToolSpecsJSON:   `[{"name":"read_file","description":"读取文件"}]`,
		TokenUsageJSON:  `{"promptTokens":10,"completionTokens":5,"totalTokens":15}`,
		RequestURL:      "https://api.openai.com/v1/chat/completions",
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	// 提交数据来源（role=request）：评审员逐轮明细「提交了什么数据」维度。
	if err := revMsgDao.Append(&revmodel.ReviewerMessage{RunID: run.ID, ReviewerID: rev.ID, Role: "request", Content: `[{"role":"user","content":"hello"}]`, Seq: 1}); err != nil {
		t.Fatalf("append request msg: %v", err)
	}
	if err := revMsgDao.Append(&revmodel.ReviewerMessage{RunID: run.ID, ReviewerID: rev.ID, Role: "assistant", Content: "VERDICT: PASS", Seq: 2, ToolCalls: `[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"target_file\":\"src/main.go\"}"}}]`}); err != nil {
		t.Fatalf("append msg: %v", err)
	}
	if _, err := revDecDao.Create(&revmodel.ReviewerDecision{RunID: run.ID, ReviewerID: rev.ID, WorkerID: workerID, TaskID: "t1", Decision: "pass", Comments: "ok", EvidenceJSON: "[]"}); err != nil {
		t.Fatalf("create decision: %v", err)
	}

	// 存在 → 200 + 明细。
	code, resp := doReq(t, router, "GET", "/api/ai/workers/"+workerID+"/reviewer-runs/"+run.ID, "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("查询明细失败 code=%d resp=%v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)

	// 1) 模型配置脱敏：apiKey 不得明文、apiKeySet=true、model 正确。
	runObj, _ := data["run"].(map[string]any)
	mc, _ := runObj["modelConfig"].(map[string]any)
	if mc["apiKey"] == "sk-secret12345678" {
		t.Fatal("apiKey 明文泄露到前端")
	}
	if set, _ := mc["apiKeySet"].(bool); !set {
		t.Fatal("apiKeySet 应为 true")
	}
	if mc["model"] != "gpt-4o" {
		t.Fatalf("model 期望 gpt-4o 实际 %v", mc["model"])
	}
	// 2) token 用量。
	tu, _ := runObj["tokenUsage"].(map[string]any)
	if tu["totalTokens"] != float64(15) {
		t.Fatalf("totalTokens 期望 15 实际 %v", tu["totalTokens"])
	}
	// 2.5) 请求端点 URL（提交给大模型的 url 维度）必须原样回传。
	if runObj["requestUrl"] != "https://api.openai.com/v1/chat/completions" {
		t.Fatalf("requestUrl 期望回传实际 %v", runObj["requestUrl"])
	}
	// 3) 消息时间线：request（提交数据来源）+ assistant（含工具调用）。
	msgs, _ := data["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages 期望 2 条 实际 %d", len(msgs))
	}
	var sawRequest, sawAssistantToolCall bool
	for _, mm := range msgs {
		m, _ := mm.(map[string]any)
		if m["role"] == "request" {
			sawRequest = true
		}
		if m["role"] == "assistant" && hasToolCallNamed(m["toolCalls"], "read_file") {
			sawAssistantToolCall = true
		}
	}
	if !sawRequest {
		t.Fatal("messages 应含 role=request 的提交数据来源消息")
	}
	if !sawAssistantToolCall {
		t.Fatal("assistant 消息应含工具调用 read_file（调用了什么工具维度）")
	}
	// 4) 决策卡。
	dec, _ := data["decision"].(map[string]any)
	if dec["decision"] != "pass" {
		t.Fatalf("decision 期望 pass 实际 %v", dec["decision"])
	}
	// 5) 评审员元信息。
	rv, _ := data["reviewer"].(map[string]any)
	if rv["name"] != "评审A" {
		t.Fatalf("reviewer.name 期望 评审A 实际 %v", rv["name"])
	}

	// 不属于该 worker → 404。
	code, _ = doReq(t, router, "GET", "/api/ai/workers/other/reviewer-runs/"+run.ID, "")
	if code != 404 {
		t.Fatalf("非所属 worker 期望 404 实际 %d", code)
	}
	// 不存在 → 404。
	code, _ = doReq(t, router, "GET", "/api/ai/workers/"+workerID+"/reviewer-runs/nope", "")
	if code != 404 {
		t.Fatalf("不存在跑次期望 404 实际 %d", code)
	}
}

// hasToolCallNamed 检查 handler 回传的 toolCalls 字段（jsonx.Array 经 API 信封反序列化为 []any）是否含指定工具名。
func hasToolCallNamed(tc any, name string) bool {
	arr, ok := tc.([]any)
	if !ok {
		return false
	}
	for _, e := range arr {
		o, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if fn, ok := o["function"].(map[string]any); ok && fn["name"] == name {
			return true
		}
		if o["name"] == name {
			return true
		}
	}
	return false
}
