// 绘图门面：把 fx 里已经落地的形状/渐变/描边/混合模式/泛洪装配成「一张画布 + 一组指令 →
// 一张位图」的一次调用，供工具层与画布节点直接使。
//
// 这一层只做装配，一条公式都不重写：
//   - 路径与覆盖率出自 fx 的 shape/vector/stroke，颜料出自 fx/paint，
//     逐像素合成出自 fx.BlendInto（27 条混合模式、Dissolve 与 Fill 的特殊八种都在那儿）；
//   - 判据不在这里：选区/渐变/泛洪三族的逐位判据在 fx 的真值表（testdata/sel_values.tsv、
//     gradient_values.tsv、flood_values.tsv，期望值全部出自 Rust oracle 的切片）；形状、
//     路径与描边那几族没有 TSV，期望值以 `源:crates/…rs:行` 注释转写进 fx 的 Go 用例
//     （shape_test.go / stroke_test.go / vector_test.go / blend_test.go / compose_test.go）；
//   - 这里只加三类东西：文档坐标的落位、选区约束的乘法、参数取值域的报告。
//
// 三条口径写死在这里，改动任何一条都要回到 fx 的源注释核对：
//   - 颜色一律 0..1 的直通 RGBA 浮点（fx 的数值底座）；0..255 的换算只住在工具层，做一次；
//   - 不透明度由 BlendParams.Opacity 施加（混合模式要吃它），选区覆盖率乘在源 alpha 上
//     （源里选区就是折进图层 alpha 的，见 BucketFillRegion 的 region×opacity×sel）；
//   - 画完不自动夹 0..1：Linear Light 一类会越界，收尾由 ToNRGBA 的量化那一步统一处理。
package imgproc

