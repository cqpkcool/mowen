package impl

// 主题字体参与版式的判据：`w:rFonts` 的 `*Theme` 记号解成 theme1.xml 里那枚面名。
//
// 三个问题各有一条贯穿的尺子：
//   ① **解法是不是本仓自己编的**：取层次序与「只看 major/minor 前缀」那一条都照被移植那份
//     （源: wordcraft crates/docx/src/read/props.rs:84-87 theme_font、:145-165 西文取层链、
//     crates/docx/src/read/mod.rs:674-682 fontScheme）。本仓不重述 ECMA 的记号清单——
//     那一长串（majorHAnsi／majorEastAsia／majorBidi…）在被移植那份里**没有被逐个点名**，
//     所以这里也只判前缀：把任何一枚记号名单写进判据，就等于把「Word 认哪些」变成我的猜测。
//   ② **解出来的名字有没有走到纸上**：Measure 的读数与 RenderHTML 的 font-family 各钉一次——
//     只量读数时，「读对了却没画」这一族照旧绿。
//   ③ **写侧有没有被顺带污染**：Theme 记号一旦被解成字面名喂进写侧的合并底，
//     下一次「只改中日韩那一支」就会把 `w:ascii="Minor Face"` 跟着同一枚 w:rFonts 钉死进那一格，
//     从此这份文件改了主题也不跟着走。触发条件要钉清楚（台账跑出来的）：CharSlots 只在 patch
//     点了字体那一族时才发射 rFonts，而发射的是 merged 的全量——**只加粗那类补丁压根不碰 rFonts**，
//     所以合并底被污染在「加粗」这条路上是行为无感的，别把甲腿当成主题闸。
//     这一条只有拿真写入跑一遍才看得见（TestWriteSideDoesNotMaterializeThemeFont 的乙腿），
//     所以在 wml 层给 ReadCharPr 写「不解主题」的用例不算覆盖。
//
// 与 docx_style_chain_test.go 的分工：那份钉「链上每一层拿没拿到值」，
// 这一份钉「一层写的是引用时，那个值怎么变成名字」，两层共用同一套取层（wml.ReadCharPrTheme）。

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

const (
	aNS = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"`
	// themeMinorMajor 一份最小可用的主题：两枚 latin 都有名字，两枚 ea **故意是空串**——
	// 与本机那份真中文文档一字不差（真机 Word 写的就是 <a:ea typeface=""/>，
	// 中文面孔在 <a:font script="Hans"> 那 94 条里）。夹具照这个形状写，
	// 而不是照规范造一份「ea 也有名字」的理想文件，否则中日韩那一条不参与判据就永远测不到。
	themeMinorMajor = `<a:theme ` + aNS + ` name="T"><a:themeElements><a:fontScheme name="T">` +
		`<a:majorFont><a:latin typeface="Major Face"/><a:ea typeface=""/></a:majorFont>` +
		`<a:minorFont><a:latin typeface="Minor Face"/><a:ea typeface=""/></a:minorFont>` +
		`</a:fontScheme></a:themeElements></a:theme>`
	themeRel = `<Relationship Id="rIdT" Type="` + relsNS + `/theme" Target="theme/theme1.xml"/>`
)

