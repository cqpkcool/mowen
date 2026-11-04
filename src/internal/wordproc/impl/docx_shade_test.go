package impl

// 底纹（w:shd）参与版式的判据：段落、run、表格格三处的**任意色**底色要落到纸上。
//
// 三条口径为什么各钉一次：
//   ① 只量读数不量纸：读对了却没画是这一族最常见的坏法（同一处改动跑两条出口才算数）。
//     这里的出口是 RenderHTML 那棵纸面 DOM——办公窗画的就是它，所以判据量到纸才算量到用户。
//   ② **图案档不许冒充实色**。CT_Shd 有三枚属性（w:val 图案名／w:color 线色／w:fill 底色），
//     Word 的「底纹」对话框写实色时是 val="clear"+fill=色号，写 pct25／diagStripe 那类图案时
//     画的是筛着那层色的点子。CSS 的 background-color 只能表达实心，所以图案档一律不画——
//     这条要有用例钉住，否则「把 val 一并忽略」的改动会把图案画成一整块实心，看着像更准了，
//     实际是替作者改了版式。
//   ③ 与具名突出色（w:highlight）的先后：Word 画的是底纹**盖在**突出色上，CSS 里同名属性
//     后写的赢，所以发射顺序就是语义，必须钉住次序而不是只钉「两枚都在」。
//
// 样式链那一层（docDefaults 与命名样式写的 w:shd）**不参与**：并进去要给 spi.ParaPatch/CharPatch
// 加位、连带 Overlay 与写侧字段表一起动，那是契约面。这一族只认段/run/格自己写的那一枚。
//
// 源对照：ECMA-376 §17.3.2.28 CT_Shd；参考项目侧的写命令是
// roe-desktop crates/slint-shell/src/ribbon/writer_home.rs:275-313（set_shade）与
// crates/doc-core/src/session.rs:2783（writer_set_para_shading）、:2914（writer_set_color "bg"）——
// 注意它们调的是盘外内核，壳里没有具名读接口，底纹只出现在 render_writer_viewport 的位图里，
// 所以这一族的口径是「参考显示得出、我们此前画不出」，不是照抄一枚读函数。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// shadeParaBody 一份把三处底纹各写一次的正文：段底、字底、格底，颜色互不相同，
// 于是每一条判据都能点名自己那一枚，不会被别处的同色蒙过去。
const shadeParaBody = `<w:p><w:pPr><w:shd w:val="clear" w:color="auto" w:fill="FFF2CC"/></w:pPr>` +
	`<w:r><w:t>段底这一行</w:t></w:r></w:p>` +
	`<w:p><w:r><w:rPr><w:shd w:val="clear" w:fill="E2EFDA"/></w:rPr><w:t>字底这一段</w:t></w:r></w:p>` +
	`<w:tbl><w:tblPr><w:tblW w:w="0" w:type="auto"/></w:tblPr><w:tr>` +
	`<w:tc><w:tcPr><w:tcW w:w="2000" w:type="dxa"/><w:shd w:val="clear" w:fill="D9E1F2"/></w:tcPr>` +
	`<w:p><w:r><w:t>格底</w:t></w:r></w:p></w:tc>` +
	`<w:tc><w:tcPr><w:tcW w:w="2000" w:type="dxa"/></w:tcPr><w:p><w:r><w:t>白纸</w:t></w:r></w:p></w:tc>` +
	`</w:tr></w:tbl>`

// htmlOf 把夹具排成版式 HTML（判据量的是用户看得见的那棵纸面 DOM）。
func htmlOf(t *testing.T, body, styles string) string {
	t.Helper()
	return mustRender(t, docxWith(t, body, styles), spi.RenderOptions{}).HTML
}

