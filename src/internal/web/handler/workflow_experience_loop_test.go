package handler

// 「提炼 agentloop + 确定性自愈」的回归。
// 重点钉住 2026-11-08 那次现场：模型连不上（127.0.0.1:3425 refused）时，
// 不许再出现「3 次试跑全是同一条坏流水线原样重跑」，也不许把环境绑定的绝对路径
// 原样带进试跑。

import (
	"fmt"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

func loopStepsForTest() []workflow.PipelineStep {
	return []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Label: "聊天录入", Text: "整理周报"},
		{Seq: 1, Kind: workflow.StepKindModel, Label: "生成答复",
			Request:  `{"messages":[{"role":"user","content":"整理周报"}]}`,
			Response: `{"content":"周报已生成"}`},
		{Seq: 2, Kind: workflow.StepKindOutput, Label: "上次的产出", Text: "周报已生成"},
	}
}

func loopAnswerJSON() string {
	return `{"steps":[{"seq":0,"kind":"input","text":"整理周报"},` +
		`{"seq":1,"kind":"model","request":"{\"messages\":[]}","response":"{\"content\":\"周报已生成\"}"},` +
		`{"seq":2,"kind":"output","text":"周报已生成"}],"reason":"删掉两格列目录的摸索步骤"}`
}

// 现场复刻：初稿摘要把 request 截到 200 字加「…」，模型照抄回来。
// 不继承完整原文的话 pipelineChatRequest 会把截断 JSON 解析成空对象，试跑直接报
// 「固化数据里是空的」（2026-11-08 e2e B1 实测）。
func TestHydrateRefinedSteps_InheritsFullRequestFromDraft(t *testing.T) {
	fullReq := `{"model":"fake-1","messages":[{"role":"user","content":"` +
		strings.Repeat("整理周报并导出成文档", 40) + `"}]}`
	fullResp := `{"content":"` + strings.Repeat("周报已生成", 30) + `"}`
	draft := []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "整理周报"},
		{Seq: 1, Kind: workflow.StepKindModel, Request: fullReq, Response: fullResp},
		{Seq: 2, Kind: workflow.StepKindOutput, Text: "周报已生成"},
	}
	refined := []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "整理周报"},
		{Seq: 1, Kind: workflow.StepKindModel, Request: fullReq[:200] + "…", Response: "…"},
		{Seq: 2, Kind: workflow.StepKindOutput, Text: "周报已生成"},
	}
	got := hydrateRefinedSteps(refined, draft)
	if got[1].Request != fullReq || got[1].Response != fullResp {
		t.Fatalf("实发 request/response 没从初稿继承完整原文：req=%d resp=%d",
			len(got[1].Request), len(got[1].Response))
	}
	// 工具步骤是模型真正要改的地方，一格都不该被覆盖。
	withTool := hydrateRefinedSteps([]workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput},
		{Seq: 1, Kind: workflow.StepKindTool, Tool: "doc_write",
			Args: map[string]string{"path": "report.docx"}},
		{Seq: 2, Kind: workflow.StepKindModel, Request: "×"},
	}, draft)
	if withTool[1].Args["path"] != "report.docx" || withTool[2].Request != fullReq {
		t.Fatalf("工具参数被误改 / 模型步没补原文：%+v", withTool)
	}
}

func TestParseRefineAnswer_AcceptsFenceAndRejectsBrokenShapes(t *testing.T) {
	steps, reason, err := parseRefineAnswer("整理好了：\n```json\n" + loopAnswerJSON() + "\n```")
	if err != nil || len(steps) != 3 || !strings.Contains(reason, "列目录") {
		t.Fatalf("围栏里的最终答案没解析出来：%+v / %v", steps, err)
	}
	for i, s := range steps {
		if s.Seq != i {
			t.Fatalf("seq 没重排：%d 步 seq=%d", i, s.Seq)
		}
	}
	bad := []string{
		`{"steps":[{"seq":0,"kind":"input","text":"x"}],"reason":"少了产出"}`,
		`{"steps":[{"seq":0,"kind":"model","request":"{}"}],"reason":"入口不是 input"}`,
		`{"steps":[{"seq":0,"kind":"input","text":"x"},{"seq":1,"kind":"tool"}],"reason":"工具没名字"}`,
		`{"steps":[{"seq":0,"kind":"input","text":"x"},{"seq":1,"kind":"fly"}],"reason":"怪 kind"}`,
		`我已完成提炼。`,
	}
	for _, raw := range bad {
		if _, _, err := parseRefineAnswer(raw); err == nil {
			t.Fatalf("不该放行的最终答案：%s", raw)
		}
	}
}

