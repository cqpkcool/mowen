package impl

// doc_write 的目录出口：Markdown 里单独一行 [TOC] 必须落成一枚 Word 真目录域。
//
// 这件事的因果是「画布的产出里没有目录」：word-doc 那条画布按要求出文档，首页之后该有目录，
// 而写入侧原来只认 Markdown 的六种块——模型写什么都会被当成段落，目录要么没有、
// 要么是一段我们替 Word 猜出来的假条目（页码尤其：本仓不排版面，猜出来的页码是错字）。
//
// 判据分两层，缺一层都会放过一整类静默失效：
//   - 文件层：域的四个元素、顺序、dirty 标记与指令本体。少一个元素 Word 打开就报损坏，
//     少了 dirty 域永远停在缓存结果上（用户看到的「目录」就是那句提示，且不报错）。
//   - 读数层：拿**真读手**读这份**真产物**——指令文本不许当成正文（那是把 XML 印给用户看），
//     缓存结果必须当成正文（那是刷新前唯一看得见的一行）。
// 只在写入侧 grep 字符串的话，「读侧把 instrText 当文字」这一类完全测不到。

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	wspi "github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// tocMD 一份带目录记号的文档：记号单独成行，前后各有正文，够把「记号/正文」两种段落分开。
const tocMD = "# 标题甲\n\n[TOC]\n\n## 小节乙\n\n正文一句。\n"

// tocFieldParts 域的四个元素，按 Word 要求的先后顺序点名。
var tocFieldParts = []string{
	`<w:fldChar w:fldCharType="begin" w:dirty="true"/>`,
	`<w:instrText xml:space="preserve"> TOC \o "1-3" \h \z \u </w:instrText>`,
	`<w:fldChar w:fldCharType="separate"/>`,
	`<w:fldChar w:fldCharType="end"/>`,
}

// tocHintText 域刷新之前的可见那一行（与写入侧的 tocHint 同一句话，这里按字面钉住：
// 两边各写一遍才算「出口与内容对得上」，共用一个常量的话改坏一侧另一侧照样绿）。
const tocHintText = "（目录由 Word 生成：引用 ▸ 更新目录）"

// tocDocxWith 走生产工具落一份 docx，回绝对路径。
func tocDocxWith(t *testing.T, md string) string {
	t.Helper()
	// 本文件钉的是写入侧的产物（域的四个元素、dirty 标记、那句缓存结果），也就是**收尾之前**的
	// 那份文件；而收尾要拉本机 Word 把域刷成真目录，dirty 与那行提示都会被换掉。
	// 于是这一族把开关关掉：写入本身与「收尾的效果」各由一条用例钉（后者见 internal/wordfix）。
	t.Setenv("MOWEN_WORD_FINISH", "off")
	dir := t.TempDir()
	runTool(t, NewDocWriteTool(), jsonx.NewObject().
		Put("path", "out.docx").
		Put("markdown", md), services.Of(dir))
	abs := filepath.Join(dir, "out.docx")
	// 正对照：发域这件事最坏的后果是把文件写成 Word 不收的包。
	if _, err := docproc.Default().Read(abs, dpi.ReadOptions{}); err != nil {
		t.Fatalf("带目录记号的产物读侧不认：%v", err)
	}
	return abs
}

// tocDocPart 取正文部件字节（缺部件直接 Fatal：那种情况下后面的顺序断言会全部假绿）。
func tocDocPart(t *testing.T, abs string) string {
	t.Helper()
	a, err := ooxml.Open(abs)
	if err != nil {
		t.Fatalf("包重不开：%v", err)
	}
	raw, ok := a.Data(ooxml.PartDocument)
	if !ok {
		t.Fatalf("包里没有 %s", ooxml.PartDocument)
	}
	return string(raw)
}

