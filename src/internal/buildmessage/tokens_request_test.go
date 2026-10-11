package buildmessage

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件钉的是**整份请求**的读数口径（RequestLoad / EstimateRequestTokens / RequestChars /
// RequestLoadOf 四件套），它是压缩判据与「上下文用量」面板共用的那一份数。
//
// 为什么要单独钉：一次真实提交里 messages 只占一半不到（截图那一格：判据数到的 47.9K 只是
// messages，实际提交 76.7K）。任何一维被漏掉，面板与判据就会重新分家。

func toolSpecsOf(desc string) jsonx.Array {
	a := jsonx.NewArray()
	a.Add(jsonx.NewObject().Put("type", "function").Put("function",
		jsonx.NewObject().Put("name", "run").Put("description", desc).Put("parameters", "{}")))
	return a
}

// TestEstimateRequestTokens_SumsThreeSegments 三段都必须进数：去掉任何一段，读数必须变小。
// 变异对照：EstimateRequestTokens 里少加一项 ⇒ 对应的「必须更小」变红。
func TestEstimateRequestTokens_SumsThreeSegments(t *testing.T) {
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("u", 800))}
	tools := toolSpecsOf(strings.Repeat("t", 1200))
	sys := strings.Repeat("s", 400)

	whole := EstimateRequestTokens(RequestLoad{System: sys, Tools: tools, Messages: msgs})
	onlyMsgs := EstimateRequestTokens(RequestLoad{Messages: msgs})
	if got := EstimateMessagesTokens(msgs); onlyMsgs != got {
		t.Fatalf("只有 messages 时应等于 messages 段的 %d，实际 %d", got, onlyMsgs)
	}
	noTools := EstimateRequestTokens(RequestLoad{System: sys, Messages: msgs})
	noSys := EstimateRequestTokens(RequestLoad{Tools: tools, Messages: msgs})
	for name, less := range map[string]int{"tools": noTools, "system": noSys} {
		if less >= whole {
			t.Fatalf("少了 %s 段的读数没有变小（%d vs 整份 %d）：%s 那一维没进判据", name, less, whole, name)
		}
	}
	want := EstimateTokens(sys) + EstimateTokens(tools.JSON()) + EstimateMessagesTokens(msgs)
	if whole != want {
		t.Fatalf("整份读数应为三段之和 %d，实际 %d", want, whole)
	}
	if whole <= onlyMsgs {
		t.Fatalf("挂上 tools/system 后水位没有上升：%d → %d", onlyMsgs, whole)
	}
}

// TestEstimateRequestTokens_UsesSingleCoefficient 整份口径仍是 EstimateTokens 那一套系数：
// 中文按 1 token/字，绝不能再引入第二套换算（面板 rune/2.5、压缩器字节/4 就是当年的三个数对不上）。
func TestEstimateRequestTokens_UsesSingleCoefficient(t *testing.T) {
	ascii := strings.Repeat("a", 200) // 200 字 → 50 token
	cjk := strings.Repeat("中", 3)     // 3 字 → 3 token
	for name, tc := range map[string]struct {
		in   RequestLoad
		want int
	}{
		"system":   {RequestLoad{System: ascii}, 50},
		"messages": {RequestLoad{Messages: []model.ChatMessage{model.UserMessage(ascii)}}, 50},
		"cjk":      {RequestLoad{Messages: []model.ChatMessage{model.UserMessage(cjk)}}, 3},
	} {
		if got := EstimateRequestTokens(tc.in); got != tc.want {
			t.Fatalf("%s 段系数应为 %d，实际 %d", name, tc.want, got)
		}
	}
}

// TestSubmitsToModel_SkipsDisplayOnlyRoles notice / error / 空角色三条只展示、从不提交
// （ToJSON 与 Normalize 都是这个谓词），因此既不计 token 也不计字符。
// 变异对照：把 submitsToModel 改成恒 true ⇒ notice 那一格读数不为 0，本用例变红。
func TestSubmitsToModel_SkipsDisplayOnlyRoles(t *testing.T) {
	hidden := []model.ChatMessage{
		model.NewChatMessage(model.RoleNotice, strings.Repeat("n", 900)),
		model.NewChatMessage(model.RoleError, strings.Repeat("e", 900)),
		model.NewChatMessage("", strings.Repeat("b", 900)),
	}
	load := RequestLoad{Messages: hidden}
	if got := EstimateRequestTokens(load); got != 0 {
		t.Fatalf("只展示不进模型上下文的消息不该计数，实际 %d", got)
	}
	if sys, tools, msgs := RequestChars(load); sys+tools+msgs != 0 {
		t.Fatalf("只展示的消息不该进字符读数，实际 %d/%d/%d", sys, tools, msgs)
	}
	sent := []model.ChatMessage{
		model.UserMessage("u1"),
		model.AssistantMessage("a1", []model.ToolCall{{ID: "t1", Name: "run", Arguments: `{"p":1}`}}),
		model.ToolMessage("t1", "run", "r1"),
	}
	if got := EstimateRequestTokens(RequestLoad{Messages: append(append([]model.ChatMessage{}, sent...), hidden...)}); got != EstimateRequestTokens(RequestLoad{Messages: sent}) {
		t.Fatalf("混入只展示消息后读数变了：%d vs %d", got, EstimateRequestTokens(RequestLoad{Messages: sent}))
	}
}

