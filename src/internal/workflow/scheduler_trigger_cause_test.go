package workflow

import (
	"strings"
	"testing"
	"time"
)

// 这一族判据钉 N-5：写法合法却永不命中的 cron（例如「0 0 30 2 *」——2 月 30 日不存在）。
// 旧实现到这里直接 return 0，**连已设的间隔都不看**，于是那条工作流静默永不触发；
// 保存校验又只查语法（它语法是好的），不会拒绝保存 ⇒ 用户配完看不出任何问题。
// 现在的形状：能按间隔跑就按间隔跑 + 病因点名；没间隔就直说「这一条不会自动触发」。

func autoWf(cron string, intervalSec int) *Workflow {
	return &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerAuto,
		Cron: cron, IntervalSec: intervalSec,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
}

// TestNextTriggerWithCause_NeverMatchingCronFallsBackToInterval 是本轮的主案发现场。
func TestNextTriggerWithCause_NeverMatchingCronFallsBackToInterval(t *testing.T) {
	from := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	next, cause := NextTriggerWithCause(autoWf("0 0 30 2 *", 600), from)
	if next != from.Add(600*time.Second).UnixMilli() {
		t.Fatalf("合法却永不命中的 cron 应回落按间隔排点，实得 %d", next)
	}
	if cause == "" {
		t.Fatal("回落是降级，必须带病因（口径②：不许静默换机制）")
	}
	if !strings.Contains(cause, "写法合法") || !strings.Contains(cause, "已改按间隔 600 秒触发") {
		t.Fatalf("病因要说清「语法没错、是日历上找不到那天」以及回落到哪，实得：%s", cause)
	}
	if strings.Contains(cause, "不合法") {
		t.Fatalf("病因不许把「永不命中」说成「语法不合法」（用户会去查写法而不是查日期）：%s", cause)
	}
}

// TestNextTriggerWithCause_NeverMatchingCronWithoutInterval 没间隔时不编触发点，直说不会自动触发。
func TestNextTriggerWithCause_NeverMatchingCronWithoutInterval(t *testing.T) {
	from := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	next, cause := NextTriggerWithCause(autoWf("0 0 30 2 *", 0), from)
	if next != 0 {
		t.Fatalf("没有间隔可回落时必须排不出触发点，实得 %d", next)
	}
	if !strings.Contains(cause, "写法合法") || !strings.Contains(cause, "不会自动触发") {
		t.Fatalf("病因要点名「这一条不会自动触发」，实得：%s", cause)
	}
}

// TestNextTriggerWithCause_IllegalCronKeepsIntervalNaming 非法表达式（存量库里的旧坏值）：
// 同样回落间隔，但病因要说「不合法」并带上解析器的原话。
func TestNextTriggerWithCause_IllegalCronKeepsIntervalNaming(t *testing.T) {
	from := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	next, cause := NextTriggerWithCause(autoWf("99 * * * *", 300), from)
	if next != from.Add(300*time.Second).UnixMilli() {
		t.Fatalf("非法 cron 应退回按间隔继续跑（停摆比按间隔跑更糟），实得 %d", next)
	}
	if !strings.Contains(cause, "不合法") || !strings.Contains(cause, "已改按间隔 300 秒触发") {
		t.Fatalf("病因要区分「不合法」并点名回落，实得：%s", cause)
	}
	if next2, cause2 := NextTriggerWithCause(autoWf("99 * * * *", 0), from); next2 != 0 || !strings.Contains(cause2, "不会自动触发") {
		t.Fatalf("非法 cron 且无间隔：应排不出点并点名，实得 %d / %s", next2, cause2)
	}
}

// TestNextTriggerWithCause_HealthyCronStaysSilent 是阴性对照：正常配置一个字都不许多说，
// 且触发点必须由 cron 的日历点给出（不是 now+interval）——两条旋钮同时给的时候 cron 优先。
func TestNextTriggerWithCause_HealthyCronStaysSilent(t *testing.T) {
	from := time.Date(2026, 11, 3, 10, 0, 40, 0, time.UTC)
	next, cause := NextTriggerWithCause(autoWf("*/5 * * * *", 3600), from)
	if cause != "" {
		t.Fatalf("正常配置不该有病因：%s", cause)
	}
	if got := time.UnixMilli(next).UTC().Format("15:04"); got != "10:05" {
		t.Fatalf("健康 cron 应按日历点排（10:00:40 之后是 10:05），实得 %s", got)
	}
	if next2, cause2 := NextTriggerWithCause(autoWf("", 900), from); cause2 != "" || next2 != from.Add(900*time.Second).UnixMilli() {
		t.Fatalf("只设间隔也是正常配置，实得 %d / %s", next2, cause2)
	}
}

