// 通道编码的判据：向量与错误分支都对着 photocraft crates/psd/src/compression.rs 的 mod tests 抄，
// 连夹具的取样公式一起抄——自己编数据只会和读侧共享同一个误解。
package impl

import (
	"testing"
)

func layout(planes, width, height, depth int, psb bool) planeLayout {
	return planeLayout{planes: planes, width: width, height: height, depth: depth, psb: psb}
}

// sampleData photocraft 的 sample_data：(i*7 + i/5) % 251。
func sampleData(l planeLayout) []byte {
	n, err := l.decodedLen()
	if err != nil {
		panic(err)
	}
	out := make([]byte, n)
	for i := range out {
		out[i] = byte((i*7 + i/5) % 251)
	}
	return out
}

func TestPackBitsDecodeKnownVectors(t *testing.T) {
	got, err := packBitsDecode([]byte{0x80, 0, 42}, 1)
	if err != nil {
		t.Fatalf("空操作包该被跳过：%v", err)
	}
	if len(got) != 1 || got[0] != 42 {
		t.Fatalf("解出 %v，应为 [42]", got)
	}
	// 目标长度 0 时整段输入都不该被读。
	if out, err := packBitsDecode([]byte{0xff, 1}, 0); err != nil || len(out) != 0 {
		t.Fatalf("expected 0：%v %v", out, err)
	}
	if out, err := packBitsDecode(nil, 0); err != nil || len(out) != 0 {
		t.Fatalf("空行：%v %v", out, err)
	}
	for _, bad := range []struct {
		src      []byte
		expected int
		why      string
	}{
		{[]byte{}, 1, "空输入要 1 字节"},
		{[]byte{2, 1, 2}, 3, "字面量段被截断"},
		{[]byte{0xfe}, 3, "游程序列缺数据字节"},
		{[]byte{0xfd, 1}, 3, "游程序列溢出该行"},
		{[]byte{3, 1, 2, 3, 4}, 3, "字面量段溢出该行"},
	} {
		if _, err := packBitsDecode(bad.src, bad.expected); err == nil {
			t.Errorf("%s：%v 本该报错", bad.why, bad.src)
		}
	}
}

func TestRLECountWidthPSDvsPSB(t *testing.T) {
	// 同一个 2×2 的 8 位全零平面，PSD 的行字节数表用 2 字节、PSB 用 4 字节。
	psd := []byte{0, 2, 0, 2, 0xff, 0, 0xff, 0}
	psb := []byte{0, 0, 0, 2, 0, 0, 0, 2, 0xff, 0, 0xff, 0}
	for _, tc := range []struct {
		data []byte
		psb  bool
	}{
		{psd, false},
		{psb, true},
	} {
		got, err := decodePlanes(compressionRLE, tc.data, layout(1, 2, 2, 8, tc.psb))
		if err != nil {
			t.Fatalf("psb=%v：%v", tc.psb, err)
		}
		if len(got) != 4 || string(got) != "\x00\x00\x00\x00" {
			t.Fatalf("psb=%v 解出 %v", tc.psb, got)
		}
	}
	// 拿 PSD 的表去按 PSB 解必须失败：错位的表能读出「合法」的天文数字行长度。
	if _, err := decodePlanes(compressionRLE, psd, layout(1, 2, 2, 8, true)); err == nil {
		t.Error("PSD 的表按 PSB 解本该报错")
	}
}

func TestRLEOddWidthRoundTrip(t *testing.T) {
	l := layout(1, 7, 3, 16, false)
	data := sampleData(l)
	enc := encodePlane(data, compressionRLE, l)
	got, err := decodePlanes(compressionRLE, enc, l)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("7×3 的 16 位行没还原对")
	}
}

func TestRLETruncatedFails(t *testing.T) {
	l := layout(1, 10, 10, 8, false)
	enc := encodePlane(sampleData(l), compressionRLE, l)
	for cut := 0; cut < len(enc); cut++ {
		if _, err := decodePlanes(compressionRLE, enc[:cut], l); err == nil {
			t.Fatalf("截到 %d 字节本该报错", cut)
		}
		if err := plausibilityCheck(compressionRLE, enc[:cut], l); err == nil {
			t.Fatalf("Inspect 阶段截到 %d 字节本该报错", cut)
		}
	}
}

func TestRawShortFails(t *testing.T) {
	l := layout(2, 3, 3, 8, false)
	if _, err := decodePlanes(compressionRaw, make([]byte, 17), l); err == nil {
		t.Error("17 字节装不下 18 字节的 Raw，本该报错")
	}
	if _, err := decodePlanes(compressionRaw, make([]byte, 18), l); err != nil {
		t.Errorf("18 字节正好，不该报错：%v", err)
	}
}

