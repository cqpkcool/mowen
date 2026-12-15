package groupchat

// openingCall / callIn：DS-Bot 的「谁该回答这一条」规则，1:1 移植 groups.js:1640。
//
// 规则顺序（决定成本与讨论质量，不能调换）：
//   @点名（非 @all）→ 只叫被点的人，并行；
//   @all（仅管理员有权）→ 叫全员，并行；
//   everyone 模式 → 全员轮流，管理员先，ordered=true（一个说完下一个才说）；
//   admin 模式 → 普通消息只发管理员，由管理员用 @ 叫人（默认，省钱）。
//   [PASS] 的沉默、done/late/progress 等状态帖见 openingCall 的分支。

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
)

// Call 是一次点名的结果。
type Call struct {
	Speakers []*Slot
	Ordered  bool
}

// CallFrom 在成员回复里解析 @：被叫到的人立刻开工，不等说话人收尾。
type CallFrom struct {
	By     string // 发言成员 workerID
	Text   string
	Status string // done / progress / late / member / quiet / ""（普通）
}

// openingCall 选发言人（DS-Bot groups.js:1640 openingCall 的 Go 版）。
func openingCall(g *Group, line *Line, resolver WorkerResolver) *Call {
	name := func(id string) string {
		if resolver != nil {
			return resolver.WorkerName(id)
		}
		return id
	}
	exists := func(id string) bool {
		if resolver != nil {
			return resolver.WorkerExists(id)
		}
		return true
	}
	everyone := []string{}
	for _, id := range g.Members {
		if exists(id) {
			everyone = append(everyone, id)
		}
	}
	members := []string{}
	for _, id := range everyone {
		if id != line.WorkerID {
			members = append(members, id)
		}
	}
	admin := ""
	if g.AdminID != "" && g.IsAdmin(g.AdminID) {
		for _, id := range members {
			if id == g.AdminID {
				admin = id
				break
			}
		}
	}
	at := func(ids []string, ordered bool) *Call {
		slots := []*Slot{}
		for _, id := range ids {
			note := ""
			if line.WorkerID != "" {
				note = name(line.WorkerID) + " mentioned you"
			}
			slots = append(slots, &Slot{WorkerID: id, Name: name(id), By: line.WorkerID, Note: note})
		}
		return &Call{Speakers: slots, Ordered: ordered}
	}

	// 状态帖：done = 干活结束，只回报问话人；progress = 只回报被 @ 的人。
	text := strings.TrimSpace(line.Text)
	mas := []memberAt{}
	for _, id := range everyone {
		mas = append(mas, memberAt{ID: id, Name: name(id)})
	}
	ids, all := MentionsIn(line.Text, mas)
	// 成员写的 @all 不算叫全员（DS-Bot callFrom 的闸门）：只有管理员和用户能 @all。
	// 非管理员成员的 @all 降级成「普通消息」，交给下面的 admin 模式只叫管理员。
	if all && line.WorkerID != "" && !g.IsAdmin(line.WorkerID) {
		all = false
	}
	found := []string{}
	for _, id := range ids {
		if id != line.WorkerID && g.HasMember(id) {
			found = append(found, id)
		}
	}

	if strings.HasPrefix(text, "[DONE]") {
		return at(found, false)
	}
	if len(found) > 0 && !all {
		return at(found, false) // @ 点名：并行
	}
	if all && line.WorkerID != "" && g.IsAdmin(line.WorkerID) {
		// 只有管理员能 @all，成员写的 @all 无效（防互相叫起一大片）。
		return at(members, false)
	}
	if !all && g.Mode == ModeAdmin && admin != "" {
		return at([]string{admin}, false)
	}
	// everyone 模式 / 无管理员的群：全员轮流，管理员排第一。
	speakers := []string{}
	if admin != "" {
		speakers = append(speakers, admin)
	}
	for _, id := range members {
		if id != admin {
			speakers = append(speakers, id)
		}
	}
	return at(speakers, len(speakers) > 1)
}

// callIn 把 call 的发言人造进轮次槽位；同一 worker 在本轮已有非终态槽位时不重复造。
func (e *Engine) callIn(g *Group, r *Round, call *Call) {
	if call == nil || len(call.Speakers) == 0 {
		return
	}
	batchKey := ""
	if !call.Ordered && len(call.Speakers) > 1 {
		batchKey = r.ID + "-b" + common.IDOf("")
		b := &Batch{Key: batchKey, GroupID: g.ID, By: call.Speakers[0].By,
			Pending: []string{}, Done: []string{}, Results: []string{}, Created: nowMs()}
		for _, s := range call.Speakers {
			b.Pending = append(b.Pending, s.WorkerID)
		}
		r.Batches[batchKey] = b
		_ = e.Store.SaveBatch(b)
	}
	for _, s := range call.Speakers {
		if !e.resolverExists(s.WorkerID) || !g.HasMember(s.WorkerID) {
			continue
		}
		if e.hasLiveSlot(r, s.WorkerID) {
			continue
		}
		s.Status = SlotWaiting
		s.Ordered = call.Ordered
		s.Batch = batchKey
		r.Slots = append(r.Slots, s)
	}
	e.publishSlots(g.ID, r)
}

// hasLiveSlot 该 worker 在本轮是否已有未终结的槽位（避免重复发言）。
func (e *Engine) hasLiveSlot(r *Round, workerID string) bool {
	for _, s := range r.Slots {
		if s.WorkerID == workerID && isLive(s.Status) {
			return true
		}
	}
	return false
}

func isLive(status string) bool {
	switch status {
	case SlotPosted, SlotPassed, SlotMissed, SlotFailed, SlotLeft:
		return false
	default:
		return true
	}
}

func (e *Engine) publishSlots(groupID string, r *Round) {
	if e.Hub == nil {
		return
	}
	// 拷贝一份，避免把内部切片暴露给并发的 SSE goroutine。
	cp := make([]*Slot, len(r.Slots))
	copy(cp, r.Slots)
	e.Hub.RoundState(groupID, r.ID, cp)
}
