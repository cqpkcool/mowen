package buildmessage

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// normalize 纯函数归一化（无 I/O、无截断），对应 grok-build build_messages_request 的「延迟聚合」思路：
//  1. 过滤空角色与 notice（notice 永不进上下文）。
//  2. 追加本轮 userText（仅 BuildContext 会带非空 userText）。
//  3. 修复孤儿工具对：丢弃无主 tool 结果；为缺失结果的 tool_call 补 stub（避免 OpenAI 400）。
//  4. 合并相邻 user 消息（hermes _drop_thinking_only_and_merge_users）。
//  5. 多模态降级：模型不支持视觉时剥离图片并附占位说明。
//
// 返回 (归一化后消息, 修复的孤儿工具对数)。
func normalize(in []model.ChatMessage, userText string, supportsImages bool) ([]model.ChatMessage, int) {
	// 1) 过滤
	src := make([]model.ChatMessage, 0, len(in))
	for _, m := range in {
		if m.Role == "" || m.Role == model.RoleNotice {
			continue
		}
		src = append(src, m)
	}
	// 2) 追加本轮输入
	if userText != "" {
		src = append(src, model.UserMessage(userText))
	}
	// 3) 修复孤儿工具对
	src, orphan := repairOrphanToolPairs(src)
	// 4) 合并相邻 user
	src = mergeConsecutiveUsers(src)
	// 5) 多模态降级
	if !supportsImages {
		src = multimodalDowngrade(src)
	}
	return src, orphan
}

// repairOrphanToolPairs 对齐 grok-build snap_to_safe_boundary / hermes _align_boundary_backward：
// 工具调用与工具结果必须作为不可分割单元。
//   - 丢弃 ToolCallID 在任意 assistant 的 tool_calls 中找不到对应项的 tool 结果（孤儿结果）。
//   - 为缺失结果的 tool_call 补一条 stub tool 结果（紧接其所属 assistant 的工具结果段之后）。
func repairOrphanToolPairs(in []model.ChatMessage) ([]model.ChatMessage, int) {
	// 收集所有 assistant 产出的 tool_call id
	ids := make(map[string]bool, 8)
	for _, m := range in {
		if m.Role == model.RoleAssistant {
			for _, c := range m.ToolCalls {
				if c.ID != "" {
					ids[c.ID] = true
				}
			}
		}
	}
	// 收集已存在的 tool 结果 id
	hasResult := make(map[string]bool, 8)
	for _, m := range in {
		if m.Role == model.RoleTool && m.ToolCallID != "" {
			hasResult[m.ToolCallID] = true
		}
	}

	out := make([]model.ChatMessage, 0, len(in))
	fixed := 0
	for i := 0; i < len(in); i++ {
		m := in[i]
		switch m.Role {
		case model.RoleTool:
			// 孤儿结果：丢弃
			if m.ToolCallID == "" || !ids[m.ToolCallID] {
				fixed++
				continue
			}
			out = append(out, m)
		case model.RoleAssistant:
			if len(m.ToolCalls) == 0 {
				out = append(out, m)
				continue
			}
			out = append(out, m)
			// 该 assistant 紧邻的 tool 结果段 [i+1, j)
			j := i + 1
			for j < len(in) && in[j].Role == model.RoleTool {
				j++
			}
			stubs := make([]model.ChatMessage, 0)
			for _, c := range m.ToolCalls {
				if !hasResult[c.ID] {
					stubs = append(stubs, model.ToolMessage(c.ID, c.Name, "[工具结果缺失，已由系统补齐]"))
					fixed++
				}
			}
			// 复制已有 tool 结果，再追加补的 stub
			for k := i + 1; k < j; k++ {
				out = append(out, in[k])
			}
			out = append(out, stubs...)
			i = j - 1 // 跳过已处理的 tool 段
		default:
			out = append(out, m)
		}
	}
	return out, fixed
}

// mergeConsecutiveUsers 合并相邻 user 消息（hermes 同款），避免前端/模型收到碎片化 user 段。
func mergeConsecutiveUsers(in []model.ChatMessage) []model.ChatMessage {
	out := make([]model.ChatMessage, 0, len(in))
	for _, m := range in {
		if m.Role == model.RoleUser && len(out) > 0 && out[len(out)-1].Role == model.RoleUser {
			prev := out[len(out)-1]
			prev.Content = prev.Content + "\n\n" + m.Content
			prev.Images = append(prev.Images, m.Images...)
			prev.Attachments = append(prev.Attachments, m.Attachments...)
			out[len(out)-1] = prev
			continue
		}
		out = append(out, m)
	}
	return out
}

// multimodalDowngrade 模型不支持视觉时，剥离用户消息中的图片并附占位说明（grok-build strip_images / hermes 同款）。
func multimodalDowngrade(in []model.ChatMessage) []model.ChatMessage {
	out := make([]model.ChatMessage, len(in))
	for i, m := range in {
		if m.Role == model.RoleUser && len(m.Images) > 0 {
			c := m
			c.Content = m.Content + fmt.Sprintf("\n[已移除 %d 张图片：当前模型不支持视觉输入]", len(m.Images))
			c.Images = nil
			out[i] = c
			continue
		}
		out[i] = m
	}
	return out
}

// ensureSystemPrefix 保证消息列表以系统提示开头且唯一（去重/替换已有 system）。
// 对应 hermes「系统提示恒定前置以保 prompt-cache 前缀」，以及 grok-build 把 system 抽成独立字段的思想。
func ensureSystemPrefix(conv []model.ChatMessage, sys model.ChatMessage) []model.ChatMessage {
	if sys.Role == "" {
		return conv
	}
	if len(conv) > 0 && conv[0].Role == model.RoleSystem {
		if conv[0].Content == sys.Content {
			return conv // 已存在且一致，复用（去重）
		}
		// 内容不同 → 这是一条「压缩摘要」而非过期的系统提示词：必须原样保留。
		// 历史 bug：此处曾把 conv[0] 丢弃（append(sys, conv[1:]...)），导致压缩产出的
		// [历史摘要] 被系统提示词顶掉，且当历史只剩摘要时上下文退化成「仅 1 条 system」、
		// 没有任何 user 消息，服务端直接 400 "No user query found in messages."。
		out := make([]model.ChatMessage, 0, len(conv)+1)
		out = append(out, sys)
		out = append(out, conv...)
		return out
	}
	out := make([]model.ChatMessage, 0, len(conv)+1)
	out = append(out, sys)
	out = append(out, conv...)
	return out
}
