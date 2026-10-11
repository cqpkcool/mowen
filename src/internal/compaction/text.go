package compaction

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// InputReport 一次「压交给模型的那份文本」的水位与压缩结果。
//
// 现在的调用方是画布上七类调 LLM 节点的压缩入口（nodes/compress_config.go 的
// nodeCompactionTrace.compressWith），它压的是「即将进本节点那一次模型调用」的那份流程数据：
// model 节点是本轮那份上游投递（pendingInject），其余六类是它们拼进 prompt 的上游产出。
// v10 之前这里是独立压缩节点，压的是它的产出。
//
// Blocked 复用历史那侧的同一套字面量（budget_off / not_due / build_failed / would_grow）：
// 压文本与压历史是同一个判断层的两个入口，前端不必为它学第二套状态词汇。
type InputReport struct {
	// Target 恒为 input：与 context_compactions.target 同值，让报告与审计行直接对答案。
	Target string `json:"target"`
	// Mode 本次判断所用的压缩模式（auto / force / detect）：与历史报告同口径，前端一处读法。
	Mode        string `json:"mode"`
	EstBefore   int    `json:"estBefore"`
	EstAfter    int    `json:"estAfter"`
	Threshold   int    `json:"threshold"`
	CharsBefore int    `json:"charsBefore"`
	CharsAfter  int    `json:"charsAfter"`
	// WouldAct 判据是否成立（detect 模式的核心输出：这份输入若动手会不会被压）。
	WouldAct bool `json:"wouldAct"`
	// Acted 这份文本是否真的被换成了压缩结果。
	Acted   bool   `json:"acted"`
	Blocked string `json:"blocked,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// ThresholdSource 明写那个阈值是哪来的：整包预算 × 触发比例（本系统只此一个来源）。
	//
	// 为什么要单独一格：这一份读数此前长得像「这份输入 vs 它的预算」，于是
	// estBefore=1500 / threshold=92000 会被读成「这份输入只占水位 1.6%，不用压」，
	// 而它真正说的是「整包还没满，所以这份投递不会被压」。两件事共用一格式子，
	// 就得有一格明说自己是哪种——否则逐轮明细里那条读数永远在误导下一个人。
	// 输入通道若将来真有独立预算（方案 §2.1），这一格的取值会跟着换，读的人立刻看得出口径变了。
	ThresholdSource string `json:"thresholdSource,omitempty"`
}

// TextInput 一次「压一份文本」所需的输入。
type TextInput struct {
	// Text 待压的那份文本；去掉空白后为空则不产生报告。
	Text string
	// Params 判据参数：**取同一次执行的历史报告回显的那份生效参数**
	// （compaction.ParamsFromEffective(rep.Effective)），本函数不另推一套口径——
	// 阈值由 decide 从 预算 × 触发比例 算出，两份数据用同一个水位判断，
	// 面板上才会给出一个自洽的答案。
	Params Params
	// Mode 本次执行的压缩模式（auto / force / detect）。
	Mode string
	// Compress 把提示词交给模型，返回（正文, 是否真来自模型, error）。
	//
	// 由调用方注入而不是本包自己调：这一次调用要挂在**节点**的评估会话上（模型覆盖、run 级调用计数、
	// request_json 落库都在节点那一侧），而压缩判据不该为此认识画布。
	// 第二个返回值为 false = 模型没吐正文（走了兜底串），与报错同等对待：不提交。
	Compress func(prompt string) (string, bool, error)
}

// thresholdSourceContextBudget 输入通道读数的阈值出处：整包上下文预算 × 触发比例。
//
// 值写成字面量而不是枚举类型，是为了让它能原样进 JSON 而不需要第二个序列化口径。
const thresholdSourceContextBudget = "contextBudget"

// CompactText 按同一阈值压「本轮要交给模型的那份文本」，返回（报告, 压完的那份文本）。
//
// 报告为 nil = 压根没有要交给模型的投递，没有可压的东西，也不在审计表里占一行。
// 第二条返回值在未动手时恒等于原文：调用方拿到什么就原样喂回什么，只有 Acted 时内容才真的变了。
//
// 不动手的三种情形：detect（永不动手）、未越阈值、压完反而变大（would_grow）。
// 最后一条是「压缩」这个词的定义性底线，与阈值无关。
//
// 为什么是包级函数而不是 Service 方法：它不碰压缩引擎（不需要重写历史结构），只做「阈值判断 +
// 一次模型调用」，挂个 *Service 接收者会让人以为换引擎会改变它的行为。
func CompactText(in TextInput) (*InputReport, string) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return nil, ""
	}
	r := &InputReport{
		Target:      daosvc.CompactTargetInput,
		Mode:        in.Mode,
		EstBefore:   buildmessage.EstimateTokens(text),
		CharsBefore: len([]rune(text)),
		EstAfter:    buildmessage.EstimateTokens(text),
		// 阈值来自整包预算那一路（没有输入通道专属预算）：这一格必须随读数一起出现，
		// 否则读的人只能靠猜，而猜错的方向是「这份输入很小，不用管」。
		ThresholdSource: thresholdSourceContextBudget,
	}
	// 判据只有 decide 一份实现（2026-09-23 裁定：纯阈值），阈值同样由它算，本函数不手抄。
	//
	// 三种模式在这里都按 auto 口径问，理由各不相同：
	//   - force 的语义是「历史这一份明确压一次」，而输入那份的触发条件按裁定就是阈值
	//     （「只要大于指定阈值就要压缩输入参数」）。让 force 顺带花一次模型调用压一段本来很短的文本，
	//     等于用户在入口上只说了「历史压一次」，投递那份也跟着烧掉一次调用。
	//   - detect 是「这份输入若动手会不会被压」的只读问法；若把 force 带进来，水位面板会永远显示「该压」。
	d := decide(in.Params, r.EstBefore, ModeAuto)
	r.Threshold = d.Threshold
	if d.Actionable {
		r.WouldAct = true
		r.Reason = ReasonOverBudget
	} else {
		r.Blocked = d.Blocked
		return r, text
	}
	if in.Mode == ModeDetect {
		return r, text
	}
	// 目标长度直接取阈值本身（单位换算取保守一侧：按字符数上限要，中文≈1 token/字，
	// 英文≈4 字/token，于是压完必然落在阈值之下，不需要再猜一个魔数）。
	out, fromModel, err := in.Compress(inputTextPrompt(text, r.EstBefore, r.Threshold))
	if err != nil || !fromModel {
		r.Blocked = BlockedBuildFailed
		return r, text
	}
	after := buildmessage.EstimateTokens(out)
	if wouldGrow(r.EstBefore, after) {
		r.Blocked = BlockedWouldGrow
		r.EstAfter = after
		r.CharsAfter = len([]rune(out))
		return r, text
	}
	r.Acted = true
	r.EstAfter = after
	r.CharsAfter = len([]rune(out))
	return r, out
}

// inputTextPrompt 压输入文本的指令。口径与观察摘要一致（保留事实/数字/路径/代码/结论），
// 差别只在长度目标由水位阈值给出，而不是节点自己填的 maxChars。
func inputTextPrompt(text string, est, threshold int) string {
	return "把下面的内容压缩到 " + strconv.Itoa(threshold) + " 字以内" +
		"（当前约 " + strconv.Itoa(est) + " token，阈值 " + strconv.Itoa(threshold) + " token）。\n" +
		"保留全部事实、数字、文件路径、代码与结论，去掉重复表述与过程性描述。\n" +
		"直接输出压缩后的正文，不要前后缀。\n\n" + text
}

// ------------------------------------------------------------ 包内共用的文本小工具
//
// 这两份放在这里的理由（评审 D-28 / D-33）：本包一度有 4 份各写一遍的 rune 截断
// （`trimRunes` / `firstRunesLocal` / `firstLineSnippet` 内联 / `truncateRunes`），
// 而它们对 `max <= 0` 与「正好等于 max」的边界处理互不一致 —— 一个仓库里有两种截断口径，
// 新写的那一处必然是错的那一种。同理，凡是要渲染进「下一次压缩会重新读回来」的行协议块，
// 自由文本必须先压成单行，否则一条含换行的标题就能伪造出一整条数据行。

// truncateRunes 按 rune 截断（超长时追加省略号）。max <= 0 视为不截断。
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// singleLine 把自由文本压成一行：换行、回车、制表与其它控制符统一换成一个空格。
//
// 用在一切进入「行协议块」的自由文本字段上（todo 标题、台账路径）。这些块会被下一次压缩
// 按行解析回来，字段里藏一个 "\n- [completed] …" 就等于凭空造出一条记录。
// 连续空白顺手折叠，避免 "a\n\n\nb" 渲染成三个空格。
func singleLine(s string) string {
	if !strings.ContainsFunc(s, isLineBreakingSpace) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	for _, r := range s {
		if isLineBreakingSpace(r) {
			pendingSpace = b.Len() > 0 // 只在已有内容之后折一次
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// isLineBreakingSpace 会破坏行协议的空白：换行、回车、制表、纵向/横向制表符。
func isLineBreakingSpace(r rune) bool {
	switch r {
	case '\n', '\r', '\t', '\v', '\f':
		return true
	}
	return false
}