import (
	"fmt"
	"image"
	"math"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc/fx"
	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// 绘图指令的 kinds。每一个都必须在 fx 里有真的实现，否则就不许出现在这张表里。
const (
	// DrawRect 矩形。源:fx.RectPath。
	DrawRect = "rect"
	// DrawRoundedRect 圆角矩形（四角各一枚半径）。源:fx.RoundedRectPath。
	DrawRoundedRect = "rounded_rect"
	// DrawEllipse 椭圆/正圆。源:fx.EllipsePath。
	DrawEllipse = "ellipse"
	// DrawPolygon 多边形（任意顶点列，闭合）。源:fx.PolygonPath。
	DrawPolygon = "polygon"
	// DrawStar 正多角星。源:fx.PolygonPath 的 starRatio 一支。
	DrawStar = "star"
	// DrawLine 线段（带宽度，走的是填充而不是描边：源里直线工具就是这个形状）。
	DrawLine = "line"
	// DrawBucket 油漆桶：先在当前像素上泛洪，再把颜料填进那块区域。源:fx.BucketFill。
	DrawBucket = "bucket"
	// DrawImage 把另一张位图按偏移与混合模式压进画布。源:fx.BlendInto 的逐像素通道。
	DrawImage = "image"
)

// 颜料 kinds。solid 之外全部走 fx.GradientPaint 那五型渐变。
const (
	// PaintSolidName 实色。
	PaintSolidName = "solid"
	// PaintNoneName 不填/不描（画不出东西，也不报错）。
	PaintNoneName = "none"
	// PaintLinearName 线性渐变。
	PaintLinearName = "linear"
	// PaintRadialName 径向渐变。
	PaintRadialName = "radial"
	// PaintAngleName 角度（锥形）渐变。
	PaintAngleName = "angle"
	// PaintReflectedName 对称渐变（线性的一半跨度来回）。
	PaintReflectedName = "reflected"
	// PaintDiamondName 菱形渐变。
	PaintDiamondName = "diamond"
)

// PaintStop 渐变的一枚色标：位置 0..1 + 直通 RGBA（0..1）。
type PaintStop struct {
	At    float32
	Color [4]float32
}

// PaintOpacityStop 渐变的一枚不透明度标。
type PaintOpacityStop struct {
	At      float32
	Opacity float32
}

// PaintSpec 一份颜料：实色，或者五型渐变之一。
//
// 渐变的十个参数一个都没省（fx.GradientSpec 的字段全在这里有对应入口），
// 因为源里那句「故意不写 ..default」是承重的：漏一个字段就是渲染没照顾到它，
// 而那种缺失在画面上只是「渐变看着不对」，抓不到报错。
type PaintSpec struct {
	// Kind 取值见上面 PaintXxxName 那组常量；空串按 solid。
	Kind string
	// Color solid 的颜色；渐变里没有色标时用它当唯一一色。
	Color [4]float32

	// Angle 渐变轴角度（度，y 向下因此正值视觉顺时针）。
	Angle float32
	// Scale 跨度倍率，取值域 (0, +∞)；留 0 按「没填」折成 1.0（见 gradientSpec）。
	Scale float32
	// Reverse 取样后把 t 取反。
	Reverse bool
	// Dither 抖动打断 8 位带状分层。
	Dither bool
	// Align 「与图层对齐」：真用形状自己的包盒当渐变帧，假用整幅画布当帧。
	// 默认真（源:effects::yes）——所以这里用反转开关 IgnoreAlign：假=不逐格对齐。
	Align *bool
	// Offset 中心偏移，单位是帧宽/高的比例。
	Offset [2]float32
	// Stops 色标，可以乱序（fx 编译时按位置排）。
	Stops []PaintStop
	// OpacityStops 不透明度标；为空表示用每枚色标自带的 alpha。
	OpacityStops []PaintOpacityStop
	// Midpoints 每段的中点，长度不必与 Stops 匹配（越界即 0.5，与源同）。
	Midpoints []float32
}

// StrokeSpec 一条描边：颜料 + 几何。宽度<=0 或非有限值都不画（fx.StrokeStyle.Validate 那条）。
type StrokeSpec struct {
	Paint PaintSpec
	Width float64
	// Cap/Join/Align 用可读名：butt|round|square、miter|round|bevel、center|inside|outside。
	Cap        string
	Join       string
	Align      string
	MiterLimit float64
	// Dashes 虚线图案 on,off,on,off…（像素）；空＝实线。
	Dashes     []float64
	DashOffset float64
	// Opacity 整条笔画的不透明度 0..1，乘在源 alpha 上（源:s.opacity.clamp(0,1)，夹它的在这里）。
	Opacity float32
}

// DrawOp 一条绘图指令。Kind 决定读哪些字段；多余的字段忽略并留一条告警。
//
// 未填的旋钮都取「源里的默认」：不透明度 1、混合模式 normal、描边宽 1 居中实线。
type DrawOp struct {
	Kind string

	// 几何：rect/rounded_rect/ellipse 用 X/Y/W/H（polygon/star 用 Points 或 X/Y/W/H+Sides），
	// line 用 X1/Y1/X2/Y2+Weight。
	X, Y, W, H float64
	Radii      [4]float64
	Points     [][2]float64
	Sides      uint32
	StarRatio  float64
	X1, Y1     float64
	X2, Y2     float64
	Weight     float64

	// Fill/Stroke 两份颜料；nil＝不填/不描。
	Fill   *PaintSpec
	Stroke *StrokeSpec

	// BlendMode 混合模式的可读名（normal/multiply/…），空＝normal。
	BlendMode string
	// Opacity 整条指令的不透明度 0..1；<=0 视为 1（模型常把它留空）。
	Opacity float32

	// 泛洪用：Seed 起点、Tolerance 容差（按 8 位格计价）、Contiguous 是否只连、
	// AntiAlias 抗锯齿。
	Seed       [2]int32
	Tolerance  float32
	Contiguous bool
	AntiAlias  bool
	// Color 泛洪的颜料（0..1 直通 RGBA）；泛洪只吃实色，图案取样未移植。
	Color [4]float32
	// LockTransparency 锁透明像素：泛洪不往 alpha=0 的格子上写（源里图层面板那把小锁）。
	// 只有 DrawBucket 读它——形状与叠图本来就是往透明处落色，锁了就没法画。
	LockTransparency bool

	// 叠图用：Layer 是已经解好的位图（文件读取归调用方，本层不碰盘），
	// Offset 是它在画布里的左上角文档坐标，Mask 是它的灰度遮码（覆盖率乘进 alpha）。
	Layer  image.Image
	Offset [2]int32
	Mask   image.Image
}

// DrawRequest 一次绘制的全部输入。
type DrawRequest struct {
	// CanvasW/CanvasH 新建画布的尺寸；Src 为 nil 时两者必须都大于 0。
	CanvasW, CanvasH int
	// Background 新建画布的底色（0..1 直通 RGBA）；全 0 就是全透明。
	Background [4]float32
	// Src 已有位图（工具层解码后的那张）；nil 表示新建画布。
	Src image.Image

	// Selections 一组选区，按顺序合并；每条的 Mode 空＝replace。
	//
	// 掩码只按**进入时的画布**算一次（魔棒与色彩范围取的是那张像点），不随指令推进而变：
	// 这与 Photoshop 的选区一致——选区是你按下鼠标那一刻定下的，之后画多少笔都不重新取样。
	// 想按画完的结果再选，就分两次调用。
	Selections []SelSpec
	// Modify 形变半径，施加在合并之后的整块选区上。
	Modify ModifySpec

	// Ops 绘制指令，按数组顺序落地（后画的压在前画的上面）。
	Ops []DrawOp
}

// SkippedDraw 一条没落地的指令：序号、Kind 与原因。
//
// 「为什么没画」必须逐条点名，否则回执上一句「画了 3 笔」而实际画了 2 笔，
// 模型就会照着假数继续往下走。
type SkippedDraw struct {
	Index  int
	Kind   string
	Reason string
}

// DrawReceipt 这次绘制的账面。
type DrawReceipt struct {
	Width, Height int
	// Applied 落地的指令条数（泛洪没找到区域不算落地）。
	Applied int
	// Skipped 逐条没落地的原因。
	Skipped []SkippedDraw
	// SelectedPixels 选区非零格数；没给选区时为画布总格数（源里「没有选区」＝整幅可画）。
	SelectedPixels int
	// Bounds 选区外接框 [x0,y0,x1,y1]；无选区时是整幅。
	Bounds [4]int32
}

// BlendModeNames 可选混合模式的可读名，按 Photoshop 菜单顺序（fx.LayerModes）。
//
// 唯一出处：工具描述与报错文案都从这一条取，不在那两侧手抄清单——
// 抄一次就多一次「描述里有、实现里认不出」的机会。
func BlendModeNames() []string {
	modes := fx.LayerModes()
	out := make([]string, 0, len(modes))
	for _, m := range modes {
		out = append(out, m.Name())
	}
	return out
}

// Draw 按 req 指令画出一张新位图。
//
// 返回值：8 位的位图（走 fx.Surface.ToNRGBA 那一条量化，与本族 8 位格的唯一出处同式）、
// 账面、告警与错误。Src 为 nil 时按 CanvasW/CanvasH+Background 新建画布。
// 输入位图无论原来几位，输出都是 8 位——那条降级由调用方按 Meta.BitDepth 报，
// 本层拿不到「来源是几位」这个事实，硬报就会编造。
func Draw(req DrawRequest) (*spi.Bitmap, *DrawReceipt, []string, error) {
	w, h := req.CanvasW, req.CanvasH
	var warnings []string
	var canvas *fx.Surface
	if req.Src != nil {
		r := req.Src.Bounds()
		w, h = r.Dx(), r.Dy()
		canvas = fx.FromImage(req.Src)
		if r.Min.X != 0 || r.Min.Y != 0 {
			warnings = append(warnings, fmt.Sprintf(
				"输入位图的起点是 (%d,%d)，本层按左上角对齐取用：文档坐标里的 (0,0) 就是它左上角那一格", r.Min.X, r.Min.Y))
		}
	} else {
		if w <= 0 || h <= 0 {
			return nil, nil, nil, fmt.Errorf("新建画布需要正的宽高，拿到 %dx%d", w, h)
		}
		canvas = fx.New(w, h)
		fillBackground(canvas, req.Background)
	}
	px := surfacePixels(canvas, w, h)
	// 「一条选区都没给」在绘制这一侧等于「整幅都能画」，不等于「全 0 掩码」：
	// fx.Selection 的 nil 接收者按源就是回 1.0（paint.rs:199 的 map_or(1.0, …)）。
	// 若在这里建一张空掩码，每一条形状都会被乘成透明——画了、回执说成功了、磁盘上是空的。
	// 掩码那一侧（image_mask）要的恰好相反：没给选区就是全黑一张，所以那一条路仍走 BuildSelection。
	var sel *fx.Selection
	var st *SelectionStats
	if len(req.Selections) > 0 || req.Modify != (ModifySpec{}) {
		built, stats, selWarns, err := BuildSelection(px, w, h, req.Selections, req.Modify)
		if err != nil {
			return nil, nil, warnings, err
		}
		sel, st, warnings = built, stats, append(warnings, selWarns...)
		if st.Empty {
			warnings = append(warnings, "选区形变/合并之后是空的：这一批形状指令不会在画布上留下任何像素")
		}
	} else {
		st = &SelectionStats{
			Bounds: [4]int32{0, 0, int32(w), int32(h)},
			// 没有选区＝整幅可选，所以「等效选中像素数」按满幅报（CoverageSum 是浮点求和，
			// 与真有一张全 1 掩码时算出的数逐位相同：1.0 连加 w*h 次）。
			SelectedPixels: w * h, CoverageSum: float64(w * h), FullPixels: w * h,
		}
	}

	rec := &DrawReceipt{Width: w, Height: h, SelectedPixels: st.SelectedPixels, Bounds: st.Bounds}
	scratch := fx.New(w, h) // 每条指令复用的同尺寸临时层：BlendInto 要求两张位图同尺寸同原点。
	for i, op := range req.Ops {
		done, warn, err := applyOp(canvas, scratch, sel, w, h, op)
		if err != nil {
			return nil, nil, warnings, fmt.Errorf("第 %d 条指令（%s）：%w", i+1, op.Kind, err)
		}
		warnings = append(warnings, warn...)
		if done {
			rec.Applied++
		} else {
			// 没落地必须有原因：reason 已经在那句 warn 里写全，这里只把它记进账面。
			reason := "没有落进画布"
			if len(warn) > 0 {
				reason = warn[len(warn)-1]
			}
			rec.Skipped = append(rec.Skipped, SkippedDraw{Index: i + 1, Kind: op.Kind, Reason: reason})
		}
	}
	out := canvas.ToNRGBA()
	return &spi.Bitmap{Image: out}, rec, warnings, nil
}

// fillBackground 新建画布的底色：逐格写入，alpha 也带上（全 0 就是全透明）。
func fillBackground(s *fx.Surface, c [4]float32) {
	for i := 0; i < s.Width*s.Height; i++ {
		p := i * fx.ChanNum
		s.Pix[p], s.Pix[p+1], s.Pix[p+2], s.Pix[p+3] = c[0], c[1], c[2], c[3]
	}
}

// surfacePixels 位图 → [][4]float32（选区族与泛洪的取样口径）。
//
// 复制而不是就地重排：fx 那几支收的是 [][4]float32，把 Surface.Pix 的原序理解成
// 四通道一组是同一件事，但返回切片会被调用方拿去改到画布上。
func surfacePixels(s *fx.Surface, w, h int) [][4]float32 {
	out := make([][4]float32, w*h)
	for i := range out {
		p := i * fx.ChanNum
		out[i] = [4]float32{s.Pix[p], s.Pix[p+1], s.Pix[p+2], s.Pix[p+3]}
	}
	return out
}

// Pixels 位图 → 行主序 [][4]float32，供工具层把像点递给选区门面（BuildSelection）。
//
// 换算只有一条路：fx.FromImage 的 v/255（8 位源）或 /65535（高位源），与 Draw 内部取样
// 用的是同一支函数。工具层自己按 At() 拼数组会多出一份「谁记得乘 255」的分叉，
// 而选区容差与色彩范围那几支都是按 8 位格计价的，乘错一次就是整块选区不对。
//
// 起点按左上角对齐：子图（Bounds().Min 不为零）取的是它的像点块，文档坐标里的 (0,0)
// 就是它左上角那一格——与 Draw 那条口径同一条，Draw 会为此留一条告警，这里不会。
func Pixels(img image.Image) [][4]float32 {
	s := fx.FromImage(img)
	return surfacePixels(s, s.Width, s.Height)
}

// applyOp 落地一条指令，回「有没有画上去」与逐条告警。
//
// 三条通道：
//   - 形状类：路径覆盖率（含描边）× 选区 → 一条临时层 → BlendInto（混合模式与不透明度在那一步施加）；
//   - 泛洪：直接画在画布上，选区与锁透明由 fx.BucketFill 自己吃；
//   - 叠图：按偏移把外部位图（可带灰度遮码）拷进临时层 → BlendInto。
//
// scratch 是每条指令复用的整幅临时层，进每一条都要先整张清零：
// BlendInto 逐格遍历整幅，残留的上一笔会在这一笔里再合成一次。
func applyOp(canvas, scratch *fx.Surface, sel *fx.Selection, w, h int, op DrawOp) (bool, []string, error) {
	var warns []string
	switch op.Kind {
	case DrawBucket:
		ok := fx.BucketFill(canvas, fx.NewRect(0, 0, int32(w), int32(h)), op.Seed,
			op.Tolerance, op.Contiguous, op.AntiAlias, op.Color, opOpacity(op), sel, op.LockTransparency)
		if !ok {
			return false, []string{fmt.Sprintf(
				"泛洪没落地：种子 (%d,%d) 在画布外，或者那一块的区域退化（容差 %.4g）", op.Seed[0], op.Seed[1], op.Tolerance)}, nil
		}
		return true, warns, nil
	case DrawImage:
		if op.Layer == nil {
			return false, []string{"叠图没落地：没给 layer"}, nil
		}
		placed, err := placeLayer(scratch, op.Layer, op.Mask, op.Offset)
		if err != nil {
			return false, nil, err
		}
		if placed == 0 {
			return false, []string{fmt.Sprintf(
				"叠图没落地：偏移 (%d,%d) 把 %d×%d 的图层整个推到了 %dx%d 画布之外",
				op.Offset[0], op.Offset[1], op.Layer.Bounds().Dx(), op.Layer.Bounds().Dy(), w, h)}, nil
		}
		params, err := blendParams(op, 0, 0)
		if err != nil {
			return false, nil, err
		}
		fx.BlendInto(canvas, scratch, params)
		return true, warns, nil
	case DrawRect, DrawRoundedRect, DrawEllipse, DrawPolygon, DrawStar, DrawLine:
	default:
		return false, nil, fmt.Errorf("认不出的指令种类 %q（可用的：%s）", op.Kind, drawKindList)
	}
	params, err := blendParams(op, 0, 0)
	if err != nil {
		return false, nil, err
	}
	path, err := buildPath(op)
	if err != nil {
		return false, nil, err
	}
	if path.IsEmpty() {
		return false, []string{"形状没落地：退化成空路径（尺寸/顶点不足以构成形状）"}, nil
	}
	if op.Kind == DrawLine && op.Stroke != nil {
		warns = append(warns, "line 的宽度只读 weight 字段，stroke 整条忽略（直线在源里就是填充成扁条的路径，再描一遍等于画两层）")
	}
	if op.Kind != DrawLine && op.Stroke != nil && op.Stroke.Width <= 0 {
		warns = append(warns, fmt.Sprintf("描边宽度 %.4g 不合法（必须>0），这一条只画了填充", op.Stroke.Width))
	}
	rect, self := opRect(path, op, w, h)
	if rect.IsEmpty() {
		if self.IsEmpty() {
			return false, []string{fmt.Sprintf(
				"形状没落地：它的外接框 (%d,%d)-(%d,%d) 宽或高为 0，一格都占不到", self.X0, self.Y0, self.X1, self.Y1)}, nil
		}
		return false, []string{fmt.Sprintf(
			"形状没落地：它的外接框 (%d,%d)-(%d,%d) 与 %dx%d 的画布不相交", self.X0, self.Y0, self.X1, self.Y1, w, h)}, nil
	}
	rgba, err := fillShapeRGBA(path, op, rect, fx.NewRect(0, 0, int32(w), int32(h)))
	if err != nil {
		return false, nil, err
	}
	if rgba == nil {
		return false, []string{"形状没落地：填充与描边都没给可画的颜料"}, nil
	}
	// 选区折进源 alpha：与 BucketFillRegion 那条 region×opacity×sel 同一结构
	// （这里的 opacity 由 BlendParams 施加，所以乘法顺序是 alpha×sel，再交给合成）。
	ri := int(rect.Width())
	for k := 0; k < ri*int(rect.Height()); k++ {
		x := int(rect.X0) + k%ri
		y := int(rect.Y0) + k/ri
		rgba[k][3] *= sel.At(int32(x), int32(y))
	}
	clearSurface(scratch)
	for k, c := range rgba {
		x := int(rect.X0) + k%ri
		y := int(rect.Y0) + k/ri
		p := (y*w + x) * fx.ChanNum
		scratch.Pix[p], scratch.Pix[p+1], scratch.Pix[p+2], scratch.Pix[p+3] = c[0], c[1], c[2], c[3]
	}
	fx.BlendInto(canvas, scratch, params)
	return true, warns, nil
}

// buildPath 按 kind 把指令的几何折成 fx 的路径。
//
// 坐标闸门在这里，不在 fx：这一层收的是 JSON 递出来的浮点，NaN/±无穷进扫描线填充
// 会得到「面积取决于比较顺序」的垃圾，而不是一个可解释的错误。
// 源里同一条校验住在 crates/doc/src/vector.rs 的形状层（±1,000,000），本包沿用同一条上限。
func buildPath(op DrawOp) (fx.Path, error) {
	switch op.Kind {
	case DrawRect:
		if err := checkDrawCoords("rect", op.X, op.Y, op.W, op.H); err != nil {
			return fx.Path{}, err
		}
		return fx.RectPath(op.X, op.Y, op.W, op.H), nil
	case DrawRoundedRect:
		if err := checkDrawCoords("rounded_rect", op.X, op.Y, op.W, op.H); err != nil {
			return fx.Path{}, err
		}
		for i, r := range op.Radii {
			if math.IsNaN(r) || math.IsInf(r, 0) {
				return fx.Path{}, fmt.Errorf("圆角半径（第 %d 角）不是有限值", i+1)
			}
		}
		// 半径超限不在这里报错：fx.ClampRadii 按 CSS 那套整组等比缩小，源就是这个行为。
		return fx.RoundedRectPath(op.X, op.Y, op.W, op.H, op.Radii), nil
	case DrawEllipse:
		if err := checkDrawCoords("ellipse", op.X, op.Y, op.W, op.H); err != nil {
			return fx.Path{}, err
		}
		return fx.EllipsePath(op.X, op.Y, op.W, op.H), nil
	case DrawPolygon:
		if len(op.Points) >= 3 {
			pts := make([]fx.Point, len(op.Points))
			for i, p := range op.Points {
				if err := checkDrawCoords("polygon 顶点", p[0], p[1]); err != nil {
					return fx.Path{}, err
				}
				pts[i] = fx.NewPoint(p[0], p[1])
			}
			return fx.NewPath([]fx.Subpath{fx.PolygonSubpath(pts)}), nil
		}
		if op.Sides == 0 {
			return fx.Path{}, fmt.Errorf("polygon 要么给 3 个以上顶点，要么给 sides 与外接框（x/y/w/h）")
		}
		if err := checkDrawCoords("polygon 外接框", op.X, op.Y, op.W, op.H); err != nil {
			return fx.Path{}, err
		}
		// 正多边形走 fx.PolygonPath：starRatio 传 1.0 即普通多边形（源里 ≥1 与 ≤0 都退化它）。
		return fx.PolygonPath(op.X, op.Y, op.W, op.H, op.Sides, 1.0), nil
	case DrawStar:
		if len(op.Points) > 0 {
			return fx.Path{}, fmt.Errorf("star 只吃参数化输入（sides + x/y/w/h + star_ratio），不接受顶点表")
		}
		if err := checkDrawCoords("star 外接框", op.X, op.Y, op.W, op.H); err != nil {
			return fx.Path{}, err
		}
		if math.IsNaN(op.StarRatio) || math.IsInf(op.StarRatio, 0) {
			return fx.Path{}, fmt.Errorf("star_ratio 不是有限值")
		}
		return fx.PolygonPath(op.X, op.Y, op.W, op.H, op.Sides, op.StarRatio), nil
	case DrawLine:
		if err := checkDrawCoords("line", op.X1, op.Y1, op.X2, op.Y2, op.Weight); err != nil {
			return fx.Path{}, err
		}
		// 直线是「填充成扁条」的路径（源:shapes.rs:112-119），宽度就是 weight，不再描第二遍。
		return fx.LinePath(op.X1, op.Y1, op.X2, op.Y2, op.Weight), nil
	default:
		return fx.Path{}, fmt.Errorf("认不出的指令种类 %q（可用的：%s）", op.Kind, drawKindList)
	}
}

// checkDrawCoords 一条几何参数的有限性与量程闸（±1,000,000 文档像素，与 fx.MaxShapeCoord 同一条）。
func checkDrawCoords(label string, vals ...float64) error {
	for i, v := range vals {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%s 的第 %d 个数值不是有限值", label, i+1)
		}
		if v < -fx.MaxShapeCoord || v > fx.MaxShapeCoord {
			return fmt.Errorf("%s 的第 %d 个数值 %.6g 超出 ±%g 文档像素", label, i+1, v, fx.MaxShapeCoord)
		}
	}
	return nil
}

