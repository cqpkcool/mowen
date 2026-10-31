// discover.go：打印用哪一枚浏览器二进制，由这一层定。
//
// 为什么要有这一层（P1 的落点）：PDF 那条出口以前只认「本机装得上的 Chrome」，
// 于是同一份模板在不同机器上由不同代次的浏览器打印——分页、字体回退、行距都跟着漂，
// 而回执上写的是常量 "headless-chrome"，看不出漂没漂。交付包里现在带着一枚
// 版本钉死的 chrome-headless-shell（120 MB 的 zip / 282 MB 解包，随包 copy 进
// `<数据根>\chrome-headless-shell-win64\`），正常流程只该用它：逼真输出要的
// 是**可复现**，不是「这台机器上恰好有个 Chrome」。
//
// 次序三档，前一档找不到才落到后一档：
//  1. 显式覆盖（env）——排查问题时要能强行指定一枚，这一档排在捆绑件之前是刻意的；
//  2. 随包捆绑的那一枚——正常流程的默认；
//  3. 系统浏览器——**应急回退**，不是并列的正常出口。用到它 PDF 照样出得来，
//     但引擎身份会如实写成 system/*，读回执的人能一眼看出这台机器没按正常流程走。
//
// 一条硬规矩：**打印侧不再读 NUPHUS_CHROME_PATH**。那枚键的另一个读者
// （tool/nuphus 那 23 个浏览器工具）要的是**有头**窗口，而 chrome-headless-shell
// 开不出可见窗口——两族共用一个旋钮，指过去就把那一族打死。
//
// 可测性口径（照 config.defaultRootDir 与 common.ThrowawayBuildDir 那两处的形状）：
// 判据都是纯函数，四份宿主事实（exe 路径、临时目录、env、文件是否存在）全从外面递进来，
// 测试不需要真装一个浏览器，也不需要真去跑一次 --version。
package htmlprint

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

// EnvBrowserOverride 显式指定打印用哪一枚浏览器二进制的 env 键（取值域：可执行文件的绝对路径）。
//
// 它取代的是打印侧原来那个 NUPHUS_CHROME_PATH 读者位；新键只管这一族，
// 名字里不许再挂 nuphus——挂上了就又是两个读者的同一个旋钮。
const EnvBrowserOverride = "MOWEN_PRINT_BROWSER_PATH"

// dataRootName 数据根那个目录名。
//
// 与 config.defaultRootName 同值（那边是 `const defaultRootName = ".mowen"`）。
// 这里**不回链 config**：htmlprint 是叶子包，让它依赖 config 等于把配置服务、
// 那套 .properties 缺省表和一堆 DAO 初始化拖进打印链路；而这一层要的只是一段目录名。
// 两处同值由 discover_test.go 的静态格钉住——改那边不改这里的代价是一条红测试，
// 而不是「包里的浏览器永远读不到、静默退回系统 Chrome」。
const dataRootName = ".mowen"

// bundledShellDir 捆绑浏览器在数据根下的目录名。
//
// 这个值**不是本地审美**：Chrome for Testing 那个 zip 的根目录就叫这个名字，
// 打包脚本是把解包目录整份 copy 进去的，所以盘上必然带着它。改名要连着改打包脚本。
const bundledShellDir = "chrome-headless-shell-win64"

// Source 浏览器是从哪一档来的。取值域只有下面三枚。
// 它进引擎标识（Engine.Source），是「这台机器按不按正常流程走」的判据。
type Source string

const (
	// SourceExplicit 第 1 档：env 显式指定的那一枚（排查用）。
	SourceExplicit Source = "explicit"
	// SourceBundled 第 2 档：随交付包捆绑的那一枚 chrome-headless-shell。正常流程应当停在这一档。
	SourceBundled Source = "bundled"
	// SourceSystem 第 3 档：本机安装的 Chrome/Chromium（Edge 按裁定不入候选）。走到这里说明包里没有可用浏览器。
	SourceSystem Source = "system"
)

// String 让 Source 能直接拼进标识串。
func (s Source) String() string { return string(s) }

// bundledExeName 捆绑件那枚可执行文件的平台文件名。
//
// 只判 windows 一档是刻意的：交付包目前是 win-x64 一份（pack_desktop.bat 打的
// MowenAI-win-x64.zip），mac/linux 的捆绑件要另起一套打包形状，那之前这一档恒空＝不启用。
func bundledExeName(goos string) string {
	if goos == "windows" {
		return "chrome-headless-shell.exe"
	}
	return ""
}

