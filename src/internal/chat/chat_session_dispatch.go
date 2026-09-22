// 调度层：单飞归属令牌、worker 调度槽与滞留队列、producing 窗口的有界等待。
//
// 从 chat_session_manager.go 拆出（同包，纯搬运）：这三样是一套「谁有资格跑、跑完怎么交还」的
// 账目，和会话轮次的生命周期（drain / 评审链 / 收口）分开读才看得清各自的不变量。

package chat

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// takeLeaseIfFree 单飞认领：本会话无人持有时发一枚归属令牌并返回它（非 0），已有人持有则返回 0。
// **必须在 ib.mu 临界区内调用**。调用方拿到非 0 后就有义务把它送进 dispatch 链，
// 或在任何提前退出的分支上 releaseLease 交还 —— 令牌悬空等于会话永久标忙。
func (m *ChatSessionManager) takeLeaseIfFree(ib *inbox) uint64 {
	if ib == nil || ib.lease != 0 {
		return 0
	}
	ib.lease = m.leaseSeq.Add(1)
	return ib.lease
}

// holdsLease 该令牌此刻是否仍是本会话的归属。
func (m *ChatSessionManager) holdsLease(ib *inbox, lease uint64) bool {
	if ib == nil || lease == 0 {
		return false
	}
	ib.mu.Lock()
	defer ib.mu.Unlock()
	return ib.lease == lease
}

// releaseLease 交还归属令牌：只有仍属于 lease 的持有者能交还（CAS 语义），返回是否交还成功。
// 这条限制正是原注释「此处不得复位（可能另有 drain 在跑）」想要而得不到的东西：
// 无主覆盖会把别人刚接手的在飞轮次抹成「空闲」，于是两个 drain 同跑一个会话。
func (m *ChatSessionManager) releaseLease(ib *inbox, lease uint64) bool {
	if ib == nil || lease == 0 {
		return false
	}
	ib.mu.Lock()
	defer ib.mu.Unlock()
	if ib.lease != lease {
		return false
	}
	ib.lease = 0
	return true
}

// starveJob 一个已登记、正在等待调度槽位的会话。lease 随任务一起排队：登记时它已经认领了
// 本会话的单飞归属，槽位到手后由接手的 drain 继续持有，不重新发号（否则同一次提交会出现两把钥匙）。
type starveJob struct {
	key       string
	workerID  string
	sessionID string
	lease     uint64
}

// dispatch 为 (worker,session) 起一个 drain；拿不到调度槽位时把会话登记进滞留队列，绝不阻塞调用方。
//
// 为什么这里绝不能阻塞：Submit 是在 POST /chat/stream 的**请求线程**里同步调本方法的，
// 原先的 `m.sem <- struct{}{}` 一旦池满就让该 HTTP 请求永久挂起——连 409 都回不去
// （QueueMaxPerSession 的检查在取槽之前，拦不住这种满），而默认任务预算是 48 小时，
// 池子随时可能长期是满的。更糟的是调用前已把 inbox 标成「有 drain 在跑」却没有任何 goroutine
// 认领它，后续提交全被挡成「已排队」，永不消费。
//
// 滞留期间归属令牌保持有效是**有主**的：归属就在本队列，槽位一空出来由 releaseSlot 直接
// 改交给它，不需要用户再发一条消息才醒（那等于把已落库的排队消息悄悄吞掉）。
func (m *ChatSessionManager) dispatch(key, workerID, sid string, lease uint64) {
	if !m.tryAcquire() {
		m.pushStarved(key, workerID, sid, lease)
		return
	}
	m.launchDrain(key, workerID, sid, lease)
}

// tryAcquire 非阻塞取一个调度槽位。
func (m *ChatSessionManager) tryAcquire() bool {
	select {
	case m.sem <- struct{}{}:
		return true
	default:
		return false
	}
}

// launchDrain 在已持有一个调度槽位的前提下启动 drain goroutine；槽位由本 goroutine 收尾时交还或改接。
func (m *ChatSessionManager) launchDrain(key, workerID, sid string, lease uint64) {
	// wg.Add 必须在调用方的 wg.Done 之前（滞留队列改接路径上计数器不得瞬时归零，
	// 否则 Shutdown 的 wg.Wait 会提前返回，且撞上 WaitGroup「归零后复用」的误用条件）。
	m.wg.Add(1)
	go func() {
		defer func() {
			m.releaseSlot()
			m.wg.Done()
		}()
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Error("drain panic worker=" + workerID + " session=" + sid + ": " + fmt.Sprintf("%v", r))
					// panic 一路逃到这里时 postDrain 的收尾没走到：归属令牌必须由本处交还，
					// 否则该会话从此刻起到重启前再也不会消费（与它刚刚修掉的那个 wedge 同形）。
					m.releaseLease(m.getInbox(key), lease)
				}
			}()
			m.drain(key, workerID, sid, lease)
		}()
	}()
}

// releaseSlot 交还调度槽位：滞留队列非空时把这一格**直接改交**给队首会话（先接手再放开，避免空档被
// 新提交截走），否则真正释放。返回 true 表示槽位已移交给接手 drain（由接手方负责释放）。
func (m *ChatSessionManager) releaseSlot() bool {
	m.starveMu.Lock()
	for len(m.starveQueue) > 0 {
		job := m.starveQueue[0]
		m.starveQueue = m.starveQueue[1:]
		delete(m.starveSeen, job.key)
		// 不因为「此刻 pending 可能已被别的路径消费光」而跳过：空跑一次的 drain 会正常走
		// postDrain 复位归属；在这里丢弃任务则要额外负责复位那个令牌，反而更容易漏。
		m.starveMu.Unlock()
		m.launchDrain(job.key, job.workerID, job.sessionID, job.lease)
		return true
	}
	m.starveMu.Unlock()
	<-m.sem
	return false
}