// opRect 一条形状指令要渲染的矩形：路径控制包盒按描边外扩，再与画布求交。
//
// 外扩是「足够大」而不是「恰好」：居中描边伸出轮廓 width/2，圆头/方头的开放端
// 再伸出 width/2，所以最坏情形是 width；宁可多算一圈透明格，也不要裁掉笔画的一半。
//
// 第二个返回值是求交**之前**的那一圈（形状自己在外接框坐标系里的位置）：
// Intersect 对不相交与退化都回零矩形，只拿交集去写告警会把「0×0 的矩形」报成
// 「在 (0,0) 附近、与画布不相交」，把一个画不出来的形状指到画布的另一头去。
func opRect(path fx.Path, op DrawOp, w, h int) (clipped, self fx.Rect) {
	x0, y0, x1, y1, ok := path.ControlBounds()
	if !ok {
		return fx.Rect{}, fx.Rect{}
	}
	pad := 0.0
	if op.Stroke != nil && op.Stroke.Width > 0 && op.Kind != DrawLine {
		pad = op.Stroke.Width
	}
	self = fx.NewRect(i32Floor(x0-pad), i32Floor(y0-pad), i32Ceil(x1+pad), i32Ceil(y1+pad))
	return fx.NewRect(0, 0, int32(w), int32(h)).Intersect(self), self
}

