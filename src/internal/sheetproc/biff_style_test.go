package sheetproc

// .xls 衣服层的判据：四张表（FONT/FORMAT/XF/PALETTE）解成与 .xlsx 同一份 cellStyle。
//
// 这一族的错法有一种共同形状：**号对了，衣服错了**。它不会让预览打不开，只会让某一格
// 悄悄穿上隔壁那件——4 号那枚字体洞没补、调色板默认表没铺、七位的「自动」色号当成十六位、
// 线型号与 CSS 表的行错位。每一种在页面上都表现为「有个颜色/有根线，就是不对」，
// 而用户与排查的人都看不出文件里写的是几号。所以这里每条都点名那个号与那句位段。
//
// 与 .xlsx 那一侧（styles_test.go）的关系是「同一把尺子量两件衣服」：凡是两边共用的判定
// （borderCSS 的下标、fillAccount 的那 1..16 那条界、unresolvedColor 与 fillNoColor 怎么分账、
// numfmtNumeric）都只在一处实现，这里的判据负责证明 .xls 那条来路也走到了同一个实现上。
//
// 畸形那一支（字体号越界、XF 不足 20 字节）不进合成件：那类字节直接搭 biffStyles，
// 走 synth 的话第二个读者（xlrd）在值层就可能整份放弃，把「本层比参考实现耐读」这一档
// 混进衣服判据里，账面就分不清是谁的说法了（三档的划分见 biff_test.go 文件头）。

import (
	"strings"
	"testing"
)

// dressBook 装配一份衣服判据专用的工作簿：字体、附加记录（FORMAT/PALETTE）、XF 按这个次序排。
// 返回开好的簿与一个照着它配好的解衣器。
//
// 附加记录必须排在 XF **之前**，这不是排版偏好而是第二个读者的读法决定的：被移植的那份在
// 处理每条 XF 的当场就去 format_map 里回查那个号，查不到便把号抹成 0
// （源: xlrd/formatting.py:1009-1014 —— 这一段在 handle_xf 里，不在收尾的 xf_epilogue 里），
// 所以「先写衣服、后写格式码」的次序在它眼里等于「这件衣服没有格式码」。真机 Excel 就是先写
// FORMAT 再写 XF（22 份语料的差分这一项全绿量的正是这一条），夹具要照同一个次序排，
// 否则差分比出来的是夹具的排版，不是位段的读法。
//
// 这里要的只是「字节一定走过 openBiffBook 那四条 case」——直接搭 biffStyles 证不了读法，只能证解法。
func dressBook(t *testing.T, name string, fonts []fontSpec, xfs []xfSpec, extra ...[]byte) (*biffBook, *biffStyler) {
	t.Helper()
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252))
	for _, f := range fonts {
		global = cat(global, fontRec(f))
	}
	// 附加记录逐条接上去：cat 的 `slice...` 那一形只能当唯一实参用，前面不能再放一个 []byte。
	for _, e := range extra {
		global = cat(global, e)
	}
	for _, x := range xfs {
		global = cat(global, xfRec(x))
	}
	body := bookStream(global, sheetSpec{name: "衣服表", visible: true, body: sheetStream(rNumber(0, 0, 0, 1))})
	b := synth(t, name, body)
	return b, newBiffStyler(b.styles)
}

// TestBiffFontTableKeepsTheHoleAtFour Excel 从不写第 5 条 FONT 记录，而字体号照旧把 4 算进去。
//
// 这条钉的是「表的下标」本身：不补那一枚洞的话 4 号往后每一件衣服都穿错字体，
// 而症状是整页字族换了一种、没有任何一格报错（源: xlrd/formatting.py:271-277 插 Dummy Font）。
func TestBiffFontTableKeepsTheHoleAtFour(t *testing.T) {
	names := []string{"AA", "BB", "CC", "DD", "EE", "FF"}
	fonts := make([]fontSpec, 0, len(names))
	for _, n := range names {
		fonts = append(fonts, fontSpec{name: n, heightTw: 200, weight: 400})
	}
	b, d := dressBook(t, "font-hole", fonts, []xfSpec{{font: 5}})
	st := b.styles
	if len(st.fonts) != 7 {
		t.Fatalf("写了 6 枚字体，表里却是 %d 枚：4 号那个洞没补或补多了", len(st.fonts))
	}
	if st.fonts[4].name != "Dummy Font" {
		t.Errorf("4 号那枚是 %q，期望补进去的占位字体", st.fonts[4].name)
	}
	// 第 5 枚写的是 EE：洞补对了它才落在 5 号（落在 4 号就是没补）
	if st.fonts[5].name != "EE" || st.fonts[6].name != "FF" {
		t.Errorf("5/6 号读成 %q / %q，期望 EE / FF", st.fonts[5].name, st.fonts[6].name)
	}
	// 查表那一侧也要走一遍：0 号衣服写着 5 号字体，解出的字族必须是第 5 枚写的那一个
	if got := d.get(0).family; got != "EE" {
		t.Errorf("穿 0 号衣服、写 5 号字体，解出的字族是 %q，期望 EE（号与字体的对应被挪过）", got)
	}
}

