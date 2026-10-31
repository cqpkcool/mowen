package tray

import "testing"

// 自绘弹层的纯判据层用例。这一族画在屏幕上，而这里一格都不碰屏幕 —— 碰屏幕的那一半
// 只有静态围栏与真机能看（本文件顶上那条分层的理由）。

func entry(id string, label string, textW int) popupEntry {
	return popupEntry{Item: Item{ID: id, Label: label, Enabled: true}, TextW: textW}
}

// ───────────────────────── 色板与度量 ─────────────────────────

// TestPopupColorReachesWin32InTheDocumentedByteOrder 钉 COLORREF 的字节序。
//
// 为什么单开一格：把 r 与 b 换过来仍然是一个合法颜色，画出来仍然是一张深色菜单，
// 只有蓝灰变棕红 —— 编译、启动、日志全都不响，而它是这一族里唯一「错了也照样好看」的
// 那种错（#97 那一批量的正是这一类）。所以判据按**分量**比，不拿一个整数常量自证。
func TestPopupColorReachesWin32InTheDocumentedByteOrder(t *testing.T) {
	c := rgb{r: 0x2B, g: 0x1D, b: 0xF0}
	if got, want := c.gdi(), uint32(0x00F01D2B); got != want {
		t.Errorf("COLORREF 字节序不对：got %#08X want %#08X（B 在高字节）", got, want)
	}
	if got, want := c.String(), "#2B1DF0"; got != want {
		t.Errorf("CSS 写法：got %s want %s", got, want)
	}
	// 悬停底是这一族最容易反过来的一枚（蓝灰 ↔ 棕灰）：三个分量里两枚相近，反了就差一档色温。
	// 2026-10-12 起这一格换成了 --popup-hover-bg —— 原来那枚是 --popup-accent，它随那枚勾退场了。
	if got, want := popupHover.gdi(), uint32(0x00504035); got != want {
		t.Errorf("--popup-hover-bg 反了：got %#08X want %#08X", got, want)
	}
}

func TestItemHeightFollowsThePageLineHeight(t *testing.T) {
	m := popupMetricsCSS
	// 上下各 4px（托盘自己收小的一格，页面仍是 7），行高继承 body 的 1.6 ⇒ 12*1.6=19.2 向上取整 = 20。
	if got, want := m.itemHeight(), 4+4+20; got != want {
		t.Errorf("行高 = %d，应为 2*内衬 + 行高 = %d", got, want)
	}
	// 分隔线：上下各 sepV + 一条 1px 线。
	if got, want := m.separatorHeight(), 2*popupMetricsCSS.sepV+1; got != want {
		t.Errorf("分隔线高 = %d want %d", got, want)
	}
}

func TestScalePxRoundsAndNeverCollapses(t *testing.T) {
	cases := []struct {
		css, dpi, want int
		why            string
	}{
		{100, 96, 100, "100% 恒等"},
		{12, 144, 18, "150% 下的 12px"},
		{1, 144, 2, "1px 在 150% 上进到 2，不许退成 1"},
		{1, 48, 1, "50% 下的 1px 仍要有 1px：退成 0 就是「右键没反应」"},
		{100, 0, 100, "读不到 DPI 时按 96 算，而不是把整张菜单缩成零"},
	}
	for _, c := range cases {
		if got := scalePx(c.css, c.dpi); got != c.want {
			t.Errorf("%s：scalePx(%d,%d)=%d want %d", c.why, c.css, c.dpi, got, c.want)
		}
	}
}

// ───────────────────────── 布局 ─────────────────────────

