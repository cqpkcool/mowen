package impl

// 中文 PDF（CID 子集字体）的提取判据。
//
// 为什么这几条必须有：用户上传的那份简历 PDF 用的就是 CID 子集字体（文件里 668 处 /Font、
// 161 处 /ToUnicode），而整条「上传 PDF → 正文内联给模型」的链就建在「这份字体读得出来」上。
// 这一族失效全是静默的：换一档读者、装配顺序被改、构建关掉 cgo，编译不报错、
// 日志不报错，用户看到的只有一句「我无法读取这份 PDF」（2026-10-22 那次实测就是这样断的）。
//
// 分工（两条判据各自能抓到什么，写清楚免得被当成一条）：
//   - 本文件不挑构建：量的是「交出去的正文要么是真话、要么点名是乱码」，
//     以及「有 ToUnicode 映射时中文必须取出来」；
//   - pdf_cjk_fitz_test.go（带 cgo 标签）直接点 MuPDF 那一档的函数：
//     端到端读一份中文 PDF 时 ledongthuc 会兜底，所以**换不出**「fitz 坏了但测试还绿」——
//     只有绕过回退那一档单独量它，这一档才真的被看着。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// cjkProbeText 夹具正文：中英混排 + 全角标点，长度刻意超过 spi.MangledMinChars(50)。
// 短于那个数，乱码判据按比例算出来的样本没有意义、不会开口，这一条就变成了一条恒真判据。
const cjkProbeText = "资深Java工程师（成都科创智远信息技术有限公司）·物联网平台整体解决方案，" +
	"涵盖架构规划、方案设计、平台开发以及各类硬件设备的标准化接入与协议适配。2018.09-至今"

// buildCIDFontPDF 造一份 Identity-H 的 CID 子集字体单页 PDF。
//
// toUnicode=false 复刻的是「字体没给映射」那一档：正文按 CID 直出，两档读者都只能吐字形编号。
// toUnicode=true 复刻的是用户那份简历的形状：CID 就是码点，另有一张 bfchar 映射表。
//
// 现造而不是把用户那份 1.3MB 文件塞进仓库：那份写着姓名、手机号与邮箱，是别人的个人信息；
// 形状上承重的只有「CID 字体 + 有没有 ToUnicode」这两处。xref 偏移逐字节现算，
// 理由与 e2e/lib/make_pdf.js 相同——抄进来的文件经过一次 CRLF 转换就整体错位。
func buildCIDFontPDF(t *testing.T, toUnicode bool) string {
	t.Helper()
	stream := "BT /F1 12 Tf 72 700 Td <" + utf16BEHex(cjkProbeText) + "> Tj ET"

	touObj, touRef := "", ""
	if toUnicode {
		cmap := buildProbeCMap(cjkProbeText)
		touObj = fmt.Sprintf("8 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(cmap), cmap)
		touRef = "/ToUnicode 8 0 R "
	}

	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R " +
			"/Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type0 /BaseFont /ProbeSans /Encoding /Identity-H " +
			"/DescendantFonts [6 0 R] " + touRef + ">>",
		"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /ProbeSans " +
			"/CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> " +
			"/CIDToGIDMap /Identity /FontDescriptor 7 0 R /DW 1000 >>",
		"<< /Type /FontDescriptor /FontName /ProbeSans /Flags 4 " +
			"/FontBBox [-25 -254 1000 880] /ItalicAngle 0 /Ascent 880 /Descent -254 " +
			"/CapHeight 880 /StemV 93 >>",
	}

	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, 10)
	for i, o := range objs {
		offsets[i+1] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	if touObj != "" {
		offsets[8] = b.Len()
		b.WriteString(touObj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", 9)
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(&b, "%010d 00000 n \n", offsets[i])
	}
	b.WriteString("trailer\n<< /Size 9 /Root 1 0 R >>\nstartxref\n" + itoaPDF(xref) + "\n%%EOF\n")

	path := filepath.Join(t.TempDir(), "cjk-cid.pdf")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatalf("写夹具失败: %v", err)
	}
	return path
}