// TestBiffPaletteDefaultTableThenOverride 那 56 枚默认色必须先铺上，PALETTE 记录再来覆盖。
//
// 少了默认表：真机文件绝大多数不写 PALETTE，于是「10 号红」解不出色，整页文字全黑、底色全无，
// 而文件里明明写着色号。前八枚是不变量，PALETTE 也改不到它们（源: xlrd/formatting.py:109-118）。
func TestBiffPaletteDefaultTableThenOverride(t *testing.T) {
	b, d := dressBook(t, "palette-default",
		[]fontSpec{{name: "宋体", heightTw: 200, colour: 10}, {name: "白", heightTw: 200, colour: 1}},
		[]xfSpec{{font: 0}, {font: 1}})
	if got := d.get(0).color; got != "ff0000" {
		t.Errorf("10 号解成 %q，默认调色板里它是红", got)
	}
	// 覆盖 8/9/10 三枚：10 号换了，1 号（不变量那族）纹丝不动
	_, d2 := dressBook(t, "palette-override",
		[]fontSpec{{name: "宋体", heightTw: 200, colour: 10}, {name: "白", heightTw: 200, colour: 1}},
		[]xfSpec{{font: 0}, {font: 1}},
		paletteRec([3]byte{1, 2, 3}, [3]byte{4, 5, 6}, [3]byte{7, 8, 9}))
	if got := d2.get(0).color; got != "070809" {
		t.Errorf("PALETTE 覆盖后 10 号是 %q，期望 070809（第 3 条落在 8+2 号）", got)
	}
	if got := d2.get(1).color; got != "ffffff" {
		t.Errorf("1 号被改成了 %q：那八枚是不变量，文件里也不该动", got)
	}
	// 默认表与覆盖表的界线也要看得见：8 号往后是被覆盖的那一段
	if _, ok := b.styles.colourAt(63); !ok {
		t.Error("63 号解不出：默认表只有 56 枚，铺到 8..63 才对")
	}
	if _, ok := b.styles.colourAt(64); ok {
		t.Error("64 号（系统色）解出了色值：那两枚本族就不该认")
	}
}

// TestBiffAutomaticColourIsNotPainted 0x7FFF 那句「自动」不是一种颜色，也不是一笔损失。
//
// 把它当颜色送进调色板查一遍会解不出，于是白记一笔 unresolvedColor；把它当 0 号则整页变成黑，
// 而那是替文件编了一个它没写的声明（源: xlrd/formatting.py:125-126 把这一号设成 None）。
func TestBiffAutomaticColourIsNotPainted(t *testing.T) {
	_, d := dressBook(t, "font-auto-colour",
		[]fontSpec{{name: "宋体", heightTw: 200, colour: 0x7FFF}},
		[]xfSpec{{font: 0}})
	s := d.get(0)
	if s.color != "" {
		t.Errorf("「自动」被画成了 %q", s.color)
	}
	if d.unresolvedColor != 0 {
		t.Errorf("「自动」被记了 %d 笔读不到的颜色：它说的是用缺省色，不是损失", d.unresolvedColor)
	}
}

// TestBiffColourIndexOutsideTheMapIsAccounted 写着色号却解不出色值：点名，不猜一个色。
//
// 64/65 是系统色（窗口文字/窗口底色），本族不替用户猜他的主题色；猜出来的症状是
// 「预览里白底黑字挺正常」而 Excel 上是另一个色。
func TestBiffColourIndexOutsideTheMapIsAccounted(t *testing.T) {
	_, d := dressBook(t, "font-unknown-colour",
		[]fontSpec{{name: "宋体", heightTw: 200, colour: 64}},
		[]xfSpec{{font: 0}})
	if d.get(0).color != "" {
		t.Error("64 号被解出了一个颜色")
	}
	if d.unresolvedColor != 1 {
		t.Errorf("解不出的色号记了 %d 笔，期望 1 笔", d.unresolvedColor)
	}
}