func TestPopupGrowsUpwardFromTheCursor(t *testing.T) {
	m := popupMetricsCSS
	entries := []popupEntry{entry(IDOpenMain, "打开主界面", 60), {Item: Item{Separator: true}}}
	l := layoutPopup(m, entries, 96, popupPoint{X: 500, Y: 800}, popupRect{0, 0, 1920, 1080})
	if l.Bounds.Bottom != 800 {
		t.Errorf("弹层底边该贴在光标上（托盘在屏幕下沿，往上长才读得到）：%d", l.Bounds.Bottom)
	}
	want := 2*m.border + 2*m.pad + m.itemHeight() + m.separatorHeight()
	if got := l.Bounds.height(); got != want {
		t.Errorf("高度 = %d，应为描边+留白+两行 = %d", got, want)
	}
	if len(l.Rows) != 2 {
		t.Fatalf("两行输入只认出 %d 行", len(l.Rows))
	}
	if l.Rows[1].Top != m.pad+m.itemHeight() {
		t.Errorf("第二行的顶边没接在第一行下面：%d", l.Rows[1].Top)
	}
}

// TestPopupShiftsLeftWhenItWouldOverflowTheRightEdge 钉右沿溢出那一格，三笔账各管一类错：
// 宽度不许变（变了=裁字）、右沿必须真的钉在可用区（不钉=一半在屏外）、竖向不许跟着动
// （跟着动=光标离开它原本压着的那一行，点击落错行）。
func TestPopupShiftsLeftWhenItWouldOverflowTheRightEdge(t *testing.T) {
	m := popupMetricsCSS
	wide := entry(IDOpenMain, "一行很长的菜单文字", 900)
	cur := popupPoint{X: 1900, Y: 600}
	work := popupRect{0, 0, 1920, 1080}
	l := layoutPopup(m, []popupEntry{wide}, 96, cur, work)
	// 与未溢出那一条走同一条算式：宽度只由最宽的文字行加出，min-width 在这里不参与。
	wantW := 2*m.border + 2*m.pad + 2*m.itemPadH + 900
	if got := l.Bounds.width(); got != wantW {
		t.Errorf("溢出时宽度变了：got %d want %d —— 只能挪位置，不许裁尺寸（裁掉的正是地址那一行的正文）", got, wantW)
	}
	if l.Bounds.Left >= cur.X {
		t.Errorf("放不下时该整块往左长，Left=%d 还在光标右边", l.Bounds.Left)
	}
	if l.Bounds.Bottom != cur.Y {
		t.Errorf("横向翻转不该带动竖向：Bottom=%d want %d", l.Bounds.Bottom, cur.Y)
	}
	if l.Bounds.Right != work.Right {
		t.Errorf("右沿没钉到可用区：Right=%d want %d", l.Bounds.Right, work.Right)
	}
}

// TestTallerThanScreenPinsTheTop 钉的是「放不下」那一格的方向，以及**代价要说清**。
func TestTallerThanScreenPinsTheTop(t *testing.T) {
	m := popupMetricsCSS
	var entries []popupEntry
	for i := 0; i < 60; i++ {
		entries = append(entries, entry(IDOpenMain, "行", 40))
	}
	work := popupRect{Left: 0, Top: 0, Right: 800, Bottom: 400}
	l := layoutPopup(m, entries, 96, popupPoint{X: 10, Y: 390}, work)
	if l.Bounds.Top != work.Top {
		t.Errorf("整块放不下时该贴可用区顶边（让开头的行可见），得到 Top=%d", l.Bounds.Top)
	}
	if l.Bounds.height() <= work.height() {
		t.Error("贴顶不许顺手把菜单裁短：放不下是事实，改尺寸是撒谎")
	}
}

func TestMinimumWidthHoldsForAShortMenu(t *testing.T) {
	l := layoutPopup(popupMetricsCSS, []popupEntry{entry(IDQuit, "退出", 20)}, 96,
		popupPoint{X: 100, Y: 500}, popupRect{0, 0, 1920, 1080})
	if got := l.Bounds.width(); got < popupMetricsCSS.minWidth {
		t.Errorf("宽度 %d 低于 min-width %d：一行「退出」的菜单会细成一条缝", got, popupMetricsCSS.minWidth)
	}
}

