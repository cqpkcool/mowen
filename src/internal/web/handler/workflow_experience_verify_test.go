package handler

// 生成前「试跑 → 错误反馈给 LLM → 补丁调整 → 再试跑」的回归。
// 钉住三件容易悄悄退化的事：跑通前不许落库、补丁只许动工具步骤、跑不通要把病因交回界面。

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/spi"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

func fixBlueprintForTest() *workflow.PipelineBlueprint {
	return &workflow.PipelineBlueprint{
		Steps: []workflow.PipelineStep{
			{Seq: 0, Kind: workflow.StepKindInput, Label: "聊天录入", Text: "整理周报"},
			{Seq: 1, Kind: workflow.StepKindTool, Label: "执行命令", Tool: "run_terminal_cmd",
				Args: map[string]string{"command": "echo ok"}},
			{Seq: 2, Kind: workflow.StepKindModel, Label: "生成答复",
				Request: `{"messages":[{"role":"user","content":"整理周报"}]}`},
			{Seq: 3, Kind: workflow.StepKindOutput, Label: "上次的产出", Text: "周报已生成"},
		},
		Cleanup: workflow.PipelineCleanup{ToolCalls: 1, ModelCalls: 1},
	}
}

func fixPlaybookForTest() *workflow.ExperiencePlaybook {
	return &workflow.ExperiencePlaybook{
		Version: 1, Title: "周报", Steps: []string{"读产出", "生成文档"},
		Source:      workflow.ExperienceSource{TaskText: "整理周报"},
		GeneratedBy: workflow.GeneratedByLLM,
	}
}

func withFixModel(t *testing.T, content string) {
	t.Helper()
	old := modelClientFactory
	modelClientFactory = func(cfg.ModelConfig) (spi.ModelClient, error) {
		return &expModelClient{content: content}, nil
	}
	t.Cleanup(func() { modelClientFactory = old })
}

func TestParsePipelineFix_AcceptsFenceAndRejectsBadOps(t *testing.T) {
	fix, err := parsePipelineFix("这是修复方案：\n```json\n" +
		`{"reason":"工具没装配","actions":[{"op":"drop","seq":1}]}` + "\n```")
	if err != nil || len(fix.Actions) != 1 || fix.Actions[0].Op != "drop" {
		t.Fatalf("围栏里的补丁没解析出来：%+v / %v", fix, err)
	}
	for _, raw := range []string{
		`{"reason":"x","actions":[]}`,
		`{"reason":"x","actions":[{"op":"rewrite_everything","seq":1}]}`,
		`我已完成修复。`,
	} {
		if _, err := parsePipelineFix(raw); err == nil {
			t.Fatalf("不该放过的补丁：%s", raw)
		}
	}
}

func TestApplyPipelineFix_OnlyTouchesToolSteps(t *testing.T) {
	steps := fixBlueprintForTest().Steps
	out, err := applyPipelineFix(steps, &pipelineFix{Actions: []pipelineFixAction{
		{Op: "set_args", Seq: 1, Args: map[string]string{"command": "echo fixed"}},
	}})
	if err != nil || out[1].Args["command"] != "echo fixed" {
		t.Fatalf("set_args 没生效：%+v / %v", out, err)
	}
	// 越界、动模型步、删到没有产出，三样都要整份拒绝。
	for _, a := range []pipelineFixAction{
		{Op: "drop", Seq: 99},
		{Op: "drop", Seq: 2}, // model
		{Op: "set_tool", Seq: 1, Tool: "bad name!"},
	} {
		if _, err := applyPipelineFix(steps, &pipelineFix{Actions: []pipelineFixAction{a}}); err == nil {
			t.Fatalf("越权补丁没被挡下：%+v", a)
		}
	}
	dropped, err := applyPipelineFix(steps, &pipelineFix{
		Actions: []pipelineFixAction{{Op: "drop", Seq: 1}},
	})
	if err != nil || len(dropped) != 3 || dropped[1].Kind != workflow.StepKindModel {
		t.Fatalf("drop 之后要重编号且保住模型步：%+v / %v", dropped, err)
	}
	for i, s := range dropped {
		if s.Seq != i {
			t.Fatalf("drop 后 seq 没重排：%d 步 seq=%d", i, s.Seq)
		}
	}
}