func TestDocWriteTocMarkerEmitsOrderedField(t *testing.T) {
	doc := tocDocPart(t, tocDocxWith(t, tocMD))

	// 逐个点名 + 严格递增的下标：只问「四个都在」会放过顺序错乱的域
	// （begin/end 颠倒、或 separate 跑到指令前面，Word 都判损坏）。
	prev := -1
	for _, want := range tocFieldParts {
		at := strings.Index(doc, want)
		if at < 0 {
			t.Fatalf("域里缺这一段 %s：Word 打开这份文件要么报损坏、要么把这行当普通文字", want)
		}
		if at < prev {
			t.Fatalf("域的元素顺序错了：%s 落在前一段之后（Word 要求 begin→指令→separate→结果→end）", want)
		}
		prev = at
	}
	// 指令本体必须带首尾空格：贴着标签写会被 Word 的字段解析器粘连，
	// 而粘上的那条指令第一个词不再是 TOC（本仓读侧 isTOCInstr 也按第一个词判）。
	if strings.Contains(doc, `<w:instrText xml:space="preserve">TOC`) {
		t.Error("指令文本前面没有空格：Word 认不出这是一条域指令")
	}
	// 记号本身不许作为文字留下：留着就是预览与 Word 里各多出一行 "[TOC]"。
	if strings.Contains(doc, "[TOC]") {
		t.Errorf("目录记号当成正文写进了文件：%s", tailOf(doc, prev))
	}
	if !strings.Contains(doc, tocHintText) {
		t.Error("域的缓存结果没写：刷新之前那一行是空的，预览里等于没有目录")
	}
}

func TestDocWriteTocFieldReadsBackAsAField(t *testing.T) {
	abs := tocDocxWith(t, tocMD)

	lay, err := wordproc.Default().Measure(abs)
	if err != nil {
		t.Fatalf("真读手读不了真产物：%v", err)
	}
	var texts []string
	for _, p := range lay.Paras {
		texts = append(texts, p.Text)
	}
	joined := strings.Join(texts, "|")
	// 指令文本不许当成正文：那会把 \o "1-3" \h \z \u 印到预览里给用户看。
	if strings.Contains(joined, "\\o") || strings.Contains(joined, "TOC \\") {
		t.Errorf("域指令漏进了正文读数：%q", joined)
	}
	if strings.Contains(joined, "[TOC]") {
		t.Errorf("记号漏进了正文读数：%q", joined)
	}
	// 缓存结果必须当成正文，而且只出现一次（域的四个元素各带空 run，
	// 若读手把 fldChar 也当文字，这里会重复或夹进标签）。
	n := strings.Count(joined, tocHintText)
	if n != 1 {
		t.Errorf("缓存结果在读数里出现 %d 次（应为 1）：%q", n, joined)
	}
	if len(lay.Paras) != 4 {
		t.Fatalf("正对照失败：应有 标题甲 / 目录 / 小节乙 / 正文 四段，实得 %d：%q", len(lay.Paras), joined)
	}
}

func TestDocWriteTocMentionedInSentenceStaysText(t *testing.T) {
	// 句子里顺带提到这四个字符，不是要目录：整段等价才算记号。
	md := "本文件包含 [TOC] 记号，另有正文。\n"
	abs := tocDocxWith(t, md)

	doc := tocDocPart(t, abs)
	if strings.Contains(doc, `<w:fldChar`) {
		t.Error("句子里提到的记号被当成了目录请求：发出去了一枚用户没要的域")
	}
	// 提到就算提到：文字必须原样留着，不许因为含记号被整段吞掉。
	lay, err := wordproc.Default().Measure(abs)
	if err != nil {
		t.Fatalf("读数失败：%v", err)
	}
	if len(lay.Paras) != 1 {
		t.Fatalf("应有 1 段，实得 %d", len(lay.Paras))
	}
	if !strings.Contains(lay.Paras[0].Text, "[TOC] 记号") {
		t.Errorf("提到记号的那句话被改写或吞掉了：%q", lay.Paras[0].Text)
	}
}

func TestDocWriteWithoutMarkerHasNoField(t *testing.T) {
	doc := tocDocPart(t, tocDocxWith(t, "# 只有正文\n\n一句。\n"))
	if strings.Contains(doc, `<w:fldChar`) || strings.Contains(doc, `<w:instrText`) {
		t.Error("没人要目录，文件里却有一枚域：它会在 Word 打开时被整段替换掉用户写的内容")
	}
}

