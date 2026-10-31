//go:build cgo && !nocgo

// MuPDF 那一档 PDF 读者（pdfEngine.Read 的第 ① 档，ledongthuc 是第 ② 档回退）。
//
// 为什么需要它：ledongthuc/pdf 在字体是 CID/Type3 子集、而它没能取到 ToUnicode 映射时，
// 会把字形编号当字节原样吐出来——产出非空，却一个字都不是原文。MuPDF 是实测唯一把这类
// 字体的 ToUnicode 真正用起来的那一档：同一份中文简历 PDF，ledongthuc 提 8480 字符里
// CJK 占 0.1%、噪声 24.9%（全乱码），MuPDF 提 8542 字符里 CJK 占 65.1%、噪声 0%,
// 正文是「RFID 通信中间件 东莞依时利…」。正常 PDF 换过去只会更好（代码块围栏这类
// 结构也保得住），不是取舍。
//
// 本文件带 import "C" 的唯一目的，是把同目录的 pdf_fitz_setjmp_windows.S 带进编译——
// 那段汇编补的是 Windows+MinGW 链接 MuPDF 静态库时缺的 __intrinsic_setjmpex。
// 没有 cgo 文件在包里，那个 .S 不会被编；有了它，谁编这个包都会自动带上。
//
// 注意 import "C" 的上方不能紧跟任何注释：cgo 会把紧邻它的注释（无论 /* */ 还是 //）
// 剥掉注释符后原样交给 C 编译器，写中文说明会在那里报 C 语法错。所以这句提醒只能写在文件头。

package impl

import "C"

import (
	fitz "github.com/gen2brain/go-fitz"
)

// readPDFPagesViaMuPDF 用 MuPDF 逐页取正文；ok=false 表示这一档不可用或这份它没读成，
// 调用方据此回退到 ledongthuc。
//
// 半途失败一律整份让位，不返回「前几页 MuPDF + 后几页 ledongthuc」的拼盘：
// 两档的行文与断行规则不同，拼出来的正文看起来连贯，其实换过引擎，用户无从判断哪半可信。
func readPDFPagesViaMuPDF(path string, maxBlocks int) ([]pdfPage, int, bool) {
	doc, err := fitz.New(path)
	if err != nil {
		return nil, 0, false
	}
	defer doc.Close()

	total := doc.NumPage()
	if total <= 0 {
		return nil, 0, false
	}
	want := total
	if maxBlocks > 0 && want > maxBlocks {
		want = maxBlocks
	}
	pages := make([]pdfPage, 0, want)
	for i := 0; i < want; i++ {
		text, err := doc.Text(i)
		if err != nil {
			return nil, 0, false
		}
		pages = append(pages, pdfPage{text: text})
	}
	return pages, total, true
}