// TestRequestChars_PerSegmentCounted 每段各数各的：面板三格必须能对上提交的真实载荷。
// messages 段含 Reasoning 与工具调用参数（thinking 模型的回传载荷曾整块被漏算）。
func TestRequestChars_PerSegmentCounted(t *testing.T) {
	tools := toolSpecsOf("执行一条命令")
	msgs := []model.ChatMessage{
		model.UserMessage("你好"),
		model.AssistantMessage("想了很久", []model.ToolCall{{ID: "t1", Name: "run", Arguments: `{"cmd":"ls"}`}}),
		model.NewChatMessage(model.RoleNotice, "这条不会提交"),
	}
	load := RequestLoad{System: "你是助手", Tools: tools, Messages: msgs}
	sysChars, toolChars, msgChars := RequestChars(load)
	if sysChars != utf8.RuneCountInString("你是助手") {
		t.Fatalf("system 段字符应为 %d，实际 %d", utf8.RuneCountInString("你是助手"), sysChars)
	}
	if toolChars != utf8.RuneCountInString(tools.JSON()) {
		t.Fatalf("tools 段应按序列化后的体量数（%d），实际 %d", utf8.RuneCountInString(tools.JSON()), toolChars)
	}
	wantMsg := utf8.RuneCountInString("你好") + utf8.RuneCountInString("想了很久") + utf8.RuneCountInString(`{"cmd":"ls"}`)
	if msgChars != wantMsg {
		t.Fatalf("messages 段应为 %d（含工具调用参数、不含只展示消息），实际 %d", wantMsg, msgChars)
	}
	// 无工具时不能凭空数出 "null" 之类的占位串。
	if _, tc0, _ := RequestChars(RequestLoad{Messages: msgs}); tc0 != 0 {
		t.Fatalf("没有工具声明时 tools 段应为 0，实际 %d", tc0)
	}
}

// TestRequestLoadOf_RoundTripsBuiltRequest 从已组装好的请求反推三段：系统块是被前置注入到
// Messages[0] 的，拆回来后「组装前算的」与「提交前复核的」必须是同一个数，且不能重复计数。
func TestRequestLoadOf_RoundTripsBuiltRequest(t *testing.T) {
	const sys = "你是长期运行的助手"
	tools := toolSpecsOf(strings.Repeat("t", 500))
	hist := []model.ChatMessage{model.UserMessage("做一件事"), model.AssistantMessage("做好了", nil)}
	// 组装前的三份分开载荷。
	before := EstimateRequestTokens(RequestLoad{System: sys, Tools: tools, Messages: hist})

	req, err := NewOptimizedBuilder().BuildRequest(hist, Request{SystemPrompt: sys, ToolSpecs: tools})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) == 0 || req.Messages[0].Role != model.RoleSystem {
		t.Fatalf("BuildRequest 应把系统提示前置注入 Messages[0]，实际首条角色 %q", req.Messages[0].Role)
	}
	load := RequestLoadOf(req)
	if load.System != sys {
		t.Fatalf("反推应把系统块拆成 System，实际 %q", firstRunes(load.System, 20))
	}
	if len(load.Messages) != len(hist) {
		t.Fatalf("拆出系统块后 messages 段应回到 %d 条，实际 %d 条", len(hist), len(load.Messages))
	}
	if load.Messages[0].Role == model.RoleSystem {
		t.Fatalf("messages 段不该还留着系统块（会被数两次）")
	}
	if got := EstimateRequestTokens(load); got != before {
		t.Fatalf("反推的整份读数应与组装前一致（%d），实际 %d", before, got)
	}
}

// TestRequestLoadOf_NoSystemPrefixAndNil 没有系统块的请求（画布上直接提交的裸请求）与 nil：
// 都必须原样拆出 messages、System 留空，绝不吞掉首条。
func TestRequestLoadOf_NoSystemPrefixAndNil(t *testing.T) {
	if got := RequestLoadOf(nil); got.System != "" || len(got.Messages) != 0 || len(got.Tools) != 0 {
		t.Fatalf("nil 请求应拆成零值载荷，实际 %+v", got)
	}
	msgs := []model.ChatMessage{model.UserMessage("q")}
	req := &model.ChatRequest{Messages: msgs, Tools: toolSpecsOf("d")}
	load := RequestLoadOf(req)
	if load.System != "" || len(load.Messages) != 1 {
		t.Fatalf("无系统块时 System 应为空、messages 应原样 1 条，实际 System=%q 条数=%d", load.System, len(load.Messages))
	}
	if load.Messages[0].Content != "q" {
		t.Fatalf("首条被吞掉了，实际 %q", load.Messages[0].Content)
	}
	if want := EstimateTokens(req.Tools.JSON()) + EstimateMessagesTokens(msgs); EstimateRequestTokens(load) != want {
		t.Fatalf("无系统块的整份读数应为 %d，实际 %d", want, EstimateRequestTokens(load))
	}
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
