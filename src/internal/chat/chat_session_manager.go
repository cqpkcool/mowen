package chat

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

var log = common.LogOf("ChatSessionManager")

// 提交结果码。对应 Java ChatSessionManager 的 SUBMIT_*。
//
// SubmitOK   —— 已接纳（追加进队或正常路径）。
// SubmitFull —— 队列已满（达到 QueueMaxPerSession 上限；调用方应拒绝 409 QUEUE_FULL）。
//
// 设计要点：worker 忙时用户发来的消息直接追加进待处理任务表（pending），由现有 drain 顺序消费；
// 不做"同文本去重/替换"——每一条用户提交都成为一条独立任务，保证"发一条=一条气泡"且历史可回看。
const (
	SubmitOK   = 1
	SubmitFull = 0
)

// ChatSessionManager 会话级「生产-消费」调度器（后端任务处理端 / 消费线程池）。
//
// 提交即把消息写入任务表（ITaskDao，单一真相来源）而非内存队列；调度层从任务表按 seq/created_at
// 顺序 claim 为 running 并消费，消费完成置 done。任务表持久化带来：重启不丢、顺序天然正确、可观测可审计。
//
// 对应 Java chat.ChatSessionManager。
type ChatSessionManager struct {
	owner   ChatEngineOwner
	bus     *SessionOutputBus
	events  *common.WebEventBus // web 事件总线：任务状态变化时通知 SSE 长连接即时推送
	sem     chan struct{}       // 并发上限（固定线程池等价）
	wg      sync.WaitGroup
	inboxes sync.Map // key string -> *inbox

	// workerGates worker 级「单任务请求」闸门：workerID -> chan struct{}（容量 1）。
	// inbox 单飞按 (worker,session) 分桶，同一 worker 的多会话会各自开 drain 并同时打模型；
	// 本闸门把「同一 worker 同时在途的 LLM 请求」压回 1，跨 worker 之间仍可并行（不牺牲吞吐）。
	workerGates sync.Map

	// taskDoneCb 任务完成回调（引擎钩子）：worker 完成一个任务、且本轮 drain 已收尾后由
	// postDrain 同步调用，用于触发工作室「嵌 agent loop 的串行评审」等下游动作。
	// 可为 nil（不触发）。零轮询：由任务完成事件驱动。
	// 注意：钩子内不得再起长耗时 goroutine 阻塞本 drain 收尾；评审本身是同步串行步骤。
	// 钩子返回 *ReviewOutcome（阶段级评审结论摘要），由 postDrain 转成 review_start / review_done / review_error
	// 事件下发前端；返回 nil 表示「本轮未发起评审」（如该员工无启用评审员），调度器不下发任何评审事件。
	taskDoneCb func(workerID, sessionID, taskID string) *ReviewOutcome

	// reviewAsync 评审调度是否异步剥离 drain（P1-4，★架构级，开关默认关）。
	// false（默认）：postDrain 在 drain goroutine 内同步跑完评审链（历史行为）。
	// true：postDrain 把评审链交给 reviewPool、本 drain goroutine 立即返回（释放 worker 调度槽 sem），
	// 评审池 goroutine 持有 producing 窗口跑完整条评审链（含 reviewer 子任务续改），渲染与原同步路径等价；
	// 唯一区别：评审 LLM 阻塞期间不再占用 worker 调度槽（部分修复 R-0）。
	reviewAsync bool
	// reviewPool 独立评审工作池（自身容量，与 worker 调度槽 sem 隔离）。仅在 reviewAsync=true 时使用，
	// 但始终构造以备切换，避免运行时判空。
	reviewPool *reviewPool
}

// ReviewOutcome 评审钩子（StudioService.ReviewAfterTask）回传给调度器的阶段级结论摘要，
// 由 postDrain 转成 review_start / review_done / review_error 事件下发前端。
// 返回 nil 表示「本轮未发起评审」（如该员工无启用评审员），调度器不下发任何评审事件。
type ReviewOutcome struct {
	Decision     string // approved | exhausted | error
	ReviewerName string // 参与评审的评审员名（多人用 "、" 连接）；无则空
}

// inbox 单会话调度标记（仅单飞用，不含队列内容——队列内容在任务表里）。
type inbox struct {
	mu           sync.Mutex
	dispatching  bool
	lastActiveAt int64
	lastTaskID   string // 最近一次 runOne 消费到的 task id（供 postDrain 的评审钩子取用）
	// 评审链 DONE 收口：用户主任务的完成帧载荷（agent 给的 ChatResult.ToJSON()）按「帧」暂存，整段 agent loop
	//（含串行评审）结束后由 postDrain 末次 flush 统一下发；评审员修订子任务（source=reviewer）的完成帧
	// 永不向客户端下发（非用户提交，不应 decrement 前端 pending → 否则审核期间按钮会提前恢复空闲）。
	// 注意：暂存的必须是「载荷本身」而非个数——DONE 帧携带 sessionId / success / error / exitCondition，
	// 只发空对象会让客户端取不到 sessionId 而跳过权威历史重渲染，失败轮次更是全程静默。
	heldDone []jsonx.Object // 已 hold 待下发的用户主任务 DONE 帧载荷
}

