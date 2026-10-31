// theme_test.go：版式 token 抽取层的判据。
//
// 两种夹具各有用途：九套内置模板是**真实输入**（内置那九套是这条链路唯一会天天吃的东西，
// 手造的漂亮夹具证不了它们能读出来）；小段 CSS 用来钉「读错了会怎样」的那几条边界
// （@media 覆盖、层叠后写、字族归类）。
package render

import (
	"strings"
	"testing"
)

// builtinHTML 直接读嵌入那份出厂模板的字节，不走 BuiltinBytes。
//
// 后者现在吃数据根目录（库不在盘上时会先释放一遍），拿它当夹具就等于把本层的判据
// 挂在「磁盘上那份库此刻是什么」上——重新发布模板时这一批测试会跟着抖，而抖的原因与主题无关。
func builtinHTML(t *testing.T, id string) []byte {
	t.Helper()
	b, err := builtInFS.ReadFile("templates/" + id + ".html")
	if err != nil {
		t.Fatalf("%s：读内置模板失败 %v", id, err)
	}
	return b
}

// TestExtractThemeBuiltins 九套内置模板逐枚点名读数。
//
// 期望值不是照抄本文件的实现算出来的：每一枚都对着 templates/*.html 里那条 CSS 手核
// （accent 取 .sec h2 的 border-bottom、name 取层叠后最后一条 .hd h1、内距取 width:210mm 那条 padding）。
// 换算：13px→9.75pt、15px→11.25pt、2px 线→12（1/8 磅）、18mm→1020 缇、16mm→907 缇。
func TestExtractThemeBuiltins(t *testing.T) {
	cases := []struct {
		id     string
		accent string
		namePt float64 // CSS px，读的是原始值
		center bool
		latin  string // 西文字族：font-family 里第一枚非中日韩的名字
		east   string // 中文字族：列表里没有中文名字时是缺省黑体
	}{
		{"classic", "1F3A5F", 30, true, "Noto Serif SC", "Noto Serif SC"},
		{"creative", "7C3AED", 26, false, "Noto Sans SC", "Noto Sans SC"},
		{"editorial", "C0392B", 28, false, "Noto Serif SC", "Noto Serif SC"},
		{"elegant", "B8860B", 30, true, "Noto Serif SC", "Noto Serif SC"},
		{"left-right", "0F766E", 26, false, "Noto Sans SC", "Noto Sans SC"},
		{"minimalist", "333333", 26, false, "Noto Sans SC", "Noto Sans SC"},
		{"modern", "2563EB", 26, false, "Noto Sans SC", "Noto Sans SC"},
		// swiss 是九套里唯一一列西文名没有中文字族的：西文落到 Helvetica Neue、
		// 中文那一格回缺省黑体。这两枚各指一个字族正是 Word 的 rFonts 形状。
		{"swiss", "E23B3B", 28, false, "Helvetica Neue", "Microsoft YaHei"},
		{"timeline", "4F46E5", 26, false, "Noto Sans SC", "Noto Sans SC"},
	}
	for _, c := range cases {
		b := builtinHTML(t, c.id)
		got := ExtractTheme(b)
		if got.Accent != c.accent {
			t.Errorf("%s：强调色读到 %q，期望 %q", c.id, got.Accent, c.accent)
		}
		if got.NamePt != c.namePt {
			t.Errorf("%s：姓名字号读到 %vpx，期望 %vpx（层叠后最后一条 .hd h1）", c.id, got.NamePt, c.namePt)
		}
		if got.CenterName != c.center {
			t.Errorf("%s：居中读到 %v，期望 %v", c.id, got.CenterName, c.center)
		}
		// 以下四枚九套全同：它们变了就说明模板形状动了，而模板形状一动，
		// Word/PPT 两条出口的判据要跟着重算，所以逐枚点名而不是只测一枚。
		if got.SectionPt != 15 {
			t.Errorf("%s：栏目标题字号读到 %vpx，期望 15px", c.id, got.SectionPt)
		}
		if got.RuleEighths != 12 {
			t.Errorf("%s：栏目下划线读到 %d（1/8 磅），期望 12（＝2px）", c.id, got.RuleEighths)
		}
		if got.Muted != "666666" {
			t.Errorf("%s：次要色读到 %q，期望 666666", c.id, got.Muted)
		}
		if got.MarginTop != 1020 || got.MarginRight != 907 || got.MarginBottom != 1020 || got.MarginLeft != 907 {
			t.Errorf("%s：页面内距读到 %d/%d/%d/%d，期望 1020/907/1020/907（18mm 16mm）",
				c.id, got.MarginTop, got.MarginRight, got.MarginBottom, got.MarginLeft)
		}
		if got.BodyPt != 13 {
			t.Errorf("%s：正文字号读到 %vpx，期望 13px", c.id, got.BodyPt)
		}
		if got.FontLatin != c.latin || got.FontEastAsia != c.east {
			t.Errorf("%s：字族读到 latin=%q eastAsia=%q，期望 %q / %q",
				c.id, got.FontLatin, got.FontEastAsia, c.latin, c.east)
		}
		// 九套都写 line-height:1.6。读到 0 就说明无单位倍数那一档没被认出来，
		// 而 Word 那边行距会退回单倍——页面看起来「挤了」，没有人会想到是这里。
		if got.LineHeight != 1.6 {
			t.Errorf("%s：行距倍数读到 %v，期望 1.6", c.id, got.LineHeight)
		}
	}
}

