package impl

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// finishPDFPages 是 MuPDF 与 ledongthuc 两档读者共用的拼装段，
// 于是「第 N 页」的写法、空页/失败页的措辞、以及那几条警告只有一份形状需要钉。
//
// 这些用例不碰真 PDF：拼装段只认 ([]pdfPage, total) 这一个入参，两档读者各自负责取页。

func newPDFEngineForPages(t *testing.T) *pdfEngine {
	t.Helper()
	e, ok := NewPDFEngine().(*pdfEngine)
	if !ok {
		t.Fatal("NewPDFEngine 返回的不是 *pdfEngine")
	}
	return e
}

// 空页与失败页必须说成两句话：前者是「这一页本来没字」（扫描件），后者是「这一页读不动」（文件坏了）。
// 混成一句，用户会以为自己那份 PDF 是图片，而其实是损坏或加密的。
func TestFinishPDFPagesKeepsEmptyAndFailedApart(t *testing.T) {
	e := newPDFEngineForPages(t)
	res, err := e.finishPDFPages([]pdfPage{{text: "有字"}, {text: "   "}, {fail: "stream corrupt"}}, 3, spi.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Markdown, "## 第 1 页") || !strings.Contains(res.Markdown, "有字") {
		t.Errorf("有字那页没正常拼进去：%q", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "[该页没有文本层]") {
		t.Errorf("空页应标「没有文本层」：%q", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "[该页提取失败]") {
		t.Errorf("失败页应标「提取失败」：%q", res.Markdown)
	}
	joined := strings.Join(res.Meta.Warnings, "\n")
	if !strings.Contains(joined, "第 3 页文本层提取失败") || !strings.Contains(joined, "stream corrupt") {
		t.Errorf("失败原因没带页号与根因：%q", joined)
	}
	if strings.Contains(joined, "整份 PDF 都没有文本层") {
		t.Errorf("三页里有一页有字，不该报整份无文本层：%q", joined)
	}
}

// 整份无文本层（扫描件）要说成结论，不能沉默给空串——模型拿到空串会当成「这份文档没有内容」往下编。
func TestFinishPDFPagesReportsAllPagesEmpty(t *testing.T) {
	e := newPDFEngineForPages(t)
	res, err := e.finishPDFPages([]pdfPage{{text: ""}, {text: "  \n "}}, 2, spi.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(res.Meta.Warnings, "\n")
	if !strings.Contains(joined, "整份 PDF 都没有文本层") || !strings.Contains(joined, "OCR") {
		t.Errorf("扫描件应报「整份无文本层」并指向 OCR：%q", joined)
	}
}

// max_blocks 上限那条警告：页数被截断这件事必须写进正文元信息，
// 否则下游拿到半份 PDF 却以为读全了（少掉的往往正是关键那几页）。
func TestFinishPDFPagesWarnsOnBlockCap(t *testing.T) {
	e := newPDFEngineForPages(t)
	res, err := e.finishPDFPages([]pdfPage{{text: "一"}, {text: "二"}}, 9, spi.ReadOptions{MaxBlocks: 2})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(res.Meta.Warnings, "\n")
	if !strings.Contains(joined, "max_blocks=2") {
		t.Errorf("页数超出上限却没告警（total=9, max=2）：%q", joined)
	}
	if res.Meta.Pages != 9 || res.Meta.Blocks != 9 {
		t.Errorf("Pages/Blocks 应报真实总页数 9：pages=%d blocks=%d", res.Meta.Pages, res.Meta.Blocks)
	}
	if strings.Count(res.Markdown, "## 第") != 2 {
		t.Errorf("只该输出 2 页：%q", res.Markdown)
	}
}

// 乱码警告：两档读者都可能吐出字形编号（纯 Go 构建下只有 ledongthuc，本就没有 MuPDF 那档），
// 这道守卫必须留在共用段里，不能只挂在某一档上。
func TestFinishPDFPagesWarnsWhenMangled(t *testing.T) {
	e := newPDFEngineForPages(t)
	var garbled strings.Builder
	for i := 0; i < 120; i++ {
		if i%10 < 5 {
			garbled.WriteRune(rune(0x80 + i%0x20))
		} else {
			garbled.WriteRune(rune('A' + i%26))
		}
	}
	res, err := e.finishPDFPages([]pdfPage{{text: garbled.String()}}, 1, spi.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(res.Meta.Warnings, "\n")
	if !strings.Contains(joined, spi.MangledTextReason) {
		t.Errorf("乱码没告警（下游会拿它去切块入库、还会先送大模型整理）：%q", joined)
	}
}
