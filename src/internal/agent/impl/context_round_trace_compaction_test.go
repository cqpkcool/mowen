package impl

// 本文件守护「逐轮明细里有压缩那一格」（评审 D-6 / 方案 §1.4）：
// 一次 ModelStep 结束时必须把**这一轮**两条压缩路径的读数写进 round_traces.compaction_json。
//
// 为什么单独一份：这条要求的不是「压缩有没有发生」（context_compactions / messages_compactions
// 各自有用例），而是「事后翻这一轮能不能看出动没动手」。落库链路有四手
// （读数成形 → recordRoundTrace → 实体字段 → INSERT 的列），任何一手漏掉都不报错，
// 面板上的表现就是那一格永远空着，而所有单测全绿。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/compaction"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// onlyRoundTrace 取出本轮唯一那条逐轮追踪行。
func onlyRoundTrace(t *testing.T, probe *usageProbeDao) *daosvc.RoundTrace {
	t.Helper()
	if len(probe.roundTraces) != 1 {
		t.Fatalf("一次 ModelStep 应落一条逐轮追踪，got %d", len(probe.roundTraces))
	}
	return probe.roundTraces[0]
}

// readingOf 把那一格解析成结构：库里存的是文本，断言要吃结构，否则「键名打错」这一类
// 最常见的坏法（面板读不到）会被整串字符串相等掩盖成一条看不懂的 diff。
func readingOf(t *testing.T, rt *daosvc.RoundTrace) jsonx.Object {
	t.Helper()
	if strings.TrimSpace(rt.CompactionJSON) == "" {
		t.Fatal("compaction_json 是空的：这一轮的压缩读数没落库")
	}
	o := jsonx.ParseObject(rt.CompactionJSON)
	if o == nil {
		t.Fatalf("compaction_json 不是合法 JSON: %s", rt.CompactionJSON)
	}
	return o
}

// TestRoundTrace_RecordsBothCompactionLegs 两条路各留一份读数，且各说各的话。
//
// history 与 submit 是两个作用对象（内存里的历史 / 真的发出去那份请求），合并成一个数就会
// 把两次搬运算成一次。这里两条路都没越线（预算给到 200000），所以两处都该是 acted=false
// 加同一个拦下它的原因，而阈值来自**当次生效配置**（worker 覆盖后），不是全局默认。
func TestRoundTrace_RecordsBothCompactionLegs(t *testing.T) {
	st, probe := newUsageProbeSession(t,
		`{"contextTokenBudget":200000,"contextCompactTriggerPercent":0.85,"contextMaxTokens":128000}`, 1234)
	defer st.Close()
	st.messages = append(st.messages, model.UserMessage(strings.Repeat("历", 200)))

	if _, err := st.ModelStep("go"); err != nil {
		t.Fatalf("ModelStep 失败: %v", err)
	}

	reading := readingOf(t, onlyRoundTrace(t, probe))
	hist, sub := reading.Obj("history"), reading.Obj("submit")
	if hist == nil || sub == nil {
		t.Fatalf("两条路都要各留一份读数，got %s", reading.JSON())
	}
	for name, v := range map[string]jsonx.Object{"history": hist, "submit": sub} {
		if v.Bool("acted") {
			t.Fatalf("%s：预算 200000 不该动手", name)
		}
		if v.Str("blocked") != compaction.BlockedNotDue {
			t.Fatalf("%s：未动手的原因应是 not_due，got %q", name, v.Str("blocked"))
		}
		if v.Int("threshold") != 170000 {
			t.Fatalf("%s：阈值应是当次生效的 200000×0.85，got %d", name, v.Int("threshold"))
		}
		if v.Int("estBefore") <= 0 {
			t.Fatalf("%s：水位读数必须是真的（0 = 判据压根没算过）", name)
		}
	}
	// 两份读数描述的不是同一份数据：提交那份额外带着系统提示、召回块与全量工具声明。
	// 只断言「两处都有数」的话，submit 被写成 history 的副本也照样绿——所以钉住二者不等。
	if hist.Int("estBefore") == sub.Int("estBefore") {
		t.Fatalf("history 与 submit 的读数应来自两份不同的数据（同一个数 = 其中一条路抄了另一条）：%d",
			hist.Int("estBefore"))
	}
}

