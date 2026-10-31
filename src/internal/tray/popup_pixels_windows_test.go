//go:build windows

package tray

// 弹层的**离屏像素探针**（2026-10-12，用户为「微信形状」那一轮指定的验证方式）。
//
// 【这一族判据为什么必须是像素】上面两层都盖不住最后那一格：
//   - 纯判据层（popup_layout_test.go）钉的是「算出来的几何对不对」；
//   - 静态形状围栏（popup_shape_windows_test.go）钉的是「执行侧有没有引用那个数」；
//   - 两者加起来仍然答不了「画出来那张卡片是不是方角、行与行之间有没有多一段空、
//     文字前面那一栏有没有真的空着」—— 而那三条正是用户这次报的三句话。
//     #100 的现场就是证明：判据与围栏全绿，屏幕上每一行都往中间挤。
//
// 【为什么能在这里画】这里不建窗口、不进消息循环、不碰通知区域：造一块离屏位图，
// 把**真的** popupState 与**真的** draw 指上去画一帧，再逐点读回来。
// 所以它是本包唯一一条「不靠桌面会话、也不靠代理肉眼」的绘制判据 —— 代理这个会话
// 截屏三条通道全废（PrintWindow 回 True 却全黑），真机那张截图只能由用户自己看。
//
// 【DPI 固定 96，不是偷懒】96 档上 scalePx 是恒等，于是期望值就是 popup_style.go 里
// 那串 CSS 数（15 = 1+4+10 的文字起点、28 = 4+4+20 的行高……）。换算那一族另有
// TestTextXUsesTheSameInsetsAsTheWidth 扫十档 DPI 钉着；这里若也跟着扫，
// 等于拿被测的那条公式去生成期望值 —— 那种格子红了也说明不了什么。

import (
	"testing"
)

// 探针专用的四条入口点**故意不声明在 winapi_windows.go**：那份文件是本包**生产代码**
// 唯一声明 Win32 入口点的地方（它顶上那段讲的正是这件事），而这四条只有这里用。
// 挪过去等于往交付出去的二进制里添四枚永不被调用的 LazyProc，
// 而「调用方走不到的东西就是死码」这条口径本仓库已经立过一次。
//
// 代价要说清：它们因此不在 procsByDLL 那张 DLL 归属表里，归属写错不会由那格抓，
// 而是由这里第一次 Call 时的 panic 抓 —— 那是**测试自己红**，不是用户点菜单时服务没。
var (
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procGetPixel               = gdi32.NewProc("GetPixel")
)

// pixelCanvas 是一块离屏位图加上选进内存 DC 的那一枚位图句柄。
type pixelCanvas struct {
	mem  uintptr
	bmp  uintptr
	w, h int
}

// newPixelCanvas 造一块 w×h 的画布。
//
// 不用 CreateCompatibleDC(NULL)：实测（2026-10-12，scratch/gdioffscreen）那样造出来的位图
// 画完 Rectangle 之后 GetPixel 回的是全白，也就是「画了但读不回来」。走屏幕 DC 那一条才是真的
// 24 位可读写位图。屏幕 DC 拿不到 = 这台机器没有显示设备（SSH、容器、CI），那是环境问题，
// 明说Skip 并且把「一条都没跑」写在消息里，不许悄悄绿。
func newPixelCanvas(t *testing.T, w, h int) *pixelCanvas {
	t.Helper()
	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		t.Skipf("这台机器拿不到屏幕 DC（GetDC 回 0），弹层像素判据一条都没有跑：%dx%d 那块画布造不出来", w, h)
	}
	defer procReleaseDC.Call(0, screen)
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	if mem == 0 {
		t.Fatalf("CreateCompatibleDC 失败（屏幕 DC 是 %#x）：不是形状错，是 GDI 不给我们内存 DC", screen)
	}
	bmp, _, _ := procCreateCompatibleBitmap.Call(screen, uintptr(w), uintptr(h))
	if bmp == 0 {
		procDeleteDC.Call(mem)
		t.Fatalf("CreateCompatibleBitmap(%d,%d) 失败", w, h)
	}
	if prev := selectObject(mem, bmp); prev == 0 {
		deleteObject(bmp)
		procDeleteDC.Call(mem)
		t.Fatal("位图没能选进内存 DC")
	}
	c := &pixelCanvas{mem: mem, bmp: bmp, w: w, h: h}
	t.Cleanup(func() {
		deleteObject(c.bmp)
		procDeleteDC.Call(c.mem)
	})
	return c
}

