// Package impl 评审编排实现。
//
// 生产者—消费者、串行推进：
//   - executor（绑定员工）是生产者：每完成一个任务，由引擎钩子 OnWorkerTaskDone 投递进评审流水线；
//   - 各评审委员是消费者：从流水线里依次（按 orderNo）取出本次产物做私密审查；
//   - 同一时刻只有一环活跃：委员逐个审 → 若有人不通过，把简明结论作为普通用户消息 ContinueTask
//     回员工 → 员工修订 → 再审，直到全过或改到上限。
//
// 评审委员以「独立会话」运行（sessionID=review:<worker>:<persona>:<cycle>），
// 复用 agent.Run(Internal=true) 跑真实的 LLM 评审；其完整过程数据落在 conversations 表的隔离会话中，
// 绝不进入员工的会话/任务；结构化裁决（verdict/findings）落 studio_review_* 表，供委员会面板读取。
package impl

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/chat"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/common"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	revdao "github.com/mowen/mowen-go/src/internal/reviewer/dao"
	revmodel "github.com/mowen/mowen-go/src/internal/reviewer/model"
	revsvc "github.com/mowen/mowen-go/src/internal/reviewer/services"
	reviewsvc "github.com/mowen/mowen-go/src/internal/review/services"
)

var log = common.LogOf("ReviewService")

const defaultMaxRevisions = 3

// ReviewServiceImpl 评审编排实现（无工作室容器：评审直接按 worker_id 归属）。
type ReviewServiceImpl struct {
	agent     agentsvc.Agent
	dispatcher ReviewDispatcher
	memory    msvc.MemoryStore
	config    cfg.ConfigService

	cycles    daosvc.IReviewCycleDao
	verdicts  daosvc.IReviewVerdictDao
	artifacts daosvc.IReviewArtifactDao
	tasks     daosvc.ITaskDao
	workers   daosvc.IWorkersDao

	// reviewerRun 评审调度服务（深抽：独立包 src/internal/reviewer）。worker 完成 task 后由其
	// 串行调度各评审员（独立 agent loop + 独立存储），返回本次决策列表供本服务做 gate 决策。
	reviewerRun revsvc.ReviewerRunService
	// reviewerDao 评审员本体 DAO（用于把独立决策回填成 studio 裁决时解析评审员名称）。
	reviewerDao revdao.ReviewerDao
	// reviewerRuns / reviewerDecisions 评审跑次与决策明细 DAO（委员会「审批记录」一键清空用）。
	reviewerRuns      revdao.ReviewerRunDao
	reviewerDecisions revdao.ReviewerDecisionDao

	// bus 会话输出总线（评审阶段级事件下发用，详见 Deps.Bus）。
	bus *chat.SessionOutputBus
	// events web 事件总线：评审跑次/周期变化时通知 SSE 长连接即时推送。
	events *common.WebEventBus

	// reviewProgress 每个评审周期当前的「串行阶段式」进度：当前评审员下标 + 该评审员内部已审轮次。
	// 评审嵌在 worker drain 收尾的同步步骤（不跨进程），故用内存 map 记录即可；重启后由员工重新提交触发新周期。
	reviewProgress sync.Map // cycleID -> *reviewStage
}

// reviewStage 单周期串行评审进度：reviewerIdx 为当前正在审的评审员在 order_no 升序列表中的下标，
// reviewerRound 为该评审员已完成的内部轮次（FAIL→续改→再审 的闭环计数，从 1 起）。
type reviewStage struct {
	reviewerIdx   int
	reviewerRound int
}

// stageReviewer 串行阶段式里上场的评审员。
// 从评审员的**唯一数据源**（reviewer 实体，直接归属员工）映射而来。
type stageReviewer struct {
	ID           string
	Name         string
	OrderNo      int
	MaxRevisions int // 该评审员自己的最大评审次数（需求 11.2，默认 3）
}

// listStageReviewers 取本员工「按 order_no 升序」的启用评审员，作为串行阶段式的上场名单。
//
// 【无工作室化 · 需求第十一节】评审员直接归属员工（reviewers.worker_id），不再经
// reviewer_assignments 中间表。遗留 studio_personas 表自评审员编辑器 v1.1 起就不再写入、恒为空，
// 本轮改造后彻底不再读取——只有评审员一个数据源，不存在「读错表导致无人上场」的分支。
func (s *ReviewServiceImpl) listStageReviewers(workerID string) ([]*stageReviewer, error) {
	if s.reviewerDao == nil || workerID == "" {
		return nil, nil
	}
	lst, err := s.reviewerDao.ListByWorker(workerID)
	if err != nil {
		return nil, err
	}
	out := make([]*stageReviewer, 0, len(lst))
	for _, r := range lst {
		if !r.Enabled {
			continue
		}
		out = append(out, &stageReviewer{
			ID:           r.ID,
			Name:         r.Name,
			OrderNo:      r.OrderNo,
			MaxRevisions: r.EffectiveMaxRevisions(),
		})
	}
	return out, nil
}

// ensureStudioForWorker 已删除：无工作室化后评审直接按 worker_id 归属，不再有 studios 容器实体。
// review_cycles / reviewer_runs / reviewer_decisions 均以 worker_id 为归属维度，员工即评审容器。

// ReviewDispatcher 生产—消费引擎的回调契约（评审编排只需 ContinueTask 一项）。
// 用接口而非具体 *chat.ChatSessionManager，便于在单测中注入捕获型 fake；
// *chat.ChatSessionManager 结构天然满足本接口，故改为接口后零行为变更。
type ReviewDispatcher interface {
	// ContinueTask 把简明反馈作为修订消息发回员工，触发其重新执行当前任务。
	// sourceName 为本轮反馈的发起者角色名（评审员名，多个用「、」连接），写入 tasks.source_name
	// 并随用户消息下发，使消息流里能分清「我发的」与「评审员 XXX 发的」（需求 8.2）。
	ContinueTask(workerID, sessionID, taskID, newUserText, sourceName string) error
	// NotifyTask 仅把一条 user_msg 下发并落库（source=reviewer），不建子任务、不触发续改（P0-4a 修 R-11）。
	// 用于「改到上限仍不通过」的终审意见——员工应看到「还差在哪」，但评审链不再继续。
	NotifyTask(workerID, sessionID, taskID, text, sourceName string) error
}

