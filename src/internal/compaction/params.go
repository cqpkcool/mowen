// Package compaction 是「上下文压缩」这一件事的唯一归属：判据、重写引擎、编排、审计、
// 画布节点的输入通道压缩，全在这里；别的包只调用它，不再各自持有半套口径。
//
// 为什么要有这个包（2026-09-23）：同一份「要不要压 / 压成什么样」的判断此前散在
// agent/services（值对象）、agent/impl（判据 + 编排 + 审计）、buildmessage（重写引擎）、
// loop/nodes（画布入口 + 输入通道）四处，改一次判据要同步四个包，而且任何一处漏改都不会报错
// ——线上表现就是「水位 131% 却一动不动」。收拢后判据只有一份实现，引用方只能拿到同一个结论。
//
// 依赖方向（刻意单向，不成环）：
//
//	compaction → buildmessage（组装底座：Request/Report/归一化/token 估算）
//	compaction → config / dao/services
//
// 用量读数不在这里：每次提交前那一行 `messages_compactions` 由 CompressForSubmit 产出，
// 面板一次主键查询读全（`internal/compression` 那份进程内 map 已随快照包一起退场）。
//
// buildmessage 反过来不认识 compaction：它同时服务「不压缩的纯组装」（BuildRequest）与召回路径，
// 一旦被压缩包反向引用，纯组装就要拖着整个压缩引擎走。
//
// 测试分层（2026-09-25，需求②）：*_test.go 分两种身份，各自的理由写在自己头上——
//   - package compaction_test（外部）：service_public_test.go、public_contract_test.go。
//     它们只看包外可见的形状，钉的是「引用方拿到的是什么」，包括能力面名单本身；
//   - package compaction（内部）：其余全部。它们必须直接调 decide / 阶梯各级 / 修剪这类
//     非导出实现才能定位到判错的那一层——为它们导出内部符号，等于把上面那条承诺当场作废。
//
// 一条硬规矩：内部实现的构造口不得从包外拿到（Decide/ReasonOf/anchorTo 那批刻意非导出）。
package compaction

