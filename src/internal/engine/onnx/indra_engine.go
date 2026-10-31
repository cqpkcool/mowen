//go:build cgo

// Indra 的会话层与 recognize 回路：把 .mowen/models/indra/ 那几枚 ONNX 开成会话，
// 并照搬 源:pipeline.py 的三段——OrtOCR.__init__:266-374（开会话）、detect:380-420（含自适应重检）、
// line_groups:539-561 与 recognize:380-514（分派 + 分箱 + 逐批解码 + 择路）。
//
// 开会话的口径（源:283-342）：
//   - **必需** det.onnx / rec.onnx / meta.json —— 缺一枚直接报错，不降级、不换别的档；
//     rec.int8.onnx 在盘上时优先用它（源:322-325 的 rec_int8 自动判定）；
//   - **可选** order.onnx / orient.onnx / script.onnx / rec_<组>.onnx —— 缺了就少一条支
//     （阅读顺序退回 XY-cut、不做方向判定、整页交基识别器），这与源里同一个文件夹的行为一致；
//   - 线程口径 intra=threads、inter=1，图优化 ORT_ENABLE_ALL（源:288-291）；
//   - **关掉 CPU 内存池**（源:293-297 的实测：批形状一直在变时它只涨不还，onnxruntime 1.31 上
//     10 轮同页 +1.4 GB、40 页扫描峰值 4.9 GB，而速度一点没换来）。
//
// 这一版**刻意不搬**的四支（盘上没有，也都在 docs/indra-ocr-port-onnx-layer.md §6 点名）：
//   - mask.onnx（CenterMask）：本移植的 crop_lines 没有那道掩膜。盘上出现它就直接报错——
//     同一份文件夹让 Python 与 Go 读出两样文字比「这档不可用」坏得多；
//   - lm.npz（语言模型 beam search，源:355-374）：meta 里不带 lm_params 的出厂包用不到；
//   - math.py（公式行 MathRec）；
//   - 线程池（源:277-282 的 ThreadPoolExecutor）：它存在的理由是 OpenCV 会释放 GIL，
//     而本仓的行裁切是纯 Go，交了线程也一样是抢同一颗核。
//
// 判据分工：recognize 的解码回路由 indra_ctc_golden_test.go 用**替身会话**逐笔对拍（291 枚行框）；
// 会话本身、det 的胶水（自适应重检、÷scale、夹到页内）与整页结果由整页 golden 钉（接线那批）。

package onnx

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	ort "github.com/yalue/onnxruntime_go"
)

// indraRecOutput 是一批识别器会话的返回：TS 是时间步宽，
// 三枚数组按行主序平铺（IDs/Conf 是 [批大小, TS]，Lens 是 [批大小]）。
type indraRecOutput struct {
	TS   int
	IDs  []int64
	Conf []float32
	Lens []int64
}

// indraRecRun 是「把一批行带喂给某一路识别器」的接缝：label 是会话名（rec 或 rec_<组>），
// idx 是这批每枚行带在整页行框序列里的下标（顺序即进张量顺序）。
// 产品侧由 indraSessions.recRun 实现；判据侧按账里 npz 回放，靠 idx 钉批次成员与先后（见 indra_ctc_golden_test.go）。
type indraRecRun func(label string, idx []int, x []float32, batch, rows, wm int, widths []int64) (indraRecOutput, error)

// indraScriptRun 是 script.onnx 那一跳的接缝：给一批行带，回类概率（行主序）与
// 「这一版只出一枚概率」那枚旗（源:552 的 p.ndim == 1）。idx 同 indraRecRun。
type indraScriptRun func(idx []int, x []float32, batch, rows, wm int, widths []int64) (p []float32, binary bool, err error)