// 核心：第一次试跑栽在「后台任务系统未初始化」→ 病因回灌模型 → 模型 drop 那一格 → 第二次跑通。
func TestVerifyAndHeal_FeedsFailureBackToLLMUntilItRuns(t *testing.T) {
	x, _ := expHandler(t, &expConvStub{})
	withFixModel(t, `{"reason":"这一步依赖的后台任务系统当前不可用，去掉它",`+
		`"actions":[{"op":"drop","seq":1}]}`)

	calls := 0
	var seen []string
	x.verifyRun = func(w *workflow.Workflow, input string) (string, string) {
		calls++
		seen = append(seen, input)
		if calls == 1 {
			return workflow.RunFailed, "第 2 步工具「run_terminal_cmd」失败：后台任务系统未初始化，无法执行命令"
		}
		return workflow.RunOK, "执行完成；本轮产出：周报已生成"
	}
	w := &workflow.Workflow{ID: "wf-fix", Name: "周报流水线", WorkerID: "w1"}
	bp := fixBlueprintForTest()
	got, rep, cause := x.verifyAndHeal(w, bp, fixPlaybookForTest(),
		&experienceEvidence{TaskText: "整理周报"})
	if cause != "" || got == nil {
		t.Fatalf("调整后应该跑通，实得 cause=%s", cause)
	}
	if rep.Attempts != 2 || len(rep.Adjustments) != 1 ||
		!strings.Contains(rep.Adjustments[0], "后台任务系统当前不可用") {
		t.Fatalf("验证账不对：%+v", rep)
	}
	if len(bp.Steps) != 3 || bp.Cleanup.ToolCalls != 0 {
		t.Fatalf("补丁没落到蓝图上：steps=%d tools=%d", len(bp.Steps), bp.Cleanup.ToolCalls)
	}
	if len(w.Graph.Nodes) != 3 || len(w.Graph.Edges) != 2 {
		t.Fatalf("落库那份画布没按调整后的步骤重建：nodes=%d edges=%d",
			len(w.Graph.Nodes), len(w.Graph.Edges))
	}
	if len(seen) != 2 || seen[0] != "整理周报" || seen[1] != "整理周报" {
		t.Fatalf("两轮试跑的入口文本该都是原任务：%v", seen)
	}
}

// 始终跑不通：不许落库，且要把最后一次病因与模型调整记录交回界面。
func TestVerifyAndHeal_NeverSilentlyDeliversBrokenWorkflow(t *testing.T) {
	x, _ := expHandler(t, &expConvStub{})
	withFixModel(t, `{"reason":"再换个参数","actions":[{"op":"set_args","seq":1,`+
		`"args":{"command":"echo retry"}}]}`)
	calls := 0
	x.verifyRun = func(*workflow.Workflow, string) (string, string) {
		calls++
		return workflow.RunFailed, "第 2 步工具「run_terminal_cmd」失败：命令被沙箱拒绝"
	}
	w := &workflow.Workflow{ID: "wf-broken", Name: "跑不通的流水线", WorkerID: "w1"}
	_, rep, cause := x.verifyAndHeal(w, fixBlueprintForTest(), fixPlaybookForTest(),
		&experienceEvidence{TaskText: "整理周报"})
	if cause == "" || !strings.Contains(cause, "没有落库") ||
		!strings.Contains(cause, "命令被沙箱拒绝") {
		t.Fatalf("失败病因没交回界面：%s", cause)
	}
	if rep.Attempts != maxVerifyAttempts || calls != maxVerifyAttempts {
		t.Fatalf("试跑轮次该有上限：attempts=%d calls=%d", rep.Attempts, calls)
	}
}

// 生成链路级回归：一次性 ref 必须在「落库前那一次试跑」的画布里就已经换好，
// 而不是等试跑报 Unknown ref 再靠自愈补救。现场那条 38 步流水线正是因为第 1 轮
// 白跑、后两轮又拿不到模型补丁，才 3 次全废。
func TestVerifyAndHeal_RelocatesStaleRefsBeforeFirstTrial(t *testing.T) {
	x, _ := expHandler(t, &expConvStub{})
	calls := 0
	x.verifyRun = func(w *workflow.Workflow, input string) (string, string) {
		calls++
		raw, _ := json.Marshal(w.Graph)
		if strings.Contains(string(raw), "@e218") || strings.Contains(string(raw), "@e187") {
			return workflow.RunFailed, "画布里还带着一次性快照 ref"
		}
		if !strings.Contains(string(raw), "find role textbox") {
			return workflow.RunFailed, "画布里没有可重放的语义定位"
		}
		return workflow.RunOK, "执行完成；本轮产出：第 1 页 Java 职位"
	}
	bp := &workflow.PipelineBlueprint{Steps: refStepsForTest(),
		Cleanup: workflow.PipelineCleanup{ToolCalls: 3}}
	ev := &experienceEvidence{TaskText: "打开51job搜索java相关工作",
		Source: workflow.ExperienceSource{WorkerID: "w1"}}
	w := &workflow.Workflow{ID: "wf-ref", Name: "51job 搜索 Java", WorkerID: "w1"}
	got, rep, cause := x.verifyAndHeal(w, bp, fixPlaybookForTest(), ev)
	if cause != "" || got == nil {
		t.Fatalf("第 1 轮就该跑通：cause=%s", cause)
	}
	if calls != 1 || rep.Attempts != 1 {
		t.Fatalf("不该白跑一轮再自愈：calls=%d attempts=%d", calls, rep.Attempts)
	}
	if !strings.Contains(strings.Join(rep.Adjustments, " / "), "可重放的语义定位") {
		t.Fatalf("验证账没记下这次归一：%+v", rep.Adjustments)
	}
}

