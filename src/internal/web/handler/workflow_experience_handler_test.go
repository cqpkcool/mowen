package handler

// 「提炼成功执行经验」handler 的产品路径：只认 done 任务、LLM 归纳与规则兜底两条路、
// 生成落库、应用幂等与撤销。DAO 用嵌入接口的桩（未覆盖的方法不会被这几条路径调用），
// workflow.Store 用内存库真实建表，模型客户端替换包级工厂，不碰网络。

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
	_ "modernc.org/sqlite"
)

// ───────────────────────────── 桩 ─────────────────────────────

type expTaskStub struct {
	daosvc.ITaskDao
	bySession []*daosvc.TaskRow
	byID      map[string]*daosvc.TaskRow
}

func (s *expTaskStub) ListBySession(workerID, sessionID string) []*daosvc.TaskRow {
	return s.bySession
}
func (s *expTaskStub) FindByID(id string) (*daosvc.TaskRow, error) {
	return s.byID[id], nil
}
func (s *expTaskStub) RootTaskID(id string) string { return "" }
func (s *expTaskStub) ListChain(root string) []string {
	out := []string{}
	for _, t := range s.bySession {
		if t.Status == daosvc.TaskDone {
			out = append(out, t.ID)
		}
	}
	return out
}

type expSessionStub struct {
	daosvc.IWorkerSessionDao
	row *daosvc.WorkerSession
}

func (s *expSessionStub) FindByID(id string) (*daosvc.WorkerSession, error) {
	// 真实 DAO 按主键查，查不到返回 nil；桩也必须守这一条，否则「会话不存在」那一格会假绿。
	if s.row == nil || (s.row.ID != "" && s.row.ID != id) {
		return nil, nil
	}
	return s.row, nil
}

type expConvStub struct {
	daosvc.IConversationDao
	chat      []*daosvc.MessageRow
	traces    []*daosvc.RoundTrace
	traceRows []*daosvc.MessageRow
	inCtx     []*daosvc.MessageRow
	appended  []*daosvc.MessageRow
	folded    []string
}

func (s *expConvStub) ListChatLogByTasks(sessionID string, taskIDs []string) ([]*daosvc.MessageRow, error) {
	return s.chat, nil
}
func (s *expConvStub) ListRoundTracesByTasks(sessionID, traceID string, taskIDs []string, limit int) ([]*daosvc.RoundTrace, error) {
	return s.traces, nil
}
func (s *expConvStub) ListTraceRowsByTasks(sessionID string, taskIDs []string) ([]*daosvc.MessageRow, error) {
	return s.traceRows, nil
}
func (s *expConvStub) ListInContextRows(sessionID string) ([]*daosvc.MessageRow, error) {
	out := make([]*daosvc.MessageRow, 0, len(s.inCtx))
	out = append(out, s.inCtx...)
	return out, nil
}
func (s *expConvStub) FoldOutOfContext(sessionID string, ids []string) (int, error) {
	drop := map[string]bool{}
	for _, id := range ids {
		drop[id] = true
	}
	kept := make([]*daosvc.MessageRow, 0, len(s.inCtx))
	for _, m := range s.inCtx {
		if !drop[m.ID] {
			kept = append(kept, m)
		}
	}
	n := len(s.inCtx) - len(kept)
	s.inCtx = kept
	s.folded = append(s.folded, ids...)
	return n, nil
}
func (s *expConvStub) AppendMessageTx(m *daosvc.MessageRow, messageCount int) error {
	if m.ID == "" {
		m.ID = "msg-" + string(rune('a'+len(s.appended)))
	}
	s.appended = append(s.appended, m)
	s.inCtx = append(s.inCtx, m)
	return nil
}

type expLoopRunsStub struct {
	loopdao.LoopRunDao
	rows []*loopdao.LoopRun
}

func (s *expLoopRunsStub) ListByTaskID(string) ([]*loopdao.LoopRun, error) { return s.rows, nil }

type expNodeRunsStub struct {
	loopdao.LoopNodeRunDao
	rows []*loopdao.LoopNodeRun
	err  error
}

func (s *expNodeRunsStub) ListByRun(string) ([]*loopdao.LoopNodeRun, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.rows, nil
}

