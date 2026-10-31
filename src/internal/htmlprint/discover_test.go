// discover_test.go：三档次序的每一档都要在测里构造出来，不靠本机装了什么。
//
// 两份夹具事实先讲清楚，它们决定了下面每条用例的形状：
//   - 临时目录：browserDirIn 的 tempDir 是**递进去的参数**，用例一律显式递 cleanTemp。
//     拿 os.TempDir() 当夹具根的父目录会被 common.ThrowawayBuildDir 判成临时构建产物，
//     于是捆绑档在测试里恒不启用——那条红看着像产品坏了，其实是夹具造错了。
//   - 系统候选：testSystemCandidates 是**整份替换**而不是插入。本机装着 Chrome 时，
//     硬编码那条 `C:\Program Files\Google\Chrome\Application\chrome.exe` 照样命中，
//     「三档全空」与「先撞哪一枚」都测不出来；插入更是恒测不出次序。
package htmlprint

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/config"
)

// cleanTemp 一份「与夹具根无父子关系」的临时目录取值，递进纯判据当 tempDir。
const cleanTemp = `C:\Windows\Temp`

// installFixtureDir 仓库外一枚固定夹具根（D 盘根，本机可写），用例结束时整根删掉。
//
// 为什么不用 t.TempDir()：见上面那条临时目录事实。
// 为什么只 MkdirAll、不在入口 RemoveAll：同一枚用例里会取两次夹具根（捆绑件那枚 + 系统候选那枚），
// 入口删一次就把前一次摆好的文件一起抹掉——表现为「捆绑件在场却没选中」，是夹具的错不是判据的错。
// 跳过而不是失败的两态：本机临时目录恰好落在夹具根下面（判临时构建的豁免会连夹具一起判没）、
// 或非 windows（夹具按盘符路径造，别的平台这一族还没启用捆绑档）。
func installFixtureDir(t *testing.T) string {
	t.Helper()
	const base = `D:\.mowen-htmlprint-fixture`
	if strings.HasPrefix(strings.ToLower(os.TempDir()), strings.ToLower(base)) {
		t.Skip("本机临时目录落在夹具根下面，造不出「非临时」的安装位置")
	}
	if runtime.GOOS != "windows" {
		t.Skip("夹具按 windows 的盘符路径造，别的平台这一族还没启用捆绑档")
	}
	root := filepath.Join(base, t.Name())
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("造不出夹具根 %s：%v", root, err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	return root
}

// fakeExeDir 已安装形状的一对宿主事实：exe 全路径 + 它应当读到的数据根。
func fakeExeDir(t *testing.T) (exe, dataRoot string) {
	t.Helper()
	root := installFixtureDir(t)
	exe = filepath.Join(root, "MowenAI.exe")
	return exe, filepath.Join(root, dataRootName)
}

// useCandidates 把系统候选清单整份换成用例给的那几枚（生产恒不设置这枚缝，见 discover.go）。
func useCandidates(t *testing.T, paths ...string) {
	t.Helper()
	if len(paths) == 0 {
		t.Fatal("useCandidates 一条候选都没给：这不是「本机没装浏览器」的情形，是夹具没写完")
	}
	prev := testSystemCandidates
	testSystemCandidates = paths
	t.Cleanup(func() { testSystemCandidates = prev })
}

// bundledPathIn 按判据自己算出捆绑件应当落在哪儿（测试不抄路径字符串）。
func bundledPathIn(dataRoot string) string {
	return browserExeIn(dataRoot, "windows")
}

// touch 在盘上造一枚文件，返回它的路径。
func touch(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestResolvePrefersBundledOverSystem 捆绑件在场时必须停在 bundled 档，哪怕本机 Chrome 也在场。
//
// 这一条就是「正常流程按 P1 走」的全部含义：逼真输出要的是一枚版本确定的浏览器，
// 次序反过来（先本机）就等于每台交付机装上别的 Chrome，基线自己漂。
func TestResolvePrefersBundledOverSystem(t *testing.T) {
	exe, dataRoot := fakeExeDir(t)
	bundled := touch(t, bundledPathIn(dataRoot))
	sys := touch(t, filepath.Join(installFixtureDir(t), "sys", "chrome.exe"))
	useCandidates(t, sys)

	got, src := resolveBrowser("windows", exe, cleanTemp, map[string]string{}, pathExists)
	if got != bundled || src != SourceBundled {
		t.Fatalf("拿到 %s(%s)，想要捆绑件 %s(%s)", got, src, bundled, SourceBundled)
	}
	// 反向对照：把捆绑件从盘上拿掉，同一份夹具必须落到那枚系统候选——
	// 否则上面那条「停在 bundled」可能只是判据根本没往下看候选清单。
	if err := os.Remove(bundled); err != nil {
		t.Fatal(err)
	}
	if got2, src2 := resolveBrowser("windows", exe, cleanTemp, map[string]string{}, pathExists); got2 != sys || src2 != SourceSystem {
		t.Fatalf("抽掉捆绑件后得到 %s(%s)，想要系统候选 %s(system)", got2, src2, sys)
	}
}

// TestResolveExplicitOverrideWinsFirst 显式 env 排在捆绑件之前，且不许静默吞掉捆绑档。
//
// 排查问题时要能强行指定一枚；指了一枚不存在的，判据是「按下一档继续找」+
// 错误文案单独点名（见 TestNoBrowserErrorNamesEnvKey），不是当场失败。
func TestResolveExplicitOverrideWinsFirst(t *testing.T) {
	exe, dataRoot := fakeExeDir(t)
	bundled := touch(t, bundledPathIn(dataRoot))
	chosen := touch(t, filepath.Join(installFixtureDir(t), "explicit", "my-shell.exe"))

	got, src := resolveBrowser("windows", exe, cleanTemp,
		map[string]string{EnvBrowserOverride: chosen}, pathExists)
	if got != chosen || src != SourceExplicit {
		t.Fatalf("显式档没赢：%s(%s)，想要 %s(%s)", got, src, chosen, SourceExplicit)
	}
	// 反向对照：没有显式键时同一份夹具必须落回捆绑件，否则上面那条是被夹具喂饱的恒真。
	got2, src2 := resolveBrowser("windows", exe, cleanTemp, map[string]string{}, pathExists)
	if got2 != bundled || src2 != SourceBundled {
		t.Fatalf("去掉显式键后应落回捆绑件，得到 %s(%s)", got2, src2)
	}
	// 指错路径时按下一档继续找（落回捆绑件），不是当场失败、也不是回空路径。
	got3, src3 := resolveBrowser("windows", exe, cleanTemp,
		map[string]string{EnvBrowserOverride: filepath.Join(installFixtureDir(t), "gone", "none.exe")}, pathExists)
	if got3 != bundled || src3 != SourceBundled {
		t.Fatalf("显式档指了枚不存在的，应落回捆绑件，得到 %s(%s)", got3, src3)
	}
}

// TestResolveFallsBackToSystemWhenBundledMissing 包里没有浏览器时落到系统档，PDF 仍要能打。
func TestResolveFallsBackToSystemWhenBundledMissing(t *testing.T) {
	exe, _ := fakeExeDir(t)
	sys := touch(t, filepath.Join(installFixtureDir(t), "sys2", "chrome.exe"))
	useCandidates(t, sys)

	got, src := resolveBrowser("windows", exe, cleanTemp, map[string]string{}, pathExists)
	if got != sys || src != SourceSystem {
		t.Fatalf("回退档没拿到系统浏览器：%s(%s)，想要 %s", got, src, sys)
	}
}

// TestResolveNothingFoundKeepsSystemSource 三档全空时回空路径，但仍标 system 档（＝交给系统发现）。
//
// 空路径是合法结果而不是失败：Print 因此不会覆盖 chromedp 的缺省分配器，
// mac/linux 上 /Applications 那种位置只有库自己认得（见 htmlprint.go 里那句注释）。
func TestResolveNothingFoundKeepsSystemSource(t *testing.T) {
	exe, _ := fakeExeDir(t)
	useCandidates(t, filepath.Join(installFixtureDir(t), "nowhere", "chrome.exe"))

	got, src := resolveBrowser("windows", exe, cleanTemp, map[string]string{}, pathExists)
	if got != "" || src != SourceSystem {
		t.Fatalf("没有可用浏览器时得到 %q(%s)，想要空路径+system", got, src)
	}
}

// TestBundledAnchorMatchesConfigRoot 数据根那段必须与 config 算出的同一个目录（静态闸）。
//
// 为什么现算而不抄一个 ".mowen"：打包脚本往 `%STAGE%\.mowen\chrome-headless-shell-win64\`
// copy，运行侧读的是 `<exe 目录>\.mowen\…`——两边都跟着 config 那枚 defaultRootName 走。
// 哪天它改名，抄死的这一侧会永远读不到捆绑件，而表现是「照常出 PDF、只是每次代次不同」，
// 属于最不好归因那一类静默漂移。
//
// 形状：清空 ai.rootDir 系统属性、命令行不给 --rootDir，让 config 真跑它那条缺省根规则，
// 只比**末段那一段目录名**——两边的绝对前缀天然不同，比末段才是要锁的那件事。
func TestBundledAnchorMatchesConfigRoot(t *testing.T) {
	old := config.SysProp("ai.rootDir")
	config.SetSysProp("ai.rootDir", "")
	t.Cleanup(func() { config.SetSysProp("ai.rootDir", old) })

	want := config.ResolveRootDir(nil)
	if base := filepath.Base(want); base != dataRootName {
		t.Fatalf("config 的数据根末段是 %s，本层常量是 %s（config 全串=%s）：两处必须是同一份",
			base, dataRootName, want)
	}
	// 本层那条锚必须真的拼在 exe 同目录下：browserDirIn 回的是 <exe 目录>\.mowen，
	// 只比常量名会放过「根名对了但挂错了地方」那种形状。
	exe, dataRoot := fakeExeDir(t)
	if got := browserDirIn(exe, cleanTemp); filepath.Dir(got) != filepath.Dir(exe) || filepath.Base(got) != dataRootName {
		t.Fatalf("捆绑档的锚不是「exe 同目录下的数据根」：%s（exe=%s）", got, exe)
	}
	if got := browserDirIn(exe, cleanTemp); got != dataRoot {
		t.Fatalf("夹具期望的数据根 %s 与判据算出的 %s 不同", dataRoot, got)
	}
}

// TestBrowserDirInRefusesThrowawayBuild `go run` 那份跑完就没的 exe 不算安装位置。
//
// 口径与 config.defaultRootDir / autostart 共用 common.ThrowawayBuildDir：
// 三处各判一份必然分叉，分叉的实测形状写在那个包的开头。
func TestBrowserDirInRefusesThrowawayBuild(t *testing.T) {
	temp := t.TempDir()
	inTemp := filepath.Join(temp, "go-build3012", "b001", "exe", "server.exe")
	if got := browserDirIn(inTemp, temp); got != "" {
		t.Fatalf("临时构建目录被当成了安装位置：%s", got)
	}
	if got := browserDirIn("", temp); got != "" {
		t.Fatalf("拿不到 exe 路径时应当不启用捆绑档，得到 %s", got)
	}
	if got := browserDirIn(`server.exe`, temp); got != "" {
		t.Fatalf("相对 exe 路径不该拼出数据根：%s", got)
	}
}

// TestBundledExeNameIsWindowsOnlyToday 捆绑档目前只在 windows 生效，别的样子必须显式认空。
//
// 交付包只有 win-x64 那一份；给 mac/linux 也拼一个名字会得到一条「读不到的捆绑件」，
// 在失败回执里冒充成一处真候选。
func TestBundledExeNameIsWindowsOnlyToday(t *testing.T) {
	if bundledExeName("windows") != "chrome-headless-shell.exe" {
		t.Fatalf("windows 上的捆绑文件名变了，打包脚本那侧要跟着改：%q", bundledExeName("windows"))
	}
	if bundledShellDir != "chrome-headless-shell-win64" {
		t.Fatalf("捆绑目录名与 Chrome for Testing 那个 zip 的根目录名脱钩了：%s", bundledShellDir)
	}
	for _, goos := range []string{"darwin", "linux"} {
		if bundledExeName(goos) != "" {
			t.Fatalf("%s 上不该启用捆绑档，得到 %q", goos, bundledExeName(goos))
		}
		if p := browserExeIn(`C:\somewhere\.mowen`, goos); p != "" {
			t.Fatalf("%s 上拼出了捆绑路径：%s", goos, p)
		}
	}
}

// TestBrowserExeInShape 捆绑件的完整路径形状：数据根 + zip 根目录名 + 平台文件名，不多一段不少一段。
//
// 这一条量的是**位置**，与上一条量的「哪一平台有名字」是两件事；打包脚本 copy 的落点就在这条上。
func TestBrowserExeInShape(t *testing.T) {
	want := filepath.Join(`D:\app\.mowen`, "chrome-headless-shell-win64", "chrome-headless-shell.exe")
	if got := browserExeIn(`D:\app\.mowen`, "windows"); got != want {
		t.Fatalf("捆绑件路径=%s，想要 %s", got, want)
	}
	if got := browserExeIn("", "windows"); got != "" {
		t.Fatalf("没有数据根时应当不启用捆绑档，得到 %s", got)
	}
}

// TestSystemCandidatesNeverListEdge 第 3 档的候选清单里不许出现 Edge（用户裁定 2026-10-25）。
//
// 这一条量的不是「次序」而是**取值域**：清单同时是失败回执念的那份「试过哪些地方」，
// 混进 msedge 就等于在回执里承诺我们会去调 Edge。Chrome 那几条必须还在，否则这条红
// 会被「整张清单空了」那种更坏的形状冒充过去，所以两头各判一次。
func TestSystemCandidatesNeverListEdge(t *testing.T) {
	if testSystemCandidates != nil {
		t.Fatal("有用例泄漏了夹具候选清单，这一条量到的就不是真实清单")
	}
	env := map[string]string{"USERPROFILE": `C:\Users\a`}
	cands := systemBrowserCandidates(env)
	for _, c := range cands {
		if strings.Contains(strings.ToLower(filepath.Base(c)), "msedge") ||
			strings.Contains(c, `Microsoft\Edge`) {
			t.Fatalf("候选清单里出现了 Edge：%s（这一族的裁定是不调用 Edge）", c)
		}
	}
	var hasChrome bool
	for _, c := range cands {
		if strings.Contains(strings.ToLower(filepath.Base(c)), "chrome") {
			hasChrome = true
		}
	}
	if !hasChrome {
		t.Fatalf("候选清单把 Chrome 也一起没了（想留的是「只列 Chrome」，不是空清单）：%v", cands)
	}
	if len(cands) != len(dedupeStrings(cands)) {
		t.Fatalf("候选清单有重复项，失败回执会念两遍同一个位置：%v", cands)
	}
}

// TestSystemBrowserNamesExcludeEdge PATH 裸名那张表本身就不许有 Edge。
//
// 与上一条分开的理由：本机 PATH 里没有 msedge 时，「候选清单里没出现 Edge」可能只是因为
// LookPath 没命中，而不是清单真没收它——那张表被加回 "msedge" 后，装 Edge 的机器就会照着调它，
// 而这一条在任何机器上都红。取值域要按取值域判，不按某台机器的 PATH 判。
func TestSystemBrowserNamesExcludeEdge(t *testing.T) {
	for _, n := range systemBrowserNames {
		if strings.Contains(strings.ToLower(n), "edge") {
			t.Fatalf("裸名候选里出现了 %q：这一族的裁定是不调用 Edge", n)
		}
	}
	if len(systemBrowserNames) == 0 {
		t.Fatal("裸名候选空了：第 3 档只剩四条硬编码安装位")
	}
	if !strings.Contains(strings.Join(systemBrowserNames, ","), "chrome") {
		t.Fatalf("裸名候选把 chrome 弄没了：%v", systemBrowserNames)
	}
}

// TestTriedListNamesBundledSlot 失败回执那份「试过哪些地方」必须点名捆绑位置，且写清它没随包分发。
//
// 判据走纯函数那一份（triedListIn）：开发机上真 exe 在构建缓存里，browserDirIn 恒回空，
// 拿宿主事实构造不出这一格——只有递一枚已安装形状的假 exe 才量得到。
func TestTriedListNamesBundledSlot(t *testing.T) {
	exe, dataRoot := fakeExeDir(t)
	sys := touch(t, filepath.Join(installFixtureDir(t), "tried", "chrome.exe"))
	useCandidates(t, sys)

	list := triedListIn("windows", exe, cleanTemp, map[string]string{})
	wantSlot := bundledPathIn(dataRoot) + "（未随包分发）"
	if len(list) == 0 || list[0] != wantSlot {
		t.Fatalf("清单第一项不是「本该在哪的捆绑件」：%v", list)
	}
	if list[len(list)-1] != sys {
		t.Fatalf("系统候选没排在捆绑位置之后：%v", list)
	}

	// 反向对照：捆绑件真在场时，那一项不该带「未随包分发」——两种情形在回执上必须分得开。
	touch(t, bundledPathIn(dataRoot))
	if got := triedListIn("windows", exe, cleanTemp, map[string]string{})[0]; got != bundledPathIn(dataRoot) {
		t.Fatalf("捆绑件在场却仍写成未分发：%s", got)
	}
}

// TestMarkShape 引擎标识的形状：档位 + 现读版本，读不到写 unknown 而不是空白。
//
// 空白会让回执长成 "bundled/"，面板与台账按 "/" 切第一段时会把空版本当成可解析的正常串。
func TestMarkShape(t *testing.T) {
	if got := (Engine{Source: SourceBundled, Version: "156.0.8078.47"}).Mark(); got != "bundled/156.0.8078.47" {
		t.Fatalf("Mark=%s", got)
	}
	if got := (Engine{Source: SourceSystem}).Mark(); got != "system/unknown" {
		t.Fatalf("版本读不到时 Mark=%s，想要 system/unknown", got)
	}
	if got := (Engine{}).Mark(); got != "system/unknown" {
		t.Fatalf("零值 Engine 的 Mark=%s，想要落在 system 档", got)
	}
	if !strings.HasPrefix((Engine{Source: SourceBundled}).Mark(), "bundled/") {
		t.Fatal("捆绑档被 Mark 写成了别的档，回执就分不出正常流程与回退")
	}
}

// TestEngineLabelsDistinguishSources 错误文案里的人话名要按档分：三种档三种说法。
//
// 只写「Chrome」的话，用户按这句话去装 Chrome 就找错方向了——正常流程用的是包里那枚 shell。
func TestEngineLabelsDistinguishSources(t *testing.T) {
	cases := []struct {
		src  Source
		want string
	}{
		{SourceBundled, "随包捆绑的浏览器"},
		{SourceExplicit, "显式指定的浏览器"},
		{SourceSystem, "本机浏览器"},
		{Source(""), "本机浏览器"},
	}
	for _, c := range cases {
		if got := engineLabel(Engine{Source: c.src}); got != c.want {
			t.Fatalf("%q 档的人话名=%s，想要 %s", c.src, got, c.want)
		}
	}
}

// TestReadBrowserVersionParsesRealShell 真读一枚在场浏览器的 --version，并验缓存。
//
// 这条量的是**格式**（末段那个版本号）而不是某个具体版本，所以不会随捆绑件升版而红。
// 夹具用本机的浏览器，没有就跳过——这条测解析与缓存，不是发现链。
func TestReadBrowserVersionParsesRealShell(t *testing.T) {
	path := ""
	if p := browserExeIn(browserDirIn(exeOfThisProcess(), os.TempDir()), runtime.GOOS); pathExists(p) {
		path = p
	} else if p, err := exec.LookPath("chrome"); err == nil {
		path = p
	} else if p, err := exec.LookPath("chromium"); err == nil {
		path = p
	}
	if path == "" {
		t.Skip("本机既无捆绑件也无 Chrome/Chromium，版本解析没法实跑")
	}
	v := readBrowserVersion(path)
	if !strings.Contains(v, ".") {
		t.Fatalf("%s 的 --version 末段读成 %q，不像一个版本号", filepath.Base(path), v)
	}
	if got := readBrowserVersion(path); got != v {
		t.Fatalf("第二次读换了值（%q vs %q），缓存没生效或版本串不稳", got, v)
	}
	if got := readBrowserVersion(""); got != "" {
		t.Fatalf("空路径应当回空串，得到 %q", got)
	}
}

// TestVersionProbeFailureIsCachedToo 读不到版本这一手也要按路径缓存，一个进程只付一次超时。
//
// 这条是被现量逼出来的：本机 Chrome 开着时那枚探针永远不返回，超时 2 秒就是每次导出烧 2 秒
// （改之前的形状实测单次打印 6.23 秒，其中 5 秒全是这一手）。回执念 unknown 是诊断层面的损失，
// 用户每单都等一拍是功能层面的损失，两边不是一个分量。
//
// 夹具用「不存在的路径」而不是「会挂的浏览器」：这一格量的是**缓存语义**（失败进不进表），
// 与子进程到底为什么失败无关，所以不需要本机真开着一个 Chrome。
func TestVersionProbeFailureIsCachedToo(t *testing.T) {
	bogus := filepath.Join(t.TempDir(), "no-such-browser.exe")
	if v := readBrowserVersion(bogus); v != "" {
		t.Fatalf("不存在的路径读出了版本 %q", v)
	}
	if _, ok := versionCache.Load(bogus); !ok {
		t.Fatal("失败没有进缓存：那一手超时税会在每一次导出上重收")
	}
	// 空路径那一档是「根本没得问」，不是「问过且问不到」，不该污染缓存。
	if _, ok := versionCache.Load(""); ok {
		t.Fatal("空路径被当成一次问失败缓存了下来")
	}
}

// TestNoBrowserErrorNamesEnvKey 一档都不中时，回执要点名显式那档为什么落空。
//
// 只念候选清单的话，「明明设了 MOWEN_PRINT_BROWSER_PATH 却没用」这件事查不出来。
func TestNoBrowserErrorNamesEnvKey(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-here.exe")
	msg := noBrowserError(map[string]string{EnvBrowserOverride: missing}).Error()
	if !strings.Contains(msg, EnvBrowserOverride) || !strings.Contains(msg, missing) {
		t.Fatalf("失败原因没点名显式档的键与那个路径：%v", msg)
	}
}

// TestWindowsNeverDefersToChromedpDiscovery windows 上三档全空时不许把发现权交回 chromedp。
//
// 这条是「不调用 Edge」那纸裁定的承重墙：候选表落空若递一条空 ExecPath，
// chromedp 自己的 Windows 清单里有 msedge，它会照撞无疑——我们的候选表就成了一张摆设。
// 非 windows 仍允许递空（那边没有 Edge，而 /Applications 那类位置只有库认得），
// 所以这一格必须按 goos 两头各判一次，只判一头会放过「整条豁免没了」那种形状。
func TestWindowsNeverDefersToChromedpDiscovery(t *testing.T) {
	if !refusesChromedpDiscovery("windows", "") {
		t.Fatal("windows 上空路径仍交给 chromedp 发现：它会去撞 Edge")
	}
	if !refusesChromedpDiscovery("windows", "   ") {
		t.Fatal("只有空白的路径没被认成「没解析到」")
	}
	if refusesChromedpDiscovery("windows", `C:\x\chrome.exe`) {
		t.Fatal("已解析到浏览器却仍报死：正常回退档打不了了")
	}
	if refusesChromedpDiscovery("darwin", "") || refusesChromedpDiscovery("linux", "") {
		t.Fatal("非 windows 上这条豁免把 mac/linux 的 Chrome 也一起挡掉了")
	}
}

// TestVersionProbeHasTimeout 版本探针必须带超时，而且这条超时必须真的交到 exec 那一步。
//
// 这条围栏是被一次实测逼出来的（2026-10-25）：本机 Chrome 正在运行时，`chrome.exe --version`
// 会把参数转交给那个实例，探针调用挂了 183 秒才被外层结束带走。而这一手活在 Print 的主路径上
// （拿引擎身份），等于「用户开着 Chrome 时导出 PDF 可能永远不返回」。
//
// 为什么不写成行为测：真测「挂着」只有两条路——在用例里 go build 一枚会卡的子进程
// （扫描期间另起构建会把变异体烘进产物，本仓台账明令禁止），或依赖本机恰好开着浏览器
// （随机器状态摆动，换台机器就恒 Skip）。所以这里量的是接线形状。
// 判据按**函数体**切，不按整份文件扫：WithTimeout 写在别的函数里不算给这枚探针加了超时。
func TestVersionProbeHasTimeout(t *testing.T) {
	body := funcBody(t, "discover.go", "runVersionFlag")
	for _, want := range []string{
		"context.WithTimeout(context.Background(), versionProbeTimeout)",
		"exec.CommandContext(ctx,",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("runVersionFlag 的函数体里不再有 %s：一次 --version 读版本又能无限期挂住\n函数体现在长成：\n%s", want, body)
		}
	}
}

// TestVersionProbeTimeoutIsBounded 那枚超时的取值要落在「够一次回显、又不至于把导出拖死」这一档（值闸）。
//
// 两头都闸：上限 30 秒——挂住那一态是无限期的（实测 183 秒），放到分钟级就是把主路径重新交出去；
// 下限 1 秒——冷读一枚 Chrome 要过磁盘与杀软，几百毫秒级的超时会让回执永远念 unknown。
//
// 为什么现读源文件而不是在用例里抄 `5 * time.Second`：抄下来的数字只能证明「用例和源码一起被改」，
// 调参时先红的会是那条抄写而不是口径本身。这里只认 `<整数> * time.<单位>` 这一行形态，
// 认不出来就红——换成别的写法（乘两个单位、引另一个常量）确实得有人来看一眼。
func TestVersionProbeTimeoutIsBounded(t *testing.T) {
	d := durationConst(t, "discover.go", "versionProbeTimeout")
	if d < time.Second {
		t.Fatalf("versionProbeTimeout = %s，低于 1 秒：正常浏览器冷回显也要几百毫秒，这条探针会变成版本永远读不到", d)
	}
	if d > 30*time.Second {
		t.Fatalf("versionProbeTimeout = %s，超过 30 秒：转交给正在运行实例那一态是无限期的，超时放到这里等于没有", d)
	}
}

// TestPrintNeverNamesEdge 本层代码里不许出现 Edge（源码围栏）。
//
// 判据走文本而不是行为：这台机器装着 Edge，一旦哪天候选表把它加回来，行为测会真的去起它；
// 围栏只看代码，改回来当场红。注释里可以谈 Edge（那些讨论正是要留下的理由），代码不行。
func TestPrintNeverNamesEdge(t *testing.T) {
	for _, f := range []string{"htmlprint.go", "discover.go"} {
		code := stripLineComments(mustRead(t, f))
		if strings.Contains(strings.ToLower(code), "msedge") || strings.Contains(code, "Microsoft\\Edge") {
			t.Fatalf("%s 的代码里又出现了 Edge：这一族的裁定是不调用它", f)
		}
	}
	if !strings.Contains(stripLineComments(mustRead(t, "htmlprint.go")), "refusesChromedpDiscovery(runtime.GOOS, path)") {
		t.Fatal("Print 不再走那条 windows 豁免：空路径会重新落到 chromedp 自己发现")
	}
}

// TestPrintDoesNotReadNuphusChromePath 打印侧不许再读 NUPHUS_CHROME_PATH（源码围栏）。
//
// 那条键的另一个读者是 tool/nuphus 那 23 个**有头**浏览器工具，而 chrome-headless-shell
// 开不出可见窗口：两族共用一个旋钮时，把它指到捆绑件就顺手打死那一族。
// 判据按源码扫：本层除注释外一个字都不许出现那个键名。
func TestPrintDoesNotReadNuphusChromePath(t *testing.T) {
	for _, f := range []string{"htmlprint.go", "discover.go"} {
		code := stripLineComments(mustRead(t, f))
		if strings.Contains(code, "NUPHUS_CHROME_PATH") {
			t.Fatalf("%s 还在读 NUPHUS_CHROME_PATH：那枚旋钮现在只归 nuphus 有头自动化", f)
		}
	}
	if !strings.Contains(stripLineComments(mustRead(t, "discover.go")), EnvBrowserOverride) {
		t.Fatal("新的打印专用键没出现在判据里，两族拆分没落地")
	}
}

// TestPrintWiresTheThreeTiers 打印链路的两处承重接法（源码围栏）。
//
// 为什么不靠行为测：这三条都要真起浏览器才走到，而 CI 不一定有；把它们写成文本判据，
// 改坏时的代价是一条立刻红的围栏，而不是「在别的机器上打出的 PDF 悄悄换了代次」。
//   - 分配器必须由判据给 ExecPath（回退到自己发现＝引擎身份与回执对不上）；
//   - 身份必须现读版本而不是留空（留空就退回那个恒为 system/unknown 的旧形状）；
//   - 三档全空时必须走 noBrowserError（不然用户看到的还是库那句 chrome not found）。
func TestPrintWiresTheThreeTiers(t *testing.T) {
	code := stripLineComments(mustRead(t, "htmlprint.go"))
	for _, want := range []string{
		"ResolvePrintBrowser()",
		"chromedp.ExecPath(path)",
		"readBrowserVersion(path)",
		// 整行点名单据而不是只点被调的函数名：把这条豁免写成 `if false && …` 时
		// 「函数名还在」与「豁免还生效」是两件事，只查函数名的围栏会被它骗过去（变异实测存活过）。
		"if refusesChromedpDiscovery(runtime.GOOS, path) {",
	} {
		if !strings.Contains(code, want) {
			t.Fatalf("htmlprint.go 不再调用 %s：三档发现链/引擎身份那条口径断了", want)
		}
	}
	if strings.Contains(code, `chrome.exe`) {
		t.Fatal("安装位清单又出现在打印链路里：那份清单的唯一出处是 discover.go 的候选表")
	}
	// 点名清单那句错误现在有**两个**出口：起进程前的那道豁免，和 chromedp 自己失败后的兜底
	// （后者只在 mac/linux 递空路径那一态露面）。按出现次数判，是因为只查函数名的话
	// 删掉其中一个出口照样绿——而那一态回到库那句 "chrome not found"，正是这批要消灭的东西。
	if got := strings.Count(code, "noBrowserError(envSnapshot())"); got != 2 {
		t.Fatalf("noBrowserError 的出口数是 %d，想要 2（起进程前的豁免 + 打印失败后的兜底）", got)
	}
}

// mustRead 读测试同目录下的一个源文件，读不到就红（文本围栏的老口径：扫不到文件必须响）。
func mustRead(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读不到 %s：%v", name, err)
	}
	return string(b)
}

