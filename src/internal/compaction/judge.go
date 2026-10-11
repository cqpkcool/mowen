package compaction

import (
	cfg "github.com/mowen/mowen-go/src/internal/config"
)

// Params 一次「压缩判定 + 执行」所需的全部参数快照，从任意生效 ConfigService 解析。
//
// 节点级覆盖与全局默认走同一个结构：调用方只需把合并后的 ConfigService 传进来，
// 不存在「面板上的旋钮和代码读的旋钮是两套」的可能。
//
// 刻意只存参数、不存状态：状态（压过几次、各自为什么压）归 Service。缓存参数就是当初
// 「节点面板填了压缩参数却不生效」的根源——ApplyNodeOverride 只刷新模型/系统提示，
// 不会重建这里，于是新阈值永远读不到。判据与执行都从传入的配置取数之后，覆盖链路天然生效。
type Params struct {
	tokenBudget    int
	charBudget     int
	triggerPercent float64
	// enforcement 阶梯压不到位时的保底动作（EnforceObserve / EnforceClip，见 enforcement.go）。
	//
	// 不进 Effective：它不在节点面板的白名单里，回显一份没人能填的读数就是假旋钮（与 prune* 同理）。
	enforcement string
	// 以下三项不参与「要不要压」的判据，只进组装的压缩口径；一并快照是为了让节点能回显真值。
	headProtect       int
	tailRatio         int
	toolResultMaxChar int
	// prune* 阶梯第 1~2 级的参数（见 ladder.go）。
	//
	// 不进 Effective：那三格不在节点面板的白名单里（§2.4 那条裁定——面板只渲染真的接了线的键，
	// 而节点覆盖走的是 workConfig，那里没有这三个键）。回显一份没人能填的读数就是假旋钮。
	pruneProtectTurns  int
	pruneMinChars      int
	pruneMinGainTokens int
}

// ParamsFromConfig 从生效配置解析参数快照；c 为 nil 时只剩阈值 0.85
// （预算取不到 ⇒ 等效关闭，见 decide）。
//
// 预算**不在这里二次推导**：显式 tokenBudget → 窗口×比例 → 字符/4 的链条已经在 config 层
// （merged.ContextTokenBudget / aimgmt.ContextTokenBudget）算完，这里再算一遍就是两套口径。
func ParamsFromConfig(c cfg.ConfigService) Params {
	if c == nil {
		return Params{triggerPercent: 0.85}
	}
	return Params{
		tokenBudget:       c.ContextTokenBudget(),
		charBudget:        c.ContextCharBudget(),
		triggerPercent:    c.ContextCompactTriggerPercent(),
		enforcement:       normalizeEnforcement(c.ContextEnforcement()),
		headProtect:       c.ContextHeadProtect(),
		tailRatio:         c.ContextTailRatio(),
		toolResultMaxChar: c.ContextToolResultMaxChars(),

		pruneProtectTurns:  c.ContextPruneProtectTurns(),
		pruneMinChars:      c.ContextPruneMinChars(),
		pruneMinGainTokens: c.ContextPruneMinGainTokens(),
	}
}

// Effective 生效参数快照（回显给节点面板与审计行的 params_json）。
func (p Params) Effective() Effective {
	return Effective{
		ContextTokenBudget:           p.tokenBudget,
		ContextCharBudget:            p.charBudget,
		ContextCompactTriggerPercent: p.triggerPercent,
		ContextHeadProtect:           p.headProtect,
		ContextTailRatio:             p.tailRatio,
		ContextToolResultMaxChars:    p.toolResultMaxChar,
	}
}

// TokenBudget 判据用的 token 预算（<=0 表示该能力未配置）。
func (p Params) TokenBudget() int { return p.tokenBudget }

// clipMaxChars 阶梯第 1 级的保留长度（同一个 toolResultMaxChars，第 3、4 级拿它折叠被丢弃的中段）。
func (p Params) clipMaxChars() int {
	if p.toolResultMaxChar > 0 {
		return p.toolResultMaxChar
	}
	return defaultToolResultMaxChar
}

