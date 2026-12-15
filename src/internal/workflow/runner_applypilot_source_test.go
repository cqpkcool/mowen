package workflow

// 「每轮现读档案」这一根的判据（第 14 轮 A 段在 runner 侧的那一半）。
//
// 为什么这一条要住在 workflow 包而不是 web 包：用户看到的那句「无候选人配置，跳过本轮」
// 是这里拼出来的，而它的成因正是 runner 手上拿的是装配期快照。web 侧那一条判据钉的是
// 「盘上保存后闭包读得到」，这里钉的是「runner 每一轮真的去按那个闭包一次」。

import (
	"context"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// roundSource 一个「每轮可变」的档案源：calls 记次数，flip 之后回一份能用的档案。
type roundSource struct {
	calls int
	cand  *applypilot.Candidate
	query applypilot.Query
	cause string
}

func (s *roundSource) get() (*applypilot.Candidate, applypilot.Query, string) {
	s.calls++
	return s.cand, s.query, s.cause
}

func applyWf() *Workflow {
	return &Workflow{Name: "自动投简历", Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n_match", Type: NodeMatch}}}}
}

func newRunnerWith(ap *applypilot.AutoPilot, s *roundSource, snap *applypilot.Candidate) *ApplyPilotRunner {
	return NewApplyPilotRunner(ApplyPilotRunnerDeps{
		AutoPilot: ap, Candidate: snap, Candidates: s.get, Log: testLogger{},
	})
}

// TestApplyPilotRunner_ReadsCandidateEveryRound 承重的那一条：界面上存好档案之后，
// **不重启**的下一次运行必须走出「无候选人配置」那一句。
func TestApplyPilotRunner_ReadsCandidateEveryRound(t *testing.T) {
	ap := applypilot.New(applypilot.Deps{Registry: applypilot.NewRegistry(), Repo: NewMemRepo(), Log: testLogger{}})
	src := &roundSource{}
	r := newRunnerWith(ap, src, nil)

	status, summary := r.RunWorkflow(context.Background(), applyWf(), "auto")
	if status != RunSkipped || !strings.Contains(summary, "无候选人配置") {
		t.Fatalf("第一轮没档案时应跳过并指路，实得 %s / %q", status, summary)
	}
	if src.calls != 1 {
		t.Fatalf("每轮要按一次档案源，实得 %d 次", src.calls)
	}
	// 指路那句也在判据里：用户报这个缺陷的原话就是照抄了「请在 <数据根>/applypilot/candidate.json 配置」，
	// 手抄 JSON 正是这一轮要结束的形状，所以文案退回只给路径不说面板，就算坏了。
	if !strings.Contains(summary, "「简历」") {
		t.Fatalf("「没配」要指路到面板上的「简历」节点窗：%q", summary)
	}

	// 用户在面板上保存了档案（这里只改盘上那份的来源，不重新装配 runner）。
	src.cand = &applypilot.Candidate{ID: "c1", Preferences: applypilot.Prefs{MinScore: 0.6}}
	status, summary = r.RunWorkflow(context.Background(), applyWf(), "auto")
	if status != RunSkipped || !strings.Contains(summary, "boards.json") {
		t.Fatalf("第二轮该走到「招聘源没配」那一句（档案那关已经过了），实得 %s / %q", status, summary)
	}
	if strings.Contains(summary, "无候选人配置") {
		t.Fatalf("装配期快照还赖在判定里：刚保存的档案没被读到，summary=%q", summary)
	}
	if src.calls != 2 {
		t.Fatalf("两轮要按两次档案源（只在构造时读一次就是旧形状），实得 %d", src.calls)
	}
}

// TestApplyPilotRunner_SourceWinsOverSnapshot 两根都在时以现读为准：
// 快照那份是「装配时存在过」的档案，界面上删掉/换掉之后它不能再当判定依据。
func TestApplyPilotRunner_SourceWinsOverSnapshot(t *testing.T) {
	ap := applypilot.New(applypilot.Deps{Registry: applypilot.NewRegistry(), Repo: NewMemRepo(), Log: testLogger{}})
	// ① 快照 nil、现读有档案 ⇒ 走得更远（停在 boards.json 那一句）。
	src := &roundSource{cand: &applypilot.Candidate{ID: "c1", Preferences: applypilot.Prefs{MinScore: 0.6}}}
	_, summary := newRunnerWith(ap, src, nil).RunWorkflow(context.Background(), applyWf(), "auto")
	if strings.Contains(summary, "无候选人配置") {
		t.Errorf("现读的档案没生效：%q", summary)
	}
	// ② 快照有档案、现读 nil ⇒ 必须跳过。这条反过来钉住「读的是闭包，不是字段」。
	src2 := &roundSource{}
	status, summary := newRunnerWith(ap, src2, &applypilot.Candidate{ID: "c_old"}).RunWorkflow(context.Background(), applyWf(), "auto")
	if status != RunSkipped || !strings.Contains(summary, "无候选人配置") {
		t.Errorf("盘上已经没有档案时不许拿旧快照继续跑：%s / %q", status, summary)
	}
}

// TestApplyPilotRunner_UnreadableCandidateNamesCause 「文件在、这一份读不出来」必须与「没配」
// 长得不一样：后者让用户去新建，前者要是也指路，用户就会去覆盖那份还能救的原文（口径②）。
func TestApplyPilotRunner_UnreadableCandidateNamesCause(t *testing.T) {
	ap := applypilot.New(applypilot.Deps{Registry: applypilot.NewRegistry(), Repo: NewMemRepo(), Log: testLogger{}})
	cause := "档案 JSON 解析失败：unexpected end of JSON input"
	src := &roundSource{cause: cause}
	status, summary := newRunnerWith(ap, src, nil).RunWorkflow(context.Background(), applyWf(), "auto")
	if status != RunSkipped {
		t.Fatalf("读不出来要跳过本轮，实得 %s", status)
	}
	if !strings.Contains(summary, cause) {
		t.Errorf("病因必须原样进摘要：%q", summary)
	}
	if strings.Contains(summary, "无候选人配置") {
		t.Errorf("读不出来不许说成「没配」（那会把人指向覆盖那份原文）：%q", summary)
	}
	// 指路那句仍然要说：这一格确实也能直接写文件，两条并存才完整。
	if !strings.Contains(summary, "「简历」") {
		t.Errorf("要说上去哪儿改档案：%q", summary)
	}
}

// TestApplyPilotRunner_NilSourceKeepsAssemblySnapshot 没接现读（裁剪构建、单测）时退回快照那两根字段：
// 钉的是「新加的现读一根不许把旧形状挤掉」。两档各测一次——档案可用走到招聘源那一句，
// 档案读不出来则把病因原样交出（同一份依赖里同时给可用档案和病因是自相矛盾的输入，不给）。
func TestApplyPilotRunner_NilSourceKeepsAssemblySnapshot(t *testing.T) {
	ap := applypilot.New(applypilot.Deps{Registry: applypilot.NewRegistry(), Repo: NewMemRepo(), Log: testLogger{}})
	// ① 快照档案可用：不该说「无候选人配置」，要走到招聘源那一句。
	_, summary := NewApplyPilotRunner(ApplyPilotRunnerDeps{
		AutoPilot: ap, Candidate: &applypilot.Candidate{ID: "c1", Preferences: applypilot.Prefs{MinScore: 0.6}},
		Log: testLogger{},
	}).RunWorkflow(context.Background(), applyWf(), "auto")
	if strings.Contains(summary, "无候选人配置") {
		t.Errorf("没接现读时快照档案该顶上：%q", summary)
	}
	if !strings.Contains(summary, "boards.json") {
		t.Errorf("档案那关过了，该停在招聘源那一句：%q", summary)
	}
	// ② 只有病因、没有档案：退回的也是装配期那根 candidateCause。
	cause := "档案 JSON 解析失败：unexpected end of JSON input"
	status, summary := NewApplyPilotRunner(ApplyPilotRunnerDeps{
		AutoPilot: ap, CandidateCause: cause, Log: testLogger{},
	}).RunWorkflow(context.Background(), applyWf(), "auto")
	if status != RunSkipped || !strings.Contains(summary, cause) {
		t.Errorf("退回快照时病因照样要说：%s / %q", status, summary)
	}
	if strings.Contains(summary, "无候选人配置") {
		t.Errorf("「在但读不出来」不许说成「没配」：%q", summary)
	}
}
