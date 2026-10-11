package impl

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/xuri/excelize/v2"
)

// xlsx 一族用 excelize 现造夹具：包的结构（共享串表、关系表、样式号）都由它按真实形状写出，
// 手抄一份 XML 只能测到我抄的那一小截，测不到「读进去的坐标与写回去的坐标是同一格」这条。
// 被测的判据不依赖 excelize 的写入实现——改写侧全部断言打在字节上（见 xlsxAssertOnlyCellChanged）。

func writeXlsx(t *testing.T, build func(f *excelize.File)) string {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	build(f)
	path := filepath.Join(t.TempDir(), "probe.xlsx")
	if err := f.SaveAs(path); err != nil {
		t.Fatalf("写出夹具失败：%v", err)
	}
	return path
}

func xlsxRead(t *testing.T, path string, o spi.ReadOptions) *spi.ReadResult {
	t.Helper()
	res, err := NewXlsxEngine().Read(path, o)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	return res
}

func xlsxSheetPart(t *testing.T, path string) []byte {
	t.Helper()
	a, err := ooxml.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	order, byName, err := xlsxSheetPathsOfArchive(a)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := a.Data(byName[order[0]])
	return raw
}

// xlsxAssertOnlyCellChanged 改写后的 part 与原件相比，差异必须整体落在原来那一枚 <c> 里，
// 且 part 之外的其余 entry 逐字节不动。这是「保版式」唯一能被机器检查的形状。
func xlsxAssertOnlyCellChanged(t *testing.T, before, after []byte, cell ooxml.Element) {
	t.Helper()
	// 替换区间变长变短都会把后段整体挪位，所以尾段要按长度差平移后再比
	shift := len(after) - len(before)
	if int64(len(after)) < cell.End+int64(shift) || cell.Start > int64(len(after)) {
		t.Fatalf("改写后的 part 比目标区间还短，splice 越界了")
	}
	if !bytes.Equal(before[:cell.Start], after[:cell.Start]) {
		t.Error("目标单元格之前的字节被动过")
	}
	if !bytes.Equal(before[cell.End:], after[cell.End+int64(shift):]) {
		t.Error("目标单元格之后的字节被动过")
	}
	if bytes.Equal(before, after) {
		t.Error("改写没有落到字节上")
	}
}

func xlsxFirstCell(t *testing.T, raw []byte, ref string) ooxml.Element {
	t.Helper()
	elems, _, err := ooxml.Scan(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := xlsxFindCell(raw, elems, ref)
	if !ok {
		t.Fatalf("夹具里找不到 %s", ref)
	}
	return e
}

func TestXlsxReadGridHasCoordinates(t *testing.T) {
	// 第 3 行整行留空：网格不该为它占一行，但行号必须接着往下数，
	// 否则 B4 的坐标在用户眼里就成了 B3，改写就会打到隔壁。
	path := writeXlsx(t, func(f *excelize.File) {
		rows := [][]any{{"名称", "数量"}, {"鼠标", 3.5}, {}, {"尾部", "末列"}}
		for i, r := range rows {
			for j, v := range r {
				if err := f.SetCellValue("Sheet1", fmt.Sprintf("%s%d", xlsxColName(j+1), i+1), v); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	res := xlsxRead(t, path, spi.ReadOptions{})
	for _, want := range []string{
		"## 工作表：Sheet1",
		"| 行/列 | A | B |",
		"| 1 | 名称 | 数量 |",
		"| 2 | 鼠标 | 3.5 |",
		"| 4 | 尾部 | 末列 |",
	} {
		if !strings.Contains(res.Markdown, want) {
			t.Errorf("缺少 %q\n实际：\n%s", want, res.Markdown)
		}
	}
	if strings.Contains(res.Markdown, "| 3 |") {
		t.Errorf("空白行不该占一行渲染（行号本身仍由前一行推出）：\n%s", res.Markdown)
	}
	if res.Engine != "native-xlsx" {
		t.Errorf("引擎名没记账：%q", res.Engine)
	}
	if res.Meta.Blocks != 3 {
		t.Errorf("Blocks=%d，期望 3（渲染出的非空行数）", res.Meta.Blocks)
	}
}

// TestXlsxReadDisplaysFormattedValue 数字格的网格值必须是「用户看到的那个值」。
// 百分比格式下 XML 里躺着的是 0.25，直接抄出来会让模型以为表里记着 0.25。
func TestXlsxReadDisplaysFormattedValue(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		style, err := f.NewStyle(&excelize.Style{NumFmt: 10}) // 0.00%
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellStyle("Sheet1", "A1", "A1", style); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("Sheet1", "A1", 0.25); err != nil {
			t.Fatal(err)
		}
	})
	res := xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "25.00%") {
		t.Errorf("没有按格式显示：\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "| 0.25 |") {
		t.Errorf("把 XML 里的原始序列直接端出来了：\n%s", res.Markdown)
	}
}

func TestXlsxReadFormulaSheetSaysSo(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", 1); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellFormula("Sheet1", "A2", "SUM(A1:A1)"); err != nil {
			t.Fatal(err)
		}
	})
	res := xlsxRead(t, path, spi.ReadOptions{})
	joined := strings.Join(res.Meta.Warnings, "|")
	if !strings.Contains(joined, "公式") {
		t.Errorf("含公式却没提醒：%+v\n%s", res.Meta.Warnings, res.Markdown)
	}
}

