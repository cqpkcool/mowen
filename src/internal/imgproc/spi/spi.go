// Package spi 图像处理层的契约：格式枚举、Codec 接口、分层文档模型与哨兵错误。
//
// 依赖方向恒为 spi ← impl ← imgproc，本包只允许 stdlib，
// 这样任何一条编解码实现都能被单独引用与单独测试，不会被注册表反向拖进装配图。
//
// 为什么接口里同时有 Codec 与 Layered 两档：扁平格式（png/jpeg/…）的产出就是一张位图，
// 而 PSD/PSB 天生带图层树——把「取第 3 层像素」塞进 Codec 会让六条扁平实现各写一份
// 永远返回 unsupported 的假方法。Layered 是一档可选能力，调用方用类型断言或
// Registry.Layered 取，取不到就是「这个格式没有图层」，不是一句错误。
package spi

import (
	"errors"
	"fmt"
	"image"
	"strings"
)

// Capability 一条实现能做的一类操作。按能力而不是按格式建注册表，
// 是因为同一格式在两档能力上彼此独立（webp 在本机只能解码、psd 只能读不能写）。
type Capability string

const (
	// CapDecode 字节 → 位图（PSD 族取的是文件里存好的合成图）。
	CapDecode Capability = "decode"
	// CapEncode 位图 → 字节。
	CapEncode Capability = "encode"
	// CapInspect 只读结构信息（尺寸、位深、DPI、ICC、图层清单），不产出像素。
	// 单独成一档的理由：读一份 2GB 的 PSB 只想问它几层、多大，解码全像素是另一种代价。
	CapInspect Capability = "inspect"
)

// Ext 图片扩展名（小写、不含点）。
type Ext string

// Format 本模块认识的栅格格式标识。一个 Codec 可以负责多档（PSD 实现同时管 psd 与 psb）。
type Format string

const (
	FormatPSD  Format = "psd"
	FormatPSB  Format = "psb"
	FormatPNG  Format = "png"
	FormatJPEG Format = "jpeg"
	FormatGIF  Format = "gif"
	FormatBMP  Format = "bmp"
	FormatTIFF Format = "tiff"
	FormatWebP Format = "webp"
)

// AllFormats 本模块的格式全集，顺序即面板与错误文案的展示顺序。
//
// 这张表是唯一的出处：注册表的 knownExt、工厂的笛卡尔积遍历都从它派生。
// 只加实现不往这里登记，注册表会在 Pick 处判「格式不支持」，而那条错误看着像用户传错了文件。
var AllFormats = []Format{FormatPSD, FormatPSB, FormatPNG, FormatJPEG, FormatGIF, FormatBMP, FormatTIFF, FormatWebP}

// 哨兵错误。调用方必须把它们翻成人话回给用户或模型，
// 而不是吐空串——空串会让上层以为「这张图没有内容」并继续往下编。
var (
	// ErrUnsupportedFormat 该格式整族不支持（例如 heic/avif：解码要 C 库，本模块刻意不挂）。
	ErrUnsupportedFormat = errors.New("imgproc: 不支持的图片格式")
	// ErrUnsupportedCap 该格式支持，但这一档能力不支持（psd 不能回写、webp 不能编码）。
	ErrUnsupportedCap = errors.New("imgproc: 该格式不支持此操作")
	// ErrCodecUnavailable 实现存在但本机跑不起来。
	ErrCodecUnavailable = errors.New("imgproc: 编解码引擎当前不可用")
	// ErrCorrupt 数据损坏、截断或不是所声称的格式。与「超限」分开：前者的解法是换文件，后者是调旋钮。
	ErrCorrupt = errors.New("imgproc: 图片数据损坏或不完整")
	// ErrTooLarge 尺寸或像素数超过 Limits，在分配内存之前就拒掉（解压炸弹的同一道闸）。
	ErrTooLarge = errors.New("imgproc: 图片超出体积上限")
)

// Limits 解码前的体量闸。零值字段取 DefaultLimits 的同名值。
//
// 必须在分配之前判：解码器一旦按头里的宽高建好缓冲，几百兆的伪造 PNG 就已经落进内存了。
type Limits struct {
	MaxWidth  int
	MaxHeight int
	MaxPixels int
}

// DefaultLimits 出厂闸：4 万像素边长、64 亿像素总量。
//
// 上限按 PSD/PSB 规范的最坏情况留：300000×300000 是合法的 PSB 尺寸，
// 但那种文件解码就是几十 GB 内存，所以默认把它挡在门外，需要的人自己调大。
var DefaultLimits = Limits{MaxWidth: 40000, MaxHeight: 40000, MaxPixels: 640_000_000}

