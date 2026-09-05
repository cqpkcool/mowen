package impl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	mem "github.com/mowen/mowen-go/src/internal/memory"
	revdao "github.com/mowen/mowen-go/src/internal/reviewer/dao"
	revmodel "github.com/mowen/mowen-go/src/internal/reviewer/model"
	revsvc "github.com/mowen/mowen-go/src/internal/reviewer/services"
	reviewsvc "github.com/mowen/mowen-go/src/internal/review/services"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// fakeAgent 返回确定性的评审结论，便于断言裁决解析（VERDICT/FINDINGS/REASON）。
type fakeAgent struct {
	content string
}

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

// fakeReviewerRunService 测试用评审调度服务：按预设序列返回决策，便于断言 gate/revise/cycle。
// 评审执行（独立 agent loop）已抽到 src/internal/reviewer 包，单测只验证 studio 的调度/裁决逻辑。
// blockCh 非 nil 时，在第 blockAt 次调用处阻塞，直到 close(blockCh)——用于确定性复现「评审在途」竞态。
type fakeReviewerRunService struct {
	seq     [][]*revmodel.ReviewerDecision
	flat    []*revmodel.ReviewerDecision // 展平后的单评审员决策流（OnReviewerCompleted 用）
	n       int
	blockCh chan struct{}
	blockAt int
}

// OnReviewerCompleted 单评审员入口：串行阶段式评审下由 runReviewCycle 对每个评审员、每轮续改调用一次。
// 测试用 fake 把 seq（二维决策序列）经 flattenDecisions 摊平成一维决策流，
// 每次调用返回第 n 条决策（n 递增）。
func (f *fakeReviewerRunService) OnReviewerCompleted(reviewerID, workerID, sessionID, taskID string, round int) (*revmodel.ReviewerDecision, error) {
	if f.flat == nil {
		f.flat = flattenDecisions(f.seq)
	}
	if f.n >= len(f.flat) {
		return nil, nil
	}
	if f.blockCh != nil && f.n == f.blockAt {
		<-f.blockCh // 阻塞直到测试放行，模拟「评审在途」
	}
	d := f.flat[f.n]
	f.n++
	return d, nil
}

// flattenDecisions 把二维决策序列摊平成一维（用于 OnReviewerCompleted 的单评审员调用语义）。
func flattenDecisions(seq [][]*revmodel.ReviewerDecision) []*revmodel.ReviewerDecision {
	out := make([]*revmodel.ReviewerDecision, 0)
	for _, group := range seq {
		out = append(out, group...)
	}
	return out
}

// fakeDispatcher 测试用续改调度器：只记录 ContinueTask 调用，不真正触发员工（避免依赖真实 ChatSessionManager）。
type fakeDispatcher struct {
	lastContinue  *struct{ workerID, sessionID, taskID, feedback, names string }
	continueCalls int
	lastNotify    *struct{ workerID, sessionID, taskID, text, names string }
	notifyCalls   int
}

func (d *fakeDispatcher) ContinueTask(workerID, sessionID, taskID, newUserText, sourceName string) error {
	d.lastContinue = &struct{ workerID, sessionID, taskID, feedback, names string }{
		workerID, sessionID, taskID, newUserText, sourceName,
	}
	d.continueCalls++
	return nil
}

func (d *fakeDispatcher) NotifyTask(workerID, sessionID, taskID, text, sourceName string) error {
	d.lastNotify = &struct{ workerID, sessionID, taskID, text, names string }{
		workerID, sessionID, taskID, text, sourceName,
	}
	d.notifyCalls++
	return nil
}

// newTestReviewService 用临时库 + 可配置结论的假 agent 装配一个工作室服务（PASS/EXHAUSTED 分支不依赖真实调度器）。
func newTestReviewService(t *testing.T, agent agentsvc.Agent, runSvc revsvc.ReviewerRunService, dispatcher ReviewDispatcher) (*ReviewServiceImpl, *dao.Factory, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "mowen-studio-test")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	dbPath := filepath.Join(dir, "studio.db")
	factory, err := dao.NewFactory(dbPath)
	if err != nil {
		os.RemoveAll(dir)
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	config := cfg.CreateFromArgs([]string{"--rootDir", dir})
	memory := mem.NewMemoryStore(factory.Conversations, factory.Sessions)
	// 【无工作室化】评审员本体 / 跑次 / 决策明细 DAO 由同一 *sql.DB 装配，注入 Deps 供 listStageReviewers
	// 与委员会面板读取（生产路径见 src/internal/web/factory.go 的 NewSqliteReviewerDaos 装配）。
	rDao, rRunDao, _, rDecDao := revdao.NewSqliteReviewerDaos(factory.DB())
	svc := NewReviewService(Deps{
		Agent:       agent,
		Dispatcher:  dispatcher,
		Memory:      memory,
		Config:      config,
		Cycles:      factory.Cycles,
		Verdicts:    factory.Verdicts,
		Artifacts:   factory.Artifacts,
		Tasks:       factory.Tasks,
		Workers:     factory.Workers,
		ReviewerRun: runSvc,
		ReviewerDao: rDao,
		// 委员会「历史」tab 一键清空用；本文件多数用例不触达，仍注入保持与生产一致。
		ReviewerRuns:      rRunDao,
		ReviewerDecisions: rDecDao,
	})
	cleanup := func() { factory.Close(); os.RemoveAll(dir) }
	return svc, factory, cleanup
}

// seedReviewer 在指定员工名下建一名启用评审员（无工作室化：评审员直接归属员工，不经 studio_personas）。
func seedReviewer(t *testing.T, svc *ReviewServiceImpl, workerID, name string, orderNo, maxRevisions int) {
	t.Helper()
	if _, err := svc.reviewerDao.Create(&revmodel.Reviewer{
		WorkerID:     workerID,
		Name:         name,
		Role:         "reviewer",
		SystemPrompt: "请审查代码",
		ModelConfig:  `{"provider":"mock","model":"mock"}`,
		OrderNo:      orderNo,
		MaxRevisions: maxRevisions,
		Enabled:      true,
	}); err != nil {
		t.Fatalf("创建评审员失败: %v", err)
	}
}

// ensureStudio 无工作室化后无 studios 容器实体；评审直接按 worker_id 归属，这里仅作占位（无操作）。
func ensureStudio(t *testing.T, svc *ReviewServiceImpl, workerID string) {
	t.Helper()
	if svc == nil || workerID == "" {
		t.Fatalf("ensureStudio 参数非法 svc=%v workerID=%s", svc, workerID)
	}
}