// TestSeparatorTextWidthDoesNotWidenTheMenu：分隔线没有文字，测量侧若顺手给了个数，
// 也不许把它当成最宽的一行 —— 表现是菜单右边一条空白。
func TestSeparatorTextWidthDoesNotWidenTheMenu(t *testing.T) {
	plain := layoutPopup(popupMetricsCSS, []popupEntry{entry(IDQuit, "退出", 40)}, 96,
		popupPoint{X: 0, Y: 500}, popupRect{0, 0, 1920, 1080})
	withSep := layoutPopup(popupMetricsCSS, []popupEntry{
		entry(IDQuit, "退出", 40), {Item: Item{Separator: true}, TextW: 900},
	}, 96, popupPoint{X: 0, Y: 500}, popupRect{0, 0, 1920, 1080})
	if plain.Bounds.width() != withSep.Bounds.width() {
		// 宽度必须只由**有文字的行**决定；分隔线只加高度。
		t.Errorf("分隔线的 TextW 参与了宽度：%d vs %d", withSep.Bounds.width(), plain.Bounds.width())
	}
	if withSep.Bounds.height() <= plain.Bounds.height() {
		t.Error("分隔线该占一行的高度，这里没占")
	}
}

// ───────────────────────── 命中与键盘 ─────────────────────────

func buildMenuForHit(t *testing.T) popupLayout {
	t.Helper()
	entries := []popupEntry{
		entry(IDOpenMain, "打开主界面", 60),
		{Item: Item{Separator: true}},
		{Item: Item{ID: IDAutostart, Label: "灰着的那行", Enabled: false}, TextW: 60},
		entry(IDQuit, "退出", 60),
	}
	return layoutPopup(popupMetricsCSS, entries, 96, popupPoint{X: 0, Y: 600}, popupRect{0, 0, 1920, 1080})
}

func TestHitRowDistinguishesOutsideFromOnTheGutter(t *testing.T) {
	l := buildMenuForHit(t)
	first := l.Bounds.Top + l.Rows[0].Top + 2
	if idx, inside := l.hitRow(popupPoint{X: l.Bounds.Left + 5, Y: first}); !inside || idx != 0 {
		t.Errorf("第一行正中该命中 0，得到 idx=%d inside=%v", idx, inside)
	}
	sep := l.Bounds.Top + l.Rows[1].Top + 2
	if idx, inside := l.hitRow(popupPoint{X: l.Bounds.Left + 5, Y: sep}); !inside || idx != 1 {
		t.Errorf("分隔线该算「在菜单里但不是可选行」，得到 idx=%d inside=%v", idx, inside)
	}
	// 描边那一圈：在矩形外沿上，既不算行也不该收起菜单。
	if idx, inside := l.hitRow(popupPoint{X: l.Bounds.Left - 1, Y: first}); inside || idx >= 0 {
		t.Errorf("菜单外该报 inside=false，得到 idx=%d inside=%v", idx, inside)
	}
	// 最后一行下面那份留白：在框内、不在任何行上。
	below := l.Bounds.Bottom - 1
	if idx, inside := l.hitRow(popupPoint{X: l.Bounds.Left + 5, Y: below}); !inside || idx >= 0 {
		t.Errorf("底部留白该是「在菜单里但没压到行」，得到 idx=%d inside=%v", idx, inside)
	}
	// 外沿**下一条**像素要算外面：Right/Bottom 是开区间。写成闭区间的表现是「点在菜单正下方
	// 收不起来」——那一条收起路径（onLeftUp 的 !inside 分支）就此失效，只剩失焦那一格兜底。
	if _, inside := l.hitRow(popupPoint{X: l.Bounds.Left + 5, Y: l.Bounds.Bottom}); inside {
		t.Error("Bottom 那一行是开区间的外沿：算在内的话，菜单点外面收不起来")
	}
	if _, inside := l.hitRow(popupPoint{X: l.Bounds.Right, Y: below}); inside {
		t.Error("Right 那一列是开区间的外沿：同上，横向点外面也收不起来")
	}
}

