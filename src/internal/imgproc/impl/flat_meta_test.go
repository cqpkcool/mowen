// 头部元数据的判据：DPI 换算的方向、块链/段链在哪儿停、「块在但读不出」必须留下话。
//
// 插块用的底座一律是真库产出的 PNG/JPEG，而不是手写文件：
// 手写的夹具会和读侧共享同一个错（我把 pHYs 拼歪，读侧照着歪读，两边一起绿）。
package impl

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

const pngSignature = "\x89PNG\r\n\x1a\n"

// zlibBlock 造一段 zlib 压缩体，iCCP 与「剖面过大」两条用例都要用。
func zlibBlock(t *testing.T, b []byte) []byte {
	t.Helper()
	out := new(bytes.Buffer)
	w := zlib.NewWriter(out)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func warnText(m *spi.Meta) string { return strings.Join(m.Warnings, "|") }

// pngChunk 拼一枚合法的 PNG 块：长度+类型+正文+CRC（CRC 覆盖类型与正文）。
func pngChunk(t *testing.T, kind string, body []byte) []byte {
	t.Helper()
	h := crc32.NewIEEE()
	if _, err := h.Write(append([]byte(kind), body...)); err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 8)
	binary.BigEndian.PutUint32(head[:4], uint32(len(body)))
	copy(head[4:], kind)
	crc := make([]byte, 4)
	binary.BigEndian.PutUint32(crc, h.Sum32())
	return append(append(head, body...), crc...)
}

// pngWithChunks 拿一张 1×1 的真 PNG，把给定的块插在 IHDR 之后。
//
// 插在 IHDR 之后而不是文件尾：那样「遇到 IEND 就停」那条读法根本没被走到。
func pngWithChunks(t *testing.T, chunks ...[]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := pngEncode(&b, image.NewNRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	const afterIHDR = 8 + 4 + 4 + 13 + 4 // 签名+长度+类型+IHDR 正文+CRC
	data := b.Bytes()
	if len(data) < afterIHDR || !bytes.HasPrefix(data[12:16], []byte("IHDR")) {
		t.Fatalf("夹具不是预期的 PNG 形状：%x", data[:min(16, len(data))])
	}
	out := append([]byte{}, data[:afterIHDR]...)
	for _, c := range chunks {
		out = append(out, c...)
	}
	return append(out, data[afterIHDR:]...)
}

// pngMetaBytes 一份「签名 + 若干块」的裸字节：只给 readPNGMeta 走链用，不必是真 PNG。
func pngMetaBytes(chunks ...[]byte) []byte {
	out := []byte(pngSignature)
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}

// physBody 一枚 pHYs 正文：横纵每米点数 + 单位字节。
func physBody(x, y uint32, unit uint8) []byte {
	b := make([]byte, 9)
	binary.BigEndian.PutUint32(b[0:4], x)
	binary.BigEndian.PutUint32(b[4:8], y)
	b[8] = unit
	return b
}

// readPNG 直接在块链上读元数据：不经过库，夹具就能只由「我要量的那几枚块」组成。
func readPNG(t *testing.T, chunks ...[]byte) spi.Meta {
	t.Helper()
	var meta spi.Meta
	readPNGMeta(pngMetaBytes(chunks...), &meta)
	return meta
}

// jpegSegment 一枚 JPEG 段：FF marker + 长度（含自身两字节）+ 正文。
func jpegSegment(marker byte, body []byte) []byte {
	out := []byte{0xFF, marker, byte((len(body) + 2) >> 8), byte(len(body) + 2)}
	return append(out, body...)
}

// jpegMetaBytes 一份「SOI + 若干段」的裸字节，够 readJPEGMeta 走段链。
func jpegMetaBytes(segs ...[]byte) []byte {
	out := []byte{0xFF, 0xD8}
	for _, s := range segs {
		out = append(out, s...)
	}
	return out
}

// jpegWithSegments 拿一张真 JPEG，把给定的段接在 SOI 之后：走真解码器时用它。
func jpegWithSegments(t *testing.T, segs ...[]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 50}); err != nil {
		t.Fatal(err)
	}
	data := b.Bytes()
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		t.Fatal("夹具不是 JPEG")
	}
	out := append([]byte{}, data[:2]...)
	for _, s := range segs {
		out = append(out, s...)
	}
	return append(out, data[2:]...)
}

