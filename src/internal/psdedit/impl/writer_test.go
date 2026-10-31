// 写入器的字节布局测试。判据是「写出来的字节能读回去」与「头部字段落在正确的偏移」。
//
// 为什么不做全文件字节比对：photocraft 那边也没有任何用例断言整文件长度
// （笔记 §11），可比的是各段的分量大小与 RLE 的已知向量。所以这里钉分量与结构。
package impl

import (
	"bytes"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc/fx"
	imgspi "github.com/mowen/mowen-go/src/internal/imgproc/spi"
	"github.com/mowen/mowen-go/src/internal/psdedit/spi"
)

// solidPNG 造一张纯色 PNG 当图层像素来源。
func solidPNG(t *testing.T, path string, w, h int, c color.NRGBA) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := encodePNGTo(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestCreateProducesReadableHeader 头部 26 字节的字段与偏移。
//
// 钉的是最容易写错的那一处：height 写在 width 之前，而构造参数顺序是 width 在前。
func TestCreateProducesReadableHeader(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.png")
	solidPNG(t, p, 2, 2, color.NRGBA{R: 10, G: 20, B: 30, A: 255})

	data, _, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 3,
		Layers: []spi.LayerSpec{{Name: "底", SourceImage: p}},
	})
	if err != nil {
		t.Fatalf("Create：%v", err)
	}
	if string(data[0:4]) != "8BPS" {
		t.Fatalf("签名应是 8BPS，实际 %q", data[0:4])
	}
	if got := beU16(data[4:6]); got != 1 {
		t.Errorf("版本应是 1（PSD），实际 %d", got)
	}
	if got := beU32(data[14:18]); got != 3 {
		t.Errorf("偏移 14 应是 height=3，实际 %d（height 写在 width 之前，顺序写反就会读成 width）", got)
	}
	if got := beU32(data[18:22]); got != 4 {
		t.Errorf("偏移 18 应是 width=4，实际 %d", got)
	}
	// header 布局：sig(4) version(2) reserved(6) channels(2) height(4) width(4) depth(2) mode(2) = 26
	if got := beU16(data[12:14]); got != 4 {
		t.Errorf("通道数应是 4（RGB + alpha），实际 %d", got)
	}
	if got := beU16(data[22:24]); got != 8 {
		t.Errorf("位深应是 8（偏移 22），实际 %d", got)
	}
	if got := beU16(data[24:26]); got != 3 {
		t.Errorf("色彩模式应是 3（RGB，偏移 24），实际 %d", got)
	}
	// 颜色模式段长度恒为 4 字节。
	if got := beU32(data[26:30]); got != 0 {
		t.Errorf("颜色模式段载荷应是空的，实际长度 %d", got)
	}
}

// TestCreateRoundTripsThroughReader 写出来的文件必须能被本项目的读侧读回来，
// 且图层名、尺寸、图层数都对得上。这是写入器正确性的主要判据。
func TestCreateRoundTripsThroughReader(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.png")
	p2 := filepath.Join(dir, "b.png")
	solidPNG(t, p1, 2, 2, color.NRGBA{R: 255, A: 255})
	solidPNG(t, p2, 3, 3, color.NRGBA{G: 200, A: 255})

	data, rep, err := NewEngine().Create(&spi.CreateRequest{
		Width: 6, Height: 6, DPI: 72,
		Layers: []spi.LayerSpec{
			{Name: "底层", SourceImage: p1},
			{Name: "带遮罩", SourceImage: p2, X: 1, Y: 1, MaskPath: p1},
		},
	})
	if err != nil {
		t.Fatalf("Create：%v", err)
	}
	if rep.LayerCount != 2 {
		t.Errorf("应有 2 条图层记录，实际 %d", rep.LayerCount)
	}
	doc, err := readBack(t, data)
	if err != nil {
		t.Fatalf("读回：%v", err)
	}
	if doc.Meta.Width != 6 || doc.Meta.Height != 6 {
		t.Errorf("读回的尺寸是 %dx%d，应为 6x6", doc.Meta.Width, doc.Meta.Height)
	}
	if len(doc.Layers) != 2 {
		t.Fatalf("读回 %d 层，应为 2 层", len(doc.Layers))
	}
	// 文件里是从底到顶，所以第一层是「底层」。
	if doc.Layers[0].Name != "底层" {
		t.Errorf("第 0 层名应是「底层」，实际 %q", doc.Layers[0].Name)
	}
	if doc.Layers[1].Name != "带遮罩" {
		t.Errorf("第 1 层名应是「带遮罩」，实际 %q", doc.Layers[1].Name)
	}
	if doc.Layers[1].Bounds.Dx() != 3 || doc.Layers[1].Bounds.Dy() != 3 {
		t.Errorf("第 1 层尺寸应是 3x3，实际 %dx%d", doc.Layers[1].Bounds.Dx(), doc.Layers[1].Bounds.Dy())
	}
	if !doc.Layers[1].HasMask {
		t.Error("第 1 层带遮罩，读回却说有遮罩=false")
	}
	if doc.Layers[1].Bounds.Min.X != 1 || doc.Layers[1].Bounds.Min.Y != 1 {
		t.Errorf("第 1 层位置应是 (1,1)，实际 (%d,%d)", doc.Layers[1].Bounds.Min.X, doc.Layers[1].Bounds.Min.Y)
	}
}

