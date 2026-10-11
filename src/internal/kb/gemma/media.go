package gemma

// 多模态预处理：把一张图、一段音频变成 EmbeddingGemma 2 那三个多模态输入口认的特征。
//
// 这一层是**纯 Go**（不碰 ONNX），因此可以单独对拍：golden 向量由 transformers.js 的
// 官方 processor 产出（testdata/media_golden.json），本文件每一步都与它逐值对齐。
//
// 为什么值得为预处理单独建一层并钉 golden：
// 预处理算错了**不会报错**——形状对得上、图跑得通、向量模长照样是 1，
// 唯一症状是检索质量静默变差（图搜出来全是无关的）。这类 bug 只能靠 golden 数值抓。
// 每个公式下面都写了它是从哪份实现抄的、以及「抄错会怎样」。

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"sync"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// 预处理拒绝输入的三种情况。都写成变量而不是就地 errors.New：
// 调用方（入库链路）要把它们翻译成「这个文件跳过、原因是……」的人话，
// 判据必须是可比较的同一个值，而不是每次新建的一句话。
var (
	errNilImage         = errors.New("图像为空")
	errEmptyImage       = errors.New("图像尺寸为空")
	errImageTooSmall    = errors.New("图像太小，缩放后落不到一个 patch 上")
	errImageResize      = errors.New("图像缩放结果与原图尺寸对不上")
	errWAVTooShort      = errors.New("不是合法的 wav（文件太短）")
	errWAVNotRIFF       = errors.New("不是 RIFF/WAVE 文件")
	errWAVBadFmt        = errors.New("wav 的 fmt 段不完整")
	errWAVNotPCM16      = errors.New("只认 16bit PCM 的 wav")
	errImageDecodeEmpty = errors.New("图像字节为空")
)

// 图像侧参数，逐字来自模型仓库的 processor_config.json（image_processor 段）。
const (
	imgPatchSize  = 16 // patch_size
	imgPoolKernel = 3  // pooling_kernel_size：每 3×3 个 patch 池成 1 个软 token
	// max_soft_tokens：一张图默认占 280 个软 token；视频帧减半（见 videoMaxSoftTokens）。
	imgMaxSoftTokens   = 280
	videoMaxSoftTokens = 140
	// imgRescale 像素值域压缩系数（1/255）。注意 do_normalize=false、mean/std 都是 0/1，
	// 所以**不要再减均值除方差**——多减一次不报错，只是把图挪出训练分布。
	imgRescale = 1.0 / 255.0
)

// 音频侧参数，逐字来自 preprocessor_config.json。
const (
	audioSampleRate  = 16000
	audioFFTLength   = 512    // fft_length
	audioFrameLength = 320    // frame_length
	audioHopLength   = 160    // hop_length
	audioFeatureSize = 128    // feature_size（mel 通道数）
	audioMinFreq     = 0.0    // min_frequency
	audioMaxFreq     = 8000.0 // max_frequency
	audioMelFloor    = 0.001  // mel_floor，且是**加上去**（mel_floor_mode=add）而不是截断
	audioMaxSamples  = 480000 // 30 秒上限，超了截断
	audioPadMultiple = 128    // 波形先右补到 128 的整数倍
)

// decodeImageBytes 图像字节 → image.Image。
//
// 格式在这里注册而不是由调用方传解码好的图：kb 那一侧只递字节（见 kb.MediaInput），
// 而「认哪些格式」是解码器自己的事——写在调用方就会出现「上传面板放行了 .webp、
// 嵌入器说不认」这种两头清单打架（症状是一句「图片解码失败」，谁也看不出是清单问题）。
//
// seq 只用来把「第几帧」写进报错：一段视频有 8 帧，说清是哪一帧坏了才修得动。
func decodeImageBytes(b []byte, seq int) (image.Image, error) {
	if len(b) == 0 {
		return nil, errImageDecodeEmpty
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		if seq > 1 {
			return nil, fmt.Errorf("第 %d 帧解码失败（只认 png/jpeg/gif/bmp/tiff/webp）: %w", seq, err)
		}
		return nil, fmt.Errorf("图片解码失败（只认 png/jpeg/gif/bmp/tiff/webp）: %w", err)
	}
	return img, nil
}

