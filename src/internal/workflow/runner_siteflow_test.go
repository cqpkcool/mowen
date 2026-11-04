package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// 第 18 轮 Q-5：两节点画布（简历 + 招聘源）走「确定性回放」这一族的判据。
//
// 这一族最容易被改坏的两个形状，用例逐个钉住：
//   - 分派顺序（wf_source 必须走回放，不能落到 runGeneric 被当成普通步骤文本派给员工）；
//   - 口径②（四种「这一轮没投出去」必须各说各话，且没有任何一条路径能拼出「投递成功」）。
//   第五种（库里是 ready、节点那一格却已经改了指向）住在 runner_siteflow_drift_test.go，第 22 轮 N-9。

// stubFlowStore 站点序列存储的替身（只记「读了哪一行、存了几次、存的数是多少」）。
type stubFlowStore struct {
	// rows 按 node_id 躺着的行；SiteFlowForNode 的三态由它决定。
	rows map[string]*applypilot.SiteFlow
	// readErr 非空 = 「库里那一行读不出来」那一档。
	readErr error
	// saveErr 非空 = 回放成功了、run_count 却写不回去那一档。
	saveErr error
	// savedCounts 每次 SaveSiteFlow 时那一份的 RunCount 快照（存的是同一个指针，必须当场抄下来）。
	savedCounts []int
	saves       int
}

func (s *stubFlowStore) SaveSiteFlow(f *applypilot.SiteFlow) error {
	s.saves++
	s.savedCounts = append(s.savedCounts, f.RunCount)
	return s.saveErr
}

func (s *stubFlowStore) SiteFlowForNode(_, nodeID string) (*applypilot.SiteFlow, bool, error) {
	if s.readErr != nil {
		return nil, false, s.readErr
	}
	f, ok := s.rows[nodeID]
	return f, ok, nil
}

func (s *stubFlowStore) ListSiteFlows(string) ([]*applypilot.SiteFlow, error) { return nil, nil }

func (s *stubFlowStore) DeleteSiteFlowsByWorkflow(string) error { return nil }

// stubStepRunner 回放执行器的替身：按序记下真被调到的工具名，可在第 N 步使坏。
type stubStepRunner struct {
	tools  []string
	failAt int // 1 基；0 = 每一步都成
	out    string
}

func (r *stubStepRunner) RunStep(_ context.Context, step applypilot.SiteStep) (string, error) {
	r.tools = append(r.tools, step.Tool)
	if r.failAt > 0 && len(r.tools) == r.failAt {
		return r.out, errors.New("站点在那一步拒了：" + step.Tool)
	}
	return r.out, nil
}

// siteFlowReadyFlow 一份「在这个站上真跑通过」的三步序列。
func siteFlowReadyFlow(nodeID string, runCount int) *applypilot.SiteFlow {
	return &applypilot.SiteFlow{
		ID: "sf_" + nodeID, WorkflowID: "wf1", NodeID: nodeID, Site: "zhipin.com",
		URL: "https://www.zhipin.com/job", Status: applypilot.SiteFlowReady, RunCount: runCount,
		Steps: []applypilot.SiteStep{
			{Tool: "browser_navigate", Summary: "打开职位列表"},
			{Tool: "browser_upload", Summary: "上传简历"},
			{Tool: "browser_click", Summary: "点提交"},
		},
	}
}

// readyRowAt 与 siteFlowReadyFlow 同一份三步序列，只是改钉另一对指向。
// 第 22 轮 N-9 之后，用例要让某枚节点「对得上、该被放行」就得连那一格的指向一起摆出来。
func readyRowAt(nodeID, site, url string) *applypilot.SiteFlow {
	f := siteFlowReadyFlow(nodeID, 0)
	f.Site, f.URL = site, url
	return f
}

// twoNodeCanvas 出厂形状：n_resume + n_source，一条边，没有 wf_start。
func twoNodeCanvas(nodes ...GraphNode) *Workflow {
	if len(nodes) == 0 {
		nodes = []GraphNode{
			{ID: "n_resume", Type: NodeResume, Name: "简历", Config: map[string]any{"candidateId": "c1"}},
			{ID: "n_src", Type: NodeSource, Name: "招聘源", Config: map[string]any{"site": "zhipin.com", "url": "https://www.zhipin.com/job"}},
		}
	}
	return &Workflow{ID: "wf1", Name: "自动投简历", WorkerID: "w1",
		Graph: WorkflowGraph{Nodes: nodes, Edges: []GraphEdge{{ID: "e1", From: "n_resume", To: "n_src"}}}}
}

