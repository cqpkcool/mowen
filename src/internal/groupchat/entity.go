// Package groupchat 是「员工群聊」后端模块（2026-11-18）。
//
// 设计坐标：把 DS-Bot 的群聊语义搬进 mowen-go-v，但不动现有架构——
//   - 群成员 = 既有 worker（不是新建的 Bot 实体）；每个成员在群里用自己的独立会话
//     sessionID = gc-<groupID>-<workerID>（见 sessionOf），因此上下文、记忆、工具集、
//     工作目录都还是那个 worker 自己的，群聊只负责「什么时候让谁说、把谁的话广播给谁」。
//   - 群自己的账本（append-only JSONL 等价物）落 SQLite 的 gc_lines，seq 单调；
//     一个群同时只跑一轮（见 round.go），新消息并进当前轮，不并发开两轮。
//   - 「让某个成员发言」复用 loop.Engine.RunForWorker（画布驱动的整轮 loop），
//     不碰 agentloop 内部结构，也不新增第二条执行路径。
//
// 与 DS-Bot 的术语对照（对照表见 docs/group-chat-design.md）：
//
//	Room → Group；Bot → worker id；ledger/group-<id>.jsonl → gc_lines；
//	runRound → round.go；openingCall → select.go；say() → store.AppendLine；
//	room.sessions[botId] → gc-<groupID>-<workerID>；batch → gc_batches。
package groupchat

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 回答模式（DS-Bot 的 ROOM_MODES）。
const (
	ModeAdmin    = "admin"    // 不带 @ 的普通消息只发管理员，由管理员叫人（默认，省钱）
	ModeEveryone = "everyone" // 每个成员按顺序回答，管理员第一个
)

// 成员/账本行的状态常量。
const (
	LineKindUser    = ""         // 用户发言（who = "User"）
	LineKindMember  = "member"   // 成员发言
	LineKindNotice  = "notice"   // 群公告 / 系统提示
	LineKindWorking = "working"  // 成员开工进度
	LineKindDone    = "done"     // 成员收尾
	LineKindPass    = "pass"     // 成员 [PASS] 沉默
	LineKindStopped = "stopped"  // 停群
	LineKindFailed  = "failed"   // 成员调用失败
	LineKindAnchor  = "anchor"   // 轮次锚点
)

// 发言槽位的运行状态（DS-Bot slot.status 的 Go 版）。
const (
	SlotWaiting  = "waiting"
	SlotSpeaking = "speaking"
	SlotPosted   = "posted"
	SlotPassed   = "passed"
	SlotMissed   = "missed"
	SlotFailed   = "failed"
	SlotWorking  = "working"
	SlotLeft     = "left"
)

// 群运行常量（对齐 DS-Bot constants.js）。
const (
	MaxMembers       = 12    // ROOM_MAX_MEMBERS
	ReplyTimeoutMS   = 240000 // ROOM_REPLY_TIMEOUT_MS 4 分钟无动静超时
	WorkGraceMS      = 15000  // ROOM_WORK_GRACE_MS 干活 15 秒后轮次继续
	IdleRelayLimit   = 6      // ROOM_IDLE_RELAY_LIMIT 连续 6 轮空转暂停
	EarlierMax       = 12     // 首次读群时回看的行数
	DeltaMax         = 24     // 成员回合读到的最大新行数
	LogMax           = 60     // 群 log 缓存行数
	SessionPrefix    = "gc-"
	AllMemberLabel   = "所有人"
)

// Group 是持久化的群（对应 DS-Bot 的 state.rooms[id] 去掉运行时字段）。
// Members 只存 worker ID；admin = 群主 worker ID（空表示无管理员）；
// Seen 记录每个成员读到哪一行（workerID → seq），用来算 unseenLines。
type Group struct {
	ID         string
	Name       string
	Mode       string
	AdminID    string
	Notice     string
	Members    []string
	Seen       map[string]int64
	Seq        int64
	Paused     bool
	IdleRelays int
	IdlePaused bool
	CreatedAt  int64
	UpdatedAt  int64
}

