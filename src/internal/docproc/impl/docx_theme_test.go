package impl

import (
	"encoding/xml"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// factoryStylesGolden 出厂（＝不传主题）那份 word/styles.xml 的完整字节。
//
// 它是从本仓真实构建里抄出来的：把 docxStylesFor(spi.DocTheme{}) 的返回值原样落盘再逐字粘进来，
// 不是照规范复述一遍。复述的那份会和写手共享同一个错——两边都以为 pBdr 排在 spacing 之后，
// 测试照样绿，Word 里那条栏目标题线却根本不存在。
//
// 这一条是整个「主题」改动的地基：doc_write 那枚 LLM 工具每次都不带主题，
// 它产出的字节必须与改动前逐位相同，否则这次升级就是顺手改了九套之外的所有文档。
const factoryStylesGolden = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:eastAsia="宋体" w:hAnsi="Calibri"/><w:sz w:val="22"/></w:rPr></w:rPrDefault></w:docDefaults><w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style><w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:pPr><w:keepNext/><w:outlineLvl w:val="0"/></w:pPr><w:rPr><w:b/><w:sz w:val="36"/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:pPr><w:keepNext/><w:outlineLvl w:val="1"/></w:pPr><w:rPr><w:b/><w:sz w:val="32"/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="Heading3"><w:name w:val="heading 3"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:pPr><w:keepNext/><w:outlineLvl w:val="2"/></w:pPr><w:rPr><w:b/><w:sz w:val="28"/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="Heading4"><w:name w:val="heading 4"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:pPr><w:keepNext/><w:outlineLvl w:val="3"/></w:pPr><w:rPr><w:b/><w:sz w:val="24"/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="Heading5"><w:name w:val="heading 5"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:pPr><w:keepNext/><w:outlineLvl w:val="4"/></w:pPr><w:rPr><w:b/><w:sz w:val="20"/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="Heading6"><w:name w:val="heading 6"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:pPr><w:keepNext/><w:outlineLvl w:val="5"/></w:pPr><w:rPr><w:b/><w:sz w:val="16"/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Quote"/><w:pPr><w:pStyle w:val="Quote"/></w:pPr><w:rPr><w:i/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="SourceCode"><w:name w:val="Source Code"/><w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/></w:rPr></w:style><w:style w:type="character" w:styleId="Hyperlink"><w:name w:val="Hyperlink"/><w:rPr><w:u w:val="single"/></w:rPr></w:style><w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/><w:tblPr><w:tblBorders><w:top w:val="single" w:sz="4" w:space="0" w:color="auto"/><w:left w:val="single" w:sz="4" w:space="0" w:color="auto"/><w:bottom w:val="single" w:sz="4" w:space="0" w:color="auto"/><w:right w:val="single" w:sz="4" w:space="0" w:color="auto"/><w:insideH w:val="single" w:sz="4" w:space="0" w:color="auto"/><w:insideV w:val="single" w:sz="4" w:space="0" w:color="auto"/></w:tblBorders></w:tblPr></w:style></w:styles>`

// headingRe 抓某一条样式从 styleId 到样式末尾的那一段。
func headingRe(id string) *regexp.Regexp {
	return regexp.MustCompile(`w:styleId="` + id + `".*?</w:style>`)
}

// fullTheme 一份每个字段都点名的主题，取值刻意各不相同，好让「串台」能被看出来。
func fullTheme() *spi.DocTheme {
	return &spi.DocTheme{
		FontLatin:          "Georgia",
		FontEastAsia:       "微软雅黑",
		BodyColor:          "3D3D3D",
		BodyHalfPts:        21,
		LineHeight:         1.6,
		AccentColor:        "E8651A",
		NameHalfPts:        60,
		CenterName:         true,
		SectionHalfPts:     24,
		SectionRuleEighths: 12,
		Margins:            &spi.PageMargins{Top: 1020, Right: 907, Bottom: 1020, Left: 907},
	}
}

// writeThemed 用给定主题写一份 docx，返回包内 word/styles.xml 与 word/document.xml 的字节。
//
// 判据一律读盘上那份 part，不看组装函数的返回值：函数对而没接进 Write 是这次改动最可能犯的错，
// 只测函数就会一路绿到用户打开 Word 那一刻。
func writeThemed(t *testing.T, theme *spi.DocTheme) (styles, document string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "themed.docx")
	if err := NewDocxEngine().Write("# 姓名\n\n## 经历\n\n正文一段。\n", path,
		spi.WriteOptions{Theme: theme}); err != nil {
		t.Fatalf("Write 失败：%v", err)
	}
	return readPart(t, path, "word/styles.xml"), readPart(t, path, "word/document.xml")
}