// 生成接口：跑不通回 400 且库里一条不留；跑通回包带验证账。
func TestExperienceCreate_VerifyGateAndReport(t *testing.T) {
	body := `{"name":"周报导出经验","workerId":"w1","playbook":` +
		`{"version":1,"title":"周报导出","summary":"先读后写","steps":["读取产出","生成文档"],` +
		`"pitfalls":[],"tools":["doc_read"],"source":{"taskId":"t1","sessionId":"s1"},"generatedBy":"llm"}}`

	bad, _ := expHandler(t, &expConvStub{})
	withFixModel(t, `{"reason":"换个参数","actions":[{"op":"set_args","seq":1,`+
		`"args":{"path":"."}}]}`)
	bad.verifyRun = func(*workflow.Workflow, string) (string, string) {
		return workflow.RunFailed, "第 2 步工具失败：环境没装配"
	}
	c, rec := expCtx("POST", "/api/ai/workflows/experience", body)
	if err := bad.create(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "EXPERIENCE_VERIFY_FAILED") {
		t.Fatalf("没跑通该回 400：code=%d body=%s", rec.Code, rec.Body.String())
	}
	list, err := bad.store.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("没跑通不许落库：n=%d err=%v", len(list), err)
	}

	good, _ := expHandler(t, &expConvStub{})
	c2, rec2 := expCtx("POST", "/api/ai/workflows/experience", body)
	if err := good.create(c2); err != nil {
		t.Fatal(err)
	}
	d := expData(t, rec2)
	if d["verified"] != true || d["verifyAttempts"] != float64(1) ||
		d["verifySummary"] == nil || d["verifyAdjustments"] == nil {
		t.Fatalf("生成回包缺验证账：%v", d)
	}
}

// 2026-11-08 现场：修复器只认全局默认模型 127.0.0.1:3425（没启动），
// 员工那台内网模型明明可用，3 轮自愈全是同一条 connection refused。
// 现在候选按「会话员工 → 全局默认」逐个真调，连不上就换下一份。
func TestAskPipelineFix_FallsBackFromDeadModelToUsableOne(t *testing.T) {
	dead := cfg.ModelConfig{Model: "dead-3425", BaseURL: "http://127.0.0.1:3425/v1"}
	live := cfg.ModelConfig{Model: "live-intranet", BaseURL: "http://192.168.8.223:8883/v1"}
	x, _ := expHandler(t, &expConvStub{})
	x.workerModelOf = func(string) cfg.ModelConfig { return dead }
	x.modelCfg = func() cfg.ModelConfig { return live }

	old := modelClientFactory
	t.Cleanup(func() { modelClientFactory = old })
	var seen []string
	modelClientFactory = func(mc cfg.ModelConfig) (spi.ModelClient, error) {
		seen = append(seen, mc.Model)
		if mc.Model == dead.Model {
			return &expModelClient{err: fmt.Errorf("dial tcp 127.0.0.1:3425: connectex: refused")}, nil
		}
		return &expModelClient{content: `{"reason":"一次性 ref 换成语义定位",` +
			`"actions":[{"op":"set_args","seq":1,"args":{"command":"echo fixed"}}]}`}, nil
	}

	fix, cause := x.askPipelineFix(fixBlueprintForTest(), "✗ Unknown ref: e218",
		&experienceEvidence{TaskText: "整理周报"}, nil, "w1")
	if cause != "" || fix == nil {
		t.Fatalf("第二份模型可用时不该整轮放弃：cause=%s fix=%+v", cause, fix)
	}
	if len(seen) != 2 || seen[0] != dead.Model || seen[1] != live.Model {
		t.Fatalf("没按「员工 → 全局默认」逐个尝试：%v", seen)
	}
	if len(fix.Actions) != 1 || fix.Actions[0].Op != "set_args" {
		t.Fatalf("拿到的不是第二份模型给的补丁：%+v", fix)
	}
}

// 全部候选都连不上：病因要点名「试过哪几份」，不能只留一句含糊的「调用失败」。
func TestAskPipelineFix_ReportsAllCandidatesWhenEveryModelIsDead(t *testing.T) {
	a := cfg.ModelConfig{Model: "m-a", BaseURL: "http://127.0.0.1:3401/v1"}
	b := cfg.ModelConfig{Model: "m-b", BaseURL: "http://127.0.0.1:3402/v1"}
	x, _ := expHandler(t, &expConvStub{})
	x.workerModelOf = func(string) cfg.ModelConfig { return a }
	x.modelCfg = func() cfg.ModelConfig { return b }

	old := modelClientFactory
	t.Cleanup(func() { modelClientFactory = old })
	modelClientFactory = func(cfg.ModelConfig) (spi.ModelClient, error) {
		return &expModelClient{err: fmt.Errorf("connection refused")}, nil
	}
	_, cause := x.askPipelineFix(fixBlueprintForTest(), "第 2 步工具失败",
		&experienceEvidence{TaskText: "整理周报"}, nil, "w1")
	if !strings.Contains(cause, "修复模型调用失败") ||
		!strings.Contains(cause, "m-a") || !strings.Contains(cause, "m-b") {
		t.Fatalf("模型全挂时病因要列出试过的候选：%s", cause)
	}
}
