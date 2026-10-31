package impl

// 夹具：一份最小但结构合法的 docx。
//
// 为什么不用 docproc/impl 那位写手来产夹具：那会让本模块的测试反向依赖上层实现，
// 而接线阶段（docproc 注册 wordproc 引擎）一旦落地就是 import 环——
// 那种红是「包结构错了」，与被测判断无关。
//
// 只放本模块真会读的那几枚 part：正文与样式表。Content_Types 与关系表按 OPC 的形状写全，
// 因为「包能不能被重新打开」本身就是这一族要落地的前提（Save 走整包重写）。

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// deref 回读判据只认数值，nil 在这里没有第二种含义：属性没写就是这条判据失败。
func deref[T any](p *T) T {
	var z T
	if p != nil {
		return *p
	}
	return z
}

const (
	wNS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
)

// docxWith 装配一份 docx，正文与样式表用给定 XML（各自不含声明与根元素）。
func docxWith(t *testing.T, body, styles string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" ` +
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" ` +
			`Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(xmlHead + "<w:document " + wNS + "><w:body>" + body +
			"</w:body></w:document>"),
	}
	if styles != "" {
		parts["word/styles.xml"] = []byte(xmlHead + "<w:styles " + wNS + ">" + styles + "</w:styles>")
		order = append(order, "word/styles.xml")
	}
	if err := ooxml.Build(path, order, parts); err != nil {
		t.Fatalf("装配夹具失败：%v", err)
	}
	return path
}

// partOf 读出落盘后的一个 part，判据直接对着字节看。
func partOf(t *testing.T, path, name string) string {
	t.Helper()
	a, err := ooxml.Open(path)
	if err != nil {
		t.Fatalf("落盘后的包重不开：%v", err)
	}
	raw, ok := a.Data(name)
	if !ok {
		t.Fatalf("落盘后的包里没有 %s", name)
	}
	return string(raw)
}

// a4Body 一段正文加一节 A4 纵版，右侧 2 栏。
// 那三枚元素就是判据要的「没点名的属性」：改了边距之后它们必须原样还在。
const a4Body = `<w:p><w:r><w:t>甲</w:t></w:r></w:p>` +
	`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/>` +
	`<w:pgMar w:top="1440" w:right="1800" w:bottom="1440" w:left="1800" w:header="720" w:footer="720" w:gutter="0"/>` +
	`<w:cols w:space="708" w:num="2"/></w:sectPr>`

// TestTypeLandscapeSwapsDims 只点名「改横向」时，长宽必须一起对调并补 orient。
//
// 出处：wordcraft crates/docx/src/write/story.rs:1242-1246（pgSz 写 w/h，横向时补 orient）。
// 只写 orient 不调尺寸的文件在 Word 里看着还是竖页——那是「改了但没变」的成因。
func TestTypeLandscapeSwapsDims(t *testing.T) {
	path := docxWith(t, a4Body, "")
	rep, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Section: -1, Page: &spi.PagePatch{Landscape: wml.PBool(true)}})
	if err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	if len(rep.Skipped) > 0 {
		t.Fatalf("不该有跳过：%+v", rep.Skipped)
	}
	got := partOf(t, path, ooxml.PartDocument)
	if !strings.Contains(got, `<w:pgSz w:w="16838" w:h="11906" w:orient="landscape"/>`) {
		t.Errorf("横向的尺寸没写对，正文是：\n%s", got)
	}
	// 边距与分栏一枚都不该动。
	if !strings.Contains(got, `<w:cols w:space="708" w:num="2"/>`) {
		t.Error("w:cols 被动了")
	}
	if !strings.Contains(got, `w:right="1800"`) {
		t.Error("w:pgMar 的右边距被抹掉了")
	}
}

// TestTypeMarginKeepsSiblings 只改上边距：pgMar 其余六枚属性必须原样带过去。
//
// 这一条是整个读→合并→发射形状的承重判据。OOXML 把七枚版面量打包进同一枚 w:pgMar，
// 落地时旧元素被整枚顶掉——少了读那一步，「只改上边距」就顺手把左右边距写成没写，
// 而 Word 对没写的边距用的是它自己的默认值，用户看见的是「页边距全乱了」。
func TestTypeMarginKeepsSiblings(t *testing.T) {
	path := docxWith(t, a4Body, "")
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Page: &spi.PagePatch{MarginTopPt: wml.PFloat(72), GutterPt: wml.PFloat(18)}}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	got := partOf(t, path, ooxml.PartDocument)
	// 逐字比对整枚 w:pgMar：72 磅=1440 twips、18 磅=360 twips，其余五枚照夹具的原值。
	want := `<w:pgMar w:top="1440" w:right="1800" w:bottom="1440" w:left="1800"` +
		` w:header="720" w:footer="720" w:gutter="360"/>`
	if !strings.Contains(got, want) {
		t.Errorf("边距整枚应该是：\n%s\n正文是：\n%s", want, got)
	}
	if !strings.Contains(got, `<w:cols w:space="708" w:num="2"/>`) {
		t.Error("只改边距把 w:cols 也动了")
	}
}

// TestTypeSecondSectionIsBodyLevel 两节文档里节序号必须各指各的：
// 中间节的 sectPr 住在该节最后一段的 w:pPr 里，最后一节才住正文末尾。
// 认错了位置就是「页面设置只作用于最后一段」那种改错地方的产物。
//
// 这一条点名第二节（正文末尾那枚）：夹具的两节尺寸各不相同，若实现把所有请求都落到
// 最后一段，改第一节与改第二节就看不出差别——所以必须逐段各自验一次落点。
func TestTypeSecondSectionIsBodyLevel(t *testing.T) {
	two := `<w:p><w:r><w:t>第一节</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:sectPr><w:pgSz w:w="11906" w:h="16838"/>` +
		`<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0"/>` +
		`</w:sectPr></w:pPr><w:r><w:t>第二节</w:t></w:r></w:p>` +
		`<w:sectPr><w:pgSz w:w="12240" w:h="15840"/>` +
		`<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0"/>` +
		`</w:sectPr>`
	path := docxWith(t, two, "")
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Section: 0, Page: &spi.PagePatch{MarginLeftPt: wml.PFloat(144)}}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	got := partOf(t, path, ooxml.PartDocument)
	// 144 磅 = 2880 twips：只有第一节的 w:pgMar 该有这个数。
	// 正文末尾那枚 sectPr 是第二节的起点，用它把两份边距隔开——逐边各验一次，
	// 只往一个方向查会放过「节号根本没读、一律落到某一节」的实现。
	at := strings.Index(got, `<w:pgSz w:w="12240"`)
	if at < 0 {
		t.Fatalf("夹具的最后一节不见了，正文是：\n%s", got)
	}
	if !strings.Contains(got[:at], `w:left="2880"`) {
		t.Errorf("第一节左边距没改到，正文是：\n%s", got)
	}
	if strings.Contains(got[at:], `w:left="2880"`) {
		t.Error("最后一节被顺带改了")
	}

	// 反向再来一次：点名第二节，同一个数必须只出现在后半段。
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Section: 1, Page: &spi.PagePatch{MarginLeftPt: wml.PFloat(216)}}); err != nil {
		t.Fatalf("改第二节失败：%v", err)
	}
	got = partOf(t, path, ooxml.PartDocument)
	at = strings.Index(got, `<w:pgSz w:w="12240"`)
	if at < 0 {
		t.Fatalf("改完第二节之后最后一节不见了，正文是：\n%s", got)
	}
	if strings.Contains(got[:at], `w:left="4320"`) {
		t.Error("点名第二节却把第一节也改了")
	}
	if !strings.Contains(got[at:], `w:left="4320"`) {
		t.Errorf("第二节左边距没改到（216 磅＝4320 twips），正文是：\n%s", got)
	}
}