// TestBiffBorderLineStyleSharesXlsxTable 四位线型号直接落进 borderCSS：两边下标是同一个号。
//
// 这是 biff_style.go 那条「不需要第三张对照表」的兑现。错位一档的症状是 medium 画成 thin、
// double 画成 hair——页面上每种都「像一根线」，谁也不会去数它是第几行。
// 两条实心的字面值（1→1px solid、2→2px solid）钉住起点，其余逐行对着共用那张表比。
func TestBiffBorderLineStyleSharesXlsxTable(t *testing.T) {
	xfs := make([]xfSpec, 0, 14)
	for n := 1; n < len(borderCSS); n++ {
		xfs = append(xfs, xfSpec{left: n})
	}
	_, d := dressBook(t, "border-styles", []fontSpec{{name: "宋体", heightTw: 200}}, xfs)
	for n := 1; n < len(borderCSS); n++ {
		want := borderCSS[n].width + " " + borderCSS[n].style + " #000000"
		// 衣服号是 n-1：这一族的第 0 件穿的是第 1 号线型（号与衣服下标差一格，写反了整表错位）
		if got := d.get(n - 1).border[sideLeft]; got != want {
			t.Errorf("线型 %d 号画成 %q，期望 %q", n, got, want)
		}
	}
	if got := d.get(0).border[sideLeft]; got != "1px solid #000000" {
		t.Errorf("thin 是 %q：1 号那一行被人挪过", got)
	}
	if got := d.get(1).border[sideLeft]; got != "2px solid #000000" {
		t.Errorf("medium 是 %q：2 号那一行被人挪过", got)
	}
	// 点划族那六行（8..13）CSS 里没有对应型，逐行计数：一句「有 N 处画不像」要说得出 N
	if d.dashDot != len(borderCSS)-8 {
		t.Errorf("点划族记了 %d 笔，期望 %d 笔（borderCSS 第 8 行往后）", d.dashDot, len(borderCSS)-8)
	}
	// 越界的号不猜：四位字段存不下 99，这里从 XF 表外面问，走的是 get 那条越界保护
	if s := d.get(99); *s != (cellStyle{}) {
		t.Errorf("99 号衣服解出了 %+v，期望整套缺省", *s)
	}
	// 贴着表尾的那一号才是那条保护的边界：>= 写成 > 时 99 照旧回缺省，而「件数」这一个号
	// 会走到取表那一句上（整趟预览就此异常）。边界必须按号点名，不能只问一个远处的。
	if s := d.get(len(xfs)); *s != (cellStyle{}) {
		t.Errorf("%d 号（表里最后一件的下一号）解出了 %+v，期望整套缺省", len(xfs), *s)
	}
}

// TestBiffBorderColourUsesTheSevenBitAuto XF 那四枚边框色是**七位**字段，「自动」是 0x7F 不是 0x7FFF。
//
// 拿 0x7FFF 去比，这一号永远不相等，于是每一条自动色边框都被记成「读不到颜色」——
// 白报一片损失，而 Excel 与页面上画的都是黑。四枚底色字段同理（见 fillOf 那一条）。
// 掩码本身由 xlrd 那三行 0x007f0000/0x3f800000 钉住（formatting.py:768-771）。
func TestBiffBorderColourUsesTheSevenBitAuto(t *testing.T) {
	_, d := dressBook(t, "border-auto-colour", []fontSpec{{name: "宋体", heightTw: 200}},
		[]xfSpec{
			{left: 1, leftCol: biffAutoColour7}, // 自动：落黑，不记笔
			{left: 1, leftCol: 4},               // 蓝：解出调色板那个蓝
			{left: 1, leftCol: 64},              // 系统色：解不出，记一笔，仍画黑
		})
	if got := d.get(0).border[sideLeft]; got != "1px solid #000000" {
		t.Errorf("自动色边框是 %q，期望落黑且不换线型", got)
	}
	if got := d.get(1).border[sideLeft]; got != "1px solid #0000ff" {
		t.Errorf("4 号边框色画成 %q，调色板里 4 号是蓝", got)
	}
	if got := d.get(2).border[sideLeft]; got != "1px solid #000000" {
		t.Errorf("64 号边框色画成 %q：解不出就该回落黑，且线型不许变", got)
	}
	if d.unresolvedColor != 1 {
		t.Errorf("三格里解不出的色号记了 %d 笔，期望 1 笔（只有 64 号那一笔）", d.unresolvedColor)
	}
}

