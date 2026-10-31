// 扁平格式骨架的判据：闸的顺序、Meta 的来源、没有 alpha 的目标先压底色。
//
// 六档格式共用同一条骨架（flat.go），所以这里的用例大多打在骨架上，
// 只有真编码往返那一条逐档点名——库函数本身不是本包的职责。
package impl

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

// testImage 一张 3×2 的小图：左上不透明红、右上半透明蓝、其余绿，第二行带一格全透。
func testImage(alpha bool) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 10, B: 10, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{R: 10, G: 10, B: 200, A: 128})
	img.SetNRGBA(2, 0, color.NRGBA{R: 10, G: 200, B: 10, A: 255})
	img.SetNRGBA(0, 1, color.NRGBA{R: 0, G: 0, B: 0, A: 0})
	img.SetNRGBA(1, 1, color.NRGBA{R: 90, G: 90, B: 90, A: 255})
	if !alpha {
		for y := 0; y < 2; y++ {
			for x := 0; x < 3; x++ {
				c := img.NRGBAAt(x, y)
				c.A = 255
				img.SetNRGBA(x, y, c)
			}
		}
	}
	return img
}

// stubCodec 拿一个假解码器挂进真骨架：骨架的顺序与记账是这里要量的东西，
// 「库里到底怎么解像素」不是本包的职责。
func stubCodec(name string, f spi.Format, cfg image.Config, dec func() (image.Image, error), calls *int) *flatCodec {
	return &flatCodec{
		BaseCodec: spi.NewBaseCodec(name, []spi.Format{f}, []spi.Capability{spi.CapDecode, spi.CapEncode, spi.CapInspect}, nil),
		format:    f,
		decode: func(io.Reader) (image.Image, error) {
			*calls++
			return dec()
		},
		config: func(io.Reader) (image.Config, error) {
			*calls++
			return cfg, nil
		},
		encode: func(w io.Writer, m image.Image, o spi.EncodeOptions) error {
			*calls++
			return pngEncode(w, m)
		},
	}
}

func pngEncode(w io.Writer, m image.Image) error { return png.Encode(w, m) }

func TestFlatRoundTripsEveryWritableFormat(t *testing.T) {
	src := testImage(true)
	for _, eng := range NewFlatEngines() {
		info, _ := spi.InfoOf(eng.Formats()[0])
		if !eng.Supports(spi.CapEncode, eng.Formats()[0]) {
			continue // webp：x/image 没有编码器，另有用例钉这一格
		}
		data, err := eng.Encode(&spi.Bitmap{Image: src}, spi.EncodeOptions{})
		if err != nil {
			t.Fatalf("%s 编码：%v", info.Display, err)
		}
		if got := eng.Detect(data); got != eng.Formats()[0] {
			t.Errorf("%s 的产物认不出自己：Detect=%q", info.Display, got)
		}
		bm, err := eng.Decode(data, spi.DecodeOptions{})
		if err != nil {
			t.Fatalf("%s 解码：%v", info.Display, err)
		}
		if bm.Meta.Width != 3 || bm.Meta.Height != 2 {
			t.Errorf("%s 尺寸 %dx%d", info.Display, bm.Meta.Width, bm.Meta.Height)
		}
		if bm.Meta.Codec != eng.Name() || bm.Meta.Format != eng.Formats()[0] {
			t.Errorf("%s 的 Meta 没记账：%+v", info.Display, bm.Meta)
		}
		// GIF 把 alpha 二值化、JPEG 有损、BMP 写得出的那种头存不下透明，
		// 所以逐格比像素只在真把 alpha 带回来越解的那两档上做。
		switch eng.Formats()[0] {
		case spi.FormatPNG, spi.FormatTIFF:
			for _, p := range []struct {
				x, y int
				want color.NRGBA
			}{{0, 0, color.NRGBA{200, 10, 10, 255}}, {2, 0, color.NRGBA{10, 200, 10, 255}}, {1, 1, color.NRGBA{90, 90, 90, 255}}} {
				if got := color.NRGBAModel.Convert(bm.Image.At(p.x, p.y)); got != p.want {
					t.Errorf("%s 在 %d,%d 得 %v，应为 %v", info.Display, p.x, p.y, got, p.want)
				}
			}
			if !bm.Meta.HasAlpha {
				t.Errorf("%s 应报「带透明」：这张图有 alpha=128 与 alpha=0 的格子", info.Display)
			}
		}
		// Inspect 与 Decode 必须给出同一份尺寸事实，否则面板与导出对不上。
		m, err := eng.Inspect(data)
		if err != nil {
			t.Fatalf("%s 结构：%v", info.Display, err)
		}
		if m.Width != bm.Meta.Width || m.Height != bm.Meta.Height {
			t.Errorf("%s：Inspect %dx%d 而 Decode %dx%d", info.Display, m.Width, m.Height, bm.Meta.Width, bm.Meta.Height)
		}
	}
}