// browserDirIn 给定 exe 所在目录，算出数据根目录；认不得就回空串（＝不启用捆绑这一档）。
//
// 两条豁免照抄 config.defaultRootDir 的形状：拿不到 exe 路径、或者那是 `go run`/构建缓存里
// 一份跑完就没的二进制时，不回一个「看起来对」的目录——否则开发机上每次改代码都换一套
// 读不到的捆绑件，把「包里没有浏览器」这件真事混成「路径算错了」。
func browserDirIn(exePath, tempDir string) string {
	if strings.TrimSpace(exePath) == "" || !filepath.IsAbs(exePath) {
		return ""
	}
	if common.ThrowawayBuildDir(exePath, tempDir) {
		return ""
	}
	return filepath.Join(filepath.Dir(exePath), dataRootName)
}

// browserExeIn 数据根 → 那枚可执行文件的完整路径；平台不认（回空名）时也回空串。
func browserExeIn(dataRoot, goos string) string {
	name := bundledExeName(goos)
	if strings.TrimSpace(dataRoot) == "" || name == "" {
		return ""
	}
	return filepath.Join(dataRoot, bundledShellDir, name)
}

// ResolvePrintBrowser 生产入口：按三档次序定这一轮打印用哪枚二进制。
//
// 回空路径时调用方不覆盖分配器（交给系统发现），但档位仍照实给——冒烟用例要用同一份判据
// 决定「能不能实跑」，另列一份候选就会测不到次序。
func ResolvePrintBrowser() (string, Source) {
	return resolveBrowser(runtime.GOOS, exeOfThisProcess(), os.TempDir(), envSnapshot(), nil)
}

// testSystemCandidates 用例注入的**整份**系统候选清单（生产恒 nil）。
//
// 为什么是替换而不是插入：`t.TempDir()` 造出来的夹具路径落在 %TEMP% 下面不好用，
// 而 env 里那几条安装位在每个用例里都会被复位成真机值——本机装着 Chrome 时，
// 硬编码那条 `C:\Program Files\Google\Chrome\Application\chrome.exe` 照样命中，
// 「三档全空」与「按次序先撞哪一枚」都测不出来。插入更测不出次序：夹具永远排在真机之前。
// 判真实候选清单由 TestSystemCandidatesNeverListEdge 直接量那份清单，不靠这枚缝。
var testSystemCandidates []string

// systemBrowserNames PATH 里要试的裸名（取值域：chrome / chromium，**不含 Edge**）。
//
// 单列成一张表而不是写死在循环里：判「清单里没有 Edge」必须看**取值域本身**，
// 不能只看解析结果——本机 PATH 里没有 msedge 时，把 "msedge" 加回这张表在候选清单上
// 一个字都不会变，那条红就成了看机器脸色的恒绿（同一形状见 discover_test.go 的 TestSystemBrowserNamesExcludeEdge）。
var systemBrowserNames = []string{"chrome", "chromium"}

// systemBrowserCandidates 第 3 档的候选清单（本机 Chrome/Chromium，**不含 Edge**）。
//
// Edge 整条出局（2026-10-25 用户裁定「不要调用 Edge 浏览器」）：这一档只是应急回退，
// 宁可认不出来而走 noBrowserError 那句点名清单，也不要把打印交给 Edge。
// 别把 msedge 加回来——加回来就是推翻这条裁定，而不是补一个漏掉的候选。
// 后果如实写在这里：只有 Edge、没装 Chrome 的 Windows 机器（过去是多数）现在会打印失败，
// 而交付包里那枚 chrome-headless-shell 正是这一档存在的替代品——正常流程根本走不到这里。
//
// 候选照 chromedp v0.16.0 allocate.go:348 的 findExecPath 那串形态自己列，**但把 Edge 那几条删掉**，
// 不再让它悄悄兜底：这条清单同时是**失败回执里点名「试过哪些地方」的那份清单**，
// 交给库的内部清单就等于把错误文案外包给一个不随我们改的依赖——而且那份清单里有 msedge。
// windows 上清单落空时 Print 会直接报死而不是递空路径，正是为了不让库那侧把 Edge 补回来
// （判据见 refusesChromedpDiscovery）。
//
// 裸名（"chrome"）交给 exec.LookPath 去 PATH 里找，绝对路径自己 stat——
// 两回事，不指望 LookPath 认绝对路径。
func systemBrowserCandidates(env map[string]string) []string {
	if testSystemCandidates != nil {
		return dedupeStrings(testSystemCandidates)
	}
	var out []string
	for _, p := range []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
	} {
		out = append(out, p)
	}
	if up := env["USERPROFILE"]; up != "" {
		out = append(out,
			filepath.Join(up, `AppData\Local\Google\Chrome\Application\chrome.exe`),
			filepath.Join(up, `AppData\Local\Chromium\Application\chrome.exe`))
	}
	for _, name := range systemBrowserNames {
		if p, err := exec.LookPath(name); err == nil && p != "" {
			out = append(out, p)
		}
	}
	return dedupeStrings(out)
}