// docxWithTheme 装配一份带主题的文档；rels 与 theme part 各给不给由参数说。
//
// 三种形状都要有夹具：① 主题走关系（Word 的写法）② 包里有 theme part 而关系表**没有**那一条
// （手改过或用别的生成器写的文件，走 docx_theme.go 的扫包回退）③ 两者都没有（必须退回字面名）。
// 只给 ① 的话，② 那条回退与 ③ 那条「解不出就不编」都是没被走过的代码。
func docxWithTheme(t *testing.T, body, styles, theme, rels string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "in.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/_rels/document.xml.rels"}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead +
			`<Relationships xmlns="` + relsNS + `">` +
			`<Relationship Id="rId1" Type="` + relsNS + `/officeDocument" Target="word/document.xml"/>` +
			`</Relationships>`),
		"word/document.xml": []byte(xmlHead + `<w:document ` + wNS + `><w:body>` + body + `</w:body></w:document>`),
		// 关系表至少留一条空的 Relationships：缺 part 与「有表而表里没那一条」是两种形状，
		// 后者才是回退那一路的靶子。
		"word/_rels/document.xml.rels": []byte(xmlHead + `<Relationships xmlns="` + relsNS + `">` + rels + `</Relationships>`),
	}
	if styles != "" {
		parts["word/styles.xml"] = []byte(xmlHead + `<w:styles ` + wNS + `>` + styles + `</w:styles>`)
		order = append(order, "word/styles.xml")
	}
	if theme != "" {
		parts["word/theme/theme1.xml"] = []byte(xmlHead + theme)
		order = append(order, "word/theme/theme1.xml")
	}
	if err := ooxml.Build(file, order, parts); err != nil {
		t.Fatalf("装配夹具失败：%v", err)
	}
	return file
}

// runFont 取那一段第一个 run 的字体读数（西文与中日韩两枚一起回）。
func runFont(t *testing.T, file string, para int) (latin, ea string) {
	t.Helper()
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras) <= para || len(lay.Paras[para].Runs) == 0 {
		t.Fatalf("第 %d 段没有 run 可问（段数 %d）", para, len(lay.Paras))
	}
	r := lay.Paras[para].Runs[0]
	return r.Font, r.FontEastAsia
}

// TestThemeRefResolvesThroughBothLayers 链上两层各写一枚记号：正文吃 minor、标题吃 major。
//
// 两层各钉一次是重点：只在 docDefaults 上解、命名样式那层漏掉（或反过来），
// 症状都是「标题与正文一个字体」，而单层夹具两种错都看不出来。
// 最后那一句量的是 RenderHTML：读对了没画出来，这一族以前全是绿的。
func TestThemeRefResolvesThroughBothLayers(t *testing.T) {
	styles := `<w:docDefaults><w:rPrDefault><w:rPr>` +
		`<w:rFonts w:asciiTheme="minorHAnsi" w:hAnsiTheme="minorHAnsi"/></w:rPr></w:rPrDefault></w:docDefaults>` +
		`<w:style w:type="paragraph" w:styleId="a" w:default="1"><w:name w:val="Normal"/></w:style>` +
		`<w:style w:type="paragraph" w:styleId="1"><w:name w:val="heading 1"/>` +
		`<w:rPr><w:rFonts w:asciiTheme="majorHAnsi"/></w:rPr></w:style>`
	body := `<w:p><w:r><w:t>正文</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:t>标题</w:t></w:r></w:p>`
	file := docxWithTheme(t, body, styles, themeMinorMajor, themeRel)
	if got, _ := runFont(t, file, 0); got != "Minor Face" {
		t.Errorf("docDefaults 那枚 minorHAnsi 该解成 Minor Face，实为 %q", got)
	}
	if got, _ := runFont(t, file, 1); got != "Major Face" {
		t.Errorf("命名样式那枚 majorHAnsi 该解成 Major Face，实为 %q", got)
	}
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if lay.Defaults.Char.Font != "Minor Face" {
		// 这一格报的必须是解出来的名字：主题记号不是「没写」，写的是「跟着主题走」。
		t.Errorf("文档默认值那一格该报解出来的面名，实为 %q", lay.Defaults.Char.Font)
	}
	rend, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	for _, want := range []string{"'Minor Face'", "'Major Face'"} {
		if !strings.Contains(rend.HTML, want) {
			t.Errorf("纸面上没有 font-family=%s——读数解出来了却没画：%s", want, clipRunes(rend.HTML, 600))
		}
	}
}