// TestDocxThemeNilKeepsFactoryBytes 不传主题时，样式表必须与改动前逐字节相同。
//
// 两头都问：先问组装函数（字节本身变了没有），再问盘上那份 part（接线对不对）。
func TestDocxThemeNilKeepsFactoryBytes(t *testing.T) {
	if got := docxStylesFor(spi.DocTheme{}); got != factoryStylesGolden {
		t.Errorf("零值主题的样式表与出厂字节不一致\ngot : %s\nwant: %s", got, factoryStylesGolden)
	}
	styles, _ := writeThemed(t, nil)
	if styles != factoryStylesGolden {
		t.Errorf("Write 落到盘上的 styles.xml 不是出厂那份\nwant: %s\ngot : %s", factoryStylesGolden, styles)
	}
}

// TestDocxThemeEveryFieldLands 主题九个字段各自必须出现在它该出现的位置上。
//
// 逐字段点名而不是「整串比对」：整串比对红的时候看不出是哪一格没落地，
// 而这一族最典型的坏法是某一格静默没接上（比如 pBdr 拼出来了却没进 pPr）。
func TestDocxThemeEveryFieldLands(t *testing.T) {
	styles, document := writeThemed(t, fullTheme())
	for _, want := range []struct{ where, frag string }{
		{"默认字族（ascii/eastAsia/hAnsi）",
			`<w:rFonts w:ascii="Georgia" w:eastAsia="微软雅黑" w:hAnsi="Georgia"/>`},
		{"默认值三族按 rFonts→color→sz 排好",
			`<w:rFonts w:ascii="Georgia" w:eastAsia="微软雅黑" w:hAnsi="Georgia"/>` +
				`<w:color w:val="3D3D3D"/><w:sz w:val="21"/>`},
		{"Normal 的行距（1.6 倍＝384）",
			`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/>` +
				`<w:pPr><w:spacing w:line="384" w:lineRule="auto"/></w:pPr></w:style>`},
		{"栏目下划线", `<w:pBdr><w:bottom w:val="single" w:sz="12" w:space="2" w:color="E8651A"/></w:pBdr>`},
	} {
		if !strings.Contains(styles, want.frag) {
			t.Errorf("%s 没落地，找不到：%s", want.where, want.frag)
		}
	}
	h1 := headingRe("Heading1").FindString(styles)
	for _, frag := range []string{`w:sz w:val="60"`, `<w:jc w:val="center"/>`, `w:color w:val="E8651A"`} {
		if !strings.Contains(h1, frag) {
			t.Errorf("姓名样式（Heading1）缺 %s，实际：%s", frag, h1)
		}
	}
	if h2 := headingRe("Heading2").FindString(styles); !strings.Contains(h2, `w:sz w:val="24"`) {
		t.Errorf("栏目标题没吃 SectionHalfPts（24 半磅＝12pt），实际：%s", h2)
	}
	if !strings.Contains(document, `<w:pgMar w:top="1020" w:right="907" w:bottom="1020" w:left="907"/>`) {
		t.Errorf("页面内距没落进 sectPr：%s", document)
	}
}

// TestDocxThemeHeadingOrderEcma pPr 与 rPr 内的元素次序按 ECMA-376，越序 Word 静默忽略后写的那一枚。
//
// 这条不是形式主义：pBdr 排在 spacing 之后时，文件能打开、样式窗格里那条样式也在，
// 唯独线不画——用户只会说「导出没样式」，跟这次升级之前一模一样。
func TestDocxThemeHeadingOrderEcma(t *testing.T) {
	styles, _ := writeThemed(t, fullTheme())
	h2 := headingRe("Heading2").FindString(styles)
	if h2 == "" {
		t.Fatal("样式表里没有 Heading2")
	}
	for _, seq := range [][]string{
		{"<w:keepNext/>", "<w:pBdr>", `<w:spacing `, "<w:outlineLvl "}, // pPr 内
		{"<w:b/>", `<w:color w:val="E8651A"/>`, "<w:sz "},              // rPr 内
	} {
		prev, prevFrag := -1, ""
		for _, frag := range seq {
			at := strings.Index(h2, frag)
			if at < 0 {
				t.Fatalf("Heading2 里缺 %s：%s", frag, h2)
			}
			if at < prev {
				t.Errorf("次序错了：%s 排在 %s 之前了：%s", frag, prevFrag, h2)
			}
			prev, prevFrag = at, frag
		}
	}
	if strings.Index(h2, "</w:pPr>") > strings.Index(h2, "</w:rPr>") {
		t.Errorf("pPr 必须整块在 rPr 之前：%s", h2)
	}
}