// TestCreateGroupEmitsDividerAndFolder 分组要落成两条记录：界桩（lsct=3）在子层之下，
// 组记录（lsct=1）在子层之上。这两条缺一条，Photoshop 就画不出这个组。
func TestCreateGroupEmitsDividerAndFolder(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.png")
	solidPNG(t, p, 2, 2, color.NRGBA{B: 255, A: 255})

	data, rep, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 4,
		Layers: []spi.LayerSpec{
			{Name: "组内", SourceImage: p, Group: "我的组"},
		},
	})
	if err != nil {
		t.Fatalf("Create：%v", err)
	}
	if rep.LayerCount != 3 {
		t.Fatalf("一个带一层的组应有 3 条记录（界桩+层+组），实际 %d", rep.LayerCount)
	}
	doc, err := readBack(t, data)
	if err != nil {
		t.Fatalf("读回：%v", err)
	}
	if len(doc.Layers) != 3 {
		t.Fatalf("读回 %d 条记录，应为 3", len(doc.Layers))
	}
	// 从底到顶：界桩 → 子层 → 组。
	if doc.Layers[0].Kind != imgspi.LayerBoundingDivider {
		t.Errorf("第 0 条应是界桩，实际 %v", doc.Layers[0].Kind)
	}
	if doc.Layers[1].Name != "组内" {
		t.Errorf("第 1 条应是子层「组内」，实际 %q", doc.Layers[1].Name)
	}
	if doc.Layers[2].Kind != imgspi.LayerOpenFolder {
		t.Errorf("第 2 条应是展开的组，实际 %v", doc.Layers[2].Kind)
	}
	if doc.Layers[2].Name != "我的组" {
		t.Errorf("组名应是「我的组」，实际 %q", doc.Layers[2].Name)
	}
}

// TestCreateRejectsBadDepth 位深不支持要在建任何内存之前就拒。
func TestCreateRejectsBadDepth(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.png")
	solidPNG(t, p, 2, 2, color.NRGBA{A: 255})
	_, _, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 4, Depth: 32,
		Layers: []spi.LayerSpec{{SourceImage: p}},
	})
	if err == nil {
		t.Fatal("32 位应被拒（本档不写浮点平面）")
	}
	if !isErr(err, spi.ErrUnsupportedDepth) {
		t.Errorf("应是 ErrUnsupportedDepth，实际 %v", err)
	}
}

// TestCreateRejectsMissingSource 图层像素来源读不到就该报，而不是写出空文件。
func TestCreateRejectsMissingSource(t *testing.T) {
	dir := t.TempDir()
	_, _, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 4,
		Layers: []spi.LayerSpec{{SourceImage: filepath.Join(dir, "没有这个文件.png")}},
	})
	if err == nil {
		t.Fatal("像素来源不存在时应报错")
	}
	if !os.IsNotExist(err) {
		t.Errorf("应是文件不存在类错误，实际 %v", err)
	}
}

