package tray

// 自绘弹层的**布局、命中与键盘导航**。不带构建标签 ⇒ 这三件事都有行为用例。
//
// 【为什么把布局从绘制里分出来】Win32 那一侧只负责「按这份几何画一遍、把鼠标消息翻译成
// 一个行号」；而「菜单该开在光标哪儿、贴到屏幕右沿时往哪儿翻、哪一行能选」是决定。
// 混在一起的代价本仓库量过一次（窗口形状那一族，#47）：只长在带标签文件里的判据
// 永远不进任何测试二进制，「整包测试全绿」对它一个字都没说。
//
// 【货币】这一层自始至终只说**物理像素**：光标点、可用矩形、文字宽度、算出来的行矩形。
// CSS 像素只在 popup_style.go 里活着，出口处一律先过 scalePx。两套货币混记的表现是
// 「在 150% 的机器上每天偏一截」，而这条坑本仓库在窗口形状那一族踩过两次。

// popupPoint 与 popupRect 是这一层的两个几何原语。名字带 popup 前缀：
// 本包里还有一条「服务地址」的 URL 概念与若干窗口句柄读数，裸 point/rect 会撞名。
type popupPoint struct{ X, Y int }

type popupRect struct{ Left, Top, Right, Bottom int }

func (r popupRect) width() int  { return r.Right - r.Left }
func (r popupRect) height() int { return r.Bottom - r.Top }

// contains 判的是「这一点落在不在这一块里」。边界按**外沿不算**处理（Right/Bottom 是开区间）：
// 菜单外沿那一圈 1px 描边不属于任何一行，鼠标压在上面时不该亮某一行。
func (r popupRect) contains(p popupPoint) bool {
	return p.X >= r.Left && p.X < r.Right && p.Y >= r.Top && p.Y < r.Bottom
}

// popupEntry 是一行的**输入**：菜单模型 + 那一行文字量出来的物理宽度。
//
// 为什么把两者捆在一个结构里而不是并排两个切片：并排的两份表在测量循环里错一格，
// 表现是「每一行的宽度都对不上自己的文字」—— 画出来仍然是一张像样的菜单，只是长的那行被裁。
type popupEntry struct {
	Item  Item
	TextW int
}

// popupRow 是算完之后的一行。Top 相对弹层自己的顶边（绝对坐标 = Bounds.Top + Top）。
type popupRow struct {
	Item       Item
	Top        int
	Height     int
	Selectable bool
}

// popupLayout 是一次「该画成什么样」的全部答案。
type popupLayout struct {
	Bounds popupRect // 绝对屏幕坐标，含描边
	Rows   []popupRow
	TextX  int // 文字起点，相对 Bounds.Left
	// 下面几格是绘制侧要照着做的度量，一律已经换算成物理像素 —— 绘制那一侧不许再拿
	// popupMetricsCSS 的 CSS 数自己乘一遍：那正是「两套货币混记」的形状（见文件头）。
	FontPx     int
	Radius     int // 外框圆角
	ItemRadius int // 悬停条自己的圆角（比外框小一枚，见 popupMetrics.itemRadius）
	Pad        int
	ItemPadH   int
	Border     int
	// Gutter 与 IconBox 是分开的两格：前者是「文字前那一栏」的整宽（图标 + gap），后者只是
	// 图标自己那格。勾要画在**后者的位置并且在前者里居中**，只递一个数的话绘制侧就得猜。
	Gutter  int
	IconBox int
}

// itemLeft / itemRight 是每一行的内容（悬停条、分隔线的可用外沿）在**窗口自己坐标**里的边界。
// 相对 Bounds.Left：绘制那侧拿到的坐标系就是从 0 开始的客户区。
func (l popupLayout) itemLeft() int  { return l.Border + l.Pad }
func (l popupLayout) itemRight() int { return l.Bounds.width() - l.Border - l.Pad }