// TestThemeTokenReadsOnlyThePrefix 记号只看 major/minor 前缀，后缀一概不看。
//
// 这一条钉的是「不许把记号名单写死」：majorEastAsia 这一枚在被移植那份里落到 major 面
// （props.rs:85 只有 starts_with("major")），本仓要是改成逐个点名，这里先红。
func TestThemeTokenReadsOnlyThePrefix(t *testing.T) {
	styles := `<w:docDefaults><w:rPrDefault><w:rPr>` +
		`<w:rFonts w:asciiTheme="majorEastAsia"/></w:rPr></w:rPrDefault></w:docDefaults>`
	file := docxWithTheme(t, `<w:p><w:r><w:t>字</w:t></w:r></w:p>`, styles, themeMinorMajor, themeRel)
	if got, _ := runFont(t, file, 0); got != "Major Face" {
		t.Errorf("majorEastAsia 该按前缀落到 major 面（Major Face），实为 %q", got)
	}
}

// TestThemeRefOutranksLiteralInSameRun 同一枚 w:rFonts 上记号与字面名并存时，记号赢。
//
// 两格各钉一条链，缺一条就是给「换个顺序也说得过去」留门：
//   - 两枚都有时必须落 Minor Face。被移植那份把 asciiTheme 排在 ascii 之前（源: props.rs:145-165
//     那条取层链），Word 也是这一条——翻过来就变成「文件里明写的 Arial 被主题顶掉」，
//     而两种写法在其余夹具里都只出现一枚，顺序颠倒那一改全场不红。
//   - 只有字面名时必须落 Arial。这一格是「空记号不许顺手回落到 minor 面」那一条的反例：
//     latinOf 一旦被改成「token 为空也回一个面名」，没有写主题的文件就会被凭空套上主题字体，
//     而上面那格（两枚都有）照样绿。
func TestThemeRefOutranksLiteralInSameRun(t *testing.T) {
	both := docxWithTheme(t, `<w:p><w:r><w:rPr><w:rFonts w:ascii="Arial" w:asciiTheme="minorHAnsi"/>`+
		`</w:rPr><w:t>字</w:t></w:r></w:p>`, "", themeMinorMajor, themeRel)
	if got, _ := runFont(t, both, 0); got != "Minor Face" {
		t.Errorf("同一格上主题记号该赢过字面 w:ascii，实为 %q（顺序颠倒就意味着主题不再说了算）", got)
	}
	literal := docxWithTheme(t, `<w:p><w:r><w:rPr><w:rFonts w:ascii="Arial"/></w:rPr><w:t>字</w:t></w:r></w:p>`,
		"", themeMinorMajor, themeRel)
	if got, _ := runFont(t, literal, 0); got != "Arial" {
		t.Errorf("这一格没写任何主题记号，该照旧取字面名，实为 %q（空记号不许回落到主题面）", got)
	}
}

// TestThemeAbsentKeepsLiteralAndStaysSilent 没有主题时：字面名照旧，光有记号就等于没给。
//
// 两格各钉一件事：
//   - 字面 `w:ascii="Arial"` 在没有主题的包里必须照旧读出 Arial——这一族的落地不许把
//     「没有主题」读成「整支字体没了」；
//   - 只写记号而解不出时回空串（＝该层没给值），而不是替文件编一个"Calibri"。
//     少了这一条，"主题读不到时给个内置缺省面"这种看着合理的优化就会悄悄进来。
func TestThemeAbsentKeepsLiteralAndStaysSilent(t *testing.T) {
	withLiteral := docxWithTheme(t, `<w:p><w:r><w:rPr><w:rFonts w:ascii="Arial"/></w:rPr><w:t>字</w:t></w:r></w:p>`,
		"", "", "")
	if got, _ := runFont(t, withLiteral, 0); got != "Arial" {
		t.Errorf("没有主题时字面名该照旧，实为 %q", got)
	}
	onlyRef := docxWithTheme(t, `<w:p><w:r><w:rPr><w:rFonts w:asciiTheme="minorHAnsi"/></w:rPr><w:t>字</w:t></w:r></w:p>`,
		"", "", "")
	if got, _ := runFont(t, onlyRef, 0); got != "" {
		t.Errorf("主题解不出时不许替文件编一个字体名，实为 %q", got)
	}
}

