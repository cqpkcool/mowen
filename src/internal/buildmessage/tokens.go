package buildmessage

import (
	"strings"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件是**全项目唯一的 token 估算口径**。刻意留在组装底座（而不是随压缩引擎迁走）：
// 水位面板、工具截断护栏、召回锚点与压缩器都必须报同一个数字——两套口径就是
// 「面板显示 131% 而压缩器以为还很空」的成因。压缩引擎见 internal/compaction。

// EstimateTokens 统一 token 估算（全项目唯一口径，面板与压缩器共用，2026-09-07 起）。
//
// 此前三套系数并存：面板 rune/2.5、压缩器字节/4、sizeOfMessage 退化分支裸 len()——数字互相对不上。
// 现统一为分字符估算（P2，2026-09-09 优化）：ASCII≈0.25 token/字、CJK（中日韩表意/音节/全角）≈1.0 token/字、
// 其他 Unicode（标点/emoji/全角符号等）≈0.5 token/字。
//
// 为何改字节/4 启发式：len/4 把 3 字节/汉字算成 0.75 token，而真实 tokenizer 约 1 token/字——
// 长任务中文占比高时估算系统性低估约 33%，导致压缩触发点滞后、真实占用更早逼近窗口上限
// （2026-09-09 事故同源的「估算偏差」类风险）。分字符估算与 tiktoken 量级一致，且不引入外部依赖。
// 契约保持：ASCII 200 字→50 token、3 汉字→3 token（见 TestEstimateTokensSingleSource）。
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	var t float64
	for _, r := range s {
		switch {
		case r < 0x80: // ASCII：4 字≈1 token
			t += 0.25
		case isCJK(r): // 中日韩等：约 1 token/字
			t += 1.0
		default: // 其他 Unicode（标点/emoji/全角符号）：约 0.5 token
			t += 0.5
		}
	}
	return int(t)
}

// isCJK 判断是否为中日韩等表意/音节/全角文字（真实 tokenizer 约 1 token/字）。
// 覆盖：CJK 符号/标点/统一表意文字/扩展 A、朝鲜文音节、日文平假名/片假名、全角字符。
func isCJK(r rune) bool {
	return r >= 0x3000 && r <= 0x9FFF ||
		r >= 0xAC00 && r <= 0xD7AF ||
		r >= 0x3040 && r <= 0x30FF ||
		r >= 0xFF00 && r <= 0xFFEF
}

// EstimateMessageTokens 单条消息的 token 估算（全项目唯一口径，供压缩器与 loop 长任务护栏共用）。
//
// 计入三块实际进入 prompt 的载荷：正文 Content、工具调用参数 ToolCalls.Arguments（+ 固定开销）、
// 以及原生推理链 Reasoning。
//
// Reasoning 此前被完全漏算（2026-09-09 修复）：thinking/reasoning 模型在长任务里思维链可达十万字符量级，
// 且 DeepSeek 系要求原样回传。漏算导致「估算 9k < 预算 48k」而实际 prompt 已近 97k tokens，
// 压缩永远不触发——这正是长任务上下文无上限增长的直接成因。
func EstimateMessageTokens(m model.ChatMessage) int {
	s := EstimateTokens(m.Content) + EstimateTokens(m.Reasoning)
	for _, tc := range m.ToolCalls {
		s += EstimateTokens(tc.Arguments) + 32
	}
	return s
}

// EstimateMessagesTokens 消息列表 token 估算（EstimateMessageTokens 求和）。
// loop 引擎用它判断「当前上下文是否已超预算」，与压缩器内部口径完全一致。
//
// 注意：这一条**只数 messages**，因此它不是「会不会撑爆窗口」的答案——一次真实提交还带着
// 系统提示与全量工具声明。判据要用整份口径，见 EstimateRequestTokens。
func EstimateMessagesTokens(ms []model.ChatMessage) int {
	s := 0
	for _, m := range ms {
		s += EstimateMessageTokens(m)
	}
	return s
}

