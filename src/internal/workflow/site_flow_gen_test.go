package workflow

import (
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// fakeFlowStore 站点工作流读写面的内存替身（记下每一次落库，判据看的就是「最后那一行是什么」）。
type fakeFlowStore struct {
	rows      map[string]*applypilot.SiteFlow
	saves     []*applypilot.SiteFlow
	saveErr   error
	failFirst int // 前 failFirst 次落库故意失败（模拟一次性的 SQLite 写锁），用来验证重试能恢复。
}

func newFakeFlowStore() *fakeFlowStore {
	return &fakeFlowStore{rows: map[string]*applypilot.SiteFlow{}}
}

func (s *fakeFlowStore) SaveSiteFlow(f *applypilot.SiteFlow) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	if s.failFirst > 0 {
		s.failFirst--
		return errors.New("transient lock")
	}
	// 深拷一份：被测代码会继续改同一个对象，判据要看得见「当时落库的那一版」。
	cp := *f
	cp.Steps = append([]applypilot.SiteStep(nil), f.Steps...)
	s.rows[f.WorkflowID+"/"+f.NodeID] = &cp
	s.saves = append(s.saves, &cp)
	return nil
}

func (s *fakeFlowStore) SiteFlowForNode(wfID, nodeID string) (*applypilot.SiteFlow, bool, error) {
	f, ok := s.rows[wfID+"/"+nodeID]
	return f, ok, nil
}

func (s *fakeFlowStore) ListSiteFlows(wfID string) ([]*applypilot.SiteFlow, error) {
	var out []*applypilot.SiteFlow
	for _, f := range s.rows {
		if f.WorkflowID == wfID {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s *fakeFlowStore) DeleteSiteFlowsByWorkflow(wfID string) error { return nil }

// last 返回最后一次落库的那一行（生成链的每条判据都只看终态）。
func (s *fakeFlowStore) last(t *testing.T) *applypilot.SiteFlow {
	t.Helper()
	if len(s.saves) == 0 {
		t.Fatal("一次都没落库")
	}
	return s.saves[len(s.saves)-1]
}

// fakeFlowLoop 派发替身：记下任务文本，并把 OnComplete 留给用例手动触发（异步链要能定帧判读）。
type fakeFlowLoop struct {
	task     string
	worker   string
	sid      string
	sids     []string
	complete func(*loopdao.LoopRun)
	err      error
}

func (l *fakeFlowLoop) RunForWorkerAsync(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error) {
	// 每一枚都留下：判「重新生成有没有换会话」要看整串，不是最后一个。
	l.worker, l.task, l.sid = workerID, task, chatSessionID
	l.sids = append(l.sids, chatSessionID)
	l.complete = opts.OnComplete
	if l.err != nil {
		return nil, l.err
	}
	return &loopdao.LoopRun{Status: loopdao.LoopStatusRunning}, nil
}

// fire 用给定运行收尾触发完成回调；nil 表示「引擎连收尾记录都没给」。
func (l *fakeFlowLoop) fire(run *loopdao.LoopRun) {
	if l.complete != nil {
		l.complete(run)
	}
}

// goodSteps 一份「真的在驱动浏览器」的输出文本（含代码围栏，模拟模型的真实回法）。
// noUploadSteps 一份「每一步都成了、但从没把文件传上去」的序列（第 23 轮 N-10 的靶子）。
const noUploadSteps = `[{"tool":"browser_navigate","args":{"url":"https://zhipin.com/job/1"}},{"tool":"browser_type","args":{"selector":"#email","text":"zs@e.com"}},{"tool":"browser_click","args":{"selector":"#submit"}}]`

// blankFilePathSteps 有 browser_upload 那一格、file_path 却是空的：控件点到了，文件没进去。
const blankFilePathSteps = `[{"tool":"browser_navigate","args":{"url":"https://zhipin.com/job/1"}},{"tool":"browser_upload","args":{"selector":"input[type=file]","file_path":"   "}}]`

// relativeUploadSteps 传的是相对该员工工作目录的名字——与钉住那份是同一个文件，只是写法不同。
const relativeUploadSteps = `[{"tool":"browser_navigate","args":{"url":"https://zhipin.com/job/1"}},{"tool":"browser_upload","args":{"file_path":"resume-e2e.txt"}}]`

const goodSteps = "摸完了，流程如下：\n```json\n[\n{\"tool\":\"browser_navigate\",\"summary\":\"打开职位页\",\"args\":{\"url\":\"https://zhipin.com/job/1\"}},\n{\"tool\":\"browser_upload\",\"summary\":\"传简历\",\"args\":{\"file_path\":\"D:/r.pdf\",\"timeout\":5000}},\n{\"tool\":\"browser_click\",\"summary\":\"提交\",\"args\":{\"selector\":\"button[type=submit]\"}}\n]\n```"

// doneRun 造一次「跑完了、最后一句是这段输出」的运行记录。
func doneRun(out string, calls int) *loopdao.LoopRun {
	return &loopdao.LoopRun{Status: loopdao.LoopStatusDone, LastOutput: out, TotalCalls: calls}
}

func genDeps() (*SiteFlowGenerator, *fakeFlowLoop, *fakeFlowStore) {
	l := &fakeFlowLoop{}
	s := newFakeFlowStore()
	return NewSiteFlowGenerator(SiteFlowGeneratorDeps{Loop: l, Flows: s}), l, s
}

func baseInput() GenerateInput {
	return GenerateInput{WorkflowID: "wf1", NodeID: "n_src", Site: "zhipin.com",
		URL: "https://zhipin.com/web/geek/job", Keywords: "Go", City: "上海",
		ResumePath: "D:/r.pdf", WorkerID: "w1"}
}

// TestSiteFlowGen_InputGates 三样输入缺一样都必须当场报错并且不落行——
// 「点了生成但库里没这一行」在界面上和「没点过」长得一样。
func TestSiteFlowGen_InputGates(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*GenerateInput)
	}{
		{"没填网址", func(in *GenerateInput) { in.URL = "" }},
		{"没绑员工", func(in *GenerateInput) { in.WorkerID = "  " }},
		{"缺节点", func(in *GenerateInput) { in.NodeID = "" }},
	}
	for _, c := range cases {
		g, l, s := genDeps()
		in := baseInput()
		c.mut(&in)
		if _, err := g.Generate(in); err == nil {
			t.Fatalf("%s：要报错", c.name)
		}
		if len(s.saves) != 0 {
			t.Fatalf("%s：报错前不该落行，got %d 次", c.name, len(s.saves))
		}
		if l.task != "" {
			t.Fatalf("%s：不该已经派发出去", c.name)
		}
	}
}