// maxPatchesOf 软 token 预算 → 最多几个 patch（池化核的平方倍）。
func maxPatchesOf(maxSoftTokens int) int {
	return maxSoftTokens * imgPoolKernel * imgPoolKernel
}

// imageTensor 一张图 → vision encoder 的两枚输入 + 这张图的软 token 数。
//
// 返回：pixelValues [maxPatches][patchSize*patchSize*3]、positions [maxPatches][2]、软 token 数。
// 两枚都**补齐到 maxPatches**：patch 补 0、position 补 -1（图内靠 position 为负认出补出来的位置，
// 若补 0 会被当成左上角那个真 patch）。
func imageTensor(img image.Image, maxSoftTokens int) ([][]float32, [][2]int64, int, error) {
	if img == nil {
		return nil, nil, 0, errNilImage
	}
	b := img.Bounds()
	h, w := b.Dy(), b.Dx()
	if h <= 0 || w <= 0 {
		return nil, nil, 0, errEmptyImage
	}
	th, tw, err := planImageSize(h, w, maxSoftTokens)
	if err != nil {
		return nil, nil, 0, err
	}
	rgb, err := toRescaledRGB(img, tw, th)
	if err != nil {
		return nil, nil, 0, err
	}
	maxPatches := maxPatchesOf(maxSoftTokens)
	patches, positions, numPatches := patchify(rgb, th, tw, maxPatches)
	return patches, positions, numPatches / (imgPoolKernel * imgPoolKernel), nil
}

// planImageSize 保持长宽比地算目标尺寸（对齐 transformers.js 的
// get_aspect_ratio_preserving_size）。
//
// 缩放目标不是「某几个固定尺寸之一」，而是**按像素总数**反推：软 token 预算 × 池化核² × patch²
// 是这张图允许占用的总像素，再按原图的长宽比分配。于是竖图和横图各自占满预算但不失真。
// 两边都必须落到 side_mult=48（=池化核×patch）的整数倍，否则池化时余出半块。
func planImageSize(h, w, maxSoftTokens int) (int, int, error) {
	maxPatches := maxPatchesOf(maxSoftTokens)
	targetPx := float64(maxPatches * imgPatchSize * imgPatchSize)
	factor := math.Sqrt(targetPx / float64(h*w))
	sideMult := imgPoolKernel * imgPatchSize

	th := int(math.Floor(factor*float64(h)/float64(sideMult))) * sideMult
	tw := int(math.Floor(factor*float64(w)/float64(sideMult))) * sideMult
	if th == 0 && tw == 0 {
		return 0, 0, errImageTooSmall
	}
	maxSide := (maxPatches / (imgPoolKernel * imgPoolKernel)) * sideMult
	switch {
	case th == 0:
		th = sideMult
		tw = min(int(math.Floor(float64(w)/float64(h)))*sideMult, maxSide)
	case tw == 0:
		tw = sideMult
		th = min(int(math.Floor(float64(h)/float64(w)))*sideMult, maxSide)
	}
	if th <= 0 || tw <= 0 {
		return 0, 0, errImageTooSmall
	}
	return th, tw, nil
}

