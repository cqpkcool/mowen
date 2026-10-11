package gemma

// 嵌入引擎的骨架：实现 kb.Embedder，把「加载模型」与「算向量」分开。
//
// 本文件是**纯 Go**（不带构建标签），因为它只依赖分词器与一个 runner 抽象；
// 真正碰 ONNX Runtime 的只有 runner_cgo.go。这样做的唯一目的是判据 A5：
// CGO_ENABLED=0 的桌面构建里，知识库域必须**照样编译得过**，同时在被用到时给出一句
// 「这份二进制没有 ONNX」的可见错误——而不是整个包从二进制里消失、调用点跟着编译失败。

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// batch 一批已补齐的模型输入。
//
// 为什么 IDs 与 Mask 必须一起递下去：attention_mask 要标出「哪些列是补出来的」，
// 而这个信息只在补齐的那一刻存在。让 runner 事后从 IDs 里认 <pad>（id 0）反推，
// 等于把两件事押在一个约定上——词元 0 一旦出现在正文里（模型没道理不会产出它），
// mask 就静默错一位，症状是每条长文档的向量都略微偏，而余弦交叉验证照样过。
type batch struct {
	IDs  [][]int32
	Mask [][]int32
	// Width 每行长度（补齐后的等宽），runner 用它拼张量形状。
	Width int
	// Media 这一批要一起送进主模型的软 token 特征（纯文本批为 nil）。
	//
	// 为什么特征走 batch 而不是另开一个 Run 方法：占位符（IDs）与特征必须**同一次 Run**
	// 送进去，主模型按 input_ids 里占位符的出现顺序取特征行。分成两次调用就必然出现
	// 「这一批用了上一批的特征」——那不报错，只是每一条媒体的向量都指向别的东西。
	Media *mediaInputs
}

// runner 一次 ONNX 推理的抽象面。cgo 构建下是真正的 ORT 会话，非 cgo 构建下直接返回不可用。
type runner interface {
	// Run 吃一批已补齐的 input_ids（配等长 attention_mask），吐每行一个句向量。
	Run(b batch) ([][]float32, error)
	Close() error
	// Dim 实际输出维度（从会话的输出口径读出，不是抄常量）。
	Dim() int
}

// Engine EmbeddingGemma 2 的进程内 ONNX 嵌入引擎（kb.Embedder 的实现类）。
type Engine struct {
	cfg  kb.Config
	newR func(modelPaths) (runner, error)

	mu      sync.Mutex
	r       runner
	tok     *bpe
	loadErr error
	loaded  bool
	// dir 模型所在目录（加载成功后记住）。媒体编码器的两个 onnx 与主模型同目录，
	// 每次嵌入都重新解析一遍路径没必要，而解析出来的目录变了却还用旧的更糟。
	dir string
}

// New 构造引擎。这里**不**加载模型，也不读 32MB 的词表：
// 工厂在选型阶段就会调 Available()，那一步只该问「文件在不在、这份二进制带不带 ONNX」。
func New(c kb.Config) kb.Embedder {
	return &Engine{cfg: c, newR: newRunner}
}

// NewWithRunner 注入 runner 构造器（只有测试用：拿一个假 runner 跑完批量/补齐/截断这条链路）。
func NewWithRunner(c kb.Config, newR func(modelPaths) (runner, error)) *Engine {
	return &Engine{cfg: c, newR: newR}
}

func (e *Engine) Name() string { return "embeddinggemma-2-onnx" }

// Available 只问事实，不加载模型：模型/权重/词表三个文件在不在，以及这份二进制带不带 ONNX。
func (e *Engine) Available() (bool, string) {
	if !ortBuild {
		// 这句话是整块功能的可见性出口，措辞要能指向动作：换哪份二进制、去哪儿找。
		return false, "本二进制是 CGO_ENABLED=0 的纯 Go 构建，没有编进 ONNX Runtime，" +
			"跑不了本地嵌入（知识库节点需要带 cgo 的那份 server/desktop 构建）"
	}
	p, err := e.paths()
	if err != nil {
		return false, err.Error()
	}
	if err := checkFiles(p); err != nil {
		return false, err.Error()
	}
	return true, ""
}

