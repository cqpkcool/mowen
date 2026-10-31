// 函数式 API 的判据：后缀优先、魔数兜底且兜底必须留痕，往盘上写的两条入口都建目录。
//
// 这层存在的理由就是「顺序只钉一次」，所以这里量的全是顺序与落盘：
// 取后缀→查表→失败再读文件头→选实现→写文件，每一步走错都会在用户文件上表现成
// 「这个格式不支持」或「转出来打不开」，而现场查不动是哪一步漏了。
package imgproc

import (
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

func testBitmap() *spi.Bitmap {
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(200 - x*40), G: 30, B: uint8(20 + y*90), A: 255})
		}
	}
	return &spi.Bitmap{Image: img, Meta: spi.Meta{Width: 3, Height: 2, BitDepth: 8}}
}

// encodeToBytes 用出厂注册表造一份真实文件字节：夹具必须由被验的那条链产出，
// 自己拿 png.Encode 抄一份的话，「编码器写坏了」这类问题在这层永远测不到。
func encodeToBytes(t *testing.T, format spi.Format) []byte {
	t.Helper()
	data, err := Default().Encode(testBitmap(), format, spi.EncodeOptions{})
	if err != nil {
		t.Fatalf("造 %s 夹具失败：%v", format, err)
	}
	return data
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSupportedFormatsIsTheSPITable(t *testing.T) {
	got, want := SupportedFormats(), spi.AllFormats
	if len(got) != len(want) {
		t.Fatalf("格式全集条数 %d，spi 那边是 %d：错误文案与面板会各说一套", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("第 %d 档顺序不对：%q vs %q", i, got[i], want[i])
		}
	}
}

func TestReadFileUsesExtensionBeforeMagic(t *testing.T) {
	path := writeFile(t, "a.png", encodeToBytes(t, spi.FormatPNG))

	m, err := InspectFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if m.Format != spi.FormatPNG || m.Width != 3 || m.Height != 2 {
		t.Errorf("结构：%+v", m)
	}
	// 后缀认得就不该有「按文件头判」那条留痕：有了说明兜底抢了正路。
	// inspect 那句「不解像素」是这一档操作本身的性质，与格式怎么定出来的无关，不归这里管。
	if strings.Contains(warnText(m.Warnings), "按文件头判") {
		t.Errorf("后缀能定格式时不该有魔数留痕：%v", m.Warnings)
	}

	b, err := DecodeFile(path, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if b.Meta.Format != spi.FormatPNG || b.Meta.Codec == "" {
		t.Errorf("位图记账：%+v", b.Meta)
	}
	if w, h := b.Size(); w != 3 || h != 2 {
		t.Errorf("位图尺寸：%d×%d", w, h)
	}
	// 别名后缀（.jfif 之类）走的是同一张表：写侧认得的，读侧必须也认得。
	jpgPath := writeFile(t, "b.jfif", encodeToBytes(t, spi.FormatJPEG))
	jm, err := InspectFile(jpgPath)
	if err != nil {
		t.Fatalf(".jfif 没被认出来：%v", err)
	}
	if jm.Format != spi.FormatJPEG {
		t.Errorf(".jfif 得 %q", jm.Format)
	}
}

func TestReadFileFallsBackToMagicAndSaysSo(t *testing.T) {
	// 一个叫 data.bin 的文件被当成 PNG 打开是真实场景，这条事实必须进告警——
	// 否则「格式哪来的」在事后查不动，而选中的实现可能与后缀原本想指的格式不同。
	png := encodeToBytes(t, spi.FormatPNG)
	path := writeFile(t, "data.bin", png)

	m, err := InspectFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if m.Format != spi.FormatPNG {
		t.Errorf("兜底没生效：%q", m.Format)
	}
	if !strings.Contains(warnText(m.Warnings), "按文件头判") {
		t.Errorf("魔数兜底没留痕：%v", m.Warnings)
	}

	b, err := DecodeFile(path, spi.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warnText(b.Meta.Warnings), "按文件头判") {
		t.Errorf("DecodeFile 的告警丢了：%v", b.Meta.Warnings)
	}

	// 两头都不认：报在文件上，且点名是哪个文件。
	junk := writeFile(t, "notes.txt", []byte("just text, no image"))
	if _, err := InspectFile(junk); !errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Errorf("纯文本该报不支持格式：%v", err)
	} else if !strings.Contains(err.Error(), "notes.txt") {
		t.Errorf("错误里没点名文件：%v", err)
	}
	// 比头部还短的文件不许 panic，也不许被认成任何格式。
	if _, err := DecodeFile(writeFile(t, "tiny.png.bin", []byte("ab")), spi.DecodeOptions{}); !errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Errorf("两字节文件该报不支持格式：%v", err)
	}
}