func TestPNGDPIConvertsPerMeterToPerInch(t *testing.T) {
	// 72 DPI 在 pHYs 里是 2834.64→2835 每米，300 DPI 是 11811.0→11811，120 DPI 是 4724。
	// 这条用例要杀的是「拿倒数换算」：×39.37 会得出 11 万 DPI，看着像文件坏了而不是我们读歪了。
	for _, tc := range []struct {
		ppm  uint32
		want float64
	}{
		{2835, 72},
		{11811, 300},
		{4724, 120},
	} {
		meta := readPNG(t, pngChunk(t, "pHYs", physBody(tc.ppm, tc.ppm, 1)))
		if math.Abs(meta.DPI-tc.want) > 0.02 {
			t.Errorf("%d 每米应读成约 %v DPI，得 %v", tc.ppm, tc.want, meta.DPI)
		}
		if len(meta.Warnings) != 0 {
			t.Errorf("%d 每米：读得出来的数不该附告警：%v", tc.ppm, meta.Warnings)
		}
	}
	// 没有 pHYs 是常态：安静地留 0（否则每张截图都带一条废话）。
	if meta := readPNG(t); meta.DPI != 0 || len(meta.Warnings) != 0 {
		t.Errorf("干净 PNG：DPI=%v 告警=%v", meta.DPI, meta.Warnings)
	}
}

func TestPNGDPIExplainsWhatItCouldNotUse(t *testing.T) {
	// DPI 留 0 与「文件根本没记」在上层是同一个值，但用户要问的是「导出图为什么变了尺寸」——
	// 这两种情况的答案不同，所以「块在、话读不出」必须逐条点名。
	for _, tc := range []struct {
		name   string
		body   []byte
		needle string
	}{
		{"单位是纵横比", physBody(2835, 2835, 0), "单位是 0"},
		{"单位没定义", physBody(2835, 2835, 7), "单位是 7"},
		{"有一维是 0", physBody(0, 2835, 1), "一维是 0"},
		{"块被截断", physBody(2835, 2835, 1)[:5], "只有 5 字节"},
	} {
		meta := readPNG(t, pngChunk(t, "pHYs", tc.body))
		if meta.DPI != 0 {
			t.Errorf("%s：读不出的单位不许留下一个像真数的 DPI：%v", tc.name, meta.DPI)
		}
		if !strings.Contains(warnText(&meta), tc.needle) {
			t.Errorf("%s：告警里没出现 %q，实际 %v", tc.name, tc.needle, meta.Warnings)
		}
	}
	// 横纵不同：横向照记，但「纵向被压平」这件事要说出来。
	meta := readPNG(t, pngChunk(t, "pHYs", physBody(2835, 5669, 1)))
	if math.Abs(meta.DPI-71.989) > 0.02 {
		t.Errorf("横纵不同仍要记下横向值，得 %v", meta.DPI)
	}
	if !strings.Contains(warnText(&meta), "横纵 DPI 不同") {
		t.Errorf("缺纵横不等的告警：%v", meta.Warnings)
	}
}

func TestPNGICCProfile(t *testing.T) {
	profile := []byte("fake ICC profile bytes — 假剖面，只量块链")
	ok := append([]byte("sRGB"), 0, 0)
	meta := readPNG(t, pngChunk(t, "iCCP", append(ok, zlibBlock(t, profile)...)))
	if !bytes.Equal(meta.ICC, profile) {
		t.Errorf("iCCP 往返丢了剖面：%q", meta.ICC)
	}
	if len(meta.Warnings) != 0 {
		t.Errorf("读得出剖面就不该记告警：%v", meta.Warnings)
	}

	// 压缩方法非 0：规范没定义这种剖面，读不出要留下话，不能静默当「这文件没有 ICC」。
	meta = readPNG(t, pngChunk(t, "iCCP", append(append([]byte("sRGB"), 0, 9), profile...)))
	if meta.ICC != nil {
		t.Error("方法 9 的剖面不该被收下")
	}
	if !strings.Contains(warnText(&meta), "压缩方法 9") {
		t.Errorf("缺一条说得清为什么的告警：%v", meta.Warnings)
	}

	// zlib 流是坏的：解压失败要点名，否则上层以为「ICC 天生为空」。
	meta = readPNG(t, pngChunk(t, "iCCP", append(append([]byte("sRGB"), 0, 0), 0x78, 0x9C, 0x00)))
	if meta.ICC != nil {
		t.Error("坏流不该产出剖面")
	}
	if !strings.Contains(warnText(&meta), "解压失败") {
		t.Errorf("坏 zlib 流必须点名：%v", meta.Warnings)
	}

	// 名字与压缩方法之间没有 NUL 分界：整块读不动。
	meta = readPNG(t, pngChunk(t, "iCCP", []byte("no-nul-here")))
	if !strings.Contains(warnText(&meta), "没有「名字+NUL+压缩方法」那处分界") {
		t.Errorf("缺分界的 iCCP 必须点名：%v", meta.Warnings)
	}
}

