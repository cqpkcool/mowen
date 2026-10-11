package gemma

// 多模态预处理的 golden 对拍：拿官方 transformers.js 的产出逐值比对。
//
// 为什么这两个测试必须存在：预处理算错**不会报错**——形状对得上、图跑得通、
// 向量模长照样是 1，唯一症状是「以图搜图/搜音频」静默变差。除了对拍没有别的抓法。
// golden 的来源写在 testdata/media_golden.json 的 note 字段里。

import (
	"encoding/json"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
)

type mediaGolden struct {
	Note  string `json:"note"`
	Image struct {
		W               int       `json:"w"`
		H               int       `json:"h"`
		SoftTokens      int       `json:"softTokens"`
		Dims            []int     `json:"dims"`
		PixelValuesHead []float64 `json:"pixelValuesHead"`
		PositionsHead   []float64 `json:"positionsHead"`
	} `json:"image"`
	Audio struct {
		SampleRate   int       `json:"sampleRate"`
		Frames       int       `json:"frames"`
		FeatureSize  int       `json:"featureSize"`
		FeaturesHead []float64 `json:"featuresHead"`
		MaskHead     []float64 `json:"maskHead"`
	} `json:"audio"`
	Vec struct {
		Image []float64 `json:"image"`
		Audio []float64 `json:"audio"`
	} `json:"vec"`
}

func loadMediaGolden(t *testing.T) mediaGolden {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "media_golden.json"))
	if err != nil {
		t.Fatalf("读 golden 失败: %v", err)
	}
	var g mediaGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatalf("golden 不是合法 JSON: %v", err)
	}
	return g
}

func loadGoldenImage(t *testing.T) image.Image {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "golden_media.png"))
	if err != nil {
		t.Fatalf("打开 golden 图片失败: %v", err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		t.Fatalf("解码 golden 图片失败: %v", err)
	}
	return img
}

// TestImageTensorMatchesGolden 一张 640×480 的图 → patch 张量，与官方逐值对拍。
func TestImageTensorMatchesGolden(t *testing.T) {
	g := loadMediaGolden(t)
	img := loadGoldenImage(t)
	if b := img.Bounds(); b.Dx() != g.Image.W || b.Dy() != g.Image.H {
		t.Fatalf("素材尺寸变了：实得 %dx%d，golden 是 %dx%d；换素材必须重出 golden",
			b.Dx(), b.Dy(), g.Image.W, g.Image.H)
	}
	pv, pos, tokens, err := imageTensor(img, imgMaxSoftTokens)
	if err != nil {
		t.Fatalf("图像预处理失败: %v", err)
	}
	if tokens != g.Image.SoftTokens {
		t.Errorf("软 token 数 = %d，golden 是 %d（差一个就会让占位符与特征数对不上，主模型那一步直接报错）",
			tokens, g.Image.SoftTokens)
	}
	if len(pv) != g.Image.Dims[1] {
		t.Errorf("patch 行数 = %d，期望 %d", len(pv), g.Image.Dims[1])
	}
	if len(pv) > 0 && len(pv[0]) != g.Image.Dims[2] {
		t.Errorf("patch 宽 = %d，期望 %d（=patch_size²×3）", len(pv[0]), g.Image.Dims[2])
	}
	// 判据是「平均偏差」+「最大偏差」两条，而不是只卡最大值：
	// sharp（官方用的缩放实现）在图像**左/上边界**的采样与标准 Catmull-Rom 有单点差异
	// （本素材上第 2 个像素差 0.05，其余 63 个逐值吻合）。只卡最大值会让这条测试随缩放库
	// 的边界实现反复红；只卡平均值又会放过整体错位。两条一起才既钉住实现又不脆弱。
	flatPV := flattenFirstN(pv, len(g.Image.PixelValuesHead))
	if diff := meanAbsDiffF32(flatPV, g.Image.PixelValuesHead); diff > 0.01 {
		t.Errorf("pixel_values 与 golden 的平均偏差 %.5f 超过 0.01（前 %d 个值）：多半是缩放核或通道顺序不对",
			diff, len(g.Image.PixelValuesHead))
	} else if d := maxAbsDiffF32(flatPV, g.Image.PixelValuesHead); d > 0.06 {
		t.Errorf("pixel_values 与 golden 的最大偏差 %.5f 超过 0.06（平均偏差合格，但出现了新的离群点）", d)
	} else {
		t.Logf("pixel_values 平均偏差 %.5f，最大偏差 %.5f", diff, d)
	}
	if testing.Verbose() {
		for i := 0; i < 21 && i*3 < len(g.Image.PixelValuesHead); i++ {
			t.Logf("  x=%2d got R %.6f G %.6f B %.6f | want R %.6f G %.6f B %.6f",
				i, flatPV[i*3], flatPV[i*3+1], flatPV[i*3+2],
				g.Image.PixelValuesHead[i*3], g.Image.PixelValuesHead[i*3+1], g.Image.PixelValuesHead[i*3+2])
		}
	}
	flat := flattenPositions(pos, len(g.Image.PositionsHead))
	for i, want := range g.Image.PositionsHead {
		if i >= len(flat) || float64(flat[i]) != want {
			t.Fatalf("position[%d] = %v，golden 是 %v（位置是整数坐标，必须逐位相同）",
				i, flat[i], want)
		}
	}
}