// holdDone 暂存一帧待下发的用户主任务 DONE 载荷（nil 安全；与 flushHeldDone 互斥）。
func (ib *inbox) holdDone(data jsonx.Object) {
	if ib == nil || data == nil {
		return
	}
	ib.mu.Lock()
	ib.heldDone = append(ib.heldDone, data)
	ib.mu.Unlock()
}

// takeHeldDone 取走并清空全部被 hold 的 DONE 载荷（nil 安全；保持提交顺序）。
func (ib *inbox) takeHeldDone() []jsonx.Object {
	if ib == nil {
		return nil
	}
	ib.mu.Lock()
	defer ib.mu.Unlock()
	held := ib.heldDone
	ib.heldDone = nil
	return held
}

// NewChatSessionManager 构造。threads 为消费并发上限（至少 1）。
func NewChatSessionManager(owner ChatEngineOwner, bus *SessionOutputBus, threads int) *ChatSessionManager {
	if threads < 1 {
		threads = 1
	}
	return &ChatSessionManager{
		owner:      owner,
		bus:        bus,
		sem:        make(chan struct{}, threads),
		reviewPool: newReviewPool(threads),
	}
}

// SetEventBus 注入 web 事件总线。由 WorkerHandler 在构造时调用，使调度器能在任务状态变化时
// 触发 SSE 推送，替代前端定时轮询。
func (m *ChatSessionManager) SetEventBus(events *common.WebEventBus) { m.events = events }

// emit 向 web 事件总线发布一条事件。事件总线未注入时静默跳过（兼容测试 / 老路径）。
func (m *ChatSessionManager) emit(ev common.WebEvent) {
	if m.events != nil {
		m.events.Publish(ev)
	}
}

// SetReviewAsync 设置评审调度是否异步剥离 drain（P1-4）。由 main 装配时按 config.ReviewAsync() 注入。
// 默认 false（同步，与历史行为一致）；true 时评审链交给独立评审池、drain 立即释放 worker 调度槽。
func (m *ChatSessionManager) SetReviewAsync(on bool) { m.reviewAsync = on }

// reviewPool 独立评审工作池：自身容量（与 worker 调度槽 sem 隔离），评审链在池内 goroutine 跑，
// 不占用 worker drain 的 sem 槽。容量为 threads（与 worker 槽同量级，但互相独立——评审不再与用户主任务抢同一槽）。
type reviewPool struct {
	sem chan struct{}
	wg  sync.WaitGroup
}

func newReviewPool(threads int) *reviewPool {
	if threads < 1 {
		threads = 1
	}
	return &reviewPool{sem: make(chan struct{}, threads)}
}

// Submit 提交一个评审任务到池：池内 goroutine 受自身容量限制并发执行；panic 不击穿调用方。
func (p *reviewPool) Submit(fn func()) {
	p.wg.Add(1)
	go func() {
		defer func() {
			<-p.sem
			p.wg.Done()
			if r := recover(); r != nil {
				log.Error("reviewPool panic: " + fmt.Sprintf("%v", r))
			}
		}()
		p.sem <- struct{}{}
		fn()
	}()
}

// Wait 等待池内全部评审任务结束（优雅关闭用）。
func (p *reviewPool) Wait() { p.wg.Wait() }

func keyOf(workerID, sessionID string) string { return workerID + "\x00" + sessionID }

func (m *ChatSessionManager) getInbox(key string) *inbox {
	if v, ok := m.inboxes.Load(key); ok {
		return v.(*inbox)
	}
	nb := &inbox{}
	actual, _ := m.inboxes.LoadOrStore(key, nb)
	return actual.(*inbox)
}

// Submit 前端调用：提交一条会话消息。
//
// 提交即持久化任务表（单一真相），无论后续排队或被 QUEUE_FULL 拒绝都已落库，重启不丢。
// worker 忙（已有 drain 在跑 / 任务 pending）时，本消息直接追加进待处理列表，由现有 drain 顺序消费；
// 不拒绝、不替换、不去重——每一条用户提交都成为一条独立任务。
// 返回 SubmitOK=已接纳（追加进队）/ SubmitFull=队列已满（调用方应拒绝 409 QUEUE_FULL），
// 第二个返回值是本次提交落库的任务 id（SubmitFull 时为空）。调用方据此给「排队提示」等提交级
// 通知打上 TaskID，使该任务 finalized 后重连重放会自动丢弃这条陈旧提示（见 P1-1）。
func (m *ChatSessionManager) Submit(w *daosvc.Worker, req *agentsvc.AgentRequest) (int, string) {
	sid := req.SessionID()
	if sid == "" {
		return SubmitFull, ""
	}
	limit := m.owner.EffectiveConfig(w.ID).QueueMaxPerSession()
	key := keyOf(w.ID, sid)
	ib := m.getInbox(key)
	ib.mu.Lock()
	if m.owner.Tasks().PendingCount(w.ID, sid) >= limit {
		ib.mu.Unlock()
		return SubmitFull, ""
	}
	// 直接追加进待处理任务表：busy（已有 drain 在跑）时现有 drain 的 ClaimOldest 循环会顺带消费新任务；
	// 空闲时触发一次新 drain。每一条用户提交都成为一条独立任务（排队语义，非替换/去重）。
	taskID := m.owner.Tasks().Insert(w.ID, sid, req.UserText, imagesToJSON(req.Images), req.Mode)
	ib.lastActiveAt = time.Now().UnixMilli()
	var start bool
	if ib.dispatching {
		start = false
	} else {
		ib.dispatching = true
		start = true
	}
	ib.mu.Unlock()
	if start {
		m.dispatch(key, w.ID, sid)
	}
	return SubmitOK, taskID
}

