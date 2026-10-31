// 图层合成：把一棵图层树压成一张合成图（flatten）。
//
// 算术不住这里：混合公式、W3C 合成、Fill 的特殊八种、溶解的哈希全在 imgproc/fx
// （blend.go / compose.go / stamp.go）。本文件只做三件事：把 image.Image 那侧的像素取样、
// 把遮罩折进 alpha、把整层升成同尺寸的 Surface 后交给 fx.BlendInto。
//
// 这里曾经抄过一份自己的混合表，那是个错误：两条出处必然在边界上分开，而分开的位置
// （Edge 容差、非分离模式的 ClipColor 守卫、越界中间态不许先夹）恰好肉眼看不出来。
//
// 口径对着 scratch/psedit/notes/compositing.md。诚实说明这一档做到哪：
// compositing.md §7 的 SKIP LIST 列了 20 项可以跳过的行为，跳过的那几项在
// warnCompositeSkips 里逐条点名。纪律是「跳过一档可以，静默跳过不行」。
package impl

import (
	"image"

	"github.com/mowen/mowen-go/src/internal/imgproc/fx"
)

// canvas 合成底座：直通 alpha、float32、通道值名义上在 0..1。
// 直接复用 fx.Surface，不另立一套画布——同一组公式也要服务扁平图的调色。
type canvas = fx.Surface

// newCanvas 建一张全透明的合成底座。
func newCanvas(w, h int) *canvas { return fx.New(w, h) }

// compositeOnto 把一个图层混合到画布上。
//
// 顺序是 fx 那一侧的 W3C 直通 alpha：先按模式出混合色 B，再按不透明度与 alpha 递推。
// mask 作为 alpha 的乘子进来（compositing.md §5.1），Opacity 交给 fx 逐像素再乘。
//
// 不在这里夹 0..1：中间态越界是这些模式的定义一部分（Linear Light 到 2、Divide 到正无穷），
// 谁先夹了，后面那条依赖越界值的分支就走不到。收尾夹取在 quant8 / encodeMerged 那一步。
func compositeOnto(dst *canvas, src image.Image, rect image.Rectangle, opacity uint8, mask image.Image, maskRect image.Rectangle, mode fx.Mode) {
	alpha := float32(opacity) / 255
	if alpha <= 0 {
		return
	}
	fx.BlendInto(dst, layerSurface(dst.Width, dst.Height, src, rect, mask, maskRect), fx.BlendParams{
		Mode:    mode,
		Opacity: alpha,
		Fill:    1.0,
		Gamma:   1.0,
	})
}

// layerSurface 把一层（连同遮罩）升成与画布同尺寸的浮点直通 alpha 位图。
//
// 两条留白规则：画布外与图层矩形外的格子保持 fx.New 的零值（四通道全 0），
// fx.BlendInto 见源 α=0 就跳过那一格，底色因此一字不动。
// 取样按 rect 换算：rect 是文档坐标，可能整个在画布外（图层被挪出画面），
// 那时这一层就是空层，落不进一个像素。
//
// 遮罩只是 alpha 的乘子——羽化遮罩的「每张遮罩各自模糊再相乘」那条独立路径在 SKIP LIST 里，
// warnCompositeSkips 已点名。
func layerSurface(w, h int, img image.Image, rect image.Rectangle, mask image.Image, maskRect image.Rectangle) *fx.Surface {
	s := fx.New(w, h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sx, sy := rect.Min.X+x, rect.Min.Y+y
			p := image.Pt(sx, sy)
			if !p.In(rect) {
				continue
			}
			r, g, b, a := img.At(sx, sy).RGBA()
			i := (y*w + x) * fx.ChanNum
			// 右移 8 位把 RGBA() 的 0..65535 折回 0..255，再除 255 升成名义 0..1。
			// 走的是直通那一侧：layerImageOf 交出来的是 NRGBA，RGBA() 已经反乘回直通值。
			s.Pix[i] = float32(r>>8) / 255
			s.Pix[i+1] = float32(g>>8) / 255
			s.Pix[i+2] = float32(b>>8) / 255
			alpha := float32(a>>8) / 255
			if mask != nil && p.In(maskRect) {
				_, _, _, ma := mask.At(sx, sy).RGBA()
				alpha *= float32(ma>>8) / 255
			}
			s.Pix[i+3] = alpha
		}
	}
	return s
}

// blendModeForName 请求侧的可读混合名 → fx 模式。
//
// 两条入口都要认：工具参数给的可读名，以及保真搬运时原样带着的 4 字节存储键
// （LayerSpec.BlendMode 允许是文件里那个形态，见 blendKeyFor 的放行分支）。
// known=false 表示两张表都不认，调用方必须点名——不许悄悄落到 normal。
//
// pass-through 会解析成 fx.ModePassThrough，算术上等同 normal：它本来就不是像素算子，
// 而是图层栈的展开方式。本档的合成栈是平铺的（含分组时 rebuildComposite 直接报错），
// 因此这条退化没有可见后果，fx.BlendChannel 里那个 case 列表是它的唯一出处。
func blendModeForName(name string) (fx.Mode, bool) {
	if m, ok := fx.ModeByName(name); ok {
		return m, true
	}
	if len(name) == 4 {
		if m, ok := fx.ModeByName(blendNameFor(name)); ok {
			return m, true
		}
	}
	return fx.ModeUnknown, false
}

// blendModeForKey PSD 存储键 → fx 模式。读侧唯一的入口：
// 认不出回 false，rebuildComposite 据此报错，而不是把一整层按错的模式压进合成图。
func blendModeForKey(key string) (fx.Mode, bool) {
	return blendModeForName(blendNameFor(key))
}

// quant8 一个名义 0..1 的浮点样点降到 8 位。
//
// compositing.md §6.2：收尾是 (v*255+0.5) 的四舍五入，不是截断。
func quant8(v float32) uint8 {
	x := float64(v)*255 + 0.5
	if x < 0 {
		return 0
	}
	if x > 255 {
		return 255
	}
	return uint8(x)
}

// warnCompositeSkips 把合成侧跳过的行为逐条点名。
//
// 已经不再是 skip 的两项别再写在这里：dissolve 的抖动网点、darker/lighter color 的
// 整组通道比较都已随 fx 落地——继续警告就成了谎报，而谎报的警告会让读者去检查一个不存在的问题。
func warnCompositeSkips(rep interface{ Warn(string, ...any) }) {
	rep.Warn("合成图未实现：Blend If（按区段隐藏图层）、通道排除、羽化遮罩的独立模糊路径")
	rep.Warn("合成图未实现：图层样式（投影/描边/叠加）、调整层、填充层、智能对象、文字层的渲染")
	rep.Warn("合成图未实现：深挖图层与直透分组的剪贴交互，复杂文件可能与 Photoshop 有可见差异")
	rep.Warn("合成图未实现：Lab 文档的 CIELAB 混合与 32 位文档的不夹取合成（本档只写 RGB、8/16 位）")
}
