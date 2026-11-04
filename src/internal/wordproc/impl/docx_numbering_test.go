package impl

// 列表编号读侧的判据：把 `w:numPr` 的引用解成画面上的那一串标记，并把这一级自带的缩进
// 放进与版式同一条取层链里。
//
// 夹具的形状抄自本机三份真机文件（实测记录在 docs/docx-numbering-read-side.md）：
//   - 项目符号级写 `<w:numFmt w:val="bullet"/><w:lvlText w:val="•"/>`，圆点是**字面 U+2022**，
//     该级不带 w:rFonts；
//   - 每一枚 w:lvl 都自带一份 w:ind（实测 6/6 与 54/54 全带），调研报告那份是 720/1440/2160
//     配 hanging 360，协议那份是 360 起每级 +420 配 hanging 420。也就是说
//     「列表比正文缩进进去一圈、标记又探回左边」这件事全住在编号定义里，正文一个字不写，
//     而递增量随模板变——所以夹具与判据都按当枚 w:lvl 现读，不许用常量兜；
//   - 同一份 abstractNum 被 numId 10／11／12 三条实例各自引用（三条列表各自独立数数）。
//
// 数值一律从夹具里的 twips 手推到磅（/20），与 docx_layout_test.go、docx_tabs_test.go 同一口径：
// 720→36pt、1440→72pt、360→18pt 的悬挂。期望值全部是「按规范现算」的字符，不是从代码里抄的。

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// ──── 夹具 ────

// numDefBullet 一份两级的项目符号定义（abstractNum 1）：• 与 ◦，各自带 720/360 与 1440/360 的缩进。
const numDefBullet = `<w:abstractNum w:abstractNumId="1">` +
	`<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="•"/>` +
	`<w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="◦"/>` +
	`<w:pPr><w:ind w:left="1440" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum>`

// numDefMulti 一份四级的混排定义（abstractNum 2）：十进制／小写字母／小写罗马／四位组合。
// 层级 3 的 lvlText 写 `%1.%2.%3.%4.`——它是「一次都没数过的父级也要有值」那条规则的靶子。
const numDefMulti = `<w:abstractNum w:abstractNumId="2">` +
	`<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/>` +
	`<w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="lowerLetter"/><w:lvlText w:val="%2)"/>` +
	`<w:pPr><w:ind w:left="1440" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="2"><w:start w:val="1"/><w:numFmt w:val="lowerRoman"/><w:lvlText w:val="%3."/>` +
	`<w:pPr><w:ind w:left="2160" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="3"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1.%2.%3.%4."/>` +
	`<w:pPr><w:ind w:left="2880" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum>`

// numMain 上面两份定义加四条实例：10、11 各指 bullet 那份，12 指混排那份，
// 13 也指混排那份、但第 0 级被 w:startOverride 改成从 5 起。
const numMain = numDefBullet + numDefMulti +
	`<w:num w:numId="10"><w:abstractNumId w:val="1"/></w:num>` +
	`<w:num w:numId="11"><w:abstractNumId w:val="1"/></w:num>` +
	`<w:num w:numId="12"><w:abstractNumId w:val="2"/></w:num>` +
	`<w:num w:numId="13">` +
	`<w:lvlOverride w:ilvl="0"><w:startOverride w:val="5"/></w:lvlOverride>` +
	`<w:abstractNumId w:val="2"/></w:num>`

// numPara 一段带编号引用的正文。own 排在 w:numPr **之后**：CT_PPr 的序列里 numPr 在 ind 之前，
// 夹具要写成 Word 打得开的样子。
func numPara(ilvl, numID, own, text string) string {
	inner := `<w:numPr>`
	if ilvl != "" {
		inner += `<w:ilvl w:val="` + ilvl + `"/>`
	}
	inner += `<w:numId w:val="` + numID + `"/></w:numPr>`
	return `<w:p><w:pPr>` + inner + own + `</w:pPr><w:r><w:t>` + text + `</w:t></w:r></w:p>`
}

func plainPara(text string) string {
	return `<w:p><w:r><w:t>` + text + `</w:t></w:r></w:p>`
}

// numBodyMain 十八段，下标就是 p:N：
//
//	 0 numId10/0 → •          1 numId10（**不写 ilvl**）→ •
//	 2 numId10/1 → ◦          3 numId10/0 → •（回浅级，深层计数作废）
//	 4 numId11/0 → •（另一套计数器）5 无编号 → 无标记
//	 6 numId12/0 → 1.         7 numId12/0 → 2.
//	 8 numId12/1 → a)         9 numId12/1 → b)
//	10 numId12/2 → i.        11 numId12/1 → c)（父级续号、子级清零）
//	12 numId12/3 → 2.3.1.1.（第 3 级从没数过，补起点）
//	13 numId13/0 → 5.（startOverride）14 numId13/0 → 6.
//	15 numId12/0 → 3.（13 的改写不许串到 12）
//	16 numId12/0 + 该段自己写 ind left=1000 firstLine=0 → 4.（直接格式顶住编号的两枚缩进）
//	17 numId12/0 + 该段只写 ind left=1000 → 5.（顶住 left、留住房悬挂）
func numBodyMain() string {
	var b strings.Builder
	b.WriteString(numPara("0", "10", "", "甲"))
	b.WriteString(numPara("", "10", "", "乙"))
	b.WriteString(numPara("1", "10", "", "丙"))
	b.WriteString(numPara("0", "10", "", "丁"))
	b.WriteString(numPara("0", "11", "", "戊"))
	b.WriteString(plainPara("正文"))
	b.WriteString(numPara("0", "12", "", "一"))
	b.WriteString(numPara("0", "12", "", "二"))
	b.WriteString(numPara("1", "12", "", "三"))
	b.WriteString(numPara("1", "12", "", "四"))
	b.WriteString(numPara("2", "12", "", "五"))
	b.WriteString(numPara("1", "12", "", "六"))
	b.WriteString(numPara("3", "12", "", "七"))
	b.WriteString(numPara("0", "13", "", "八"))
	b.WriteString(numPara("0", "13", "", "九"))
	b.WriteString(numPara("0", "12", "", "十"))
	b.WriteString(numPara("0", "12", `<w:ind w:left="1000" w:firstLine="0"/>`, "十"))
	b.WriteString(numPara("0", "12", `<w:ind w:left="1000"/>`, "十二"))
	return b.String()
}

// numFixture 装配带编号部件的夹具（部件放在包内标准路径、不写关系条目——
// 走的是 numberingPartName 那条「手改过的包常没有关系条目」回退）。
func numFixture(t *testing.T, body, styles, numXML string) string {
	t.Helper()
	return numFixtureAt(t, body, styles, numXML, "", "", "")
}