// at 读回一个点，交回 COLORREF（0x00BBGGRR）—— 与 rgb.gdi() 同一个口径，直接可比。
// 越界或句柄失效时 GetPixel 回 CLR_INVALID(0xFFFFFFFF)，那不是任何一种菜单色：
// 读错坐标的格子会因此红，而不是悄悄拿到邻近那一个点。
func (c *pixelCanvas) at(x, y int) uint32 {
	r, _, _ := procGetPixel.Call(c.mem, uintptr(int32(x)), uintptr(int32(y)))
	return uint32(r)
}

// drawn 把一份菜单真的画到离屏画布上，交回画布与它对应的布局。
//
// 这里走的是**出厂那一串**：createPopupFont → measureEntries → layoutPopup → newGDI → draw。
// 任何一环被换成测试里自己重算的版本，这一族就只是在给测试自己作证。
func drawn(t *testing.T, items []Item, hover int) (*pixelCanvas, popupLayout) {
	t.Helper()
	const dpi = 96
	font := createPopupFont(dpi)
	if font == 0 {
		t.Fatal("CreateFontW 回了 NULL：这台机器没有那张字体，像素判据没法画")
	}
	// 量字要一个能把字体选进去的 DC。借一块 1×1 的，用完即弃。
	probe := newPixelCanvas(t, 1, 1)
	entries := measureEntries(probe.mem, font, items)
	l := layoutPopup(popupMetricsCSS, entries, dpi, popupPoint{X: 0, Y: 900}, popupRect{0, 0, 4000, 2000})
	c := newPixelCanvas(t, l.Bounds.width(), l.Bounds.height())
	p := &popupState{dpi: dpi, layout: l, font: font, hover: hover}
	p.newGDI()
	p.draw(c.mem)
	t.Cleanup(func() {
		p.freeGDI()
		deleteObject(font)
	})
	return c, l
}

// 下面四枚是「这一点是不是那种颜色」。全部按 COLORREF 整值相等比，没有容差：
// 菜单的每一块底都是**实心刷**画的，抗锯齿只发生在字形边缘 —— 而字形那一族
// 用的是「不等于底」而不是「等于字色」（见 TestPopupLeavesNoIconGutter 末尾那格）。
func isPanel(c uint32) bool  { return c == popupPanel.gdi() }
func isHover(c uint32) bool  { return c == popupHover.gdi() }
func isStroke(c uint32) bool { return c == popupStrokeColor.gdi() }
func isBorder(c uint32) bool { return c == popupBorder.gdi() }

// TestPopupPixelsAreASquareCard 方角：四角都必须**被画到**，而且是描边那枚色。
//
// 为什么这样判就够：矩形路径之外那一圈在 SetWindowRgn 之后系统根本不画，离屏位图则留着
// 未初始化的内容 —— 两种坏法（区域是圆角、画的是 RoundRect）都会让角上那个点读不回描边色。
// radius 那一格 2026-10-12 整删（popup_style.go 顶上「为什么是删不是留着填 0」），
// 这一格是它在像素侧的落地：有人把圆角加回来，这里先红。
func TestPopupPixelsAreASquareCard(t *testing.T) {
	c, l := drawn(t, BuildMenu(readyState()), -1)
	w, h := l.Bounds.width(), l.Bounds.height()
	if c.w != w || c.h != h {
		t.Fatalf("画布 %dx%d 与布局 %dx%d 不一致：读回来的每个坐标都在指别处", c.w, c.h, w, h)
	}
	for _, corner := range [][2]int{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}} {
		if got := c.at(corner[0], corner[1]); !isBorder(got) {
			t.Errorf("角上 (%d,%d) 读到 %#08x，应为描边 %#08x：方角那一张菜单的四角一定是画满的",
				corner[0], corner[1], got, popupBorder.gdi())
		}
	}
	// 描边那一圈之外不许有第二种颜色进来作证：外沿整条都得是描边色。
	for x := 0; x < w; x++ {
		if got := c.at(x, 0); !isBorder(got) {
			t.Errorf("顶边第 %d 列读到 %#08x，应为描边色", x, got)
			break
		}
	}
}