func TestMismatchedExtensionIsNotSilentlyReinterpreted(t *testing.T) {
	// 后缀说了算：把 JPEG 存成 .png 时报错，而不是「换个格式解出来给你」。
	// 静默改判会让用户拿到一个后缀与内容永远不符的文件，下次打开还是坏的。
	path := writeFile(t, "a.png", encodeToBytes(t, spi.FormatJPEG))
	_, err := DecodeFile(path, spi.DecodeOptions{})
	if err == nil {
		t.Fatal("内容与后缀不符时不许成功返回")
	}
	if errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Errorf("这是内容对不上，不是格式不认识：%v", err)
	}
	if !strings.Contains(err.Error(), "png-stdlib") {
		t.Errorf("错误里要点名实际用了谁：%v", err)
	}
}

func TestMissingFileErrorNamesThePath(t *testing.T) {
	ghost := filepath.Join(t.TempDir(), "gone.png")
	for name, run := range map[string]func() error{
		"InspectFile": func() error { _, err := InspectFile(ghost); return err },
		"DecodeFile":  func() error { _, err := DecodeFile(ghost, spi.DecodeOptions{}); return err },
		"ConvertFile": func() error {
			_, err := ConvertFile(ghost, ghost+".jpg", spi.DecodeOptions{}, spi.EncodeOptions{})
			return err
		},
		"ReadPSD": func() error { _, err := ReadPSD(ghost, spi.DecodeOptions{}); return err },
	} {
		err := run()
		if err == nil {
			t.Errorf("%s 读不存在的文件却成功了", name)
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s 丢了底层错误：%v", name, err)
		}
		if !strings.Contains(err.Error(), "gone.png") {
			t.Errorf("%s 的错误里没路径：%v", name, err)
		}
	}
}

func TestEncodeFileResolvesTargetByExtension(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "sub", "2x", "out.jpg")
	if err := EncodeFile(testBitmap(), dst, spi.EncodeOptions{JPEGQuality: 70}); err != nil {
		t.Fatal(err)
	}
	// 目录不存在必须自己建出来：导出到 out/2x/xxx.png 是真实用法。
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("没建目录：%v", err)
	}
	if got := spi.Detect(data); got != spi.FormatJPEG {
		t.Errorf("按后缀 .jpg 写出来的实际是 %q", got)
	}
	m, err := InspectFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if m.Format != spi.FormatJPEG || m.Width != 3 {
		t.Errorf("回读：%+v", m)
	}
}

func TestEncodeFileFallsBackToSourceFormat(t *testing.T) {
	b := testBitmap()
	b.Meta.Format = spi.FormatPNG
	dst := filepath.Join(t.TempDir(), "noext")
	if err := EncodeFile(b, dst, spi.EncodeOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := spi.Detect(mustRead(t, dst)); got != spi.FormatPNG {
		t.Errorf("后缀定不出格式时该沿用源格式，实际写了 %q", got)
	}

	// 两头都没有：报错，而不是拿某个默认格式写出去。
	blind := filepath.Join(t.TempDir(), "out.dat")
	if err := EncodeFile(testBitmap(), blind, spi.EncodeOptions{}); !errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Errorf("无后缀又无源格式该报错：%v", err)
	}

	// 目标格式认识但本机写不出：ErrUnsupportedCap，解法是换格式。
	if err := EncodeFile(testBitmap(), filepath.Join(t.TempDir(), "out.webp"), spi.EncodeOptions{}); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("webp 没有编码器：%v", err)
	}
}