// MediaAvailable 媒体这一路能不能真跑：文本可用的前提之外，还要多两个编码器权重文件。
//
// 与 Available 分开问而不是复用它：缺 vision/audio 编码器时**文本检索仍然完全正常**，
// 若让媒体不可用连带把整域判成不可用，症状是「装了模型但知识库整个打不开」——
// 那是把可选能力的缺失升级成了全功能故障。
func (e *Engine) MediaAvailable() (bool, string) {
	if !ortBuild {
		return false, "本二进制是 CGO_ENABLED=0 的纯 Go 构建，没有编进 ONNX Runtime，跑不了媒体嵌入"
	}
	p, err := e.paths()
	if err != nil {
		return false, err.Error()
	}
	if err := checkFiles(p); err != nil {
		return false, err.Error()
	}
	if err := checkEncoderFiles(p.Dir); err != nil {
		return false, err.Error()
	}
	return true, ""
}

func (e *Engine) Dim() int {
	if r := e.loadedRunner(); r != nil {
		return r.Dim()
	}
	return ModelDim
}

func (e *Engine) MaxTokens() int { return e.cfg.MaxTokens }

// EmbedQueries 查询侧（加 queryPrefix）。
func (e *Engine) EmbedQueries(texts []string) ([][]float32, error) {
	return e.embed(texts, queryPrefix)
}

// EmbedPassages 段落侧（加 passagePrefix）。入库走这一条。
func (e *Engine) EmbedPassages(texts []string) ([][]float32, error) {
	return e.embed(texts, passagePrefix)
}

// embed 加前缀 → 分词 → 截断 → 补齐成等长批 → 推理。
//
// 两侧前缀分开是必须的：模型是 task-steered 的，查询走段落通道会静默掉检索质量
// （数值上仍然是一个合法向量，单条交叉验证照样绿）。
//
// 整段持锁跑完，不是只在加载时持锁：ORT 会话在 Run 期间被 Close 就是 use-after-free，
// 症状是随机崩进程而不是报错，而这种崩法查起来最贵。本地一次推理本来就是串行更划算的活。
func (e *Engine) embed(texts []string, prefix string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensureLoadedLocked(); err != nil {
		return nil, err
	}

	maxTok := e.cfg.MaxTokens
	if maxTok <= 0 {
		maxTok = kb.DefaultConfig().MaxTokens
	}
	enc := make([][]int32, len(texts))
	width := 0
	for i, t := range texts {
		ids := e.encodeOne(t, prefix, maxTok)
		enc[i] = ids
		if len(ids) > width {
			width = len(ids)
		}
	}
	out, err := e.r.Run(padBatch(enc, width))
	if err != nil {
		return nil, err
	}
	if len(out) != len(texts) {
		return nil, fmt.Errorf("嵌入引擎返回条数不符：期望 %d，实得 %d", len(texts), len(out))
	}
	return out, nil
}

// MediaInput 一次媒体嵌入的输入，三选一（全空＝报错）。
//
// 形状定义在 kb 那一侧（kb.MediaInput）：kb 要拿它跑整条入库链、要用假替身测，
// 而本包是 kb 的下游（反过来 import kb），类型只能往上提。这里取别名而不是另写一份——
// 另写一份的形状漂移症状是「编译得过、但两边对 Kind 的取值不一致」，运行期才炸。
//
// 三种媒体**不能混在一次调用里**：主模型虽然支持交错输入，但入库的粒度是
// 「一个向量块对应一份可引用的内容」；混在一起之后，检索命中时无法说清命中的是哪一秒、哪一帧。
// 要同时表达「图+文」是上层把图单独入库、文本另建块的事，不是这里塞一起。
type MediaInput = kb.MediaInput