// TestPopupHoverBandIsExactlyTheRow 钉的是「行与行之间没有多出来的空」这一条在像素上成立。
//
// 用户报的「菜单之间空隙太宽」有两半：一半是 BuildMenu 连发的第二条分隔线（另有判据），
// 一半是行内衬 7px。这里管后一半的**执行侧**：悬停那一条亮起的矩形，上下沿必须
// 严格等于布局算出来的那一行，多一像素都说明画的时候又加了一次空白。
//
// 取样那一列选在 itemLeft+2 —— 在内容框内、却在文字起点之前，于是这一列上
// 永远不会出现字形像素，读到的只有「行」本身。
func TestPopupHoverBandIsExactlyTheRow(t *testing.T) {
	items := BuildMenu(readyState())
	const hover = 0 // 「打开主界面」：第一行，可点
	c, l := drawn(t, items, hover)
	row := l.Rows[hover]
	if !row.Selectable {
		t.Fatalf("第 0 行不该是不可点的：夹具换形状了，这一格要改样本而不是改判据")
	}
	x := l.itemLeft() + 2
	var band []int
	for y := 0; y < l.Bounds.height(); y++ {
		if isHover(c.at(x, y)) {
			band = append(band, y)
		}
	}
	if len(band) == 0 {
		t.Fatal("整列没有一颗悬停色：悬停那条矩形压根没画（或者画在别处）")
	}
	top, bot := band[0], band[len(band)-1]+1
	if top != row.Top {
		t.Errorf("悬停带顶边 = %d，布局那一行是 %d：亮起来的矩形和布局对不上", top, row.Top)
	}
	if bot-top != row.Height {
		t.Errorf("悬停带高 %d，布局那一行 %d（CSS 数应是 4+4+20=28）：多出来的那几像素就是用户看到的空",
			bot-top, row.Height)
	}
	if len(band) != row.Height {
		t.Errorf("悬停带里有 %d 颗散点，但行高 %d：带不连续 = 中间被别的东西盖了一段", len(band), row.Height)
	}
	// 只有这一行该亮：别的行上读到悬停色，说明高亮跟的是「整窗」而不是那一行。
	if got := c.at(x, bot+1); isHover(got) {
		t.Errorf("行底下第一颗 (%d,%d) 还是悬停色：亮的那一条比那一行宽", x, bot+1)
	}
}

// TestPopupSeparatorSpansTheCard 分隔线横跨整块内容。
//
// 换微信形状之前它两端各让出一格 itemPadH（那是给图标栏留的那一栏的一部分）。
// 这一格钉的是**画出来**的跨度，不是布局里的两个数：判据层里 left/right 两个名字
// 随便怎么挪都能绿，只有从 x=0 扫到 x=w 才能说清那条线到底长到哪儿。
func TestPopupSeparatorSpansTheCard(t *testing.T) {
	c, l := drawn(t, BuildMenu(readyState()), -1)
	sepIdx := -1
	for i, r := range l.Rows {
		if r.Item.Separator {
			sepIdx = i
			break
		}
	}
	if sepIdx < 0 {
		t.Fatal("这张菜单里没有分隔线：夹具或 BuildMenu 变了，这一格要改样本而不是改判据")
	}
	row := l.Rows[sepIdx]
	y := row.Top + row.Height/2
	left, right := l.itemLeft(), l.itemRight()
	var first, last, count = -1, -1, 0
	for x := 0; x < l.Bounds.width(); x++ {
		if isStroke(c.at(x, y)) {
			count++
			if first < 0 {
				first = x
			}
			last = x
		}
	}
	if count == 0 {
		t.Fatalf("分隔线那一行（y=%d）一颗线色都没有：分组画没了，四组会连成一坨", y)
	}
	if first != left || last != right-1 {
		t.Errorf("线从 %d 画到 %d，应为 %d..%d（内容框两端，各让出描边+留白）：两端再往里让就是那段空白回来了",
			first, last, left, right-1)
	}
	if count != right-left {
		t.Errorf("线有 %d 颗但跨度该是 %d 颗：中间断了", count, right-left)
	}
	// 分隔线那一段的高度：整行 5px 里只有 1px 是线，上下各 2px 是空（sepV=2）。
	above, below := c.at(left+1, y-1), c.at(left+1, y+1)
	if isStroke(above) || isStroke(below) {
		t.Errorf("线的上下沿（%#08x / %#08x）还是线色：那条线不止 1px，分隔区就又厚了一层", above, below)
	}
}