// dispatch 把 drain 提交到固定并发池（sem 限制并发，wg 跟踪在飞任务）。
func (m *ChatSessionManager) dispatch(key, workerID, sid string) {
	m.sem <- struct{}{}
	m.wg.Add(1)
	go func() {
		defer func() {
			<-m.sem
			m.wg.Done()
		}()
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Error("drain panic worker=" + workerID + " session=" + sid + ": " + fmt.Sprintf("%v", r))
				}
			}()
			m.drain(key, workerID, sid)
		}()
	}()
}

// drain 消费端主循环（运行在独立消费 goroutine 上）：按任务表顺序 claim 并跑完该会话所有 pending 任务。
// 整个 drain 共用同一个 producing 窗口，使订阅总线的连接能一次性收到整批输出。
// 本批所有用户主任务的 DONE 一律 hold 到 postDrain 末次（评审链结束后）统一 flush；drain 循环内的
// 中途 flush 对 DONE 是空操作（保留调用点以便将来需要「逐任务收口」时启用），确保整段 agent loop
//（含串行评审）结束前前端不提前恢复空闲。
func (m *ChatSessionManager) drain(key, workerID, sid string) {
	if !m.bus.StartProducing(workerID, sid) {
		// 理论不会发生（单飞保证）；兜底避免在无 producing 窗口下 publish 被丢弃。
		// 注意：此处不得复位 dispatching（可能另有 drain 在跑），直接返回即可。
		log.Warn("drain 启动生产窗口失败（疑似并发），跳过本次调度 worker=" + workerID + " session=" + sid)
		return
	}
	defer m.postDrain(key, workerID, sid)
	for {
		// 中途 flush：用户主任务的 DONE 不在此下发（留到 postDrain 末次统一下发），保证「含评审的整段
		// agent loop」结束前前端不会提前 idle；评审员修订子任务的 DONE 本就不会计入，无需下发。
		if ib := m.getInbox(key); ib != nil {
			m.flushHeldDone(workerID, sid, ib, false)
		}
		task := m.owner.Tasks().ClaimOldest(workerID, sid)
		if task == nil {
			break // 无 pending → 本批结束
		}
		m.runOne(workerID, sid, task)
		// 记录最近消费的 task，供 postDrain 的评审钩子取用（嵌 agent loop 的串行评审入口）。
		if ib := m.getInbox(key); ib != nil {
			ib.lastTaskID = task.ID
		}
	}
}

// postDrain drain 收尾：根据 reviewAsync 决定评审链在「本 drain goroutine（同步）」还是「独立评审池（异步）」跑。
// reviewAsync=true 时把 runReviewChain 交给 reviewPool 后立即返回——drain goroutine 的 defer 释放 worker 调度槽 sem，
// 评审链在独立的评审池 goroutine 内跑（持有 producing 窗口，渲染等价），评审 LLM 阻塞期间不再占 worker 槽（部分修复 R-0）。
func (m *ChatSessionManager) postDrain(key, workerID, sid string) {
	if m.reviewAsync {
		m.reviewPool.Submit(func() { m.runReviewChain(key, workerID, sid) })
		return
	}
	m.runReviewChain(key, workerID, sid)
}

