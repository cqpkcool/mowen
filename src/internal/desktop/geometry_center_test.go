package desktop

import (
	"strings"
	"testing"
)

// CenteredTopLeft 与 InitialGeometry 的纯判据：「居中怎么算」三平台都一样长，这里不需要真屏幕。
// 四条各管一个失效方向：算错、负原点、超限、读数坏了。
//
// InitialGeometry 那五格是 2026-10-23 那条裁定（双击就该看到按屏幕大小合适的主界面）的账：
// 九成、居中、两条放弃方向、以及「这一格给的是普通窗」。它排在 applyInitialGeometry 那一侧
// 唯一的判据位置 —— 带标签那半边只有文本围栏，值算错了只有这里会红。

func TestCenteredTopLeftCentersWithinTheWorkArea(t *testing.T) {
	x, y, ok := CenteredTopLeft(VirtualScreen{X: 0, Y: 0, W: 1920, H: 1040}, 1280, 860)
	if !ok || x != 320 || y != 90 {
		t.Fatalf("居中算错了：x=%d y=%d ok=%v", x, y, ok)
	}
}

func TestCenteredTopLeftKeepsTheWorkAreasOwnOrigin(t *testing.T) {
	// 副屏在主屏左边的机器上，工作区原点是负的：居中必须在那块屏自己的坐标系里算。
	x, _, ok := CenteredTopLeft(VirtualScreen{X: -1920, Y: 0, W: 1920, H: 1040}, 1280, 860)
	if !ok || x != -1600 {
		t.Fatalf("负原点工作区的居中算错了：x=%d ok=%v", x, ok)
	}
}

func TestCenteredTopLeftClampsOversizedWindows(t *testing.T) {
	x, y, ok := CenteredTopLeft(VirtualScreen{X: 0, Y: 0, W: 800, H: 600}, 1280, 860)
	if !ok || x != 0 || y != 0 {
		t.Fatalf("比工作区还大的窗没有夹回左上角：x=%d y=%d ok=%v", x, y, ok)
	}
}

func TestCenteredTopLeftWithoutAReadableScreenSaysNo(t *testing.T) {
	if _, _, ok := CenteredTopLeft(VirtualScreen{}, 1280, 860); ok {
		t.Fatal("读不到工作区该回 false（一个字都不动），而不是算出一个零位")
	}
}

// ── 没有可用记忆时那张窗的初始形状（2026-10-23）────────────────────

// TestInitialGeometryIsNinetyPercentAndCentered 钉住「九成 + 居中」这一格的实际数字。
//
// 取两块真屏（1080p 带任务栏、笔记本 1366×768）而不是一个好算的抽象值：九成要能在
// 那台最小的常见笔记本上也放得下主界面两栏，而四舍五入的方向只有整数除法说了算。
// 坐标一律由 CenteredTopLeft 在同一次调用里算，所以「偏移一点点」这种坏法只有点名数字抓得住。
func TestInitialGeometryIsNinetyPercentAndCentered(t *testing.T) {
	for _, tc := range []struct {
		name         string
		area         VirtualScreen
		wantW, wantH int
		wantX, wantY int
	}{
		// 1920×1080 减掉 40px 任务栏：1728×936，四周各留 96/52 物理像素那条「能看出是一张窗」的边。
		{"1080p 带任务栏", VirtualScreen{X: 0, Y: 0, W: 1920, H: 1040}, 1728, 936, 96, 52},
		// 1366×768（裸屏，无任务栏读数）：整数除法往下取整 ⇒ 1229×691，不是 1230。
		{"笔记本 1366×768", VirtualScreen{X: 0, Y: 0, W: 1366, H: 768}, 1229, 691, 68, 38},
		// 150% 缩放的 2K 屏在 Win32 里量到的是物理像素，这一格吃的也是物理像素（同一套货币）：
		// 2560×1400 ⇒ 2304×1260。少了这一格，「把比例算成逻辑像素」那种坏照样过前两格。
		{"2K @150%（物理读数）", VirtualScreen{X: 0, Y: 0, W: 2560, H: 1400}, 2304, 1260, 128, 70},
	} {
		g, ok := InitialGeometry(tc.area)
		if !ok {
			t.Errorf("%s：正常屏幕上该给出形状，却回了 false", tc.name)
			continue
		}
		if g.W != tc.wantW || g.H != tc.wantH || g.X != tc.wantX || g.Y != tc.wantY {
			t.Errorf("%s：初始形状 = %dx%d@%d,%d，应为 %dx%d@%d,%d",
				tc.name, g.W, g.H, g.X, g.Y, tc.wantW, tc.wantH, tc.wantX, tc.wantY)
		}
		// 四边都留在工作区之内：这一族最坏的旧病就是顶边落到屏外（#57），初始这一格不能复发。
		if g.X < tc.area.X || g.Y < tc.area.Y ||
			g.X+g.W > tc.area.X+tc.area.W || g.Y+g.H > tc.area.Y+tc.area.H {
			t.Errorf("%s：那份形状没装进那块工作区：%+v 对 %+v", tc.name, g, tc.area)
		}
	}
}

