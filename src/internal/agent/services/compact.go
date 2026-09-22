package services

import "github.com/mowen/mowen-go/src/internal/jsonx"

// ContextCompactor 底层会话若支持「就地压缩上下文」则需满足的最小接口。
//
// 刻意不塞进 LoopSession：那会逼所有测试桩都实现它。画布「上下文压缩」节点用类型断言做能力
// 探测，试跑路径的包装会话（services.tracingSession）则原样转发给被包装的真会话。
// 声明放在本包而不是 loop/nodes，是为了让「探测方」与「转发方」共用一份签名，不会各写一份漂移。
type ContextCompactor interface {
	CompactContext(mode string, overrides jsonx.Object) *CompactReport
}

// 压缩模式的三种语义（画布「上下文压缩」节点与 ModelStep 自动路径共用一套判据）。
//
// 为什么要分「检测」和「执行」：压缩是本系统最高失忆风险的动作（整段摘要会改写模型对「我已经做过什么」
// 的记忆），所以画布上必须能先只读地看到水位与判据结论，再决定要不要在这里动手。
const (
	// CompactModeAuto 与 ModelStep 完全相同的判据：超阈值或到期才压。
	CompactModeAuto = "auto"
	// CompactModeForce 跳过「超阈值/到期」与冷却，只要上下文规模达到 minCompactable 就立刻压一次。
	// 仍然保留 minCompactable 与收缩护栏：一个 800 token 的会话没有可压内容，强行摘要只是白烧一次调用。
	CompactModeForce = "force"
	// CompactModeDetect 只报水位（est/预算/阈值/若动手会是哪个原因），绝不调用 BuildContext、绝不改消息。
	CompactModeDetect = "detect"
)

// 未动手的原因（稳定字符串，前端与契约测试都按字面断言）。
const (
	// CompactBlockedBudgetOff 上下文预算<=0：压缩能力整体关闭。
	CompactBlockedBudgetOff = "budget_off"
	// CompactBlockedCooldown 上次压缩「没压够」之后的冷却期内。
	CompactBlockedCooldown = "cooldown"
	// CompactBlockedNotDue 既未超阈值也未到期。
	CompactBlockedNotDue = "not_due"
	// CompactBlockedBelowMinCompactable 整段估算 token 不足下限，压了也没有可压内容。
	CompactBlockedBelowMinCompactable = "below_min_compactable"
	// CompactBlockedBuildFailed BuildContext 报错或压完为空。
	CompactBlockedBuildFailed = "build_failed"
	// CompactBlockedNothingToCompact 压缩后条数没减少、也没有截断标记。
	CompactBlockedNothingToCompact = "nothing_to_compact"
	// CompactBlockedBelowMinReduction 收缩护栏：压缩后仍 > 压缩前×maxReductionRatio，视为没压够。
	CompactBlockedBelowMinReduction = "below_min_reduction"
)

// CompactEffective 本次压缩**实际生效**的参数快照。
//
// json tag 刻意与配置覆盖命名空间的 getter 名完全一致（同一套键既用于节点 workConfig 覆盖，
// 也用于 worker 面板 PUT）。这让「面板上填的值是不是真的生效」变成一个可以直接对答案的断言，
// 而不是靠读代码推断——节点覆盖链路曾经只刷新模型/系统提示、从不刷新压缩参数，填了等于没填。
type CompactEffective struct {
	ContextTokenBudget              int     `json:"contextTokenBudget"`
	ContextCharBudget               int     `json:"contextCharBudget"`
	ContextCompactTriggerPercent    float64 `json:"contextCompactTriggerPercent"`
	ContextCompactEvery             int     `json:"contextCompactEvery"`
	ContextCompactMinNewTokens      int     `json:"contextCompactMinNewTokens"`
	ContextCompactMinCompactable    int     `json:"contextCompactMinCompactableTokens"`
	ContextCompactMaxReductionRatio float64 `json:"contextCompactMaxReductionRatio"`
	ContextHeadProtect              int     `json:"contextHeadProtect"`
	ContextTailRatio                int     `json:"contextTailRatio"`
	ContextToolResultMaxChars       int     `json:"contextToolResultMaxChars"`
}

// CompactReport 一次压缩（或一次纯检测）的结果。
//
// 由画布节点写进 NodeRun.Output/ResponseJSON，也让 /context-usage 面板回答「这次为什么压 / 为什么没压」。
type CompactReport struct {
	Mode  string `json:"mode"`
	Acted bool   `json:"acted"`
	// WouldAct 判据是否成立（detect 模式的核心输出：现在该不该压）。
	WouldAct bool `json:"wouldAct"`
	// Blocked 未动手的原因（CompactBlocked* 之一）；动手了则为空。
	Blocked string `json:"blocked,omitempty"`
	// Reason 触发原因：overBudget / periodic / overBudget+periodic / manual。
	Reason string `json:"reason,omitempty"`

	EstBefore         int `json:"estBefore"`
	EstAfter          int `json:"estAfter"`
	Budget            int `json:"budget"`
	Threshold         int `json:"threshold"`
	MessagesBefore    int `json:"messagesBefore"`
	MessagesAfter     int `json:"messagesAfter"`
	Dropped           int `json:"dropped"`
	Compacted         int `json:"compacted"`
	Shrunk            int `json:"shrunk"`
	SummaryChars      int `json:"summaryChars"`
	SummaryCallCount  int `json:"summaryCallCount"`
	Effective CompactEffective `json:"effective"`
}