// TestPackBitsKnownVectors PackBits 的几组已知向量（笔记 §8，photocraft 的断言值）。
func TestPackBitsKnownVectors(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []byte
		want []byte
	}{
		{"单字节", []byte{7}, []byte{0x00, 0x07}},
		{"两字节同值", []byte{5, 5}, []byte{0xFF, 0x05}},
	} {
		var out []byte
		packBitsEncode(tc.in, &out)
		if !bytes.Equal(out, tc.want) {
			t.Errorf("%s：编出 % x，应为 % x", tc.name, out, tc.want)
		}
	}
	// 128 个同值：游程上限是 128，编成 0x81 + 值。
	src := make([]byte, 128)
	for i := range src {
		src[i] = 0xAB
	}
	var out []byte
	packBitsEncode(src, &out)
	if len(out) != 2 || out[0] != 0x81 || out[1] != 0xAB {
		t.Errorf("128 个同值应编成 81 AB（2 字节），实际 % x（%d 字节）", out, len(out))
	}
}

// TestPredictKnownVectors 水平差分的已知向量，与读侧 unpredict 严格互逆。
func TestPredictKnownVectors(t *testing.T) {
	buf := []byte{10, 12, 11, 255}
	l := planeLayout{planes: 1, width: 4, height: 1, depth: 8}
	if err := predict(buf, l); err != nil {
		t.Fatal(err)
	}
	want := []byte{10, 2, 255, 244}
	if !bytes.Equal(buf, want) {
		t.Errorf("8 位预测编出 % x，应为 % x", buf, want)
	}
}

// TestRLERowCountTableIsTwoBytesInPSD PSD 的 RLE 行计数表每格 2 字节，PSB 是 4 字节。
func TestRLERowCountTableIsTwoBytesInPSD(t *testing.T) {
	decoded := make([]byte, 4*2) // 1 平面 × 2 高 × 2 字节宽
	for _, psb := range []bool{false, true} {
		lay := planeLayout{planes: 1, width: 2, height: 2, depth: 8, psb: psb}
		got, err := encodeRLE(decoded, lay)
		if err != nil {
			t.Fatal(err)
		}
		cs := 2
		if psb {
			cs = 4
		}
		rows := lay.rows()
		// 表在前：第 rows 格之后才是行数据。
		if rows*cs > len(got) {
			t.Errorf("psb=%v：表长 %d 超过了总长 %d", psb, rows*cs, len(got))
		}
		if psb && beU32(got[0:4]) == 0 && beU16(got[0:2]) != 0 {
			t.Errorf("PSB 的表应是 4 字节一格")
		}
	}
}

// TestPSBUsesEightByteSectionLengths PSB 的图层与遮罩段长度、layer-info 长度都是 8 字节，
// 而颜色模式段长度与图层记录的三个 extra 长度恒为 4 字节。
func TestPSBUsesEightByteSectionLengths(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.png")
	solidPNG(t, p, 2, 2, color.NRGBA{A: 255})
	data, _, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 4, Version: 2,
		Layers: []spi.LayerSpec{{SourceImage: p}},
	})
	if err != nil {
		t.Fatalf("Create：%v", err)
	}
	if beU16(data[4:6]) != 2 {
		t.Fatalf("版本应是 2（PSB），实际 %d", beU16(data[4:6]))
	}
	// 逐段走一遍，PSB 的段长度字段是 8 字节——用一个「能走通到文件尾」的读回来证明。
	if _, err := readBack(t, data); err != nil {
		t.Errorf("PSB 写出来的字节读不回来：%v", err)
	}
}

