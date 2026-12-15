package groupchat

// 群轮次调度器：DS-Bot groups.js 的 Go 版核心，完整复刻其编排语义而不碰 mowen-go-v 架构。
//
// 一条消息进群的全部流程：
//   1. Post()          —— 把用户/成员消息写进账本（say），开一轮或并进当前轮；
//   2. openingCall()   —— 决定本轮谁发言：@点名 / 管理员模式 / 全员轮流；
//   3. runRound()      —— 事件循环：能发言的槽位并发启动，ordered 槽位按序；
//   4. memberTurn()    —— 每个成员一次发言：拼 roomPrompt → RunForWorker（独立 sessionID）
//                         → 收尾帖进账本 → 回复里的 @ 继续叫人（接力）；
//   5. 空转守卫 / 超时 / batch barrier / 停群。
//
// 一个群同时只跑一轮：rt.rounds[groupID] 是唯一活跃轮，新消息 joinRound 并进去。
// 每个成员的产出独立：RunForWorker 用 sessionOf(groupID, workerID) 做会话 ID，
// 因此上下文/记忆/工作目录都还是那个 worker 自己的，群层只做编排。

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// WorkerResolver 把 workerID 解析成展示信息（name + 是否还活着），由 handler 注入。
// 群层不直接依赖 worker DAO 的实现，便于 nil 装配降级与单测。
type WorkerResolver interface {
	WorkerName(id string) string
	WorkerExists(id string) bool
}

// Runner 是「让某 worker 针对一段文本跑一轮 agent loop」的抽象。
// 生产实现是 (*loopsvc.Engine).RunForWorker；单测可注入假对象。
type Runner interface {
	RunForWorker(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error)
}

// Hub 把一轮里发生的事推给前端（SSE / 事件总线二选一由 handler 决定）。
type Hub interface {
	// Broadcast 把一条账本行推给订阅这个群的前端。
	Broadcast(groupID string, line *Line)
	// RoundState 推本轮状态（谁的槽位在什么态），前端据此画「正在思考」。
	RoundState(groupID string, roundID string, slots []*Slot)
}

// Engine 群聊运行时：持有所有群的活跃轮与依赖。
type Engine struct {
	Store    *Store
	Resolver WorkerResolver
	Runner   Runner
	Hub      Hub
	Log      *common.Log

	mu     sync.Mutex
	rounds map[string]*Round // groupID → 当前活跃轮（可能已 closed，等收尾删）
}

// NewEngine 构造。
func NewEngine(store *Store, resolver WorkerResolver, runner Runner, hub Hub) *Engine {
	return &Engine{
		Store: store, Resolver: resolver, Runner: runner, Hub: hub,
		Log: common.LogOf("GroupChat"), rounds: map[string]*Round{},
	}
}

func (e *Engine) logf(format string, args ...any) {
	if e != nil && e.Log != nil {
		e.Log.Infof(format, args...)
	}
}

// say 是账本的唯一写入口（DS-Bot say()）：写库 + 尽量更新成员 seen + 推前端。
// 写失败时返回 error，调用方据此决定是否中止本轮。
func (e *Engine) say(g *Group, who, workerID, kind, text, extra string) (*Line, error) {
	line, err := e.Store.AppendLine(&Line{
		GroupID: g.ID, Who: who, WorkerID: workerID, Kind: kind, Text: text, Extra: extra,
	})
	if err != nil {
		return nil, err
	}
	g.Seq = line.Seq
	if e.Hub != nil {
		e.Hub.Broadcast(g.ID, line)
	}
	return line, nil
}

// SaySystem 写一条系统公告到账本（建群问候、停群等），不触发轮次。
func (e *Engine) SaySystem(g *Group, text string) (*Line, error) {
	return e.say(g, "系统", "", LineKindNotice, text, "")
}

// Post 用户向群发一条消息。返回 (line, started)。
// started=true 表示开了新一轮；false 表示并进正在跑的轮（round 不为 nil）。
func (e *Engine) Post(groupID, text string) (*Line, *Round, error) {
	g, err := e.Store.GetGroup(groupID)
	if err != nil {
		return nil, nil, err
	}
	if g == nil {
		return nil, nil, common.ErrNotFound("群不存在: " + groupID)
	}
	if g.Paused || g.IdlePaused {
		// 用户发言解除空转暂停（DS-Bot releaseParked 的用户解封语义）。
		g.Paused = false
		g.IdlePaused = false
		g.IdleRelays = 0
		_ = e.Store.UpdateGroup(g)
	}
	anchor, err := e.say(g, "User", "", LineKindAnchor, text, "")
	if err != nil {
		return nil, nil, err
	}
	r := e.activeRound(groupID)
	if r != nil {
		e.joinRound(g, r, anchor)
		return anchor, r, nil
	}
	r = e.startRound(g, anchor)
	return anchor, r, nil
}

// activeRound 取当前未关闭的轮；关闭的顺手从表里摘掉。
func (e *Engine) activeRound(groupID string) *Round {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := e.rounds[groupID]
	if r != nil {
		select {
		case <-r.done:
			delete(e.rounds, groupID)
			return nil
		default:
		}
	}
	return r
}

// startRound 开一轮：选发言人 → 造槽位 → 起事件循环 goroutine。
func (e *Engine) startRound(g *Group, anchor *Line) *Round {
	r := &Round{
		ID: common.IDOf("gr"), GroupID: g.ID, StartSeq: anchor.Seq,
		Batches: map[string]*Batch{},
		abort:   make(chan struct{}), closeOnce: make(chan struct{}),
		nudge: make(chan struct{}, 1), done: make(chan struct{}),
	}
	e.mu.Lock()
	e.rounds[g.ID] = r
	e.mu.Unlock()
	e.callIn(g, r, openingCall(g, anchor, e.Resolver))
	go e.runRound(g, r)
	return r
}

// joinRound 把轮次进行中到达的消息并进当前轮（DS-Bot joinRound）：
// 新消息里 @ 到的人立刻补进槽位，并 nudge 唤醒调度循环。
func (e *Engine) joinRound(g *Group, r *Round, line *Line) {
	members := e.memberAt(g)
	ids, all := MentionsIn(line.Text, members)
	var picked []*Slot
	if all && g.IsAdmin(line.WorkerID) {
		// 只有管理员能叫全员（DS-Bot callFrom 的同款闸门）。
		for _, id := range g.Members {
			if id != line.WorkerID {
				picked = append(picked, &Slot{WorkerID: id, Name: e.resolverName(id)})
			}
		}
	} else {
		for _, id := range ids {
			if id != line.WorkerID && g.HasMember(id) && e.resolverExists(id) {
				picked = append(picked, &Slot{WorkerID: id, Name: e.resolverName(id), Note: "mentioned you"})
			}
		}
	}
	if len(picked) > 0 {
		e.callIn(g, r, &Call{Speakers: picked, Ordered: false})
	}
	e.nudge(r)
}

func (e *Engine) nudge(r *Round) {
	select {
	case r.nudge <- struct{}{}:
	default:
	}
}

func (e *Engine) resolverName(id string) string {
	if e.Resolver != nil {
		return e.Resolver.WorkerName(id)
	}
	return id
}

func (e *Engine) resolverExists(id string) bool {
	if e.Resolver != nil {
		return e.Resolver.WorkerExists(id)
	}
	return true
}

func (e *Engine) memberAt(g *Group) []memberAt {
	out := make([]memberAt, 0, len(g.Members))
	for _, id := range g.Members {
		out = append(out, memberAt{ID: id, Name: e.resolverName(id)})
	}
	return out
}
