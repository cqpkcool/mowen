package impl

import (
	"archive/zip"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// anchorRe 抓读取侧吐出的所有段落锚点。
var anchorRe = regexp.MustCompile(`<!--p:(\d+)-->`)

// roundTripMD 一份覆盖标题 / 加粗 / 列表 / 表格 / 代码 / 引用 的 Markdown。
const roundTripMD = `# 一级标题

这是**加粗**和*斜体*混排的一段，末尾有个链接 [文档](https://example.com/a)。

> 一句引用

- 甲项
- 乙项

1. 第一
2. 第二

| 名称 | 数量 |
| --- | --- |
| 苹果 | 3 |
| 梨 | 5 |

` + "```" + `go
fmt.Println("a")
fmt.Println("b")
` + "```" + `

普通段落，里面有 <b>行内 HTML</b> 和 100 & 200 这样的符号。
`

func writeDocx(t *testing.T, md string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "out.docx")
	e := NewDocxEngine()
	if err := e.Write(md, path, spi.WriteOptions{}); err != nil {
		t.Fatalf("Write 失败：%v", err)
	}
	return path
}

// TestDocxWriteProducesValidPackage 产物必须是一个能被 archive/zip 打开、
// 且关键 part 齐备的包。判据不看「文件写出来了」而看「结构合法」，
// 因为结构缺一枚时 Write 照样成功，只有 Word（或我们的读取器）会拒绝。
func TestDocxWriteProducesValidPackage(t *testing.T) {
	path := writeDocx(t, roundTripMD)
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("产物不是合法 zip：%v", err)
	}
	defer zr.Close()
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	for _, want := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml",
		"word/styles.xml", "word/numbering.xml", "word/_rels/document.xml.rels"} {
		if !names[want] {
			t.Errorf("缺 part %s", want)
		}
	}
	if zr.File[0].Name != "[Content_Types].xml" {
		t.Errorf("首个 entry 应为 [Content_Types].xml，实际 %s（顺序错了有些读取器直接放弃）", zr.File[0].Name)
	}
}

// TestDocxAnchorInvariant 读取侧的核心不变量：
// 树遍历走过的段落数必须等于字节扫描到的 w:p 数，且锚点号严格 0..N-1 无缺无重。
//
// 这条一旦破了，p:N 就从某一处开始全体错位，而改写照样落盘、照样不报错。
func TestDocxAnchorInvariant(t *testing.T) {
	path := writeDocx(t, roundTripMD)
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatalf("Read 失败：%v", err)
	}
	for _, w := range res.Meta.Warnings {
		t.Errorf("读取带出了 warning：%s", w)
	}
	marks := anchorRe.FindAllStringSubmatch(res.Markdown, -1)
	if len(marks) == 0 {
		t.Fatalf("一个锚点都没有，Anchors 没生效")
	}
	if got := len(marks); got != res.Meta.Blocks {
		t.Logf("锚点 %d 枚 vs blocks %d（表格作为一块不逐格落锚，允许 blocks 更大）", got, res.Meta.Blocks)
	}
	seen := map[int]bool{}
	for i, m := range marks {
		var n int
		fmt.Sscanf(m[1], "%d", &n)
		if n != i {
			t.Fatalf("锚点不连续：第 %d 枚是 p:%d（错位意味着改写会打到隔壁段落）", i, n)
		}
		if seen[n] {
			t.Fatalf("锚点 p:%d 出现两次", n)
		}
		seen[n] = true
	}
}

