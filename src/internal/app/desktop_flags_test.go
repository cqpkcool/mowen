package app

// desktop_flags.go 的点名测试：登录项里那份「此刻开着哪几张桌面脸」，以及两张脸的默认本身。
//
// 这里最值得钉的一件事不是解析（readFlag 那套写法有自己的用例），而是**两个入口吃到同一份
// 判据、且都真把结果递给登记项**。少这一条，最可能的坏法是「服务模式下带上了、`--autostart=enable`
// 那条命令行路忘了」—— 两条路在两个文件里，编译什么都不说，而用户只走其中一条，
// 于是他的登录项从此差一个开关，而屏幕上没有任何一处会告诉他。
//
// 第二件值得钉的是那条**往返**（TestRegistrationRoundTrips）：登记项唯一的用途是让开机那一次
// 得到同一个形状。默认翻转之后「省略哪几行」不再是抄现值，而是一条推理 ——
// 推理错了的表现恰好是这条文件上面那段注释说的那件事：开机起来一个用户明说不要的形状。

import (
	"regexp"
	"strings"
	"testing"
)

// 两份构造出来的宿主事实：一台 Windows 桌面机（图标挂得上、构建带壳），一台什么都没有的无头机。
// 用例必须**点名递**它们，不许读真机器 —— 否则同一份用例在 Linux 上红，红的看起来像产品坏了。
var deskFacts = hostFacts{trayPossible: true, shellBuilt: true, resides: true, bare: false}
var headlessFacts = hostFacts{}

// bareDeskFacts 是「资源管理器里双击了图标」那一台：与 deskFacts 只差 bare 那一格。
//
// 2026-10-23 之前这一份没有存在必要 —— 窗口那一张脸的默认要吃托盘的结果，裸不裸只影响
// 「藏起来还是露面」，登记项里两种都一样是空。改判之后它第一次有了独立内容：裸启动**会**
// 开一张看得见的窗，而登记项**不许**因此多写一行（用户裁定：开机那一次仍然只挂托盘）。
// 下面那两格判的就是这两件事同时成立。
var bareDeskFacts = hostFacts{trayPossible: true, shellBuilt: true, resides: true, bare: true}

// TestDesktopFlagsFromArgsAreCanonical 规范化：只写与默认不同的那一面、固定顺序、非法取值如实报。
func TestDesktopFlagsFromArgsAreCanonical(t *testing.T) {
	cases := []struct {
		name  string
		facts hostFacts
		args  []string
		want  string // 空格相连；空串表示「一条都不带」
	}{
		// 开机那条命令行（带 --rootDir/--port ⇒ 不裸）的形状 = 托盘开、窗口关，一个字也不进登记项。
		{"开机默认形状，不登记开关", deskFacts, nil, ""},
		{"带参数也与开机默认同形 → 不登记开关", deskFacts, []string{"--port=8080"}, ""},
		{"写了 --tray 但与默认同形 → 不重复钉", deskFacts, []string{"--tray"}, ""},
		{"--no-tray 是要登记的那一面", deskFacts, []string{"--no-tray"}, "--no-tray"},
		{"--tray=false 与 --no-tray 同义", deskFacts, []string{"--tray=false"}, "--no-tray"},
		{"只带窗口", deskFacts, []string{"--window"}, "--window"},
		{"窗口关掉与默认同形 → 不留痕", deskFacts, []string{"--window=false"}, ""},
		{"两张脸都关掉 = 真·无头形状（要这一种得明写 --no-tray）", deskFacts, []string{"--no-tray", "--window=false"}, "--no-tray"},
		{"两张脸都开", deskFacts, []string{"--no-tray", "--window"}, "--no-tray --window"},
		{"顺序固定：托盘在前", deskFacts, []string{"--window", "--no-tray"}, "--no-tray --window"},
		{"重复出现只算一次", deskFacts, []string{"--no-tray", "--no-tray"}, "--no-tray"},
		// 后写的赢（与服务模式的开关解析一字不差 —— 那里同一面开关写两遍也是这个形状）：
		// 少了这一格，「看见第一个就定案」的实现对下面所有用例都是绿的。
		{"先关后开 = 开", deskFacts, []string{"--no-tray", "--tray"}, ""},
		{"先开后关 = 关", deskFacts, []string{"--tray", "--no-tray"}, "--no-tray"},
		// 无头机：托盘从来挂不上，所以它是默认关 —— 写 --no-tray 是废话，不登记。
		{"本平台挂不上图标：--no-tray 不留痕", headlessFacts, []string{"--no-tray"}, ""},
		{"本平台挂不上图标：窗口照样登记", headlessFacts, []string{"--window"}, "--window"},
		// 裸启动（双击图标）那一次**屏幕上有一张窗**，登记项里却一个字都不许多 ——
		// 用户裁定：开机拉起的那一次仍然只挂托盘。这两格是那条裁定在本族唯一进得了表的地方，
		// 因为「屏幕上」那一半走的是 startsVisible()、与这张表无关（见 window_default_test.go）。
		{"裸启动：窗露面但不登记（与开机默认同形）", bareDeskFacts, nil, ""},
		{"裸启动 + 关掉托盘：只登记托盘那一面，窗口仍不留痕", bareDeskFacts, []string{"--no-tray"}, "--no-tray"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := desktopFlagsForRegistration(c.args, c.facts)
			if err != nil {
				t.Fatalf("解析不该失败：%v", err)
			}
			if strings.Join(got, " ") != c.want {
				t.Errorf("登记参数 = %q，期望 %q", strings.Join(got, " "), c.want)
			}
		})
	}
}