// numFixtureAt 同上，但要控三件事：部件放在哪个路径（numName）、关系表里那条指向它的
// numbering 关系（relTarget），以及一枚页眉部件（header，非空时正文末尾要写 sectPr 引用它）。
//
// 为什么把这些摊开：「部件文件名不标准但关系表指得到」与「有关系表却没有该部件」是两条
// 不同的取路（见 numberingPartName 的两个分支），挤在一个固定形状里就只测得到一条。
func numFixtureAt(t *testing.T, body, styles, numXML, numName, relTarget, header string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "in.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"}
	types := `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>`
	rels := ``
	if header != "" {
		rels += `<Relationship Id="rIdH" Type="` + relsNS + `/header" Target="header1.xml"/>`
		types += `<Override PartName="/word/header1.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/>`
	}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			types +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead + `<Relationships xmlns="` + relsNS + `">` +
			`<Relationship Id="rId1" Type="` + relsNS + `/officeDocument" Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(xmlHead + "<w:document " + wNS + "><w:body>" + body +
			"</w:body></w:document>"),
	}
	if header != "" {
		parts["word/header1.xml"] = []byte(xmlHead + "<w:hdr " + wNS + ">" + header + "</w:hdr>")
		order = append(order, "word/header1.xml")
	}
	if styles != "" {
		parts["word/styles.xml"] = []byte(xmlHead + "<w:styles " + wNS + ">" + styles + "</w:styles>")
		order = append(order, "word/styles.xml")
	}
	if numXML != "" {
		name := numName
		if name == "" {
			name = numberingPartWord
		}
		parts[name] = []byte(xmlHead + "<w:numbering " + wNS + ">" + numXML + "</w:numbering>")
		order = append(order, name)
	}
	if relTarget != "" {
		rels += `<Relationship Id="rIdN" Type="` + relsNS + `/numbering" Target="` + relTarget + `"/>`
	}
	if rels != "" {
		parts["word/_rels/document.xml.rels"] = []byte(xmlHead +
			`<Relationships xmlns="` + relsNS + `">` + rels + `</Relationships>`)
		order = append(order, "word/_rels/document.xml.rels")
	}
	if err := ooxml.Build(file, order, parts); err != nil {
		t.Fatalf("装配夹具失败：%v", err)
	}
	return file
}

// measureNum 度量一份带编号的夹具，回整份读数（警告与段落同源，缺口那几条要能在同一个对象里查）。
func measureNum(t *testing.T, body, styles, numXML string) *spi.Layout {
	t.Helper()
	lay, err := NewDocxEngine().Measure(numFixture(t, body, styles, numXML))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	return lay
}

// warnText 把文档级警告串并成一份可逐字比对的文本。
func warnText(lay *spi.Layout) string { return strings.Join(lay.Warnings, "\n") }

// ──── 标记：数字从哪儿来 ────

// TestNumberingBulletLevels 项目符号按 w:lvlText 的字面字符出，一级一个样。
//
// 这一格钉的是「bullet 不走数字排字」：把 bullet 也送进 formatNum 就会得到「1.」，
// 而真机那三份文件的每一条项目符号列表在 Word 里都是圆点。
func TestNumberingBulletLevels(t *testing.T) {
	p := measureNum(t, numBodyMain(), "", numMain).Paras
	if len(p) != 18 {
		t.Fatalf("段落数应该是 18，实得 %d", len(p))
	}
	if p[0].NumMarker != "•" || p[1].NumMarker != "•" || p[3].NumMarker != "•" {
		t.Errorf("一级圆点解错：%q %q %q", p[0].NumMarker, p[1].NumMarker, p[3].NumMarker)
	}
	if p[2].NumMarker != "◦" {
		t.Errorf("二级空心圆点解错：%q", p[2].NumMarker)
	}
	// 不写 w:ilvl 的那一段按 0 级（夹具里 p:1 就是这种写法，Word 也这么认）。
	if p[1].IndentLeftPt != 36 {
		t.Errorf("缺省 ilvl 该落一级那份缩进（720/20＝36pt），实得 %v", p[1].IndentLeftPt)
	}
}

// TestNumberingMultilevelCounters 同一实例内跨级的续号与清零：a) b) → i. → c)。
//
// 这条是本批的中心判据：11 段那一步「回浅一级」必须**只**把自己的计数顶一号、
// 把 2 级清零，同时不碰 0 级。三处 any 一错，画面上就是 1. 2. 4. 或 a) b) d)。
func TestNumberingMultilevelCounters(t *testing.T) {
	p := measureNum(t, numBodyMain(), "", numMain).Paras
	want := []string{"1.", "2.", "a)", "b)", "i.", "c)"}
	for i, w := range want {
		if got := p[6+i].NumMarker; got != w {
			t.Errorf("p:%d 的标记该是 %q，实得 %q", 6+i, w, got)
		}
	}
}

// numDefDeeperRef 一份「第 3 级的标记里引用了第 2 级」的定义（abstractNum 7，实例 numId 30）。
//
// 这是 Word 多级列表的日常形状（「1.a」这种组合在第 3 级写 %2.%3.），它才是
// 「回到浅一级必须把**紧邻**的下一级也作废」那条规则的可见面：只有标记引用了那一级，
// 作废与不作废才在画面上分得开。第二级的 w:start 故意写 5——起点是 1 时
// 「残留的旧计数」与「重新从起点第一步」算出同一个字符，这一格就白写了。
const numDefDeeperRef = `<w:abstractNum w:abstractNumId="7">` +
	`<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/>` +
	`<w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="1"><w:start w:val="5"/><w:numFmt w:val="lowerLetter"/><w:lvlText w:val="%2)"/>` +
	`<w:pPr><w:ind w:left="1440" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="2"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%2.%3."/>` +
	`<w:pPr><w:ind w:left="2160" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum>` +
	`<w:num w:numId="30"><w:abstractNumId w:val="7"/></w:num>`

// TestNumberingDeeperLevelsVoidOnStep 回浅一级时紧邻的下一级也作废：下一次再下来从起点重数。
//
// 走 0→1→1→0→2 五步。第 2 级先数到 f)，回到第 0 级再跳进第 2 级，而第 2 级的 lvlText 是
// %2.%3.——正好引用刚被作废的那一级：作废生效就重新从起点 5 起（e.1.），
// 只作废隔一级就把旧的 6 拿来用（f.1.），而后者在 Word 里根本是另一份文件的形状。
func TestNumberingDeeperLevelsVoidOnStep(t *testing.T) {
	var body strings.Builder
	for _, lv := range []string{"0", "1", "1", "0", "2"} {
		body.WriteString(numPara(lv, "30", "", "段"))
	}
	p := measureNum(t, body.String(), "", numDefDeeperRef).Paras
	want := []string{"1.", "e)", "f)", "2.", "e.1."}
	// 夹具退化守卫：段数对不上就说明 numPara 或这份定义被改过，这一格的判据不成立。
	if len(p) != len(want) {
		t.Fatalf("段数该是 %d，实得 %d", len(want), len(p))
	}
	for i, w := range want {
		if got := p[i].NumMarker; got != w {
			t.Errorf("p:%d 的标记该是 %q，实得 %q", i, w, got)
		}
	}
}