// TestBiffBorderFourSidesOwnBitFields 四条边各自的线型号与色号，一件衣服同时写四个不同的号。
//
// 上一条只管「能不能解出色」，这一条管「位段有没有各归各位」：那 8 个字段挤在两个 32 位字里，
// 每一次挪动位移或掩码都只错一条边——左对、右错、上错成下那一族。
// 一件衣服四个号各不相同，任何一位串了位都会画成另一条线或另一种颜色，不必等差分来认。
// 右边界那一枚色号是 64（系统色，解不出）：它同时钉住「右色号是七位」这一条——
// 按六位读会把 0x41 折成 0x00，于是「解不出、记一笔」变成「解得出黑色、不记」，
// 页面上边框颜色一字不差，账面却少报一处损失（源: xlrd/formatting.py:769 那一位掩码，
// 本层刻意不照抄，见 biff_style.go 的 rightColour）。
func TestBiffBorderFourSidesOwnBitFields(t *testing.T) {
	_, d := dressBook(t, "border-four-sides", []fontSpec{{name: "宋体", heightTw: 200}},
		[]xfSpec{{left: 1, right: 2, top: 3, bottom: 4,
			leftCol: 4, rightCol: 64, topCol: 2, bottomCol: 3}})
	s := d.get(0)
	want := [4]string{
		"1px solid #0000ff", // 左：1 号细线 + 4 号蓝
		"2px solid #000000", // 右：2 号中线 + 64 号解不出，落黑
		borderCSS[3].width + " " + borderCSS[3].style + " #ff0000",
		borderCSS[4].width + " " + borderCSS[4].style + " #00ff00",
	}
	for i, name := range []string{"左", "右", "上", "下"} {
		if s.border[i] != want[i] {
			t.Errorf("%s边框是 %q，期望 %q（四条边的位段各写各的号，串了位就会画成隔壁那条）",
				name, s.border[i], want[i])
		}
	}
	if d.unresolvedColor != 1 {
		t.Errorf("四枚色号里记了 %d 笔解不出，期望 1 笔（只有右边界那枚 64 号）", d.unresolvedColor)
	}
}

// TestBiffDiagonalBorderIsCountedNotDrawn 对角线：CSS 的四边里没有这一型，画不出但必须数得出。
//
// 与 .xlsx 那一侧的 TestDiagonalBorderIsAccountedNotDrawn 是同一句话；这里多钉一位：
// 那两位标志（brdbkg1 的 30/31）不许被当成某条边的线型号，否则斜线会变成一条真的左边框。
func TestBiffDiagonalBorderIsCountedNotDrawn(t *testing.T) {
	_, d := dressBook(t, "border-diagonal", []fontSpec{{name: "宋体", heightTw: 200}},
		[]xfSpec{{diagUp: true}, {diagDown: true}, {diagUp: true, diagDown: true}})
	for id := range 3 {
		s := d.get(id)
		for i, name := range []string{"左", "右", "上", "下"} {
			if s.border[i] != "" {
				t.Errorf("%d 号衣服的斜线被安到了第 %d 边（%s）：%q", id, i, name, s.border[i])
			}
		}
	}
	if d.diagonal != 3 {
		t.Errorf("斜线记了 %d 笔，期望 3 笔（两枚标志各算一笔，同一格两枚都写也只算一笔）", d.diagonal)
	}
}

