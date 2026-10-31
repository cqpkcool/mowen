package impl

// word_apply_template 的围栏：模板命名样式是空壳、真实观感写在段落直接格式上时，
// 套用之后目标文档的样式必须长出真实观感（而不是照着空壳复刻），且正文段落（不带任何手工直接格式）
// 顺着 Normal 也变成模板正文的样子。

import (
	"strings"
	"testing"
)

// tmplDirectBody 一份「空壳命名样式 + 段落直接格式」的模板：Normal 只有对齐与字号，
// heading 1 只有 Courier New 12pt（都不带真实观感），正文与标题的真实观感写在段落直接格式上。
const tmplDirectStyles = `<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:eastAsia="宋体"/></w:rPr></w:rPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="a"><w:name w:val="Normal"/><w:pPr><w:jc w:val="both"/></w:pPr><w:rPr><w:sz w:val="21"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="1"><w:name w:val="heading 1"/><w:basedOn w:val="a"/><w:next w:val="a"/><w:rPr><w:rFonts w:ascii="Courier New" w:hAnsi="Courier New"/><w:sz w:val="24"/></w:rPr></w:style>`

const tmplDirectBody = `<w:p><w:pPr><w:pStyle w:val="a"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="宋体"/><w:sz w:val="18"/></w:rPr><w:t>正文一</w:t></w:r></w:p>` +
	// 后两段带首行缩进 2 字符 + 1.5 倍行距，正文组里占多数，会被并回 Normal。
	`<w:p><w:pPr><w:pStyle w:val="a"/><w:ind w:firstLineChars="200"/><w:spacing w:line="360" w:lineRule="auto"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="宋体"/><w:sz w:val="18"/></w:rPr><w:t>正文二</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:pStyle w:val="a"/><w:ind w:firstLineChars="200"/><w:spacing w:line="360" w:lineRule="auto"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="宋体"/><w:sz w:val="18"/></w:rPr><w:t>正文三</w:t></w:r></w:p>` +
	// heading 1 真实观感：黑体 16pt（壳里只有 Courier New 12pt）。
	`<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="黑体"/><w:sz w:val="32"/></w:rPr><w:t>标题一</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="黑体"/><w:sz w:val="32"/></w:rPr><w:t>标题二</w:t></w:r></w:p>` +
	`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr>`

// tgtWrong 一份「生成错了」的目标：Normal 空壳、heading 1 被模型即兴写成加粗 18pt，
// 正文段落不带任何样式（像 doc_write 产出的纯文本段）。
const tgtWrongStyles = `<w:style w:type="paragraph" w:default="1" w:styleId="a"><w:name w:val="Normal"/></w:style>` +
	`<w:style w:type="paragraph" w:styleId="1"><w:name w:val="heading 1"/><w:basedOn w:val="a"/><w:next w:val="a"/><w:rPr><w:b/><w:sz w:val="36"/></w:rPr></w:style>`

const tgtWrongBody = `<w:p><w:r><w:t>生成的正文</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:t>生成的标题</w:t></w:r></w:p>` +
	`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr>`

// TestApplyTemplateFillsShellStyles 空壳样式套用后必须长出真实观感，且正文段顺着 Normal 也对上。
func TestApplyTemplateFillsShellStyles(t *testing.T) {
	tmpl := docxWith(t, tmplDirectBody, tmplDirectStyles)
	tgt := docxWith(t, tgtWrongBody, tgtWrongStyles)

	rep, err := NewDocxEngine().ApplyTemplate(tgt, tmpl)
	if err != nil {
		t.Fatalf("ApplyTemplate 失败：%v", err)
	}
	if len(rep.Applied) == 0 {
		t.Fatalf("ApplyTemplate 一条都没落地：%v", rep)
	}

	styles := partOf(t, tgt, "word/styles.xml")

	// 正文组（Normal=a）必须并回：宋体、9pt(sz=18)、首行缩进 2 字符、1.5 倍行距。
	// 这些在模板里只写在段落直接格式上，套用前目标 Normal 一个都没有。
	if !strings.Contains(styles, `w:styleId="a"`) {
		t.Fatalf("目标里没有 Normal 样式")
	}
	mustHave(t, styles, "Normal 样式没长出宋体", `宋体`)
	mustHave(t, styles, "Normal 样式没长出 9pt 字号", `w:sz w:val="18"`)
	mustHave(t, styles, "Normal 样式没长出首行缩进 2 字符", `firstLineChars="200"`)
	mustHave(t, styles, "Normal 样式没长出 1.5 倍行距", `w:line="360"`)

	// heading 1 必须被实测众数并过：黑体 16pt（壳里只有 Courier New 12pt）。
	mustHave(t, styles, "heading 1 没长出黑体", `黑体`)
	mustHave(t, styles, "heading 1 没长出 16pt 字号", `w:sz w:val="32"`)
}

// TestApplyTemplateBypassesStaleSnapshot 套用直接读模板文件，不依赖任何缓存的快照，
// 所以即使目标原本是「空壳快照生成出来的」也能纠正——这条专钉「重新上传模板才算」的误解。
func TestApplyTemplateBypassesStaleSnapshot(t *testing.T) {
	tmpl := docxWith(t, tmplDirectBody, tmplDirectStyles)
	tgt := docxWith(t, tgtWrongBody, tgtWrongStyles)

	// 即便目标的 heading 1 原本是 等线/Calibri 这种与模板毫无关系的样式，
	// 套用后也必须变成模板实测的 黑体 16pt。
	if _, err := NewDocxEngine().ApplyTemplate(tgt, tmpl); err != nil {
		t.Fatalf("ApplyTemplate 失败：%v", err)
	}
	styles := partOf(t, tgt, "word/styles.xml")
	mustHave(t, styles, "套用后 heading 1 仍是错的样子", `黑体`)
}

func mustHave(t *testing.T, hay, what, needle string) {
	t.Helper()
	if !strings.Contains(hay, needle) {
		t.Errorf("%s（期望在 styles.xml 里出现 %q）", what, needle)
	}
}
