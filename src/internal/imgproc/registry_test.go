// 注册表的判据：回退顺序、三态错误各归各位、结构性拒绝要短路、面板那张表的顺序。
//
// 这里一律用假实现：要量的是「选路与记账」这条骨架，而不是某一档格式解得对不对
// （格式本身在 impl 包各有专用例）。假实现能把失败时机与调用次序摊开，真实现做不到。
package imgproc

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// fakeCodec 一台可按格子点名的实现。每个钩子都可以留空，留空即「这一档操作我压根不支持」。
type fakeCodec struct {
	*spi.BaseCodec
	format  spi.Format
	log     *[]string
	decode  func([]byte, spi.DecodeOptions) (*spi.Bitmap, error)
	encode  func(*spi.Bitmap, spi.EncodeOptions) ([]byte, error)
	inspect func([]byte) (*spi.Meta, error)
	magic   []byte // Detect 认领的签名前缀
	magicAs spi.Format
}

func newFake(t *testing.T, name string, f spi.Format, log *[]string, caps ...spi.Capability) *fakeCodec {
	t.Helper()
	return &fakeCodec{
		BaseCodec: spi.NewBaseCodec(name, []spi.Format{f}, caps, nil),
		format:    f,
		log:       log,
	}
}

func (c *fakeCodec) mark() {
	if c.log != nil {
		*c.log = append(*c.log, c.Name())
	}
}

func (c *fakeCodec) Detect(head []byte) spi.Format {
	if len(c.magic) > 0 && bytes.HasPrefix(head, c.magic) {
		return c.magicAs
	}
	return ""
}

func (c *fakeCodec) Decode(data []byte, o spi.DecodeOptions) (*spi.Bitmap, error) {
	c.mark()
	if c.decode == nil {
		return nil, spi.UnsupportedCap(spi.CapDecode, c.format)
	}
	return c.decode(data, o)
}

func (c *fakeCodec) Encode(b *spi.Bitmap, o spi.EncodeOptions) ([]byte, error) {
	c.mark()
	if c.encode == nil {
		return nil, spi.UnsupportedCap(spi.CapEncode, c.format)
	}
	return c.encode(b, o)
}

func (c *fakeCodec) Inspect(data []byte) (*spi.Meta, error) {
	c.mark()
	if c.inspect == nil {
		return nil, spi.UnsupportedCap(spi.CapInspect, c.format)
	}
	return c.inspect(data)
}

// fakeLayered 一台带分层读取器的实现：Layered() 只认这种。
type fakeLayered struct {
	*fakeCodec
}

func (c *fakeLayered) ReadDocument(data []byte, o spi.DecodeOptions) (*spi.Document, error) {
	c.mark()
	return spi.NewDocument(data, c, spi.Meta{LayerCount: 2}, nil, nil), nil
}

func (c *fakeLayered) LayerImage(data []byte, index int, o spi.DecodeOptions) (*spi.Bitmap, error) {
	c.mark()
	return &spi.Bitmap{Image: image.NewNRGBA(image.Rect(0, 0, 1, 1))}, nil
}

func bitmapWith(warnings ...string) (*spi.Bitmap, error) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	return &spi.Bitmap{Image: img, Meta: spi.Meta{Width: 2, Height: 2, Warnings: warnings}}, nil
}

func TestPickKeepsRegistrationOrderAndFallsBack(t *testing.T) {
	var log []string
	r := NewRegistry()
	first := newFake(t, "first", spi.FormatPNG, &log, spi.CapDecode)
	first.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) {
		return nil, spi.Corrupt("第一个实现解不动这份")
	}
	second := newFake(t, "second", spi.FormatPNG, &log, spi.CapDecode)
	second.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) { return bitmapWith() }
	r.Register(spi.CapDecode, spi.FormatPNG, first)
	r.Register(spi.CapDecode, spi.FormatPNG, second)

	cands, err := r.Pick(spi.CapDecode, spi.FormatPNG)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 || cands[0].Name() != "first" || cands[1].Name() != "second" {
		t.Fatalf("回退顺序被改了：%v", names(cands))
	}

	b, err := r.Decode([]byte("data"), spi.FormatPNG, spi.DecodeOptions{})
	if err != nil {
		t.Fatalf("第二个实现该接住：%v", err)
	}
	if strings.Join(log, " → ") != "first → second" {
		t.Errorf("回退链必须真的挨个试过：%v", log)
	}
	// Meta.Codec 是这条链存在的理由：两次转换结果不同时，唯一的线索就是这次实际用了谁。
	if b.Meta.Codec != "second" {
		t.Errorf("Meta.Codec 记账记错了：%q", b.Meta.Codec)
	}
	if b.Meta.Format != spi.FormatPNG {
		t.Errorf("Meta.Format 没落账：%q", b.Meta.Format)
	}

	// 全都失败：错误里要点名试过谁、最后一次的错是什么，且仍带着 ErrCorrupt 的哨兵。
	log = nil
	r2 := NewRegistry()
	r2.Register(spi.CapDecode, spi.FormatPNG, first)
	if _, err := r2.Decode(nil, spi.FormatPNG, spi.DecodeOptions{}); !errors.Is(err, spi.ErrCorrupt) {
		t.Errorf("全链失败也该保住原哨兵：%v", err)
	} else if !strings.Contains(err.Error(), "first") {
		t.Errorf("错误里没点名试过的实现：%v", err)
	}
}