// newSiteFlowRunner 装配一条只带站点回放依赖的 runner（执行器工厂永远在，只是可能交出 nil 执行器）。
func newSiteFlowRunner(store applypilot.SiteFlowStore, storeCause string, runner applypilot.StepRunner, cand *applypilot.Candidate) *ApplyPilotRunner {
	deps := ApplyPilotRunnerDeps{
		SiteFlows: store, SiteFlowsCause: storeCause, Log: testLogger{},
		StepRunners: func(string) applypilot.StepRunner { return runner },
	}
	if cand != nil {
		deps.Candidates = func() (*applypilot.Candidate, applypilot.Query, string) {
			return cand, applypilot.Query{}, ""
		}
	}
	return NewApplyPilotRunner(deps)
}

func TestSiteFlow_TwoNodeCanvasReplaysTheProvenSteps(t *testing.T) {
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": siteFlowReadyFlow("n_src", 0)}}
	sr := &stubStepRunner{out: "投递成功，我们会尽快联系您"}
	loop := &stubLoop{}
	r := newSiteFlowRunner(store, "", sr, nil)
	r.loop = loop

	wf := twoNodeCanvas()
	status, summary := r.RunWorkflow(context.Background(), wf, "manual")
	if status != RunOK {
		t.Fatalf("已验证序列必须判 ok，读到 %q / %q", status, summary)
	}
	if loop.calls != 0 {
		t.Errorf("两节点画布被当成通用画布派给了员工（派发 %d 次），回放一条都不该走 agentloop", loop.calls)
	}
	got := strings.Join(sr.tools, ",")
	if got != "browser_navigate,browser_upload,browser_click" {
		t.Errorf("回放的工具序与库里那份不一致：%q", got)
	}
	if !strings.Contains(summary, "交出去 1") {
		t.Errorf("摘要没给出交出去几条：%q", summary)
	}
	// 记账：这一次真跑通要写回 run_count（界面那句「已验证 N 次」读的就是它）。
	if store.saves != 1 || len(store.savedCounts) != 1 || store.savedCounts[0] != 1 {
		t.Errorf("回放成功后没把 RunCount 从 0 推进到 1：saves=%d counts=%v", store.saves, store.savedCounts)
	}
	if !strings.Contains(summary, "投递成功，我们会尽快联系您") {
		t.Errorf("摘要没带出站点最后一步给的那句文本：%q", summary)
	}
}

func TestSiteFlow_MissingRowIsSkippedAndNamedNotFaked(t *testing.T) {
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{}}
	sr := &stubStepRunner{}
	status, summary := newSiteFlowRunner(store, "", sr, nil).RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunSkipped {
		t.Fatalf("库里没这一行就是「还没生成」，该判 skipped，读到 %q", status)
	}
	if !strings.Contains(summary, "还没生成工作流") {
		t.Errorf("摘要必须教用户下一步做什么：%q", summary)
	}
	// 「教下一步」要教到点得着的地方：只说「还没生成」用户不知道去哪儿生成，那句里的入口名（输出接口）是承重的。
	if !strings.Contains(summary, "输出接口") {
		t.Errorf("那句下一步得指名界面上的落点：%q", summary)
	}
	if strings.Contains(summary, "投递成功") || strings.Contains(summary, "交出去 1") {
		t.Errorf("一步都没跑却写出了成功味道：%q", summary)
	}
	if len(sr.tools) != 0 {
		t.Errorf("没生成就不该碰执行器，真被调到 %v", sr.tools)
	}
}

