package desktop

// 窗口形状这一族的判据用例（#47）。
//
// 这里能跑的正是「真机上极难复现」的那几种坏：显示器被拔掉、分辨率改小、文件被手改过。
// 真搬窗口的那一半（geometry_windows.go）不在任何一份纯函数用例里 —— 它错了表现为
// 「窗口跑到屏幕外」，只有真窗口量得出来，由 scratch 那侧的实机往返钉着。
//
// 但**什么时候**去搬、什么时候去抄的那条时间判据不在这个例外里：它跟操作系统无关，只是
// 长在 tagged 文件里所以本来量不到 —— 凡是被这样 exempted 掉的判断都先抽成纯函数
// （paceFor），否则能验它的只剩真机轮询的相位运气。

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func goodGeometry() WindowGeometry {
	return WindowGeometry{X: 120, Y: 80, W: 1280, H: 860}
}

func fullScreen() VirtualScreen { return VirtualScreen{X: 0, Y: 0, W: 1920, H: 1080} }

// ── 一份形状能不能用 ───────────────────────────────────────────────

func TestSaneRejectsEveryUnusableShape(t *testing.T) {
	for _, tc := range []struct {
		name string
		g    WindowGeometry
		want bool
	}{
		{"正常一份", goodGeometry(), true},
		{"负坐标（副在主屏左边）", WindowGeometry{X: -1936, Y: 0, W: 1280, H: 860}, true},
		{"4K 铺满", WindowGeometry{X: 0, Y: 0, W: 3840, H: 2160}, true},
		{"窄到叠在一起", WindowGeometry{X: 0, Y: 0, W: minRememberedW - 1, H: 860}, false},
		{"矮到只剩标题条", WindowGeometry{X: 0, Y: 0, W: 1280, H: minRememberedH - 1}, false},
		{"宽到荒谬（文件被手改过）", WindowGeometry{X: 0, Y: 0, W: maxRememberedSide + 1, H: 860}, false},
		{"高到荒谬", WindowGeometry{X: 0, Y: 0, W: 1280, H: maxRememberedSide * 2}, false},
		{"坐标离谱（CreateWindow 会说不出位置）", WindowGeometry{X: 1 << 30, Y: 0, W: 1280, H: 860}, false},
		{"坐标负到离谱", WindowGeometry{X: 0, Y: -(1 << 30), W: 1280, H: 860}, false},
		{"零值（没有文件时那份）", WindowGeometry{}, false},
	} {
		if got := tc.g.sane(); got != tc.want {
			t.Errorf("%s：sane()=%v want %v（%+v）", tc.name, got, tc.want, tc.g)
		}
	}
}

// TestReachableFromOnlyNeedsTheTitleBar 钉的是「回得来」的定义：顶边那条横线还剩得下标题条。
//
// 底边出界、右边出界都算回得来 —— 那是正常用法（贴底、铺满），把它们一并判死会让窗口
// 在最常见的几种形状上拒绝恢复，而这条判据的意义就是「别把用户放回一个找不到的地方」。
func TestReachableFromOnlyNeedsTheTitleBar(t *testing.T) {
	for _, tc := range []struct {
		name string
		g    WindowGeometry
		v    VirtualScreen
		want bool
	}{
		{"屏幕正中", goodGeometry(), fullScreen(), true},
		{"贴左上角", WindowGeometry{X: 0, Y: 0, W: 1280, H: 860}, fullScreen(), true},
		{"顶边压着屏幕下沿（差 1 像素都没了）", WindowGeometry{X: 100, Y: 1080, W: 1280, H: 860}, fullScreen(), false},
		{"整块在屏幕下方", WindowGeometry{X: 100, Y: 4000, W: 1280, H: 860}, fullScreen(), false},
		{"整块在屏幕左边、顶边没剩几个像素", WindowGeometry{X: -1300, Y: 100, W: 1280, H: 860}, fullScreen(), false},
		{"拖到左边副屏（顶边在负坐标里可见）", WindowGeometry{X: -1400, Y: 100, W: 1280, H: 860},
			VirtualScreen{X: -1920, Y: 0, W: 3840, H: 1080}, true},
		{"底边被切掉一截照样算", WindowGeometry{X: 100, Y: 300, W: 1280, H: 1400}, fullScreen(), true},
		{"右边出界但顶边还剩一半", WindowGeometry{X: 1200, Y: 100, W: 1280, H: 860}, fullScreen(), true},
		{"顶边只剩 minGrab 那一格", WindowGeometry{X: -1200, Y: 100, W: 1280, H: 860}, fullScreen(), true},
		{"顶边只剩 minGrab-1", WindowGeometry{X: -1201, Y: 100, W: 1280, H: 860}, fullScreen(), false},
		{"读不到屏幕（虚拟机、驱动没起来）", goodGeometry(), VirtualScreen{}, false},
		{"屏幕只有宽没有高", goodGeometry(), VirtualScreen{W: 1920}, false},
	} {
		if got := tc.g.reachableFrom(tc.v); got != tc.want {
			t.Errorf("%s：reachableFrom=%v want %v（g=%+v v=%+v）", tc.name, got, tc.want, tc.g, tc.v)
		}
	}
}