// withDefaults 把零值字段补成出厂值；负数是「不判这一维」。
func (l Limits) withDefaults() Limits {
	d := DefaultLimits
	if l.MaxWidth == 0 {
		l.MaxWidth = d.MaxWidth
	}
	if l.MaxHeight == 0 {
		l.MaxHeight = d.MaxHeight
	}
	if l.MaxPixels == 0 {
		l.MaxPixels = d.MaxPixels
	}
	return l
}

// Check 校验一个尺寸；超限时包上 ErrTooLarge 返回。
func (l Limits) Check(width, height int) error {
	if width < 0 || height < 0 {
		return fmt.Errorf("%w: 负数尺寸 %dx%d", ErrCorrupt, width, height)
	}
	k := l.withDefaults()
	if k.MaxWidth >= 0 && width > k.MaxWidth {
		return fmt.Errorf("%w: 宽 %d 超过上限 %d", ErrTooLarge, width, k.MaxWidth)
	}
	if k.MaxHeight >= 0 && height > k.MaxHeight {
		return fmt.Errorf("%w: 高 %d 超过上限 %d", ErrTooLarge, height, k.MaxHeight)
	}
	if k.MaxPixels >= 0 {
		if pixels := width * height; width > 0 && height > 0 && pixels/height != width {
			return fmt.Errorf("%w: 像素数溢出（%dx%d）", ErrTooLarge, width, height)
		} else if pixels > k.MaxPixels {
			return fmt.Errorf("%w: 像素数 %d 超过上限 %d（%dx%d）", ErrTooLarge, pixels, k.MaxPixels, width, height)
		}
	}
	return nil
}

// DecodeOptions 解码的可选项。零值＝全部走默认（分层文档默认取合成图）。
type DecodeOptions struct {
	Limits Limits
	// SkipMerge 为真时 PSD 不解合成图，只回图层清单（配合 Document.LayerImage 逐层取，省一遍全图像素）。
	SkipMerge bool
}

// EncodeOptions 编码的可选项。零值＝全部走默认。
type EncodeOptions struct {
	// JPEGQuality 1..100，0（及越界值）＝90（与出厂默认一致）。
	JPEGQuality int
	// PNGCompressionLevel 0..9：0＝不压（最快、体积最大），9＝最压，中间值一律走 stdlib 的默认档。
	// PNG 本身恒为无损，这一档只换体积与耗时。
	PNGCompressionLevel int
	// Background 非 nil 时，透明像素先压到这底色上再编码（给 JPEG/GIF 这类没有 alpha 的目标用）。
	Background *RGB
}

// RGB 编码底色，EncodeOptions.Background 用。
type RGB struct {
	R, G, B uint8
}

// Meta 一次读取的事实记录，上层面板与排查都读它。
type Meta struct {
	Format Format
	Codec  string // 最终采用的实现名：回退链必须记账，否则「同一个文件两次结果不同」无从解释
	Width  int
	Height int
	// BitDepth 每通道位深（8/16/32；扁平格式取实际解出来的最深通道）。
	BitDepth   int
	HasAlpha   bool
	DPI        float64
	ICC        []byte
	XMP        []byte
	LayerCount int
	// Layers 图层清单，只有分层文档填。
	Layers   []Layer
	Warnings []string // 「图层遮罩没有应用」这类，必须可见
}

// AddWarning 追加一条可见告警。实现不许把降级藏起来。
func (m *Meta) AddWarning(format string, args ...any) {
	m.Warnings = append(m.Warnings, fmt.Sprintf(format, args...))
}

// Bitmap 一张位图加上它的来历。
type Bitmap struct {
	Image image.Image
	Meta  Meta
}

// Size 位图尺寸。
func (b *Bitmap) Size() (int, int) {
	if b == nil || b.Image == nil {
		return 0, 0
	}
	r := b.Image.Bounds()
	return r.Dx(), r.Dy()
}

// LayerKind 图层在图层树里的角色。
type LayerKind int

const (
	LayerPlain           LayerKind = iota // 普通图层
	LayerOpenFolder                       // 开着的分组
	LayerClosedFolder                     // 折起来的分组
	LayerBoundingDivider                  // 分组结束的界桩（Photoshop 自己不显示）
)

// Layer 一层的结构性事实。像素要用 Document.LayerImage 另取。
type Layer struct {
	Index     int
	Name      string
	Bounds    image.Rectangle // 文档坐标
	Opacity   uint8           // 0..255
	BlendMode string          // 已翻成可读名（normal / multiply / …）
	Visible   bool
	Clipped   bool // 剪贴到下一层
	Kind      LayerKind
	HasMask   bool
	Channels  []int16 // 存在的通道 id：0.. 颜色，-1 透明，-2 用户遮罩，-3 真实遮罩
}

// Document 一份分层文档：合成图 + 图层清单 + 逐层取像素的入口。
//
// data 与 loader 留着是为了「读一次、按需取多张图层」：
// 每次 LayerImage 都重新解析整份文件的话，几十层的 PSD 逐层导出会变成几十遍全量解析。
type Document struct {
	Meta   Meta
	Merged *Bitmap // 文件里存好的合成图；SkipMerge 时为 nil
	Layers []Layer

	data   []byte
	loader Layered
}

