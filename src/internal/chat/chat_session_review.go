// 会话轮次生命周期：drain 主循环 → 评审链 → 收口（flush DONE / 关 producing 窗 / 交还归属）。
//
// 从 chat_session_manager.go 拆出（同包，纯搬运）。

package chat

import (
	"fmt"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// drain 消费端主循环（运行在独立消费 goroutine 上）：按任务表顺序 claim 并跑完该会话所有 pending 任务。
// 整个 drain 共用同一个 producing 窗口，使订阅总线的连接能一次性收到整批输出。
// 本批所有用户主任务的 DONE 一律 hold 到 postDrain 末次（评审链结束后）统一 flush；drain 循环内的
// 中途 flush 对 DONE 是空操作（保留调用点以便将来需要「逐任务收口」时启用），确保整段 agent loop
// （含串行评审）结束前前端不提前恢复空闲。
func (m *ChatSessionManager) drain(key, workerID, sid string, lease uint64) {
	if !m.openProducingWindow(key, workerID, sid, lease) {
		return // 归属已在其中交还/或由他人接管，这里绝不能复位别人的令牌
	}
	// 从 openProducingWindow 成功那一刻起，本 goroutine 就是 producing 窗口的持有者：
	// 跑任务时 panic 也必须有收口（关窗 + 交还令牌 + 有待处理就续跑），否则窗口成为孤儿 ——
	// evictIdle 只回收非 producing 的总线，这条会话的缓冲与订阅永不释放，状态流还恒报「忙碌」。
	// 注意 recover 分支里不调 postDrain：异常半轮没有评审价值，且评审链会在 panic 未处理时再套一层收口。
	defer func() {
		if r := recover(); r != nil {
			log.Error("drain 执行异常，兜底收口 worker=" + workerID + " session=" + sid + ": " + fmt.Sprintf("%v", r))
			m.finishReview(key, workerID, sid, lease)
			return
		}
		m.postDrain(key, workerID, sid, lease)
	}()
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
// 两种情形下归属令牌都由 runReviewChain 在**关窗之后**交还（本方法不交），异步路径也就不会在窗口仍开着时
// 把会话放出去接新提交。
func (m *ChatSessionManager) postDrain(key, workerID, sid string, lease uint64) {
	if m.reviewAsync {
		m.reviewPool.Submit(func() { m.runReviewChainGuarded(key, workerID, sid, lease) })
		return
	}
	m.runReviewChainGuarded(key, workerID, sid, lease)
}

// runReviewChainGuarded 评审链的收尾保障（P1-4）：正常返回与 panic 走同一条收口。
//
// 收口必须无条件执行，因为它一次性决定三件事：被 hold 的 DONE 下发、producing 窗口关闭、
// 本会话归属令牌交还。原先 taskDoneCb（= StudioService.ReviewAfterTask，一路打到模型和 DB）
// 是**裸调用**，它一 panic 三件全漏：
//   - 窗口成孤儿 → evictIdle 只回收非 producing 的总线，这条 (worker,session) 的缓冲与订阅永不释放；
//     状态流又用 IsProducingAny 判忙 → 该 worker 恒报「忙碌」；
//   - 前端停在「生成中」：hold 住的 DONE 再没人 flush；
//   - reviewAsync=false 时它跑在 drain goroutine 里，panic 还会顺带把 launchDrain 那层的 recover
//     触发，但那一层并不负责关窗口。
func (m *ChatSessionManager) runReviewChainGuarded(key, workerID, sid string, lease uint64) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("评审链异常，执行兜底收口 worker=" + workerID + " session=" + sid + ": " + fmt.Sprintf("%v", r))
		}
		m.finishReview(key, workerID, sid, lease)
	}()
	m.runReviewChain(key, workerID, sid)
}