// expFinalModelRun 一条「模型给出最终答复」的真实节点运行记录：
// 生成线性流水线靠的就是 request_json / response_json，不是员工当前那张画布。
func expFinalModelRun() []*loopdao.LoopNodeRun {
	return []*loopdao.LoopNodeRun{{
		ID: "nr1", NodeID: "n_model", NodeType: loopdao.LoopNodeModel,
		Status: loopdao.LoopStatusDone, Round: 1, StartedAt: 1000,
		RequestJSON:  `{"model":"fake-1","messages":[{"role":"system","content":"你是助手"},{"role":"user","content":"整理本周周报并导出"}]}`,
		ResponseJSON: `{"content":"周报已导出到 report.docx","toolCalls":[],"finishReason":"stop"}`,
	}}
}

type expModelClient struct {
	spi.ModelClient
	content string
	err     error
}

func (c *expModelClient) Chat(req *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
	if c.err != nil {
		return nil, c.err
	}
	return &clientmodel.ChatResponse{Content: c.content}, nil
}

// ───────────────────────────── 夹具 ─────────────────────────────

func expStore(t *testing.T) *workflow.Store {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open mem db: %v", err)
	}
	db.SetMaxOpenConns(1)
	s := workflow.NewStore(db)
	if err := s.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return s
}

func expHandler(t *testing.T, conv *expConvStub) (*WorkflowExperienceHandler, *expTaskStub) {
	t.Helper()
	tasks := &expTaskStub{
		bySession: []*daosvc.TaskRow{
			{ID: "t1", WorkerID: "w1", SessionID: "s1", UserText: "整理本周周报并导出", Status: daosvc.TaskDone, Seq: 1},
			{ID: "t2", WorkerID: "w1", SessionID: "s1", UserText: "失败的那次尝试", Status: daosvc.TaskFailed, Seq: 2},
			{ID: "t3", WorkerID: "w1", SessionID: "s1", UserText: "还没跑", Status: daosvc.TaskPending, Seq: 3},
		},
	}
	tasks.byID = map[string]*daosvc.TaskRow{}
	for _, r := range tasks.bySession {
		tasks.byID[r.ID] = r
	}
	return &WorkflowExperienceHandler{
		store:    expStore(t),
		tasks:    tasks,
		conv:     conv,
		sessions: &expSessionStub{row: &daosvc.WorkerSession{ID: "s1", WorkerID: "w1", Title: "周报会话", MessageCount: 3}},
		loopRuns: &expLoopRunsStub{rows: []*loopdao.LoopRun{{
			ID: "lr-1", TaskID: "t1", Status: loopdao.LoopStatusDone,
			TotalCalls: 1, LastOutput: "周报已导出到 report.docx",
		}}},
		nodeRuns: &expNodeRunsStub{rows: expFinalModelRun()},
		modelCfg: func() cfg.ModelConfig { return cfg.ModelConfig{Model: "fake-1"} },
		// 默认夹具里试跑直接通过；自愈那条链的用例会各自覆写 x.verifyRun。
		verifyRun: func(*workflow.Workflow, string) (string, string) {
			return workflow.RunOK, "试跑完成；本轮产出：周报已导出到 report.docx"
		},
	}, tasks
}

func expCtx(method, path, body string) (*services.Ctx, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	return services.NewCtx(rec, r, path, nil), rec
}