// studioOf 断言员工已存在评审周期（ReviewAfterTask 内部自动建，断言前再读一次）。
func studioOf(t *testing.T, factory *dao.Factory, workerID string) {
	t.Helper()
	cycles, err := factory.Cycles.ListByWorker(workerID)
	if err != nil {
		t.Fatalf("查询评审周期失败: %v", err)
	}
	if len(cycles) == 0 {
		t.Fatalf("员工尚无评审周期（ReviewAfterTask 应已自动创建）worker=%s", workerID)
	}
}

func TestReviewCycle_AllPass_Approved(t *testing.T) {
	agent := &fakeAgent{content: "VERDICT: PASS\nREASON: 代码整体符合规范。\nFINDINGS:\n- src/main.go:12 变量命名可更清晰\n- src/util.go:45 缺少错误处理"}
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{{{Decision: "pass"}}}}
	svc, factory, cleanup := newTestReviewService(t, agent, runSvc, &fakeDispatcher{})
	defer cleanup()

	workerID := "worker-test-pass"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员A", 0, 3)
	ensureStudio(t, svc, workerID)

	// 直接驱动一轮评审（同步，避免 goroutine 竞态）。
	svc.runReviewCycle(workerID, "sess-pass", "task-pass", false)

	cycles, err := factory.Cycles.ListByWorker(workerID)
	if err != nil {
		t.Fatalf("查询周期失败: %v", err)
	}
	if len(cycles) != 1 {
		t.Fatalf("期望 1 个评审周期，实际 %d", len(cycles))
	}
	if cycles[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("期望周期状态 approved，实际 %q", cycles[0].Status)
	}
	verdicts, err := factory.Verdicts.ListByCycle(cycles[0].ID)
	if err != nil {
		t.Fatalf("查询裁决失败: %v", err)
	}
	if len(verdicts) != 1 {
		t.Fatalf("期望 1 条裁决，实际 %d", len(verdicts))
	}
	if verdicts[0].Verdict != reviewsvc.VerdictPass {
		t.Fatalf("期望裁决 pass，实际 %q", verdicts[0].Verdict)
	}
	// 委员会视图应可聚合（验证 ToJSON 链路不报错）。
	view, err := svc.CommitteeByWorker(workerID)
	if err != nil {
		t.Fatalf("委员会视图失败: %v", err)
	}
	if view == nil || view.Worker == nil {
		t.Fatalf("委员会视图为空")
	}
	if len(view.Rounds) != 1 {
		t.Fatalf("期望 1 轮，实际 %d", len(view.Rounds))
	}
}

func TestReviewCycle_AllFail_Exhausted(t *testing.T) {
	agent := &fakeAgent{content: "VERDICT: FAIL\nREASON: 存在严重缺陷。\nFINDINGS:\n- src/main.go:8 空指针风险"}
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{{{Decision: "fail", Comments: "存在严重缺陷，需要修复 src/main.go:8 的空指针风险。"}}}}
	svc, factory, cleanup := newTestReviewService(t, agent, runSvc, &fakeDispatcher{})
	defer cleanup()

	workerID := "worker-test-fail"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	// maxRevisions=1：首轮不通过即达上限 → exhausted，不进入 ContinueTask 分支。
	seedReviewer(t, svc, workerID, "审查员B", 0, 1)
	ensureStudio(t, svc, workerID)

	svc.runReviewCycle(workerID, "sess-fail", "task-fail", false)

	cycles, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles) != 1 {
		t.Fatalf("期望 1 个周期，实际 %d", len(cycles))
	}
	if cycles[0].Status != reviewsvc.CycleExhausted {
		t.Fatalf("期望周期状态 exhausted，实际 %q", cycles[0].Status)
	}
	verdicts, _ := factory.Verdicts.ListByCycle(cycles[0].ID)
	if len(verdicts) != 1 || verdicts[0].Verdict != reviewsvc.VerdictFail {
		t.Fatalf("期望 1 条 fail 裁决，实际 %+v", verdicts)
	}
}

// TestReviewCycle_NoSubstanceFail_NoFeedbackToWorker 锁定验收核心（用户需求 #3/#4）：
// 评审员只丢「不通过」却说不出改哪儿（评论与证据皆空）→ 视为无意义空话，
// 绝不回写 worker（不建修订子任务、不发任何通知），周期按新语义直接 approved。
// 这防止员工被一句没有信息量的「不通过」打断，也防止污染其上下文。
func TestReviewCycle_NoSubstanceFail_NoFeedbackToWorker(t *testing.T) {
	// 裸 FAIL（无 Comments、无 Evidence）：模拟「只判不通过、不指出问题」的评审员。
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{{{Decision: "fail"}}}}
	disp := &recordingDispatcher{}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: FAIL"}, runSvc, disp)
	defer cleanup()

	workerID := "worker-test-nosub"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员NS", 0, 1)
	ensureStudio(t, svc, workerID)

	svc.runReviewCycle(workerID, "sess-nosub", "task-nosub", false)

	// 红线：绝对不能给 worker 发任何东西。
	if disp.continueCount != 0 {
		t.Fatalf("无实质意见的 FAIL 不应调 ContinueTask，实际 %d", disp.continueCount)
	}
	if disp.notifyCount != 0 {
		t.Fatalf("无实质意见的 FAIL 不应调 NotifyTask，实际 %d", disp.notifyCount)
	}
	// 周期按新语义定终态：没有实质不通过 → approved（而非 exhausted / revising）。
	cycles, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles) != 1 {
		t.Fatalf("期望 1 个周期，实际 %d", len(cycles))
	}
	if cycles[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("无实质意见 FAIL 应直接 approved（不回写 worker），实际 %q", cycles[0].Status)
	}
}

// TestReviewCycle_GenericVerdict_NoFeedbackToWorker 锁定验收核心（用户截图实测场景）：
// 评审员 Comments 非空但只是泛泛判定词（如「评审未收敛」「未通过」「不达标」），
// 不含 file:line 或可执行动作关键词 → 视为无意义空话，不回写 worker，
// 周期按新语义直接 approved（不是 exhausted）。
// 配合 TestReviewCycle_ExhaustedAtCap_NoNotifyAtCap 一起，完整覆盖：
//   - 「裸 fail」（无 Comments） → approved
//   - 「泛泛判定词 fail」       → approved
//   - 「具体问题 fail」         → 触发续改 / 终审（终审也只是落库、不再发 worker）
func TestReviewCycle_GenericVerdict_NoFeedbackToWorker(t *testing.T) {
	// 模拟用户截图里实际出现的评审输出：Comments=「评审未收敛」，无 FINDINGS。
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{{{Decision: "fail", Comments: "评审未收敛"}}}}
	disp := &recordingDispatcher{}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: FAIL"}, runSvc, disp)
	defer cleanup()

	workerID := "worker-test-generic"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员G", 0, 1)
	ensureStudio(t, svc, workerID)

	svc.runReviewCycle(workerID, "sess-generic", "task-generic", false)

	// 红线：泛泛判定词 → 任何形式都不发 worker
	if disp.continueCount != 0 {
		t.Fatalf("泛泛判定词不应调 ContinueTask，实际 %d", disp.continueCount)
	}
	if disp.notifyCount != 0 {
		t.Fatalf("泛泛判定词不应调 NotifyTask（终审通知也已彻底停发），实际 %d", disp.notifyCount)
	}
	// 没有实质意见的 FAIL → approved（不是 exhausted）
	cycles, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles) != 1 {
		t.Fatalf("期望 1 个周期，实际 %d", len(cycles))
	}
	if cycles[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("泛泛判定词 FAIL 应直接 approved，实际 %q", cycles[0].Status)
	}
}