// fillShapeRGBA 出 rect 每像素的直通 RGBA（先填后描，描色压在填色上）。
//
// 两条出口都在 fx：填充用 fx.FillRGBA（源 render_rgba 的填充分支），
// 描边用 fx.StrokeAlignedCoverage + fx.RenderShapeRGBA（内/外描边是「双倍宽居中笔画被填充裁」，
// 不是另一套偏移算法）。渐变颜料走 fx.GradientPaintForPath，它的帧按 spec.Align 取形状包盒或画布。
//
// 回 (nil, nil) 表示「这一条既没填也没描，什么都画不出」；参数本身不对（认不出的颜料种类、
// 渐变没色标、描边几何非法）回 error，不当成「画了个空」。
func fillShapeRGBA(path fx.Path, op DrawOp, rect, canvas fx.Rect) ([][4]float32, error) {
	fillPaint, hasFill, err := paintOf(op.Fill, &path, canvas)
	if err != nil {
		return nil, err
	}
	// line 的 stroke 在上面那条告警里已经宣布忽略，这里也不再读它。
	strokePS := op.Stroke
	if strokePS != nil && (op.Kind == DrawLine || strokePS.Width <= 0) {
		strokePS = nil
	}
	var fillRGBA [][4]float32
	if hasFill {
		fillRGBA = fx.FillRGBA(&path, fillPaint, rect)
	}
	if strokePS == nil {
		if hasFill {
			return fillRGBA, nil
		}
		return nil, nil
	}
	strokePaint, hasStroke, err := paintOf(&strokePS.Paint, &path, canvas)
	if err != nil {
		return nil, err
	}
	if !hasStroke {
		if hasFill {
			return fillRGBA, nil
		}
		return nil, nil
	}
	style, align, err := strokeStyleOf(strokePS)
	if err != nil {
		return nil, err
	}
	cov := fx.StrokeAlignedCoverage(&path, &style, align, rect)
	out := fillRGBA
	if out == nil {
		out = make([][4]float32, len(cov))
	}
	return fx.RenderShapeRGBA(out, strokePaint, cov, strokeOpacity(strokePS.Opacity), rect), nil
}

