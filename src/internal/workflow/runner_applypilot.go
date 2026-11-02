package workflow

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// applyStageTypes 属于「自动投简历」工具链的节点类型。工作流画布只要出现其中之一，
// 即视为投递工作流，交给 applypilot.AutoPilot 真正跑一轮。
//
// 注意：默认工作流的「执行工具」节点类型是 wf_discover（与自动投简历共用同一入口语义），
// 但它不同时具备下列更具体的节点，因此不会被误判为投递工作流——投递工作流必须至少包含
// match/tailor/review/apply/followup 之一。
var applyStageTypes = map[string]bool{
	NodeMatch:    true,
	NodeTailor:   true,
	NodeReview:   true,
	NodeApply:    true,
	NodeFollowUp: true,
}

// ApplyPilotRunner 把 applypilot 引擎接到 workflow.Executor：按画布语义驱动对应子 Agent。
//
// 两条路径：
//   - 投递工作流（含 match/tailor/review/apply/followup 之一）：调用 applypilot.AutoPilot.Run 真正跑
//     一轮「发现 → 评分 → 决策 →（闸口通过才）投递 → 记录」，全程受「绝不代投」策略约束。
//   - 通用工作流（默认工作流 / 用户自建骨架）：**真**派发给工作流绑定的员工，走 agentloop 画布
//     （与定时任务 notify 节点同一个入口 loopsvc.Engine.RunForWorkerAsync，执行路径唯一）。
//     派不出去就如实记 skipped/failed 并点名原因，绝不回一句「模拟执行 N 个节点」的假成功。
type ApplyPilotRunner struct {
	ap        *applypilot.AutoPilot
	candidate *applypilot.Candidate
	// candidateCause：档案在场却不能用时的病因（空 = 真的没配）。只用于跳过文案点名，不参与判定。
	candidateCause string
	query          applypilot.Query
	loop           loopDispatcher
	log            runnerLog
}

// ApplyPilotRunnerDeps 装配依赖。
type ApplyPilotRunnerDeps struct {
	AutoPilot      *applypilot.AutoPilot
	Candidate      *applypilot.Candidate
	CandidateCause string
	Query          applypilot.Query
	Loop           loopDispatcher
	Log            runnerLog
}

// NewApplyPilotRunner 构造。
func NewApplyPilotRunner(d ApplyPilotRunnerDeps) *ApplyPilotRunner {
	return &ApplyPilotRunner{ap: d.AutoPilot, candidate: d.Candidate, candidateCause: d.CandidateCause, query: d.Query, loop: d.Loop, log: d.Log}
}

// loopDispatcher 派发员工画布的契约——与 schedule.Runner 同一形状、同一个生产实现
// （loopsvc.Engine）。收成接口是为了让这一族判据不必起真引擎。
type loopDispatcher interface {
	RunForWorkerAsync(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error)
}

// runnerLog 极简日志（形态对齐 applypilot.Logger / schedule 的 common.LogOf）。
type runnerLog interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
}

// RunWorkflow 实现 workflow.Runner 接口。
func (r *ApplyPilotRunner) RunWorkflow(ctx context.Context, wf *Workflow, reason string) (string, string) {
	// 库里那份画布读不出来：这一轮既不能按投递跑，也不能按通用跑——
	// 空画布与坏画布在界面上长得一样，病因却不同，必须说清是哪一种。
	if wf.GraphUnreadable {
		return RunFailed, "画布读不出来（库里那份 graph_json 解析失败" +
			wf.GraphErr + "）：这一轮一个节点都没跑，先修库里的原文或在界面上重画"
	}
	if r.isApplyWorkflow(wf) {
		return r.runApply(ctx, wf, reason)
	}
	return r.runGeneric(wf)
}

// isApplyWorkflow 是否包含自动投递工具链节点。
func (r *ApplyPilotRunner) isApplyWorkflow(wf *Workflow) bool {
	for _, n := range wf.Graph.Nodes {
		if applyStageTypes[n.Type] {
			return true
		}
	}
	return false
}

// wantsTailor 画布上是否画了「简历定制」节点——决定这一轮要不要花 token。
// 模型装着不等于用户要定制：图上没那一步却去调模型，就是替用户花钱。
func wantsTailor(wf *Workflow) bool {
	for _, n := range wf.Graph.Nodes {
		if n.Type == NodeTailor {
			return true
		}
	}
	return false
}