func TestExperienceRefiner_MultiRoundToolCallsThenFinalAnswer(t *testing.T) {
	round := 0
	r := &experienceRefiner{
		chat: func(cr *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
			round++
			if cr.Tools == nil || len(cr.Tools) == 0 {
				t.Fatal("提炼 agentloop 没把四枚工具声明给模型")
			}
			if round == 1 {
				return &clientmodel.ChatResponse{
					FinishReason: clientmodel.FinishToolCalls,
					ToolCalls: []clientmodel.ToolCall{{
						ID: "call-1", Type: "function", Name: "experience_read_trajectory",
						Arguments: `{"workerId":"w1","taskId":"t1"}`,
					}},
				}, nil
			}
			return &clientmodel.ChatResponse{Content: loopAnswerJSON()}, nil
		},
		specs: jsonx.NewArray(),
		invoke: func(name string, args jsonx.Object) (string, error) {
			if name != "experience_read_trajectory" || args.Str("taskId") != "t1" {
				t.Fatalf("工具调用参数没递到：%s / %v", name, args)
			}
			return `{"ok":true,"nodeRuns":38}`, nil
		},
	}
	// specs 空数组会被 ChatRequest.ToJSON 丢掉，这里补一枚占位 spec 让协议形状成立。
	r.specs.Add(jsonx.NewObject().Put("type", "function"))
	got := r.Refine(refineInput{WorkerID: "w1", TaskID: "t1", Draft: loopStepsForTest()})
	if got.Cause != "" || len(got.Steps) != 3 {
		t.Fatalf("多轮提炼没收敛：%+v", got)
	}
	if got.Rounds != 2 || got.ToolCalls != 1 || len(got.Notes) < 2 {
		t.Fatalf("轮次/工具调用/过程记录不对：%+v", got)
	}
	if !strings.Contains(strings.Join(got.Notes, "\n"), "experience_read_trajectory") {
		t.Fatalf("工具调用没记进过程：%v", got.Notes)
	}
}

func TestExperienceRefiner_VerifyToolIsHardLimited(t *testing.T) {
	invoked, round := 0, 0
	r := &experienceRefiner{
		chat: func(*clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
			round++
			if round <= 3 {
				return &clientmodel.ChatResponse{
					FinishReason: clientmodel.FinishToolCalls,
					ToolCalls: []clientmodel.ToolCall{{
						ID: fmt.Sprintf("call-%d", round), Type: "function",
						Name: "experience_verify_pipeline", Arguments: `{"steps":"[]"}`,
					}},
				}, nil
			}
			return &clientmodel.ChatResponse{Content: loopAnswerJSON()}, nil
		},
		specs: jsonx.NewArray(),
		invoke: func(string, jsonx.Object) (string, error) {
			invoked++
			return `{"ok":true,"status":"ok"}`, nil
		},
	}
	got := r.Refine(refineInput{Draft: loopStepsForTest()})
	if invoked != experienceLoopVerifyBudget {
		t.Fatalf("试跑工具会真调流水线，硬限 %d 次，实得 %d", experienceLoopVerifyBudget, invoked)
	}
	if got.Cause != "" || len(got.Steps) != 3 {
		t.Fatalf("拦住超额试跑后仍要收敛：%+v", got)
	}
}

