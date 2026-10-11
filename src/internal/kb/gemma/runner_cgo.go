//go:build cgo

package gemma

// 这一份是包里**唯一**碰 ONNX Runtime 的代码（另一份 runner_nocgo.go 在纯 Go 构建里顶上）。
//
// 分两份的理由只有一个判据（A5）：CGO_ENABLED=0 的桌面构建里知识库域要照样编译得过，
// 并且在被用到时给出一句「这份二进制没编进 ONNX」。共用一个文件做不到这件事——
// import ort 本身就要求 cgo。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

// ortBuild 告诉不带构建标签的 engine.go：这份二进制里有 ONNX Runtime。
const ortBuild = true

var (
	ortOnce sync.Once
	ortErr  error
)

// setupOrt 初始化进程级 ORT 环境（最多一次）。
//
// 必须先问 IsInitialized：ORT 的环境是**进程全局**的，engine/onnx（OCR、BGE 本地引擎）
// 在同一个进程里也初始化它，而那家封装对重复初始化返回的是错误而不是幂等成功。
// 少了这一句，症状是「知识库嵌入引擎不可用：The onnxruntime has already been initialized」——
// 一句把两个都能自圆其说的模块互相指责的话，而且只在 OCR 先跑过的会话里出现。
func setupOrt() error {
	ortOnce.Do(func() {
		if ort.IsInitialized() {
			return
		}
		if p := dllPath(); p != "" {
			ort.SetSharedLibraryPath(p)
		}
		if err := ort.InitializeEnvironment(); err != nil {
			ortErr = fmt.Errorf("初始化 onnxruntime 环境失败: %w", err)
		}
	})
	return ortErr
}

// dllPath 找 onnxruntime.dll：环境变量 > exe/cwd 旁 > 模型目录同级或上两级。
//
// 与 engine/onnx 的 ort_setup.go 同一套优先级，也复用同两个环境变量名——
// 一台机器上「ONNX 的运行库在哪儿」只该有一个答案，配两次必然出现一边新一边旧。
// 注意这份库要求把 onnxruntime.dll 与 onnxruntime_providers_shared.dll 放在一起。
func dllPath() string {
	if p := strings.TrimSpace(os.Getenv("ONNXRUNTIME_LIB_PATH")); p != "" {
		return normalizeLibPath(p)
	}
	if dir := strings.TrimSpace(os.Getenv("ONNXRUNTIME_LIB_DIR")); dir != "" {
		return normalizeLibPath(filepath.Join(dir, "onnxruntime.dll"))
	}
	for _, s := range searchStarts() {
		for _, rel := range []string{
			"onnxruntime.dll",
			filepath.Join("lib", "onnxruntime.dll"),
			filepath.Join("bin", "onnxruntime.dll"),
		} {
			if p := filepath.Join(s, rel); statOK(p) {
				return p
			}
		}
	}
	// 自包含部署：仓库根的 .mowen/onnxruntime/lib（与模型目录同一层，见 findOrtDllUpward）。
	for _, base := range searchStarts() {
		if p := findOrtDllUpward(base); p != "" {
			return p
		}
	}
	return ""
}

// searchStarts 探测起点：exe 目录与当前目录（谁先命中不固定，两种启动方式都要试）。
func searchStarts() []string {
	var out []string
	if exe, err := os.Executable(); err == nil {
		out = append(out, filepath.Dir(exe))
	}
	if cwd, err := os.Getwd(); err == nil {
		out = append(out, cwd)
	}
	return out
}