// TestBiffFillPatternFrontColourOnly 底色：只取前景那一枚，图案号决定「算不算一处损失」。
//
// 这里同时钉住三件容易各写一遍的事：
// ① pattern 0 是文件明写的「不填」，即使带着色号也不画；
// ② background_colour_index 两边都不读（判据要能写出来才证得了「没读」）；
// ③ 「自动」那枚 0x7F 落在底色上＝画不出，走 fillAccount 记成 fillNoColor 而不是 unresolvedColor
// ——同一格记两笔的症状是页面上两处损失说成四处（与 .xlsx 那一侧同一条界，见 fillAccount）。
func TestBiffFillPatternFrontColourOnly(t *testing.T) {
	_, d := dressBook(t, "fill-patterns", []fontSpec{{name: "宋体", heightTw: 200}}, []xfSpec{
		{pattern: 1, fgCol: 5, bgCol: 3},      // 实心：只取前景那个黄
		{pattern: 2, fgCol: 3},                // 斜纹：画成一个色并记一笔图案
		{pattern: 1, fgCol: biffAutoColour7},  // 实心却写「自动」：画不出，只记 fillNoColor
		{pattern: 0, fgCol: 5},                // 明写不填：有色也不画
		{pattern: 18, fgCol: biffAutoColour7}, // gray0625 且无色：本来就没色可画，不该记损失
		{pattern: 1, fgCol: 64},               // 色号解不出：一处损失，一句话（fillNoColor）
	})
	if got := d.get(0).fill; got != "ffff00" {
		t.Errorf("实心底色是 %q，期望取前景（5 号黄）而不是背景（3 号绿）", got)
	}
	if got := d.get(1).fill; got != "00ff00" {
		t.Errorf("斜纹刷出来的色是 %q", got)
	}
	if d.patternFx != 1 {
		t.Errorf("图案填充记了 %d 笔，期望 1 笔（只有 2 号那一格）", d.patternFx)
	}
	if got := d.get(2).fill; got != "" {
		t.Errorf("「自动」底色被画成了 %q：Excel 那时装的是主题色，本层不猜", got)
	}
	if got := d.get(3).fill; got != "" {
		t.Errorf("pattern 0 被画成了 %q", got)
	}
	if got := d.get(4).fill; got != "" {
		t.Errorf("gray0625 被画成了 %q", got)
	}
	if got := d.get(5).fill; got != "" {
		t.Errorf("64 号底色被画成了 %q", got)
	}
	// 1/2 号两格各有名分：实心那格「自动」与最后一格「色号解不出」都算 fillNoColor，
	// 而 gray0625 那一格不算——它本来就没色可画。
	if d.fillNoColor != 2 {
		t.Errorf("该有色却读不到记了 %d 笔，期望 2 笔", d.fillNoColor)
	}
	if d.unresolvedColor != 0 {
		t.Errorf("底色这一族多记了 %d 笔 unresolvedColor：那一笔只走文字色与边框色", d.unresolvedColor)
	}
}

// TestBiffAlignmentVocabulary 对齐号解出来的词必须是页面那把尺子认得的词。
//
// 词表由 .xlsx 那一侧定下（styles.go:145 原样收下 excelize 的串、html.go 的 switch 只认那几个词），
// 这里不许另造一套说法。垂直那一族尤其容易写错：Excel 给普通格子写的是 2（bottom）而不是 0，
// 把 2 当缺省值不当声明，整页就会从「贴下沿」飘成「居中」
// （取证: 32 份真机 273,000 格里 vert=2 占 252,094 枚，probe_align.py）。
func TestBiffAlignmentVocabulary(t *testing.T) {
	xfs := make([]xfSpec, 0, 8)
	for h := range 8 {
		xfs = append(xfs, xfSpec{halign: h})
	}
	for v := range 8 {
		xfs = append(xfs, xfSpec{vertical: v})
	}
	_, d := dressBook(t, "alignment", []fontSpec{{name: "宋体", heightTw: 200}}, xfs)
	wantH := []string{"general", "left", "center", "right", "fill", "general", "center", "distributed"}
	for i, want := range wantH {
		if got := d.get(i).halign; got != want {
			t.Errorf("水平 %d 号解成 %q，期望 %q", i, got, want)
		}
	}
	// 垂直 5..7 是「文件里没说」那一种：回空串，对应的声明就不写出去
	wantV := []string{"top", "center", "bottom", "justify", "justify", "", "", ""}
	for i, want := range wantV {
		if got := d.get(8 + i).valign; got != want {
			t.Errorf("垂直 %d 号解成 %q，期望 %q", i, got, want)
		}
	}
	// 水平那一族不许出现页面不认的词：这一条把「词表」这件事钉成契约，而不是靠人记
	for i := range 16 {
		s := d.get(i)
		if s.halign != "" && !strings.Contains("left center right justify distributed fill general", s.halign) {
			t.Errorf("%d 号衣服的水平对齐是 %q：html.go 的 switch 认不出这个词，会被静默丢掉", i, s.halign)
		}
	}
}