func TestPNGICCBombIsRefused(t *testing.T) {
	// 解压炸弹的同一条闸：一段能膨胀到 17MB 的 zlib 流必须在被收下之前拒掉，并点名是哪条闸。
	fat := make([]byte, maxICCBytes+1<<20)
	body := append([]byte("sRGB"), 0, 0)
	body = append(body, zlibBlock(t, fat)...)
	meta := readPNG(t, pngChunk(t, "iCCP", body))
	if meta.ICC != nil {
		t.Errorf("超限剖面不该被收下（%d 字节）", len(meta.ICC))
	}
	if !strings.Contains(warnText(&meta), "超过") {
		t.Errorf("体量闸的开火要看得见：%v", meta.Warnings)
	}
}

func TestPNGBlockChainStops(t *testing.T) {
	good := pngChunk(t, "pHYs", physBody(11811, 11811, 1))
	iend := pngChunk(t, "IEND", nil)

	// IEND 之后再塞一枚 pHYs：走到 IEND 就该收手，尾部杂字节不许改口。
	meta := readPNG(t, good, iend, pngChunk(t, "pHYs", physBody(1, 1, 1)))
	if math.Abs(meta.DPI-299.9994) > 0.01 {
		t.Errorf("IEND 之后的杂块改了 DPI：%v（告警 %v）", meta.DPI, meta.Warnings)
	}

	// 声明长度超出盘上实有的字节：链在此断掉，之前读到的照旧算数。
	lying := append([]byte{0, 0, 0, 100}, []byte("IDAT")...)
	lying = append(lying, bytes.Repeat([]byte{7}, 10)...)
	meta = readPNG(t, good, lying)
	if math.Abs(meta.DPI-299.9994) > 0.01 {
		t.Errorf("后面的块坏了，不该把已经读到的 DPI 也带走：%v", meta.DPI)
	}

	// 签名不在文件头：整条链不读，且要说清楚「不是没有元数据，是没读」。
	var m spi.Meta
	readPNGMeta([]byte(pngSignature)[8:], &m)
	if m.DPI != 0 {
		t.Errorf("签名错位还读出了 DPI：%v", m.DPI)
	}
	if !strings.Contains(warnText(&m), "PNG 签名不在文件头") {
		t.Errorf("缺签名要点名：%v", m.Warnings)
	}
}

// jfifBody 一枚 JFIF APP0 正文：标识 + 版本(2) + 密度单位 + 横纵密度。
func jfifBody(unit byte, density uint16) []byte {
	body := append([]byte("JFIF\x00"), 1, 2) // 版本 1.02
	body = append(body, unit)
	v := make([]byte, 4)
	binary.BigEndian.PutUint16(v[0:2], density)
	binary.BigEndian.PutUint16(v[2:4], density)
	return append(body, v...)
}

func TestJPEGDensityUnits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		unit   byte
		dens   uint16
		want   float64
		needle string
	}{
		{"每英寸原样", 1, 300, 300, ""},
		{"每厘米换算", 2, 100, 254, ""}, // 100/厘米＝254/英寸
		{"只有纵横比", 0, 1, 0, "只记了像素纵横比"},
		{"没定义的单位", 6, 300, 0, "密度单位是 6"},
	} {
		var meta spi.Meta
		readJPEGMeta(jpegMetaBytes(jpegSegment(0xE0, jfifBody(tc.unit, tc.dens))), &meta)
		if math.Abs(meta.DPI-tc.want) > 0.001 {
			t.Errorf("%s：DPI 得 %v，应为 %v", tc.name, meta.DPI, tc.want)
		}
		if tc.needle != "" && !strings.Contains(warnText(&meta), tc.needle) {
			t.Errorf("%s：缺告警 %q，实际 %v", tc.name, tc.needle, meta.Warnings)
		}
		if tc.needle == "" && len(meta.Warnings) != 0 {
			t.Errorf("%s：读得出的单位不该记告警：%v", tc.name, meta.Warnings)
		}
	}
	// 没有 JFIF 段（相机 EXIF 图常如此）：安静地留 0，不是 72。
	var meta spi.Meta
	readJPEGMeta(jpegMetaBytes(), &meta)
	if meta.DPI != 0 || len(meta.Warnings) != 0 {
		t.Errorf("干净 JPEG：DPI=%v 告警=%v", meta.DPI, meta.Warnings)
	}
}