// RequestLoad 一次模型提交的三段载荷：system + tools + messages。
//
// 三段里只有 messages 会被压缩动作改写（工具是能力声明、系统是身份与安全边界，只进判据不进压缩），
// 但三段都必须进判据——此前判据只数 messages，工具与系统块每次都被完整提交却从不计数。
type RequestLoad struct {
	// System 尚未前置注入 Messages 的那份系统提示。已经注入时必须留空，否则同一份文本计两次；
	// 从已组装好的请求反推请用 RequestLoadOf，它会把系统块拆出来。
	System string
	// Tools 原生工具声明。按序列化后的体量估：provider 端就是按这份 JSON 计 token。
	Tools    jsonx.Array
	Messages []model.ChatMessage
	// Memory 每次调用**前置注入**的那几条记忆块（[用户记忆]/[长期记忆]/[召回记忆]）。
	//
	// 它们不写回 messages、不落库，只活在本次请求里，所以 RequestLoadOf 会把它们从 Messages
	// 里拆到这一段。拆出来只为读数看得清，不改变总量：EstimateRequestTokens 对 Memory 与
	// Messages 用同一个逐条口径，于是「拆成两段后 Σ 仍等于总量」这条自证断言成立。
	// 调用方自己组载荷时（压缩判据那条路）该字段留空——那份载荷里记忆块还在 Messages 里。
	Memory []model.ChatMessage
}

// EstimateRequestTokens 整份请求的 token 估算（三段同一口径求和，仍是 EstimateTokens 那一套系数）。
//
// 与 EstimateMessagesTokens 的差别不只是「多了两段」：这里的 messages 段只数**真的会被提交**的那几条。
// notice / error 两类只展示给用户，序列化时被 ChatRequest.ToJSON 整条跳过，从未占用窗口——
// 把它们算进判据等于拿一份永远发不出去的载荷去判断会不会撑爆。
func EstimateRequestTokens(load RequestLoad) int {
	tools := ""
	if len(load.Tools) > 0 {
		tools = load.Tools.JSON()
	}
	s := EstimateTokens(load.System) + EstimateTokens(tools)
	count := func(ms []model.ChatMessage) {
		for _, m := range ms {
			if submitsToModel(m.Role) {
				s += EstimateMessageTokens(m)
			}
		}
	}
	count(load.Messages)
	count(load.Memory)
	return s
}

// submitsToModel 这条消息是否会进入模型上下文（ToJSON 与 Normalize 用的同一个谓词）。
func submitsToModel(role string) bool {
	return role != "" && role != model.RoleNotice && role != model.RoleError
}

// RequestChars 整份请求的字符数（逐段），供「上下文用量」面板显示每段的字符读数。
// 口径与 EstimateRequestTokens 一致：notice / error 那两条既不计 token 也不计字符。
func RequestChars(load RequestLoad) (sysChars, toolChars, msgChars int) {
	sysChars = utf8.RuneCountInString(load.System)
	if len(load.Tools) > 0 {
		toolChars = utf8.RuneCountInString(load.Tools.JSON())
	}
	msgChars = messagesChars(load.Messages) + messagesChars(load.Memory)
	return
}

// messagesChars 一段消息的字符数（notice / error 不计，与 EstimateRequestTokens 同一口径）。
func messagesChars(ms []model.ChatMessage) int {
	n := 0
	for _, m := range ms {
		if !submitsToModel(m.Role) {
			continue
		}
		n += utf8.RuneCountInString(m.Content) + utf8.RuneCountInString(m.Reasoning)
		for _, tc := range m.ToolCalls {
			n += utf8.RuneCountInString(tc.Arguments)
		}
	}
	return n
}

// RequestLoadOf 从已组装好的请求反推三段载荷。
//
// 系统在组装时被前置注入到 Messages[0]（OptimizedBuilder.BuildRequest → EnsureSystemPrefix），
// 这里原样拆回来，保证「组装前的判据」与「组装后的复核」算的是同一个数。
// 只拆首条：压缩产出的 [历史摘要] 那条 system 消息留在 Messages 里按消息计数，两份口径不会重复。
func RequestLoadOf(req *model.ChatRequest) RequestLoad {
	if req == nil {
		return RequestLoad{}
	}
	load := RequestLoad{Tools: req.Tools}
	rest := make([]model.ChatMessage, 0, len(req.Messages))
	for i, m := range req.Messages {
		// 首条系统块拆进 System（组装时被前置注入到 Messages[0]）。
		if i == 0 && m.Role == model.RoleSystem {
			load.System = m.Content
			continue
		}
		// 紧随其后的注入型记忆块拆进 Memory：它们不落库、不写回 messages，
		// 混在对话消息里就看不出「用户设定与召回各吃了多少上下文」。
		if m.Role == model.RoleSystem && MemoryBlockKind(m.Content) != "" {
			load.Memory = append(load.Memory, m)
			continue
		}
		rest = append(rest, m)
	}
	load.Messages = rest
	return load
}

