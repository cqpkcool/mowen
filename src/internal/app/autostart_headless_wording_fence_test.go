package app

// 「登录项无参登记究竟是个什么形状」——注释口径与实况的对照围栏（2026-10-07 #75）。
//
// 病灶形状不在代码里，在话里：`--autostart=enable` 不带桌面开关时，登记项一个字也不钉。
// 那句话过去被写成「无头登记 / 无头部署」，而 2026-09-28 那次改判（#68：不写开关也默认挂图标，
// 见 tray.go 顶上那句）之后，Windows 上被登录项拉起来的那一次**驻留、并挂着一枚托盘图标**，
// 缺的只是那张露面的窗口。两句旧话比产品多主张了一件没人主张过的事，
// 而它误导的正是那条最要紧的操作路径：想真无头得明写 --no-tray。
//
// 三种判据各管一头，缺一头就有一头的坏法看不见：
//   A（禁词，整类）——那几句谎话的原文不许在任何一份 app / handler / autostart 源码里回来；
//     两份**描述开机形状**的实现文件另加一条更严的：连「无头」二字都不许出现，
//     因为「不是无头」这种写法只要掉一个「不」字就变回原来的谎。
//   B（真话必须在）——两份实现文件各得有一句说出「默认挂图标」并指到 resolveTrayFlag；
//     CLI 那份还得写出退路 --no-tray。少了 B，A 只是把旧句子删干净而已。
//   C（引用的判据必须存在且方向没反）——注释点名了 TestBootDefaultsAreTheRuledShape，
//     就得真有这一格，而且它判的是「开机默认挂图标」而不是反过来。
//
// 下限闸（文件数）不是讲究：walk 漂一层、目录改名，A 就成了对空集合的恒真断言。

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

// staleHeadlessClaims 是那句旧口径的原文。它们只在「描述无参登记/开机形状」时才说得出，
// 而那正是本围栏管辖的那一件事。
//
// 注意别把这当成「『无头』二字全仓禁了」：internal/tray 那边有一句「无头部署默认挂图标」，
// 说的恰恰是这条默认（它是真话），所以那个包不在扫描范围里 —— 整类判据的靶子清单要有下限，
// 但更要有「这一类到底指什么」的定义，否则围栏会把反着说的真句子一起杀掉。
var staleHeadlessClaims = []string{
	"无头登记",
	"无头部署",
	"仍是无头",
	"还是无头",
	"没有窗口、没有图标",
}

// wordingScanDirs 是整类扫描的四个参照系：本包（判据住的地方）、handler（HTTP 面那份话）、
// autostart（CLI 输出的措辞）、desktop（无壳构建那条默认的说辞）。
// 相对路径与测试的运行目录同参照系，漂一层就红（见 goFilesIn 的闸）。
var wordingScanDirs = []string{".", "../web/handler", "../autostart", "../desktop"}

// minFilesPerScanDir 是每份目录至少要有多少 .go 文件：少于这个数说明扫的根本不是那一层。
// 取的是构造余量而不是现值 —— 本包实测 20+ 份，handler 更多，少一半才是漂层。
var minFilesPerScanDir = map[string]int{".": 12, "../web/handler": 10, "../autostart": 4, "../desktop": 4}

// shapeDocs 是那两份**描述开机形状**的实现文件：禁词更严，连「无头」二字都不留。
var shapeDocs = []string{"autostart_cli.go", "desktop_flags.go"}

func goFilesIn(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读目录 %s 失败（围栏的相对锚点漂了，这一格必须红，不许静默扫空集合）：%v", dir, err)
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	if n := minFilesPerScanDir[dir]; len(out) < n {
		t.Fatalf("%s 只扫到 %d 份 .go，低于下限 %d —— 扫的不是那一层目录，整类判据等于没跑", dir, len(out), n)
	}
	return out
}