// TestRegistrationRoundTrips 登记项的用途本身：开机那条命令行跑出来的形状，必须与登记那一刻一致。
//
// 为什么这条最值得钉：上面那张表判的是「写了什么」，而真正的判据是「开机得到什么」。
// 默认翻转之后这两件事第一次不相等 —— 省略行、写反行、把否定拼法登记成正形式，
// 都在「参数看起来对」的同时让下一次开机差一张脸，而那次开机不在任何测试里。
func TestRegistrationRoundTrips(t *testing.T) {
	corpus := [][]string{
		nil,
		{"--tray"},
		{"--tray=false"},
		{"--no-tray"},
		{"--window"},
		{"--window=false"},
		{"--no-tray", "--window"},
		{"--tray", "--window=false"},
		{"--window", "--no-tray"},
	}
	for _, facts := range []hostFacts{deskFacts, headlessFacts, {trayPossible: true, shellBuilt: true, resides: true, bare: true}} {
		for _, args := range corpus {
			now, err := desktopFlagsRequested(args, facts)
			if err != nil {
				t.Fatalf("%v / %+v：%v", args, facts, err)
			}
			registered := desktopFlagsOf(now, bootDefaults(deskBootOnly(facts)))
			// 开机那条命令行 = exe + 固定的两项 + 登记进去的开关。固定的两项让 bare 恒为假。
			boot := append([]string{"--rootDir", `D:\data`, "--port", "8420"}, registered...)
			got, err := desktopFlagsRequested(boot, deskBootOnly(facts))
			if err != nil {
				t.Fatalf("开机那条命令行 %v：%v", boot, err)
			}
			for _, spec := range desktopFlagOrder {
				if got[spec.on] != now[spec.on] {
					t.Errorf("%v（facts %+v）登记成 %v，开机跑出来窗口=%v 托盘=%v，而当时是 窗口=%v 托盘=%v",
						args, facts, registered, got[windowFlag], got[trayFlag], now[windowFlag], now[trayFlag])
				}
			}
		}
	}
}

// deskBootOnly 把「登记那一刻」的事实换成「开机那一刻」会成立的那两份：
// 被登录项拉起来的一定驻留，也一定不裸（命令行里必然带着 --rootDir 与 --port）。
func deskBootOnly(f hostFacts) hostFacts {
	f.resides = true
	f.bare = false
	return f
}

// TestDesktopFlagsRejectsGarbageValue 非法取值报 error，不静默按 false 登记掉。
//
// 这一支单列出来是因为「静默按默认」恰好是最省事的实现：它让所有用例都绿，
// 而用户命令行上明明写了 `--tray=1`（那是他会用的写法之一），登记里却什么都没有。
func TestDesktopFlagsRejectsGarbageValue(t *testing.T) {
	for _, args := range [][]string{
		{"--tray=maybe"},
		{"--window=yes"},
		{"--tray", "--window="},
		// 否定拼法不接取值：放过去它就**留在参数里**往下走，配置层收到的是一份天外来客。
		{"--no-tray=false"},
		{"--no-tray=maybe"},
	} {
		if got, err := desktopFlagsForRegistration(args, deskFacts); err == nil {
			t.Errorf("%v 里的非法取值被静默吞了，返回 %v", args, got)
		}
	}
}