// TestTypeNoSectionErrors 没有节就没有页面，必须报错而不是静默产出一份「设过了」的文件。
func TestTypeNoSectionErrors(t *testing.T) {
	path := docxWith(t, `<w:p><w:r><w:t>甲</w:t></w:r></w:p>`, "")
	_, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Page: &spi.PagePatch{MarginTopPt: wml.PFloat(72)}})
	if err == nil || !errors.Is(err, spi.ErrNoSection) {
		t.Fatalf("该报 ErrNoSection，实际 %v", err)
	}
}

// TestTypeOutOfRangeSectionSkips 越界节号是一条判决，不是一次静默的改到最后一节。
//
// 两个越界各验一次：3 是「远超出」，1 是「刚好等于节数」——合法节号到 0 为止，
// 那道闸写成 `idx > len(secs)` 时只有后者能漏出去，而它落到的正是最后一节。
func TestTypeOutOfRangeSectionSkips(t *testing.T) {
	path := docxWith(t, a4Body, "")
	// 96 磅 = 1920 twips：夹具原本的 top 是 1440，所以这个数一旦落盘就看得见。
	for _, sec := range []int{3, 1} {
		rep, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
			Section: sec, Page: &spi.PagePatch{MarginTopPt: wml.PFloat(96)}})
		if err != nil {
			t.Fatalf("节号 %d 这一次：%v", sec, err)
		}
		if len(rep.Applied) != 0 || len(rep.Skipped) != 1 {
			t.Fatalf("节号 %d：判决应是整条跳过，实际 applied=%v skipped=%v", sec, rep.Applied, rep.Skipped)
		}
		if !strings.Contains(rep.Skipped[0].Reason, "只有 1 节") {
			t.Errorf("节号 %d：跳过原因没说出文档里有几节：%q", sec, rep.Skipped[0].Reason)
		}
		if before := partOf(t, path, ooxml.PartDocument); strings.Contains(before, `w:top="1920"`) {
			t.Errorf("节号 %d 越界却落了盘", sec)
		}
	}
}