func TestConvertFileWritesAndReportsWhatWasLost(t *testing.T) {
	src := writeFile(t, "src.png", encodeToBytes(t, spi.FormatPNG))
	dst := filepath.Join(t.TempDir(), "out", "sub", "dst.jpeg")
	conv, err := ConvertFile(src, dst, spi.DecodeOptions{}, spi.EncodeOptions{JPEGQuality: 80})
	if err != nil {
		t.Fatal(err)
	}
	if conv.Format != spi.FormatJPEG {
		t.Errorf("目标记成了 %q", conv.Format)
	}
	if conv.Source == nil || conv.Source.Format != spi.FormatPNG {
		t.Errorf("没带源的结构事实：%+v", conv.Source)
	}
	// 有损这件事必须在动手前就写进告警，调用方才谈得上「要不要压底色重跑一次」。
	if !strings.Contains(warnText(conv.Warnings), "有损编码") {
		t.Errorf("保真告警缺席：%v", conv.Warnings)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("ConvertFile 没建输出目录：%v", err)
	}
	if got := spi.Detect(data); got != spi.FormatJPEG {
		t.Errorf("产物实际是 %q", got)
	}
	if string(data) != string(conv.Data) {
		t.Error("落盘的字节与返回的产物不是同一份")
	}
}

func TestConvertFileRejectsTargetThatExtensionCannotName(t *testing.T) {
	src := writeFile(t, "src.png", encodeToBytes(t, spi.FormatPNG))
	dst := filepath.Join(t.TempDir(), "photo.dat")
	conv, err := ConvertFile(src, dst, spi.DecodeOptions{}, spi.EncodeOptions{})
	if !errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Fatalf("后缀定不出格式该报错：%v", err)
	}
	// 报错就要给出可操作的解法：点名能写的后缀，且不列写不出的那几档。
	msg := err.Error()
	if !strings.Contains(msg, "photo.dat") {
		t.Errorf("错误里没点名目标：%v", err)
	}
	for _, want := range []string{"png", "jpg", "gif", "bmp", "tif"} {
		if !strings.Contains(msg, want) {
			t.Errorf("提示里少了写得出的 %q：%v", want, err)
		}
	}
	for _, bad := range []string{"psd", "psb", "webp"} {
		if strings.Contains(msg, bad) {
			t.Errorf("提示让用户改成 %q——那一档本机压根写不出来：%v", bad, err)
		}
	}
	if conv != nil {
		t.Errorf("报错不该带回产物：%+v", conv)
	}
	// 静默产出一张「转了个寂寞」的 PSD 是最坏形状：文件必须压根没被创建。
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("目标后缀不认时不许往盘上写：%v", err)
	}
	// 源是坏的（内容对不上后缀）也一样不许留下半个文件。
	bad := writeFile(t, "bad.png", []byte("\x89PNG\r\n\x1a\n"+strings.Repeat("\x00", 40)))
	if _, err := ConvertFile(bad, filepath.Join(t.TempDir(), "ok.jpg"), spi.DecodeOptions{}, spi.EncodeOptions{}); err == nil {
		t.Error("截断的 PNG 该报错")
	}
}