// buildProbeCMap 写一张 bfchar 形态的 ToUnicode CMap：每枚 CID 一对一映射回码点。
// 这是真实导出器（Word / 浏览器打印）最常用的那种写法。
func buildProbeCMap(text string) string {
	var b strings.Builder
	b.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n")
	b.WriteString("/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n")
	b.WriteString("/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n")
	b.WriteString("1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	rs := []rune(text)
	fmt.Fprintf(&b, "%d beginbfchar\n", len(rs))
	for _, r := range rs {
		b.WriteString("<" + utf16BEHex(string(r)) + "> <" + utf16BEHex(string(r)) + ">\n")
	}
	b.WriteString("endbfchar\nendcmap\n")
	b.WriteString("CMapName currentdict /CMap defineresource pop\nend\nend")
	return b.String()
}

// utf16BEHex 正文 → UniCODE 大端字节串的十六进制写法（CID 字体内容流里的字符串形态）。
func utf16BEHex(s string) string {
	units := utf16.Encode([]rune(s))
	var b strings.Builder
	for _, u := range units {
		fmt.Fprintf(&b, "%04X", u)
	}
	return b.String()
}

func itoaPDF(n int) string { return fmt.Sprintf("%d", n) }

// cjkRunes 数正文里的汉字枚数——「读出来了」这件事在这份夹具上唯一的可数量形态。
func cjkRunes(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			n++
		}
	}
	return n
}

// TestCJKPDFWithToUnicodeYieldsChinese 有映射表的 CID 字体必须交出汉字，而不是字形编号。
//
// 这一条是整条附件链的地基：正文非空且是真话，模型才谈得上「读到这份 PDF」。
func TestCJKPDFWithToUnicodeYieldsChinese(t *testing.T) {
	res, err := NewPDFEngine().Read(buildCIDFontPDF(t, true), spi.ReadOptions{})
	if err != nil {
		t.Fatalf("读中文 PDF 报错（这份夹具是合法 PDF）: %v", err)
	}
	if n := cjkRunes(res.Markdown); n < 20 {
		t.Errorf("汉字只出来 %d 枚，正文：%q", n, firstRunes(res.Markdown, 120))
	}
	if strings.Contains(strings.Join(res.Meta.Warnings, "\n"), spi.MangledTextReason) {
		t.Errorf("明明取出了汉字却报乱码（判据误伤，用户会被引导去 OCR）：warnings=%q", res.Meta.Warnings)
	}
}

// TestCIDFontWithoutToUnicodeIsSaidAloud 没有映射表时，不许把字形编号当正文安静交出去。
//
// 两档读者在这种字体上都会产出**非空**的一堆废字，而下游所有「空才算没内容」的口径都拦不住：
// 上传侧看到 content 非空就放行，模型对着噪声只能编出一份读得通、却没有事实的简历。
// 所以这一档唯一的底线是：判据必须开口，把「这份字体没给映射、要 OCR」说出去。
func TestCIDFontWithoutToUnicodeIsSaidAloud(t *testing.T) {
	res, err := NewPDFEngine().Read(buildCIDFontPDF(t, false), spi.ReadOptions{})
	if err != nil {
		t.Fatalf("读失败: %v", err)
	}
	if !spi.TextLooksMangled(plainPDFBody(res.Markdown)) {
		// 判据认为这份正文是干净的那一支：那汉字就必须真在里面，且不许挂着乱码警告。
		// 按读者构建会走到不同分支，两条分支都量了东西，没有一条是空转。
		if n := cjkRunes(res.Markdown); n < 20 {
			t.Errorf("正文没被判成乱码，汉字却没出来（%d 枚）：%q", n, firstRunes(res.Markdown, 160))
		}
		return
	}
	if !strings.Contains(strings.Join(res.Meta.Warnings, "\n"), spi.MangledTextReason) {
		t.Errorf("字形编号直出、判据也认了乱码，却没写进 warnings（下游会把这堆废字当正文放行）：\n%s\nwarnings=%q",
			firstRunes(res.Markdown, 160), res.Meta.Warnings)
	}
}

// plainPDFBody 从拼装结果里剥掉我们自己加的「## 第 N 页」标题，只留提取到的正文。
// 乱码判据看的就是这份（标题是干净 ASCII，混进去会把噪声占比冲淡）。
func plainPDFBody(md string) string {
	var keep []string
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(line, "## 第 ") || strings.HasPrefix(line, "[该页") {
			continue
		}
		keep = append(keep, line)
	}
	return strings.Join(keep, "\n")
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
