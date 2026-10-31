package tplimport

// source_test.go：「文档 → HTML」那四条路的围栏（2026-10-23 起）。
//
// 这一族刻意不碰真 PDF / 真 docx：排版引擎与 MuPDF 各有自己的测试，这一族要钉的是**路由**
// ——哪一枚扩展名走哪一条路、走不通时那句报错点名的是哪一件事。真去渲一份 PDF 的话，
// 这一族会变成「MuPDF 还好不好」的探针，而那不是它的职责。
//
// 三条最容易漂的地方各有一例：
//  1. KindOf 与 handler 的 resumeTplExts 是两张表（跨语言围栏另有一例把它们对齐）；
//  2. PDF 那一趟**不许**在没有视觉输入时静默改成「不带图发一次」（不带图＝模型凭空编）；
//  3. 模型返回的 HTML 常带 ```html 围栏，剥不剥、怎么剥（只认开头那一种）。

import (
	"errors"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/docproc"
)

// srcStub 记录这一趟发出去的请求（断言「图有没有带上」用）。
type srcStub struct {
	req  *clientmodel.ChatRequest
	body string
	err  error
	// calls 被叫了几次（「HTML 那一趟一个模型请求都不该发」就靠它量）。
	calls int
}

func (s *srcStub) Chat(req *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
	s.calls++
	s.req = req
	if s.err != nil {
		return nil, s.err
	}
	return &clientmodel.ChatResponse{Content: s.body}, nil
}

// TestSourceKindOfEveryCase 扩展名 → 路。大小写不敏感那几枚单列：Windows 另存出来的
// 常是 .DOCX / .PDF，按字面比会把一份完全合规的文档拒掉，而用户看不出差别在哪。
func TestSourceKindOfEveryCase(t *testing.T) {
	cases := []struct {
		name string
		want Kind
	}{
		{"a.html", KindHTML}, {"a.HTM", KindHTML}, {"dir.name/a.htm", KindHTML},
		{"a.pdf", KindPDF}, {"a.PDF", KindPDF},
		{"a.docx", KindDocx}, {"a.DOCX", KindDocx},
		{"a.pptx", KindPptx}, {"a.PPTX", KindPptx},
		{"a.ppt", KindPPTLegacy}, {"a.PPT", KindPPTLegacy},
		{"a.txt", KindUnknown}, {"noext", KindUnknown}, {"", KindUnknown},
	}
	for _, c := range cases {
		if got := KindOf(c.name); got != c.want {
			t.Fatalf("KindOf(%q)=%q，要 %q", c.name, got, c.want)
		}
	}
}

// TestSourceKindLabel 认不出来的类型也要有一句人话（进报错与回执，不能是空串）。
func TestSourceKindLabel(t *testing.T) {
	for _, k := range []Kind{KindHTML, KindDocx, KindPptx, KindPDF, KindPPTLegacy, KindUnknown} {
		if strings.TrimSpace(k.Label()) == "" {
			t.Fatalf("类型 %q 没有名字", k)
		}
	}
}

// TestSourceHTMLPassthrough HTML 那一趟：原样采用，一个模型请求都不发。
//
// 「原样」是这一条路的存在理由：它本来就是 HTML，转一道只是给用户平添一次「被改写」的风险。
func TestSourceHTMLPassthrough(t *testing.T) {
	st := &srcStub{}
	raw := "<!DOCTYPE html><html><body><h1>张三</h1></body></html>"
	got, err := ToHTML(st, ToHTMLRequest{Name: "resume.html", Raw: []byte(raw)})
	if err != nil {
		t.Fatalf("HTML 不该出错：%v", err)
	}
	if got.HTML != raw {
		t.Fatalf("HTML 应原样采用，got=%q", got.HTML)
	}
	if got.Kind != KindHTML || st.calls != 0 {
		t.Fatalf("HTML 不调模型：kind=%q calls=%d", got.Kind, st.calls)
	}
	if strings.TrimSpace(got.Route) == "" {
		t.Fatalf("回执里那句 Route 不能是空的")
	}
}