// paintOf 颜料 → fx.Paint。回 (颜料, 画得出东西吗, 错误)。
//
// 三条口径：
//   - Kind 空串按 solid（源里 Fill 的默认就是实色）；
//   - "none" 画不出东西但不报错（源:Paint::None，「就描一条边、不填」是合法请求）；
//   - 渐变没色标回错误而不是全透明：fx.sampleColor 对空色标出 [0,0,0,0]，
//     静默照办的话模型收到的是「画成功了但什么都没画」，那正是这一族最贵的错。
//
// path/canvas 只在渐变那一支用到：渐变帧按 Align 取形状控制包盒或整幅画布（源:lib.rs:471-479）。
func paintOf(ps *PaintSpec, path *fx.Path, canvas fx.Rect) (fx.Paint, bool, error) {
	if ps == nil {
		return fx.NoPaint(), false, nil
	}
	switch ps.Kind {
	case "", PaintSolidName:
		return fx.SolidPaint(ps.Color), true, nil
	case PaintNoneName:
		return fx.NoPaint(), false, nil
	case PaintLinearName, PaintRadialName, PaintAngleName, PaintReflectedName, PaintDiamondName:
		if len(ps.Stops) == 0 {
			return fx.NoPaint(), false, fmt.Errorf("渐变颜料（%s）没给色标：色标至少 1 枚，位置与颜色都要给", ps.Kind)
		}
		style, err := gradientStyleOf(ps.Kind)
		if err != nil {
			return fx.NoPaint(), false, err
		}
		return fx.GradientPaintForPath(gradientSpec(ps, style), path, canvas), true, nil
	default:
		return fx.NoPaint(), false, fmt.Errorf("认不出的颜料种类 %q（可用的：%s）", ps.Kind, paintKindList)
	}
}

