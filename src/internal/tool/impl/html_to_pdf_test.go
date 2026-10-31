package impl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 打印那一手（chromedp 起实例、Page.printToPDF）已搬到 src/internal/htmlprint，
// 它的真实冒烟与纸张判据住在那一包的 htmlprint_test.go。
// 这一包只剩工具该管的三条闸——它们都只需一个绑了工作目录的 ToolContext，
// 且**一条都不必拉起 Chrome**（判据排在浏览器之前，没装 Chrome 的机器也答得出这句话）。

// newPdfCtxDir 沙箱钉在临时目录里的工具上下文，连同那个目录一起返回
// （夹具必须写进工具看得到的那一份工作目录，写进别处就是「测了个没人读的路径」）。
func newPdfCtxDir(t *testing.T) (*services.ToolContext, string) {
	t.Helper()
	dir := t.TempDir()
	return services.New(dir, "w1", "s1", nil, nil, nil), dir
}

// TestHtmlToPdfRejectsNonHtmlInput 输入必须是 .html/.htm：给一份 .txt 要当场拒绝。
//
// 这一条的价值不在扩展名本身，而在它排在打印之前——Chrome 能吃下任何文件，
// 少了这道闸，「把简历模板路径写错成 resume.json」会打出一份内容莫名正确的 PDF。
func TestHtmlToPdfRejectsNonHtmlInput(t *testing.T) {
	ctx, dir := newPdfCtxDir(t)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("不是 HTML"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := NewHtmlToPdfTool().Execute(jsonx.NewObject().Put("path", "notes.txt"), ctx)
	if err != nil {
		t.Fatalf("Execute 不该返回 error（本族约定是错误进回执文本）: %v", err)
	}
	if !strings.Contains(out, "生成失败") || !strings.Contains(out, ".html") {
		t.Fatalf("回执没点名扩展名闸: %q", out)
	}
	if strings.Contains(out, "written") {
		t.Fatalf("被拒绝的输入却报了 written: %q", out)
	}
}

// TestHtmlToPdfRejectsUnknownPaper 非法纸张名报死，而不是静默按 A4 打一份。
//
// 旧形状是「认不出就按 A4」+ 回执写着用户填的名字：那两份文件不是同一件东西。
// 这一条不需要 Chrome——判据必须在起浏览器之前，否则没装 Chrome 的机器上
// 这一格永远测不到（而它恰恰是那种「照样出 PDF、翻开才知道纸不对」的错）。
func TestHtmlToPdfRejectsUnknownPaper(t *testing.T) {
	ctx, dir := newPdfCtxDir(t)
	if err := os.WriteFile(filepath.Join(dir, "in.html"), []byte("<!doctype html><p>x</p>"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := NewHtmlToPdfTool().Execute(
		jsonx.NewObject().Put("path", "in.html").Put("paper", "a3"), ctx)
	if err != nil {
		t.Fatalf("Execute 不该返回 error: %v", err)
	}
	if !strings.Contains(out, "生成失败") {
		t.Fatalf("非法纸张本该报死，回执却是: %q", out)
	}
	for _, want := range []string{"a4", "letter"} {
		if !strings.Contains(out, want) {
			t.Fatalf("报错没点名可选纸张 %q: %q", want, out)
		}
	}
}

// TestHtmlToPdfRejectsNonPdfOutput 输出一律钉在 .pdf：写成 .docx 要拒绝。
//
// PDF 字节挂 .docx 的名字是「双击就打不开」的那种交付件，而回执上会写着 written=true。
func TestHtmlToPdfRejectsNonPdfOutput(t *testing.T) {
	ctx, dir := newPdfCtxDir(t)
	if err := os.WriteFile(filepath.Join(dir, "in.html"), []byte("<!doctype html><p>x</p>"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := NewHtmlToPdfTool().Execute(jsonx.NewObject().
		Put("path", "in.html").Put("out", "out.docx"), ctx)
	if err != nil {
		t.Fatalf("Execute 不该返回 error: %v", err)
	}
	if !strings.Contains(out, "生成失败") || !strings.Contains(out, "pdf") {
		t.Fatalf("非 pdf 输出该被扩展名闸拦下: %q", out)
	}
}