// TestComposeSingleFeedback 验证验收核心 #1：回给员工的反馈是「简明结论 + 最多 3 条 file:line 意见」。
// 串行阶段式（需求 §二）下反馈恒为**单个评审员**的意见，故直接测 composeSingleFeedback。
// 形态要求：像真人发消息一样，以评审员自己的一句结论开头，**不带任何系统口吻抬头**
// （如「评审未通过，请修订：」「具体问题：」这类模板化前缀）。
func TestComposeSingleFeedback(t *testing.T) {
	ev := jsonx.ParseArray(`[{"file":"src/a.go","line":"12","issue":"空指针"},{"file":"src/b.go","line":"5","issue":"命名"}]`)
	out, who := composeSingleFeedback("委员甲", "存在空指针风险与命名问题", ev)
	if who != "委员甲" {
		t.Fatalf("角色名应为评审员本人，实际 %q", who)
	}
	// 【红线】不得出现任何系统/模板化抬头：反馈必须像自然人发的一句话。
	for _, banned := range []string{"评审未通过，请修订", "具体问题", "请修订", "评审反馈", "暂无具体定位"} {
		if strings.Contains(out, banned) {
			t.Fatalf("反馈不应含模板化文案 %q: %q", banned, out)
		}
	}
	// 首行即评审员的一句结论（不是任何系统前缀）。
	if !strings.HasPrefix(out, "存在空指针风险与命名问题") {
		t.Fatalf("反馈应以评审员结论开头（模拟人发消息），实际: %q", out)
	}
	// 结论与具体意见之间空一行，意见为「- file:line issue」清单。
	if !strings.Contains(out, "存在空指针风险与命名问题\n\n- ") {
		t.Fatalf("结论与意见之间应空一行: %q", out)
	}
	if !strings.Contains(out, "src/a.go:12 空指针") || !strings.Contains(out, "src/b.go:5 命名") {
		t.Fatalf("未含 file:line 具体意见: %q", out)
	}
	if strings.Contains(out, "VERDICT") || strings.Contains(out, "FINDINGS") {
		t.Fatalf("反馈不得含评审员私审原文: %q", out)
	}

	// 无证据时：只发结论，不补任何占位行（模拟人发消息：有啥说啥）。
	bare, _ := composeSingleFeedback("委员丙", "整体可以，但缺测试覆盖", jsonx.NewArray())
	if bare != "整体可以，但缺测试覆盖" {
		t.Fatalf("无证据时应只发一句结论，实际: %q", bare)
	}
	// 结论为空时的兜底。
	fallback, _ := composeSingleFeedback("委员丁", "   ", jsonx.NewArray())
	if fallback != "未达到验收标准" {
		t.Fatalf("空结论兜底文案不符: %q", fallback)
	}

	// ≤5 条意见（P0-4c 放宽，原上限 3）：构造 6 条，确认第 6 条被截断，前 5 条保留。
	many := jsonx.ParseArray(`[{"file":"f1","issue":"i1"},{"file":"f2","issue":"i2"},{"file":"f3","issue":"i3"},{"file":"f4","issue":"i4"},{"file":"f5","issue":"i5"},{"file":"f6","issue":"i6"}]`)
	out2, _ := composeSingleFeedback("委员乙", "多处不达标", many)
	if strings.Contains(out2, "f6") {
		t.Fatalf("意见未截断到 5 条（出现了第 6 条 f6）: %q", out2)
	}
	if !strings.Contains(out2, "f1") || !strings.Contains(out2, "f5") {
		t.Fatalf("前 5 条意见应保留: %q", out2)
	}
}

// TestReviewCycle_TerminalGuard_NoRerun 验证验收核心：已「通过」的周期不会被重复触发污染。
// 复现真实 bug：worker 完成任务钩子（OnWorkerTaskDone）对同一 task 重复 firing 时，
// 旧实现会把 round 递增并再次评审，导致一个已 approved 的周期被翻转为 exhausted。
func TestReviewCycle_TerminalGuard_NoRerun(t *testing.T) {
	agent := &fakeAgent{content: "VERDICT: PASS\nREASON: 代码整体符合规范。\nFINDINGS:\n- src/main.go:12 命名可更清晰"}
	// 每次评审都返回 PASS：首轮 approved；重复触发（终态保护拦截，不调用 OnTaskCompleted）；
	// 显式手动重审（allowRerun）再次 PASS → 累计 2 条裁决。
	// 注意：第 2 次触发被终态保护跳过（不调用 OnTaskCompleted），故序列只需 2 项（首轮 / 手动重审）。
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{
		{{Decision: "pass"}},
		{{Decision: "pass"}},
	}}
	svc, factory, cleanup := newTestReviewService(t, agent, runSvc, &fakeDispatcher{})
	defer cleanup()

	workerID := "worker-test-guard"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员C", 0, 3)
	ensureStudio(t, svc, workerID)

	// 首轮评审：agent 恒 PASS → 周期应直接 approved（不进入 ContinueTask 分支）。
	svc.runReviewCycle(workerID, "sess-guard", "task-guard", false)
	cycles, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles) != 1 || cycles[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("首轮期望 1 个 approved 周期，实际 %d / %q", len(cycles), safeStatus(cycles))
	}
	firstRound := cycles[0].Round
	firstVerdicts, _ := factory.Verdicts.ListByCycle(cycles[0].ID)
	if len(firstVerdicts) != 1 {
		t.Fatalf("首轮期望 1 条裁决，实际 %d", len(firstVerdicts))
	}

	// 重复触发（模拟钩子对同一 task 再次 firing，allowRerun=false 的自动路径）：
	// 必须被终态保护拦截，不得递增 round、不得新增裁决、不得翻转为 exhausted。
	svc.runReviewCycle(workerID, "sess-guard", "task-guard", false)
	cycles2, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles2) != 1 {
		t.Fatalf("重复触发后周期数应仍为 1，实际 %d", len(cycles2))
	}
	if cycles2[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("重复触发后周期状态应仍为 approved，实际 %q", cycles2[0].Status)
	}
	if cycles2[0].Round != firstRound {
		t.Fatalf("重复触发后 round 不应递增（终态保护），期望 %d 实际 %d", firstRound, cycles2[0].Round)
	}
	verdicts2, _ := factory.Verdicts.ListByCycle(cycles2[0].ID)
	if len(verdicts2) != 1 {
		t.Fatalf("重复触发后裁决数应仍为 1（未新增），实际 %d", len(verdicts2))
	}

	// 显式手动重审（allowRerun=true）应被允许继续，新增一轮裁决。
	svc.runReviewCycle(workerID, "sess-guard", "task-guard", true)
	cycles3, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles3) != 1 {
		t.Fatalf("手动重审后周期数应仍为 1，实际 %d", len(cycles3))
	}
	verdicts3, _ := factory.Verdicts.ListByCycle(cycles3[0].ID)
	if len(verdicts3) != 2 {
		t.Fatalf("手动重审后应累计 2 条裁决，实际 %d", len(verdicts3))
	}
}