// runReviewChain 评审链收尾（postDrain 实际逻辑）：同步串行评审 + 按需消费 reviewer 子任务，最终 flush DONE 并关闭 producing 窗口。
//
// 嵌 agent loop 的串行评审闸门：本轮 drain 已收尾后同步调用 taskDoneCb（即 StudioService.ReviewAfterTask）。
// 若评审 FAIL 触发了 ContinueTask（新增 source=reviewer 的修订子任务），本方法会继续在同一 producing 窗口
// 内消费这些子任务，不再 dispatch 新 goroutine；子任务完成后再进入下一轮评审，直到没有 pending 任务，
// 最后才 flush 被 hold 的 DONE 并 EndProducing。这样前端在整个评审链结束前不会提前恢复空闲。
// 可在 drain goroutine（reviewAsync=false）或评审池 goroutine（reviewAsync=true）运行；producing 窗口由 drain 的
// StartProducing 打开，本方法仅 EndProducing（不重复开窗口，避免与 reviewer 子任务续改的 drain 互斥冲突）。
func (m *ChatSessionManager) runReviewChain(key, workerID, sid string) {
	for {
		m.owner.Cancels().MarkDone(workerID, sid)
		// 同步串行评审闸门：本轮任务消费完后，由引擎钩子触发嵌 loop 的评审（若有启用评审员）。
		if m.taskDoneCb != nil {
			ib := m.getInbox(key)
			if ib != nil && ib.lastTaskID != "" {
				// 异常结束（failed）的任务不进评审流水线：中断的半成品没有评审价值，
				// 且评审 FAIL 续改闭环会基于残缺产物派生修订子任务，放大错误。
				if t, _ := m.owner.Tasks().FindByID(ib.lastTaskID); t != nil && t.Status == daosvc.TaskFailed {
					log.Info("任务异常结束，跳过评审 worker=" + workerID + " session=" + sid + " task=" + ib.lastTaskID)
				} else {
					outcome := m.taskDoneCb(workerID, sid, ib.lastTaskID)
					// 阶段级可见：评审钩子返回了结论摘要 → 下发 review_done / review_error（终态结论）。
					// review_start 已由评审服务在「评审真正开始前」下发（见 ReviewServiceImpl.emitReviewStart），
					// 故此处不再下发 start，避免与同步评审时序错乱、也与续改路径的 review_done(revising) 重复。
					if outcome != nil {
						doneData := jsonx.NewObject()
						doneData.Put("taskId", ib.lastTaskID)
						doneData.Put("decision", outcome.Decision)
						if outcome.ReviewerName != "" {
							doneData.Put("reviewerName", outcome.ReviewerName)
						}
						evName := agentsvc.REVIEW_DONE
						if outcome.Decision == "error" {
							evName = agentsvc.REVIEW_ERROR
						}
						m.bus.Publish(workerID, sid, agentsvc.NewAgentEvent(evName, doneData))
					}
				}
			}
		}

		ib := m.getInbox(key)
		ib.mu.Lock()
		if m.owner.Tasks().PendingCount(workerID, sid) == 0 {
			ib.dispatching = false
			// 驱逐阈值下限保护：QueueEvictIdleMs <= 0 时退化为「立即驱逐」（而非无界保留），这里再夹一道下限防误配。
			// 配置以「秒」存放，消费侧 ×1000 换算成毫秒。
			evictSec := m.owner.EffectiveConfig(workerID).QueueEvictIdleMs()
			if evictSec <= 0 {
				evictSec = 300 // 退化下限保护：30 秒
			}
			evictMs := evictSec * 1000
			if time.Now().UnixMilli()-ib.lastActiveAt > evictMs {
				m.inboxes.Delete(key) // 长时间空闲 → 回收
			}
			ib.mu.Unlock()
			break
		}
		ib.mu.Unlock()

		// 评审创建了 reviewer 子任务：继续在同一 producing 窗口内消费，不另起 goroutine。
		for {
			// 中途 flush：同 drain，用户主任务 DONE 留到末次统一下发。
			if ib := m.getInbox(key); ib != nil {
				m.flushHeldDone(workerID, sid, ib, false)
			}
			task := m.owner.Tasks().ClaimOldest(workerID, sid)
			if task == nil {
				break
			}
			m.emit(common.WebEvent{Type: common.EventStatus, WorkerID: workerID, SessionID: sid})
			m.runOne(workerID, sid, task)
			if ib := m.getInbox(key); ib != nil {
				ib.lastTaskID = task.ID
			}
		}
	}

	// 评审链已完成（PendingCount==0 已确认）：统一下发本段 agent loop 内所有被 hold 的用户主任务 DONE，
	// 然后关闭 producing 窗口。评审员修订子任务的 DONE 始终被吸收、不下发。
	ib := m.getInbox(key)
	if ib != nil {
		m.flushHeldDone(workerID, sid, ib, true)
	}
	m.bus.EndProducing(workerID, sid)
}

// flushHeldDone 收口被 hold 的 DONE 帧。
//
// final=false（drain / postDrain 中途）：用户主任务的 DONE 帧保留，等待整段 agent loop（含串行评审）结束。
//
// final=true（postDrain 末次，PendingCount==0 已确认）：把 hold 的用户主任务 DONE 帧按提交顺序一次性下发后清空——
// 这样前端 pending 只在「含串行评审的整段 agent loop」真正结束时才归零，按钮保持处理中直到审核结束。
// 评审员修订子任务的 DONE 不会进入 heldDone，因此永不下发（它不是用户提交，不应 decrement 前端 pending）。
func (m *ChatSessionManager) flushHeldDone(workerID, sid string, ib *inbox, final bool) {
	if ib == nil || !final {
		return
	}
	for _, data := range ib.takeHeldDone() {
		m.bus.Publish(workerID, sid, agentsvc.NewAgentEvent(agentsvc.DONE, normalizeDoneFrame(data, sid, "")))
	}
}

// normalizeDoneFrame 归一化 DONE 帧载荷：补齐 sessionId / taskId，并剥掉正文——
// 正文已由 delta 流式下发、客户端以 DONE 帧内的 history 权威重建，此处再带一份只会成倍放大帧体积。
func normalizeDoneFrame(data jsonx.Object, sid, taskID string) jsonx.Object {
	if data == nil {
		data = jsonx.NewObject()
	}
	if data.Str("sessionId") == "" {
		data.Put("sessionId", sid)
	}
	if data.Str("taskId") == "" && taskID != "" {
		data.Put("taskId", taskID)
	}
	data.Remove("content")
	data.Remove("reasoning")
	return data
}

// doneFallbackPayload agent 未显式下发 DONE 时的兜底载荷：至少让客户端拿到 sessionId / taskId 与真实成败态。
// success 必须如实反映本任务结局——写死 true 会让失败轮次在前端彻底静默：
// finishLive 既不重建错误气泡也不弹 toast，用户只看到「转圈结束但什么都没发生」。
func doneFallbackPayload(sid, taskID string, success bool) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("sessionId", sid)
	o.Put("taskId", taskID)
	o.Put("success", success)
	if success {
		o.Put("exitCondition", agentsvc.EXIT_STOP)
		return o
	}
	o.Put("exitCondition", agentsvc.EXIT_ERROR)
	o.Put("error", "任务未正常结束")
	return o
}