func TestStaleHeadlessWordingDoesNotComeBack(t *testing.T) {
	for _, dir := range wordingScanDirs {
		for _, name := range goFilesIn(t, dir) {
			// 本文件自己就写着那几句原文（作为靶子），它不在管辖内。
			if strings.HasSuffix(name, "autostart_headless_wording_fence_test.go") {
				continue
			}
			src := readMustLF(t, name, "口径对照")
			for _, banned := range staleHeadlessClaims {
				if strings.Contains(src, banned) {
					t.Errorf("%s 里还有那句旧口径「%s」：无参登记的开机形状是「挂图标、不露面」，不是没有界面", name, banned)
				}
			}
		}
	}
	// 更严的那一条：描述开机形状的两份实现文件里，「无头」整词不许出现。
	for _, name := range shapeDocs {
		src := readMustLF(t, name, "开机形状说明")
		if i := strings.Index(src, "无头"); i >= 0 {
			t.Errorf("%s 里还剩「无头」二字（上下文：%q）——「不是无头」掉一个「不」字就是原来那句谎；"+
				"要说这条形状请说「默认挂图标、不建露面窗口」", name, around(src, i, 24))
		}
	}
}

// shapeTruth 是每份实现文件**各自**必须说出的那几句（按文件列而不是共用一张表：
// desktop_flags.go 就是 resolveTrayFlag 的家，要求它「引用」自己定义的东西是空断言，
// 那一格因此只写在 CLI 那份的清单里 —— 它是跨文件指路，指错了才会红）。
var shapeTruth = map[string][]string{
	"autostart_cli.go": {"默认挂", "resolveTrayFlag", "--no-tray", "TestBootDefaultsAreTheRuledShape"},
	"desktop_flags.go": {"默认挂", "不写开关"},
}

func TestBootShapeCommentSaysTheIconAndTheEscapeHatch(t *testing.T) {
	names := make([]string, 0, len(shapeTruth))
	for name := range shapeTruth {
		names = append(names, name)
	}
	sort.Strings(names) // 判决顺序固定，否则同一格两次跑出的第一条报错可能不同
	for _, name := range names {
		src := readMustLF(t, name, "开机形状说明")
		for _, must := range shapeTruth[name] {
			if !strings.Contains(src, must) {
				t.Errorf("%s 里那句「%s」不见了：只把旧句子删干净不算对齐口径，"+
					"开机那条形状得有人正着说出来", name, must)
			}
		}
	}
}

func TestBootShapeCommentCitesALiveJudgement(t *testing.T) {
	// 注释点名了 TestBootDefaultsAreTheRuledShape，就得真有这一格，且它判的方向是「开机默认挂图标」。
	src := readMustLF(t, "desktop_flags_test.go", "开机形状判据")
	fn := "func TestBootDefaultsAreTheRuledShape("
	at := strings.Index(src, fn)
	if at < 0 {
		t.Fatalf("注释引用的判据 %s 不在了：要么改了名字（注释跟着改），要么整格被删（那条口径就再没人把关）", fn)
	}
	body := src[at:]
	if next := strings.Index(body[len(fn):], "\nfunc "); next > 0 {
		body = body[:len(fn)+next]
	}
	if !strings.Contains(body, "if !on[trayFlag]") {
		t.Fatal("TestBootDefaultsAreTheRuledShape 里那句「开机默认挂图标」的断言不见了：" +
			"注释说的是实况，实况得有人说")
	}
}

// around 取字节下标 i 附近 span 个 **rune** 当报错上下文：按字节切会把中文切成半个，
// 那条报错就变成一堆乱码 —— 而乱码里的围栏判决没人读得懂。
func around(s string, i, span int) string {
	r := []rune(s)
	ri := utf8.RuneCountInString(s[:i])
	lo, hi := ri-span, ri+span
	if lo < 0 {
		lo = 0
	}
	if hi > len(r) {
		hi = len(r)
	}
	return string(r[lo:hi])
}
