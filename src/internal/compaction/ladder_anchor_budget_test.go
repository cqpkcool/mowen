package compaction

// 判据与预算必须同货币（2026-09-25 线上实测的错配）。
//
// 症状：面板显示 91.5%（117.1K/128K）而压缩器报「估算 93.2K、阈值 92.5K」，且**每轮都在压**
// （context_compactions 第 5/6/8/9/10 轮全部 reason=overBudget、真的动了手），但每轮只省几百
// —— 第 10 轮丢 7 条消息省 314 token，第 9 轮直接 blocked=would_grow 丢 0 条、还白烧 2 次摘要调用。
//
// 成因不在阶梯不肯压，而在**两套货币**：判据那一份是 `纯估算 + 锚点增量`（anchorTo，实测增量
// ~23K），而引擎的目标 `historyBudget` 只减固定段、不减那份增量。于是第 3 级把历史压到裸阈值
// 就再也压不动，判据读数却仍高出一个锚点增量 ⇒ 阶梯在定义上不可能达标 ⇒ 每轮一路走到第 4 级。
// 实测比值四轮稳定在 1.238 / 1.251 / 1.262 / 1.259（启发式对 ASCII 取 0.25 而这份载荷 96.8% 是
// ASCII），所以这不是偶发，是稳态。
//
// 这里三格 + 一格端到端 + 一格第 4 级：① 没有锚点时整条阶梯一次都不许动（证明动因是锚点，不是数据本身超线）；
// ② 有锚点时第 3 级拿到的历史预算必须等于「阈值 − 固定段 − 锚点增量」；③ 换一份锚点增量，
// 预算必须**一一对冲**（这条不引用被测公式，只比两次读数之差 ⇒ 拿实现反推的断言打不掉它）；
// ④ 真引擎（不打桩）跑同一份数据：必须停在第 3 级、一次摘要都不烧；
// ⑤ 第 4 级那一处换算同样要减增量（两处调用各一格，只改一处时另一格必须红）。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

func TestLadder_HistoryBudgetSharesTheJudgeCurrency(t *testing.T) {
	c := ladderCfg(t, 100_000, 0.85, 100) // 阈值 85_000
	tools := toolArray(strings.Repeat("t", 4000))

	run := func(t *testing.T, anchor, anchorBase int) (*ladderBoth, int, int, Report) {
		t.Helper()
		// 每格重新造一份：CompactPass 会就地换掉 *Messages，共用一个变量会让 ③ 拿到 ② 压完的那份。
		msgs := chatter(18, 2000)
		both := &ladderBoth{
			mid:   []model.ChatMessage{model.UserMessage(markerMid)},
			build: []model.ChatMessage{model.UserMessage(markerBuild)},
		}
		in := PassInput{State: NewState(c), Cfg: c, SessionID: "s-anchor", Round: 1,
			Messages: &msgs, SystemPrompt: "SYS", Tools: tools, Build: both,
			Anchor: anchor, AnchorBase: anchorBase,
			Summarizer: countingSumm{calls: new(int)}}
		fixedEst := buildmessage.EstimateRequestTokens(in.load(nil))
		rep := New().CompactPass(in)
		return both, rep.Threshold, fixedEst, rep
	}

	// ① 没有锚点：这份数据本身离阈值还很远，阶梯一次都不该动。
	both, threshold, fixedEst, rep := run(t, 0, 0)
	if both.midN != 0 || both.buildN != 0 || rep.Acted {
		t.Fatalf("无锚点时不该动手：midN=%d buildN=%d acted=%v", both.midN, both.buildN, rep.Acted)
	}
	if threshold != 85_000 || fixedEst <= 0 {
		t.Fatalf("夹具不成立：threshold=%d fixedEst=%d（固定段必须非零，否则②那格减不出差别）", threshold, fixedEst)
	}

	// ② 锚点增量 55_000：第 3 级的历史预算必须已经把它扣掉。
	both, threshold, fixedEst, rep = run(t, 92_000, 37_000)
	if both.midN != 1 {
		t.Fatalf("判据读数 92K 已越过阈值，第 3 级必须一试：midN=%d acted=%v blocked=%q", both.midN, rep.Acted, rep.Blocked)
	}
	want := threshold - fixedEst - 55_000
	if both.midReq.TokenBudget != want {
		t.Fatalf("第 3 级历史预算=%d，期望 阈值−固定段−锚点增量=%d（阈值 %d 固定段 %d）",
			both.midReq.TokenBudget, want, threshold, fixedEst)
	}
	if both.midReq.TokenBudget <= 0 {
		t.Fatalf("预算被扣成非正数，夹具失效：%d", both.midReq.TokenBudget)
	}

	// ③ 换一份锚点增量（49_000）：预算必须**一一对冲**，且与②合起来满足同一个不变式。
	both2, threshold2, fixedEst2, _ := run(t, 86_000, 37_000)
	if both2.midN != 1 {
		t.Fatalf("锚点增量 49K 时第 3 级也该一试：midN=%d", both2.midN)
	}
	if d := both.midReq.TokenBudget - both2.midReq.TokenBudget; d != 49_000-55_000 {
		t.Fatalf("锚点增量多了 6_000 而预算变了 %d：两者没有一一对冲（预算仍按裸阈值算就是这种形状）", d)
	}
	if both2.midReq.TokenBudget+49_000 != threshold2-fixedEst2 {
		t.Fatalf("预算 + 锚点增量 必须等于 阈值−固定段：%d+%d ≠ %d−%d",
			both2.midReq.TokenBudget, 49_000, threshold2, fixedEst2)
	}
}