func TestPickShortCircuitsOnStructuralRejection(t *testing.T) {
	// 「这档操作这个格式压根不支持」换下一个实现也不会变，所以必须短路；
	// 而「这份文件坏了」不该短路。两种失败混在一起，回退链就变成了一次次白试。
	var log []string
	r := NewRegistry()
	bad := newFake(t, "bad", spi.FormatPNG, &log, spi.CapDecode)
	bad.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) {
		return nil, spi.UnsupportedCap(spi.CapDecode, spi.FormatPNG)
	}
	next := newFake(t, "next", spi.FormatPNG, &log, spi.CapDecode)
	next.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) { return bitmapWith() }
	r.Register(spi.CapDecode, spi.FormatPNG, bad)
	r.Register(spi.CapDecode, spi.FormatPNG, next)

	if _, err := r.Decode(nil, spi.FormatPNG, spi.DecodeOptions{}); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("结构性拒绝该原样上抛：%v", err)
	}
	if strings.Join(log, ",") != "bad" {
		t.Errorf("短路之后不许再试下一个：%v", log)
	}
}

func TestPickThreeErrorShapes(t *testing.T) {
	var log []string
	r := NewRegistry()
	off := &fakeCodec{
		BaseCodec: spi.NewBaseCodec("offline", []spi.Format{spi.FormatTIFF}, []spi.Capability{spi.CapDecode},
			func() bool { return false }),
		format: spi.FormatTIFF, log: &log,
		decode: func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) { return bitmapWith() },
	}
	r.Register(spi.CapDecode, spi.FormatTIFF, off)

	// 一：格式整族不认识——解法是换格式。
	if _, err := r.Pick(spi.CapDecode, "heic"); !errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Errorf("未登记的格式该报 ErrUnsupportedFormat：%v", err)
	}
	// 二：格式认识、这一档没实现——解法也是换操作。
	if _, err := r.Pick(spi.CapEncode, spi.FormatPNG); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("空格子该报 ErrUnsupportedCap：%v", err)
	}
	// 三：实现存在但本机跑不起来——解法是补引擎，文案必须与前两者不同。
	_, err := r.Pick(spi.CapDecode, spi.FormatTIFF)
	if !errors.Is(err, spi.ErrCodecUnavailable) {
		t.Errorf("不可用的实现该报 ErrCodecUnavailable：%v", err)
	}
	if !strings.Contains(err.Error(), "offline") {
		t.Errorf("错误里要列出是谁不可用：%v", err)
	}
	if _, err := r.Decode(nil, spi.FormatTIFF, spi.DecodeOptions{}); !errors.Is(err, spi.ErrCodecUnavailable) {
		t.Errorf("Decode 不许把「不可用」翻译成「解码失败」：%v", err)
	}
}

func TestRegisterAllMountsSelfReportedCellsOnly(t *testing.T) {
	// 工厂遍历笛卡尔积、实现自报覆盖哪些格子。抄一份清单就多一次抄错的机会，
	// 所以这里量的是「挂载结果恰好等于 Supports 说的话」。
	var log []string
	c := newFake(t, "png-only", spi.FormatPNG, &log, spi.CapDecode, spi.CapInspect)
	r := NewRegistry()
	r.RegisterAll(c, []spi.Capability{spi.CapDecode, spi.CapEncode, spi.CapInspect}, spi.AllFormats)

	for _, cap := range []spi.Capability{spi.CapDecode, spi.CapInspect} {
		if cands, err := r.Pick(cap, spi.FormatPNG); err != nil || len(cands) != 1 {
			t.Errorf("%s/png 该有一格：%v / %v", cap, err, names(cands))
		}
	}
	if _, err := r.Pick(spi.CapEncode, spi.FormatPNG); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("Supports 没说的格子不许被挂上：%v", err)
	}
	for _, f := range spi.AllFormats {
		if f == spi.FormatPNG {
			continue
		}
		if _, err := r.Pick(spi.CapDecode, f); !errors.Is(err, spi.ErrUnsupportedCap) {
			t.Errorf("%s 也被挂上了：一台只管 PNG 的实现越界了", f)
		}
	}
}

