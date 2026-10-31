// Package htmlprint 把一份「单文件、样式内联」的 HTML 无头打印成 PDF 字节。
//
// 为什么从 tool/impl/html_to_pdf.go 里搬出来住在这一层：同一手活现在有两个读者——
// LLM 侧的 html_to_pdf 工具，与画布侧的「文档转换」节点（它不调 LLM，直接按节点配置转）。
// 两处各写一遍 chromedp 的那串旗标，就会有一处改了另一处没改（打印参数是那种
// 「改了照样出 PDF、只有翻开才知道纸不对」的东西，靠人记得住是不现实的）。
//
// 四条承重口径，改这一层前先读：
//  1. 强制 headless + no-sandbox，自起自收，不复用 nuphus 的共享浏览器：
//     那个是给「可见式浏览器自动化」用的，而打印必须无头且不能碰共享标签页的状态。
//  2. 输入必须是单文件、样式内联的 HTML（外链 CDN/字体/图片在没网的机器上就是白页），
//     这一层不判、也判不出来——判据在调用方（简历模板那 9 套本身就是按这条写的）。
//  3. 三档都找不到浏览器时当场返回点名**每一处试过的位置**的错误，不产出半份文件：
//     静默产出一份空白 PDF 比报错坏得多（画布验收节点读回来只会看到「文件存在」）。
//     点名而不是只说「没装 Chrome」：正常流程用的是**包里那枚 chrome-headless-shell**，
//     找不到的话用户该去查的是交付包，不是去装 Chrome（次序与判据见 discover.go）。
//  4. 起浏览器那一手必须抢在 Windows 给它配控制台之前把窗口掐掉（见 consoleHookNeeded）：
//     交付出去的 server.exe 是 GUI 子系统，捆绑的 chrome-headless-shell.exe 是 CONSOLE 子系统，
//     父方名下没有控制台可继承，于是 Windows 现场给孩子新建一张**可见黑窗**。
//     「无头」只管渲染，不管窗口——这一条不在 chromedp 的旗标里，只能自己挂。
package htmlprint

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

// paperA4W/A4H 与 letter 的纸张尺寸（英寸）：Chrome 的 PrintToPDF 收的就是英寸。
// A4 取 8.27×11.69（不是四舍五入的 8.3×11.7）：模板里的 @page{size:A4} 与这份数值
// 对不上时，PreferCSSPageSize 会让 CSS 那边赢，边缘就会出现「多一页空白」。
const (
	paperA4W, paperA4H         = 8.27, 11.69
	paperLetterW, paperLetterH = 8.5, 11.0
)

// DefaultPaper 没指定纸张时的取值（与 html_to_pdf 工具当年的缺省一致）。
const DefaultPaper = "a4"

// printTimeout 一次打印最多等多久。120 秒是「冷启动 Chrome + 导航 + 渲染 + 打印」的宽裕上限；
// 它是一条逃生口：Chrome 卡住时调用方不能被一起拖死。
const printTimeout = 120 * time.Second

// renderSettle 导航之后额外稳一手的时间：load 事件不等于 CSS @page 与内联样式都算到位。
const renderSettle = 600 * time.Millisecond

// Options 一次打印的参数。
type Options struct {
	// Paper 纸张名，取值域见 Papers()；留空按 DefaultPaper（a4）。非法值由调用方先拦
	// （这一层不做静默回落：拿着非法纸张打出一份 A4，回执上却写着用户填的那个名字，是骗人）。
	Paper string
	// Background 是否连同 CSS 背景色/背景图一起打印。简历模板的分栏底色靠这一格。
	Background bool
}

// Papers 支持的纸张名（面板下拉与工具 schema 的取值域，唯一出处）。
func Papers() []string { return []string{"a4", "letter"} }

// IsPaper 入参是否是受支持的纸张名（大小写与空白已在调用方收过）。
func IsPaper(p string) bool {
	for _, v := range Papers() {
		if v == p {
			return true
		}
	}
	return false
}