// TestNumberingMissingParentLevelGetsStart p:12 一次跳进第 3 级：从没数过的父级补起点。
//
// w:lvlText 写的是 `%1.%2.%3.%4.`，若第 2 级没有值就渲染不出这一串（Word 里这一行是 2.3.1.1.）。
// 各计数器的当前值：0 级数到 2（p:6、p:7 两段，p:15 还没到），1 级数到 3（p:8、p:9、p:11），
// 2 级在 p:11 那一步被清零、3 级刚进来取起点 1。渲染时四个占位各按**那一级自己的**格式
// 出字（ECMA-376 §17.3.2.16），所以期望是 2.c.i.1. 而不是 2.3.1.1.——这一格顺带钉住
// 「%N 的格式取被引用那一级」这条容易被当成「全按本级格式」的规则。
func TestNumberingMissingParentLevelGetsStart(t *testing.T) {
	got := measureNum(t, numBodyMain(), "", numMain).Paras[12].NumMarker
	if got != "2.c.i.1." {
		t.Errorf("组合标记错（父级补起点或逐级取格式没生效？）：%q", got)
	}
}

// TestNumberingPerNumIdInstanceCounters 计数器住在 w:num 这一层，不住在 abstractNum 那一层。
//
// 三份真机文件里的形状就是这个：同一份圆点定义被 numId 10／11 各自引用。
// 按 abstractNum 归并就会把两条列表并成一条，第二条的第一行在 Word 里是新的一个点、
// 在我们这里却成了「第 5 个」；按段落归并则连 a) b) 都数不出来。
// 右半是 w:startOverride：它只改 numId 13 这一条实例的起点（Word 界面里的「起始编号」）。
func TestNumberingPerNumIdInstanceCounters(t *testing.T) {
	p := measureNum(t, numBodyMain(), "", numMain).Paras
	// p:4 是 numId 11 的第一段：标记与 numId 10 的那几条同字符，这一格的判据是**缩进独立成立**
	// 以及下面那条「13 的改写不串到 12」。
	if p[4].NumMarker != "•" || p[4].IndentLeftPt != 36 {
		t.Errorf("numId 11 那条实例没解出圆点：marker=%q left=%v", p[4].NumMarker, p[4].IndentLeftPt)
	}
	if p[13].NumMarker != "5." || p[14].NumMarker != "6." {
		t.Errorf("startOverride 没生效（该从 5 起）：%q %q", p[13].NumMarker, p[14].NumMarker)
	}
	// 同一定义的另一条实例照旧从 1 数到 3：改写的边界必须只在这一条实例上。
	if p[15].NumMarker != "3." {
		t.Errorf("numId 13 的起点改写串到了 numId 12：%q", p[15].NumMarker)
	}
}

// TestNumberingNoReferenceDrawsNothing 没写 numPr 的段落、以及明说不要编号的 numId="0"。
//
// 后者是「文件给了一个答案」而不是「文件没给」：正文写 <w:numId w:val="0"/> 是 Word 里
// 「退出列表」那一步的落笔，它不许被当成悬空引用报警（夹具里那条会在警告判据里反证）。
func TestNumberingNoReferenceDrawsNothing(t *testing.T) {
	body := plainPara("没编号") + numPara("0", "0", "", "退出列表的那一段")
	lay := measureNum(t, body, "", numMain)
	if lay.Paras[0].NumMarker != "" || lay.Paras[1].NumMarker != "" {
		t.Errorf("两段都不许有标记：%q / %q", lay.Paras[0].NumMarker, lay.Paras[1].NumMarker)
	}
	if w := warnText(lay); strings.Contains(w, "w:numId") {
		t.Errorf("numId=0 不是悬空引用，不该报警：%s", w)
	}
	// 反向判据走到 HTML 那一层：只在读数上留空串不够——出口只要把「空标记」也套上 span，
	// 前端那两把尺子（字数与查找）就会数到一枚从来没写字的盒子，而那正是 .wp-num 豁免要躲开的东西。
	html := mustRender(t, numFixture(t, body, "", numMain), spi.RenderOptions{}).HTML
	if n := strings.Count(html, `class="wp-num"`); n != 0 {
		t.Errorf("没编号的两段不许长出 .wp-num，实得 %d 枚", n)
	}
}

// ──── 格式表 ────

// numDefFormats 七级各一档格式，最后一级故意用本层不认的 chineseCounting，再一级不写 numFmt。
const numDefFormats = `<w:abstractNum w:abstractNumId="3">` +
	`<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="ordinal"/><w:lvlText w:val="%1."/>` +
	`<w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="upperLetter"/><w:lvlText w:val="%2)"/>` +
	`<w:pPr><w:ind w:left="1440" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="2"><w:start w:val="1"/><w:numFmt w:val="upperRoman"/><w:lvlText w:val="%3."/>` +
	`<w:pPr><w:ind w:left="2160" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="3"><w:start w:val="1"/><w:numFmt w:val="decimalZero"/><w:lvlText w:val="%4"/>` +
	`<w:pPr><w:ind w:left="2880" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="4"><w:start w:val="1"/><w:numFmt w:val="none"/><w:lvlText w:val="%5."/>` +
	`<w:pPr><w:ind w:left="3600" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="5"><w:start w:val="1"/><w:numFmt w:val="chineseCounting"/><w:lvlText w:val="%6."/>` +
	`<w:pPr><w:ind w:left="4320" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="6"><w:start w:val="1"/><w:lvlText w:val="%7."/>` +
	`<w:pPr><w:ind w:left="5040" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum>` +
	`<w:num w:numId="14"><w:abstractNumId w:val="3"/></w:num>`