// TestShadeParagraphReachesPaper 段落的 w:shd 必须既进读数又上纸。
func TestShadeParagraphReachesPaper(t *testing.T) {
	got, err := NewDocxEngine().Measure(docxWith(t, shadeParaBody, ""))
	if err != nil {
		t.Fatalf("夹具读不出：%v", err)
	}
	var own *spi.ParaLayout
	for i := range got.Paras {
		if strings.HasPrefix(got.Paras[i].Text, "段底这一行") {
			own = &got.Paras[i]
		}
	}
	if own == nil {
		t.Fatalf("夹具里没有那一段，读数判据是空转：%d 段", len(got.Paras))
	}
	if own.Shade != "FFF2CC" {
		t.Errorf("段落读数里的底纹不是 FFF2CC：%q", own.Shade)
	}
	html := htmlOf(t, shadeParaBody, "")
	if !strings.Contains(html, "background-color:#FFF2CC") {
		t.Errorf("版式 HTML 里少了段底那一枚声明，产出：\n%s", clipRunes(html, 1200))
	}
	// 正对照的另一半：没写底纹的那一格不许长出底色（缺省被编出来就是假版式）。
	if strings.Contains(html, "background-color:#FFFFFF") {
		t.Errorf("白纸那格凭空长了底色")
	}
}

// TestShadeRunReachesPaper run 上的 w:shd 与段上的是两枚属性，读侧各有一处调用点。
func TestShadeRunReachesPaper(t *testing.T) {
	html := htmlOf(t, shadeParaBody, "")
	if !strings.Contains(html, "background-color:#E2EFDA") {
		t.Errorf("版式 HTML 里少了字底那一枚声明，产出：\n%s", clipRunes(html, 1200))
	}
	got, err := NewDocxEngine().Measure(docxWith(t, shadeParaBody, ""))
	if err != nil {
		t.Fatalf("夹具读不出：%v", err)
	}
	found := false
	for _, p := range got.Paras {
		for _, r := range p.Runs {
			if strings.HasPrefix(r.Text, "字底这一段") {
				found = true
				if r.Shade != "E2EFDA" {
					t.Errorf("run 读数里的底纹不是 E2EFDA：%q", r.Shade)
				}
			}
		}
	}
	if !found {
		t.Fatal("夹具里那一段字底没被读到，读数判据是空转")
	}
}

// TestShadeCellReachesPaper 表格格的 w:shd：表头那几格的底色几乎总在这儿。
func TestShadeCellReachesPaper(t *testing.T) {
	html := htmlOf(t, shadeParaBody, "")
	if !strings.Contains(html, "background-color:#D9E1F2") {
		t.Errorf("版式 HTML 里少了格底那一枚声明，产出：\n%s", clipRunes(html, 1600))
	}
	// 同一行里两格并排：白纸那格必须真的没有底色——只比整篇少了个色号不算证据，
	// 因为「把整族的底色都画出来」那种坏法同样能让上一条通过。
	cut := html[strings.Index(html, "<tbody"):]
	cells := strings.Split(cut, "<td")[1:]
	if len(cells) != 2 {
		t.Fatalf("夹具应当正好两枚 td，实际 %d 枚，正对照失效：\n%s", len(cells), clipRunes(cut, 900))
	}
	if !strings.Contains(cells[0], "background-color:#D9E1F2") {
		t.Errorf("第一枚 td 的 style 里没有格底：%s", clipRunes(cells[0], 300))
	}
	if strings.Contains(cells[1], "background-color") {
		t.Errorf("没写底纹的那枚 td 凭空长了底色：%s", clipRunes(cells[1], 300))
	}
}

// TestShadePatternValIsNotPaintedAsSolid val 写着图案时不画：宁缺不假（口径 ②）。
func TestShadePatternValIsNotPaintedAsSolid(t *testing.T) {
	body := `<w:p><w:pPr><w:shd w:val="pct25" w:color="auto" w:fill="FF0000"/></w:pPr>` +
		`<w:r><w:t>图案档</w:t></w:r></w:p>`
	html := htmlOf(t, body, "")
	if strings.Contains(html, "#FF0000") {
		t.Errorf("pct25 那档图案被画成了一整块实心，产出：\n%s", clipRunes(html, 1200))
	}
	got, err := NewDocxEngine().Measure(docxWith(t, body, ""))
	if err != nil {
		t.Fatalf("夹具读不出：%v", err)
	}
	if len(got.Paras) == 0 || got.Paras[0].Shade != "" {
		t.Errorf("图案档还是进了读数：%+v", got.Paras)
	}
}