// maxReviewerFindings 回灌给员工的评审意见条数上限（与 reviewer 包内 maxReviewerFindings 对齐，取代原 3）。
const maxReviewerFindings = 5

// Deps ReviewServiceImpl 的装配依赖（语义上等价于工厂参数列表）。
type Deps struct {
	Agent      agentsvc.Agent
	Dispatcher ReviewDispatcher
	Memory     msvc.MemoryStore
	Config     cfg.ConfigService
	Cycles     daosvc.IReviewCycleDao
	Verdicts   daosvc.IReviewVerdictDao
	Artifacts  daosvc.IReviewArtifactDao
	Tasks      daosvc.ITaskDao
	Workers    daosvc.IWorkersDao
	// ReviewerRun 评审调度服务（深抽：独立包 src/internal/reviewer）。
	ReviewerRun revsvc.ReviewerRunService
	// ReviewerDao 评审员本体 DAO（解析名称 / 委员会面板用）。
	ReviewerDao revdao.ReviewerDao
	// ReviewerRuns / ReviewerDecisions 评审跑次与决策明细 DAO（委员会「历史」tab 一键清空）。
	ReviewerRuns      revdao.ReviewerRunDao
	ReviewerDecisions revdao.ReviewerDecisionDao
	// Bus 会话输出总线：评审阶段级事件（review_start / review_done(revising)）由此下发到员工会话，
	// 使「正在审查」气泡在评审真正开始（评审员 LLM 调用阻塞前）即出现，而非评审结束后才闪一下。
	// 终态结论（approved / exhausted / error）仍由调度器据 ReviewOutcome 下发，本服务不重复发。
	Bus *chat.SessionOutputBus
	// EventBus web 事件总线：评审跑次/周期变化时通知 SSE 长连接即时推送，替代前端轮询。
	EventBus *common.WebEventBus
}

// NewReviewService 装配 ReviewServiceImpl（唯一 new 入口）。
func NewReviewService(d Deps) *ReviewServiceImpl {
	s := &ReviewServiceImpl{
		agent:      d.Agent,
		dispatcher: d.Dispatcher,
		memory:     d.Memory,
		config:     d.Config,
		cycles:     d.Cycles,
		verdicts:   d.Verdicts,
		artifacts:  d.Artifacts,
		tasks:      d.Tasks,
		workers:    d.Workers,
		reviewerRun:       d.ReviewerRun,
		reviewerDao:       d.ReviewerDao,
		reviewerRuns:      d.ReviewerRuns,
		reviewerDecisions: d.ReviewerDecisions,
		bus:               d.Bus,
		events:            d.EventBus,
	}
	// 启动扫描滞留评审周期（P1-5，R-7）：进程崩溃/重启后面板不再永远转圈。
	s.reapStaleCycles()
	return s
}

// ---------------------------------------------------------- 引擎钩子

// ReviewAfterTask 引擎钩子：绑定本工作室的 worker 完成任务、且本轮 drain 已收尾后由调度器同步调用。
//
// 嵌 agent loop 的「串行阶段式评审」入口（需求 §二/§十硬规则，取代旧版「独立异步评审 / 补审队列」）：
//   - 评审是 worker agent loop 在「本轮任务干完、drain 收尾前」同步插入的一段串行步骤，
//     不再以独立 goroutine / 调度器在 loop 之外运行；
//   - 闸门前置到 loop 内部：全部评审员 PASS 才允许 drain 真正结束（EXIT_STOP），否则反馈在当前 loop
//     内继续迭代（ContinueTask 的新子任务会被 postDrain 检测到 pending 后自动触发新 drain）；
//   - 评审员按 order_no 串行上场，每人独占一整个闭环阶段（A 整轮 → B 整轮 → C 整轮），绝不允许交叉；
//   - 某评审员调用失败 → 整个周期 errored 终态，绝不给 worker 发任何内容。
//
// v1.3「worker 结束即自动开审」语义保留（评审入口不再需要人手动点）：
//   - 该 task 尚无评审周期 → 直接放行，由 runReviewCycle 自动创建首轮周期并开审；
//   - 该 task 有未终态周期（reviewing / revising）→ 续跑下一轮，即「反馈回写 → 员工修订 → 再审查」；
//   - 已终态（approved / exhausted / error）的周期不再续审（runReviewCycle 内亦有一道终态保护，双保险）。
//
// 【无工作室化 · 需求第十一节】触发条件不再是「员工绑定了 active 工作室」，而是
// 「员工名下有没有启用的评审员」——没有评审员就不评审（等价于旧版的未绑定工作室），
// 有评审员则自动确保存在一个内部记录容器（ensureStudioForWorker，用户无感）后开审。
// ReviewAfterTask 引擎钩子：绑定本工作室的 worker 完成任务、且本轮 drain 已收尾后由调度器同步调用。
// 返回 *chat.ReviewOutcome（阶段级评审结论摘要），nil 表示本轮未发起评审（如该员工无启用评审员 / 周期已终态）。
// 调度器（ChatSessionManager.postDrain）据返回值下发 review_start / review_done / review_error 事件。
func (s *ReviewServiceImpl) ReviewAfterTask(workerID, sessionID, taskID string) *chat.ReviewOutcome {
	enabled, err := s.listStageReviewers(workerID)
	if err != nil {
		log.Warn("读取评审员清单失败 worker=" + workerID + ": " + err.Error())
		return nil
	}
	if len(enabled) == 0 {
		return nil // 该员工没有启用评审员，不评审
	}
	// 终态保护：本 task 的周期已收尾（通过 / 改到上限 / 调用失败）则不再审。
	// cycle == nil（该任务尚无周期）是正常首轮路径，继续往下走，由 runReviewCycle 建周期。
	cycle, err := s.cycles.FindByTask(taskID)
	if err != nil {
		log.Warn("评审周期查询失败 worker=" + workerID + " task=" + taskID + ": " + err.Error())
		return nil
	}
	if cycle != nil && (cycle.Status == reviewsvc.CycleApproved || cycle.Status == reviewsvc.CycleExhausted || cycle.Status == reviewsvc.CycleError) {
		return nil
	}
	s.runReviewCycle(workerID, sessionID, taskID, false)
	// 阶段级可见：构建本次评审结论摘要，供 postDrain 下发 review_start / review_done。
	root := s.resolveRootTaskID(taskID)
	final, ferr := s.cycles.FindByTask(root)
	if ferr != nil || final == nil {
		return &chat.ReviewOutcome{Decision: "error"}
	}
	names := make([]string, 0, len(enabled))
	for _, r := range enabled {
		names = append(names, r.Name)
	}
	switch final.Status {
	case reviewsvc.CycleApproved:
		return &chat.ReviewOutcome{Decision: "approved"}
	case reviewsvc.CycleExhausted:
		return &chat.ReviewOutcome{Decision: "exhausted", ReviewerName: strings.Join(names, "、")}
	case reviewsvc.CycleError:
		return &chat.ReviewOutcome{Decision: "error"}
	default:
		// 仍在 reviewing（runReviewCycle 已返回，理论上不应出现）→ 视为本轮无结论，不下发事件。
		return nil
	}
}

