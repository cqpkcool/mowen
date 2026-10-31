package impl

// doc_write 的 title 参数必须是「真写进了属性」，而不是接口上一句可省略的说明。
//
// 这一条原来是空转的：工具把 args.Str("title") 交给 WriteOptions.Title，写入侧接过去就丢掉，
// 包里根本没有 docProps/core.xml——用户按说明传了标题，Word 的「文件 ▸ 信息」里却是空的，
// 而两头都不报错（参数合法、文件合法）。更麻烦的是它坏得很安静：没有任何一处读数会因为它而变。
//
// 属性部件有三个出口，少一个都是死文件，所以判据必须三处一起问：
//   - 部件本体 docProps/core.xml；
//   - [Content_Types].xml 里的 Override（有部件没登记，Word 报「文件已损坏」）；
//   - _rels/.rels 里那条 core-properties 关系（登记了没部件，报的是引用不存在）。
// 反过来「没传标题」也必须三处都不写：留一枚空部件比不留更难查。

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// docPropsPart 属性部件在包里的名字，以及它在另外两处登记处的定位串。
//
// 三处各用一条自己的字面量，而不是共用一句 "docProps"：判据量的正是「三处是否同批出现」，
// 共用一句的话漏登记一处照样能靠另一处的命中变绿。
const (
	docPropsPart        = "docProps/core.xml"
	docPropsOverrideKey = `<Override PartName="/docProps/core.xml"`
	docPropsRelKey      = `relationships/metadata/core-properties`
)

// docPropsMD 一段够产出正文的 Markdown；标题走参数，不走正文。
const docPropsMD = "# 一级\n\n正文一句。\n"

// docPropsWrite 用生产路径（doc_write 工具）落一份文件，title 传空串表示「调用方没给」。
func docPropsWrite(t *testing.T, title string) string {
	t.Helper()
	dir := t.TempDir()
	args := jsonx.NewObject().Put("path", "out.docx").Put("markdown", docPropsMD)
	if title != "" {
		args.Put("title", title)
	}
	runTool(t, NewDocWriteTool(), args, services.Of(dir))
	abs := filepath.Join(dir, "out.docx")
	// 正对照：属性这一族改动最坏的后果是把文件写坏，所以每用例先确认读侧照样认它。
	if _, err := docproc.Default().Read(abs, dpi.ReadOptions{}); err != nil {
		t.Fatalf("产出的文件读侧不认（title=%q）：%v", title, err)
	}
	return abs
}

// docPropsPartOf 取包里某个部件的文本；部件清单里没有时返回 ok=false（而不是空串，
// 空串会被 strings.Contains 的 ""  needle 骗过去）。
func docPropsPartOf(t *testing.T, abs, part string) (string, bool) {
	t.Helper()
	a, err := ooxml.Open(abs)
	if err != nil {
		t.Fatalf("包重不开：%v", err)
	}
	raw, ok := a.Data(part)
	if !ok {
		return "", false
	}
	return string(raw), true
}

func TestDocWriteTitleLandsInAllThreePlaces(t *testing.T) {
	abs := docPropsWrite(t, "季度总结")
	title := "季度总结"

	core, ok := docPropsPartOf(t, abs, docPropsPart)
	if !ok {
		t.Fatalf("包里没有 %s：title 传进来就没人接", docPropsPart)
	}
	// 逐字对照标题本身，而不是只问「有没有 dc:title 这个标签」：
	// 只钉标签会放过「写进去的是别的字符串或空串」那一类。
	if !strings.Contains(core, `<dc:title>`+title+`</dc:title>`) {
		t.Errorf("属性里不是这个标题：%s", core)
	}

	cts, ok := docPropsPartOf(t, abs, "[Content_Types].xml")
	if !ok {
		t.Fatal("包里没有 [Content_Types].xml")
	}
	if !strings.Contains(cts, docPropsOverrideKey) {
		t.Errorf("部件写了却没在 [Content_Types] 登记，Word 会报文件已损坏：%s", cts)
	}
	if !strings.Contains(cts, `core-properties+xml`) {
		t.Errorf("登记了部件名但类型不对（不是 core-properties+xml）：%s", cts)
	}

	rels, ok := docPropsPartOf(t, abs, "_rels/.rels")
	if !ok {
		t.Fatal("包里没有 _rels/.rels")
	}
	if !strings.Contains(rels, docPropsRelKey) {
		t.Errorf("包级关系里没有 core-properties 那条：属性部件成了孤儿，Word 不会去读它：%s", rels)
	}
	if !strings.Contains(rels, `Target="docProps/core.xml"`) {
		t.Errorf("关系在但 Target 指错了地方：%s", rels)
	}
	// 正对照：主部件那条关系不能被顶掉——顶掉了整个包就没有正文了。
	if !strings.Contains(rels, `relationships/officeDocument`) {
		t.Errorf("_rels/.rels 里主部件关系没了：%s", rels)
	}
}

