package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/docxview"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// filesDocxView 首页 tab 版 docx 预览端点：GET /:id/files/docx-view?path=<相对工作区路径>。
//
// 这一条与办公窗（files/doc-layout）是**两条互不相干的链**：办公窗那一条三形共用
// wordproc/sheetproc/slideproc 的版式读数并带写侧；这一条只服务「按 Word 白底外观重做的
// docx 预览」，读者是 docxview 这个独立包（直接解 OPC 包），既不复用 wordproc，也不带任何写侧。
// 路径沙箱与体积闸仍复用 docTarget / maxFileReadBytes，不在这里另起一套。
func (h *FileHandler) filesDocxView(c *services.Ctx) error {
	abs, rel, info := h.docTarget(c)
	if info.Size() > maxFileReadBytes {
		panic(common.ErrBadRequest("文档过大，不支持预览（上限 8MB）: " + rel))
	}
	ext := strings.ToLower(rel)
	if !strings.HasSuffix(ext, ".docx") {
		panic(common.ErrBadRequest("这一格只预览 .docx: " + rel))
	}
	got, rerr := docxview.Read(abs)
	if rerr != nil {
		panic(common.ErrBadRequest("docx 预览解析失败: " + rerr.Error() + " : " + rel))
	}
	data := jsonx.NewObject()
	data.Put("path", rel)
	data.Put("html", got.HTML)
	data.Put("warnings", got.Warnings)
	data.Put("words", got.Words)
	data.Put("font", got.Font)
	data.Put("size", got.Size)
	page := jsonx.NewObject()
	page.Put("w", got.Page.W)
	page.Put("h", got.Page.H)
	page.Put("mt", got.Page.MT)
	page.Put("mr", got.Page.MR)
	page.Put("mb", got.Page.MB)
	page.Put("ml", got.Page.ML)
	data.Put("page", page)
	c.Ok(data)
	return nil
}