// TestBiffWrapIndentAndSuperscript 换行与缩进直接落进 cellStyle；上标/下标只进账。
//
// escapement 那一位是「读到了但画不出来」族里唯一一件属于字体的：td 的一条 style 里没有这一型，
// 悄悄当普通文字画的症状是脚注角标与正文同高，而文件里明明写了它是浮起来的。
func TestBiffWrapIndentAndSuperscript(t *testing.T) {
	_, d := dressBook(t, "wrap-indent-escap",
		[]fontSpec{{name: "宋体", heightTw: 200}, {name: "宋体", heightTw: 200, escap: 1}, {name: "宋体", heightTw: 200, escap: 2}},
		[]xfSpec{{wrap: true, indent: 3}, {font: 1, vertical: biffVBottom}, {font: 2}})
	s := d.get(0)
	if !s.wrap {
		t.Error("align1 位 3 写了换行，解出来没换行")
	}
	if s.indent != 3 {
		t.Errorf("缩进解成 %d，期望 3（align2 的位 0..3）", s.indent)
	}
	// 真机 Excel 给普通格子写的是 2 而不是 0，所以它是一个声明而不是缺省值：
	// 当成缺省不写出去，整页就会从「贴下沿」飘成浏览器自己的居中（那组实测数字写在
	// TestBiffAlignmentVocabulary 的头上，一处一遍，别让它漂）。
	if got := d.get(1).valign; got != "bottom" {
		t.Errorf("vert 2 号解成 %q，期望 bottom", got)
	}
	if got := d.get(1).sizePt; got != 10 {
		t.Errorf("200 缇解成 %v 磅，期望 10（1 磅＝20 缇）", got)
	}
	if d.get(2).valign != "top" {
		t.Error("vert 0 号该是 top：BIFF 的对齐位永远在文件里，没有「没说」这一态")
	}
	if d.superscript != 2 {
		t.Errorf("上标与下标记了 %d 笔，期望 2 笔（1 与 2 各一笔）", d.superscript)
	}
}

// TestBiffFontDecorationsComeFromFlags 粗体/斜体/删除线只认 flags 那一位，下划线两处都认。
//
// weight 是给人看的第二份说法：700 而位 0 没写的那件衣服在 Excel 里也不粗（源: xlrd 同时留了
// f.bold 与 f.weight，读侧一路用 f.bold）。反过来，只写了下划线种类、没写位 2 的那枚在真机语料里
// 出现过（22 份里 3 枚），只认一位的症状是整片下划线静默消失。
func TestBiffFontDecorationsComeFromFlags(t *testing.T) {
	_, d := dressBook(t, "font-decorations",
		[]fontSpec{
			{name: "宋体", heightTw: 200, weight: 700},              // 只有磅重：不粗
			{name: "宋体", heightTw: 200, bold: true, italic: true}, // 两位都写
			{name: "宋体", heightTw: 200, ulType: 1},                // 只有种类：也算下划线
			{name: "宋体", heightTw: 200, strike: true},
		},
		[]xfSpec{{font: 0}, {font: 1}, {font: 2}, {font: 3}})
	s0 := d.get(0)
	if s0.bold {
		t.Error("weight=700 而 flags 位 0 没写，被判成了粗体")
	}
	s1 := d.get(1)
	if !s1.bold || !s1.italic {
		t.Errorf("粗体斜体解成 %+v", s1)
	}
	if !d.get(2).underline {
		t.Error("只写了下划线种类那一枚被当成了没下划线")
	}
	if !d.get(3).strike {
		t.Error("删除线那一位没落到 cellStyle.strike")
	}
}

// TestBiffParentStyleIsNotMerged 单元格 XF 只读自己那 20 字节，不与 parent_style_index 那件母样式合并。
//
// 这是被移植的那份实现的行为（源: xlrd/formatting.py:1067-1087 只打警告、从不合并字段），
// 本层与之同一条尺子（见 mergeWithParent 那一条）。这条判据的存在是为了让那次裁定可见：
// 有人「顺手把母样式合上」时这里会红，而不是页面悄悄多长出几件文件没写的装饰。
func TestBiffParentStyleIsNotMerged(t *testing.T) {
	_, d := dressBook(t, "no-parent-merge",
		[]fontSpec{{name: "正文", heightTw: 200, colour: 0x7FFF}, {name: "标题", heightTw: 400, bold: true, colour: 2}},
		[]xfSpec{
			{font: 1, isStyle: true},        // 0 号是母样式：粗体标题、红字
			{font: 0, parent: 0, indent: 2}, // 1 号是单元格件：只写了自己的字体（自动色）与缩进
		})
	s := d.get(1)
	if s.family != "正文" || s.bold || s.color != "" {
		t.Errorf("1 号衣服被合进了母样式： %+v（期望只读自己那件：正文、不粗、无色）", s)
	}
	if s.indent != 2 {
		t.Errorf("自己的缩进都丢了：%d", s.indent)
	}
	// 母样式自己也是一件衣服：is_style 那一位不参与判断，问几号就解几号
	if m := d.get(0); m.family != "标题" || !m.bold || m.color != "ff0000" {
		t.Errorf("0 号那件母样式解成 %+v", *m)
	}
}

