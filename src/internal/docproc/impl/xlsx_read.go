// xlsx → Markdown：每张工作表一节网格。
package impl

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/xuri/excelize/v2"
)

type xlsxEngine struct{ *spi.BaseEngine }

// NewXlsxEngine 原生 Excel 引擎：读走 excelize 的显示值，改写走字节级 splice。
//
// 一台引擎占五形（xlsx/xlsm/xlt/xltm/xlam）：它们是同一套 OOXML 包，读侧与 splice 侧走的
// 是那两条完全相同的路（部件名 xl/workbook.xml、xl/sharedStrings.xml 在宏与模板里一字不差），
// 而 vbaProject.bin 由字节级 splice 原样带着走——excelize 的整包重写才会掉宏，这里不重写。
func NewXlsxEngine() spi.Engine {
	return &xlsxEngine{spi.NewBaseEngine("native-xlsx",
		[]spi.Ext{spi.ExtXlsx, spi.ExtXlsm, spi.ExtXlt, spi.ExtXltm, spi.ExtXlam},
		[]spi.Capability{spi.CapRead, spi.CapPatch},
		nil)}
}

// Write 显式不支持：整表重写会掉公式、合并单元格与条件格式，宁可拒也不产出「看着像表」的文件。
func (e *xlsxEngine) Write(md, dstAbs string, o spi.WriteOptions) error {
	return xlsxUnsupportedWrite()
}

// Read 每张表一段网格，行列头把单元格坐标摆出来。
//
// 坐标必须可见，因为 xlsx 的锚点就是坐标：别的格式用 <!--p:12--> 注释标块，
// 而网格里「第 3 行第 2 列」没有注释可挂——把行列头去掉，读出来的 Markdown 就是一份
// 无法被定点改写的材料。
func (e *xlsxEngine) Read(inAbs string, o spi.ReadOptions) (*spi.ReadResult, error) {
	f, err := excelize.OpenFile(inAbs)
	if err != nil {
		return nil, fmt.Errorf("打开 Excel 失败（不是有效的 Excel 包 .xlsx/.xlsm/.xlt/.xltm/.xlam，或它是 .xls 旧二进制格式）：%w", err)
	}
	defer f.Close()

	var d noteBag
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("这份工作簿里没有工作表")
	}
	var formula map[string]bool
	if order, byName, err := xlsxSheetPathsOf(inAbs); err == nil {
		formula = xlsxFormulaSheets(inAbs, order, byName)
	}
	if o.Anchors {
		d.warn("xlsx 的锚点就是单元格坐标（如 B3；多表写成 工作表名!B3），坐标已随网格的行列头给出，不再另插注释")
	}

	var b strings.Builder
	rowsTotal := 0
	truncated := false
	for _, name := range sheets {
		if truncated {
			break
		}
		rows, err := f.GetRows(name)
		if err != nil {
			d.warn("工作表 %s 读取失败：%s", name, err)
			continue
		}
		width := 0
		nonEmpty := 0
		for _, r := range rows {
			if len(r) > width {
				width = len(r)
			}
			if xlsxRowContent(r) {
				nonEmpty++
			}
		}
		fmt.Fprintf(&b, "## 工作表：%s\n\n", name)
		if width == 0 || nonEmpty == 0 {
			b.WriteString("（该工作表没有内容）\n\n")
			continue
		}
		if formula[name] {
			d.warn("工作表 %s 含公式单元格：网格里的值是缓存结果。定点改写会拒绝这些格（改值会让公式失效）", name)
		}
		b.WriteString(xlsxHeaderRow(width))
		for i, r := range rows {
			if !xlsxRowContent(r) {
				continue // 空行不占上限也不渲染：行号照常报出，跳行看得见
			}
			if o.MaxBlocks > 0 && rowsTotal >= o.MaxBlocks {
				d.warn("已达 max_blocks=%d 上限，工作表 %s 自第 %d 行起未输出", o.MaxBlocks, name, i+1)
				truncated = true
				break
			}
			rowsTotal++
			b.WriteString(xlsxGridRow(i+1, r, width))
		}
		b.WriteString("\n")
	}
	return &spi.ReadResult{
		Markdown: strings.TrimRight(b.String(), "\n") + "\n",
		Engine:   e.Name(),
		Meta: spi.DocMeta{
			Format:   "xlsx",
			Blocks:   rowsTotal,
			Sheets:   sheets,
			Warnings: d.warnings,
		},
	}, nil
}

// xlsxHeaderRow 列母表头 + Markdown 的分隔行。
func xlsxHeaderRow(width int) string {
	var head, sep strings.Builder
	head.WriteString("| 行/列 ")
	sep.WriteString("| --- ")
	for j := 1; j <= width; j++ {
		head.WriteString("| " + xlsxColName(j) + " ")
		sep.WriteString("| --- ")
	}
	head.WriteString("|\n")
	sep.WriteString("|\n")
	return head.String() + sep.String()
}

func xlsxGridRow(rowNum int, cells []string, width int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "| %d ", rowNum)
	for j := 1; j <= width; j++ {
		v := ""
		if j <= len(cells) {
			v = cells[j-1]
		}
		sb.WriteString("| " + xlsxCellToMD(v) + " ")
	}
	sb.WriteString("|\n")
	return sb.String()
}

func xlsxRowContent(r []string) bool {
	for _, v := range r {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// xlsxColName 1→A、26→Z、27→AA。
// 与改写侧的 parseXlsxRef 共用同一套记法：读出来的列名和写回去的坐标必须一字不差。
func xlsxColName(i int) string {
	var s []byte
	for i > 0 {
		i--
		s = append([]byte{byte('A' + i%26)}, s...)
		i /= 26
	}
	return string(s)
}