// TestPopupLeavesNoIconGutter 钉住「文字前面那一栏是空的」—— 这一条是微信形状最实在的后果。
//
// 【为什么要专门画一张只有灰行的菜单】开机自启「已开启」那一行的态现在**只写在标签里**
// （drawCheck 整删，见 popup_windows.go 那一格墓碑注释）。而这一族旧形状在那一栏里画的
// 就是一枚勾 —— 换句话说：**唯一能证明那一栏真的空着的输入，就是带着 Checked 的那一行**。
// 拿 Checked 恒 false 的默认状态扫整列，「勾又画回来了」照样全绿（没有输入走到那条路），
// 那种格子比没有格子更坏：它长得像防线。所以这里自己造带勾的现值。
//
// 【判的是「这一栏里没有东西」，不是「这一栏里没有勾」】字形抗锯齿会把墨画在 TextX 起的
// 那一列上，但绝不该越过起点往左。于是要的是「itemLeft..TextX-1 整段都是底色」，
// 勾、图标、以及任何新发明的左栏在这一段上都是同一颗红。
func TestPopupLeavesNoIconGutter(t *testing.T) {
	// 三种把勾画出来的现值：已开启、指向不一致、指向的程序已不在盘上。
	for _, a := range []AutostartState{
		{Supported: true, Registered: true, Matches: true, CanDisable: true},
		{Supported: true, Registered: true, Matches: false, CanEnable: true},
		{Supported: true, Registered: true, Matches: false, StaleExe: true, CanEnable: true},
	} {
		st := readyState()
		st.Autostart = a
		items := BuildMenu(st)
		idx := -1
		for i, it := range items {
			if it.ID == IDAutostart {
				idx = i
			}
		}
		if idx < 0 || !items[idx].Checked {
			t.Fatalf("样本（registered=%v matches=%v）那一行没被勾上：勾现在由标签写，"+
				"这一格先要保证自己喂的是旧形状会画勾的那种输入", a.Registered, a.Matches)
		}
		c, l := drawn(t, items, -1)
		row := l.Rows[idx]
		for x := l.itemLeft(); x < l.TextX; x++ {
			for y := row.Top; y < row.Top+row.Height; y++ {
				if got := c.at(x, y); !isPanel(got) {
					t.Errorf("Checked 那一行左边栏 (%d,%d) 读到 %#08x（底色是 %#08x）：文字前那一栏又放了东西",
						x, y, got, popupPanel.gdi())
				}
			}
		}
	}

	// 起点本身：文字必须**顶到** TextX，而不是留在 TextX 之后某一格。
	// 取「退出」那一行（最后一行、字最短、离右边一切无关）。
	c, l := drawn(t, BuildMenu(readyState()), -1)
	last := l.Rows[len(l.Rows)-1]
	ink := -1
	for y := last.Top; y < last.Top+last.Height && ink < 0; y++ {
		for x := l.itemLeft(); x < l.itemRight(); x++ {
			if !isPanel(c.at(x, y)) {
				ink = x
				break
			}
		}
	}
	if ink < 0 {
		t.Fatal("最后一行一个字都没画：后面那条起点判据没有落点")
	}
	// 【放 0..2 列，不放严格相等】**也不放 2 列以上**，两边各有实测理由：
	//   - 往左：整列空扫（上面那格）已经钉死「TextX 之前不许有墨」，这里再往左是重复；
	//     而实测第一个着墨列是 16 而 TextX 是 15 —— 那 1 列是「退」这枚字的**左横边距**
	//     （side bearing），GDI 从 rc.Left 起排、字身自带一点空白，严格相等会把一条正常的
	//     排版读成「又发明了一栏」，这条红永远修不掉，只能被下一个人删掉。
	//   - 往右：超过 2 列就是真把文字往里推了一栏（12px 汉字的边距在 96dpi 上量不到 2）。
	if ink < l.TextX || ink > l.TextX+2 {
		t.Errorf("第一个着墨列 = %d，布局说的文字起点是 %d（1 描边 + 4 留白 + 10 内衬）："+
			"左边一档 = 又发明了一栏，右边两档以上 = 文字被往里推", ink, l.TextX)
	}
}

