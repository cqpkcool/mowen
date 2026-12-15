package groupchat

// runRound：DS-Bot groups.js:1046 的 runRound 事件循环 Go 版。
//
// 一个群同时只跑一轮。循环做三件事：
//   1. 扫所有 waiting 槽位，startable() 的交给他们并发/按序开工；
//   2. 没有任何 active 槽位、也没有等待的槽位 → 收尾（写 round 行、清轮）；
//   3. 其余时间阻塞在 nudge 上，由新消息/成员发帖/停止来唤醒。
//
// ordered 槽位必须等它前面所有 ordered 槽位 posted/passed/missed 才能开（严格轮流）；
// 非 ordered 槽位（@点名）立即开（并发）。超时与停群都靠 r.abort / ctx 取消。

import (
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// startable 判断一个槽位此刻能不能开（DS-Bot groups.js:885 startable）。
func startable(r *Round, s *Slot, now int64) bool {
	if s.Status != SlotWaiting {
		return false
	}
	if !s.Ordered {
		return true
	}
	// 顺序发言：前面还有未完成（且未超时）的 ordered 槽位 → 等。
	for _, other := range r.Slots {
		if other == s || !other.Ordered {
			continue
		}
		switch other.Status {
		case SlotPosted, SlotPassed, SlotMissed, SlotFailed, SlotLeft, SlotWorking:
			continue
		case SlotSpeaking:
			if now-other.Started < ReplyTimeoutMS {
				return false
			}
			other.Status = SlotMissed // 4 分钟无动静记 missed，放行后面的人
		}
	}
	return true
}

func (e *Engine) runRound(g *Group, r *Round) {
	defer func() { close(r.done) }()
	start := nowMs()

	for {
		select {
		case <-r.abort:
			e.finishRound(g, r, "stopped")
			return
		default:
		}

		now := nowMs()
		// 超时保护：整轮超过 2×回复超时还没结束，强制收尾，避免 goroutine 泄漏。
		if now-start > int64(ReplyTimeoutMS)*2 {
			e.logf("群轮次超时强收 group=%s round=%s", g.ID, r.ID)
			e.finishRound(g, r, "failed")
			return
		}

		// 扫一遍，能开的开。用锁快照一份槽位，避免与成员回合里 callIn 追加并发写 slice。
		r.muSlots.Lock()
		snapshot := append([]*Slot(nil), r.Slots...)
		r.muSlots.Unlock()
		for _, s := range snapshot {
			if !startable(r, s, now) {
				continue
			}
			s.Status = SlotSpeaking
			s.Started = now
			r.wg.Add(1)
			go func(slot *Slot) {
				defer r.wg.Done()
				e.runMemberTurn(g, r, slot)
			}(s)
		}
		e.publishSlots(g.ID, r)

		// 判断能不能收尾：没有 waiting / speaking 的槽位，且没有在飞的成员回合。
		if !hasPendingSlot(r) {
			r.wg.Wait()
			e.finishRound(g, r, "")
			return
		}

		// 等新事件：nudge、abort、或 1 秒心跳（兜底检查超时/遗漏唤醒）。
		select {
		case <-r.nudge:
		case <-r.abort:
			e.finishRound(g, r, "stopped")
			return
		case <-time.After(1 * time.Second):
		}
	}
}

// hasPendingSlot 是否还有需要等结果的槽位（waiting / speaking）。
func hasPendingSlot(r *Round) bool {
	for _, s := range r.Slots {
		if s.Status == SlotWaiting || s.Status == SlotSpeaking {
			return true
		}
	}
	return false
}

// finishRound 收尾：写一条 round 行（把本轮 seq 范围钉住），清理 active 轮。
func (e *Engine) finishRound(g *Group, r *Round, kind string) {
	// 把还在 speaking 的槽位标 missed（停群/超时路径）。
	for _, s := range r.Slots {
		if s.Status == SlotSpeaking || s.Status == SlotWaiting {
			if kind == "stopped" {
				s.Status = SlotLeft
			} else {
				s.Status = SlotMissed
			}
		}
	}
	e.publishSlots(g.ID, r)
	if kind != "" {
		_, _ = e.say(g, "系统", "", kind, "", "")
	}
	e.mu.Lock()
	if e.rounds[g.ID] == r {
		delete(e.rounds, g.ID)
	}
	e.mu.Unlock()
}

// StopRound 停掉某群当前轮（DS-Bot stopRoomWork 的 Go 版）。
// 只影响这一群这一轮，不动私聊、不动别的群。
func (e *Engine) StopRound(groupID string) bool {
	e.mu.Lock()
	r := e.rounds[groupID]
	e.mu.Unlock()
	if r == nil {
		return false
	}
	select {
	case <-r.abort:
		return true // 已停
	default:
		close(r.abort)
		return true
	}
}

// StopAll 进程退出时停掉所有群轮（best-effort）。
func (e *Engine) StopAll() {
	e.mu.Lock()
	rounds := make([]*Round, 0, len(e.rounds))
	for _, r := range e.rounds {
		rounds = append(rounds, r)
	}
	e.mu.Unlock()
	for _, r := range rounds {
		select {
		case <-r.abort:
		default:
			close(r.abort)
		}
	}
}

// Status 回包：某群当前轮的状态（给前端画「谁在想」）。
func (e *Engine) Status(groupID string) (string, []*Slot) {
	r := e.activeRound(groupID)
	if r == nil {
		return "", nil
	}
	return r.ID, r.Slots
}

var _ = common.IDOf
