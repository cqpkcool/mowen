package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CronSpec 5 段 cron 表达式（分 时 日 月 周）的解析结果。各段落成位图，便于逐分钟试探匹配。
//
// 为什么自己写而不引第三方库：本模块只需要「按 cron 算出下一次触发时刻」这一件事，
// 引入 robfig/cron 会连带带来 Cron 对象、Job 包装与 goroutine 管理，反而要迁就它的生命周期
// （本项目的红线是「进程级单例调度器随服务启停」，那个职责由 Scheduler 自己持有更干净）。
type CronSpec struct {
	Minute uint64 // 位 0-59
	Hour   uint64 // 位 0-23
	Dom    uint64 // 位 1-31
	Month  uint64 // 位 1-12
	Dow    uint64 // 位 0-6（周日=0；7 也视作周日）
	// domStar / dowStar 记录原始表达式里该段是否为 `*`：二者都不为 `*` 时按 Vixie 语义取「或」。
	domStar bool
	dowStar bool
}

// maxMinutesScan 单次匹配的最大试探分钟数（约 2 年）。表达式本身合法但永不命中时（如 2 月 31 日）
// 用来兜住死循环，而不是放任游标跑到天荒地老。
const maxMinutesScan = 366 * 24 * 60 * 2

// ParseCron 解析标准的 5 段 cron 表达式，支持 `*`、`1,2,3`、`1-5`、`*/n`、`a-b/n`。
func ParseCron(expr string) (*CronSpec, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron 表达式应为 5 段（分 时 日 月 周），实际 %d 段: %q", len(fields), expr)
	}
	var spec CronSpec
	var err error
	if spec.Minute, err = parseCronField(fields[0], 0, 59); err != nil {
		return nil, fmt.Errorf("分钟段非法: %w", err)
	}
	if spec.Hour, err = parseCronField(fields[1], 0, 23); err != nil {
		return nil, fmt.Errorf("小时段非法: %w", err)
	}
	if spec.Dom, err = parseCronField(fields[2], 1, 31); err != nil {
		return nil, fmt.Errorf("日段非法: %w", err)
	}
	if spec.Month, err = parseCronField(fields[3], 1, 12); err != nil {
		return nil, fmt.Errorf("月段非法: %w", err)
	}
	if spec.Dow, err = parseCronField(fields[4], 0, 7); err != nil {
		return nil, fmt.Errorf("周段非法: %w", err)
	}
	spec.domStar = strings.TrimSpace(fields[2]) == "*"
	spec.dowStar = strings.TrimSpace(fields[4]) == "*"
	// 7 与 0 同义（都是周日）
	if spec.Dow&(1<<7) != 0 {
		spec.Dow |= 1 << 0
		spec.Dow &= ^(uint64(1) << 7)
	}
	return &spec, nil
}

// parseCronField 解析单段（可能是带 `*` / 逗号列表 / 范围 / 步长的组合），返回位图。
func parseCronField(field string, min, max int) (uint64, error) {
	field = strings.TrimSpace(field)
	if field == "" {
		return 0, fmt.Errorf("段为空")
	}
	var mask uint64
	for _, part := range strings.Split(field, ",") {
		m, err := parseCronItem(part, min, max)
		if err != nil {
			return 0, err
		}
		mask |= m
	}
	return mask, nil
}

// parseCronItem 解析单个 `n` / `*` / `a-b` / `*/s` / `a-b/s`。
func parseCronItem(item string, min, max int) (uint64, error) {
	item = strings.TrimSpace(item)
	if item == "" {
		return 0, fmt.Errorf("空子项")
	}
	rangePart, stepPart := item, "1"
	if i := strings.Index(item, "/"); i >= 0 {
		rangePart, stepPart = item[:i], item[i+1:]
	}
	step, err := strconv.Atoi(stepPart)
	if err != nil || step <= 0 {
		return 0, fmt.Errorf("步长非法: %q", item)
	}
	var from, to int
	switch {
	case rangePart == "*":
		from, to = min, max
	case strings.Contains(rangePart, "-"):
		segs := strings.Split(rangePart, "-")
		if len(segs) != 2 {
			return 0, fmt.Errorf("范围非法: %q", item)
		}
		from, err = strconv.Atoi(strings.TrimSpace(segs[0]))
		if err != nil {
			return 0, fmt.Errorf("范围起点非法: %q", item)
		}
		to, err = strconv.Atoi(strings.TrimSpace(segs[1]))
		if err != nil {
			return 0, fmt.Errorf("范围终点非法: %q", item)
		}
	default:
		n, aerr := strconv.Atoi(rangePart)
		if aerr != nil {
			return 0, fmt.Errorf("数值非法: %q", item)
		}
		from, to = n, n
	}
	if from < min || to > max || from > to {
		return 0, fmt.Errorf("取值越界（允许 %d-%d）: %q", min, max, item)
	}
	var mask uint64
	for v := from; v <= to; v += step {
		mask |= 1 << uint(v)
	}
	return mask, nil
}

func bitSet(mask uint64, bit int) bool { return mask&(1<<uint(bit)) != 0 }

// Match 判定某一时刻是否命中（分钟精度：秒及纳秒忽略）。
func (c *CronSpec) Match(t time.Time) bool {
	if !bitSet(c.Minute, t.Minute()) || !bitSet(c.Hour, t.Hour()) || !bitSet(c.Month, int(t.Month())) {
		return false
	}
	domHit := bitSet(c.Dom, t.Day())
	dowHit := bitSet(c.Dow, int(t.Weekday()))
	switch {
	case c.domStar && c.dowStar:
		return true
	case c.domStar:
		return dowHit
	case c.dowStar:
		return domHit
	default:
		// 日与周都限定时取「或」（Vixie cron 语义：`0 0 1 * 1` 表示每月 1 日**或**每周一）
		return domHit || dowHit
	}
}

// NextAfter 返回严格晚于 t 的下一个命中时刻（对齐到整分钟）。永不命中时返回 false。
func (c *CronSpec) NextAfter(t time.Time) (time.Time, bool) {
	cursor := t.Truncate(time.Minute).Add(time.Minute)
	for i := 0; i < maxMinutesScan; i++ {
		if c.Match(cursor) {
			return cursor, true
		}
		cursor = cursor.Add(time.Minute)
	}
	return time.Time{}, false
}

// ---------------------------------------------------------------- 时区

// LoadLocation 解析时区名；空串用本地时区，解析失败回落到 UTC（不因配错时区让整表调度停摆）。
func LoadLocation(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, "local") {
		return time.Local
	}
	if loc, err := time.LoadLocation(name); err == nil && loc != nil {
		return loc
	}
	return time.UTC
}