// EmbedMedia 把一份媒体编码成 768 维向量（与文本同一个空间，可以直接和文本查询比余弦）。
//
// 与文本嵌入的两点不同，都是模型的硬要求：
//  1. 媒体**不加** task 前缀——前缀只给文本用，给图像加前缀等于把图挪出训练分布；
//  2. input_ids 里必须按软 token 数摆够占位符，数量由编码器实际产出决定（不是估的）。
func (e *Engine) EmbedMedia(in MediaInput) ([]float32, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensureLoadedLocked(); err != nil {
		return nil, err
	}
	ids, mm, err := e.buildMediaBatch(in)
	if err != nil {
		return nil, err
	}
	b := padBatch([][]int32{ids}, len(ids))
	b.Media = mm
	out, err := e.r.Run(b)
	if err != nil {
		return nil, err
	}
	if len(out) != 1 {
		return nil, fmt.Errorf("嵌入引擎返回条数不符：期望 1，实得 %d", len(out))
	}
	return out[0], nil
}

// buildMediaBatch 媒体 → 「占位符词元 + 软 token 特征」（调用方须持有 e.mu）。
func (e *Engine) buildMediaBatch(in MediaInput) ([]int32, *mediaInputs, error) {
	dir := e.dir
	switch in.Kind {
	case kb.MediaKindImage:
		img, err := decodeImageBytes(in.Image, 1)
		if err != nil {
			return nil, nil, err
		}
		pv, pos, n, err := imageTensor(img, imgMaxSoftTokens)
		if err != nil {
			return nil, nil, err
		}
		feat, err := encodeVision(dir, pv, pos)
		if err != nil {
			return nil, nil, err
		}
		if len(feat) != n {
			return nil, nil, fmt.Errorf("视觉编码器产出 %d 行特征，而按池化公式应是 %d 行；"+
				"两者不一致时占位符就会与特征错位，宁可报错也不要产出一条错位的向量", len(feat), n)
		}
		return mediaTokenIDs(tokenImage, tokenBOI, tokenEOI, len(feat)),
			&mediaInputs{Image: feat}, nil

	case kb.MediaKindVideo:
		// 逐帧编码而不是一次喂一批：每帧的软 token 数由它自己的尺寸决定，
		// 批量跑只返回拼好的一整块，无法再切回「哪一帧贡献了哪几行」。
		var all [][]float32
		counts := make([]int, 0, len(in.Frames))
		for i, raw := range in.Frames {
			frame, err := decodeImageBytes(raw, i+1)
			if err != nil {
				return nil, nil, fmt.Errorf("第 %d 帧: %w", i+1, err)
			}
			pv, pos, n, err := imageTensor(frame, videoMaxSoftTokens)
			if err != nil {
				return nil, nil, fmt.Errorf("第 %d 帧: %w", i+1, err)
			}
			feat, err := encodeVision(dir, pv, pos)
			if err != nil {
				return nil, nil, fmt.Errorf("第 %d 帧: %w", i+1, err)
			}
			if len(feat) != n {
				return nil, nil, fmt.Errorf("第 %d 帧: 视觉编码器产出 %d 行，按池化公式应是 %d 行",
					i+1, len(feat), n)
			}
			all = append(all, feat...)
			counts = append(counts, len(feat))
		}
		return mediaTokenIDsMulti(tokenVideo, tokenBOI, tokenEOI, counts),
			&mediaInputs{Video: all}, nil

	case kb.MediaKindAudio:
		feat, mask, n := melSpectrogram(toFloat64(in.Audio))
		af, err := encodeAudio(dir, feat, mask)
		if err != nil {
			return nil, nil, err
		}
		if len(af) != n {
			return nil, nil, fmt.Errorf("音频编码器产出 %d 行特征，而按每 4 帧一个 token 推算应是 %d 行",
				len(af), n)
		}
		return mediaTokenIDs(tokenAudio, tokenBOA, tokenEOA, len(af)),
			&mediaInputs{Audio: af}, nil
	}
	return nil, nil, errors.New("媒体输入为空：三选一给 Image / Frames / Audio")
}

// toFloat64 波形升精度。mel 那一套（FFT / 窗 / mel 滤波）全部在 float64 上算，
// 而输送层（kb.MediaInput）用 float32——16k×30 秒的波形升一次精度多占 200KB，
// 换来的是 golden 对拍那几个数不会因为精度而漂。
func toFloat64(in []float32) []float64 {
	out := make([]float64, len(in))
	for i, v := range in {
		out[i] = float64(v)
	}
	return out
}

