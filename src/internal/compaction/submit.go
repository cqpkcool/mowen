package compaction

import (
	"strconv"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件是压缩的**唯一提交入口**（方案 §2.1）：输入输出都是整份请求。
//
// 为什么还要一个「请求级」入口，CompactPass 不是已经是唯一编排了吗：CompactPass 拿的是
// **会话内存里的那份历史**，而一次真实提交还带着系统提示、召回块与全量工具声明——它们由
// buildChatRequest 在历史之外前置注入（agent/impl/default_agent_request.go）。于是判据读的那份
// 数据从来不是被提交的那份：截图上「面板 59.9% / 判据以为没超」就是这么来的。
// 本入口不复制判据、不复制压缩引擎，只做三件事：把引擎的作用对象换成**真的会被提交的那份消息**、
// 把同一次读数组装成 messages_compactions 那一行、把体积闸守住。

// StageSummarizeAll 阶梯第 4 级：整段 LLM 摘要（第 1~3 级的名字在 ladder.go）。
//
// 留在这里而不是搬去 ladder.go：它是 messages_compactions.last_stage 的**历史取值**，
// 与那张表的列定义同源。
const StageSummarizeAll = "summarize_all"

// SubmitInput 一次「提交前压缩」的输入。
//
// 与 PassInput 的分工：Req 是**作用对象**（判据、快照、被改写的那份消息都从它取），
// Pass 是**引擎出口与身份**（计数状态、摘要器、审计/事件/播报回调、会话与 worker 归属）。
// 下面这些字段会被本函数覆盖，调用方在 Pass 里填了什么都不算数：
// Messages / Tools / SystemPrompt / Mode / Params / Anchor / AnchorBase / Scope / Audit。
// 刻意不是「报错」而是「覆盖」：那份数据只有请求里有，第二出处就是两套口径。
type SubmitInput struct {
	// Req 组装完成、尚未发出的那份请求（system + tools + messages 全在里面）。
	// 压过时就地换掉 Req.Messages，返回的仍是同一个指针。
	Req *model.ChatRequest
	// Params 生效参数快照（节点覆盖合并后的那一份）。
	//
	// 必须由调用方给：提交前压缩的参数来自模型节点，而画布路径过去只覆盖模型与系统提示，
	// 压缩参数从不刷新（「面板填了没反应」的成因）。这里再算一遍预算就是第二个出处。
	Params Params
	// Mode ModeAuto / ModeForce / ModeDetect；空串按 auto。
	Mode string
	// Anchor 上一条真实提交的 promptTokens（messages_compactions.sent_tokens），0 = 无锚点。
	Anchor int
	// AnchorBase 与 Anchor 同一轮的那份纯估算（同一行的 est_before，为何不是 est_after 见 PassInput.AnchorBase）。
	AnchorBase int
	// WindowTokens 当次生效的窗口分母（ai.context.maxTokens）。落库，面板顶部百分比的除数。
	WindowTokens int
	// Scope 只喂审计行与诊断事件；**不进** messages_compactions（那张表按裁定没有画布坐标）。
	Scope Scope
	// Pass 引擎出口与身份，见类型注释。
	Pass PassInput
}

// CompressForSubmit 提交前压缩：判一次、必要时压一份，并组出该写进用量行的那一行。
//
// 返回值三个都可能是零值，语义各不相同：
//   - req：in.Req 为 nil 时为 nil；否则就是同一个指针（Messages 可能已被就地换掉）。
//   - row：in.Req 为 nil 时为 nil；否则恒非 nil，交给调用方 UpsertContextUsage(row, rep.Acted)。
//     没压过时压缩那五列留零值——DAO 的 acted=false 分支根本不写那几列，
//     所以「这个会话压过 3 次」不会被一次没压的提交抹成 0。
//   - rep：引擎的原始报告（画布节点把它写进 response_json）。
//
// 与 CompactPass 一致的副作用边界：**只改内存里那份消息数组，绝不 UPDATE/DELETE messages**。
// 任何失败（组装报错 / 压完为空 / 压完变大）都维持原请求，错误不向上抛——
// 这一条路过去是「静默维持原消息」，提交前压缩继承同样语义：宁可发一份超水位的需求，
// 也不在一轮长任务的第 47 分钟把任务打挂。（方案里的 FailFast 那一路没有调用方，未实现；
// 会话启动那次仍走 BuildContext，见 §2.5 的落地偏差。）
func (s *Service) CompressForSubmit(in SubmitInput) (*model.ChatRequest, *daosvc.ContextUsageRow, Report) {
	if in.Req == nil {
		return nil, nil, Report{Mode: in.Mode}
	}
	pass := in.Pass
	if pass.State == nil {
		// 没有计数状态时 CompactPass 直接返回空报告（连水位读数都不算）——那会让用量行整排 0，
		// 面板显示「这个会话用了 0%」。提交入口的读数比「记不记这次运行的账」重要，补一个临时状态。
		pass.State = NewState(pass.effConfig())
	}
	// 判据与快照都改吃**请求里那份消息**：系统提示与召回块已在 Messages 里（buildChatRequest 前置注入），
	// 所以 SystemPrompt 必须留空，否则同一份系统文本被 RequestLoad 的 System 段再计一次。
	// 只清空、不从 load 里删：Messages[0] 那条 system 由 EstimateRequestTokens 按消息计数，
	// 与按 System 计数是同一个数（见 tokens.go 的唯一口径）。
	before := in.Req.Messages
	pass.Messages = &in.Req.Messages
	pass.Tools = in.Req.Tools
	pass.SystemPrompt = ""
	// 提交侧不落 context_compactions：这一次动手的证据是 messages_compactions 那一行
	// （两份整份请求 JSON + last_stage + 次数），节点执行明细本来就在 round_traces 里。
	// 再写一份逐条形状的审计就是把 §1 V-1 那个「每轮 50 KB、上万轮」的开销按第二条路重犯一遍。
	pass.Audit = nil
	pass.Mode = in.Mode
	pass.Params = &in.Params
	pass.Anchor = in.Anchor
	pass.AnchorBase = in.AnchorBase
	pass.Scope = in.Scope
	rep := s.CompactPass(pass)
	return in.Req, usageRow(in, rep, before), rep
}

// usageRow 组出 messages_compactions 那一行（读数每次都给，压缩那五列只在真压过时填）。
//
// before 是 CompactPass 动手**之前**那份消息数组的切片头：引擎从不就地改写调用方的数组
// （BuildContext 第一步就拷一份），所以它在这里仍然是「若不动手会提交的那份」。
// 同一个事实 CompactPass 落审计行时已经依赖了一次（historyAuditRow），不是这里新加的假设。
func usageRow(in SubmitInput, rep Report, before []model.ChatMessage) *daosvc.ContextUsageRow {
	// 逐段读数按**压缩前**那份请求算：面板上「系统提示 / 工具 / 对话消息」几格要说的是
	// 「这次提交如果不压会长什么样」，而 est_before 就是它们的和——两者必须同源。
	// 分段走 RequestLoadOf（把 Messages[0] 那条系统块拆出来），与 CompactPass 的整份口径是同一个数：
	// 一个数拆成三段还是那个数，Σ 分段 == est_before 这条才成立（本包用例正按字面钉它）。
	shadow := *in.Req
	shadow.Messages = before
	row := &daosvc.ContextUsageRow{
		SessionID:    in.Pass.SessionID,
		WindowTokens: in.WindowTokens,
		EstBefore:    rep.EstBefore,
		Threshold:    rep.Threshold,
		SegmentsJSON: jsonString(buildmessage.RequestSegments(buildmessage.RequestLoadOf(&shadow))),
	}
	if !rep.Acted {
		return row
	}
	row.LastStage = lastStageOf(rep)
	row.EstAfter = rep.EstAfter
	// 两份 JSON 只在这里生成：没压时按裁定留空（{}），既省每轮半 MB 的序列化，
	// 也不让面板「压缩前/后」两栏显示同一份内容、看起来像压缩白做了。
	pre := *in.Req
	pre.Messages = before
	var cutA, cutB bool
	row.BeforeJSON, cutA = usageSnapshot(&pre)
	row.AfterJSON, cutB = usageSnapshot(in.Req)
	row.Truncated = cutA || cutB
	return row
}

// lastStageOf 这次动手压到了哪一级——现在它是报告里的真读数，不是写死的常量。
//
// P1 的引擎只有整段摘要那一条路，所以这一度只能返回 StageSummarizeAll；P2 接上四级阶梯后，
// 停在第 1~2 级的那几次在列里读出来的是 clip_tool / prune_tool（面板因此第一次能回答
// 「这个会话的压缩都是靠不花钱的那两级完成的，还是每轮都在烧摘要」）。
func lastStageOf(rep Report) string {
	if !rep.Acted {
		return ""
	}
	return rep.Stage
}

// 两份快照的体积闸。
//
// 一行里塞两份整份请求，24 小时任务（上万条消息、每条工具结果几千字）能写出几十 MB 的一行，
// 而它的唯一读者是面板——一次读数展开成两半，读的人只会看到浏览器卡死。
// 所以快照**必须是**摘要化的：宁可存形状不存原文，也要让一行的体积有上界。
// 这就是 truncated 那一列存在的全部理由：它告诉读的人「这两份 JSON 不是原文」。
// 原文一直在 messages 表里，且逐轮整份在 round_traces 里，快照不是它的替代品。
const (
	// usageEntryCharCap 单条文本叶子（消息正文 / 推理链 / 工具参数 / base64 图片）的上限。
	usageEntryCharCap = 8 << 10
	// usageJSONByteCap 一份快照的字节上限。整行两份，所以行上限约 2 MiB（方案 §3.1 那条摘要闸）。
	usageJSONByteCap = 1 << 20
	// usageEntryFloor 逐条上限折半的下界：再小就只剩键名，读不出来了，改走「整段不展开」。
	usageEntryFloor = 64
)

// usageSnapshot 序列化一份请求为快照，并回答「有没有为了体积而摘要化」。
//
// 剪的是**整棵树的字符串叶子**（含工具声明）：只剪 messages 的话，一份肥工具表照样能写出超限的一行。
// 逐条封顶之后仍超上限就把上限折半再来一遍；折到下界还装不下（两万条量级）就整段不展开，
// 只留一条自述数量的占位消息——那是唯一有硬上界的形状，而且它如实说自己没展开。
func usageSnapshot(req *model.ChatRequest) (string, bool) {
	if req == nil {
		return "{}", false
	}
	clipped := false
	for chars := entryCap(len(req.Messages)); ; chars /= 2 {
		// ToJSON 每次现造新的对象树：剪它是安全的，绝不能剪 req 本身。
		o := req.ToJSON()
		if clipLeafStrings(o, chars) {
			clipped = true
		}
		s := o.JSON()
		if len(s) <= usageJSONByteCap {
			return s, clipped
		}
		if chars <= usageEntryFloor {
			o.Put("messages", notExpandedMessages(len(req.Messages)))
			return o.JSON(), true
		}
	}
}

// entryCap 逐条上限：固定值与「按条数预先摊一遍预算」取小。
//
// 不摊的话，两万条历史要从 8 KiB 起折半十来次、每次整份序列化一遍——取快照这件事会比提交还慢。
// 除以 4 是给 JSON 转义与 CJK 的 3 字节留余量（封顶按字计，体积按字节计）。
func entryCap(msgs int) int {
	if msgs <= 0 {
		return usageEntryCharCap
	}
	per := usageJSONByteCap / 4 / msgs
	return min(usageEntryCharCap, max(usageEntryFloor, per))
}

// notExpandedMessages 「整段不展开」时快照里那一条自述占位。
func notExpandedMessages(n int) jsonx.Array {
	arr := jsonx.NewArray()
	arr.Add(jsonx.NewObject().Put("role", model.RoleSystem).
		Put("content", "…（"+strconv.Itoa(n)+" 条消息超出快照体积上限，未展开；原文在 messages 表）"))
	return arr
}

// clipLeafStrings 递归剪掉 JSON 树里所有**字符串叶子**的超长部分，返回是否动过。
//
// 按叶子而不是按消息剪：一条 assistant 消息的体积大头可能在 tool_calls 的参数里，一条 user
// 消息的在 base64 图片里，一条推理消息的在 reasoning_content 里。点名各自的规则必然漏掉
// 第四种——而漏掉的那一种恰好就是撑爆这一行的那一种。
func clipLeafStrings(v any, chars int) bool {
	switch t := v.(type) {
	case jsonx.Object:
		hit := false
		for k, val := range t {
			if s, ok := val.(string); ok {
				if n, cut := clipOne(s, chars); cut {
					t[k] = n
					hit = true
				}
				continue
			}
			hit = clipLeafStrings(val, chars) || hit
		}
		return hit
	case jsonx.Array:
		hit := false
		for i, val := range t {
			if s, ok := val.(string); ok {
				if n, cut := clipOne(s, chars); cut {
					t[i] = n
					hit = true
				}
				continue
			}
			hit = clipLeafStrings(val, chars) || hit
		}
		return hit
	default:
		return false
	}
}

// clipOne 单条文本的截断，尾巴如实标出原文长度（读的人要能看出少了多少）。
func clipOne(s string, chars int) (string, bool) {
	rc := []rune(s)
	if len(rc) <= chars {
		return s, false
	}
	return string(rc[:chars]) + "…（快照已截断，原文 " + strconv.Itoa(len(rc)) + " 字）", true
}