func TestSiteFlow_GeneratingRowCarriesItsOwnCause(t *testing.T) {
	row := siteFlowReadyFlow("n_src", 0)
	row.Status = applypilot.SiteFlowGenerating
	row.Cause = "已经派给员工 w1，等他那一轮把站上的操作走一遍"
	status, summary := newSiteFlowRunner(&stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": row}}, "", &stubStepRunner{}, nil).
		RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunSkipped {
		t.Fatalf("还在生成不能算跑完，读到 %q", status)
	}
	if !strings.Contains(summary, "还在生成") || !strings.Contains(summary, "已经派给员工 w1") {
		t.Errorf("生成中的那一行自己的进度原文必须原样带出：%q", summary)
	}
}

func TestSiteFlow_FailedRowIsNotReplayed(t *testing.T) {
	row := siteFlowReadyFlow("n_src", 0)
	row.Status = applypilot.SiteFlowFailed
	row.Cause = "站点要扫码登录，卡在第二步"
	sr := &stubStepRunner{}
	status, summary := newSiteFlowRunner(&stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": row}}, "", sr, nil).
		RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunSkipped {
		t.Fatalf("那份序列本来就不可信，本轮没跑坏任何东西，该判 skipped，读到 %q", status)
	}
	if !strings.Contains(summary, "上次生成没跑通") || !strings.Contains(summary, "站点要扫码登录") {
		t.Errorf("必须说清是「上次就没通过」并带上那句病因：%q", summary)
	}
	if len(sr.tools) != 0 {
		t.Errorf("failed 的序列不许回放，真被调到 %v", sr.tools)
	}
}

func TestSiteFlow_FailedRowWithoutCauseSaysSo(t *testing.T) {
	row := siteFlowReadyFlow("n_src", 0)
	row.Status = applypilot.SiteFlowFailed
	row.Cause = "   "
	_, summary := newSiteFlowRunner(&stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": row}}, "", &stubStepRunner{}, nil).
		RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if strings.Contains(summary, "（）") {
		t.Errorf("failed 却空着病因时要替它说清，不能留一对空括号：%q", summary)
	}
	if !strings.Contains(summary, "库里那行 failed 却没留下病因") {
		t.Errorf("空病因这一档必须点名：%q", summary)
	}
}

func TestSiteFlow_ReplayBreaksAtStepTwo(t *testing.T) {
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": siteFlowReadyFlow("n_src", 7)}}
	sr := &stubStepRunner{failAt: 2, out: "半截页面文本"}
	status, summary := newSiteFlowRunner(store, "", sr, nil).RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunFailed {
		t.Fatalf("真去跑了却坏在中途，该判 failed，读到 %q", status)
	}
	if !strings.Contains(summary, "第 2 步（browser_upload）失败") {
		t.Errorf("必须点出坏在第几步、哪个工具：%q", summary)
	}
	if strings.Contains(summary, "交出去 1") {
		t.Errorf("中途坏了绝不许写成交出去：%q", summary)
	}
	// 没跑完就不记账：RunCount 停在 7，一次都不许存（否则界面把一次失败读成「已验证 8 次」）。
	if store.saves != 0 {
		t.Errorf("失败那次也去推 run_count 了：saves=%d", store.saves)
	}
}

func TestSiteFlow_StoreAbsentNamesTheAssemblyGap(t *testing.T) {
	cause := "建站点工作流表失败: no such table"
	status, summary := newSiteFlowRunner(nil, cause, &stubStepRunner{}, nil).RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunSkipped {
		t.Fatalf("存储没装配该判 skipped，读到 %q", status)
	}
	if !strings.Contains(summary, "这不是「还没生成」") || !strings.Contains(summary, cause) {
		t.Errorf("库的故障不许说成用户没操作，且要带原话：%q", summary)
	}
}

func TestSiteFlow_ReadFailureIsHard(t *testing.T) {
	store := &stubFlowStore{readErr: errors.New("database is locked")}
	status, summary := newSiteFlowRunner(store, "", &stubStepRunner{}, nil).RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunFailed {
		t.Fatalf("读不出来是这一轮真坏了，该判 failed，读到 %q", status)
	}
	if !strings.Contains(summary, "读不出来") || !strings.Contains(summary, "database is locked") {
		t.Errorf("读失败要点名并带原文：%q", summary)
	}
	if !strings.Contains(summary, "zhipin.com") {
		t.Errorf("摘要要指得出是哪一枚招聘源（站点名），不是让用户去猜节点 id：%q", summary)
	}
}

func TestSiteFlow_NoStepRunnerIsNamedByReplayItself(t *testing.T) {
	// StepRunners 整个没装配（测试构建、裁剪构建）：那句「浏览器执行器未装配」只能有一个出处，
	// 由 applypilot.ReplayFlow 说；runner 这边不许重述一遍，否则两处文案会分叉。
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": siteFlowReadyFlow("n_src", 0)}}
	r := NewApplyPilotRunner(ApplyPilotRunnerDeps{SiteFlows: store, Log: testLogger{}})
	status, summary := r.RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunFailed {
		t.Fatalf("执行器没装配却判成能跑，读到 %q", status)
	}
	if !strings.Contains(summary, "浏览器执行器未装配") {
		t.Errorf("要点名执行器未装配：%q", summary)
	}
	if store.saves != 0 {
		t.Errorf("一步没跑就不该记账，saves=%d", store.saves)
	}
}

func TestSiteFlow_UnknownStatusRowIsHardAndNamesRawValue(t *testing.T) {
	// 库里躺着一条状态认不出来的行（写入方改坏、或那一行还没写完）：这一档必须判 failed 并把原文照出来，
	// 不许并进「还没生成」那一档——用户看到「还没生成」会去点生成，看到原文才知道要去查库。
	row := siteFlowReadyFlow("n_src", 0)
	row.Status = "ready_but_half_written"
	sr := &stubStepRunner{}
	status, summary := newSiteFlowRunner(&stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": row}}, "", sr, nil).
		RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunFailed {
		t.Fatalf("认不出的状态是这一轮真读坏了，该判 failed，读到 %q", status)
	}
	if !strings.Contains(summary, "ready_but_half_written") {
		t.Errorf("要把库里那个状态原文照出来，别只说「状态不对」：%q", summary)
	}
	if len(sr.tools) != 0 {
		t.Errorf("状态认不出就不该回放，真被调到 %v", sr.tools)
	}
}

func TestSiteFlow_NilStoreWithoutCauseStillNamesTheGap(t *testing.T) {
	// 存储是 nil 且装配时没留下任何病因：那句自拟的病因是这一档唯一的读数，缺了它摘要就只剩「不能用」。
	status, summary := newSiteFlowRunner(nil, "", &stubStepRunner{}, nil).
		RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunSkipped {
		t.Fatalf("存储没装配该判 skipped，读到 %q", status)
	}
	if !strings.Contains(summary, "装配时没把站点工作流存储接进执行体") {
		t.Errorf("没留病因时要替它补一句能行动的：%q", summary)
	}
}

func TestSiteFlow_SaveFailureStillCountsAsDelivered(t *testing.T) {
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": siteFlowReadyFlow("n_src", 2)}, saveErr: errors.New("disk full")}
	status, summary := newSiteFlowRunner(store, "", &stubStepRunner{out: "已收到"}, nil).RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if status != RunOK {
		t.Fatalf("真的交出去了，记账写不回去不该把整轮判坏，读到 %q", status)
	}
	if !strings.Contains(summary, "回放次数没写回库里") || !strings.Contains(summary, "disk full") {
		t.Errorf("写不回库这件事必须点名，否则界面上的「已验证 N 次」会一直不涨而没人知道为什么：%q", summary)
	}
}

func TestSiteFlow_MaxPerRoundGateCapsTheRound(t *testing.T) {
	two := []GraphNode{
		{ID: "n_resume", Type: NodeResume, Name: "简历", Config: map[string]any{"candidateId": "c1"}},
		{ID: "a", Type: NodeSource, Name: "源A", Config: map[string]any{"site": "zhipin.com", "url": "https://www.zhipin.com/job"}},
		{ID: "b", Type: NodeSource, Name: "源B", Config: map[string]any{"site": "lagou.com", "url": "https://www.lagou.com/job"}},
	}
	wf := twoNodeCanvas(two...)
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{"a": readyRowAt("a", "zhipin.com", "https://www.zhipin.com/job"), "b": readyRowAt("b", "lagou.com", "https://www.lagou.com/job")}}
	cand := &applypilot.Candidate{ID: "c1", Preferences: applypilot.Prefs{MaxPerRound: 1}}
	sr := &stubStepRunner{out: "已收到"}
	status, summary := newSiteFlowRunner(store, "", sr, cand).RunWorkflow(context.Background(), wf, "auto")
	if status != RunOK {
		t.Fatalf("一枚投出去就该判 ok，读到 %q", status)
	}
	if !strings.Contains(summary, "本轮没轮到 1") || !strings.Contains(summary, "lagou.com「https://www.lagou.com/job」：本轮没轮到它") {
		t.Errorf("闸门限掉的那一枚必须点名（否则「交出去 1」读起来就像只有一个源）：%q", summary)
	}
	if len(sr.tools) != 3 {
		t.Errorf("闸门只该放过第一份序列（3 步），实际跑了 %d 步", len(sr.tools))
	}
}

func TestSiteFlow_ZeroMaxPerRoundDoesNotCap(t *testing.T) {
	// 档案没显式写 max_per_round（0/负数）= 不拿一个猜出来的数去卡用户画出来的节点。
	// 这一条与上一条成对：把缺省改成 20 的那个「顺手优化」会被这里抓到。
	two := []GraphNode{
		{ID: "a", Type: NodeSource, Name: "源A", Config: map[string]any{"site": "zhipin.com", "url": "https://www.zhipin.com/job"}},
		{ID: "b", Type: NodeSource, Name: "源B", Config: map[string]any{"site": "lagou.com", "url": "https://www.lagou.com/job"}},
	}
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{"a": readyRowAt("a", "zhipin.com", "https://www.zhipin.com/job"), "b": readyRowAt("b", "lagou.com", "https://www.lagou.com/job")}}
	sr := &stubStepRunner{out: "已收到"}
	_, summary := newSiteFlowRunner(store, "", sr, &applypilot.Candidate{ID: "c1"}).
		RunWorkflow(context.Background(), twoNodeCanvas(two...), "auto")
	if !strings.Contains(summary, "交出去 2") {
		t.Errorf("没配闸门就该两枚都跑：%q", summary)
	}
	if len(sr.tools) != 6 {
		t.Errorf("两份序列都该跑完，实际 %d 步", len(sr.tools))
	}
}

func TestSiteFlow_ProfileCauseIsNamed(t *testing.T) {
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": siteFlowReadyFlow("n_src", 0)}}
	r := NewApplyPilotRunner(ApplyPilotRunnerDeps{
		SiteFlows: store,
		Log:       testLogger{},
		Candidates: func() (*applypilot.Candidate, applypilot.Query, string) {
			return nil, applypilot.Query{}, "candidate.json 的 preferences 列不是合法 JSON"
		},
	})
	_, summary := r.RunWorkflow(context.Background(), twoNodeCanvas(), "auto")
	if !strings.Contains(summary, "max_per_round 那道闸门没生效") {
		t.Errorf("档案读不出来时要说清闸门按「不限」走了：%q", summary)
	}
	if !strings.Contains(summary, "preferences 列不是合法 JSON") {
		t.Errorf("档案那句病因要原样带出：%q", summary)
	}
}

func TestSiteFlow_ClassificationDoesNotStealTheLegacyCanvas(t *testing.T) {
	// 老画布（含 wf_match、没有 wf_source）仍然归 runApply；两节点画布归回放。
	// 这一条钉的是分派表：把 wf_source 加进 applyStageTypes（看着更省事）会让出厂画布去跑
	// boards.json 那套公开 API 抓取——正是用户裁定不要的那条路。
	legacy := &Workflow{ID: "wf1", Graph: WorkflowGraph{Nodes: []GraphNode{
		{ID: "n_start", Type: NodeStart}, {ID: "n_match", Type: NodeMatch}}}}
	two := twoNodeCanvas()
	r := NewApplyPilotRunner(ApplyPilotRunnerDeps{Log: testLogger{}})
	if !r.isApplyWorkflow(legacy) || r.isSiteFlowWorkflow(legacy) {
		t.Error("老画布分类被改了：wf_match 归投递、不该被认成回放")
	}
	if r.isApplyWorkflow(two) || !r.isSiteFlowWorkflow(two) {
		t.Error("两节点画布分类错了：wf_source 归回放，且它不含任何投递阶段节点")
	}
}

func TestSiteFlow_UnreadableGraphStillWins(t *testing.T) {
	// 新增的分派分支不许吃掉「画布读不出来」那一档（那种画布上根本数不出节点）。
	wf := twoNodeCanvas()
	wf.GraphUnreadable = true
	wf.GraphErr = ": unexpected end of JSON input"
	status, summary := newSiteFlowRunner(&stubFlowStore{rows: map[string]*applypilot.SiteFlow{"n_src": siteFlowReadyFlow("n_src", 0)}},
		"", &stubStepRunner{}, nil).RunWorkflow(context.Background(), wf, "auto")
	if status != RunFailed || !strings.Contains(summary, "画布读不出来") {
		t.Fatalf("坏画布必须仍走那句原文，读到 %q / %q", status, summary)
	}
}

func TestSiteFlow_ReceiptIsClippedAndMarked(t *testing.T) {
	long := strings.Repeat("感", 300) + "\n第二行"
	got := clipSiteFlowText(long)
	if !strings.HasSuffix(got, "…（已截断）") {
		t.Errorf("截断必须留痕，读到 %q", got)
	}
	if strings.Contains(got, "\n") {
		t.Errorf("摘要是行文本，回执里的换行要压掉：%q", got)
	}
	if len([]rune(got)) > siteFlowReceiptClip+8 {
		t.Errorf("没截住：%d 字", len([]rune(got)))
	}
	// 按字头回退：切在汉字中间会留下 U+FFFD，界面读起来像正文坏了。
	if strings.ContainsRune(got, utf8.RuneError) {
		t.Errorf("把汉字切坏了")
	}
	// 短回执那一支也要单独验换行：上面那条 300 字的夹具里，换行是被「截断」顺手切掉的，
	// 只靠它验压行，等于把压行那一刀藏在截断后面（台账 S17 实测存活过一轮）。
	if short := clipSiteFlowText("已收到\n请尽快联系"); strings.Contains(short, "\n") {
		t.Errorf("没到截断长度时换行也要压掉：%q", short)
	}
	if clipSiteFlowText("   ") != "" {
		t.Error("空回执不该变成一串空格进摘要")
	}
}
