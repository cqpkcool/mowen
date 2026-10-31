package impl

import (
	"errors"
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

// ErrNoPDFRaster 逐页转图这一档在当前构建里不存在（没有 MuPDF）。
//
// 单独一枚哨兵而不是一句字符串：调用方要能认出「这台机器做不到」与「这份 PDF 坏了」，
// 两者的解法完全不同（前者换构建或换格式，后者换文件）。
// 定义在这一份不带构建标签的文件里：cgo 那一版与纯 Go 那一版共用同一枚，
// 调用方的 errors.Is 才不用按构建条件写两遍。
var ErrNoPDFRaster = errors.New("当前这一版没有带 MuPDF（构建时未启用 cgo），PDF 逐页转图这条路走不了")

// defaultPDFImageDPI 逐页转图时没给 dpi 就用这一个（见 RenderPDFPagesPNG）。
//
// 取 110 而不是屏幕那档 96，也不是印刷那档 300：图是给**视觉模型看**的，
// 再往上字只是更大、字节更多（每张几十 KB 变几 MB），模型读到的信息量并不增加；
// 往下则小字先糊，而简历里最小的一批字正是日期与联系方式那一档。
const defaultPDFImageDPI = 110

func (e *pdfEngine) Write(md string, dstAbs string, o spi.WriteOptions) error {
	return spi.UnsupportedCap(spi.CapWrite, spi.ExtPdf)
}

func (e *pdfEngine) Patch(fileAbs string, edits []spi.Edit) (*spi.PatchReport, error) {
	return nil, spi.UnsupportedCap(spi.CapPatch, spi.ExtPdf)
}

// Read PDF → Markdown，每页一节。
//
// 两档读者：MuPDF（gen2brain/go-fitz）优先，ledongthuc/pdf 兜底。
// 为什么必须有 MuPDF 那一档：ledongthuc 在字体是 CID/Type3 子集、而它没能取到 ToUnicode
// 映射时，会把**字形编号当字节原样吐出来**——产出非空，却一个字都不是原文。
// 实测一份中文简历 PDF：ledongthuc 提 8480 字符里 CJK 占 0.1%、噪声 24.9%（全乱码），
// MuPDF 提 8542 字符里 CJK 占 65.1%、噪声 0%，正文是「RFID 通信中间件 东莞依时利…」。
// 而正常 PDF 换过去只会更好（代码块围栏这类结构也能保住），不是取舍。
//
// 扫描件（整页是一张图）没有文本层，提出来就是空的。这里必须把「空」说成结论而不是
// 沉默返回空串——模型拿到空串会当成「这份文档没有内容」并接着往下编。
func (e *pdfEngine) Read(path string, o spi.ReadOptions) (*spi.ReadResult, error) {
	// ① MuPDF 那一档；它不可用（纯 Go 构建）或打不开这份文件时静默让位给 ②。
	if pages, total, ok := readPDFPagesViaMuPDF(path, o.MaxBlocks); ok {
		return e.finishPDFPages(pages, total, o)
	}
	// ② 回退：ledongthuc。打不开在这里才是错误（MuPDF 已经试过一次且没开口）。
	pages, total, err := readPDFPagesNative(path, o.MaxBlocks)
	if err != nil {
		return nil, err
	}
	return e.finishPDFPages(pages, total, o)
}

// pdfPage 一页的提取结果。
//
// fail 与「正文为空」必须分开：前者是这一页读不动（文件损坏/加密），后者是这一页本来就没字
// （扫描件）。混成一句的话，用户看见「没有文本层」会以为这份 PDF 是图片，而其实是坏了。
type pdfPage struct {
	text string
	fail string
}

// readPDFPagesNative 用 ledongthuc/pdf 逐页取正文（回退那一档）。
func readPDFPagesNative(path string, maxBlocks int) ([]pdfPage, int, error) {
	f, r, err := pdf.Open(path)
	if err != nil {
		return nil, 0, fmt.Errorf("打开 PDF 失败：%w", err)
	}
	defer f.Close()
	total := r.NumPage()
	if maxBlocks > 0 && total > maxBlocks {
		total = maxBlocks
	}
	pages := make([]pdfPage, 0, total)
	for i := 1; i <= total; i++ {
		text, err := r.Page(i).GetPlainText(nil)
		if err != nil {
			pages = append(pages, pdfPage{fail: err.Error()})
			continue
		}
		pages = append(pages, pdfPage{text: text})
	}
	return pages, r.NumPage(), nil
}

// finishPDFPages 把逐页正文拼成 Markdown 并带上所有该说的话。
//
// 两档读者共用这一段，于是「第 N 页」的写法、空页与失败页的措辞、乱码与整份无文本层
// 那两条警告只有一份出处——不会出现「换了引擎，提示语跟着变样」。
func (e *pdfEngine) finishPDFPages(pages []pdfPage, total int, o spi.ReadOptions) (*spi.ReadResult, error) {
	var d noteBag
	if o.Anchors {
		d.warn("PDF 没有可寻址的段落结构，锚点无意义（它也不能被定点改写）")
	}
	if o.MaxBlocks > 0 && total > o.MaxBlocks {
		d.warn("已达 max_blocks=%d 上限，自第 %d 页起未输出", o.MaxBlocks, o.MaxBlocks+1)
	}
	var b strings.Builder
	// plain 只攒各页正文（不含「## 第 N 页」这些我们自己加的标题），供乱码判据看：
	// 标题是干净的 ASCII，混进来会把噪声占比冲淡，判据就钝了。
	var plain strings.Builder
	emptyPages := 0
	for i, p := range pages {
		b.WriteString(fmt.Sprintf("## 第 %d 页\n\n", i+1))
		if p.fail != "" {
			d.warn("第 %d 页文本层提取失败：%s", i+1, p.fail)
			b.WriteString("[该页提取失败]\n\n")
			continue
		}
		trimmed := strings.TrimSpace(p.text)
		if trimmed == "" {
			emptyPages++
			b.WriteString("[该页没有文本层]\n\n")
			continue
		}
		b.WriteString(normalizePDFText(trimmed) + "\n\n")
		plain.WriteString(trimmed)
		plain.WriteString("\n")
	}
	// 乱不乱码必须说出去，不能只把一串噪声交上去：「提取成功」这个结论一旦成立，
	// 下游就会拿它去切块入库、甚至先送大模型整理——模型会把噪声编成读得通却没有事实的段落。
	if spi.TextLooksMangled(plain.String()) {
		d.warn("PDF 字体解码失败：%s", spi.MangledTextReason)
	}
	if total > 0 && emptyPages == total && len(pages) > 0 {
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
