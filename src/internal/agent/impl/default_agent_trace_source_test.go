package impl

import (
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件钉 annotateSource 的判据顺序：先问「这是谁造的块」，再问「它排在第几条」。
//
// 缺陷的原形（2026-10-07 用户截图）：逐轮追踪面板上 [工作台账] / [已读文件] / [任务进度] 三条
// 全被贴成 config:system_prompt，与真正的系统提示词同一个标签。根因是旧判据只看角色——
// role=system 直接 return「配置里的系统提示词」，而本项目所有注入块都是 system 角色。

func TestAnnotateSourceSeparatesInjectedBlocks(t *testing.T) {
	req := &agentsvc.AgentRequest{UserText: "做个太阳系页面"}
	cases := []struct {
		name         string
		msg          model.ChatMessage
		idx, preLoop int
		want         string
	}{
		{"系统提示词", model.SystemMessage("你是一位开发员。"), 0, 0, buildmessage.SrcSystemPrompt},
		{"压缩-台账", model.SystemMessage(buildmessage.BlockLedger + " 已产出：\n- src/car.js"), 0, 0, buildmessage.SrcLedger},
		{"压缩-进度", model.SystemMessage(buildmessage.BlockTodo + " 本会话最近一次任务清单"), 1, 0, buildmessage.SrcTodo},
		{"记忆-锚点", model.SystemMessage(buildmessage.BlockAnchor + " · 本会话固定锚点]\n## 原始需求"), 2, 0, buildmessage.SrcAnchor},
		{"记忆-召回", model.SystemMessage(buildmessage.BlockRecall + " · 较早轮次的原文片段]\n## 1. grep"), 3, 0, buildmessage.SrcRecall},
		{"工具结果", model.ChatMessage{Role: model.RoleTool, Content: "ok"}, 4, 0, buildmessage.SrcToolResult},
		{"本轮输入", model.UserMessage("做个太阳系页面"), 5, 6, "input:user_text"},
		{"会话历史", model.UserMessage("上一轮那句"), 0, 1, "session:history"},
		// 边界那一格必须是「循环生成」：preLoopCount 是循环开始**前**的条数，所以下标恰好等于它的
		// 那条正是循环刚产出的第一条 assistant。位置档写成 idx <= preLoopCount 也会全盘绿——
		// 本用例（2026-10-07 变异台账 T03 补的）就是钉住这一格归属。
		{"循环产出的第一条（边界）", model.AssistantMessage("我先看一眼入口文件", nil), 6, 6, "loop:generated"},
		{"循环内 assistant", model.AssistantMessage("我来改一下", nil), 7, 6, "loop:generated"},
		{"循环内 user", model.UserMessage("插话"), 7, 6, "loop:generated"},
	}
	for _, c := range cases {
		got := annotateSource(c.msg, c.idx, c.preLoop, req)
		if got != c.want {
			t.Errorf("%s：来源标注应为 %q，实际 %q", c.name, c.want, got)
		}
	}
}

// TestAnnotateSourceBlocksBeatPosition 注入块即使排在循环内那段（idx>=preLoop），
// 标签也必须是它自己那块，而不是被位置档吞成 loop:generated。
//
// 这条钉的是判据的**顺序**：把 MessageSource 那一步挪到位置判断之后，全仓其它用例照绿，
// 而面板上压缩刚造的块会集体变成「循环生成」。
func TestAnnotateSourceBlocksBeatPosition(t *testing.T) {
	req := &agentsvc.AgentRequest{UserText: "任务"}
	for _, prefix := range []string{buildmessage.BlockLedger, buildmessage.BlockTodo, buildmessage.BlockAnchor} {
		got := annotateSource(model.SystemMessage(prefix+" 正文"), 9, 2, req)
		if got == "loop:generated" || got == buildmessage.SrcSystemPrompt || got == "" {
			t.Errorf("%s 被位置档吞成了 %q：块标签必须优先于位置判断", prefix, got)
		}
	}
}