// ──── 样式表：文档默认值与命名样式 ────

// stylesWithDefaults 一份带 docDefaults 的样式表：默认 10.5 磅宋体。
const stylesWithDefaults = `<w:docDefaults><w:rPrDefault><w:rPr>` +
	`<w:rFonts w:ascii="Times New Roman" w:eastAsia="SimSun"/>` +
	`<w:sz w:val="21"/><w:szCs w:val="21"/>` +
	`</w:rPr></w:rPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>`

// TestTypeDefaultsKeepsFont 只改默认字号时，默认字体与复杂文字字号必须原样留着。
// 出处：wordcraft crates/docx/src/write/mod.rs:650-664（docDefaults 的下钻形状）。
//
// 补丁取 14 磅而不是 12：夹具原本就是 10.5 磅（21 半磅），12 磅同样折成 24 半磅，
// 那个值在改与不改之间没有区别——判据就再也分不清「写对了默认字号」和「压根没动」。
func TestTypeDefaultsKeepsFont(t *testing.T) {
	path := docxWith(t, a4Body, stylesWithDefaults)
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Defaults: &spi.DefaultsPatch{Char: spi.CharPatch{SizePt: wml.PFloat(14)}}}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	got := partOf(t, path, ooxml.PartStyles)
	// 字号按半磅记：14 磅=28。szCs 跟着同值改写不是笔误——我们的模型只有一个字号字段，
	// 发射时把成对的另一半补齐，这条偏离在 docx_emit.go 的 charSlots 注释里写明了
	// （wordcraft 的 props.rs:335 把 size 与 size_cs 拆成两个独立字段，各写各的）。
	if !strings.Contains(got, `<w:sz w:val="28"/><w:szCs w:val="28"/>`) {
		t.Errorf("默认字号没按半磅记法成对写出，样式表是：\n%s", got)
	}
	for _, want := range []string{`w:ascii="Times New Roman"`, `w:eastAsia="SimSun"`} {
		if !strings.Contains(got, want) {
			t.Errorf("默认值里这一项被抹掉了：%s", want)
		}
	}
}

