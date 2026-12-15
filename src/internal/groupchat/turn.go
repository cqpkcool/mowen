package groupchat

// memberTurn：一个成员的一次发言（DS-Bot memberTurn / roomTurn 的 Go 版）。
//
// worker 独立性落点：调 Runner.RunForWorker(workerID, prompt, sessionOf(...), opts)——
//   - 画布、模型、工具集、工作目录都还是那个 worker 自己的（引擎按 workerID 取）；
//   - 会话 ID 是 gc-<groupID>-<workerID>，与私聊、别的群完全隔离；
//   - 群层只把「群上下文」拼进 prompt，不改 worker 的任何一行配置。
//
// 流程：拼 roomPrompt → 跑轮 → 收尾帖进账本 → 回复里的 @ 接力叫人 → batch 收回。

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

const (
	roomCalls = "在群里用 @名字 叫成员回答，@all / @所有人 叫全员（只有管理员能叫全员）。" +
		"被点名或被要求回答时必须给出你的回答；只有确实无从回应时才回复 [PASS]。"
	roomReply = "请直接以你的身份回答上面这条消息（会用你的名字发到群里）。保持简短、说人话。"
	adminNote = "你是群管理员：不带 @ 的普通消息默认只发给你；由你判断何时 @ 其他成员一起做，" +
		"他们做完会把结果发回群里。"
)

// roomPrompt 拼给某个成员的本轮提示词（DS-Bot groups.js:460 roomPrompt 的 Go 版）。
func (e *Engine) roomPrompt(g *Group, r *Round, s *Slot) string {
	name := e.resolverName
	parts := []string{}

	// 成员名单：用户 + 其他成员 + 你；管理员标注。
	peers := []string{}
	for _, id := range g.Members {
		if id == s.WorkerID {
			continue
		}
		label := name(id)
		if g.IsAdmin(id) {
			label += " (admin)"
		}
		peers = append(peers, label)
	}
	members := "Members: the user"
	if len(peers) > 0 {
		members += ", " + strings.Join(peers, ", ")
	}
	members += " and you"
	if g.IsAdmin(s.WorkerID) {
		members += " (admin)"
	}
	members += ". " + roomCalls
	parts = append(parts, members)

	if strings.TrimSpace(g.Notice) != "" {
		parts = append(parts, "Group notice (shared instructions for every member):\n"+g.Notice)
	}
	if g.IsAdmin(s.WorkerID) {
		parts = append(parts, adminNote)
	}

	// 读账本：本轮开始后的新行（DS-Bot unseenLines）；首次发言回看EarlierMax行。
	since := g.Seen[s.WorkerID]
	if since == 0 && g.Seq > EarlierMax {
		since = g.Seq - EarlierMax
	}
	lines, err := e.Store.LinesSince(g.ID, since, DeltaMax)
	if err == nil && len(lines) > 0 {
		cur := []string{}
		for _, l := range lines {
			if l.Seq < r.StartSeq {
				continue
			}
			cur = append(cur, transcriptLine(l))
		}
		if len(cur) == 0 {
			// 没读到本轮新行（同一 worker 二次被叫），给一句占位，免得模型空输入。
			cur = append(cur, transcriptLine(lines[len(lines)-1]))
		}
		parts = append(parts, "This round so far (oldest first):\n"+strings.Join(cur, "\n"))
	}

	// 位置提示：大家轮流 vs 一批同时开工。
	if s.Ordered {
		order := []string{}
		idx := 0
		for _, other := range r.Slots {
			if other.Ordered {
				order = append(order, other.Name)
				if other.WorkerID == s.WorkerID {
					idx++
				}
			}
		}
		parts = append(parts, fmt.Sprintf("Members answer this message one at a time: %s. "+
			"You are number %d of %d.", strings.Join(order, " → "), idx, len(order)))
	} else if s.Batch != "" {
		together := []string{}
		for _, other := range r.Slots {
			if other.Batch == s.Batch && other.WorkerID != s.WorkerID {
				together = append(together, other.Name)
			}
		}
		if len(together) > 0 {
			parts = append(parts, "Called together with you: "+strings.Join(together, ", ")+
				". You answer at the same time and do not see each other's replies until they post.")
		}
	}
	parts = append(parts, roomReply)
	return strings.Join(parts, "\n\n")
}