// workerGate 取（并按需创建）worker 级串行闸门，容量固定 1。
// 用 sync.Map + LoadOrStore 保证并发下同一 workerID 只对应同一个 channel，
// 闸门常驻不回收（每 worker 一个 cap=1 的 chan，开销可忽略）。
func (m *ChatSessionManager) workerGate(workerID string) chan struct{} {
	if g, ok := m.workerGates.Load(workerID); ok {
		return g.(chan struct{})
	}
	// 令牌预置：闸门初始必须「满」，acquire=取令牌、release=还令牌。
	// 建空 chan 会让首次 acquire 永久阻塞（自锁）。
	g := make(chan struct{}, 1)
	g <- struct{}{}
	actual, _ := m.workerGates.LoadOrStore(workerID, g)
	return actual.(chan struct{})
}

// acquireWorkerGate 取得 worker 闸门；该 worker 已有任务在打模型时在此排队等待。
// 这是「单 worker 单 LLM 请求」的唯一强制点。
func (m *ChatSessionManager) acquireWorkerGate(workerID string) { <-m.workerGate(workerID) }

// releaseWorkerGate 归还 worker 闸门。select+default 防重复归还时永久阻塞。
func (m *ChatSessionManager) releaseWorkerGate(workerID string) {
	g := m.workerGate(workerID)
	select {
	case g <- struct{}{}:
	default:
	}
}

// runOne 跑单个任务：重建请求 → 落库用户消息 → 下发渲染帧 → 调 agent → 落库助手回复 → 置 done/stopped。
// 本方法会按任务来源 hold 完成信号：用户主任务暂存进 inbox.heldDone，评审员修订子任务直接丢弃（不下发），
// 由 postDrain 在「含串行评审的整段 agent loop」结束后统一 flush 用户主任务 DONE，
// 避免主任务刚完成前端就提前恢复空闲，而 agent loop 的串行评审实际仍在进行中。
func (m *ChatSessionManager) runOne(workerID, sid string, task *daosvc.TaskRow) {
	// worker 级单任务闸门：先 acquire 再注册 release（defer LIFO → release 最后执行），
	// 使整段任务含状态收尾期间闸门一直被占住，杜绝同 worker 两会话并发打模型。
	m.acquireWorkerGate(workerID)
	defer m.releaseWorkerGate(workerID)
	m.owner.Cancels().MarkRunning(workerID, sid)
	// 设置当前任务 id，后续所有落库（user/assistant/tool/notice）自动关联到该任务
	m.owner.Memory().SetTaskID(task.ID)
	key := keyOf(workerID, sid)
	ib := m.getInbox(key)
	done := false
	runFailed := false // 异常结束（模型调用失败/节点错误/panic）→ 任务置 failed 而非 done
	defer func() {
		if r := recover(); r != nil {
			// agent 契约上不抛异常，这里仅兜底，保证总线一定收尾
			log.Error("会话任务异常 worker=" + workerID + " session=" + sid + ": " + fmt.Sprintf("%v", r))
			o := jsonx.NewObject()
			o.Put("message", fmt.Sprintf("%v", r))
			m.bus.Publish(workerID, sid, agentsvc.NewAgentEvent(agentsvc.ERROR, o))
			runFailed = true
		}
		// 收尾状态判定：用户停止 → stopped（最高优先）；异常结束 → failed；正常 → done。
		// 必须在 cancels().MarkDone 清标记之前判定。
		if m.owner.Cancels().Cancelled(workerID, sid) {
			m.owner.Tasks().MarkStoppedByID(task.ID)
		} else if runFailed {
			m.owner.Tasks().MarkFailed(task.ID)
		} else {
			m.owner.Tasks().MarkDone(task.ID)
		}
		// 终态即标记 finalized：保证热重连重放（SubscribeAndReplayFrom）跳过本任务已落库事件，
		// 避免主任务助手气泡在评审子任务仍生产时被重复流式（P1-1 修 R-1）。
		// 覆盖 agent 未显式下发 DONE（走兜底说明分支）导致 adapter.OnEvent 未标记 finalized 的路径。
		m.bus.MarkTaskFinalized(workerID, sid, task.ID)
		m.emit(common.WebEvent{Type: common.EventSessionTasks, WorkerID: workerID, SessionID: sid})
		if !done {
			// 兜底：agent 未显式下发 DONE 时，由这里按任务来源 hold 一个完成帧。
			// 用户主任务 → 暂存（postDrain 末次统一下发）；评审员修订子任务 → 不计入（永不向客户端下发）。
			fallback := doneFallbackPayload(sid, task.ID, !runFailed)
			if ib != nil {
				if task.Source != "reviewer" {
					ib.holdDone(fallback)
				}
			} else {
				m.bus.Publish(workerID, sid, agentsvc.NewAgentEvent(agentsvc.DONE, fallback))
			}
		}
		m.owner.Cancels().MarkDone(workerID, sid)
	}()

	req := m.owner.RequestFromTask(task)
	if req == nil {
		// worker / session 已不存在：任务无法重建，直接收尾（避免无限重试）
		log.Warn("任务无法重建（worker/session 缺失），跳过 worker=" + workerID + " session=" + sid + " task=" + task.ID)
		return
	}
	// 用户消息落库时机 = 服务端开始处理本任务的时机；前序助手回复已落库，本用户消息 seq 自然排在其后。
	// 幂等：先读任务已落库的用户消息 id；若已存在（重启续跑时上一次 runOne 已落库）直接复用、不重插。
	if strings.TrimSpace(req.UserText) != "" {
		persisted := m.owner.Tasks().UserMsgID(task.ID)
		if persisted == "" {
			func() {
				defer func() { _ = recover() }()
				persisted = m.owner.AppendUserMessage(req.SessionID(), req.UserText, req.Images, req.Attachments)
				if persisted != "" {
					m.owner.Tasks().MarkUserPersisted(task.ID, persisted)
					// 评审反馈子任务（source='reviewer'）的用户消息标注为 reviewer + 评审员角色名，
					// 前端与评审上下文据此区分「我发的」与「评审员 XXX 发的」（需求第八节）。
					if task.Source == "reviewer" {
						m.owner.SetMessageSource(persisted, "reviewer", task.SourceName)
					}
				}
			}()
		}
		// 仅当确已落库时告知 agent 不必重复落库；否则保持 false，由 agent 自行落库，避免上下文缺失用户消息。
		req.UserPersisted = persisted != ""
	}
	// 服务端决定用户消息渲染时机：开始处理本任务时先下发 user_msg 帧。
	m.publishUserMessage(workerID, sid, req, task.ID, task.Source, task.SourceName)
	// listener 直接持有 inbox，把本任务产出的 DONE 帧暂存进去，由 drain/postDrain 统一 flush。
	r := m.owner.RunChat(workerID, sid, req, m.busListener(workerID, sid, &done, task.Source == "reviewer", ib, task.ID))
	if !r.Success {
		runFailed = true
		log.Warn("会话任务未成功 worker=" + workerID + " session=" + sid + " error=" + r.Error)
	}
}