// TestThemeReachedOnlyThroughRelationship 主题部件不在 word/theme/ 下时，只有关系表那条路走得通。
//
// 这一格补的是上面那条回退的反面：回退按目录扫包，所以**任何**落在 word/theme/ 里的部件都能被它救回来，
// 于是「关系那一条主路」在其余夹具里全是可省的一半——删掉它全场照绿。
// 而 Word 真正认的是关系（theme part 的位置由包作者定，规范只保证关系指得到）。
// 这份夹具把部件放到包根的 theme/global.xml，正文那 .rels 用 "../theme/global.xml" 指它：
// 目录扫包那条前缀（word/theme/）注定看不见，解不出来就直接红在这里。
func TestThemeReachedOnlyThroughRelationship(t *testing.T) {
	file := filepath.Join(t.TempDir(), "odd-place.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml",
		"word/_rels/document.xml.rels", "theme/global.xml"}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead +
			`<Relationships xmlns="` + relsNS + `">` +
			`<Relationship Id="rId1" Type="` + relsNS + `/officeDocument" Target="word/document.xml"/>` +
			`</Relationships>`),
		"word/document.xml": []byte(xmlHead + `<w:document ` + wNS + `><w:body>` +
			`<w:p><w:r><w:rPr><w:rFonts w:asciiTheme="minorHAnsi"/></w:rPr><w:t>字</w:t></w:r></w:p>` +
			`</w:body></w:document>`),
		"word/_rels/document.xml.rels": []byte(xmlHead + `<Relationships xmlns="` + relsNS + `">` +
			`<Relationship Id="rIdT" Type="` + relsNS + `/theme" Target="../theme/global.xml"/>` +
			`</Relationships>`),
		// 部件本身与 Word 那份一字一样，只是住错了目录——住哪儿是包作者的事，不是读侧的假设。
		"theme/global.xml": []byte(xmlHead + themeMinorMajor),
	}
	if err := ooxml.Build(file, order, parts); err != nil {
		t.Fatalf("装配夹具失败：%v", err)
	}
	if got, _ := runFont(t, file, 0); got != "Minor Face" {
		t.Errorf("主题住在 word/theme/ 之外时应顺关系找到它，实为 %q（关系那一条主路被删的坏法就长这样）", got)
	}

	// 同一份包，只把那一条关系改成 TargetMode="External"：它就不再是包内路径（OPC 里 External 的目标
	// 是给人点的地址，不是 part 名），主题当量「没有」。
	// 这一格钉的是 themePartBytes 里 `r.Mode == "External"` 那一筛——少了它，
	// 「外部目标恰好折成一个存在的 part 名」那种手改文件就会把包外的东西当主题读进来。
	extFile := filepath.Join(t.TempDir(), "odd-external.docx")
	extParts := map[string][]byte{}
	for k, v := range parts {
		extParts[k] = v
	}
	extParts["word/_rels/document.xml.rels"] = []byte(xmlHead + `<Relationships xmlns="` + relsNS + `">` +
		`<Relationship Id="rIdT" Type="` + relsNS + `/theme" Target="../theme/global.xml" TargetMode="External"/>` +
		`</Relationships>`)
	if err := ooxml.Build(extFile, order, extParts); err != nil {
		t.Fatalf("装配对照夹具失败：%v", err)
	}
	if got, _ := runFont(t, extFile, 0); got != "" {
		t.Errorf("TargetMode=\"External\" 的那条关系不许当包内部件用，实为 %q", got)
	}
}