// toRescaledRGB 转 RGB → 缩放到 tw×th → 压到 [0,1]，返回 HWC 排布的扁平数组。
//
// 缩放核自己实现 Catmull-Rom（双三次，a=-0.5）而不用 x/image/draw 的封装：
// 那套封装的采样网格与官方实现（sharp/PIL）差约 0.2 像素，在渐变类的平滑图上就能量出
// 5% 的像素差。这个差异不报错、也不改变语义，只会让 golden 失去闸门作用——
// 「数值对不上」必须意味着「实现错了」，否则以后真错时也看不出来。
func toRescaledRGB(img image.Image, tw, th int) ([]float32, error) {
	sb := img.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return nil, errEmptyImage
	}
	// 统一取一份 RGBA 像素，避免对每个采样点走一次接口断言（4×4=16 次/像素）。
	tmp := image.NewRGBA(image.Rect(0, 0, sw, sh))
	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			tmp.Set(x, y, img.At(sb.Min.X+x, sb.Min.Y+y))
		}
	}
	px := tmp.Pix
	out := make([]float32, tw*th*3)
	o := 0
	for y := 0; y < th; y++ {
		sy := (float64(y)+0.5)*float64(sh)/float64(th) - 0.5
		y0 := int(math.Floor(sy))
		dy := sy - float64(y0)
		wy := catmullRomWeights(dy)
		for x := 0; x < tw; x++ {
			sx := (float64(x)+0.5)*float64(sw)/float64(tw) - 0.5
			x0 := int(math.Floor(sx))
			dx := sx - float64(x0)
			wx := catmullRomWeights(dx)
			for c := 0; c < 3; c++ {
				sum := 0.0
				for j := 0; j < 4; j++ {
					yy := clampInt(y0+j-1, 0, sh-1)
					for i := 0; i < 4; i++ {
						xx := clampInt(x0+i-1, 0, sw-1)
						sum += wy[j] * wx[i] * float64(px[(yy*sw+xx)*4+c])
					}
				}
				v := sum
				if v < 0 {
					v = 0
				} else if v > 255 {
					v = 255
				}
				out[o+c] = float32(v) * imgRescale
			}
			o += 3
		}
	}
	return out, nil
}