func TestRegisterSameNameIsIdempotent(t *testing.T) {
	var log []string
	c := newFake(t, "png", spi.FormatPNG, &log, spi.CapDecode)
	c.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) { return bitmapWith() }
	r := NewRegistry()
	for i := 0; i < 3; i++ {
		r.Register(spi.CapDecode, spi.FormatPNG, c)
	}
	cands, err := r.Pick(spi.CapDecode, spi.FormatPNG)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Errorf("装配被调用两次不该把回退链变长：%v", names(cands))
	}
}

func TestRegistryKeepsImplementationsOwnCodecName(t *testing.T) {
	// 实现自己写了 Meta.Codec（例如 PSD 那台按档位报了 psd-native）时不许被覆盖，
	// 但 Format 一律按调用方要的那档落账——面板按 Format 分组。
	var log []string
	r := NewRegistry()
	c := newFake(t, "second", spi.FormatJPEG, &log, spi.CapDecode, spi.CapInspect)
	c.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) {
		b, err := bitmapWith()
		b.Meta.Codec = "inner-name"
		return b, err
	}
	c.inspect = func([]byte) (*spi.Meta, error) {
		return &spi.Meta{Codec: "inner-name", Width: 2, Height: 2}, nil
	}
	r.RegisterAll(c, []spi.Capability{spi.CapDecode, spi.CapInspect}, []spi.Format{spi.FormatJPEG})
	b, err := r.Decode(nil, spi.FormatJPEG, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if b.Meta.Codec != "inner-name" || b.Meta.Format != spi.FormatJPEG {
		t.Errorf("Decode 记账：%+v", b.Meta)
	}
	m, err := r.Inspect(nil, spi.FormatJPEG)
	if err != nil {
		t.Fatal(err)
	}
	if m.Codec != "inner-name" || m.Format != spi.FormatJPEG {
		t.Errorf("Inspect 记账：%+v", m)
	}
}

// TestConvertOrdersSourceWarningsThenFidelity 转换的产物、告警顺序与两头各走一次选路。
func TestConvertOrdersSourceWarningsThenFidelity(t *testing.T) {
	var log []string
	r := NewRegistry()
	src := newFake(t, "png-dec", spi.FormatPNG, &log, spi.CapDecode)
	src.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) {
		return bitmapWith("源图自带的一条告警")
	}
	r.Register(spi.CapDecode, spi.FormatPNG, src)
	dst := newFake(t, "jpeg-enc", spi.FormatJPEG, &log, spi.CapEncode)
	dst.encode = func(*spi.Bitmap, spi.EncodeOptions) ([]byte, error) { return []byte("jpeg-bytes"), nil }
	r.Register(spi.CapEncode, spi.FormatJPEG, dst)

	conv, err := r.Convert([]byte("src"), spi.FormatPNG, spi.FormatJPEG, spi.DecodeOptions{}, spi.EncodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(conv.Data) != "jpeg-bytes" || conv.Format != spi.FormatJPEG {
		t.Errorf("产物：%q / %q", conv.Data, conv.Format)
	}
	// 告警顺序：源解码时的在前、转换本身会丢的在后——调用方按这个顺序念给用户。
	joined := strings.Join(conv.Warnings, "|")
	if !strings.HasPrefix(joined, "源图自带的一条告警") {
		t.Errorf("源告警必须排在最前：%v", conv.Warnings)
	}
	if !strings.Contains(joined, "JPEG 是有损编码") {
		t.Errorf("保真告警缺席：%v", conv.Warnings)
	}
	if conv.Source == nil || conv.Source.Width != 2 {
		t.Errorf("Conversion 没带上源的结构事实：%+v", conv.Source)
	}
	if strings.Join(log, ",") != "png-dec,jpeg-enc" {
		t.Errorf("调用次序：%v", log)
	}
}

