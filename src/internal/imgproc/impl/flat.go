// 扁平图片格式的共用实现类：png / jpeg / gif / bmp / tiff / webp 走同一条骨架。
//
// 为什么一条类型装六种格式而不是六条类型：它们的差异全在「调哪个库函数」这一层，
// 而真正会写错、也最需要统一的部分是骨架——体量闸在分配之前、Meta 从解出来的具体类型派生、
// 没有 alpha 的目标先压底色。抄六遍骨架就多六次「某一条忘了先判尺寸」的机会。
package impl

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	xwebp "golang.org/x/image/webp"
)

// flatCodec 一档扁平格式的实现类。
type flatCodec struct {
	*spi.BaseCodec
	format spi.Format
	// decode/config/encode 指向具体库；能力表里没有 CapEncode 时 encode 为 nil（webp）。
	decode func(r io.Reader) (image.Image, error)
	config func(r io.Reader) (image.Config, error)
	encode func(w io.Writer, m image.Image, o spi.EncodeOptions) error
}

// NewFlatEngines 装配六档扁平实现，顺序即注册顺序。
//
// webp 那条刻意只挂解码能力：x/image 没有 WebP 编码器，挂上写侧会在 Pick 处
// 给出「面板看着能选、写时炸」的格子。
func NewFlatEngines() []spi.Codec {
	return []spi.Codec{
		newFlat("png-stdlib", spi.FormatPNG, []spi.Capability{spi.CapDecode, spi.CapEncode, spi.CapInspect},
			png.Decode, png.DecodeConfig, func(w io.Writer, m image.Image, o spi.EncodeOptions) error {
				return (&png.Encoder{CompressionLevel: pngLevel(o.PNGCompressionLevel)}).Encode(w, m)
			}),
		newFlat("jpeg-stdlib", spi.FormatJPEG, []spi.Capability{spi.CapDecode, spi.CapEncode, spi.CapInspect},
			jpeg.Decode, jpeg.DecodeConfig, func(w io.Writer, m image.Image, o spi.EncodeOptions) error {
				return jpeg.Encode(w, m, &jpeg.Options{Quality: jpegQuality(o.JPEGQuality)})
			}),
		newFlat("gif-stdlib", spi.FormatGIF, []spi.Capability{spi.CapDecode, spi.CapEncode, spi.CapInspect},
			gif.Decode, gif.DecodeConfig, func(w io.Writer, m image.Image, o spi.EncodeOptions) error {
				return gif.Encode(w, m, nil)
			}),
		newFlat("bmp-ximage", spi.FormatBMP, []spi.Capability{spi.CapDecode, spi.CapEncode, spi.CapInspect},
			bmp.Decode, bmp.DecodeConfig, func(w io.Writer, m image.Image, o spi.EncodeOptions) error {
				return bmp.Encode(w, m)
			}),
		newFlat("tiff-ximage", spi.FormatTIFF, []spi.Capability{spi.CapDecode, spi.CapEncode, spi.CapInspect},
			tiff.Decode, tiff.DecodeConfig, func(w io.Writer, m image.Image, o spi.EncodeOptions) error {
				return tiff.Encode(w, m, &tiff.Options{Compression: tiff.Deflate, Predictor: true})
			}),
		newFlat("webp-ximage", spi.FormatWebP, []spi.Capability{spi.CapDecode, spi.CapInspect},
			xwebp.Decode, xwebp.DecodeConfig, nil),
	}
}

func newFlat(name string, f spi.Format, cs []spi.Capability,
	dec func(io.Reader) (image.Image, error), cfg func(io.Reader) (image.Config, error),
	enc func(io.Writer, image.Image, spi.EncodeOptions) error) *flatCodec {
	return &flatCodec{
		BaseCodec: spi.NewBaseCodec(name, []spi.Format{f}, cs, nil),
		format:    f,
		decode:    dec,
		config:    cfg,
		encode:    enc,
	}
}

// Detect 走包级魔数表：六档签名形状差异大，各写一份反而每份都要单独测。
func (c *flatCodec) Detect(head []byte) spi.Format {
	if got := spi.Detect(head); got == c.format {
		return got
	}
	return ""
}

