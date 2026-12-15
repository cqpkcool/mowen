// Package xlsxview 把一份 Excel 工作簿画成「首页标签式 Excel 预览」用的白底网格 HTML。
//
// 与办公窗那条 files/doc-layout 是两条互不相干的链：那条三形共用 sheetproc 的版式读者并带写侧，
// 这一条只服务按 Excel 白底外观重做的预览。新版 OOXML 五形由本包自己借 excelize 的读侧 API
// 逐格取数、逐格取样式，产出的是本包自己的 xv-* 那套 DOM；旧版 .xls 二进制没有 OOXML 读者，
// 由 legacy.go 借仓库里唯一的 BIFF8 读者转画一次（两种来源在出口处同形，前端只认 xv-*）。
package xlsxview

import "fmt"

// SheetBrief 一张工作表的概况：底部表签那排与状态栏「第 n 张」照它画。
type SheetBrief struct {
	Name         string
	Rows         int
	Cols         int
	Hidden       bool
	Frozen       bool
	FrozenAnchor string
	Truncated    bool
	TruncRow     int
	TruncCol     int
}

// Result 一次读取的产物。
// HTML 是一整棵 <div class="xv-book"> 里的 N 枚 <section class="xv-sheet">；
// 格子里文件自带的衣服（列宽/行高/字体/底色/边框/对齐）一律是 inline style，
// chrome 那一层（行列坐标槽、格线、白纸身份）归 CSS 分片，两边不许互相猜。
// Words 是所有格子里能看见的字符数，Cells 是画出来的格数，Warnings 原样递到状态栏提示条。
type Result struct {
	HTML     string
	Sheets   []SheetBrief
	Cells    int
	Words    int
	Warnings []string
}

// Warn 记一条读侧说明。与其余两族同一条理由：前端只拿得到这一份产出，
// 警告没处去就等于没说——「预览里没有」和「文件里本来就没有」在页面上长得一模一样。
func (r *Result) Warn(f string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(f, args...))
}