// indraSessions 是一个 Indra 模型目录开出来的全部会话。
// 六枚必需/可选的单例 + 一张按组名的识别器表；Close 之前不许换目录。
type indraSessions struct {
	// dir 是这个模型目录本身（不是它的上一级），报错时原样回给用户。
	dir string
	// meta 是 meta.json 解出来的识别侧几项（几何、四套字表、分组顺序）。
	meta indraMeta
	// det 是 det.onnx（必需）：一页墨度图 → [1,3,h/2,w/2]。
	det *ort.DynamicAdvancedSession
	// rec 是基识别器（必需）：读 window 高的窗口，token 交词表下标。
	rec *ort.DynamicAdvancedSession
	// script 是行级文字分组分类器（可选：要它和至少一组识别器同时在盘上，源:339-342）。
	script *ort.DynamicAdvancedSession
	// orient 是页级方向（可选）：五类概率，缺了就整页按正放读。
	orient *ort.DynamicAdvancedSession
	// order 是阅读顺序（可选）：缺了 reading_order 退回 XY-cut 基线。
	order *ort.DynamicAdvancedSession
	// groups 是分组识别器，键是 meta.json 里 vocab_<组> 那个 <组>（只收盘上有 rec_<组>.onnx 的，源:331-338）。
	groups map[string]*ort.DynamicAdvancedSession
}

// indraModelsDir 给出 Indra 模型目录（resolveModelsDir 的结果再拼 indraModelSubdir）。
// 目录不在盘上时给出「模型不在盘上」的显式错误——这是裁定 ④ 要求的路径，不是降级提示。
func indraModelsDir() (string, error) {
	root, err := resolveModelsDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, indraModelSubdir)
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("Indra 模型不在盘上：%s（把 det.onnx/rec.onnx/meta.json 等放进去，或设 NUPHUS_MODELS_DIR 指到它的上一级）", dir)
	}
	return dir, nil
}

