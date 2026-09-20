package nodes

import (
	"fmt"
	"strconv"
	"strings"
)

// 本文件收拢「跨节点共享的运行期状态」中除 E2EState 之外的三块：
//   - PlanState    —— Plan-and-Execute 的步骤队列与游标（架构 2）
//   - ReflectState —— Reflexion 的失败归因记忆与连续通过计数（架构 3）
//   - DialogState  —— Peer Multi-Agent 的角色轮次（架构 6）
//
// 共同点：都由引擎在每次 Run 开始时分配一份，跨画布回环保持，节点测试路径为 nil（方法 nil 安全）。

// ---------------------------------------------------------- PlanState

// PlanStep 计划中的单个步骤。
type PlanStep struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Done   bool   `json:"done,omitempty"`
	// Result 该步执行完后回写的产出摘要（截断后的上游输出）。
	Result string `json:"result,omitempty"`
}

// PlanState plan 节点产出的步骤队列 + 执行游标。
//
// 为什么需要它：plan-execute 模板此前只把「规划」当成一段自由文本交给下游，
// 没有任何东西记录「现在该做第几步、前几步做完了没有」——于是回环时模型只能重读整段
// 计划自己猜进度，多步任务经常第 2 步就把第 1 步又做一遍。队列 + 游标把进度变成
// 引擎可查询的事实（steps 分支规则据此选边），模型不再负责数步子。
type PlanState struct {
	Steps []PlanStep
	// Cursor 下一个待执行步骤的下标；等于 len(Steps) 表示队列已跑完。
	Cursor int
	// Replans 已重规划次数（供提示词与 UI 展示，不用于限轮——限轮走 count 规则）。
	Replans int
}

// NewPlanState 构造空计划。
func NewPlanState() *PlanState { return &PlanState{} }

// SetSteps 用新步骤列表替换队列，但保留已完成前缀的结果（重规划时不丢已完成工作）。
// 游标钳制到 [0, len]，避免重规划把队列改短后越界。
func (s *PlanState) SetSteps(steps []PlanStep) {
	if s == nil {
		return
	}
	kept := make([]PlanStep, 0, len(steps))
	for i, st := range steps {
		if i < len(s.Steps) && s.Steps[i].Done {
			st.Done = true
			if st.Result == "" {
				st.Result = s.Steps[i].Result
			}
		}
		kept = append(kept, st)
	}
	s.Steps = kept
	if s.Cursor > len(kept) {
		s.Cursor = len(kept)
	}
	if s.Cursor < 0 {
		s.Cursor = 0
	}
}

// Remaining 剩余未完成步骤数。
func (s *PlanState) Remaining() int {
	if s == nil || s.Cursor >= len(s.Steps) {
		return 0
	}
	return len(s.Steps) - s.Cursor
}

// Pending 当前待执行步骤（无则 nil）。
func (s *PlanState) Pending() *PlanStep {
	if s == nil || s.Cursor < 0 || s.Cursor >= len(s.Steps) {
		return nil
	}
	return &s.Steps[s.Cursor]
}

// Advance 把当前步骤标记为完成（带回写结果）并推进游标。
func (s *PlanState) Advance(result string) {
	if s == nil {
		return
	}
	if p := s.Pending(); p != nil {
		p.Done = true
		p.Result = clip(result, 400)
	}
	s.Cursor++
	if s.Cursor > len(s.Steps) {
		s.Cursor = len(s.Steps)
	}
}

// NoteReplan 记一次重规划。
func (s *PlanState) NoteReplan() {
	if s != nil {
		s.Replans++
	}
}

// Render 渲染成提示词片段：已完成步骤（带结果）+ 当前步骤 + 待办步骤。
// withResults=false 时省略结果正文（只要进度概览）。
func (s *PlanState) Render(withResults bool) string {
	if s == nil || len(s.Steps) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("步骤清单（共 " + strconv.Itoa(len(s.Steps)) + " 步，已完成 " +
		strconv.Itoa(s.Cursor) + " 步）：\n")
	for i, st := range s.Steps {
		mark := "[ ]"
		if st.Done {
			mark = "[x]"
		}
		if i == s.Cursor {
			mark = "[>]"
		}
		sb.WriteString(mark + " 第" + strconv.Itoa(i+1) + "步 " + st.Title)
		if st.Detail != "" {
			sb.WriteString(" —— " + st.Detail)
		}
		sb.WriteString("\n")
		if withResults && st.Done && st.Result != "" {
			sb.WriteString("    产出：" + strings.ReplaceAll(clip(st.Result, 200), "\n", " ") + "\n")
		}
	}
	return sb.String()
}