// catmullRomWeights 四个采样点的 Catmull-Rom 权重（a=-0.5）。
func catmullRomWeights(d float64) [4]float64 {
	var w [4]float64
	for k := -1; k <= 2; k++ {
		u := math.Abs(d - float64(k))
		var v float64
		switch {
		case u < 1:
			v = 1.5*u*u*u - 2.5*u*u + 1
		case u < 2:
			v = -0.5*u*u*u + 2.5*u*u - 4*u + 2
		}
		w[k+1] = v
	}
	return w
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// patchify 把 HWC 像素切成 patch，并给出每个 patch 的轴向位置。
//
// 排布与 Python 侧等价：CHW.reshape(C, pH, ps, pW, ps).permute(1,3,2,4,0).reshape(pH*pW, ps*ps*C)。
// 这个 permute 的结果让**每个 patch 内部**就是 HWC 顺序，所以可以直接从 HWC 源数据顺序读，
// 不必先做一次通道转换——少一次转换就少一处能把通道顺序写反的地方（写反了照样跑得通）。
func patchify(rgb []float32, h, w, maxPatches int) ([][]float32, [][2]int64, int) {
	nph, npw := h/imgPatchSize, w/imgPatchSize
	numPatches := nph * npw
	patchDim := imgPatchSize * imgPatchSize * 3

	patches := make([][]float32, maxPatches)
	for i := range patches {
		patches[i] = make([]float32, patchDim)
	}
	positions := make([][2]int64, maxPatches)
	for i := range positions {
		positions[i] = [2]int64{-1, -1} // 补出来的位置：图内靠 -1 认出（不能填 0，那是左上角）
	}
	for ph := 0; ph < nph; ph++ {
		for pw := 0; pw < npw; pw++ {
			p := ph*npw + pw
			if p >= maxPatches {
				break
			}
			row := patches[p]
			o := 0
			for dy := 0; dy < imgPatchSize; dy++ {
				base := ((ph*imgPatchSize + dy) * w) + pw*imgPatchSize
				for dx := 0; dx < imgPatchSize; dx++ {
					src := (base + dx) * 3
					row[o] = rgb[src]
					row[o+1] = rgb[src+1]
					row[o+2] = rgb[src+2]
					o += 3
				}
			}
			// meshgrid(arange(W), arange(H), indexing="xy") → [列, 行]
			positions[p] = [2]int64{int64(pw), int64(ph)}
		}
	}
	return patches, positions, numPatches
}

// melSpectrogram 一段 16k 单声道波形 → log-mel 特征、逐帧有效掩码、软 token 数。
//
// 对齐 transformers.js 的 spectrogram(power=1) + Gemma4 的半因果补齐：
//   - 波形先右补到 128 的整数倍（与官方 feature extractor 的 pad_to_multiple_of 同值）；
//   - 再**只在左边**补 frame_length/2=160（semicausal：右边没有未来样本可补，
//     补了等于给每一帧喂了不属于它的上下文，掩码算出来的有效帧数也会跟着错）；
//   - 每帧取 frame_length=320 点 × hann 窗 → 512 点 FFT → **幅度谱**（power=1：
//     先算模方再开方，直接算模会在量化边界上有 1ulp 差异）；
//   - 过 128 通道 mel 滤波（HTK 刻度）→ 加 mel_floor → 取自然对数（log_mel='log'）。
func melSpectrogram(pcm []float64) ([][]float32, []bool, int) {
	wave := padWave(pcm)
	numFrames := audioNumFrames(len(pcm))
	mel := melFilters()
	feat := make([][]float32, numFrames)
	mask := make([]bool, numFrames)
	fft := newFFT(audioFFTLength)
	buf := make([]float64, audioFFTLength)
	spec := make([]float64, audioFFTLength/2+1)

	for i := 0; i < numFrames; i++ {
		off := i * audioHopLength
		for j := 0; j < audioFFTLength; j++ {
			buf[j] = 0
		}
		for j := 0; j < audioFrameLength; j++ {
			if off+j < len(wave) {
				buf[j] = wave[off+j]
			}
		}
		for j := 0; j < audioFrameLength; j++ {
			buf[j] *= hannWindow[j]
		}
		fft.realTransform(spec, buf)
		row := make([]float32, audioFeatureSize)
		for m := 0; m < audioFeatureSize; m++ {
			sum := 0.0
			f := mel[m]
			for k := 0; k < len(spec); k++ {
				if f[k] != 0 {
					sum += f[k] * spec[k]
				}
			}
			row[m] = float32(math.Log(sum + audioMelFloor))
		}
		feat[i] = row
		// 一帧有效 ⟺ 它读到的最后一个样本（unfold 宽度是 frame_length+1）是真实音频。
		mask[i] = sampleValid(len(pcm), off+audioFrameLength)
	}
	// 音频编码器两次 stride-2 卷积：每 4 帧收成 1 个软 token。
	tokens := 0
	for i := 0; i < numFrames; i += 4 {
		if mask[i] {
			tokens++
		}
	}
	return feat, mask, tokens
}

// audioNumFrames 帧数，对齐 Gemma4 的 override：
// floor((N + pad_left - (frame_length+1)) / hop) + 1。
//
// 为什么要单独写死而不是用「通用」的 floor(1+(N-frame_length)/hop)：
// 官方按 unfold(size=frame_length+1) 数帧，两者在尾部差一帧；
// 差一帧不会报错，只是最后一帧的 mel 全零，而它恰好落在掩码之外的边缘。
func audioNumFrames(n int) int {
	padLeft := audioFrameLength / 2
	n = min(n, audioMaxSamples)
	f := (n + padLeft - (audioFrameLength + 1)) / audioHopLength
	if f < 0 {
		return 0
	}
	return f + 1
}

// padWave 右补到 128 的整数倍，再左补 160（半因果）。
func padWave(pcm []float64) []float64 {
	n := len(pcm)
	if n > audioMaxSamples {
		n = audioMaxSamples
	}
	pad := 0
	if r := n % audioPadMultiple; r != 0 {
		pad = audioPadMultiple - r
	}
	padLeft := audioFrameLength / 2
	out := make([]float64, padLeft+n+pad)
	copy(out[padLeft:], pcm[:n])
	return out
}

// sampleValid 第 i 个样本位置（以左补后的坐标为基准）是不是真实音频。
func sampleValid(n, idx int) bool {
	if n > audioMaxSamples {
		n = audioMaxSamples
	}
	padLeft := audioFrameLength / 2
	return idx >= padLeft && idx < padLeft+n
}

// ---------- 窗函数与 mel 滤波器（惰性生成一次，进程内复用） ----------

var (
	mediaOnce   sync.Once
	hannWindow  []float64
	melBank     [][]float64
	mediaPreErr error
)

func ensureMediaTables() {
	mediaOnce.Do(func() {
		hannWindow = hannPeriodic(audioFrameLength)
		melBank, mediaPreErr = buildMelFilters()
	})
}

// hannPeriodic 长度 M 的周期 hann 窗：先按 M+1 生成再截前 M 个。
//
// 为什么是 M+1 生成：numpy.hanning(M) 是**对称**窗，而 STFT 要的是周期窗（首尾不重复计入）；
// 官方实现走的正是 hanning(M+1)[:M]。用对称窗不报错，只是窗口两端各多压一点，
// 与训练时的分帧不一致。
func hannPeriodic(m int) []float64 {
	n := m + 1
	w := make([]float64, m)
	f := 2 * math.Pi / float64(n-1)
	for i := 0; i < m; i++ {
		w[i] = 0.5 - 0.5*math.Cos(float64(i)*f)
	}
	return w
}

func melFilters() [][]float64 {
	ensureMediaTables()
	return melBank
}

// buildMelFilters 128×257 的三角 mel 滤波矩阵（HTK 刻度、不做 slaney 归一化）。
//
// 三个容易抄错、且错了只会静默掉质量的点：
//  1. 频率刻度是 htk（2595·log10(1+f/700)），不是 slaney；
//  2. FFT 频率轴用 linspace(0, sr/2, 257)（含 Nyquist），不是按 bin 宽度递推——
//     后者在 257 上会累积出约 0.4Hz 的偏移，高频段滤波器中心跟着偏；
//  3. triangularize_in_mel_space=false：三角是在**线性频率轴**上搭的。
func buildMelFilters() ([][]float64, error) {
	bins := audioFFTLength/2 + 1
	melMin := hertzToMel(audioMinFreq)
	melMax := hertzToMel(audioMaxFreq)
	melFreqs := linspace(melMin, melMax, audioFeatureSize+2)
	filterFreqs := make([]float64, len(melFreqs))
	for i, m := range melFreqs {
		filterFreqs[i] = melToHertz(m)
	}
	fftFreqs := linspace(0, math.Floor(audioSampleRate/2), bins)

	diff := make([]float64, len(filterFreqs)-1)
	for i := range diff {
		diff[i] = filterFreqs[i+1] - filterFreqs[i]
	}
	out := make([][]float64, audioFeatureSize)
	for m := 0; m < audioFeatureSize; m++ {
		row := make([]float64, bins)
		for j := 0; j < bins; j++ {
			down := -(filterFreqs[m] - fftFreqs[j]) / diff[m]
			up := (filterFreqs[m+2] - fftFreqs[j]) / diff[m+1]
			v := math.Min(down, up)
			if v < 0 {
				v = 0
			}
			row[j] = v
		}
		out[m] = row
	}
	return out, nil
}

func hertzToMel(f float64) float64 { return 2595.0 * math.Log10(1.0+f/700.0) }
func melToHertz(m float64) float64 { return 700.0 * (math.Pow(10, m/2595.0) - 1.0) }

func linspace(start, end float64, n int) []float64 {
	out := make([]float64, n)
	if n == 1 {
		out[0] = start
		return out
	}
	step := (end - start) / float64(n-1)
	for i := range out {
		out[i] = start + step*float64(i)
	}
	return out
}

// decodeWAV16bitPCM 解 16bit PCM 的 wav → 归一化到 [-1,1) 的样本。
//
// 为什么入库链路先让 ffmpeg 统一转码成「16k 单声道 16bit wav」再来解：
// mp3/aac/flac/m4a 各自一套容器与编码，逐个引解码器会把这条链路变成维护债；
// 转码这一步交出去之后，这里只需要认一种最简单、零依赖、可被 golden 钉住的格式。
//
// 只认 16bit PCM 而不是顺便兼容 24/32bit float：多认一种格式就多一处
// 「整段音频听得到但向量是噪声」的静默失败——那种失败在检索指标上才看得出来。
func decodeWAV16bitPCM(b []byte) ([]float64, error) {
	if len(b) < 44 {
		return nil, errWAVTooShort
	}
	if string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, errWAVNotRIFF
	}
	var (
		channels int
		rate     int
		bits     int
		data     []byte
	)
	i := 12
	for i+8 <= len(b) {
		id := string(b[i : i+4])
		size := int(b[i+4]) | int(b[i+5])<<8 | int(b[i+6])<<16 | int(b[i+7])<<24
		body := i + 8
		if body > len(b) {
			break
		}
		switch id {
		case "fmt ":
			if body+16 > len(b) {
				return nil, errWAVBadFmt
			}
			channels = int(b[body+2]) | int(b[body+3])<<8
			rate = int(b[body+4]) | int(b[body+5])<<8 | int(b[body+6])<<16 | int(b[body+7])<<24
			bits = int(b[body+14]) | int(b[body+15])<<8
		case "data":
			end := body + size
			if end > len(b) {
				end = len(b)
			}
			data = b[body:end]
		}
		i = body + size + size%2
	}
	if bits != 16 || len(data) < 2 {
		return nil, errWAVNotPCM16
	}
	if rate != audioSampleRate {
		return nil, fmt.Errorf("音频采样率是 %dHz，模型要 %dHz（转码那一步没有生效）", rate, audioSampleRate)
	}
	n := len(data) / 2
	out := make([]float64, n/channels)
	if channels <= 1 {
		for k := 0; k < n; k++ {
			out[k] = float64(int16(b2i(data[k*2], data[k*2+1]))) / 32768
		}
		return out, nil
	}
	// 多声道按样本交错取平均：音频编码器只吃单声道，取第一路会丢掉另一路的能量。
	for k := 0; k < len(out); k++ {
		sum := 0.0
		for c := 0; c < channels; c++ {
			idx := (k*channels + c) * 2
			if idx+1 < len(data) {
				sum += float64(int16(b2i(data[idx], data[idx+1]))) / 32768
			}
		}
		out[k] = sum / float64(channels)
	}
	return out, nil
}

