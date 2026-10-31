package schedule

import (
	"testing"
	"time"
)

func mustParse(t *testing.T, expr string) *CronSpec {
	t.Helper()
	spec, err := ParseCron(expr)
	if err != nil {
		t.Fatalf("解析 %q 失败: %v", expr, err)
	}
	return spec
}

func TestParseCronRejectsBadShape(t *testing.T) {
	cases := []string{"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 32 * *", "* * * 13 *", "* * * * 8", "*/0 * * * *", "5-1 * * * *"}
	for _, c := range cases {
		if _, err := ParseCron(c); err == nil {
			t.Errorf("非法表达式 %q 应当报错却通过", c)
		}
	}
}

func TestParseCronStepsAndLists(t *testing.T) {
	spec := mustParse(t, "*/15 * * * *")
	for _, m := range []int{0, 15, 30, 45} {
		if !bitSet(spec.Minute, m) {
			t.Errorf("*/15 应命中分钟 %d", m)
		}
	}
	if bitSet(spec.Minute, 14) || bitSet(spec.Minute, 16) {
		t.Error("*/15 不应命中非 15 倍数分钟")
	}
	spec = mustParse(t, "0 9-17/4 * * *")
	for _, h := range []int{9, 13, 17} {
		if !bitSet(spec.Hour, h) {
			t.Errorf("9-17/4 应命中小时 %d", h)
		}
	}
	if bitSet(spec.Hour, 11) {
		t.Error("9-17/4 不应命中 11 点")
	}
	spec = mustParse(t, "0 0 1,15 * *")
	if !bitSet(spec.Dom, 1) || !bitSet(spec.Dom, 15) || bitSet(spec.Dom, 2) {
		t.Error("1,15 只应命中 1 日与 15 日")
	}
}

// 周段写 7 应等价于周日（0）。
func TestParseCronSundayAlias(t *testing.T) {
	spec := mustParse(t, "0 0 * * 7")
	if !bitSet(spec.Dow, 0) {
		t.Error("7 应等同于周日(0)")
	}
	if bitSet(spec.Dow, 6) && bitSet(spec.Dow, 0) {
		t.Log("周六与周日同时命中，检查是否符合预期")
	}
}

func TestNextAfterDaily(t *testing.T) {
	spec := mustParse(t, "30 9 * * *")
	base := time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC)
	got, ok := spec.NextAfter(base)
	if !ok {
		t.Fatal("应有下一个命中")
	}
	want := time.Date(2026, 10, 15, 9, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Errorf("下一次触发应为 %v，实际 %v", want, got)
	}
	// 严格晚于入参：命中时刻正好等于入参时不能返回自身（否则同一分钟会被反复触发）
	same := time.Date(2026, 10, 15, 9, 30, 15, 0, time.UTC)
	got2, _ := spec.NextAfter(same)
	if !got2.After(same) {
		t.Errorf("NextAfter 必须严格晚于入参，实际 %v", got2)
	}
	if got2 != time.Date(2026, 10, 16, 9, 30, 0, 0, time.UTC) {
		t.Errorf("同分钟内的下一次应跳到次日 9:30，实际 %v", got2)
	}
}

func TestNextAfterWeekdaysOnly(t *testing.T) {
	spec := mustParse(t, "0 9 * * 1-5")
	// 2026-10-17 是周六
	base := time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC)
	got, ok := spec.NextAfter(base)
	if !ok {
		t.Fatal("应有下一个命中")
	}
	if got.Weekday() != time.Monday {
		t.Errorf("周六起算的下一个工作日应是周一，实际 %v（%v）", got.Weekday(), got)
	}
	if got.Day() != 19 {
		t.Errorf("应为 19 日周一，实际 %v", got)
	}
}

// 日与周都限定时取「或」：每月 1 日 或 每周一。
func TestDomAndDowAreORed(t *testing.T) {
	spec := mustParse(t, "0 0 1 * 1")
	if spec.domStar || spec.dowStar {
		t.Fatalf("本用例要求日段与周段都非 `*`（domStar=%v dowStar=%v）", spec.domStar, spec.dowStar)
	}
	monday := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC) // 周一，非 1 日
	if !spec.Match(monday) {
		t.Error("周一应命中（即便不是 1 日）")
	}
	firstDay := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC) // 1 日，周日
	if !spec.Match(firstDay) {
		t.Error("1 日应命中（即便不是周一）")
	}
	tuesday := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	if spec.Match(tuesday) {
		t.Error("既非 1 日也非周一的时刻不应命中")
	}
}

// 永不命中的表达式（2 月 31 日）必须走兜底返回 false，不能死循环。
func TestNextAfterImpossibleReturnsFalse(t *testing.T) {
	spec := mustParse(t, "0 0 31 2 *")
	if _, ok := spec.NextAfter(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Error("永不命中的表达式应返回 false")
	}
}

// 时区：同一个 cron 在 Asia/Shanghai 与 UTC 下算出的墙钟一致、绝对时刻差 8 小时。
func TestNextAfterHonorsTimezone(t *testing.T) {
	spec := mustParse(t, "30 9 * * *")
	sh := LoadLocation("Asia/Shanghai")
	if sh == time.UTC {
		t.Skip("本机无 Asia/Shanghai 时区数据")
	}
	utcBase := time.Date(2026, 10, 14, 2, 0, 0, 0, time.UTC) // 北京时间同日 10:00
	localBase := utcBase.In(sh)
	got, _ := spec.NextAfter(localBase)
	if got.Hour() != 9 || got.Minute() != 30 {
		t.Errorf("本地时区下应命中墙钟 9:30，实际 %v", got)
	}
	if !got.UTC().Equal(time.Date(2026, 10, 15, 1, 30, 0, 0, time.UTC)) {
		t.Errorf("9:30(+08:00) 换算 UTC 应为次日 01:30，实际 %v", got.UTC())
	}
}

func TestLoadLocationFallbacks(t *testing.T) {
	if got := LoadLocation("Bad/Zone"); got != time.UTC {
		t.Errorf("未知时区应回落 UTC，实际 %v", got)
	}
	if got := LoadLocation(""); got != time.Local {
		t.Error("空时区应为本地时区")
	}
}
