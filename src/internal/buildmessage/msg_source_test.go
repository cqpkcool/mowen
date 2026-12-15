package buildmessage

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件钉的是「这条提交消息是谁造的」那把尺（MessageSource）。
//
// 它治的缺陷有具体形状：调试面板过去只按角色判来源，role=system 一律贴 config:system_prompt，
// 于是 [工作台账] / [已读文件] / [任务进度] 这些每轮变动的注入块，与真正的系统提示词共用同一枚
// 标签——面板上看着都是「系统」，读的人分不出哪条是配置、哪条是压缩刚造的。

// expectedBlockSources 逐条点名：每种注入块各有一枚自己的标签。
//
// 为什么是双向集合而不是「数量 ≥ N」：新增一种块时这条会红，而红得有意义——它点名了缺的那一条，
// 而不是只报「数目不对」。多写一条（表里有、判据没有）同样判红。
var expectedBlockSources = map[string]string{
	BlockSummary:     SrcSummary,
	BlockLedger:      SrcLedger,
	BlockReads:       SrcReads,
	BlockQueries:     SrcQueries,
	BlockTodo:        SrcTodo,
	BlockConstraints: SrcConstraints,
	BlockCompacted:   SrcCompacted,
	BlockExperienceGuidance: SrcExperience,
	BlockUserMemory:  SrcUserMemory,
	BlockAnchor:      SrcAnchor,
	BlockRecall:      SrcRecall,
}

// TestMessageSource_EveryBlockGetsItsOwnLabel 注入块的头部必须各自映射到互不相同的标签。
//
// 正对照：断言「标签互不相同」而不是只断言「非空」——把整张表都返回同一个字符串的实现
// 照样能满足「非空」，而那正是本条要修的病。
func TestMessageSource_EveryBlockGetsItsOwnLabel(t *testing.T) {
	seen := map[string]string{}
	for prefix, want := range expectedBlockSources {
		got := MessageSource(model.SystemMessage(prefix + " 正文"))
		if got != want {
			t.Errorf("%s 的来源标注应为 %q，实际 %q", prefix, want, got)
		}
		if other, dup := seen[got]; dup {
			t.Errorf("%s 与 %s 共用同一枚标签 %q：面板上又分不开了", prefix, other, got)
		}
		seen[got] = prefix
	}
	for _, e := range injectedBlockSources {
		if expectedBlockSources[e.prefix] != e.source {
			t.Errorf("判据表里 %s → %q 与逐条点名的期望不符（漏登记或写错标签）", e.prefix, e.source)
		}
	}
	if len(injectedBlockSources) != len(expectedBlockSources) {
		t.Fatalf("判据表 %d 条、期望 %d 条：两侧成员对不上，必有一侧漏了某种块",
			len(injectedBlockSources), len(expectedBlockSources))
	}
}

// TestMessageSource_OnlyHeadPrefixCounts 块头部必须**只在开头**命中才算这块。
//
// 这条是变异靶子：把判据从 HasPrefix 换成 Contains，下面那条「正文里提到别的块」就会红。
// 现实里这种误判很贵——摘要正文常写着「已完成项见 [任务进度]」，按 Contains 判它就成了进度块。
func TestMessageSource_OnlyHeadPrefixCounts(t *testing.T) {
	if got := MessageSource(model.SystemMessage("你是一位开发员。续做前请先看 [任务进度]。")); got != SrcSystemPrompt {
		t.Errorf("正文里提到块头部，不该被当成那块本身（got %q）", got)
	}
	if got := MessageSource(model.SystemMessage("  " + BlockTodo + " 带缩进的副本")); got != SrcTodo {
		t.Errorf("带前导空白的注入块应仍认得（与 MemoryBlockKind 同口径），got %q", got)
	}
}

// TestMessageSource_NonSystemRoles 系统提示词与注入块之外，只有 tool 能凭角色定案；
// user / assistant 必须返回空串——它们是「按位置才判得出」的那一档，交给调用方。
func TestMessageSource_NonSystemRoles(t *testing.T) {
	cases := []struct {
		role, want string
	}{
		{model.RoleTool, SrcToolResult},
		{model.RoleUser, ""},
		{model.RoleAssistant, ""},
		{model.RoleNotice, ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := MessageSource(model.ChatMessage{Role: c.role, Content: "任意内容"}); got != c.want {
			t.Errorf("role=%q 的来源标注应为 %q，实际 %q", c.role, c.want, got)
		}
	}
}

// TestBlockHeaderLiteralsAreBracketed 压缩族头部必须带右中括号，记忆族必须不带。
//
// 为什么单独钉形状：compaction 那条静态围栏（TestBlockCatalogIsComplete）解别名时按
// `"[…]"` 认头部，头部一旦改了写法（少个右括号），那条围栏会在空集上假绿。
func TestBlockHeaderLiteralsAreBracketed(t *testing.T) {
	for _, p := range []string{BlockSummary, BlockLedger, BlockReads, BlockQueries,
		BlockTodo, BlockConstraints, BlockCompacted} {
		if len(p) < 3 || p[0] != '[' || p[len(p)-1] != ']' {
			t.Errorf("压缩族头部 %q 不是 [xxx] 形状", p)
		}
	}
	for _, p := range []string{BlockUserMemory, BlockAnchor, BlockRecall} {
		if len(p) < 2 || p[0] != '[' || p[len(p)-1] == ']' {
			t.Errorf("记忆族头部 %q 不是 [xxx 形状（它后面还跟着「 · 说明]」）", p)
		}
	}
}