// TestDocxReadStructure 读回来的 Markdown 形状：标题层级、列表、表格、代码块、强调。
func TestDocxReadStructure(t *testing.T) {
	path := writeDocx(t, roundTripMD)
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{})
	if err != nil {
		t.Fatalf("Read 失败：%v", err)
	}
	md := res.Markdown
	for _, want := range []string{
		"# 一级标题",
		"**加粗**",
		"*斜体*",
		"[文档](https://example.com/a)",
		"> 一句引用",
		"- 甲项",
		"1. 第一",
		"| 名称 | 数量 |",
		"| 苹果 | 3 |",
		"```\nfmt.Println(\"a\")\nfmt.Println(\"b\")\n```",
		"100 & 200",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("读回的 Markdown 里没有 %q\n实际：\n%s", want, md)
		}
	}
	// 多行代码必须并成**一枚**围栏：一段一围栏时这份代码在 Markdown 里被切成几截，
	// 而每截都能正常渲染，看不出任何异常——只有数围栏才会红。
	if n := strings.Count(md, "```"); n != 2 {
		t.Errorf("代码围栏出现 %d 次（期望 2，即一枚开一合）：\n%s", n, md)
	}
	// body 末尾的 w:sectPr 是整份文档的节属性、不是分节符，映射成 --- 会让每篇读出来的
	// Markdown 都凭空多一条尾部分隔线，再写回去就成了一条真分隔线。
	if strings.HasSuffix(strings.TrimSpace(md), "---") {
		t.Errorf("文末出现了不该有的分隔线：\n%s", md)
	}
	// 列表后必须有空行，否则下一块会被 Markdown 认成上一个列表项的延续内容。
	for _, pair := range [][2]string{{"- 乙项", "1. 第一"}, {"2. 第二", "| 名称"}, {"| 梨 | 5 |", "```"}} {
		if !strings.Contains(md, pair[0]+"\n\n"+pair[1]) && !strings.Contains(md, pair[0]+"\n\n<!--") {
			t.Errorf("%q 与 %q 之间缺空行（列表块后面不空行会吞掉下一块）：\n%s", pair[0], pair[1], md)
		}
	}
}

// TestDocxPatchParagraphKeepsOtherBytes 段级定点改写：除目标段落的文本区间外，
// document.xml 其余字节与所有别的 part 必须逐字节相同。这是「保版式」的实现级定义。
func TestDocxPatchParagraphKeepsOtherBytes(t *testing.T) {
	path := writeDocx(t, roundTripMD)
	before := readAllParts(t, path)

	res, err := NewDocxEngine().Read(path, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatal(err)
	}
	// 找到「普通段落」那一段的锚点号
	paraIdx := anchorOfFragment(res.Markdown, "普通段落")
	if paraIdx < 0 {
		t.Fatalf("没定位到目标段落，读回内容：\n%s", res.Markdown)
	}
	rep, err := NewDocxEngine().Patch(path, []spi.Edit{{
		Anchor: fmt.Sprintf("p:%d", paraIdx), OldText: "", NewText: "换成新句子",
	}})
	if err != nil {
		t.Fatalf("Patch 失败：%v", err)
	}
	if len(rep.Skipped) != 0 {
		t.Fatalf("改写被跳过：%+v", rep.Skipped)
	}

	after := readAllParts(t, path)
	if after["word/styles.xml"] != before["word/styles.xml"] {
		t.Error("styles.xml 被改动（定点改写不该碰样式表）")
	}
	if after["word/numbering.xml"] != before["word/numbering.xml"] {
		t.Error("numbering.xml 被改动")
	}
	if after["[Content_Types].xml"] != before["[Content_Types].xml"] {
		t.Error("[Content_Types].xml 被改动")
	}
	docBefore, docAfter := before["word/document.xml"], after["word/document.xml"]
	if !strings.Contains(docAfter, "换成新句子") {
		t.Error("改写没落地")
	}
	if strings.Count(docAfter, "Heading1") != strings.Count(docBefore, "Heading1") {
		t.Error("标题结构被改动")
	}
	// 段落之外的字节不变：目标段所在之外，前缀与后缀各自相同
	if !sameExceptOneParagraph(docBefore, docAfter) {
		t.Error("除目标段落之外的正文被改动")
	}

	// 改完再读一次：新文本在里面、旧文本不在，且锚点不变量仍然成立
	res2, err := NewDocxEngine().Read(path, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatalf("改写后重新读取失败：%v", err)
	}
	if !strings.Contains(res2.Markdown, "换成新句子") {
		t.Error("改写后的内容读不回来")
	}
	if strings.Contains(res2.Markdown, "普通段落") {
		t.Error("旧文本还读得回来")
	}
	if err := assertAnchorsSequential(res2.Markdown); err != nil {
		t.Errorf("改写后锚点不再连续：%v", err)
	}
}