// TestSiteFlowGen_GeneratingThenReady 正向整链：先落 generating，跑通后覆盖成 ready，并记下通过时刻与职位入口。
func TestSiteFlowGen_GeneratingThenReady(t *testing.T) {
	g, l, s := genDeps()
	f, err := g.Generate(baseInput())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if f.Status != applypilot.SiteFlowGenerating {
		t.Fatalf("返回的那一行应是 generating，got %s", f.Status)
	}
	if !strings.Contains(l.task, "browser_navigate") || !strings.Contains(l.task, "https://zhipin.com/web/geek/job") {
		t.Fatal("任务文本要既给出工具名单又给出入口网址")
	}
	if !strings.Contains(l.task, "D:/r.pdf") {
		t.Fatal("任务文本要带上简历路径，否则上传那一步只能是编的")
	}
	if !strings.HasPrefix(l.sid, "wfsrc-wf1-n_src-") {
		t.Fatalf("会话 id 要带 (工作流,节点) 前缀好认，got %q", l.sid)
	}
	// 后缀必须是当轮新造的：沿用上一轮那枚会话，模型读的就是上一轮的自己（N-11b）。
	if l.sid == "wfsrc-wf1-n_src" {
		t.Fatal("会话 id 又变回按 (工作流,节点) 定死了，重新生成会读到上一轮的上下文")
	}

	l.fire(doneRun(goodSteps, 7))
	got := s.last(t)
	if got.Status != applypilot.SiteFlowReady {
		t.Fatalf("跑通了就该 ready，got %s cause=%s", got.Status, got.Cause)
	}
	if len(got.Steps) != 3 || got.Steps[1].Args["timeout"] != "5000" {
		t.Fatalf("三步都要落库、数字参数要转成文本，got %+v", got.Steps)
	}
	if got.ProvenAt == 0 {
		t.Fatal("ready 必须记下通过时刻（界面据此显示这份序列多大年龄）")
	}
	if got.JobURL != "https://zhipin.com/job/1" {
		t.Fatalf("JobURL 取最后一次 browser_navigate 的地址，got %q", got.JobURL)
	}
}