// TestInitialGeometryKeepsTheNegativeOrigin 副屏的负原点同样要吃：居中在那块屏自己的坐标里算。
//
// 与上面那条同源的那一格的副屏版本 —— 摆错方向的坏法是「窗跑到主屏与副屏之间」，
// 而调用方递进来的 area 就是那块屏，判据不许在外面再补一次原点。
func TestInitialGeometryKeepsTheNegativeOrigin(t *testing.T) {
	g, ok := InitialGeometry(VirtualScreen{X: -1920, Y: 0, W: 1920, H: 1040})
	if !ok {
		t.Fatal("负原点那块屏也是能读的，不该放弃")
	}
	if g.X != -1920+96 || g.Y != 52 {
		t.Errorf("负原点居中算错：%+v", g)
	}
}

// TestInitialGeometryGivesUpInBothDirections 两条放弃方向，各指一种「猜错更坏」的屏。
//
// 两条都必须回 false（调用方据此一个字都不动，窗口留在 Wails 自己那份已夹过的兜底尺寸上）：
//   - 读数拿不到（零值：虚拟机、驱动还没起来、断开的会话）⇒ 硬摆就是把窗搬进一块不存在的桌面；
//   - 幻影小桌面（320×240 那一种）⇒ 九成连 sane() 的下限都过不了，那是驱动没报真尺寸的形状，
//     照着它摆一张 288×216 的窗等于把主界面压成一团。
// 第二条同时钉住「放弃的方向是保守那边」：这里不许退化成「夹到下限硬摆」。
func TestInitialGeometryGivesUpInBothDirections(t *testing.T) {
	for _, tc := range []struct {
		name string
		area VirtualScreen
	}{
		{"读不到工作区（零值）", VirtualScreen{}},
		{"宽坏了一维（高还正常）", VirtualScreen{X: 0, Y: 0, W: 1920, H: 0}},
		{"负数读数（API 把 -1 交回来）", VirtualScreen{X: 0, Y: 0, W: -1, H: 1040}},
		{"幻影小桌面：九成过不了 sane() 的下限", VirtualScreen{X: 0, Y: 0, W: 320, H: 240}},
		{"拼接出来的荒谬大屏：九成超过 maxRememberedSide", VirtualScreen{X: 0, Y: 0, W: 20000, H: 1040}},
	} {
		if g, ok := InitialGeometry(tc.area); ok {
			t.Errorf("%s：该回 false（窗口留在原地），却给出了 %+v", tc.name, g)
		}
	}
}

// TestInitialGeometryIsAnOrdinaryWindow 初始那一份恒为「普通窗」，不是最大化。
//
// 单独一格是因为这一格写错（Maximised: true）在屏幕上看不出大差别 —— 九成居中与最大化只差一条边，
// 而盘上那一位会跟着记账：用户第一次改判那天得到的记忆就是「最大化」，之后每一趟都从那里起，
// 且这一族另有一条最大化的账（见 WindowGeometry.Maximised），两个入口表达同一件事迟早分叉。
func TestInitialGeometryIsAnOrdinaryWindow(t *testing.T) {
	g, ok := InitialGeometry(VirtualScreen{X: 0, Y: 0, W: 1920, H: 1040})
	if !ok {
		t.Fatal("正常屏幕那一次调用本身就失败了，下面的断言没有意义")
	}
	if g.Maximised {
		t.Error("初始形状把窗摆成最大化：那是替用户做了他自己没做的决定，而且会被记进账本")
	}
}