func TestXlsxReadAnchorsExplainsCoordinateSyntax(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "x"); err != nil {
			t.Fatal(err)
		}
	})
	res := xlsxRead(t, path, spi.ReadOptions{Anchors: true})
	if strings.Contains(res.Markdown, "<!--") {
		t.Errorf("xlsx 不该往网格里插注释锚点：\n%s", res.Markdown)
	}
	if !strings.Contains(strings.Join(res.Meta.Warnings, "|"), "B3") {
		t.Errorf("没说明锚点记法：%+v", res.Meta.Warnings)
	}
}

func TestXlsxReadMaxBlocksTruncatesWithNotice(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		for i := 1; i <= 5; i++ {
			if err := f.SetCellValue("Sheet1", fmt.Sprintf("A%d", i), i); err != nil {
				t.Fatal(err)
			}
		}
	})
	res := xlsxRead(t, path, spi.ReadOptions{MaxBlocks: 2})
	if strings.Contains(res.Markdown, "| 3 |") {
		t.Errorf("超出上限的行还是输出了：\n%s", res.Markdown)
	}
	if !strings.Contains(strings.Join(res.Meta.Warnings, "|"), "max_blocks") {
		t.Errorf("截断没记账：%+v", res.Meta.Warnings)
	}
}

func TestXlsxReadEmptySheetSaysSo(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {})
	res := xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "没有内容") {
		t.Errorf("空表被渲染成沉默：\n%s", res.Markdown)
	}
}

// TestXlsxPatchNumberKeepsStyleAndOtherBytes 定点改写的核心承诺：只有那一格变，样式号照搬。
func TestXlsxPatchNumberKeepsStyleAndOtherBytes(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		style, err := f.NewStyle(&excelize.Style{NumFmt: 3}) // #,##0
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellStyle("Sheet1", "B2", "B2", style); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("Sheet1", "A1", "合计"); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("Sheet1", "B2", 1200); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("Sheet1", "A2", "文字格"); err != nil {
			t.Fatal(err)
		}
	})
	before := xlsxSheetPart(t, path)
	cell := xlsxFirstCell(t, before, "B2")
	styleBefore := xlsxCellAttr(t, before, cell, "s")
	if styleBefore == "" {
		t.Fatal("夹具里这一格没带上样式号，判据就成了空的")
	}
	beforeParts := xlsxAllParts(t, path)

	rep, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "B2", OldText: "1,200", NewText: "1234567"}})
	if err != nil {
		t.Fatalf("改写失败：%v", err)
	}
	if len(rep.Applied) != 1 || rep.Applied[0] != "B2" {
		t.Errorf("没落地：%+v", rep)
	}

	after := xlsxSheetPart(t, path)
	xlsxAssertOnlyCellChanged(t, before, after, cell)
	if got := xlsxCellAttr(t, after, xlsxFirstCell(t, after, "B2"), "s"); got != styleBefore {
		t.Errorf("样式号从 %s 变成 %q：改一格的值不该顺带把它的数字格式打回默认", styleBefore, got)
	}

	res := xlsxRead(t, path, spi.ReadOptions{})
	// 值必须仍以数字落进 <v>：写成文字（inlineStr）时 Excel 不再套那个千分位格式，
	// 用户看到的是一串裸数字 1234567 而不是 1,234,567——样式号照搬了也没用。
	if !strings.Contains(res.Markdown, "| 1,234,567 |") {
		t.Errorf("改后的值没按原格式读回来：\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "| 1234567 |") {
		t.Error("数字格被写成了文字格（<v> 路径没走）")
	}
	// 共享串表、样式表、关系表都在这一刀的范围外：整包逐 entry 比一遍
	afterParts := xlsxAllParts(t, path)
	sheetPartName := mustXlsxFirstSheetPart(t, path)
	if len(afterParts) != len(beforeParts) {
		t.Fatalf("entry 数变了：%d → %d", len(beforeParts), len(afterParts))
	}
	for name, data := range beforeParts {
		if name == sheetPartName {
			continue
		}
		if !bytes.Equal(data, afterParts[name]) {
			t.Errorf("part %s 被改动了（本族承诺只有目标工作表那一枚 <c> 变）", name)
		}
	}
}