// runApply 真正跑一轮自动投递（无任值守核心）。
func (r *ApplyPilotRunner) runApply(ctx context.Context, wf *Workflow, reason string) (string, string) {
	if r.ap == nil {
		return RunSkipped, "执行体未装配，跳过"
	}
	if r.candidate == nil {
		if r.candidateCause != "" {
			// 文件在、内容读不出来——这句必须与「没配」长得不一样，否则用户会去覆盖那份好档案。
			return RunSkipped, "候选人档案不能用，跳过本轮：" + r.candidateCause
		}
		return RunSkipped, "无候选人配置，跳过本轮（请在 <数据根>/applypilot/candidate.json 配置 AI 求职员工档案）"
	}
	tailor := wantsTailor(wf)
	apps, err := r.ap.RunRound(ctx, r.candidate, r.query, applypilot.RoundOptions{Tailor: tailor})
	if err != nil {
		switch {
		case errors.Is(err, applypilot.ErrNoSources):
			return RunSkipped, "未配置招聘源，跳过本轮：" + err.Error()
		case errors.Is(err, applypilot.ErrAlreadyRunning):
			return RunSkipped, "上一轮自动投递仍在运行，本次跳过"
		default:
			return RunFailed, "自动投递执行失败：" + err.Error()
		}
	}
	st := r.ap.Status()
	summary := buildApplySummary(wf.Name, st.JobsFetched, apps, tailor, r.ap.TailorReady(), st.RoundCap, st.ProfileErrs, st.HistoryErr, st.Unpersisted)
	r.log.Infof("[workflow] 工作流「%s」自动投递完成：%s", wf.Name, summary)
	return RunOK, summary
}

// buildApplySummary 把一轮执行结果汇总成可人读摘要。
//
// 计数从**本轮产出的 Application** 数，而不是 AutoPilot.Status() 的累计计数器：后者跨轮累加，
// 拿它写「本轮投递 N」会越跑越大（旧实现就存在这个问题）。
//
// tailor=true（画布上画了定制节点）才追加「定制 N」：用户画了那一步就要看得见它成了几条；
// 一条都没成也要显示 0，不许整段消失让人以为没跑。tailorReady=false（这台机器没接模型）时点名原因，
// 否则「定制 0」会被读成「定制全失败」。
//
// roundCap = 本轮生效的条数闸门（Status().RoundCap，0 = 这一轮没跑过/不判）。抓取数超过它时摘要要点名
// 「其余几条一条没碰」：不点名的话「本轮新决策 3」读起来就像「25 条里只有 3 条匹配得上」，而实际是我们
// 自己只看了高分前 3 条——这是同一族口径（降级要看得见）里最后一处会误读的地方。
//
// profileErrs = 本轮那份档案的「列病因」（Status().ProfileErrs）。档案的 skills / preferences 列读不出来时
// 分数与闸门都按缺省走了，摘要必须把它们点名，否则「本轮按高分前 20 条」会被读成按用户配的数跑的。
//
// unpersisted = 本轮「已经处理过、投递记录却没写进库」的几条（Status().Unpersisted）。它们不在 apps 里，所以
// 上面那几档一个都没把它们算进去——摘要必须另说一句它们存在，否则「投递 0」会被读成「什么都没发生」，而实际是
// 雇主那边可能真收到了几份、而我们一条都记不住。
func buildApplySummary(name string, fetched int, apps []applypilot.Application, tailor, tailorReady bool, roundCap int, profileErrs []string, historyErr string, unpersisted []string) string {
	applied, human, skipped, tailored := 0, 0, 0, 0
	for _, a := range apps {
		switch a.Status {
		case applypilot.AppApplied:
			applied++
		case applypilot.AppPending, applypilot.AppNeedsHuman:
			human++
		case applypilot.AppStale, applypilot.AppRejected:
			skipped++
		}
		if a.ResumeVersion != "" {
			tailored++
		}
	}
	out := "自动投递「" + name + "」：抓取 " + itoa(fetched) +
		" / 投递 " + itoa(applied) +
		" / 人工 " + itoa(human) +
		" / 跳过 " + itoa(skipped) +
		"（本轮新决策 " + itoa(len(apps)) + " 条）"
	if tailor {
		out += " / 定制 " + itoa(tailored)
		if !tailorReady {
			out += "（未接入模型，这一步跑不了：请在 AI 配置里设全局默认模型）"
		}
	}
	if roundCap > 0 && fetched > roundCap {
		out += "（本轮只评估高分前 " + itoa(roundCap) + " 条，其余 " + itoa(fetched-roundCap) +
			" 条一条没碰：档案 max_per_round）"
	}
	// 档案病因排在最后：它会修正上面那句的归因（闸门其实是缺省 20，不是用户配的数），读到最后才不打架。
	// 那份快照读不出来时本轮一条都不自动投。这句必须自己说得出原因，否则「人工 N」会被读成
	// 模型没把握，而实际是我们不知道这些职位投没投过（用户 2026-11-02 裁定：照跑、转人工、点名）。
	if historyErr != "" {
		out += "（本轮跨轮去重与每家公司上限没生效，全部转人工：" + historyErr + "）"
	}
	// 落不进库的那几条排在病因之后、档案病因之前：档案那句是修正上面的闸门归因的，惯例仍留最后。
	if len(unpersisted) > 0 {
		out += "（另有 " + itoa(len(unpersisted)) + " 条的本轮结果没写进库：" + strings.Join(unpersisted, "；") +
			"——上面那几档没把它们算进去，而下一轮的去重回问对着空表会说「没投过」，已自动投出的那几条因此可能被再投一次）"
	}
	if len(profileErrs) > 0 {
		out += "（本轮档案读不出来：" + strings.Join(profileErrs, "；") + "）"
	}
	return out
}