// checkX 是勾那一枚该落在的横坐标（相对窗口）：在文字前那一栏里居中。
func (l popupLayout) checkX() int { return l.itemLeft() + (l.Gutter-l.IconBox)/2 }

// layoutPopup 把一张菜单排进屏幕。
//
//   - dpi：进程当前的垂直 DPI（96 = 100%）。<=0 时按 96 算，理由写在 scalePx 上。
//   - cur：光标所在的物理坐标 —— 弹层**底边左端**贴它（与系统那张原生菜单同一个方向：
//     托盘图标在屏幕底沿，往上长才是能读到的菜单）。
//   - work：那块屏的可用矩形（物理像素，不含任务栏）。
//
// 文字宽度由调用方量好递进来：量文字要一个真的字体句柄，那是 Win32 那一侧的事。
func layoutPopup(m popupMetrics, entries []popupEntry, dpi int, cur popupPoint, work popupRect) popupLayout {
	if dpi <= 0 {
		dpi = 96
	}
	// 度量先整批换算成物理像素，之后所有算式只在一种货币里走。
	pad := scalePx(m.pad, dpi)
	border := scalePx(m.border, dpi)
	itemPadH := scalePx(m.itemPadH, dpi)
	gutter := scalePx(m.gutter(), dpi)
	itemH := scalePx(m.itemHeight(), dpi)
	sepH := scalePx(m.separatorHeight(), dpi)
	minW := scalePx(m.minWidth, dpi)

	var maxText int
	rows := make([]popupRow, 0, len(entries))
	y := pad
	for _, e := range entries {
		h := itemH
		if e.Item.Separator {
			h = sepH
		} else if e.TextW > maxText {
			maxText = e.TextW
		}
		rows = append(rows, popupRow{
			Item:       e.Item,
			Top:        y,
			Height:     h,
			Selectable: !e.Item.Separator && e.Item.Enabled,
		})
		y += h
	}
	// 左右各一份 .ctx-item 的内衬，再加勾选那一栏与外框的两层留白。
	contentW := gutter + maxText
	w := 2*border + 2*pad + 2*itemPadH + contentW
	if w < minW {
		w = minW
	}
	h := 2*border + 2*pad + (y - pad) // y 此刻是内容底部（含最后一行下面那份 pad），减回去

	// TextX 用的必须是**宽度那一条算式里的同一个 gutter**：分开换算（图标与 gap 各自
	// scalePx 再相加）在部分 DPI 上与「合起来换算」差一像素，而差的那一像素正好落在
	// 最右边 —— 文字被裁掉最后一个字，只有画出来才看得见。
	l := popupLayout{
		Bounds: popupRect{
			Left: cur.X, Top: cur.Y - h, Right: cur.X + w, Bottom: cur.Y,
		},
		Rows:       rows,
		TextX:      border + pad + itemPadH + gutter,
		FontPx:     scalePx(m.fontPx, dpi),
		Radius:     scalePx(m.radius, dpi),
		ItemRadius: scalePx(m.itemRadius, dpi),
		Pad:        pad,
		ItemPadH:   itemPadH,
		Border:     border,
		Gutter:     gutter,
		IconBox:    scalePx(m.iconSize, dpi),
	}
	l.Bounds = placeIn(l.Bounds, work)
	return l
}