// ---------------------------------------------------------- ReflectState

// ReflectionNote 一条语言化的失败归因（Reflexion 的「自然语言梯度」）。
type ReflectionNote struct {
	Step   int      `json:"step"`
	Source string   `json:"source"` // 归因来自哪个判定节点（type:id 简写）
	Score  int      `json:"score"`
	Issues []string `json:"issues"`
}

// ReflectState Reflexion 的反思记忆：失败归因队列 + 各判定节点的失败次数与连续通过次数。
//
// 为什么需要它：此前 judge 的 issues 只写进 lastJudge 用于选边，回环后 model 节点
// 传的是空 userText（见 nodes/model.go），eval 会话又用完即关——也就是说
// 「上一轮到底差在哪」从来没有回到生成方眼里，每轮都是从零重试。
// Reflexion 的全部收益恰恰来自这段归因回灌（docs/8种ai agent架构.md §3：
// 「反思相当于用自然语言表达的梯度——不更新权重，但更新下一轮的上下文」）。
type ReflectState struct {
	Notes []*ReflectionNote
	// Attempts nodeID → 该判定节点累计给出的失败次数（反思轮数上限用）。
	Attempts map[string]int
	// PassStreak nodeID → 最近连续通过次数（Peer 架构「批评者连续两轮无异议即达成共识」用）。
	PassStreak map[string]int
}

// NewReflectState 构造空反思记忆。
func NewReflectState() *ReflectState {
	return &ReflectState{Attempts: map[string]int{}, PassStreak: map[string]int{}}
}

// Record 记一次判定结果：失败 → 追加归因、Attempts+1、连续通过清零；
// 通过 → PassStreak+1。skipped（不适用）不计失败，也不计入共识（它不是真评估）。
func (s *ReflectState) Record(nodeID, source string, j *Judgment, step int) {
	if s == nil || j == nil || j.Skipped {
		return
	}
	if s.Attempts == nil {
		s.Attempts = map[string]int{}
	}
	if s.PassStreak == nil {
		s.PassStreak = map[string]int{}
	}
	if j.Pass {
		s.PassStreak[nodeID]++
		return
	}
	s.PassStreak[nodeID] = 0
	s.Attempts[nodeID]++
	n := &ReflectionNote{Step: step, Source: source, Score: j.Score, Issues: j.Issues}
	if len(n.Issues) == 0 {
		n.Issues = []string{"（判定未给出具体问题，视为不通过）"}
	}
	s.Notes = append(s.Notes, n)
	// 只保留最近若干条：归因越攒越长会把上下文吃满，而早期归因通常已被后续尝试覆盖。
	if len(s.Notes) > maxReflectionNotes {
		s.Notes = s.Notes[len(s.Notes)-maxReflectionNotes:]
	}
}

// maxReflectionNotes 反思记忆保留的归因条数上限。
const maxReflectionNotes = 6

// AttemptsOf 某判定节点累计失败次数。
func (s *ReflectState) AttemptsOf(nodeID string) int {
	if s == nil {
		return 0
	}
	return s.Attempts[nodeID]
}

// TotalAttempts 全部判定节点的失败次数合计（nodeID 非空时退化为单节点查询）。
// 供 count 规则的「整轮一共反思了几次」语义——画布只想给整条回环限轮时不必逐个点名。
func (s *ReflectState) TotalAttempts(nodeID string) int {
	if s == nil {
		return 0
	}
	if nodeID != "" {
		return s.Attempts[nodeID]
	}
	sum := 0
	for _, v := range s.Attempts {
		sum += v
	}
	return sum
}

// StreakOf 某判定节点最近连续通过次数。
func (s *ReflectState) StreakOf(nodeID string) int {
	if s == nil {
		return 0
	}
	return s.PassStreak[nodeID]
}

