package tplimport

// sink.go：这条循环往外**上报**的那两枚窄接口（2026-10-27 加会话档案时定的形状）。
//
// 为什么接口在本包、存法在别处：口径 3 说死「本包一个字节都不写盘」，可档案要的东西恰恰只有
// 本包看得见——每一轮模型交了什么参数、哪一处被回灌、执行了哪颗工具。所以本包只把这些递出去，
// 递到哪里、截不截、存成什么形状由调用方决定（现由 template/tplsession 接手）。
//
// nil 是常态而不是错误：调用方没有档案时这里就是一个 nil 接口，本包每一处上报都经过
// reportTurn/reportArtifact 那两枚判空入口（判空只写一次，散落各处迟早漏一处）。
// 刻意**不**做「包一层 no-op sink」：那样「档案到底接上没有」在盘上看不出来，
// 而这一层存在的全部理由就是让失败那一趟在盘上留下东西。

import (
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 这一趟的三个步骤，进档案的 Round.Phase。
//
// 三枚而不是更多：用户上传一份文档，盘外的人只想知道「卡在哪一步」，
// 而这条循环确实只有这三步（转 HTML、给字段起名、整理成模板）。
const (
	// PhaseConvert 文档 → HTML 那一步（只有 PDF 那一趟真问模型）。
	//
	// 这一步**不接工具**，是刻意的而不是漏掉：它要的是「照图上抄」，而那一刻会话目录里
	// 除了这些页面图本身什么都没有（底稿正是这一步的产出）——给它读文件的口子只会让它分心，
	// 给它上下文里已有的东西更是白烧一次往返。面板上那枚工具旋钮因此只作用于后两步。
	PhaseConvert = "convert"
	// PhaseRename 给合成出来的骨架起字段名那一步。
	PhaseRename = "rename"
	// PhaseImport 把 HTML 整理成模板语法那一步（本地合成那一路没有这一项）。
	PhaseImport = "import"
)

// 档案里一条往来的两个角色，取值与发给服务端的那个一致，不另造一套名字。
const (
	// RoleAssistant 模型这一轮交出来的东西（正文 + 若干工具调用）。
	RoleAssistant = "assistant"
	// RoleTool 回灌给模型的那一条（工具结果，或不合格清单）。
	RoleTool = "tool"
)

// Usage 一轮响应带回的 token 读数。
//
// 这条循环是全仓唯一不写库的模型调用（没有 node_runs、没有 round_traces），
// 所以这三个数不在这里递出去就永久丢失——它是档案这一层存在的理由之一。
type Usage struct {
	// Prompt 输入 token。
	Prompt int
	// Completion 输出 token。
	Completion int
	// Total 服务端给的总数；没给时由接收方按 prompt+completion 补。
	Total int
}

// Turn 一轮模型往来。
type Turn struct {
	// Index 第几轮，从 0 起（每一步各自从 0 数，不是整趟的全局序号）。
	Index int
	// Phase 上面那三枚之一。
	Phase string
	// Role 上面那两枚之一。
	Role string
	// Name 工具名；纯正文那一轮为空。
	Name string
	// Text 正文、工具参数原文，或回灌的那句话。
	Text string
	// Usage 只有 RoleAssistant 那半条有读数。
	Usage Usage
}

// SessionSink 逐轮、逐产物上报的出口（由 tplsession 那一侧实现）。
type SessionSink interface {
	// Turn 上报一轮往来。
	Turn(t Turn)
	// Artifact 上报一枚中间产物（底稿 HTML、候选清单、页面图）；kind 见下面那三枚。
	Artifact(kind, name string, data []byte)
}

// 中间产物的三种归属，进 SessionSink.Artifact 的 kind。
const (
	// ArtifactDraft 文档转出来的 HTML 底稿。
	ArtifactDraft = "draft"
	// ArtifactCands 结构层交给模型起名的那份候选清单。
	ArtifactCands = "cands"
	// ArtifactPage PDF 那一趟喂给视觉模型的页面图。
	ArtifactPage = "page"
)

// reportTurn 判空后上报一轮。
func reportTurn(sink SessionSink, t Turn) {
	if sink != nil {
		sink.Turn(t)
	}
}

// reportArtifact 判空后上报一枚产物。
func reportArtifact(sink SessionSink, kind, name string, data []byte) {
	if sink != nil {
		sink.Artifact(kind, name, data)
	}
}

// usageOf 从一次响应里取 token 读数。
func usageOf(resp *clientmodel.ChatResponse) Usage {
	if resp == nil {
		return Usage{}
	}
	return Usage{Prompt: resp.PromptTokens, Completion: resp.CompletionTokens, Total: resp.TotalTokens}
}

// reportAssistant 把一次响应记成 RoleAssistant 那半条往来。
//
// Text 交正文还是交工具参数原文，由 outName 决定：产出只从工具参数走（口径见文件头），
// 档案里最想看的那一段恰恰是参数，而不是模型顺手写的那两句客套话。
func reportAssistant(sink SessionSink, phase string, resp *clientmodel.ChatResponse, index int) {
	if sink == nil || resp == nil {
		return
	}
	name := ""
	text := resp.Content
	for i := range resp.ToolCalls {
		name = resp.ToolCalls[i].Name
		text = resp.ToolCalls[i].Arguments
		break // 只记第一颗：多颗调用的每一颗都由 reportRound 那条路逐个记账
	}
	reportTurn(sink, Turn{Index: index, Phase: phase, Role: RoleAssistant, Name: name, Text: text, Usage: usageOf(resp)})
}

// ToolSet 一趟循环允许**真去调用**的工具集（由调用方按策略与白名单筛好再交进来）。
//
// 本包只认这三件事，不认识注册表、ToolPolicy、沙箱、截断上限——那些都在装配那一层
// （现在是 web/handler）。收窄到这三个方法与 Chat 那一枚同一手法：单测用一个只会
// 照名单放行的 stub 就能顶替，不必造整个注册表。
type ToolSet interface {
	// Specs 要下发给模型的工具规格，已按策略与白名单过滤完。
	Specs() jsonx.Array
	// Allowed 这个名字在不在名单里。名单外的一律不许执行，也不该出现在 Specs 里。
	Allowed(name string) bool
	// Names 名单原文，只用于「清单里没有它」那句回灌文案里点名可用项。
	Names() []string
	// Invoke 执行一颗工具，返回要回灌给模型的文本（调用方负责截断）。
	// err 只用于记账：工具本身失败也要以文本形式回给模型，让它自己纠正（与注册表同口径）。
	Invoke(name string, args jsonx.Object) (string, error)
}

// withTools 把白名单里的那些工具并到本步的输出工具旁边，并定下这一趟的工具预算。
//
// 三步循环共用这一枚：合并清单这件事看着琐碎，但「输出工具排第一」与「预算<=0 回落缺省」
// 两条一旦被写成三份各样的，就会出现「某一步默认 8 次、另一步等于不开」这种谁也说不清的分叉。
// tools 为 nil 时原样返回、预算 0，即「这一维没开」。
func withTools(base jsonx.Array, tools ToolSet, maxRounds int) (jsonx.Array, int) {
	if tools == nil {
		return base, 0
	}
	// 白名单里的那些与那颗输出工具**一起**下发：ToolChoice 仍是 required，
	// 于是模型可以「先读两份文件再交模板」，而产出仍然只从输出工具那一颗走。
	for _, o := range tools.Specs() {
		base.Add(o)
	}
	if maxRounds <= 0 {
		maxRounds = DefaultMaxToolRounds
	}
	return base, maxRounds
}

// DefaultMaxToolRounds 一趟循环允许真调用工具的次数缺省值。
//
// 取 8 而不是画布那枚 ai.agent.maxLoopRounds（默认 300）：这一格是用户同步等着的。
// 更要紧的是这条路**没有上下文压缩**
// ——每一次工具结果都会永久留在这趟的 messages 里，300 次不是「跑很久」，是必然撑爆。
const DefaultMaxToolRounds = 8
