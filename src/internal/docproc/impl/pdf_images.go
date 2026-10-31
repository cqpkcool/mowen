//go:build cgo && !nocgo

package impl

// PDF 逐页转图（MuPDF 那一档）。
//
// 与 pdf_fitz.go 同一档引擎（go-fitz / MuPDF），只是那一档取的是**正文**，这一档取的是**页面像素**。
// 为什么两条都要：正文那一档在「字体没有 ToUnicode 映射」时会吐乱码，而页面图没有这个前提——
// 模型看的是图，字是图上的画。给模型生成 HTML 时看图比看乱码正文可靠得多。
//
// 本文件不需要 import "C"：那份补 __intrinsic_setjmpex 的汇编已由同包 pdf_fitz.go 带进编译，
// 这里只需要 fitz 的 Go 侧 API；但构建条件必须与它一致（cgo && !nocgo），
// 否则 CGO_ENABLED=0 时会去链一个没有静态库的包。

import (
	"fmt"

	fitz "github.com/gen2brain/go-fitz"
)

// RenderPDFPagesPNG 把一份 PDF 逐页渲成 PNG 字节，返回 (页面图, 这份的总页数, 错误)。
//
// 为什么收字节而不是收路径：调用方手上拿的是上传件在内存里的那份（multipart 已经读出来了），
// 再落一次临时盘只是多一次「用完要删」的簿记。fitz.NewFromMemory 与 New 走同一条解码路。
//
// 三个返回值而不是两个：maxPages 会截断，而「这份一共几页」是回执里必须说清的一件事
// （只回前 N 页的图，调用方会以为这份就 N 页，于是回执说漏了剩下的那些页）。
func RenderPDFPagesPNG(data []byte, dpi float64, maxPages int) ([][]byte, int, error) {
	if len(data) == 0 {
		return nil, 0, fmt.Errorf("这份 PDF 是空的（0 字节）")
	}
	doc, err := fitz.NewFromMemory(data)
	if err != nil {
		return nil, 0, fmt.Errorf("打开 PDF 失败（可能不是 PDF 或已损坏）：%w", err)
	}
	defer doc.Close()
	total := doc.NumPage()
	if total <= 0 {
		return nil, 0, fmt.Errorf("这份 PDF 一页都没有：%w", err)
	}
	want := total
	if maxPages > 0 && want > maxPages {
		want = maxPages
	}
	d := dpi
	if d <= 0 {
		d = defaultPDFImageDPI
	}
	out := make([][]byte, 0, want)
	for i := 0; i < want; i++ {
		b, perr := doc.ImagePNG(i, d)
		if perr != nil {
			return nil, total, fmt.Errorf("第 %d 页转图失败：%w", i+1, perr)
		}
		out = append(out, b)
	}
	return out, total, nil
}
