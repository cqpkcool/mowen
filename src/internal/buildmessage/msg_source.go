package buildmessage

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件是「这条提交给模型的消息是谁造的」这一判据的唯一出处。
//
// 为什么需要它：调试面板逐条列出本次提交的消息，每条挂一枚来源标签。此前那条判据只会
// 「按角色看」——role=system 一律算「配置里的系统提示词」。而本项目的记忆块与压缩块
// 恰恰也是 system 角色（recall.go 与 compaction 各 attach* 都用 model.SystemMessage），
// 于是 [工作台账] / [已读文件] / [任务进度] 全被贴成 config:system_prompt，而真正的
// 系统提示词与它们长得一模一样，读面板的人无从分辨。
//
// 头部字面量为什么搬到这里、而不是留在 compaction：判据要同时认得压缩族与记忆族，
// 而 compaction 已经 import 本包，反向 import 会成环。压缩侧改成 const 别名，
// 字面值一字未动（注入侧与读数侧共用一份字面量，是 tokens.go 里 Block* 那族既有口径）。

// 压缩族注入块的头部。改动任何一条 = 同时改了 compaction 认块的那把尺。
const (
	BlockSummary     = "[历史摘要]"
	BlockLedger      = "[工作台账]"
	BlockReads       = "[已读文件]"
	BlockQueries     = "[原始需求]"
	BlockTodo        = "[任务进度]"
	BlockConstraints = "[关键约束]"
	BlockCompacted   = "[上下文已压缩]"
	// BlockExperienceGuidance 工作流「应用到当前会话」写进 messages 的 system 指引。
	// 字面量住在这里而不是 compaction：压缩侧按 buildmessage.BlockXxx 别名认块，
	// 注入侧（workflow 包）与读数侧共用同一份头部，改字不会两处各认各的。
	BlockExperienceGuidance = "[已验证执行经验]"
)

// 来源标签的取值：面板上那枚芯片的文本，按「族:成员」形状给。
const (
	SrcSystemPrompt = "config:system_prompt"
	SrcToolResult   = "loop:tool_result"
	SrcUserMemory   = "memory:user_setting"
	SrcAnchor       = "memory:anchor"
	SrcRecall       = "memory:recall"
	SrcSummary      = "compact:summary"
	SrcLedger       = "compact:ledger"
	SrcReads        = "compact:reads"
	SrcQueries      = "compact:queries"
	SrcTodo         = "compact:todo"
	SrcConstraints  = "compact:constraints"
	SrcCompacted    = "compact:reminder"
	SrcExperience   = "workflow:experience"
)

// injectedBlockSources 块头部 → 来源标签。两种族合并在一张表里判，是因为判据同一条：
// 「role=system 且头部命中某块」；分两张表就会有一张漏掉新增的那种块。
var injectedBlockSources = []struct {
	prefix string
	source string
}{
	{BlockSummary, SrcSummary},
	{BlockLedger, SrcLedger},
	{BlockReads, SrcReads},
	{BlockQueries, SrcQueries},
	{BlockTodo, SrcTodo},
	{BlockConstraints, SrcConstraints},
	{BlockCompacted, SrcCompacted},
	{BlockExperienceGuidance, SrcExperience},
	{BlockUserMemory, SrcUserMemory},
	{BlockAnchor, SrcAnchor},
	{BlockRecall, SrcRecall},
}

// MessageSource 按「角色 + 头部前缀」判一条消息的来源；判不出（user / assistant 这类
// 需要按位置才能判的角色）返回空串，交调用方补自己的规则。
//
// system 角色一定给出值：命中注入块就是那一块，没命中才是配置里的系统提示词——
// 这个先后就是本函数存在的全部理由。
//
// 前缀匹配前先 TrimSpace，与 MemoryBlockKind 同口径（注入侧写的是裸前缀，多这一道
// 只是让历史数据里带缩进的副本也认得出来）。
func MessageSource(m model.ChatMessage) string {
	switch m.Role {
	case model.RoleSystem:
		body := strings.TrimSpace(m.Content)
		for _, e := range injectedBlockSources {
			if strings.HasPrefix(body, e.prefix) {
				return e.source
			}
		}
		return SrcSystemPrompt
	case model.RoleTool:
		return SrcToolResult
	}
	return ""
}