// Decode 字节 → 位图：先按头部判体量，再解像素。
//
// 顺序是有理由的：库函数按头里的宽高建缓冲，先解再判等于让伪造的大尺寸先把内存吃满。
func (c *flatCodec) Decode(data []byte, o spi.DecodeOptions) (*spi.Bitmap, error) {
	cfg, err := c.config(bytes.NewReader(data))
	if err != nil {
		return nil, spi.Corrupt("%s 头部解不开：%v", c.format, err)
	}
	if err := o.Limits.Check(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	img, err := c.decode(bytes.NewReader(data))
	if err != nil {
		return nil, spi.Corrupt("%s 像素解不开：%v", c.format, err)
	}
	meta := c.baseMeta()
	meta.Width, meta.Height = img.Bounds().Dx(), img.Bounds().Dy()
	meta.BitDepth, meta.HasAlpha = depthAndAlpha(img)
	if orig := img.Bounds().Min; orig.X != 0 || orig.Y != 0 {
		// 带偏移的子图（多帧 GIF 的第二帧起）直接交给上层会被当成从 0,0 开始的图。
		meta.AddWarning("%s 的像素带画布偏移 (%d,%d)，已按左上角归零取出，不是整帧画面", c.format, orig.X, orig.Y)
		img = normalizeOrigin(img)
	}
	applyHeaderMeta(c.format, data, meta)
	return &spi.Bitmap{Image: img, Meta: *meta}, nil
}

// Inspect 只看头部：尺寸由库的 DecodeConfig 给，DPI/ICC 由本包的头部读取器给，一个像素都不解。
func (c *flatCodec) Inspect(data []byte) (*spi.Meta, error) {
	cfg, err := c.config(bytes.NewReader(data))
	if err != nil {
		return nil, spi.Corrupt("%s 头部解不开：%v", c.format, err)
	}
	meta := c.baseMeta()
	meta.Width, meta.Height = cfg.Width, cfg.Height
	// 位深与 alpha 只有解出像素才量得准（要认出具体像素布局），Inspect 故意不付这个代价。
	// 如实写「未知」在这里等于写 0，而 0 位会被上层读成损坏，所以记一条告警而不是静默报 8。
	meta.BitDepth, meta.HasAlpha = 8, false
	meta.AddWarning("inspect 不解像素：位深按 8 位报、透明通道按不透明报，要准数请走解码")
	applyHeaderMeta(c.format, data, meta)
	return meta, nil
}

// Encode 位图 → 字节。
//
// 目标是「存不下 alpha」那一档时先压底色：不压的话 stdlib 会直接把 alpha 忽略掉，
// 半透明像素留下的是它自己那份 RGB（常常是 0,0,0），于是导出图边缘凭空一圈黑边。
func (c *flatCodec) Encode(b *spi.Bitmap, o spi.EncodeOptions) ([]byte, error) {
	if !c.Supports(spi.CapEncode, c.format) {
		return nil, spi.UnsupportedCap(spi.CapEncode, c.format)
	}
	if b == nil || b.Image == nil {
		return nil, spi.Corrupt("%s 编码收到空位图", c.format)
	}
	info, _ := spi.InfoOf(c.format)
	src := b.Image
	if !info.HasAlpha && hasNonOpaque(src) {
		bg := o.Background
		if bg == nil {
			bg = &spi.RGB{R: 255, G: 255, B: 255} // 白底是行业默认，也是 photocraft 的默认
		}
		src = flattenOnto(src, *bg)
	}
	var buf bytes.Buffer
	if err := c.encode(&buf, src, o); err != nil {
		return nil, spi.Corrupt("%s 编码失败：%v", c.format, err)
	}
	return buf.Bytes(), nil
}

// baseMeta 填掉「格式 + 实现名」这两格——回退链与保真告警都靠 Codec 这一格解释「这次是谁干的」。
func (c *flatCodec) baseMeta() *spi.Meta {
	return &spi.Meta{Format: c.format, Codec: c.Name()}
}

// depthAndAlpha 从解出来的具体类型读每通道位深，再真扫一遍像素判「有没有透明」。
//
// 为什么 alpha 不能只看像素布局：image/png 把不带 alpha 的调色板与真彩图也解成 image.RGBA
// （全 255 的 alpha），按布局报「有透明」会让 JPEG 目标白扫一遍、还会在没有透明的图上
// 记一条「透明通道会被丢掉」的假告警——假告警教用户不信任告警，比没有告警更坏。
// 认不出的布局按 8 位报：报 0 位会让上层把一张好图读成损坏，而「我们不认识这种像素布局」
// 是本包的能力边界，不是这份文件的问题。
func depthAndAlpha(img image.Image) (int, bool) {
	depth := 8
	switch img.(type) {
	case *image.Gray16, *image.RGBA64, *image.NRGBA64:
		depth = 16
	}
	return depth, hasNonOpaque(img)
}

// hasNonOpaque 只要有一个像素的 alpha 小于满值就算「带透明」。
//
// 对已知布局走 Pix 直读，其余才逐像素 At()：后者在 4000×3000 上是 12M 次接口调用，
// 而这条只在「目标存不下 alpha」时走——那种转换本来就要逐像素重画一遍，量级相同。
func hasNonOpaque(img image.Image) bool {
	// NRGBA 与 RGBA 都是每格 4 字节、alpha 在第 4 槽，所以两档共用一条读法。
	// RGBA 一度按第 8 槽读过，那读到的是下一格的 R：一张纯红 PNG 会被报成「带透明」。
	switch m := img.(type) {
	case *image.NRGBA:
		return anyAlphaBelowMax(m.Rect, m.Stride, m.Pix)
	case *image.RGBA:
		return anyAlphaBelowMax(m.Rect, m.Stride, m.Pix)
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a < 0xffff {
				return true
			}
		}
	}
	return false
}