// publishUserMessage 构造并发出「用户提交信息」渲染帧（user_msg 事件），由前端渲染用户气泡。
//
// source / sourceName 透传任务来源与角色名（需求 8.2/8.6）：
//   - source='user'      → 前端渲染「我」的气泡（本地已渲染则按 taskId 去重跳过）；
//   - source='reviewer'  → 前端渲染成带「评审员 XXX」标识的独立气泡。
//
// 注意：评审反馈消息不会在本地点击发送时渲染（它不是用户敲的），所以必须靠本帧下发，
// 前端需要恢复对 user_msg 帧的渲染，否则评审反馈在消息流里凭空消失。
//
// 本帧同时承担「忙时排队提交的补渲染」职责：worker 正忙时前端不再本地渲染用户气泡，
// 而是等本任务真正被 drain 取走执行时由本帧下发渲染（见前端 send() 的 deferToServer 分支）。
// 因此帧内容必须与本地渲染路径等价：content / images / attachments / createdAt / taskId 缺一不可，
// 否则忙时提交的附件会在补渲染的气泡里丢失。
func (m *ChatSessionManager) publishUserMessage(workerID, sid string, req *agentsvc.AgentRequest, taskID, source, sourceName string) {
	msg := jsonx.NewObject()
	msg.Put("role", "user")
	msg.Put("content", req.UserText)
	if source != "" {
		msg.Put("source", source)
	}
	if sourceName != "" {
		msg.Put("sourceName", sourceName)
	}
	if len(req.Images) > 0 {
		arr := jsonx.NewArray()
		for _, im := range req.Images {
			arr.Add(im.ToJSON())
		}
		msg.Put("images", arr)
	}
	// 通用文件附件：与 images 对称下发，保证「忙时排队」补渲染的气泡不丢附件信息。
	if len(req.Attachments) > 0 {
		arr := jsonx.NewArray()
		for _, at := range req.Attachments {
			arr.Add(at)
		}
		msg.Put("attachments", arr)
	}
	msg.Put("createdAt", time.Now().UnixMilli())
	msg.Put("kind", "submit") // 标识：用户主动提交的数据（区别于系统/上下文注入）
	msg.Put("taskId", taskID) // 前端精确去重用
	data := jsonx.NewObject()
	data.Put("message", msg)
	m.bus.Publish(workerID, sid, agentsvc.NewAgentEvent(agentsvc.USER_MSG, data))
}

// busListenerAdapter 把 agent 事件原样 publish 到 (worker,sid) 总线；收到 DONE 时按任务来源 hold：
// 用户主任务把整帧载荷暂存进 inbox，评审员修订子任务仅置位 done 而不暂存（永不向客户端下发）。
type busListenerAdapter struct {
	bus        *SessionOutputBus
	cancels    *CancelRegistry
	workerID   string
	sid        string
	taskID     string // 当前 runOne 跑的任务 id（用于给产出帧打 TaskID，P1-1 重连按任务对齐去重）
	done       *bool
	ib         *inbox // 当前会话 inbox：用户主任务的 DONE 帧载荷暂存在此（nil 安全）
	isReviewer bool   // 当前任务是否来自评审员链：评审子任务的 DONE 永不下发给客户端
}