// TestCommittee_GroupsByRound 验证委员会面板按轮次分组：
// 一个周期跨「第1轮 FAIL → ContinueTask → 第2轮 PASS」时，前端应看到两轮独立的裁决，
// 而非把两条裁决混在「当前轮」一个 blob 里（旧实现的问题）。
func TestCommittee_GroupsByRound(t *testing.T) {
	agent := &fakeAgent{content: "VERDICT: PASS\nREASON: ok"}
	svc, factory, cleanup := newTestReviewService(t, agent, &fakeReviewerRunService{}, &fakeDispatcher{})
	defer cleanup()

	workerID := "worker-test-group"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员D", 0, 2)
	ensureStudio(t, svc, workerID)

	// 手动落一个跨两轮的周期：第1轮 FAIL、第2轮 PASS（模拟真实 FAIL→ContinueTask→PASS）。
	cycle, err := factory.Cycles.Create(&daosvc.ReviewCycle{
		ID:        "rc-group",
		TaskID:    "task-group",
		SessionID: "sess-group",
		WorkerID:  workerID,
		CycleNo:   1,
		Status:    reviewsvc.CycleApproved,
		Round:     2,
		CreatedAt: 1000,
	})
	if err != nil {
		t.Fatalf("创建周期失败: %v", err)
	}
	if _, err := factory.Verdicts.Create(&daosvc.ReviewVerdict{
		CycleID: cycle.ID, PersonaID: "rev-d", PersonaName: "审查员D",
		Verdict: reviewsvc.VerdictFail, Round: 1, CreatedAt: 1001,
		OpinionText: "VERDICT: FAIL\nREASON: 第1轮不通过",
	}); err != nil {
		t.Fatalf("创建裁决1失败: %v", err)
	}
	if _, err := factory.Verdicts.Create(&daosvc.ReviewVerdict{
		CycleID: cycle.ID, PersonaID: "rev-d", PersonaName: "审查员D",
		Verdict: reviewsvc.VerdictPass, Round: 2, CreatedAt: 1002,
		OpinionText: "VERDICT: PASS\nREASON: 第2轮通过",
	}); err != nil {
		t.Fatalf("创建裁决2失败: %v", err)
	}

	view, err := svc.CommitteeByWorker(workerID)
	if err != nil {
		t.Fatalf("委员会视图失败: %v", err)
	}
	if view == nil || view.Cycle == nil {
		t.Fatalf("委员会视图/周期为空")
	}
	if view.Cycle.Status != reviewsvc.CycleApproved {
		t.Fatalf("周期状态应 approved，实际 %q", view.Cycle.Status)
	}
	if len(view.Rounds) != 2 {
		t.Fatalf("应分 2 轮展示，实际 %d", len(view.Rounds))
	}
	// 第1轮：FAIL。
	if view.Rounds[0].Round != 1 {
		t.Fatalf("第1轮 round 应为 1，实际 %d", view.Rounds[0].Round)
	}
	if len(view.Rounds[0].Verdicts) != 1 || view.Rounds[0].Verdicts[0].Verdict != reviewsvc.VerdictFail {
		t.Fatalf("第1轮应含 1 条 fail 裁决")
	}
	// 第2轮：PASS（最新轮用周期权威状态 approved）。
	if view.Rounds[1].Round != 2 {
		t.Fatalf("第2轮 round 应为 2，实际 %d", view.Rounds[1].Round)
	}
	if view.Rounds[1].Status != reviewsvc.CycleApproved {
		t.Fatalf("第2轮状态应 approved，实际 %q", view.Rounds[1].Status)
	}
	if len(view.Rounds[1].Verdicts) != 1 || view.Rounds[1].Verdicts[0].Verdict != reviewsvc.VerdictPass {
		t.Fatalf("第2轮应含 1 条 pass 裁决")
	}
}

func safeStatus(cycles []*daosvc.ReviewCycle) string {
	if len(cycles) == 0 {
		return "none"
	}
	return cycles[0].Status
}

// loopReviewAgent 状态型评审 fake：首轮（第 1 次 Run）恒判 FAIL，后续轮（员工修订后）判 PASS。
// 用于确定性复现「FAIL → ContinueTask 发回反馈 → 员工重跑 → 第 2 轮 PASS」的改稿重审循环。
type loopReviewAgent struct {
	calls     int
	failFirst bool
}

func (a *loopReviewAgent) NewLoopSession(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sessionID string) (agentsvc.LoopSession, error) {
	return nil, nil
}

func (a *loopReviewAgent) Run(req *agentsvc.AgentRequest, l agentsvc.AgentListener) *agentsvc.ChatResult {
	a.calls++
	if a.failFirst && a.calls == 1 {
		return &agentsvc.ChatResult{
			Content:       "VERDICT: FAIL\nREASON: 第1轮不通过\nFINDINGS:\n- src/main.go:8 空指针风险",
			Success:       true,
			ExitCondition: agentsvc.EXIT_STOP,
			SessionID:     req.SessionID(),
		}
	}
	return &agentsvc.ChatResult{
		Content:       "VERDICT: PASS\nREASON: 修订后通过",
		Success:       true,
		ExitCondition: agentsvc.EXIT_STOP,
		SessionID:     req.SessionID(),
	}
}

// recordingDispatcher 捕获型 fake 调度器：仅记录 ContinueTask 是否被调用、反馈内容；
// WaitIdle 为空操作（不在单测里真实驱动员工重跑，第 2 轮由测试手动再次进入 runReviewCycle 模拟）。
type recordingDispatcher struct {
	continued     bool
	lastFeedback  string
	continueCount int
	notified      bool
	lastNotify    string
	notifyCount   int
}

func (d *recordingDispatcher) ContinueTask(workerID, sessionID, taskID, newUserText, sourceName string) error {
	d.continued = true
	d.continueCount++
	d.lastFeedback = newUserText
	return nil
}