func expData(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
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

// ───────────────────────────── 用例 ─────────────────────────────

func TestExperienceCollectOnlyDoneTasks(t *testing.T) {
	conv := &expConvStub{
		chat: []*daosvc.MessageRow{
			{Role: clientmodel.RoleUser, Content: "整理本周周报并导出"},
			{Role: clientmodel.RoleAssistant, Content: "周报已导出到 report.docx"},
		},
		traces: []*daosvc.RoundTrace{{Round: 1, ToolsExecuted: `["doc_read","doc_write"]`}},
	}
	x, _ := expHandler(t, conv)
	ev, err := x.collect("w1", "s1", "")
	if err != nil {
		t.Fatalf("会话级提炼应成功：%v", err)
	}
	if ev.Source.TaskCount != 1 {
		t.Fatalf("只该收进 1 条 done 任务，实际 %d（failed/pending 混进来了）", ev.Source.TaskCount)
	}
	if ev.TaskText != "整理本周周报并导出" || ev.FinalAnswer != "周报已导出到 report.docx" {
		t.Fatalf("任务原文 / 最终答复没聚上来：%q / %q", ev.TaskText, ev.FinalAnswer)
	}
	if len(ev.Tools) != 2 || ev.Rounds != 1 {
		t.Fatalf("工具序列 / 轮数不对：%v / %d", ev.Tools, ev.Rounds)
	}
	if !strings.Contains(ev.Text, "【逐轮轨迹】") {
		t.Fatal("给模型的证据里缺逐轮轨迹段")
	}
	// 失败任务单独提炼必须被挡住：把失败尝试写成「推荐步骤」正好与需求相反。
	if _, err := x.collect("w1", "s1", "t2"); err == nil {
		t.Fatal("failed 任务不该被当成成功经验")
	}
	if _, err := x.collect("w1", "s2", ""); err == nil {
		t.Fatal("会话不存在时该报错")
	}
}

func TestExperienceSummarizeUsesLLMWhenAvailable(t *testing.T) {
	old := modelClientFactory
	modelClientFactory = func(mc cfg.ModelConfig) (spi.ModelClient, error) {
		return &expModelClient{content: "```json\n" +
			`{"title":"周报导出","summary":"先读后写","steps":["读取产出","生成文档"],"pitfalls":[],"tools":["doc_read","doc_write"]}` +
			"\n```"}, nil
	}
	t.Cleanup(func() { modelClientFactory = old })

	x, _ := expHandler(t, &expConvStub{})
	p, cause := x.summarize(&experienceEvidence{
		TaskText: "整理周报", Text: "【逐轮轨迹】\n- 第 1 轮：工具 [doc_read]",
		Tools: []string{"doc_read"}, Rounds: 1, FinalAnswer: "完成",
		Source: workflow.ExperienceSource{TaskText: "整理周报"},
	})
	if cause != "" || p.GeneratedBy != workflow.GeneratedByLLM {
		t.Fatalf("模型可用时应走 LLM 归纳，实际 by=%s cause=%q", p.GeneratedBy, cause)
	}
	if p.Title != "周报导出" || len(p.Steps) != 2 {
		t.Fatalf("模型产出没被采用：%+v", p)
	}
}

func TestExperienceSummarizeFallsBackToRules(t *testing.T) {
	cases := []struct {
		name string
		cli  func(cfg.ModelConfig) (spi.ModelClient, error)
	}{
		{"客户端起不来", func(cfg.ModelConfig) (spi.ModelClient, error) {
			return nil, errors.New("MODEL_NOT_CONFIGURED")
		}},
		{"调用报错", func(cfg.ModelConfig) (spi.ModelClient, error) {
			return &expModelClient{err: errors.New("timeout")}, nil
		}},
		{"输出不是 JSON", func(cfg.ModelConfig) (spi.ModelClient, error) {
			return &expModelClient{content: "我已完成归纳。"}, nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			old := modelClientFactory
			modelClientFactory = tc.cli
			t.Cleanup(func() { modelClientFactory = old })
			x, _ := expHandler(t, &expConvStub{})
			p, cause := x.summarize(&experienceEvidence{
				TaskText: "整理周报", Tools: []string{"doc_read"}, Rounds: 2,
				Source: workflow.ExperienceSource{TaskText: "整理周报"},
			})
			if p.GeneratedBy != workflow.GeneratedByRules || cause == "" {
				t.Fatalf("必须退到规则兜底并说出病因：by=%s cause=%q", p.GeneratedBy, cause)
			}
			if len(p.Steps) < 2 {
				t.Fatal("规则兜底仍要给出可用步骤")
			}
		})
	}
}

func TestExperienceCreatePersistsPlaybookWorkflow(t *testing.T) {
	x, _ := expHandler(t, &expConvStub{})
	body := `{"name":"周报导出经验","workerId":"w1","playbook":` +
		`{"version":1,"title":"周报导出","summary":"先读后写","steps":["读取产出","生成文档"],` +
		`"pitfalls":[],"tools":["doc_read"],"source":{"taskId":"t1","sessionId":"s1"},"generatedBy":"llm"}}`
	c, rec := expCtx(http.MethodPost, "/api/ai/workflows/experience", body)
	if err := x.create(c); err != nil {
		t.Fatalf("create: %v", err)
	}
	d := expData(t, rec)
	id, _ := d["id"].(string)
	if id == "" {
		t.Fatalf("回包没带工作流 id：%v", d)
	}
	nodes, _ := d["nodes"].([]any)
	// 线性流水线：聊天录入 → 必需的那次模型调用 → 上次的产出（核对基准）。
	if len(nodes) != 3 {
		t.Fatalf("生成的画布应 3 步（录入 / 模型 / 产出），实际 %d", len(nodes))
	}
	if d["format"] != workflow.FormatPipeline || d["pipelineModelCalls"] != float64(1) {
		t.Fatalf("回包没报出这是线性流水线 / 模型调用次数：%v", d)
	}
	for i, raw := range nodes {
		n, _ := raw.(map[string]any)
		cfg, _ := n["config"].(map[string]any)
		if _, ok := cfg[workflow.PipelineStepConfigKey]; !ok {
			t.Fatalf("节点 %d 没带那一步的真实数据：%v", i, n)
		}
		if s, _ := cfg[workflow.ReplayNodeConfigKey]; s != nil {
			t.Fatalf("节点 %d 还在带旧的 workloop 配置：%v", i, n)
		}
	}
	if d["hasInputNode"] != true || d["inputDefault"] == "" {
		t.Fatalf("回包没下发聊天录入的默认内容：%v", d)
	}
	// 2026-11-08 用户裁定：一次提炼落两条独立工作流（录制式 + 智能式），各自可跑可删。
	list, err := x.store.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("落库应恰好 2 条（录制式 + 智能式）：n=%d err=%v", len(list), err)
	}
	var main, smart *workflow.Workflow
	for i := range list {
		switch list[i].Name {
		case "周报导出经验":
			main = &list[i]
		case "周报导出经验·智能":
			smart = &list[i]
		}
	}
	if main == nil || smart == nil {
		t.Fatalf("两条流程的名称不对：%v", []string{list[0].Name, list[1].Name})
	}
	if d["id"] != main.ID {
		t.Fatalf("生成回包应指向录制式主流程：id=%v main=%s", d["id"], main.ID)
	}
	if d["smartWorkflowId"] != smart.ID || d["flowMode"] != "paired" {
		t.Fatalf("生成回包没带第二条智能流程：smartWorkflowId=%v mode=%v", d["smartWorkflowId"], d["flowMode"])
	}
	if workflow.FlowKindOf(main.Graph) != workflow.FlowKindRecorded ||
		workflow.FlowKindOf(smart.Graph) != workflow.FlowKindSmart {
		t.Fatalf("两条流程的 flowKind 没标对")
	}
	if raw, ok := main.Graph.Nodes[0].Config[workflow.JSONFlowConfigKey]; !ok {
		t.Fatal("主流程入口节点没挂 jsonflow 原文（用户要能核对结构化步骤与参数来源）")
	} else if m, ok := raw.(map[string]any); ok {
		for _, k := range []string{"thoughts", "dropped"} {
			if _, has := m[k]; has {
				t.Fatalf("入口节点 jsonflow 仍带着 %s（用户裁定推理过程不要）", k)
			}
		}
	}
	if _, ok := smart.Graph.Nodes[0].Config[workflow.JSONFlowPlanConfigKey]; !ok {
		t.Fatal("智能流程入口节点没挂 AI 整理结论")
	}
	p, ok := workflow.PlaybookFromWorkflow(main)
	if !ok || p.Title != "周报导出" {
		t.Fatalf("库里那行读不出经验：ok=%v p=%+v", ok, p)
	}
	if main.Trigger != workflow.TriggerManual || smart.Trigger != workflow.TriggerManual {
		t.Fatalf("两条都应是手动触发：main=%+v smart=%+v", main.Trigger, smart.Trigger)
	}
	// 坏 playbook 必须在写之前被挡下，不能往列表里塞一条空壳。
	c2, rec2 := expCtx(http.MethodPost, "/api/ai/workflows/experience", `{"playbook":{"version":1,"steps":[]}}`)
	_ = x.create(c2)
	if rec2.Code == http.StatusOK {
		t.Fatal("没有步骤的 playbook 不该被保存")
	}
}