func TestDocWriteTocSurvivesAFormatRewrite(t *testing.T) {
	abs := tocDocxWith(t, tocMD)
	dir := filepath.Dir(abs)

	// 画布的真实走法就是「先出文档、再逐段刷样式」。目录住在正文里，
	// 改写整包时若按白名单重建部件，域会整枚消失——两头都不报错，用户只在 Word 里发现没了。
	runTool(t, NewWordFormatTool(), jsonx.NewObject().
		Put("path", "out.docx").
		Put("chars", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:0").Put("char",
				jsonx.NewObject().Put("bold", true)),
		})), services.Of(dir))

	doc := tocDocPart(t, abs)
	prev := -1
	for _, want := range tocFieldParts {
		at := strings.Index(doc, want)
		if at < 0 {
			t.Fatalf("word_format 改写之后域缺了这一段 %s", want)
		}
		if at < prev {
			t.Fatalf("改写之后域的元素顺序变了：%s", want)
		}
		prev = at
	}
	if !strings.Contains(doc, "<w:b/>") {
		t.Fatal("正对照失败：这一趟 word_format 没真的落格式，上面的「域还在」不算证据")
	}
}

// tailOf 出错时把命中位置附近的一小段打出来（别让人去猜是哪一段）。
func tailOf(doc string, at int) string {
	if at < 0 || at > len(doc) {
		return doc
	}
	from := at - 120
	if from < 0 {
		from = 0
	}
	return doc[from:]
}

// TestDocWriteEscapedMarkerStaysText 作者用反斜杠把记号转义了，要的就是这四个字符本身。
//
// 这条用例钉的是 isTocMarker 为什么按「段落源码」判而不是按解析出的内联判：
// 实测过，转义写法解析出来是一整段文字、普通写法却被拆成三枚节点——按内联判会把这两种认反，
// 而认反的后果是「明确不要目录的那一行发出去了一枚域，真要目录的那行却什么都没写」。
func TestDocWriteEscapedMarkerStaysText(t *testing.T) {
	bs := string([]byte{92}) // 反斜杠：用字节构造，免得转义在层层脚本里被吃掉。
	nl := string([]byte{10})
	md := bs + "[TOC" + bs + "]" + nl
	abs := tocDocxWith(t, md)

	if strings.Contains(tocDocPart(t, abs), `<w:fldChar`) {
		t.Error("转义过的记号被当成了目录请求：作者明说要的是字面文本")
	}
	lay, err := wordproc.Default().Measure(abs)
	if err != nil {
		t.Fatalf("读数失败：%v", err)
	}
	// 这里按实测的字面文本判：写入侧对内联转义是「原样保留反斜杠」的（读回来是 \[TOC\]），
	// 那是转义处理那一格的账、与本条要钉的「转义不许当成目录请求」无关，所以只认「TOC 这四个字母还在」。
	if len(lay.Paras) != 1 || !strings.Contains(lay.Paras[0].Text, "TOC") {
		t.Errorf("转义记号那句被吞了：段数或文字不对 %+v", lay.Paras)
	}
}

// TestDocWriteTocPreviewDrawsTheHint 预览里那一行必须是「等 Word 刷新」那句话，
// 而不是指令文本、也不是空的：域没有缓存结果时预览整行不留，用户以为目录没写进去。
func TestDocWriteTocPreviewDrawsTheHint(t *testing.T) {
	abs := tocDocxWith(t, tocMD)
	rendered, err := wordproc.Default().RenderHTML(abs, wspi.RenderOptions{})
	if err != nil {
		t.Fatalf("预览渲染失败：%v", err)
	}
	if !strings.Contains(rendered.HTML, tocHintText) {
		t.Errorf("预览里没有那句缓存结果：%s", rendered.HTML[:min(400, len(rendered.HTML))])
	}
	bs := string([]byte{92})
	for _, bad := range []string{"instrText", "fldChar", bs + "o", "[TOC]"} {
		if strings.Contains(rendered.HTML, bad) {
			t.Errorf("预览里漏出了域的内部结构（%s）：那是把 XML 印给用户看", bad)
		}
	}
}