// placeIn 把一块矩形拉回可用区里：钉**离溢出最近的那条沿**，尺寸一律不动。
//
// 为什么钉边就等于「翻转」：这块矩形的锚点是**底边左端**（贴光标），所以横向放不下时钉右沿
// 就是把整块往左推 —— 菜单改成从光标往左长，与系统那张原生菜单在同一格上的做法一致。
// 竖向本来就朝上长，只有顶沿越过可用区上沿时才需要钉顶。
//
// 为什么不是「整块 clamp 回左上角」：一张比屏还高的菜单（行多、或 200% 缩放的副屏拔掉之后），
// 只钉左上角会把**底半截**留在屏外，而托盘菜单最要命的那一行正是最底下的「退出」。
// 所以整块放不下时贴可用区顶边，且**不改尺寸** —— 放不下是事实，把菜单裁短是撒谎。
func placeIn(b, work popupRect) popupRect {
	w, h := b.width(), b.height()
	// 可用区比菜单还小：贴左上角，让能看见的那部分尽量是开头的行。
	if h >= work.height() {
		b.Top = work.Top
		b.Bottom = b.Top + h
	} else if b.Bottom > work.Bottom {
		b.Bottom = work.Bottom
		b.Top = b.Bottom - h
	} else if b.Top < work.Top {
		b.Top = work.Top
		b.Bottom = b.Top + h
	}
	if w >= work.width() {
		b.Left = work.Left
		b.Right = b.Left + w
	} else if b.Right > work.Right {
		b.Right = work.Right
		b.Left = b.Right - w
	} else if b.Left < work.Left {
		b.Left = work.Left
		b.Right = b.Left + w
	}
	return b
}

// hitRow 把一次鼠标位置翻成行号。
//
// 两个返回值缺一不可：inside 为假 = 这一点在菜单外，调用方该**收起**；
// inside 为真而 idx 为负 = 压在描边或分隔线上，该保持打开、但悬停条要灭掉。
// 收成「一个 -1 表示所有不在行上的情况」的话，鼠标划过外沿就会把菜单关掉 ——
// 而原生菜单不会那样，用户读到的是「我手抖了一下它就没」。
func (l popupLayout) hitRow(p popupPoint) (idx int, inside bool) {
	if !l.Bounds.contains(p) {
		return -1, false
	}
	rel := p.Y - l.Bounds.Top
	for i, r := range l.Rows {
		if rel >= r.Top && rel < r.Top+r.Height {
			return i, true
		}
	}
	return -1, true
}

// hoverRow 是「光标此刻该点亮哪一行」这一条决定，-1 = 哪一行都不该点亮。
//
// 两处共读它：悬停高亮，以及键盘之外那条命中的可点判断。光标形状不读它 —— 用户裁定整张
// 菜单一律手型（2026-10-08），手型只问 hitRow 的 inside（点在不在菜单里），灰行与分隔线上
// 也是手型。以前三处共读（#101），分叉的现场正是「手型指着一行而那一行点不动」；现在手型
// 与点选是两份决定，hoverRow 的不变式仍是「给出的行号要么 -1，要么一定是一行 Selectable」。
//
// 与 hitRow 的分工要说清：hitRow 交的是**事实**（在哪一块里、第几行），hoverRow 交的是
// **决定**（该行该不该亮）。收起菜单那一条要看 hitRow 的 inside，不该经过这里 ——
// 压在灰行上抬起是「保持打开」，不是「关掉」。
func (l popupLayout) hoverRow(p popupPoint) int {
	idx, inside := l.hitRow(p)
	if !inside || idx < 0 || !l.Rows[idx].Selectable {
		return -1
	}
	return idx
}

// moveSelection 是上下键：从 from（-1 = 还没选）往下挪 delta（+1 / -1），**跳过**分隔线
// 与灰掉的那一行，到两端**回卷**。
//
// 为什么要回卷而不是停在端点：这是原生菜单的行为，而这一族存在的理由正是
// 「用户从系统菜单换过来，手感不许变」。停在端点的表现是「按向下没反应」，
// 与「那一行是灰的」在用户手里是同一件事。
// 全表没有一行能选时回 -1（服务没起来的那一张菜单今天不会全灰，但这一格不靠那个假设）。
func (l popupLayout) moveSelection(from, delta int) int {
	n := len(l.Rows)
	if n == 0 {
		return -1
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	cur := from
	for i := 0; i < n; i++ {
		cur += step
		if cur < 0 {
			cur = n - 1
		} else if cur >= n {
			cur = 0
		}
		if l.Rows[cur].Selectable {
			return cur
		}
	}
	return -1
}
