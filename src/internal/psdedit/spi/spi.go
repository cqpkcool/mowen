// Package spi 是 psdedit 的契约层：编辑档的接口、请求与报告结构体、哨兵错误。
//
// 为什么单独成一个包而不是塞进 impl：impl 的每一条实现都对着「一份 PSD 的字节」，
// 而这里定的是「要做什么编辑动作、做完要交代什么」。两者分开，改一条报告口径不必碰字节。
//
// 依赖方向恒为 spi ← impl ← psdedit，本包只允许标准库。
//
// 一个前提要说清：imgproc 的 spi.Codec.Encode 只吃一张平面位图，装不下 PSD
// （PSD 要的是整棵图层树）。所以编辑档不并进那条既有契约，另开 Editor。
package spi

import (
	"errors"
	"fmt"
)

// 哨兵错误。调用方一律用 errors.Is 判「这一档为什么做不了」，
// 绝不让实现自己造一句文案塞进 error 里。
var (
	// ErrUnsupportedMode 色彩模式不支持（写入只认 RGB/灰度；CMYK 与 Lab 不在本档）。
	ErrUnsupportedMode = errors.New("psdedit: 不支持的色彩模式")
	// ErrUnsupportedDepth 位深不支持（写入只认 8 与 16；32 位要浮点平面，不在本档）。
	ErrUnsupportedDepth = errors.New("psdedit: 不支持的位深")
	// ErrNothingToApply 一条编辑动作都没落地（全部被跳过，或请求里根本没有动作）。
	ErrNothingToApply = errors.New("psdedit: 没有可落地的编辑动作")
	// ErrLayerNotFound 按序号或名字找不到图层。
	ErrLayerNotFound = errors.New("psdedit: 找不到该图层")
	// ErrNotLayered 目标文件没有图层段（扁平图），改图层无从谈起。
	ErrNotLayered = errors.New("psdedit: 目标文件没有图层")
	// ErrTargetNotFound 目标文件不在盘上。
	ErrTargetNotFound = errors.New("psdedit: 目标文件不存在")
	// ErrSameAsSource 输出路径与输入路径相同：改写自己的源文件不是本档的语义。
	ErrSameAsSource = errors.New("psdedit: 输出路径与输入路径相同")
)

// UnsupportedMode 色彩模式不支持时的成文错误。
func UnsupportedMode(mode string) error {
	return fmt.Errorf("%w：%s（写入只认 RGB、灰度、CMYK）", ErrUnsupportedMode, mode)
}

// UnsupportedDepth 位深不支持时的成文错误。
func UnsupportedDepth(d int) error {
	return fmt.Errorf("%w：%d 位（写入只认 8 位与 16 位，32 位要浮点平面，不在本档）", ErrUnsupportedDepth, d)
}

// LayerNotFound 图层没找到时的成文错误。
func LayerNotFound(sel string) error {
	return fmt.Errorf("%w：%s", ErrLayerNotFound, sel)
}

// NotLayered 目标没有图层段时的成文错误。
func NotLayered() error {
	return fmt.Errorf("%w：这份文件只有一张合成图，没有图层段", ErrNotLayered)
}

// SameAsSource 输出与输入同路径时的成文错误。
func SameAsSource(p string) error {
	return fmt.Errorf("%w：%s（改写源文件请先另存到别处，确认无误再替换）", ErrSameAsSource, p)
}

// Kind 图层角色。与 imgproc/spi.LayerKind 同义，这里独立声明是为了让
// psdedit 不必依赖 imgproc——写入侧的数据来自别处（图层规格表、模型），不一定经过读侧。
type Kind int

const (
	// KindLayer 普通像素图层。
	KindLayer Kind = iota
	// KindGroupOpen 展开的图层组。
	KindGroupOpen
	// KindGroupClosed 折叠的图层组。
	KindGroupClosed
	// KindDivider 分组结束的界桩（Photoshop 自己不显示，但文件里必须有）。
	// 读侧认得出这一类才数得出图层清单；写侧生成组时也要补出这一条。
	KindDivider
)

