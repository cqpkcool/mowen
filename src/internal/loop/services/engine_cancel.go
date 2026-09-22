package services

import (
	"fmt"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// CancelKey 取消索引的键。必须带 worker 前缀：会话 id 只在 worker 内唯一，
// 只按 sid 寻址会跨 worker 撞键（停 A 的会话顺手打掉 B 的同名会话在飞 run）。
func CancelKey(workerID, sessionID string) string {
	return workerID + "|" + sessionID
}

// publishListener 把 agent 事件转发到外部 publish 回调；聊天主链路用它把节点事件推到 SSE 总线。
//
// 它同时承担「停止信号向 LoopSession 透传」的职责：Cancelled() 直接读 opts.CancelCh。
// 关键（2026-09-11 修复）：早期实现把 Cancelled() 硬编码为 false，画布路径下 LoopSession
// （模型流式读取、步进间隙的取消轮询）永远看不到取消信号，引擎只在**当前节点返回后**的
// mustAbort 检查点才生效。于是一个正在流式生成数万 token 的 model 节点会把「停止」拖后数分钟，
// 前端一直停在「生成中」。透传后停止可在流式读取中途即时生效。
type publishListener struct {
	fn       func(agentsvc.AgentEvent)
	cancelCh chan struct{}
}

// nodeExecCap 推导「节点执行次数熔断」上限：引擎每执行一个节点计数 +1（含 branch/start 这类
// 不消耗模型调用的节点）。它拦的是「一圈都不调模型的画布死循环」——那种循环 calls 永远不涨，
// callLimit / timeLimit 之外的次数与时长闸门都触发不了，只能靠这道熔断。
//
// 换算关系：一轮循环往往要触碰好几个节点（model→tools→judge→branch 就是 4 次执行、1 次调用），
// 所以每轮预算 factor 至少取历史系数 8，画布更宽时取节点总数。曾经的实现是 nodeCap 直接等于
// callLimit，于是一次调用摊 3~4 次执行的默认画布跑不到 1/3 的调用预算就以「疑似画布成环」终止，
// 24h 长任务根本撑不到时长与调用次数上限。
//
// execLimit > 0（ai.loop.maxNodeExecs / worker.loopMaxNodeExecs）时以显式配置为准；
// 返回 0 表示不封顶（callLimit=0 即「不限调用次数」时的自然结果，此时由时长上限收口）。
func nodeExecCap(nodeCount, maxIterations, callLimit, execLimit int) int {
	if execLimit > 0 {
		return execLimit
	}
	factor := 8
	if nodeCount > factor {
		factor = nodeCount
	}
	if maxIterations > 0 {
		return maxIterations * factor
	}
	return callLimit * factor
}

func (e *Engine) mustAbort(cancelCh chan struct{}, calls *int, startTime time.Time, callLimit int, timeLimitMs int64) string {
	select {
	case <-cancelCh:
		return loopdao.LoopStatusAborted
	default:
	}
	if callLimit > 0 && *calls >= callLimit {
		return loopdao.LoopStatusLimit
	}
	if timeLimitMs > 0 && time.Since(startTime) >= time.Duration(timeLimitMs)*time.Millisecond {
		return loopdao.LoopStatusLimit
	}
	return ""
}

// budgetNotice 剩余模型调用预算告知：模型不知道本轮还能调几次，只会被 mustAbort 在半途硬截断，
// 留下没有结论的上下文。接近上限时提前提示，让 agent 主动收尾（长任务下表现为「提前交付 +
// 列明未尽事项」而不是「limit 中断」）。分两档（用量达 75% / 90%），每档整轮只提示一次——
// tier 由调用方持有，重复注入既占上下文也会诱导模型反复重开收尾。callLimit<=0 表示不限调用，
// 此时无预算可言，恒返回空串。
func budgetNotice(callLimit, calls int, tier *int) string {
	if callLimit <= 0 || tier == nil {
		return ""
	}
	want := 0
	switch {
	case calls*100 >= callLimit*90:
		want = 2
	case calls*100 >= callLimit*75:
		want = 1
	}
	if want <= *tier {
		return ""
	}
	*tier = want
	remain := callLimit - calls
	if remain < 0 {
		remain = 0
	}
	if want == 2 {
		return fmt.Sprintf("【预算告警】本轮 agent loop 的模型调用仅剩 %d/%d 次，即将被强制中断。"+
			"请立即收敛：在本轮就给出可直接交付的最终答复（已完成的改动清单 + 未尽事项与阻塞点），不要再发起新的工具调用。",
			remain, callLimit)
	}
	return fmt.Sprintf("【预算提醒】本轮 agent loop 的模型调用已用去 %d/%d 次（剩 %d 次）。"+
		"请开始收尾：优先把手上的步骤做完，不要开启新的探索；若无法全部完成，准备输出已完成部分与剩余事项。",
		calls, callLimit, remain)
}

// indexRunCancel 把一次运行的取消通道登记进三张索引（runID / worker / key）。
//
// 为什么要从 RunLoop 里抽出来：临界区只有十行，却是**内联**的 `Lock() … Unlock()`。
// e.mu 同时被「停止」「插话」「列在飞运行」走查（本文件），所以登记途中任何一次 panic
// 都会让整张画布再也取消不掉 —— 不是这一轮失败，而是进程级 wedge。
// 单独成函数后解锁只能写成 defer，这个形状就没法被「顺手改回去」。
func (e *Engine) indexRunCancel(workerID, runID string, ch chan struct{}, key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cancel[runID] = ch
	wm := e.workerCancel[workerID]
	if wm == nil {
		wm = map[string]chan struct{}{}
		e.workerCancel[workerID] = wm
	}
	wm[runID] = ch
	if key != "" {
		km := e.keyCancel[key]
		if km == nil {
			km = map[string]chan struct{}{}
			e.keyCancel[key] = km
		}
		km[runID] = ch
	}
}

// unindexRunCancel 摘除一次运行的取消登记（与 indexRunCancel 成对）。
func (e *Engine) unindexRunCancel(workerID, runID, key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.cancel, runID)
	if wm := e.workerCancel[workerID]; wm != nil {
		delete(wm, runID)
		if len(wm) == 0 {
			delete(e.workerCancel, workerID)
		}
	}
	if km := e.keyCancel[key]; km != nil {
		delete(km, runID)
		if len(km) == 0 {
			delete(e.keyCancel, key)
		}
	}
}