func TestWebPHasNoEncoder(t *testing.T) {
	var eng spi.Codec
	for _, c := range NewFlatEngines() {
		if c.Name() == "webp-ximage" {
			eng = c
		}
	}
	if eng == nil {
		t.Fatal("webp 引擎没装配")
	}
	if eng.Supports(spi.CapEncode, spi.FormatWebP) {
		t.Error("x/image 没有 WebP 编码器，能力表里不能有这一格——它会让面板给出一个写时炸的选项")
	}
	if !eng.Supports(spi.CapDecode, spi.FormatWebP) || !eng.Supports(spi.CapInspect, spi.FormatWebP) {
		t.Error("webp 的解码与结构两档必须登记")
	}
	if _, err := eng.Encode(&spi.Bitmap{Image: testImage(false)}, spi.EncodeOptions{}); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("Encode 该报 ErrUnsupportedCap，得 %v", err)
	}
	if got := eng.Detect([]byte("RIFF\x04\x00\x00\x00WEBPVP8 ")); got != spi.FormatWebP {
		t.Errorf("Detect=%q", got)
	}
}

func TestDecodeGateRunsBeforeAllocating(t *testing.T) {
	var calls int
	// 头部报一个 100000² 的尺寸：闸门必须在库函数按它建缓冲之前就关掉。
	eng := stubCodec("stub-png", spi.FormatPNG, image.Config{Width: 100000, Height: 100000, ColorModel: color.RGBAModel},
		func() (image.Image, error) { return image.NewNRGBA(image.Rect(0, 0, 1, 1)), nil }, &calls)
	calls = 0
	if _, err := eng.Decode([]byte("whatever"), spi.DecodeOptions{}); !errors.Is(err, spi.ErrTooLarge) {
		t.Errorf("体量闸没拦住：%v", err)
	}
	if calls != 1 {
		t.Errorf("只该调用 DecodeConfig 一次，解像素那步不能发生，实际 %d 次", calls)
	}
	// 头部本身就坏：报损坏，且不去碰像素。
	calls = 0
	bad := stubCodec("stub-bad", spi.FormatPNG, image.Config{}, func() (image.Image, error) {
		return nil, errors.New("不该走到这里")
	}, &calls)
	bad.config = func(io.Reader) (image.Config, error) {
		calls++
		return image.Config{}, errors.New("半个头")
	}
	if _, err := bad.Decode(nil, spi.DecodeOptions{}); !errors.Is(err, spi.ErrCorrupt) {
		t.Errorf("坏头部该报损坏：%v", err)
	}
	if calls != 1 {
		t.Errorf("坏头部不该再解像素，实际 %d 次", calls)
	}
}

func TestInspectNeverDecodesPixels(t *testing.T) {
	var calls int
	eng := stubCodec("stub-inspect", spi.FormatPNG, image.Config{Width: 7, Height: 5},
		func() (image.Image, error) { return nil, errors.New("inspect 不许解像素") }, &calls)
	calls = 0
	m, err := eng.Inspect(nil)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("Inspect 只该碰头部，实际 %d 次", calls)
	}
	if m.Width != 7 || m.Height != 5 {
		t.Errorf("尺寸得自 DecodeConfig：%+v", m)
	}
	if m.BitDepth != 8 || m.HasAlpha {
		t.Errorf("不解像素就只能按 8 位不透明报：%+v", m)
	}
	if !strings.Contains(strings.Join(m.Warnings, "|"), "inspect 不解像素") {
		t.Errorf("这条近似必须以告警出现，不能静默：%v", m.Warnings)
	}
}