// 混合模式的可读写法。与 fx.Mode 的名字表逐名对齐，但 fx 在 imgproc 包内，
// 这里用字符串传递，impl 侧再翻成算子。
const (
	ModeNormal       = "normal"
	ModePassThrough  = "pass-through"
	ModeMultiply     = "multiply"
	ModeScreen       = "screen"
	ModeOverlay      = "overlay"
	ModeDarken       = "darken"
	ModeLighten      = "lighten"
	ModeColorDodge   = "color dodge"
	ModeColorBurn    = "color burn"
	ModeHardLight    = "hard light"
	ModeSoftLight    = "soft light"
	ModeDifference   = "difference"
	ModeExclusion    = "exclusion"
	ModeHue          = "hue"
	ModeSaturation   = "saturation"
	ModeColor        = "color"
	ModeLuminosity   = "luminosity"
	ModeLinearBurn   = "linear burn"
	ModeLinearDodge  = "linear dodge"
	ModeVividLight   = "vivid light"
	ModeLinearLight  = "linear light"
	ModePinLight     = "pin light"
	ModeHardMix      = "hard mix"
	ModeDarkerColor  = "darker color"
	ModeLighterColor = "lighter color"
	ModeDissolve     = "dissolve"
	ModeSubtract     = "subtract"
	ModeDivide       = "divide"
)

// 新建档：一个图层的规格。
//
// 像素从哪来只有一种：路径 + 画布上的位置与尺寸。本档不做裁剪、不做缩放，
// 图层像素按 SourceImage 的原始尺寸摆放，超出画布的部分由写入侧按 PSD 约定
// 记成越界矩形（那是合法的，Photoshop 自己也这么存）。
type LayerSpec struct {
	// Name 图层名。中文等非 ASCII 名字走 luni 块，Pascal 旧名里落成 ?。
	Name string
	// SourceImage 像素来源（PNG/JPEG 等扁平图，也允许直接给一份 PSD 取它的合成图）。
	SourceImage string
	// X/Y 图层左上角在画布上的位置，可为负（部分出画）。
	X, Y int
	// Width/Height 为 0 时用 SourceImage 的原始尺寸。
	Width, Height int
	// Opacity 不透明度 0..255，0 时取 255。
	Opacity uint8
	// BlendMode 空串或 normal 时取 normal。
	BlendMode string
	// Visible 假时写隐藏标志位。
	Visible bool
	// Clipped 剪贴到下层。
	Clipped bool
	// MaskPath 用户遮罩来源；给空串表示不带遮罩。
	MaskPath string
	// Group 为空串表示这是一个普通图层；非空时该图层是一个分组，
	// 其后的图层按 GroupStack 归入它。
	Group string
	// Compression 该图层通道的压缩：0=Raw、1=RLE、2=Zip、3=Zip+预测。0 时取 RLE。
	Compression int
}

// CreateRequest 新建一份 PSD。
type CreateRequest struct {
	// Width/Height 画布尺寸，两边都必须 >= 1。
	Width, Height int
	// Layers 图层规格，顺序即从底到顶。
	Layers []LayerSpec
	// DPI 分辨率；0 时不写资源 1005。
	DPI float64
	// Version 1=PSD、2=PSB；0 时按尺寸自动选（任一边超过 30000 就上 PSB）。
	Version int
	// Depth 位深，0 或 8 时取 8。
	Depth int
	// Compression 通道压缩：0=Raw、1=RLE、2=Zip、3=Zip+预测。0 时按 RLE 写。
	Compression int
	// WhiteMatte 合成图里透明处是否压白底（Photoshop 的做法）。默认 true。
	WhiteMatte bool
}

// 一次编辑动作。改已有档时按顺序施加。
type OpKind string

const (
	// OpAddLayer 插入一个新图层（像素来自 SourceImage）。
	OpAddLayer OpKind = "add_layer"
	// OpRemoveLayer 删掉一个图层。
	OpRemoveLayer OpKind = "remove_layer"
	// OpSetName 改图层名。
	OpSetName OpKind = "set_name"
	// OpSetOpacity 改不透明度。
	OpSetOpacity OpKind = "set_opacity"
	// OpSetVisible 改可见性。
	OpSetVisible OpKind = "set_visible"
	// OpSetBlend 改混合模式。
	OpSetBlend OpKind = "set_blend"
	// OpReorder 把图层挪到另一个序号（按 psd_read 报的下层优先序）。
	OpReorder OpKind = "reorder"
)