// TestSiteFlowGen_NeverReadyWithoutProof 四道闸逐条点名：任何一道不过都不能是 ready，
// 而且病因里要能读出是哪一个形状（口径②）。
func TestSiteFlowGen_NeverReadyWithoutProof(t *testing.T) {
	cases := []struct {
		name    string
		run     *loopdao.LoopRun
		wantSub string
	}{
		{"这一轮没跑完",
			&loopdao.LoopRun{Status: loopdao.LoopStatusError, ErrorMsg: "模型超时", TotalCalls: 3}, "error"},
		{"只问了一次就收尾（没给工具留一轮）",
			doneRun(goodSteps, 1), "模型问答次数"},
		{"一次都没问（连答案都是编的）",
			doneRun(goodSteps, 0), "模型问答次数"},
		{"最后一句没有 JSON",
			doneRun("我没能打开那个页面", 4), "JSON"},
		{"步里混了不存在的工具",
			doneRun(`[{"tool":"browser_navigate","args":{"url":"u"}},{"tool":"browser_fill_form"}]`, 4), "browser_fill_form"},
		{"没有 navigate 这一步",
			doneRun(`[{"tool":"browser_click","args":{"selector":"x"}}]`, 4), "browser_navigate"},
		{"钉了简历却没传上去",
			doneRun(noUploadSteps, 6), "没把简历传上去"},
		{"上传那步没给文件路径",
			doneRun(blankFilePathSteps, 6), "没把简历传上去"},
	}
	for _, c := range cases {
		g, l, s := genDeps()
		if _, err := g.Generate(baseInput()); err != nil {
			t.Fatalf("%s：Generate: %v", c.name, err)
		}
		l.fire(c.run)
		got := s.last(t)
		if got.Status != applypilot.SiteFlowFailed {
			t.Fatalf("%s：不能落成 %s", c.name, got.Status)
		}
		if !strings.Contains(got.Cause, c.wantSub) {
			t.Fatalf("%s：病因要含 %q，got %q", c.name, c.wantSub, got.Cause)
		}
	}
}

// TestSiteFlowGen_CompleteWithNilRun 引擎给了回调却没给运行记录：要说「没有收尾记录」，不许留在 generating。
func TestSiteFlowGen_CompleteWithNilRun(t *testing.T) {
	g, l, s := genDeps()
	if _, err := g.Generate(baseInput()); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	l.fire(nil)
	got := s.last(t)
	if got.Status != applypilot.SiteFlowFailed || !strings.Contains(got.Cause, "收尾记录") {
		t.Fatalf("got %s / %s", got.Status, got.Cause)
	}
}

// TestSiteFlowGen_DispatchFailureMarksRow 派发失败要当场把这行写成 failed（否则界面永远转在「生成中」）。
func TestSiteFlowGen_DispatchFailureMarksRow(t *testing.T) {
	g, l, s := genDeps()
	l.err = errors.New("引擎挂了")
	if _, err := g.Generate(baseInput()); err == nil {
		t.Fatal("派发失败要回错误")
	}
	got := s.last(t)
	if got.Status != applypilot.SiteFlowFailed || !strings.Contains(got.Cause, "引擎挂了") {
		t.Fatalf("要把派发错误写进病因，got %s / %s", got.Status, got.Cause)
	}
}