func (d *recordingDispatcher) NotifyTask(workerID, sessionID, taskID, text, sourceName string) error {
	d.notified = true
	d.notifyCount++
	d.lastNotify = text
	return nil
}

func (d *recordingDispatcher) WaitIdle(workerID, sessionID string, timeout time.Duration) {}

// TestReviewCycle_FailThenContinueThenPass 恢复需求闭环（选项 B）：
//   - 第1轮 FAIL：周期进入 CycleRevising，并调 ContinueTask 把反馈发回员工对话；
//   - 员工修订完成（测试手动再次进入 runReviewCycle 模拟）触发第 2 轮；
//   - 第 2 轮 PASS → 周期 approved；累计 2 条裁决，委员会视图按 2 轮分组。
func TestReviewCycle_FailThenContinueThenPass(t *testing.T) {
	// 第1轮返回 FAIL（应触发续跑），第2轮（员工修订后重审）返回 PASS。
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{
		{{Decision: "fail", Comments: "首轮私审发现空指针未判空，未达验收标准。"}},
		{{Decision: "pass"}},
	}}
	disp := &recordingDispatcher{}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: PASS"}, runSvc, disp)
	defer cleanup()

	workerID := "worker-test-loop"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员L", 0, 3)
	ensureStudio(t, svc, workerID)

	// 第1轮：reviewer FAIL → 应进入 Revising 并发回员工修订（ContinueTask 被调用）。
	svc.runReviewCycle(workerID, "sess-loop", "task-loop", false)
	if !disp.continued {
		t.Fatalf("恢复闭环后：第1轮 FAIL 应调 ContinueTask 把反馈发回员工，实际未调用")
	}
	if disp.continueCount != 1 {
		t.Fatalf("第1轮应恰好调用 1 次 ContinueTask，实际 %d", disp.continueCount)
	}
	cycles, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles) != 1 {
		t.Fatalf("期望 1 个评审周期，实际 %d", len(cycles))
	}
	if cycles[0].Status != reviewsvc.CycleRevising {
		t.Fatalf("第1轮 FAIL 后周期应进入 Revising（等待员工修订），实际 %q", cycles[0].Status)
	}
	if cycles[0].Round != 1 {
		t.Fatalf("第1轮 round 应为 1，实际 %d", cycles[0].Round)
	}
	v1, _ := factory.Verdicts.ListByCycle(cycles[0].ID)
	if len(v1) != 1 || v1[0].Verdict != reviewsvc.VerdictFail {
		t.Fatalf("第1轮应含 1 条 fail 裁决，实际 %+v", v1)
	}

	// 模拟员工修订完成 → 引擎钩子再次进入 runReviewCycle（cycle 非终态，终态保护不拦）。
	svc.runReviewCycle(workerID, "sess-loop", "task-loop", false)
	cycles2, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles2) != 1 {
		t.Fatalf("同 taskID 续跑仍应只 1 个周期，实际 %d", len(cycles2))
	}
	if cycles2[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("第2轮（员工修订后重审）应 approved，实际 %q", cycles2[0].Status)
	}
	if cycles2[0].Round != 2 {
		t.Fatalf("第2轮 round 应为 2，实际 %d", cycles2[0].Round)
	}
	if disp.continueCount != 1 {
		t.Fatalf("第2轮 PASS 不应再调 ContinueTask，实际调用 %d 次", disp.continueCount)
	}
	v2, _ := factory.Verdicts.ListByCycle(cycles2[0].ID)
	if len(v2) != 2 {
		t.Fatalf("应累计 2 条裁决（第1轮FAIL + 第2轮PASS），实际 %d", len(v2))
	}
	if v2[0].Verdict != reviewsvc.VerdictFail || v2[1].Verdict != reviewsvc.VerdictPass {
		t.Fatalf("裁决顺序应为 FAIL→PASS，实际 %+v", v2)
	}

	// 委员会视图按轮分组：2 轮独立（第1轮 FAIL / 第2轮 approved）。
	view, err := svc.CommitteeByWorker(workerID)
	if err != nil {
		t.Fatalf("委员会视图失败: %v", err)
	}
	if view == nil || view.Cycle == nil {
		t.Fatalf("委员会视图/周期为空")
	}
	if len(view.Rounds) != 2 {
		t.Fatalf("应分 2 轮展示，实际 %d", len(view.Rounds))
	}
	if view.Rounds[0].Round != 1 || len(view.Rounds[0].Verdicts) != 1 || view.Rounds[0].Verdicts[0].Verdict != reviewsvc.VerdictFail {
		t.Fatalf("第1轮应含 1 条 fail 裁决")
	}
	if view.Rounds[1].Round != 2 || view.Rounds[1].Status != reviewsvc.CycleApproved {
		t.Fatalf("第2轮状态应 approved，实际 %q", view.Rounds[1].Status)
	}
	if len(view.Rounds[1].Verdicts) != 1 || view.Rounds[1].Verdicts[0].Verdict != reviewsvc.VerdictPass {
		t.Fatalf("第2轮应含 1 条 pass 裁决")
	}
}

// TestReviewCycle_ExhaustedAtCap 验证改到上限后不再续跑：
//   - maxRevisions=2，委员始终 FAIL；
//   - 第1轮 FAIL → Revising + ContinueTask（第1次）；
//   - 第2轮 FAIL（已达上限）→ CycleExhausted，不再调 ContinueTask。
func TestReviewCycle_ExhaustedAtCap(t *testing.T) {
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{
		{{Decision: "fail", Comments: "首轮未通过：空指针未判空。"}},
		{{Decision: "fail", Comments: "第2轮仍未通过：边界条件未覆盖。"}},
	}}
	disp := &recordingDispatcher{}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: PASS"}, runSvc, disp)
	defer cleanup()

	workerID := "worker-test-cap"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员C", 0, 2)
	ensureStudio(t, svc, workerID)

	svc.runReviewCycle(workerID, "sess-cap", "task-cap", false)
	if disp.continueCount != 1 {
		t.Fatalf("第1轮 FAIL 应调 1 次 ContinueTask，实际 %d", disp.continueCount)
	}
	// 模拟员工修订完成 → 第2轮（已达 maxRevisions=2）。
	svc.runReviewCycle(workerID, "sess-cap", "task-cap", false)
	if disp.continueCount != 1 {
		t.Fatalf("第2轮已达上限，不应再调 ContinueTask，实际 %d", disp.continueCount)
	}
	cycles, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles) != 1 {
		t.Fatalf("期望 1 个周期，实际 %d", len(cycles))
	}
	if cycles[0].Status != reviewsvc.CycleExhausted {
		t.Fatalf("改到上限仍不通过应 CycleExhausted，实际 %q", cycles[0].Status)
	}
	if cycles[0].Round != 2 {
		t.Fatalf("round 应为 2，实际 %d", cycles[0].Round)
	}
}