// TestBootDefaultsAreTheRuledShape 「开机那条光秃秃的命令行」的形状就是裁定那条：托盘开、不开窗。
//
// 单独一格是因为整套规范化都踩在这份读数上：它错一格不会到处报错，只会让每个人开机那天
// 多一张脸或少一枚图标。
func TestBootDefaultsAreTheRuledShape(t *testing.T) {
	on := bootDefaults(deskFacts)
	if !on[trayFlag] {
		t.Errorf("带壳的 Windows 开机默认不挂图标 —— 与 2026-09-28 的裁定相反")
	}
	if on[windowFlag] {
		t.Errorf("开机默认开出窗口 —— 用户裁定开机那一次只挂托盘，窗口要显式 --window 才登记")
	}
	if got := bootDefaults(headlessFacts); got[trayFlag] || got[windowFlag] {
		t.Errorf("无头机默认开出脸来了：%v", got)
	}
	// 冒烟那一次两张脸都不套默认：跑完就退，默认对它没有意义。
	// 判的是 desktopFaces（真机那一条路），不是 bootDefaults —— 后者刻意把 resides 改回真，
	// 因为被登记下去的那一条命令行总归是要驻留的。
	smoke := deskFacts
	smoke.resides = false
	if got := desktopFaces(faceRequest{facts: smoke}); got[trayFlag] || got[windowFlag] {
		t.Errorf("冒烟式运行被套上了桌面默认：%v", got)
	}
	// 静态那一半，理由不是讲究而是实测：bootDefaults 里那两格强制（resides=true / bare=false）
	// **行为看不见**，而且看不见的原因在 2026-10-23 换过一次 ——
	//   - 旧的那一份：托盘那道闸门排在窗口前面（trayOn 为真时窗口恒假），把 bare 写成 true
	//     上面三条判据照样全绿（台账 FA5 就是这一格）；
	//   - 现在这一份：两张脸不再互相遮蔽，可 registers() 替它接住了 —— 把 bare 写成 true 时
	//     窗口那格算出来是 windowDefaulted，而它在登记视图里仍为假，三条判据照样全绿。
	// 也就是说这一格**仍然**只有文本看得见，只是遮它的从闸门换成了谓词。它守的还是同一份事实：
	// 「开机那条命令行是拼出来的、必然带着 --rootDir 与 --port」。猜错它的代价今天落在
	// resides 那格上（冒烟不参与默认），明天可能落在 registers() 上 —— 谁把 registers() 改成
	// startsVisible()（那正是「开机凭空多一扇窗」那条裁定的破法），bare 这一格立刻从看不见
	// 变成往每个人的登录项里登记一张落空的脸。
	body := funcBody(t, codeOf(t, "desktop_flags.go"), "bootDefaults")
	for _, need := range []*regexp.Regexp{
		regexp.MustCompile(`f\.bare\s*=\s*false`),
		regexp.MustCompile(`f\.resides\s*=\s*true`),
	} {
		if !need.MatchString(body) {
			t.Errorf("bootDefaults 里少了 %s：那份「开机命令行必然带着 --rootDir 与 --port」的事实被写成了猜的", need)
		}
	}
}