// TestThemeFoundByScanningWhenRelMissing 关系表没写那一条时按 word/theme/ 扫包兜底。
//
// 这一路是手改过的文件与别的生成器写的文件：部件明摆在包里，按关系查就什么都查不到。
// 夹具必须同时给「关系表存在」与「表里没 theme 那一条」，
// 否则它与「整张关系表缺失」同形，回退那一路就没被真正走过。
func TestThemeFoundByScanningWhenRelMissing(t *testing.T) {
	styles := `<w:docDefaults><w:rPrDefault><w:rPr>` +
		`<w:rFonts w:asciiTheme="minorHAnsi"/></w:rPr></w:rPrDefault></w:docDefaults>`
	file := docxWithTheme(t, `<w:p><w:r><w:t>字</w:t></w:r></w:p>`, styles, themeMinorMajor, ``)
	if got, _ := runFont(t, file, 0); got != "Minor Face" {
		t.Errorf("关系表缺那一条时应按目录扫包兜底，实为 %q", got)
	}
}

// TestEastAsiaThemeStaysLiteral 中日韩那一支**刻意不接主题**，仍只认字面 w:eastAsia。
//
// 真机主题的 <a:ea typeface=""> 是空串，中文面孔在逐字种清单里、选哪一条要看这个 run 的语种，
// 而语种不参与（被移植那份同样把 w:eastAsiaTheme 留给继承，源: props.rs:168-170）。
// 这一格钉的是「不做的那件事也说清楚」：哪天要接这一支，必须先给出逐字种清单的读法与语种来源，
// 而不是把 eastAsiaTheme 直接解到 latin 那枚面上——那是把中文写成西文面孔。
func TestEastAsiaThemeStaysLiteral(t *testing.T) {
	body := `<w:p><w:r><w:rPr>` +
		`<w:rFonts w:asciiTheme="minorHAnsi" w:eastAsiaTheme="minorEastAsia" w:eastAsia="宋体"/>` +
		`</w:rPr><w:t>中文字</w:t></w:r></w:p>`
	file := docxWithTheme(t, body, "", themeMinorMajor, themeRel)
	latin, ea := runFont(t, file, 0)
	if latin != "Minor Face" {
		t.Errorf("西文那一支该解成主题面，实为 %q", latin)
	}
	if ea != "宋体" {
		t.Errorf("中日韩那一支仍应取字面 w:eastAsia，实为 %q", ea)
	}
}

// TestHintStandsInForLatinOnlyWhenHinted 只有 hint 指过去时，别族字体名才顶上来。
//
// 两格是同一枚 rFonts 只差一个 hint：少了 hint 那一格，「凡是写了 eastAsia 就当西文用」
// 这种过度实现就没人问；少了带 hint 那一格，本仓会退化成「中文模板整页落回缺省面」——
// 中文模板的 Normal 常常只写 eastAsia＋hint，一个字面西文名都不给（源: props.rs:156-165）。
func TestHintStandsInForLatinOnlyWhenHinted(t *testing.T) {
	hinted := docxWithTheme(t, `<w:p><w:r><w:rPr><w:rFonts w:eastAsia="宋体" w:hint="eastAsia"/></w:rPr>`+
		`<w:t>字</w:t></w:r></w:p>`, "", "", "")
	if got, _ := runFont(t, hinted, 0); got != "宋体" {
		t.Errorf(`hint="eastAsia" 时应由 w:eastAsia 顶上西文这一支，实为 %q`, got)
	}
	noHint := docxWithTheme(t, `<w:p><w:r><w:rPr><w:rFonts w:eastAsia="宋体"/></w:rPr><w:t>字</w:t></w:r></w:p>`,
		"", "", "")
	if got, _ := runFont(t, noHint, 0); got != "" {
		t.Errorf("没有 hint 时不该让 w:eastAsia 冒充西文名，实为 %q", got)
	}
}