// 生成时轨迹读不出来：整体替换后**绝不回落**到旧的 workloop 配置图或 SOP 文字图。
// 必须明确报 400、把病因交给界面，并且一条空壳都不许落库。
func TestExperienceCreateRefusesLegacyFallbackWhenTrajectoryIsLost(t *testing.T) {
	conv := &expConvStub{traces: []*daosvc.RoundTrace{{Round: 1, ToolsExecuted: `["doc_read"]`}}}
	x, _ := expHandler(t, conv)
	c, rec := expCtx(http.MethodPost, "/api/ai/workflows/experience/preview",
		`{"workerId":"w1","sessionId":"s1","taskId":"t1"}`)
	if err := x.preview(c); err != nil {
		t.Fatalf("preview: %v", err)
	}
	if expData(t, rec)["replayAvailable"] != true {
		t.Fatal("预览这一趟本该整理出流水线，用例前提不成立")
	}
	// 生成那一刻节点运行 DAO 坏了：旧版会悄悄退化成「文字经验 + 配置图」并回 200。
	x.nodeRuns = &expNodeRunsStub{err: errors.New("节点运行 DAO 临时读不出来")}
	body := `{"name":"轨迹丢了的经验","workerId":"w1","playbook":` +
		`{"version":1,"title":"周报","summary":"先读后写","steps":["读","写"],` +
		`"source":{"workerId":"w1","sessionId":"s1","taskText":"整理周报"},"generatedBy":"rules"}}`
	c2, rec2 := expCtx(http.MethodPost, "/api/ai/workflows/experience", body)
	if err := x.create(c2); err != nil {
		t.Fatalf("create: %v", err)
	}
	if rec2.Code == http.StatusOK {
		t.Fatal("没有逐步数据就不该生成一条会让模型重新思考的旧图")
	}
	if !strings.Contains(rec2.Body.String(), "节点运行 DAO 临时读不出来") {
		t.Fatalf("降级没点名病因：%s", rec2.Body.String())
	}
	list, err := x.store.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("失败那一次不许落库：n=%d err=%v", len(list), err)
	}
}