// xlsxAllParts 解出整包每个 entry 的解压内容，用于逐 entry 比对。
func xlsxAllParts(t *testing.T, file string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = data
	}
	return out
}

func mustXlsxFirstSheetPart(t *testing.T, file string) string {
	t.Helper()
	order, byName, err := xlsxSheetPathsOf(file)
	if err != nil {
		t.Fatal(err)
	}
	return byName[order[0]]
}

func xlsxCellAttr(t *testing.T, raw []byte, e ooxml.Element, name string) string {
	t.Helper()
	_, attrs := xlsxSplitOpenTag(raw[e.Start:e.Open])
	for _, kv := range attrs {
		if kv[0] == name {
			return kv[1]
		}
	}
	return ""
}

// xlsxFreezeMtime 把夹具的修改时间拨到一小时前并返回那个值。
//
// 「一条都没落地就不碰原件」用字节比对是量不出来的：把所有 entry 原样重压一遍，
// 产物可以与原件逐字节相同（deflate 是确定的）。那样这条承诺就成了不可检的口号，
// 而它真正要防的是「用户没让改，文件的最后修改时间却变了」这类可观察的副作用。
func xlsxFreezeMtime(t *testing.T, path string) time.Time {
	t.Helper()
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return old
}

func xlsxAssertMtime(t *testing.T, path string, want time.Time) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(want) {
		t.Errorf("原件被重写过了（修改时间 %v → %v）：一条都没落地时不该碰用户文件", want, st.ModTime())
	}
}

func TestXlsxPatchStringRefusesFormulaCell(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", 2); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellFormula("Sheet1", "A2", "SUM(A1:A1)"); err != nil {
			t.Fatal(err)
		}
	})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stamp := xlsxFreezeMtime(t, path)
	rep, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "A2", NewText: "99"}})
	if err != nil {
		t.Fatalf("跳过该格不该报错：%v", err)
	}
	if len(rep.Applied) != 0 || len(rep.Skipped) != 1 {
		t.Errorf("公式格被改了：%+v", rep)
	}
	if !strings.Contains(rep.Skipped[0].Reason, "公式") {
		t.Errorf("跳过原因没说是公式：%+v", rep.Skipped)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("一条被跳过的改写却动了文件")
	}
	xlsxAssertMtime(t, path, stamp)
}

func TestXlsxPatchStaleAnchorRefuses(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "B2", "旧值"); err != nil {
			t.Fatal(err)
		}
	})
	before, _ := os.ReadFile(path)
	_, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "B2", OldText: "别的会话写的值", NewText: "新值"}})
	if !errors.Is(err, spi.ErrAnchorStale) {
		t.Fatalf("该拒绝并给出 stale：%v", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("stale 拒绝之后文件被改过")
	}
}

func TestXlsxPatchUnknownCellSkips(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "x"); err != nil {
			t.Fatal(err)
		}
	})
	before, _ := os.ReadFile(path)
	stamp := xlsxFreezeMtime(t, path)
	rep, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "C9", NewText: "y"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 0 || !strings.Contains(rep.Skipped[0].Reason, "从未写入") {
		t.Errorf("不存在的格子该跳过并说明：%+v", rep)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("没有落地却写了盘")
	}
	xlsxAssertMtime(t, path, stamp)
}

func TestXlsxPatchMultiSheetNeedsSheetPrefix(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "第一张"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.NewSheet("第二张"); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("第二张", "A1", "第二的内容"); err != nil {
			t.Fatal(err)
		}
	})
	rep, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "A1", NewText: "z"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 0 || !strings.Contains(rep.Skipped[0].Reason, "工作表") {
		t.Errorf("多表时不带表名的锚点该被拒：%+v", rep)
	}
	rep, err = NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "第二张!A1", OldText: "第二的内容", NewText: "改到了"}})
	if err != nil {
		t.Fatalf("带表名的锚点该能用：%v", err)
	}
	if len(rep.Applied) != 1 {
		t.Errorf("没落地：%+v", rep)
	}
	res := xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "改到了") {
		t.Errorf("第二张表的改写没读回来：\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "| z |") {
		t.Error("第一条被拒的改写却落到了第一张表上")
	}
}