// Print 拉起一个独立的无头浏览器，导航到本地 HTML，打印成 PDF 字节返回。
//
// 只返回字节和引擎身份、不落盘：写哪儿、叫什么名、要不要过沙箱，是调用方的事（工具要过工作
// 目录沙箱，节点要按 outName 拼名字，两处不同但打印参数必须相同）。
//
// 用哪一枚二进制由 discover.go 那三档定（显式覆盖 → 随包捆绑 → 系统浏览器），
// 返回的 Engine 就是**实际跑起来的那一枚**的身份——回执上不写常量，
// 否则「捆绑件 156」与「本机 Chrome 144」打出来的两份 PDF 在账面上长一个样。
func Print(htmlPath string, o Options) ([]byte, Engine, error) {
	pw, ph, err := paperSize(o.Paper)
	if err != nil {
		return nil, Engine{}, err
	}
	path, src := ResolvePrintBrowser()
	if refusesChromedpDiscovery(runtime.GOOS, path) {
		// 三档全空时把空路径交给 chromedp 自己发现＝绕过我们的候选表去撞 Edge（它的 Windows 清单里有）。
		// 当场点名每一处试过的位置、一个进程都不起。
		return nil, Engine{Source: src}, noBrowserError(envSnapshot())
	}
	// 身份里的版本现读（见 readBrowserVersion）：这一层不存第二份版本表，抄一份就会
	// 变成「回执写着 156、其实跑的是 144」那种假线索。
	engine := Engine{Path: path, Source: src, Version: readBrowserVersion(path)}

	opts := browserOpts(path, consoleHookNeeded(runtime.GOOS))
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()

	runCtx, cancelRun := context.WithTimeout(browserCtx, printTimeout)
	defer cancelRun()

	// file:// 加上绝对路径：Windows 下 D:\a\b.html → file:///D:/a/b.html，
	// 冒号不转义（Chrome 认 /D:/ 这种盘符写法），只把反斜杠换成斜杠。
	url := "file:///" + strings.ReplaceAll(filepath.ToSlash(htmlPath), "\\", "/")

	var buf []byte
	err = chromedp.Run(runCtx,
		chromedp.Navigate(url),
		chromedp.Sleep(renderSettle),
		chromedp.ActionFunc(func(c context.Context) error {
			data, _, e := page.PrintToPDF().
				WithPrintBackground(o.Background).
				WithPaperWidth(pw).
				WithPaperHeight(ph).
				WithMarginTop(0).WithMarginBottom(0).WithMarginLeft(0).WithMarginRight(0).
				WithPreferCSSPageSize(true).
				Do(c)
			if e != nil {
				return e
			}
			buf = data
			return nil
		}),
	)
	if err != nil {
		// 空路径＝本层三档都没撞到，此时 chromedp 自己去发现也大概率撞不到（两串候选位置重叠）。
		// 把库那句 "chrome not found" 换成我们那份点名清单：mac/linux 上 chromedp 认得
		// /Applications 那种位置而我们的候选表不认，所以只有**真失败**时才改用这句。
		if engine.Path == "" {
			return nil, engine, noBrowserError(envSnapshot())
		}
		return nil, engine, fmt.Errorf("调用 %s 打印失败（用的人话名见回执 engine 字段，路径 %s）：%w",
			engineLabel(engine), engine.Path, err)
	}
	if len(buf) == 0 {
		return nil, engine, fmt.Errorf("%s 没有返回任何 PDF 数据", engineLabel(engine))
	}
	common.LogOf("HtmlPrint").Infof("已用 %s 把 %s 打印成 %d 字节 PDF", engine.Mark(), htmlPath, len(buf))
	return buf, engine, nil
}

// browserOpts 起一枚浏览器所需的那一串 chromedp 选项，Print 与「量黑窗体」那格测试共用同一份。
//
// 为什么要单列出来：判黑窗体的尺子必须能跑「挂钩子/不挂钩子」两条腿，而两条腿除了那一个钩子
// 之外必须**逐字节相同**（否则「不挂」那条腿红了，红的是别处的差异，不是这一处）。
// withConsoleHook 因此是这一族唯一的差分轴，也是它允许出现 false 的唯一地方——
// Print 传的是 consoleHookNeeded(runtime.GOOS)，windows 上恒为 true（由围栏整行钉住，见 htmlprint_test.go）。
func browserOpts(path string, withConsoleHook bool) []chromedp.ExecAllocatorOption {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("no-first-run", true),
		chromedp.Flag("no-default-browser-check", true),
	)
	// 空路径只可能出现在非 windows（那一态仍交给 chromedp 自己发现，见 refusesChromedpDiscovery）。
	if path != "" {
		opts = append(opts, chromedp.ExecPath(path))
	}
	// 黑窗体那一条（口径 4）：chromedp v0.16.0 起手不设 SysProcAttr（allocate.go:183 只在
	// modifyCmdFunc 非空时才碰那把 cmd，否则走库自己的 allocateCmdOptions），所以这一处的
	// 起手权要用 ModifyCmdFunc 收回来自我们的 NoConsole。
	if withConsoleHook {
		opts = append(opts, chromedp.ModifyCmdFunc(subproc.NoConsole))
	}
	return opts
}