// Render 渲染成注入下一轮生成的提示词片段（无归因时返回空串）。
func (s *ReflectState) Render() string {
	if s == nil || len(s.Notes) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("前几轮尝试未通过，失败归因（针对问题改，不要从头重做）：\n")
	for _, n := range s.Notes {
		sb.WriteString("- 第" + strconv.Itoa(n.Step) + "轮 " + n.Source +
			"（score=" + strconv.Itoa(n.Score) + "）：" + strings.Join(n.Issues, "；") + "\n")
	}
	return sb.String()
}

// ---------------------------------------------------------- DialogState

// DialogState Peer Multi-Agent 的角色轮次记录（架构 6）。
//
// 为什么需要它：一个 run 全程共享同一个 LoopSession，多个「角色 model 节点」的发言
// 都以 assistant 身份落在同一份历史里，下一位发言者分不清哪句是谁说的、也数不清轮到第几轮
// ——文档点名的两个失效模式（「群体一致性偏差：互相点赞」「终止条件难定义」）都源于此。
// 这里只记「上一位是谁、共几轮」，发言正文不重复注入（历史里已有）。
type DialogState struct {
	LastSpeaker string
	Turns       int
	// Digest summarize 节点 rolling 模式维护的 run 级滚动摘要（讨论历史/连续观察的压缩结果）。
	Digest string
}

// digest 读取既有滚动摘要（nil 安全）。
func (s *DialogState) digest() string {
	if s == nil {
		return ""
	}
	return s.Digest
}

// NextTurn 登记一次发言并返回轮转说明（供注入该角色本次生成的 userText）。
func (s *DialogState) NextTurn(speaker string) string {
	if s == nil {
		return ""
	}
	prev := s.LastSpeaker
	s.Turns++
	s.LastSpeaker = speaker
	if s.Turns == 1 || prev == "" {
		return "现在是多角色讨论第 1 轮，由「" + speaker + "」先发言。"
	}
	return "现在是多角色讨论第 " + strconv.Itoa(s.Turns) + " 轮。上一位发言者是「" + prev +
		"」，请以「" + speaker + "」的职责针对其发言作出回应或挑错，" +
		"不要复述他人观点，也不要无原则附和。"
}

// TurnsOf 已进行的发言轮数。
func (s *DialogState) TurnsOf() int {
	if s == nil {
		return 0
	}
	return s.Turns
}

// ---------------------------------------------------------- 计数

// CountState 节点执行次数统计（nodeID → 已执行次数），供 count 分支规则限轮。
//
// 文档对 ReAct/Peer/Reflexion 共同的第一条工程要点都是「硬性轮次上限」：
// 此前画布唯一的兜底是全局 nodeCap 熔断（撞了就把整轮判 limit，已完成的工作全丢）。
// 有了按节点的计数，画布可以配「同一评审节点被走过 3 次就走降级边」这种**收敛**语义。
type CountState struct {
	Exec map[string]int
}

// NewCountState 构造空计数。
func NewCountState() *CountState { return &CountState{Exec: map[string]int{}} }

// Bump 某节点执行次数 +1 并返回新值。
func (c *CountState) Bump(nodeID string) int {
	if c == nil {
		return 1
	}
	if c.Exec == nil {
		c.Exec = map[string]int{}
	}
	c.Exec[nodeID]++
	return c.Exec[nodeID]
}

// Of 读取某节点已执行次数。
func (c *CountState) Of(nodeID string) int {
	if c == nil {
		return 0
	}
	return c.Exec[nodeID]
}

// String 调试用摘要。
func (c *CountState) String() string {
	if c == nil || len(c.Exec) == 0 {
		return "count{}"
	}
	parts := make([]string, 0, len(c.Exec))
	for k, v := range c.Exec {
		parts = append(parts, fmt.Sprintf("%s=%d", k, v))
	}
	return "count{" + strings.Join(parts, ",") + "}"
}

// clip 按 rune 截断（避免把中文截半）。
func clip(s string, n int) string {
	r := []rune(s)
	if n <= 0 || len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// joinText 用空行拼接所有非空片段（全空返回空串）。
func joinText(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n\n")
}
