// Package spi wordproc 的契约层：版式量值类型、单位换算、操作形状与哨兵错误。
//
// 只允许 stdlib，且不引用任何一篇 OOXML 元素名——元素名属于实现（impl），
// 而单位属于事实。事实放这一层，是让「12 磅字号写出去是不是 24」这类判断
// 只有一个可测的出处；它一旦散进各实现文件，同一份文档在两个入口就会读出不同的数。
package spi

import (
	"math"
	"strconv"
	"strings"
)

// 单位常数：Word 的模型层只有「磅」，文件层按属性换单位。
//
// 一个文档内部的长度单位并不统一——正文长度用 twips（1/20 磅）、字号用半磅、
// 边框用 1/8 磅、图形用 EMU。换算集中在这一处，是为了让「加粗没问题但字号差一倍」
// 这种错只可能犯一次。
const (
	PtPerInch   = 72.0
	TwipsPerPt  = 20.0
	EmuPerPt    = 12700.0
	PtPerCm     = 72.0 / 2.54
	HalfPtPerPt = 2.0
	EighthPtPer = 8.0
)

// MaxLenPt 能接受的绝对长度上限（磅）。
// 超过这个数就没有真实页面了（200 英寸），而文件里读到天文数字多是损坏或单位看错了。
const MaxLenPt = 14400.0

// MaxTwipsLen 边距/缩进这类版面量的钳位上限（磅）。
const maxBoxPt = 1584.0

// Finite 把 NaN/±Inf 收敛成 0。
//
// 换算必须过这一道：Go 的 float→int 转换遇到 NaN 的结果是未定义行为，
// 而在 Windows 上它会变成一个巨大的负数——那份负数写进 w:pgMar 就是打不开的文档。
func Finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// ClampPt 把长度夹进 [-lim, lim] 并先收敛非有限值。
func ClampPt(v, lim float64) float64 {
	v = Finite(v)
	if v > lim {
		return lim
	}
	if v < -lim {
		return -lim
	}
	return v
}

// RoundF 四舍五入（仍以 float64 返回，调用方直接转整数）。
// 非有限值先收敛成 0：文件层这些属性全是整数，NaN 一路转成 int64 就是巨大的负数。
func RoundF(v float64) float64 { return math.Round(Finite(v)) }

// TwipsOf 磅 → twips（1/20 磅），四舍五入。
func TwipsOf(pt float64) int64 {
	return int64(math.Round(ClampPt(pt, MaxLenPt) * TwipsPerPt))
}

// PtFromTwips twips → 磅。
func PtFromTwips(v int64) float64 { return float64(v) / TwipsPerPt }

// HalfPointsOf 磅 → 半磅（字号与字符位置用的单位）。
func HalfPointsOf(pt float64) int64 {
	return int64(math.Round(Finite(pt) * HalfPtPerPt))
}

// PtFromHalfPoints 半磅 → 磅。
func PtFromHalfPoints(v int64) float64 { return float64(v) / HalfPtPerPt }

// EmuOf 磅 → EMU（图形用）。先在 float64 里乘再舍入，避免整数溢出。
func EmuOf(pt float64) int64 {
	return int64(math.Round(Finite(pt) * EmuPerPt))
}

// PtFromEmu EMU → 磅。
func PtFromEmu(v int64) float64 { return float64(v) / EmuPerPt }

// BoxPt 边距/缩进/段间距这一族的上限钳位（±1584 磅＝22 英寸）。
func BoxPt(v float64) float64 { return ClampPt(v, maxBoxPt) }

// FontSizePt 字号的合法域：1…1638 磅。
//
// 上限 1638 不是凑的——半磅记法在 ST_DecimalNumber 里再往上就没有可读形状了，
// 而 1 磅以下 Word 会直接画不出字。
func FontSizePt(v float64) float64 {
	v = Finite(v)
	switch {
	case v < 1:
		return 1
	case v > 1638:
		return 1638
	}
	return v
}

// MeasurePtFromTwipsAttr 读「以 twips 计的属性值」并夹进合法域。
// 允许小数写法（Word 自己就偶尔写 "720.0"），读不进来时回 false 而不是回 0——
// 回 0 的场合 0 是合法边距，调用方分不出「没写」与「写坏了」。
func MeasurePtFromTwipsAttr(s string) (float64, bool) { return MeasurePt(s, TwipsPerPt) }

// MeasurePtFromHalfPointAttr 同上，单位是半磅（字号、字符位置）。
func MeasurePtFromHalfPointAttr(s string) (float64, bool) { return MeasurePt(s, HalfPtPerPt) }

// MeasurePt 按「每磅多少个文件单位」把一个属性值读成磅，兼容 ISO 通用单位后缀
// （1in / 2.5cm / 12pt / 3mm / 1pi / 1000emu）。后缀存在时 perPt 让位给后缀。
func MeasurePt(s string, perPt float64) (float64, bool) {
	t := strings.TrimSpace(s)
	if t == "" || len(t) > 40 {
		return 0, false
	}
	i := 0
	for ; i < len(t); i++ {
		c := t[i]
		if !(c >= '0' && c <= '9' || c == '.' || c == '-' || c == '+' || c == 'e' || c == 'E') {
			break
		}
	}
	num, unit := t[:i], strings.TrimSpace(t[i:])
	if num == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(num, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	pt := v / perPt
	switch unit {
	case "":
	case "pt":
		pt = v
	case "in":
		pt = v * PtPerInch
	case "cm":
		pt = v * PtPerCm
	case "mm":
		pt = v * PtPerCm / 10.0
	case "pc", "pi":
		pt = v * 12.0
	case "px":
		pt = v * 0.75
	case "emu":
		pt = v / EmuPerPt
	default:
		return 0, false
	}
	return ClampPt(pt, MaxLenPt), true
}

// ParseMeasurePt 读用户输入的度量串："1\""、"2.54cm"、"12pt"、"1.5in"、"三行=36"。
// 裸数字按 defaultUnit（每磅的文件单位数，磅本身是 1）解释。
// 工具层的参数走这一条：让模型写 "3.17cm" 比写 "1800"（twips）少一次会算错的换算。
func ParseMeasurePt(s string, defaultUnit float64) (float64, bool) {
	t := strings.TrimSpace(strings.ToLower(s))
	if t == "" {
		return 0, false
	}
	t = strings.ReplaceAll(t, "−", "-")
	i := 0
	for ; i < len(t); i++ {
		c := t[i]
		if !(c >= '0' && c <= '9' || c == '.' || c == '-' || c == '+' || c == ',') {
			break
		}
	}
	num, unit := strings.ReplaceAll(t[:i], ",", "."), strings.TrimSpace(t[i:])
	v, err := strconv.ParseFloat(num, 64)
	if err != nil || defaultUnit <= 0 {
		return 0, false
	}
	switch unit {
	case "":
		return ClampPt(v*defaultUnit, MaxLenPt), true
	case "\"", "in", "inch", "inches":
		return ClampPt(v*PtPerInch, MaxLenPt), true
	case "cm":
		return ClampPt(v*PtPerCm, MaxLenPt), true
	case "mm":
		return ClampPt(v*PtPerCm/10.0, MaxLenPt), true
	case "pt", "pts", "point", "points":
		return ClampPt(v, MaxLenPt), true
	case "pi", "pc", "pica", "picas", "li", "line", "lines":
		return ClampPt(v*12.0, MaxLenPt), true
	case "px":
		return ClampPt(v*0.75, MaxLenPt), true
	}
	return 0, false
}