// constDurationRe 认一条 `const <名字> = <整数> * time.<单位>` 的整行常量。
//
// 只认这一种形态是刻意的：写成 `= 5000 * time.Millisecond * 2` 之类复合表达式时这条闸红，
// 逼人来把闸改成能算的形式，而不是让一个看不懂的取值静默过关。
var constDurationRe = regexp.MustCompile(`^const\s+([A-Za-z][A-Za-z0-9]*)\s*=\s*([0-9]+)\s*\*\s*(time\.[A-Za-z]+)$`)

// durationConst 从源文件里**现读**一条时长常量的值。
//
// 先剥注释：那条常量上面的注释里就写着「上限 30 秒」这类数字，不剥会把说明读成取值。
// 同名行出现两次也红——那说明有两条在抢同一个名字，读到的值取决于谁在后面。
func durationConst(t *testing.T, file, name string) time.Duration {
	t.Helper()
	var hits [][]string
	for _, line := range strings.Split(stripLineComments(mustRead(t, file)), "\n") {
		if m := constDurationRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil && m[1] == name {
			hits = append(hits, m)
		}
	}
	if len(hits) != 1 {
		t.Fatalf("在 %s 里认出 %d 行 `const %s = <整数> * time.<单位>`，想要 1 行：这一条值闸读不到取值", file, len(hits), name)
	}
	unit, ok := durationUnit(hits[0][3])
	if !ok {
		t.Fatalf("认不出时长单位 %s：要么给 durationUnit 补上这一档，要么这枚常量本就不该长这样", hits[0][3])
	}
	n, err := strconv.Atoi(hits[0][2])
	if err != nil {
		t.Fatalf("%s 的取值 %q 不是个整数：%v", name, hits[0][2], err)
	}
	return time.Duration(n) * unit
}

