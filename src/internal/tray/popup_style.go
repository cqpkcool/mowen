// 自绘弹层的**色板与度量**。这一份文件不带构建标签：一张画在屏幕上的菜单里，
// 「用什么颜色、每一行多高」是决定，不是系统调用 —— 决定要能被任何平台测穿，
// 否则它就没有行为用例（本包 invoke.go / refreshSays 那一条规矩的第 N 次落地）。
//
// 【唯一出处】这里的每一个值抄自页面里那一份自己的弹出菜单：
//
//	static/split/style.css/01-base-theme-forms.css 的 `.tool-menu-popup` 与 `:root`
//
// 等值性由 `popup_palette_fence_test.go`（web 包）钉着：任一处改色、改字号、改内衬，
// 那条围栏红。为什么必须钉而不是注释里写一句：#97 那一批已经量过后果 ——
// 同一个应用从托盘里打开与从页面里打开长成两张脸，而两边看着都「没坏」。
//
// 【为什么是抄值而不是引表】托盘这一层是 GDI 画的，拿不到 CSS 变量；而把 token 导成
// 一份 JSON 让两边读，等于给交付面加一条启动时依赖（那份文件没带上机器，菜单就没了颜色）。
package tray

import "fmt"

// rgb 是一枚颜色，按 CSS 那三种分量存着 —— 存成 0xRRGGBB 的整数会让「与 CSS 等值」这条
// 判据每次都要人再换算一遍，而换算错的方向是静默的。
type rgb struct{ r, g, b uint8 }

// String 回 CSS 那一种写法（`#2B2B2B`，大写十六进制），围栏拿它与 style.css 里的字面值比。
func (c rgb) String() string { return fmt.Sprintf("#%02X%02X%02X", c.r, c.g, c.b) }

// gdi 翻成 Win32 的 COLORREF（字节序是 0x00_BB_GG_RR）。
//
// 这一格是整族最容易**静默反向**的地方：把 r 与 b 写反，得到的仍然是一个合法颜色，
// 画出来仍然是一张深色菜单，只有蓝灰变成棕红 —— 编译、启动、日志全都不响。
// 所以它单独有一条判据（popup_layout_test.go 的 TestPopupColorReachesWin32InTheDocumentedByteOrder，
// 按分量比而不是比一个整数），不许由注释作证。
func (c rgb) gdi() uint32 { return uint32(c.b)<<16 | uint32(c.g)<<8 | uint32(c.r) }

// 弹层用到的七枚颜色。名字跟着 CSS 变量走，读的人能在 style.css 里搜到同一枚。
// 自 2026-10-10 起整族换成页面 #ctxGaugePop 那张深色卡片（.chip-pop 一套）：此前两版分别是
// 跟随深色主题、以及 2026-10-08 的 Windows 10 浅色右键菜单，现都归到 --popup-* 这一组深色值。
// 半透明对应值（.chip-pop 的边框、悬停底）按压在 #2B2B2B 上取实心，GDI 这边只吃实心刷。
//
// 【2026-10-12：第八枚 --popup-accent 随那枚勾一起退场】它以前只被 drawCheck 用（勾的笔色），
// 换形后弹层没有任何东西是强调色，于是这一格连同围栏里那一行都删了 —— 留着一枚没人画的
// 颜色、再让那条八行对照表替它作证「弹层用到它」，比删掉它更坏。
var (
	popupPanel       = rgb{0x2B, 0x2B, 0x2B} // --popup-panel：菜单底（= --panel-1）
	popupBorder      = rgb{0x5A, 0x5A, 0x5A} // --popup-border：那圈 1px 描边
	popupText        = rgb{0xCC, 0xCC, 0xCC} // --popup-text：常态字色
	popupTextStrong  = rgb{0xFF, 0xFF, 0xFF} // --popup-text-strong：悬停时的字色
	popupTextDim     = rgb{0x9A, 0xA0, 0xA6} // --popup-text-dim：灰掉的那一行
	popupHover       = rgb{0x35, 0x40, 0x50} // --popup-hover-bg：悬停那一条的底
	popupStrokeColor = rgb{0x3D, 0x3D, 0x3D} // --popup-stroke：分隔线
)