// resolveBrowser 三档次序的纯判据本体：四份宿主事实全从外面递进来。
//
// exists 传 nil 按 os.Stat 判（生产路径）；测试递一张候选集合作为「存在」的定义。
// 回空路径 + SourceSystem 是合法结果：意思是「这一层没有更强意见，用系统发现的那条」，
// 调用方因此不会去覆盖 chromedp 的缺省分配器。
func resolveBrowser(goos, exePath, tempDir string, env map[string]string, exists func(string) bool) (string, Source) {
	if exists == nil {
		exists = pathExists
	}
	if p := strings.TrimSpace(env[EnvBrowserOverride]); p != "" && exists(p) {
		return p, SourceExplicit
	}
	if p := browserExeIn(browserDirIn(exePath, tempDir), goos); p != "" && exists(p) {
		return p, SourceBundled
	}
	for _, c := range systemBrowserCandidates(env) {
		// 裸名那一类候选由 LookPath 在列清单时就已经解析成绝对路径，这里一律按存在性筛。
		if exists(c) {
			return c, SourceSystem
		}
	}
	return "", SourceSystem
}

// triedList 失败回执里点名「试过哪些地方」的那份清单：捆绑位置 + 系统候选（宿主事实现取）。
//
// 显式那一档不在里面：env 指了一枚不存在的路径时，resolveBrowser 已经原样落回下一档，
// 而那件事由 noBrowserError 单独点名（写清 env 键名与它指到哪），比混进清单更好查。
func triedList(env map[string]string) []string {
	return triedListIn(runtime.GOOS, exeOfThisProcess(), os.TempDir(), env)
}

// triedListIn 那份清单的纯判据本体（四份宿主事实全从外面递进来，与 resolveBrowser 同形）。
//
// 为什么要拆开：开发机上跑用例时 exe 在构建缓存里，browserDirIn 恒回空，于是「捆绑位置该被念到」
// 这一格在真机事实下**根本构造不出来**——测试只会量到候选清单那半，把交付包缺件那种最要命的情形
// 漏成一个恒绿。递进假 exe 路径才量得到。
func triedListIn(goos, exePath, tempDir string, env map[string]string) []string {
	out := []string{}
	if root := browserDirIn(exePath, tempDir); root != "" {
		if p := browserExeIn(root, goos); p != "" {
			// 捆绑件不在场时更要写清楚**本该在哪**：「包里没有浏览器」与「路径算错了」
			// 在回执上长得一样，前者是交付问题，后者是我们的 bug。
			if !pathExists(p) {
				p += "（未随包分发）"
			}
			out = append(out, p)
		}
	}
	out = append(out, systemBrowserCandidates(env)...)
	return dedupeStrings(out)
}

// exeOfThisProcess 本进程可执行文件路径；拿不到回空串（由 browserDirIn 认成「不启用」）。
func exeOfThisProcess() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return p
}

// Engine 一次打印实际用的那枚浏览器的身份。
type Engine struct {
	// Path 真正被执行的可执行文件路径。空串只出现在「本层没意见、交给系统发现」那一态。
	Path string
	// Source 来自哪一档，取值域见上面三枚常量。
	Source Source
	// Version 那枚二进制 --version 回显的版本串末段（如 "156.0.8078.47"）；读不到为空。
	Version string
}

// Mark 引擎标识，进导出层回执的 engine 字段。
//
// 形状：bundled/156.0.8078.47、system/156.0.7871.199、system/unknown、explicit/…/<文件名>。
// 版本号只从**实际跑过的那枚二进制**现读（见 readBrowserVersion），Go 侧不存第二份版本表——
// 抄一份就会变成「回执写着 156、其实跑的是 144」那种假线索，而那正是这一批要消灭的东西。
func (e Engine) Mark() string {
	src := e.Source.String()
	if src == "" {
		src = SourceSystem.String()
	}
	v := e.Version
	if v == "" {
		v = "unknown"
	}
	return src + "/" + v
}