// paintKindList 报错文案里的颜料 kinds，与上面那组常量同源。
const paintKindList = "solid / none / linear / radial / angle / reflected / diamond"

// gradientStyleOf 可读名 → fx.GradientStyle。五型与 fx 的常量一一对应，
// 新增一型必须在这里也加一条，否则工具层能递出这个名字而门面认不出。
func gradientStyleOf(name string) (fx.GradientStyle, error) {
	switch name {
	case PaintLinearName:
		return fx.GradLinear, nil
	case PaintRadialName:
		return fx.GradRadial, nil
	case PaintAngleName:
		return fx.GradAngle, nil
	case PaintReflectedName:
		return fx.GradReflected, nil
	case PaintDiamondName:
		return fx.GradDiamond, nil
	default:
		return fx.GradLinear, fmt.Errorf("认不出的渐变类型 %q（可用的：%s）", name, paintKindList)
	}
}

// gradientSpec 把门面的 PaintSpec 折成 fx.GradientSpec（十个字段全递，一个都不留默认）。
//
// Align 用 *bool：nil 表示「模型没写这个旋钮」，此时取源里的默认 effects::yes＝真。
// 写成 bool 零值就变成「默认不对齐」，渐变帧会从形状包盒变成整幅画布——
// 画面只是「渐变看着不对」，抓不到报错，所以这一条必须显式。
//
// Scale 留 0 折成 1.0：源里 scale 是必填参数（crates/doc/src/lib.rs:347），而 fx 按
// lib.rs:380 的 `scale.max(1e-3)` 把 0 当成「跨度千分之一」——渐变塌成中心一个点，
// 指令照样「成功落地」。JSON 里省略这一栏与写 0 在 Go 侧同为零值，两者都只能按没填办。
func gradientSpec(ps *PaintSpec, style fx.GradientStyle) fx.GradientSpec {
	align := true
	if ps.Align != nil {
		align = *ps.Align
	}
	scale := ps.Scale
	if scale == 0 {
		scale = 1.0
	}
	stops := make([]fx.ColorStop, len(ps.Stops))
	for i, s := range ps.Stops {
		stops[i] = fx.ColorStop{Loc: s.At, RGBA: s.Color}
	}
	opacity := make([]fx.OpacityStop, len(ps.OpacityStops))
	for i, o := range ps.OpacityStops {
		opacity[i] = fx.OpacityStop{Loc: o.At, Opacity: o.Opacity}
	}
	return fx.GradientSpec{
		Stops: stops, Angle: ps.Angle, Scale: scale, Style: style, Reverse: ps.Reverse,
		OpacityStops: opacity, Midpoints: ps.Midpoints, Offset: ps.Offset, Dither: ps.Dither, Align: align,
	}
}

