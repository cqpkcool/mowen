// 像素层的判据：向量抄自 photocraft crates/psd/src/pixels.rs 的 mod tests，
// 外加 8 位整数去蒙版那条——photocraft 那边只有浮点用例，8 位这一路得自己钉住定义。
package impl

import (
	"math"
	"testing"
)

func TestPlaneToU8Depths(t *testing.T) {
	got, err := planeToU8([]byte{0xff, 0xff, 0x00, 0x00, 0x80, 0x00}, 16, 3, 1)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "16 位降位", got, []byte{255, 0, 128})

	got, err = planeToU8(f32Bytes(0.0, 1.0, 2.0, -1.0, float32(math.NaN())), 32, 5, 1)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "32 位浮点降位", got, []byte{0, 255, 255, 0, 0})

	got, err = planeToU8([]byte{0b1000_0000}, 1, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "1 位：1=黑", got, []byte{0, 255})

	if _, err := planeToU8(nil, 12, 0, 0); err == nil {
		t.Error("位深 12 不存在，该报错")
	}
	// 8 位是原样搬运，但仍要交出副本：调用方就地改像素不许回头改文件缓冲。
	src := []byte{1, 2, 3}
	out, err := planeToU8(src, 8, 3, 1)
	if err != nil {
		t.Fatal(err)
	}
	out[0] = 9
	if src[0] != 1 {
		t.Error("8 位降位交出的是原缓冲，会串改文件数据")
	}
}

func TestUnpackBitsRows(t *testing.T) {
	bits, err := unpackBits([]byte{0b1010_0000, 0b1000_0000}, 3, 2, func(bit uint8) uint8 { return bit })
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "1 位展平", bits, []byte{1, 0, 1, 1, 0, 0})
}

// 荒谬尺寸必须是错误，不能是 panic，也不能先把内存吃穿。
func TestAbsurdSizesAreErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"展平 1 位：宽 MaxInt/2", func() error {
			_, err := unpackBits([]byte{0}, math.MaxInt64/2, 4, func(b uint8) uint8 { return b })
			return err
		}},
		{"降位 1 位：宽 MaxInt/2", func() error {
			_, err := planeToU8([]byte{0}, 1, math.MaxInt64/2, 4)
			return err
		}},
		{"展平 1 位：1<<40 × 1<<20", func() error {
			_, err := unpackBits([]byte{0}, 1<<40, 1<<20, func(b uint8) uint8 { return b })
			return err
		}},
		{"RGBA 产出过预算：60000²", func() error {
			_, err := checkedSize(60000, 60000)
			return err
		}},
	} {
		if err := tc.run(); err == nil {
			t.Errorf("%s：本该报错", tc.name)
		}
	}
}

func TestInterleaveRGB(t *testing.T) {
	color := [][]byte{{1, 2}, {3, 4}, {5, 6}}
	got, err := interleave(modeRGB, color, []byte{7, 8}, nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "带 alpha", got, []byte{1, 3, 5, 7, 2, 4, 6, 8})

	got, err = interleave(modeRGB, color, nil, nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "缺 alpha 补不透明", got, []byte{1, 3, 5, 255, 2, 4, 6, 255})

	if _, err := interleave(modeRGB, color[:2], nil, nil, 2); err == nil {
		t.Error("只有两个颜色平面却声称 RGB，该报错")
	}
	if _, err := interleave(modeRGB, color, []byte{7}, nil, 2); err == nil {
		t.Error("alpha 平面短了一格，该报错")
	}
	if _, err := interleave(modeLab, color, nil, nil, 2); err == nil {
		t.Error("Lab 不在本包的取色范围内，该报错")
	}
}

func TestInterleaveGrayCMYKAndIndexed(t *testing.T) {
	got, err := interleave(modeGrayscale, [][]byte{{10, 20}}, nil, nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "灰度铺成 RGB", got, []byte{10, 10, 10, 255, 20, 20, 20, 255})

	// 钉住这条朴素公式 (c*k+127)/255：文件里存的是取反值，本包不做色彩管理。
	got, err = interleave(modeCMYK, [][]byte{{255, 0}, {255, 0}, {255, 0}, {128, 255}}, nil, nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "CMYK 朴素换算", got, []byte{128, 128, 128, 255, 0, 0, 0, 255})

	// 索引模式：调色板是 3×256，第 k 组从 k*256 起，所以 palette[i]=i 时三色都落回同一个值。
	palette := make([]byte, 768)
	for i := range palette {
		palette[i] = byte(i)
	}
	got, err = interleave(modeIndexed, [][]byte{{7, 200}}, nil, palette, 2)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "索引取色", got, []byte{7, 7, 7, 255, 200, 200, 200, 255})

	// 调色板不够长时补 0，不能越界读。
	if got, err = interleave(modeIndexed, [][]byte{{200}}, nil, []byte{1, 2, 3}, 1); err != nil {
		t.Fatal(err)
	} else if got[3] != 255 || got[0] != 0 {
		t.Fatalf("短调色板：%v", got)
	}
}