// TestSiteFlowGen_NilEngineAndNilStore 两种装配缺失都得点名，不能读成「用户还没生成」。
func TestSiteFlowGen_NilEngineAndNilStore(t *testing.T) {
	s := newFakeFlowStore()
	g := NewSiteFlowGenerator(SiteFlowGeneratorDeps{Flows: s})
	if _, err := g.Generate(baseInput()); err == nil {
		t.Fatal("引擎没装配要报错")
	}
	got := s.last(t)
	if got.Status != applypilot.SiteFlowFailed || !strings.Contains(got.Cause, "未装配") {
		t.Fatalf("要把「没装配」写进这一行，got %s / %s", got.Status, got.Cause)
	}

	g2 := NewSiteFlowGenerator(SiteFlowGeneratorDeps{Loop: &fakeFlowLoop{}})
	if _, err := g2.Generate(baseInput()); !errors.Is(err, applypilot.ErrSiteFlowStoreNil) {
		t.Fatalf("存储没装配要回 ErrSiteFlowStoreNil，got %v", err)
	}
}

// TestSiteFlowGen_SaveFailurePropagates 收尾写不进去时必须打日志而不是静默——
// 那意味着界面上的「生成中」永远不会变成结果。
func TestSiteFlowGen_SaveFailurePropagates(t *testing.T) {
	l := &fakeFlowLoop{}
	s := newFakeFlowStore()
	log := &captureFlowLog{}
	g := NewSiteFlowGenerator(SiteFlowGeneratorDeps{Loop: l, Flows: s, Log: log})
	if _, err := g.Generate(baseInput()); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	s.saveErr = errors.New("库锁住了")
	l.fire(doneRun(goodSteps, 5))
	if len(s.saves) != 1 {
		t.Fatalf("坏库之后不该有多余落库，got %d", len(s.saves))
	}
	if len(log.warns) == 0 {
		t.Fatal("收尾写不进库必须打一条警告，否则「生成中」会永远转下去还没人知道")
	}
}

// TestSiteFlowGen_TransientSaveFailureRecovers 一次性写锁（导入大批量时真的会阻塞数秒）落库失败时，
// 收尾必须退避重试而不是把这一轮跑通的结果丢掉——丢掉了界面上就是「生成中」永远变不成结果，
// 而角标那句「等了十分钟，后台跑完会照样落库」就是在骗人。坏库只发生一次就要自愈。
func TestSiteFlowGen_TransientSaveFailureRecovers(t *testing.T) {
	l := &fakeFlowLoop{}
	s := newFakeFlowStore()
	log := &captureFlowLog{}
	g := NewSiteFlowGenerator(SiteFlowGeneratorDeps{Loop: l, Flows: s, Log: log})
	if _, err := g.Generate(baseInput()); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	s.failFirst = 1 // 收尾那一次落库故意失败一次（模拟一次性 SQLite 写锁），随后自愈。
	l.fire(doneRun(goodSteps, 7))
	got := s.last(t)
	if got.Status != applypilot.SiteFlowReady {
		t.Fatalf("一次性写锁之后要重试成功，got %s cause=%s", got.Status, got.Cause)
	}
	if len(s.saves) != 2 {
		t.Fatalf("生成落 1 次 + 收尾重试成功落 1 次，应为 2，got %d", len(s.saves))
	}
	if len(log.warns) != 0 {
		t.Fatalf("自愈后不该留下警告，got %v", log.warns)
	}
}

// TestSiteFlowGen_ParseTolerances 解析层的三样容错：围栏、数组前后的废话、args 里的布尔。
func TestSiteFlowGen_ParseTolerances(t *testing.T) {
	steps, err := parseSiteFlowSteps("结果：\n[{\"tool\":\"browser_press\",\"summary\":\"回车\",\"args\":{\"enter\":true,\"ms\":120.5}}]")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if steps[0].Args["enter"] != "true" || steps[0].Args["ms"] != "120.5" {
		t.Fatalf("布尔/小数要转成可回放的文本，got %+v", steps[0].Args)
	}
	if _, err := parseSiteFlowSteps(""); err == nil {
		t.Fatal("空输出要报错")
	}
	if _, err := parseSiteFlowSteps("没有数组"); err == nil {
		t.Fatal("没有 JSON 数组要报错")
	}
	if _, err := parseSiteFlowSteps("[]"); err == nil {
		t.Fatal("空数组要报错，不能当成「跑通了一步都没有」")
	}
}