// TestHostFactsAreReadFromTheHost 静态围栏：currentHostFacts 那四格里除 bare 之外都必须
// 现场读，一个常量都不许写。
//
// 三条判据都吃到**收尾那个逗号**：只判「表达式在场」的话，`trayPossible: tray.Supported() || true,`
// 这种「看着还在、实际恒真」的改写照样绿（台账 N3 第一轮的红就是靠这条咬住的）。
// 三个常量各有自己的坏法：`trayPossible: true` 让 linux 与无桌面会话的每一次默认启动都去挂
// 一枚挂不上的图标（并把「本平台没有托盘形态」那句真话变成噪音）；`resides: true` 让冒烟模式
// 被套上桌面脸；`shellBuilt: true` 则把一条开机必然落空的窗口登记进登录项。
func TestHostFactsAreReadFromTheHost(t *testing.T) {
	body := funcBody(t, codeOf(t, "desktop_flags.go"), "currentHostFacts")
	for _, need := range []*regexp.Regexp{
		regexp.MustCompile(`trayPossible:\s*tray\.Supported\(\),`),
		regexp.MustCompile(`shellBuilt:\s*desktop\.ShellBuilt\(\),`),
		regexp.MustCompile(`resides:\s*true,\s*bare:\s*bare`),
	} {
		if !need.MatchString(body) {
			t.Errorf("currentHostFacts 里没有 %s：这一格被写成常量之后，纯函数那张表全绿而真机上多一张脸", need)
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
	on := strings.Index(serve, "desktopOn := trayOn || windowOn")
	build := strings.Index(serve, "Build(config, config.DBPath(), listenPort, desktopOn, desktopFlags...)")
	auto := strings.Index(serve, "handler.NewDesktopAutostartHandler(config, listenPort, desktopFlags...)")
	if flags < 0 || on < 0 || build < 0 || auto < 0 {
		t.Fatalf("服务模式那条接线认不出：算=%d 脸=%d Build=%d handler=%d（两处调用点必须都吃 desktopFlags）", flags, on, build, auto)
	}
	if flags > build || flags > auto || on > build {
		t.Errorf("先算再传：算=%d 脸=%d Build=%d handler=%d", flags, on, build, auto)
	}
	// 那一份现值必须吃 plan.registrationView()，而不是在调用点当场拼一张 map。
	// 2026-10-23 起「屏幕上有没有窗」（startsVisible）与「登记项里写不写 --window」（registers）
	// 是两件事，而调用点手里那份现值是前者（windowOn）—— 就地拼 map 的后果是把双击那一趟的
	// 默认窗口钉进每个人的开机桌面，且全仓只有这一行看得见（两张脸的表各自都绿）。
	if !strings.Contains(serve, "desktopFlagsOf(plan.registrationView(), bootDefaults(") {
		t.Error("登记项那份现值不再取 plan.registrationView()：要么是按 windowOn 拼的（开机会多一扇窗），要么另写了一份判据")
	}
	// 「开着几张脸」与「偏离了几条」必须是两个表达式。这条不是形式主义：#68 把登记项的规范化
	// 改成「只写与缺省不同的那一面」之后，`--no-tray` 第一次进了那份列表，于是当时那句
	// `len(d.DesktopFlags) > 0` 把最该判掉的一种（明确关掉托盘的无头服务）判成了「开着桌面脸」，
	// 表现是 e2e 里那条 reveal 真的去起浏览器（C22/C24）。
	if !regexp.MustCompile(`DesktopOn:\s+desktopOn\b`).MatchString(serve) {
		t.Error("Build 收了 desktopOn 却没递给 web.Deps —— 参数收下不用在 Go 里既不报编译错也不在运行期说话")
	}
	if strings.Contains(serve, "len(desktopFlags) > 0") {
		t.Error("把 desktopFlags 的长度当成「开着桌面脸」：那份列表记的是偏离项，`--no-tray` 也在里面")
	}
	// 与真机那一条比的是**同一份** boot 默认：两处各写一份 defaults 迟早分叉。
	if n := strings.Count(serve, "bootDefaults(currentHostFacts(") + strings.Count(codeOf(t, "desktop_flags.go"), "bootDefaults(facts)"); n != 2 {
		t.Errorf("bootDefaults 的调用点是 %d 处（真机 1 + 命令行路 1），一处漏了登记项就会按错的默认省略行", n)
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
	// 真实现必须真的取本机事实，而不是把测试里那份常量抄一遍。
	wrapper := codeOf(t, "desktop_flags.go")
	if !strings.Contains(wrapper, "return desktopFlagsForRegistration(args, currentHostFacts(false))") {
		t.Error("desktopFlagsFromArgs 不再用 currentHostFacts：登记的默认与真实进程不是一回事")
	}
}

// TestFaceWantedCoversBothFaces 钉住「这一趟是来要界面的」那一条判据本身。
//
// 第一条是 #82 复现出来的那一格的**今天版本**：判据本体一个字没改（windowOn || (trayOn && bare)），
// 改的是它上游 —— 2026-10-23 起带壳的裸启动 windowOn 自己就为真，于是后一半只剩下没壳那种构建
// 上还有独立内容（那张窗压根建不出来，可对面那一个实例仍能替用户把界面叫出来，reveal 退到浏览器）。
// 两条都在表里点名，因为这两个方向坏法不同：
//   - 后一半整删 ⇒ 没有壳的那一次双击被判定为「不是来要界面的」，抢锁被拒后只剩一行日志
//     （#82 的原样：A 格 0.13 秒退出、日志里没有那两句话，真机读数在 scratch/wailsdep/drive82.py）；
//   - 前一半写成无条件 ⇒ 被脚本带参数拉起的人也去叫醒界面，e2e 与登录项那两次拉起凭空多出一扇窗。
//
// 为什么这条纯函数判据不多余：下游吃的是它的结果，而这张表判的是「四个真值的组合」——
// 上游换了默认形状时，只有这张表会指着某一格说「这一格今天已经到不了了」，从而逼那次改判
// 重新读一遍下游（见 TestFaceWantedIsReadFromOnePlace 数 wantsFace 的出现次数）。
func TestFaceWantedCoversBothFaces(t *testing.T) {
	for _, c := range []struct {
		name                         string
		windowOn, trayOn, bare, want bool
	}{
		// 今天带壳那一次双击走的是第二行；这一行是没壳那种构建（Linux／无桌面）上的同名形状。
		{"没壳的构建上裸启动：只有托盘，仍然算「来要界面」", false, true, true, true},
		{"带壳的裸启动：窗本来就开着，windowOn 那一项先赢", true, true, true, true},
		{"显式要窗口、带了别的参数（登录项登记了 --window 就是这一种）", true, false, false, true},
		{"窗口与托盘都开着、命令行不裸", true, true, false, true},
		{"脚本带参数拉起、托盘按默认开着：不许往他屏幕上放东西", false, true, false, false},
		{"--no-tray 且本次构建没有壳（Linux／无头）：两张脸都没有", false, false, true, false},
		{"纯无头服务", false, false, false, false},
	} {
		if got := faceWanted(c.windowOn, c.trayOn, c.bare); got != c.want {
			t.Errorf("%s：判成 %v，应为 %v", c.name, got, c.want)
		}
	}
}

// TestFaceWantedIsReadFromOnePlace 静态围栏：这一条判据只许有**一处**写法，下游只许读那一份现值。
//
// 这不是风格问题，是本轮那个缺陷的根因形状：同一个人被两条路径用两种表达式回答，#68 改判
// 那天只搬动了其中一条，另一条（黑窗保险）就在出厂形状下整条不可达了，而全仓没有一格会红 ——
// 包测试吃的是递进去的四个真值，它判不出「上游递的那个真值在默认形状下永远不真」。
//
// 下游曾经是两个（唤醒那一支 + 启动失败时留住黑窗那一句），2026-10-07 藏控制台整族退场后
// 只剩唤醒那一支。判据因此收成「算一次 + 读一次 = 名字在 impl.go 里正好出现两次」：
// 再多一次就是有人就地又算了一遍，或者第二个下游悄悄回来了却没重新裁定过它。
func TestFaceWantedIsReadFromOnePlace(t *testing.T) {
	// 每一枚钉都先过 collapseWS —— 两份文本比较的是**同一种形状**（全部空白被洗掉）。
	// 直接把带空格的源码原文当判据串写在这里会永远读不到，而那种红看起来像「接线没改」。
	pin := collapseWS
	serve := pin(codeOf(t, "impl.go"))
	if n := strings.Count(serve, pin("wantsFace := faceWanted(windowOn, trayOn, bare)")); n != 1 {
		t.Errorf("runServe 里那份现值算了 %d 次（应为正好一次），两处各算就是两条判据", n)
	}
	if n := strings.Count(serve, "wantsFace"); n != 2 {
		t.Errorf("wantsFace 在 impl.go 里出现 %d 次（应为「算一次 + 读一次」共两次）", n)
	}
	if !strings.Contains(serve, pin("if wantsFace {")) {
		t.Error("被锁拒掉那一条不再读 wantsFace：判据与下游会从中间分叉（本轮缺陷的原样）")
	}
	// 反向：那条展开式不许留在调用点。留着它就是「改一处漏一处」的下一次。
	if strings.Contains(serve, pin("windowOn || (trayOn && bare)")) {
		t.Error("impl.go 里又出现了展开的 `windowOn || (trayOn && bare)`：判据必须只住在 faceWanted 一处")
	}
	def := pin(codeOf(t, "desktop_flags.go"))
	if !strings.Contains(def, pin("func faceWanted(windowOn, trayOn, bare bool) bool {")) {
		t.Fatal("faceWanted 的函数头认不出（改名要连同下游与这份围栏一起改）")
	}
	if n := strings.Count(def, pin("return windowOn || (trayOn && bare)")); n != 1 {
		t.Errorf("判据本体出现 %d 次（应为 1）", n)
	}
}

func webHasFlagsField(t *testing.T) bool {
	t.Helper()
	return regexp.MustCompile(`DesktopFlags\s+\[\]string`).MatchString(codeOf(t, "../web/factory.go"))
}