// TestPopupProveTheyCanSeeADifference 正对照：这一族能不能**看出**一次只有形状不同的改动。
//
// 没有这一格，上面五格全绿都可能只是因为画布压根没被画到、或者 GetPixel 恒回同一个数
// （本仓库那条老账：「判据自己在恒真的输入上绿，比没有判据更糟」）。
// 这里不测产品，测的是探针本身：换 hover 行、换 Checked，两张画布必须在某些点上不同。
func TestPopupProveTheyCanSeeADifference(t *testing.T) {
	items := BuildMenu(readyState())
	// 对照样本：**只**翻 Checked，标签一个字都不换。
	// 【为什么不另取一个 AutostartState 现造一份】上一版那么写过，实测报「翻了 Checked 动了
	// 67 个像素」—— 那 67 个是「开机自启（未开启）」换成「（已开启）」的**换字**，不是画了勾。
	// 一条只改形状的正对照，输入必须真的只改形状。
	checked := make([]Item, len(items))
	copy(checked, items)
	idx := -1
	for i, it := range checked {
		if it.ID == IDAutostart {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("样本菜单里没有开机自启那一行：这条对照没有落点")
	}
	if checked[idx].Checked {
		t.Fatal("默认样本那一行已经是勾着的状态：翻不动它，这条对照两头相同")
	}
	checked[idx].Checked = true
	for i := range items {
		if i != idx && items[i] != checked[i] {
			t.Fatalf("第 %d 行也跟着变了：这条对照不再是「只翻 Checked」，测到的差可能是换字", i)
		}
	}
	if items[idx].Label != checked[idx].Label || items[idx].Enabled != checked[idx].Enabled {
		t.Fatal("翻了 Checked 连标签或 Enabled 也动了：Item 里 Checked 不再是独立的那一格，"+
			"这条「状态不画回图形」的等价判据没有落点")
	}

	c1, l := drawn(t, items, -1)
	c2, _ := drawn(t, items, 0)
	c3, _ := drawn(t, checked, -1)

	diff := func(a, b *pixelCanvas) int {
		n := 0
		for y := 0; y < l.Bounds.height(); y++ {
			for x := 0; x < l.Bounds.width(); x++ {
				if a.at(x, y) != b.at(x, y) {
					n++
				}
			}
		}
		return n
	}
	if n := diff(c1, c2); n == 0 {
		t.Error("正对照失败：换了 hover 行而两张画布逐点相同 —— 悬停高亮在这条路上根本没生效，" +
			"上面那格「悬停带」读到的一切都是空气")
	}
	// 勾整删之后这一条必须是**相等**：Checked 不再改变任何一个像素。
	// 它是 drawCheck 退场后的等价性判据，与「左边栏是空的」互为两面 ——
	// 少了这一条，「状态写回图标栏」那种改法只有前面那一格会红，而那格读起来像布局题。
	if n := diff(c1, c3); n != 0 {
		t.Errorf("正对照失败：只把 Checked 翻成 true 就动了 %d 个像素 —— 状态又画回图形了，"+
			"而它现在唯一的出口是标签里那句「（已开启）」", n)
	}
}
