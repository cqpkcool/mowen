package handler

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/pptxgen"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/xuri/excelize/v2"
)

// 定点改写（docproc 的 CapPatch 那一格）接到 files/doc-format 之后这一族的判据。
//
// 这一族在这儿以前是**零写入**：xlsx/pptx 点开能看、什么都改不动，报的还是一句
// 「wordproc 不支持」。而两台引擎（xlsx 换那一枚 <c>、pptx 换那一枚 <a:t>）一直在注册表里，
// 只是这条 HTTP 入口从没递过 patch。于是这里的判据全部打在**盘**上：
// 改完重新读一遍、或逐字节比一份，而不是只看状态码——路由接上了却没落盘，
// 与压根没接上，在用户那边是同一个症状。
//
// 夹具同本层既有规矩：xlsx 由 excelize 现造，pptx 由 pptxgen.Build 现造。
// 后者是 docproc 那条 Write（对 pptx 明写 UnsupportedCap）之外唯一的 pptx 产出侧
// ——ppt_write 工具与模板导出都走它，所以拿它造夹具等于用「用户手里那份 pptx 的字节」来测，
// 而不是测我手抄的那一小截 PresentationML。

// pptxIn 现造一份能开的 pptx（一张片：标题 + 项目符号 + 正文），回路径。
func pptxIn(t *testing.T, work, name string) string {
	t.Helper()
	path := filepath.Join(work, name)
	err := pptxgen.Build(path, []pptxgen.Slide{
		{Title: "第一季度", Blocks: []pptxgen.Block{
			{Kind: pptxgen.KindBullet, Text: "要点甲"},
			{Kind: pptxgen.KindText, Text: "收尾一句话"},
		}},
	}, "改写夹具", pptxgen.Theme{})
	if err != nil {
		t.Fatalf("造 pptx 夹具失败：%v", err)
	}
	return path
}

// pptxAnchorFor 从带锚点的 Markdown 里找「含某段文字的那一节」的锚点串。
//
// 为什么现找而不写死 s:1.p:2：段号数的是这张片里的 <a:p>，标题框也算一段——
// 把编号抄进测试，测试就和 pptxgen 的画法绑死了（它多写一段空标题，这里就红得不明所以）。
func pptxAnchorFor(t *testing.T, path, needle string) string {
	t.Helper()
	res, err := docproc.Default().Read(path, dpi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatalf("读 pptx 夹具失败：%v", err)
	}
	re := regexp.MustCompile(`<!--(s:\d+\.p:\d+)-->`)
	texts := re.FindAllStringSubmatch(res.Markdown, -1)
	locs := re.FindAllStringSubmatchIndex(res.Markdown, -1)
	for i, m := range texts {
		start := locs[i][1]
		end := len(res.Markdown)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		if strings.Contains(res.Markdown[start:end], needle) {
			return m[1]
		}
	}
	t.Fatalf("锚点清单里找不到含 %q 的那一节，Markdown 实为：\n%s", needle, res.Markdown)
	return ""
}

// patchPOST 跑一次请求，判它成功，回响应体。
func patchPOST(t *testing.T, h *WorkerHandler, body string) jsonx.Object {
	t.Helper()
	st, code, msg, data := docFormatPOST(t, h, body)
	return mustOK(t, st, code, msg, data)
}

// patchApplied 响应里 applied 的条数。
//
// 空的时候响应里是 null（不是 []）——docx 那一路也这么发，两形必须同形，所以这里把 null 当 0。
func patchApplied(t *testing.T, data jsonx.Object) int {
	t.Helper()
	arr, ok := data["applied"].([]any)
	if !ok {
		if data["applied"] == nil {
			return 0
		}
		t.Fatalf("applied 不是数组：%#v", data["applied"])
	}
	return len(arr)
}

// patchSkippedText 把响应里的 skipped（元素是 {anchor,reason}）摊成一串人话。
func patchSkippedText(t *testing.T, data jsonx.Object) string {
	t.Helper()
	arr, ok := data["skipped"].([]any)
	if !ok {
		if data["skipped"] == nil {
			return ""
		}
		t.Fatalf("skipped 不是数组：%#v", data["skipped"])
	}
	var b strings.Builder
	for _, e := range arr {
		o, ok := e.(map[string]any)
		if !ok {
			t.Fatalf("skipped 的元素不是对象：%#v", e)
		}
		b.WriteString(toStringOf(o["anchor"]) + "=" + toStringOf(o["reason"]) + ";")
	}
	return b.String()
}

