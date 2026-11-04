package impl

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// ── 夹具 ───────────────────────────────────────────────────────────────────

const pptxNS = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
	`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
	`xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`

// pptxPart 一张幻灯片：part 名（相对 ppt/）与 spTree 的内容。
//
// part 名与放映序分开给，是因为两者本来就不一定一致：删过页、插过页、
// 从别家文稿复制过页，slideN.xml 的 N 就与放映序脱钩。用同一个数写夹具，
// 「按文件名排序」这类错法就永远测不出来。
type pptxPart struct {
	name   string // 例如 "slides/slide2.xml"
	spTree string
}

// pptxShape 一枚形状。phType 为空表示不是占位符（普通文本框）。
func pptxShape(phType, paras string) string {
	nvPr := ""
	if phType != "" {
		nvPr = fmt.Sprintf(`<p:nvPr><p:ph type="%s"/></p:nvPr>`, phType)
	}
	return fmt.Sprintf(`<p:sp><p:nvSpPr><p:cNvPr id="2" name="形状"/>`+
		`<p:cNvSpPr/>%s</p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/>%s</p:txBody></p:sp>`,
		nvPr, paras)
}

// pptxRun 一个文本 run。rPr 直接拼进 <a:rPr/>，让夹具能写粗体/斜体而不抄整套属性。
func pptxRun(text, rPr string) string {
	if rPr != "" {
		rPr = " " + rPr
	}
	return fmt.Sprintf(`<a:r><a:rPr lang="zh-CN"%s/><a:t>%s</a:t></a:r>`, rPr, text)
}

// pptxP 一个段落。attrs 是 <a:pPr> 自己的属性（lvl="1" 这类），
// pPrInner 是它里的元素（buNone、buAutoNum 这类），两者都可空。
// 把属性和元素分两个参数是有意的：拼成 <a:pPr>lvl="1"</a:pPr> 也解析得过，
// 但读侧取 Attr("lvl") 会取到空串，于是「层级缩进」这一整族判据全都量不到。
func pptxP(attrs, pPrInner, runs string) string {
	if attrs != "" {
		attrs = " " + attrs
	}
	ppr := ""
	if attrs != "" || pPrInner != "" {
		ppr = fmt.Sprintf("<a:pPr%s>%s</a:pPr>", attrs, pPrInner)
	}
	return "<a:p>" + ppr + runs + "</a:p>"
}

// pptxTable 一枚图形框表格（每行一个 []string）。单元格段落按 ooxml.PptxAddressableParaSpans 的判据不进锚点体系。
func pptxTable(rows ...[]string) string {
	var b strings.Builder
	b.WriteString(`<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="9" name="表格"/>` +
		`<p:cNvGraphicFramePr/></p:nvGraphicFramePr><p:xfrm/>` +
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl><a:tblPr/>`)
	for _, row := range rows {
		b.WriteString("<a:tr>")
		for _, cell := range row {
			b.WriteString("<a:tc><a:txBody><a:bodyPr/><a:lstStyle/>" +
				pptxP("", "", pptxRun(cell, "")) + `</a:txBody></a:tc>`)
		}
		b.WriteString("</a:tr>")
	}
	b.WriteString(`</a:tbl></a:graphicData></a:graphic></p:graphicFrame>`)
	return b.String()
}

func pptxPicture(name string) string {
	return `<p:pic><p:nvPicPr><p:cNvPr id="7" name="` + name + `"><a:docPr descr="替代文字"/></p:cNvPr>` +
		`<p:cNvPicPr/></p:nvPicPr><p:blipFill><a:blip r:embed="rId3"/></p:blipFill><p:spPr/></p:pic>`
}

// pptxAlternate 一份 Choice/Fallback 对（同一句话给新旧程序各写一遍）。
func pptxAlternate(choice, fallback string) string {
	return `<mc:AlternateContent xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006">` +
		`<mc:Choice Requires="v"><p:sp><p:nvSpPr><p:cNvPr id="20" name="C"/><p:cNvSpPr/></p:nvSpPr>` +
		`<p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/>` + choice + `</p:txBody></p:sp></mc:Choice>` +
		`<mc:Fallback><p:sp><p:nvSpPr><p:cNvPr id="21" name="F"/><p:cNvSpPr/></p:nvSpPr>` +
		`<p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/>` + fallback + `</p:txBody></p:sp></mc:Fallback>` +
		`</mc:AlternateContent>`
}