// TestInitialGeometryDoesNotIgnoreTheReadFailure 是那一格**行为看不见**的放弃分支上唯一的针。
//
// 为什么这里只有针没有表：InitialGeometry 里两条放弃各有分工，而第一条被第二条整条遮蔽 ——
// 任何让 CenteredTopLeft 回假的输入（工作区某维 <=0，或算出的 w/h <=0）拿到的那份形状
// 同样过不了 sane()（w<=0 意味着 <400 的下限）。上面那张放弃表全绿，把 `if !ok` 删掉也一样绿：
// 台账格子 D18 就是拿这件事记账的（等价变异体，如实标 STATIC-EQUIV，不算抓到行为）。
//
// 那为什么还要留着这一格、又为什么要钉它：判据现在能兜住，是因为九成那一算法的性质
// （面积只缩不涨）。哪天有人把它换成「工作区减去一圈边距」，一条 40px 宽的读数就会算出
// w=0 而 h 正常，那时 sane() 仍回假、看起来还是兜住了，但**顺序**变了 —— 中心算错的那一份
// 会先被当成可用形状摆出去。ok 是那条 API 唯一一句「这块屏我没读出来」，不许因为今天
// 有人替它兜底就当没听见（口径同 app 那侧 FA5：同一条链上两道同型判据互相遮蔽，只有文本看得见）。
func TestInitialGeometryDoesNotIgnoreTheReadFailure(t *testing.T) {
	geom := collapse(desktopCode(t, "geometry.go"))
	head := collapse("func InitialGeometry(area VirtualScreen) (WindowGeometry, bool) {")
	i := strings.Index(geom, head)
	if i < 0 {
		t.Fatal("InitialGeometry 不见了（或改了名）：没有可用记忆那一次没有判据可用")
	}
	body := geom[i+len(head):]
	// 切到下一个顶层声明为止（InitialGeometry 后面紧跟着的是 RestorePlan 那个 type，不是 func，
	// 所以两种关键字都要问，取最靠前的那个）—— 少了这一步，下面那条 return 计数会把
	// 后面函数的零值返回一起数进来，红起来像「初始摆放少了一条退路」而真相是切块切多了。
	cut := len(body)
	for _, kw := range []string{"func ", "type ", "const ", "var "} {
		if j := strings.Index(body, collapse(kw)); j >= 0 && j < cut {
			cut = j
		}
	}
	body = body[:cut]
	// 两条放弃各按「问的是谁」钉：读屏失败问 ok，形状不可信问 sane()。
	for _, need := range []string{
		collapse("x, y, ok := CenteredTopLeft(area, w, h)"),
		collapse("if !ok {"),
		collapse("if !g.sane() {"),
	} {
		if !strings.Contains(body, need) {
			t.Errorf("InitialGeometry 里少了 %s：那条放弃被合掉之后，屏幕读不出来那一刻就没有一句话可说", need)
		}
	}
	// 顺序：先问屏（ok），再问那份形状（sane）—— 反过来等于拿一份没人确认过的读数去校验自己。
	if strings.Index(body, collapse("if !ok {")) > strings.Index(body, collapse("if !g.sane() {")) {
		t.Error("两条放弃的顺序换了：sane() 现在吃的是 ok 还没判过的形状")
	}
	// 两条放弃都不许「硬摆一份」：那一条的返回值必须是 false 加零值形状。
	if n := strings.Count(body, collapse("return WindowGeometry{}, false")); n != 2 {
		t.Errorf("两条放弃各要一个 return WindowGeometry{}, false（实得 %d 处）：少一处就是有一条路硬摆一份出去", n)
	}
}