// TestMelSpectrogramMatchesGolden 一段 3 秒 16k 音频 → log-mel，与官方逐值对拍。
func TestMelSpectrogramMatchesGolden(t *testing.T) {
	g := loadMediaGolden(t)
	pcm, err := readGoldenWAV()
	if err != nil {
		t.Fatalf("读 golden 音频失败: %v", err)
	}
	feat, mask, tokens := melSpectrogram(pcm)
	if len(feat) != g.Audio.Frames {
		t.Fatalf("帧数 = %d，golden 是 %d（帧数公式错一位会让最后一帧全是零，且不报错）",
			len(feat), g.Audio.Frames)
	}
	if len(feat) > 0 && len(feat[0]) != g.Audio.FeatureSize {
		t.Fatalf("mel 通道 = %d，期望 %d", len(feat[0]), g.Audio.FeatureSize)
	}
	flat := flattenFirstN(feat, len(g.Audio.FeaturesHead))
	if diff := maxAbsDiffF32(flat, g.Audio.FeaturesHead); diff > 1e-4 {
		t.Errorf("log-mel 与 golden 的最大偏差 %.6f 超过 1e-4（前 %d 个值）："+
			"多半是窗函数、频率刻度或 floor 的加法/截断口径不对", diff, len(g.Audio.FeaturesHead))
	} else {
		t.Logf("log-mel 最大偏差 %.6f", diff)
	}
	for i, want := range g.Audio.MaskHead {
		got := 0.0
		if i < len(mask) && mask[i] {
			got = 1
		}
		if got != want {
			t.Fatalf("mask[%d] = %v，golden 是 %v", i, got, want)
		}
	}
	// 每 4 帧收成 1 个软 token；这段 3 秒音频恰好 299 帧 → 75 个 token。
	if want := (g.Audio.Frames + 3) / 4; tokens != want {
		t.Errorf("音频软 token 数 = %d，按帧数推算应为 %d", tokens, want)
	}
}

// ---------- 小工具 ----------

func flattenFirstN(rows [][]float32, n int) []float32 {
	out := make([]float32, 0, n)
	for _, r := range rows {
		for _, v := range r {
			out = append(out, v)
			if len(out) >= n {
				return out
			}
		}
	}
	return out
}

func flattenPositions(rows [][2]int64, n int) []int64 {
	out := make([]int64, 0, n)
	for _, r := range rows {
		out = append(out, r[0], r[1])
		if len(out) >= n {
			return out[:n]
		}
	}
	return out
}

func meanAbsDiffF32(got []float32, want []float64) float64 {
	sum := 0.0
	n := 0
	for i := range want {
		if i >= len(got) {
			break
		}
		sum += math.Abs(float64(got[i]) - want[i])
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func maxAbsDiffF32(got []float32, want []float64) float64 {
	d := 0.0
	for i := range want {
		if i >= len(got) {
			break
		}
		v := math.Abs(float64(got[i]) - want[i])
		if v > d {
			d = v
		}
	}
	return d
}

func readGoldenWAV() ([]float64, error) {
	b, err := os.ReadFile(filepath.Join("testdata", "golden_media.wav"))
	if err != nil {
		return nil, err
	}
	return decodeWAV16bitPCM(b)
}