// ── 该取记住的那份还是取默认 ───────────────────────────────────────

func TestPlanRestoreKeepsTheDefaultWhenInDoubt(t *testing.T) {
	maxed := WindowGeometry{X: 8, Y: 8, W: 1904, H: 1032, Maximised: true}
	for _, tc := range []struct {
		name   string
		saved  WindowGeometry
		found  bool
		v      VirtualScreen
		apply  bool
		sameAs WindowGeometry
	}{
		{"没有文件", WindowGeometry{}, false, fullScreen(), false, WindowGeometry{}},
		{"有一份但坏到不能用", WindowGeometry{W: 10, H: 10}, true, fullScreen(), false, WindowGeometry{}},
		{"有一份但屏幕变了、它回不来", WindowGeometry{X: 1500, Y: 900, W: 1280, H: 860}, true, VirtualScreen{W: 800, H: 600}, false, WindowGeometry{}},
		{"读不到屏幕 ⇒ 不搬", goodGeometry(), true, VirtualScreen{}, false, WindowGeometry{}},
		{"正常一份 ⇒ 原样搬过去", goodGeometry(), true, fullScreen(), true, goodGeometry()},
		{"最大化不看屏幕（位置由工作区决定）", maxed, true, VirtualScreen{}, true, maxed},
		{"最大化也不看顶边在不在屏幕内", maxed, true, VirtualScreen{W: 640, H: 480}, true, maxed},
	} {
		got := planRestore(tc.saved, tc.found, tc.v)
		if got.Apply != tc.apply {
			t.Errorf("%s：Apply=%v want %v", tc.name, got.Apply, tc.apply)
		}
		// Apply 为假时**必须不带走何形状**：调用方据此一句都不做，让 Wails 自己的居中位生效。
		if got.Geometry != tc.sameAs {
			t.Errorf("%s：Geometry=%+v want %+v", tc.name, got.Geometry, tc.sameAs)
		}
	}
}

// ── 盘上那一份文件 ─────────────────────────────────────────────────

func TestGeometryRoundTripWritesOneFileAndReadsItBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desktop-window.json")
	want := WindowGeometry{X: -1400, Y: 20, W: 1600, H: 900, Maximised: true}
	if err := SaveGeometry(path, want); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	got, found := LoadGeometry(path)
	if !found {
		t.Fatal("刚写下的形状读不回来：往返两头对同一份 JSON 的理解不一致")
	}
	if !SameShape(got, want) {
		t.Errorf("往返变了：读到 %+v want %+v", got, want)
	}
	// 临时名必须被 rename 收掉：留在数据根里就是「每次写盘多一个文件」，用户会去 ls 数据根。
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "desktop-window.json" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("目录里该只剩那一份文件，得到 %v", names)
	}
}

func TestLoadGeometryTreatsEveryBadFileAsAbsent(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		body string
	}{
		{"空文件", ""},
		{"不是 JSON", "not json at all"},
		{"数字被写成字符串（手工编辑过）", `{"x":0,"y":0,"w":"1200","h":"800"}`},
		{"字段整段缺失", `{}`},
		{"坏到不能用的一份", `{"x":0,"y":0,"w":10,"h":10}`},
		{"数组而不是对象", `[1,2,3]`},
	} {
		path := filepath.Join(dir, "g-"+strconv.Itoa(len(tc.name))+".json")
		if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
			t.Fatal(err)
		}
		if g, found := LoadGeometry(path); found {
			t.Errorf("%s：坏文件被判成可用（读到 %+v）—— 宁可用默认位置，也别猜", tc.name, g)
		}
	}
	if _, found := LoadGeometry(filepath.Join(dir, "does-not-exist.json")); found {
		t.Error("没有文件却回 found=true")
	}
}