func (a *busListenerAdapter) OnEvent(e agentsvc.AgentEvent) {
	if e.Name == agentsvc.DONE {
		// DONE 不下发，改按来源 hold：用户主任务暂存整帧载荷，评审员修订子任务直接丢弃（不予下发）。
		// 由 postDrain 末次 flush 统一下发用户主任务 DONE，确保整段 agent loop（含评审）结束前前端不 idle。
		// 同时标记本任务已 finalized：其产出帧（delta/tool）已在缓冲里，重连重放时应跳过，避免与历史帧重复（P1-1 修 R-1）。
		if a.taskID != "" {
			a.bus.MarkTaskFinalized(a.workerID, a.sid, a.taskID)
		}
		*a.done = true
		if !a.isReviewer {
			a.ib.holdDone(normalizeDoneFrame(e.Data, a.sid, a.taskID))
		}
		return
	}
	// 给产出帧打 TaskID（用户_msg / review 生命周期事件不走此适配器，不携带 TaskID）。
	if a.taskID != "" {
		e.TaskID = a.taskID
	}
	a.bus.Publish(a.workerID, a.sid, e)
}

func (a *busListenerAdapter) Cancelled() bool {
	return a.cancels.Cancelled(a.workerID, a.sid)
}

// busListener 构造「出站总线监听」：取消信号只认显式「停止」——SSE 断开不再算取消，刷新页面不会杀任务。
// isReviewer / ib 用于把当前 runOne 的 DONE 帧延迟到评审链最终完成后统一 flush。
// taskID 用于给本任务的产出帧打标，供重连重放按任务对齐去重（P1-1）。
func (m *ChatSessionManager) busListener(workerID, sid string, done *bool, isReviewer bool, ib *inbox, taskID string) agentsvc.AgentListener {
	return &busListenerAdapter{
		bus:        m.bus,
		cancels:    m.owner.Cancels(),
		workerID:   workerID,
		sid:        sid,
		taskID:     taskID,
		done:       done,
		isReviewer: isReviewer,
		ib:         ib,
	}
}

// IsProcessing 该 (worker,session) 是否正在处理（producing 窗口内）。
func (m *ChatSessionManager) IsProcessing(workerID, sessionID string) bool {
	return m.bus.IsProducing(workerID, sessionID)
}

// PendingCount 该 (worker,session) 待处理任务数（已在跑的不计）。
func (m *ChatSessionManager) PendingCount(workerID, sessionID string) int {
	return m.owner.Tasks().PendingCount(workerID, sessionID)
}

// PendingItems 枚举某 worker 下所有 pending 任务（任务表里的真实待处理），按提交时间升序。
func (m *ChatSessionManager) PendingItems(workerID string) []*PendingItem {
	list := m.owner.Tasks().ListPending(workerID)
	out := make([]*PendingItem, 0, len(list))
	for _, t := range list {
		out = append(out, taskToPending(t))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SubmittedAt < out[j].SubmittedAt })
	return out
}

// RunningItems 枚举某 worker 下所有 running 任务，按序。用于「停止」时弹窗选择。
func (m *ChatSessionManager) RunningItems(workerID string) []*PendingItem {
	list := m.owner.Tasks().ListRunning(workerID)
	out := make([]*PendingItem, 0, len(list))
	for _, t := range list {
		out = append(out, taskToPending(t))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SubmittedAt < out[j].SubmittedAt })
	return out
}

func taskToPending(t *daosvc.TaskRow) *PendingItem {
	return &PendingItem{
		ID:          t.ID,
		WorkerID:    t.WorkerID,
		SessionID:   t.SessionID,
		UserText:    t.UserText,
		SubmittedAt: t.CreatedAt,
		Seq:         t.Seq,
		Mode:        t.Mode,
	}
}

// ContinueTask 工作室评审「反馈回写 → 员工修订」闭环：把评审委员的简明结论作为一条
// 新建的「修订子任务」（parent_task_id 指向当前任务、source='reviewer'、source_name=评审员角色名）
// 发回员工，触发 drain 复用 runOne 管线。**绝不 Reopen 覆写用户原始任务**（需求第八节：
// 用户原始消息不可被评审反馈覆盖）。
//
// sourceName 为本轮反馈的发起者角色名（需求 8.2）：单个委员即其名字，多委员合并反馈用「、」连接。
// 它会写进 tasks.source_name，并在 runOne 落库用户消息时一并写入 messages.source_name。
//
// 调用方（评审钩子）应在 worker 当前 run 完成后再调用（通常异步触发），
// 避免与在飞 drain 竞争单飞窗口：若窗口仍开（dispatching=true），新建的 pending 子任务
// 会被当前 drain 的 for 循环顺带 claim 消费；若窗口已关，则本方法自行 dispatch 触发新 drain。
func (m *ChatSessionManager) ContinueTask(workerID, sessionID, taskID, newUserText, sourceName string) error {
	if workerID == "" || sessionID == "" || taskID == "" {
		return common.ErrBadRequest("ContinueTask 参数缺失")
	}
	// 新建修订子任务：parent=当前任务、source=reviewer、source_name=评审员角色名。
	// 子任务的 user_text 即评审反馈，其落库的用户消息会带 source='reviewer' + source_name
	// （runOne 中据此标注），前端与评审上下文据此区分「我发的」与「评审员 XXX 发的」。
	newTaskID := m.owner.Tasks().InsertChild(workerID, sessionID, newUserText, "[]", "agent", taskID, "reviewer", sourceName)
	if newTaskID == "" {
		return common.ErrInternal("评审反馈子任务创建失败", nil)
	}
	m.emit(common.WebEvent{Type: common.EventSessionTasks, WorkerID: workerID, SessionID: sessionID})
	key := keyOf(workerID, sessionID)
	ib := m.getInbox(key)
	ib.mu.Lock()
	var start bool
	if ib.dispatching {
		start = false // 已有 drain 在跑，新建的 pending 子任务会被顺带 claim 消费
	} else {
		ib.dispatching = true
		start = true
	}
	ib.lastActiveAt = time.Now().UnixMilli()
	ib.mu.Unlock()
	if start {
		m.dispatch(key, workerID, sessionID)
	}
	return nil
}