// TestReviewCycle_SerialReviewers_AllPass 验证串行阶段式：多名评审员按 order_no 依次上场，
// 每人一次 PASS 即结束该评审员的评审、换下一个；全部 PASS → approved。
func TestReviewCycle_SerialReviewers_AllPass(t *testing.T) {
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{
		{{Decision: "pass"}}, // 评审员A
		{{Decision: "pass"}}, // 评审员B
	}}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: PASS"}, runSvc, &fakeDispatcher{})
	defer cleanup()

	workerID := "worker-test-serial-pass"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员A", 0, 3)
	seedReviewer(t, svc, workerID, "审查员B", 1, 3)
	ensureStudio(t, svc, workerID)

	svc.runReviewCycle(workerID, "sess-serial", "task-serial", false)

	cycles, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles) != 1 {
		t.Fatalf("期望 1 个周期，实际 %d", len(cycles))
	}
	if cycles[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("全部评审员 PASS 应 approved，实际 %q", cycles[0].Status)
	}
	verdicts, _ := factory.Verdicts.ListByCycle(cycles[0].ID)
	if len(verdicts) != 2 {
		t.Fatalf("期望 2 条裁决（A、B 各一），实际 %d", len(verdicts))
	}
	// 顺序应为 A 先于 B（按 order_no 串行）。
	if verdicts[0].PersonaName != "审查员A" || verdicts[1].PersonaName != "审查员B" {
		t.Fatalf("裁决顺序应为 A→B，实际 %s→%s", verdicts[0].PersonaName, verdicts[1].PersonaName)
	}
	if verdicts[0].Verdict != reviewsvc.VerdictPass || verdicts[1].Verdict != reviewsvc.VerdictPass {
		t.Fatalf("两人均应 pass，实际 %+v", verdicts)
	}
}

// TestReviewCycle_SerialReviewers_FirstFailsThenPassesThenNext 验证串行阶段式续改：
// 评审员A 首轮 FAIL（发回员工，ContinueTask 1 次）→ 员工修订后 A 第2轮 PASS → 换评审员B PASS → approved。
func TestReviewCycle_SerialReviewers_FirstFailsThenPassesThenNext(t *testing.T) {
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{
		{{Decision: "fail", Comments: "A 首轮未通过：空指针未判空。"}},  // 评审员A 第1轮
		{{Decision: "pass"}},  // 评审员A 第2轮（修订后）
		{{Decision: "pass"}},  // 评审员B 第1轮
	}}
	disp := &recordingDispatcher{}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: PASS"}, runSvc, disp)
	defer cleanup()

	workerID := "worker-test-serial-loop"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员A", 0, 3)
	seedReviewer(t, svc, workerID, "审查员B", 1, 3)
	ensureStudio(t, svc, workerID)

	// 第1轮：A FAIL → ContinueTask（发回员工修订）。
	svc.runReviewCycle(workerID, "sess-sl", "task-sl", false)
	if disp.continueCount != 1 {
		t.Fatalf("A 首轮 FAIL 应调 1 次 ContinueTask，实际 %d", disp.continueCount)
	}
	cycles, _ := factory.Cycles.ListByWorker(workerID)
	if cycles[0].Status != reviewsvc.CycleRevising {
		t.Fatalf("A 首轮 FAIL 后周期应 Revising，实际 %q", cycles[0].Status)
	}

	// 员工修订完成 → 第2轮：A PASS（换 B）→ B PASS → approved。
	svc.runReviewCycle(workerID, "sess-sl", "task-sl", false)
	cycles2, _ := factory.Cycles.ListByWorker(workerID)
	if cycles2[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("A 通过且 B 通过后应 approved，实际 %q", cycles2[0].Status)
	}
	if disp.continueCount != 1 {
		t.Fatalf("仅 A 首轮失败应只调 1 次 ContinueTask，实际 %d", disp.continueCount)
	}
	verdicts, _ := factory.Verdicts.ListByCycle(cycles2[0].ID)
	if len(verdicts) != 3 {
		t.Fatalf("期望 3 条裁决（A-fail / A-pass / B-pass），实际 %d", len(verdicts))
	}
	if verdicts[0].PersonaName != "审查员A" || verdicts[0].Verdict != reviewsvc.VerdictFail {
		t.Fatalf("第1条应为 A-fail，实际 %s/%s", verdicts[0].PersonaName, verdicts[0].Verdict)
	}
	if verdicts[1].PersonaName != "审查员A" || verdicts[1].Verdict != reviewsvc.VerdictPass {
		t.Fatalf("第2条应为 A-pass，实际 %s/%s", verdicts[1].PersonaName, verdicts[1].Verdict)
	}
	if verdicts[2].PersonaName != "审查员B" || verdicts[2].Verdict != reviewsvc.VerdictPass {
		t.Fatalf("第3条应为 B-pass，实际 %s/%s", verdicts[2].PersonaName, verdicts[2].Verdict)
	}
}


func TestPolicyFilter(t *testing.T) {
	ro := fakeTool{name: "a", ro: true}
	mut := fakeTool{name: "b", ro: false}
	// 空名单直接退回 outer（零开销、保持原 id）。
	pf := tsvc.PolicyFilter(tsvc.PolicyReadOnly, nil)
	if pf.ID() != "read-only" {
		t.Fatalf("空名单应退回 outer，实际 %s", pf.ID())
	}
	// readonly + 禁用 a：a 不可见，mutating 仍被 readonly 挡掉。
	pf2 := tsvc.PolicyFilter(tsvc.PolicyReadOnly, []string{"a"})
	if pf2.Allow(ro) {
		t.Fatalf("a 被禁用，不应可见")
	}
	if pf2.Allow(mut) {
		t.Fatalf("mutating 被 readonly 挡掉，不应可见")
	}
	// full + 禁用 a：mutating 可见、a 不可见。
	pf3 := tsvc.PolicyFilter(tsvc.PolicyFull, []string{"a"})
	if !pf3.Allow(mut) {
		t.Fatalf("full 下 mutating 应可见")
	}
	if pf3.Allow(ro) {
		t.Fatalf("a 被禁用，不应可见")
	}
}

// fakeTool 实现 tsvc.Tool，用于断言 PolicyFilter 的 Allow 行为。
type fakeTool struct {
	name string
	ro   bool
}

func (f fakeTool) Name() string                       { return f.name }
func (f fakeTool) Description() string                { return f.name }
func (f fakeTool) Parameters() jsonx.Object           { return jsonx.NewObject() }
func (f fakeTool) Execute(args jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
	return "", nil
}
func (f fakeTool) ReadOnly() bool                     { return f.ro }
func (f fakeTool) Semantics() tsvc.ToolSemantics {
	if f.ro {
		return tsvc.READ_ONLY
	}
	return tsvc.MUTATING
}
func (f fakeTool) Group() string                      { return "core" }
func (f fakeTool) Spec() jsonx.Object                 { return jsonx.NewObject() }