func TestExperienceModelCandidates_PrimaryThenFallbackAndDedup(t *testing.T) {
	primary := cfg.ModelConfig{Provider: "openai", Model: "local-a", BaseURL: "http://127.0.0.1:3425/v1"}
	fallback := cfg.ModelConfig{Provider: "openai", Model: "fake-1", BaseURL: "http://127.0.0.1:8489/v1"}
	x := &WorkflowExperienceHandler{
		modelCfg:      func() cfg.ModelConfig { return fallback },
		workerModelOf: func(string) cfg.ModelConfig { return primary },
	}
	got := x.experienceModelCandidates("w1")
	if len(got) != 2 || got[0].Model != "local-a" || got[1].Model != "fake-1" {
		t.Fatalf("候选顺序该是「会话员工 → 全局默认」：%+v", got)
	}
	x.workerModelOf = func(string) cfg.ModelConfig { return fallback }
	if same := x.experienceModelCandidates("w1"); len(same) != 1 {
		t.Fatalf("两份相同配置要去重：%+v", same)
	}
	x.modelCfg = func() cfg.ModelConfig { return cfg.ModelConfig{} }
	x.workerModelOf = func(string) cfg.ModelConfig { return cfg.ModelConfig{} }
	if none := x.experienceModelCandidates("w1"); len(none) != 0 {
		t.Fatalf("Usable()=false 的配置不许进候选：%+v", none)
	}
}

type loopProbeClient struct {
	spi.ModelClient // 只需覆盖 Chat；其余方法由嵌入的 nil 接口占位（同 expModelClient 口径）
	fail            bool
	hit             *int
}

func (c *loopProbeClient) Chat(_ *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
	if c.hit != nil {
		(*c.hit)++
	}
	if c.fail {
		return nil, fmt.Errorf("dial tcp 127.0.0.1:3425: connectex: refused")
	}
	return &clientmodel.ChatResponse{Content: loopAnswerJSON()}, nil
}

func TestNewRefineChat_FallsBackWhenPrimaryModelIsDown(t *testing.T) {
	primary := cfg.ModelConfig{Provider: "openai", Model: "local-a", BaseURL: "http://127.0.0.1:3425/v1"}
	fallback := cfg.ModelConfig{Provider: "openai", Model: "fake-1", BaseURL: "http://127.0.0.1:8489/v1"}
	x := &WorkflowExperienceHandler{
		modelCfg:      func() cfg.ModelConfig { return fallback },
		workerModelOf: func(string) cfg.ModelConfig { return primary },
	}
	old := modelClientFactory
	failHits, okHits := 0, 0
	modelClientFactory = func(mc cfg.ModelConfig) (spi.ModelClient, error) {
		if mc.Model == "local-a" {
			return &loopProbeClient{fail: true, hit: &failHits}, nil
		}
		return &loopProbeClient{hit: &okHits}, nil
	}
	t.Cleanup(func() { modelClientFactory = old })

	chat, noteFn := x.newRefineChat("w1", nil)
	resp, err := chat(&clientmodel.ChatRequest{})
	if err != nil || resp == nil {
		t.Fatalf("主模型挂了也没回退：%v", err)
	}
	if failHits != 1 || okHits != 1 || !strings.Contains(noteFn(), "自动回退") {
		t.Fatalf("回退账不对：fail=%d ok=%d note=%q", failHits, okHits, noteFn())
	}
	// 回退之后要锁定，不能每轮都回头去撞那台连不上的模型。
	if _, err := chat(&clientmodel.ChatRequest{}); err != nil || failHits != 1 {
		t.Fatalf("回退后没锁定：fail=%d err=%v", failHits, err)
	}
}

func TestNormalizeExperienceSteps_RelativizesAbsPathAndDedups(t *testing.T) {
	steps := []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "x"},
		{Seq: 1, Kind: workflow.StepKindTool, Tool: "list_dir",
			Args: map[string]string{"path": `D:\dev\gencode\workspace\KAIFAYUAN`}},
		{Seq: 2, Kind: workflow.StepKindTool, Tool: "list_dir",
			Args: map[string]string{"path": "KAIFAYUAN"}},
		{Seq: 3, Kind: workflow.StepKindModel, Request: `{}`},
		{Seq: 4, Kind: workflow.StepKindOutput, Text: "done"},
	}
	got, notes := normalizeExperienceSteps(steps)
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, " "), "绝对路径") {
		t.Fatalf("绝对路径没被记成归一动作：%v", notes)
	}
	if got[1].Args["path"] != "KAIFAYUAN" {
		t.Fatalf("绝对路径没收成相对：%+v", got[1].Args)
	}
	// 归一后两步参数相同，下一轮会把连续重复收掉。
	again, _ := normalizeExperienceSteps(got)
	if len(again) != 4 {
		t.Fatalf("连续重复该被去掉一格：%+v", again)
	}
}

