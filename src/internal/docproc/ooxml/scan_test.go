package ooxml

import (
	"strings"
	"testing"
)

// doc 是一份刻意最小的 WordprocessingML 片段：两个段落、四个文本 run、一个自闭合空 run。
// 前缀必须带（w:），因为线上真正的判据是 mc:Ignorable 按前缀名引用，测试得长得像真的。
const doc = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
	`xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006" mc:Ignorable="w14"><w:body>` +
	`<w:p w:rsidR="00A1"><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:rPr><w:b/></w:rPr><w:t>标题甲</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t xml:space="preserve">前 </w:t></w:r><w:r><w:t>a&amp;b</w:t></w:r>` +
	`<w:r/><w:r><w:t>尾</w:t></w:r></w:p>` +
	`</w:body></w:document>`

// run 的下标约定（全文档顺序）：0=标题甲 1=「前 」 2=a&b 3=尾
func scanDoc(t *testing.T) ([]Element, []TextRun) {
	t.Helper()
	elems, runs, err := Scan([]byte(doc), LocalNames("t"))
	if err != nil {
		t.Fatalf("Scan 失败：%v", err)
	}
	return elems, runs
}

// TestSpanOffsetsLandOnExactBytes 钉住偏移语义：span 切出的字节还原后必须正好是该 run 的文本。
// 抓的是「把 token 起点写成 InputOffset()」那一类右移一个 token 的错——它读起来还像话，
// 但改下去就打到了隔壁节点。
func TestSpanOffsetsLandOnExactBytes(t *testing.T) {
	_, runs := scanDoc(t)
	if len(runs) != 4 {
		t.Fatalf("期望 4 个文本节点，实际 %d：%+v", len(runs), runs)
	}
	want := []string{"标题甲", "前 ", "a&b", "尾"}
	for i, r := range runs {
		if r.Text != want[i] {
			t.Errorf("run %d 文本 = %q，期望 %q", i, r.Text, want[i])
		}
		slice := string([]byte(doc)[r.Open:r.TextEnd])
		if unescapeXML([]byte(slice)) != want[i] {
			t.Errorf("run %d 字节区间 %q 还原后不是 %q（偏移错位）", i, slice, want[i])
		}
	}
}

// TestElementSpanCoversWholeElement 段落 span 必须含起止标签——p:N 锚点取的就是这个整段。
func TestElementSpanCoversWholeElement(t *testing.T) {
	elems, _ := scanDoc(t)
	ps := Filter(elems, "p")
	if len(ps) != 2 {
		t.Fatalf("期望 2 个 w:p，实际 %d", len(ps))
	}
	for i, p := range ps {
		s := string([]byte(doc)[p.Start:p.End])
		if !strings.HasPrefix(s, "<w:p") || !strings.HasSuffix(s, "</w:p>") {
			t.Errorf("段 %d 的 span 不是整段：%q", i, s)
		}
	}
}

// TestParagraphLevelIsolatesRuns p:N 与 p:N.r:M 两级锚点的底层就是按段 span 过滤 run。
func TestParagraphLevelIsolatesRuns(t *testing.T) {
	elems, runs := scanDoc(t)
	ps := Filter(elems, "p")
	if got := RunsInSpan(runs, ps[0].Start, ps[0].End); len(got) != 1 {
		t.Errorf("第一段期望 1 个 run，实际 %d", len(got))
	}
	if got := RunsInSpan(runs, ps[1].Start, ps[1].End); len(got) != 3 {
		t.Errorf("第二段期望 3 个 run，实际 %d", len(got))
	}
	// 两段各自取到的 run 不能重叠
	a := RunsInSpan(runs, ps[0].Start, ps[0].End)
	b := RunsInSpan(runs, ps[1].Start, ps[1].End)
	if len(a) > 0 && len(b) > 0 && a[0].Start == b[0].Start {
		t.Error("两个段落定位到了同一个 run")
	}
}

// TestReplaceOnlyTargetBytes 定点改写的实现级定义：除目标 run 的文本区间外，逐字节不变。
func TestReplaceOnlyTargetBytes(t *testing.T) {
	_, runs := scanDoc(t)
	r := runs[2] // a&amp;b
	rep, err := ReplaceRunText([]byte(doc), r, "c<d")
	if err != nil {
		t.Fatalf("ReplaceRunText 失败：%v", err)
	}
	out := string(Splice([]byte(doc), []Replacement{rep}))
	if !strings.Contains(out, "c&lt;d") {
		t.Errorf("新文本未正确转义：%s", out)
	}
	if strings.Contains(out, "a&amp;b") {
		t.Error("旧文本还在，改写没落地")
	}
	if out[:r.Open] != doc[:r.Open] {
		t.Error("目标之前的字节被改动")
	}
	tail := doc[r.TextEnd:]
	if out[len(out)-len(tail):] != tail {
		t.Error("目标之后的字节被改动")
	}
	if !strings.Contains(out, `mc:Ignorable="w14"`) {
		t.Error("命名空间声明被改写，Word 会拒绝打开")
	}
}

// TestPreserveAttrInjected 新文本首尾带空白时必须补 xml:space="preserve"，
// 否则 Word 按默认规则吃掉首尾空白，用户看到的是「改了但没生效」。
func TestPreserveAttrInjected(t *testing.T) {
	_, runs := scanDoc(t)
	rep, err := ReplaceRunText([]byte(doc), runs[3], " 新值 ") // <w:t>尾</w:t>，原本没有 preserve
	if err != nil {
		t.Fatalf("ReplaceRunText 失败：%v", err)
	}
	out := string(Splice([]byte(doc), []Replacement{rep}))
	if !strings.Contains(out, `<w:t xml:space="preserve"> 新值 </w:t>`) {
		t.Errorf("没有注入 xml:space=\"preserve\"：%s", out)
	}
	// 注入只能发生在被改的那个标签上
	if strings.Count(out, `xml:space="preserve"`) != 2 {
		t.Errorf("preserve 数量应为 2（原有 1 + 新注入 1），实际 %d", strings.Count(out, `xml:space="preserve"`))
	}
}