// Op 一条编辑动作。
type Op struct {
	Kind OpKind
	// Target 图层序号（psd_read 报的那个 index）或图层名，两者至少给一个。
	Index int
	Name  string
	// Value 该动作的取值（含义随 Kind 变：不透明度/序号/布尔）。
	Value int
	// Text 该动作的字符串取值（图层名、混合模式名）。
	Text string
	// Layer 新增图层时的规格（Kind=OpAddLayer 时有效）。
	Layer LayerSpec
	// HasIndex 区分「显式给了序号 0」与「没给序号」：不加这枚标志，
	// 第 0 层就永远没法用序号指认（0 既是合法值也是零值）。
	HasIndex bool
}

// EditRequest 在一份已有 PSD 上施加若干编辑动作后另存。
type EditRequest struct {
	// Ops 编辑动作，按顺序施加。
	Ops []Op
	// Version 写回时的版本，0 时沿用输入文件的版本。
	Version int
	// Compression 写回时的通道压缩，-1 时沿用输入文件各通道自己的压缩方式。
	Compression int
	// RebuildComposite 是否重算合成图。图层像素或属性变了以后，
	// 文件里存的那张合成图就是旧的（photocraft 把它记成 has_real_merged_data=false）。
	// 置 true 时本档自己算；算不出真值时仍会写合成图，但报告里会点名退化了哪几项。
	RebuildComposite bool
}

// SaveOptions 落盘选项。
type SaveOptions struct {
	// Overwrite 输出已存在时是否覆盖。默认 false，避免一次手滑吃掉源文件。
	Overwrite bool
}

// Report 一次编辑的结果。工具层原样回出这份结构。
type Report struct {
	// Applied 落了地的动作，一条一句人话。
	Applied []string
	// Skipped 没落地的动作与原因。
	Skipped []SkippedOp
	// Warnings 这次做了什么降级 / 丢了什么。逐条点名，不写「部分功能不支持」这种空话。
	Warnings []string
	// Output 落盘路径（绝对）。
	Output string
	// Width/Height 写出的文档尺寸。
	Width, Height int
	// Depth/Version 写出的位深与版本（1=PSD、2=PSB）。
	Depth, Version int
	// LayerCount 写出的图层记录条数（含分组界桩）。
	LayerCount int
	// Size 落盘字节数。
	Size int64
}

// SkippedOp 一条被跳过的动作。
type SkippedOp struct {
	// Op 原动作。
	Op Op
	// Reason 为什么没落地，一句人话。
	Reason string
}

// Apply 记一条已落地的动作。实现类用它，调用方只读。
func (r *Report) Apply(format string, args ...any) {
	r.Applied = append(r.Applied, fmt.Sprintf(format, args...))
}

// Skip 记一条没落地的动作与原因。
func (r *Report) Skip(op Op, format string, args ...any) {
	r.Skipped = append(r.Skipped, SkippedOp{Op: op, Reason: fmt.Sprintf(format, args...)})
}

// Warn 记一条降级说明。
func (r *Report) Warn(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

// Editor 一档编辑能力。
//
// 拆成两个窄接口是为了注册表能按 (动作类别 × 容器格式) 分派，
// 也为了让「只新建不编辑」的实现不必白背一半方法。
type Creator interface {
	// Create 从若干扁平图新建一份分层 PSD。
	Create(req *CreateRequest) ([]byte, *Report, error)
}

type Editor interface {
	// Edit 读入 inAbs，施加 req.Ops，另存到 dstAbs。
	Edit(inAbs string, req *EditRequest, dstAbs string, o SaveOptions) (*Report, error)
}

// Engine 一档实现。两个动作类别各自属于一个窄接口，
// 聚合在这里只为注册表能一次挂上（与 wordproc 的 Engine 同一形状）。
type Engine interface {
	Creator
	Editor
	// Name 实现标识，进 Report。回退与分派必须记账。
	Name() string
	// Available 现在能不能用。纯 Go 实现恒真，留这一道是给将来那条外部兜底实现。
	Available() bool
}

// Format 容器格式。写入目前只认 PSD/PSB，但留出这一层是为了注册表能按扩展名分派，
// 也为了将来接 8BXT/PSB 大文件档时不用改调用方。
type Format string

const (
	FormatPSD Format = "psd"
	FormatPSB Format = "psb"
)

// FormatOfPath 从路径取容器格式。
func FormatOfPath(path string) Format {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '.' {
			switch lower(path[i+1:]) {
			case "psd":
				return FormatPSD
			case "psb":
				return FormatPSB
			}
			break
		}
		if path[i] == '/' || path[i] == '\\' {
			break
		}
	}
	return ""
}

func lower(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}