// versionCache 版本串按路径缓存：一枚浏览器的版本在它被换掉之前不会变，
// 而每次打印都 fork 一次 --version 是无谓的开销。
//
// **失败也缓存**（这一条是 2026-10-25 现量之后翻的案）：本机 Chrome 正在运行时那枚探针
// 永远不返回，于是「不缓存失败」等于**每次导出都交一次超时税**——实测单次打印 6.23 秒里
// 有 5 秒就是这么烧掉的。代价反过来看很轻：缓存了空串最坏也只是这一枚引擎在整个进程里
// 回执念 unknown（那字段是诊断用的锦上添花，不参与打印），换来的是「一个进程只付一次这一手」。
var versionCache sync.Map // map[string]string

// readBrowserVersion 现读一枚二进制的 --version 末段；读不到回空串（绝不报错）。
//
// 它是回执上的锦上添花，不是打印的前置条件：拿不到版本也要照样出 PDF。
func readBrowserVersion(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	if v, ok := versionCache.Load(path); ok {
		return v.(string)
	}
	v := runVersionFlag(path)
	versionCache.Store(path, v)
	return v
}

// versionProbeTimeout 一次 `--version` 最多等多久（1~30 秒两头闸，见 discover_test.go 那条值闸）。
//
// 2 秒是两头都量过的：捆绑那枚 shell 回显并退出在几十毫秒级（40 倍余量），
// 而卡住那一态是**无限期**的——实测 2026-10-25：本机 Chrome 正在运行时那次探针调用挂了
// 183 秒才被外层结束带走。所以这条不是锦上添花的余量，是「一次版本探能不能变成一次打印挂起」的分界。
// 再往下压到秒以内会换成另一种坏：慢盘/首扫杀软那一次冷读读不到版本，回执从此念 unknown。
const versionProbeTimeout = 2 * time.Second

// runVersionFlag 起一次进程问 --version，**带超时**。
//
// 三平台同一手活：chrome-headless-shell 实测回显 `Google Chrome for Testing 156.0.8078.47`
// 并 rc=0 即退，不弹窗、不留子进程。subproc.NoConsole 是必须的——GUI 子系统的桌面壳里
// fork 一个控制台子进程会闪窗。
//
// 超时为什么承重：Windows 上的 chrome.exe 会把 `--version` 转交给正在运行的实例，
// 那种转交可能立刻返回空、也可能一直挂着（上面那条实测读数就是挂着那次）。
// 而这一手活在 Print 的**主路径上**（拿引擎身份），没有超时等于「用户开着 Chrome 时
// 导出 PDF 可能永远不返回」——回执锦上添花，把打印本身拖死是反的。
func runVersionFlag(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), versionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	subproc.NoConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return ""
	}
	return fields[len(fields)-1]
}

// pathExists 盘上是否真有一枚文件（目录不算）。
func pathExists(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// dedupeStrings 去重保序（清单要能当「试过哪些地方」念，顺序就是尝试顺序）。
func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// noBrowserError 一条都不认时的失败原因：点名 env 键、捆绑位置与系统候选，不是一句「没装 Chrome」。
//
// 口径承自这一层的老规矩——「拿不到浏览器当场点名，不产出半份文件」。变的只是名字：
// 现在最该被点名的不是 Chrome，而是**包里那枚浏览器为什么没读到**。
func noBrowserError(env map[string]string) error {
	var b strings.Builder
	b.WriteString("没有找到可用的无头浏览器。依次试过：")
	tried := triedList(env)
	if len(tried) == 0 {
		b.WriteString("（本机没列出任何候选位置）")
	}
	for i, p := range tried {
		if i > 0 {
			b.WriteString("；")
		}
		b.WriteString(p)
	}
	if raw := strings.TrimSpace(env[EnvBrowserOverride]); raw != "" {
		// 显式那一档落空时必须单独说一句：只看候选清单会以为没人指定过浏览器。
		b.WriteString("。另：" + EnvBrowserOverride + " 指向的那枚读不到（" + raw + "），已按下一档继续找")
	}
	return errors.New(b.String())
}