// TestTypeDefaultsCreated docDefaults 整条链不存在时要造出来，且必须是 w:styles 的首元素。
// CT_Styles 的形状是 docDefaults?、latentStyles?、style*：顺序错了 Word 判损坏。
func TestTypeDefaultsCreated(t *testing.T) {
	path := docxWith(t, a4Body,
		`<w:style w:type="paragraph" w:styleId="Normal"><w:name w:val="Normal"/></w:style>`)
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Defaults: &spi.DefaultsPatch{
			Char: spi.CharPatch{SizePt: wml.PFloat(10.5)},
			Para: spi.ParaPatch{Line: &spi.LineSpacing{
				Rule: spi.LineRuleAuto, Value: 1.5}}}}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	got := partOf(t, path, ooxml.PartStyles)
	i := strings.Index(got, "<w:docDefaults")
	if i < 0 {
		t.Fatalf("没有造出 docDefaults：\n%s", got)
	}
	// 必须紧贴在根元素开口之后：docDefaults 是 CT_Styles 的第一项。
	// 逐字匹配 "<w:style "（带空格）会永远命中不到——新建出来的样式是 "<w:style>" 无属性形状，
	// 那种写法等于「永远通过」，把 docDefaults 排到最后也照样绿。
	k := strings.Index(got, "<w:styles")
	if k < 0 || k > i {
		t.Fatalf("找不到样式表根元素，或它排在 docDefaults 之后：\n%s", got)
	}
	tagEnd := strings.Index(got[k:], ">")
	if tagEnd < 0 {
		t.Fatalf("样式表根元素没有闭合开口：\n%s", got)
	}
	tagEnd += k
	// 开口符本身要跳过：got[tagEnd] 就是那个 ">"。
	if between := strings.TrimSpace(got[tagEnd+1 : i]); between != "" {
		t.Errorf("docDefaults 不是样式表的首元素，它前面还有：%q", between)
	}
	// 1.5 倍的 auto 行距：lineRule=auto 时文件里记的是 1/240 磅的倍数，1.5×240=360。
	if !strings.Contains(got, `w:line="360" w:lineRule="auto"`) {
		t.Errorf("默认行距没按 auto 的 1/240 记法写出，样式表是：\n%s", got)
	}
	rd := strings.Index(got, "<w:rPrDefault")
	pd := strings.Index(got, "<w:pPrDefault")
	if rd < 0 || pd < 0 || rd > pd {
		t.Errorf("rPrDefault 必须造出来且排在 pPrDefault 之前（CT_DocDefaults 的形状）：\n%s", got)
	}
	// 两族同批新建时只能有一枚 w:docDefaults：CT_Styles 那一段是 maxOccurs=1，
	// 出现第二枚 Word 判文件损坏。两族各自往同一偏移插一次就会得到这个形状。
	if n := strings.Count(got, "<w:docDefaults"); n != 1 {
		t.Errorf("w:docDefaults 应该有 1 枚，实际 %d 枚：\n%s", n, got)
	}
}

// TestTypeDefaultsOrderBothCreated docDefaults 已经存在、里面只有 pPrDefault 时，
// 新造的 rPrDefault 必须插到它前面（CT_DocDefaults 的序列是 rPrDefault? 然后 pPrDefault?）。
//
// 这条与上一条各管一半：上一条验「整条链从零造出来」，那时顺序是包出来的、与顺序表无关；
// 只有宿主已在、要往它里面补另一族时，才真的走 wml.DocDefaultsOrder 那张表。
// 只留上一条的话，那张表写错也没人查——这就是 M9 那格第一轮存活的原因。
// 第二个判据是「另一族的原样留着」：整块重写会把用户写好的段前距抹掉。
func TestTypeDefaultsOrderBothCreated(t *testing.T) {
	path := docxWith(t, a4Body,
		`<w:docDefaults><w:pPrDefault><w:pPr><w:spacing w:before="120" w:after="60"/></w:pPr></w:pPrDefault></w:docDefaults>`+
			`<w:style w:type="paragraph" w:styleId="Normal"><w:name w:val="Normal"/></w:style>`)
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Defaults: &spi.DefaultsPatch{Char: spi.CharPatch{SizePt: wml.PFloat(14)}}}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	got := partOf(t, path, ooxml.PartStyles)
	r := strings.Index(got, "<w:rPrDefault")
	p := strings.Index(got, "<w:pPrDefault")
	if r < 0 {
		t.Fatalf("默认字符属性没造出来（缺 w:rPrDefault），样式表是：\n%s", got)
	}
	if p < 0 || r > p {
		t.Errorf("rPrDefault（r=%d）必须排在既有的 pPrDefault（p=%d）之前：\n%s", r, p, got)
	}
	if !strings.Contains(got, `<w:spacing w:before="120" w:after="60"/>`) {
		t.Errorf("pPrDefault 里原有的段前段后距被抹掉了：\n%s", got)
	}
}