// TestPatchXlsxCellRoundTrip xlsx 改两格（文字 + 数字）真的落盘。
//
// 判据打在 excelize 重新读出的**显示值**上：引擎写的是 <is><t> 或 <v>，
// 只有从包侧再读一遍才知道那格现在是什么。顺带钉两件事——数字那格仍是数字
// （写回 <v> 而不是文本），以及响应信封与 docx 那一路逐键相同（前端那份回执只按键名渲染）。
func TestPatchXlsxCellRoundTrip(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "p1.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "销售额"); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("Sheet1", "B1", 128); err != nil {
			t.Fatal(err)
		}
	})
	data := patchPOST(t, h, `{"path":"p1.xlsx","patch":[`+
		`{"anchor":"A1","new_text":"回款"},`+
		`{"anchor":"B1","new_text":"256"}]}`)
	if n := patchApplied(t, data); n != 2 {
		t.Fatalf("applied 应为 2 条，实际 %d：%#v", n, data["applied"])
	}
	for _, k := range []string{"path", "canUndo", "canRedo", "applied", "skipped", "warnings", "notes", "mtime"} {
		if !data.Has(k) {
			t.Errorf("响应信封缺键 %s（必须与 docx 那一路同形，前端不按格式分支）：%#v", k, data)
		}
	}
	if cu, _ := data["canUndo"].(bool); !cu {
		t.Error("canUndo 应为 true：改前留了整份字节快照")
	}
	if cr, _ := data["canRedo"].(bool); cr {
		t.Error("canRedo 应为 false：新的一步作废旧的重做")
	}

	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatalf("复读失败：%v", err)
	}
	defer f.Close()
	if got, e := f.GetCellValue("Sheet1", "A1"); e != nil || got != "回款" {
		t.Errorf("A1 应为「回款」，实际 %q err=%v", got, e)
	}
	if got, e := f.GetCellValue("Sheet1", "B1"); e != nil || got != "256" {
		t.Errorf("B1 应为 256，实际 %q err=%v", got, e)
	}
	// 数字那格必须**仍是数字**：落成 inlineStr 的话 Excel 里它左对齐，且 SUM 再也加不到它。
	// 尺子用包内字节而不是 excelize 的 GetCellType：那位读的是 `t` 属性，而合法的数字格
	// 恰恰**没有** t 属性（省略＝n），于是它对数字格永远回 CellTypeUnset——量不到东西。
	assertNumericCellXML(t, path, "B1", "<v>256</v>")
}

// assertNumericCellXML 工作表 XML 里那一格确实写成数字（含 want 那枚 <v>），且没被降级成文字格。
func assertNumericCellXML(t *testing.T, path, ref, want string) {
	t.Helper()
	a, err := ooxml.Open(path)
	if err != nil {
		t.Fatalf("打开 xlsx 包失败：%v", err)
	}
	raw, ok := a.Data("xl/worksheets/sheet1.xml")
	if !ok {
		t.Fatalf("包里没有 xl/worksheets/sheet1.xml，实有 %v", a.Names())
	}
	s := string(raw)
	i := strings.Index(s, `r="`+ref+`"`)
	if i < 0 {
		t.Fatalf("工作表 XML 里找不到 %s 那格：%s", ref, s)
	}
	start := strings.LastIndex(s[:i], "<c")
	end := strings.Index(s[i:], "</c>")
	if start < 0 || end < 0 {
		t.Fatalf("%s 那格的元素形状不对：%s", ref, s)
	}
	cell := s[start : i+end+len("</c>")]
	if !strings.Contains(cell, want) {
		t.Errorf("%s 应写成 %s（仍是数字格），实际这一格是：%s", ref, want, cell)
	}
	if strings.Contains(cell, `t="inlineStr"`) {
		t.Errorf("%s 被写成了文字格：Excel 里它左对齐，SUM 也加不到它：%s", ref, cell)
	}
}

// TestPatchXlsxFormulaCellRefusedWithReason 公式格改不得：200 带一条点名原因，且原件一字节不动。
//
// 这条钉「拒得明白」与「拒了别碰盘」两件事。改公式格的值会让公式失效，
// 静默覆盖是把用户的表改坏；写成 500 的话用户以为预览页坏了，其实要改的是那份表。
func TestPatchXlsxFormulaCellRefusedWithReason(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "p2.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "B1", 128); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellFormula("Sheet1", "B2", "SUM(B1:B1)"); err != nil {
			t.Fatal(err)
		}
	})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data := patchPOST(t, h, `{"path":"p2.xlsx","patch":[{"anchor":"B2","new_text":"999"}]}`)
	if n := patchApplied(t, data); n != 0 {
		t.Fatalf("公式格一条都不该落地，实际 applied=%d", n)
	}
	if reason := patchSkippedText(t, data); !strings.Contains(reason, "公式") {
		t.Errorf("跳过原因要说明是公式格（用户自己决定改不改公式），实际 %q", reason)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("一条没落地时原件必须逐字节不动：写一份「什么都没改」的新副本会掉宏与条件格式")
	}
}