// durationUnit 把源码里那个 `time.<单位>` 标识符换成对应的时长值（值闸用，不参与生产逻辑）。
func durationUnit(ident string) (time.Duration, bool) {
	switch ident {
	case "time.Millisecond":
		return time.Millisecond, true
	case "time.Second":
		return time.Second, true
	case "time.Minute":
		return time.Minute, true
	case "time.Hour":
		return time.Hour, true
	}
	return 0, false
}

// funcBody 从一个源文件里切出某个函数的函数体文本（围栏只看那一函数内部）。
//
// 按 gofmt 的形状定位：签名一行写完、开括号留在签名行尾，函数体以行首 `}` 收尾
// （内部块的收尾都带缩进，所以第一个行首 `}` 就是这枚函数的收尾）。
// 找不到函数同样红——围栏不许靠「读不到」静默过关。
func funcBody(t *testing.T, file, fn string) string {
	t.Helper()
	src := stripLineComments(mustRead(t, file))
	start := strings.Index(src, "\nfunc "+fn+"(")
	if start < 0 {
		t.Fatalf("%s 里找不到函数 %s（改名或整条删掉了？）", file, fn)
	}
	sigEnd := strings.Index(src[start+1:], "\n")
	if sigEnd < 0 {
		t.Fatalf("函数 %s 的签名行读不到结尾", fn)
	}
	body := src[start+1+sigEnd+1:]
	end := strings.Index(body, "\n}")
	if end < 0 {
		t.Fatalf("函数 %s 找不到函数体收尾", fn)
	}
	return body[:end]
}

// stripLineComments 去掉整行注释，让围栏只量代码。
//
// 不去掉的话，「本层不再读那条键」这句说明本身就会把围栏判红——注释里提到一个键名不等于用了它。
func stripLineComments(src string) string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
