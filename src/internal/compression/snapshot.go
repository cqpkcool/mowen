// Package compression 会话级上下文压缩快照（进程内内存态 + 可选持久化）。
//
// 背景（详见 docs/context-usage-display-fix.md R3/R4）：
// 上下文压缩在 BuildContext 内真实发生，但结果（Report）历来只用于打日志，
// 前端 /context-usage 面板因此把 autoCompressed 硬编码成 false、sentTokens 用存储量占位，
// 出现「明明压了却显示未触发 / 百分比 232%」的假象。
//
// 本包把「这一轮到底压没压、压了几次、压完多大」落成一个会话级快照，
// 供面板读取；快照可经 SetPersister 落到 compression_snapshots 表实现跨重启耐久。
package compression

import (
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
)

// Snapshot 一个会话的压缩状态快照。
//
// LastEstimatedChars 是「压缩后上下文体量」：token 模式为 token 数、字符模式为字符数，
// 与面板分母（模型上下文窗口）同单位，可作为「实际发送体量」的可靠来源。
type Snapshot struct {
	Compressed         bool  // 是否曾经触发过压缩（等价 Count > 0）
	Count              int   // 累计压缩次数（仅 Truncated 时累加）
	LastDropped        int   // 最近一次丢弃的消息条数
	LastShrunk         int   // 最近一次折叠的工具结果条数
	LastCompacted      int   // 最近一次摘要折叠的条数
	LastEstimatedChars int   // 最近一次压缩后的上下文体量
	LastBudgetChars    int   // 最近一次使用的上下文预算
	LastAt             int64 // 最近一次记录时间（Unix 毫秒）
	Reasons            map[string]int // 压缩触发原因分布（overBudget / periodic / overBudget+periodic），仅 Truncated 时累加
}

var (
	mu     sync.RWMutex
	snaps  = make(map[string]*Snapshot)
	saveFn func(sessionID string, s *Snapshot)
	loadFn func(sessionID string) *Snapshot
)

// SetPersister 注入持久化钩子（save 在每次 Record 后调用，load 在 Get 未命中内存时调用）。
// 未注入时本包退化为纯内存态，行为不变。
func SetPersister(save func(sessionID string, s *Snapshot), load func(sessionID string) *Snapshot) {
	mu.Lock()
	defer mu.Unlock()
	saveFn, loadFn = save, load
}

// Record 记录一次 BuildContext 的压缩结果。
//
// reason 为可选参数（变长），传入本次压缩的触发原因（overBudget / periodic / overBudget+periodic），
// 用于 P5 面板展示「原因分布」。仅当 rpt.Truncated 时累加 reason，与 Count 口径一致。
//
// 语义（与面板口径严格一致）：
//   - 每次调用都刷新 LastAt / LastBudgetChars / LastEstimatedChars（压缩预算与体量是「当下」值）
//   - 仅当 rpt.Truncated 为真时才 Count++ 并刷新 Dropped/Shrunk/Compacted 明细
//   - sessionID 为空或 rpt 为 nil 时静默忽略（压缩明细是旁路指标，绝不能影响主链路）
func Record(sessionID string, rpt *buildmessage.Report, budgetChars int, reason ...string) {
	if sessionID == "" || rpt == nil {
		return
	}
	mu.Lock()
	snap := snaps[sessionID]
	if snap == nil {
		snap = &Snapshot{}
	}
	snap.LastBudgetChars = budgetChars
	snap.LastEstimatedChars = rpt.EstimatedChars
	snap.LastAt = time.Now().UnixMilli()
	if rpt.Truncated {
		snap.Count++
		snap.LastDropped = rpt.Dropped
		snap.LastShrunk = rpt.ToolResultsShrunk
		snap.LastCompacted = rpt.Compacted
		if len(reason) > 0 && reason[0] != "" {
			if snap.Reasons == nil {
				snap.Reasons = map[string]int{}
			}
			snap.Reasons[reason[0]]++
		}
	}
	snap.Compressed = snap.Count > 0
	snaps[sessionID] = snap
	save := saveFn
	mu.Unlock()

	if save != nil {
		save(sessionID, clone(snap))
	}
}

// Get 读取会话快照；无记录时返回非 nil 的空快照，调用方可直接取字段。
//
// 优先内存态；未命中时经 loadFn 回源（跨进程重启耐久），回源结果回填内存。
func Get(sessionID string) *Snapshot {
	if sessionID == "" {
		return &Snapshot{}
	}
	mu.Lock()
	defer mu.Unlock()
	if snap := snaps[sessionID]; snap != nil {
		return clone(snap)
	}
	if loadFn != nil {
		if s := loadFn(sessionID); s != nil {
			snaps[sessionID] = clone(s)
			return clone(s)
		}
	}
	return &Snapshot{}
}

func clone(s *Snapshot) *Snapshot {
	if s == nil {
		return &Snapshot{}
	}
	c := *s
	return &c
}

// reset 清空全部内存态（仅测试用）。
func reset() {
	mu.Lock()
	defer mu.Unlock()
	snaps = make(map[string]*Snapshot)
}