import (
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// Scope 一次压缩的归属，只用于落压缩审计（context_compactions）。
//
// 为什么由调用方传而不是会话自己填：「谁按下了这次压缩」只有调用点知道——
// 画布上的模型节点挂在具体 run 的具体 node 上，而聊天主链路（Agent.Run）不属于任何画布节点。
// 三个字段全可空：空 = 主链路 / 无画布归属，不是缺数据。
type Scope struct {
	RunID  string
	NodeID string
	// Target 动的是哪份数据：见 daosvc.CompactTargetHistory / CompactTargetInput。空按 history 处理。
	Target string
}

// 压缩模式的四种语义（画布模型节点的压缩入口与提交前护栏共用一套判据）。
//
// 为什么要分「检测」和「执行」：压缩是本系统最高失忆风险的动作（整段摘要会改写模型对「我已经做过什么」
// 的记忆），所以画布上必须能先只读地看到水位与判据结论，再决定要不要在这里真的动手。
const (
	// ModeAuto 与阈值同判据：估算 token 大于「预算 × 触发比例」就压。
	ModeAuto = "auto"
	// ModeForce 连阈值也不看，明确压一次（画布上手动按下去）。
	// 仍然保留「压完不得变大」的回滚：强行摘要若吐回更长的内容，提交它等于每轮白烧一次调用。
	ModeForce = "force"
	// ModeDetect 只报水位（est/预算/阈值/若动手会是哪个原因），绝不调用组装、绝不改消息。
	ModeDetect = "detect"
	// ModeOff 该入口不负责压缩：修剪、压历史、提交前压缩三个动作全部跳过，只留水位读数。
	//
	// 它是画布上那个开关的落库形状（压缩并入模型节点后没有第二个地方能表达「这个节点不压」）。
	// 与 detect 的差别不是「读不读」而是「读完之后这条路的副作用是否为零」：detect 是一次真检测，
	// off 是「这里没接线」，两者在面板上是两行不同的话。
	ModeOff = "off"
)

// 未动手的原因（稳定字符串，前端与契约测试都按字面断言）。
//
// 2026-09-23 判据收敛为「只看阈值」后，cooldown / below_min_compactable / below_min_reduction
// 三个原因随闸门一起退出——它们共同的失效形态就是截图上的「水位 131% 却未压缩」。
const (
	// BlockedBudgetOff 上下文预算<=0：没有阈值可比，等效于该能力未配置。
	BlockedBudgetOff = "budget_off"
	// BlockedNotDue 水位未超过阈值（est <= 预算 × 触发比例）。
	BlockedNotDue = "not_due"
	// BlockedBuildFailed 组装报错或压完为空。
	BlockedBuildFailed = "build_failed"
	// BlockedNothingToCompact 压缩后条数没减少、也没有截断标记。
	BlockedNothingToCompact = "nothing_to_compact"
	// BlockedWouldGrow 压缩后估算 token 反而比压缩前大：回滚，不提交。
	// 这是「压缩」这个词的定义性底线，与阈值无关，任何模式下都成立。
	BlockedWouldGrow = "would_grow"
	// BlockedDisabled 该入口的压缩开关是关着的（ModeOff）：不是「判据没通过」，是「这里不压」。
	// 与 not_due 必须分开——前者问的是「要不要调参数」，后者是「这个节点压根没接」。
	BlockedDisabled = "disabled"
)

// 触发原因（面板/日志/落库口径）。判据只剩一条阈值，因此只有两种可能：
// overBudget = 水位越过了阈值；periodic 一栏随定期压缩一起退出（2026-09-23 用户裁定）。
const (
	// ReasonOverBudget 越过阈值而压。
	ReasonOverBudget = "overBudget"
	// ReasonManual force 模式明确按下的那一次。
	ReasonManual = "manual"
)

// Effective 本次压缩**实际生效**的参数快照。
//
// json tag 刻意与配置覆盖命名空间的 getter 名完全一致（同一套键既用于节点 workConfig 覆盖，
// 也用于 worker 面板 PUT）。这让「面板上填的值是不是真的生效」变成一个可以直接对答案的断言，
// 而不是靠读代码推断——节点覆盖链路曾经只刷新模型/系统提示、从不刷新压缩参数，填了等于没填。
//
// 只列**真的会被读到**的参数：判据退出后（间隔/新增门槛/最小可压/收缩护栏）不再回显，
// 否则面板上会摆出一排填了没反应的假旋钮。
type Effective struct {
	ContextTokenBudget           int     `json:"contextTokenBudget"`
	ContextCharBudget            int     `json:"contextCharBudget"`
	ContextCompactTriggerPercent float64 `json:"contextCompactTriggerPercent"`
	ContextHeadProtect           int     `json:"contextHeadProtect"`
	ContextTailRatio             int     `json:"contextTailRatio"`
	ContextToolResultMaxChars    int     `json:"contextToolResultMaxChars"`
}

// Report 一次压缩（或一次纯检测）的结果。
//
// 由画布节点写进 NodeRun.Output/ResponseJSON，也让 /context-usage 面板回答「这次为什么压 / 为什么没压」。
type Report struct {
	Mode  string `json:"mode"`
	Acted bool   `json:"acted"`
	// WouldAct 判据是否成立（detect 模式的核心输出：现在该不该压）。
	WouldAct bool `json:"wouldAct"`
	// Blocked 未动手的原因（Blocked* 之一）；动手了则为空。
	Blocked string `json:"blocked,omitempty"`
	// Reason 触发原因：overBudget（越过阈值）/ manual（force 模式明确按下的）。
	Reason string `json:"reason,omitempty"`
	// Stage 阶梯走到并被采纳的最后一级（Stage* 之一）；没动手时为空。
	//
	// 它是 messages_compactions.last_stage 的唯一出处（见 submit.go 的 lastStageOf），也是
	// 「这一轮到底停在哪一级」的唯一答案：第 1~2 级一条消息都不删，只看条数会读成「什么都没发生」。
	Stage string `json:"stage,omitempty"`

	EstBefore        int       `json:"estBefore"`
	EstAfter         int       `json:"estAfter"`
	// WouldBeAfter 被 would_grow 回滚掉的那一份有多大（只有报 would_grow 时才有值）。
	//
	// 为什么不塞回 est_after：那一列的口径是「真的发出去那份」，回滚时发出去的就是原样，
	// 一个字段同时回答「发出去多少」和「试压出来多少」，必然有一格是假的。
	// 有了它，「水位超了却没压下去」才答得出第二半：不是没试，是试出来的那份反而更大。
	WouldBeAfter     int       `json:"wouldBeAfter,omitempty"`
	Budget           int       `json:"budget"`
	Threshold        int       `json:"threshold"`
	MessagesBefore   int       `json:"messagesBefore"`
	MessagesAfter    int       `json:"messagesAfter"`
	Dropped          int       `json:"dropped"`
	Compacted        int       `json:"compacted"`
	Shrunk           int       `json:"shrunk"`
	// Clipped / Pruned 阶梯第 1、2 级各自动了多少条。
	//
	// 它们与 Shrunk 不是一回事：Clipped 保住开头若干字符、Pruned 整条换占位符、Shrunk 是引擎在
	// 丢弃中段时顺手抹掉的工具结果。三者混成一路，面板就答不出「省下来的量是哪种动作换来的」。
	Clipped          int       `json:"clipped"`
	Pruned           int       `json:"pruned"`
	SummaryChars     int       `json:"summaryChars"`
	SummaryCallCount int       `json:"summaryCallCount"`
	Effective        Effective `json:"effective"`
}

// NodeConfig 画布模型节点交给会话的压缩口径。
//
// 刻意是「口径」而不是「命令」：节点说不出「压完剩下什么」（只有会话看得见整份历史），
// 它能说的是这一处该按哪个模式、哪套参数压，以及审计记在谁头上。
type NodeConfig struct {
	// Mode ModeAuto / ModeForce / ModeDetect / ModeOff；空串按 auto（= 画布没配过）。
	Mode string
	// Overrides 参数覆盖，键名与 worker 面板 / 配置 getter 三方同名（见 Params.Effective）。
	// 空对象 = 全部继承全局/worker 口径。
	Overrides jsonx.Object
	// Scope 审计归属（哪个 run 的哪个 model 节点）。
	Scope Scope
}

// Configurer 底层会话若支持「按画布节点配置压缩」则需满足的最小面。
//
// 刻意不塞进 agentsvc.LoopSession：那会逼所有测试桩都实现它。节点执行器用类型断言做能力探测，
// 试跑路径的包装会话（loop/services.tracingSession）原样转发给被包装的真会话。
// CompactionEffective 是反向的同一件事：节点压「自己那份文本」要按同一个阈值，
// 而阈值只有配置层算得出来——让节点自己乘一遍就是第二份判据。
type Configurer interface {
	// SetNodeCompaction 记下本节点的压缩口径（模式 / 覆盖 / 归属），供紧随其后的那一次模型调用三条腿共用。
	SetNodeCompaction(in NodeConfig)
	// CompactionEffective 回显按该口径算出来的生效参数：节点压自己那份文本要用同一个阈值。
	CompactionEffective() Effective
	// TakeLastCompaction 取走并清空「最近一次压历史」的报告，让节点把它烧掉的摘要调用计入 run 级上限。
	//
	// 为什么是 Take 而不是 Last：计数的正确语义是「每次执行只计自己那一次」，而报告活过一次执行。
	// 留着不清零，下一个节点会把上一轮的钱再报一遍。
	TakeLastCompaction() *Report
}

// AuditReporter 由「能把压缩审计写进库」的会话实现，供画布节点回报它压了一份文本。
//
// 为什么压历史不需要它、压文本需要：历史那侧只有会话自己看得见全量消息，审计行由它在压缩现场写；
// 文本那侧的前后两份内容只有节点手里有，而节点包刻意不持有 DAO（它只管画布语义）。
// 于是节点把整行交给会话去落，会话只补一个 sessionId（归属仍由节点写清）。
//
// 落库一律 fail-open：审计是增强能力，写不进去绝不能让画布节点失败。
type AuditReporter interface {
	AppendCompactionAudit(row *daosvc.ContextCompactionRow)
}