// NewGroup 造一个空群，见 create handler 的默认值。
func NewGroup(id, name, mode, adminID, notice string, members []string, now int64) *Group {
	if mode != ModeEveryone {
		mode = ModeAdmin
	}
	return &Group{
		ID: id, Name: name, Mode: mode, AdminID: adminID, Notice: notice,
		Members: append([]string(nil), members...), Seen: map[string]int64{},
		Paused: false, CreatedAt: now, UpdatedAt: now,
	}
}

// HasMember 判断 worker 是否在群里。
func (g *Group) HasMember(id string) bool {
	for _, m := range g.Members {
		if m == id {
			return true
		}
	}
	return false
}

// IsAdmin 判断某 worker 是不是管理员。
func (g *Group) IsAdmin(id string) bool { return g.AdminID != "" && g.AdminID == id }

// ToJSON 回包（成员带名字，由 handler 用 worker DAO 补）。
func (g *Group) ToJSON(memberNames map[string]string) jsonx.Object {
	arr := jsonx.NewArray()
	for _, id := range g.Members {
		o := jsonx.NewObject().Put("id", id)
		if n, ok := memberNames[id]; ok {
			o.Put("name", n)
		}
		arr.Add(o)
	}
	return jsonx.NewObject().
		Put("id", g.ID).Put("name", g.Name).Put("mode", g.Mode).
		Put("adminId", g.AdminID).Put("notice", g.Notice).
		Put("members", arr).Put("seq", g.Seq).
		Put("paused", g.Paused).Put("idlePaused", g.IdlePaused).
		Put("createdAt", g.CreatedAt).Put("updatedAt", g.UpdatedAt)
}

// Line 是账本的一行（DS-Bot ledger group-<id>.jsonl 的一条）。
// 只追加、不修改；seq 在群内单调递增。
type Line struct {
	ID       string
	GroupID  string
	Seq      int64
	Who      string // 展示名："User" / 成员名
	WorkerID string // 成员 worker id；用户发言为空
	Kind     string // LineKind*
	Text     string
	Extra    string // JSON 对象字符串（images/references/note 等）
	At       int64
}

// ToJSON 回包。
func (l *Line) ToJSON() jsonx.Object {
	return jsonx.NewObject().
		Put("id", l.ID).Put("groupId", l.GroupID).Put("seq", l.Seq).
		Put("who", l.Who).Put("workerId", l.WorkerID).Put("kind", l.Kind).
		Put("text", l.Text).Put("extra", l.Extra).Put("at", l.At)
}

// Slot 是轮次里的一个发言位（DS-Bot round.slots 的一项）。
type Slot struct {
	WorkerID string
	Name     string
	Status   string
	Ordered  bool   // 顺序发言（everyone 模式）：必须等前面 ordered 槽位完成
	Batch    string // 同一批被点名的成员共享 batch key，并行开工
	By       string // 谁叫的（workerID / "" = 用户）
	Note     string // 称呼提示（"X mentioned you"）
	Started  int64  // 本槽位开工时刻（ms），供 4 分钟超时判定
}

// Batch 是一次点名多人（DS-Bot state.roomBatches）。
type Batch struct {
	Key     string
	GroupID string
	By      string
	Pending []string // 还没交活的 worker
	Done    []string
	Results []string // 结果文本（进账本的行 seq 或正文）
	Created int64
}

// sessionOf 给某成员在本群里的独立会话 ID。
// 这是「worker 独立性」的落点：私聊、别的群都拿不到这个上下文。
func sessionOf(groupID, workerID string) string {
	return SessionPrefix + groupID + "-w-" + workerID
}

// Round 是一次群轮次的运行时状态（只在内存，不落库；重启后从账本恢复 seq 即可）。
// 详细字段与事件循环在 round.go。
type Round struct {
	ID        string
	GroupID   string
	StartSeq  int64
	Slots     []*Slot
	Batches   map[string]*Batch
	anchor    *Line
	abort     chan struct{}
	closeOnce chan struct{}
	nudge     chan struct{}
	done      chan struct{}
	muBatch   sync.Mutex
	muSlots   sync.Mutex
	wg        sync.WaitGroup
}
