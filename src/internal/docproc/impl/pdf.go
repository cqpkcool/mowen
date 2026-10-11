package impl

import (
	"fmt"
	"strings"

	"github.com/ledongthuc/pdf"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// pdfEngine PDF 的只读实现：文本层逐页提取。
//
// PDF 是排版结果而不是文档结构，没有可寻址的段落/表格，因此 CapPatch 与 CapWrite
// 一律显式返回 ErrUnsupportedCap 而不是「试着改一下」：静默产出一份损坏的 PDF
// 比明说做不到伤害大得多。
type pdfEngine struct{ *spi.BaseEngine }

// NewPDFEngine 只挂 CapRead 一档。
func NewPDFEngine() spi.Engine {
	return &pdfEngine{BaseEngine: spi.NewBaseEngine("native-pdf",
		[]spi.Ext{spi.ExtPdf},
		[]spi.Capability{spi.CapRead},
		nil)}
}

func (e *pdfEngine) Write(md string, dstAbs string, o spi.WriteOptions) error {
	return spi.UnsupportedCap(spi.CapWrite, spi.ExtPdf)
}

func (e *pdfEngine) Patch(fileAbs string, edits []spi.Edit) (*spi.PatchReport, error) {
	return nil, spi.UnsupportedCap(spi.CapPatch, spi.ExtPdf)
}

// Read PDF → Markdown，每页一节。
//
// 扫描件（整页是一张图）没有文本层，提出来就是空的。这里必须把「空」说成结论而不是
// 沉默返回空串——模型拿到空串会当成「这份文档没有内容」并接着往下编。
func (e *pdfEngine) Read(path string, o spi.ReadOptions) (*spi.ReadResult, error) {
	f, r, err := pdf.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开 PDF 失败：%w", err)
	}
	defer f.Close()

	var d noteBag
	total := r.NumPage()
	if o.Anchors {
		d.warn("PDF 没有可寻址的段落结构，锚点无意义（它也不能被定点改写）")
	}
	var b strings.Builder
	emptyPages := 0
	for i := 1; i <= total; i++ {
		if o.MaxBlocks > 0 && i > o.MaxBlocks {
			d.warn("已达 max_blocks=%d 上限，自第 %d 页起未输出", o.MaxBlocks, i)
			break
		}
		text, err := r.Page(i).GetPlainText(nil)
		b.WriteString(fmt.Sprintf("## 第 %d 页\n\n", i))
		if err != nil {
			d.warn("第 %d 页文本层提取失败：%s", i, err)
			b.WriteString("[该页提取失败]\n\n")
			continue
		}
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			emptyPages++
			b.WriteString("[该页没有文本层]\n\n")
			continue
		}
		b.WriteString(normalizePDFText(trimmed) + "\n\n")
	}
	if total > 0 && emptyPages == total {
		d.warn("整份 PDF 都没有文本层：大概率是扫描件或图片型 PDF，需要 OCR 才能取出文字")
	}
	return &spi.ReadResult{
		Markdown: strings.TrimRight(b.String(), "\n") + "\n",
		Engine:   e.Name(),
		Meta: spi.DocMeta{
			Format:   "pdf",
			Blocks:   total,
			Pages:    total,
			Warnings: d.warnings,
		},
	}, nil
}

// normalizePDFText 把提取出的文本流按词补空格。
//
// 文本层里字与字之间的间距是坐标，不是字符：不提这一手会得到「提 取 文 本」旁边
// 挂着「一 段 话」这种每个字都黏在一起的输出。ledongthuc/pdf 已经插了一部分空格，
// 这里只收剩下的连续空白，不重排段落——重排会把表格型 PDF 彻底搅碎。
func normalizePDFText(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}
