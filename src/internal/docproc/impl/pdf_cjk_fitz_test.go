//go:build cgo && !nocgo

package impl

// MuPDF 那一档**自己**必须把中文读出来。
//
// 为什么必须绕过 pdfEngine.Read 单独点它：Read 的第一档失败会静默让位给 ledongthuc，
// 于是端到端读一份带 ToUnicode 的中文 PDF 永远是绿的——fitz 整档坏掉（依赖被摘、
// 构建标签写错、fitz.New 打不开文件）在这条路上量不出来，而它一旦坏了，
// 用户那份真实简历（CID 子集字体、没有可用映射表的那一类）就从「读得出」变成「一堆废字」。
// 这一档只有直接点函数才看得见。
//
// 文件带 cgo 标签：纯 Go 构建里这一档本来就不存在（见 pdf_fitz_nocgo.go），
// 那一档的底线判据在 pdf_cjk_test.go 里，不挑构建。

import (
	"testing"
)

func TestMuPDFTierReadsChineseCIDSubsetOnItsOwn(t *testing.T) {
	path := buildCIDFontPDF(t, true)
	pages, total, ok := readPDFPagesViaMuPDF(path, 0)
	if !ok {
		t.Fatalf("MuPDF 这一档没把这份中文 PDF 打开（ok=false）：它会静默让位给回退，"+
			"真实世界没有映射表的那一类字体就只剩废字。检查 go-fitz 依赖与 %s 的构建标签。",
			"pdf_fitz.go")
	}
	if total != 1 {
		t.Fatalf("页数不对：期望 1，实际 %d", total)
	}
	if len(pages) != 1 {
		t.Fatalf("页数组长度与 total 不符：%d", len(pages))
	}
	if pages[0].fail != "" {
		t.Fatalf("这一页读失败：%s", pages[0].fail)
	}
	if n := cjkRunes(pages[0].text); n < 20 {
		t.Errorf("MuPDF 只读出 %d 枚汉字，正文：%q", n, firstRunes(pages[0].text, 120))
	}
}