// TestHoverRowIsTheDecisionHighlightAndClickShare 钉 hoverRow 那条不变式：它给出的行号要么 -1，
// 要么一定是一行 Selectable。
//
// 为什么在纯判据层单开一格：这条不变式的两个读者（悬停高亮、鼠标抬起命中）全长在
// 带构建标签的那一份里，本仓库对那一半只有静态围栏。于是这里钉**决定本身**，那边钉**两个读者都读它**
// —— 两边缺一个都能红：只钉决定，有人在 onMove/onLeftUp 里另算一份；只钉读者，决定本身可以算错。
//
// 光标形状不读它：用户裁定整张菜单一律手型（2026-10-08），手型只问 hitRow 的 inside。
// 所以下面那几格里「灰行给 -1」不再意味着「灰行给箭头」—— 高亮与点选仍是 -1，手型是手型。
func TestHoverRowIsTheDecisionHighlightAndClickShare(t *testing.T) {
	l := buildMenuForHit(t)
	mid := l.Bounds.Left + l.Bounds.width()/2
	for i, r := range l.Rows {
		got := l.hoverRow(popupPoint{X: mid, Y: l.Bounds.Top + r.Top + r.Height/2})
		if !r.Selectable {
			if got != -1 {
				t.Errorf("第 %d 行（分隔线/灰行）被认成可点（%d）：高亮会亮在点不动的位置", i, got)
			}
			continue
		}
		if got != i {
			t.Errorf("第 %d 行可选，hoverRow 却给 %d：那一行既不亮也点不动", i, got)
		}
	}
	// 上下留白那一横条：在框里、但不属于任何一行 ⇒ 不亮，而**不是**收起菜单。
	// （手型是另一份决定：框里一律手型，见 setCursor。）
	onPad := popupPoint{X: mid, Y: l.Bounds.Top + l.Pad/2}
	if _, inside := l.hitRow(onPad); !inside {
		t.Fatal("夹具变了：这一格要量的是「框内但压在留白上」那个位置")
	}
	if got := l.hoverRow(onPad); got != -1 {
		t.Errorf("压在顶部留白上给 %d，应为 -1", got)
	}
	if got := l.hoverRow(popupPoint{X: mid, Y: l.Bounds.Bottom + 3}); got != -1 {
		t.Errorf("菜单外还给出行号 %d", got)
	}
	// 服务未就绪那一张（全灰）：一枚行号都不该给，否则灰行会被点亮。
	only := layoutPopup(popupMetricsCSS, []popupEntry{
		{Item: Item{ID: IDOpenMain, Label: "灰着的那行", Enabled: false}, TextW: 60},
		{Item: Item{Separator: true}},
	}, 96, popupPoint{X: 0, Y: 600}, popupRect{0, 0, 1920, 1080})
	for _, r := range only.Rows {
		if got := only.hoverRow(popupPoint{X: only.Bounds.Left + only.Bounds.width()/2,
			Y: only.Bounds.Top + r.Top + r.Height/2}); got != -1 {
			t.Errorf("全灰的菜单里 hoverRow 给了 %d：高亮不该落在点不动的行上", got)
		}
	}
}

func TestMoveSelectionSkipsSeparatorsAndDisabledAndWraps(t *testing.T) {
	l := buildMenuForHit(t)
	// 行 0 可选、1 分隔线、2 灰掉、3 可选。
	if got := l.moveSelection(0, 1); got != 3 {
		t.Errorf("向下该跳过分隔线与灰行落到 3，得到 %d", got)
	}
	if got := l.moveSelection(3, 1); got != 0 {
		t.Errorf("到底了该回卷到 0（原生就是回卷），得到 %d", got)
	}
	if got := l.moveSelection(0, -1); got != 3 {
		t.Errorf("在顶上按向上该回卷到底，得到 %d", got)
	}
	if got := l.moveSelection(3, -1); got != 0 {
		t.Errorf("向上也要跳过不可选的行，得到 %d", got)
	}
	if got := l.moveSelection(-1, 1); got != 0 {
		t.Errorf("还没选过时向下该落在第一行可选，得到 %d", got)
	}
	if got := l.moveSelection(-1, -1); got != 3 {
		t.Errorf("还没选过时向上该落在最后一行可选，得到 %d", got)
	}
}