// TestBiffFormatTableLastWriteWins FORMAT 记录同号写两遍时后写的算，且尾部截断不入库。
//
// 真机里 4..25 那几枚内置号偶尔也带 FORMAT（Excel 97 写本地化后的串，
// 源: xlrd/formatting.py:525-566）：号相同内容不同时，文件里最后那一条才是这张表用的那一条。
func TestBiffFormatTableLastWriteWins(t *testing.T) {
	b, _ := dressBook(t, "format-last-wins", []fontSpec{{name: "宋体", heightTw: 200}},
		[]xfSpec{{}}, formatRec(164, "0.0"), formatRec(164, "#,##0.00"), formatRec(165, "0.00%"))
	if got := b.styles.formats[164]; got != "#,##0.00" {
		t.Errorf("164 号留下的是 %q，期望后写那条", got)
	}
	if got := b.styles.formats[165]; got != "0.00%" {
		t.Errorf("165 号是 %q", got)
	}
	if got := b.styles.formats[166]; got != "" {
		t.Errorf("没写过的 166 号却有码 %q：表里混进了别的东西", got)
	}
	// 只有号、一个字符都没有的那条按没写处理：不许给数字格式那一族留一串空码
	b2, _ := dressBook(t, "format-empty", []fontSpec{{name: "宋体", heightTw: 200}},
		[]xfSpec{{}}, rec(opFormat, w16(167)))
	if _, ok := b2.styles.formats[167]; ok {
		t.Error("空格式码入了表")
	}
}

// TestBiffNumfmtRulerIsShared general 该不该靠右那把尺子，两种文件走同一个函数。
//
// 这里钉的是「.xls 这一侧确实走到了 numfmtNumeric，而且它那一段号是真的按自定义那一支处理的」：
// BIFF 的衣服只带一个格式号，自定义码住在 FORMAT 表里，所以「号非 0」在 .xls 这边分不开内置与自定义。
// 判定本身（什么样的码算数的模板）由 styles_test.go 那一条守着，两处各判一遍迟早漂。
func TestBiffNumfmtRulerIsShared(t *testing.T) {
	_, d := dressBook(t, "numfmt-shared", []fontSpec{{name: "宋体", heightTw: 200}},
		[]xfSpec{{fmtKey: 3}, {fmtKey: 164}, {fmtKey: 165}, {fmtKey: 166}, {fmtKey: 0}},
		formatRec(164, "@"), formatRec(165, "0.00"))
	if !d.get(0).numfmtIsNumeric {
		t.Error("内置 3 号在 .xls 这一侧被当成了文本格式")
	}
	if d.get(1).numfmtIsNumeric {
		t.Error("164 号那串 @ 在 .xls 这一侧被当成了数的格式：那格工号会在页面上靠右")
	}
	if !d.get(2).numfmtIsNumeric {
		t.Error("165 号那串 0.00 该是数的格式")
	}
	// 号在 FORMAT 表里没有对应码：回「不是数的格式」，让 alignsRightGeneral 那把按值判的尺子接手
	// ——General 本来就是看值定左右的，这里不许替文件编一个数格式出来。
	if d.get(3).numfmtIsNumeric {
		t.Error("没码的 166 号被判成了数的格式")
	}
	// 0 号（General）与「没码」同一条路：真机语料里绝大多数格穿的就是这一号，
	// 把它当成数的格式，文字格就会全体靠右——那正是 .xlsx 一侧 xfOf 给 0 号的同一个答案。
	if d.get(4).numfmtIsNumeric {
		t.Error("0 号 General 被判成了数的格式")
	}
}

