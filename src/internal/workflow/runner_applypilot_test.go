package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// testLogger 同时实现 applypilot.Logger 与 runnerLog（形态一致）。
type testLogger struct{}

func (testLogger) Infof(string, ...any) {}
func (testLogger) Warnf(string, ...any) {}

func TestApplyPilotRunner_ApplyWorkflow(t *testing.T) {
	// 注册一个能返回 1 条 JD 的适配器，验证 discover→score→decide 整链真正执行。
	reg := applypilot.NewRegistry()
	reg.Register(applypilot.NewAdapter("board", func(ctx context.Context, q applypilot.Query) ([]applypilot.JobPosting, error) {
		return []applypilot.JobPosting{{
			ID:             "j1",
			Company:        "A 公司",
			Title:          "高级 Go 后端工程师",
			Location:       "北京",
			Description:    "招聘高级 Go 后端工程师，要求精通 Go 与 PostgreSQL，熟悉 Redis 与 Kafka，有分布式经验；北京远程均可。",
			RequiredSkills: []string{"Go", "PostgreSQL"},
			SalaryMin:      350000,
			ApplyURL:       "https://greenhouse.io/a/1",
		}}, nil
	}, nil))

	cand := &applypilot.Candidate{
		ID:         "c1",
		Name:       "张三",
		Title:      "后端工程师",
		Skills:     []string{"Go", "PostgreSQL", "Redis", "Kafka"},
		ResumeText: "熟悉 Go 与 PostgreSQL，使用 Redis 做缓存，Kafka 做消息队列；有分布式系统经验。",
		Preferences: applypilot.Prefs{
			TargetRoles: []string{"后端", "Go"},
			Locations:   []string{"北京", "远程"},
			RemoteOK:    true,
			MinSalary:   300000,
			MinScore:    0.6,
		},
	}
	ap := applypilot.New(applypilot.Deps{
		Registry: reg,
		Browser:  applypilot.StubBrowser{},
		Strategy: applypilot.Strategy{Threshold: 0.6}, // AutoSubmit 默认 false：投递进人工闸门
		Repo:     NewMemRepo(),
		LLM:      nil,
		Log:      testLogger{},
	})
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{
		AutoPilot: ap,
		Candidate: cand,
		Query:     applypilot.Query{Keywords: "Go 后端"},
		Log:       testLogger{},
	})

	// 投递工作流（含 wf_match 节点 → 触发 applypilot.AutoPilot.Run）。
	wf := &Workflow{Name: "自动投简历", Graph: WorkflowGraph{
		Nodes: []GraphNode{
			{ID: "n_start", Type: NodeStart, Name: "开始"},
			{ID: "n_model", Type: NodeModel, Name: "模型思考"},
			{ID: "n_classify", Type: NodeClassify, Name: "是否调用工具"},
			{ID: "n_match", Type: NodeMatch, Name: "匹配评分"},
			{ID: "n_end", Type: NodeEnd, Name: "结束"},
		},
	}}
	status, summary := runner.RunWorkflow(context.Background(), wf, "manual")
	if status != RunOK {
		t.Fatalf("投递工作流应返回 ok，实得 %s；summary=%s", status, summary)
	}
	if !strings.Contains(summary, "抓取 1") {
		t.Fatalf("应真正抓取 1 条 JD（证明 discover→score→decide 整链执行），summary=%s", summary)
	}
}

func TestApplyPilotRunner_GenericWorkflow(t *testing.T) {
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: &stubLoop{}, Log: testLogger{}})
	wf := &Workflow{Name: "默认工作流", WorkerID: "w1", Graph: WorkflowGraph{
		Nodes: []GraphNode{
			{ID: "n_start", Type: NodeStart, Name: "开始"},
			{ID: "n_model", Type: NodeModel, Name: "模型思考"},
			{ID: "n_end", Type: NodeEnd, Name: "结束"},
		},
	}}
	status, summary := runner.RunWorkflow(context.Background(), wf, "manual")
	if status != RunOK {
		t.Fatalf("通用工作流应返回 ok，实得 %s", status)
	}
	// 不许再出现「模拟执行」那一句：通用画布真把步骤派给了员工，摘要要说清派给了谁。
	if strings.Contains(summary, "模拟") {
		t.Fatalf("通用画布不许报模拟执行，summary=%s", summary)
	}
	if !strings.Contains(summary, "已派发给员工 w1") {
		t.Fatalf("摘要要点名派给了哪个员工，summary=%s", summary)
	}
}

func TestApplyPilotRunner_NoCandidateSkips(t *testing.T) {
	ap := applypilot.New(applypilot.Deps{Registry: applypilot.NewRegistry(), Repo: NewMemRepo(), Log: testLogger{}})
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{AutoPilot: ap, Log: testLogger{}})
	wf := &Workflow{Name: "自动投简历", Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n_match", Type: NodeMatch}}}}
	status, summary := runner.RunWorkflow(context.Background(), wf, "auto")
	if status != RunSkipped {
		t.Fatalf("无候选人应记录 skipped（不是 ok），实得 %s", status)
	}
	if !strings.Contains(summary, "candidate.json") {
		t.Fatalf("跳过摘要应指出配置位置，实得 %q", summary)
	}
}

func TestApplyPilotRunner_NoSourcesSkips(t *testing.T) {
	ap := applypilot.New(applypilot.Deps{Registry: applypilot.NewRegistry(), Repo: NewMemRepo(), Log: testLogger{}})
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{
		AutoPilot: ap,
		Candidate: &applypilot.Candidate{ID: "c1", Preferences: applypilot.Prefs{MinScore: 0.6}},
		Log:       testLogger{},
	})
	wf := &Workflow{Name: "自动投简历", Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n_match", Type: NodeMatch}}}}
	status, summary := runner.RunWorkflow(context.Background(), wf, "auto")
	if status != RunSkipped {
		t.Fatalf("未配置招聘源应记录 skipped，实得 %s；summary=%s", status, summary)
	}
	if !strings.Contains(summary, "boards.json") {
		t.Fatalf("跳过摘要应指出 boards.json，实得 %q", summary)
	}
}