// TestNumberingFormatTiers 逐档走一遍支持集：ordinal／upperLetter／upperRoman／decimalZero／none／
// 表外格式／没写 numFmt。期望值按 ECMA-376 那档的定义现算（1st、A、I、01），不从代码抄。
//
// 第 4 级（none）与第 5 级（表外）是这一格里最容易被改坏的两侧：两者都「不画标记」，
// 但 none 是「解出来了、答案是没有」，表外是「解不开」——前者的缩进照旧要落，
// 后者除了缩进还要在文档级点名，因为页面上「没有号」与「这份文件没编号」是同一张脸。
func TestNumberingFormatTiers(t *testing.T) {
	var body strings.Builder
	for i := 0; i < 7; i++ {
		body.WriteString(numPara(strconv.Itoa(i), "14", "", "档"))
	}
	lay := measureNum(t, body.String(), "", numDefFormats)
	p := lay.Paras
	if len(p) != 7 {
		t.Fatalf("段落数应该是 7，实得 %d", len(p))
	}
	// 第 0 级数三段才会显出 st/nd/rd，这里每级只走一段，所以看的是起点：1 起。
	if got := p[0].NumMarker; got != "1st." {
		t.Errorf("ordinal 起点该是 1st.，实得 %q", got)
	}
	if got := p[1].NumMarker; got != "A)" {
		t.Errorf("upperLetter 该是 A)，实得 %q", got)
	}
	if got := p[2].NumMarker; got != "I." {
		t.Errorf("upperRoman 该是 I.，实得 %q", got)
	}
	if got := p[3].NumMarker; got != "01" {
		t.Errorf("decimalZero 该补零到两位，实得 %q", got)
	}
	if p[4].NumMarker != "" {
		t.Errorf("fmt=none 该明说不画标记，实得 %q", p[4].NumMarker)
	}
	if p[5].NumMarker != "" {
		t.Errorf("表外格式该不画标记，实得 %q", p[5].NumMarker)
	}
	// 没写 w:numFmt 的那一级按十进制（ECMA-376 的 defaultValue 就是 decimal）。
	if got := p[6].NumMarker; got != "1." {
		t.Errorf("没写 numFmt 该按十进制，实得 %q", got)
	}
	// 两侧的缩进都必须落地：none 与表外都解到了「某一级」，Word 里那两行照样缩进去。
	if p[4].IndentLeftPt != 180 || p[5].IndentLeftPt != 216 {
		t.Errorf("不画标记的两级缩进丢了：none=%v 表外=%v", p[4].IndentLeftPt, p[5].IndentLeftPt)
	}
	w := warnText(lay)
	if !strings.Contains(w, "chineseCounting") || !strings.Contains(w, "只画缩进、不画标记") {
		t.Errorf("表外 numFmt 没被点名：%s", w)
	}
	// 表外的那一档不许顺带把「没有部件」「悬空 numId」也报出来——三族各有各的依据。
	if strings.Contains(w, "没有 "+numberingPartWord+" 部件") || strings.Contains(w, "没定义的 w:numId") {
		t.Errorf("警告串串了族：%s", w)
	}
}

// TestNumberingFormatTablesDirect 直接给排字那三张表下判据：支持集的边界、进位与封顶。
//
// 为什么不走 Measure：26 之后的字母进位与 4000 以上的罗马数字在**夹具里造不出可信样本**
// （要 26 段真正文才数得到 aa，而罗马 4000 需要 Word 的上横线记号，本层画不出）。
// 这两条是本仓的裁定（写在 docs/docx-numbering-read-side.md），判据只能钉在函数上。
func TestNumberingFormatTablesDirect(t *testing.T) {
	if s, ok := formatNum(1, ""); !ok || s != "1" {
		t.Errorf("空格式该按十进制：%q", s)
	}
	for _, c := range []struct {
		n int
		f string
		s string
	}{{9, "decimalZero", "09"}, {10, "decimalZero", "10"}, {26, "lowerLetter", "z"},
		{27, "lowerLetter", "aa"}, {52, "lowerLetter", "az"}, {53, "lowerLetter", "ba"}, {702, "lowerLetter", "zz"},
		{26, "upperLetter", "Z"}, {4, "lowerRoman", "iv"}, {14, "lowerRoman", "xiv"},
		{3999, "lowerRoman", "mmmcmxcix"}, {4, "upperRoman", "IV"},
		{1, "ordinal", "1st"}, {2, "ordinal", "2nd"}, {3, "ordinal", "3rd"},
		{4, "ordinal", "4th"}, {11, "ordinal", "11th"}, {12, "ordinal", "12th"},
		{13, "ordinal", "13th"}, {21, "ordinal", "21st"}, {111, "ordinal", "111th"},
		{7, "decimal", "7"}} {
		s, ok := formatNum(c.n, c.f)
		if !ok || s != c.s {
			t.Errorf("formatNum(%d,%q) 该是 %q，实得 %q（ok=%v）", c.n, c.f, c.s, s, ok)
		}
	}
	// 表外，以及那两档由 renderMarker 自己分派的格式，一律 ok=false：支持集是封闭的，
	// 认不出就不许编一串出来（bullet／none 若被 formatNum 接住，页面会出现「1」代替圆点）。
	for _, f := range []string{"chineseCounting", "ideographDigital", "bullet", "none"} {
		if _, ok := formatNum(1, f); ok {
			t.Errorf("%q 居然被 formatNum 认得了：支持集是封闭的", f)
		}
	}
	if _, ok := formatNum(4000, "lowerRoman"); ok {
		t.Errorf("罗马数字只造到 3999：4000 以上要靠上横线，本层没有那一层")
	}
}

// ──── lvlRestart：那一道「作废」的两种方向 ────

// numDefRestart 两份定义：abstract 7 的第 0 级自带 restart（起点 5），
// abstract 8 的第 1 级 restart 指向**更浅**的第 0 级。
const numDefRestart = `<w:abstractNum w:abstractNumId="7">` +
	`<w:lvl w:ilvl="0"><w:start w:val="5"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/>` +
	`<w:lvlRestart w:val="0"/><w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="lowerLetter"/><w:lvlText w:val="%2)"/>` +
	`<w:pPr><w:ind w:left="1440" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum>` +
	`<w:abstractNum w:abstractNumId="8">` +
	`<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/>` +
	`<w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="lowerLetter"/><w:lvlText w:val="%2)"/>` +
	`<w:lvlRestart w:val="0"/><w:pPr><w:ind w:left="1440" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum>` +
	`<w:num w:numId="15"><w:abstractNumId w:val="7"/></w:num>` +
	`<w:num w:numId="16"><w:abstractNumId w:val="8"/></w:num>`

// TestNumberingLevelRestart 两向都钉：本级写 restart 指向自己 ⇒ 每段回到起点；
// 深级的 restart 指向更浅那级 ⇒ 本级连着数时**不**作废。
//
// 方向判反的后果在真机样本里看不出来（本机三份文件一处 lvlRestart 都没有，实测计数 0），
// 所以这一格只能靠规范的字面语义：「遇到等于或浅于该级的段落时，这一级作废」。
// 左半必须配上 w:start="5" 才验得出「作废之后落回起点」而不是「0+1」——起点是 1 时两条分岔同值。
func TestNumberingLevelRestart(t *testing.T) {
	var body strings.Builder
	body.WriteString(numPara("0", "15", "", "甲"))
	body.WriteString(numPara("0", "15", "", "乙"))
	body.WriteString(numPara("1", "15", "", "丙"))
	body.WriteString(numPara("0", "15", "", "丁"))
	body.WriteString(numPara("0", "16", "", "一"))
	body.WriteString(numPara("1", "16", "", "二"))
	body.WriteString(numPara("1", "16", "", "三"))
	body.WriteString(numPara("0", "16", "", "四"))
	body.WriteString(numPara("1", "16", "", "五"))
	p := measureNum(t, body.String(), "", numDefRestart).Paras
	if got := []string{p[0].NumMarker, p[1].NumMarker, p[3].NumMarker}; got[0] != "5." || got[1] != "5." || got[2] != "5." {
		t.Errorf("本级 restart 没让每一段回到起点 5：%v", got)
	}
	if p[2].NumMarker != "a)" {
		t.Errorf("restart 那一族的子级该照旧：期望 a)，实得 %q", p[2].NumMarker)
	}
	// 右半：第 1 级的 restart 指到第 0 级 ⇒ 连着两段第 1 级不许作废自己（a) 然后 b)）。
	if got := []string{p[5].NumMarker, p[6].NumMarker}; got[0] != "a)" || got[1] != "b)" {
		t.Errorf("深级的 restart 方向判错，连着数时被作废了：%v", got)
	}
	// 回到第 0 级再下去：那一次是「更深一级」，按规则从起点起，所以又是 a)。
	if p[8].NumMarker != "a)" {
		t.Errorf("回浅再进深该从起点重来，实得 %q", p[8].NumMarker)
	}
	if p[7].NumMarker != "2." {
		t.Errorf("父级该续号（1. 之后是 2.），实得 %q", p[7].NumMarker)
	}
}