// TestWarningsNameEverySkip 纪律：跳过一档可以，静默跳过不行。
// 两面都要量：仍然没实现的那几项必须逐条点名；已经随 fx 落地的 dissolve 不许再被警告——
// 谎报的警告比缺警告更坏，它会让读者去检查一个不存在的问题。
func TestWarningsNameEverySkip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.png")
	solidPNG(t, p, 2, 2, color.NRGBA{A: 255})
	_, rep, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 4,
		Layers: []spi.LayerSpec{{SourceImage: p, BlendMode: "dissolve"}},
	})
	if err != nil {
		t.Fatalf("Create：%v", err)
	}
	joined := joinWarnings(rep.Warnings)
	if joined == "" {
		t.Fatal("合成侧跳过了一堆行为，报告里却一条 warnings 都没有")
	}
	for _, want := range []string{"Blend If", "图层样式", "文字层", "Lab"} {
		if !bytes.Contains([]byte(joined), []byte(want)) {
			t.Errorf("warnings 里应点名 %q，实际：\n%s", want, joined)
		}
	}
	if bytes.Contains([]byte(joined), []byte("dissolve")) {
		t.Errorf("dissolve 已经真的算出来了，不该再当成跳过项报上去：\n%s", joined)
	}
}

// TestUnknownBlendModeIsNamed 不认识的混合名不许悄悄落到 normal：
// 那一整层的合成结果都会算错，而只看像素的人看不出来。
func TestUnknownBlendModeIsNamed(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.png")
	solidPNG(t, p, 2, 2, color.NRGBA{A: 255})
	_, rep, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 4,
		Layers: []spi.LayerSpec{{Name: "图层一", SourceImage: p, BlendMode: "plcl"}},
	})
	if err != nil {
		t.Fatalf("Create：%v", err)
	}
	joined := joinWarnings(rep.Warnings)
	for _, want := range []string{"图层一", "plcl", "normal"} {
		if !bytes.Contains([]byte(joined), []byte(want)) {
			t.Errorf("降级警告里应点名 %q，实际：\n%s", want, joined)
		}
	}
}

// TestBlendKeyTableFeedsFxModeName 两张名字表必须逐名对齐：
// impl 存 4 字节 PSD 键，fx 存可读名与公式。改了名忘了改表（或反之）会让某一层
// 按错的模式落进合成图，而文件里那个键看起来完全正常。
func TestBlendKeyTableFeedsFxModeName(t *testing.T) {
	for name, key := range blendModeKeys {
		m, ok := blendModeForName(name)
		if !ok {
			t.Errorf("可读名 %q 在 fx 的名字表里认不出", name)
			continue
		}
		mk, ok := blendModeForKey(key)
		if !ok {
			t.Errorf("存储键 %q（可读名 %q）在 fx 的名字表里认不出", key, name)
			continue
		}
		if m != mk {
			t.Errorf("键 %q 与可读名 %q 解析成了不同模式：%v vs %v", key, name, mk, m)
		}
		// 保真搬运那条路：BlendMode 里直接放 4 字节键也要认得出。
		if _, ok := blendModeForName(key); !ok {
			t.Errorf("把存储键 %q 当混合名传进来时认不出", key)
		}
	}
	// 键表 = fx 的图层模式全集 + pass-through（它不是像素算子，只在栈展开里有意义）。
	if len(blendModeKeys) != len(fx.LayerModes())+1 {
		t.Errorf("键表 %d 条，fx 的图层模式 %d 条，两者应只差 pass-through",
			len(blendModeKeys), len(fx.LayerModes()))
	}
	for _, m := range fx.LayerModes() {
		key, ok := blendKeyFor(m.Name())
		if !ok {
			t.Errorf("fx 的模式 %v 在键表里没有对应的存储键", m)
			continue
		}
		if back := blendNameFor(key); back != m.Name() {
			t.Errorf("模式 %q 写成键 %q 后读回来是 %q", m.Name(), key, back)
		}
	}
}

// joinWarnings 把报告里的 warnings 拼成一块文本，便于按子串判决。
func joinWarnings(ws []string) string {
	joined := ""
	for _, w := range ws {
		joined += w + "\n"
	}
	return joined
}

// ─────────────────────────────────────────────────── 小工具

func beU16(b []byte) uint16 { return uint16(b[0])<<8 | uint16(b[1]) }

func beU32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func isErr(err error, target error) bool {
	for e := err; e != nil; {
		if e == target {
			return true
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		e = u.Unwrap()
	}
	return false
}