// 「内容是不是空」必须在**加前缀之前**判，而且要按剥掉特殊词元之后的剩余来判：
// 空文档或整篇都是模板字面量的文档一旦带着 task 前缀进模型，喂进去的就是一句前缀本身，
// 算出来是一个与内容无关却完全自洽的向量——它会被当作「这篇文档的向量」写进库，
// 于是每条提问都能召回到它，而引用面板上是一片空白。
func (e *Engine) encodeOne(text, prefix string, maxTok int) []int32 {
	if strings.TrimSpace(e.tok.stripSpecials(text)) == "" {
		return []int32{e.tok.bosID, e.tok.eosID}
	}
	return e.tok.Truncate(e.tok.Encode(prefix+text), maxTok)
}

func (e *Engine) loadedRunner() runner {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.r
}

// ensureLoadedLocked 懒加载模型与词表（调用方须持有 e.mu）。
//
// 失败会被记住并原样重放：一次加载失败通常是「模型文件不在」，
// 反复重试只会把每次嵌入调用都变成一次 174MB 的读盘尝试。
func (e *Engine) ensureLoadedLocked() error {
	if e.loaded {
		return e.loadErr
	}
	e.loaded = true
	p, err := e.paths()
	if err != nil {
		e.loadErr = err
		return e.loadErr
	}
	if err := checkFiles(p); err != nil {
		e.loadErr = err
		return e.loadErr
	}
	tok, err := loadBPE(p.Tokenizer())
	if err != nil {
		e.loadErr = err
		return e.loadErr
	}
	r, err := e.newR(p)
	if err != nil {
		e.loadErr = err
		return e.loadErr
	}
	e.tok = tok
	e.r = r
	e.dir = p.Dir
	if r != nil && r.Dim() != ModelDim {
		e.loadErr = fmt.Errorf("模型实际输出维度是 %d，而代码里钉的常量是 %d；"+
			"换模型要同时改集合维度，先把这两处对齐再入库", r.Dim(), ModelDim)
		_ = r.Close()
		e.r = nil
		return e.loadErr
	}
	return nil
}

// Close 释放会话。非 cgo 构建下从未加载过，安全空操作。
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.r == nil {
		return nil
	}
	err := e.r.Close()
	e.r = nil
	e.loaded = false
	e.loadErr = nil
	return err
}

// padBatch 把变长词元行右补齐到 width，同时产出等形的 attention_mask
// （真实词元记 1，补出来的位置记 0）。
//
// 每行都新建切片而不是复用调用方那一行：mask 与 IDs 必须同源同形，
// 而 encoder 那侧的行是变长的——把短行直接交出去，runner 就得自己再补一次，两处补齐迟早对不上。
func padBatch(enc [][]int32, width int) batch {
	b := batch{Width: width, IDs: make([][]int32, len(enc)), Mask: make([][]int32, len(enc))}
	for i, row := range enc {
		ids := make([]int32, width)
		mask := make([]int32, width)
		copy(ids, row)
		for j := len(row); j < width; j++ {
			ids[j] = padTokenID
		}
		for j := 0; j < len(row); j++ {
			mask[j] = 1
		}
		b.IDs[i] = ids
		b.Mask[i] = mask
	}
	return b
}

// padTokenID 补齐用的词元 id：<pad>，本模型词表里恒为 0。
//
// 这个名字↔数值的关系在 A1 对拍里逐条量过（added_tokens 表里 <pad> 恒为 0）。
// 补齐只服务同一批内的等长要求，attention_mask 会把补出来的位置标成 0。
// 用 0（<pad>）而不是 2（<bos>）：后者会让模型以为那是一段新序列的开头。
const padTokenID int32 = 0

// StatusLine 一句诊断，供节点输出把「模型到底加载没加载、词表多大」摊开。
func (e *Engine) StatusLine() string {
	ok, why := e.Available()
	if !ok {
		return "嵌入引擎 " + e.Name() + " 不可用：" + why
	}
	r := e.loadedRunner()
	if r == nil {
		return "嵌入引擎 " + e.Name() + " 就绪（未加载，首次调用时加载 " + e.modelFileName() + "）"
	}
	return "嵌入引擎 " + e.Name() + " 已加载，维度 " + fmt.Sprint(r.Dim())
}