// 用量面板上分段读数的段键（segments_json 里的那个 key）。
const (
	SegmentSystem  = "system"
	SegmentTools   = "tools"
	SegmentMessage = "messages"
	// SegmentUserMemory / SegmentMemory 是从「对话消息」里拆出来的两段：
	// 每次模型调用前置注入的记忆块**不在 messages 表里**（它们只活在本次请求），
	// 混在对话消息段中会让用户看不出「我写的那栏到底吃了多少上下文」。
	SegmentUserMemory = "user_memory" // [用户记忆 · 用户设定]
	SegmentMemory     = "memory"      // [长期记忆] 锚点 + [召回记忆] 片段
)

// 注入型记忆块的头部前缀。**注入侧与读数侧必须共用这一份字面量**：
// 读数侧靠它把记忆块从 messages 里认出来并单列成段，头部改了而这里没改，
// 那两段就会静默变成 0（面板看着像「没花上下文」，实际全算在对话消息里）。
const (
	BlockUserMemory = "[用户记忆"
	BlockAnchor     = "[长期记忆"
	BlockRecall     = "[召回记忆"
)

// MemoryBlockKind 返回该文本是不是注入型记忆块，是则给出是哪一块（"" 表示不是）。
func MemoryBlockKind(content string) string {
	for _, p := range []string{BlockUserMemory, BlockAnchor, BlockRecall} {
		if strings.HasPrefix(strings.TrimSpace(content), p) {
			return p
		}
	}
	return ""
}

// Segment 「上下文用量」面板上的一行：段名 + 这一段的字符与 token 读数。
type Segment struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Chars  int    `json:"chars"`
	Tokens int    `json:"tokens"`
}

// RequestSegments 整份请求的逐段读数，恒满足 **Σ Tokens == EstimateRequestTokens(load)**。
//
// 这条相等就是面板的自证断言（方案 §4）：分段与总量必须出自同一次组装、同一个估算器。
// 今天面板上「内容占用 50.4%」与顶部「59.9%」对不上，成因正是分段用 charToToken=2.5 换算、
// 总量用 EstimateTokens 计数——两套口径并排放，读的人不知道哪格算数。
//
// 三段各自取一次 EstimateRequestTokens（只填自己那一段）：口径只有一份实现，
// 「以后加一类载荷要改两处」这种漂移在结构上不可能发生。
//
// ⚠️ 注入块的归属**按头部前缀判，不按「调用方有没有先把它拆进 Memory」判**。
// 早先的写法是只扫 load.Memory，于是 RequestLoadOf 之外的一切调用（包括面板自己按
// 已组装请求重建的载荷）都会让这两段读到 0 —— 而 0 在面板上长得和「这一栏没花上下文」一模一样。
// Messages 与 Memory 两个来源一起扫，拆法怎么变都不会静默丢读数；两者不会同时装同一条消息，
// 所以 Σ 仍是同一份的划分，自证断言照旧成立。
func RequestSegments(load RequestLoad) []Segment {
	sysChars := utf8.RuneCountInString(load.System)
	toolChars := 0
	if len(load.Tools) > 0 {
		toolChars = utf8.RuneCountInString(load.Tools.JSON())
	}
	plain, um, other := partitionMemoryBlocks(load.Messages, load.Memory)
	row := func(key, name string, ms []model.ChatMessage) Segment {
		return Segment{Key: key, Name: name,
			Chars:  messagesChars(ms),
			Tokens: EstimateRequestTokens(RequestLoad{Messages: ms})}
	}
	return []Segment{
		{Key: SegmentSystem, Name: "系统提示", Chars: sysChars,
			Tokens: EstimateRequestTokens(RequestLoad{System: load.System})},
		{Key: SegmentTools, Name: "工具及子智能体", Chars: toolChars,
			Tokens: EstimateRequestTokens(RequestLoad{Tools: load.Tools})},
		row(SegmentMessage, "对话消息", plain),
		row(SegmentUserMemory, "用户记忆", um),
		row(SegmentMemory, "记忆注入", other),
	}
}

// partitionMemoryBlocks 把两段来源里的消息按头部前缀分成三堆：普通消息 / 用户记忆 / 其余注入块。
// 三堆互斥且并集完整（每条消息只进一堆），所以分段求和一定等于总量。
func partitionMemoryBlocks(msgs, mem []model.ChatMessage) (plain, um, other []model.ChatMessage) {
	for _, ms := range [][]model.ChatMessage{msgs, mem} {
		for _, m := range ms {
			switch MemoryBlockKind(m.Content) {
			case BlockUserMemory:
				um = append(um, m)
			case "":
				plain = append(plain, m)
			default:
				other = append(other, m)
			}
		}
	}
	return
}