// resolveRootTaskID 取当前任务所在链的根任务（用户原始提交），用于把「反馈回写→员工修订」的
// 多轮子任务收敛到同一个评审周期。
//
// 走 tasks.root_task_id 冗余列一次命中（需求 8.7），取代原先「沿 parent_task_id 循环回溯 64 次」
// 的写法——那条老路径在链长时是 N 次查询，且深度上限本身只是防御异常数据的权宜之计。
func (s *ReviewServiceImpl) resolveRootTaskID(taskID string) string {
	if taskID == "" || s.tasks == nil {
		return taskID
	}
	if root := s.tasks.RootTaskID(taskID); root != "" {
		return root
	}
	return taskID
}

// runReviewCycle 一轮「执行 → 审查 → 决策」的完整闭环。
// 调用前已持有所在 studio 的串行锁；本方法返回即释放。
//
// taskID    = 本轮刚完成的任务（评审对象，即当前 task 的产出）。
// rootTaskID = 任务链根（用户原始提交）；周期绑定根任务，保证跨「修订子任务」轮次连续（需求第八节）。
// runReviewCycle 嵌在 worker agent loop 内的「串行阶段式评审」完整闭环（需求 §二/§十）。
//
// 与旧版的差异（取代「独立异步评审 / 补审队列」）：
//   - 评审员按 order_no 串行上场，每人独占一整个闭环阶段（A 整轮 → B 整轮 → C 整轮），绝不允许交叉；
//   - **评审员只要一次通过，就结束该评审员的评审、换下一个**（需求 11.3，取代原 gate 汇总）；
//   - 某评审员 FAIL 时，把该评审员的反馈作为 source=reviewer、sourceName=评审员名的消息在当前 loop 内
//     发回员工续改（ContinueTask 的新子任务会被 postDrain 检测到 pending 后自动触发新 drain），
//     员工改完再次进入本评审员的评审，直到该评审员 PASS 或达**该评审员自己的** maxRevisions 上限；
//   - 某评审员因模型/基础设施调用失败 → 整个周期 errored 终态，绝不以任何形式把错误内容发给员工
//     （worker 在失败轮收不到任何内容），交由人修配置后手动重审。
//
// 【整体终态（取消 gate 后）】全部评审员依次走完：
//   - 每个评审员都 PASS                    → approved
//   - 有任一评审员达其上限仍 FAIL          → exhausted（不自动放行，交由人在面板查看后收尾）
//
// allowRerun=true（手动触发）可绕过终态保护，用于显式要求对终态周期重审。
func (s *ReviewServiceImpl) runReviewCycle(workerID, sessionID, taskID string, allowRerun bool) {
	root := s.resolveRootTaskID(taskID)
	// 1) 幂等：同一根任务已存在周期则视为「修订轮」，否则新建首轮周期。
	cycle, err := s.cycles.FindByTask(root)
	if err != nil {
		log.Warn("评审周期查询失败 studio=" + workerID + " task=" + root + ": " + err.Error())
		return
	}
	// 终态保护：已「通过/耗尽/调用失败」的周期不可被重复触发污染。
	// 手动触发（allowRerun=true）可绕过，用于显式要求重审。
	if !allowRerun && cycle != nil && (cycle.Status == reviewsvc.CycleApproved || cycle.Status == reviewsvc.CycleExhausted || cycle.Status == reviewsvc.CycleError) {
		log.Info("工作室评审已终态，忽略重复触发 studio=" + workerID + " cycle=" + cycle.ID + " status=" + cycle.Status)
		return
	}
	if cycle == nil {
		cycle, err = s.cycles.Create(&daosvc.ReviewCycle{
			ID:         common.IDOf("rc"),
			TaskID:     root,
			SessionID:  sessionID,
			WorkerID:   workerID,
			CycleNo:    1,
			Status:     reviewsvc.CycleReviewing,
			Round:      1,
			CreatedAt:  time.Now().UnixMilli(),
		})
		if err != nil {
			log.Warn("评审周期创建失败 studio=" + workerID + ": " + err.Error())
			return
		}
		// 进度落 DB（reviewer_idx=0,reviewer_round=1），DB 为真相源、sync.Map 为热缓存（P1-5，R-7）。
		s.persistStage(cycle.ID, &reviewStage{reviewerIdx: 0, reviewerRound: 1})
	} else {
		cycle.Round = cycle.Round + 1
		cycle.Status = reviewsvc.CycleReviewing
		if _, e := s.cycles.Update(cycle); e != nil {
			log.Warn("评审周期状态更新失败 cycle=" + cycle.ID + ": " + e.Error())
			return
		}
	}
	_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleReviewing, time.Now().UnixMilli())
	s.emitReviewerRuns(workerID, sessionID)

	// 2) 拉本员工启用的评审员，按 order_no 升序串行上场。
	enabled, err := s.listStageReviewers(workerID)
	if err != nil {
		// 顶级调度失败（评审员清单读取 / 装配等基础设施错误）：必须置 errored 终态并上抛，
		// 绝不能只 log 后 return——否则周期会永远停在 reviewing 无人收尾。
		_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleError, time.Now().UnixMilli())
		s.emitReviewerRuns(workerID, sessionID)
		log.Error("评审调度失败（读取评审员清单），终止评审 worker=" + workerID +
			" cycle=" + cycle.ID + " : " + truncateForLog(err.Error()))
		return
	}
	sort.Slice(enabled, func(i, j int) bool { return enabled[i].OrderNo < enabled[j].OrderNo })
	if len(enabled) == 0 {
		// 无启用评审员：视为通过（不阻塞员工），周期直接 approved。
		log.Info("本员工无启用评审员，评审直接通过 worker=" + workerID + " cycle=" + cycle.ID)
		_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleApproved, time.Now().UnixMilli())
		s.emitReviewerRuns(workerID, sessionID)
		return
	}

	// 3) 串行阶段式推进：优先从内存热缓存恢复当前评审员下标 + 其内部轮次；
	// 内存丢失（进程重启）则回落 DB（P1-5，reviewer_idx/reviewer_round 已持久化，DB 为真相源）。
	stgAny, ok := s.reviewProgress.Load(cycle.ID)
	if !ok {
		rec := &reviewStage{reviewerIdx: cycle.ReviewerIdx, reviewerRound: cycle.ReviewerRound}
		if rec.reviewerRound < 1 {
			rec.reviewerRound = 1
		}
		if rec.reviewerIdx < 0 {
			rec.reviewerIdx = 0
		}
		stgAny = rec
		s.reviewProgress.Store(cycle.ID, stgAny)
	}
	stg := stgAny.(*reviewStage)
	if stg.reviewerIdx >= len(enabled) {
		stg.reviewerIdx = 0 // 防御：进度越界则重置
	}

	// 阶段级可见（P0-1）：评审真正开始前（评审员 LLM 调用阻塞前）即下发 review_start，
	// 让前端在「审查中」期间渲染「正在审查」气泡——评审是同步串行步骤，若等钩子返回再下发，
	// 气泡只会在评审结束后闪一下，员工永远看不到「正在审查」。
	s.emitReviewStart(workerID, sessionID, taskID)

	// 外层：逐个评审员串行；内层：单个评审员可多轮续改直到 PASS 或达**其自己的**上限。
	// 需求 11.3：评审员只要一次通过就结束该评审员的评审、换下一个（不再有 gate 汇总）。
	// anyFailed 记录「有评审员达上限仍不通过」——全部走完后据此定 exhausted。
	anyFailed := false
	for stg.reviewerIdx < len(enabled) {
		reviewer := enabled[stg.reviewerIdx]
		// 上限取该评审员自己的 maxRevisions（编辑器「最大评审次数」，默认 3）。
		maxRounds := reviewer.MaxRevisions
		if maxRounds < 1 {
			maxRounds = revmodel.DefaultMaxRevisions
		}
		reviewerPassed := false
		rRound := stg.reviewerRound
		for rRound <= maxRounds {
			dec, e := s.reviewerRun.OnReviewerCompleted(reviewer.ID, workerID, sessionID, taskID, rRound)
			if e != nil {
				// 顶级调度失败（评审调度基础设施错误）：整周期 errored 终态，绝不给 worker 发内容。
				_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleError, time.Now().UnixMilli())
				log.Error("评审调度失败（基础设施），终止评审 worker=" + workerID +
					" cycle=" + cycle.ID + " reviewer=" + reviewer.ID + " : " + truncateForLog(e.Error()))
				return
			}
			if dec == nil {
				// 评审员不存在/未启用等边界：跳过该评审员，进入下一人。
				log.Warn("评审员本轮无决策，跳过 reviewer=" + reviewer.ID)
				break
			}
			// 决策映射：pass → 通过；fail / revise_request → 不通过（触发续改）；error → 调用失败；cancel → 用户取消。
			verdict := reviewsvc.VerdictFail
			switch dec.Decision {
			case "pass":
				verdict = reviewsvc.VerdictPass
			case "error":
				verdict = reviewsvc.VerdictError
			case "cancel":
				// 用户取消评审（P1-3 修 R-5）：终止整个周期，绝不给 worker 发任何内容（无修订、无反馈）。
				// 复用 CycleError 终态（无新状态枚举），真实原因随裁决 Comments「评审已被用户取消」落库，
				// 委员会面板该委员审批记录以红字展示；进度清理避免滞留。
			_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleError, time.Now().UnixMilli())
			s.reviewProgress.Delete(cycle.ID)
			s.emitReviewerRuns(workerID, sessionID)
			log.Info("评审被用户取消（放弃周期） worker=" + workerID + " cycle=" + cycle.ID +
				" reviewer=" + reviewer.ID)
			return
		}
		// 回填 studio 裁决（供面板读取该评审员的审批记录）。
		s.persistVerdict(cycle, reviewer, dec, verdict, rRound)
		s.emitReviewerRuns(workerID, sessionID)

		if verdict == reviewsvc.VerdictError {
				// 【红线】调用失败：周期 errored 终态，绝不给 worker 发任何内容（无新任务、无反馈消息）。
				// 真实错误已随裁决 opinionText 落库，委员会面板该委员审批记录里以红字「调用失败」展示。
			_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleError, time.Now().UnixMilli())
			s.reviewProgress.Delete(cycle.ID)
			s.emitReviewerRuns(workerID, sessionID)
			log.Error("评审因模型/基础设施调用失败而终止 worker=" + workerID + " cycle=" + cycle.ID +
				" reviewer=" + reviewer.ID + " : " + truncateForLog(dec.Comments))
			return
		}
			if verdict == reviewsvc.VerdictPass {
				// 需求 11.3：一次通过即结束本评审员的评审（不再多轮），换下一个。
				reviewerPassed = true
				break
			}
		// FAIL / revise_request：发回员工修订，当前 loop 内续改。
		// 【实质意见闸门】无实质改进意见（评论与证据皆空）的 FAIL 不回写 worker：
		// 评审员只丢下一句「不通过」而说不出改哪儿，就当这一轮没审——员工收不到任何东西，
		// 也不应被一句没有信息量的判定打断（需求：只有提出改进意见才提交给 worker）。
		if !hasSubstantiveFeedback(dec) {
			log.Warn("评审员 FAIL 但无实质意见（评论/证据皆空），跳过回写 worker reviewer=" + reviewer.Name +
				" cycle=" + cycle.ID)
			break
		}
		if rRound < maxRounds {
			feedback, names := composeSingleFeedback(reviewer.Name, dec.Comments, dec.EvidenceArray())
			_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleRevising, time.Now().UnixMilli())
			s.emitReviewerRuns(workerID, sessionID)
			// 持久化进度：本评审员未完成、内部轮次 +1，待员工修订完成（postDrain 触发新 drain）后续跑。
			stg.reviewerRound = rRound + 1
			s.persistStage(cycle.ID, stg)
			log.Info("评审员提出改进意见，提交员工修订 worker=" + workerID + " cycle=" + cycle.ID +
				" reviewer=" + reviewer.Name + " rRound=" + itoa(rRound) + "/" + itoa(maxRounds) +
				" feedback=" + truncateForLog(feedback))
			// 本轮审查结束但未达终态（发回员工续改）：把「正在审查」气泡收掉，避免永久停在聊天区；
			// 真正的改进意见会作为一条评审员消息出现在下方（由 ContinueTask 下发）。
			s.emitReviewResolved(workerID, sessionID, taskID)
			// ContinueTask 新建 source=reviewer 的修订子任务；postDrain 检测到 pending 后会自动触发新 drain，
			// 员工改完再次完成任务 → 由 ReviewAfterTask 重入本 runReviewCycle，从 stg 恢复续跑本评审员。
			if err := s.dispatcher.ContinueTask(workerID, sessionID, taskID, feedback, names); err != nil {
				log.Warn("发回员工修订失败 worker=" + workerID + " cycle=" + cycle.ID + ": " + err.Error())
				_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleExhausted, time.Now().UnixMilli())
				s.reviewProgress.Delete(cycle.ID)
			}
			return
		}
		// 本评审员达其上限仍不通过：记未通过，进入下一个评审员（整体终态在全部走完后统一判定）。
		// 【需求】如果超过最大轮数直接结束——员工已收到多轮反馈，再多一句「已改到第 N 轮仍未通过」
		// 只会污染其上下文，没有任何可执行信息；真正的具体意见随轮已经发过。
		// 裁决落库（review_verdicts）保留，委员会面板仍可查；只不再向 worker 发任何终审通知。
		// 即便评审员拿出了实质意见（Comments/Evidence）也不再下发：到上限就是上限，不再追加通知。
		log.Warn("评审员达上限仍未通过，直接结束（不再下发终审通知） reviewer=" + reviewer.Name +
			" cycle=" + cycle.ID + " rRound=" + itoa(rRound))
		anyFailed = true
		break
	}
		// 本评审员收尾：进度推进到下一评审员，内部轮次重置。
		stg.reviewerIdx++
		stg.reviewerRound = 1
		s.persistStage(cycle.ID, stg)
		if !reviewerPassed && stg.reviewerIdx < len(enabled) {
			log.Info("评审员已结束，换下一个评审 worker=" + workerID + " cycle=" + cycle.ID +
				" finished=" + reviewer.Name + " next=" + itoa(stg.reviewerIdx+1) + "/" + itoa(len(enabled)))
		}
	}

	// 4) 全部评审员遍历完：按新语义定终态（需求 11.3，已无 gate）。
	//    全部 PASS → approved；有任一评审员达其上限仍 FAIL → exhausted（交由人在面板查看后收尾）。
	if !anyFailed {
		_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleApproved, time.Now().UnixMilli())
		s.reviewProgress.Delete(cycle.ID)
		log.Info("评审通过（全部评审员均通过）worker=" + workerID + " cycle=" + cycle.ID +
			" reviewers=" + itoa(len(enabled)))
		return
	}
	log.Info("评审未过（有评审员达上限仍不通过，交由人收尾）worker=" + workerID + " cycle=" + cycle.ID +
		" reviewers=" + itoa(len(enabled)))
	_ = s.cycles.UpdateStatus(cycle.ID, reviewsvc.CycleExhausted, time.Now().UnixMilli())
	s.reviewProgress.Delete(cycle.ID)
}

