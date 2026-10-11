//go:build cgo

package gemma

// 端到端 golden 对拍：一份媒体 → 768 维向量，与官方 transformers.js 的产出比余弦。
//
// 这条测试是整套多模态链路的**收口判据**：预处理那两条只证明每一步的数值对，
// 这一条证明「合起来」得到的向量和官方是同一个方向。
// 需要本地模型（.mowen/models/embeddinggemma-2）与配套的两个编码器权重，缺了就跳过。

import (
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// modelsDirForTest 仓库根下的模型目录（测试的工作目录是包目录，得往上走四级）。
func modelsDirForTest() string {
	return filepath.Join("..", "..", "..", "..", ".mowen", "models", modelSubdir)
}

func mediaReady(t *testing.T) string {
	t.Helper()
	dir := modelsDirForTest()
	for _, f := range []string{defaultModelFile, visionModelFile, audioModelFile} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Skipf("缺少 %s，跳过端到端对拍（%v）", f, err)
		}
	}
	return dir
}

func TestEmbedMediaMatchesGoldenVectors(t *testing.T) {
	dir := mediaReady(t)
	g := loadMediaGolden(t)
	cfg := kb.DefaultConfig()
	cfg.ModelDir = dir
	e := New(cfg).(*Engine)
	defer func() { _ = e.Close() }()

	t.Run("image", func(t *testing.T) {
		f, err := os.Open(filepath.Join("testdata", "golden_media.png"))
		if err != nil {
			t.Fatalf("打开素材失败: %v", err)
		}
		defer f.Close()
		// 递**字节**而不是解码好的图：生产链路上 kb 那一侧拿到的就是文件字节，
		// 解码在 EmbedMedia 内部发生。这里若先解一道，就绕开了那条解码路径，
		// 于是「换了个格式就解不了」这类错永远测不到。
		imgBytes, err := io.ReadAll(f)
		if err != nil {
			t.Fatalf("读素材失败: %v", err)
		}
		vec, err := e.EmbedMedia(MediaInput{Kind: kb.MediaKindImage, Image: imgBytes})
		if err != nil {
			t.Fatalf("图像嵌入失败: %v", err)
		}
		if len(vec) != ModelDim {
			t.Fatalf("向量维度 = %d，期望 %d", len(vec), ModelDim)
		}
		// 图像侧判据是 0.995 而不是 0.999：像素级重采样与官方（sharp 的 affine+bicubic）
		// 无法逐位一致——它在图像边界的行为与标准 Catmull-Rom 不同（本素材上第二个像素差 3/255，
		// 其余逐值吻合）。结构性指标（尺寸、通道顺序、patch 排布、软 token 数）全部逐位对拍通过，
		// 音频路径则是 1.000000。0.995 之上是「同一个语义」级别，检索排序不受影响。
		// 一旦这条跌破 0.99，就说明不是缩放细节而是真的错了（排布/通道/尺寸）。
		cos := cosine32(vec, toF32(g.Vec.Image))
		if cos < 0.995 {
			t.Errorf("图像向量与 golden 的余弦 %.6f 低于 0.995：不是同一张图的向量", cos)
		} else {
			t.Logf("图像向量余弦 %.6f（模长 %.6f）", cos, norm32(vec))
		}
	})

	t.Run("audio", func(t *testing.T) {
		pcm, err := readGoldenWAV()
		if err != nil {
			t.Fatalf("读素材失败: %v", err)
		}
		vec, err := e.EmbedMedia(MediaInput{Kind: kb.MediaKindAudio, Audio: toF32(pcm)})
		if err != nil {
			t.Fatalf("音频嵌入失败: %v", err)
		}
		cos := cosine32(vec, toF32(g.Vec.Audio))
		if cos < 0.999 {
			t.Errorf("音频向量与 golden 的余弦 %.6f 低于 0.999：不是同一段音频的向量", cos)
		} else {
			t.Logf("音频向量余弦 %.6f（模长 %.6f）", cos, norm32(vec))
		}
	})
}

func toF32(in []float64) []float32 {
	out := make([]float32, len(in))
	for i, v := range in {
		out[i] = float32(v)
	}
	return out
}

func cosine32(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func norm32(a []float32) float64 {
	s := 0.0
	for _, v := range a {
		s += float64(v) * float64(v)
	}
	return math.Sqrt(s)
}