// TestSaveGeometryRefusesAnUnusableShape 拦的是「把上一次记对的那份覆盖成看不见的那份」。
//
// 轮询那边如果哪天真读到一份 0×0（窗口刚被销毁、getter 回了零值），这条是数据根里那份
// 文件唯一的守护者 —— 它坏了的表现为「下次开机回到默认位」，而那条正是这一族要修的缺陷。
func TestSaveGeometryRefusesAnUnusableShape(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "desktop-window.json")
	if err := SaveGeometry(path, WindowGeometry{X: 1, Y: 1, W: 10, H: 10}); err == nil {
		t.Fatal("写进来了一个看不见的形状")
	} else if !errors.Is(err, errBadGeometry) {
		t.Errorf("报错原因不对：%v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("被拒的写入留下了文件（err=%v）", err)
	}
	// 先存一份好的，再试着存坏的：坏的那一次必须一个字都不动。
	good := goodGeometry()
	if err := SaveGeometry(path, good); err != nil {
		t.Fatal(err)
	}
	if err := SaveGeometry(path, WindowGeometry{W: 1, H: 1}); err == nil {
		t.Fatal("覆盖检查没生效")
	}
	if back, found := LoadGeometry(path); !found || !SameShape(back, good) {
		t.Errorf("坏的一次写入碰坏了已有的文件：读到 %+v found=%v", back, found)
	}
}