func b2i(lo, hi byte) uint16 { return uint16(lo) | uint16(hi)<<8 }

// 媒体占位符的词元 id，逐条来自模型仓库 config.json（不是从词表猜的）。
//
// 这些 id 是**训出来的特殊词元**：模型在训练时就是「看到 <|image|> 这个位置，
// 去 image_features 里按出现顺序取下一行特征」。写成别的 id（哪怕在词表里合法）
// 不报错，只是把媒体特征摆错了位置——症状是检索质量归零而向量照样是单位向量。
const (
	tokenBOS   int32 = 2      // <bos>
	tokenEOS   int32 = 1      // <eos>
	tokenBOI   int32 = 255999 // 图像块开始
	tokenEOI   int32 = 258882 // 图像块结束
	tokenBOA   int32 = 256000 // 音频块开始
	tokenEOA   int32 = 258883 // 音频块结束
	tokenImage int32 = 258880 // <|image|>
	tokenAudio int32 = 258881 // <|audio|>
	tokenVideo int32 = 258884 // <|video|>
)

// mediaTokenIDs 拼一条媒体输入的词元序列：<bos> 块头 N×占位符 块尾 <eos>。
//
// N 必须等于这批媒体产出的软 token 行数——主模型在 Run 时会数 input_ids 里的占位符个数
// 并与特征行数对账，对不上直接报错。所以 N 只能从编码器/池化公式推出来，不能估。
func mediaTokenIDs(mediaTok, begin, end int32, n int) []int32 {
	out := make([]int32, 0, n+4)
	out = append(out, tokenBOS, begin)
	for i := 0; i < n; i++ {
		out = append(out, mediaTok)
	}
	return append(out, end, tokenEOS)
}