// pruneOption 阶梯第 2 级的清理参数（第 1 级只借其中的 ProtectRecentTurns 当保护区）。
//
// 在这里就归一化，而不是留到 PruneToolOutputs 里：第 1 级不跑 prune，却要用同一条保护窗口，
// 取回一份未归一化的 0 会被 pruneProtectedStart 读成「整段历史都保护」⇒ 第 1 级永远不动手。
// ProtectErrors 恒为 true，**刻意不从配置取**（裁定：清掉「已失败」这条信息会让模型重蹈覆辙，
// 省几千 token 的收益远小于风险），会话侧那处 prune 同理。
func (p Params) pruneOption() PruneOption {
	return PruneOption{
		ProtectRecentTurns: p.pruneProtectTurns,
		MinChars:           p.pruneMinChars,
		MinGainTokens:      p.pruneMinGainTokens,
		ProtectErrors:      true,
	}.normalized()
}

// ParamsFromEffective 从一份**已回显的生效参数**还原判据参数。
//
// 为什么需要它：模型节点入口压「本轮那份上游投递」时，阈值必须取自同一次执行的历史报告
// （两份数据同一个水位，面板才给得出一个自洽的答案），而报告带回来的是 Effective。
// 没有这条还原路径，调用方就只能手算「预算 × 触发比例」——那正是第二份判据的诞生方式。
func ParamsFromEffective(e Effective) Params {
	return Params{
		tokenBudget:       e.ContextTokenBudget,
		charBudget:        e.ContextCharBudget,
		triggerPercent:    e.ContextCompactTriggerPercent,
		headProtect:       e.ContextHeadProtect,
		tailRatio:         e.ContextTailRatio,
		toolResultMaxChar: e.ContextToolResultMaxChars,
	}
}

// decision 一次压缩判定的结论（纯计算，无副作用）。
type decision struct {
	Threshold int
	Est       int
	// Over 水位是否越过阈值。force 模式下即使 Over=false 也可能动手。
	Over bool
	// Actionable 是否动手（false 时 Blocked 说明为什么不动手）。
	Actionable bool
	Blocked    string
}

// decide 压缩判据的**唯一实现**：ModelStep 自动路径、模型节点上的压缩入口（两份数据都算）、纯检测模式都走这里。
//
// 判据只有一条（2026-09-23 用户裁定）：**est > 预算 × triggerPercent 就压**。
// 原先排在它前面的冷却（上次省不足就静默 N 轮）、定期（每 N 轮且净新增够多）、规模下限，
// 以及压完的收缩护栏，全部退出判据 —— 这些闸共同的失效形态就是「水位已超预算却一动不动」，
// 而闸挡掉的恰恰是最需要动手的那一档（详见评估文档 R-28）。
//
// 仍然保留两件事，它们不是闸：
//   - 预算 <=0：没有阈值可比，等效于该能力未配置；
//   - force：画布上明确要压一次，连阈值也不看。
func decide(p Params, est int, mode string) decision {
	d := decision{Threshold: int(float64(p.tokenBudget) * p.triggerPercent), Est: est}
	if p.tokenBudget <= 0 {
		d.Blocked = BlockedBudgetOff
		return d
	}
	d.Over = est > d.Threshold
	if d.Over || mode == ModeForce {
		d.Actionable = true
		return d
	}
	d.Blocked = BlockedNotDue
	return d
}

// reasonOf 触发原因（Over=false 只可能是 force 按下的）。
func reasonOf(over bool) string {
	if over {
		return ReasonOverBudget
	}
	return ReasonManual
}

// wouldGrow 「压完不得变大」这条定义性底线的唯一实现（此前 pass.go 与 text.go 各抄了一份，
// 而且一份写 `>` 一份写 `>=`）。任何模式下都成立，与阈值无关：
//   - 提交一份不比原文小的压缩结果，等于白烧一次摘要调用还把水位推到同一高度，下一轮又满足阈值；
//   - 取「至少要比原来小」而不是「不比原来大」，是为了让阶梯（§2.3）在一级白跑时继续往下走，
//     而不是停在原地把这一份交出去。
func wouldGrow(before, after int) bool { return after >= before }
