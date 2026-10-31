//go:build !cgo || nocgo

package impl

// 纯 Go 构建（CGO_ENABLED=0 或 -tags nocgo）下没有 MuPDF，PDF 逐页转图这一档不存在。
//
// 与 pdf_fitz_nocgo.go 同一条规矩：带 //go:build cgo 的文件配一个不带标签的孪生文件，
// 这样「关掉 CGO 也要建得出」这条底线不需要每个调用方自己记得。
//
// 这里**必须回错而不是回空**：空图列表会被上游当成「这份 PDF 没有页」，于是去调模型时
// 一张图都不带，模型凭空编一份 HTML——那是一条比「明说做不到」糟得多的静默失败。
// 哨兵 ErrNoPDFRaster 与 cgo 那一版共用（定义在 pdf.go，不带构建标签），
// 调用方据此把「这台机器做不到」与「这份 PDF 坏了」分开。

// RenderPDFPagesPNG 见 cgo 那一版；本构建下恒定回 ErrNoPDFRaster。
func RenderPDFPagesPNG(data []byte, dpi float64, maxPages int) ([][]byte, int, error) {
	return nil, 0, ErrNoPDFRaster
}