// mediaTokenIDsMulti 多块串联（视频：每一帧一个块，块之间不再加分隔符）。
func mediaTokenIDsMulti(mediaTok, begin, end int32, counts []int) []int32 {
	out := []int32{tokenBOS}
	for _, n := range counts {
		out = append(out, begin)
		for i := 0; i < n; i++ {
			out = append(out, mediaTok)
		}
		out = append(out, end)
	}
	return append(out, tokenEOS)
}

// mediaInputs 一次推理里要送进主模型的三类软 token 特征（没有的留空）。
//
// 三类分开而不是合成一个 "features" 数组：主模型按**输入口**区分模态，
// 而每个输入口的行数必须与 input_ids 里对应占位符的个数相等——合在一起就对不上账了。
type mediaInputs struct {
	Image [][]float32
	Video [][]float32
	Audio [][]float32
}

// ---------- 实数 FFT（512 点，radix-2） ----------

// fft 定长实数输入 FFT。realTransform 输出**幅度谱**（power=1 口径：模方后开方）。
type fft struct {
	n     int
	rev   []int
	cos   []float64
	sin   []float64
	re    []float64
	im    []float64
	level int
}

func newFFT(n int) *fft {
	if n <= 0 || (n&(n-1)) != 0 {
		return nil
	}
	level := 0
	for 1<<level < n {
		level++
	}
	rev := make([]int, n)
	for i := 0; i < n; i++ {
		rev[i] = rev[i>>1]>>1 | ((i & 1) << (level - 1))
	}
	half := n / 2
	cos := make([]float64, half)
	sin := make([]float64, half)
	for i := 0; i < half; i++ {
		cos[i] = math.Cos(2 * math.Pi * float64(i) / float64(n))
		sin[i] = math.Sin(2 * math.Pi * float64(i) / float64(n))
	}
	return &fft{n: n, rev: rev, cos: cos, sin: sin, re: make([]float64, n), im: make([]float64, n), level: level}
}

// realTransform 把 buf（长度 n，不足补零）变成幅度谱写进 spec（长度 n/2+1）。
func (f *fft) realTransform(spec, buf []float64) {
	if f == nil || len(spec) != f.n/2+1 {
		return
	}
	n := f.n
	for i := 0; i < n; i++ {
		f.re[f.rev[i]] = buf[i]
		f.im[f.rev[i]] = 0
	}
	for size := 2; size <= n; size <<= 1 {
		half := size >> 1
		step := n / size
		for i := 0; i < n; i += size {
			for j := i; j < i+half; j++ {
				k := j - i
				c := f.cos[k*step]
				s := f.sin[k*step]
				tre := f.re[j+half]*c - f.im[j+half]*s
				tim := f.re[j+half]*s + f.im[j+half]*c
				f.re[j+half] = f.re[j] - tre
				f.im[j+half] = f.im[j] - tim
				f.re[j] += tre
				f.im[j] += tim
			}
		}
	}
	for i := 0; i < len(spec); i++ {
		spec[i] = math.Sqrt(f.re[i]*f.re[i] + f.im[i]*f.im[i])
	}
}