func TestExperienceApplyIsIdempotentAndRemovable(t *testing.T) {
	conv := &expConvStub{}
	x, _ := expHandler(t, conv)
	p := workflow.PlaybookFromRules(workflow.ExperienceRuleInput{
		TaskText: "整理周报", Tools: []string{"doc_read"}, Rounds: 2,
		Source: workflow.ExperienceSource{TaskText: "整理周报"},
	})
	w, err := workflow.NewExperienceWorkflow("周报经验", "w1", "", p)
	if err != nil {
		t.Fatalf("NewExperienceWorkflow: %v", err)
	}
	if err := x.store.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}

	apply := func(remove bool) map[string]any {
		t.Helper()
		body := `{"workflowId":"` + w.ID + `","sessionId":"s1","remove":` + boolText(remove) + `}`
		c, rec := expCtx(http.MethodPost, "/api/ai/workflows/experience/apply", body)
		if err := x.apply(c); err != nil {
			t.Fatalf("apply: %v", err)
		}
		return expData(t, rec)
	}

	d1 := apply(false)
	if d1["applied"] != true || len(conv.appended) != 1 {
		t.Fatalf("应用应落一条指引：%v / %d 条", d1, len(conv.appended))
	}
	first := conv.appended[0]
	if first.Role != clientmodel.RoleSystem || !first.InContext ||
		!workflow.ExperienceMarkerMatch(first.Content) {
		t.Fatalf("指引必须是进上下文的 system 行且带标记：%+v", first)
	}
	// 第二次应用：旧的软移出、新的写入，上下文里始终只有一条，不会越堆越多。
	apply(false)
	if len(conv.appended) != 2 || len(conv.inCtx) != 1 {
		t.Fatalf("重复应用应折叠旧行：appended=%d inCtx=%d", len(conv.appended), len(conv.inCtx))
	}
	if !strings.Contains(conv.folded[0], first.ID) {
		t.Fatalf("被移出的应是第一条指引，实际 %v", conv.folded)
	}
	// 撤销：不再写新行，上下文里一条都不留（但原文仍在 appended 里 = 气泡仍可见）。
	apply(true)
	if len(conv.inCtx) != 0 || len(conv.appended) != 2 {
		t.Fatalf("撤销后上下文应为空且不追加：inCtx=%d appended=%d", len(conv.inCtx), len(conv.appended))
	}
	// 手建的普通工作流不能应用。
	plain := &workflow.Workflow{Name: "手建", Trigger: workflow.TriggerManual}
	if err := x.store.Save(plain); err != nil {
		t.Fatalf("Save plain: %v", err)
	}
	c3, rec3 := expCtx(http.MethodPost, "/api/ai/workflows/experience/apply",
		`{"workflowId":"`+plain.ID+`","sessionId":"s1"}`)
	_ = x.apply(c3)
	if rec3.Code == http.StatusOK {
		t.Fatal("普通工作流不该被当成经验应用")
	}
}

