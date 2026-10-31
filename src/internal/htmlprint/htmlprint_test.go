package htmlprint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// findPrintBrowser 本机拿来实跑 Print 的那一枚：直调真判据，不另列一份候选。
//
// 判据自己列一份安装位清单的话，改次序时这枚测试不会红——它就成了只量「能不能打」的哨兵，
// 而这一族真正会坏的是「用的是哪一枚」。
func findPrintBrowser() (string, Source) {
	return ResolvePrintBrowser()
}

// sampleHTML 一份符合本层口径的输入：单文件、样式全内联、@page A4、零外链。
const sampleHTML = `<!doctype html><html><head><meta charset="utf-8"><style>
@page { size: A4; margin: 12mm }
body { font-family: "Microsoft YaHei", sans-serif; color: #222 }
h1 { color: #1565c0 }
</style></head><body>
<h1>张三 · 后端工程师</h1>
<p>教育经历、工作经历、项目经验若干。</p>
<p>第二页用来验证多页打印。</p>
</body></html>`

// TestPrintSmoke 真实拉起本机那枚浏览器，把一份内联样式 HTML 打印成 PDF 字节。
//
// 这是简历链路 resume.html → resume.pdf 那一步的端到端冒烟：打印出来的字节必须是合法 PDF
// （以 %PDF 开头、体积合理），且**回执必须点名实际用了哪一枚**——常量式的引擎名
// 会让捆绑件与本机 Chrome 打出的两份 PDF 在账面上长一个样。
// 本机既无捆绑件也无系统浏览器时跳过（CI 不一定带浏览器）。
func TestPrintSmoke(t *testing.T) {
	path, src := findPrintBrowser()
	if path == "" {
		t.Skip("本机既无随包捆绑的浏览器也无 Chrome/Chromium，跳过真实打印冒烟（设 " +
			EnvBrowserOverride + " 可指定一枚）")
	}

	htmlPath := filepath.Join(t.TempDir(), "in.html")
	if err := os.WriteFile(htmlPath, []byte(sampleHTML), 0644); err != nil {
		t.Fatal(err)
	}

	pdf, engine, err := Print(htmlPath, Options{Paper: "a4", Background: true})
	if err != nil {
		t.Fatalf("Print 失败: %v", err)
	}
	if engine.Source != src {
		t.Fatalf("回执说用了 %s，判据算出的是 %s（哪一档由 discover 定）", engine.Source, src)
	}
	if engine.Path == "" {
		t.Fatal("回执没点名那枚二进制的路径，出错时没有起手线索")
	}
	if !strings.HasPrefix(string(pdf[:5]), "%PDF") {
		t.Fatalf("输出不是合法 PDF（前缀=%q）", string(pdf[:min(20, len(pdf))]))
	}
	if len(pdf) < 500 {
		t.Fatalf("PDF 体积过小（%d 字节），可能打印了空白页", len(pdf))
	}
}

// TestPrintRejectsUnknownPaper 非法纸张名必须当场报死，而且**不许先拉起浏览器**。
//
// 旧形状是「认不出的纸张静默按 A4 打」，回执上却写着用户填的那个名字——那一份 PDF 与
// 用户以为的那一份不是同一件东西。判据必须排在浏览器之前：否则测这一条要装 Chrome，
// 而这恰恰是没装 Chrome 时最该给出的那句错误。
func TestPrintRejectsUnknownPaper(t *testing.T) {
	htmlPath := filepath.Join(t.TempDir(), "in.html")
	if err := os.WriteFile(htmlPath, []byte(sampleHTML), 0644); err != nil {
		t.Fatal(err)
	}
	_, _, err := Print(htmlPath, Options{Paper: "a3", Background: true})
	if err == nil {
		t.Fatal("纸张 a3 不在取值域里，Print 却成功了（静默回落＝旧行为）")
	}
	if !strings.Contains(err.Error(), "a4") || !strings.Contains(err.Error(), "letter") {
		t.Fatalf("报错没点名可选纸张：%v", err)
	}
}

// TestPaperSizeBlankIsA4 留空走缺省 a4，且 a4/letter 两档的尺寸不能互换。
//
// 8.27×11.69 是模板里 @page{size:A4} 的同一份事实；抄错成 8.3×11.7 时
// PreferCSSPageSize 会让 CSS 赢，边缘多出一页空白——所以这一条按值钉，不按名字钉。
func TestPaperSizeBlankIsA4(t *testing.T) {
	for _, tc := range []struct {
		in         string
		w, h       float64
		wantErrMut bool
	}{
		{in: "", w: paperA4W, h: paperA4H},
		{in: "a4", w: paperA4W, h: paperA4H},
		{in: "A4", w: paperA4W, h: paperA4H}, // 大小写已在调用方收过，这层也认：判据不能比上游严
		{in: "letter", w: paperLetterW, h: paperLetterH},
	} {
		w, h, err := paperSize(tc.in)
		if err != nil {
			t.Fatalf("paperSize(%q) 失败: %v", tc.in, err)
		}
		if w != tc.w || h != tc.h {
			t.Fatalf("paperSize(%q) = %v×%v，想要 %v×%v", tc.in, w, h, tc.w, tc.h)
		}
	}
	if paperA4W == paperLetterW || paperA4H == paperLetterH {
		t.Fatal("两档纸张尺寸没有区别——A4/letter 的常量被抄成同一个值")
	}
}

