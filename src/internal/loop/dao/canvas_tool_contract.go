package dao

// 画布工具契约：每一类默认画布对「工具能力」到底持什么态度。
//
// 为什么需要这张表：角色预设上的 default_tools 与画布上的节点 workConfig 在运行期会**取交集**
// （agent/impl 的 mergeCapabilityConfig → andCapability：白名单一侧缺用时取另一侧完整集合，
// 两侧都声明时取交集）。交集意味着一张「说了不算」的预设卡是可能的，而且是静默的：
//   - 预设勾了 read_file/write_file，画布却选了 ps-designer（节点只放行 6 枚图片工具）
//     → 交集为空，这个角色一个工具都调不动，而维护列表那一格写着「2 个」。
//   - 反过来，画布节点白名单里的工具若不在 worker 勾选内，同样被交集抹掉。
// 所以「AI 新建预设」在挑完画布类型之后必须拿这张表校一遍工具白名单，而不是指望模型自己想通。
//
// 表里的每一格都不是新事实：三枚白名单常量、noToolsWorkConfig、以及「图上有无 [执行工具] 节点」
// 全部来自各 seed 函数本体。同包测试 canvas_tool_contract_test.go 逐类把真图铺出来对账，
// 这张表与图分叉时那条测试立刻红——它才是这张表存在的理由。

// CanvasToolStance 画布对工具能力的态度，取值只有以下三枚。
type CanvasToolStance string

const (
	// CanvasToolsFollow 画布不声明工具白名单：worker（或预设 defaultTools）勾什么就能调什么。
	// 这类画布上都有 [执行工具] 节点，且干活节点没写过 tools 键。
	CanvasToolsFollow CanvasToolStance = "follow"
	// CanvasToolsWhitelist 至少有一个节点写死了 selected 白名单：预设必须覆盖 Required 那一串，
	// 否则交集为空。Required 之外的工具是否还能用，取决于该画布上有没有未声明的干活节点。
	CanvasToolsWhitelist CanvasToolStance = "whitelist"
	// CanvasToolsDisabled 图上没有 [执行工具] 节点，且干活节点显式 tools.enabled=false：
	// function calling 这条路整条关着（simple 直答、peer-debate 讨论、codeact 走内核、knowledge-qa 只读资料）。
	CanvasToolsDisabled CanvasToolStance = "disabled"
)

// CanvasToolContract 单类画布的工具契约。
type CanvasToolContract struct {
	// Stance 态度，取值域见上面三枚常量。
	Stance CanvasToolStance
	// Required 该画布节点上写死的工具白名单并集；仅 Stance==CanvasToolsWhitelist 时非空。
	// 返回的是副本：那三枚常量是导出的包级切片，不能让调用方（尤其是会排序/append 的处理器）改到出厂值。
	Required []string
}

// CanvasToolContractOf 查某类画布的工具契约。未知/空类型按 NormalizeLoopType 回落到 standard 再查，
// 与 SeedTemplateGraph 的回落口径保持一致——查错类型比查不到更糟，因为前者会静默给出别的契约。
func CanvasToolContractOf(loopType string) CanvasToolContract {
	switch NormalizeLoopType(loopType) {
	case LoopTypeE2ETest:
		// 源:templates.go:776 E2EDefaultToolNames；写死在 E2E 测试节点上（templates.go:842）
		return CanvasToolContract{Stance: CanvasToolsWhitelist, Required: copyStrings(E2EDefaultToolNames)}
	case LoopTypePSDesigner:
		// 源:templates_ps.go:26 PSDesignerDefaultToolNames；写死在设计执行节点上（templates_ps.go:112）
		return CanvasToolContract{Stance: CanvasToolsWhitelist, Required: copyStrings(PSDesignerDefaultToolNames)}
	case LoopTypeWordDoc:
		// 源:templates_word.go:26 WordDocDefaultToolNames；写死在排版执行节点上（templates_word.go:112）
		return CanvasToolContract{Stance: CanvasToolsWhitelist, Required: copyStrings(WordDocDefaultToolNames)}
	case LoopTypeResumeTpl:
		// 源:templates_resume.go 的 ResumeTplDraftToolNames，只写死在成稿那一颗思考节点上。
		// 2026-10-21 换形、2026-10-23 去验收后这一张**只剩这一份**名单：交付那一串是「模型调用约束 → 渲染并导出」
		// 两枚工程侧节点，都不请求工具调用（约束在独立评估会话上只吐一份 JSON，渲染并导出一次模型都不调），
		// 所以画布上没有 [执行工具] 节点，也就没有第二份名单可并。
		// 名单里刻意没有 write_file：resume.json 的唯一写者是约束节点（校验通过才落盘），
		// 两份写者会让渲染并导出拿不到统一的那一份 JSON。
		return CanvasToolContract{Stance: CanvasToolsWhitelist, Required: copyStrings(ResumeTplDraftToolNames)}
	case LoopTypeWechatReply:
		// 源:templates.go:415 wechatSendWorkConfig；发送节点自带这一枚工具（companion 未注册时它不在注册表里，
		// 由调用方按注册表筛掉，所以这里照实声明而不是留空）。
		return CanvasToolContract{Stance: CanvasToolsWhitelist, Required: copyStrings([]string{"wechat_send_message"})}
	case LoopTypeSimple, LoopTypePeer, LoopTypeCodeAct, LoopTypeKnowledgeQA:
		// 四张图都没有 [执行工具] 节点：simple 只有 start→model→end；peer-debate 两个发言节点走
		// speakerWorkConfig（templates.go:624）；codeact 的写代码节点走 noToolsWorkConfig（templates.go:652）、
		// 执行交给内核；knowledge-qa 的回答节点走 noToolsWorkConfig（templates_knowledge.go:45）。
		return CanvasToolContract{Stance: CanvasToolsDisabled}
	default:
		// standard / reflection / plan-execute / react / intent-router：图上都有 [执行工具] 节点，
		// 且没有任何节点声明 selected —— 工具集完全由 worker（预设 defaultTools）决定。
		return CanvasToolContract{Stance: CanvasToolsFollow}
	}
}

// copyStrings 拷一份字符串切片（nil 进 nil 出，保持「没表态」与「表态为空」可区分）。
func copyStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