func TestDocWriteWithoutTitleWritesNoCoreProps(t *testing.T) {
	abs := docPropsWrite(t, "")

	if _, ok := docPropsPartOf(t, abs, docPropsPart); ok {
		t.Error("没传 title 却写了属性部件：要么是个空部件，要么是句假标题")
	}
	cts, _ := docPropsPartOf(t, abs, "[Content_Types].xml")
	if strings.Contains(cts, docPropsOverrideKey) {
		t.Error("[Content_Types] 登记了 core.xml 而包里没有该部件：Word 报引用不存在")
	}
	rels, _ := docPropsPartOf(t, abs, "_rels/.rels")
	if strings.Contains(rels, docPropsRelKey) {
		t.Error("_rels/.rels 里挂着 core-properties 关系而部件不存在：同样是坏引用")
	}
}

func TestDocWriteTitleIsEscapedAndStillOpens(t *testing.T) {
	// & < > 与引号都出现在真实标题里（「Q1 & Q2 <草稿>」），不转义发出去的是 XML 不合法的包。
	abs := docPropsWrite(t, `A & B <C> "D"`)

	core, ok := docPropsPartOf(t, abs, docPropsPart)
	if !ok {
		t.Fatal("带特殊字符的标题反而没写属性")
	}
	for _, want := range []string{"A &amp; B", "&lt;C&gt;"} {
		if !strings.Contains(core, want) {
			t.Errorf("标题里的特殊字符没转义（缺 %s）：%s", want, core)
		}
	}
	if strings.Contains(core, `<dc:title>A & B`) {
		t.Errorf("标题原样插进了 XML：这个包在 Word 里是打不开的：%s", core)
	}
	// 上面 docPropsWrite 里的正对照已经跑过读侧；这里再问一次，针对的却是那枚带符号的标题：
	// 转义写坏了，读侧报的会是 XML 错而不是「没有标题」，两种后果得分开记。
	if _, err := docproc.Default().Read(abs, dpi.ReadOptions{}); err != nil {
		t.Errorf("转义后的文件读侧不认：%v", err)
	}
}

// TestDocWriteTitleSurvivesAFormatRewrite 后续排版工具改写同一个包时，属性必须跟着活下来。
//
// 这条不是顺手加的：word_format / doc_patch 走的是「打开整包→改几枚部件→整包存回」，
// 属性部件按理会原样带走；可哪天有人把存盘改成「按白名单重建部件」，
// 标题就会在用户什么都没干的时候消失，而写侧与读侧都不报错——属性没人读，正是最容易静默掉的一族。
//
// 正对照先证明**这一趟真的重写过**（加粗落进了 document.xml）：
// 没重写的话「标题还在」是假绿，量的是 doc_write 自己那份产物。
func TestDocWriteTitleSurvivesAFormatRewrite(t *testing.T) {
	dir := t.TempDir()
	runTool(t, NewDocWriteTool(), jsonx.NewObject().
		Put("path", "out.docx").
		Put("markdown", docPropsMD).
		Put("title", "季度总结"), services.Of(dir))
	abs := filepath.Join(dir, "out.docx")

	runTool(t, NewWordFormatTool(), jsonx.NewObject().
		Put("path", "out.docx").
		Put("chars", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:0").Put("char",
				jsonx.NewObject().Put("bold", true)),
		})), services.Of(dir))

	doc, ok := docPropsPartOf(t, abs, ooxml.PartDocument)
	if !ok {
		t.Fatal("改写之后连正文部件都没了")
	}
	if !strings.Contains(doc, "<w:b/>") {
		t.Fatalf("正对照失败：这一趟 word_format 没真的重写 document.xml，下面的「标题还在」不算证据")
	}
	core, ok := docPropsPartOf(t, abs, docPropsPart)
	if !ok {
		t.Fatalf("word_format 改写之后 %s 不见了：属性被重建成了一份白名单", docPropsPart)
	}
	if !strings.Contains(core, `<dc:title>季度总结</dc:title>`) {
		t.Errorf("改写之后标题不是原来那句：%s", core)
	}
	// 三处登记也要跟着活下来：部件留下了但登记被重写掉，Word 读到的是损坏的包。
	cts, _ := docPropsPartOf(t, abs, "[Content_Types].xml")
	if !strings.Contains(cts, docPropsOverrideKey) {
		t.Error("改写之后 [Content_Types] 里不再登记属性部件")
	}
	rels, _ := docPropsPartOf(t, abs, "_rels/.rels")
	if !strings.Contains(rels, docPropsRelKey) {
		t.Error("改写之后包级关系里不再挂着 core-properties 那条")
	}
}
