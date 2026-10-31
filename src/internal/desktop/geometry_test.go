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

// TestWaitTrackerReceiptOnlyWaitsWhenTheTrackerRan 真的把「退出时等不等那份写盘回执」跑三遍。
//
// 出处是 #83：抄形状的协程只在 OnStartup 走到那一行时才起，而两种退出里它压根没跑（停止信号
// 落在建窗口之前的那几百毫秒 / wails.Run 建窗口半路失败，比如本机没有 WebView2 Runtime）。
// 那时 geomDone 永远无人关，无条件等就是每次退出白等满上限 —— 最疼的那一次正是降级那一格：
// 用户双击图标后屏幕上什么都没有，等的就是紧随其后的那句解释，而这一等把它推后了半秒。
//
// 为什么这三格值得执行而不是钉文本：判断本身与操作系统无关（一条 select、一个布尔、一个上限），
// 只是长在 tagged 文件旁边所以本来量不到 —— 抽出来就能真跑（同 paceFor 的口径）。三格两两互补：
// 删掉闸门第一格红，删掉「等回执」那条 select 分支第二格红，反过来把上限当摆设第三格红。
func TestWaitTrackerReceiptOnlyWaitsWhenTheTrackerRan(t *testing.T) {
	const limit = 120 * time.Millisecond

	t.Run("协程没起：不等那份不会来的回执", func(t *testing.T) {
		done := make(chan struct{}) // 这一趟没有生产者：trackGeometry 根本没跑
		start := time.Now()
		waitTrackerReceipt(done, false, limit)
		if spent := time.Since(start); spent >= limit/2 {
			t.Errorf("没起协程还等了 %v（上限 %v）：#83 那次空等原样回来了", spent, limit)
		}
	})

	t.Run("起了协程：回执一到就走", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			time.Sleep(limit / 6)
			close(done)
		}()
		start := time.Now()
		waitTrackerReceipt(done, true, limit)
		if spent := time.Since(start); spent >= limit/2 {
			t.Errorf("回执 %v 就到了却等到 %v：等回执那条分支没生效，写得再快也要等满上限", limit/6, spent)
		}
	})

	t.Run("起了协程但那次写盘卡住：等满上限就走，绝不挂死", func(t *testing.T) {
		done := make(chan struct{}) // 协程起了，但那一次写盘再也不回来
		start := time.Now()
		waitTrackerReceipt(done, true, limit)
		spent := time.Since(start)
		if spent < limit*9/10 {
			t.Errorf("协程起了、回执没到，却只等了 %v（上限 %v）：那等于不等，最后一次挪动会被进程先退掉", spent, limit)
		}
		if spent > 2*limit {
			t.Errorf("上限 %v 没兜住，实等 %v：一次坏掉的写盘拖住了整条收尾序列", limit, spent)
		}
	})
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
	// #81：GetWindowRect 量的是「此刻屏幕上占着哪一块」，最大化时那是整块工作区 —— 实测
	// 2582x1562@-11,-11 把用户放下的 1200x840@180,135 顶掉（scratch/t81/drive81.py）。
	// 记账那一头只许问还原矩形。
	if strings.Contains(code, collapse(`user32.NewProc("GetWindowRect")`)) {
		t.Error("读形状又走回 GetWindowRect 了：最大化那一种会把普通位置抹掉")
	}
	for _, need := range []string{
		collapse(`const wailsWindowClass = "wailsWindow"`),
		collapse("hwnd := selfWindow()"),
		collapse("x, y, w, h, ok := normalRect(hwnd)"),
		collapse("return WindowGeometry{X: x, Y: y, W: w, H: h, Maximised: wailsruntime.WindowIsMaximised(ctx)}, true"),
		collapse("if !setWindowRect(hwnd, g.X, g.Y, g.W, g.H) {"),
		collapse("wailsruntime.WindowMaximise(ctx)"),
		// 找窗那一步：认完类名还要认 pid，否则同一台机器上别家的 Wails 主窗也算「我们的窗」。
		collapse("procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))"),
		collapse("if int(pid) == me {"),
		// 一次到位，且不动 z 序、不抢前台。
		collapse("uintptr(swpNoZOrder|swpNoActivate)"),
		// 还原矩形那一头：length 必须在调用**之前**设成结构体自身的字节数，否则
		// GetWindowPlacement 一律回 FALSE 且不报错（与 monitorInfo.cbSize 同一族坑：设错了
		// 不是红，是读数永远拿不到，于是这一族整条失忆）。两处调用各自都要设，所以两处都钉。
		collapse("procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))"),
		collapse("procSetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))"),
	} {
		if !strings.Contains(code, need) {
			t.Errorf("翻译那一步少了 %q（去掉空白后应能整段读到）", need)
		}
	}
	if n := strings.Count(code, collapse("wp.length = uint32(unsafe.Sizeof(wp))")); n != 2 {
		t.Errorf("WINDOWPLACEMENT 的 length 应当在两处调用前各设一次（读一处、写一处），实得 %d 次", n)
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
	// 自量的那几处读窗都要在采样那条口之后（不许有人绕过 sampleGeometry 直接读）。
	// 四次：读形状一次、贴普通矩形一次、最大化那一种写还原矩形一次、首次那份初始形状读窗一次
	//（2026-10-23 裸启动按主屏工作区九成居中；它顶掉了 2026-10-19 那条「左键点托盘把藏着的主窗
	// 居中」—— 藏着的窗这一族整删，居中改排在没有任何记忆那一次，见 applyInitialGeometry）。
	if n := strings.Count(code, collapse("hwnd := selfWindow()")); n != 4 {
		t.Errorf("selfWindow 应当正好被用四次（读一次、贴普通位一次、贴还原矩形一次、初始摆放读一次），实得 %d 次", n)
	}
}