// TestPatchXlsxUndo 撤销把 xlsx 那一步整体退回去（快照是整个文件的字节，与格式无关）。
//
// 这条是「xlsx 只读」旧口径的反面：接通 patch 之后两形与 docx 在撤销上同价，
// 而它只在字节层成立——所以判据只能打在字节上。
func TestPatchXlsxUndo(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "p3.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "改前"); err != nil {
			t.Fatal(err)
		}
	})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	patchPOST(t, h, `{"path":"p3.xlsx","patch":[{"anchor":"A1","new_text":"改后"}]}`)
	changed, _ := os.ReadFile(path)
	if bytes.Equal(before, changed) {
		t.Fatal("夹具这一步没落盘，后面的撤销判据就无从成立")
	}
	data := patchPOST(t, h, `{"path":"p3.xlsx","undo":true}`)
	if u, _ := data["undone"].(bool); !u {
		t.Fatalf("应回 undone=true，实际 %#v", data)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("撤销后字节应逐字回到改前")
	}
}

// TestPatchPptxParagraphRoundTrip pptx 改一段文字真的落盘（读回来的那节就是新文本）。
//
// 段级改写会合并该段的 run（新文本全落第一个 run），这是 s:N.p:M 这一档的定义；
// 判据只认「整段现在读作什么」，不认 run 数——那是 pptxgen 自己的账。
func TestPatchPptxParagraphRoundTrip(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := pptxIn(t, work, "d1.pptx")
	anchor := pptxAnchorFor(t, path, "要点甲")
	data := patchPOST(t, h, `{"path":"d1.pptx","patch":[{"anchor":"`+anchor+`","new_text":"要点乙"}]}`)
	if n := patchApplied(t, data); n != 1 {
		t.Fatalf("applied 应为 1 条，实际 %d：%#v", n, data["applied"])
	}
	res, err := docproc.Default().Read(path, dpi.ReadOptions{})
	if err != nil {
		t.Fatalf("复读失败：%v", err)
	}
	if !strings.Contains(res.Markdown, "要点乙") {
		t.Fatalf("改写没落盘，读回来还是：\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "要点甲") {
		t.Fatalf("旧文本还在，改写打到了别处：\n%s", res.Markdown)
	}
}

// TestPatchPptxStaleOldTextIs400 old_text 对不上时必须整批拒（一个字节都不写）。
//
// 这是并发编辑的哨兵：锚点在、文字已变，继续改剩下的就是把后面几条打到不成立的位置上。
// 引擎往上抛 ErrAnchorStale，handler 判 400——回 500 会让人以为预览页坏了。
func TestPatchPptxStaleOldTextIs400(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := pptxIn(t, work, "d2.pptx")
	anchor := pptxAnchorFor(t, path, "收尾一句话")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"d2.pptx","patch":[{"anchor":"`+anchor+
		`","old_text":"这里写着别的","new_text":"改后"}]}`)
	if st != 400 {
		t.Fatalf("old_text 不符应 400（用户侧的事实，不是内部错误），实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "不一致") {
		t.Errorf("拒绝语要说明锚点当前内容与预期不符，实际 %q", msg)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("被拒的这一次不许碰盘：部分落地会让用户以为整段都改完了")
	}
}

// TestPatchFormatsWithNoWriterRejected 没有 CapPatch 读者的扩展名（.pdf / .doc）递了 patch 也要 400，
// 且点名是「这一档不支持」，而不是让 Patch 空跑一轮再报成 500。
//
// 这一条拦「把闸拆了直接调 Patch」的改法：那种写法下 .pdf 落进 ErrUnsupportedCap，
// 若统一映射成内部错误，用户看到的就是一场没有原因的失败。
func TestPatchFormatsWithNoWriterRejected(t *testing.T) {
	h, work := newSnapTestHandler(t)
	for _, name := range []string{"a.pdf", "a.doc"} {
		src := filepath.Join(work, name)
		if err := os.WriteFile(src, []byte("不是真文档，只验 CapPatch 那一格有没有读者"), 0o644); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(src)
		st, _, msg, _ := docFormatPOST(t, h, `{"path":"`+name+`","patch":[{"anchor":"p:1","new_text":"改"}]}`)
		if st != 400 {
			t.Errorf("%s：无改字读者的扩展名应 400，实际 %d %q", name, st, msg)
			continue
		}
		if !strings.Contains(msg, "不支持") {
			t.Errorf("%s：拒绝语要含「不支持」并说清是哪一档，实际 %q", name, msg)
		}
		after, _ := os.ReadFile(src)
		if !bytes.Equal(before, after) {
			t.Errorf("%s：被拒之后文件仍被写过", name)
		}
	}
}

// TestPatchMissingFieldsRejected patch 的几种坏形状都要当场 400，而不是「200 而什么都没改」。
//
// 分工写清：缺 new_text 是记法错（清空要显式写空串），缺 anchor 是定位不到，空数组是「一条都没给」。
// 把缺 new_text 当成「改成空」的话，用户点清空会静默失败；把空数组当成功的话，
// 前端那句「已改」就成了假话。
func TestPatchMissingFieldsRejected(t *testing.T) {
	h, work := newSnapTestHandler(t)
	xlsxIn(t, work, "p4.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "在的"); err != nil {
			t.Fatal(err)
		}
	})
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"p4.xlsx","patch":[{"anchor":"A1"}]}`)
	if st != 400 {
		t.Fatalf("缺 new_text 应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "new_text") {
		t.Errorf("拒绝语要点名缺的那枚字段，实际 %q", msg)
	}

	if st, _, msg, _ = docFormatPOST(t, h, `{"path":"p4.xlsx","patch":[]}`); st != 400 {
		t.Fatalf("空 patch 应 400，实际 %d %q", st, msg)
	}

	st, _, msg, _ = docFormatPOST(t, h, `{"path":"p4.xlsx","patch":[{"new_text":"没锚点"}]}`)
	if st != 400 {
		t.Fatalf("缺 anchor 应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "anchor") {
		t.Errorf("拒绝语要点名缺的那枚字段，实际 %q", msg)
	}
}

// TestPatchEmptyTextClearsCell new_text 给空串是真的「清空这一格」，不是「没给字段」。
//
// 这条与上面那条是一对：判据必须打在「键在不在」（Has）上。取值的缺省会同时把两处语义弄反——
// 症状是点清空没反应，而漏写字段反倒把格子擦干净了。
func TestPatchEmptyTextClearsCell(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "p5.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "要清空"); err != nil {
			t.Fatal(err)
		}
	})
	data := patchPOST(t, h, `{"path":"p5.xlsx","patch":[{"anchor":"A1","new_text":""}]}`)
	if n := patchApplied(t, data); n != 1 {
		t.Fatalf("清空也应记一条 applied，实际 %d", n)
	}
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatalf("复读失败：%v", err)
	}
	defer f.Close()
	if got, e := f.GetCellValue("Sheet1", "A1"); e != nil || got != "" {
		t.Errorf("A1 应已清空，实际 %q err=%v", got, e)
	}
}

// TestXlsxWithoutPatchStillRejected 没给 patch 时，xlsx 仍旧在扩展名闸上被拒，报错文案一字不变。
//
// 这条是这次改动唯一的「不许变」：接通新通道不能顺手改掉旧那句话。
func TestXlsxWithoutPatchStillRejected(t *testing.T) {
	h, work := newSnapTestHandler(t)
	xlsxIn(t, work, "p6.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "值"); err != nil {
			t.Fatal(err)
		}
	})
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"p6.xlsx","chars":[{"anchor":"A1","char":{"bold":true}}]}`)
	if st != 400 {
		t.Fatalf("xlsx 递 docx 那三族应 400（wordproc 没有这一格），实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, ".xlsx") {
		t.Errorf("拒绝语要点名被拒的扩展名，实际 %q", msg)
	}
}

// TestDocxPathDoesNotTakePatchBranch docx 递 patch 时不走改字那一路。
//
// 分发只看 wordproc.Pick 成不成，于是「docx 递 patch 也一样改得动」看着成立——
// 但那条路会绕过 wordproc 的格式/结构族，而前端对 docx 发的从来不是 patch。
// 判据是「docx + patch 落进最后那句『一个字段都没给』的 400」：它证明两路互斥，
// 而不是 docx 悄悄多了一条没人用的写通道。
func TestDocxPathDoesNotTakePatchBranch(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "f.patch.docx", "一段正文。\n")
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"f.patch.docx","patch":[{"anchor":"p:1","new_text":"改"}]}`)
	if st != 400 {
		t.Fatalf("docx 递 patch 应落进「一个字段都没给」那句 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "一个字段都没给") {
		t.Errorf("docx 那一路的空调用应报它自己那句话，实际 %q", msg)
	}
}