// finishReview 评审链收口（顺序承重）：末次 flush 被 hold 的 DONE → 关 producing 窗口 → **才**交还归属
// 令牌 → 最后补看一眼有没有新任务落进来。
//
// 原来这三步是反的：循环里先 `dispatching = false`，循环外才 flush + EndProducing。中间隔着一次
// DB 落库和若干帧下发，那段时间会话已经算「空闲」而窗口仍开着 —— 任何一条新提交都会在这空档里
// 起一个必然 StartProducing 失败的 drain，撞上 openProducingWindow 之前那句 `return`，
// 把新一次的归属永久留在无主状态（= 该会话到重启前不再消费）。所以「先关窗、后交还」不是洁癖，
// 是让 StartProducing 在单飞成立时**不可能**失败。
//
// 但只 reorder 会把问题从「卡死」变成「吞消息」：关窗到交还令牌这段路上，新提交发现令牌还在本轮手上，
// 于是只落库不起 drain（它以为有人顺带消费），而本轮循环早就跑完了。所以交还之后必须再查一次
// pending —— 有货就自己重新认领、重新排队。这条补看同时兜住了 panic 提前收尾时剩下的 pending。
func (m *ChatSessionManager) finishReview(key, workerID, sid string, lease uint64) {
	if ib := m.getInbox(key); ib != nil {
		m.flushHeldDone(workerID, sid, ib, true)
	}
	m.bus.EndProducing(workerID, sid)
	if !m.releaseLease(m.getInbox(key), lease) {
		return // 令牌已不属于本轮（极罕见：期间被他人接手）—— 收尾由那一轮负责，这里不碰
	}
	m.evictIdleInbox(key, workerID)
	if m.owner.Tasks().PendingCount(workerID, sid) == 0 {
		return
	}
	ib := m.getInbox(key)
	ib.mu.Lock()
	next := m.takeLeaseIfFree(ib)
	ib.mu.Unlock()
	if next != 0 {
		log.Warn("收口后仍有待处理任务，重新排队续跑 worker=" + workerID + " session=" + sid)
		m.dispatch(key, workerID, sid, next)
	}
}

// evictIdleInbox 长时间空闲的会话回收（原内联在评审链里，收口重排后独立出来）。
// 驱逐阈值下限保护：QueueEvictIdleMs <= 0 时退化为「立即驱逐」（而非无界保留），这里再夹一道下限防误配。
// 配置以「秒」存放，消费侧 ×1000 换算成毫秒。
func (m *ChatSessionManager) evictIdleInbox(key, workerID string) {
	ib := m.getInbox(key)
	if ib == nil {
		return
	}
	evictSec := m.owner.EffectiveConfig(workerID).QueueEvictIdleMs()
	if evictSec <= 0 {
		evictSec = 300 // 退化下限保护：30 秒
	}
	evictMs := evictSec * 1000
	ib.mu.Lock()
	idle := time.Now().UnixMilli()-ib.lastActiveAt > evictMs
	ib.mu.Unlock()
	if idle {
		m.inboxes.Delete(key) // 长时间空闲 → 回收
	}
}

// runReviewChain 评审链收尾（postDrain 实际逻辑）：同步串行评审 + 按需消费 reviewer 子任务，最终 flush DONE 并关闭 producing 窗口。
//
// 嵌 agent loop 的串行评审闸门：本轮 drain 已收尾后同步调用 taskDoneCb（即 StudioService.ReviewAfterTask）。
// 若评审 FAIL 触发了 ContinueTask（新增 source=reviewer 的修订子任务），本方法会继续在同一 producing 窗口
// 内消费这些子任务，不再 dispatch 新 goroutine；子任务完成后再进入下一轮评审，直到没有 pending 任务，
// 最后才 flush 被 hold 的 DONE 并 EndProducing。这样前端在整个评审链结束前不会提前恢复空闲。
// 可在 drain goroutine（reviewAsync=false）或评审池 goroutine（reviewAsync=true）运行；producing 窗口由 drain 的
// StartProducing 打开，收口（EndProducing + 交还归属）由 runReviewChainGuarded 统一做。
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

		// 这里**不**取 ib.mu：临界区里没有任何 ib 字段，多出来的这把锁只会把
		// 「chat 侧锁 → DB 侧锁（单连接 + ds.mu）」这条跨层等待链搭起来。
		empty := m.owner.Tasks().PendingCount(workerID, sid) == 0
		if empty {
			return // 收口（flush DONE + 关窗 + 交还令牌）统一在 runReviewChainGuarded 的 defer 里
		}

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