func TestDecodeNormalizesOffsetSubImage(t *testing.T) {
	var calls int
	// 库里返回带画布偏移的子图（多帧文档的第二帧起）时：搬回 (0,0) 并记账。
	sub := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	sub.SetNRGBA(0, 0, color.NRGBA{R: 99, G: 99, B: 99, A: 255}) // 画布上别的格子，不该被当成这一帧
	sub.SetNRGBA(1, 1, color.NRGBA{R: 5, G: 6, B: 7, A: 255})    // 这一帧唯一有内容的那格，落在 (1,1)
	off := sub.SubImage(image.Rect(1, 1, 2, 2))                  // Bounds()=(1,1)-(2,2)，Pix 切到自己的左上角
	eng := stubCodec("stub-off", spi.FormatPNG, image.Config{Width: 1, Height: 1}, func() (image.Image, error) {
		return off, nil
	}, &calls)
	calls = 0
	bm, err := eng.Decode(nil, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if bm.Image.Bounds() != (image.Rect(0, 0, 1, 1)) {
		t.Errorf("偏移没归零：%v", bm.Image.Bounds())
	}
	if !strings.Contains(strings.Join(bm.Meta.Warnings, "|"), "已按左上角归零") {
		t.Errorf("归零这件事必须可见：%v", bm.Meta.Warnings)
	}
	if got := color.NRGBAModel.Convert(bm.Image.At(0, 0)); got != (color.NRGBA{R: 5, G: 6, B: 7, A: 255}) {
		t.Errorf("搬回来的像素变了：%v", got)
	}
}

func TestDepthAndAlpha(t *testing.T) {
	opaque := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	opaque.SetNRGBA(0, 0, color.NRGBA{1, 2, 3, 255})
	opaque.SetNRGBA(1, 0, color.NRGBA{4, 5, 6, 255})
	trans := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	trans.SetNRGBA(0, 0, color.NRGBA{1, 2, 3, 255})
	trans.SetNRGBA(1, 0, color.NRGBA{4, 5, 6, 254})
	// image/png 会把不带 alpha 的图也解成 RGBA（全 255）：只看布局会报出假告警。
	premul := image.NewRGBA(image.Rect(0, 0, 2, 1))
	premul.Set(0, 0, color.NRGBA{1, 2, 3, 10}) // Set 会预乘：A 槽是 10
	premul.Set(1, 0, color.NRGBA{4, 5, 6, 255})
	g64 := image.NewNRGBA64(image.Rect(0, 0, 1, 1))
	g64.SetNRGBA64(0, 0, color.NRGBA64{1, 2, 3, 0xffff})
	r64 := image.NewRGBA64(image.Rect(0, 0, 1, 1))
	r64.Set(0, 0, color.NRGBA64{1, 2, 3, 0xffff})
	pal := image.NewPaletted(image.Rect(0, 0, 2, 1), color.Palette{color.NRGBA{1, 2, 3, 255}, color.NRGBA{4, 5, 6, 0}})
	pal.SetColorIndex(0, 0, 0)
	pal.SetColorIndex(1, 0, 0)
	for _, tc := range []struct {
		name      string
		img       image.Image
		wantDepth int
		wantAlpha bool
	}{
		{"NRGBA 全不透明", opaque, 8, false},
		{"NRGBA 一格半透", trans, 8, true},
		{"RGBA 预乘带 alpha", premul, 8, true},
		{"Gray8", image.NewGray(image.Rect(0, 0, 1, 1)), 8, false},
		{"Gray16", image.NewGray16(image.Rect(0, 0, 1, 1)), 16, false},
		{"NRGBA64", g64, 16, false},
		{"RGBA64 不透明", r64, 16, false},
		// 零初始化的 RGBA64 是「全透的黑」，不是「不透明的黑」。
		{"RGBA64 零初始化", image.NewRGBA64(image.Rect(0, 0, 1, 1)), 16, true},
		{"调色板全不透明", pal, 8, false},
		// 认不出的布局按 8 位报：报 0 位会让上层把一张好图读成损坏。
		{"矩形为空的 NRGBA", image.NewNRGBA(image.Rectangle{}), 8, false},
	} {
		d, a := depthAndAlpha(tc.img)
		if d != tc.wantDepth || a != tc.wantAlpha {
			t.Errorf("%s：得 (%d,%v)，应为 (%d,%v)", tc.name, d, a, tc.wantDepth, tc.wantAlpha)
		}
	}
	// 调色板里挂一个透明索引：走的是逐像素 At 那条路，也得真判出来。
	pal.SetColorIndex(1, 0, 1)
	if _, a := depthAndAlpha(pal); !a {
		t.Error("透明调色板项必须算「带透明」")
	}
	// 直读 Pix 那两条路的步进：换行按 Stride、换列按 4，两者都会单独漏掉一类格子。
	// 画布是 4×2，取 (1,0)-(3,1) 这块子图——它的 Stride(16) 比自身宽度乘 4(8) 大，
	// 所以「一路按 4 走到底」会读到右边的邻居，而「每行只看第一格」会漏掉子图的列 1。
	full := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for y := 0; y < 2; y++ { // 零初始化的 NRGBA 是「全透的黑」，先铺成不透明才谈得上漏看
		for x := 0; x < 4; x++ {
			full.SetNRGBA(x, y, color.NRGBA{R: 40, G: 40, B: 40, A: 255})
		}
	}
	subOf := func() *image.NRGBA {
		s := full.SubImage(image.Rect(1, 0, 3, 1))
		m, ok := s.(*image.NRGBA)
		if !ok {
			t.Fatalf("子图类型 %T：直读 Pix 那条路根本没被走到", s)
		}
		return m
	}
	if hasNonOpaque(subOf()) {
		t.Error("全不透明的子图被判成带透明")
	}
	full.SetNRGBA(3, 0, color.NRGBA{R: 9, G: 9, B: 9, A: 128}) // 子图外那格
	if hasNonOpaque(subOf()) {
		t.Error("步进没按 Stride 走：把子图右边的邻居读进来了")
	}
	full.SetNRGBA(3, 0, color.NRGBA{R: 9, G: 9, B: 9, A: 255})
	full.SetNRGBA(2, 0, color.NRGBA{R: 9, G: 9, B: 9, A: 128}) // 子图的最后一列
	if !hasNonOpaque(subOf()) {
		t.Error("透明格在第二列就被漏掉：每行只查第一格的话，半透明 PNG 会被报成不透明")
	}
}

func TestFlattenOnto(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	src.SetNRGBA(0, 0, color.NRGBA{R: 10, G: 20, B: 200, A: 128})
	src.SetNRGBA(1, 0, color.NRGBA{R: 0, G: 0, B: 0, A: 0})
	out := flattenOnto(src, spi.RGB{R: 255, G: 255, B: 255})
	// a=128 压白底：out = (c*128 + 255*127 + 127)/255，即 255−(255−c)·128/255。
	// (10,20,200) → (132,137,227)；换一种写法核对过：132.02/137.04/227.39 的浮点值，整数版只多一个 +127 的舍入。
	if got := out.NRGBAAt(0, 0); got != (color.NRGBA{R: 132, G: 137, B: 227, A: 255}) {
		t.Errorf("半透明压白底：%v", got)
	}
	if got := out.NRGBAAt(1, 0); got != (color.NRGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Errorf("全透格应完全换成底色：%v", got)
	}
	if out.Bounds() != (image.Rect(0, 0, 2, 1)) {
		t.Errorf("输出必须从 (0,0) 起：%v", out.Bounds())
	}
	// 不透明格原样保留：压底色不该改动已经看得见的内容。
	full := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	full.SetNRGBA(0, 0, color.NRGBA{1, 2, 3, 255})
	if got := flattenOnto(full, spi.RGB{R: 9, G: 9, B: 9}).NRGBAAt(0, 0); got != (color.NRGBA{R: 1, G: 2, B: 3, A: 255}) {
		t.Errorf("不透明格被改了：%v", got)
	}
}

func TestEncodeMatteOnlyWhenTargetCannotHoldAlpha(t *testing.T) {
	// 一张全透的黑图：不压底色就会被 stdlib 直接丢 alpha，导出图凭空一块黑。
	ghost := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	ghost.SetNRGBA(0, 0, color.NRGBA{R: 0, G: 0, B: 0, A: 0})
	for _, tc := range []struct {
		name string
		o    spi.EncodeOptions
		want color.NRGBA
	}{
		{"JPEG 默认压白底", spi.EncodeOptions{}, color.NRGBA{255, 255, 255, 255}},
		{"JPEG 指定底色", spi.EncodeOptions{Background: &spi.RGB{R: 0, G: 0, B: 255}}, color.NRGBA{0, 0, 255, 255}},
	} {
		eng := engineByName(t, "jpeg-stdlib")
		data, err := eng.Encode(&spi.Bitmap{Image: ghost}, tc.o)
		if err != nil {
			t.Fatalf("%s：%v", tc.name, err)
		}
		bm, err := eng.Decode(data, spi.DecodeOptions{})
		if err != nil {
			t.Fatalf("%s 回解：%v", tc.name, err)
		}
		got := color.NRGBAModel.Convert(bm.Image.At(0, 0)).(color.NRGBA)
		// JPEG 是有损的，比色只比「哪一边赢」，不比逐位相等。
		for i, c := range []int{int(got.R), int(got.G), int(got.B)} {
			want := []int{int(tc.want.R), int(tc.want.G), int(tc.want.B)}[i]
			if abs(c-want) > 12 {
				t.Errorf("%s：通道 %d 得 %d，离期望 %d 太远", tc.name, i, c, want)
			}
		}
	}
	// PNG 存得下 alpha：不该多此一举压底色（压了就等于把用户的透明图毁在编码前）。
	pngEng := engineByName(t, "png-stdlib")
	data, err := pngEng.Encode(&spi.Bitmap{Image: ghost}, spi.EncodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	bm, err := pngEng.Decode(data, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(bm.Image.At(0, 0)).(color.NRGBA); got.A != 0 {
		t.Errorf("PNG 的透明被压掉了：%v", got)
	}
	// 一张本来就没有透明的图：不许冒出「透明通道会被丢掉」的假告警。
	if _, a := depthAndAlpha(testImage(false)); a {
		t.Error("全 255 alpha 不该判成带透明")
	}
	// BMP 这一档量的是登记表那句「本实现写得出的 BMP 存不下透明」不是文案：
	// x/image 的编码器一律写 40 字节的头，而它自己的读取器对那种头把 alpha 一律当 0xFF，
	// 所以不压底色的话，(10,10,200,128) 会以 (10,10,200) 的裸 RGB 落进一个没人读的字节里。
	bmpEng := engineByName(t, "bmp-ximage")
	bdata, err := bmpEng.Encode(&spi.Bitmap{Image: testImage(true)}, spi.EncodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	bbm, err := bmpEng.Decode(bdata, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(bbm.Image.At(1, 0)); got != (color.NRGBA{R: 132, G: 132, B: 227, A: 255}) {
		t.Errorf("BMP 里的半透明格应压成白底上的 (132,132,227)，得 %v", got)
	}
	if info, _ := spi.InfoOf(spi.FormatBMP); info.HasAlpha {
		t.Error("BMP 的 HasAlpha 必须为假：为真就会跳过压底色这一步")
	}
}

func TestEncodeQualityAndCompressionKnobs(t *testing.T) {
	// 旋钮必须真生效：面板上给了旋钮、产物却没变化，是「用户以为调过了」那一类现场。
	src := testImage(false)
	pngEng := engineByName(t, "png-stdlib")
	lo, err := pngEng.Encode(&spi.Bitmap{Image: src}, spi.EncodeOptions{PNGCompressionLevel: 0})
	if err != nil {
		t.Fatal(err)
	}
	hi, err := pngEng.Encode(&spi.Bitmap{Image: src}, spi.EncodeOptions{PNGCompressionLevel: 9})
	if err != nil {
		t.Fatal(err)
	}
	if len(lo) <= len(hi) {
		t.Errorf("0 档（不压）产物 %d 字节，9 档 %d 字节：旋钮没生效", len(lo), len(hi))
	}
	mid, err := pngEng.Encode(&spi.Bitmap{Image: src}, spi.EncodeOptions{PNGCompressionLevel: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(mid) > len(lo) {
		t.Errorf("中间档落进默认档，得 %d > %d", len(mid), len(lo))
	}
	jpgEng := engineByName(t, "jpeg-stdlib")
	worst, err := jpgEng.Encode(&spi.Bitmap{Image: src}, spi.EncodeOptions{JPEGQuality: 5})
	if err != nil {
		t.Fatal(err)
	}
	best, err := jpgEng.Encode(&spi.Bitmap{Image: src}, spi.EncodeOptions{JPEGQuality: 98})
	if err != nil {
		t.Fatal(err)
	}
	if len(worst) >= len(best) {
		t.Errorf("JPEG 质量旋钮没生效：%d ≥ %d", len(worst), len(best))
	}
	for _, q := range []int{0, -3, 101, 9999} {
		def, err := jpgEng.Encode(&spi.Bitmap{Image: src}, spi.EncodeOptions{JPEGQuality: q})
		if err != nil {
			t.Fatalf("越界质量 %d 也该能编码：%v", q, err)
		}
		want, err := jpgEng.Encode(&spi.Bitmap{Image: src}, spi.EncodeOptions{JPEGQuality: 90})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(def, want) {
			t.Errorf("越界质量 %d 应退回 90 档，产物却不同（%d vs %d 字节）", q, len(def), len(want))
		}
	}
}

func TestEncodeEmptyAndNilInputs(t *testing.T) {
	eng := engineByName(t, "gif-stdlib")
	if _, err := eng.Encode(nil, spi.EncodeOptions{}); !errors.Is(err, spi.ErrCorrupt) {
		t.Errorf("空位图该报损坏：%v", err)
	}
	if _, err := eng.Encode(&spi.Bitmap{}, spi.EncodeOptions{}); !errors.Is(err, spi.ErrCorrupt) {
		t.Errorf("位图里没有像素也该报损坏：%v", err)
	}
	// 空矩形不是错误：产物仍是合法文件，回解得到 0×0。
	data, err := eng.Encode(&spi.Bitmap{Image: image.NewNRGBA(image.Rectangle{})}, spi.EncodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := eng.Detect(data); got != spi.FormatGIF {
		t.Errorf("空图产物不是 GIF：%q", got)
	}
}

func TestFlatDetectUsesSharedMagicTable(t *testing.T) {
	// 每一档只认领自己那枚魔数：认错了就会拿 PNG 解码器去解 GIF。
	heads := map[spi.Format][]byte{
		spi.FormatPNG:  []byte("\x89PNG\r\n\x1a\n"),
		spi.FormatJPEG: []byte("\xFF\xD8\xFF\xE0"),
		spi.FormatGIF:  []byte("GIF89a"),
		spi.FormatBMP:  []byte("BM\x00\x00"),
		spi.FormatTIFF: []byte("II*\x00"),
		spi.FormatWebP: []byte("RIFF\x04\x00\x00\x00WEBPVP8 "),
	}
	for _, eng := range NewFlatEngines() {
		own := eng.Formats()[0]
		for f, head := range heads {
			want := spi.Format("")
			if f == own {
				want = f
			}
			if got := eng.Detect(head); got != want {
				t.Errorf("%s 看 %s 的头部得 %q，应为 %q", eng.Name(), f, got, want)
			}
		}
	}
}

func TestRealFormatsDecodeMetadataPaths(t *testing.T) {
	// 四档真库各产一份产物（不经本包的 Encode），只问结构与像素，不碰 flat_meta（那边有专用例）。
	for _, tc := range []struct {
		name string
		enc  func(image.Image) ([]byte, error)
	}{
		{"png-stdlib", func(m image.Image) ([]byte, error) {
			var b bytes.Buffer
			if err := png.Encode(&b, m); err != nil {
				return nil, err
			}
			return b.Bytes(), nil
		}},
		{"bmp-ximage", func(m image.Image) ([]byte, error) {
			var b bytes.Buffer
			if err := bmp.Encode(&b, m); err != nil {
				return nil, err
			}
			return b.Bytes(), nil
		}},
		{"tiff-ximage", func(m image.Image) ([]byte, error) {
			var b bytes.Buffer
			if err := tiff.Encode(&b, m, &tiff.Options{Compression: tiff.Deflate, Predictor: true}); err != nil {
				return nil, err
			}
			return b.Bytes(), nil
		}},
		{"gif-stdlib", func(m image.Image) ([]byte, error) {
			var b bytes.Buffer
			if err := gif.Encode(&b, m, nil); err != nil {
				return nil, err
			}
			return b.Bytes(), nil
		}},
	} {
		eng := engineByName(t, tc.name)
		src := testImage(false)
		data, err := tc.enc(src)
		if err != nil {
			t.Fatalf("%s：%v", tc.name, err)
		}
		bm, err := eng.Decode(data, spi.DecodeOptions{})
		if err != nil {
			t.Fatalf("%s：%v", tc.name, err)
		}
		if bm.Meta.Width != 3 || bm.Meta.Height != 2 {
			t.Errorf("%s 尺寸 %+v", tc.name, bm.Meta)
		}
		if bm.Meta.BitDepth != 8 {
			t.Errorf("%s 位深 %d", tc.name, bm.Meta.BitDepth)
		}
		if _, err := eng.Inspect(data); err != nil {
			t.Errorf("%s 结构：%v", tc.name, err)
		}
	}
}

func engineByName(t *testing.T, name string) spi.Codec {
	t.Helper()
	for _, c := range NewFlatEngines() {
		if c.Name() == name {
			return c
		}
	}
	t.Fatalf("没有名为 %s 的实现", name)
	return nil
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