// persistVerdict 把单个评审员的本轮决策回填成 studio 裁决（review_verdicts），供面板读取该评审员审批记录。
func (s *ReviewServiceImpl) persistVerdict(cycle *daosvc.ReviewCycle, reviewer *stageReviewer, dec *revmodel.ReviewerDecision, verdict string, round int) {
	v := &daosvc.ReviewVerdict{
		ID:           common.IDOf("rv"),
		CycleID:      cycle.ID,
		PersonaID:    reviewer.ID,
		PersonaName:  reviewer.Name,
		Verdict:      verdict,
		FindingsJSON: dec.EvidenceJSON,
		OpinionText:  dec.Comments,
		Round:        round,
		CreatedAt:    dec.CreatedAt,
	}
	if _, e := s.verdicts.Create(v); e != nil {
		log.Warn("评审裁决落库失败 reviewer=" + reviewer.ID + ": " + e.Error())
	}
}

// persistStage 把串行阶段式进度同时落到内存热缓存与 DB（DB 为真相源，P1-5，R-7）。
// 评审嵌在 worker drain 收尾的同步步骤，单进程内由 sync.Map 提供 O(1) 读取；
// 跨进程重启则由 DB 的 reviewer_idx / reviewer_round 恢复（见 runReviewCycle 的 Load 兜底）。
func (s *ReviewServiceImpl) persistStage(cycleID string, stg *reviewStage) {
	s.reviewProgress.Store(cycleID, stg)
	if s.cycles != nil {
		_ = s.cycles.UpdateStage(cycleID, stg.reviewerIdx, stg.reviewerRound)
	}
}