func pptxBytes(files map[string]string) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for k, v := range files {
		out[k] = []byte(v)
	}
	return out
}

func writePptx(t *testing.T, parts ...pptxPart) string {
	t.Helper()
	return writePptxFull(t, false, parts...)
}

// writePptxFull 产出一个结构真实的 pptx：放映序由 sldIdLst 决定，与 part 名无关。
func writePptxFull(t *testing.T, withNotes bool, parts ...pptxPart) string {
	t.Helper()
	if len(parts) == 0 {
		parts = []pptxPart{{name: "slides/slide1.xml", spTree: pptxShape("title",
			pptxP("", "", pptxRun("标题", "")))}}
	}
	rels := strings.Builder{}
	ids := strings.Builder{}
	ct := strings.Builder{}
	for i := range parts {
		if parts[i].name == "" {
			parts[i].name = fmt.Sprintf("slides/slide%d.xml", i+1)
		}
	}
	ct.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>`)
	files := map[string]string{}
	for i, sp := range parts {
		fmt.Fprintf(&ids, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, i+1)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" `+
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="%s"/>`,
			i+1, sp.name)
		fmt.Fprintf(&ct, `<Override PartName="/ppt/%s" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`,
			sp.name)
		files["ppt/"+sp.name] = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<p:sld ` + pptxNS + `><p:cSld><p:spTree>` +
			`<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>` +
			sp.spTree + `</p:spTree></p:cSld></p:sld>`
	}
	ct.WriteString(`</Types>`)
	files["[Content_Types].xml"] = ct.String()
	files["_rels/.rels"] = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/>` +
		`</Relationships>`
	files["ppt/presentation.xml"] = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<p:presentation ` + pptxNS + `><p:sldIdLst>` + ids.String() + `</p:sldIdLst></p:presentation>`
	files["ppt/_rels/presentation.xml.rels"] = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		rels.String() + `</Relationships>`
	files["docProps/core.xml"] = `<coreProperties/>`
	if withNotes {
		// 只造存在性：备注页有自己的 part，读侧现在不取内容，但必须说出来。
		files["ppt/notesSlides/notesSlide1.xml"] = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<p:notes ` + pptxNS + `><p:cSld><p:spTree/>` +
			pptxShape("body", pptxP("", "", pptxRun("讲者备注：别念稿", ""))) + `</p:spTree></p:cSld></p:notes>`
	}
	order := []string{"[Content_Types].xml", "_rels/.rels", "docProps/core.xml",
		"ppt/presentation.xml", "ppt/_rels/presentation.xml.rels"}
	for _, sp := range parts {
		order = append(order, "ppt/"+sp.name)
	}
	if withNotes {
		order = append(order, "ppt/notesSlides/notesSlide1.xml")
	}
	path := filepath.Join(t.TempDir(), "deck.pptx")
	if err := ooxml.Build(path, order, pptxBytes(files)); err != nil {
		t.Fatal(err)
	}
	return path
}

var pptxAnchorRe = regexp.MustCompile(`<!--s:(\d+)\.p:(\d+)-->`)

func pptxRead(t *testing.T, path string, o spi.ReadOptions) *spi.ReadResult {
	t.Helper()
	res, err := NewPptxEngine().Read(path, o)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	return res
}

func hasWarning(res *spi.ReadResult, frag string) bool {
	for _, w := range res.Meta.Warnings {
		if strings.Contains(w, frag) {
			return true
		}
	}
	return false
}

// ── 读取 ───────────────────────────────────────────────────────────────────

func TestPptxReadUsesShowOrderNotPartNames(t *testing.T) {
	path := writePptx(t,
		pptxPart{name: "slides/slide7.xml", spTree: pptxShape("title", pptxP("", "", pptxRun("先放映", "")))},
		pptxPart{name: "slides/slide2.xml", spTree: pptxShape("title", pptxP("", "", pptxRun("后放映", "")))},
	)
	res := pptxRead(t, path, spi.ReadOptions{Anchors: true})
	first := strings.Index(res.Markdown, "先放映")
	second := strings.Index(res.Markdown, "后放映")
	if first < 0 || second < 0 || first > second {
		t.Errorf("放映序没排出来：%q", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "<!--s:1.p:1-->### 先放映") {
		t.Errorf("第 1 张的锚点应指向 s:1.p:1：%q", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "<!--s:2.p:1-->### 后放映") {
		t.Errorf("第 2 张的锚点应是 s:2.p:1（张号跟放映序，不跟 part 名）：%q", res.Markdown)
	}
	if res.Meta.Slides != 2 {
		t.Errorf("Slides=%d", res.Meta.Slides)
	}
}

func TestPptxReadStructureMarksTitlesBulletsAndBold(t *testing.T) {
	path := writePptx(t, pptxPart{spTree:
		pptxShape("title", pptxP("", "", pptxRun("页面标题", ""))) +
			pptxShape("body",
				pptxP(`lvl="0"`, "", pptxRun("第一 item", ""))+
					pptxP(`lvl="1"`, "", pptxRun("第二 item", `b="1"`))+
					pptxP("", "<a:buNone/>", pptxRun("没有符号的正文", ""))+
					pptxP("", `<a:buAutoNum type="arabicPeriod"/>`, pptxRun("编号一", ""))+
					pptxP("", `<a:buAutoNum type="arabicPeriod"/>`, pptxRun("编号二", ""))) +
			pptxShape("ftr", pptxP("", "", pptxRun("2026-09-29", ""))) +
			pptxShape("", pptxP("", "", pptxRun("普通文本框", `i="1"`))),
	})
	md := pptxRead(t, path, spi.ReadOptions{}).Markdown
	for _, want := range []string{
		"### 页面标题",
		"- 第一 item",
		"  - **第二 item**", // 层级缩进 + 粗体记号
		"没有符号的正文",
		"1. 编号一",
		"2. 编号二",
		"2026-09-29",
		"*普通文本框*",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("缺少 %q：\n%s", want, md)
		}
	}
	if strings.Contains(md, "- 2026-09-29") || strings.Contains(md, "- 没有符号的正文") {
		t.Errorf("页脚与 buNone 段落不该挂列表符号：\n%s", md)
	}
	if strings.Contains(md, "### 第一 item") {
		t.Errorf("正文段落不该被认成标题：\n%s", md)
	}
	// 同一枚列表内部必须连着写：项与项之间空一行会被 Markdown 认成两条列表，
	// 编号从 1 重新开始，用户看到的序号与 PowerPoint 里的对不上。
	if strings.Contains(md, "第一 item\n\n") || strings.Contains(md, "编号一\n\n") {
		t.Errorf("列表项之间被插了空行：\n%q", md)
	}
	if !strings.Contains(md, "1. 编号一\n2. 编号二\n") {
		t.Errorf("编号列表没连着输出：\n%q", md)
	}
}

func TestPptxAnchorInvariantAndGapless(t *testing.T) {
	path := writePptx(t, pptxPart{spTree:
		pptxShape("title", pptxP("", "", pptxRun("标题", ""))) +
			pptxTable([]string{"甲", "乙"}, []string{"丙", "丁"}) +
			pptxShape("body", pptxP("", "", pptxRun("表格之后的段落", ""))),
	})
	res := pptxRead(t, path, spi.ReadOptions{Anchors: true})
	got := pptxAnchorRe.FindAllStringSubmatch(res.Markdown, -1)
	if len(got) != 2 {
		t.Fatalf("锚点应为 2 枚（表格单元格不进体系），实得 %d：%s", len(got), res.Markdown)
	}
	if got[0][1] != "1" || got[0][2] != "1" || got[1][1] != "1" || got[1][2] != "2" {
		t.Errorf("段落号必须连续且跳过表格：%v", got)
	}
	if !strings.Contains(res.Markdown, "| 甲 | 乙 |") || !strings.Contains(res.Markdown, "| 丙 | 丁 |") {
		t.Errorf("表格文字没按网格落出：%s", res.Markdown)
	}
	if !hasWarning(res, "表格文字") {
		t.Errorf("缺了「表格文字不在锚点体系」的 warning：%v", res.Meta.Warnings)
	}
	for _, w := range res.Meta.Warnings {
		if strings.Contains(w, "不一致") {
			t.Errorf("两套枚举不该报不一致：%v", res.Meta.Warnings)
		}
	}
}

func TestPptxFallbackParagraphsNotDoubleCounted(t *testing.T) {
	path := writePptx(t, pptxPart{spTree:
		pptxShape("title", pptxP("", "", pptxRun("标题", ""))) +
			pptxAlternate(pptxP("", "", pptxRun("放映时可见", "")), pptxP("", "", pptxRun("放映时可见", ""))) +
			pptxShape("body", pptxP("", "", pptxRun("末段", ""))),
	})
	res := pptxRead(t, path, spi.ReadOptions{Anchors: true})
	got := pptxAnchorRe.FindAllStringSubmatch(res.Markdown, -1)
	if len(got) != 3 {
		t.Fatalf("应为 3 枚锚点（Fallback 里那份不领号），实得 %d：%s", len(got), res.Markdown)
	}
	if strings.Count(res.Markdown, "放映时可见") != 1 {
		t.Errorf("Fallback 的副本被输出了：%s", res.Markdown)
	}
	if got[2][2] != "3" {
		t.Errorf("Fallback 之后的段落号被它占掉了：%v", got)
	}
}

func TestPptxEmptyParagraphKeepsAnchor(t *testing.T) {
	path := writePptx(t, pptxPart{spTree:
		pptxShape("body", pptxP("", "", pptxRun("前", ""))+pptxP("", "", "")+pptxP("", "", pptxRun("后", ""))),
	})
	res := pptxRead(t, path, spi.ReadOptions{Anchors: true})
	if !strings.Contains(res.Markdown, "<!--s:1.p:3-->") {
		t.Errorf("空段落必须占号，否则 p:3 指到别处：%s", res.Markdown)
	}
	// 空段落没有文字，改写它只能跳过：静默插进去会让「新文本落在第一个 run」无处可落。
	rep, err := NewPptxEngine().Patch(path, []spi.Edit{{Anchor: "s:1.p:2", NewText: "塞进去"}})
	if err != nil {
		t.Fatalf("跳过不该报错：%v", err)
	}
	if len(rep.Applied) != 0 || len(rep.Skipped) != 1 || !strings.Contains(rep.Skipped[0].Reason, "没有文字") {
		t.Errorf("应跳过并说明原因：%+v", rep)
	}
}

func TestPptxPictureOnlySlideSaysOCRNotDone(t *testing.T) {
	path := writePptx(t,
		pptxPart{spTree: pptxPicture("封面图")},
		pptxPart{name: "slides/slide2.xml", spTree: pptxShape("body", pptxP("", "", pptxRun("有字", "")))},
	)
	res := pptxRead(t, path, spi.ReadOptions{})
	if !hasWarning(res, "只有图片/图表") {
		t.Errorf("纯图片页必须说明没有文字层：%v", res.Meta.Warnings)
	}
	if hasWarning(res, "不一致") {
		t.Errorf("pic 里没有可寻址段落，不该报枚举不一致：%v", res.Meta.Warnings)
	}
}

func TestPptxMaxBlocksTruncatesWithoutBreakingNumbering(t *testing.T) {
	path := writePptx(t,
		pptxPart{spTree: pptxShape("body",
			pptxP("", "", pptxRun("一", ""))+pptxP("", "", pptxRun("二", ""))+pptxP("", "", pptxRun("三", "")))},
		pptxPart{name: "slides/slide2.xml", spTree: pptxShape("body", pptxP("", "", pptxRun("第二张的段落", "")))},
	)
	res := pptxRead(t, path, spi.ReadOptions{MaxBlocks: 2, Anchors: true})
	if strings.Contains(res.Markdown, "三") || strings.Contains(res.Markdown, "第二张的段落") {
		t.Errorf("上限之后的内容还在输出：%s", res.Markdown)
	}
	if !hasWarning(res, "max_blocks=2") {
		t.Errorf("截断必须留痕：%v", res.Meta.Warnings)
	}
	// 关键一条：截断只关「输出」，不关「计号」。号一停，第二张的锚点会从 1 重来，
	// 而读取侧那条一致性 warning 恰好就是量这个的。
	for _, w := range res.Meta.Warnings {
		if strings.Contains(w, "不一致") {
			t.Errorf("截断不该被当成枚举不一致：%v", res.Meta.Warnings)
		}
	}
}

func TestPptxNotesSlideWarnsNotMerged(t *testing.T) {
	body := pptxPart{spTree: pptxShape("body", pptxP("", "", pptxRun("正文", "")))}
	withNotes := writePptxFull(t, true, body)
	res := pptxRead(t, withNotes, spi.ReadOptions{})
	if !hasWarning(res, "演讲者备注") {
		t.Errorf("包里真有备注页时必须说明它没并入：%v", res.Meta.Warnings)
	}
	if strings.Contains(res.Markdown, "别念稿") {
		t.Errorf("备注内容不该出现在幻灯片视图里：%s", res.Markdown)
	}
	if res.Meta.Blocks != 1 {
		t.Errorf("备注页的段落不该进 Blocks 计数：%d", res.Meta.Blocks)
	}
	quiet := pptxRead(t, writePptxFull(t, false, body), spi.ReadOptions{})
	for _, w := range quiet.Meta.Warnings {
		if strings.Contains(w, "演讲者备注") {
			t.Error("没有备注页时不该报这条")
		}
	}
}

func TestPptxReadRejectsNonPptx(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fake.pptx")
	if err := os.WriteFile(path, []byte("这不是 zip，是老 .ppt 二进制"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewPptxEngine().Read(path, spi.ReadOptions{}); err == nil {
		t.Fatal("非 zip 内容必须报错，不能返回空 Markdown")
	}
}

func TestPptxReadNeedsShowOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "noorder.pptx")
	files := map[string]string{
		"[Content_Types].xml": `<Types/>`,
		"ppt/slideLayouts/slideLayout1.xml": `<p:sld ` + pptxNS + `><p:cSld><p:spTree/>` +
			pptxShape("title", pptxP("", "", pptxRun("有内容没放映序", ""))) + `</p:spTree></p:cSld></p:sld>`,
	}
	if err := ooxml.Build(path, []string{"[Content_Types].xml", "ppt/slideLayouts/slideLayout1.xml"}, pptxBytes(files)); err != nil {
		t.Fatal(err)
	}
	_, err := NewPptxEngine().Read(path, spi.ReadOptions{})
	if err == nil || !strings.Contains(err.Error(), "排不出放映顺序") {
		t.Fatalf("缺 presentation.xml 时应说明排不出放映序，实得 %v", err)
	}
}

// ── 定点改写 ───────────────────────────────────────────────────────────────

func TestPptxPatchParagraphKeepsOtherBytes(t *testing.T) {
	path := writePptx(t,
		pptxPart{name: "slides/slide1.xml", spTree:
			pptxShape("title", pptxP("", "", pptxRun("旧标题", ""))) +
				pptxShape("body", pptxP("", "", pptxRun("留着不动", "")))},
		pptxPart{name: "slides/slide2.xml", spTree:
			pptxShape("body", pptxP("", "", pptxRun("另一张", "")))},
	)
	before := readAllParts(t, path)
	rep, err := NewPptxEngine().Patch(path, []spi.Edit{{Anchor: "s:1.p:1", OldText: "旧标题", NewText: "新标题"}})
	if err != nil {
		t.Fatalf("改写失败：%v", err)
	}
	if len(rep.Applied) != 1 {
		t.Fatalf("Applied=%v", rep.Applied)
	}
	after := readAllParts(t, path)
	if !strings.Contains(after["ppt/slides/slide1.xml"], "新标题") {
		t.Errorf("目标文字没落地：%s", after["ppt/slides/slide1.xml"])
	}
	for name, content := range after {
		if name == "ppt/slides/slide1.xml" {
			continue
		}
		if content != before[name] {
			t.Errorf("part %s 被顺手改写了\n改前：%s\n改后：%s", name, before[name], content)
		}
	}
	// 同段第二个 run 被清空、第一个 run 承接全部新文本：段级改写的定义。
	one := after["ppt/slides/slide1.xml"]
	if strings.Contains(one, "留着不动") == false {
		t.Errorf("没动的段落丢了：%s", one)
	}
	res := pptxRead(t, path, spi.ReadOptions{Anchors: true})
	if !strings.Contains(res.Markdown, "### 新标题") {
		t.Errorf("改完读回来还是旧形状：%s", res.Markdown)
	}
}

func TestPptxPatchRunLevelKeepsBold(t *testing.T) {
	path := writePptx(t, pptxPart{spTree: pptxShape("body",
		pptxP("", "", pptxRun("普通", "")+pptxRun("加粗", `b="1"`)+pptxRun("尾巴", "")))})
	if _, err := NewPptxEngine().Patch(path, []spi.Edit{
		{Anchor: "s:1.p:1.r:1", OldText: "加粗", NewText: "仍然加粗"},
	}); err != nil {
		t.Fatal(err)
	}
	part := readPart(t, path, "ppt/slides/slide1.xml")
	if !strings.Contains(part, `b="1"/><a:t>仍然加粗`) {
		t.Errorf("run 级改写没保住粗体：%s", part)
	}
	if !strings.Contains(part, "<a:t>普通</a:t>") || !strings.Contains(part, "<a:t>尾巴</a:t>") {
		t.Errorf("run 级改写动了别的 run：%s", part)
	}
	res := pptxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "普通**仍然加粗**尾巴") {
		t.Errorf("读回来格式记号错位：%s", res.Markdown)
	}
}

func TestPptxPatchParagraphMergesRunsByDesign(t *testing.T) {
	path := writePptx(t, pptxPart{spTree: pptxShape("body",
		pptxP("", "", pptxRun("普通", "")+pptxRun("加粗", `b="1"`)))})
	if _, err := NewPptxEngine().Patch(path, []spi.Edit{{Anchor: "s:1.p:1", NewText: "整段换新"}}); err != nil {
		t.Fatal(err)
	}
	part := readPart(t, path, "ppt/slides/slide1.xml")
	if strings.Contains(part, "<a:t></a:t>") == false && strings.Contains(part, "<a:t/>") == false {
		t.Errorf("段级改写应把其余 run 清空（合并文本到首 run），实得：%s", part)
	}
	md := pptxRead(t, path, spi.ReadOptions{}).Markdown
	if strings.Contains(md, "**") {
		t.Errorf("段级改写后段内格式没了，这是段级的定义：\n%s", md)
	}
}

func TestPptxPatchStaleAnchorRefusesAndLeavesFileAlone(t *testing.T) {
	path := writePptx(t, pptxPart{spTree: pptxShape("title", pptxP("", "", pptxRun("现在的标题", "")))})
	stamp := freezeMtime(t, path)
	_, err := NewPptxEngine().Patch(path, []spi.Edit{{Anchor: "s:1.p:1", OldText: "别的文稿", NewText: "x"}})
	if !errors.Is(err, spi.ErrAnchorStale) {
		t.Fatalf("文字不符必须报过期，实得 %v", err)
	}
	assertMtime(t, path, stamp)
}

func TestPptxPatchBadAnchorsSkipNotWrongTarget(t *testing.T) {
	path := writePptx(t,
		pptxPart{name: "slides/slide1.xml", spTree: pptxShape("title", pptxP("", "", pptxRun("第一张", "")))},
		pptxPart{name: "slides/slide2.xml", spTree: pptxShape("body", pptxP("", "", pptxRun("第二张", "")))},
	)
	stamp := freezeMtime(t, path)
	edits := []spi.Edit{
		{Anchor: "s:1", NewText: "只给张号"},                 // 不指段落：必须拒，不能默认 p:1
		{Anchor: "p:1", NewText: "docx 写法"},                 // 别的族的记法
		{Anchor: "s:0.p:1", NewText: "零号张"},                // 张号从 1 起
		{Anchor: "s:1.p:0", NewText: "零号段"},                // 段号从 1 起
		{Anchor: "s:9.p:1", NewText: "没有这张"},               // 越界
		{Anchor: "s:2.p:9", NewText: "没有这段"},               // 越界
		{Anchor: "s:2.p:1.r:7", NewText: "没有这个 run"},       // 越界，绝不回落 run 0
		{Anchor: "s:1.p:1.r:-1", NewText: "负 run"},          // 非法
		{Anchor: "<!--s:1.p:1-->", OldText: "不符", NewText: "y"}, // 带注释壳但文字不符 ⇒ 过期
	}
	var want []string
	for _, ed := range edits[:len(edits)-1] {
		want = append(want, ed.Anchor)
	}
	rep, err := NewPptxEngine().Patch(path, edits[:len(edits)-1])
	if err != nil {
		t.Fatalf("畸形与越界锚点应逐条跳过，实得错误 %v", err)
	}
	if len(rep.Applied) != 0 {
		t.Errorf("一条都不该落地：%v", rep.Applied)
	}
	if len(rep.Skipped) != len(want) {
		t.Fatalf("跳过条数=%d，期望 %d：%+v", len(rep.Skipped), len(want), rep.Skipped)
	}
	for i, s := range rep.Skipped {
		if s.Anchor != want[i] {
			t.Errorf("第 %d 条跳过记录错位：%+v", i, s)
		}
		if s.Reason == "" {
			t.Errorf("跳过必须给原因：%+v", s)
		}
	}
	assertMtime(t, path, stamp)
	if _, err := NewPptxEngine().Patch(path, edits[len(edits)-1:]); !errors.Is(err, spi.ErrAnchorStale) {
		t.Errorf("注释壳要先剥掉再比对锚点，实得 %v", err)
	}
}

func TestPptxPatchRepeatedAnchorOnlyAppliesOnce(t *testing.T) {
	path := writePptx(t, pptxPart{spTree: pptxShape("title", pptxP("", "", pptxRun("原文", "")))})
	rep, err := NewPptxEngine().Patch(path, []spi.Edit{
		{Anchor: "s:1.p:1", NewText: "第一次"},
		{Anchor: "s:1.p:1", NewText: "第二次"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 1 || len(rep.Skipped) != 1 {
		t.Fatalf("重复锚点必须只落地一条：applied=%v skipped=%v", rep.Applied, rep.Skipped)
	}
	if md := pptxRead(t, path, spi.ReadOptions{}).Markdown; !strings.Contains(md, "第一次") {
		t.Errorf("落地的应是第一条：%s", md)
	}
}

func TestPptxPatchShowOrderDecidesTarget(t *testing.T) {
	path := writePptx(t,
		pptxPart{name: "slides/slide7.xml", spTree: pptxShape("title", pptxP("", "", pptxRun("先放映", "")))},
		pptxPart{name: "slides/slide2.xml", spTree: pptxShape("title", pptxP("", "", pptxRun("后放映", "")))},
	)
	if _, err := NewPptxEngine().Patch(path, []spi.Edit{{Anchor: "s:2.p:1", NewText: "改成第二张"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readPart(t, path, "ppt/slides/slide2.xml"), "改成第二张") == false {
		t.Errorf("s:2 应打在放映序第二张（part 名是 slide2.xml 只是巧合）")
	}
	if strings.Contains(readPart(t, path, "ppt/slides/slide7.xml"), "改成第二张") {
		t.Errorf("s:2 打到了放映序第一张：%s", readPart(t, path, "ppt/slides/slide7.xml"))
	}
}

func TestPptxPatchNothingAppliedLeavesFileAlone(t *testing.T) {
	path := writePptx(t, pptxPart{spTree: pptxShape("title", pptxP("", "", pptxRun("只有这一段", "")))})
	stamp := freezeMtime(t, path)
	before := readAllParts(t, path)
	rep, err := NewPptxEngine().Patch(path, []spi.Edit{{Anchor: "s:5.p:1", NewText: "不存在的张"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 0 {
		t.Fatalf("不该有落地：%v", rep.Applied)
	}
	assertMtime(t, path, stamp)
	for name, content := range readAllParts(t, path) {
		if content != before[name] {
			t.Errorf("part %s 内容变了", name)
		}
	}
}

func TestPptxPatchNeedsEdits(t *testing.T) {
	path := writePptx(t)
	if _, err := NewPptxEngine().Patch(path, nil); err == nil {
		t.Fatal("空改写清单应报错")
	}
}

func TestPptxWriteIsExplicitlyUnsupported(t *testing.T) {
	e := NewPptxEngine()
	if e.Supports(spi.CapWrite, spi.ExtPptx) {
		t.Fatal("能力表说支持，但 Write 说不支持：两者必须同源")
	}
	err := e.Write("# hi", filepath.Join(t.TempDir(), "out.pptx"), spi.WriteOptions{})
	if !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Fatalf("应返回 ErrUnsupportedCap，实得 %v", err)
	}
	if !strings.Contains(err.Error(), "pptx") {
		t.Errorf("错误里应带上格式名：%v", err)
	}
}

func TestPptxPatchEscapesAndPreservesWhitespace(t *testing.T) {
	path := writePptx(t, pptxPart{spTree: pptxShape("body", pptxP("", "", pptxRun("旧的", "")))})
	if _, err := NewPptxEngine().Patch(path, []spi.Edit{
		{Anchor: "s:1.p:1", NewText: " A & B <tag> "},
	}); err != nil {
		t.Fatal(err)
	}
	part := readPart(t, path, "ppt/slides/slide1.xml")
	if !strings.Contains(part, `xml:space="preserve"`) {
		t.Errorf("首尾空白必须保住，否则 PowerPoint 把它吃掉：%s", part)
	}
	if !strings.Contains(part, " A &amp; B &lt;tag&gt; ") {
		t.Errorf("特殊字符必须转义：%s", part)
	}
	if strings.Contains(part, "<a:t> A ") {
		t.Errorf("写了未转义文本：%s", part)
	}
	md := pptxRead(t, path, spi.ReadOptions{}).Markdown
	if !strings.Contains(md, " A & B <tag> ") {
		t.Errorf("读回来应与写入逐字相同（实体要还原）：%q", md)
	}
}

func TestPptxPatchGroupedShapesKeepAnchors(t *testing.T) {
	path := writePptx(t, pptxPart{spTree:
		`<p:grpSp><p:nvGrpSpPr><p:cNvPr id="5" name="组合"/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>` +
			pptxShape("body", pptxP("", "", pptxRun("组里第一段", ""))) +
			pptxShape("body", pptxP("", "", pptxRun("组里第二段", ""))) +
			`</p:grpSp>` +
			pptxShape("body", pptxP("", "", pptxRun("组外那段", ""))),
	})
	res := pptxRead(t, path, spi.ReadOptions{Anchors: true})
	if !strings.Contains(res.Markdown, "<!--s:1.p:3-->") {
		t.Errorf("组合形状里的段落必须各领一号：%s", res.Markdown)
	}
	if _, err := NewPptxEngine().Patch(path, []spi.Edit{{Anchor: "s:1.p:3", NewText: "组外那段改好了"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pptxRead(t, path, spi.ReadOptions{}).Markdown, "组外那段改好了") {
		t.Errorf("锚点打偏了")
	}
}

// ── 时间戳夹具（「没落地就不碰原件」只能用修改时间来量）─────────────────────

// freezeMtime 把文件修改时间拨到一小时前并返回那个值。
//
// 整包重压可以产出与原件逐字节相同的文件（deflate 是确定的），所以字节比对量不出
// 「一条都没落地」这条承诺；它真正要防的是可观察的副作用——用户没让改，文件的最后修改时间却变了。
func freezeMtime(t *testing.T, path string) time.Time {
	t.Helper()
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return old
}

func assertMtime(t *testing.T, path string, want time.Time) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(want) {
		t.Errorf("原件被重写过了（修改时间 %v → %v）：一条都没落地时不该碰用户文件", want, st.ModTime())
	}
}