// iccSegment 一枚 ICC_PROFILE 段：标识+NUL+序号+总数 之后就是剖面（共 14 字节的头）。
func iccSegment(seq, total byte, part []byte) []byte {
	head := append([]byte("ICC_PROFILE\x00"), seq, total)
	return jpegSegment(0xE2, append(head, part...))
}

func TestJPEGICCAndXMPSegments(t *testing.T) {
	// ICC_PROFILE 分两段写：Adobe 的写侧就是按序号递增排段的，读侧要按出现顺序接起来。
	head, tail := []byte("ICC-part-one|"), []byte("|ICC-part-two")
	xmpMark := "http://ns.adobe.com/xap/1.0/"
	xmp := jpegSegment(0xE1, []byte(xmpMark+"\x00<x:xmpmeta>hi</x:xmpmeta>"))
	var meta spi.Meta
	readJPEGMeta(jpegMetaBytes(iccSegment(1, 2, head), iccSegment(2, 2, tail), xmp), &meta)
	if want := append(bytes.Clone(head), tail...); !bytes.Equal(meta.ICC, want) {
		t.Errorf("分段 ICC 没接起来：%q", meta.ICC)
	}
	if string(meta.XMP) != "<x:xmpmeta>hi</x:xmpmeta>" {
		t.Errorf("XMP 该剥掉标记与那枚 NUL，得 %q", meta.XMP)
	}

	// 走真解码器：Inspect 与 Decode 必须给出同一份元数据，否则面板与导出各说一套。
	real := jpegWithSegments(t, iccSegment(1, 2, head), iccSegment(2, 2, tail), xmp, jpegSegment(0xE0, jfifBody(1, 96)))
	eng := engineByName(t, "jpeg-stdlib")
	m, err := eng.Inspect(real)
	if err != nil {
		t.Fatalf("Inspect：%v", err)
	}
	if m.DPI != 96 {
		t.Errorf("真通道读不到 JFIF 的 96 DPI：%v", m.DPI)
	}
	bm, err := eng.Decode(real, spi.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode：%v", err)
	}
	if !bytes.Equal(bm.Meta.ICC, m.ICC) || !bytes.Equal(bm.Meta.XMP, m.XMP) {
		t.Errorf("Decode 与 Inspect 的元数据不一致：ICC %q vs %q，XMP %q vs %q",
			bm.Meta.ICC, m.ICC, bm.Meta.XMP, m.XMP)
	}

	// 标记后没有 NUL：不许改口说「有 XMP」。
	var m2 spi.Meta
	readJPEGMeta(jpegMetaBytes(jpegSegment(0xE1, []byte(xmpMark+"no-nul"))), &m2)
	if len(m2.XMP) != 0 {
		t.Errorf("没有 NUL 分界的 XMP 段被收下了：%q", m2.XMP)
	}
	// 段长字段说剖面有 10 字节，盘上少了 8：整段不收。
	var m3 spi.Meta
	full := jpegMetaBytes(iccSegment(1, 1, []byte("0123456789")))
	readJPEGMeta(full[:len(full)-8], &m3)
	if len(m3.ICC) != 0 {
		t.Errorf("段长对不上实有字节时不该收下 ICC：%q", m3.ICC)
	}

	// 段链里出现顺序与序号不一致：按序号接，不按出现顺序接。
	var m4 spi.Meta
	readJPEGMeta(jpegMetaBytes(iccSegment(2, 2, tail), iccSegment(1, 2, head)), &m4)
	if want := append(bytes.Clone(head), tail...); !bytes.Equal(m4.ICC, want) {
		t.Errorf("乱序分段应按序号接成 %q，得 %q", want, m4.ICC)
	}

	// 声明 3 段只到 2 段：整份丢掉并点名——半份剖面会被颜色管理当成完整的一份解释，比没有更坏。
	var m5 spi.Meta
	readJPEGMeta(jpegMetaBytes(iccSegment(1, 3, head), iccSegment(2, 3, tail)), &m5)
	if len(m5.ICC) != 0 {
		t.Errorf("缺一段的 ICC 不该被收下：%q", m5.ICC)
	}
	if !strings.Contains(warnText(&m5), "序号排不齐") {
		t.Errorf("丢掉整份剖面这件事必须可见：%v", m5.Warnings)
	}
}