func TestXlsxPatchDuplicateAnchorSkipsSecond(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "x"); err != nil {
			t.Fatal(err)
		}
	})
	rep, err := NewXlsxEngine().Patch(path, []spi.Edit{
		{Anchor: "A1", NewText: "第一条"},
		{Anchor: "A1", NewText: "第二条"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 1 || len(rep.Skipped) != 1 {
		t.Errorf("同一格的两条改写不该都进 splice：%+v", rep)
	}
	res := xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "第一条") {
		t.Errorf("落地的是哪一条不确定：\n%s", res.Markdown)
	}
}

func TestXlsxPatchMalformedAnchorSkipsNotErrors(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "x"); err != nil {
			t.Fatal(err)
		}
	})
	rep, err := NewXlsxEngine().Patch(path, []spi.Edit{
		{Anchor: "B", NewText: "y"},
		{Anchor: "3B", NewText: "y"},
		{Anchor: "", NewText: "y"},
		{Anchor: "p:1", NewText: "y"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 0 || len(rep.Skipped) != 4 {
		t.Errorf("畸形锚点该逐条被拒并说明：%+v", rep)
	}
	for _, s := range rep.Skipped {
		if !strings.Contains(s.Reason, "A1 记法") && s.Anchor != "" {
			t.Errorf("原因没告诉用户该怎么写：%+v", s)
		}
	}
}

func TestXlsxPatchTextKeepsStyleAndReadsBack(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "旧文字"); err != nil {
			t.Fatal(err)
		}
	})
	before := xlsxSheetPart(t, path)
	cell := xlsxFirstCell(t, before, "A1")
	rep, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "A1", OldText: "旧文字", NewText: "新文字 | 带竖线"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Applied) != 1 {
		t.Errorf("没落地：%+v", rep)
	}
	after := xlsxSheetPart(t, path)
	xlsxAssertOnlyCellChanged(t, before, after, cell)
	res := xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, `新文字 \| 带竖线`) {
		t.Errorf("改写后的文字没读回来（或没做管道转义）：\n%s", res.Markdown)
	}
	// 下面两步的 OldText 都按网格里渲染出来的样子抄（<br> 与 \|），
	// 因为那才是 agent 手里拿到的文本；比真实值而不还原渲染层，正确的改写会被判成过期。
	rep, err = NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "A1", OldText: `新文字 \| 带竖线`, NewText: "第一行\n第二行"}})
	if err != nil {
		t.Fatalf("抄网格样子做 OldText 校验该通过：%v", err)
	}
	if len(rep.Applied) != 1 {
		t.Errorf("没落地：%+v", rep)
	}
	res = xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "第一行<br>第二行") {
		t.Errorf("换行没按网格口径渲染：\n%s", res.Markdown)
	}
	if _, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "A1", OldText: "第一行<br>第二行", NewText: "收尾"}}); err != nil {
		t.Errorf("多行格的 OldText 校验该通过：%v", err)
	}
	res = xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "| 收尾 |") {
		t.Errorf("最后一条改写没读回来：\n%s", res.Markdown)
	}
}

func TestXlsxWriteRefusesAndSupportsMatches(t *testing.T) {
	e := NewXlsxEngine()
	err := e.Write("| A |\n| - |\n| 1 |", filepath.Join(t.TempDir(), "o.xlsx"), spi.WriteOptions{})
	if !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Fatalf("CapWrite/.xlsx 该给结构性哨兵：%v", err)
	}
	if !strings.Contains(err.Error(), "定点改写") {
		t.Errorf("拒绝原因该指出可用路径：%v", err)
	}
	if e.Supports(spi.CapWrite, spi.ExtXlsx) {
		t.Error("Supports 与 Write 说法不一致：注册表会据此建出一格必败的能力")
	}
	if !e.Supports(spi.CapRead, spi.ExtXlsx) || !e.Supports(spi.CapPatch, spi.ExtXlsx) {
		t.Error("读写两档该都声明支持 .xlsx")
	}
	if e.Supports(spi.CapRead, spi.ExtPdf) {
		t.Error("不该认领 .pdf")
	}
}