// indexRunInterject / unindexRunInterject 插话索引的登记与摘除（同样只为把解锁写成 defer）。
// 摘除按「是不是我放进去的那个 runState」比对，避免误删同键上后到的 run。
func (e *Engine) indexRunInterject(key string, st *runState) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.inter[key] = st
}

func (e *Engine) unindexRunInterject(key string, st *runState) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inter[key] == st {
		delete(e.inter, key)
	}
}

// Cancel 中止正在运行的 loop（按 runID）。
func (e *Engine) Cancel(runID string) {
	e.mu.Lock()
	ch := e.cancel[runID]
	e.mu.Unlock()
	e.closeCancel(ch)
}

// CancelByWorker 中止某 worker 当前全部在飞 loop 运行（含画布手动 run）。
// 供「停止」按钮使用：对话区停止（stop-task）同时广播到该 worker 的画布运行，
// 使停止对后台 agentloop 立即生效。
func (e *Engine) CancelByWorker(workerID string) {
	e.mu.Lock()
	chans := collectChans(e.workerCancel[workerID])
	e.mu.Unlock()
	e.closeAll(chans)
}

// CancelByKey 中止某 (worker, session) 的在飞运行（键由 RunOptions.CancelKey 登记）。
//
// 与 CancelByWorker 的区别是**爆炸半径**：停一个会话不该顺手打掉同 worker 其他会话的
// 画布运行。键不存在（run 还没注册上、或已经收尾）时是空操作，因此调用方可以在
// 「取消标记已置位」之后反复调用它，等到 run 注册成功那一刻自然生效。
func (e *Engine) CancelByKey(key string) {
	if key == "" {
		return
	}
	e.mu.Lock()
	chans := collectChans(e.keyCancel[key])
	e.mu.Unlock()
	e.closeAll(chans)
}

// Interject 向某键（RunOptions.CancelKey，聊天主链路即 CancelKey(worker,session)）的在飞 run
// 投一句话，供「插话」使用：话在该 run 的**下一次模型生成**时随用户文本一起送出。
//
// 返回 false 表示这个键当前没有在飞 run（还没起来 / 已经收尾），调用方应回落成普通发送，
// 绝不能静默丢掉用户的话。真正的投递细节见 runState.pushExternal（外部信箱 vs 单所有者的
// pendingInject）。
func (e *Engine) Interject(key, text string) bool {
	if key == "" {
		return false
	}
	e.mu.Lock()
	st := e.inter[key]
	e.mu.Unlock()
	if st == nil {
		return false
	}
	return st.pushExternal(text)
}

func collectChans(m map[string]chan struct{}) []chan struct{} {
	out := make([]chan struct{}, 0, len(m))
	for _, ch := range m {
		out = append(out, ch)
	}
	return out
}

func (e *Engine) closeAll(chans []chan struct{}) {
	for _, ch := range chans {
		e.closeCancel(ch)
	}
}

// closeCancel 关闭取消通道，全进程只有这一处 close。
//
// 幂等性来自「先从索引上摘掉、再 close，两步同在 e.mu 里」：谁摘到谁关，摘不到说明这个
// 通道已被别的取消者关过（或 run 已收尾注销），直接返回。
// 反面教材（2026-09-21 panic 现场）：调用方拿到自己 make 的通道后也去 close，
// 与这里的 CancelByWorker 撞在一起 —— select{<-ch; default: close(ch)} 那类「先看再关」
// 在并发下同样会双关，只有把 close 收拢到一个持锁路径上才不会。
func (e *Engine) closeCancel(ch chan struct{}) {
	if ch == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.unindexCancelLocked(ch) {
		close(ch)
	}
}

// unindexCancelLocked 按通道身份从三个索引里摘除它，返回是否真的摘到过（= 是否该由我 close）。
// 必须在持有 e.mu 时调用。
func (e *Engine) unindexCancelLocked(ch chan struct{}) bool {
	taken := false
	for id, c := range e.cancel {
		if c == ch {
			delete(e.cancel, id)
			taken = true
		}
	}
	for wid, wm := range e.workerCancel {
		for id, c := range wm {
			if c == ch {
				delete(wm, id)
				taken = true
			}
		}
		if len(wm) == 0 {
			delete(e.workerCancel, wid)
		}
	}
	for key, km := range e.keyCancel {
		for id, c := range km {
			if c == ch {
				delete(km, id)
				taken = true
			}
		}
		if len(km) == 0 {
			delete(e.keyCancel, key)
		}
	}
	return taken
}