// ──── 出口：标记那一格的宽度从哪儿来 ────

// numDefSuff 五档几何：space／nothing／tab 但无悬挂／hangingChars（em 那一套）／什么 ind 都没写。
const numDefSuff = `<w:abstractNum w:abstractNumId="9">` +
	`<w:lvl w:ilvl="0"><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/><w:suff w:val="space"/>` +
	`<w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="1"><w:numFmt w:val="decimal"/><w:lvlText w:val="%2."/><w:suff w:val="nothing"/>` +
	`<w:pPr><w:ind w:left="1440" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="2"><w:numFmt w:val="decimal"/><w:lvlText w:val="%3."/>` +
	`<w:pPr><w:ind w:left="2160"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="3"><w:numFmt w:val="decimal"/><w:lvlText w:val="%4."/>` +
	`<w:pPr><w:ind w:left="640" w:hangingChars="200"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="4"><w:numFmt w:val="decimal"/><w:lvlText w:val="%5."/></w:lvl></w:abstractNum>` +
	`<w:num w:numId="20"><w:abstractNumId w:val="9"/></w:num>`

// TestNumberingSuffTiers w:suff 三档与两种单位：宽度是文件里写的数，不是量出来的。
//
// 五档各对应出口的一条分支（见 numMarkerHTML）：space 出 pre＋一枚真空格、nothing 出裸 span、
// tab＋有悬挂出定宽盒子、tab 而无悬挂**不许**造宽度、em 那一套走字符宽度（与 indentCSS 同一条取舍）。
// 每段都是该级的第一次出现，所以标记都是起点 1——这一格比的是盒子形状，不是数数。
func TestNumberingSuffTiers(t *testing.T) {
	var body strings.Builder
	for i := 0; i < 5; i++ {
		body.WriteString(numPara(strconv.Itoa(i), "20", "", "档"))
	}
	html := mustRender(t, numFixture(t, body.String(), "", numDefSuff), spi.RenderOptions{}).HTML
	segs := splitByAnchor(t, html, 5)
	needles := []string{
		`<span class="wp-num" style="white-space:pre">1. </span>`,
		`<span class="wp-num">1.</span>`,
		`<span class="wp-num">1.</span>`,
		`<span class="wp-num" style="display:inline-block;width:2em">1.</span>`,
		`<span class="wp-num">1.</span>`,
	}
	for i, nd := range needles {
		if !strings.Contains(segs[i], nd) {
			t.Errorf("p:%d 的标记形状错，期望 %s，实得 %s", i, nd, segs[i])
		}
	}
	// 反向判据：只有第 0 档与第 3 档带 style，其余三档（nothing／无悬挂／无 ind）都不许多造宽度。
	if strings.Count(html, `class="wp-num" style=`) != 2 {
		t.Errorf("定宽盒子该只有两枚（space 那档走 pre、em 那档走宽度）：%d",
			strings.Count(html, `class="wp-num" style=`))
	}
	// 磅那一套：夹具第一段是 space 档，第 3 档才是 em；再验一枚 pt 的定宽盒子挂在 tab＋悬挂上。
	if !strings.Contains(segs[3], "width:2em") || strings.Contains(segs[3], "width:18pt") {
		t.Errorf("字符那一套在场时不许落到磅：\n%s", segs[3])
	}
}

// TestNumberingHangingPtBox 磅那一套的悬挂要发定宽盒子（w:ind 只写 twips、一枚 *Chars 都没有）。
//
// 本机三份真文件的每一级都是这个形状（720/360 那种纯 twips 的左缩进＋悬挂），
// 所以「盒子宽度取字符那一套」那条分支之外必须有这一条撑着：缺了它，.wp-num 只裹标记本体、
// 正文贴着它走，Word 里那一圈进去的缩进在页面上就没了（e2e 的 U6 那格量的是同一件事的计算值）。
func TestNumberingHangingPtBox(t *testing.T) {
	file := numFixture(t, numPara("0", "10", "", "甲"), "", numMain)
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	// 夹具自己先要成立：这一段的悬挂必须住在**磅**那一套里（360/20＝-18pt）且字符那一套不在场，
	// 否则下面那条判据量的就不是本格要说的那一档。
	if lay.Paras[0].IndentFirstChars != 0 || lay.Paras[0].IndentFirstPt != -18 {
		t.Fatalf("夹具退化：该是 chars=0／pt=-18，实得 %v／%v",
			lay.Paras[0].IndentFirstChars, lay.Paras[0].IndentFirstPt)
	}
	html := mustRender(t, file, spi.RenderOptions{}).HTML
	const want = `<span class="wp-num" style="display:inline-block;width:18pt">•</span>`
	if !strings.Contains(html, want) {
		t.Errorf("tab＋磅悬挂该发定宽盒子，期望 %s，实得\n%s", want, html)
	}
}

// TestNumberingMarkerBeforeText 标记排在正文之前，且空列表行的标记排在 &#160; 之后。
//
// 排错了在页面上是「正文前面少一串、标记跑到行尾」，而两种错在 HTML 里都能找到同一枚 span，
// 所以判据必须比先后，不能只比在场。
func TestNumberingMarkerBeforeText(t *testing.T) {
	body := numPara("0", "12", "", "甲") + `<w:p><w:pPr><w:numPr><w:numId w:val="12"/></w:numPr></w:pPr></w:p>`
	html := mustRender(t, numFixture(t, body, "", numMain), spi.RenderOptions{}).HTML
	seg := splitByAnchor(t, html, 2)[0]
	if strings.Index(seg, `class="wp-num"`) > strings.Index(seg, ">甲<") {
		t.Errorf("标记排到了正文之后：\n%s", seg)
	}
	empty := splitByAnchor(t, html, 2)[1]
	if !strings.Contains(empty, `class="wp-num"`) {
		t.Fatalf("空列表段没画标记：\n%s", empty)
	}
	if strings.Index(empty, "&#160;") > strings.Index(empty, `class="wp-num"`) {
		t.Errorf("空段的标记该在不换行空格之后、正文之前：\n%s", empty)
	}
	// 该段的缩进来自编号那一级（36pt 左、18pt 悬挂），与标记盒子同一出处。
	if !strings.Contains(seg, "margin-left:36pt") || !strings.Contains(seg, "text-indent:-18pt") {
		t.Errorf("编号给的缩进没进 CSS：\n%s", seg)
	}
}