// runGeneric 通用画布：把画布上的步骤真派发给工作流绑定的员工（agentloop 画布去执行）。
//
// 三条「跑不动」的形状各点名一处，绝不回 RunOK：引擎没装配、没绑员工、画布只有开始/结束。
// 派发是异步的（与定时任务同一条入口的既有语义）：这里说的是「已交给哪个员工」，
// 不是「员工跑完了」——那一轮做了什么去该员工的执行记录里看，摘要里写明这一点。
func (r *ApplyPilotRunner) runGeneric(wf *Workflow) (string, string) {
	if r.loop == nil {
		return RunSkipped, "通用画布的执行引擎未装配（agentloop 引擎没接进工作流），这一轮一个节点都没跑"
	}
	steps := canvasSteps(wf)
	if len(steps) == 0 {
		return RunSkipped, "画布上除了开始/结束没有可执行的步骤，这一轮一个节点都没跑"
	}
	workerID := strings.TrimSpace(wf.WorkerID)
	if workerID == "" {
		return RunSkipped, "工作流没绑定员工（画布要靠某个员工的 agentloop 跑），这一轮一个节点都没跑"
	}
	task := renderCanvasTask(wf, steps)
	if _, err := r.loop.RunForWorkerAsync(workerID, task, "wf-"+wf.ID, loopsvc.RunOptions{}); err != nil {
		return RunFailed, "派发员工「" + workerID + "」失败：" + err.Error()
	}
	return RunOK, "通用工作流「" + wf.Name + "」已派发给员工 " + workerID +
		"（" + itoa(len(steps)) + " 个步骤；异步执行，这一轮做了什么看该员工的执行记录）"
}

// canvasSteps 画布上可执行的节点，**按连线走出来的顺序**（开始/结束只是入口与汇合，不是要干的活）。
//
// 为什么不能按 `Graph.Nodes` 的数组顺序：数组顺序是「谁先被拖上画布」，连线才是用户表达的流程。
// 派发给员工的任务文本第一句承诺「按画布顺序完成下列步骤」，拿数组顺序去兑现那句就是替用户重排工作流。
// 三条兜底都是「不许静默少东西」：环靠 seen 挡住；连不上线的节点排在末尾照旧交出；
// 画布上没有开始节点时（界面上存得进这种画布）退回数组顺序，一条都不丢。
func canvasSteps(wf *Workflow) []GraphNode {
	byID := make(map[string]GraphNode, len(wf.Graph.Nodes))
	for _, n := range wf.Graph.Nodes {
		byID[n.ID] = n
	}
	out := make([]GraphNode, 0, len(wf.Graph.Nodes))
	seen := make(map[string]bool, len(wf.Graph.Nodes))

	// 邻接表按连线登记顺序建：同一个源上的多条出边，先后是用户在画布上连出来的。
	next := make(map[string][]string, len(wf.Graph.Edges))
	for _, e := range wf.Graph.Edges {
		next[e.From] = append(next[e.From], e.To)
	}

	var walk func(id string)
	walk = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		n, ok := byID[id]
		if ok && n.Type != NodeStart && n.Type != NodeEnd {
			out = append(out, n)
		}
		for _, to := range next[id] {
			walk(to)
		}
	}

	var starts []string
	for _, n := range wf.Graph.Nodes {
		if n.Type == NodeStart && !seen[n.ID] {
			starts = append(starts, n.ID)
		}
	}
	for _, s := range starts {
		walk(s)
	}
	if len(starts) == 0 {
		// 没有开始节点：无线路可走，退回数组顺序（一条都不丢，比「一个步骤都没有」诚实）。
		for _, n := range wf.Graph.Nodes {
			seen[n.ID] = true
			if n.Type != NodeStart && n.Type != NodeEnd {
				out = append(out, n)
			}
		}
		return out
	}
	for _, n := range wf.Graph.Nodes {
		if seen[n.ID] || n.Type == NodeStart || n.Type == NodeEnd {
			continue
		}
		seen[n.ID] = true
		out = append(out, n)
	}
	return out
}