func TestGeometryFileOfIsRootedOrEmpty(t *testing.T) {
	const name = "desktop-window.json"
	for _, tc := range []struct{ root, want string }{
		{`D:\dev\.mowen`, `D:\dev\.mowen` + string(os.PathSeparator) + name},
		{`/home/u/.mowen`, "/home/u/.mowen" + string(os.PathSeparator) + name},
		// 带尾分隔符的根很常见（filepath.Dir、配置里手写的），不能拼出双分隔符。
		{`D:\dev\.mowen\`, `D:\dev\.mowen` + string(os.PathSeparator) + name},
		// 根为空 ⇒ 整族不启用。**不是** "/desktop-window.json"：那会把用户的手感写到
		// 当前盘符的根上（没权限、换机器就找不到），而空串在壳那侧就是「不读也不写」。
		{"", ""},
		{`\`, ""},
		{"/", ""},
	} {
		if got := GeometryFileOf(tc.root); got != tc.want {
			t.Errorf("GeometryFileOf(%q)=%q want %q", tc.root, got, tc.want)
		}
	}
}

// TestSameShapeCatchesEveryField 钉的是轮询「要不要写盘」的那把比较。
//
// Maximised 那一格尤其要盯：只比四个数字的话，用户从最大化点回还原时形状没变（宽高是同一
// 套工作区尺寸的时刻很多），盘上就永远留着 maximised:true —— 下次开机直接是最大化，
// 而那是这一族最容易「安静地不生效」的一种坏法。
func TestSameShapeCatchesEveryField(t *testing.T) {
	base := goodGeometry()
	if !SameShape(base, goodGeometry()) {
		t.Error("两份相同读数被判成不同")
	}
	for _, tc := range []struct {
		name  string
		other WindowGeometry
	}{
		{"X 变了", WindowGeometry{X: base.X + 1, Y: base.Y, W: base.W, H: base.H}},
		{"Y 变了", WindowGeometry{X: base.X, Y: base.Y + 1, W: base.W, H: base.H}},
		{"W 变了", WindowGeometry{X: base.X, Y: base.Y, W: base.W + 1, H: base.H}},
		{"H 变了", WindowGeometry{X: base.X, Y: base.Y, W: base.W, H: base.H + 1}},
		{"只有最大化变了", WindowGeometry{X: base.X, Y: base.Y, W: base.W, H: base.H, Maximised: true}},
	} {
		if SameShape(base, tc.other) {
			t.Errorf("%s：SameShape 没认出来，这一轮不会写盘", tc.name)
		}
	}
}

// TestWailsSizeChannelWouldDriftEveryBoot 把「为什么不走 Wails 那两个尺寸 getter」这件事
// 变成一条跑得动的算式，而不是一段注释。
//
// 形状那两头现在自己量 win32（见 geometry_windows.go 的 currentGeometry）。想改回去的人一定
// 会说「差的又不是一个像素」—— 那就把那两个 getter 的算式照抄一遍推八趟：它们是**两个方向
// 各一次截断**（`物理*96/dpi` 与 `逻辑*dpi/96`），于是每一趟都往小的方向偏，而且在 125% 与
// 150% 这两档上八趟之后还没停。盘上那份是「记一次 → 下次开机贴上去 → 再记一次」的链，
// 单趟误差不重要，**不收敛**才要命：那正是用户说的「窗口每次开机小一点」。
func TestWailsSizeChannelWouldDriftEveryBoot(t *testing.T) {
	save := func(px, dpi int) int { return px * 96 / dpi }              // WindowGetSize
	restore := func(logical, dpi int) int { return logical * dpi / 96 } // WindowSetSize → MoveWindow
	stillMoving, worst := 0, 0
	for _, dpi := range []int{120, 125, 144, 150, 168, 192} {
		for px := 400; px <= 4000; px += 7 { // 步长 7：把除不尽的那些余数也扫到
			v, prev := px, px
			for boot := 0; boot < 8; boot++ {
				prev = v
				v = restore(save(v, dpi), dpi)
			}
			if v != prev {
				stillMoving++
			}
			if d := px - v; d > worst {
				worst = d
			}
		}
	}
	if stillMoving == 0 {
		t.Error("这条算式不再重现「每趟缩一点」（八趟后全部停住）：那份口径该重看，别急着改回 Wails")
	}
	if worst < 4 {
		t.Errorf("八趟累计缩水的最坏情况应当以像素级看得见，实得 %dpx", worst)
	}
}

// TestPaceForKeepsTheFastTierForTheWholeTrail 钉住「记下最后一笔之后追打一整段」这条节奏。
//
// 为什么这条必须是纯函数判据而不是真机那一格：旧形状「变过就只追一拍」在 drive47 场景 2 上
// 绿过一轮又红一轮 —— 差别只是协程的第一拍排在用户挪窗之前还是之后，也就是**轮询相位**。
// 靠相位过关的判据不是判据，而这一族在 tagged 文件里连编译都进不了测试二进制。
//
// 判据落在边界上：追打窗口之内一律快档（差一格也不行，那正是「半秒后又动一下」那一段时间），
// 窗口一过就回慢档 —— 静止的窗口不该被永久追着抄。
func TestPaceForKeepsTheFastTierForTheWholeTrail(t *testing.T) {
	for _, quiet := range []time.Duration{0, time.Millisecond, 200 * time.Millisecond,
		time.Second, geometryTrail - time.Millisecond} {
		if got := paceFor(quiet); got != geometryBusy {
			t.Errorf("距上次记账 %v 还在追打窗口里，下一拍该是快档，实得 %v", quiet, got)
		}
	}
	// 恰好等于窗口长度就出局：再追下去静止的窗口要一直快抄到永远。
	if got := paceFor(geometryTrail); got != geometryPoll {
		t.Errorf("追打窗口满了 (%v) 还不回慢档，下一拍 %v", geometryTrail, got)
		if got > geometryPoll {
			t.Error("慢档居然比 geometryPoll 还慢：那一档是「空闲」节奏")
		}
	}
	for _, quiet := range []time.Duration{geometryTrail + time.Nanosecond, time.Minute, time.Since(time.Time{})} {
		if got := paceFor(quiet); got != geometryPoll {
			t.Errorf("安静了 %v 还在按 %v 抄：没动过的窗口不该有额外读数", quiet, got)
		}
	}
	// 两档之间必须真有差距，而且快档真的快：把 geometryBusy 写成 1s 会让这一族退回单档，
	// 上面每一条照样全绿 —— 所以差距本身也要钉。
	if geometryBusy >= geometryPoll || geometryBusy >= geometryTrail/2 {
		t.Errorf("两档节奏不像话：快 %v 慢 %v 追打 %v", geometryBusy, geometryPoll, geometryTrail)
	}
	// 追打窗口短于一次挪动到关窗的手移时间就等于没有（说明里那半秒）；长到常驻则白烧读数。
	if geometryTrail < 5*geometryBusy || geometryTrail > 10*time.Second {
		t.Errorf("geometryTrail=%v 不在「够追完一次挪窗」与「不该常驻」之间", geometryTrail)
	}
}

// TestGeometryMovesTheWindowItselfInsteadOfViaWails 钉住「形状自己量、状态问 Wails」那条分界。
//
// 这一格是本批最像「围栏」的一格，也是最必要的一格：那个文件带 `windows && desktop` 标签，
// 不在任何测试二进制里，而换错的后果只有改了缩放或换了任务栏位置的那台机器看得见 ——
// 也就是说「改回 Wails 那两个 getter」这一步，包测试、真机复验（100% 缩放的原点 0,0 桌面上）
// 与台账里的行为格**全都量不出来**。唯一的屏障就是这里：
//   - 负向：WindowGetSize / WindowGetPosition / WindowSetSize / WindowSetPosition 一句都不许出现
//     （前两条混单位、后一条把入参加在本显示器工作区左上角之上，见文件里那两段说明；
//     尺寸那一头还会每趟开机缩一点且不收敛，见 TestWailsSizeChannelWouldDriftEveryBoot）；
//   - 正向：找窗必须同时按类名与本进程 pid 认（只按类名会认到别人家的 Wails 窗），搬窗必须
//     一次 SetWindowPos 到位且不带 z 序/前台那两件事；
//   - 状态那一头反过来：最大化仍然走 wailsruntime，Wails 自己那份最大化标记要与页面三枚钮同步。
func TestGeometryMovesTheWindowItselfInsteadOfViaWails(t *testing.T) {
	code := collapse(desktopCode(t, "geometry_windows.go"))
	for _, banned := range []string{
		"wailsruntime.WindowGetSize(",
		"wailsruntime.WindowGetPosition(",
		"wailsruntime.WindowSetSize(",
		"wailsruntime.WindowSetPosition(",
	} {
		if strings.Contains(code, collapse(banned)) {
			t.Errorf("形状那两头又走回 Wails 了（%s）：那两套货币与那句「加在工作区左上角之上」都会回来", banned)
		}
	}
	for _, need := range []string{
		collapse(`const wailsWindowClass = "wailsWindow"`),
		collapse("hwnd := selfWindow()"),
		collapse("x, y, w, h, ok := windowRect(hwnd)"),
		collapse("return WindowGeometry{X: x, Y: y, W: w, H: h, Maximised: wailsruntime.WindowIsMaximised(ctx)}, true"),
		collapse("if !setWindowRect(hwnd, g.X, g.Y, g.W, g.H) {"),
		collapse("wailsruntime.WindowMaximise(ctx)"),
		// 找窗那一步：认完类名还要认 pid，否则同一台机器上别家的 Wails 主窗也算「我们的窗」。
		collapse("procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))"),
		collapse("if int(pid) == me {"),
		// 一次到位，且不动 z 序、不抢前台。
		collapse("uintptr(swpNoZOrder|swpNoActivate)"),
		collapse("procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))"),
	} {
		if !strings.Contains(code, need) {
			t.Errorf("翻译那一步少了 %q（去掉空白后应能整段读到）", need)
		}
	}
	// 找不到句柄与搬被拒都各有退路，而且两条都不许硬试：搬错地方比不搬糟糕得多。
	for _, need := range []string{
		collapse("if hwnd == 0 {"),
		collapse("return WindowGeometry{}, false"),
	} {
		if !strings.Contains(code, need) {
			t.Errorf("缺了「搬不动就退回默认位」那一条退路：%q", need)
		}
	}
	// 自量的那两处读窗都要在采样那条口之后（不许有人绕过 sampleGeometry 直接读）。
	if n := strings.Count(code, collapse("hwnd := selfWindow()")); n != 2 {
		t.Errorf("selfWindow 应当正好被用两次（读一次、搬一次），实得 %d 次", n)
	}
}

// ── 文件形状（读源码判，先剥注释）────────────────────────────────

// TestGeometryFieldReachesTheSpecFromTheHost 钉住「路径出自数据根」这条接线。
//
// 两头各拼一遍文件名的话，写的一方与读的一方迟早分成两个文件，表现是「记住了但下次开机
// 没回来」—— 静默，且没人会去 ls 数据根。所以文件名只有一个出处（GeometryFileOf），
// 而宿主必须经过它。判据读的是 app 那两份源码，因此本包的桩构建同样跑得动。
func TestGeometryFieldReachesTheSpecFromTheHost(t *testing.T) {
	src := srcRootOf(t)
	for _, tc := range []struct {
		file  string
		needs []string
	}{
		{
			file:  filepath.Join("internal", "app", "window_cli.go"),
			needs: []string{"GeometryFile: desktop.GeometryFileOf(o.RootDir),", "RootDir string"},
		},
		{
			file:  filepath.Join("internal", "app", "impl.go"),
			needs: []string{"RootDir: config.RootDir(),"},
		},
	} {
		raw, err := os.ReadFile(filepath.Join(src, tc.file))
		if err != nil {
			t.Fatal(err)
		}
		code := collapse(codeOnly(t, tc.file, string(raw)))
		for _, want := range tc.needs {
			if !strings.Contains(code, collapse(want)) {
				t.Errorf("%s 里没找到接线 %q（去掉空白后应当能整段读到）", tc.file, want)
			}
		}
	}
}

// TestGeometryFileNameHasOneProducer 是上一条的另一半：文件名只许有一处字面量。
//
// 判据读代码不读注释（codeOnly 先把注释剥掉），所以「说明里提到 desktop-window.json」不算
// 第二处出处；测试文件里那份是判据自己写的期望值，也不算生产者。要防的形状很具体：宿主那边
// 再拼一个 `<root>/window.json`，两头各自都绿，而用户看到的是「记住了但下次开机没回来」。
func TestGeometryFileNameHasOneProducer(t *testing.T) {
	src := srcRootOf(t)
	var hits []string
	for _, root := range []string{filepath.Join(src, "internal", "app"), filepath.Join(src, "internal", "desktop")} {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(codeOnly(t, filepath.Base(path), string(raw)), "desktop-window.json") {
				hits = append(hits, filepath.Base(path))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(hits) != 1 || hits[0] != "geometry.go" {
		t.Errorf("文件名该只在 geometry.go 出现一次（GeometryFileOf 是唯一出处），实际落在 %v", hits)
	}
}

// collapse 去掉所有空白：printer 可能把 composite literal 打成一行、也可能换行，判据不该跟着
// 排版走。但整段原文去掉空白后必须**连续**出现 —— 允许中间插东西就等于允许这条接线不见。
func collapse(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// ── 壳那一侧的接线（读带标签的实现，无标签构建也能跑）──────────────

// TestGeometryAppliesBeforeTheHostIsNotified 钉住「搬窗口」排在「通知宿主」之前，以及退出
// 序列真的等那份写盘回执。
//
// 两条各有其失效样子，而且都只在真机上看得见：
//   - 搬窗口排在 OnReady 之后：OnReady 做的事是藏掉控制台黑窗，于是用户先看见一张居中窗、
//     再看见它自己跳走 —— 「记住位置」这件事的全部价值就是「它在我放下的地方」，那一下
//     跳动正好把这件事说破；
//   - 不等回执：最后一次挪动落在「协程还在写、进程已经退」之间，表现同样是「刚摆好的那次
//     没记住」。等必须有上限（geometryStopWait），否则一次坏掉的写盘会拖住整个退出序列。
//
// 判据读盘上那份文件而不是编译进来的那一份：无标签构建里这个文件不存在于二进制，
// 没有第二处能拦（与本包 TestShellReadiesTheHostOnlyWhenTheWindowStayedUp 同一条口径）。
func TestGeometryAppliesBeforeTheHostIsNotified(t *testing.T) {
	flat := collapse(desktopCode(t, "desktop_windows.go"))
	apply := strings.Index(flat, collapse("s.applyGeometry(ctx)"))
	track := strings.Index(flat, collapse("go s.trackGeometry(ctx)"))
	ready := strings.Index(flat, collapse("s.spec.OnReady()"))
	if apply < 0 || track < 0 || ready < 0 {
		t.Fatalf("搬窗口的接线认不出：apply=%d track=%d 通知=%d", apply, track, ready)
	}
	if !(apply < track && track < ready) {
		t.Errorf("搬窗口/起抄录/通知宿主三条不再按顺序（%d/%d/%d）", apply, track, ready)
	}
	for _, need := range []string{
		"geomStop:make(chanstruct{}),geomDone:make(chanstruct{})}",
		collapse("close(app.geomStop)"),
		collapse("case <-app.geomDone:"),
		collapse("case <-time.After(geometryStopWait):"),
		collapse("return runErr"),
	} {
		if !strings.Contains(flat, need) {
			t.Errorf("实现里少了 %q（去掉空白后应能整段读到）", need)
		}
	}
	// 两个通道必须**同时**建：只建一个的话 close(nil) panic 在退出路径上，
	// 而那条 panic 会吃掉后面整条收尾序列（服务不收尾、日志不 flush）。
	if strings.Contains(flat, "geomStop:make(chanstruct{})}") {
		t.Error("shell 只建了 geomStop 没建 geomDone：Run 末尾那一句会永远等不到回执")
	}
}

// TestGeometryTracksWhileAliveAndNeverAtStop 抄录那条协程自己得收口：回执无条件关、
// 而**每一次读窗口都发生在窗口还活着的时候**。
//
// 「没给文件」那一种也要把 geomDone 关掉 —— Run 末尾等的是这份回执，不关的话每次退出都要
// 空等满 500ms，而那正好是这一族最难归因的一种红（表现为「关窗口之后进程慢半拍才走」）。
//
// 「停机那一刻不再读」这一条是本轮真机跑出来的（2026-09-27，scratch/wailsdep/drive47.py）：
// 旧形状是「geomStop 里补读一次再写」，而那一刻 wails.Run 已经返回、窗口已经销毁 ——
// Wails 读尺寸要按窗口 DPI 换算，已销毁句柄的 DPI 是 0，于是整数除零 panic 带走整个进程。
// 包测试永远演不出这一幕（没有窗口），所以它同时需要这条文本判据与那一跑真机读数。
func TestGeometryTracksWhileAliveAndNeverAtStop(t *testing.T) {
	code := collapse(desktopCode(t, "geometry_windows.go"))
	head := collapse("func (s *shell) trackGeometry(ctx context.Context) {")
	sampleHead := collapse("func (s *shell) sampleGeometry(ctx context.Context) (g WindowGeometry, ok bool) {")
	track, atSample := strings.Index(code, head), strings.Index(code, sampleHead)
	if track < 0 || atSample < 0 {
		t.Fatalf("认不出函数头：track=%d sample=%d", track, atSample)
	}
	// body 只取 trackGeometry 自己那一段。下一份文件级函数就是它的右边界 —— 不切这一刀，
	// sampleGeometry 与 currentGeometry 的函数体也算进来了，下面那条「不许直接读」必假红。
	body := code[track:atSample]
	if !strings.HasPrefix(body[len(head):], collapse("defer close(s.geomDone)")) {
		t.Errorf("trackGeometry 的第一句不是 defer close(geomDone)：早返回的那一条路会把回执吞掉")
	}
	for _, need := range []string{
		collapse("case <-s.geomStop:"),
		collapse("cur, ok := s.sampleGeometry(ctx)"),
		// 三道闸合成一条，而且顺序要紧：读不到 / 没变 / 不值得记，任何一条都不许动 last ——
		// last 不动就意味着下一次判的是「相对上一次记对的那一份变了没有」。
		collapse("if !ok || SameShape(cur, last) || !cur.sane() {"),
		collapse("SaveGeometry(s.spec.GeometryFile, cur)"),
		// 两档节奏：静止一秒、记下最后一笔之后按 200ms 追打一段。少了第二档，「拖完不到一秒
		// 就点关闭」那一种就永久丢一次挪动，而那正是这一族唯一看得见的价值。
		// 判据切档只许走 paceFor 这一句、而且要在 for 的后置语句上（写在分支里的话，
		// 「写失败」那一条会漏 —— 挪动发生了却没记上，下一拍已经退回慢档）；两档本身的意义
		// 由 TestPaceForKeepsTheFastTierForTheWholeTrail 在纯函数上判。
		collapse("moved := time.Now().Add(-geometryTrail)"),
		collapse("for wait := geometryPoll; ; wait = paceFor(time.Since(moved)) {"),
		collapse("case <-time.After(wait):"),
		collapse("last = cur"),
		collapse("moved = time.Now()"),
	} {
		if !strings.Contains(body, need) {
			t.Errorf("抄录协程里少了 %q", need)
		}
	}
	// last 只在**写成功**之后才前进：写在错误分支之前（或者把那条 continue 摘掉）的话，
	// 一次写盘失败就被记成「已经记过了」，之后再也不重试 —— 表现同样是「那次挪动没记住」。
	if !strings.Contains(body, collapse("continue")+"}"+collapse("last = cur")) {
		t.Error("last 不是紧跟在「写成功」之后前进的：写失败那一次会被当成已记账")
	}
	// 「刚刚动过」那个时刻只许在**写成功**之后前进。写在采样闸门那一条分支里（窗口明明安静着，
	// 每拍却都被当成刚动过）的话，追打窗口被无限延长、节奏再也回不到慢档 —— 而这条坏法在
	// paceFor 自己身上完全看不出来，所以只能钉住两处相邻：闸门那条必须是**光一条 continue**。
	if !strings.Contains(body, collapse("if !ok || SameShape(cur, last) || !cur.sane() {")+"continue}") {
		t.Error("采样闸门那条分支里除了 continue 还做了别的事：静止的窗口会被永久追着抄")
	}
	if !strings.Contains(body, collapse("last = cur")+collapse("moved = time.Now()")) {
		t.Error("moved 不是紧跟在 last = cur 之后前进的：记账时刻与写盘成功之间又分了家")
	}
	// geomStop 那一条分支里**一次都不许读窗口**。这不是风格问题，是真机量出来的事故：那一句
	// 跑在 wails.Run 返回之后，窗口已经销毁，而 Wails 读尺寸要按窗口 DPI 换算
	// （`winc.ScaleToDefaultDPI` = `pixels*96/GetDpiForWindow(hwnd)`，已销毁的句柄回 0）
	// ⇒ 整数除零 panic 在这条协程里 ⇒ 整个进程带着没跑完的收尾序列一起没了（退出码 2）。
	// 判据切分支自己那一段：轮询那一条读窗口是天经地义的，整段比会假红。
	stopAt := strings.Index(body, collapse("case <-s.geomStop:"))
	tickAt := strings.Index(body, collapse("case <-time.After(wait):"))
	if stopAt < 0 || tickAt <= stopAt {
		t.Fatalf("认不出 geomStop 与到点那一条的边界：stop=%d tick=%d", stopAt, tickAt)
	}
	if stopBranch := body[stopAt:tickAt]; strings.Contains(stopBranch, "Geometry(ctx)") {
		t.Error("geomStop 分支里还在读窗口：那一刻它已经销毁了，读一次就 panic 一次（退出码 2 + 收尾序列不跑）")
	}
	// 读形状只许走 sampleGeometry 那一条口。直接读 currentGeometry 的那一种坏法很安静：
	// 窗口缩在任务栏里时 Win32 的矩形是系统占位值 (-32000,-32000)，它过得了 sane()（那条判
	// 的是坐标上限，不是这种「藏起来」），于是占位坐标被记进盘上；下次开机 planRestore 认它
	// 「回不来」，连上一次真正放下的位置都一起丢了 —— 用户看到的是「记性还不如没有」。
	if strings.Contains(body, collapse("s.currentGeometry(ctx)")) {
		t.Error("trackGeometry 里直接读了 currentGeometry：绕过采样闸门的那一路会把占位坐标写盘")
	}
	sample := code[atSample:]
	// 兜 panic 那一句必须是**第一个** defer：判据按前缀走，写在两次读窗之后的 recover
	// 拦不到第一次读——那一句自己就会炸。
	if !strings.HasPrefix(sample[len(sampleHead):], collapse("defer func() {")) {
		t.Error("sampleGeometry 的第一句不是那个兜 panic 的 defer：窗口正在销毁时读到的那一次会带走整个进程")
	}
	for _, need := range []string{
		collapse("if recover() != nil {"),
		collapse("g, ok = WindowGeometry{}, false"),
		collapse("if wailsruntime.WindowIsMinimised(ctx) {"),
	} {
		if !strings.Contains(sample, need) {
			t.Errorf("采样闸门里少了 %q", need)
		}
	}
	if strings.Index(sample, collapse("defer func() {")) > strings.Index(sample, "wailsruntime.") {
		t.Error("recover 的 defer 排在了第一次读窗口之后：那次读自己就会 panic")
	}
	// 轮询用的度量必须做过符号绕回：uintptr 直接转 int 时，读不到（-1）会长成一块
	// 宽到离谱的屏幕，于是「该不该搬」那道闸门常开。
	if !strings.Contains(code, collapse("return int(int32(uint32(r)))")) {
		t.Error("GetSystemMetrics 的返回值没有按 32 位有符号绕回")
	}
}

// desktopCode 读盘上那份带标签实现（判据只看代码，注释先剥掉）。
func desktopCode(t *testing.T, name string) string {
	t.Helper()
	rel := filepath.Join("internal", "desktop", name)
	raw, err := os.ReadFile(filepath.Join(srcRootOf(t), rel))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	return codeOnly(t, rel, string(raw))
}
