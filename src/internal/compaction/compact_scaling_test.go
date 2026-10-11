package compaction_test

// 一次压缩的「扫了多少个元素」必须是可断言的量（优化方案 §1.7）。
//
// 为什么用注入的 token 估算器计数，而不是测耗时或给内部循环加计数器：
//   - 引擎里每一次「把整条列表重看一遍」都要问估算器，问的次数就是元素访问量，
//     与机器快慢无关（耗时断言在负载机上必抖）；
//   - 为测试往生产里塞计数器，正是 D-4 刚清掉的那类东西。
//
// `compaction.NewDefaultCompactor(est)` 是本来就存在的扩展点（工厂注释写明可注入定制估算器），
// 这里只是把它用来观测，不是为测试新开的缝。估算器本身**仍用 buildmessage.EstimateTokens**，
// 只加一层计数 —— 换算法就等于换预算，测的就不再是线上那条丢弃路径。

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/compaction"
)

// scalingHistory pairs 组 user/assistant，每组规模固定（内容多长决定越线多少）。
func scalingHistory(pairs int) []model.ChatMessage {
	hist := make([]model.ChatMessage, 0, pairs*2)
	for i := 0; i < pairs; i++ {
		hist = append(hist,
			model.UserMessage(fmt.Sprintf("q%d %s", i, strings.Repeat("需", 60))),
			model.AssistantMessage(fmt.Sprintf("a%d %s", i, strings.Repeat("答", 60)), nil))
	}
	return hist
}

// scalingRequest 预算按规模给：历史翻倍时预算也翻倍 ⇒ 线性实现的访问量恰好 ≈2 倍。
func scalingRequest(pairs int) buildmessage.Request {
	return buildmessage.Request{
		TokenBudget: pairs, HeadProtect: 3, TailRatio: 20, ToolResultMax: 4000,
		CompactMode: buildmessage.CompactModeHeadTail,
	}
}

// compactWithEstimatorCalls 跑一次真实引擎压缩，返回（留下的条数, 估算器被问了几次）。
func compactWithEstimatorCalls(pairs int) (int, int) {
	calls := 0
	est := func(s string) int {
		calls++
		return buildmessage.EstimateTokens(s)
	}
	out, _ := compaction.NewDefaultCompactor(est).Compact(scalingHistory(pairs), scalingRequest(pairs))
	return len(out), calls
}

// TestCompactElementVisitsAreLinear 历史翻倍 ⇒ 访问量至多翻倍（二次方实现是翻四倍）。
//
// 比值上界取 3：线性实现实测 ≈2.0，而 D-3 那半条没修的循环给出 ≈4.0。
// 中间那点余量留给保护区边界与注入块随规模的变化，不是留给二次方路径的。
func TestCompactElementVisitsAreLinear(t *testing.T) {
	const base = 400
	_, small := compactWithEstimatorCalls(base)
	_, big := compactWithEstimatorCalls(base * 2)
	if small == 0 {
		t.Fatal("估算器一次都没被调用：这条围栏没在观测任何东西")
	}
	// 两个数一起打出来：这条测的是复杂度上界，出问题时第一个问题就是"到底是哪一级规模涨歪的"。
	t.Logf("元素访问量：%d 条→%d 次，%d 条→%d 次，比值 %.2f", base*2, small, base*4, big, float64(big)/float64(small))
	if ratio := float64(big) / float64(small); ratio > 3 {
		t.Fatalf("一次压缩的元素访问量随历史规模超线性：%d 条→%d 次，%d 条→%d 次，比值 %.1f（线性应 ≈2）",
			base*2, small, base*4, big, ratio)
	}
}

// TestCompactScalingFixtureReallyDrops 上面那条的阳性对照：夹具必须**真的**在丢弃。
//
// 预算给得宽（或历史短）时 Compact 走"远在预算内，原样返回"那条早退分支，访问量与规模
// 严格成正比、比值 2.0，二次方实现同样能过 —— 一条永远不会跑到丢弃循环的上界围栏，
// 守住的只是它自己没被触发这件事。
func TestCompactScalingFixtureReallyDrops(t *testing.T) {
	const pairs = 400
	hist := scalingHistory(pairs)
	out, rpt := compaction.NewDefaultCompactor().Compact(hist, scalingRequest(pairs))
	if len(out) >= len(hist)/2 {
		t.Fatalf("夹具没有真的丢弃大半历史（%d → %d），上界用例走的是早退分支", len(hist), len(out))
	}
	if !rpt.Truncated {
		t.Fatal("夹具未触发压缩，Truncated=false ⇒ 上界用例是空转")
	}
}
