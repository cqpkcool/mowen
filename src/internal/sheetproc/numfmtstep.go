// 数字格式的**码串**这一层：把「号」解成一条码，以及在那条码上加／减一位小数。
//
// 为什么这一层必须存在（而不是让页面自己数那几个 0）：参考项目 roe-desktop 的 Calc'开始'那一排
// 有「增加小数位／减少小数位」两枚（crates/slint-shell/src/ribbon/calc_home.rs:42 分派到 :753
// step_decimals，算法在 :721 adjust_decimals）。那一族改的是**格式码**而不是值，而格式码有两处出处
// （文件自己写的 FORMAT/numFmt 记录与内置号那张表）、还有四族压根不该动的码（分号多段、引号字面、
// @ 文本、日期与科学计数那些带字母的）。把这些规则在 Go 里写一遍、在 JS 里再写一遍，就是本族
// 一直反对的第二把尺子——分叉的形状是「页面上算出的那一串与落盘后读回来的那一串不同」，
// 症状是点一次增加小数位、纸面上多出来的位数与刚写进文件的那串不符。
// 所以这一层给的是**成品**：渲染时把两枚钮各自要发的那一串现算好，挂在格子身上，
// 页面只做「有这一串就画这一枚钮、按下去就发这一串」。
package sheetproc

import (
	"strings"
)

// numfmtCodeOf 把「这一格穿的格式号」解成一条能显示的码串。
//
// 次序与 biffStyles.family 那条完全相同（源: biff_numfmt.go 的 family：① 文件为这个号写过码
// 就用那一条，② 否则查内置表，③ 两处都没有就当常规）——内置号可以被文件自己覆盖，
// 真机 Excel 就替 5 号写人民币、替 56 号写时分秒，所以**文件里那一条才是这张表用的那一条**。
//
// 为什么要单列这一句而不是就地 if：两种 Excel 文件的「自定义码」住的地方不同
// （.xlsx 在 Style.CustomNumFmt，.xls 在 FORMAT 记录表），而内置那一张表是共用的。
// 把差别留给两个调用方各传一次，解法只有一份，两形就不会在同一枚格式上给出两种码串。
func numfmtCodeOf(key int, fileCode string) string {
	if c := strings.TrimSpace(fileCode); c != "" {
		return c
	}
	if c, ok := biffBuiltinFormatCode[key]; ok {
		return c
	}
	return "General"
}

// numfmtDecimalTop 小数位的上界，照被移植那份实现的 `n.clamp(0, 10)`
// （源: calc_home.rs:746）。到顶再加一位时回原码——调用方按「与原码相同」当作没这一步。
const numfmtDecimalTop = 10

// stepDecimals 在那条码上增（dir=+1）或减（dir=-1）一位小数，回该发出去的那一整条码。
//
// 「常规」那一起点照搬被移植的那份实现（源: calc_home.rs:766-776 三条判决）：
// 那一份的入参是 `Option<String>`（文件里有没有 num_format 那一条），三条是
// `None | Some("") | Some("General") => "0"` 起步、adjust 拒了就不写、以及
// `next == base && cur.is_none()` 时不写（常规下减一位＝等于没改）。
// 本仓的码串解出来恒不为空（numfmtCodeOf 的第③支把「两处都没有」写成 "General"），
// 所以这里的 `code == "General"` 就是那份的 `cur.is_none()`——**这一枚必须按大小写原样判**，
// 不能图省事走 isGeneralCode 那条大小写不敏感的尺子：裁判对 "general"（小写，OOo Calc 写出来的那种）
// 走的是「一条普通码」那一路，前后缀带字母 ⇒ 整条拒，差分基准里那两行就是这么来的。
// `code == ""` 那一支留着只为与裁判逐行同判（本仓的解法产不出空串），它对应那份的 Some("")。
func stepDecimals(code string, dir int) (string, bool) {
	base, saidGeneral := code, false
	if code == "" || code == "General" {
		base = "0"
		saidGeneral = code == "General"
	}
	next, ok := adjustDecimals(base, dir)
	if !ok {
		return "", false
	}
	if saidGeneral && next == base {
		return "", false // 文件对这一格什么形状都没说，而减一位又减不出别的样子
	}
	return next, true
}

// adjustDecimals 只改那一段数字体上的小数位数，前后缀原样带回。返回 false 表示这一条码不该动。
// 与参考项目那份逐条对应（源: calc_home.rs:721-750），形式差别只有两处：本仓回 bool 而不是 Option，
// 以及字符遍历用 rune 下标而不是 Vec<char>——判据一条不改。
func adjustDecimals(code string, dir int) (string, bool) {
	for _, bad := range []string{";", `"`, "@", `\`, "["} {
		if strings.Contains(code, bad) {
			return "", false
		}
	}
	runes := []rune(code)
	isBody := func(r rune) bool {
		return r == '#' || r == '0' || r == ',' || r == '.'
	}
	start, end := -1, -1
	for i, r := range runes {
		if isBody(r) {
			if start < 0 {
				start = i
			}
			end = i
		}
	}
	if start < 0 {
		return "", false // 整条码里没有一位数字占位，谈不上小数位
	}
	prefix := string(runes[:start])
	body := string(runes[start : end+1])
	suffix := string(runes[end+1:])
	// 前后缀里不许有字母：日期与科学计数就长在这一条上被拒（源: calc_home.rs:740 is_ascii_alphabetic）。
	if hasASCIILetter(prefix) || hasASCIILetter(suffix) {
		return "", false
	}
	intPart, decPart := body, ""
	if i := strings.IndexByte(body, '.'); i >= 0 {
		intPart, decPart = body[:i], body[i+1:]
	}
	for _, r := range intPart {
		if r != '#' && r != '0' && r != ',' {
			return "", false
		}
	}
	for _, r := range decPart {
		if r != '0' && r != '#' {
			return "", false
		}
	}
	n := len([]rune(decPart)) + dir
	if n < 0 {
		n = 0
	}
	if n > numfmtDecimalTop {
		n = numfmtDecimalTop
	}
	if n == 0 {
		return prefix + intPart + suffix, true
	}
	return prefix + intPart + "." + strings.Repeat("0", n) + suffix, true
}

// hasASCIILetter 串里有没有 ASCII 字母（只判字母，数字与符号不算——`0` 与 `$` 都留在码上）。
func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}