// TestShadeRejectsAutoAndGarbage fill 的取值域要守住：auto 与坏字符一律不进，
// 因为这一串要直接落进 style 属性——文件里写什么都不能变成样式表里的任意一段文本。
func TestShadeRejectsAutoAndGarbage(t *testing.T) {
	for _, fill := range []string{"auto", "12G456", "GG", "12345", "00FF00;position:fixed"} {
		body := `<w:p><w:pPr><w:shd w:val="clear" w:fill="` + fill + `"/></w:pPr>` +
			`<w:r><w:t>坏取值</w:t></w:r></w:p>`
		got, err := NewDocxEngine().Measure(docxWith(t, body, ""))
		if err != nil {
			t.Fatalf("fill=%s 的夹具读不出：%v", fill, err)
		}
		if len(got.Paras) == 0 {
			t.Fatalf("fill=%s 那段没被读到，判据空转", fill)
		}
		if got.Paras[0].Shade != "" {
			t.Errorf("fill=%s 竟然解成了 %q（取值域只有六位十六进制）", fill, got.Paras[0].Shade)
		}
		if strings.Contains(htmlOf(t, body, ""), "background-color") {
			t.Errorf("fill=%s 被画到了纸上", fill)
		}
	}
}

// TestShadeWinsOverHighlight 两枚底色同在一枚 run 上时，纸面上后写的赢——口径 ③。
func TestShadeWinsOverHighlight(t *testing.T) {
	body := `<w:p><w:r><w:rPr><w:highlight w:val="yellow"/>` +
		`<w:shd w:val="clear" w:fill="00FF00"/></w:rPr><w:t>两枚都有</w:t></w:r></w:p>`
	html := htmlOf(t, body, "")
	y := strings.Index(html, "background-color:#FFFF00")
	g := strings.Index(html, "background-color:#00FF00")
	if y < 0 || g < 0 {
		t.Fatalf("两枚底色少了一枚（突出色=%d 底纹=%d），产出：\n%s", y, g, clipRunes(html, 1200))
	}
	if g < y {
		t.Errorf("底纹排在了具名突出色之前，纸面上会被突出色盖回去（Word 画的是底纹在上）")
	}
}

// TestShadeSurvivesFormatRoundTrip 改一次格式不许把文件里写着的底纹抹掉。
// 这一条是写侧的回归闸：读侧新增了一位，而写侧的合并底仍走不解主题那条链。
func TestShadeSurvivesFormatRoundTrip(t *testing.T) {
	file := docxWith(t, shadeParaBody, "")
	bold := true
	align := "center"
	if _, err := NewDocxEngine().Format(file, &spi.FormatRequest{
		// p:0 写段底纹、p:1 那一枚 run 写字底纹：两处各改一次，改的都不是底纹那一族。
		Paras: []spi.ParaEdit{{Anchor: "p:0", Patch: spi.ParaPatch{Align: &align}}},
		Chars: []spi.CharEdit{{Anchor: "p:1.r:0", Patch: spi.CharPatch{Bold: &bold}}},
	}); err != nil {
		t.Fatalf("那两次改动没落成：%v", err)
	}
	after := partOf(t, file, ooxml.PartDocument)
	if !strings.Contains(after, `w:fill="FFF2CC"`) {
		t.Errorf("改完对齐后文件里那段自己写的底纹没了：\n%s", clipRunes(after, 900))
	}
	if !strings.Contains(after, `w:fill="E2EFDA"`) {
		t.Errorf("改完加粗后那个 run 自己写的底纹没了（发射器整枚重写 w:rPr 就会吃掉它）：\n%s", clipRunes(after, 900))
	}
}