// TestPreserveAttrNotDuplicated 已有 preserve 的 run 再改一次不许叠加第二份（重复属性＝XML 非法）。
func TestPreserveAttrNotDuplicated(t *testing.T) {
	_, runs := scanDoc(t)
	rep, _ := ReplaceRunText([]byte(doc), runs[1], " 换掉 ") // runs[1] 已带 preserve
	out := string(Splice([]byte(doc), []Replacement{rep}))
	if strings.Count(out, `xml:space="preserve"`) != 1 {
		t.Errorf("preserve 被叠加了，实际出现 %d 次", strings.Count(out, `xml:space="preserve"`))
	}
	if !strings.Contains(out, `xml:space="preserve"> 换掉 </w:t>`) {
		t.Error("改写没落地")
	}
}

// TestSelfClosingRunDoesNotDesyncOffsets <w:r/> 之后那个 run 必须仍然落在正确偏移上。
func TestSelfClosingRunDoesNotDesyncOffsets(t *testing.T) {
	_, runs := scanDoc(t)
	if runs[3].Text != "尾" {
		t.Fatalf("自闭合节点之后的 run 偏移错位：%q", runs[3].Text)
	}
	if runs[3].End <= runs[3].Start {
		t.Errorf("自闭合后的元素 span 非法：%+v", runs[3])
	}
}

// TestSpliceOrdering 多替换必须倒序应用，正序会让后面的偏移整体错位。
func TestSpliceOrdering(t *testing.T) {
	_, runs := scanDoc(t)
	var reps []Replacement
	for i, r := range runs {
		if i == 1 || i == 2 {
			continue
		}
		rep, err := ReplaceRunText([]byte(doc), r, "X")
		if err != nil {
			t.Fatal(err)
		}
		reps = append(reps, rep)
	}
	out := string(Splice([]byte(doc), reps))
	if strings.Contains(out, "标题甲") || strings.Contains(out, ">尾<") {
		t.Error("两处替换没有全部落地")
	}
	if !strings.Contains(out, "前 ") || !strings.Contains(out, "a&amp;b") {
		t.Error("跳过的 run 被误改（倒序应用错位）")
	}
}

// TestParseIndexRefusesGarbage 锚点序号解析失败必须报错：默认成 0 会把改写打到第一段。
func TestParseIndexRefusesGarbage(t *testing.T) {
	for _, bad := range []string{"", " ", "x", "1.5"} {
		if _, err := ParseIndex(bad); err == nil {
			t.Errorf("ParseIndex(%q) 居然成功了", bad)
		}
	}
	if n, err := ParseIndex(" 12 "); err != nil || n != 12 {
		t.Errorf("ParseIndex(\" 12 \") = %d,%v", n, err)
	}
}

// TestAttrReadsOnlyOpenTag 取属性只看起始标签那段字节，不许被同名文本内容骗到。
func TestAttrReadsOnlyOpenTag(t *testing.T) {
	elems, _ := scanDoc(t)
	p := Filter(elems, "p")[0]
	if got := Attr([]byte(doc), p, "w:rsidR"); got != "00A1" {
		t.Errorf("Attr 取到 %q，期望 00A1", got)
	}
	if got := Attr([]byte(doc), p, "w:nope"); got != "" {
		t.Errorf("缺失属性应为空串，实际 %q", got)
	}
}

func TestNamespacedRelationAttrIsReadableByLocalName(t *testing.T) {
	// 真实 pptx 写法：<p:sldId id="256" r:id="rId1"/>。Go 的解码器把 Space 给成
	// 命名空间 **URI** 而不是前缀，所以 Attr("r:id") 恒为空——放映序会整条读成空，
	// 报错信息还指向「这份文件缺 presentation.xml」。
	const rNS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	for _, xmlBody := range []string{
		`<p:sldId id="256" r:id="rId1"/>`,
		`<p:sldId r:id="rId1" id="256"/>`,
	} {
		root, err := ParseTree([]byte(`<p:sldIdLst xmlns:p="p" xmlns:r="` + rNS + `">` + xmlBody + `</p:sldIdLst>`))
		if err != nil {
			t.Fatal(err)
		}
		s := root.All("sldId")
		if len(s) != 1 {
			t.Fatalf("没解析出 sldId：%s", xmlBody)
		}
		if got := s[0].Attr("id"); got != "rId1" {
			t.Errorf("%s：Attr(\"id\")=%q，期望关系 id rId1（属性顺序不该改变读到的值）", xmlBody, got)
		}
		if got := s[0].Attrs[":id"]; got != "256" {
			t.Errorf("%s：被挤掉的那枚无前缀属性应另存在 \":id\"，实得 %q", xmlBody, got)
		}
	}
}

func TestTwoNamespacedAttrsSameLocalBothKept(t *testing.T) {
	root, err := ParseTree([]byte(`<a:x xmlns:a="a" xmlns:r="R" xmlns:p="P" r:id="rA" p:id="rB"/>`))
	if err != nil {
		t.Fatal(err)
	}
	if root.Attr("id") != "rA" {
		t.Errorf("第一枚带前缀的属性该占住 id，实得 %q", root.Attr("id"))
	}
	if root.Attrs["R:id"] == "" && root.Attrs["P:id"] == "" {
		t.Errorf("两枚都带前缀且撞名时，第二枚必须按 URI 另存，否则整体错读一个 id：%+v", root.Attrs)
	}
}