func TestDeterministicFix_DropsWholeEnvBoundClass(t *testing.T) {
	steps := []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "x"},
		{Seq: 1, Kind: workflow.StepKindTool, Tool: "list_dir", Args: map[string]string{"path": "."}},
		{Seq: 2, Kind: workflow.StepKindTool, Tool: "list_dir", Args: map[string]string{"path": "./src"}},
		{Seq: 3, Kind: workflow.StepKindTool, Tool: "doc_read", Args: map[string]string{"path": "a.docx"}},
		{Seq: 4, Kind: workflow.StepKindModel, Request: `{}`},
		{Seq: 5, Kind: workflow.StepKindOutput, Text: "done"},
	}
	cause := "第 2 步工具「list_dir」失败：路径越权：只能访问工作目录或公共工作目录（work）之内的文件"
	got, note := deterministicFix(steps, cause)
	if len(got) != 4 || note == "" {
		t.Fatalf("整类环境绑定步骤没被剥掉：%+v / %s", got, note)
	}
	if got[1].Tool != "doc_read" {
		t.Fatalf("不该误伤与病因无关的工具：%+v", got[1])
	}
	for i, s := range got {
		if s.Seq != i {
			t.Fatalf("剥离后 seq 没重排：%d / %d", i, s.Seq)
		}
	}
	if out, _ := deterministicFix(steps, "第 2 步工具「run_terminal_cmd」失败：命令被沙箱拒绝"); len(out) != 0 {
		t.Fatal("非确定性病因不该被规则乱删，要留给 LLM 判断")
	}
}

// 现场复刻：修复模型整条挂掉 + 第一步就路径越权。确定性自愈必须让试跑收敛，
// 而不是把 3 轮全耗在同一条坏流水线上。
func TestVerifyAndHeal_ConvergesWithModelTotallyDown(t *testing.T) {
	x, _ := expHandler(t, &expConvStub{})
	old := modelClientFactory
	modelClientFactory = func(cfg.ModelConfig) (spi.ModelClient, error) {
		return nil, fmt.Errorf("dial tcp 127.0.0.1:3425: connectex: refused")
	}
	t.Cleanup(func() { modelClientFactory = old })

	bp := fixBlueprintForTest()
	bp.Steps = []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "整理周报"},
		{Seq: 1, Kind: workflow.StepKindTool, Tool: "list_dir",
			Args: map[string]string{"path": `D:\dev\gencode\workspace\KAIFAYUAN`}},
		{Seq: 2, Kind: workflow.StepKindTool, Tool: "list_dir",
			Args: map[string]string{"path": `D:\dev\gencode\workspace\KAIFAYUAN\src`}},
		{Seq: 3, Kind: workflow.StepKindModel, Label: "生成答复",
			Request: `{"messages":[{"role":"user","content":"整理周报"}]}`},
		{Seq: 4, Kind: workflow.StepKindOutput, Text: "周报已生成"},
	}
	calls := 0
	x.verifyRun = func(*workflow.Workflow, string) (string, string) {
		calls++
		if calls == 1 {
			return workflow.RunFailed, "第 2 步工具「list_dir」失败：路径越权：只能访问工作目录或公共工作目录（work）之内的文件"
		}
		return workflow.RunOK, "执行完成；本轮产出：周报已生成"
	}
	w := &workflow.Workflow{ID: "wf-det", Name: "确定性自愈", WorkerID: "w1"}
	got, rep, cause := x.verifyAndHeal(w, bp, fixPlaybookForTest(),
		&experienceEvidence{TaskText: "整理周报"})
	if cause != "" || got == nil {
		t.Fatalf("模型全挂时也该收敛：cause=%s", cause)
	}
	if calls != 2 || rep.Attempts != 2 {
		t.Fatalf("不该把 3 轮耗在原样重跑上：calls=%d attempts=%d", calls, rep.Attempts)
	}
	if !strings.Contains(strings.Join(rep.Adjustments, " "), "确定性自愈") {
		t.Fatalf("调整账里没写清是规则裁的：%+v", rep.Adjustments)
	}
	for _, s := range bp.Steps {
		if s.Tool == "list_dir" {
			t.Fatalf("环境绑定步骤还留在流水线里：%+v", bp.Steps)
		}
	}
}