// NotifyTask 评审终态通知（P0-4a 修 R-11）：仅把一条 user_msg 下发并落库（source=reviewer），
// 不建子任务、不触发续改、不影响 PendingCount 收敛。用于「改到上限仍不通过」的终审意见——
// 员工应看到「还差在哪」，但评审链不再继续（区别于 ContinueTask 的修订闭环）。
//
// 落库复用 AppendUserMessage + SetMessageSource（与 runOne 评审反馈子任务同源），刷新后可由 DB 重建；
// 下发复用 publishUserMessage 的帧结构，但 taskId 用一次性生成的 ID，避免与原始任务/其它通知的 taskId 去重冲突
// （messages 表无 task_id 列，重连重建走内容去重，见 app.js _renderedReviewerContent）。
func (m *ChatSessionManager) NotifyTask(workerID, sessionID, taskID, text, sourceName string) error {
	if workerID == "" || sessionID == "" || strings.TrimSpace(text) == "" {
		return common.ErrBadRequest("NotifyTask 参数缺失")
	}
	// 1) 落库用户消息（source=reviewer，刷新后可重建）
	func() {
		defer func() { _ = recover() }()
		persisted := m.owner.AppendUserMessage(sessionID, text, nil, nil)
		if persisted != "" {
			m.owner.SetMessageSource(persisted, "reviewer", sourceName)
		}
	}()
	// 2) 下发 user_msg 帧（实时渲染）：用一次性 taskId 避免去重冲突。
	ntID := common.IDOf("nt")
	msg := jsonx.NewObject()
	msg.Put("role", "user")
	msg.Put("content", text)
	msg.Put("source", "reviewer")
	if sourceName != "" {
		msg.Put("sourceName", sourceName)
	}
	msg.Put("createdAt", time.Now().UnixMilli())
	msg.Put("kind", "submit")
	msg.Put("taskId", ntID)
	data := jsonx.NewObject()
	data.Put("message", msg)
	m.bus.Publish(workerID, sessionID, agentsvc.NewAgentEvent(agentsvc.USER_MSG, data))
	return nil
}

// SetTaskDoneCallback 注册「任务完成」引擎钩子（worker 跑完一个任务后触发）。
// 仅允许注册一次；重复注册会覆盖。回调内不得阻塞调用方（应自行起 goroutine 异步处理）。
// 钩子返回 *ReviewOutcome（阶段级评审结论摘要），nil 表示本轮未发起评审。
func (m *ChatSessionManager) SetTaskDoneCallback(fn func(workerID, sessionID, taskID string) *ReviewOutcome) {
	m.taskDoneCb = fn
}

// ClearQueue 停止并清空某会话的全部排队任务（「停止」时丢弃后续排队消息，但当前任务由 cancel 信号终止）。
func (m *ChatSessionManager) ClearQueue(workerID, sessionID string) {
	m.owner.Tasks().CancelPending(workerID, sessionID)
	m.owner.Cancels().Clear(workerID, sessionID)
}

// StopSession 用户点「停止」：把该会话未完成任务置为 stopped，并登记会话级取消信号，
// 使正在运行的 agent 循环在下轮轮询看到后优雅退出。
func (m *ChatSessionManager) StopSession(workerID, sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	m.owner.Tasks().MarkStoppedBySession(workerID, sessionID)
	m.owner.Cancels().Cancel(sessionID)
}

// ResumeAll 重启恢复：把残留 running 重置为 pending，并扫描所有 pending/running 任务按 (worker,session) 触发 drain 续跑。
func (m *ChatSessionManager) ResumeAll() {
	m.owner.Tasks().ResetRunningToPending()
	for _, t := range m.owner.Tasks().ListInterrupted() {
		key := keyOf(t.WorkerID, t.SessionID)
		ib := m.getInbox(key)
		ib.mu.Lock()
		var start bool
		if ib.dispatching {
			start = false
		} else {
			ib.dispatching = true
			start = true
		}
		ib.mu.Unlock()
		if start {
			m.dispatch(key, t.WorkerID, t.SessionID)
		}
	}
}

// Shutdown 服务关闭时等待所有在飞 drain 完成（等价 exec.shutdownNow 的优雅等待）。
func (m *ChatSessionManager) Shutdown() {
	m.wg.Wait()
	m.reviewPool.Wait() // 评审池内的评审链也须跑完，避免优雅关闭时截断评审（P1-4）
}

// imagesToJSON 把图片引用列表序列化为 JSON 数组字符串（供任务表持久化）。
func imagesToJSON(imgs []model.ImageRef) string {
	if len(imgs) == 0 {
		return "[]"
	}
	arr := jsonx.NewArray()
	for _, im := range imgs {
		arr.Add(im.ToJSON())
	}
	s := arr.String()
	if s == "" {
		return "[]"
	}
	return s
}