// TestBiffRefIndexIsSwappedPerSheet 一张表的「格 → 衣服号」索引整份换，不往里加。
//
// 号是按格问的（spillsRight 问的是行尾以外那一格）。两张表都有 B7 时留着旧那份，
// 页面就会拿隔壁表的底色来挡这一表的溢出——症状是「只有第二张表右上角那一块不画网格线」。
// 问不到的格回 0 号，与 .xlsx 那一侧 xfOf 取不到当 0 同形（0 正是 Excel 自己的缺省件）。
func TestBiffRefIndexIsSwappedPerSheet(t *testing.T) {
	fonts := []fontSpec{{name: "宋体", heightTw: 200}}
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252))
	for _, f := range fonts {
		global = cat(global, fontRec(f))
	}
	for _, x := range []xfSpec{{}, {pattern: 1, fgCol: 5}, {pattern: 1, fgCol: 3}} {
		global = cat(global, xfRec(x))
	}
	// 两张表都在 B7（第 6 行第 1 列）写字、各穿不同号；第一张另外在 C3 写一格，第二张不写——
	// 只有这种「上一张有、这一张没有」的格才量得出整份换与往里加：同名那格两种做法都会覆盖成新号。
	s1 := sheetStream(rNumber(6, 1, 1, 1), rNumber(2, 2, 1, 5))
	s2 := sheetStream(rNumber(6, 1, 2, 2))
	file := synth(t, "ref-index-two-sheets", bookStream(global,
		sheetSpec{name: "一", visible: true, body: s1},
		sheetSpec{name: "二", visible: true, body: s2}))
	d := newBiffStyler(file.styles)
	refs := file.worksheets()
	if len(refs) != 2 {
		t.Fatalf("夹具该有两张表，读到 %d 张", len(refs))
	}
	sh1, err := file.readSheet(refs[0])
	if err != nil {
		t.Fatal(err)
	}
	sh2, err := file.readSheet(refs[1])
	if err != nil {
		t.Fatal(err)
	}
	d.useSheet(sh1)
	if got := d.xfAt("B7"); got != 1 {
		t.Fatalf("第一张表的 B7 是 %d 号，期望 1", got)
	}
	if got := d.xfAt("ZZ99"); got != 0 {
		t.Errorf("问不到的格是 %d 号，期望按缺省 0 号处理", got)
	}
	d.useSheet(sh2)
	if got := d.xfAt("B7"); got != 2 {
		t.Errorf("换表后 B7 还是 %d 号：索引没整份换掉，隔壁表的底色会来挡这一表的溢出", got)
	}
	// 第一张写在 C3 的那一格到第二张里必须问不到（回 0 号缺省件）：留着旧索引的话，
	// 第二张表 C3 会穿上前一张那件黄底衣服——这一条才是「整份换」而不是「往里加」的判据。
	if got := d.xfAt("C3"); got != 0 {
		t.Errorf("换表后 C3 是 %d 号，期望 0：上一张表那格的衣服留到了这一张", got)
	}
	if got := d.get(d.xfAt("B7")).fill; got != "00ff00" {
		t.Errorf("第二张表的 B7 底色是 %q，期望绿（00ff00）", got)
	}
}

// TestBiffShortStyleRecordHoldsItsPlace XF 不足 20 字节时照样入表，并要说得出几条。
//
// 跳过那一件的话整张表往左挪一格，每一格都穿上隔壁那件衣服——比这一件少穿几样严重得多。
// 这一族直接搭 biffStyles：被截断的记录在第二个读者眼里是「本层比参考实现耐读」那一档，
// 混进合成件会让账面分不清是谁的说法（三档的划分见 biff_test.go 文件头）。
func TestBiffShortStyleRecordHoldsItsPlace(t *testing.T) {
	st := newBiffStyles()
	st.fonts = []biffFont{{name: "正文", heightTw: 200}, {name: "别的", heightTw: 200, colour: 2}}
	st.readXF(cat(w16(1), w16(0), []byte("短"))) // 只有 7 字节：字体号读得到，其余按没写
	st.readXF(xfBody(xfSpec{font: 0, pattern: 1, fgCol: 5}))
	st.finish()
	if len(st.xfs) != 2 {
		t.Fatalf("两条 XF 只入表 %d 条：号与文件里对不上了", len(st.xfs))
	}
	if st.xfs[0].font != 1 {
		t.Errorf("短那条的字体号读成 %d，期望 1", st.xfs[0].font)
	}
	if st.xfs[0].brdbkg2 != 0 {
		t.Errorf("短那条读出了越界的位段（%08x）：越界该回零，不该读到隔壁字节", st.xfs[0].brdbkg2)
	}
	if got := st.xfs[1].pattern(); got != 1 {
		t.Errorf("后那条完整的衣服图案号是 %d，期望 1：表挪位了", got)
	}
	if len(st.notes) != 1 || !strings.Contains(st.notes[0], "不足 20 字节") {
		t.Errorf("页面上没说这条短记录：%v", st.notes)
	}
	if !strings.Contains(st.notes[0], "1 件") {
		t.Errorf("没点名几件短衣服：%q", st.notes[0])
	}
}

// TestBiffStylerSatisfiesThePageSeam 两件解衣器都满足页面那一侧唯一需要的能力。
//
// 这条是编译期的：styler 那两个方法一改动签名，这里立刻红，而不是等渲染那一族在运行时发现
// .xls 那支接不上（接不上的症状是预览直接拒绝 .xls，而衣服层一路都是绿的）。
func TestBiffStylerSatisfiesThePageSeam(t *testing.T) {
	var _ styler = (*biffStyler)(nil)
	var _ styler = (*styleDecoder)(nil)
}