// TestNextTriggerWithCause_ManualAndDisabledAreNotDefects 「没排上」不等于「坏了」：
// 手动与停用是配置本意，编一条病因出来会让界面在正常行上喊狼。
func TestNextTriggerWithCause_ManualAndDisabledAreNotDefects(t *testing.T) {
	from := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	if next, cause := NextTriggerWithCause(autoWf("*/5 * * * *", 600), from); next == 0 || cause != "" {
		t.Fatalf("启用的自动工作流应有触发点且无病因，实得 %d / %s", next, cause)
	}
	w := autoWf("*/5 * * * *", 600)
	w.Trigger = TriggerManual
	if next, cause := NextTriggerWithCause(w, from); next != 0 || cause != "" {
		t.Fatalf("手动触发不是缺陷，实得 %d / %s", next, cause)
	}
	w2 := autoWf("*/5 * * * *", 600)
	w2.Enabled = false
	if next, cause := NextTriggerWithCause(w2, from); next != 0 || cause != "" {
		t.Fatalf("停用不是缺陷，实得 %d / %s", next, cause)
	}
	// 存量行才会走到这：自动触发但两格都空（保存路径已用 400 拦住新写入）。
	if next, cause := NextTriggerWithCause(autoWf("", 0), from); next != 0 || !strings.Contains(cause, "既没填 cron 表达式也没设间隔") {
		t.Fatalf("两格都空的自动触发要点名，实得 %d / %s", next, cause)
	}
	if _, cause := NextTriggerWithCause(nil, from); cause != "" {
		t.Fatalf("nil 定义不该有病因：%s", cause)
	}
}

// TestScheduler_TriggerCauseNamedOnceThenOnRecovery 病因走日志的两个方向都得闸住：
// 排不出触发点的行 next_run_at 存 0，tick 每圈（15 秒）都会重算同一行 ⇒ 不设闸一天叫 5,760 遍；
// 一句不说又等于「调度器从没打算跑这一条」而日志无痕。改好配置后必须再说一次「恢复」。
func TestScheduler_TriggerCauseNamedOnceThenOnRecovery(t *testing.T) {
	s := newTestStore(t)
	w := autoWf("0 0 30 2 *", 0)
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sched := NewScheduler(s, NewExecutor(&stubRunner{}))
	logger := &captureLog{}
	sched.log = logger

	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	sched.setNext(w, now)
	sched.setNext(w, now.Add(15*time.Second))
	sched.setNext(w, now.Add(30*time.Second))
	if n := logger.countWarn("自动触发退化"); n != 1 {
		t.Fatalf("同一句病因要说且只说一遍，实得 %d 遍：%v", n, logger.warns)
	}
	if logger.hasInfo("触发策略已恢复") {
		t.Fatalf("还坏着就宣布恢复：%v", logger.infos)
	}
	// 把表达式改成真的会命中的：降级收回来的那一句必须出现（口径：降级要配「收回来」那一半）。
	w.Cron = "*/5 * * * *"
	sched.setNext(w, now.Add(45*time.Second))
	if !logger.hasInfo("触发策略已恢复") {
		t.Fatalf("病因收回后没有宣布恢复：%v", logger.infos)
	}
	if w.NextRunAt == 0 {
		t.Fatalf("改好后必须真的排上触发点（病因收回要连着读数收回）")
	}
	// 再坏一次必须重新点名：闸是「按病因文本」的，不许一次性。
	w.Cron = "0 0 31 4 *"
	sched.setNext(w, now.Add(60*time.Second))
	if n := logger.countWarn("自动触发退化"); n != 2 {
		t.Fatalf("第二次退化必须重新点名，实得 %d 遍：%v", n, logger.warns)
	}
}