// TestSourceEmptyRejected 空文档：报死而不是交一份空 HTML 给下游整理。
func TestSourceEmptyRejected(t *testing.T) {
	if _, err := ToHTML(&srcStub{}, ToHTMLRequest{Name: "a.html", Raw: nil}); err == nil {
		t.Fatalf("空文档该报死")
	}
}

// TestSourceUnknownExtRejected 认不出的扩展名：报错要点名那一枚扩展名与「只收这四种」。
func TestSourceUnknownExtRejected(t *testing.T) {
	_, err := ToHTML(&srcStub{}, ToHTMLRequest{Name: "简历.txt", Raw: []byte("x")})
	if err == nil {
		t.Fatalf("不认的扩展名该报死")
	}
	if !strings.Contains(err.Error(), ".txt") {
		t.Fatalf("报错要点名那一枚扩展名：%q", err)
	}
}

// TestSourceLegacyPPTRejected 旧版 .ppt：这一层没有读者，报错必须指一条解法（另存为 .pptx）。
// 只说「不支持」＝用户只会看到「这个文件选不了」，看不出差在哪一步。
func TestSourceLegacyPPTRejected(t *testing.T) {
	_, err := ToHTML(&srcStub{}, ToHTMLRequest{Name: "deck.ppt", Raw: []byte("x")})
	if err == nil {
		t.Fatalf("旧版 .ppt 该报死")
	}
	if !strings.Contains(err.Error(), ".pptx") {
		t.Fatalf("报错要指一条解法（另存为 .pptx）：%q", err)
	}
}

// TestSourcePDFNeedsVision PDF 那一趟在模型不开视觉输入时报死。
//
// ⚠ 这一条是**不许静默降级**的钉子：不带图发一次，模型只能凭文件名编一份 HTML，
// 那是一条没有回执的编造——用户拿到的是一份跟他那份文档毫无关系的模板，且没有任何报错。
func TestSourcePDFNeedsVision(t *testing.T) {
	_, err := ToHTML(&srcStub{}, ToHTMLRequest{
		Name: "cv.pdf", Raw: []byte("%PDF-1.4 fake"),
		SupportsImages: false,
	})
	if err == nil {
		t.Fatalf("没有视觉输入时 PDF 那一趟该报死")
	}
	if !strings.Contains(err.Error(), "视觉") {
		t.Fatalf("报错要点名「视觉输入」这件事：%q", err)
	}
}

// TestSourcePDFNoClient 没有模型客户端时同样报死（PDF 那一趟必须调模型）。
func TestSourcePDFNoClient(t *testing.T) {
	if _, err := ToHTML(nil, ToHTMLRequest{Name: "cv.pdf", Raw: []byte("%PDF-1.4 fake"),
		SupportsImages: true}); err == nil {
		t.Fatalf("没有客户端时 PDF 那一趟该报死")
	}
}

// TestSourcePDFBrokenFile 不是 PDF 的字节：底层（MuPDF 或缺 MuPDF）回错，这一层原样往上递，
// 不改成「转不出来就退回原文」——把一份读不动的字节交给下游整理，得到的是照着乱码整理出的模板。
func TestSourcePDFBrokenFile(t *testing.T) {
	_, err := ToHTML(&srcStub{}, ToHTMLRequest{
		Name: "cv.pdf", Raw: []byte("this is definitely not a pdf"),
		SupportsImages: true,
	})
	if err == nil {
		t.Fatalf("坏 PDF 该报死")
	}
	// 没带 MuPDF 的构建会回 ErrNoPDFRaster——那是「这台机器做不到」，同样不许放行。
	if errors.Is(err, docproc.ErrNoPDFRaster) {
		return
	}
	if !strings.Contains(err.Error(), "PDF") {
		t.Fatalf("报错要点名是 PDF 那一趟出的错：%q", err)
	}
}