// emit 发布 web 事件。事件总线未注入时静默跳过（兼容测试 / 老路径）。
func (s *ReviewServiceImpl) emit(ev common.WebEvent) {
	if s.events != nil {
		s.events.Publish(ev)
	}
}

// emitReviewerRuns 通知前端「评审跑次/周期」数据有变化，需要刷新委员会面板。
func (s *ReviewServiceImpl) emitReviewerRuns(workerID, sessionID string) {
	s.emit(common.WebEvent{Type: common.EventReviewerRuns, WorkerID: workerID, SessionID: sessionID})
}

// reapStaleCycles 启动扫描：把「超过阈值仍为 reviewing/revising」的滞留周期置 errored，
// 避免进程崩溃 / 重启后委员会面板永远转圈（P1-5，R-7）。
//
// 半途崩溃的周期无法透明跨进程续跑（在飞的评审员 LLM 调用已随进程消失），故直接置 errored 终态，
// 并补一条「系统」裁决说明原因，交由人在面板查看后手动重审（RunReviewCycle 的终态保护会拦截自动重触发）。
func (s *ReviewServiceImpl) reapStaleCycles() {
	if s.cycles == nil {
		return
	}
	const threshold = 30 * time.Minute
	cutoff := time.Now().UnixMilli() - threshold.Milliseconds()
	list, err := s.cycles.ListStale(cutoff, reviewsvc.CycleReviewing, reviewsvc.CycleRevising)
	if err != nil {
		log.Warn("启动扫描：滞留评审周期查询失败: " + err.Error())
		return
	}
	for _, c := range list {
		if e := s.cycles.UpdateStatus(c.ID, reviewsvc.CycleError, time.Now().UnixMilli()); e != nil {
			log.Warn("启动扫描：滞留评审周期收尾失败 cycle=" + c.ID + ": " + e.Error())
			continue
		}
		// 补一条「系统」裁决，让委员会面板能解释为何 errored（而非空白审批记录）。
		if s.verdicts != nil {
			v := &daosvc.ReviewVerdict{
				ID:          common.IDOf("rv"),
				CycleID:     c.ID,
				PersonaID:   "__system__",
				PersonaName: "系统",
				Verdict:     reviewsvc.VerdictError,
				OpinionText: "评审进程已重启（或崩溃），该滞留周期被自动置为终止；如需重新评审请在委员会面板手动触发。",
				Round:       c.Round,
				CreatedAt:   time.Now().UnixMilli(),
			}
			if _, e := s.verdicts.Create(v); e != nil {
				log.Warn("启动扫描：滞留周期系统提示写入失败 cycle=" + c.ID + ": " + e.Error())
			}
		}
		log.Info("启动扫描：滞留评审周期置 errored cycle=" + c.ID + " status=" + c.Status)
	}
}

