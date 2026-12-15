package handler

// 「用户任务关键动作保真」的回归（2026-11-08 现场：工作流能打开，搜索 java 没执行）。
// 现场根因是提炼模型把 open→snapshot→fill→click 合并成一条直达结果页 URL 的命令，
// 而终端工具又把非零退出码吞成 Ok=true，试跑与运行都假报成功。

import (
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

func actionDraftForTest() []workflow.PipelineStep {
	return []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "打开51job搜索java相关工作"},
		{Seq: 1, Kind: workflow.StepKindTool, Tool: "run_terminal_cmd",
			Args: map[string]string{"command": "agent-browser --session job51 --headed open https://www.51job.com/"}},
		{Seq: 2, Kind: workflow.StepKindTool, Tool: "run_terminal_cmd",
			Args: map[string]string{"command": "agent-browser --session job51 snapshot -i -c"}},
		{Seq: 3, Kind: workflow.StepKindTool, Tool: "run_terminal_cmd",
			Args: map[string]string{"command": "agent-browser --session job51 fill @e218 \"Java\" && agent-browser --session job51 click @e187"}},
		{Seq: 4, Kind: workflow.StepKindTool, Tool: "run_terminal_cmd",
			Args: map[string]string{"command": "npx skills find browser automation"}},
		{Seq: 5, Kind: workflow.StepKindOutput, Text: "已搜到 Java 职位"},
	}
}

// 模型把动作链压缩成「直接打开结果页」的那一份答案。
const mergedActionAnswer = `{"steps":[` +
	`{"seq":0,"kind":"input","text":"打开51job搜索java相关工作"},` +
	`{"seq":1,"kind":"tool","tool":"run_terminal_cmd","args":{"command":"agent-browser --session job51 open https://we.51job.com/pc/search?keyword=Java"}},` +
	`{"seq":2,"kind":"output","text":"已搜到 Java 职位"}],"reason":"直达结果页更省步"}`

func TestExperienceActionVerbs_DetectsUIActionsOnly(t *testing.T) {
	draft := actionDraftForTest()
	want := [][]string{{"open"}, {"snapshot"}, {"fill", "click"}, nil}
	for i, s := range draft[1:5] {
		got := experienceActionVerbsOf(s)
		if strings.Join(got, ",") != strings.Join(want[i], ",") {
			t.Fatalf("第 %d 格动作识别错：%v，期望 %v", i+1, got, want[i])
		}
	}
	// 写脚本那格的 content 里即便有 .open() 也不算「打开站点」。
	script := workflow.PipelineStep{Seq: 9, Kind: workflow.StepKindTool, Tool: "write_file",
		Args: map[string]string{"content": "window.open('x'); form.submit();"}}
	if len(experienceActionVerbsOf(script)) != 0 {
		t.Fatal("脚本正文被误判成一次用户动作")
	}
}

func TestMissingCriticalActions_ReportsLostFillAndClick(t *testing.T) {
	draft := actionDraftForTest()
	merged, _, err := parseRefineAnswer(mergedActionAnswer)
	if err != nil {
		t.Fatal(err)
	}
	missing := missingCriticalActions(merged, draft)
	if strings.Join(missing, ",") != "snapshot,fill,click" {
		t.Fatalf("该报出被合并掉的动作，实得 %v", missing)
	}
	if len(missingCriticalActions(draft, draft)) != 0 {
		t.Fatal("初稿自己不该报缺动作")
	}
}

func TestRestoreCriticalActions_KeepsShapeAndOrder(t *testing.T) {
	draft := actionDraftForTest()
	merged, _, err := parseRefineAnswer(mergedActionAnswer)
	if err != nil {
		t.Fatal(err)
	}
	got, notes := restoreCriticalActions(merged, draft)
	if len(notes) == 0 || !strings.Contains(notes[0], "代码侧") {
		t.Fatalf("兜底补回该记账：%v", notes)
	}
	if got[0].Kind != workflow.StepKindInput || got[len(got)-1].Kind != workflow.StepKindOutput {
		t.Fatal("补回动作时把入口或产出格挤掉了")
	}
	for i, s := range got {
		if s.Seq != i {
			t.Fatalf("seq 没重排：第 %d 格 seq=%d", i, s.Seq)
		}
	}
	verbs := actionVerbsIn(got)
	for _, v := range []string{"open", "snapshot", "fill", "click"} {
		if !verbs[v] {
			t.Fatalf("补回后仍缺动作 %s", v)
		}
	}
	// 一次性摸索（npx skills find）不该跟着补回来。
	for _, s := range got {
		if strings.Contains(s.Args["command"], "skills find") {
			t.Fatal("确定性兜底把探索型步骤也带回来了")
		}
	}
}