// NewDocument 组装一份文档，loader 负责后续按层取像素。
func NewDocument(data []byte, loader Layered, meta Meta, merged *Bitmap, layers []Layer) *Document {
	return &Document{Meta: meta, Merged: merged, Layers: layers, data: data, loader: loader}
}

// LayerImage 取第 index 层的像素（RGBA8，画布尺寸＝文档尺寸，图层落在自己的 Bounds 上）。
func (d *Document) LayerImage(index int) (*Bitmap, error) {
	if d == nil || d.loader == nil {
		return nil, fmt.Errorf("%w: 这份文档没有可用的分层读取器", ErrUnsupportedCap)
	}
	return d.loader.LayerImage(d.data, index, DecodeOptions{Limits: DefaultLimits})
}

// Codec 一条实现：格式族 + 能力子集 + 自检可用性 + 编解码。
//
// 方法一律允许返回哨兵错误，调用方靠 errors.Is 分流；
// 不支持的组合一律返回 ErrUnsupportedCap/ErrUnsupportedFormat，不得 panic、不得静默返回空。
type Codec interface {
	// Name 实现标识（psd-native / png-stdlib / …），进 Meta.Codec。
	Name() string
	// Formats 本实现负责的格式。
	Formats() []Format
	// Available 本机现在能不能用。
	Available() bool
	// Supports 该实现是否覆盖 (cap, format) 这一格。
	Supports(cap Capability, format Format) bool
	// Detect 用前 34 字节判格式；命中返回该格式，判不出返回空串。
	Detect(head []byte) Format
	// Decode 字节 → 位图。
	Decode(data []byte, o DecodeOptions) (*Bitmap, error)
	// Encode 位图 → 字节。
	Encode(b *Bitmap, o EncodeOptions) ([]byte, error)
	// Inspect 只读结构信息，不产出像素。
	Inspect(data []byte) (*Meta, error)
}

// Layered 分层文档读取器（PSD 族才实现）。
type Layered interface {
	Codec
	// ReadDocument 读整份文档：结构 + 合成图（按 o.SkipMerge 可省像素）。
	ReadDocument(data []byte, o DecodeOptions) (*Document, error)
	// LayerImage 取单层像素。
	LayerImage(data []byte, index int, o DecodeOptions) (*Bitmap, error)
}

// BaseCodec 供各实现嵌入：给出实现名、覆盖的格式与能力，并默认「不可用＝恒可用」。
type BaseCodec struct {
	name    string
	formats []Format
	caps    []Capability
	// availability 为 nil 时 Available 恒真（纯 Go 实现没有外部前置条件）。
	availability func() bool
}

// NewBaseCodec 构造实现底座。
func NewBaseCodec(name string, formats []Format, caps []Capability, availability func() bool) *BaseCodec {
	return &BaseCodec{name: name, formats: formats, caps: caps, availability: availability}
}

// Name 实现标识。
func (b *BaseCodec) Name() string { return b.name }

// Formats 负责的格式表。
func (b *BaseCodec) Formats() []Format { return b.formats }

// Available 本机可用性。
func (b *BaseCodec) Available() bool {
	if b.availability == nil {
		return true
	}
	return b.availability()
}

// Supports 覆盖 (cap, format) 这一格。
func (b *BaseCodec) Supports(cap Capability, format Format) bool {
	okCap := false
	for _, c := range b.caps {
		if c == cap {
			okCap = true
			break
		}
	}
	if !okCap {
		return false
	}
	for _, f := range b.formats {
		if f == format {
			return true
		}
	}
	return false
}

// UnsupportedCap 统一的「这一档操作不支持」错误文案。
func UnsupportedCap(cap Capability, format Format) error {
	return fmt.Errorf("%w: %s 不支持对 .%s 做此操作", ErrUnsupportedCap, cap, format)
}

// UnsupportedFormat 统一的「格式不支持」错误文案，带上实际扩展名。
func UnsupportedFormat(format Format) error {
	return fmt.Errorf("%w: .%s（支持 %s；heic/avif 需要 C 库，本模块刻意不挂）",
		ErrUnsupportedFormat, format, joinFormats(AllFormats))
}

// Corrupt 统一的数据损坏文案。
func Corrupt(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorrupt, fmt.Sprintf(format, args...))
}

// TooLarge 统一的超限文案。
func TooLarge(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrTooLarge, fmt.Sprintf(format, args...))
}

func joinFormats(fs []Format) string {
	parts := make([]string, 0, len(fs))
	for _, f := range fs {
		parts = append(parts, string(f))
	}
	return strings.Join(parts, " / ")
}