// TestFlowInputFromNode 从画布两枚节点组装生成输入：简历路径来自简历节点，不是招聘源节点自己。
func TestFlowInputFromNode(t *testing.T) {
	wf := &Workflow{ID: "wf1", WorkerID: "w1", Graph: WorkflowGraph{Nodes: []GraphNode{
		{ID: "n_resume", Type: NodeResume, Config: map[string]any{"resumePath": "D:/a.pdf", "limit": float64(20)}},
		{ID: "n_src", Type: NodeSource, Config: map[string]any{"site": "zhipin.com", "url": "https://z",
			"keywords": "Go", "city": "上海"}},
	}}}
	in, cause := FlowInputFromNode(wf, wf.Graph.Nodes[1])
	if cause != "" {
		t.Fatalf("录入齐了不该有病因: %q", cause)
	}
	if in.ResumePath != "D:/a.pdf" || in.Site != "zhipin.com" || in.WorkerID != "w1" {
		t.Fatalf("组装错了: %+v", in)
	}
	if _, cause := FlowInputFromNode(wf, GraphNode{ID: "n_src"}); cause == "" {
		t.Fatal("节点上没录网址要给出病因")
	}
	wf.WorkerID = ""
	if _, cause := FlowInputFromNode(wf, wf.Graph.Nodes[1]); !strings.Contains(cause, "员工") {
		t.Fatalf("没绑员工要说没绑员工，got %q", cause)
	}
}

// captureFlowLog 极简日志替身：只关心「有没有留下那句警告」。
type captureFlowLog struct{ warns []string }

func (m *captureFlowLog) Infof(string, ...any)     {}
func (m *captureFlowLog) Warnf(f string, a ...any) { m.warns = append(m.warns, f) }

// TestSiteFlowGen_NoPinnedResumeNeedsNoUpload 没钉简历时（档案里只有正文，或画布上压根没有简历节点）
// 提示词走的是「附件那一步只做到定位到上传控件」那一支，这一道闸必须整个跳过——
// 否则每一次如实的无附件生成都会被判成「没把简历传上去」，等于我们替用户编了一句病因。
func TestSiteFlowGen_NoPinnedResumeNeedsNoUpload(t *testing.T) {
	g, l, s := genDeps()
	in := baseInput()
	in.ResumePath = ""
	if _, err := g.Generate(in); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if strings.Contains(l.task, "browser_upload 上传这个文件") {
		t.Fatal("没钉简历还叫模型去上传：提示词该走「只定位到控件」那一支")
	}
	l.fire(doneRun(noUploadSteps, 6))
	got := s.last(t)
	if got.Status != applypilot.SiteFlowReady {
		t.Fatalf("没钉简历就不该要求上传步，got %s cause=%s", got.Status, got.Cause)
	}
}

// TestSiteFlowGen_CauseNamesThePinnedResume 病因里要读出「钉住的是哪一份」，不能只说「没传上简历」。
// 用户下一步要么去档案里补原件、要么换一份简历再生成，那一句里的路径就是他做这件事的唯一线索。
func TestSiteFlowGen_CauseNamesThePinnedResume(t *testing.T) {
	g, l, s := genDeps()
	if _, err := g.Generate(baseInput()); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	l.fire(doneRun(noUploadSteps, 6))
	got := s.last(t)
	if got.Status != applypilot.SiteFlowFailed {
		t.Fatalf("钉了简历却没传，不能算已验证，got %s", got.Status)
	}
	for _, needle := range []string{"没把简历传上去", baseInput().ResumePath} {
		if !strings.Contains(got.Cause, needle) {
			t.Fatalf("病因少了那一句（要含 %q）：%q", needle, got.Cause)
		}
	}
}

// TestSiteFlowGen_UploadPathIsNotStringMatched 这一道只判「有没有真把文件传上去」，不判传的是不是钉住那一串字符。
// 模型给的名字常是相对该员工工作目录的（回放时 browser_upload 按那个目录解析，e2e 真就这么跑），
// 按相等比会把「真的传了」判成 failed——一句编出来的病因比没有病因更坏。
// 这一条同时是台账的靶子：把判据改成比对 pinnedResume 的那一格变异要在这里被抓。
func TestSiteFlowGen_UploadPathIsNotStringMatched(t *testing.T) {
	g, l, s := genDeps()
	in := baseInput()
	in.ResumePath = "D:/data/work/uploads/resume-e2e.txt"
	if _, err := g.Generate(in); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	l.fire(doneRun(relativeUploadSteps, 6))
	got := s.last(t)
	if got.Status != applypilot.SiteFlowReady {
		t.Fatalf("同一个文件、写法不同，照样算传了简历，got %s cause=%s", got.Status, got.Cause)
	}
}