// TestWriteSideDoesNotMaterializeThemeFont 写入之后，主题引用必须还是引用。
//
// 两条腿各钉一种坏法，因为 CharSlots 只在 patch 点了「字体那一族」时才发射 w:rFonts
// （源: wml/emit.go 那句 `if patch.Font != nil || patch.FontEastAsia != nil`）：
//
//	甲 只加粗：rFonts 压根不在发射名单里，文件里那枚 `w:asciiTheme` 必须原样还在、链照旧解得开。
//	  这一腿钉的是「写入顺手改了别的格子」，**它钉不住主题物化**——少 patch 那一枚字体，
//	  CharSlots 就不碰 rFonts，合并底里多出来的面名也就无处可发射（台账 A2/D1 那格实测存活过一轮，
//	  就是这一条：只有乙腿能抓，甲腿抓的是另一件事）。
//	乙 只改中日韩那一支：这一条才是主题物化的入口。合并底要是拿到解出来的面名（base.Font="Minor Face"），
//	  同一枚 w:rFonts 会把 `w:ascii`/`w:hAnsi` 跟着 merged 一起钉进这一格——屏幕上那一刻什么都没错，
//	  而这份文件从此改了主题也不跟着走。判据取字节：不许长出 `w:ascii="Minor Face"`；
//	  承重墙是那枚新中文字体必须真的落到读数上，否则「没长出」三个字天然成立。
func TestWriteSideDoesNotMaterializeThemeFont(t *testing.T) {
	body := `<w:p><w:r><w:rPr><w:rFonts w:asciiTheme="minorHAnsi"/></w:rPr><w:t>字</w:t></w:r></w:p>`
	file := docxWithTheme(t, body, "", themeMinorMajor, themeRel)
	if got, _ := runFont(t, file, 0); got != "Minor Face" {
		t.Fatalf("夹具没走到主题那一路（实为 %q），下面两条判据都是空转", got)
	}
	// 甲：只加粗——不该碰 rFonts，那枚记号必须原样在。
	yes := true
	rep, err := NewDocxEngine().Format(file, &spi.FormatRequest{
		Chars: []spi.CharEdit{{Anchor: "p:0", Patch: spi.CharPatch{Bold: &yes}}},
	})
	if err != nil {
		t.Fatalf("加粗那次 Format 失败：%v（回执 %+v）", err, rep)
	}
	if len(rep.Applied) == 0 {
		t.Fatalf("加粗没落地（Applied=%v Skipped=%v），甲腿的判据是空转", rep.Applied, rep.Skipped)
	}
	got := partOf(t, file, ooxml.PartDocument)
	if strings.Contains(got, `w:ascii="Minor Face"`) {
		t.Errorf("只加个粗就长出了字面西文名：%s", clipRunes(got, 600))
	}
	if !strings.Contains(got, `w:asciiTheme="minorHAnsi"`) {
		t.Errorf("那次写入把主题引用整枚丢了（文件里再无 minorHAnsi）：%s", clipRunes(got, 600))
	}
	if again, _ := runFont(t, file, 0); again != "Minor Face" {
		t.Errorf("写入之后主题引用解不开了，实为 %q", again)
	}

	// 乙：只改中日韩那一支——patch 点了字体这一族，merged 里的西文名会被同一枚 rFonts 带出去。
	ea := "微软雅黑"
	rep2, err := NewDocxEngine().Format(file, &spi.FormatRequest{
		Chars: []spi.CharEdit{{Anchor: "p:0", Patch: spi.CharPatch{FontEastAsia: &ea}}},
	})
	if err != nil {
		t.Fatalf("改中文字体那次 Format 失败：%v（回执 %+v）", err, rep2)
	}
	after, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("乙腿写入后 Measure 失败：%v", err)
	}
	if len(after.Paras) == 0 || len(after.Paras[0].Runs) == 0 || after.Paras[0].Runs[0].FontEastAsia != ea {
		t.Fatalf("那次改中文字体没落到 run 上（Applied=%v Skipped=%v），乙腿「没长出 w:ascii」是空转",
			rep2.Applied, rep2.Skipped)
	}
	if got2 := partOf(t, file, ooxml.PartDocument); strings.Contains(got2, `w:ascii="Minor Face"`) ||
		strings.Contains(got2, `w:hAnsi="Minor Face"`) {
		t.Errorf("主题面名被钉死成该格的字面西文名了（只改中日韩那一支不该动西文）：%s", clipRunes(got2, 600))
	}
}