// composeSingleFeedback 组装单个评审员发回员工的修订反馈文本与角色名（需求 §二 / 8.6）。
//
// 形态为「一句结论 + 最多 3 条具体意见（文件:行号）」，模拟自然人发消息的风格，**绝不含模拟人的私审过程**
// （VERDICT/FINDINGS 原始块、模拟人的推理与工具轨迹一概不下发）：
//   存在空指针风险与命名问题
//   - src/main.go:12 空指针未判空
//   - README.md:3 参数说明不一致
// 具体意见取自决策的证据数组（{file,line,issue}），最多 3 条 —— 与 reviewer 包内
// parseReviewerVerdict 的 3 条截断一致，避免「把十几条意见一股脑甩给员工」。
func composeSingleFeedback(reviewerName, comments string, evidence jsonx.Array) (string, string) {
	conclusion := strings.TrimSpace(comments)
	if conclusion == "" {
		// 评审员没写结论但列了具体问题时，用一句「像人说话」的过渡句领起下面的意见清单，
		// 而不是甩一句「未达到验收标准」这种只有判定、没有信息的空话给员工。
		if evidence != nil && evidence.Size() > 0 {
			conclusion = "这几处改一下"
		} else {
			conclusion = "未达到验收标准"
		}
	}
	var b strings.Builder
	b.WriteString(conclusion + "\n")
	// 复用面板同款渲染器 findingsToText（「file:line issue」单行化），保证「员工看到的意见」
	// 与「委员会面板看到的意见」是同一份渲染，不会两处格式跑偏。
	top := jsonx.NewArray()
	// P0-4c（R-13）：与 reviewer 包内 maxReviewerFindings(5) 对齐，回灌给员工的意见从 3 条放宽到 5 条。
	for i := 0; i < evidence.Size() && i < maxReviewerFindings; i++ {
		top.Add(evidence.Obj(i))
	}
	if txt := findingsToText(top); strings.TrimSpace(txt) != "" {
		b.WriteString("\n" + txt + "\n")
	}
	return strings.TrimRight(b.String(), "\n"), reviewerName
}

// hasSubstantiveFeedback 判断评审员的决策是否含有「可回写 worker 的实质改进意见」：
//  - 有具体证据（file:line:issue）即视为实质；
//  - 评论包含可执行内容（文件路径、行号、可执行动作关键词、或足够长的描述）即视为实质；
//  - 否则（评论为空、或只是简短的判定词如「未通过」「不达标」「评审未收敛」）视为无意义空话，
//    不应回写 worker（需求：只有提出改进意见才提交给 worker，不输出没有实质意义的 pass/fail 消息）。
//
// 为什么不能用「Comments 非空」当实质：评审员有时会只甩一句「未通过」「评审未收敛」却不指出改哪儿，
// 这种判定对员工没有可执行信息，只会污染上下文；真正的实质反馈要么有 file:line:issue 证据，
// 要么评论里点名了具体文件/行号/可执行动作（如「需要补判空」「src/foo.go:12 有 bug」）。
func hasSubstantiveFeedback(dec *revmodel.ReviewerDecision) bool {
	// 有具体证据（file:line:issue）→ 实质意见
	if dec.EvidenceArray().Size() > 0 {
		return true
	}
	c := strings.TrimSpace(dec.Comments)
	if c == "" {
		return false
	}
	// 评论非空但只是简短的判定词 → 视为无实质意见
	return hasActionableContent(c)
}

// hasActionableContent 判断评论是否包含可执行的改进意见（而非泛泛的判定词）。
// 满足任一即视为可执行：
//  1. 长度 >= 15 字符（真实描述通常较长，纯判定词如「未通过」「评审未收敛」远低于此）；
//  2. 包含文件路径标记（如 .go / .js / src/main.go）；
//  3. 包含行号标记（如 :12 / line 5 / 第 12 行）；
//  4. 包含可执行动作关键词（需要/应该/缺少/错误/风险/改进/修复/补充/覆盖/建议/请/处理/判断/验证/优化/重构/空指针/边界条件/未处理/未覆盖/未判空/未校验）。
func hasActionableContent(comments string) bool {
	if len([]rune(comments)) >= 15 {
		return true
	}
	return actionableContentPattern.MatchString(comments)
}