// 16/32 位的白底去蒙版，photocraft 的已知向量：0.75/0.875/1.0 配 alpha 0.25。
func TestUnmatteToU8Float(t *testing.T) {
	got, err := unmatteToU8(f32Bytes(0.75, 0.875, 1.0), f32Bytes(0.25, 0.25, 0.25), 32)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "浮点去蒙版", got, []byte{0, 128, 255})

	got, err = unmatteToU8([]byte{0x80, 0x00, 0xff, 0xff}, []byte{0x80, 0x00, 0x80, 0x00}, 16)
	if err != nil {
		t.Fatal(err)
	}
	// 0x8000/0x8000＝半透明压到一半：(0.5+0.5-1)/1 = 0 → 0；满值不透明保持 255。
	assertBytes(t, "16 位去蒙版", got, []byte{0, 255})

	if _, err := unmatteToU8([]byte{1}, []byte{1}, 8); err == nil {
		t.Error("8 位走整数版，不该从这条出口出")
	}
	// a==0 时公式没有定义：留着原色，别除零。
	got, err = unmatteToU8(f32Bytes(0.5), f32Bytes(0), 32)
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "全透明保色", got, []byte{128})
}

// 合成图带 alpha 的判据：通道数多于颜色通道数，且（没有图层信息／图层计数为负）。
func TestMergedHasAlphaRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		file psdFile
		want bool
	}{
		{"4 通道 RGB、无图层信息", psdFile{channels: 4, colorMode: modeRGB}, true},
		{"4 通道 RGB、计数为负", psdFile{channels: 4, colorMode: modeRGB, layerInfoPresent: true, mergedAlpha: true}, true},
		{"4 通道 RGB、计数为正", psdFile{channels: 4, colorMode: modeRGB, layerInfoPresent: true}, false},
		{"0 图层的 PSD（在场但为空）", psdFile{channels: 4, colorMode: modeRGB, layerInfoPresent: true, mergedAlpha: false}, false},
		{"3 通道 RGB", psdFile{channels: 3, colorMode: modeRGB}, false},
		{"灰度 2 通道", psdFile{channels: 2, colorMode: modeGrayscale}, true},
		{"Lab 不支持取色", psdFile{channels: 4, colorMode: modeLab}, false},
	} {
		if got := mergedHasAlpha(&tc.file); got != tc.want {
			t.Errorf("%s：得到 %v，应为 %v", tc.name, got, tc.want)
		}
	}
}

// 8 位预乘走整数版：straight = (c + a - 255)*255/a，负数夹到 0，a==0 留着原色。
func TestCompositeRGB8RemovesWhiteMatte(t *testing.T) {
	r := []byte{128, 64, 200, 0}
	g := []byte{128, 64, 200, 0}
	b := []byte{128, 64, 200, 0}
	a := []byte{255, 128, 255, 0}
	f := &psdFile{
		version: psdVersionPSD, channels: 4, width: 4, height: 1, depth: 8, colorMode: modeRGB,
		imageCompression: compressionRaw,
		imageData:        append(append(append(append([]byte{}, r...), g...), b...), a...),
	}

	rgba, w, h, err := compositeMerged(f)
	if err != nil {
		t.Fatal(err)
	}
	if w != 4 || h != 1 {
		t.Fatalf("尺寸 %dx%d", w, h)
	}
	// 不透明那格原样；半透明那格 (64+128-255)→0；a==0 留着原色。
	assertBytes(t, "8 位去蒙版", rgba, []byte{
		128, 128, 128, 255,
		0, 0, 0, 128,
		200, 200, 200, 255,
		0, 0, 0, 0,
	})
	// 原始字节必须没被就地改：同一个 psdFile 还会被下一次解码复用。
	assertBytes(t, "输入缓冲未被改写", f.imageData, append(append(append(append([]byte{}, r...), g...), b...), a...))
}

func TestCompositeRefusesOverBudgetBeforeAllocating(t *testing.T) {
	f := &psdFile{
		version: psdVersionPSB, channels: 1, width: 60000, height: 60000, depth: 1, colorMode: modeBitmap,
		imageCompression: compressionZip,
		imageData:        zlibBytes(make([]byte, 16)),
	}
	// 60000² 的 RGBA 产出是 14.4 GB，过 8 GiB 预算：必须在解通道之前就拒。
	if _, _, _, err := compositeMerged(f); err == nil {
		t.Fatal("过预算的合成图该被拒")
	}
	f2 := &psdFile{version: psdVersionPSD, channels: 4, width: 2, height: 2, depth: 16, colorMode: modeRGB}
	if _, _, _, err := compositeMerged(f2); err == nil {
		t.Fatal("平面不够长时不能少给一个通道就算成功")
	}
}

func TestColorChannelsAndModeName(t *testing.T) {
	for mode, want := range map[uint16]int{
		modeRGB: 3, modeCMYK: 4, modeGrayscale: 1, modeIndexed: 1, modeBitmap: 1, modeDuotone: 1,
	} {
		got, err := colorChannels(mode)
		if err != nil || got != want {
			t.Errorf("%s：%d %v", modeName(mode), got, err)
		}
	}
	for _, mode := range []uint16{modeLab, modeMultichannel, 99} {
		if _, err := colorChannels(mode); err == nil {
			t.Errorf("%s 本该不支持", modeName(mode))
		}
	}
	if modeName(99) != "unknown(99)" {
		t.Errorf("未知模式名该原样报出：%s", modeName(99))
	}
}

func TestRowBytes(t *testing.T) {
	for _, tc := range []struct {
		width, depth, want int
	}{
		{0, 8, 0},
		{1, 1, 1},
		{8, 1, 1},
		{9, 1, 2},
		{17, 8, 17},
		{17, 16, 34},
		{17, 32, 68},
		{3, 4, 3}, // 非法位深按每通道 1 字节兜底，不返回 0 宽度
	} {
		if got := rowBytes(tc.width, tc.depth); got != tc.want {
			t.Errorf("rowBytes(%d,%d)=%d，应为 %d", tc.width, tc.depth, got, tc.want)
		}
	}
}