// strokeStyleOf 描边参数 → fx.StrokeStyle + 落位。
//
// MiterLimit 留 0 时取源里的默认 4.0（Go 没有 Rust 的 #[serde(default)]，
// 零值直接递给 Validate 会被「必须 ≥1」判错，而模型根本不知道 0 是「没填」）。
// Cap/Join/Align 认不出的名字回错误：静默退化成 butt/miter/center 会画出一条
// 「看着像但端头不对」的笔画，那比失败难发现。
func strokeStyleOf(s *StrokeSpec) (fx.StrokeStyle, fx.StrokeAlign, error) {
	cap, err := parseLineCap(s.Cap)
	if err != nil {
		return fx.StrokeStyle{}, fx.AlignCenter, err
	}
	join, err := parseLineJoin(s.Join)
	if err != nil {
		return fx.StrokeStyle{}, fx.AlignCenter, err
	}
	align, err := parseStrokeAlign(s.Align)
	if err != nil {
		return fx.StrokeStyle{}, fx.AlignCenter, err
	}
	miter := s.MiterLimit
	if miter == 0 {
		miter = 4.0
	}
	style := fx.StrokeStyle{
		Width: s.Width, Cap: cap, Join: join, MiterLimit: miter,
		Dashes: s.Dashes, DashOffset: s.DashOffset,
	}
	if err := style.Validate(); err != nil {
		return fx.StrokeStyle{}, fx.AlignCenter, err
	}
	return style, align, nil
}

// strokeOpacity 整条笔画的不透明度：源里是 s.opacity.clamp(0,1)，夹它的在这一层；
// 留空（<=0）按源里的默认 1.0。
func strokeOpacity(v float32) float32 {
	if v <= 0 {
		return 1.0
	}
	if v > 1 {
		return 1.0
	}
	return v
}

// parseLineCap 端帽名 → fx.LineCap；空串取源默认 butt。
func parseLineCap(name string) (fx.LineCap, error) {
	switch name {
	case "", "butt":
		return fx.CapButt, nil
	case "round":
		return fx.CapRound, nil
	case "square":
		return fx.CapSquare, nil
	default:
		return fx.CapButt, fmt.Errorf("认不出的端帽 %q（可用的：butt / round / square）", name)
	}
}

