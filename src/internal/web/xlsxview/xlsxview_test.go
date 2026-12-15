package xlsxview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// 造一份真 xlsx（不是手拼 XML 的假夹具）：写值、样式、合并、列宽、行高、隐藏行列、隐藏表。
func makeFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "grid.xlsx")
	f := excelize.NewFile()
	defer f.Close()
	first := f.GetSheetName(0)
	_ = f.SetSheetName(first, "数据表")
	if err := f.SetCellValue("数据表", "A1", "姓名"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("数据表", "B2", 42); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("数据表", "A2", "颖网科技"); err != nil {
		t.Fatal(err)
	}
	// 第 4 行与 C 列都藏着，但各写一个值把已用区撑到那里：隐藏警告才真的有格子可点名。
	if err := f.SetCellValue("数据表", "A4", "隐藏行里"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("数据表", "C2", "隐藏列里"); err != nil {
		t.Fatal(err)
	}
	bold, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true, Color: "1F4E79", Size: 14},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"DDEBF7"}},
		Alignment: &excelize.Alignment{Horizontal: "center"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellStyle("数据表", "A1", "A1", bold); err != nil {
		t.Fatal(err)
	}
	if err := f.MergeCell("数据表", "A1", "B1"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetColWidth("数据表", "A", "A", 24); err != nil {
		t.Fatal(err)
	}
	if err := f.SetRowHeight("数据表", 1, 30); err != nil {
		t.Fatal(err)
	}
	if err := f.SetRowVisible("数据表", 4, false); err != nil {
		t.Fatal(err)
	}
	if err := f.SetColVisible("数据表", "C", false); err != nil {
		t.Fatal(err)
	}
	_, _ = f.NewSheet("隐藏表")
	if err := f.SetSheetVisible("隐藏表", false); err != nil {
		t.Fatal(err)
	}
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadRendersCellsStylesAndMerges(t *testing.T) {
	got, err := Read(makeFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, need := range []string{
		`<div class="xv-book">`, `class="xv-sheet"`, `data-xv-sheet="数据表"`,
		`class="xv-tbl"`, `class="xv-cell"`, `data-xv-ref="A1"`,
		`姓名`, `42`, `颖网科技`, `colspan="2"`, `font-weight:bold`, `text-align:center`,
		`background-color:#DDEBF7`, `color:#1F4E79`,
	} {
		if !strings.Contains(got.HTML, need) {
			t.Errorf("产物缺 %q", need)
		}
	}
	if got.Cells == 0 || got.Words == 0 {
		t.Errorf("格子数/字数没数出来：cells=%d words=%d", got.Cells, got.Words)
	}
	if len(got.Sheets) != 2 {
		t.Fatalf("工作表数期望 2，实际 %d", len(got.Sheets))
	}
	if got.Sheets[0].Name != "数据表" || got.Sheets[0].Rows == 0 || got.Sheets[0].Cols == 0 {
		t.Errorf("第一张表的概况不对：%+v", got.Sheets[0])
	}
	if !got.Sheets[1].Hidden || !strings.Contains(got.HTML, `data-xv-hidden="1"`) {
		t.Errorf("隐藏表没点名：%+v", got.Sheets[1])
	}
	// 隐藏的行列跳过，但警告要说出来，否则「预览里没有」会被当成「文件里没有」。
	var hidRow, hidCol bool
	for _, w := range got.Warnings {
		if strings.Contains(w, "行在文件里被隐藏") {
			hidRow = true
		}
		if strings.Contains(w, "列在文件里被隐藏") {
			hidCol = true
		}
	}
	if !hidRow || !hidCol {
		t.Errorf("隐藏行/列的警告没出：%v", got.Warnings)
	}
}

func TestReadEscapesCellText(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "esc.xlsx")
	f := excelize.NewFile()
	if err := f.SetCellValue("Sheet1", "A1", `<img src=x onerror="alert(1)">`); err != nil {
		t.Fatal(err)
	}
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	f.Close()
	got, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.HTML, `<img src=x`) || strings.Contains(got.HTML, `onerror="alert(1)"`) {
		t.Error("格子的文本没转义：外部文件内容拼进了 HTML")
	}
	if !strings.Contains(got.HTML, "&lt;img") {
		t.Error("转义后的文本没落进格子")
	}
}

func TestCssColorAcceptsOnlyHex(t *testing.T) {
	cases := map[string]string{
		"1F4E79":   "#1F4E79",
		"#FF0000":  "#FF0000",
		"FF1F4E79": "#1F4E79",
		"red":      "",
		"auto":     "",
		"#12345":   "",
		"url(x)":   "",
	}
	for in, want := range cases {
		if got := cssColor(in); got != want {
			t.Errorf("cssColor(%q)=%q，期望 %q", in, got, want)
		}
	}
}

func TestOwnsAndReadRejectOtherExtensions(t *testing.T) {
	for _, p := range []string{"a.xlsx", "a.xlsm", "a.xlt", "a.xltm", "a.xlam", "a.xls"} {
		if !Owns(p) {
			t.Errorf("Owns(%q) 应为真", p)
		}
	}
	for _, p := range []string{"a.docx", "a.xlsb", "a.csv", "a"} {
		if Owns(p) {
			t.Errorf("Owns(%q) 应为假", p)
		}
	}
	if _, err := Read("nope.docx"); err == nil {
		t.Error("非 Excel 扩展名没被拒绝")
	}
}

func TestLegacyXlsUsesTheOnlyBiffReader(t *testing.T) {
	// 盘上那份真 BIFF8 夹具；不在盘上就跳过（不许拿伪造的 .xls 当证据）。
	p := filepath.Join("..", "..", "..", "..", "e2e", "fixtures", "layout_legacy.xls")
	if _, err := os.Stat(p); err != nil {
		t.Skip("仓库里的 .xls 夹具不在盘上")
	}
	got, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.HTML, `class="xv-book xv-legacy"`) || !strings.Contains(got.HTML, "ws-sheet") {
		t.Error("旧版 .xls 没走上 BIFF8 转画那一路")
	}
	if len(got.Warnings) == 0 || !strings.Contains(got.Warnings[0], "BIFF8") {
		t.Errorf("转画没在警告里点名：%v", got.Warnings)
	}
	if len(got.Sheets) == 0 {
		t.Error("转画没带出工作表名单")
	}
}