// openIndraSessions 打开一个模型目录下的全部会话。threads<1 时按源里的缺省 4。
//
// 目录本身先查完再初始化 onnxruntime：mask.onnx 那条裁定与 meta.json 缺失都是**用户侧**
// 的错误，不该被「这台机器没装 onnxruntime」盖掉，也让这两条错误在没装库的机器上可判。
func openIndraSessions(dir string, threads int) (*indraSessions, error) {
	if statOK(filepath.Join(dir, indraMaskFile)) {
		return nil, fmt.Errorf("%s 在盘上，但这一版移植没有搬 CenterMask（源:pipeline.py:428-431 那道掩膜）："+
			"照读会与 Python 在同一份模型上读出两样文字，故直接报错", indraMaskFile)
	}
	metaPath := filepath.Join(dir, indraMetaFile)
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, fmt.Errorf("读 Indra 的 %s 失败（模型不在盘上？）: %w", indraMetaFile, err)
	}
	meta, err := indraParseMeta(raw)
	if err != nil {
		return nil, err
	}
	if err := setupOrt(); err != nil {
		return nil, err
	}
	if threads < 1 {
		threads = 4 // 源:269 的 threads: int = 4
	}
	so, err := ort.NewSessionOptions()
	if err != nil {
		return nil, fmt.Errorf("建 onnxruntime 会话选项失败: %w", err)
	}
	defer so.Destroy()
	if err := so.SetIntraOpNumThreads(threads); err != nil {
		return nil, fmt.Errorf("设置 intra 线程数失败: %w", err)
	}
	if err := so.SetInterOpNumThreads(1); err != nil {
		return nil, fmt.Errorf("设置 inter 线程数失败: %w", err)
	}
	// 源:293-297：批形状一直在变，内存池只涨不还，且没换来速度。
	if err := so.SetCpuMemArena(false); err != nil {
		return nil, fmt.Errorf("关闭 CPU 内存池失败: %w", err)
	}
	if err := so.SetGraphOptimizationLevel(ort.GraphOptimizationLevelEnableAll); err != nil {
		return nil, fmt.Errorf("设置图优化级别失败: %w", err)
	}
	s := &indraSessions{dir: dir, meta: meta, groups: map[string]*ort.DynamicAdvancedSession{}}
	if s.det, err = indraOpenSession(dir, indraDetFile, []string{indraInX}, []string{indraDetOut}, so); err != nil {
		return nil, err
	}
	recFile := indraRecFile
	if statOK(filepath.Join(dir, indraRecInt8File)) {
		recFile = indraRecInt8File // 源:322-325：盘上有 int8 就用它
	}
	if s.rec, err = indraOpenSession(dir, recFile, indraRecInputs, indraRecOutputs, so); err != nil {
		s.Close()
		return nil, err
	}
	if s.order, err = indraOpenOptional(dir, indraOrderFile, indraOrderInputs, indraOrderOutputs, so); err != nil {
		s.Close()
		return nil, err
	}
	if s.orient, err = indraOpenOptional(dir, indraOrientFile, []string{indraInX}, []string{indraProbOut}, so); err != nil {
		s.Close()
		return nil, err
	}
	// 源:331-338：按 meta 的键序逐组看 rec_<组>.onnx 在不在；源:339-342：有组且 script.onnx 在才建分类器。
	for _, g := range meta.Groups {
		sess, err := indraOpenOptional(dir, "rec_"+g.Name+".onnx", indraRecInputs, indraRecOutputs, so)
		if err != nil {
			s.Close()
			return nil, err
		}
		if sess != nil {
			s.groups[g.Name] = sess
		}
	}
	if len(s.groups) > 0 {
		if s.script, err = indraOpenOptional(dir, indraScriptFile, indraRecInputs, []string{indraProbOut}, so); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

// indraRecInputs 是两路识别器（基与各分组）的输入名：行带与真有效宽度。
var indraRecInputs = []string{indraInX, indraInWidths}

// indraRecOutputs 是识别器吐的三路贪心解码结果；LM 那三路（源:469 的 OUT_LM）不请求。
var indraRecOutputs = []string{indraRecGreedy, indraRecConf, indraRecLen}

// indraOrderInputs 是阅读顺序的输入名：十六列行特征与它的掩码。
var indraOrderInputs = []string{indraInFeats, indraInMask}

// indraOrderOutputs 是阅读顺序里本移植用到的三路头（第四路 tab 只喂 table_heads，见装配段注释）。
var indraOrderOutputs = []string{indraOrderPair, "same", indraOrderCls}

// indraOpenSession 打开一枚必需会话（文件不在盘上就报错，源:310-313 的 need()）。
func indraOpenSession(dir, name string, ins, outs []string, so *ort.SessionOptions) (*ort.DynamicAdvancedSession, error) {
	path := filepath.Join(dir, name)
	if !statOK(path) {
		return nil, fmt.Errorf("Indra 的 %s 不在盘上：%s", name, path)
	}
	sess, err := ort.NewDynamicAdvancedSession(path, ins, outs, so)
	if err != nil {
		return nil, fmt.Errorf("打开 %s 失败: %w", name, err)
	}
	return sess, nil
}

// indraOpenOptional 打开一枚可选会话：文件不在盘上回 (nil, nil)，那是源里「少一条支」的形状。
func indraOpenOptional(dir, name string, ins, outs []string, so *ort.SessionOptions) (*ort.DynamicAdvancedSession, error) {
	path := filepath.Join(dir, name)
	if !statOK(path) {
		return nil, nil
	}
	sess, err := ort.NewDynamicAdvancedSession(path, ins, outs, so)
	if err != nil {
		return nil, fmt.Errorf("打开 %s 失败: %w", name, err)
	}
	return sess, nil
}

// Close 收掉所有会话。空槽是合法的（可选会话缺席时就是 nil）。
func (s *indraSessions) Close() {
	for _, sess := range []*ort.DynamicAdvancedSession{s.det, s.rec, s.script, s.orient, s.order} {
		if sess != nil {
			_ = sess.Destroy()
		}
	}
	for _, sess := range s.groups {
		_ = sess.Destroy()
	}
	s.groups = nil
}

// recognizers 把「盘上开了哪几路」翻成分派要的那张表（源:331-342 建 self.groups/self.script 的后果）。
// GroupNames 必须按 meta.json 的键序给：同一枚行框被两组读到、置信度恰好相等时留下先读的那组。
func (s *indraSessions) recognizers() indraRecognizerSet {
	names := make([]string, 0, len(s.groups))
	has := make(map[string]bool, len(s.groups))
	for _, g := range s.meta.Groups {
		if _, ok := s.groups[g.Name]; ok {
			names = append(names, g.Name)
			has[g.Name] = true
		}
	}
	return indraRecognizerSet{GroupNames: names, HasGroup: has, Script: s.script != nil}
}

// indraF32Tensor 把一枚 float32 输入张量按给定形状包起来（调用方负责 Destroy）。
func indraF32Tensor(x []float32, shape ...int64) (*ort.Tensor[float32], error) {
	return ort.NewTensor[float32](ort.NewShape(shape...), x)
}

// detRun 跑一次 det.onnx：回平铺输出与 [1,3,oh,ow] 的后三维。
func (s *indraSessions) detRun(x []float32, h, w int) ([]float32, int, int, error) {
	in, err := indraF32Tensor(x, 1, 1, int64(h), int64(w))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("建 det 输入失败: %w", err)
	}
	defer in.Destroy()
	// 输出形状随输入走（oh=输入高/2），传 nil 让 ORT 按本次前向分配。
	outs := []ort.Value{nil}
	if err := s.det.Run([]ort.Value{in}, outs); err != nil {
		return nil, 0, 0, fmt.Errorf("det 推理失败: %w", err)
	}
	t := outs[0].(*ort.Tensor[float32])
	defer t.Destroy()
	dims := t.GetShape()
	if len(dims) != 4 || dims[1] < 3 {
		return nil, 0, 0, fmt.Errorf("det 输出形状是 %v，该是 [1,3,h/2,w/2]", dims)
	}
	// 张量在 defer 里就没了，数据得拷出来（解码要用整块数组）。
	return append([]float32(nil), t.GetData()...), int(dims[2]), int(dims[3]), nil
}