// TestXlsxPatchAfterReadAnchorIsSameCell 读出来的坐标与写回去的坐标必须打到同一格。
// 这是本族唯一会让「报告成功、表格没变」成真的地方，值得单独钉一枚。
func TestXlsxPatchAfterReadAnchorIsSameCell(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		rows := [][]any{{"项目", "数量"}, {"键盘", 7}, {"显示器", 2}}
		for i, r := range rows {
			for j, v := range r {
				if err := f.SetCellValue("Sheet1", fmt.Sprintf("%s%d", xlsxColName(j+1), i+1), v); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	res := xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "| 2 | 键盘 | 7 |") {
		t.Fatalf("网格形状不合预期：\n%s", res.Markdown)
	}
	if _, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "B3", OldText: "2", NewText: "99"}}); err != nil {
		t.Fatalf("按网格坐标改写失败：%v", err)
	}
	res = xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "| 3 | 显示器 | 99 |") {
		t.Errorf("B3 打到了别的格：\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "| 2 | 键盘 | 99 |") {
		t.Error("同时改到了 B2")
	}
}

// TestXlsxPatchAnchorCaseAndAbsoluteForm agent 抄的是 Excel 的写法：大小写混着来、
// 带 $ 的绝对引用都可能出现。拒认它们会换来一句「不是单元格坐标」，
// 而那句错误其实是我们这边认不出来，不是用户写错了。
func TestXlsxPatchAnchorCaseAndAbsoluteForm(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", 1); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("Sheet1", "B3", 5); err != nil {
			t.Fatal(err)
		}
	})
	for _, anchor := range []string{"b3", "$B$3", "B$3", "b 3"} {
		if anchor == "b 3" {
			// 带空格的写法不该被当成合法坐标：它更像用户手滑，改成隔壁格才算事故
			rep, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: anchor, NewText: "9"}})
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Applied) != 0 {
				t.Errorf("畸形锚点竟然落地了：%+v", rep)
			}
			continue
		}
		rep, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: anchor, NewText: "7"}})
		if err != nil {
			t.Fatalf("%s 该被认出来：%v", anchor, err)
		}
		if len(rep.Applied) != 1 {
			t.Errorf("%s 没落地：%+v", anchor, rep)
		}
	}
	res := xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "| 3 |  | 7 |") {
		t.Errorf("改写没打到 B3：\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "| 9 |") {
		t.Error("畸形锚点的那条改动了别的格")
	}
}

// TestXlsxSheetPartsResolveFromWorkbookRels 表名→part 只能由工作簿与关系表说了算。
//
// 这份夹具手抄 XML 是有意的：真实包里能出现「第 1 张表落在 sheet5.xml」「绝对路径写法」
// 「chartsheet 也占一个 rId」，而 excelize 写不出这些形状。按 sheetN 猜路径的实现在
// 这个夹具上会当场指错表——读出来是对的、改写打到隔壁，那是最难查的一类事故。
func TestXlsxSheetPartsResolveFromWorkbookRels(t *testing.T) {
	wb := []byte(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
		`<sheets>` +
		`<sheet name="数据" sheetId="1" r:id="rId2"/>` +
		`<sheet name="图表页" sheetId="2" r:id="rId3"/>` +
		`</sheets></workbook>`)
	rel := []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="/xl/worksheets/sheet5.xml"/>` +
		`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/chartsheet" Target="chartsheets/sheet1.xml"/>` +
		`</Relationships>`)
	order, byName, err := xlsxSheetParts(wb, rel)
	if err != nil {
		t.Fatal(err)
	}
	if len(order) != 1 || order[0] != "数据" {
		t.Fatalf("该只认出一张网格表（图表页不是数据表）：%+v", order)
	}
	if got := byName["数据"]; got != "xl/worksheets/sheet5.xml" {
		t.Errorf("part 路径 = %q，期望照抄关系表里的绝对写法（xl/worksheets/sheet5.xml）", got)
	}
}

func TestXlsxReadRejectsNonXlsx(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fake.xlsx")
	if err := os.WriteFile(path, []byte("这不是 zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewXlsxEngine().Read(path, spi.ReadOptions{}); err == nil {
		t.Error("非 zip 内容该报错，不该返回空 Markdown")
	}
	_, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "A1", NewText: "x"}})
	if err == nil {
		t.Error("改写侧同样该报错")
	}
}
