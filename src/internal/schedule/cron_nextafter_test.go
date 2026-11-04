package schedule

import (
	"testing"
	"time"
)

// 这一族判据钉的是「NextAfter 从逐分钟试探改成按天跳」这一步：读数必须与逐分钟版逐字相同。
// 改的是搜索形状，不是语义——所以基准不走 golden 文件，而是把旧算法原样抄在测试里当场对跑
// （抄死读数会让「两者共享同一个错」溜过去）。

// walkNextAfter 是改动前的逐分钟实现，只在本文件里当差分基准用。
func walkNextAfter(c *CronSpec, t time.Time) (time.Time, bool) {
	cursor := t.Truncate(time.Minute).Add(time.Minute)
	for i := 0; i < maxMinutesScan; i++ {
		if c.Match(cursor) {
			return cursor, true
		}
		cursor = cursor.Add(time.Minute)
	}
	return time.Time{}, false
}

// 差分基准的失明范围（第 21 轮台账 N5-01／N5-04 实测，别把这条当可优化项删掉）：
// 上面那份抄写与实现调用的是同一对 Match／dayMatches，所以「闸门自己被改坏」那一类刀——
// 日与周从「或」变「与」、Match 里分钟／小时那道早退整条摘掉——两边一起变，差分永远比不出
// 差别（这两格在第一轮扫描里存活，直到把靶子换成整包判据才被抓到）。真正钉住它们的是写死
// 期望时刻的定值用例 TestDomAndDowAreORed 与 TestNextAfterDaily／TestNextAfterHonorsTimezone。
// 改这两个 helper 的语义时要动的是那几条定值，别指望本文件的差分自己变红。

// nextAfterExprs 覆盖四种形状：每分/定点/日月周交叉（Vixie 的「或」）/合法却永不命中。
// 永不命中的那几条正是按天跳要走满 732 圈的那条路，必须留在差分集合里。
var nextAfterExprs = []string{
	"* * * * *",
	"0 0 * * *",
	"30 2 * * *",
	"0 0 1 * 1",
	"0 0 30 2 *",
	"0 0 29 2 *",
	"*/17 */3 * * *",
	"0 12 1-15 1 *",
	"15 10 * * 6",
	"0 0 1 */3 *",
	"5,35 */2 * * *",
	"0 0 31 4 *",
	"0 0 31 11 5",
}

// nextAfterSeeds 的取值域刻意含 23:59（当天没剩几分钟）、DST 春秋换日、以及闰日当天：
// 按天跳与逐分钟的分歧只会出现在这些边界上。
var nextAfterSeeds = []struct {
	zone string
	wall string
}{
	{"UTC", "2026-01-04 09:21"},
	{"UTC", "2026-03-07 23:59"},
	{"UTC", "2026-02-28 00:00"},
	{"America/New_York", "2026-03-08 01:30"},
	{"America/New_York", "2026-11-01 00:31"},
	{"America/New_York", "2026-06-21 12:00"},
}

// at 按时区名 + 墙上时间造种子时刻；时区装不上时直接判失败（不许静默 skip 掉一整族边界）。
func at(t *testing.T, zone, wall string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatalf("本机装不上时区 %s（差分判据依赖它，不能跳过）：%v", zone, err)
	}
	got, err := time.ParseInLocation("2006-01-02 15:04", wall, loc)
	if err != nil {
		t.Fatalf("种子时刻 %q 解析失败：%v", wall, err)
	}
	return got
}

func TestNextAfter_MatchesMinuteWalk(t *testing.T) {
	for _, seed := range nextAfterSeeds {
		from := at(t, seed.zone, seed.wall)
		for _, expr := range nextAfterExprs {
			spec, err := ParseCron(expr)
			if err != nil {
				t.Fatalf("夹具表达式 %q 应为合法：%v", expr, err)
			}
			got, gotOK := spec.NextAfter(from)
			want, wantOK := walkNextAfter(spec, from)
			if gotOK != wantOK {
				t.Errorf("命中与否不一致（%s @ %s %s）：按天跳=%v 逐分钟=%v", expr, seed.wall, seed.zone, gotOK, wantOK)
				continue
			}
			if gotOK && !got.Equal(want) {
				t.Errorf("命中时刻不一致（%s @ %s %s）：按天跳=%s 逐分钟=%s",
					expr, seed.wall, seed.zone, got.Format(time.RFC3339), want.Format(time.RFC3339))
			}
		}
	}
}

