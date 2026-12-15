package groupchat

// 群聊适配层：把 groupchat.Engine 需要的三个外部能力用项目现成的东西接上——
//   - resolver：worker DAO（成员名字与存活判断），群层不依赖 DAO 实现；
//   - hub：common.WebEventBus，复用「更多」菜单那条状态流 SSE，不另开连接、不改架构；
//   - runner：loop.Engine.RunForWorker 直接满足 Runner 接口，无需适配。
//
// 这样群里每个成员的发言仍走它自己的 agent loop 画布，群层只是编排。

import (
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// DAOResolver 用 worker DAO 实现 WorkerResolver。
type DAOResolver struct {
	Workers daosvc.IWorkersDao
}

// WorkerName 取成员名（读穿缓存由 DAO/handler 侧负责）；不存在返回 id 本身。
func (r *DAOResolver) WorkerName(id string) string {
	if r == nil || r.Workers == nil {
		return id
	}
	w, err := r.Workers.FindByID(id)
	if err != nil || w == nil {
		return id
	}
	return w.Name
}

// WorkerExists 判断 worker 还在不在。
func (r *DAOResolver) WorkerExists(id string) bool {
	if r == nil || r.Workers == nil {
		return true // 降级：没装配 DAO 时不拦人
	}
	w, err := r.Workers.FindByID(id)
	return err == nil && w != nil
}

// BusHub 把群消息广播到状态流事件总线，前端收到 group_chat 事件后重拉账本。
type BusHub struct {
	Events *common.WebEventBus
}

// Broadcast 推一条账本行：payload = {groupId, line}。
func (h *BusHub) Broadcast(groupID string, line *Line) {
	if h == nil || h.Events == nil || line == nil {
		return
	}
	p := jsonx.NewObject().Put("groupId", groupID).Put("line", line.ToJSON())
	h.Events.Publish(common.WebEvent{Type: common.EventGroupChat, Payload: p})
}

// RoundState 推轮次状态：payload = {groupId, roundId, slots[]}。
func (h *BusHub) RoundState(groupID, roundID string, slots []*Slot) {
	if h == nil || h.Events == nil {
		return
	}
	arr := jsonx.NewArray()
	for _, s := range slots {
		arr.Add(jsonx.NewObject().
			Put("workerId", s.WorkerID).Put("name", s.Name).
			Put("status", s.Status).Put("ordered", s.Ordered).Put("note", s.Note))
	}
	p := jsonx.NewObject().Put("groupId", groupID).Put("roundId", roundID).Put("slots", arr)
	h.Events.Publish(common.WebEvent{Type: common.EventGroupChat, Payload: p})
}