// findOrtDllUpward 从 start 向上回溯，找 .mowen/onnxruntime/lib/onnxruntime.dll。
//
// 判据必须是「那枚 dll 在不在」而不是「.mowen 在不在」：src/.mowen 也存在（那是运行期数据根，
// 放着 config.properties），拿目录名当标记会在 src 下就地停下，
// 于是仓库根那份真 dll 永远探不到，报出来的是「找不到模块」这种和路径无关的话。
func findOrtDllUpward(start string) string {
	cur := filepath.Clean(start)
	for i := 0; i < upwardProbeDepth && cur != ""; i++ {
		p := filepath.Join(cur, ".mowen", "onnxruntime", "lib", "onnxruntime.dll")
		if statOK(p) {
			return p
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

// normalizeLibPath 把 Git Bash 式的 /f/Program/... 转成 F:/Program/...：
// LoadLibraryW 认不出前者（它当成当前盘根下的相对路径），于是报「找不到模块」。
func normalizeLibPath(p string) string {
	if len(p) >= 3 && p[0] == '/' && p[2] == '/' {
		return strings.ToUpper(string(p[1])) + ":/" + p[3:]
	}
	return p
}

// ortRunner 一个已建好的 EmbeddingGemma 2 会话。
type ortRunner struct {
	session *ort.DynamicAdvancedSession
	dim     int
}

// newRunner 建会话并**立刻跑一次探测推理**。
//
// 为什么不在这里只建会话、把第一次真推理留给第一条文档：这张图上有三个我们永远不会
// 喂内容的多模态输入，还有 com.microsoft 的量化自定义算子。它们任何一处的形状不对，
// 建会话都可能照样成功（会话只按名字登记 IO），只有第一次 Run 才报出来。
// 于是「探测」必须是推理而不是加载：宁可在这里多花一秒，也不要让一次入库跑到一半
// 才崩——那时台账已经写了、向量已经灌了一半，而报错看起来像「模型跑不动」。
func newRunner(p modelPaths) (runner, error) {
	if err := setupOrt(); err != nil {
		return nil, err
	}
	model := p.Model()
	session, err := ort.NewDynamicAdvancedSession(model,
		[]string{inInputIDs, inAttentionMask, inImageFeatures, inVideoFeatures, inAudioFeatures},
		[]string{outSentenceEmb}, nil)
	if err != nil {
		return nil, fmt.Errorf("加载嵌入模型 %s 失败: %w", model, err)
	}
	r := &ortRunner{session: session, dim: ModelDim}
	if _, err := r.probe(); err != nil {
		_ = session.Destroy()
		return nil, fmt.Errorf("模型 %s 加载后第一次探测推理就失败（多半是图的输入形状或自定义算子对不上，"+
			"不是模型文件没下载全）: %w", model, err)
	}
	return r, nil
}

// 探测用的两枚词元：<eos> 与 <bos>（本模型词表的 1、2 号位，见 added_tokens）。
// 探测只验形状与算子，不含任何正文，所以用哪两枚 specials 都行——只要一定在词表里。
const (
	probeTokenA int32 = 1
	probeTokenB int32 = 2
)

// probe 跑一次 1×2 的最小推理，把整条 IO 口径（含三个空的多模态输入）验通。
func (r *ortRunner) probe() ([][]float32, error) {
	return r.run([][]int32{{probeTokenA, probeTokenB}}, nil, 2, nil)
}

// Run 实现 runner。
func (r *ortRunner) Run(b batch) ([][]float32, error) {
	return r.run(b.IDs, b.Mask, b.Width, b.Media)
}

// mmTensor 把一类软 token 特征变成主模型认的张量；没有就给 [0,512] 的空张量。
//
// 空张量的**第二维必须是 512**：图的声明是 [batch, 512]，写成 [0,0] 会在 Run 时报形状不匹配，
// 而报出来的名字是 image_features——看起来像「这个模型不支持纯文本」，
// 其实是我们把空张量的第二维也空掉了（纯文本推理同样要走这条路径）。
func mmTensor(name string, rows [][]float32) (*ort.Tensor[float32], error) {
	if len(rows) == 0 || len(rows[0]) == 0 {
		return ort.NewEmptyTensor[float32](ort.NewShape(0, int64(multimodalInputDim)))
	}
	width := len(rows[0])
	flat := make([]float32, 0, len(rows)*width)
	for i, row := range rows {
		if len(row) != width {
			return nil, fmt.Errorf("%s 行宽不齐：首行 %d，第 %d 行 %d", name, width, i, len(row))
		}
		flat = append(flat, row...)
	}
	return ort.NewTensor(ort.NewShape(int64(len(rows)), int64(width)), flat)
}

// mediaTensors 拆出三类特征张量（缺哪类给空张量）。
func mediaTensors(mm *mediaInputs) ([]*ort.Tensor[float32], error) {
	var srcs [3][][]float32
	if mm != nil {
		srcs[0], srcs[1], srcs[2] = mm.Image, mm.Video, mm.Audio
	}
	names := []string{inImageFeatures, inVideoFeatures, inAudioFeatures}
	out := make([]*ort.Tensor[float32], 0, 3)
	for i, rows := range srcs {
		t, err := mmTensor(names[i], rows)
		if err != nil {
			for _, done := range out {
				_ = done.Destroy()
			}
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// run 把一批等宽词元送进会话，返回每行一个**独立副本**的向量。
//
// mask 为 nil 表示整行都是真词元（探测走这一条）。
//
// 为什么必须复制：张量的数据归张量所有，函数一返回就 Destroy，
// 直接把 GetData() 的切片递出去就是递一个悬空指针——症状不是立刻崩，
// 而是过一会儿读到垃圾向量并且一路写进库。
func (r *ortRunner) run(ids [][]int32, mask [][]int32, width int, mm *mediaInputs) ([][]float32, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if width <= 0 {
		return nil, fmt.Errorf("嵌入批次宽度非法：%d（每行至少要有 <bos> 和 <eos>）", width)
	}
	rows := len(ids)
	idFlat := make([]int64, 0, rows*width)
	maskFlat := make([]int64, 0, rows*width)
	for i, row := range ids {
		if len(row) != width {
			return nil, fmt.Errorf("批次里没有对齐：第 %d 行长 %d，宽应为 %d", i, len(row), width)
		}
		for _, v := range row {
			idFlat = append(idFlat, int64(v))
		}
		if mask == nil {
			for range row {
				maskFlat = append(maskFlat, 1)
			}
			continue
		}
		if i >= len(mask) || len(mask[i]) != width {
			got := 0
			if i < len(mask) {
				got = len(mask[i])
			}
			return nil, fmt.Errorf("attention_mask 与 input_ids 不同形：词元 %d 行 × %d，掩码 %d 行，第 %d 行宽 %d",
				len(ids), width, len(mask), i, got)
		}
		for _, v := range mask[i] {
			maskFlat = append(maskFlat, int64(v))
		}
	}

	shape := ort.NewShape(int64(rows), int64(width))
	idT, err := ort.NewTensor[int64](shape, idFlat)
	if err != nil {
		return nil, fmt.Errorf("创建 %s 失败: %w", inInputIDs, err)
	}
	defer idT.Destroy()
	maskT, err := ort.NewTensor[int64](shape, maskFlat)
	if err != nil {
		return nil, fmt.Errorf("创建 %s 失败: %w", inAttentionMask, err)
	}
	defer maskT.Destroy()

	// 三个多模态输入：没有媒体时给 0 行的空张量，但第二维必须是声明的 512。
	mmT, err := mediaTensors(mm)
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, t := range mmT {
			_ = t.Destroy()
		}
	}()

	outT, err := ort.NewEmptyTensor[float32](ort.NewShape(int64(rows), int64(r.dim)))
	if err != nil {
		return nil, fmt.Errorf("创建 %s 失败: %w", outSentenceEmb, err)
	}
	defer outT.Destroy()

	inputs := []ort.Value{idT, maskT, mmT[0], mmT[1], mmT[2]}
	if err := r.session.Run(inputs, []ort.Value{outT}); err != nil {
		return nil, fmt.Errorf("推理失败: %w", err)
	}
	data := outT.GetData()
	if len(data) != rows*r.dim {
		return nil, fmt.Errorf("%s 的输出长度是 %d，不是 %d 行 × %d 维；形状口径变了，先核对导出的那一份图",
			outSentenceEmb, len(data), rows, r.dim)
	}
	if dims := outT.GetShape(); len(dims) != 2 || int(dims[1]) != r.dim {
		return nil, fmt.Errorf("%s 的输出形状是 %v，期望 [批, %d]", outSentenceEmb, dims, r.dim)
	}
	out := make([][]float32, rows)
	for i := 0; i < rows; i++ {
		vec := make([]float32, r.dim)
		copy(vec, data[i*r.dim:(i+1)*r.dim])
		out[i] = vec
	}
	return out, nil
}

// Dim 输出维度。它是建会话时按图声明的 ModelDim 定下的，
// 而真实口径由 run 里那两条形状检查把守（不符就报错，不是静默按常量继续）。
func (r *ortRunner) Dim() int { return r.dim }

// Close 销毁会话。
func (r *ortRunner) Close() error {
	if r.session == nil {
		return nil
	}
	err := r.session.Destroy()
	r.session = nil
	if err != nil {
		return fmt.Errorf("销毁嵌入会话失败: %w", err)
	}
	return nil
}