// renderCanvasTask 把画布步骤渲染成派发给员工的任务文本（节点 config 里的 prompt 带上）。
func renderCanvasTask(wf *Workflow, steps []GraphNode) string {
	var b strings.Builder
	b.WriteString("【工作流「" + wf.Name + "」触发】按画布顺序完成下列步骤：\n")
	for i, n := range steps {
		name := strings.TrimSpace(n.Name)
		if name == "" {
			name = n.Type
		}
		b.WriteString(itoa(i+1) + ". " + name)
		if p, ok := n.Config["prompt"].(string); ok && strings.TrimSpace(p) != "" {
			b.WriteString("：" + strings.TrimSpace(p))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// itoa 整数转十进制字符串（避免为这点小事引入 strconv 语义差异，与 applypilot 保持一致）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// ───────────────────────── applypilot.Repo 实现（内存回落版） ─────────────────────────
//
// 生产默认是 applypilot.SQLiteRepo（与 workflow 同库、全局单连接，职位/投递/简历版本跨重启可累积）；
// 本仓储只在 web/factory.go 里那句 EnsureSchema 失败时顶上，保证模块不致命降级。
// 因此它只在进程内有效：重启后历史清空，审核队列回到空——回落路径，不是主路径。

// MemRepo 内存版 applypilot.Repo（SQLite 建表失败时的回落；跨进程重启不保留）。
type MemRepo struct {
	mu    sync.Mutex
	cands map[string]*applypilot.Candidate
	jobs  map[string]applypilot.JobPosting
	apps  map[string]applypilot.Application
	rvs   map[string]applypilot.ResumeVersion
}

// NewMemRepo 构造。
func NewMemRepo() *MemRepo {
	return &MemRepo{
		cands: map[string]*applypilot.Candidate{},
		jobs:  map[string]applypilot.JobPosting{},
		apps:  map[string]applypilot.Application{},
		rvs:   map[string]applypilot.ResumeVersion{},
	}
}

func (m *MemRepo) SaveCandidate(c *applypilot.Candidate) error {
	if c == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *c
	m.cands[c.ID] = &cp
	return nil
}

func (m *MemRepo) SaveJob(j applypilot.JobPosting) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs[j.ID] = j
	return nil
}

func (m *MemRepo) SaveApplication(a applypilot.Application) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.apps[a.ID] = a
	return nil
}

func (m *MemRepo) FindApplication(cid, jid string) (applypilot.Application, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.apps {
		if a.CandidateID == cid && a.JobID == jid {
			return a, true, nil
		}
	}
	return applypilot.Application{}, false, nil
}

func (m *MemRepo) FindApplicationByID(id string) (applypilot.Application, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	return a, ok, nil
}

func (m *MemRepo) GetJob(id string) (applypilot.JobPosting, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	return j, ok, nil
}

func (m *MemRepo) GetCandidate(id string) (*applypilot.Candidate, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.cands[id]
	if !ok {
		return nil, false, nil
	}
	cp := *c
	return &cp, true, nil
}

func (m *MemRepo) ListApplications() ([]applypilot.Application, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]applypilot.Application, 0, len(m.apps))
	for _, a := range m.apps {
		out = append(out, a)
	}
	return out, nil
}

func (m *MemRepo) SaveResumeVersion(rv applypilot.ResumeVersion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rvs[rv.ID] = rv
	return nil
}

// GetResumeVersion 按 id 取一份定制简历（与 SQLite 版同一语义：库里缺这一行回 (零值,false,nil)；
// 内存版不会「读不出来」，err 恒 nil——那正是它当夹具的用途，坏行那一档由 SQLite 版与桩负责）。
func (m *MemRepo) GetResumeVersion(id string) (applypilot.ResumeVersion, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rv, ok := m.rvs[id]
	return rv, ok, nil
}

// ListApplicationPage 过滤 + 分页（最新在前，同毫秒按 id 定序），并回命中总数。
//
// 次序口径与 SQLiteRepo.ListApplicationPage 逐字一致：内存版是 SQLite 建表失败时的回落，
// 两处排序不一样，用户就会在同一页面上看到两种「最新在前」。
func (m *MemRepo) ListApplicationPage(statuses []string, limit, offset int) ([]applypilot.Application, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := map[string]bool{}
	for _, s := range statuses {
		if s = strings.TrimSpace(s); s != "" {
			want[s] = true
		}
	}
	out := make([]applypilot.Application, 0, len(m.apps))
	for _, a := range m.apps {
		if len(want) > 0 && !want[a.Status] {
			continue
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	total := len(out)
	if offset > 0 {
		if offset >= total {
			return nil, total, nil
		}
		out = out[offset:]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, total, nil
}