// splitByAnchor 按 data-anchor="p:N" 把 HTML 切成 N 段区间（末段到字符串尾）。
// 夹具里每段各占一枚锚点，所以切出来的份数就是段落数；对不上就直接致命——
// 少了锚点意味着出口整段没画，后面每条 Contains 都会绿成假证词。
func splitByAnchor(t *testing.T, html string, n int) []string {
	pos := make([]int, 0, n)
	for i := 0; i < n; i++ {
		k := strings.Index(html, `data-anchor="p:`+strconv.Itoa(i)+`"`)
		if k < 0 {
			t.Fatalf("夹具里没有 p:%d 那枚锚点（出口整段没画，后面的 Contains 会绿成假证词）", i)
		}
		pos = append(pos, k)
	}
	out := make([]string, 0, n)
	for i, k := range pos {
		if i+1 < len(pos) {
			out = append(out, html[k:pos[i+1]])
			continue
		}
		out = append(out, html[k:])
	}
	return out
}

// ──── 取层：编号在链条里的位置 ────

// TestNumberingIndentLayering 四层里的第三层与第四层：编号那一级的 w:ind 叠在样式链之后，
// 该段自己写的顶得住它。
//
// p:16 段自己写 left=1000 firstLine=0 ⇒ 左缩进 50pt、首行不缩不挂（盒子也就没有宽度）；
// p:17 段只写 left=1000 ⇒ 左缩进换成 50pt，而悬挂那 18pt 还住着编号那一层，必须留下。
// 这两段是同一趟里的相邻两段，所以标记是 4. 与 5.（判据顺带钉住「带直接格式的段照旧数数」）。
func TestNumberingIndentLayering(t *testing.T) {
	p := measureNum(t, numBodyMain(), "", numMain).Paras
	if p[16].IndentLeftPt != 50 || p[16].IndentFirstPt != 0 {
		t.Errorf("该段自己的 w:ind 没顶住编号那层：left=%v first=%v", p[16].IndentLeftPt, p[16].IndentFirstPt)
	}
	if p[16].NumMarker != "4." {
		t.Errorf("带直接格式的段没被数进计数器：%q", p[16].NumMarker)
	}
	if p[17].IndentLeftPt != 50 || p[17].IndentFirstPt != -18 {
		t.Errorf("该段只换了 left，悬挂该留在编号那一层：left=%v first=%v",
			p[17].IndentLeftPt, p[17].IndentFirstPt)
	}
	// 无悬挂就没有宽度可复现（见 numMarkerHTML 那条「留白比编数好」）。
	html := mustRender(t, numFixture(t, numBodyMain(), "", numMain), spi.RenderOptions{}).HTML
	seg := splitByAnchor(t, html, 18)[16]
	if strings.Contains(seg, "display:inline-block") {
		t.Errorf("该段把悬挂关成 0，标记不许自造定宽盒子：\n%s", seg)
	}
}

// numStylesChain 样式表里的三层：ListA 带 numPr（指 numId 12）、ListB basedOn ListA 自己换一枚
// numId 10、ListC basedOn ListA 什么都不写。docDefaults 那一层由另一格单独验。
const numStylesChain = `<w:style w:type="paragraph" w:styleId="a" w:default="1"><w:name w:val="Normal"/></w:style>` +
	`<w:style w:type="paragraph" w:styleId="ListA"><w:name w:val="list a"/>` +
	`<w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="12"/></w:numPr></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="ListB"><w:name w:val="list b"/><w:basedOn w:val="ListA"/>` +
	`<w:pPr><w:numPr><w:ilvl w:val="1"/><w:numId w:val="10"/></w:numPr></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="ListC"><w:name w:val="list c"/><w:basedOn w:val="ListA"/></w:style>`

// TestNumberingFromStyleChain 样式表里的 numPr：中文模板的「列表段落」就是这个形状
// （正文一个字不写，编号住在样式里）。不回退到样式链，预览里每一条列表都没有号。
//
// 三条判据：链尾那一条的意见顶住祖先（ListB 拿到自己那枚 numId）、链上没写就往上找
// （ListC 继承 ListA 的 12）、该段自己写的顶住整条链（p:2 写 11）。
func TestNumberingFromStyleChain(t *testing.T) {
	body := `<w:p><w:pPr><w:pStyle w:val="ListB"/></w:pPr><w:r><w:t>甲</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="ListC"/></w:pPr><w:r><w:t>乙</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="ListC"/><w:numPr><w:ilvl w:val="0"/><w:numId w:val="11"/></w:numPr></w:pPr>` +
		`<w:r><w:t>丙</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="ListA"/></w:pPr><w:r><w:t>丁</w:t></w:r></w:p>`
	p := measureNum(t, body, numStylesChain, numMain).Paras
	if p[0].NumMarker != "◦" || p[0].IndentLeftPt != 72 {
		t.Errorf("ListB 该用自己那枚 numId 的第 1 级：marker=%q left=%v", p[0].NumMarker, p[0].IndentLeftPt)
	}
	if p[1].NumMarker != "1." {
		t.Errorf("ListC 该继承 ListA 的 numId：实得 %q", p[1].NumMarker)
	}
	if p[2].NumMarker != "•" {
		t.Errorf("该段自己写的 numPr 没顶住样式链：实得 %q", p[2].NumMarker)
	}
	if p[3].NumMarker != "2." {
		t.Errorf("ListA 那一条该接着数（乙是 1.）：实得 %q", p[3].NumMarker)
	}
}

// TestNumberingFromDocDefaults 链底那层：整条样式链都没写 numPr 时，docDefaults 里那枚算。
//
// 判据要造得出「只有 docDefaults」这一档才成立：夹具里 Normal 是默认段落样式、它自己不带 numPr，
// 而 docDefaults 带；第二段套 ListB（链上有），必须**不**落到链底——两档的先后是这条判据的全部内容。
// 规格依据：MS-ONESTATE 把 docDefaults 画在编号链的最外面（与制表位那一族同一条链底）。
func TestNumberingFromDocDefaults(t *testing.T) {
	styles := `<w:docDefaults><w:pPrDefault><w:pPr>` +
		`<w:numPr><w:ilvl w:val="0"/><w:numId w:val="12"/></w:numPr></w:pPr></w:pPrDefault></w:docDefaults>` +
		`<w:style w:type="paragraph" w:styleId="a" w:default="1"><w:name w:val="Normal"/></w:style>` +
		`<w:style w:type="paragraph" w:styleId="ListB"><w:name w:val="list b"/>` +
		`<w:pPr><w:numPr><w:ilvl w:val="1"/><w:numId w:val="10"/></w:numPr></w:pPr></w:style>`
	body := plainPara("链底") + `<w:p><w:pPr><w:pStyle w:val="ListB"/></w:pPr><w:r><w:t>样式</w:t></w:r></w:p>`
	p := measureNum(t, body, styles, numMain).Paras
	if p[0].NumMarker != "1." {
		t.Errorf("docDefaults 那枚 numPr 没参与：实得 %q", p[0].NumMarker)
	}
	if p[1].NumMarker != "◦" {
		t.Errorf("链上的意见该顶住链底：实得 %q", p[1].NumMarker)
	}
}