// parseLineJoin 折角名 → fx.LineJoin；空串取源默认 miter。
func parseLineJoin(name string) (fx.LineJoin, error) {
	switch name {
	case "", "miter":
		return fx.JoinMiter, nil
	case "round":
		return fx.JoinRound, nil
	case "bevel":
		return fx.JoinBevel, nil
	default:
		return fx.JoinMiter, fmt.Errorf("认不出的折角连接 %q（可用的：miter / round / bevel）", name)
	}
}

// parseStrokeAlign 描边落位名 → fx.StrokeAlign；空串取源默认 center。
//
// 注意 fx 把 AlignCenter 排成零值就是为了让「忘记填」落在源的默认上，
// 但这里的空串仍然要显式列出来，别让人以为零值是唯一的默认入口。
func parseStrokeAlign(name string) (fx.StrokeAlign, error) {
	switch name {
	case "", "center":
		return fx.AlignCenter, nil
	case "inside":
		return fx.AlignInside, nil
	case "outside":
		return fx.AlignOutside, nil
	default:
		return fx.AlignCenter, fmt.Errorf("认不出的描边落位 %q（可用的：center / inside / outside）", name)
	}
}

// clearSurface 整张临时层归零（四通道全 0）。
//
// 每条指令都清整张而不是只清上一笔那块：BlendInto 逐格遍历整幅，
// 残留的上一笔会在这一笔里被再合成一次，于是「画了 3 笔」里含着一笔看不见的重复。
func clearSurface(s *fx.Surface) {
	for i := range s.Pix {
		s.Pix[i] = 0
	}
}

// placeLayer 把一张外部位图按文档偏移拷进临时层，返回真正落进画布的格数。
//
// 灰度遮码的取法是「红通道当覆盖率」：掩码 PNG 解出来 r=g=b=灰度值、alpha=1，
// 所以 FromImage 之后读红通道就是源里 sample_channel(x,y,0) 的那一步。
// 遮码的 alpha 不参与（掩码文件是灰度的，它的 alpha 是「掩码本身透明」这种无意义组合）。
//
// 尺寸不符回错误而不是截断：遮码比图层小一半时静默按图层左上角对齐取样，
// 得到的是「掩码右下那半被当成不透明」，画面上看不出问题。
func placeLayer(dst *fx.Surface, layer, mask image.Image, offset [2]int32) (int, error) {
	clearSurface(dst)
	src := fx.FromImage(layer)
	var m *fx.Surface
	if mask != nil {
		m = fx.FromImage(mask)
		if m.Width != src.Width || m.Height != src.Height {
			return 0, fmt.Errorf("遮码尺寸 %dx%d 与图层 %dx%d 不一致", m.Width, m.Height, src.Width, src.Height)
		}
	}
	placed := 0
	for y := 0; y < src.Height; y++ {
		dy := int(offset[1]) + y
		if dy < 0 || dy >= dst.Height {
			continue
		}
		for x := 0; x < src.Width; x++ {
			dx := int(offset[0]) + x
			if dx < 0 || dx >= dst.Width {
				continue
			}
			sp := (y*src.Width + x) * fx.ChanNum
			dp := (dy*dst.Width + dx) * fx.ChanNum
			for c := 0; c < fx.ChanNum; c++ {
				dst.Pix[dp+c] = src.Pix[sp+c]
			}
			if m != nil {
				dst.Pix[dp+3] *= m.Pix[(y*m.Width+x)*fx.ChanNum]
			}
			if dst.Pix[dp+3] > 0 {
				placed++
			}
		}
	}
	return placed, nil
}

// drawKindList 报错文案里的可用清单，与上面那组常量同源。
const drawKindList = "rect / rounded_rect / ellipse / polygon / star / line / bucket / image"

// opOpacity 指令的不透明度：<=0 视为 1（模型留空时的源默认）。
func opOpacity(op DrawOp) float32 {
	if op.Opacity <= 0 {
		return 1.0
	}
	if op.Opacity > 1 {
		return 1.0
	}
	return op.Opacity
}

// blendParams 把指令的混合模式折成 fx.BlendParams。
//
// 这里回错误而不是退回 normal：模式名是整个指令的语义，静默降级成 normal
// 就是「画了但叠法不对」，那比失败更难发现。
// pass-through 单独点名拒绝——它不是像素模式而是图层栈的展开方式（fx.LayerModes 不含它），
// 所以 BlendModeNames() 报给模型的清单里根本没有这一条。
func blendParams(op DrawOp, originX, originY int) (fx.BlendParams, error) {
	name := op.BlendMode
	if name == "" {
		name = "normal"
	}
	m, ok := fx.ModeByName(name)
	if !ok {
		return fx.BlendParams{}, fmt.Errorf("认不出的混合模式 %q（可用的：%s）", op.BlendMode, strings.Join(BlendModeNames(), " / "))
	}
	if m == fx.ModePassThrough {
		return fx.BlendParams{}, fmt.Errorf("pass-through 不是像素混合模式（它是图层栈的展开方式），这一条指令请用 normal")
	}
	return fx.BlendParams{
		Mode: m, Opacity: opOpacity(op), Fill: 1.0, Gamma: 1.0,
		OriginX: originX, OriginY: originY,
	}, nil
}