// TestDocxPatchRunLevelKeepsBold run 级锚点必须只动那一个 run，段内加粗原样保留。
// 这条是段级与 run 级两档并存的全部理由。
func TestDocxPatchRunLevelKeepsBold(t *testing.T) {
	path := writeDocx(t, roundTripMD)
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatal(err)
	}
	paraIdx := anchorOfFragment(res.Markdown, "**加粗**")
	if paraIdx < 0 {
		t.Fatalf("没定位到含加粗的段落：\n%s", res.Markdown)
	}
	raw := readPart(t, path, "word/document.xml")
	runIdx := boldRunIndex(t, raw, paraIdx)
	if runIdx < 0 {
		t.Fatal("定位不到加粗那个 run 的序号")
	}
	anchor := fmt.Sprintf("p:%d.r:%d", paraIdx, runIdx)
	if _, err := NewDocxEngine().Patch(path, []spi.Edit{{Anchor: anchor, NewText: "强调词"}}); err != nil {
		t.Fatalf("run 级改写失败：%v", err)
	}
	res2, err := NewDocxEngine().Read(path, spi.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res2.Markdown, "**强调词**") {
		t.Errorf("run 级改写后加粗丢了，读回：%s", res2.Markdown)
	}
}

// TestDocxPatchStaleAnchorRefuses OldText 不符必须拒改并原样保留文件。
// 这是定点改写唯一的安全边界——它没有结构可校验。
func TestDocxPatchStaleAnchorRefuses(t *testing.T) {
	path := writeDocx(t, roundTripMD)
	before := readPart(t, path, "word/document.xml")
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatal(err)
	}
	paraIdx := anchorOfFragment(res.Markdown, "普通段落")
	_, err = NewDocxEngine().Patch(path, []spi.Edit{{
		Anchor: fmt.Sprintf("p:%d", paraIdx), OldText: "这不是它原本的内容", NewText: "X",
	}})
	if err == nil {
		t.Fatal("OldText 不符却改写成功了")
	}
	if !strings.Contains(err.Error(), spi.ErrAnchorStale.Error()) {
		t.Errorf("错误类型不对，期望 ErrAnchorStale，实际 %v", err)
	}
	if got := readPart(t, path, "word/document.xml"); got != before {
		t.Error("拒改之后文件仍被改动")
	}
}