func TestJPEGSegmentChainStops(t *testing.T) {
	good := jpegSegment(0xE0, jfifBody(1, 96))

	// SOI 不在文件头：整条段链不读，且要点名「不是没有元数据，是没读」。
	var meta spi.Meta
	readJPEGMeta(append([]byte{0x00, 0x00}, good...), &meta)
	if meta.DPI != 0 {
		t.Errorf("缺 SOI 还读出了 DPI：%v", meta.DPI)
	}
	if !strings.Contains(warnText(&meta), "JPEG SOI 不在文件头") {
		t.Errorf("缺 SOI 要点名：%v", meta.Warnings)
	}

	// EOI 之后再塞一枚 JFIF：那属于尾部垃圾，不许覆盖已经读到的 96。
	var m2 spi.Meta
	readJPEGMeta(jpegMetaBytes(good, []byte{0xFF, 0xD9}, jpegSegment(0xE0, jfifBody(1, 1))), &m2)
	if m2.DPI != 96 {
		t.Errorf("EOI 之后的杂段改了 DPI：%v", m2.DPI)
	}

	// 段长写着 200 但盘上只有 5 个字节：链在此停住，已经读到的照旧算数。
	var m3 spi.Meta
	lying := append([]byte{0xFF, 0xE2, 0x00, 0xC8}, bytes.Repeat([]byte{'x'}, 5)...)
	readJPEGMeta(jpegMetaBytes(good, lying), &m3)
	if m3.DPI != 96 {
		t.Errorf("坏段不该把已经读到的 DPI 抹掉：%v", m3.DPI)
	}
	if len(m3.Warnings) != 0 {
		t.Errorf("已经读出来的数不必再附告警：%v", m3.Warnings)
	}
}

func TestFormatsWithoutHeaderReadersSaySo(t *testing.T) {
	// 四档在本机没有低成本的头部读法：如实记一条，而不是假装 0 DPI 或 72 DPI。
	for _, f := range []spi.Format{spi.FormatGIF, spi.FormatBMP, spi.FormatTIFF, spi.FormatWebP} {
		var meta spi.Meta
		applyHeaderMeta(f, nil, &meta)
		if meta.DPI != 0 {
			t.Errorf("%s 凭空有了 DPI：%v", f, meta.DPI)
		}
		if !strings.Contains(warnText(&meta), spi.DisplayName(f)+" 的 DPI/ICC 本实现不读") {
			t.Errorf("%s 缺「不读」那条告警：%v", f, meta.Warnings)
		}
	}
	// PSD/PSB 的元数据由 psd_codec 自己读（文件里现成有 ResolutionInfo 与图层资源），这里不该多嘴。
	// PNG/JPEG 不在这一档：它们走的就是上面这两个读取器，喂 nil 当然要报「签名不在文件头」。
	for _, f := range []spi.Format{spi.FormatPSD, spi.FormatPSB} {
		var meta spi.Meta
		applyHeaderMeta(f, nil, &meta)
		if len(meta.Warnings) != 0 {
			t.Errorf("%s 的元数据由各自的读取器负责，这里不该出现告警：%v", f, meta.Warnings)
		}
	}
}

func TestEngineProductsCarryNoImaginedDPI(t *testing.T) {
	// 各档自己产出的普通图：读回来必须是 0 DPI。兜底值（72/96）会伪装成文件里记过的数，
	// 于是「改过分辨率」和「从来没改过」在面板上长得一样。
	for _, name := range []string{"png-stdlib", "jpeg-stdlib", "gif-stdlib", "bmp-ximage", "tiff-ximage"} {
		eng := engineByName(t, name)
		src := image.NewNRGBA(image.Rect(0, 0, 4, 4))
		for y := 0; y < 4; y++ {
			for x := 0; x < 4; x++ {
				src.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 60), G: uint8(y * 60), B: 120, A: 255})
			}
		}
		data, err := eng.Encode(&spi.Bitmap{Image: src}, spi.EncodeOptions{})
		if err != nil {
			t.Fatalf("%s：%v", name, err)
		}
		m, err := eng.Inspect(data)
		if err != nil {
			t.Fatalf("%s Inspect：%v", name, err)
		}
		if m.DPI != 0 {
			t.Errorf("%s 的普通产物读出 DPI=%v", name, m.DPI)
		}
		if m.Width != 4 || m.Height != 4 {
			t.Errorf("%s 的尺寸：%+v", name, m)
		}
	}
}