func TestUnknownCompressionErrors(t *testing.T) {
	if _, err := decodePlanes(7, []byte{0}, layout(1, 1, 1, 8, false)); err == nil {
		t.Error("压缩方式 7 不在 0..3 里，本该报错")
	}
	if err := plausibilityCheck(7, []byte{0}, layout(1, 1, 1, 8, false)); err == nil {
		t.Error("Inspect 阶段也该拒未知压缩方式")
	}
}

func TestDecodedLenLimits(t *testing.T) {
	l := layout(56, 300000, 300000, 32, true)
	if _, err := l.decodedLen(); err == nil {
		t.Fatal("56×300000² 的 32 位平面远超预算，本该报错")
	}
	if _, err := decodePlanes(compressionRLE, make([]byte, 16), l); err == nil {
		t.Fatal("16 字节的表装不下这个形状，本该在分配前就报错")
	}
}

// 真实 PSB 会突破 2 GiB（photocraft 的 #375）：30000² 的 RGB 合成图与 33000² 的 16 位通道。
func TestDecodedLenAllowsLargePSBPlanes(t *testing.T) {
	if got, err := layout(3, 30000, 30000, 8, true).decodedLen(); err != nil || got != 2700000000 {
		t.Fatalf("3×30000² 的 8 位：%d %v", got, err)
	}
	if got, err := layout(1, 33000, 33000, 16, true).decodedLen(); err != nil || got != 2178000000 {
		t.Fatalf("1×33000² 的 16 位：%d %v", got, err)
	}
	if _, err := layout(4, 40000, 40000, 16, true).decodedLen(); err == nil {
		t.Fatal("4×40000² 的 16 位是 12.8 GB，过预算该拒")
	}
	// totalBytes 不设预算闸，只防溢出——Inspect 判「要不要解」用的是它。
	if got, err := layout(4, 300000, 300000, 8, true).totalBytes(); err != nil || got <= maxDecodedBytes {
		t.Fatalf("totalBytes 该如实报出过预算的形状：%d %v", got, err)
	}
}

func TestAllCodecsRoundTripAllDepths(t *testing.T) {
	for _, psb := range []bool{false, true} {
		for _, depth := range []int{1, 8, 16, 32} {
			for _, wh := range [][2]int{{0, 0}, {1, 1}, {3, 2}, {17, 5}, {0, 3}, {4, 0}} {
				for _, planes := range []int{1, 3} {
					l := layout(planes, wh[0], wh[1], depth, psb)
					data := sampleData(l)
					for _, c := range []uint16{compressionRaw, compressionRLE, compressionZip, compressionZipPrediction} {
						enc := encodePlane(data, c, l)
						got, err := decodePlanes(c, enc, l)
						if err != nil {
							t.Fatalf("压缩 %d、位深 %d、%dx%d、psb=%v：%v", c, depth, wh[0], wh[1], psb, err)
						}
						if string(got) != string(data) {
							t.Fatalf("压缩 %d、位深 %d、%dx%d、psb=%v 没还原", c, depth, wh[0], wh[1], psb)
						}
					}
				}
			}
		}
	}
}

func TestZipPaddingBudgetAndTruncation(t *testing.T) {
	l := layout(1, 3, 1, 8, false)
	for _, c := range []uint16{compressionZip, compressionZipPrediction} {
		data := encodePlane([]byte{1, 2, 3}, c, l)
		// 每一刀都必须报错。Inspect 这一路只验 zlib 头（它按契约不解像素），
		// 所以这里只断解码侧。
		for cut := 0; cut < len(data); cut++ {
			if _, err := decodePlanes(c, data[:cut], l); err == nil {
				t.Fatalf("压缩 %d 截到 %d 字节本该报错", c, cut)
			}
		}
		corrupt := append([]byte{}, data...)
		corrupt[len(corrupt)-1] ^= 1 // 打掉 Adler-32 校验
		if _, err := decodePlanes(c, corrupt, l); err == nil {
			t.Fatalf("压缩 %d 的校验和被改过却没人发现", c)
		}
	}
	// 产出比声明多、但落在补齐余量里：真实文件就这么写，必须收下前 3 字节。
	padded := zlibBytes([]byte{1, 2, 3, 0})
	got, err := decodePlanes(compressionZip, padded, l)
	if err != nil || string(got) != "\x01\x02\x03" {
		t.Fatalf("补齐尾部：%v %v", got, err)
	}
	// 超过 expected+1MiB 的产出是炸弹。
	bomb := zlibBytes(make([]byte, (1<<20)+4))
	if _, err := decodePlanes(compressionZip, bomb, l); err == nil {
		t.Fatal("zlib 炸弹本该被余量闸拦下")
	}
}