// popupMetrics 是弹层的尺寸口径，单位一律是 **CSS 像素**（96dpi 下的一个像素）。
//
// 【2026-10-12 起这一族不再整表同源】用户拿微信托盘那张菜单定了新形状：**纯文字左对齐、
// 方角、行距收紧**，而页面里那张 `.tool-menu-popup` 保持原样（它每一行前面带一枚 .i-svg、
// 外框仍是 8px 圆角）。于是五格从 web 包那条同源围栏里退了出去：
// radius 与 itemRadius（**整族删掉**，见下面那段）、itemPadV（7→4）、
// 以及整条图标栏（iconSize 14 + iconGap 8 那 22px 不再留，字段直接删）。
// 摘法与下面 sepV 同一形状 —— 明说「这一格没有出处」，而不是留一行假对照。
// #97 那条裁定管的是「同一个应用别长两张脸」，这里被改判的是它其中五格；色板七枚与
// pad / border / minWidth / itemPadH / fontPx / lineMul 仍然逐格同源、仍然由那条围栏钉着。
//
// 【为什么圆角是「删」而不是「留着填 0」】radius=0 之后，绘制侧那两条 RoundRect 与
// CreateRoundRectRgn 全都只剩一条走得到的路，而「另一条路」是**读代码的人**判断不了的
// 那一种备用分支 —— 变异台账抓不到它（没有输入能走到），围栏替它作证的是空气。
// 同一条口径本仓库已经用过一次：「调用方契约已排除的 guard 就是死码，删掉而不是为它写测试」。
//
// 每一格指得出 CSS 出处的：pad / border / minWidth 来自 `.tool-menu-popup`，
// itemPadH / fontPx 来自 `.ctx-item`，lineMul 是 body 那条 `font: 13px/1.6` 的分母。
// 没有出处的两格：itemPadV（托盘自己收小的）、sepV（页面那张根本没有分隔线，见 separatorHeight）。
type popupMetrics struct {
	pad      int // .tool-menu-popup 的 padding
	border   int // 那圈描边的宽度
	itemPadV int // .ctx-item 的上下内衬。**托盘侧自己收小的一格**（页面仍是 7），见上面那段
	itemPadH int // .ctx-item 的左右内衬。文字就顶到这一格之后 —— 图标栏已经不要了
	sepV     int // 分隔线上下各留的空（页面那张菜单没有分隔线，这一格是新造的，见 separatorHeight）
	minWidth int // .tool-menu-popup 的 min-width
	fontPx   int // .ctx-item 的 font-size
	lineMul  int // 行高倍数 ×10（body 的 line-height: 1.6 → 16）
}

var popupMetricsCSS = popupMetrics{
	pad: 4, border: 1, itemPadV: 4, itemPadH: 10, sepV: 2,
	minWidth: 150, fontPx: 12, lineMul: 16,
}

// itemHeight 是一行文字的高度：上下内衬 + 行高。
//
// 行高取 body 那一条 line-height: 1.6（不是拍的）：`.ctx-item` 自己没写 line-height，
// 于是它继承 body 那一个数 —— 页面里那一行多高，这里就得算多高。
// 向上取整而不是四舍五入：文字被压掉一行下沿是看得见的，多出一像素不是。
func (m popupMetrics) itemHeight() int {
	return 2*m.itemPadV + ceilDiv(m.fontPx*m.lineMul, 10)
}

// separatorHeight 是一条分隔线占的高度。
//
// 页面那张菜单**没有**分隔线，所以这一格没有可抄的出处 —— 它是照 `.ctx-item` 的比例新造的：
// 上下各留一小条（sepV=2），中间一条 1px 线，整格 5px。
// 为什么要留这一格而不是把分隔线当成「高度 0 的一行」：托盘那张菜单里分隔线是**结构**
// （2026-10-12 换形后是「界面」「开机自启」「退出」三组），画成零高就等于没有分组。
func (m popupMetrics) separatorHeight() int { return 2*m.sepV + 1 }

// scalePx 把一枚 CSS 像素的数换算成物理像素。
//
// 为什么用整数乘除而不是 float64：这一族所有下游判据都要**逐像素相等**（行矩形、翻转、
// 命中），浮点会让「同一份输入两次算出差一像素」这种事变成可能，而那种差一像素在
// 命中判定上是「鼠标在行上却按不中」。
// 四舍五入而不是向上取整：这里换的是**布局**，多一像素少一像素都还在同一行里；
// 而 itemHeight 那一处取整方向影响的是文字被不被裁，所以两处方向不同是刻意的。
func scalePx(cssPx, dpi int) int {
	if dpi <= 0 {
		// 读不到 DPI 时按 96 算，而不是按 0：拿 0 换算会把整张菜单缩成一个点，
		// 而「一个点」的表现是「右键没反应」。
		dpi = 96
	}
	return (cssPx*dpi + 48) / 96
}

func ceilDiv(a, b int) int {
	if b == 0 {
		return a
	}
	return (a + b - 1) / b
}