// actionableContentPattern 可执行评论的识别正则。匹配文件扩展名、行号、可执行动作关键词。
// 用 (?i) 不区分大小写，避免模型偶发大写文件名漏判。
var actionableContentPattern = regexp.MustCompile(
	`(?i)(?:` +
		// 文件扩展名（覆盖常见代码/文档/脚本/配置后缀）
		`\.(?:go|js|py|ts|tsx|jsx|css|html|json|yaml|yml|md|txt|sh|bat|ps1|java|kotlin|kt|swift|rs|rb|php|c|cpp|h|hpp|sql|toml|ini|env)\b` +
		`|` +
		// 行号模式：:数字（file:line）、line N（英文）、第N行（中文）
		`(?::\d{1,5}|\bline\s+\d+|\b第\s*\d+\s*行)` +
		`|` +
		// 可执行动作关键词（中文为主，含少量无歧义英文）
		`(?:需要|应该|缺少|缺失|错误|风险|改进|修复|补充|覆盖|建议|请|处理|判断|验证|优化|重构|空指针|边界条件|未处理|未覆盖|未判空|未校验|nil\s*check|nil\s*pointer|fix\s+me|todo|xxx|hack)` +
		`)`,
)

// emitReviewStart 评审真正开始前下发 review_start：让前端在「审查中」期间渲染「正在审查」气泡。
// 审查过程（评审员思考 / 工具调用）一律不下发、不渲染；聊天区在审查期间只有这一条状态消息。
// bus 未注入（部分单测）或 taskId 为空时安全跳过。
func (s *ReviewServiceImpl) emitReviewStart(workerID, sessionID, taskID string) {
	if s.bus == nil || taskID == "" {
		return
	}
	d := jsonx.NewObject()
	d.Put("taskId", taskID)
	s.bus.Publish(workerID, sessionID, agentsvc.NewAgentEvent(agentsvc.REVIEW_START, d))
}

// emitReviewResolved 评审本轮结束但未达终态（FAIL → 发回员工续改）时下发 review_done(decision=revising)，
// 把「正在审查」气泡从聊天区收掉，避免它永久停在「审查中」——真正的改进意见会作为评审员消息出现在下方。
// 终态（approved / exhausted / error）由调度器据 ReviewOutcome 下发 review_done / review_error，本方法不重复发。
func (s *ReviewServiceImpl) emitReviewResolved(workerID, sessionID, taskID string) {
	if s.bus == nil || taskID == "" {
		return
	}
	d := jsonx.NewObject()
	d.Put("taskId", taskID)
	d.Put("decision", "revising")
	s.bus.Publish(workerID, sessionID, agentsvc.NewAgentEvent(agentsvc.REVIEW_DONE, d))
}


// ---------------------------------------------------------- 引擎钩子

// ---------------------------------------------------------- 委员会面板

// CommitteeByWorker 取某员工的委员会面板（需求第十一节：按员工寻址，无工作室概念）。
//
// 员工名下还没有任何评审记录容器时，返回**只带 executorWorkerId 的空态 view**而非 nil：
// 前端据此渲染「还没有评审员」，不必先建任何东西——这正是无工作室化后「评审员即一切」的体现。
func (s *ReviewServiceImpl) CommitteeByWorker(workerID string) (*reviewsvc.CommitteeView, error) {
	if strings.TrimSpace(workerID) == "" {
		return nil, nil
	}
	snap := &reviewsvc.CommitteeSnapshot{ExecutorWorkerID: workerID}
	s.fillReviewerCount(snap)
	return s.committeeOf(workerID, snap)
}

// fillReviewerCount 把该员工名下（reviewers.worker_id）的评审员数回填进快照的 ReviewerCount，
// 使委员会面板头部与「委员」tab 的「N 名评审员」一致。
// reviewerDao 未注入（如部分测试 Deps）时安全跳过，ReviewerCount 保持 0。
func (s *ReviewServiceImpl) fillReviewerCount(snap *reviewsvc.CommitteeSnapshot) {
	if snap == nil || s.reviewerDao == nil {
		return
	}
	if rlst, err := s.reviewerDao.ListByWorker(snap.ExecutorWorkerID); err == nil {
		snap.ReviewerCount = len(rlst)
	}
}

// committeeOf 取委员会监控面板数据（内部：按员工寻址，无工作室容器）。
func (s *ReviewServiceImpl) committeeOf(workerID string, snap *reviewsvc.CommitteeSnapshot) (*reviewsvc.CommitteeView, error) {
	cycles, err := s.cycles.ListByWorker(workerID)
	if err != nil {
		return nil, err
	}
	var current *daosvc.ReviewCycle
	if len(cycles) > 0 {
		current = cycles[len(cycles)-1] // ListByWorker 按 created_at 升序，末位为最近
	}
	// E5：批量取全部裁决并按 cycle_id 分组，避免对 cycles 逐条 ListByCycle 的 N+1 查询。
	cycleIDs := make([]string, 0, len(cycles))
	for _, c := range cycles {
		cycleIDs = append(cycleIDs, c.ID)
	}
	allVerdicts, _ := s.verdicts.ListByCycles(cycleIDs)
	byCycle := make(map[string][]*daosvc.ReviewVerdict, len(cycles))
	for _, v := range allVerdicts {
		byCycle[v.CycleID] = append(byCycle[v.CycleID], v)
	}

	rounds := make([]*reviewsvc.RoundView, 0, len(cycles))
	for _, c := range cycles {
		vs := byCycle[c.ID]
		// 按轮次分组：同一周期可能跨多轮（FAIL → ContinueTask → PASS），
		// 前端委员会面板按轮次独立展示每一轮的委员裁决，而非把整周期裁决混在一个「轮」里。
		byRound := map[int][]*reviewsvc.VerdictLite{}
		order := []int{}
		for _, v := range vs {
			r := v.Round
			if _, ok := byRound[r]; !ok {
				order = append(order, r)
			}
			byRound[r] = append(byRound[r], &reviewsvc.VerdictLite{
				PersonaID:   v.PersonaID,
				PersonaName: v.PersonaName,
				Verdict:     v.Verdict,
				Findings:    findingsToText(v.FindingsArray()),
				OpinionText: v.OpinionText,
			})
		}
		sort.Ints(order)
		for _, r := range order {
			rvs := byRound[r]
			// 轮次状态：最新一轮用周期权威状态；历史轮根据该轮裁决推导（全过=approved，有失败=revising）。
			status := c.Status
			if r != c.Round {
				status = reviewsvc.CycleApproved
				for _, x := range rvs {
					if x.Verdict != reviewsvc.VerdictPass {
						status = reviewsvc.CycleRevising
						break
					}
				}
			}
			rounds = append(rounds, &reviewsvc.RoundView{
				CycleID:   c.ID,
				Round:     r,
				Status:    status,
				CreatedAt: c.CreatedAt,
				Verdicts:  rvs,
			})
		}
	}
	view := &reviewsvc.CommitteeView{
		Worker: snap,
		Rounds: rounds,
	}
	if current != nil {
		view.Cycle = &reviewsvc.CycleLite{
			ID:         current.ID,
			CycleNo:    current.CycleNo,
			Round:      current.Round,
			Status:     current.Status,
			TaskID:     current.TaskID,
			SessionID:  current.SessionID,
			CreatedAt:  current.CreatedAt,
			FinishedAt: current.FinishedAt,
		}
	}
	return view, nil
}