func TestMoveSelectionOnAnAllGreyOrEmptyMenuIsMinusOne(t *testing.T) {
	empty := layoutPopup(popupMetricsCSS, nil, 96, popupPoint{X: 0, Y: 500}, popupRect{0, 0, 1920, 1080})
	if got := empty.moveSelection(-1, 1); got != -1 {
		t.Errorf("空表该回 -1，得到 %d", got)
	}
	if _, inside := empty.hitRow(popupPoint{X: 0, Y: 500}); inside {
		t.Error("空表也不该在框外报「在框里」")
	}
	only := layoutPopup(popupMetricsCSS, []popupEntry{
		{Item: Item{ID: IDOpenMain, Label: "灰着的那行", Enabled: false}},
		{Item: Item{Separator: true}},
	}, 96, popupPoint{X: 0, Y: 500}, popupRect{0, 0, 1920, 1080})
	if got := only.moveSelection(-1, 1); got != -1 {
		t.Errorf("全灰的菜单里上下键该什么都不选，得到 %d", got)
	}
}

// TestTextXIsFlushLeftOfTheItemPadding：2026-10-12 换形之后，文字前不再留任何一栏 ——
// 图标栏（14+8）与那枚勾一起退场，形状照微信托盘那张：纯文字顶到左内衬之后。
//
// 这一格仍然留着，钉的是「起点 = 描边 + 留白 + 内衬，**没有第四项**」。它以前抓的是
// 「少留那一栏」，现在抓的是「又发明出一栏」：起点错一格的表现是每一行整体往右错开半个内衬，
// 而菜单仍然是一张像样的菜单 —— 只有跟别人那张并排看才发现对不齐（#97 那一族的老现场）。
func TestTextXIsFlushLeftOfTheItemPadding(t *testing.T) {
	l := buildMenuForHit(t)
	if want := popupMetricsCSS.border + popupMetricsCSS.pad + popupMetricsCSS.itemPadH; l.TextX != want {
		t.Errorf("文字起点 = %d，应为描边+留白+内衬 = %d：多出来的那一格等于又发明了一条图标栏", l.TextX, want)
	}
	if l.Rows[0].Selectable == l.Rows[1].Selectable || l.Rows[1].Selectable {
		t.Error("分隔线被当成可选行了")
	}
	if l.Rows[2].Selectable {
		t.Error("灰掉的那行被当成可选行了")
	}
}

// TestTextXUsesTheSameInsetsAsTheWidth 钉住「文字起点与宽度读的是同一组已换算的度量」。
//
// 换形之前这一格靠的是**非整档** DPI 上「合起来换算」与「分开各自换算再相加」的那一像素差；
// 图标栏没了，那条差值也没有承载者了，于是它钉的东西换成同一族里仍然真会坏的那一件：
// 起点与宽度必须读**同一份**换算结果，而不是各自再乘一遍 DPI。两种货币混记的表现是
// 「在 150% 的机器上文字被裁掉最后一个字」，而 100% 的开发机上一次都碰不到。
func TestTextXUsesTheSameInsetsAsTheWidth(t *testing.T) {
	m := popupMetricsCSS
	for _, dpi := range []int{96, 120, 144, 168, 192, 240, 93, 99, 102, 105} {
		l := layoutPopup(m, []popupEntry{entry(IDOpenMain, "一行菜单文字", 900)}, dpi,
			popupPoint{X: 10, Y: 500}, popupRect{0, 0, 1920, 1080})
		// 文字起点 = 描边 + 留白 + 行内衬；宽度 = 左右各一份那三项 + 最长那行的文字宽。
		if want := l.Border + l.Pad + l.ItemPadH; l.TextX != want {
			t.Errorf("dpi=%d：文字起点 %d 而按布局那三格应是 %d", dpi, l.TextX, want)
		}
		if want := 2*l.Border + 2*l.Pad + 2*l.ItemPadH + 900; l.Bounds.width() != want {
			t.Errorf("dpi=%d：宽度 %d 没按同一条算式加出（应为 %d）", dpi, l.Bounds.width(), want)
		}
	}
}
