package app

// desktop_flags.go 的点名测试：登录项里那份「此刻开着哪几张桌面脸」。
//
// 这里最值得钉的一件事不是解析（boolFlagRequest 那套写法早有测试），而是**两个入口吃到同一份
// 判据、且都真把结果递给登记项**。少这一条，最可能的坏法是「服务模式下带上了、`--autostart=enable`
// 那条命令行路忘了」—— 两条路在两个文件里，编译什么都不说，而用户只走其中一条，
// 于是他的登录项从此差一个开关，而屏幕上没有任何一处会告诉他。

import (
	"regexp"
	"strings"
	"testing"
)

// TestDesktopFlagsFromArgsAreCanonical 规范化：只正形式、固定顺序、非法取值如实报。
func TestDesktopFlagsFromArgsAreCanonical(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string // 空格相连；空串表示「一条都不带」
	}{
		{"什么都没带 = 无头", []string{"--port=8080"}, ""},
		{"只带托盘", []string{"--tray"}, "--tray"},
		{"只带窗口", []string{"--window"}, "--window"},
		{"两张脸都带（顺序固定：托盘在前）", []string{"--window", "--tray"}, "--tray --window"},
		{"写显式 true 与简写同形", []string{"--tray=true", "--window=true"}, "--tray --window"},
		// 反形式与「本来没写」是同一件事：钉进登记项就是多一行没人需要的东西，
		// 而 Matches 逐字符比对，多余的那一行永远漂。
		{"--tray=false 不留痕", []string{"--tray=false", "--window"}, "--window"},
		{"--window=false 不留痕", []string{"--window=false", "--tray"}, "--tray"},
		{"重复出现只算一次", []string{"--tray", "--tray"}, "--tray"},
		// 后写的赢（与服务模式的开关解析一字不差 —— 那里同一面开关写两遍也是这个形状）：
		// 少了这一格，「看见第一个就定案」的实现对下面所有用例都是绿的。
		{"先 false 后不带 = 开", []string{"--tray=false", "--tray"}, "--tray"},
		{"先不带后 false = 关", []string{"--tray", "--tray=false"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := desktopFlagsFromArgs(c.args)
			if err != nil {
				t.Fatalf("解析不该失败：%v", err)
			}
			if strings.Join(got, " ") != c.want {
				t.Errorf("登记参数 = %q，期望 %q", strings.Join(got, " "), c.want)
			}
		})
	}
}

// TestDesktopFlagsRejectsGarbageValue 非法取值报error，不静默按 false 登记掉。
//
// 这一支单列出来是因为「静默按默认」恰好是最省事的实现：它让所有用例都绿，
// 而用户命令行上明明写了 `--tray=1`（那是他会用的写法之一），登记里却什么都没有。
func TestDesktopFlagsRejectsGarbageValue(t *testing.T) {
	for _, args := range [][]string{{"--tray=maybe"}, {"--window=yes"}, {"--tray", "--window="}} {
		if got, err := desktopFlagsFromArgs(args); err == nil {
			t.Errorf("%v 里的非法取值被静默吞了，返回 %v", args, got)
		}
	}
}

// TestBothAutostartEntriesShareOneCanonicaliser 静态围栏：两个登记入口必须共用同一份判据。
//
// 判据按「同一批调用」而非「都在场」来钉 —— 两处各自解析一遍 `--window=…` 的写法是这条链上
// 最省事的写法，而两遍解析的处置方式不可能一直一致（一处报错一处按默认）。
func TestBothAutostartEntriesShareOneCanonicaliser(t *testing.T) {
	serve := codeOf(t, "impl.go")
	cli := codeOf(t, "autostart_cli.go")

	// 真机那一条：先算出这份现值，再把它同时递给 Build（HTTP 面）与 handler（托盘/窗口）。
	flags := strings.Index(serve, "desktopFlags := desktopFlagsOf(")
	build := strings.Index(serve, "Build(config, config.DBPath(), listenPort, desktopFlags...)")
	auto := strings.Index(serve, "handler.NewDesktopAutostartHandler(config, listenPort, desktopFlags...)")
	if flags < 0 || build < 0 || auto < 0 {
		t.Fatalf("服务模式那条接线认不出：算=%d Build=%d handler=%d（两处调用点必须都吃 desktopFlags）", flags, build, auto)
	}
	if flags > build || flags > auto {
		t.Errorf("先算再传：算=%d Build=%d handler=%d", flags, build, auto)
	}
	// 最后一跳：Build **收下**参数不等于它把参数递给 HTTP 面 —— 可变参数「收下不用」在 Go 里
	// 既不报未使用也不在运行期说话，而表现是「两条脸里只有托盘那一条带着开关」。
	// 本轮就是这么漏的：runServe 两条调用点都钉了，Build 的函数体没人看。
	if !regexp.MustCompile(`DesktopFlags:\s+desktopFlags\b`).MatchString(serve) {
		t.Error("Build 收了 desktopFlags 却没把它放进 web.Deps —— 网页上点的那一次开启登记不出桌面开关")
	}
	// HTTP 面与进程内那一份必须是同一批开关，否则界面上点出来的与托盘上点出来的登记得不一样。
	if !strings.Contains(codeOf(t, "../web/factory.go"), "NewDesktopAutostartHandler(d.Config, d.Port, d.DesktopFlags...)") {
		t.Error("HTTP 面那份 handler 不再吃 d.DesktopFlags：两条脸登记的形状会分叉")
	}
	if !webHasFlagsField(t) {
		t.Error("web.Deps 里没有 DesktopFlags 这个来源了，上面的判据要一起改")
	}

	// 命令行那一条：吃整条 os.Args（rest 已被摘过），并走同一个规范化函数。
	cliFlags := strings.Index(cli, "desktopFlagsFromArgs(os.Args[1:])")
	entry := strings.Index(cli, "autostart.CurrentEntry(")
	if cliFlags < 0 {
		t.Fatal("--autostart 那条命令行路不再取桌面开关了：登录项会永远缺 `--window` / `--tray`")
	}
	if cliFlags > entry {
		t.Errorf("登记项建好之后才算开关（算=%d 建=%d）：那份现值根本没进 Entry", cliFlags, entry)
	}
	if !strings.Contains(cli, "desktopFlags...") {
		t.Error("--autostart 路里算出来了却没拼进登记参数")
	}
}

func webHasFlagsField(t *testing.T) bool {
	t.Helper()
	return regexp.MustCompile(`DesktopFlags\s+\[\]string`).MatchString(codeOf(t, "../web/factory.go"))
}
