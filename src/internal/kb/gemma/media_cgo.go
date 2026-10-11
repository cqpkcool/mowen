//go:build cgo

package gemma

// vision / audio 两个编码器会话。它们把图与音频变成「软 token」特征（各 [N,512]），
// 主模型再把这批特征摆到 input_ids 里的占位符位置上。
//
// 为什么这两个编码器是**独立的图**、而不是主模型的一部分：
// 官方导出就是按「可按需加载」切的（文本 270M / 视觉 170M / 音频 300M）。
// 代价是我们要自己保证两条边对齐——占位符的个数必须等于特征的行数，
// 对不上主模型会在 Run 时报一句「数量不匹配」，所以这一层必须显式校验（见 assertTokenCount）。

import (
	"fmt"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

// 编码器图的 IO 名与特征维。都是**从图里读出来的**（tmp/mmprobe/io.js 解析过），不是猜的：
// 名字写错在 NewDynamicAdvancedSession 阶段就会失败，但维度写错要等到 Run 才报，
// 报出来的是「got 512 expected 768」这类和真实原因无关的话。
const (
	inPixelValues   = "pixel_values"
	inPixelPosition = "pixel_position_ids"
	inMelFeatures   = "input_features"
	inMelMask       = "input_features_mask"
	outImageFeature = "image_features"
	outMelFeature   = "audio_features"
)

// encoders 进程级复用的两个编码器会话。
//
// 与主模型会话分开持有而不是每次 Run 时新建：这两个图各自带着 100MB+ 的量化权重，
// 每次建会话都要重新映射一遍外部数据；入库一批图片时这一句能把耗时从「分钟级」拉回「秒级」。
type encoders struct {
	mu      sync.Mutex
	vision  *ort.DynamicAdvancedSession
	audio   *ort.DynamicAdvancedSession
	loadErr error
	loaded  bool
}

var sharedEncoders encoders

// encodeVision 一张（或一批）图的 patch 张量 → 图像软 token 特征 [N,512]。
func encodeVision(dir string, pixelValues [][]float32, positions [][2]int64) ([][]float32, error) {
	if len(pixelValues) == 0 {
		return nil, nil
	}
	s, err := sharedEncoders.visionSession(dir)
	if err != nil {
		return nil, err
	}
	rows := len(pixelValues)
	width := len(pixelValues[0])
	flat := make([]float32, 0, rows*width)
	for _, row := range pixelValues {
		if len(row) != width {
			return nil, fmt.Errorf("pixel_values 行宽不齐：首行 %d，另有 %d", width, len(row))
		}
		flat = append(flat, row...)
	}
	// 图声明的是 [批, patch 数, 768]：即使只送一张图也要带那一维。
	// 少给一维 ORT 报的是「Invalid rank ... Got: 2 Expected: 3」，
	// 而这句话不会告诉你少了哪一维——带 batch 的图和不带的图在报错上一模一样。
	pvT, err := ort.NewTensor(ort.NewShape(1, int64(rows), int64(width)), flat)
	if err != nil {
		return nil, fmt.Errorf("创建 %s 失败: %w", inPixelValues, err)
	}
	defer pvT.Destroy()

	posFlat := make([]int64, 0, rows*2)
	for _, p := range positions {
		posFlat = append(posFlat, p[0], p[1])
	}
	posT, err := ort.NewTensor(ort.NewShape(1, int64(rows), 2), posFlat)
	if err != nil {
		return nil, fmt.Errorf("创建 %s 失败: %w", inPixelPosition, err)
	}
	defer posT.Destroy()

	// 输出行数**必须**按内容算，不能按输入的 patch 数：图把每 3×3 个 patch 池成 1 个软 token，
	// 2520 个 patch 里只有真图占的那些有效（补出来的 patch 的 position 是 -1）。
	// 用输入行数去预分配会得到「output shape {2520,512} but computed {266,512}」——
	// ORT 不给动态输出留「我猜一个」的余地，形状必须逐次说准。
	outRows := countValid(positions) / (imgPoolKernel * imgPoolKernel)
	if outRows <= 0 {
		return nil, fmt.Errorf("这张图一个软 token 都没产出（有效 patch %d 个，池化核 %d）",
			countValid(positions), imgPoolKernel)
	}
	outT, err := ort.NewEmptyTensor[float32](ort.NewShape(int64(outRows), int64(multimodalInputDim)))
	if err != nil {
		return nil, fmt.Errorf("创建 %s 输出失败: %w", outImageFeature, err)
	}
	defer outT.Destroy()

	if err := s.Run([]ort.Value{pvT, posT}, []ort.Value{outT}); err != nil {
		return nil, fmt.Errorf("视觉编码失败: %w", err)
	}
	return copyRows(outT, multimodalInputDim)
}

// encodeAudio 一段音频的 log-mel → 音频软 token 特征 [N,512]。
func encodeAudio(dir string, features [][]float32, mask []bool) ([][]float32, error) {
	if len(features) == 0 {
		return nil, nil
	}
	s, err := sharedEncoders.audioSession(dir)
	if err != nil {
		return nil, err
	}
	rows := len(features)
	width := len(features[0])
	flat := make([]float32, 0, rows*width)
	for _, row := range features {
		if len(row) != width {
			return nil, fmt.Errorf("input_features 行宽不齐：首行 %d，另有 %d", width, len(row))
		}
		flat = append(flat, row...)
	}
	// 同上：图声明 [批, 帧, 128]，单段音频也要带批维。
	featT, err := ort.NewTensor(ort.NewShape(1, int64(rows), int64(width)), flat)
	if err != nil {
		return nil, fmt.Errorf("创建 %s 失败: %w", inMelFeatures, err)
	}
	defer featT.Destroy()

	m := make([]bool, rows)
	for i := range m {
		m[i] = i < len(mask) && mask[i]
	}
	maskT, err := ort.NewTensor(ort.NewShape(1, int64(rows)), m)
	if err != nil {
		return nil, fmt.Errorf("创建 %s 失败（这张图声明的是 bool，不是 int64）: %w", inMelMask, err)
	}
	defer maskT.Destroy()

	// 同上：音频编码器两次 stride-2 卷积，每 4 帧收成 1 个软 token。
	outRows := audioSoftTokens(m)
	if outRows <= 0 {
		return nil, fmt.Errorf("这段音频一个软 token 都没产出（有效帧 %d）", countTrue(m))
	}
	outT, err := ort.NewEmptyTensor[float32](ort.NewShape(int64(outRows), int64(multimodalInputDim)))
	if err != nil {
		return nil, fmt.Errorf("创建 %s 输出失败: %w", outMelFeature, err)
	}
	defer outT.Destroy()

	if err := s.Run([]ort.Value{featT, maskT}, []ort.Value{outT}); err != nil {
		return nil, fmt.Errorf("音频编码失败: %w", err)
	}
	return copyRows(outT, multimodalInputDim)
}

// countValid 有效 patch 数：position 为 -1 的是补出来的。
func countValid(positions [][2]int64) int {
	n := 0
	for _, p := range positions {
		if p[0] >= 0 && p[1] >= 0 {
			n++
		}
	}
	return n
}

// countTrue 掩码里为真的帧数。
func countTrue(m []bool) int {
	n := 0
	for _, v := range m {
		if v {
			n++
		}
	}
	return n
}

// audioSoftTokens 每 4 帧收成 1 个软 token（与官方 num_soft_tokens_per_audio 同一条规则）。
func audioSoftTokens(m []bool) int {
	n := 0
	for i := 0; i < len(m); i += 4 {
		if m[i] {
			n++
		}
	}
	return n
}

// copyRows 把输出张量按 dim 宽切成每行一个**独立副本**。
//
// 为什么必须复制：张量一 Destroy，GetData 返回的切片就悬空了；
// 直接递出去不会立刻崩，而是过一会儿读到被复用的内存——症状是库里混进一批彼此相似的坏向量。
func copyRows(t *ort.Tensor[float32], dim int) ([][]float32, error) {
	data := t.GetData()
	shape := t.GetShape()
	if len(shape) != 2 {
		return nil, fmt.Errorf("编码器输出是 %v 维，期望二维", shape)
	}
	cols := int(shape[1])
	if cols != dim {
		return nil, fmt.Errorf("编码器输出宽度是 %d，主模型的输入口要 %d", cols, dim)
	}
	rows := len(data) / cols
	out := make([][]float32, rows)
	for i := range out {
		row := make([]float32, cols)
		copy(row, data[i*cols:(i+1)*cols])
		out[i] = row
	}
	return out, nil
}

// ensure 两个会话一起建（进程内只建一次）。
//
// 为什么「用到哪个建哪个」不行：两个图都在同一个进程里初始化 ORT 环境，
// 分头建就要分头判断是否已初始化，而 ORT 的重复初始化返回的是错误而不是幂等成功
// （与 runner_cgo.go 里那句是同一个坑）。一起建，这条判断就只有一处。
func (e *encoders) ensure(dir string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.loaded {
		return e.loadErr
	}
	e.loaded = true
	if err := setupOrt(); err != nil {
		e.loadErr = err
		return e.loadErr
	}
	v, err := ort.NewDynamicAdvancedSession(dir+"/"+visionModelFile,
		[]string{inPixelValues, inPixelPosition}, []string{outImageFeature}, nil)
	if err != nil {
		e.loadErr = fmt.Errorf("加载视觉编码器 %s 失败: %w", visionModelFile, err)
		return e.loadErr
	}
	a, err := ort.NewDynamicAdvancedSession(dir+"/"+audioModelFile,
		[]string{inMelFeatures, inMelMask}, []string{outMelFeature}, nil)
	if err != nil {
		_ = v.Destroy()
		e.loadErr = fmt.Errorf("加载音频编码器 %s 失败: %w", audioModelFile, err)
		return e.loadErr
	}
	e.vision, e.audio = v, a
	return nil
}

func (e *encoders) visionSession(dir string) (*ort.DynamicAdvancedSession, error) {
	if err := e.ensure(dir); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.vision, nil
}

func (e *encoders) audioSession(dir string) (*ort.DynamicAdvancedSession, error) {
	if err := e.ensure(dir); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.audio, nil
}

// CloseEncoders 释放两个编码器会话（进程退出路径用）。
func CloseEncoders() {
	sharedEncoders.mu.Lock()
	defer sharedEncoders.mu.Unlock()
	if sharedEncoders.vision != nil {
		_ = sharedEncoders.vision.Destroy()
		sharedEncoders.vision = nil
	}
	if sharedEncoders.audio != nil {
		_ = sharedEncoders.audio.Destroy()
		sharedEncoders.audio = nil
	}
	sharedEncoders.loaded = false
	sharedEncoders.loadErr = nil
}