// 2026-11-09 用户裁定：提炼**允许读**当前 agentloop 画布的配置（模型 / 提示词 / 迭代上限），
// 但**绝不许把画布整份固化成产物**。这条钉两件事：
//
//	① 回包 loopCanvas 确实来自画布快照（切换画布会变）；
//	② 产物仍是按真实轨迹整理出来的线性流水线：3 步、无回边、节点不带 workloop 配置。
//
// 旧的反向约束「预览 / 生成一次都不许读画布」已被这次裁定取代：读配置不等于固化图。
func TestExperienceSolidifiesTrajectoryNotCanvas(t *testing.T) {
	snap := &loopdao.GraphSnapshot{
		Mode: "strict", LoopType: "standard", MaxIterations: 18,
		Nodes: []*loopdao.LoopNode{
			{ID: "a1", WorkerID: "w0", Type: loopdao.LoopNodeStart, TaskDesc: "开始"},
			{ID: "a2", WorkerID: "w0", Type: loopdao.LoopNodeModel, TaskDesc: "成稿",
				WorkSystemPrompt: "按周报格式写", WorkConfigJSON: `{"tools":{"enabled":false}}`},
			{ID: "a3", WorkerID: "w0", Type: loopdao.LoopNodeEnd, TaskDesc: "结束"},
		},
		Edges: []*loopdao.LoopEdge{
			{ID: "b1", WorkerID: "w0", FromNode: "a1", ToNode: "a2", Seq: 1},
			{ID: "b2", WorkerID: "w0", FromNode: "a2", ToNode: "a3", Seq: 1},
		},
	}
	x, _ := expHandler(t, &expConvStub{
		traces: []*daosvc.RoundTrace{{Round: 1, ToolsExecuted: `["doc_read"]`}},
		chat: []*daosvc.MessageRow{
			{Role: clientmodel.RoleUser, Content: "整理本周周报并导出"},
			{Role: clientmodel.RoleAssistant, Content: "周报已导出到 report.docx"},
		},
	})
	var asked []string
	x.graphOf = func(w string) (*loopdao.GraphSnapshot, error) {
		asked = append(asked, w)
		return snap, nil
	}

	c, rec := expCtx(http.MethodPost, "/api/ai/workflows/experience/preview",
		`{"workerId":"w1","sessionId":"s1","taskId":"t1"}`)
	if err := x.preview(c); err != nil {
		t.Fatalf("preview: %v", err)
	}
	d := expData(t, rec)
	if d["replayAvailable"] != true || d["pipelineSteps"] != float64(3) ||
		d["pipelineModelCalls"] != float64(1) || d["pipelineToolCalls"] != float64(0) {
		t.Fatalf("预览没报出线性流水线的逐步读数：%v", d)
	}
	if len(asked) != 1 || asked[0] != "w1" {
		t.Fatalf("预览要按会话员工读一次画布配置档案：%v", asked)
	}
	lc, _ := d["loopCanvas"].(map[string]any)
	if lc["source"] != "canvas" || lc["nodeCount"] != float64(3) ||
		lc["loopType"] != "standard" || lc["maxRounds"] != float64(12) {
		t.Fatalf("预览回包没报出画布档案（或迭代上限折算错）：%v", lc)
	}

	// 轨迹按会话所属员工读（w1），执行可以指派给另一位员工（w2）。
	body := `{"name":"周报调用流水线","workerId":"w2","playbook":` +
		`{"version":1,"title":"周报导出","summary":"先读后写","steps":["读","写"],` +
		`"pitfalls":[],"tools":["doc_read"],"source":{"workerId":"w1","sessionId":"s1","taskText":"整理周报"},` +
		`"generatedBy":"llm"}}`
	c2, rec2 := expCtx(http.MethodPost, "/api/ai/workflows/experience", body)
	if err := x.create(c2); err != nil {
		t.Fatalf("create: %v", err)
	}
	d2 := expData(t, rec2)
	if len(asked) < 2 {
		t.Fatalf("生成也要读一次画布配置（切换画布要真实生效）：%v", asked)
	}
	lc2, _ := d2["loopCanvas"].(map[string]any)
	if lc2["source"] != "canvas" || lc2["nodeCount"] != float64(3) {
		t.Fatalf("生成回包没报出本次采用的画布：%v", lc2)
	}
	if d2["format"] != workflow.FormatPipeline || d2["pipelineSteps"] != float64(3) ||
		d2["pipelineModelCalls"] != float64(1) {
		t.Fatalf("生成回包没报出线性流水线形状：%v", d2)
	}
	nodes, _ := d2["nodes"].([]any)
	if len(nodes) != 3 {
		t.Fatalf("流水线应 3 步（录入 / 模型 / 产出），实际 %d", len(nodes))
	}
	inputNodes := 0
	for i, raw := range nodes {
		n, _ := raw.(map[string]any)
		typ, _ := n["type"].(string)
		cfg, _ := n["config"].(map[string]any)
		if typ == workflow.NodeInput {
			inputNodes++
			if s, _ := cfg[workflow.InputConfigKey].(string); strings.TrimSpace(s) == "" {
				t.Fatalf("聊天录入节点没存默认内容：%v", n)
			}
		} else if !strings.HasPrefix(typ, workflow.PipelineTypePrefix) {
			t.Fatalf("节点 %d 不是流水线步骤：%v", i, n["type"])
		}
		if _, ok := cfg[workflow.PipelineStepConfigKey]; !ok {
			t.Fatalf("节点 %d 没带那一步的真实数据：%v", i, n)
		}
		if _, ok := cfg[workflow.ReplayNodeConfigKey]; ok {
			t.Fatalf("节点 %d 还在带旧的 workloop 配置：%v", i, n)
		}
	}
	if inputNodes != 1 {
		t.Fatalf("聊天录入节点应恰好 1 枚，实际 %d", inputNodes)
	}
	edges, _ := d2["edges"].([]any)
	if len(edges) != 2 {
		t.Fatalf("3 步流水线只能有 2 条边且无回边，实际 %d", len(edges))
	}
	for i, raw := range edges {
		e, _ := raw.(map[string]any)
		from, _ := e["from"].(string)
		to, _ := e["to"].(string)
		if from == to {
			t.Fatalf("第 %d 条边是自环（workloop 回边）：%v", i, e)
		}
	}

	id, _ := d2["id"].(string)
	w, err := x.store.Get(id)
	if err != nil || w == nil {
		t.Fatalf("读不回生成的工作流：err=%v", err)
	}
	if workflow.WorkflowFormat(w) != workflow.FormatPipeline || !workflow.IsPipelineWorkflow(w) {
		t.Fatal("落库后不再是线性流水线")
	}
	if w.WorkerID != "w2" {
		t.Fatalf("执行员工应是新选的那位：%s", w.WorkerID)
	}
	back, err := workflow.PipelineFromWorkflow(w)
	if err != nil || back == nil || len(back.Steps) != 3 {
		t.Fatalf("流水线往返丢了：err=%v bp=%+v", err, back)
	}
	if !strings.Contains(back.Steps[1].Request, `"role":"user"`) {
		t.Fatalf("模型那一步没带完整实发 request：%s", back.Steps[1].Request)
	}
}

func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// 编译期确认桩确实满足接口（嵌入接口容易在漏方法时静默通过）。
var _ daosvc.ITaskDao = (*expTaskStub)(nil)
var _ daosvc.IConversationDao = (*expConvStub)(nil)
var _ daosvc.IWorkerSessionDao = (*expSessionStub)(nil)
var _ spi.ModelClient = (*expModelClient)(nil)