// runMemberTurn 跑一次成员回合（在独立 goroutine 里执行）。
func (e *Engine) runMemberTurn(g *Group, r *Round, s *Slot) {
	defer func() {
		if rec := recover(); rec != nil {
			e.logf("成员回合 panic group=%s worker=%s: %v", g.ID, s.WorkerID, rec)
			s.Status = SlotFailed
			_, _ = e.say(g, s.Name, s.WorkerID, LineKindFailed, fmt.Sprint(rec), "")
			e.publishSlots(g.ID, r)
		}
	}()

	prompt := e.roomPrompt(g, r, s)
	s.Status = SlotSpeaking
	e.publishSlots(g.ID, r)

	// 取消通道：停群时由 stopRound 关掉（closeOnce 保证只关一次）。
	cancelCh := make(chan struct{})
	go func() {
		select {
		case <-r.abort:
			close(cancelCh)
		case <-cancelCh:
		}
	}()
	opts := loopsvc.RunOptions{CancelCh: cancelCh, CancelKey: "gc-" + r.ID + "-" + s.WorkerID}
	run, err := e.Runner.RunForWorker(s.WorkerID, prompt, sessionOf(g.ID, s.WorkerID), opts)

	// 判定回复文本：优先 run.LastOutput（画布最终产出），失败则把错误写进账本。
	if err != nil {
		s.Status = SlotFailed
		_, _ = e.say(g, s.Name, s.WorkerID, LineKindFailed, "调用失败: "+err.Error(), "")
		e.logf("成员回合失败 group=%s worker=%s: %v", g.ID, s.WorkerID, err)
		e.publishSlots(g.ID, r)
		return
	}
	// 关键：RunForWorker 同步路径即使模型失败也返回 err==nil——失败只体现在 run.Status
	// （对齐主链路 RunChat：它靠 run.Status != done 判定）。群聊不能只看 err，
	// 否则模型连不上/超限/被中止全被当成「成员沉默」写成 pass，表现为「群聊全静默 PASS」。
	// 只有明确是非正常终态才算失败；空串（测试桩 / 未落终态的兼容数据）按 done 处理，
	// 避免把正常产出误杀成 failed。
	if run != nil && isBadRunStatus(run.Status) {
		// 用户主动停群：CancelCh 已被关，按离场处理，不写失败噪音帖。
		if run.Status == loopdao.LoopStatusAborted && isClosed(cancelCh) {
			s.Status = SlotLeft
			e.publishSlots(g.ID, r)
			return
		}
		s.Status = SlotFailed
		reason := strings.TrimSpace(run.ErrorMsg)
		if reason == "" {
			reason = "本轮运行未正常完成（status=" + run.Status + "）"
		}
		_, _ = e.say(g, s.Name, s.WorkerID, LineKindFailed, "调用未完成："+reason, "")
		e.logf("成员回合未正常完成 group=%s worker=%s status=%s: %s", g.ID, s.WorkerID, run.Status, reason)
		e.publishSlots(g.ID, r)
		return
	}

	text := ""
	if run != nil {
		text = strings.TrimSpace(run.LastOutput)
	}
	if text == "" {
		s.Status = SlotPassed
		_, _ = e.say(g, s.Name, s.WorkerID, LineKindPass, "", "")
		e.publishSlots(g.ID, r)
		return
	}

	// [PASS]：成员主动沉默。只认整条就是 [PASS]（可有常见尾标点），
	// 不再用 HasPrefix——避免把「[PASS]，不过我补充一句……」这类正常回复整条吞掉。
	if isPassReply(text) {
		s.Status = SlotPassed
		_, _ = e.say(g, s.Name, s.WorkerID, LineKindPass, "", "")
		e.publishSlots(g.ID, r)
		return
	}

	// 收尾帖进账本。
	s.Status = SlotPosted
	line, sayErr := e.say(g, s.Name, s.WorkerID, LineKindMember, text, "")
	if sayErr != nil {
		e.logf("写账本失败 group=%s worker=%s: %v", g.ID, s.WorkerID, sayErr)
	}
	// 记账本后更新该成员 seen（自己发的行不算「未读」）。
	if g.Seen == nil {
		g.Seen = map[string]int64{}
	}
	if line != nil {
		g.Seen[s.WorkerID] = line.Seq
		_ = e.Store.UpdateGroup(g)
	}
	e.publishSlots(g.ID, r)

	// 回复里的 @ 立刻叫人（DS-Bot callPost / callFrom）：不写回群配置，只在内存里补槽位。
	ids, all := MentionsIn(text, e.memberAt(g))
	picked := []*Slot{}
	if all && g.IsAdmin(s.WorkerID) {
		for _, id := range g.Members {
			if id != s.WorkerID && e.resolverExists(id) {
				picked = append(picked, &Slot{WorkerID: id, Name: e.resolverName(id), By: s.WorkerID})
			}
		}
	} else {
		for _, id := range ids {
			if id != s.WorkerID && g.HasMember(id) && e.resolverExists(id) {
				picked = append(picked, &Slot{WorkerID: id, Name: e.resolverName(id), By: s.WorkerID,
					Note: s.Name + " mentioned you"})
			}
		}
	}
	if len(picked) > 0 {
		e.callIn(g, r, &Call{Speakers: picked, Ordered: false})
	}

	// batch 收回：一批人全部落地后统一标记（DS-Bot leaveBatch / wakeOf）。
	if s.Batch != "" {
		e.leaveBatch(g, r, s, text)
	}

	// 空转守卫：连续 N 轮「只说话不动手」的接力暂停（这里按成员回复长度粗判）。
	e.noteIdle(g, text)

	// 让调度循环重新评估（有新槽位或状态变了）。
	e.nudge(r)
}