// TestRoundTrace_ReadingFollowsTheLegThatActed 只有真动手那条路记 acted/stage。
//
// 触发方式沿用上下文里那条「靠锚点越线」的夹具：会话侧压的是内存历史、不吃锚点，
// 于是这一轮越线的必然只有提交侧。这一条钉的正是「谁动的手」——若两条路共享一份读数，
// 这里会看到 history 也 acted=true，而它什么都没做。
func TestRoundTrace_ReadingFollowsTheLegThatActed(t *testing.T) {
	st, probe := newUsageProbeSession(t,
		`{"contextTokenBudget":1000,"contextCompactTriggerPercent":0.85,"contextMaxTokens":128000}`, 4000)
	defer st.Close()
	probe.preset = &daosvc.ContextUsageRow{SessionID: "s1", SentTokens: 4000, EstBefore: 1000, EstAfter: 4000}
	st.agent.compactBuilder = &forcedShrinkBuilder{}
	for i := 0; i < 4; i++ {
		st.messages = append(st.messages,
			model.UserMessage("q"+strings.Repeat("问", 20)),
			model.AssistantMessage("a"+strings.Repeat("答", 20), nil))
	}

	if _, err := st.ModelStep(""); err != nil {
		t.Fatalf("ModelStep 失败: %v", err)
	}
	reading := readingOf(t, onlyRoundTrace(t, probe))
	sub := reading.Obj("submit")
	if sub == nil {
		t.Fatalf("缺 submit 读数: %s", reading.JSON())
	}
	if !sub.Bool("acted") {
		t.Fatalf("提交侧越线后 acted 应为 true（先确认夹具真的动手了：本条依赖上一条同款锚点触发）")
	}
	if sub.Str("stage") != compaction.StageSummarizeAll {
		t.Fatalf("stage 应停在被采纳的最后一级，got %q", sub.Str("stage"))
	}
	if sub.Int("estAfter") >= sub.Int("estBefore") {
		t.Fatalf("动手后应留下变小的两个数：%d→%d", sub.Int("estBefore"), sub.Int("estAfter"))
	}
	if sub.Str("reason") != compaction.ReasonOverBudget {
		t.Fatalf("按阈值动手应记 overBudget，got %q", sub.Str("reason"))
	}
}

// TestRoundTrace_NoReadingWhenCompactionNeverRan 那一条路没跑，就不该在 JSON 里出现它的键。
//
// 「没跑过」与「跑了但没动手」必须在数据上长得不一样：后者带 blocked（那是「为什么没压」的全部答案），
// 前者压根没有这个键。合成一个空对象就抹掉了这条区别，面板上会显示成「判了、没压」。
func TestRoundTrace_NoReadingWhenCompactionNeverRan(t *testing.T) {
	if got := roundCompactionReading(nil, nil); got != "{}" {
		t.Fatalf("两条路都没跑过时应是空对象（而不是 null 或残缺键）：%s", got)
	}
	blocked := &compaction.Report{Mode: compaction.ModeAuto, Blocked: compaction.BlockedNotDue, Threshold: 850}
	rolled := &compaction.Report{Mode: compaction.ModeAuto, Blocked: compaction.BlockedWouldGrow, WouldBeAfter: 9999}
	only := jsonx.ParseObject(roundCompactionReading(blocked, nil))
	if only == nil {
		t.Fatal("读数不是合法 JSON")
	}
	if !only.Has("history") || only.Has("submit") {
		t.Fatalf("键必须只出现在真跑过的那条路上: %s", only.JSON())
	}
	if only.Obj("history").Str("blocked") != compaction.BlockedNotDue {
		t.Fatalf("未动手的原因要落库（那是「为什么没压」的全部答案）: %s", only.Obj("history").JSON())
	}
	// 两条都跑过时各占一个键，且字段互不串味。
	both := jsonx.ParseObject(roundCompactionReading(blocked, rolled))
	submit := both.Obj("submit")
	if submit.Int("wouldBeAfter") != 9999 {
		t.Fatalf("被回滚掉的那份有多大要单独记（est_after 的口径是**真的发出去**那份）: %s", submit.JSON())
	}
	if both.Obj("history").Has("wouldBeAfter") {
		t.Fatalf("wouldBeAfter 只在真有值时才出现，got %s", both.Obj("history").JSON())
	}
	if submit.Str("blocked") != compaction.BlockedWouldGrow || both.Obj("history").Str("blocked") != compaction.BlockedNotDue {
		t.Fatalf("两条路各自的原因不能串味: %s", both.JSON())
	}
}
