// 整份文件的读侧判据：头部闸、图层清单、遮罩与全局块、截断扫描、按层取像素。
//
// 夹具由本包的 psd_fixture_test.go 现场写出来——那些形状（图层计数为负、图层信息住 Lr16、
// Pascal 旧名退化、PSB 的 8 字节长度字段）都是 photocraft 的读侧真的会遇到的写法。
package impl

import (
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

func u32Bytes(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func bytesRepeat(v byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func planes4() [][]byte {
	return [][]byte{{1, 1, 1, 1}, {2, 2, 2, 2}, {3, 3, 3, 3}, {255, 255, 255, 255}}
}

// flatDoc 一份没有图层信息的压平文档：每格通道填 i+10，像素值好对。
//
// 尺寸大到超过 1 MiB 时不铺像素：那几条用例量的是头部闸与体量闸，
// 它们都在读到合成图之前就开火；真去分配 30000² 的平面只会把用例变成压测。
func flatDoc(mode uint16, depth uint16, channels uint16, w, h uint32, comp uint16) fxDoc {
	d := fxDoc{
		version: psdVersionPSD, mode: mode, depth: depth, channels: channels,
		width: w, height: h, mergedCompression: comp,
	}
	per := int(w*h) * int(depth) / 8
	if depth == 1 {
		per = ((int(w) + 7) / 8) * int(h)
	}
	if int64(per)*int64(channels) > 1<<20 {
		return d
	}
	for i := 0; i < int(channels); i++ {
		d.mergedPlanes = append(d.mergedPlanes, bytesRepeat(byte(10+i), per))
	}
	return d
}

// layerDoc 一份 2×2 的 RGB 8 位分层文档：图层计数写负数（合成图带 alpha），合成图四通道原值 1/2/3/128。
func layerDoc(version uint16, comp uint16, layers ...fxLayer) fxDoc {
	d := fxDoc{
		version: version, mode: modeRGB, depth: 8, channels: 4, width: 2, height: 2,
		layerInfoPresent: true, mergedAlpha: true,
		mergedCompression: comp, mergedPlanes: planes4(),
		layers: layers,
	}
	return d
}

func raster(name string, blend string, top, left, bottom, right int32, planes ...fxChannel) fxLayer {
	return fxLayer{top: top, left: left, bottom: bottom, right: right, name: name, blend: blend, opacity: 255, channels: planes}
}

func TestPSDHeaderGuards(t *testing.T) {
	c := NewPSDEngine()
	for _, tc := range []struct {
		name string
		mut  func(*fxDoc)
	}{
		{"通道数 0", func(d *fxDoc) { d.channels = 0 }},
		{"通道数 57", func(d *fxDoc) { d.channels = 57 }},
		{"宽 0", func(d *fxDoc) { d.width = 0 }},
		{"高 0", func(d *fxDoc) { d.height = 0 }},
		{"PSD 边长 30001", func(d *fxDoc) { d.width, d.height = 30001, 30001 }},
		{"位深 12", func(d *fxDoc) { d.depth = 12 }},
		{"版本 3", func(d *fxDoc) { d.version = 3 }},
	} {
		d := flatDoc(modeRGB, 8, 3, 2, 2, compressionRaw)
		tc.mut(&d)
		if _, err := c.Inspect(d.bytes(t)); err == nil {
			t.Errorf("%s：本该被头部闸拦下", tc.name)
		}
	}
	bad := flatDoc(modeRGB, 8, 3, 2, 2, compressionRaw).bytes(t)
	copy(bad[0:4], "PNG!")
	if _, err := c.Inspect(bad); err == nil {
		t.Error("签名不是 8BPS 本该报错")
	}
	if got := c.Detect(bad); got != "" {
		t.Errorf("Detect 不该认领 %q", got)
	}
	// 同一条尺寸在 PSD 里被边长上限拦下，在 PSB 里只被 8 GiB 体量闸拦下——两道闸都要在分配之前。
	psb := flatDoc(modeRGB, 8, 3, 60000, 60000, compressionRaw)
	psb.version = psdVersionPSB
	if _, err := c.Inspect(psb.bytes(t)); !errors.Is(err, spi.ErrTooLarge) {
		t.Errorf("PSB 60000² 该报超限，得 %v", err)
	}
}

func TestPSDReadsFlatDocumentFacts(t *testing.T) {
	c := NewPSDEngine()
	d := flatDoc(modeRGB, 8, 4, 2, 2, compressionRaw)
	d.mergedPlanes[3] = bytesRepeat(255, 4) // alpha 满值：去蒙版在此恒等，像素＝通道原值
	d.resources = []fxResource{
		{id: resourceResolutionInfo, data: append(u32Bytes(72<<16), 0, 1, 0, 1)},
		{id: resourceICCProfile, data: []byte{1, 2, 3, 4}},
		{id: resourceXMP, data: []byte("<x/>")},
	}
	data := d.bytes(t)
	meta, err := c.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Format != spi.FormatPSD || meta.Width != 2 || meta.Height != 2 || meta.BitDepth != 8 {
		t.Fatalf("结构事实不对：%+v", meta)
	}
	if !meta.HasAlpha {
		t.Error("通道数多于颜色通道、又没有图层信息 ⇒ 合成图带 alpha")
	}
	if meta.DPI != 72 {
		t.Errorf("DPI=%v，应为 72", meta.DPI)
	}
	if string(meta.ICC) != "\x01\x02\x03\x04" {
		t.Errorf("ICC=%v", meta.ICC)
	}
	if string(meta.XMP) != "<x/>" {
		t.Errorf("XMP=%q", meta.XMP)
	}
	if meta.LayerCount != 0 || len(meta.Layers) != 0 {
		t.Errorf("没有图层信息块，清单该是空的，得 %d", meta.LayerCount)
	}
	// 压平文件压根没有图层信息块，不该冒出「文件里没有图层」那句告警。
	for _, w := range meta.Warnings {
		if strings.Contains(w, "没有图层") {
			t.Errorf("压平文件不该报「没有图层」：%s", w)
		}
	}

	bm, err := c.Decode(data, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// 通道平面是 10/11/12/255：alpha 满值时去蒙版恒等，像素就是三格颜色。
	if got := bm.Image.At(0, 0); got != (color.NRGBA{R: 10, G: 11, B: 12, A: 255}) {
		t.Fatalf("像素 %v", got)
	}
	if bm.Meta.Codec != "psd-native" {
		t.Errorf("Codec=%q", bm.Meta.Codec)
	}
}

func TestPSDZeroLayerPSDKeepsMergedAlpha(t *testing.T) {
	// 图层信息在场、计数为 0：多出来的那一格属于图层数据 ⇒ 合成图不带透明。
	d := layerDoc(psdVersionPSD, compressionRaw)
	d.mergedAlpha = false
	d.layers = nil
	meta, err := NewPSDEngine().Inspect(d.bytes(t))
	if err != nil {
		t.Fatal(err)
	}
	if meta.HasAlpha {
		t.Error("计数为 0（在场且非负）时合成图不该带 alpha")
	}
	var warned bool
	for _, w := range meta.Warnings {
		if strings.Contains(w, "文件里没有图层") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("空图层清单必须以告警出现：%v", meta.Warnings)
	}
}

func TestPSDPositiveLayerCountMeansNoMergedAlpha(t *testing.T) {
	d := layerDoc(psdVersionPSD, compressionRaw)
	d.mergedAlpha = false
	d.layers = []fxLayer{raster("a", "norm", 0, 0, 2, 2,
		fxChannel{id: 0, plane: []byte{1, 1, 1, 1}},
		fxChannel{id: 1, plane: []byte{2, 2, 2, 2}},
		fxChannel{id: 2, plane: []byte{3, 3, 3, 3}})}
	meta, err := NewPSDEngine().Inspect(d.bytes(t))
	if err != nil {
		t.Fatal(err)
	}
	if meta.HasAlpha {
		t.Error("图层计数是正数：多出来的那一格属于图层数据，合成图不带透明")
	}
	var warned bool
	for _, w := range meta.Warnings {
		if strings.Contains(w, "多出来的通道是图层数据") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("这条事实必须以告警出现，实际 %v", meta.Warnings)
	}
}

func fullLayerSet() []fxLayer {
	return []fxLayer{
		raster("背景", "norm", 0, 0, 2, 2,
			fxChannel{id: 0, plane: []byte{1, 1, 1, 1}},
			fxChannel{id: 1, plane: []byte{2, 2, 2, 2}},
			fxChannel{id: 2, plane: []byte{3, 3, 3, 3}},
			fxChannel{id: -1, plane: []byte{128, 128, 128, 128}}),
		// 偏移矩形 + 透明通道声明长度为 0：取该层像素时 alpha 该补成不透明。
		{top: 1, left: 2, bottom: 3, right: 4, name: "edge", noLuni: true, opacity: 200, blend: "mul ",
			channels: []fxChannel{
				{id: 0, plane: []byte{9, 9, 9, 9}},
				{id: 1, plane: []byte{8, 8, 8, 8}},
				{id: 2, plane: []byte{7, 7, 7, 7}},
				{id: -1, absent: true},
			}},
		// 空图层：矩形 0×0，分组起始。
		{top: 0, left: 0, bottom: 0, right: 0, name: "empty", blend: "pass",
			blocks: []fxBlock{{key: "lsct", data: u32Bytes(1)}}},
		// 隐藏 + 剪切 + 未知混合模式。
		{top: 0, left: 0, bottom: 1, right: 1, name: "hud", blend: "zzzz", opacity: 10,
			clipping: 1, flags: 0x02,
			channels: []fxChannel{{id: 0, plane: []byte{5}}}},
		// 带 20 字节遮罩记录的一层：本包不做合成，必须以告警说明遮罩没应用。
		{top: 0, left: 0, bottom: 2, right: 2, name: "masked", blend: "norm", opacity: 255,
			mask: maskRecord(0, 0, 2, 2, 0, 0),
			channels: []fxChannel{
				{id: 0, plane: []byte{1, 1, 1, 1}},
				{id: 1, plane: []byte{1, 1, 1, 1}},
				{id: 2, plane: []byte{1, 1, 1, 1}},
				{id: -2, plane: []byte{0xff, 0, 0, 0xff}, w: 2, h: 2},
			}},
	}
}

// maskRecord 20 字节的简单遮罩记录：矩形 + 默认色 + 标志。
func maskRecord(top, left, bottom, right int32, defaultColor, flags uint8) []byte {
	b := make([]byte, 20)
	binary.BigEndian.PutUint32(b[0:4], uint32(top))
	binary.BigEndian.PutUint32(b[4:8], uint32(left))
	binary.BigEndian.PutUint32(b[8:12], uint32(bottom))
	binary.BigEndian.PutUint32(b[12:16], uint32(right))
	b[18] = defaultColor
	b[19] = flags
	return b
}

func TestPSDLayerListing(t *testing.T) {
	want := []spi.Layer{
		{Index: 0, Name: "背景", Bounds: image.Rect(0, 0, 2, 2), Opacity: 255, BlendMode: "normal", Visible: true, Channels: []int16{0, 1, 2, -1}},
		{Index: 1, Name: "edge", Bounds: image.Rect(2, 1, 4, 3), Opacity: 200, BlendMode: "multiply", Visible: true, Channels: []int16{0, 1, 2, -1}},
		{Index: 2, Name: "empty", Bounds: image.Rect(0, 0, 0, 0), BlendMode: "pass-through", Visible: true, Kind: spi.LayerOpenFolder},
		{Index: 3, Name: "hud", Bounds: image.Rect(0, 0, 1, 1), Opacity: 10, BlendMode: `unknown("zzzz")`, Visible: false, Clipped: true, Channels: []int16{0}},
		{Index: 4, Name: "masked", Bounds: image.Rect(0, 0, 2, 2), Opacity: 255, BlendMode: "normal", Visible: true, HasMask: true, Channels: []int16{0, 1, 2, -2}},
	}
	for _, version := range []uint16{psdVersionPSD, psdVersionPSB} {
		psb := version == psdVersionPSB
		d := layerDoc(version, compressionRaw, fullLayerSet()...)
		if psb {
			// PSB 的通道长度字段是 8 字节，矩形也一样，只是文档尺寸合法范围更大。
			for i := range d.layers {
				for j := range d.layers[i].channels {
					d.layers[i].channels[j].compression = compressionRaw
				}
			}
		}
		meta, err := NewPSDEngine().Inspect(d.bytes(t))
		if err != nil {
			t.Fatalf("psb=%v：%v", psb, err)
		}
		if psb && meta.Format != spi.FormatPSB {
			t.Fatalf("版本 2 该报 psb，得 %s", meta.Format)
		}
		if !psb && meta.Format != spi.FormatPSD {
			t.Fatalf("版本 1 该报 psd，得 %s", meta.Format)
		}
		if meta.LayerCount != len(want) {
			t.Fatalf("psb=%v 图层数 %d，应为 %d", psb, meta.LayerCount, len(want))
		}
		for i, w := range want {
			got := meta.Layers[i]
			if got.Name != w.Name || got.Bounds != w.Bounds || got.Opacity != w.Opacity ||
				got.BlendMode != w.BlendMode || got.Visible != w.Visible || got.Clipped != w.Clipped ||
				got.Kind != w.Kind || got.HasMask != w.HasMask {
				t.Errorf("psb=%v 第 %d 层：%+v，应为 %+v", psb, i, got, w)
			}
			if slicesDiffer(got.Channels, w.Channels) {
				t.Errorf("psb=%v 第 %d 层通道 %+v，应为 %+v", psb, i, got.Channels, w.Channels)
			}
		}
	}
}

func slicesDiffer(a, b []int16) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i] != b[i] {
			return true
		}
	}
	return false
}

func TestPSDLayerPixels(t *testing.T) {
	data := layerDoc(psdVersionPSD, compressionRaw, fullLayerSet()...).bytes(t)
	c := NewPSDEngine()

	bm, err := c.LayerImage(data, 1, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := bm.Image.At(2, 1); got != (color.NRGBA{R: 9, G: 8, B: 7, A: 255}) {
		t.Fatalf("第 2 层像素 %v", got)
	}
	// 层图层的 At 吃文档坐标：落在本层矩形之外得是透明，不能是黑。
	if got := bm.Image.At(0, 0); got != (color.NRGBA{}) {
		t.Fatalf("本层矩形之外应为透明，得 %v", got)
	}
	// 文档尺寸与「取的是哪一层」都得看得见，否则调用方会把层矩形当画布排版。
	if bm.Meta.Width != 2 || bm.Meta.Height != 2 {
		t.Errorf("元数据的尺寸仍应是文档尺寸，得 %dx%d", bm.Meta.Width, bm.Meta.Height)
	}
	if !strings.Contains(strings.Join(bm.Meta.Warnings, "|"), "取的是第 1 层像素") {
		t.Errorf("按层取像素必须在告警里点名：%v", bm.Meta.Warnings)
	}

	masked, err := c.LayerImage(data, 4, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := masked.Image.At(1, 0); got != (color.NRGBA{R: 1, G: 1, B: 1, A: 255}) {
		t.Fatalf("遮罩层 %v", got)
	}
	if !strings.Contains(strings.Join(masked.Meta.Warnings, "|"), "遮罩不会应用") {
		t.Errorf("遮罩层该有告警：%v", masked.Meta.Warnings)
	}

	empty, err := c.LayerImage(data, 2, spi.DecodeOptions{})
	if err != nil {
		t.Fatalf("空图层不算错误：%v", err)
	}
	if empty.Image.Bounds().Dx() != 0 {
		t.Errorf("空图层的矩形 %v", empty.Image.Bounds())
	}
	if _, err := c.LayerImage(data, 99, spi.DecodeOptions{}); err == nil {
		t.Error("越界层号该报错")
	}
	// 通用 Decode 入口只给合成图：零值选项不能被理解成「第 0 层」。
	merged, err := c.Decode(data, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := merged.Image.At(0, 0); got != (color.NRGBA{R: 1, G: 2, B: 3, A: 255}) {
		t.Fatalf("Decode 该回合成图，得 %v", got)
	}
}

func TestPSDLayerChannelEncodings(t *testing.T) {
	for _, comp := range []uint16{compressionRaw, compressionRLE, compressionZip, compressionZipPrediction} {
		layers := fullLayerSet()
		for i := range layers {
			for j := range layers[i].channels {
				layers[i].channels[j].compression = comp
			}
		}
		data := layerDoc(psdVersionPSD, comp, layers...).bytes(t)
		bm, err := NewPSDEngine().LayerImage(data, 0, spi.DecodeOptions{})
		if err != nil {
			t.Fatalf("压缩 %d：%v", comp, err)
		}
		if got := bm.Image.At(1, 1); got != (color.NRGBA{R: 1, G: 2, B: 3, A: 128}) {
			t.Fatalf("压缩 %d 取到 %v", comp, got)
		}
		merged, err := NewPSDEngine().Decode(data, spi.DecodeOptions{})
		if err != nil {
			t.Fatalf("压缩 %d 的合成图：%v", comp, err)
		}
		if got := merged.Image.At(0, 0); got != (color.NRGBA{R: 1, G: 2, B: 3, A: 255}) {
			t.Fatalf("压缩 %d 的合成图像素 %v", comp, got)
		}
	}
}

func TestPSDMergedDepthsAndModes(t *testing.T) {
	c := NewPSDEngine()
	// 16 位：0xFFFF/0/0x8000 三格一行。
	d := flatDoc(modeRGB, 16, 3, 3, 1, compressionRaw)
	d.mergedPlanes = [][]byte{
		{0xff, 0xff, 0x00, 0x00, 0x80, 0x00},
		{0x00, 0x00, 0xff, 0xff, 0x80, 0x00},
		{0x80, 0x00, 0x80, 0x00, 0xff, 0xff},
	}
	bm, err := c.Decode(d.bytes(t), spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := bm.Image.At(0, 0); got != (color.NRGBA{R: 255, G: 0, B: 128, A: 255}) {
		t.Fatalf("16 位合成图 %v", got)
	}
	if bm.Meta.BitDepth != 16 {
		t.Errorf("位深 %d", bm.Meta.BitDepth)
	}

	// 索引模式：768 字节调色板住在颜色模式数据段。
	di := flatDoc(modeIndexed, 8, 1, 2, 1, compressionRaw)
	di.mergedPlanes = [][]byte{{7, 200}}
	palette := make([]byte, 768)
	for i := range palette {
		palette[i] = byte(i)
	}
	di.colorModeData = palette
	bmi, err := c.Decode(di.bytes(t), spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := bmi.Image.At(1, 0); got != (color.NRGBA{R: 200, G: 200, B: 200, A: 255}) {
		t.Fatalf("索引取色 %v", got)
	}

	// 灰度：一个通道铺成 RGB。
	dg := flatDoc(modeGrayscale, 8, 1, 2, 1, compressionRLE)
	dg.mergedPlanes = [][]byte{{40, 60}}
	bmg, err := c.Decode(dg.bytes(t), spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := bmg.Image.At(1, 0); got != (color.NRGBA{R: 60, G: 60, B: 60, A: 255}) {
		t.Fatalf("灰度 %v", got)
	}

	// bitmap 1 位：位为 1 是黑。
	db := flatDoc(modeBitmap, 1, 1, 8, 1, compressionRaw)
	db.mergedPlanes = [][]byte{{0b1010_0000}}
	bmb, err := c.Decode(db.bytes(t), spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := bmb.Image.At(0, 0); got != (color.NRGBA{R: 0, G: 0, B: 0, A: 255}) {
		t.Fatalf("bitmap 首位应为黑：%v", got)
	}
	if got := bmb.Image.At(1, 0); got != (color.NRGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("bitmap 第二位应为白：%v", got)
	}

	// Lab 不在本包取色范围内：报错，而不是悄悄给一张黑图。
	dl := flatDoc(modeLab, 8, 3, 2, 1, compressionRaw)
	if _, err := c.Decode(dl.bytes(t), spi.DecodeOptions{}); err == nil {
		t.Error("Lab 模式本该在解码侧被拒")
	}
	if _, err := c.Inspect(dl.bytes(t)); err != nil {
		t.Errorf("Lab 的结构仍该读得出来（只是不解像素）：%v", err)
	}
}

func TestPSDLayerInfoInGlobalBlock(t *testing.T) {
	for _, depth := range []uint16{8, 16} {
		per := 4 * int(depth) / 8 // 2×2 画布、每像素 depth/8 字节
		d := layerDoc(psdVersionPSD, compressionRaw,
			raster("g", "norm", 0, 0, 2, 2,
				fxChannel{id: 0, plane: bytesRepeat(1, per)},
				fxChannel{id: 1, plane: bytesRepeat(2, per)},
				fxChannel{id: 2, plane: bytesRepeat(3, per)},
				fxChannel{id: -1, plane: bytesRepeat(128, per)}))
		d.depth = depth
		d.layerInfoInGlobal = true
		d.mergedPlanes = [][]byte{
			bytesRepeat(1, per), bytesRepeat(2, per), bytesRepeat(3, per), bytesRepeat(128, per),
		}
		meta, err := NewPSDEngine().Inspect(d.bytes(t))
		if err != nil {
			t.Fatalf("位深 %d：%v", depth, err)
		}
		if meta.LayerCount != 1 {
			t.Fatalf("位深 %d 的图层信息住在全局块里，清单必须照收，得 %d", depth, meta.LayerCount)
		}
		var warned bool
		for _, w := range meta.Warnings {
			if strings.Contains(w, "Lr16/Lr32/Layr") {
				warned = true
			}
		}
		if !warned {
			t.Errorf("位深 %d：住全局块这件事必须以告警出现：%v", depth, meta.Warnings)
		}
	}
}

func TestPSDBrokenLayerInfoStillOpens(t *testing.T) {
	d := layerDoc(psdVersionPSD, compressionRaw, fullLayerSet()...)
	d.layerInfoBroken = true
	data := d.bytes(t)
	c := NewPSDEngine()
	meta, err := c.Inspect(data)
	if err != nil {
		t.Fatalf("图层块读不动≠文件坏了：%v", err)
	}
	if meta.LayerCount != 0 {
		t.Errorf("坏图层块该退化成空清单，得 %d", meta.LayerCount)
	}
	var warned bool
	for _, w := range meta.Warnings {
		if strings.Contains(w, "图层信息块读不动") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("退化必须以告警暴露：%v", meta.Warnings)
	}
	if _, err := c.Decode(data, spi.DecodeOptions{}); err != nil {
		t.Errorf("合成图仍要能解：%v", err)
	}
	if _, err := c.LayerImage(data, 0, spi.DecodeOptions{}); err == nil {
		t.Error("清单是空的，按层取像素必须报错")
	}
}

func TestPSDMetadataFallbacks(t *testing.T) {
	c := NewPSDEngine()
	// 资源 1057 说合成图是旧缓存 ⇒ 告警。
	d := layerDoc(psdVersionPSD, compressionRaw, fullLayerSet()...)
	d.resources = []fxResource{{id: resourceVersionInfo, data: append(u32Bytes(1), u32Bytes(0)...)}}
	meta, err := c.Inspect(d.bytes(t))
	if err != nil {
		t.Fatal(err)
	}
	var stale bool
	for _, w := range meta.Warnings {
		if strings.Contains(w, "旧缓存") {
			stale = true
		}
	}
	if !stale {
		t.Errorf("资源 1057 说合成图是旧缓存，必须告警：%v", meta.Warnings)
	}

	// 单位 2＝每厘米：换算成 DPI，不能原样报 100。
	d2 := layerDoc(psdVersionPSD, compressionRaw)
	d2.resources = []fxResource{{id: resourceResolutionInfo, data: append(u32Bytes(100<<16), 0, 2, 0, 1)}}
	m2, err := c.Inspect(d2.bytes(t))
	if err != nil {
		t.Fatal(err)
	}
	if m2.DPI < 253 || m2.DPI > 255 {
		t.Errorf("每厘米 100 ⇒ 约 254 DPI，得 %v", m2.DPI)
	}
	// 没有资源就是 0（未知），不是 72。
	m0, err := c.Inspect(layerDoc(psdVersionPSD, compressionRaw).bytes(t))
	if err != nil {
		t.Fatal(err)
	}
	if m0.DPI != 0 {
		t.Errorf("DPI 未知该报 0，得 %v", m0.DPI)
	}
	// 分辨率资源短于 8 字节：按未知处理，不能读出半个数。
	d3 := layerDoc(psdVersionPSD, compressionRaw)
	d3.resources = []fxResource{{id: resourceResolutionInfo, data: []byte{0, 1, 2}}}
	if m3, err := c.Inspect(d3.bytes(t)); err != nil || m3.DPI != 0 {
		t.Errorf("残缺的分辨率资源：%+v %v", m3, err)
	}
}

func TestPSDTruncationNeverPanics(t *testing.T) {
	c := NewPSDEngine()
	full := layerDoc(psdVersionPSD, compressionRaw, fullLayerSet()...).bytes(t)
	for cut := 0; cut < len(full); cut++ {
		if _, err := c.Inspect(full[:cut]); err == nil {
			t.Fatalf("截到 %d 字节却判成功", cut)
		} else if !errors.Is(err, spi.ErrCorrupt) && !errors.Is(err, spi.ErrTooLarge) {
			t.Fatalf("截到 %d 字节的错该是损坏/超限类：%v", cut, err)
		}
	}
	// 翻转任意一字节也不能 panic。
	for i := 0; i < len(full); i += 37 {
		mutated := append([]byte{}, full...)
		mutated[i] ^= 0xff
		if _, err := c.Inspect(mutated); err != nil && !errors.Is(err, spi.ErrCorrupt) && !errors.Is(err, spi.ErrTooLarge) {
			t.Fatalf("第 %d 字节翻坏的错型不对：%v", i, err)
		}
	}
}

func TestPSDEncodeUnsupportedAndLimits(t *testing.T) {
	c := NewPSDEngine()
	if _, err := c.Encode(&spi.Bitmap{Meta: spi.Meta{Format: spi.FormatPSD}}, spi.EncodeOptions{}); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("PSD 不该有写侧：%v", err)
	}
	if c.Supports(spi.CapEncode, spi.FormatPSD) || c.Supports(spi.CapEncode, spi.FormatPSB) {
		t.Error("能力表里 PSD/PSB 都不该有编码")
	}
	if !c.Supports(spi.CapInspect, spi.FormatPSD) || !c.Supports(spi.CapDecode, spi.FormatPSB) {
		t.Error("PSD 该有的两档能力没登记")
	}
	if c.Supports(spi.CapDecode, spi.FormatPNG) {
		t.Error("不负责的格式不能出现在能力表里")
	}
	data := layerDoc(psdVersionPSD, compressionRaw, fullLayerSet()...).bytes(t)
	if _, err := c.Decode(data, spi.DecodeOptions{Limits: spi.Limits{MaxWidth: 1, MaxHeight: 1}}); !errors.Is(err, spi.ErrTooLarge) {
		t.Errorf("体量闸没拦住：%v", err)
	}
	// 图层自己过大也要在分配之前拦下：合成图尺寸合格、图层矩形独立成闸。
	d := layerDoc(psdVersionPSD, compressionRaw,
		raster("big", "norm", 0, 0, 300, 300, fxChannel{id: 0, plane: bytesRepeat(1, 300*300)}))
	if _, err := c.LayerImage(d.bytes(t), 0, spi.DecodeOptions{Limits: spi.Limits{MaxWidth: 100, MaxHeight: 100}}); !errors.Is(err, spi.ErrTooLarge) {
		t.Errorf("超大图层该被体量闸拦下，得 %v", err)
	}
}

func TestPSDDocumentHoldsLayers(t *testing.T) {
	c := NewPSDEngine()
	data := layerDoc(psdVersionPSD, compressionRaw, fullLayerSet()...).bytes(t)
	doc, err := c.ReadDocument(data, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Meta.LayerCount != 5 || len(doc.Layers) != 5 {
		t.Fatalf("清单 %d / %d", doc.Meta.LayerCount, len(doc.Layers))
	}
	if doc.Merged == nil {
		t.Fatal("默认要带合成图")
	}
	bm, err := doc.LayerImage(0)
	if err != nil {
		t.Fatal(err)
	}
	if got := bm.Image.At(0, 0); got != (color.NRGBA{R: 1, G: 2, B: 3, A: 128}) {
		t.Fatalf("按层取像素 %v", got)
	}
	if _, err := doc.LayerImage(7); err == nil {
		t.Error("越界层号该报错")
	}
	// SkipMerge：只看图层树时不必付合成图的代价。
	skip, err := c.ReadDocument(data, spi.DecodeOptions{SkipMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	if skip.Merged != nil {
		t.Error("SkipMerge 就不该解合成图")
	}
	if _, err := skip.LayerImage(0); err != nil {
		t.Errorf("跳过合成图也要能取层：%v", err)
	}
}

func TestPSDDetectBothVersions(t *testing.T) {
	c := NewPSDEngine()
	if got := c.Detect(layerDoc(psdVersionPSD, compressionRaw).bytes(t)); got != spi.FormatPSD {
		t.Errorf("PSD 认成 %s", got)
	}
	if got := c.Detect(layerDoc(psdVersionPSB, compressionRaw).bytes(t)); got != spi.FormatPSB {
		t.Errorf("PSB 认成 %s", got)
	}
	if got := c.Detect([]byte("8BPS")); got != "" {
		t.Errorf("只有 4 字节签名不够定版本，不该认领：%s", got)
	}
}

func TestPSDBlendModeTableIsOnlySource(t *testing.T) {
	if got := blendModeName("norm"); got != "normal" {
		t.Errorf("norm 应为 normal，得 %s", got)
	}
	if got := blendModeName("zzzz"); got != `unknown("zzzz")` {
		t.Errorf("未知键该原样报出，得 %s", got)
	}
	// 表里每一枚键都必须是 4 字节：混合模式键就是 4 字节定长，短一格读侧会错位。
	for k, v := range blendModeNames {
		if len(k) != 4 {
			t.Errorf("键 %q 不是 4 字节（对应 %s）", k, v)
		}
		if v == "" {
			t.Errorf("键 %q 没有可读名", k)
		}
	}
	if len(blendModeNames) != 28 {
		t.Errorf("混合模式表应有 28 枚，得 %d", len(blendModeNames))
	}
}