// noteIdle 空转守卫的轻量版：纯客套短句不推进讨论，累积到上限就暂停群，等用户发言解封。
func (e *Engine) noteIdle(g *Group, text string) {
	t := strings.TrimSpace(text)
	if t == "" || len([]rune(t)) > 40 {
		g.IdleRelays = 0
	} else {
		g.IdleRelays++
	}
	if g.IdleRelays >= IdleRelayLimit {
		g.IdlePaused = true
	}
	_ = e.Store.UpdateGroup(g)
}

// leaveBatch 把一个成员从批次里摘掉；整批完成后删掉批次行。
func (e *Engine) leaveBatch(g *Group, r *Round, s *Slot, text string) {
	b, ok := r.Batches[s.Batch]
	if !ok {
		return
	}
	r.muBatch.Lock()
	defer r.muBatch.Unlock()
	left := []string{}
	for _, id := range b.Pending {
		if id != s.WorkerID {
			left = append(left, id)
		}
	}
	b.Pending = left
	b.Done = append(b.Done, s.WorkerID)
	b.Results = append(b.Results, text)
	_ = e.Store.SaveBatch(b)
	if len(b.Pending) == 0 {
		_ = e.Store.DeleteBatch(b.Key)
		delete(r.Batches, b.Key)
	}
}

// isBadRunStatus 判断 run 终态是否属于「没跑完」。只列明确的失败/中止/超限态；
// done 与空串（测试桩、未写终态的兼容数据）都不算失败。
func isBadRunStatus(status string) bool {
	switch status {
	case loopdao.LoopStatusError, loopdao.LoopStatusAborted, loopdao.LoopStatusLimit, loopdao.LoopStatusRunning:
		return true
	default:
		return false
	}
}

// isClosed 非阻塞判断取消通道是否已关（nil 视为未关）。停群时 runMemberTurn 起的
// 转发 goroutine 会 close(cancelCh)，据此把 aborted 区分成「用户停群」而非「运行出错」。
func isClosed(ch chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// isPassReply 判断一条回复是否为「主动沉默」。只认整条就是 [PASS]（大小写不敏感，
// 允许中英文常见尾标点/空白），避免 HasPrefix 把「[PASS] 顺便说一句…」误吞成沉默。
func isPassReply(text string) bool {
	t := strings.TrimSpace(text)
	t = strings.TrimRight(t, "。.,，!！~ ～")
	return strings.EqualFold(strings.TrimSpace(t), "[PASS]")
}

// common.IDOf 只用来造批次 key；这里包一层，避免调用点散落。
var _ = common.IDOf
