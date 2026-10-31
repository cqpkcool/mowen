// 小数值工具：文件里的属性串 → 这一族用的数。
//
// 单位换算一律走 wordproc/spi（EmuPerPt 那把尺），这里只做「读不读得进来」这一层。
package slideproc

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// ints 整数属性。读不进来＝文件没写或写坏了，回 false 而不是 0：
// 0 在 EMU 里是合法值（版面框的左上角可以在原点），分不清「没写」就分不清该不该往下继承。
func ints(s string) (int64, bool) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// ints0 同上，读不进来时回缺省值（调用方自己给出那个缺省的出处）。
func ints0(s string, def int) int {
	t := strings.TrimSpace(s)
	if t == "" {
		return def
	}
	v, err := strconv.Atoi(t)
	if err != nil {
		return def
	}
	return v
}

// emuToPt EMU → 磅。钳进有限域：坏文件能写出天文数字，NaN 进了 style 属性就整条声明作废。
func emuToPt(v int64) float64 {
	pt := spi.PtFromEmu(v)
	if spi.Finite(pt) != pt {
		return 0
	}
	return pt
}

// hundredthsPt DrawingML 的字号单位：**百分之一磅**（sz="1800" 是 18 磅）。
//
// 这一条与 docx 的 w:sz（半磅）只差一倍而写法像得离谱，抄过错的人都会犯：
// 按半磅读，整份稿子的字号就小一号，而预览看着仍像那份稿子。
func hundredthsPt(s string) (float64, bool) {
	v, ok := ints(s)
	if !ok {
		return 0, false
	}
	return float64(v) / 100.0, true
}

// percent 千分比×100（100000＝100%）落 0..1。
func percent(s string) (float64, bool) {
	v, ok := ints(s)
	if !ok {
		return 0, false
	}
	return float64(v) / 100000.0, true
}

// trimNum 去掉浮点格式化留下的尾零，不牺牲位数（与 sheetproc 同一条理由：
// -1 精度是「能 round-trip 回同一个 float 的最短写法」，定死位数就是替文件改它自己写的数）。
func trimNum(v float64) string {
	if v != v {
		return "0"
	}
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.ContainsRune(s, '.') {
		return s // 整数不能往下削：'0' 是 100 的合法尾巴
	}
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

// ptCSS 磅值落 CSS。非有限值一律不落笔（NaN 进了 style 就是整条声明作废）。
func ptCSS(v float64) string {
	if v != v || v > 1e6 || v < -1e6 {
		return ""
	}
	return trimNum(v) + "pt"
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func mathMod(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	m := a
	for m < 0 {
		m += b
	}
	for m >= b {
		m -= b
	}
	return m
}

// degCSS 角度落 CSS：折进 [0,360)，0 也照写（transform 那一支知道自己没转，比留空好读）。
func degCSS(v float64) string {
	if v != v {
		return "0deg"
	}
	d := mathMod(v, 360)
	if d > 180 {
		d -= 360 // 往回转比「转 350 度」更接近人读得懂的说法
	}
	return trimNum(d) + "deg"
}