// detectAt 是源:376-380 的 _detect_at：一页墨度图 → 输入像素上的行框 + 缩放比。
func (s *indraSessions) detectAt(gray []byte, gw, gh, longSide int) ([]indraDetBox, float64, error) {
	x, ph, pw, scale := indraPageToInput(gray, gw, gh, longSide)
	out, oh, ow, err := s.detRun(x, ph, pw)
	if err != nil {
		return nil, 0, err
	}
	return indraDecodeDet(out, oh, ow, indraDetThresh, indraDetMinArea, 0, 0), scale, nil
}

// detect 是源:381-403 的 detect：一次检测、行太小时按目标行高再放大检一次、最后回原页像素并夹到页内。
func (s *indraSessions) detect(gray []byte, gw, gh int) ([]indraDetBox, error) {
	boxes, scale, err := s.detectAt(gray, gw, gh, s.meta.DetLongSide)
	if err != nil {
		return nil, err
	}
	if ls := indraAdaptiveLongSide(boxes, s.meta.DetLongSide); ls > 0 {
		if boxes, scale, err = s.detectAt(gray, gw, gh, ls); err != nil {
			return nil, err
		}
	}
	indraBoxesToPage(boxes, scale, gw, gh)
	return boxes, nil
}

// indraAdaptiveLongSide 是源:381-396 那段「行太小就按目标行高再放大检一次」的判据：
// 回要复检的长边，0 表示不复检。
//
// 三条口径按源钉住：至少 8 枚框才谈中位行高；中位行高 < 9 像素才谈放大；
// 新长边 = min(2048, 现长边×12/中位行高) 向下取整到 32 的倍数，**只放大不缩小**（<= 现行就回 0）。
// 分母那道 max(med, 1) 是源里的形状，真模型给不出 0 高的框，留着只为照抄。
func indraAdaptiveLongSide(boxes []indraDetBox, longSide int) int {
	if len(boxes) < 8 {
		return 0
	}
	med := indraMedianBoxHeight(boxes)
	if float64(med) >= indraAdaptiveMinH {
		return 0
	}
	ls := int(math.Min(indraAdaptiveMaxSide, float64(longSide)*indraAdaptiveTargetH/math.Max(float64(med), 1.0)))
	ls = ls / indraInputMult * indraInputMult
	if ls <= longSide {
		return 0
	}
	return ls
}