func TestExperienceRefiner_AsksModelAgainWhenActionsAreLost(t *testing.T) {
	draft := actionDraftForTest()
	round := 0
	r := &experienceRefiner{
		chat: func(cr *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
			round++
			if round == 1 {
				return &clientmodel.ChatResponse{Content: mergedActionAnswer}, nil
			}
			// 第 2 轮按回喂要求把动作格交回来。
			return &clientmodel.ChatResponse{Content: experienceStepsJSON(draft,
				countPipelineTools(draft), 0)}, nil
		},
		specs:     jsonx.NewArray(),
		invoke:    func(string, jsonx.Object) (string, error) { return `{"ok":true}`, nil },
		maxRounds: 4,
	}
	in := refineInput{WorkerID: "w1", TaskText: "打开51job搜索java相关工作", Draft: draft}
	out := r.Refine(in)
	if out.Cause != "" {
		t.Fatalf("模型补回后不该判失败：%s", out.Cause)
	}
	if round < 2 || out.Rounds < 2 {
		t.Fatalf("丢了动作时该回喂模型再想一轮：round=%d", round)
	}
	if len(missingCriticalActions(out.Steps, draft)) != 0 {
		t.Fatal("最终 steps 仍丢了关键动作")
	}
	joined := ""
	for _, n := range out.Notes {
		joined += n
	}
	if !strings.Contains(joined, "动作缺失") {
		t.Fatalf("回喂没记账：%v", out.Notes)
	}
}

func TestExperienceRefiner_RestoresActionsWhenModelNeverFixes(t *testing.T) {
	draft := actionDraftForTest()
	r := &experienceRefiner{
		chat: func(*clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
			return &clientmodel.ChatResponse{Content: mergedActionAnswer}, nil
		},
		specs:     jsonx.NewArray(),
		invoke:    func(string, jsonx.Object) (string, error) { return `{"ok":true}`, nil },
		maxRounds: 3,
	}
	out := r.Refine(refineInput{WorkerID: "w1", TaskText: "打开51job搜索java相关工作", Draft: draft})
	if out.Cause != "" || len(out.Steps) == 0 {
		t.Fatalf("模型不改也不该阻断生成：%s", out.Cause)
	}
	if len(missingCriticalActions(out.Steps, draft)) != 0 {
		t.Fatal("模型始终不补时代码侧也必须保住动作格")
	}
}

func TestApplyPipelineFix_RefusesToDropUserActionAndAcceptsOutputOnly(t *testing.T) {
	steps := []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "打开51job搜索java相关工作"},
		{Seq: 1, Kind: workflow.StepKindTool, Tool: "run_terminal_cmd",
			Args: map[string]string{"command": "agent-browser fill @e218 \"Java\" && agent-browser click @e187"}},
		{Seq: 2, Kind: workflow.StepKindTool, Tool: "run_terminal_cmd",
			Args: map[string]string{"command": "npx skills find browser automation"}},
		{Seq: 3, Kind: workflow.StepKindOutput, Text: "已搜到 Java 职位"},
	}
	if _, err := applyPipelineFix(steps, &pipelineFix{
		Actions: []pipelineFixAction{{Op: "drop", Seq: 1}},
	}); err == nil || !strings.Contains(err.Error(), "不许 drop") {
		t.Fatal("删掉搜索动作格的补丁必须被拒，否则工作流又能打开却什么都不执行")
	}
	// 现场这条流水线 0 次模型调用、产出格是 kind=output；旧 hasModel 判法会把补丁一律拒掉。
	got, err := applyPipelineFix(steps, &pipelineFix{
		Actions: []pipelineFixAction{{Op: "drop", Seq: 2}},
	})
	if err != nil {
		t.Fatalf("只删探索格、保留 output 产出格的补丁不该被拒：%v", err)
	}
	if len(got) != 3 || got[2].Kind != workflow.StepKindOutput || got[1].Seq != 1 {
		t.Fatalf("补丁后的形状不对：%+v", got)
	}
}

func TestDeterministicFix_KeepsUserActions(t *testing.T) {
	draft := actionDraftForTest()
	cause := "第 2 步工具「run_terminal_cmd」失败：路径越权：只能访问工作目录或公共工作目录（work）之内的文件"
	got, why := deterministicFix(draft, cause)
	if why == "" {
		t.Fatal("确定性自愈该按病因动手")
	}
	verbs := actionVerbsIn(got)
	for _, v := range []string{"open", "snapshot", "fill", "click"} {
		if !verbs[v] {
			t.Fatalf("整类剥离把用户动作 %s 也删了：%+v", v, got)
		}
	}
}