// TestExtractThemeSwissKeepsSectionRule swiss 的头部也画了一条 3px 同色线（`.hd{border-bottom:3px}`），
// 而栏目标题是 2px。这一条钉住「读的是 h2 那一族，不是文件里第一条 border-bottom」。
func TestExtractThemeSwissKeepsSectionRule(t *testing.T) {
	if got := ExtractTheme(builtinHTML(t, "swiss")).RuleEighths; got != 12 {
		t.Errorf("栏目下划线粗细读到 %d（1/8 磅），期望 12＝2px：读到 18 就说明把 .hd 那条 3px 当成了栏目标题的线", got)
	}
}

// TestExtractThemeLeftRightMarginsFirstRule 左右分栏在文件末尾把 .page 整条重写成一列
// （`.page{display:flex;padding:0}`），页面内距必须仍取前面那条 width:210mm 的 18mm 16mm。
func TestExtractThemeLeftRightMarginsFirstRule(t *testing.T) {
	if got := ExtractTheme(builtinHTML(t, "left-right")).MarginTop; got != 1020 {
		t.Errorf("页面内距读到 %d 缇，期望 1020：读到 0 就说明把后写的那条 padding:0 当成了页面内距", got)
	}
}

// TestExtractThemeIgnoresAtBlocks @media 与 @page 里的声明不许进读数。
//
// 这是本层最像「静默读错」的一处：夹具故意把窄屏内距写成 5mm、把 @page 的 margin 写成 0，
// 只要哪一段 @ 块没摘干净，页面内距就会跟着变，而 Word 打开照样是一份合法文件。
func TestExtractThemeIgnoresAtBlocks(t *testing.T) {
	html := `<html><head><style>
@page{size:A4;margin:0}
@media print{body{-webkit-print-color-adjust:exact}}
@media (max-width:760px){.page{padding:5mm 4mm}.hd h1{font-size:99px}}
*{box-sizing:border-box;margin:0;padding:0}
body{font-family:'Noto Sans SC',sans-serif;color:#1f2937;font-size:13px}
.page{width:210mm;min-height:297mm;padding:18mm 16mm;background:#fff}
.sec h2{font-size:15px;color:#2563eb;border-bottom:2px solid #2563eb}
</style></head><body><div class="page"></div></body></html>`
	got := ExtractTheme([]byte(html))
	if got.MarginTop != 1020 || got.MarginLeft != 907 {
		t.Errorf("页面内距读到 %d/%d，期望 1020/907：@media 里那条 5mm 4mm 漏进来了", got.MarginTop, got.MarginLeft)
	}
	if got.NamePt != 0 {
		t.Errorf("姓名字号读到 %v，期望 0：@media 里那条 99px 漏进来了（窄屏形状不该进 Word）", got.NamePt)
	}
	if got.Accent != "2563EB" {
		t.Errorf("强调色读到 %q，期望 2563EB", got.Accent)
	}
}