// pushStarved 把会话登记进滞留队列（按 key 去重：同一会话至多一个待起 drain）。
func (m *ChatSessionManager) pushStarved(key, workerID, sid string, lease uint64) {
	m.starveMu.Lock()
	if !m.starveSeen[key] {
		m.starveSeen[key] = true
		m.starveQueue = append(m.starveQueue, starveJob{key: key, workerID: workerID, sessionID: sid, lease: lease})
	}
	m.starveMu.Unlock()
}

// starvedCount 滞留队列长度（测试与关闭日志用）。
func (m *ChatSessionManager) starvedCount() int {
	m.starveMu.Lock()
	defer m.starveMu.Unlock()
	return len(m.starveQueue)
}

// windowWaitBudget 等待「被别人占着的 producing 窗口」放开的预算。窗口关闭是事件驱动的
// （见 SessionOutputBus.ProducingIdle），所以等待本身不耗 CPU，只是这期间本 drain 占着一个调度槽。
// 30 分钟的取法：唯一的合法外部持有者是同步 POST /chat（runSyncChat 在自己的 defer 里关窗），
// 它的时长上界就是一次模型任务；预算内等不到窗口，说明窗口是**漏下来的**（例如收尾 panic），
// 此时宁可放弃这次调度、把归属交还（下一条提交即可唤醒），也不要留下一个无人认领的「永久忙」。
// 声明成 var 只为测试可临时调小；生产不改。
var windowWaitBudget = 30 * time.Minute

// openProducingWindow 为本次 drain 打开 producing 窗口；窗口正被他人占用时在「窗口关闭」事件上
// 有界重试，绝不带着无人认领的归属令牌直接返回。
//
// 这里原本是 wedge 的正源：`if !StartProducing { return }` 一句把调用方（Submit / ContinueTask /
// ResumeAll）打上的 dispatching 留成了 true，而唯一的复位点在 postDrain 里 —— 那是别人那一轮的收尾。
// 于是该会话到重启前再也不消费：Submit、ContinueTask、ResumeAll 全都判「已有 drain 在跑」。
// 更糟的是它**必然**发生一次：评审链过去在 flush/EndProducing **之前**就复位了标志，
// 那个空档里的任何一条新提交都会撞上这里（见 runReviewChain 的收口顺序）。
func (m *ChatSessionManager) openProducingWindow(key, workerID, sid string, lease uint64) bool {
	deadline := time.Now().Add(windowWaitBudget)
	for {
		if m.bus.StartProducing(workerID, sid) {
			return true
		}
		if !m.holdsLease(m.getInbox(key), lease) {
			return false // 归属已不在手上（他人已接手），本 drain 无权再等也无权复位
		}
		idle := m.bus.ProducingIdle(workerID, sid) // 先取信号再判超时：见方法注释的时序约定
		if idle == nil {
			// 上面 StartProducing 失败、到这里却已无窗口：持有者正好在这两步之间收手了。
			// 此时 select 等的是 nil 通道（永远不就绪），只能靠 time.After 醒，等于白睡满预算 ——
			// 直接重试，下一轮 StartProducing 就能开成。
			continue
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			log.Warn("drain 等待生产窗口超时，交还归属由下次提交唤醒 worker=" + workerID + " session=" + sid +
				" budget=" + windowWaitBudget.String())
			m.releaseLease(m.getInbox(key), lease)
			return false
		}
		select {
		case <-idle:
		case <-m.quit: // 优雅关闭：不再占着调度槽等一个可能永不关窗的持有者
			m.releaseLease(m.getInbox(key), lease)
			return false
		case <-time.After(remaining):
		}
	}
}

// shutdownWaitBudget 优雅关闭等待在飞工作的总预算。
//
// 为什么是「有预算」而不是「等到完」：默认参数允许几十小时的长任务（6a40b00），而无期限的
// wg.Wait() 意味着一次 wedge 或一条吊在模型上的长任务就能让 Ctrl-C 杀不掉进程。
// 超时不是丢消息：任务持久化在任务表里，下次启动由 ResumeAll 续跑（与滞留队列同一条口径）。
// 声明成 var 只为测试可临时调小；生产不改。
var shutdownWaitBudget = 2 * time.Minute

// strandedSessions 列出仍被某轮 drain 持有归属令牌的会话（key 形如 worker/session）。
// 只在关闭超时的日志里用：没有它，「超时了」是一条无法行动的告警 —— 不知道卡在哪个会话。
func (m *ChatSessionManager) strandedSessions() []string {
	var out []string
	m.inboxes.Range(func(k, v any) bool {
		ib, _ := v.(*inbox)
		if ib == nil {
			return true
		}
		ib.mu.Lock()
		lease := ib.lease
		ib.mu.Unlock()
		if lease != 0 {
			key, _ := k.(string)
			out = append(out, strings.ReplaceAll(key, "\x00", "/"))
		}
		return true
	})
	sort.Strings(out)
	return out
}