// TestPapersIsTheOnlyDomain Papers() 是本层纸张取值域的唯一出处：
// 面板下拉、工具 schema 与这里的判据必须同一份，两处各列一份就会一处多一档。
func TestPapersIsTheOnlyDomain(t *testing.T) {
	got := Papers()
	want := []string{"a4", "letter"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Papers() = %v，想要 %v", got, want)
	}
	for _, p := range want {
		if !IsPaper(p) {
			t.Fatalf("IsPaper(%q) 说没有这一档", p)
		}
	}
	if IsPaper("a3") || IsPaper("") {
		t.Fatal("IsPaper 把不在取值域的东西认成了合法纸张")
	}
}

// TestConsoleHookNeededOnlyOnWindows consoleHookNeeded 的两态，外加「非 windows 不许挂」的理由。
//
// 判据只有一枚宿主事实（goos），用例能构造出两态，不必真起浏览器。
// 非 windows 那一条不是形式主义：ModifyCmdFunc 整份替换掉库默认的 allocateCmdOptions，
// Linux 那份里有 Pdeathsig=SIGKILL（父死则浏览器跟着死），换掉就是把这条兜底丢了，
// 而换回来的 subproc.NoConsole 在那边是个空函数。
func TestConsoleHookNeededOnlyOnWindows(t *testing.T) {
	if !consoleHookNeeded("windows") {
		t.Fatal("windows 说不需要挂钩子：黑窗体那一处又回到「靠调用方记得住」")
	}
	for _, goos := range []string{"linux", "darwin", "freebsd", ""} {
		if consoleHookNeeded(goos) {
			t.Errorf("consoleHookNeeded(%q) = true：那边会连带丢掉库默认那份（Linux 的 Pdeathsig 就在里面）", goos)
		}
	}
}

// TestPrintWiresTheConsoleHook Print 起手必须把黑窗体那一条挂上（源码围栏）。
//
// 为什么不靠行为测：真判据要一张 GUI 子系统的父进程才量得出（go test 自己就挂在控制台上，
// 子进程只是继承那张看不见窗的旧控制台，两态不可分辨），那一格在
// noconsole_windows_test.go 里用 FreeConsole 那条腿单独跑。这一格管的是**接法**：
// 产品那条链路上「挂不挂」由 consoleHookNeeded 说了算，而它收的是 runtime.GOOS。
//
// 整行点名，理由与 TestPrintWiresTheThreeTiers 同一条（变异实测过：只查函数名时，
// 把守卫写成 `if false && …` 或 `… && false` 照样绿，函数名一个都没少）。
func TestPrintWiresTheConsoleHook(t *testing.T) {
	code := stripLineComments(mustRead(t, "htmlprint.go"))
	lines := strings.Split(code, "\n")
	// 1) Print 的传参：整行唯一一次，宿主事实是 runtime.GOOS 而不是常量 "windows"。
	if got := countTrimmedLine(lines, "opts := browserOpts(path, consoleHookNeeded(runtime.GOOS))"); got != 1 {
		t.Fatalf("Print 里 browserOpts 那一行命中 %d 次，想要 1 次：黑窗体那一条的起手参数不再是 GOOS 现算", got)
	}
	// 2) 钩子必须待在守卫里面一行，不能被挂到守卫外（挂外面＝非 windows 也整份换掉库默认那份）。
	guard, hook := -1, -1
	for i, ln := range lines {
		switch strings.TrimSpace(ln) {
		case "if withConsoleHook {":
			guard = i
		case "opts = append(opts, chromedp.ModifyCmdFunc(subproc.NoConsole))":
			hook = i
		}
	}
	if guard < 0 || hook < 0 {
		t.Fatalf("守卫行（%d）或挂钩子那行（%d）没整行认出来：这一族的两条承重接法被改了形状", guard, hook)
	}
	if hook != guard+1 {
		t.Fatalf("钩子在第 %d 行、守卫在第 %d 行：中间隔了东西，守卫已经管不到它", hook, guard)
	}
	// 3) 全局只挂一处：两处各挂一遍＝一处改了另一处没改，而这一层的全部理由就是不允这个。
	if got := strings.Count(code, "chromedp.ModifyCmdFunc("); got != 1 {
		t.Fatalf("ModifyCmdFunc 出现 %d 次，想要 1 次", got)
	}
}

// countTrimmedLine 数「剥掉首尾空白后与 want 逐字节相同」的行数。
//
// 按整行比而不是 Contains：Contains 的话 `browserOpts(path, false)` 那种传参写错的形状
// 也能靠半句混过去，而这一族要的恰恰是「传进去的就是那一枚判据」。
func countTrimmedLine(lines []string, want string) int {
	n := 0
	for _, ln := range lines {
		if strings.TrimSpace(ln) == want {
			n++
		}
	}
	return n
}