// refusesChromedpDiscovery windows 上「三档全空」那一态必须拒绝把发现权交回 chromedp。
//
// 理由不是风格：chromedp v0.16.0 的 Windows 清单里有 msedge，空 ExecPath 等于让它去撞 Edge，
// 而这一族的裁定是「不调用 Edge」（2026-10-25）。候选表是我们自己列的那份，落空就该报死，
// 不该由一个不随我们改的依赖补一枚我们不要的浏览器——那还会把引擎身份写成 system/Edge。
//
// 非 windows 仍交给它发现：那边的清单没有 Edge，而 /Applications 那类位置只有库自己认得
// （本层候选表在 mac/linux 上只剩 PATH 里那几枚裸名）。纯函数：两份宿主事实递进来，用例能构造出这一态。
func refusesChromedpDiscovery(goos, path string) bool {
	return goos == "windows" && strings.TrimSpace(path) == ""
}

// consoleHookNeeded 哪一些宿主要把「起子进程时不配控制台」这一步挂进 chromedp 的起手。
//
// 只有 windows 需要，而且**非 windows 上挂了是纯亏**：ModifyCmdFunc 是整份替换库默认的
// allocateCmdOptions，那份在 Linux 上设 Pdeathsig=SIGKILL（父进程死了浏览器跟着死），
// 换掉就等于把这条兜底丢了；而 subproc.NoConsole 在非 windows 上是空实现，
// 亏掉真东西、换回一个空操作。darwin/其它系统的默认同样是空函数（allocate_other.go），
// 但判据按「哪一台宿主会丢东西」给，不按「当前恰好跑在哪一台」给，
// 下一个平台差异出现时这句话说的仍然是真话。
//
// 纯函数：宿主事实递进来，用例能构造出两态，不必真起一枚浏览器。
func consoleHookNeeded(goos string) bool { return goos == "windows" }

// engineLabel 错误文案里那枚浏览器的人话名：宁可写「随包捆绑的浏览器」也不能只说 Chrome，
// 用户按这句话去找 Chrome 就找错方向了。
func engineLabel(e Engine) string {
	switch e.Source {
	case SourceBundled:
		return "随包捆绑的浏览器"
	case SourceExplicit:
		return "显式指定的浏览器"
	default:
		return "本机浏览器"
	}
}

// envSnapshot 一次成单取一份环境变量快照，判据与回执念的是同一份事实。
//
// 单取一次的另一个理由：systemBrowserCandidates 里每个 env 都要拼路径，
// 反复读 os.Getenv 会让「试过哪些地方」在一条错误里出现两个版本。
//
// 只取这两枚：候选表现在只用 USERPROFILE 拼 Chrome/Chromium 的用户级安装位
// （PROGRAMFILES 那几枚原先只服务 Edge，Edge 出局后它们没有下一个读者）。
// 下一个读者出现时再加回来，别留一份没人读的 env 在快照里冒充事实。
func envSnapshot() map[string]string {
	keys := []string{"USERPROFILE", EnvBrowserOverride}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		out[k] = os.Getenv(k)
	}
	return out
}

// paperSize 纸张名 → 英寸尺寸；留空走缺省，非法名当场报死（错误里点名可选值）。
func paperSize(paper string) (float64, float64, error) {
	switch strings.ToLower(strings.TrimSpace(paper)) {
	case "", DefaultPaper:
		return paperA4W, paperA4H, nil
	case "letter":
		return paperLetterW, paperLetterH, nil
	}
	return 0, 0, fmt.Errorf("纸张 %q 不支持（可选 %s）", paper, strings.Join(Papers(), " / "))
}
