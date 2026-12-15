package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/pptxview"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// filesPptxView 首页 tab 版 pptx 预览端点：GET /:id/files/pptx-view?path=<相对工作区路径>。
//
// 与办公窗（files/doc-layout）是两条互不相干的链：办公窗那条三形共用
// wordproc/sheetproc/slideproc 的版式读数并带写侧；这一条只服务「按 PowerPoint 白底外观
// 重做的 pptx 预览」，读者是 pptxview 这个独立包（直接解 OPC 包），既不复用 slideproc，
// 也不带任何写侧。路径沙箱与体积闸仍复用 docTarget / maxFileReadBytes，不在这里另起一套。
func (h *FileHandler) filesPptxView(c *services.Ctx) error {
	abs, rel, info := h.docTarget(c)
	if info.Size() > maxFileReadBytes {
		panic(common.ErrBadRequest("演示文稿过大，不支持预览（上限 8MB）: " + rel))
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".pptx") {
		panic(common.ErrBadRequest("这一格只预览 .pptx: " + rel))
	}
	got, rerr := pptxview.Read(abs)
	if rerr != nil {
		panic(common.ErrBadRequest("pptx 预览解析失败: " + rerr.Error() + " : " + rel))
	}
	data := jsonx.NewObject()
	data.Put("path", rel)
	data.Put("html", got.HTML)
	data.Put("warnings", got.Warnings)
	data.Put("words", got.Words)
	data.Put("slides", got.Slides)
	canvas := jsonx.NewObject()
	canvas.Put("w", got.Canvas.W)
	canvas.Put("h", got.Canvas.H)
	data.Put("canvas", canvas)
	c.Ok(data)
	return nil
}