// ── 初始尺寸夹进工作区（#57）───────────────────────────────────────

// TestFitToWorkAreaOnlyShrinksAndOnlyWhenTheScreenIsKnown 钉住开窗前那一夹的四条口径。
//
// 这一格的存在理由是真机量出来的那一种坏（scratch/wailsdep/drive57.py）：没有上限时 Windows
// 不缩窗，而是夹到「整屏 + 一圈隐形边框」再按工作区居中，于是顶边落到屏幕外 29 物理像素，
// 无边框窗的三枚窗口钮第一次开机就看不见。判据要能分别指住「没夹」「只夹了一维」
// 「读数坏了还硬夹」和「把比屏幕小的那次也缩了」这四种不同的坏法。
//
// dpi 那一列不是装饰：areaW/areaH 是**物理**像素，w/h 是**逻辑**像素，两者之间差着 dpi/96 倍。
// 旧表里那些 1707x1027 是从**无感知探针**那一侧抄来的读数（本机 150% 的物理工作区其实是
// 2560x1540，见 scratch/areaprobe/probe.exe），所以它们只能配 dpi=96 那一档；把 150% 真值
// 挂到 1707 那类数字上就是第二次踩同一个货币坑，2026-10-23 修这一处时按读数把行名一并摆正。
func TestFitToWorkAreaOnlyShrinksAndOnlyWhenTheScreenIsKnown(t *testing.T) {
	for _, tc := range []struct {
		name               string
		w, h, areaW, areaH int
		dpi                int
		wantW, wantH       int
	}{
		{"100% 屏（dpi=96）上默认尺寸一个都不改", 1280, 860, 1707, 1027, 96, 1280, 860},
		{"150% 的 2560x1600（本机读数）：默认尺寸仍在屏内，一个都不改", 1280, 860, 2560, 1540, 144, 1280, 860},
		// 这一行是 Q1 那条缺陷的形状本身：860 逻辑高换算成 1290 物理高，比整块屏（1080 物理）还高，
		// 而旧判据拿 860 与 1014 一比就放行了。夹完之后 676 逻辑 = 1014 物理，正好落在工作区里。
		{"150% 的 1920x1080 笔电：高度顶出屏，夹到 676", 1280, 860, 1920, 1014, 144, 1280, 676},
		{"150% 屏上超宽的窗：夹的是逻辑上限 1706，不是物理 2560", 4000, 3000, 2560, 1540, 144, 1706, 1026},
		{"125% 的 1366x768：两维都夹", 1280, 860, 1366, 728, 120, 1092, 582},
		{"200%（dpi=192）：两维都夹", 1280, 860, 1920, 1040, 192, 960, 520},
		{"宽高都超出：两维一起夹", 4000, 3000, 1707, 1027, 96, 1707, 1027},
		{"只宽超（超宽屏上的高窄窗）", 4000, 600, 1707, 1027, 96, 1707, 600},
		{"只高超", 1280, 3000, 1707, 1027, 96, 1280, 1027},
		// 正好等于工作区是「铺满」那一种正常形状，不该被当成超出（判据是 > 而不是 >=）。
		{"正好铺满工作区", 1707, 1027, 1707, 1027, 96, 1707, 1027},
		{"4K 屏上的 4K 窗", 3840, 2160, 3840, 2113, 96, 3840, 2113},
		// 工作区比下限还小：屏幕赢过 minWidth —— 一个比 640 窄但完整可见的窗，
		// 好过一个 640 宽却被推到屏幕外、连钮都点不着的窗。
		{"小屏（远程桌面 800x600）上的默认尺寸", 1280, 860, 800, 560, 96, 800, 560},
		{"读不到工作区（一块屏都没认出来）：一个都不改，dpi 再真也不参与", 4000, 3000, 0, 0, 144, 4000, 3000},
		{"读数只坏了一维：整条都不夹", 4000, 3000, 1707, 0, 144, 4000, 3000},
		{"读成负数（API 把 -1 交回来）：整条都不夹", 4000, 3000, -1, 1027, 144, 4000, 3000},
		// DPI 读数坏掉那一档退的是「不换算」＝修之前的行为，不是「把窗缩到看不见」。
		{"DPI 回 0：退回不换算", 1280, 860, 2560, 1540, 0, 1280, 860},
		{"DPI 回负数：同样退回不换算", 1280, 860, 2560, 1540, -1, 1280, 860},
	} {
		gotW, gotH := fitToWorkArea(tc.w, tc.h, tc.areaW, tc.areaH, tc.dpi)
		if gotW != tc.wantW || gotW > tc.w {
			t.Errorf("%s：宽 (%d,%d,%d,%d,dpi=%d)=(%d,%d) want (%d,%d)",
				tc.name, tc.w, tc.h, tc.areaW, tc.areaH, tc.dpi, gotW, gotH, tc.wantW, tc.wantH)
			continue
		}
		if gotH != tc.wantH {
			t.Errorf("%s：高 (%d,%d,%d,%d,dpi=%d)=(%d,%d) want (%d,%d)",
				tc.name, tc.w, tc.h, tc.areaW, tc.areaH, tc.dpi, gotW, gotH, tc.wantW, tc.wantH)
		}
	}
	// 这一夹只许往小里改：任何一次「把窗口放大」都是另一件事（那是 clampSize 的下限），
	// 混在一处写就会在某个缩放置顶的时刻把默认窗撑满整屏。
	for _, tc := range [][5]int{
		{1000, 700, 1920, 1080, 96},
		{1280, 860, 1280, 860, 96},
		{2000, 900, 2560, 1540, 144},
		{640, 480, 1920, 1014, 144},
	} {
		if w, h := fitToWorkArea(tc[0], tc[1], tc[2], tc[3], tc[4]); w > tc[0] || h > tc[1] {
			t.Errorf("这一夹把尺寸放大了：(%d,%d)→(%d,%d) 上限(%d,%d) dpi=%d",
				tc[0], tc[1], w, h, tc[2], tc[3], tc[4])
		}
	}
}

