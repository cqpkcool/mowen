// PSD/PSB 实现类：把 psd_parse/psd_compress/psd_pixel 三层拼成一条 spi.Codec＋spi.Layered。
//
// 本实现只读不写（Encode 一律 ErrUnsupportedCap）——用户要的是「读取 psd」，
// 而回写 PSD 需要保住图层树、混合区间与标注块，那是一张完全不同的风险表。
package impl

import (
	"strconv"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// psdCodec Photoshop 分层文档的读取引擎。
type psdCodec struct {
	*spi.BaseCodec
}

// NewPSDEngine 装配 PSD 引擎：负责 psd/psb 两档，能力是解码与结构查看。
func NewPSDEngine() *psdCodec {
	return &psdCodec{
		BaseCodec: spi.NewBaseCodec("psd-native", []spi.Format{spi.FormatPSD, spi.FormatPSB},
			[]spi.Capability{spi.CapDecode, spi.CapInspect}, nil),
	}
}

// Detect 8BPS 签名；偏移 5 的低位是 2 就报 PSB。
func (c *psdCodec) Detect(head []byte) spi.Format {
	if len(head) < 6 || string(head[:4]) != psdSignature {
		return ""
	}
	if head[4] == 0 && head[5] == byte(psdVersionPSB) {
		return spi.FormatPSB
	}
	return spi.FormatPSD
}

// Encode PSD 不支持回写。返回的是 ErrUnsupportedCap 而不是 panic：
// 「这台机器不能存 PSD」是事实，调用方要据此换格式，不是崩溃。
func (c *psdCodec) Encode(b *spi.Bitmap, o spi.EncodeOptions) ([]byte, error) {
	format := spi.FormatPSD
	if b != nil {
		format = b.Meta.Format
	}
	return nil, spi.UnsupportedCap(spi.CapEncode, format)
}

// Decode 字节 → 位图，取的是文件里存好的合成图。
// 按层取像素走 LayerImage/Document.LayerImage，不塞在这条通用入口的选项里：
// DecodeOptions 的零值必须仍然表示「合成图」，一个整型下标做不到这一点。
func (c *psdCodec) Decode(data []byte, o spi.DecodeOptions) (*spi.Bitmap, error) {
	f, warnings, err := parseAndCheck(data, o)
	if err != nil {
		return nil, err
	}
	merged, err := c.mergedBitmap(f, warnings)
	if err != nil {
		return nil, err
	}
	merged.Meta.LayerCount = len(f.layers)
	merged.Meta.Layers = layerList(f)
	return merged, nil
}

// Inspect 只读结构：尺寸、位深、通道、DPI、ICC、图层清单，一个像素都不解。
func (c *psdCodec) Inspect(data []byte) (*spi.Meta, error) {
	o := spi.DecodeOptions{Limits: spi.DefaultLimits}
	f, warnings, err := parseAndCheck(data, o)
	if err != nil {
		return nil, err
	}
	if err := plausibilityCheck(f.imageCompression, f.imageData, mergedPlaneLayout(f)); err != nil {
		return nil, err
	}
	return c.meta(f, warnings), nil
}

// ReadDocument 一次解析、按需取层：返回的 Document 留着原始字节与自身，
// LayerImage 不会重新解析整份文件。
func (c *psdCodec) ReadDocument(data []byte, o spi.DecodeOptions) (*spi.Document, error) {
	f, warnings, err := parseAndCheck(data, o)
	if err != nil {
		return nil, err
	}
	meta := c.meta(f, warnings)
	var merged *spi.Bitmap
	if !o.SkipMerge {
		if merged, err = c.mergedBitmap(f, warnings); err != nil {
			return nil, err
		}
		merged.Meta.Codec = c.Name()
	}
	return spi.NewDocument(data, c, *meta, merged, layerList(f)), nil
}

// LayerImage 取单层像素（Document.LayerImage 的实际执行者）。
func (c *psdCodec) LayerImage(data []byte, index int, o spi.DecodeOptions) (*spi.Bitmap, error) {
	f, warnings, err := parseAndCheck(data, o)
	if err != nil {
		return nil, err
	}
	return c.layerBitmap(f, index, o, warnings)
}

// parseAndCheck 解析 + 体量闸。每一步的告警都带着走，不静默降级。
func parseAndCheck(data []byte, o spi.DecodeOptions) (*psdFile, []string, error) {
	f, err := parsePSD(data)
	if err != nil {
		return nil, nil, err
	}
	warnings := psdWarnings(f)
	if err := o.Limits.Check(int(f.width), int(f.height)); err != nil {
		return nil, nil, err
	}
	return f, warnings, nil
}

// psdWarnings 结构性事实里「有后果但不算失败」的那部分。
func psdWarnings(f *psdFile) []string {
	var out []string
	if f.layerInfoBroken {
		out = append(out, "图层信息块读不动：本文件按「只有合成图」处理，图层清单为空")
	} else if len(f.layers) == 0 && f.layerInfoPresent {
		out = append(out, "文件里没有图层，只有合成图")
	}
	if f.layersFromGlobalBlock {
		out = append(out, "图层信息住在 Lr16/Lr32/Layr 全局块里（16/32 位文件的常见写法）")
	}
	if real := f.hasRealMergedData(); real != nil && !*real {
		out = append(out, "资源 1057 标明合成图是旧缓存：它可能与当前图层不一致，导出结果和 Photoshop 屏幕上看到的可能不同")
	}
	for i := range f.layers {
		l := &f.layers[i]
		if l.hasMask() && !l.maskDisabled() {
			out = append(out, "第 "+strconv.Itoa(i)+" 层带遮罩：本实现不做图层合成，取该层像素时遮罩不会应用")
			break // 一条说明够了，逐层重复只会把告警挤成噪音
		}
		if len(l.maskData) > 20 {
			out = append(out, "第 "+strconv.Itoa(i)+" 层的遮罩记录长于 20 字节（含遮罩参数或真实遮罩字段）：矩形按简单形式读取")
			break
		}
	}
	cc := colorChannelsForMode(f.colorMode)
	if cc > 0 && int(f.channels) > cc && !mergedHasAlpha(f) {
		out = append(out, "头里的通道数多于颜色通道数，而图层计数不是负数：多出来的通道是图层数据，合成图不带透明")
	}
	return out
}

func colorChannelsForMode(mode uint16) int {
	cc, err := colorChannels(mode)
	if err != nil {
		return -1
	}
	return cc
}

// meta 结构性事实的合成点：一处漏填，面板与错误文案就会各自猜。
func (c *psdCodec) meta(f *psdFile, warnings []string) *spi.Meta {
	format := spi.FormatPSD
	if f.isPSB() {
		format = spi.FormatPSB
	}
	m := &spi.Meta{
		Format:     format,
		Codec:      c.Name(),
		Width:      int(f.width),
		Height:     int(f.height),
		BitDepth:   int(f.depth),
		HasAlpha:   mergedHasAlpha(f),
		DPI:        f.dpi(),
		ICC:        f.iccProfile(),
		XMP:        f.xmp(),
		LayerCount: len(f.layers),
		Layers:     layerList(f),
		Warnings:   warnings,
	}
	return m
}

// mergedBitmap 解合成图。
func (c *psdCodec) mergedBitmap(f *psdFile, warnings []string) (*spi.Bitmap, error) {
	rgba, w, h, err := compositeMerged(f)
	if err != nil {
		return nil, err
	}
	meta := c.meta(f, warnings)
	meta.Width, meta.Height = w, h
	return &spi.Bitmap{Image: toNRGBA(rgba, w, h), Meta: *meta}, nil
}

// layerBitmap 解单层：尺寸与图层清单仍是文档的，取的是哪一层写进告警里，
// 免得调用方把「第 2 层的矩形」当成「整份文档的矩形」去排版。
func (c *psdCodec) layerBitmap(f *psdFile, index int, o spi.DecodeOptions, warnings []string) (*spi.Bitmap, error) {
	img, err := layerPixels(f, index, o)
	if err != nil {
		return nil, err
	}
	rect := f.layers[index].rect()
	// 复制一份告警，别把同一句追加进共享的 meta 之后再返回给下一个调用方。
	w := append(append([]string{}, warnings...), "取的是第 "+strconv.Itoa(index)+" 层像素（文档坐标 "+
		strconv.Itoa(rect.Dx())+"×"+strconv.Itoa(rect.Dy())+" @ "+strconv.Itoa(rect.Min.X)+","+strconv.Itoa(rect.Min.Y)+"），不是合成图")
	meta := c.meta(f, w)
	return &spi.Bitmap{Image: img, Meta: *meta}, nil
}

// layerList 图层清单：文档坐标、名字、混合模式、可见性、分组角色。
func layerList(f *psdFile) []spi.Layer {
	if len(f.layers) == 0 {
		return nil
	}
	out := make([]spi.Layer, 0, len(f.layers))
	for i := range f.layers {
		l := &f.layers[i]
		ids := make([]int16, 0, len(l.channels))
		for _, ch := range l.channels {
			ids = append(ids, ch.id)
		}
		out = append(out, spi.Layer{
			Index:     i,
			Name:      l.name(),
			Bounds:    l.rect(),
			Opacity:   l.opacity,
			BlendMode: blendModeName(l.blendKey),
			Visible:   !l.hidden(),
			Clipped:   l.clipping == 1,
			Kind:      l.sectionType(),
			HasMask:   l.hasMask(),
			Channels:  ids,
		})
	}
	return out
}