// TestSiteFlowGen_FreshSessionPerAttempt 重新生成必须换会话 id（第 24 轮 N-11b）。
//
// 为什么单独立一条：整条链在界面上只看「点了生成，过一会儿出结果」，读到上一轮的上下文
// 也一样出结果，而且出的是上一轮那份结果——除了会话 id，没有任何一处能看出这一轮没跑过。
// TestSiteFlowGen_TwoRoundsIsEnough 两轮问答就够算「真的驱动过浏览器」——这是第 2 道闸那个 2 的正判据。
//
// 为什么单独立一条：闸口取 TotalCalls<2（这个计数是本轮模型问答次数，internal/loop/services/engine_run.go:575）。
// 一次问出工具、一次收答案，是一轮真跑过的下限；把尺子挪到 <3 也照样拦住「问一次就交答案」，
// 界面与病因都看不出差别——这一条就是钉住那枚 2 的，动了它必须掉色。
func TestSiteFlowGen_TwoRoundsIsEnough(t *testing.T) {
	g, l, s := genDeps()
	if _, err := g.Generate(baseInput()); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	l.fire(doneRun(goodSteps, 2))
	if got := s.last(t); got.Status != applypilot.SiteFlowReady {
		t.Fatalf("问两轮、中间那轮确实在等工具回话，就该算跑通，got %s cause=%s", got.Status, got.Cause)
	}
}

func TestSiteFlowGen_FreshSessionPerAttempt(t *testing.T) {
	g, l, _ := genDeps()
	if _, err := g.Generate(baseInput()); err != nil {
		t.Fatalf("第一次 Generate: %v", err)
	}
	if _, err := g.Generate(baseInput()); err != nil {
		t.Fatalf("第二次 Generate: %v", err)
	}
	if len(l.sids) != 2 {
		t.Fatalf("两次生成都要派发出去，got %d 次", len(l.sids))
	}
	if l.sids[0] == l.sids[1] {
		t.Fatalf("两次生成用了同一枚会话，第二轮会读到第一轮的上下文：%q", l.sids[0])
	}
	for i, sid := range l.sids {
		if !strings.HasPrefix(sid, "wfsrc-wf1-n_src-") {
			t.Fatalf("第 %d 次的会话 id 认不出是哪个节点：%q", i+1, sid)
		}
	}
}

// longStepsOut 造一份「正好超上限」的收尾输出：每一步都是合法浏览器工具，只有步数超了。
func longStepsOut(n int) string {
	var b []string
	for i := 0; i < n; i++ {
		b = append(b, `{"tool":"browser_scroll","summary":"往下滚","args":{"pixels":"600"}}`)
	}
	return "摸完了：\n```json\n[" + strings.Join(b, ",") + "]\n```"
}

// TestSiteFlowGen_OverCapacityIsRefused 步数超上限时这一轮判 failed，且不把半截序列交回。
//
// 旧的形状是「截成最后 60 步照样判 ready」：那份序列的开头没了，回放会从一个从没打开过的页面中间开始，
// 而角标上的绿色读数会把它说成一次成功。
func TestSiteFlowGen_OverCapacityIsRefused(t *testing.T) {
	steps, status, cause := judgeSiteFlowRun(doneRun(longStepsOut(applypilot.MaxSiteFlowSteps+1), 3), "D:/r.pdf")
	if status != applypilot.SiteFlowFailed {
		t.Fatalf("超上限要判 failed，got %v", status)
	}
	if steps != nil {
		t.Fatalf("failed 行不许带回一份被切过的序列，got %d 步", len(steps))
	}
	if !strings.Contains(cause, "整份没存") || !strings.Contains(cause, "从没打开过的页面") {
		t.Fatalf("病因要说出「整份没存」和为什么，got %q", cause)
	}
}