// TestDocxThemeZeroFieldsKeepFactory 只点名强调色时，其余八格必须逐字节维持出厂值。
//
// 「零值＝不改」是这一族最容易被写歪的地方：把缺省字号从 22 手滑成 24，
// 只有拿「没点名的主题」去量才测得出来。
func TestDocxThemeZeroFieldsKeepFactory(t *testing.T) {
	styles, document := writeThemed(t, &spi.DocTheme{AccentColor: "123456"})
	for _, want := range []string{
		`<w:rFonts w:ascii="Calibri" w:eastAsia="宋体" w:hAnsi="Calibri"/>`,
		`<w:sz w:val="22"/>`,
		`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>`,
	} {
		if !strings.Contains(styles, want) {
			t.Errorf("出厂值被改动了，应有：%s", want)
		}
	}
	for _, bad := range []string{`w:line="`, `<w:jc `, `<w:pBdr>`} {
		if strings.Contains(styles, bad) {
			t.Errorf("主题没点名的那格被写出来了：%s", bad)
		}
	}
	if !strings.Contains(styles, `<w:color w:val="123456"/>`) {
		t.Error("点名了的强调色反而没落地")
	}
	// Heading1~3 上色，Heading4 不该跟着上（简历用不到，主题也不动它）。
	if h4 := headingRe("Heading4").FindString(styles); strings.Contains(h4, "<w:color") {
		t.Errorf("Heading4 被强调色带上了：%s", h4)
	}
	if !strings.Contains(document, `<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/>`) {
		t.Errorf("Margins 为 nil 时页面内距应维持出厂四边 1440：%s", document)
	}
}

// TestDocxSectionRuleNeedsColorAndWidth 栏目那条线要颜色与粗细同时非零才画。
//
// 只给粗细不给颜色时，落进文件的是 w:color 缺省（黑线）：九套模板里最坏的一种走形就是
// 「正文强调色没读到，但底下一条黑线照画」，比整条不画更难归因。
func TestDocxSectionRuleNeedsColorAndWidth(t *testing.T) {
	for name, theme := range map[string]*spi.DocTheme{
		"只有粗细":  {SectionRuleEighths: 12},
		"只有强调色": {AccentColor: "E8651A"},
	} {
		styles, _ := writeThemed(t, theme)
		if strings.Contains(styles, "<w:pBdr>") {
			t.Errorf("%s：不该画出栏目线", name)
		}
	}
	both, _ := writeThemed(t, &spi.DocTheme{AccentColor: "E8651A", SectionRuleEighths: 12})
	if !strings.Contains(both, `<w:pBdr><w:bottom w:val="single" w:sz="12" w:space="2" w:color="E8651A"/></w:pBdr>`) {
		t.Error("颜色与粗细齐备时线必须出现")
	}
}

// TestDocxSectionRuleClampedToEightBits w:sz 是 8 位无符号域，越界写出去 Word 不开错误对话框、
// 只是不画那条线——与「主题没读到」同一个用户可见结果，没人会归因到这一枚夹。
//
// 为什么必须有判据：九套内置模板的线全是 2px（＝12），于是这条夹在内置夹具上一步都走不到。
// 走到它的只有用户上传的模板（有人拿 30px 的粗块当分隔线），而那正是最没人盯着的一条路径。
//
// 两枚取值各有用途，缺一不可：200 钉「上界就是 128」这一枚数（只拿 400 试的话，
// 把上界放宽到 256 也一样夹得住，那一格变异就存活了）；400 钉「再粗也只到 128」。
func TestDocxSectionRuleClampedToEightBits(t *testing.T) {
	for _, eighths := range []int{200, 400} {
		styles, _ := writeThemed(t, &spi.DocTheme{AccentColor: "E8651A", SectionRuleEighths: eighths})
		if !strings.Contains(styles, `<w:bottom w:val="single" w:sz="128" w:space="2" w:color="E8651A"/>`) {
			t.Errorf("%d（1/8 磅）应被夹到 128，实际：%s", eighths, headingRe("Heading2").FindString(styles))
		}
	}
}

// TestDocxThemedPartsWellFormed 上了主题的两份部件必须是合法 XML。
//
// 整块重写的那几条路径最典型的坏法是标签配不上（少了 </w:pPr>），
// 而 Word 对此只说「文件已损坏」，不会说是哪一枚元素。
func TestDocxThemedPartsWellFormed(t *testing.T) {
	styles, document := writeThemed(t, fullTheme())
	for name, body := range map[string]string{"word/styles.xml": styles, "word/document.xml": document} {
		dec := xml.NewDecoder(strings.NewReader(body))
		for {
			if _, err := dec.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s 不是合法 XML：%v", name, err)
			}
		}
	}
}

// TestDocxThemedRoundTripKeepsLevels 上了主题以后读回来，标题层级不能塌。
//
// 读侧认标题只认样式链上的 outlineLvl。新塞进来的 pBdr/jc/spacing 只要把 outlineLvl
// 挤出 pPr，标题就会变成普通段落——而这条只有读回来才看得见。
func TestDocxThemedRoundTripKeepsLevels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "themed.docx")
	if err := NewDocxEngine().Write("# 姓名\n\n## 经历\n\n### 某公司\n\n正文。\n", path,
		spi.WriteOptions{Theme: fullTheme()}); err != nil {
		t.Fatal(err)
	}
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{})
	if err != nil {
		t.Fatalf("上了主题的产物读不回来：%v", err)
	}
	for _, want := range []string{"# 姓名", "## 经历", "### 某公司"} {
		if !strings.Contains(res.Markdown, want) {
			t.Errorf("读回来少了 %q，实际：\n%s", want, res.Markdown)
		}
	}
}