// TestDocxPatchUnknownAnchorSkipsNotWrongIndex 越界锚点只能跳过，不许回落到 0 号段落。
func TestDocxPatchUnknownAnchorSkipsNotWrongIndex(t *testing.T) {
	path := writeDocx(t, roundTripMD)
	before := readPart(t, path, "word/document.xml")
	rep, err := NewDocxEngine().Patch(path, []spi.Edit{{Anchor: "p:9999", NewText: "X"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 0 || len(rep.Skipped) != 1 {
		t.Errorf("越界锚点应当被跳过，实际 applied=%d skipped=%d", len(rep.Applied), len(rep.Skipped))
	}
	if got := readPart(t, path, "word/document.xml"); got != before {
		t.Error("越界锚点落盘了（多半是回落到 0 号段落，那会改错内容）")
	}
}

// TestDocxPatchMalformedAnchorErrors 形状不对的锚点要报错，不能当 0 号处理。
func TestDocxPatchMalformedAnchorErrors(t *testing.T) {
	path := writeDocx(t, roundTripMD)
	before := readPart(t, path, "word/document.xml")
	for _, bad := range []string{"", "p", "p:x", "q:1", "3"} {
		rep, err := NewDocxEngine().Patch(path, []spi.Edit{{Anchor: bad, NewText: "X"}})
		if err != nil {
			t.Fatalf("坏锚点 %q 返回了硬错误（应当记进 Skipped 让调用方看见）：%v", bad, err)
		}
		if len(rep.Skipped) != 1 {
			t.Errorf("坏锚点 %q 没有记进 Skipped：%+v", bad, rep)
		}
	}
	if got := readPart(t, path, "word/document.xml"); got != before {
		t.Error("坏锚点导致落盘")
	}
}

// TestStripAnchorsKeepsOtherComments 去锚点时别的 HTML 注释必须原样留着——那是文档内容。
func TestStripAnchorsKeepsOtherComments(t *testing.T) {
	in := "<!--p:1-->甲\n<!-- 用户自己的注释 -->乙\n<!--s:2.p:3-->丙\n"
	out := spi.StripAnchors(in)
	if strings.Contains(out, "p:1") || strings.Contains(out, "s:2.p:3") {
		t.Errorf("锚点没去干净：%q", out)
	}
	if !strings.Contains(out, "<!-- 用户自己的注释 -->") {
		t.Errorf("误删了非锚点注释：%q", out)
	}
}

// ── helpers ────────────────────────────────────────────────────────────────

func readAllParts(t *testing.T, path string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("打开产物失败：%v", err)
	}
	defer zr.Close()
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func readPart(t *testing.T, path, name string) string {
	t.Helper()
	return readAllParts(t, path)[name]
}

// anchorOfFragment 找含某段文本的块所使用的锚点号。
func anchorOfFragment(md, frag string) int {
	for _, m := range anchorRe.FindAllStringSubmatch(md, -1) {
		idx := strings.Index(md, m[0])
		rest := md[idx+len(m[0]):]
		nl := strings.Index(rest, "\n")
		if nl < 0 {
			nl = len(rest)
		}
		if strings.Contains(rest[:nl], frag) {
			var n int
			fmt.Sscanf(m[1], "%d", &n)
			return n
		}
	}
	return -1
}

func assertAnchorsSequential(md string) error {
	for i, m := range anchorRe.FindAllStringSubmatch(md, -1) {
		var n int
		fmt.Sscanf(m[1], "%d", &n)
		if n != i {
			return fmt.Errorf("第 %d 枚锚点是 p:%d", i, n)
		}
	}
	return nil
}

// boldRunIndex 在目标段落内找出带加粗的那个文本节点的序号。
//
// 必须复用读取侧同一套枚举（docxParagraphs + RunsInSpan）：自己按 <w:r> 数一遍的话，
// 这个 helper 数到的 run 和 patcher 数到的 run 可能不是同一个，测试就成了自证。
func boldRunIndex(t *testing.T, docXML string, paraIdx int) int {
	t.Helper()
	raw := []byte(docXML)
	paras, runs, err := docxParagraphs(raw)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := ooxml.At(paras, paraIdx)
	if !ok {
		return -1
	}
	prev := p.Start
	for i, r := range ooxml.RunsInSpan(runs, p.Start, p.End) {
		// 只看上一个文本节点之后、本节点之前的那段字节：本 run 的 rPr 就在那里。
		// 扫整段会把隔壁 run 的 <w:b/> 也算到本 run 头上。
		if segHasBold(raw[prev:r.Start]) {
			return i
		}
		prev = r.End
	}
	return -1
}

// segHasBold 判断一段字节里有没有生效的加粗。
// <w:bcs> 也以 "<w:b" 开头，<w:b w:val="0"/> 是**关闭**加粗，两种都不算。
func segHasBold(seg []byte) bool {
	s := string(seg)
	for {
		i := strings.Index(s, "<w:b")
		if i < 0 {
			return false
		}
		rest := s[i+len("<w:b"):]
		if rest == "" {
			return false
		}
		switch rest[0] {
		case '/':
			return true
		case ' ':
			j := strings.IndexByte(rest, '>')
			if j < 0 {
				return false
			}
			if !isOffVal(rest[:j]) {
				return true
			}
			s = rest[j:]
		default:
			s = rest
		}
	}
}

func isOffVal(attrs string) bool {
	for _, off := range []string{`w:val="0"`, `w:val="false"`, `w:val="off"`} {
		if strings.Contains(attrs, off) {
			return true
		}
	}
	return false
}

// sameExceptOneParagraph 「保版式」的字节级判据：改动区间必须整体落在某一个 w:p 的
// 原始字节区间里。公共前缀/后缀之外还动了别处的话，定点改写就不是定点改写。
func sameExceptOneParagraph(before, after string) bool {
	b, a := []byte(before), []byte(after)
	lo := 0
	for lo < len(b) && lo < len(a) && b[lo] == a[lo] {
		lo++
	}
	tb, ta := len(b), len(a)
	for tb > lo && ta > lo && b[tb-1] == a[ta-1] {
		tb--
		ta--
	}
	if tb <= lo {
		return false // 一字未改的「保版式」不成立：判据必须分得开改动与没改动
	}
	paras, _, err := docxParagraphs(b)
	if err != nil {
		return false
	}
	for _, p := range paras {
		if int64(lo) >= p.Start && int64(tb) <= p.End {
			return true
		}
	}
	return false
}

// TestDocxWriteReadRoundTripStable 写→读→再写→再读，两次 Markdown 必须一致。
// 不一致意味着读取侧与写手对同一构造各有理解，那条「唯一出处」的说法就不成立了。
func TestDocxWriteReadRoundTripStable(t *testing.T) {
	p1 := writeDocx(t, roundTripMD)
	r1, err := NewDocxEngine().Read(p1, spi.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p2 := writeDocx(t, r1.Markdown)
	r2, err := NewDocxEngine().Read(p2, spi.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Markdown != r2.Markdown {
		t.Errorf("两次往返的 Markdown 不一致：\n第一版：\n%s\n第二版：\n%s", r1.Markdown, r2.Markdown)
	}
}

// writeDocxBody 用写手产出合法的包壳（样式表/编号表/关系表齐备），再把正文换成给定 XML。
// 手写夹具必须走这条路：自己拼 zip 时最容易漏掉某枚 part，
// 于是测试红掉的真正原因是夹具不完整，而不是被测的那一条判断。
func writeDocxBody(t *testing.T, bodyXML string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "custom.docx")
	if err := NewDocxEngine().Write("占位段落", path, spi.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	a, err := ooxml.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	a.Put(docPart, []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`+
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`+
		`<w:body>`+bodyXML+`</w:body></w:document>`))
	if err := a.Save(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestDocxNestedTableAnchorInvariant 表格套表格时，内层段落只能被领一次号。
//
// 判据不看「读出来还能看」而看锚点：行与格若按递归收集，内层段落会被数两次，
// 于是「表后」那段从 p:3 变成 p:4，而按 p:4 改写会打到隔壁——落盘、不报错、没人知道。
func TestDocxNestedTableAnchorInvariant(t *testing.T) {
	path := writeDocxBody(t,
		`<w:p><w:r><w:t>表前</w:t></w:r></w:p>`+
			`<w:tbl><w:tr><w:tc>`+
			`<w:p><w:r><w:t>外格</w:t></w:r></w:p>`+
			`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>内格</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`+
			`</w:tc></w:tr></w:tbl>`+
			`<w:p><w:r><w:t>表后</w:t></w:r></w:p>`)
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Meta.Warnings {
		t.Errorf("锚点计数带出了 warning：%s", w)
	}
	if err := assertAnchorsSequential(res.Markdown); err != nil {
		t.Errorf("锚点错位：%v", err)
	}
	if n := len(anchorRe.FindAllString(res.Markdown, -1)); n != 4 {
		t.Fatalf("四个段落应当各领一枚锚点，实际 %d 枚：\n%s", n, res.Markdown)
	}
	for _, want := range []string{"表前", "外格", "内格", "表后"} {
		if !strings.Contains(res.Markdown, want) {
			t.Errorf("嵌套表格里的 %q 没读出来：\n%s", want, res.Markdown)
		}
	}
	if !strings.Contains(res.Markdown, "<!--p:3-->表后") {
		t.Errorf("「表后」没领到 3 号（内层段落被数了两次）：\n%s", res.Markdown)
	}

	// 单元格里的段落必须能按锚点定点改到，且只改到那一格
	if _, err := NewDocxEngine().Patch(path, []spi.Edit{{Anchor: "p:2", NewText: "改成内格"}}); err != nil {
		t.Fatalf("改写单元格段落失败：%v", err)
	}
	res2, err := NewDocxEngine().Read(path, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{"表前", "外格", "表后", "改成内格"} {
		if !strings.Contains(res2.Markdown, keep) {
			t.Errorf("定点改写单元格后 %q 不在了：\n%s", keep, res2.Markdown)
		}
	}
	if strings.Contains(res2.Markdown, "内格\n") && strings.Contains(res2.Markdown, "改成内格") &&
		strings.Count(res2.Markdown, "内格") != 1 {
		t.Errorf("改写串到了别的格子：\n%s", res2.Markdown)
	}
}

// TestDocxInternalAnchorLink 文档内跳转（带 w:anchor、没有 r:id）必须读成 #锚点链接。
// 只认 r:id 的话，目录、交叉引用、图表题注在真实文档里成片出现的内部链接会整体退化成纯文字，
// 而除了最后一行 warning 之外没有任何征兆。
func TestDocxInternalAnchorLink(t *testing.T) {
	path := writeDocxBody(t, `<w:p><w:r><w:t>见</w:t></w:r>`+
		`<w:hyperlink w:anchor="章节二"><w:r><w:t>第二节</w:t></w:r></w:hyperlink></w:p>`)
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Meta.Warnings {
		t.Errorf("不该带出 warning：%s", w)
	}
	if !strings.Contains(res.Markdown, "[第二节](#章节二)") {
		t.Errorf("内部锚点没读成链接：\n%s", res.Markdown)
	}
}

// TestDocxInternalRelNotMadeIntoLink 指向包内 part 的关系不能拼成 Markdown 链接。
// 那是一条谁都打不开的死链，而它在预览里看起来完全正常——只能只留文字并记 warning。
func TestDocxInternalRelNotMadeIntoLink(t *testing.T) {
	path := writeDocxBody(t, `<w:p><w:hyperlink r:id="rId1"><w:r><w:t>样式表</w:t></w:r></w:hyperlink></w:p>`)
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Markdown, "](") {
		t.Errorf("包内关系被拼成了链接（死链）：\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "样式表") {
		t.Errorf("链接文字丢了：\n%s", res.Markdown)
	}
	if len(res.Meta.Warnings) == 0 {
		t.Error("降级成纯文字却没记 warning")
	}
}

// TestDocxEmptyParagraphKeepsAnchor 空段落也要落锚点并占一行。
// 空行在 Word 文档里成片出现（段间距靠它排版），把它省掉时其后每个 p:N 都在
// 「读的时候是对的、改的时候差一格」——而两者都不报错。
func TestDocxEmptyParagraphKeepsAnchor(t *testing.T) {
	path := writeDocxBody(t, `<w:p><w:r><w:t>甲</w:t></w:r></w:p><w:p/>`+
		`<w:p><w:r><w:t>乙</w:t></w:r></w:p>`)
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := assertAnchorsSequential(res.Markdown); err != nil {
		t.Errorf("锚点错位：%v", err)
	}
	if !strings.Contains(res.Markdown, "<!--p:1-->\n") {
		t.Errorf("空段落没占行（其后锚点全体差一格）：\n%q", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "<!--p:2-->乙") {
		t.Errorf("「乙」没领到 2 号：\n%q", res.Markdown)
	}
}