// TestNumberingInsideTableOrAnyParagraph 编号与「这段是表格里的段」无关：表格单元里的段照样有标记。
//
// 真实文档里嵌套列表就在表格里（Word 的单元格内列表），判据要的是这一段照样被数进同一套计数器。
func TestNumberingInsideTableOrAnyParagraph(t *testing.T) {
	body := numPara("0", "12", "", "甲") +
		`<w:tbl><w:tr><w:tc>` + numPara("0", "12", "", "乙") + `</w:tc></w:tr></w:tbl>`
	p := measureNum(t, body, "", numMain).Paras
	if p[0].NumMarker != "1." || p[1].NumMarker != "2." {
		t.Errorf("表格单元里的那一段没接着数：%q %q", p[0].NumMarker, p[1].NumMarker)
	}
	if !p[1].IsTable {
		t.Errorf("判据的夹具本身要走在表格段上，IsTable 却是 false")
	}
}

// ──── 缺口：报出来，不替文件编 ────

// numDefGaps 三份定义：一枚用图片当标记、一枚的 bullet 级挂着 Symbol 字体、一枚只有两级。
const numDefGaps = `<w:abstractNum w:abstractNumId="4">` +
	`<w:lvl w:ilvl="0"><w:numFmt w:val="bullet"/><w:lvlText w:val=""/><w:numPicBulletId w:val="0"/>` +
	`<w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl>` +
	`<w:lvl w:ilvl="1"><w:numFmt w:val="bullet"/><w:lvlText w:val="•"/>` +
	`<w:rPr><w:rFonts w:ascii="Symbol" w:hAnsi="Symbol" w:hint="default"/></w:rPr>` +
	`<w:pPr><w:ind w:left="1440" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum>` +
	`<w:abstractNum w:abstractNumId="5">` +
	`<w:lvl w:ilvl="0"><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/>` +
	`<w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum>` +
	`<w:num w:numId="30"><w:abstractNumId w:val="4"/></w:num>` +
	`<w:num w:numId="31"><w:abstractNumId w:val="5"/></w:num>`

// TestNumberingGapWarnings 四族缺口各一条、且只一条：没有部件、悬空 numId、表外格式、图片标记。
//
// 这一格管的是「不说就是假读数」：标记画不出来时页面上「列表没有号」与「这份文档没编号」
// 长得一模一样，唯一能给出的定位就是那句点名。次序按首次出现，重复引用只报一次。
func TestNumberingGapWarnings(t *testing.T) {
	body := numPara("0", "30", "", "图片标记") +
		numPara("1", "30", "", "Symbol 圆点") +
		numPara("0", "99", "", "悬空一") +
		numPara("0", "99", "", "悬空二") +
		numPara("0", "31", "", "正常") +
		numPara("5", "31", "", "定义里没有的一级") +
		numPara("9", "31", "", "越界层级")
	lay := measureNum(t, body, "", numDefGaps)
	w := warnText(lay)
	if !strings.Contains(w, "没定义的 w:numId（99）") {
		t.Errorf("悬空 numId 没点名（或重复报了两次）：\n%s", w)
	}
	if strings.Count(w, "没定义的 w:numId") != 1 {
		t.Errorf("悬空那一族该并成一条：\n%s", w)
	}
	if !strings.Contains(w, "用图片当项目符号的层级") {
		t.Errorf("图片标记的缺口没点名：\n%s", w)
	}
	if !strings.Contains(w, "Symbol／Wingdings") {
		t.Errorf("Symbol 字体的缺口没点名：\n%s", w)
	}
	p := lay.Paras
	if p[0].NumMarker != "" {
		t.Errorf("图片标记画不出，不该有字符：实得 %q", p[0].NumMarker)
	}
	if p[0].IndentLeftPt != 36 {
		t.Errorf("图片标记那一级的缩进照样要落：实得 %v", p[0].IndentLeftPt)
	}
	// Symbol 那一档：码位照字面出（本仓三份真机文件的圆点就是字面 U+2022），字形那一层不参与。
	if p[1].NumMarker != "•" {
		t.Errorf("Symbol 级的标记该按字面码位出：实得 %q", p[1].NumMarker)
	}
	// 引用了定义里没有的一级、以及 ilvl 越界：两者都不画标记，也都不替文件补一级。
	if p[4].NumMarker != "1." || p[5].NumMarker != "" || p[6].NumMarker != "" {
		t.Errorf("缺定义的一级与越界层级画了东西：%q %q %q", p[4].NumMarker, p[5].NumMarker, p[6].NumMarker)
	}
	if p[5].IndentLeftPt != 0 {
		t.Errorf("解不出的一级不该贡献缩进：实得 %v", p[5].IndentLeftPt)
	}
}

// TestNumberingMissingPartWarning 正文引用了编号、包里根本没有 numbering.xml：报的是「没有部件」。
//
// 与上一条里「有部件但没定义这一枚」是两句话，两个分支各有自己的依据；
// 混成一句就分不出「模板坏了」与「这份文档本来没用列表」。
func TestNumberingMissingPartWarning(t *testing.T) {
	lay := measureNum(t, numPara("0", "12", "", "甲"), "", "")
	w := warnText(lay)
	if !strings.Contains(w, "这份文档没有 "+numberingPartWord+" 部件") {
		t.Errorf("没有部件那一族没点名：\n%s", w)
	}
	if strings.Contains(w, "没定义的 w:numId") {
		t.Errorf("没有部件时不该同时报悬空引用：\n%s", w)
	}
	if lay.Paras[0].NumMarker != "" {
		t.Errorf("没有定义却画出了标记：%q", lay.Paras[0].NumMarker)
	}
}

// TestNumberingMeasureSaysNumberingParticipates 版式那句总警告：编号层现在**参与**了。
//
// 判据是反向的：那句话以前写的是「编号样式给的缩进不参与」，本批改的是取层链本身，
// 文案不改就会与页面矛盾（页面上缩进是编号给的）。这一格把旧文案钉死，防止改回去时没人发现。
func TestNumberingMeasureSaysNumberingParticipates(t *testing.T) {
	w := warnText(measureNum(t, numPara("0", "12", "", "甲"), "", numMain))
	if strings.Contains(w, "编号样式给的缩进") {
		t.Errorf("警告还说不参与，取层链却已经叠了编号那层：\n%s", w)
	}
	if !strings.Contains(w, "docDefaults → 命名样式（w:pStyle / w:rStyle 的 basedOn 链）→ 编号那一级的 w:pPr → 该段自己的直接格式") {
		t.Errorf("四层取链没写全：\n%s", w)
	}
}

// ──── 部件从哪来 ────

