package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/web/xlsxview"
)

// filesXlsxView 首页 tab 版 Excel 预览端点：GET /:id/files/xlsx-view?path=<相对工作区路径>。
//
// 与办公窗（files/doc-layout）是两条互不相干的链：办公窗那条三形共用
// wordproc/sheetproc/slideproc 的版式读数并带写侧；这一条只服务「按 Excel 白底外观重做的
// 预览」，读者是 xlsxview 这个独立包（OOXML 五形自己逐格读数，旧 .xls 借唯一那台 BIFF8
// 读者转画），既不复用 sheetproc.Render 画 OOXML，也不带任何写侧。
// 路径沙箱与体积闸仍复用 docTarget / maxFileReadBytes，不在这里另起一套。
func (h *FileHandler) filesXlsxView(c *services.Ctx) error {
	abs, rel, info := h.docTarget(c)
	if info.Size() > maxFileReadBytes {
		panic(common.ErrBadRequest("表格过大，不支持预览（上限 8MB）: " + rel))
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".xlsx") &&
		!strings.HasSuffix(strings.ToLower(rel), ".xlsm") &&
		!strings.HasSuffix(strings.ToLower(rel), ".xlt") &&
		!strings.HasSuffix(strings.ToLower(rel), ".xltm") &&
		!strings.HasSuffix(strings.ToLower(rel), ".xlam") &&
		!strings.HasSuffix(strings.ToLower(rel), ".xls") {
		panic(common.ErrBadRequest("这一格只预览 Excel 的六形（.xlsx/.xlsm/.xlt/.xltm/.xlam/.xls）: " + rel))
	}
	got, rerr := xlsxview.Read(abs)
	if rerr != nil {
		panic(common.ErrBadRequest("Excel 预览解析失败: " + rerr.Error() + " : " + rel))
	}
	data := jsonx.NewObject()
	data.Put("path", rel)
	data.Put("html", got.HTML)
	data.Put("warnings", got.Warnings)
	data.Put("words", got.Words)
	data.Put("cells", got.Cells)
	var sheets []any
	for _, s := range got.Sheets {
		o := jsonx.NewObject()
		o.Put("name", s.Name)
		o.Put("rows", s.Rows)
		o.Put("cols", s.Cols)
		o.Put("hidden", s.Hidden)
		o.Put("frozen", s.Frozen)
		o.Put("frozenAnchor", s.FrozenAnchor)
		o.Put("truncated", s.Truncated)
		o.Put("truncRow", s.TruncRow)
		o.Put("truncCol", s.TruncCol)
		sheets = append(sheets, o)
	}
	data.Put("sheets", sheets)
	c.Ok(data)
	return nil
}
