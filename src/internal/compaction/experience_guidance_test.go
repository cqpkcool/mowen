package compaction

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 「应用到当前会话」的 system 指引必须原样跨压缩携带。
//
// 过去它没登记进块清单：一次 fullReplace 会把它喂进摘要器改写成一句转述，
// [已验证执行经验] 这个前缀从此消失，于是「移除指引」按前缀再也找不到那一行，
// 变成静默空操作；用户反复应用/移除还会在库里累加行。

const experienceGuidanceSample = buildmessage.BlockExperienceGuidance + " 周报整理\n1. 先读全部原始产出\n2. 导出文档"

func experienceGuidanceHist() []model.ChatMessage {
	return []model.ChatMessage{
		model.SystemMessage("你是助手"),
		model.SystemMessage(experienceGuidanceSample),
		model.UserMessage(strings.Repeat("原始需求 ", 60)),
		model.AssistantMessage(strings.Repeat("处理中 ", 60), nil),
		model.UserMessage(strings.Repeat("继续 ", 60)),
		model.AssistantMessage(strings.Repeat("完成 ", 60), nil),
		model.UserMessage("这轮做什么"),
	}
}

func countExactGuidance(ms []model.ChatMessage) int {
	n := 0
	for _, m := range ms {
		if m.Role == model.RoleSystem && m.Content == experienceGuidanceSample {
			n++
		}
	}
	return n
}

func TestExperienceGuidanceSurvivesBothCompactPaths(t *testing.T) {
	cases := []struct {
		name string
		req  buildmessage.Request
	}{
		{"fullReplace", buildmessage.Request{CharBudget: 100, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}},
		{"structural", buildmessage.Request{CharBudget: 100, HeadProtect: 1, TailRatio: 20, Summarizer: stubSummarizer{text: "摘要"}}},
	}
	c := NewDefaultCompactor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := c.Compact(experienceGuidanceHist(), tc.req)
			if got := countExactGuidance(out); got != 1 {
				t.Fatalf("指引应原样保留 1 条，实得 %d 条（丢了就不能撤销，重复了会撑爆上下文）\nout=%s",
					got, bsfJoinAll(out))
			}
		})
	}
}

func TestExperienceGuidanceIsNotFedToSummarizer(t *testing.T) {
	// 块必须被 splitBlocks 剔出摘要 feed，否则模型会把「必须遵守」的原句改写成转述。
	src := experienceGuidanceHist()
	carried := carriedExperienceGuidance(src)
	if len(carried) != 1 || carried[0].Content != experienceGuidanceSample {
		t.Fatalf("原样携带块没被辨认出来：%+v", carried)
	}
	feed, _, _ := splitBlocks(src, false)
	for _, m := range feed {
		if m.Content == experienceGuidanceSample {
			t.Fatal("指引混进了摘要 feed，下一轮会被改写成转述")
		}
	}
}

func TestExperienceGuidanceCarryIsDeduplicated(t *testing.T) {
	// 反复应用/移除会留下多条同内容行，原样全搬会每压一次翻一倍。
	src := []model.ChatMessage{
		model.SystemMessage(experienceGuidanceSample),
		model.SystemMessage(experienceGuidanceSample),
		model.UserMessage("继续"),
	}
	out := attachExperienceGuidance([]model.ChatMessage{model.UserMessage("头部")}, src, 0)
	if got := countExactGuidance(out); got != 1 {
		t.Fatalf("同内容指引应去重成 1 条，实得 %d", got)
	}
}

func TestExperienceGuidanceCompactsAcrossRounds(t *testing.T) {
	// 两条路径会交替发生；每一轮都必须把指引带回来，不能只在第一条路径上有。
	c := NewDefaultCompactor()
	hist := experienceGuidanceHist()
	for round := 0; round < 3; round++ {
		req := buildmessage.Request{CharBudget: 100, Summarizer: stubSummarizer{text: "摘要"}}
		if round%2 == 0 {
			req.CompactMode = buildmessage.CompactModeFullReplace
		} else {
			req.HeadProtect, req.TailRatio = 1, 20
		}
		out, _ := c.Compact(hist, req)
		if got := countExactGuidance(out); got != 1 {
			t.Fatalf("第 %d 轮之后指引丢了（%d 条）：\n%s", round+1, got, bsfJoinAll(out))
		}
		hist = out
	}
}