// TestExtractThemeCascadeLastWins 同名规则后写覆盖先写（CSS 层叠）。
func TestExtractThemeCascadeLastWins(t *testing.T) {
	html := `<style>
.hd h1{font-size:26px;color:#111111}
.sec h2{font-size:15px;color:#2563eb;border-bottom:2px solid #2563eb}
.hd{text-align:left}
.hd{text-align:center}
.hd h1{font-size:30px}
</style>`
	got := ExtractTheme([]byte(html))
	if got.NamePt != 30 {
		t.Errorf("姓名字号读到 %v，期望 30：层叠要取最后一条", got.NamePt)
	}
	if !got.CenterName {
		t.Error("居中读到 false，期望 true：先 left 后 center，最后那条说了算")
	}
}

// TestExtractThemeNoCSS 没有任何 CSS 时全部读零值，且不报错、不 panic。
//
// 这一条是「绝不报错」那硬规矩的正面判据：用户上传的模板可能整份是外链样式表，
// 读不出 token 只意味着 Word 不上色，不意味着转换失败。
func TestExtractThemeNoCSS(t *testing.T) {
	for _, in := range []string{"", "<html><body>hi</body></html>", "<style></style>", "<style>{</style"} {
		if got := ExtractTheme([]byte(in)); got != (ThemeSpec{}) {
			t.Errorf("输入 %q 读出 %+v，期望全零值", in, got)
		}
	}
}

// TestExtractThemeAccentFallbackNoBorder 没有 border-bottom 时退回「最频繁的彩色」，
// 而灰与白不许被当成彩色（否则 Word 的标题会跟正文一个色）。
func TestExtractThemeAccentFallbackNoBorder(t *testing.T) {
	html := `<style>
body{font-family:Arial;color:#333333;font-size:13px}
.a{color:#0f766e}.b{color:#0f766e}.c{color:#666666}.d{color:#ffffff}
</style>`
	got := ExtractTheme([]byte(html))
	if got.Accent != "0F766E" {
		t.Errorf("强调色回落读到 %q，期望 0F766E（两票的彩色）", got.Accent)
	}
	if got.Muted != "666666" {
		t.Errorf("次要色读到 %q，期望 666666：#333 是正文色、#fff 是纸白，都不该占这个位置", got.Muted)
	}
}

// TestSplitFamilies 字族列表拆西文与中文两枚，通用字族名不进。
func TestSplitFamilies(t *testing.T) {
	cases := []struct{ in, latin, east string }{
		{`'Noto Serif SC','Songti SC',serif`, "Noto Serif SC", "Noto Serif SC"},
		{`'Helvetica Neue',Arial,sans-serif`, "Helvetica Neue", "Microsoft YaHei"},
		{`"Microsoft YaHei",sans-serif`, "Microsoft YaHei", "Microsoft YaHei"},
		{`宋体, Tahoma`, "Tahoma", "宋体"},
		// 名字里带字母 k 的西文族不许被认成中文字族——早先片段表里有一条裸的 "K"，
		// 命中 Book/Franklin 这一类，后果是 ascii 那格落到黑体上，整份文档的西文跟着换字。
		{`'Franklin Gothic Book', Arial, sans-serif`, "Franklin Gothic Book", "Microsoft YaHei"},
		{`'Noto Sans CJK JP', sans-serif`, "Noto Sans CJK JP", "Noto Sans CJK JP"},
		{`Kaiti, serif`, "Kaiti", "Kaiti"},
		// 只剩通用字族名（serif）时交两枚空：那句 serif 说的是「浏览器自己那本衬线」，
		// 具体是哪一款谁也不知道，硬猜一枚 Microsoft YaHei 会把 Word 里本来正常的西文
		// （Calibri）也一起改掉——空着让写手维持出厂字族才是诚实的那一半。
		{`serif`, "", ""},
		{``, "", ""},
	}
	for _, c := range cases {
		l, e := splitFamilies(c.in)
		if l != c.latin || e != c.east {
			t.Errorf("splitFamilies(%q) = (%q,%q)，期望 (%q,%q)", c.in, l, e, c.latin, c.east)
		}
	}
}