// waitStudioIdle 嵌 agent loop 的串行评审是 worker drain 收尾时的同步串行步骤，不跨 drain 存活，
// 无需等待，保留为无操作占位（历史上曾轮询 reviewActive 闸门，现已内联为同步步骤）。
func waitStudioIdle(t *testing.T, svc *ReviewServiceImpl, studioID string) {
	t.Helper()
}

// TestOnWorkerTaskDone_AutoStartThenContinue 验证引擎钩子的 v1.3「worker 结束即自动开审」语义：
//   - 员工完成任务（该 task 尚无评审周期）→ 钩子**自动**创建首轮周期并开审（本次改动点，
//     对应需求「不用手动触发评审，都是 worker 结束后自动触发」）；
//   - 已存在 revising 周期（首轮 FAIL 后发回修订）→ 修订任务完成 → 钩子自动续跑第 2 轮；
//   - 已终态（approved）的周期 → 钩子不再续审（避免同一 task 被重复评审污染）。
func TestOnWorkerTaskDone_AutoStartThenContinue(t *testing.T) {
	// 第1轮 FAIL（进入 revising 并 ContinueTask），第2轮 PASS（approved）。
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{
		{{Decision: "fail", Comments: "首轮私审发现空指针未判空，未达验收标准。"}},
		{{Decision: "pass"}},
	}}
	disp := &recordingDispatcher{}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: PASS"}, runSvc, disp)
	defer cleanup()

	workerID := "worker-test-hook"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员H", 0, 3)

	// 1) 员工完成任务（该 task 尚无周期）→ 钩子必须自动开审首轮，无需人点「手动触发评审」。
	svc.ReviewAfterTask(workerID, "sess-hook", "task-auto")
	studioOf(t, factory, workerID)
	waitStudioIdle(t, svc, workerID)
	cycles, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles) != 1 {
		t.Fatalf("无周期任务应被自动开审（周期数应为 1），实际 %d", len(cycles))
	}
	if cycles[0].Status != reviewsvc.CycleRevising {
		t.Fatalf("首轮 FAIL 应进入 revising，实际 %q", cycles[0].Status)
	}
	if disp.continueCount != 1 {
		t.Fatalf("首轮 FAIL 应调 1 次 ContinueTask，实际 %d", disp.continueCount)
	}

	// 2) 员工修订完成 → 引擎钩子自动续跑第 2 轮（闭环的关键一跳，无需人再点触发）。
	svc.ReviewAfterTask(workerID, "sess-hook", "task-auto")
	studioOf(t, factory, workerID)
	waitStudioIdle(t, svc, workerID)
	cycles2, _ := factory.Cycles.ListByWorker(workerID)
	if len(cycles2) != 1 {
		t.Fatalf("续审仍应只有 1 个周期，实际 %d", len(cycles2))
	}
	if cycles2[0].Round != 2 {
		t.Fatalf("钩子续审后 round 应为 2，实际 %d", cycles2[0].Round)
	}
	if cycles2[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("第2轮 PASS 应 approved，实际 %q", cycles2[0].Status)
	}
	v, _ := factory.Verdicts.ListByCycle(cycles2[0].ID)
	if len(v) != 2 || v[0].Verdict != reviewsvc.VerdictFail || v[1].Verdict != reviewsvc.VerdictPass {
		t.Fatalf("应累计 FAIL→PASS 两条裁决，实际 %+v", v)
	}

	// 3) 已终态（approved）的周期：钩子不再续审（终态保护，双保险）。
	svc.ReviewAfterTask(workerID, "sess-hook", "task-auto")
	studioOf(t, factory, workerID)
	waitStudioIdle(t, svc, workerID)
	cycles3, _ := factory.Cycles.ListByWorker(workerID)
	if cycles3[0].Round != 2 || cycles3[0].Status != reviewsvc.CycleApproved {
		t.Fatalf("终态周期不应被续审，实际 round=%d status=%q", cycles3[0].Round, cycles3[0].Status)
	}
	if v3, _ := factory.Verdicts.ListByCycle(cycles3[0].ID); len(v3) != 2 {
		t.Fatalf("终态周期不应新增裁决，实际 %d", len(v3))
	}
}

// TestOnWorkerTaskDone_UnboundWorkerSilent 未绑定任何评审员的员工完成任务 → 钩子完全静默。
func TestOnWorkerTaskDone_UnboundWorkerSilent(t *testing.T) {
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{{{Decision: "pass"}}}}
	disp := &recordingDispatcher{}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: PASS"}, runSvc, disp)
	defer cleanup()

	workerID := "worker-unbound"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "自由员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	// 该员工没有评审员
	svc.ReviewAfterTask(workerID, "sess-x", "task-x")
	waitStudioIdle(t, svc, "no-studio")
	cs, _ := factory.Cycles.ListByWorker(workerID)
	if len(cs) != 0 {
		t.Fatalf("无评审员的员工不应产生任何评审周期，实际 %d", len(cs))
	}
	if disp.continueCount != 0 {
		t.Fatalf("无评审员的员工不应触发 ContinueTask，实际 %d", disp.continueCount)
	}
}

// TestOnWorkerTaskDone_TwoIndependentTasks 守护新架构下「两个独立根任务各自独立评审、互不交叉」的语义：
// 嵌 agent loop 的串行评审不再有「补审队列 / 在途闸门」概念——每个根任务（用户原始提交）独立建周期、
// 独立串行评审，且同一时刻只有一个周期在跑（同步串行），不会因并发而交叉污染。
func TestOnWorkerTaskDone_TwoIndependentTasks(t *testing.T) {
	runSvc := &fakeReviewerRunService{seq: [][]*revmodel.ReviewerDecision{
		{{Decision: "pass"}}, // 任务 A 的评审
		{{Decision: "pass"}}, // 任务 B 的评审
	}}
	disp := &recordingDispatcher{}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: PASS"}, runSvc, disp)
	defer cleanup()

	workerID := "worker-race"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "竞态员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员", 0, 3)

	// 两个独立根任务各自触发评审（同步串行，无竞态、无丢事件）。
	svc.ReviewAfterTask(workerID, "sess-race", "task-A")
	svc.ReviewAfterTask(workerID, "sess-race", "task-B")
	studioOf(t, factory, workerID)
	waitStudioIdle(t, svc, workerID)

	cs, _ := factory.Cycles.ListByWorker(workerID)
	if len(cs) != 2 {
		t.Fatalf("两个独立根任务应各建一个周期，实际 %d", len(cs))
	}
	for _, c := range cs {
		if c.Status != reviewsvc.CycleApproved {
			t.Fatalf("周期 %s 应 approved，实际 %q", c.ID, c.Status)
		}
	}
}