// TestNumberingPartFoundByRelationship 部件文件名不标准、靠关系表找到：标记照样解得出。
//
// 反证走的是同一条判据的另一侧：把关系条目指向一个包里根本不存在的目标，
// numberingPartName 那条 a.Has(p) 落空、回退到精确路径也没有部件 ⇒ 报「没有部件」。
func TestNumberingPartFoundByRelationship(t *testing.T) {
	body := numPara("0", "12", "", "甲")
	html := mustRender(t, numFixtureAt(t, body, "", numMain, "word/numbering2.xml", "numbering2.xml", ""),
		spi.RenderOptions{}).HTML
	if !strings.Contains(html, `class="wp-num"`) || !strings.Contains(html, ">1.<") {
		t.Errorf("按关系找到的部件没被用上：\n%s", html)
	}
	lay, err := NewDocxEngine().Measure(numFixtureAt(t, body, "", numMain,
		"word/numbering2.xml", "numbering9.xml", ""))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if !strings.Contains(warnText(lay), "这份文档没有 "+numberingPartWord+" 部件") {
		t.Errorf("关系指向坏目标时该落到「没有部件」那一族：\n%s", warnText(lay))
	}
}

// TestNumberingHeaderStoryResolvesFromBodyPart 页眉故事里的编号引用由正文的关系表解开。
//
// 为什么这条必须存在：renderHfStory 里递给 measureParas 的是**正文**那份 numbering，
// 改成 loadNumbering(页眉装载体) 就找不到部件（页眉自己没有关系条目指向它），
// 症状是「正文的列表有号、页眉的列表没号」——这在 Word 里是同一份定义。
func TestNumberingHeaderStoryResolvesFromBodyPart(t *testing.T) {
	body := numPara("0", "12", "", "正文") +
		`<w:p><w:pPr><w:sectPr><w:headerReference w:type="default" r:id="rIdH"/>` +
		`<w:pgSz w:w="11906" w:h="16838"/>` +
		`<w:pgMar w:top="1440" w:right="1800" w:bottom="1440" w:left="1800" w:header="851" w:footer="992" w:gutter="0"/>` +
		`</w:sectPr></w:pPr></w:p>`
	header := numPara("0", "12", "", "抬头")
	file := numFixtureAt(t, body, "", numMain, "", "", header)
	html := mustRender(t, file, spi.RenderOptions{}).HTML
	i := strings.Index(html, `class="wp-hf wp-header"`)
	if i < 0 {
		t.Fatalf("页眉盒子没画出来：\n%s", html)
	}
	hf := html[i:]
	if j := strings.Index(hf, `</div>`); j >= 0 {
		hf = hf[:j]
	}
	if !strings.Contains(hf, `class="wp-num"`) {
		t.Errorf("页眉里的列表没解出标记（编号部件该由正文的关系找）：\n%s", hf)
	}
}

// ──── 真机差分 ────

// realNumCorpus 盘上的两份真机文件，以及各自在文档顺序下的标记序列。
//
// 序列不是本仓代码算出来的：它由另一支**独立**的实现（一次性 python 脚本，按同一份规范读
// numbering.xml 与正文、按文档顺序推进计数器）产出，再逐条对着 w:lvl 的原始字节复核过。
// 两处可核对的例子：调研报告里 numId 13 那四段渲染成 1. 2. 3. 4.，依据是它指向的
// abstractNum 带着 `<w:lvlOverride w:ilvl="0"><w:startOverride w:val="1"/></w:lvlOverride>`；
// 协议文档里那一段孤零零的 numId 5 渲染成 "4)"，依据是它那一级的
// `<w:start w:val="4"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1)"/>`。
// 两条实现同判才有资格当 golden（本仓那条老规矩：我自己复述规范造的期望值会与代码共享同一个错）。
var realNumCorpus = []struct {
	file string
	want []string
}{
	{
		file: "8种AI Agent Loop调研报告.docx",
		want: []string{"•", "•", "•", "•", "•", "•", "•", "•", "•", "1.", "2.", "3.", "4."},
	},
	{
		file: "颖网科技WOS多媒体系统对接协议.docx",
		want: []string{"1.", "1.", "2.", "3.", "4.", "1．", "2．", "2.", "4)", "3.", "4.", "A.",
			"5.", "6.", "1）", "2）", "3）", "4）", "5）", "7.", "8."},
	},
}

// realNumFile 从包目录上溯到仓库根，再进 .mowen 那批真机文件（不在就明跳）。
func realNumFile(t *testing.T, name string) (string, bool) {
	t.Helper()
	file := filepath.Join("..", "..", "..", "..", ".mowen", "workspace", "WENDANGGUANLI", "test", name)
	if _, err := os.Stat(file); err != nil {
		t.Logf("跳过真机差分（%s 不在盘上：%v）", name, err)
		return "", false
	}
	return file, true
}

// TestNumberingRealCorpusMarkers 真机文件上的标记序列必须与独立实现同判。
//
// 这一格挡的是「夹具全绿而真文件读不出」那一类：真机包里的属性次序、w:lvl 上那枚 w:tplc
// （协议那份 54 枚全带）、以及「一份 abstractNum 被四条 numId 复用」的实际分布，
// 都是夹具编不出来的形状。t.Logf 是明跳，不是静默 skip。
func TestNumberingRealCorpusMarkers(t *testing.T) {
	for _, c := range realNumCorpus {
		file, ok := realNumFile(t, c.file)
		if !ok {
			continue
		}
		lay, err := NewDocxEngine().Measure(file)
		if err != nil {
			t.Fatalf("度量真机文件失败：%v", err)
		}
		var got []string
		for _, p := range lay.Paras {
			if p.NumMarker != "" {
				got = append(got, p.NumMarker)
			}
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s 的标记序列与独立实现不同判：实得 %d 枚 %v，期望 %d 枚 %v",
				c.file, len(got), got, len(c.want), c.want)
		}
	}
}

// TestNumberingRealCorpusIndent 真机上「列表缩进由编号那一级给」这条判断要落地。
//
// 调研报告那份每一枚 w:lvl 都写 left 720/1440/2160 配 hanging 360，而正文段落的 pPr 里
// 一个 w:ind 都没有——编号那一层不参与时，那些列表段在页面上是顶格的（Word 里缩进去一圈）。
func TestNumberingRealCorpusIndent(t *testing.T) {
	file, ok := realNumFile(t, "8种AI Agent Loop调研报告.docx")
	if !ok {
		return
	}
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("度量真机文件失败：%v", err)
	}
	n := 0
	for _, p := range lay.Paras {
		if p.NumMarker == "" {
			continue
		}
		n++
		// 720 twips＝36pt 左、360 twips＝18pt 悬挂（该文 13 处引用全在第 0 级）。
		if p.IndentLeftPt != 36 || p.IndentFirstPt != -18 {
			t.Errorf("%s 这一段的缩进不是编号那一级给的：left=%v first=%v",
				p.Anchor, p.IndentLeftPt, p.IndentFirstPt)
		}
	}
	if n != 13 {
		t.Errorf("该文实测 13 处 w:numPr，实得 %d 枚标记", n)
	}
}