// TestSourceStripHTMLFence 围栏只认「以 ``` 开头」这一种。
//
// 正文里出现 ``` 是别的意思（代码块）：按「第一次出现的位置」切会把一份带代码示例的
// 简历拦腰截断——宁可留着围栏让下游的判据点名，也不要误切。
func TestSourceStripHTMLFence(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"```html\n<h1>a</h1>\n```", "<h1>a</h1>"},
		{"```\n<h1>a</h1>\n```", "<h1>a</h1>"},
		{"<h1>a</h1>", "<h1>a</h1>"},
		{"<pre><code>```go\nx\n```</code></pre>", "<pre><code>```go\nx\n```</code></pre>"},
		{"```", ""},
	}
	for _, c := range cases {
		if got := stripHTMLFence(c.in); got != c.want {
			t.Fatalf("stripHTMLFence(%q)=%q，要 %q", c.in, got, c.want)
		}
	}
}

// TestSourceStripInlineImages 内联 base64 图必须被抹掉，且 src 属性不许被撑坏。
//
// 这一条是「PPT 那条路真的走得通」的前提：一份演示文稿转出来的 HTML 常是好几 MB 的 base64，
// 而整理那一趟要把整份 HTML 送进提示词（上限 512KB）——不抹就是一句用户无从下手的「文档太大」。
func TestSourceStripInlineImages(t *testing.T) {
	in := `<img src="data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==">` +
		`<div style="background:url(data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD)"></div>`
	out, n := stripInlineImages(in)
	if n != 2 {
		t.Fatalf("抹掉了 %d 处，要 2 处", n)
	}
	if strings.Contains(out, "base64,") {
		t.Fatalf("base64 那段没抹干净：%q", out)
	}
	if !strings.Contains(out, `src="data:,"`) || !strings.Contains(out, `url(data:,)`) {
		t.Fatalf("src / url 被撑坏了（要留下一个不渲染但合法的占位）：%q", out)
	}
	if got, _ := stripInlineImages("<p>没有图</p>"); got != "<p>没有图</p>" {
		t.Fatalf("没有图时不该改字节：%q", got)
	}
}

// TestSourceEnsureHTMLDoc 排版引擎给的是片段 ⇒ 补成整份；已经是整份的不重复套一层。
func TestSourceEnsureHTMLDoc(t *testing.T) {
	frag := `<div class="wp-doc"><p>张三</p></div>`
	got := ensureHTMLDoc(frag, "Word 文档")
	if !strings.Contains(got, "<!DOCTYPE html>") || !strings.Contains(got, frag) {
		t.Fatalf("片段要补成整份文档：%q", got)
	}
	if strings.Count(strings.ToLower(got), "<html") != 1 {
		t.Fatalf("<html> 只能有一层：%q", got)
	}
	full := "<!DOCTYPE html><html><body>x</body></html>"
	if ensureHTMLDoc(full, "t") != full {
		t.Fatalf("已是整份的原样过")
	}
	// 标题里那几个字要转义：不转义会把整份文档的结构撑坏（进 <title> 的那串来自文件名）。
	if !strings.Contains(ensureHTMLDoc(frag, "a<b>&c"), "&lt;b&gt;") {
		t.Fatalf("标题要转义：%q", ensureHTMLDoc(frag, "a<b>&c"))
	}
}

// TestSourcePDFUserPrompt 页面数那一句：截了页必须点名「共几页、只给了前几页」，
// 否则模型会以为这份就这几页，回执里也就跟着说漏了剩下的那些页。
func TestSourcePDFUserPrompt(t *testing.T) {
	full := pdfUserPrompt("cv.pdf", 3, 3, "")
	if strings.Contains(full, "只给了前") {
		t.Fatalf("没截页时不该说「只给了前」：%q", full)
	}
	cut := pdfUserPrompt("cv.pdf", 3, 20, "保留双栏")
	if !strings.Contains(cut, "20") || !strings.Contains(cut, "只给了前 3 页") {
		t.Fatalf("截了页要点名总数与截断：%q", cut)
	}
	if !strings.Contains(cut, "保留双栏") {
		t.Fatalf("用户那句要求要进提示词：%q", cut)
	}
	if !strings.Contains(pdfUserPrompt("cv.pdf", 3, 3, "  "), "没写") {
		t.Fatalf("没写要求时要说明按原样还原：%q", pdfUserPrompt("cv.pdf", 3, 3, "  "))
	}
}