// DeleteCycleByWorker 删除某条评审周期（级联删其裁决与产物）；校验周期归属该员工。
func (s *ReviewServiceImpl) DeleteCycleByWorker(workerID, cycleID string) error {
	if workerID == "" || cycleID == "" {
		return common.ErrBadRequest("workerID 与 cycleID 均必填")
	}
	c, err := s.cycles.FindByID(cycleID)
	if err != nil {
		return err
	}
	if c == nil {
		return common.ErrNotFound("评审周期不存在: " + cycleID)
	}
	if c.WorkerID != workerID {
		return common.ErrBadRequest("评审周期不属于该员工: " + cycleID)
	}
	return s.cycles.DeleteByID(cycleID)
}

// DeleteRoundByWorker 精准删除某条评审周期下的指定 round（仅影响该 round 的裁决，不动其他 round）。
// DAO 层在剩余裁决为空时自动级联删整周期。
func (s *ReviewServiceImpl) DeleteRoundByWorker(workerID, cycleID string, round int) error {
	if workerID == "" || cycleID == "" {
		return common.ErrBadRequest("workerID 与 cycleID 均必填")
	}
	if round <= 0 {
		return common.ErrBadRequest("round 必须 >= 1")
	}
	c, err := s.cycles.FindByID(cycleID)
	if err != nil {
		return err
	}
	if c == nil {
		return common.ErrNotFound("评审周期不存在: " + cycleID)
	}
	if c.WorkerID != workerID {
		return common.ErrBadRequest("评审周期不属于该员工: " + cycleID)
	}
	if round > c.Round {
		return common.ErrBadRequest("round 越界（周期最大 round=" + itoa(c.Round) + "）: " + itoa(round))
	}
	return s.cycles.DeleteRound(cycleID, round)
}

// DeleteAllCyclesByWorker 清空某员工的全部评审周期（委员会「诊断记录」tab 一键清空）。
func (s *ReviewServiceImpl) DeleteAllCyclesByWorker(workerID string) error {
	if workerID == "" {
		return common.ErrBadRequest("workerID 必填")
	}
	return s.cycles.DeleteByWorker(workerID)
}

// ManualTriggerByWorker 手动触发一次评审（按员工寻址）。
// 员工名下没有评审员时直接拒绝——无工作室化后「有没有评审员」取代「有没有工作室」成为触发前提。
func (s *ReviewServiceImpl) ManualTriggerByWorker(workerID, taskID, sessionID string) error {
	if workerID == "" {
		return common.ErrBadRequest("workerID 必填")
	}
	enabled, err := s.listStageReviewers(workerID)
	if err != nil {
		return err
	}
	if len(enabled) == 0 {
		return common.ErrBadRequest("该员工还没有评审员，无法触发评审")
	}
	s.runReviewCycle(workerID, sessionID, taskID, true)
	return nil
}

// ClearReviewerRuns 清空某员工的评审跑次与决策明细（委员会「历史」tab 一键清空）。
// 先删决策（外键指向 runs），再删跑次，避免孤立数据。
func (s *ReviewServiceImpl) ClearReviewerRuns(workerID string) error {
	if workerID == "" {
		return common.ErrBadRequest("workerID 必填")
	}
	if err := s.reviewerDecisions.ClearByWorker(workerID); err != nil {
		return err
	}
	if err := s.reviewerRuns.ClearByWorker(workerID); err != nil {
		return err
	}
	return nil
}

// ---------------------------------------------------------- 内部助手

func itoa(n int) string { return fmt.Sprintf("%d", n) }

// findingsToText 把结构化 findings 还原为多行文本（每行一条），供面板展示。
func findingsToText(arr jsonx.Array) string {
	if arr == nil || arr.Size() == 0 {
		return ""
	}
	var lines []string
	for i := 0; i < arr.Size(); i++ {
		o := arr.Obj(i)
		file := o.Str("file")
		line := o.Str("line")
		issue := o.Str("issue")
		var b strings.Builder
		if file != "" {
			b.WriteString(file)
			if line != "" {
				b.WriteString(":" + line)
			}
			b.WriteString(" ")
		}
		b.WriteString(issue)
		lines = append(lines, "- "+strings.TrimSpace(b.String()))
	}
	return strings.Join(lines, "\n")
}

// （已删除）composeFeedback —— 旧「多委员各审一轮后聚合反馈」入口。
// 串行阶段式改造（需求 §二）后，反馈恒为**单个评审员**的意见，聚合路径无调用方；
// 其私有助手 composeReviewerNames / reviewerLabel / extractReason 为同一条死路径，一并删除。
// 现行实现见 composeSingleFeedback（一句结论 + ≤3 条 file:line 意见 + 该评审员角色名）。
// truncateForLog 长文本截断（日志用，单行 256 字以内防止日志爆炸）。
func truncateForLog(s string) string {
	const max = 256
	r := strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
	if len([]rune(r)) <= max {
		return r
	}
	return string([]rune(r)[:max]) + "…"
}