// TestClampedInitialSizeFitsAfterWailsScalesItUp 是本族唯一一条「跨货币」的性质判据：
// 夹完的那个**逻辑**尺寸，被 Wails 按 dpi/96 放大成物理像素之后，仍然不得超过工作区。
//
// 为什么必须有它，而不靠上面那张表：那张表逐格钉的是「该夹成几」，而这些数字全是人抄进来的；
// 抄错一格（比如把 150% 的本机写成 1707）就是全表绿、真机坏。这一条钉的是**关系**：
// 换算用的算术必须与 Wails 那一条同源（`ScaleWithDPI = pixels*dpi/96`，两处都是截断除法），
// 于是 dpi 从 100% 一路排到 200%、上限从远程桌面一路排到 4K，任何一格算歪都会在这里红。
//
// 末尾那两条计数是判据自己的**不退化**检查：一趟都没夹过、或者旧算法（不换算）在这一批格子上
// 从没放过超限的窗，都说明格子铺得没咬住那一维 —— 那种表全绿等于全废。
func TestClampedInitialSizeFitsAfterWailsScalesItUp(t *testing.T) {
	scaleUp := func(logical, dpi int) int { return logical * dpi / 96 } // winc.ScaleWithDPI 的算法
	areas := [][2]int{{640, 480}, {800, 560}, {1366, 728}, {1920, 1014}, {1920, 1040}, {2560, 1540}, {3840, 2113}}
	specs := []int{640, 860, 1024, 1280, 1706, 2000, 3000, 4000}
	dpis := []int{96, 120, 125, 144, 150, 168, 192}
	clamped, missedByOld := 0, 0
	for _, dpi := range dpis {
		for _, area := range areas {
			for _, side := range specs {
				w, h := fitToWorkArea(side, side, area[0], area[1], dpi)
				if pw := scaleUp(w, dpi); pw > area[0] {
					t.Errorf("夹完之后宽度仍超出工作区：spec=%d dpi=%d area=%dx%d → %dx%d，物理宽 %d",
						side, dpi, area[0], area[1], w, h, pw)
				}
				if ph := scaleUp(h, dpi); ph > area[1] {
					t.Errorf("夹完之后高度仍超出工作区：spec=%d dpi=%d area=%dx%d → %dx%d，物理高 %d",
						side, dpi, area[0], area[1], w, h, ph)
				}
				if w < side || h < side {
					clamped++
				}
				// 同一格上旧算法的读数：直接拿逻辑尺寸比物理工作区，不做换算。
				oldW, oldH := side, side
				if oldW > area[0] {
					oldW = area[0]
				}
				if oldH > area[1] {
					oldH = area[1]
				}
				if scaleUp(oldW, dpi) > area[0] || scaleUp(oldH, dpi) > area[1] {
					missedByOld++
				}
			}
		}
	}
	if clamped == 0 {
		t.Error("一趟都没夹过：格子铺歪了，这条判据钉不住任何坏法")
	}
	if missedByOld == 0 {
		t.Error("旧算法在这批格子上从没放过超限的窗：差分对照退化，Q1 那种坏法没被任何判据咬住")
	}
	t.Logf("跨货币格子：新算法夹住 %d 格，旧算法放过超限的 %d 格", clamped, missedByOld)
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

// TestFitRememberedIntoOnlyMovesWhatCannotFit 钉住恢复路径那一夹的两半：装不下才动、动就两步都做。
//
// 这一格是 #58 的判据。失效样子（drive58.py 实测）：一份 4K 上拉满的 3000x2000 在拔掉外接屏的
// 第二天被原样 SetWindowPos 贴上去，Windows 把超限那一份夹成「整屏 + 一圈隐形边框」，右下角落在
// (1731,1091) 而那块屏的可用矩形只有 1707x1027 —— 顶边还剩 1697 个像素可拖，于是 planRestore
// 的 reachableFrom 判它「回得来」，整块右下角在屏外的内容却看不到也滚不到。
//
// 反向那一半和正向一样是判据，而且它更容易被「顺手修好」破坏：贴着一块屏的右边缘或下沿停放是
// 日常用法，尺寸放得下、位置越出去那一半同样一个字都不许改 —— 那一类窗靠顶边那条栏拖回来是
// 正常操作。所以「恰好铺满」与「贴右边停一半」两格都必须原样返回。
func TestFitRememberedIntoOnlyMovesWhatCannotFit(t *testing.T) {
	screen := VirtualScreen{X: 0, Y: 0, W: 2560, H: 1540} // 本机 150% 那一份物理读数（drive60/dpicurrency 量过）
	secondary := VirtualScreen{X: 2560, Y: 0, W: 3840, H: 2160}
	for _, tc := range []struct {
		name  string
		in    WindowGeometry
		area  VirtualScreen
		want  WindowGeometry
		moves bool // 这一格该不该被改动（原样返回的格必须 false，围栏据此钉「不改」而不是「改了也对」）
	}{
		{"默认尺寸原样", WindowGeometry{X: 213, Y: 83, W: 1280, H: 860}, screen, WindowGeometry{X: 213, Y: 83, W: 1280, H: 860}, false},
		{"恰好铺满那块可用矩形", WindowGeometry{X: 0, Y: 0, W: 2560, H: 1540}, screen, WindowGeometry{X: 0, Y: 0, W: 2560, H: 1540}, false},
		{"贴右边缘停放（尺寸放得下、位置越出去）", WindowGeometry{X: 1650, Y: 100, W: 1500, H: 900}, screen, WindowGeometry{X: 1650, Y: 100, W: 1500, H: 900}, false},
		{"副屏上的形状按副屏那一份夹", WindowGeometry{X: 2900, Y: 100, W: 3000, H: 1800}, secondary, WindowGeometry{X: 2900, Y: 100, W: 3000, H: 1800}, false},
		{"主屏左边的负坐标副屏，放得下就不动", WindowGeometry{X: -1440, Y: 0, W: 1400, H: 900}, VirtualScreen{X: -1440, Y: 0, W: 1440, H: 900}, WindowGeometry{X: -1440, Y: 0, W: 1400, H: 900}, false},
		{"宽高都超：夹尺寸并把矩形拉回屏内", WindowGeometry{X: 10, Y: 10, W: 3000, H: 2000}, screen, WindowGeometry{X: 0, Y: 0, W: 2560, H: 1540}, true},
		{"只有宽超", WindowGeometry{X: 100, Y: 100, W: 3000, H: 800}, screen, WindowGeometry{X: 0, Y: 100, W: 2560, H: 800}, true},
		{"只有高超，且位置本来就压着下沿", WindowGeometry{X: 200, Y: 800, W: 1000, H: 2000}, screen, WindowGeometry{X: 200, Y: 0, W: 1000, H: 1540}, true},
		{"超限且放在右下角：夹完整体拉回，右下角必须进屏", WindowGeometry{X: 2000, Y: 1200, W: 3000, H: 2000}, screen, WindowGeometry{X: 0, Y: 0, W: 2560, H: 1540}, true},
		{"副屏被拔掉之后：那份 4K 上的形状按主屏夹", WindowGeometry{X: 2900, Y: 100, W: 3000, H: 1800}, screen, WindowGeometry{X: 0, Y: 0, W: 2560, H: 1540}, true},
		{"读不到那块屏（零值）时一个都不改", WindowGeometry{X: 10, Y: 10, W: 3000, H: 2000}, VirtualScreen{}, WindowGeometry{X: 10, Y: 10, W: 3000, H: 2000}, false},
		{"只有一维读不到（0）也不改", WindowGeometry{X: 10, Y: 10, W: 3000, H: 2000}, VirtualScreen{W: 2560}, WindowGeometry{X: 10, Y: 10, W: 3000, H: 2000}, false},
	} {
		got := fitRememberedInto(tc.in, tc.area)
		if got != tc.want {
			t.Errorf("%s：期望 %+v，实得 %+v", tc.name, tc.want, got)
			continue
		}
		// 「不改」这一半要单独钉：把上面任何一格的期望改成动了之后，只有 moves=false 的格会红；
		// 少了这一条断言，moves 那一位就只是个注释。
		if moved := got != tc.in; moved != tc.moves {
			t.Errorf("%s：%s（实得 %+v，进去的是 %+v）", tc.name,
				map[bool]string{true: "不该动却动了", false: "该动却没动"}[tc.moves], got, tc.in)
		}
	}
	// 只许往小里改，而且改完必须真的放得下 —— 这两条是「夹了但还是超出」那一种形状的边界。
	for _, in := range []WindowGeometry{{X: 10, Y: 10, W: 9999, H: 9999}, {X: -9999, Y: -9999, W: 9999, H: 9999}} {
		got := fitRememberedInto(in, screen)
		if got.W > in.W || got.H > in.H {
			t.Errorf("夹完反而更大：%+v → %+v", in, got)
		}
		if got.X+got.W > screen.X+screen.W || got.Y+got.H > screen.Y+screen.H || got.X < screen.X || got.Y < screen.Y {
			t.Errorf("夹完还在屏外：%+v 对 %v", got, screen)
		}
	}
	// 上限取的是**可用矩形**而不是整块屏：那一格含任务栏，等高时顶边会压到任务栏底下，
	// 正好把这一族要救的那三枚钮又弄没一次（与 fitToWorkArea 同一个理由）。
	if fitRememberedInto(WindowGeometry{W: 2560, H: 1600}, screen).H != 1540 {
		t.Error("高度按整块屏（1600）夹了：应当按可用矩形 1540")
	}
	// 货币必须一致：盘上那份与这块可用矩形都是物理像素（实测比值 1.5，见 fitRememberedInto 那段
	// 说明）。这一格钉的是「不要给任何一边乘除」—— 一旦有人加换算，物理 3000 会变成 2000 再夹，
	// 表现是「夹得莫名其妙小一圈」，而包测试那侧只看数字看不到。
	if got := fitRememberedInto(WindowGeometry{X: 0, Y: 0, W: 3000, H: 2000}, screen); got.W != 2560 || got.H != 1540 {
		t.Errorf("那一夹出现了换算：期望按物理像素直接夹到 2560x1540，实得 %+v", got)
	}
}

// TestPlacementRectForKeepsTheSpotTheUserLeft 是 #81 的判据：账本上 maximised=true 那一种，
// 那四个数字是「还原之后该落在哪」，所以它要么原样、要么按同一套判据夹一份，绝不能被当成
// 「最大化那一刻的屏幕矩形」处理。
//
// 三个出口分别对应三种坏法：
//   - 放得下 ⇒ 逐字节原样。这一格是这一族那句承诺的全部内容（「回到我放下的地方」），也是
//     最容易在「顺手归一化」中被破坏的一格；
//   - 装不下 ⇒ 用**同一个** fitRememberedInto 夹（老账本里那份 2582x1562@-11,-11 就是这样自愈成
//     「铺满」的，drive81 实测读到的就是这种形状）；判据说的是「必须与 fitRememberedInto 的
//     输出逐字节相同」，这样将来有人给普通那一支加了一条规则，最大化这一支自动跟上；
//   - 连 sane() 都过不了 ⇒ false，调用方因此一个字都不写。这一格的反面是「拿一份说不清在
//     哪的矩形去钉住窗口的好位置」，而那只有真窗口才看得出来。
func TestPlacementRectForKeepsTheSpotTheUserLeft(t *testing.T) {
	screen := VirtualScreen{X: 0, Y: 0, W: 2560, H: 1540}
	secondary := VirtualScreen{X: 2560, Y: 0, W: 3840, H: 2160}
	for _, tc := range []struct {
		name   string
		in     WindowGeometry
		area   VirtualScreen
		want   WindowGeometry
		wantOK bool
	}{
		{"用户放下的普通位置原样交出来", WindowGeometry{X: 180, Y: 135, W: 1200, H: 840, Maximised: true}, screen, WindowGeometry{X: 180, Y: 135, W: 1200, H: 840, Maximised: true}, true},
		{"副屏上放下的位置按副屏那块夹", WindowGeometry{X: 2900, Y: 100, W: 3000, H: 1800, Maximised: true}, secondary, WindowGeometry{X: 2900, Y: 100, W: 3000, H: 1800, Maximised: true}, true},
		{"贴着那块屏的右边缘停放也不动", WindowGeometry{X: 1650, Y: 100, W: 1500, H: 900, Maximised: true}, screen, WindowGeometry{X: 1650, Y: 100, W: 1500, H: 900, Maximised: true}, true},
		// 老账本（最大化矩形那一版写下的）：夹成那块屏的可用矩形，还原之后是「铺满」。
		{"旧口径那份屏幕矩形：夹而不是搬到谁都不知道在哪", WindowGeometry{X: -11, Y: -11, W: 2582, H: 1562, Maximised: true}, screen, WindowGeometry{X: 0, Y: 0, W: 2560, H: 1540, Maximised: true}, true},
		{"读不到那块屏时一个都不改", WindowGeometry{X: -11, Y: -11, W: 2582, H: 1562, Maximised: true}, VirtualScreen{}, WindowGeometry{X: -11, Y: -11, W: 2582, H: 1562, Maximised: true}, true},
		{"尺寸低于被记住的下限：不写", WindowGeometry{X: 100, Y: 100, W: 200, H: 840, Maximised: true}, screen, WindowGeometry{}, false},
		{"坐标是手改出来的荒谬值：不写", WindowGeometry{X: 99999999, Y: 100, W: 1200, H: 840, Maximised: true}, screen, WindowGeometry{}, false},
	} {
		got, ok := placementRectFor(tc.in, tc.area)
		if ok != tc.wantOK || (ok && got != tc.want) {
			t.Errorf("%s：期望 (%+v, %v)，实得 (%+v, %v)", tc.name, tc.want, tc.wantOK, got, ok)
		}
		if tc.wantOK {
			// 「必须走那一条夹」的判据认口径不认写法：结果必须与直接调 fitRememberedInto 逐字节相同。
			if want := fitRememberedInto(tc.in, tc.area); got != want {
				t.Errorf("%s：与 fitRememberedInto 的输出分叉了（%+v vs %+v）—— 这里再写一遍怎么夹就是两套判据", tc.name, got, want)
			}
		}
	}
	// 非最大化那一种不归这一格管（它走 applyGeometry 的普通那一支）：这里不求它，但也不许
	// 在这一格里被特判 —— 两条出口必须共用同一套夹取，所以「最大化与否」这个字段在这里不该出现。
	if src := desktopCode(t, "geometry.go"); strings.Contains(funcBodyOf(t, src, "func placementRectFor"), "Maximised") {
		t.Error("placementRectFor 里出现了 Maximised：那一位是调用方的分岔依据，夹取判据不该再看它")
	}
}

// TestSaveFailureSaysOncePerShape 钉住 #84 那句话的节流判据：同一份形状只说一遍，换了形状再说。
//
// 出处是真机读数（scratch/wailsdep/t84/drive84.py）：数据根只读、或者盘上先有一个同名目录时
// SaveGeometry 每拍都失败，而「重试」那一条要求 last 不前进 ⇒ 同一份形状每拍重新过一遍采样闸门、
// 每拍再说一遍，实测六秒印了 **6 遍**（每秒一遍，直到进程结束）。日志同时写文件与控制台，
// 一个工作日约两万八千行 WARN，把里面真正有用的那几句埋掉。
//
// 为什么这一格能真跑而不是只能钉文本：判断本体只是「这两份读数是不是同一张窗」，与操作系统无关，
// 它本来量不到仅仅因为长在 tagged 的 loop 里 —— 抽成纯函数就能真跑（同 paceFor、
// waitTrackerReceipt 的口径）。「重试照旧」那一半住在调用方（last 不前进），由接线围栏钉；
// 「成功之后归零」也在调用方（本函数看不见「成功」这件事），所以下面的真值表把归零后的那一拍
// 直接写成 noted=零值。
func TestSaveFailureSaysOncePerShape(t *testing.T) {
	a := WindowGeometry{X: 180, Y: 135, W: 1200, H: 840}
	b := WindowGeometry{X: 900, Y: 200, W: 1000, H: 700}
	none := WindowGeometry{} // 「还没为任何一份形状说过」

	for _, tc := range []struct {
		name       string
		noted, cur WindowGeometry
		wantSay    bool
		wantNext   WindowGeometry
	}{
		{"开局第一次失败：说", none, a, true, a},
		{"同一份形状第二拍：不说（刷屏本体就在这一格）", a, a, false, a},
		{"用户又摆了一次：那是新事实，说", a, b, true, b},
		{"只差 1 像素也要说：那一挪同样没记住", a, WindowGeometry{X: 181, Y: 135, W: 1200, H: 840}, true, WindowGeometry{X: 181, Y: 135, W: 1200, H: 840}},
		{"只有最大化那一位不同也要说", a, WindowGeometry{X: 180, Y: 135, W: 1200, H: 840, Maximised: true}, true, WindowGeometry{X: 180, Y: 135, W: 1200, H: 840, Maximised: true}},
		{"成功之后归零，同一份形状再说一遍：说", none, a, true, a},
		{"零值对零值：没说过也没得说，不重复记", none, none, false, none},
	} {
		say, next := saveFailureSays(tc.noted, tc.cur)
		if say != tc.wantSay {
			t.Errorf("%s：say=%v want %v（noted=%+v cur=%+v）", tc.name, say, tc.wantSay, tc.noted, tc.cur)
		}
		// next 必须单独断言：把「说过了」那一支写成回零值或回 noted，上面每一条 say 照样全绿，
		// 而刷屏原样回来 —— 这一格才是「说过」这件事的落点。
		if next != tc.wantNext {
			t.Errorf("%s：next=%+v want %+v", tc.name, next, tc.wantNext)
		}
	}

	// 把 loop 那一侧的最小序列演两遍，因为真值表逐格都看不住「连跑」：
	//   - 同一份形状连失败三拍只该响一次（第二种坏法：next 丢了信息）；
	//   - 三份形状轮着来该响三次（第二种坏法：把节流写成「整个进程只说一次」—— 那会让用户
	//     后来每一次没记住都静默，而那一句本来是唯一的线索）。
	said := 0
	for noted, n := none, 0; n < 3; n++ {
		say, next := saveFailureSays(noted, a)
		if say {
			said++
		}
		noted = next
	}
	if said != 1 {
		t.Errorf("同一份形状连三拍说了 %d 遍：应当只响第一遍（%d>1 是刷屏没掐住，0 是这句话永远说不出来）", said, said)
	}
	said = 0
	noted := none
	for _, cur := range []WindowGeometry{a, b, a} {
		say, next := saveFailureSays(noted, cur)
		if say {
			said++
		}
		noted = next
	}
	if said != 3 {
		t.Errorf("三份形状轮着失败只说了 %d 遍：每一次都是新事实，节流不能掐成「一辈子一次」", said)
	}

	// 「归零值」能当哨兵，靠的是它过不了 sane()：loop 里走到失败分支那一份 cur 一定先过了采样
	// 闸门（`!cur.sane()` 那一支会 continue），所以永远不会撞上「还没说过」这个值。撞上的话表现
	// 是每拍都说 —— 而这一条一红就说明有人把下限放宽到允许 0×0 那份形状。
	if none.sane() {
		t.Error("零值形状过了 sane()：它不能再当「还没为任何一份形状说过」的哨兵，节流会整条失效")
	}
}

// collapse 去掉所有空白：printer 可能把 composite literal 打成一行、也可能换行，判据不该跟着
// 排版走。但整段原文去掉空白后必须**连续**出现 —— 允许中间插东西就等于允许这条接线不见。
func collapse(s string) string {
	return strings.Join(strings.Fields(s), "")
}