func TestZipAbsurdDeclaredSize(t *testing.T) {
	z := zlibBytes(make([]byte, 64))
	for _, expected := range []int{1 << 40, 1 << 45, 1 << 62} {
		if _, err := zipDecompress(z, expected); err == nil {
			t.Fatalf("声明 %d 字节而流里只有 64，本该报错", expected)
		}
	}
	l := layout(1, 1<<16, 1<<15, 8, true)
	for _, c := range []uint16{compressionZip, compressionZipPrediction} {
		if _, err := decodePlanes(c, z, l); err == nil {
			t.Fatalf("压缩 %d 的小流声明 2 GiB 平面，本该报错", c)
		}
	}
	if _, err := decodePlanes(compressionZip, z, layout(4, 1<<20, 1<<20, 32, true)); err == nil {
		t.Fatal("过预算的形状该在解码前就被拒")
	}
	if _, err := zipDecompress(make([]byte, 16), 1<<30); err == nil {
		t.Fatal("根本不是 zlib 的字节该报错")
	}
}

// #2926：声明超过预算的 Zip 在 Inspect 阶段一个字节都不该被解。
func TestZipOverBudgetIsNotInflatedAtInspect(t *testing.T) {
	l := layout(4, 300000, 300000, 8, true)
	garbage := []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03}
	for _, c := range []uint16{compressionZip, compressionZipPrediction} {
		if err := plausibilityCheck(c, garbage, l); err != nil {
			t.Errorf("过预算的 %d 本不该被解，却报了：%v", c, err)
		}
		if _, err := decodePlanes(c, garbage, l); err == nil {
			t.Errorf("过预算的 %d 在解码侧必须被拒", c)
		}
	}
	if err := plausibilityCheck(compressionZip, garbage, layout(1, 4, 4, 8, false)); err == nil {
		t.Error("预算内的坏 zlib 头该在 Inspect 就被发现")
	}
}

func TestPredictionKnownVectors(t *testing.T) {
	eight := layout(1, 4, 1, 8, false)
	v := []byte{10, 2, 255, 244}
	if err := unpredict(v, eight); err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "8 位预测还原", v, []byte{10, 12, 11, 255})

	sixteen := layout(1, 3, 1, 16, false)
	v = []byte{0x01, 0x00, 0x00, 0x05, 0xfe, 0xfb}
	if err := unpredict(v, sixteen); err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "16 位预测还原", v, []byte{0x01, 0x00, 0x01, 0x05, 0x00, 0x00})

	// 两个样本 AABBCCDD 与 11223344 → 平面 [AA,11][BB,22][CC,33][DD,44]，再逐字节差分。
	thirtyTwo := layout(1, 2, 1, 32, false)
	planes := []byte{0xAA, 0x11, 0xBB, 0x22, 0xCC, 0x33, 0xDD, 0x44}
	enc := make([]byte, len(planes))
	copy(enc, planes)
	for i := len(enc) - 1; i > 0; i-- {
		enc[i] -= enc[i-1]
	}
	if err := unpredict(enc, thirtyTwo); err != nil {
		t.Fatal(err)
	}
	assertBytes(t, "32 位平面还原", enc, []byte{0xAA, 0xBB, 0xCC, 0xDD, 0x11, 0x22, 0x33, 0x44})

	// 夹具的编码侧与读侧必须互为逆运算，否则上面那些向量就是在验自己。
	for _, l := range []planeLayout{eight, sixteen, thirtyTwo, layout(1, 5, 2, 32, false)} {
		src := sampleData(l)
		back := predictPlane(append([]byte{}, src...), l)
		if err := unpredict(back, l); err != nil {
			t.Fatal(err)
		}
		assertBytes(t, "predict/unpredict 往返", back, src)
	}
	// 1 位平面按字节行还原：9 像素一行是 2 字节，两行 4 字节。
	if err := unpredict(make([]byte, 4), layout(1, 9, 2, 1, false)); err != nil {
		t.Errorf("1 位行还原：%v", err)
	}
	// 字节不够就是截断，不能默默少还原。
	if err := unpredict(make([]byte, 2), layout(1, 9, 2, 1, false)); err == nil {
		t.Error("1 位平面缺字节，该报错")
	}
	// 未知位深没有还原规则，必须报出来而不是原样返回。
	if err := unpredict(make([]byte, 4), layout(1, 1, 1, 12, false)); err == nil {
		t.Error("位深 12 没有对应的预测还原，该报错")
	}
}

func assertBytes(t *testing.T, name string, got, want []byte) {
	t.Helper()
	if string(got) != string(want) {
		t.Fatalf("%s：得到 %v，应为 %v", name, got, want)
	}
}