// TestNormalizeHex #rgb / #rrggbb / #rrggbbaa 三种写法都收，非法的回空串。
func TestNormalizeHex(t *testing.T) {
	cases := []struct{ in, want string }{
		{"#666", "666666"},
		{"#1f3a5f", "1F3A5F"},
		{"#2563ebff", "2563EB"},
		{"#12", ""},
		{"#gggggg", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := normalizeHex(c.in); got != c.want {
			t.Errorf("normalizeHex(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestHalfPointsAndTwips 两处单位换算各钉一枚真数：字号 13px→10pt（半磅 20）、18mm→1020 缇。
func TestHalfPointsAndTwips(t *testing.T) {
	if got := (ThemeSpec{BodyPt: pxToPt(13)}).BodyHalfPoints(); got != 20 {
		t.Errorf("13px 正文折成半磅是 %d，期望 20（＝10pt）", got)
	}
	if got := pxToPt(15); got != 11.25 {
		t.Errorf("15px 折成磅是 %v，期望 11.25", got)
	}
	if got := toTwips("18", "mm"); got != 1020 {
		t.Errorf("18mm 折成缇是 %d，期望 1020", got)
	}
	if got := toTwips("16", "mm"); got != 907 {
		t.Errorf("16mm 折成缇是 %d，期望 907", got)
	}
	if got := CSSPxToHalfPoints(0); got != 0 {
		t.Errorf("0px 折成半磅是 %d，期望 0（0 的语义是「没读到，写手不改」）", got)
	}
}

// TestUnitlessLineHeightOnlyUnitlessMultiplier 行距只认「无单位倍数」那一档：px 与百分号都回 0（＝不改）。
//
// 为什么单独钉这一条：九套内置模板全写 `line-height:1.6`，于是「把 26px 当成 26 倍」这个错
// 在内置夹具上完全不可见——而它落进 Word 是一份每行一页的文档，比「行距没改」糟得多。
func TestUnitlessLineHeightOnlyUnitlessMultiplier(t *testing.T) {
	for _, c := range []struct {
		css  string
		want float64
	}{
		{"line-height:1.6", 1.6},
		{"line-height:26px", 0},
		{"line-height:160%", 0},
		{"line-height:0", 0},
	} {
		html := `<style>body{font-family:'Noto Sans SC',sans-serif;color:#1f2937;` + c.css + `}</style>`
		if got := ExtractTheme([]byte(html)).LineHeight; got != c.want {
			t.Errorf("%s 读出行距 %v，期望 %v", c.css, got, c.want)
		}
	}
}

// TestExtractThemeFromRenderedPage 抽取器吃的就是渲出来的那份页面（导出层正是这么用它的）。
func TestExtractThemeFromRenderedPage(t *testing.T) {
	b := builtinHTML(t, "modern")
	html, err := RenderBytes(b, "modern", []byte(`{"basic":{"name":"张三"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), "张三") {
		t.Fatal("夹具页面没渲出姓名，这条判据无从谈起")
	}
	if got := ExtractTheme(html).Accent; got != "2563EB" {
		t.Errorf("从渲好的页面读到 %q，期望 2563EB", got)
	}
}