func TestConvertFileCarriesMagicWarningLast(t *testing.T) {
	// 源靠魔数认出：那条留痕要排在告警里，且排在「这次会丢什么」之后——
	// 用户先要知道丢了什么，再知道我们凭什么选的格式。
	src := writeFile(t, "photo.bin", encodeToBytes(t, spi.FormatPNG))
	dst := filepath.Join(t.TempDir(), "photo.jpeg")
	conv, err := ConvertFile(src, dst, spi.DecodeOptions{}, spi.EncodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	last := conv.Warnings[len(conv.Warnings)-1]
	if !strings.Contains(last, "按文件头判") {
		t.Errorf("魔数留痕没排在最后：%v", conv.Warnings)
	}
	if !strings.Contains(last, "photo.bin") {
		t.Errorf("留痕没点名文件：%v", last)
	}
}

// TestWritableExtsMatchesEncodeCells 提示清单必须与注册表的编码格同源：
// 列进提示的每一个后缀都得真的写得出来，写得出的每一档也都必须出现在提示里。
// 两头都对不上时，用户照报错改一次还是会撞墙。
func TestWritableExtsMatchesEncodeCells(t *testing.T) {
	exts := writableExts()
	if len(exts) == 0 {
		t.Fatal("提示清单是空的：后缀判不出格式时报错里一个可用后缀都不列")
	}
	for _, e := range exts {
		dst := filepath.Join(t.TempDir(), "hint."+e)
		if err := EncodeFile(testBitmap(), dst, spi.EncodeOptions{}); err != nil {
			t.Errorf("提示里列了 .%s，实际写不出来：%v", e, err)
			continue
		}
		// 后缀与格式标识不同名（.jpg 对应 jpeg、.tif 对应 tiff），要经表换算再比。
		if got := spi.Detect(mustRead(t, dst)); got != spi.FormatOfExt(spi.Ext(e)) {
			t.Errorf("提示里的 .%s 写出来实际是 %q", e, got)
		}
	}
	for _, f := range spi.AllFormats {
		if _, err := Default().Pick(spi.CapEncode, f); err != nil {
			continue
		}
		pe := spi.PreferredExt(f)
		found := false
		for _, e := range exts {
			found = found || e == pe
		}
		if !found {
			t.Errorf("%s 写得出来却没进提示：%v", f, exts)
		}
	}
}

func TestConvertBytesMatchesConvertFile(t *testing.T) {
	// 内存那条与盘上那条必须走同一段代码：转出来的字节逐字节相同才算同一套选路。
	src := writeFile(t, "src.png", encodeToBytes(t, spi.FormatPNG))
	fromFile, err := ConvertFile(src, filepath.Join(t.TempDir(), "x.jpeg"), spi.DecodeOptions{}, spi.EncodeOptions{JPEGQuality: 60})
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	fromBytes, err := ConvertBytes(body, spi.FormatPNG, spi.FormatJPEG, spi.DecodeOptions{}, spi.EncodeOptions{JPEGQuality: 60})
	if err != nil {
		t.Fatal(err)
	}
	if string(fromFile.Data) != string(fromBytes.Data) {
		t.Errorf("两条入口产物不同：盘上 %d 字节，内存 %d 字节", len(fromFile.Data), len(fromBytes.Data))
	}
	if strings.Join(fromBytes.Warnings, "|") != strings.Join(convWarningsWithoutMagic(fromFile.Warnings), "|") {
		t.Errorf("告警对不上：盘上 %v / 内存 %v", fromFile.Warnings, fromBytes.Warnings)
	}
}

func TestReadPSDIsForPSDOnly(t *testing.T) {
	// 非 PSD 传进来必须报 ErrUnsupportedFormat，而不是「解出来但 Layers 是空的」——
	// 后者会让调用方以为这份文件真的没有图层。
	pngPath := writeFile(t, "a.png", encodeToBytes(t, spi.FormatPNG))
	if _, err := ReadPSD(pngPath, spi.DecodeOptions{}); !errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Errorf("PNG 走 PSD 入口：%v", err)
	} else if !strings.Contains(err.Error(), "8BPS") {
		t.Errorf("错误没说为什么：%v", err)
	}
	if _, err := ReadPSDBytes([]byte("no header at all"), spi.DecodeOptions{}); !errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Errorf("短字节走 PSD 入口：%v", err)
	}
	// 头部是 8BPS 就归 PSD 引擎判：后缀一律不看。
	// 这里给的是截断文档，报错必须来自引擎（ErrCorrupt）而不是这层的格式闸——
	// 那才证明「分层读取器真的挂上了并且被调到」。
	trunc := append([]byte("8BPS\x00\x01"), make([]byte, 40)...)
	_, err := ReadPSDBytes(trunc, spi.DecodeOptions{})
	if err == nil {
		t.Fatal("截断的 PSD 该报错")
	}
	if errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Errorf("这条该由引擎报损坏，不该被格式闸拦下：%v", err)
	}
	if !errors.Is(err, spi.ErrCorrupt) {
		t.Errorf("引擎报的不是损坏哨兵：%v", err)
	}
	psdNamed := writeFile(t, "photo.psd", trunc)
	if _, err := ReadPSD(psdNamed, spi.DecodeOptions{}); errors.Is(err, spi.ErrUnsupportedFormat) {
		t.Errorf("文件入口也不看后缀：%v", err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// convWarningsWithoutMagic 去掉盘上那条独有的「按文件头判」留痕，用于与内存那条比告警。
func convWarningsWithoutMagic(ws []string) []string {
	var out []string
	for _, w := range ws {
		if !strings.Contains(w, "按文件头判") {
			out = append(out, w)
		}
	}
	return out
}

func warnText(ws []string) string {
	return strings.Join(ws, "|")
}