func TestConvertRefusesTargetWithoutEncoder(t *testing.T) {
	var log []string
	r := NewRegistry()
	src := newFake(t, "png-dec", spi.FormatPNG, &log, spi.CapDecode)
	src.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) { return bitmapWith() }
	r.Register(spi.CapDecode, spi.FormatPNG, src)
	// webp 在本机只有解码一格：转过去必须撞在 ErrUnsupportedCap 上，而不是产出一半的文件。
	dec := newFake(t, "webp-dec", spi.FormatWebP, &log, spi.CapDecode)
	dec.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) { return bitmapWith() }
	r.Register(spi.CapDecode, spi.FormatWebP, dec)

	conv, err := r.Convert(nil, spi.FormatPNG, spi.FormatWebP, spi.DecodeOptions{}, spi.EncodeOptions{})
	if !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Fatalf("目标没有编码器时该报 ErrUnsupportedCap：%v", err)
	}
	if conv != nil {
		t.Errorf("报错就不该带回产物：%+v", conv)
	}
	// 目标那格先定：一次实现调用都不该发生（解像素是整条链上最贵的一步）。
	if len(log) != 0 {
		t.Errorf("定不出目标编码器就不该动手：%v", log)
	}
}

func TestLayeredOnlyForImplementationsThatSaySo(t *testing.T) {
	var log []string
	r := NewRegistry()
	plain := newFake(t, "flat", spi.FormatPNG, &log, spi.CapDecode)
	plain.decode = func([]byte, spi.DecodeOptions) (*spi.Bitmap, error) { return bitmapWith() }
	r.Register(spi.CapDecode, spi.FormatPNG, plain)
	if _, ok := r.Layered(spi.FormatPNG); ok {
		t.Error("扁平实现不该被当成有图层：取到的 Layered 会在一句「这个格式没有图层」上撒谎")
	}
	psd := &fakeLayered{fakeCodec: newFake(t, "psd", spi.FormatPSD, &log, spi.CapDecode)}
	r.Register(spi.CapDecode, spi.FormatPSD, psd)
	l, ok := r.Layered(spi.FormatPSD)
	if !ok {
		t.Fatal("PSD 该取得分层读取器")
	}
	doc, err := l.ReadDocument(nil, spi.DecodeOptions{})
	if err != nil || doc == nil {
		t.Fatalf("ReadDocument：%v", err)
	}
	// 分层读取器取到的是「一份文档」这件事，得能在文档上逐层取像素。
	if _, err := doc.LayerImage(0); err != nil {
		t.Errorf("Document.LayerImage：%v", err)
	}
	// 没有任何实现的格式：取不到，不是一句错误。
	if _, ok := r.Layered(spi.FormatGIF); ok {
		t.Error("没登记的格式不该有图层")
	}
}

func TestResolveFormatPrefersExtOverMagic(t *testing.T) {
	var log []string
	r := NewRegistry()
	png := newFake(t, "png", spi.FormatPNG, &log, spi.CapDecode)
	png.magic, png.magicAs = []byte("\x89PNG\r\n\x1a\n"), spi.FormatPNG
	jpg := newFake(t, "jpeg", spi.FormatJPEG, &log, spi.CapDecode)
	jpg.magic, jpg.magicAs = []byte("\xFF\xD8\xFF"), spi.FormatJPEG
	r.RegisterAll(png, []spi.Capability{spi.CapDecode}, []spi.Format{spi.FormatPNG})
	r.RegisterAll(jpg, []spi.Capability{spi.CapDecode}, []spi.Format{spi.FormatJPEG})

	if f, via := r.ResolveFormat("a.png", jpg.magic); f != spi.FormatPNG || via != "ext" {
		t.Errorf("后缀优先：得 %q/%q", f, via)
	}
	if f, via := r.ResolveFormat("data.bin", png.magic); f != spi.FormatPNG || via != "magic" {
		t.Errorf("后缀不认时该用文件头兜底：得 %q/%q", f, via)
	}
	if f, via := r.ResolveFormat("data.bin", []byte("谁都不认")); f != "" || via != "" {
		t.Errorf("两头都不认该如实回空：%q/%q", f, via)
	}
	// 后缀哪怕带着不认识的名字，只要认得 .jpg 就走 ext，不去碰魔数。
	if f, via := r.ResolveFormat("weird.name.jpg", png.magic); f != spi.FormatJPEG || via != "ext" {
		t.Errorf("多段后缀判错：得 %q/%q", f, via)
	}
}

