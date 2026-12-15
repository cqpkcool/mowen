// 旧版 .xls（BIFF8 复合文档）的转画适配器。
//
// 仓库里只有 sheetproc 那一路自己写的 BIFF8 读者认这一形；excelize 打不开 .xls，
// 本包不为一种旧二进制再抄一台 2000 行的记录解析器。所以这一形借它的版式网格，
// 包一层 xv-legacy 外壳后用 32-xlsx-view.css 换成白底 Excel 皮——读侧只有这一处例外，
// OOXML 五形仍走 render.go 自己的逐格读数，不碰 sheetproc.Render。
package xlsxview

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/sheetproc"
)

func readLegacy(abs string) (*Result, error) {
	got, err := sheetproc.Render(abs, sheetproc.Options{MaxRows: MaxRows, MaxCols: MaxCols})
	if err != nil {
		return nil, fmt.Errorf("旧版 .xls 转画失败：%w", err)
	}
	out := &Result{
		HTML:     `<div class="xv-book xv-legacy">` + got.HTML + `</div>`,
		Cells:    got.Cells,
		Warnings: append([]string{"旧版 .xls（BIFF8）由仓库里唯一的二进制读者转画；样式与合并按它读出的为准。"}, got.Warnings...),
	}
	for _, s := range got.Sheets {
		out.Sheets = append(out.Sheets, SheetBrief{
			Name:         s.Name,
			Rows:         s.Rows,
			Cols:         s.Cols,
			Hidden:       s.Hidden,
			Frozen:       s.Frozen,
			FrozenAnchor: s.FrozenAnchor,
			Truncated:    s.Truncated,
			TruncRow:     s.TruncRow,
			TruncCol:     s.TruncCol,
		})
	}
	return out, nil
}