// TestTypeNewStyleAppended 新建的样式落在样式组末尾，且排在样式表尾部那些元素之前。
func TestTypeNewStyleAppended(t *testing.T) {
	path := docxWith(t, a4Body,
		`<w:docDefaults><w:rPrDefault><w:rPr><w:sz w:val="21"/></w:rPr></w:rPrDefault></w:docDefaults>`+
			`<w:style w:type="paragraph" w:styleId="Normal"><w:name w:val="Normal"/></w:style>`+
			`<w:style w:type="character" w:styleId="Hyperlink"><w:name w:val="Hyperlink"/></w:style>`+
			`<w:sortOrder w:val="0"/>`)
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Styles: []spi.StyleDef{{ID: "公文正文", IsPara: true,
			Para: spi.ParaPatch{Align: wml.PStr(string(spi.AlignJustify)),
				IndentFirstChars: wml.PFloat(2)},
			Char: spi.CharPatch{FontEastAsia: wml.PStr("FangSong"), SizePt: wml.PFloat(16)}}}}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	got := partOf(t, path, ooxml.PartStyles)
	at := strings.Index(got, `<w:style w:type="paragraph" w:styleId="公文正文">`)
	if at < 0 {
		t.Fatalf("新样式没落进去：\n%s", got)
	}
	if last := strings.Index(got, `w:styleId="Hyperlink"`); last > at {
		t.Error("新样式排到了已有样式之前")
	}
	if tail := strings.Index(got, "<w:sortOrder"); tail >= 0 && tail < at {
		t.Error("新样式排到了样式组之后（w:sortOrder 之后），出组了")
	}
	// 子元素顺序：w:name 必须在 w:pPr 之前，w:pPr 在 w:rPr 之前（CT_Style）。
	// 三枚都只在新建那一条自身的切片里找：全文索引会先撞上夹具里 Normal 的 <w:name>，
	// 于是量到的是两条不同样式的位置关系，顺序真错了也照样绿。
	seg := got[at:]
	n := strings.Index(seg, `<w:name w:val="公文正文"/>`)
	p := strings.Index(seg, "<w:pPr>")
	r := strings.Index(seg, "<w:rPr>")
	if !(n >= 0 && p > n && r > p) {
		t.Errorf("样式子元素顺序错了 name=%d pPr=%d rPr=%d：\n%s", n, p, r, seg)
	}
	// 2 字符首行缩进按百分之一字符记：200。
	if !strings.Contains(seg, `w:firstLineChars="200"`) {
		t.Errorf("缩进没按字符记法写出：\n%s", seg)
	}
	if !strings.Contains(seg, `<w:jc w:val="both"/>`) {
		t.Errorf("两端对齐应写成 both：\n%s", seg)
	}
	if !strings.Contains(seg, `w:eastAsia="FangSong"`) {
		t.Errorf("中文字体没写进这条样式的 w:rPr：\n%s", seg)
	}
	if !strings.Contains(seg, `<w:sz w:val="32"/>`) {
		t.Errorf("16 磅该写成半磅记法 32：\n%s", seg)
	}
}

// TestTypeStyleMergeKeepsUnnamed 改已有样式时，那条样式里没点名的属性必须留着。
func TestTypeStyleMergeKeepsUnnamed(t *testing.T) {
	path := docxWith(t, a4Body,
		`<w:style w:type="paragraph" w:styleId="MyBody"><w:name w:val="我的正文"/>`+
			`<w:pPr><w:spacing w:before="120" w:after="60"/><w:jc w:val="center"/></w:pPr></w:style>`)
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Styles: []spi.StyleDef{{ID: "MyBody", IsPara: true,
			Para: spi.ParaPatch{Align: wml.PStr(string(spi.AlignLeft))}}}}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	got := partOf(t, path, ooxml.PartStyles)
	if !strings.Contains(got, `w:before="120"`) || !strings.Contains(got, `w:after="60"`) {
		t.Errorf("段前段后距被抹掉了：\n%s", got)
	}
	if !strings.Contains(got, `<w:jc w:val="left"/>`) {
		t.Errorf("对齐没改过来：\n%s", got)
	}
	if strings.Count(got, `<w:style w:type="paragraph" w:styleId="MyBody">`) != 1 {
		t.Error("同 id 样式被建成了两条")
	}
}