// indraBoxesToPage 是源:399-403：det 输出 ÷scale 回到原页像素，再把左右夹到 [0,w]、上下夹到 [0,h]。
//
// numpy 的原地除法是**弱标量**规则（numpy 2.x 不再把 float32 数组升成 float64），
// 所以这一除必须在 float32 上收口再升回来，末位与真实现同形。
func indraBoxesToPage(boxes []indraDetBox, scale float64, gw, gh int) {
	for i := range boxes {
		for k := 0; k < 4; k++ {
			boxes[i][k] = float64(float32(boxes[i][k]) / float32(scale))
		}
		boxes[i][0] = math.Min(math.Max(boxes[i][0], 0), float64(gw))
		boxes[i][2] = math.Min(math.Max(boxes[i][2], 0), float64(gw))
		boxes[i][1] = math.Min(math.Max(boxes[i][1], 0), float64(gh))
		boxes[i][3] = math.Min(math.Max(boxes[i][3], 0), float64(gh))
	}
}

// indraMedianBoxHeight 是源:383-384 那句 np.median(boxes[:,3]-boxes[:,1])：
// 差在 float32 上算（源里的 boxes 就是 float32 数组），偶数枚取中间两枚的**float32**平均。
func indraMedianBoxHeight(boxes []indraDetBox) float32 {
	d := make([]float32, len(boxes))
	for i, b := range boxes {
		d[i] = float32(b[3]) - float32(b[1])
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	n := len(d)
	if n%2 == 1 {
		return d[n/2]
	}
	return (d[n/2-1] + d[n/2]) / 2
}

// recRun 跑一批行带：x 是补白后的张量，widths 是真有效宽度（INT64）。
// idx 只给判据侧钉批次成员用（它在张量里已按同一顺序排好），这里不读。
func (s *indraSessions) recRun(label string, idx []int, x []float32, batch, rows, wm int, widths []int64) (indraRecOutput, error) {
	_ = idx
	sess := s.rec
	if label != indraRecBaseLabel {
		g := strings.TrimPrefix(label, "rec_")
		var ok bool
		if sess, ok = s.groups[g]; !ok {
			return indraRecOutput{}, fmt.Errorf("会话层没有 %s（盘上没有 %s.onnx？）", label, label)
		}
	}
	in, err := indraF32Tensor(x, int64(batch), 1, int64(rows), int64(wm))
	if err != nil {
		return indraRecOutput{}, fmt.Errorf("建 %s 输入失败: %w", label, err)
	}
	defer in.Destroy()
	w, err := ort.NewTensor[int64](ort.NewShape(int64(batch)), widths)
	if err != nil {
		return indraRecOutput{}, fmt.Errorf("建 %s 的 widths 失败: %w", label, err)
	}
	defer w.Destroy()
	outs := []ort.Value{nil, nil, nil}
	if err := sess.Run([]ort.Value{in, w}, outs); err != nil {
		return indraRecOutput{}, fmt.Errorf("%s 推理失败: %w", label, err)
	}
	// 三枚输出在这里拷走再 Destroy：接口把张量交出去，而 defer 会在返回时把内存收回。
	ids, ok := outs[0].(*ort.Tensor[int64])
	if !ok {
		return indraRecOutput{}, fmt.Errorf("%s 的 ids 不是 INT64", label)
	}
	defer ids.Destroy()
	conf, ok := outs[1].(*ort.Tensor[float32])
	if !ok {
		return indraRecOutput{}, fmt.Errorf("%s 的 conf 不是 FLOAT", label)
	}
	defer conf.Destroy()
	lens, ok := outs[2].(*ort.Tensor[int64])
	if !ok {
		return indraRecOutput{}, fmt.Errorf("%s 的 lengths 不是 INT64", label)
	}
	defer lens.Destroy()
	sh := ids.GetShape()
	if len(sh) != 2 || int(sh[0]) != batch {
		return indraRecOutput{}, fmt.Errorf("%s 的 ids 形状是 %v，该是 [%d,T]", label, sh, batch)
	}
	ts := int(sh[1])
	if len(conf.GetData()) != batch*ts || len(lens.GetData()) != batch {
		return indraRecOutput{}, fmt.Errorf("%s 的 conf/lengths 枚数对不上 [%d,%d]/[%d]", label, batch, ts, batch)
	}
	return indraRecOutput{
		TS:   ts,
		IDs:  append([]int64(nil), ids.GetData()...),
		Conf: append([]float32(nil), conf.GetData()...),
		Lens: append([]int64(nil), lens.GetData()...),
	}, nil
}

// scriptRun 跑一批行带过 script.onnx，回类概率（行主序）与二分类旗。idx 同 recRun 不读。
func (s *indraSessions) scriptRun(idx []int, x []float32, batch, rows, wm int, widths []int64) ([]float32, bool, error) {
	_ = idx
	in, err := indraF32Tensor(x, int64(batch), 1, int64(rows), int64(wm))
	if err != nil {
		return nil, false, fmt.Errorf("建 script 输入失败: %w", err)
	}
	defer in.Destroy()
	w, err := ort.NewTensor[int64](ort.NewShape(int64(batch)), widths)
	if err != nil {
		return nil, false, fmt.Errorf("建 script 的 widths 失败: %w", err)
	}
	defer w.Destroy()
	outs := []ort.Value{nil}
	if err := s.script.Run([]ort.Value{in, w}, outs); err != nil {
		return nil, false, fmt.Errorf("script 推理失败: %w", err)
	}
	t := outs[0].(*ort.Tensor[float32])
	defer t.Destroy()
	sh := t.GetShape()
	switch len(sh) {
	case 1:
		return append([]float32(nil), t.GetData()...), true, nil // 源:552 的 p.ndim == 1：这一版只出 cjk 一枚概率
	case 2:
		return append([]float32(nil), t.GetData()...), false, nil
	default:
		return nil, false, fmt.Errorf("script 输出形状是 %v，该是 [B] 或 [B,类数]", sh)
	}
}

// indraRecognize 是源:404-514 的 recognize：深浅两种裁切、行级分派、按宽分箱、
// 逐批解码（折叠→页坐标→置信度），同一枚行框被两组读到时留置信度高的那条读法。
//
// vertical=true 是「竖排页转过 1/4 圈后的那一页」：整页只交 cjk 一组、token 交字符（源:441-445）。
// 空页（0 枚行框）直接回空：源里 crops 为空时 script 那一支也不跑（源:446 的 `and crops`）。
func indraRecognize(gray []byte, gw, gh int, boxes []indraDetBox, m indraMeta, vertical bool,
	r indraRecognizerSet, script indraScriptRun, run indraRecRun) ([]indraReading, error) {
	n := len(boxes)
	if n == 0 {
		return nil, nil
	}
	boxOf := func(j int) [4]float32 {
		return [4]float32{float32(boxes[j][0]), float32(boxes[j][1]), float32(boxes[j][2]), float32(boxes[j][3])}
	}
	// 源:427-437：深浅每行定一次，两条裁切共用；单行那枚的宽既进分派、也是页坐标的尺子。
	dark := make([]bool, n)
	crops := make([][]float32, n)
	cropW := make([]int, n)
	tall := make([][]float32, n)
	for j := 0; j < n; j++ {
		b := boxOf(j)
		dark[j] = indraIsDarkLine(gray, gw, gh, b)
		ink1, _, w1 := indraCropLine(gray, gw, gh, b, m.RecHeight, 1, dark[j])
		crops[j], cropW[j] = ink1, w1
		if m.RecWindow > 1 {
			ink3, _, _ := indraCropLine(gray, gw, gh, b, m.RecHeight, m.RecWindow, dark[j])
			tall[j] = ink3
		} else {
			tall[j] = crops[j] // 源:434-437：没有窗口时 tall 就是 crops 本身
		}
	}
	// 源:440-460：竖排页整页交 cjk；有分类器就先分派再建批次；否则整页交基识别器。
	var names []string
	var sure []bool
	cjkOnly := vertical && r.HasGroup[indraGroupCJK]
	if r.Script && !cjkOnly {
		names = make([]string, n)
		sure = make([]bool, n)
		for i := range names {
			names[i] = indraGroupBase
		}
		batches := indraWidthBatches(cropW, indraMaxBatch, indraMaxRatio, indraMinBucket, indraMaxArea)
		sb := make([]indraScriptBatch, 0, len(batches))
		for _, part := range batches {
			lines := make([][]float32, len(part))
			for k, pos := range part {
				lines[k] = crops[pos]
			}
			x, bb, wm, widths := indraPadBatch(lines, m.RecHeight, indraWidthMul)
			p, binary, err := script(part, x, bb, m.RecHeight, wm, widths)
			if err != nil {
				return nil, err
			}
			sb = append(sb, indraScriptBatch{Sel: part, P: p, Binary: binary})
		}
		var err error
		if names, sure, err = indraLineGroups(n, sb, m.ScriptGroups, r.HasGroup); err != nil {
			return nil, err
		}
	}
	routes := indraRouteGroups(n, vertical, r, names, sure)
	out := make([]indraReading, n)
	bestConf := make([]float64, n)
	for i := range bestConf {
		bestConf[i] = -1.0 // 源:461：best_conf 从 -1 起，第一枚读法一定落账
	}
	for _, rt := range routes {
		widths := make([]int, len(rt.Sel))
		for k, j := range rt.Sel {
			widths[k] = cropW[j]
		}
		v, ok := vocabForLabel(m, rt.Label)
		if !ok {
			return nil, fmt.Errorf("分派发给了 %s，但 meta.json 里没有对应的字表", rt.Label)
		}
		// 源:468-469：基识别器读三行窗口（tall），分组识别器只读单行。
		src, rows := crops, m.RecHeight
		if rt.Label == indraRecBaseLabel {
			src, rows = tall, m.RecHeight*m.RecWindow
		}
		for _, part := range indraWidthBatches(widths, indraMaxBatch, indraMaxRatio, indraMinBucket, indraMaxArea) {
			idx := make([]int, len(part))
			lines := make([][]float32, len(part))
			for k, pos := range part {
				idx[k] = rt.Sel[pos]
				lines[k] = src[idx[k]]
			}
			x, bb, wm, w2 := indraPadBatch(lines, rows, indraWidthMul)
			res, err := run(rt.Label, idx, x, bb, rows, wm, w2)
			if err != nil {
				return nil, err
			}
			// 源:477 的 stride（补白后的宽 ÷ 时间步数）在 indraCtcXs 里现算，那一层的判据在 ctc 那本。
			for k, j := range idx {
				nn := int(res.Lens[k])
				if nn > res.TS {
					return nil, fmt.Errorf("%s 的第 %d 枚行框 lengths=%d 超过时间步数 %d", rt.Label, k, nn, res.TS)
				}
				seq := res.IDs[k*res.TS : k*res.TS+nn]
				pm := res.Conf[k*res.TS : k*res.TS+nn]
				steps, ids, conf := indraCtcCollapse(seq, pm)
				xs := indraCtcXs(steps, boxOf(j), cropW[j], wm, res.TS)
				indraTakeReading(&out[j], &bestConf[j], conf, v, ids, xs, rt.AsChars)
			}
		}
	}
	return out, nil
}

// vocabForLabel 按会话名取字表（rec → meta.Base，rec_<组> → vocab_<组>）。
func vocabForLabel(m indraMeta, label string) (indraVocab, bool) {
	if label == indraRecBaseLabel {
		return m.Base, true
	}
	name := strings.TrimPrefix(label, "rec_")
	for _, g := range m.Groups {
		if g.Name == name {
			return g.Vocab, true
		}
	}
	return indraVocab{}, false
}