// TestLadder_AnchoredPassStopsAtDropMid 端到端（引擎不打桩）：对齐之后阶梯必须停在第 3 级，
// 而不是像线上那样一路走到第 4 级、每轮白烧摘要调用（实测 summaryCalls=2）。
//
// 这一格是那条症状的直接对照：预算没减锚点增量时，第 3 级「压不动也达标」的假象会让阶梯继续
// 往上走；减了之后第 3 级真的把历史压进预算，判据读数落回阈值以下，第 4 级根本不该被调用。
func TestLadder_AnchoredPassStopsAtDropMid(t *testing.T) {
	c := ladderCfg(t, 100_000, 0.85, 100)
	tools := toolArray(strings.Repeat("t", 4000))
	msgs := chatter(18, 2000)
	before := len(msgs)

	summCalls := 0
	in := PassInput{State: NewState(c), Cfg: c, SessionID: "s-anchor-e2e", Round: 1,
		Messages: &msgs, SystemPrompt: "SYS", Tools: tools,
		Anchor: 92_000, AnchorBase: 37_000, // 增量 55_000：与上面同一份口径
		Summarizer: countingSumm{calls: &summCalls}}
	rep := New().CompactPass(in)

	if rep.Stage != StageDropMid {
		t.Fatalf("必须停在第 3 级，got stage=%q acted=%v blocked=%q", rep.Stage, rep.Acted, rep.Blocked)
	}
	if summCalls != 0 {
		t.Fatalf("停在第 3 级却烧了 %d 次摘要调用：阶梯又走到第 4 级了（预算没和判据同货币）", summCalls)
	}
	if len(msgs) >= before {
		t.Fatalf("第 3 级必须真的删掉中段：before=%d after=%d", before, len(msgs))
	}
	// 收敛判据：压完之后**判据读数**（纯估算 + 锚点增量）必须落回阈值以下。
	anchored := anchorTo(buildmessage.EstimateRequestTokens(in.load(msgs)), in.Anchor, in.AnchorBase)
	if anchored > rep.Threshold {
		t.Fatalf("压完的判据读数 %d 仍高于阈值 %d：阶梯达不到自己的停止条件，下一轮必然重压",
			anchored, rep.Threshold)
	}
}

// TestLadder_Level4BudgetSharesTheJudgeCurrency 第 4 级那一处换算也必须减锚点增量。
//
// 单独一格而不是顺手覆盖：第 3、4 级各有**一处** historyBudget 调用，只改其中一处时
// 「阶梯停在第 3 级」那条端到端是绿的（另一处根本没跑）。这里刻意让第 3 级的产物**变大**
// （被 would_grow 退回），逼阶梯走到第 4 级，再看它拿到的预算。
//
// 这一格同时钉住症状的另一半：线上每轮白烧 2 次摘要调用，正是因为第 4 级按裸阈值压完
// 仍不达标 ⇒ 下一轮判据又成立 ⇒ 又烧一次。
func TestLadder_Level4BudgetSharesTheJudgeCurrency(t *testing.T) {
	c := ladderCfg(t, 100_000, 0.85, 100)
	tools := toolArray(strings.Repeat("t", 4000))
	msgs := chatter(18, 2000)

	// 第 3 级给一份**比输入更大**的产物：它必然不被采纳，第 4 级才有机会跑。
	both := &ladderBoth{
		mid:   append(chatter(24, 2000), model.UserMessage(markerMid)),
		build: []model.ChatMessage{model.UserMessage(markerBuild)},
	}
	in := PassInput{State: NewState(c), Cfg: c, SessionID: "s-anchor-l4", Round: 1,
		Messages: &msgs, SystemPrompt: "SYS", Tools: tools, Build: both,
		Anchor: 92_000, AnchorBase: 37_000,
		Summarizer: countingSumm{calls: new(int)}}
	fixedEst := buildmessage.EstimateRequestTokens(in.load(nil))
	rep := New().CompactPass(in)

	if both.midN != 1 || both.buildN != 1 {
		t.Fatalf("夹具没造出来：第 3 级该试而被退回、第 4 级该接手，midN=%d buildN=%d stage=%q",
			both.midN, both.buildN, rep.Stage)
	}
	if rep.Stage != StageSummarizeAll {
		t.Fatalf("第 4 级必须被采纳，got stage=%q", rep.Stage)
	}
	want := rep.Threshold - fixedEst - 55_000
	if want <= 0 {
		t.Fatalf("夹具失效：阈值 %d 固定段 %d 减不出正预算", rep.Threshold, fixedEst)
	}
	if both.buildReq.TokenBudget != want {
		t.Fatalf("第 4 级历史预算=%d，期望 阈值−固定段−锚点增量=%d", both.buildReq.TokenBudget, want)
	}
}