// TestNextAfter_NeverMatchingWithinHorizon 钉住「合法但永不命中」仍然返回 false：
// 按天跳把成本降下来了，但不许因此改口说「找不到」——调用方（workflow.NextTriggerWithCause）
// 就靠这一格 false 分辨「表达式合法却排不出触发点」。
func TestNextAfter_NeverMatchingWithinHorizon(t *testing.T) {
	from := at(t, "UTC", "2026-11-03 10:00")
	for _, expr := range []string{"0 0 30 2 *", "0 0 31 4 *"} {
		spec, err := ParseCron(expr)
		if err != nil {
			t.Fatalf("夹具表达式 %q 应为合法：%v", expr, err)
		}
		if next, ok := spec.NextAfter(from); ok {
			t.Errorf("%s 在 732 天内不该有命中，却给出了 %s", expr, next.Format(time.RFC3339))
		}
	}
}

// TestNextAfter_LeapDayWithinHorizon 与上一条成对照：2 月 29 日是「合法、罕见、但命中点就在
// 视界内」——从 2026-11-03 起 2028-02-29 约 483 天后，仍在 732 天内，必须命中且日期精确。
func TestNextAfter_LeapDayWithinHorizon(t *testing.T) {
	from := at(t, "UTC", "2026-11-03 10:00")
	spec, err := ParseCron("0 0 29 2 *")
	if err != nil {
		t.Fatalf("夹具表达式非法：%v", err)
	}
	next, ok := spec.NextAfter(from)
	if !ok {
		t.Fatalf("2 月 29 日在视界内应命中，却返回 false")
	}
	if got, want := next.Format("2006-01-02 15:04"), "2028-02-29 00:00"; got != want {
		t.Errorf("命中时刻=%s，应为 %s", got, want)
	}
}

// TestNextDayStart_IsWallClockMidnight 钉 nextDayStart 用日历加天、不是 Add(24h)：
// 春令开始那天纽约只有 23 小时，按 24 小时推进会把游标推到次日 23:00，
// 于是「整天的分钟」错位一小时——命中点被看漏或多看一小时。
func TestNextDayStart_IsWallClockMidnight(t *testing.T) {
	got := nextDayStart(at(t, "America/New_York", "2026-03-08 12:00"))
	if got.Year() != 2026 || got.Month() != time.March || got.Day() != 9 ||
		got.Hour() != 0 || got.Minute() != 0 {
		t.Errorf("nextDayStart(2026-03-08 12:00 纽约)=%s，应为 2026-03-09 00:00 当地零点",
			got.Format("2006-01-02 15:04 MST"))
	}
	// 对照：同一处按 24 小时推进落到 3/9 23:00，证明这条判据量的确实是「日历天 vs 24 小时」。
	by24 := at(t, "America/New_York", "2026-03-08 12:00").Add(24 * time.Hour)
	if by24.Day() == got.Day() && by24.Hour() == 0 {
		t.Errorf("Add(24h) 与 nextDayStart 在这天给出同一时刻，说明夹具没走到短日：%s",
			by24.Format("2006-01-02 15:04 MST"))
	}
}

// TestDayMatches_AgreesWithMatchOnMinutes 钉住两处判据同一个出处：
// 任何一分钟若 Match 命中，dayMatches 必须也说「这天值得看」。
// 反过来就是风险本身——dayMatches 漏掉某天，那天的命中会被整天跳掉，且不报错。
func TestDayMatches_AgreesWithMatchOnMinutes(t *testing.T) {
	utc := at(t, "UTC", "2027-01-01 00:00")
	for _, expr := range nextAfterExprs {
		spec, err := ParseCron(expr)
		if err != nil {
			t.Fatalf("夹具表达式 %q 应为合法：%v", expr, err)
		}
		day := utc
		for i := 0; i < 365; i++ {
			for _, hm := range [][2]int{{0, 0}, {7, 13}, {23, 59}} {
				m := time.Date(day.Year(), day.Month(), day.Day(), hm[0], hm[1], 0, 0, utc.Location())
				if spec.Match(m) && !spec.dayMatches(m) {
					t.Fatalf("%s：分钟 %s 命中但 dayMatches 说不值得看（整天跳掉会漏掉它）",
						expr, m.Format(time.RFC3339))
				}
			}
			day = day.AddDate(0, 0, 1)
		}
	}
}