// roundKeyedRunSvc 按「轮次」返回决策的假评审调度：round < failBelow 时 FAIL，否则 PASS。
// 用于验证「内存进度丢失后从 DB 恢复续跑」——若恢复错误地重置为 round 1，则续跑会再次 FAIL 而非 PASS。
type roundKeyedRunSvc struct{ failBelow int }

func (r *roundKeyedRunSvc) OnReviewerCompleted(reviewerID, workerID, sessionID, taskID string, round int) (*revmodel.ReviewerDecision, error) {
	if round < r.failBelow {
		return &revmodel.ReviewerDecision{Decision: "fail", Comments: "还需修改 src/main.go:8 的空指针处理"}, nil
	}
	return &revmodel.ReviewerDecision{Decision: "pass"}, nil
}

// TestReviewCycle_StaleReap_Errored 验证 P1-5 的「启动扫描滞留周期」：
// 一个超过阈值仍为 reviewing 的周期，被 reapStaleCycles 置 errored，并补一条系统裁决说明原因。
func TestReviewCycle_StaleReap_Errored(t *testing.T) {
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: PASS"}, &fakeReviewerRunService{}, &fakeDispatcher{})
	defer cleanup()

	workerID := "worker-stale"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "滞留员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员A", 0, 3)
	ensureStudio(t, svc, workerID)

	now := time.Now().UnixMilli()
	if _, err := factory.Cycles.Create(&daosvc.ReviewCycle{
		ID: "rc-stale", TaskID: "task-stale", WorkerID: workerID,
		CycleNo: 1, Status: reviewsvc.CycleReviewing, CreatedAt: now,
	}); err != nil {
		t.Fatalf("创建滞留周期失败: %v", err)
	}
	// 把活动时间戳拨到 2 小时前，模拟「进程崩溃后一直没人收尾」。
	if err := factory.Cycles.UpdateStatus("rc-stale", reviewsvc.CycleReviewing, now-2*time.Hour.Milliseconds()); err != nil {
		t.Fatalf("拨动活动时间戳失败: %v", err)
	}

	// 显式触发一次启动扫描（构造器已在空库上跑过一次 no-op）。
	svc.reapStaleCycles()

	got, err := factory.Cycles.FindByID("rc-stale")
	if err != nil {
		t.Fatalf("查询周期失败: %v", err)
	}
	if got == nil {
		t.Fatalf("周期不应被删除")
	}
	if got.Status != reviewsvc.CycleError {
		t.Fatalf("滞留周期应被置 errored，实际 %q", got.Status)
	}
	if got.UpdatedAt < now-time.Minute.Milliseconds() {
		t.Fatalf("errored 后 updated_at 应刷新为近时间戳，实际 %d", got.UpdatedAt)
	}
	// 应补一条「系统」裁决，让面板能解释为何 errored。
	vs, err := factory.Verdicts.ListByCycle("rc-stale")
	if err != nil {
		t.Fatalf("查询裁决失败: %v", err)
	}
	found := false
	for _, v := range vs {
		if v.PersonaID == "__system__" && v.Verdict == reviewsvc.VerdictError {
			found = true
		}
	}
	if !found {
		t.Fatalf("应为滞留周期补一条系统裁决说明原因，实际 %d 条裁决", len(vs))
	}
}

// TestReviewCycle_StagePersistAndRecover 验证 P1-5 的「进度持久化 + 重启恢复」：
// 第一轮 FAIL 后 reviewer_round 落 DB（reviewer_idx/round）；内存进度丢失（模拟重启）后，
// 续跑从 DB 恢复的 round 继续（而非重置为 1），该评审员第 2 轮 PASS → 整周期 approved。
func TestReviewCycle_StagePersistAndRecover(t *testing.T) {
	runSvc := &roundKeyedRunSvc{failBelow: 2} // round1 失败、round2 通过
	disp := &fakeDispatcher{}
	svc, factory, cleanup := newTestReviewService(t, &fakeAgent{content: "VERDICT: PASS"}, runSvc, disp)
	defer cleanup()

	workerID := "worker-recover"
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: workerID, Name: "恢复员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	seedReviewer(t, svc, workerID, "审查员A", 0, 3)
	ensureStudio(t, svc, workerID)

	taskID := "task-recover"
	// 第一轮：reviewer round1 → FAIL → 发回修订，周期进入 revising。
	svc.runReviewCycle(workerID, "sess-recover", taskID, false)

	mid, err := factory.Cycles.FindByTask(taskID)
	if err != nil {
		t.Fatalf("查询周期失败: %v", err)
	}
	if mid == nil {
		t.Fatalf("周期应已创建")
	}
	if mid.Status != reviewsvc.CycleRevising {
		t.Fatalf("第一轮 FAIL 后周期应 revising，实际 %q", mid.Status)
	}
	if mid.ReviewerIdx != 0 || mid.ReviewerRound != 2 {
		t.Fatalf("第一轮 FAIL 后进度应持久化为 (idx=0,round=2)，实际 (idx=%d,round=%d)",
			mid.ReviewerIdx, mid.ReviewerRound)
	}
	if disp.continueCalls != 1 {
		t.Fatalf("第一轮应恰好一次 ContinueTask，实际 %d", disp.continueCalls)
	}

	// 模拟进程重启：清空内存热缓存（DB 仍为真相源）。
	svc.reviewProgress.Delete(mid.ID)

	// 第二轮：员工修订完再次提交 → 从 DB 恢复 (idx=0,round=2) → reviewer round2 → PASS → approved。
	svc.runReviewCycle(workerID, "sess-recover", taskID, false)

	end, err := factory.Cycles.FindByTask(taskID)
	if err != nil {
		t.Fatalf("查询周期失败: %v", err)
	}
	if end.Status != reviewsvc.CycleApproved {
		t.Fatalf("恢复续跑后周期应 approved，实际 %q", end.Status)
	}
	if disp.continueCalls != 1 {
		t.Fatalf("恢复续跑若正确从 round2 继续，则不应再触发 ContinueTask（说明没重置到 round1），实际 %d",
			disp.continueCalls)
	}
	// 该评审员第 2 轮 PASS 后应推进到下一评审员（idx=1，round 重置为 1），证明续跑消费的是 round2 而非被重置的 round1。
	if end.ReviewerIdx != 1 || end.ReviewerRound != 1 {
		t.Fatalf("恢复续跑后进度应推进到 (idx=1,round=1)，实际 (idx=%d,round=%d)",
			end.ReviewerIdx, end.ReviewerRound)
	}
}