// anyAlphaBelowMax 按行扫描 Pix 里的 alpha 字节（每格 4 字节，alpha 是第 4 个）。
//
// 步进必须是 stride 换行、4 换列：只按 4 一路走到底会在跨行时读进上一行的填充区，
// 而只按 stride 步进则每行只看第一列——一张半透明的 PNG 只要透明像素不巧落在第一列，
// 就会被报成「不透明」，于是压底色那一步整个跳过，导出图凭空一块黑。
//
// 坐标一律从 0 起算：SubImage 交回来的 Pix 已经切到自己的左上角，矩形在这里只取宽高。
func anyAlphaBelowMax(rect image.Rectangle, stride int, pix []byte) bool {
	for y := 0; y < rect.Dy(); y++ {
		for x := 0; x < rect.Dx(); x++ {
			if pix[y*stride+x*4+3] != 0xff {
				return true
			}
		}
	}
	return false
}

// flattenOnto 把带 alpha 的像素压到底色上，产出 RGBA8。
//
// 先在 NRGBA（非预乘）空间里做混合再交给目标：直接在 RGBA 上混会把预乘关系算两遍。
func flattenOnto(img image.Image, bg spi.RGB) *image.NRGBA {
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			c := color.NRGBAModel.Convert(img.At(x+b.Min.X, y+b.Min.Y)).(color.NRGBA)
			a := uint32(c.A)
			out.SetNRGBA(x, y, color.NRGBA{
				R: uint8((uint32(c.R)*a + uint32(bg.R)*(255-a) + 127) / 255),
				G: uint8((uint32(c.G)*a + uint32(bg.G)*(255-a) + 127) / 255),
				B: uint8((uint32(c.B)*a + uint32(bg.B)*(255-a) + 127) / 255),
				A: 0xff,
			})
		}
	}
	return out
}

// normalizeOrigin 把带偏移的子图搬回 (0,0)，代价是一次拷贝。
func normalizeOrigin(img image.Image) image.Image {
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			out.SetNRGBA(x, y, color.NRGBAModel.Convert(img.At(x+b.Min.X, y+b.Min.Y)).(color.NRGBA))
		}
	}
	return out
}

func jpegQuality(q int) int {
	if q <= 0 || q > 100 {
		return 90
	}
	return q
}

// pngLevel 把 0..9 折进 stdlib 的三档。
//
// 报错而不是忽略的代价是「用户传 5 就转不了 PNG」，而 stdlib 的三档覆盖得住
// 「不压／常规／最压」这三个真实意图，所以中间值一律走 DefaultCompression。
func pngLevel(level int) png.CompressionLevel {
	switch {
	case level == 0:
		return png.NoCompression
	case level >= 9:
		return png.BestCompression
	default:
		return png.DefaultCompression
	}
}