func TestDetectByMagicOnlyAsksRegisteredEngines(t *testing.T) {
	// 兜底只问「本机能选路的格式」：一台没挂上解码格子的实现，不该让 data.bin 被认成它的格式。
	var log []string
	r := NewRegistry()
	png := newFake(t, "png", spi.FormatPNG, &log, spi.CapInspect) // 只挂 inspect，不挂 decode
	png.magic, png.magicAs = []byte("\x89PNG\r\n\x1a\n"), spi.FormatPNG
	r.RegisterAll(png, []spi.Capability{spi.CapInspect}, []spi.Format{spi.FormatPNG})
	if got := r.detectByMagic(png.magic); got != spi.FormatPNG {
		t.Errorf("Inspect 一格也该被兜底问到：%q", got)
	}

	r2 := NewRegistry()
	r2.Register(spi.CapEncode, spi.FormatPNG, png) // 只有编码格
	if got := r2.detectByMagic(png.magic); got != "" {
		t.Errorf("没挂解码/结构两档的实现不该参与兜底：%q", got)
	}
}

func TestMatrixFollowsFormatTableAndDropsUnavailable(t *testing.T) {
	r := NewDefault()
	cells := r.Matrix()
	if len(cells) == 0 {
		t.Fatal("出厂注册表的 Matrix 是空的：面板会一片白")
	}
	// 顺序必须跟 AllFormats（psd 第一格），不是格式名的字母序。
	seen := map[spi.Format]int{}
	for i, c := range cells {
		if at, ok := seen[c.Format]; !ok {
			seen[c.Format] = i
		} else if at > i {
			t.Errorf("%s 的三格被打散了：%+v", c.Format, cells)
		}
	}
	order := make([]spi.Format, 0, len(seen))
	for _, f := range spi.AllFormats {
		if _, ok := seen[f]; ok {
			order = append(order, f)
		}
	}
	got := make([]spi.Format, 0, len(seen))
	prev := -1
	for _, c := range cells {
		if seen[c.Format] == prev {
			continue
		}
		prev = seen[c.Format]
		got = append(got, c.Format)
	}
	if strings.Join(fmtFormats(got), ",") != strings.Join(fmtFormats(order), ",") {
		t.Errorf("Matrix 的顺序 %v，应按 AllFormats 的 %v", fmtFormats(got), fmtFormats(order))
	}
	if got[0] != spi.FormatPSD {
		t.Errorf("面板第一格应为 PSD，得 %q", got[0])
	}
	for _, c := range cells {
		if len(c.Engines) == 0 {
			t.Errorf("%s/%s 这格挂过实现却一个可用引擎都没报：矩阵会给出一个点了没反应的选项", c.Format, c.Cap)
		}
	}
	// webp 只有读的两格：编码那格整条缺席才对，面板上多一个写入口就是假选项。
	for _, c := range cells {
		if c.Format == spi.FormatWebP && c.Cap == spi.CapEncode {
			t.Error("webp 的编码格不该出现在 Matrix 里")
		}
	}

	// 不可用的实现不进面板：Matrix 报的是「现在点了会成」的那几枚。
	var log2 []string
	off := &fakeCodec{
		BaseCodec: spi.NewBaseCodec("gone", []spi.Format{spi.FormatGIF}, []spi.Capability{spi.CapDecode},
			func() bool { return false }),
		format: spi.FormatGIF, log: &log2,
	}
	r2 := NewRegistry()
	r2.Register(spi.CapDecode, spi.FormatGIF, off)
	on := newFake(t, "here", spi.FormatGIF, &log2, spi.CapDecode)
	r2.Register(spi.CapDecode, spi.FormatGIF, on)
	for _, c := range r2.Matrix() {
		if c.Format == spi.FormatGIF && c.Cap == spi.CapDecode {
			if strings.Join(c.Engines, ",") != "here" {
				t.Errorf("Matrix 把不可用的实现也列出来了：%v", c.Engines)
			}
		}
	}
	// 只剩不可用实现的那格：Engines 为空，等于这一格没有可用引擎。
	r3 := NewRegistry()
	r3.Register(spi.CapDecode, spi.FormatGIF, off)
	for _, c := range r3.Matrix() {
		if c.Format == spi.FormatGIF && len(c.Engines) != 0 {
			t.Errorf("全不可用的格子不该报出引擎：%v", c.Engines)
		}
	}
}

func fmtFormats(fs []spi.Format) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		out = append(out, string(f))
	}
	return out
}

func names(cs []spi.Codec) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Name())
	}
	return out
}