// TestTypeStyleRefUnknownSkips basedOn 指到不存在的 id 时整条不落地：
// Word 对断掉的继承是静默忽略，于是「建好了但没跟着标题走」没人能发现。
func TestTypeStyleRefUnknownSkips(t *testing.T) {
	path := docxWith(t, a4Body, stylesWithDefaults)
	rep, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Styles: []spi.StyleDef{{ID: "Sub", BasedOn: "Nope", IsPara: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 0 || len(rep.Skipped) != 1 {
		t.Fatalf("该整条跳过，实际 %+v", rep)
	}
	if !strings.Contains(rep.Skipped[0].Reason, "Nope") {
		t.Errorf("原因没点出那个 id：%q", rep.Skipped[0].Reason)
	}
	if !strings.Contains(rep.Skipped[0].Reason, "Normal") {
		t.Errorf("原因里该列出样式表里真有的 id：%q", rep.Skipped[0].Reason)
	}
	if got := partOf(t, path, ooxml.PartStyles); strings.Contains(got, `w:styleId="Sub"`) {
		t.Error("被拒的样式照样落了盘")
	}
}

// TestTypeStyleTypeMismatchSkips 把一条段落样式原地改成字符样式要拒：
// 全篇引用它的段落会集体失效，而那不是「改这条样式」的字面意思。
func TestTypeStyleTypeMismatchSkips(t *testing.T) {
	path := docxWith(t, a4Body, stylesWithDefaults)
	rep, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Styles: []spi.StyleDef{{ID: "Normal", IsPara: false}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Skipped) != 1 || !strings.Contains(rep.Skipped[0].Reason, "paragraph") {
		t.Fatalf("该拒并说出两侧族名，实际 %+v", rep.Skipped)
	}
}

// TestTypeSameIDOncePerPass 同一次请求里两条同 id 的样式：第二条必须拒。
// 两批替换项会落在同一个元素区间上，而 Splice 不判重叠——拼出来是坏文件。
func TestTypeSameIDOncePerPass(t *testing.T) {
	path := docxWith(t, a4Body, stylesWithDefaults)
	rep, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Styles: []spi.StyleDef{
			{ID: "Sub", IsPara: true, Para: spi.ParaPatch{Align: wml.PStr(string(spi.AlignCenter))}},
			{ID: "Sub", IsPara: true, Char: spi.CharPatch{Bold: wml.PBool(true)}},
		}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 1 || len(rep.Skipped) != 1 {
		t.Fatalf("第二条该被跳过，实际 %+v", rep)
	}
}

// TestTypeReadBackRoundTrip 写进去的页面量必须能原样读回来。
// 这是这一族唯一能自动化验证的形状：单位换算（磅↔twips）错一半，读回来的数就差一倍。
func TestTypeReadBackRoundTrip(t *testing.T) {
	path := docxWith(t, a4Body, "")
	page := &spi.PagePatch{
		PageWPt: wml.PFloat(spi.PageA4W), PageHPt: wml.PFloat(spi.PageA4H),
		MarginTopPt: wml.PFloat(37 * spi.PtPerCm / 10), MarginBottomPt: wml.PFloat(35 * spi.PtPerCm / 10),
		MarginLeftPt: wml.PFloat(28 * spi.PtPerCm / 10), MarginRightPt: wml.PFloat(26 * spi.PtPerCm / 10),
		ColumnCount: wml.PInt(2), ColumnSpacePt: wml.PFloat(12), VerticalAlign: wml.PStr("center"),
		TitlePage: wml.PBool(true), PageNumFmt: wml.PStr("decimal"), PageNumStart: wml.PInt(1),
	}
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{Section: -1, Page: page}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	d, err := loadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	secs := d.sections()
	if len(secs) != 1 {
		t.Fatalf("节数应当还是 1，实际 %d", len(secs))
	}
	back := wml.ReadSectPr(d.raw, secs[0])
	checks := []struct {
		name string
		got  float64
		want float64
	}{
		{"上边距", deref(back.MarginTopPt), spi.BoxPt(37 * spi.PtPerCm / 10)},
		{"下边距", deref(back.MarginBottomPt), spi.BoxPt(35 * spi.PtPerCm / 10)},
		{"左边距", deref(back.MarginLeftPt), spi.BoxPt(28 * spi.PtPerCm / 10)},
		{"右边距", deref(back.MarginRightPt), spi.BoxPt(26 * spi.PtPerCm / 10)},
		{"页宽", deref(back.PageWPt), spi.PageA4W},
	}
	for _, c := range checks {
		if diff := c.got - c.want; diff > 0.05 || diff < -0.05 {
			t.Errorf("%s 回读差得太远：got=%.3f want=%.3f", c.name, c.got, c.want)
		}
	}
	if deref(back.ColumnCount) != 2 || deref(back.ColumnSpacePt) != 12 {
		t.Errorf("分栏回读不对：%+v", back)
	}
	if deref(back.VerticalAlign) != "center" || !deref(back.TitlePage) {
		t.Errorf("垂直对齐/首页不同回读不对：%+v", back)
	}
}
