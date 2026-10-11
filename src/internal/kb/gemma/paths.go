package gemma

// 模型目录的解析与「三件套齐不齐」的判据——纯 Go，不带构建标签。
//
// 为什么单独一个文件：Available() 在工厂选型阶段就会被调（那份二进制到底能不能跑本地嵌入），
// 这一步只碰文件系统、不碰 ONNX Runtime。把它和 cgo 的会话构造分开，
// CGO_ENABLED=0 的构建里这条诊断链照样存在（判据 A5），给出的仍然是「哪个文件不在哪儿」这句实话。

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// modelDirEnv 部署侧覆盖模型目录的环境变量，优先级低于配置键 ai.kb.modelDir。
//
// 为什么不复用 NUPHUS_MODELS_DIR：那个变量指向 .mowen/models（OCR/BGE 那一层），
// 两个域指向不同深度的目录，混用会让「设了一个变量，另一个域悄悄换了模型目录」成为常态。
const modelDirEnv = "MOWEN_KB_MODELS_DIR"

// upwardProbeDepth 向上回溯的层数上限，与 engine/onnx 的模型目录解析取同一个值。
const upwardProbeDepth = 8

// modelPaths 一次嵌入要碰的三个文件，从同一份「目录 + 主文件名」推出来。
//
// 为什么打包成一个结构体而不是让调用方各自拼路径：runner 需要模型文件、
// 引擎需要词表，两处各拼一次就会出现「一边认配置、一边认默认值」的漂移，
// 而它的症状是「模型加载了、词表报缺文件」。
type modelPaths struct {
	Dir       string
	ModelFile string
}

// Model 主 ONNX 文件。
func (p modelPaths) Model() string { return filepath.Join(p.Dir, p.ModelFile) }

// Weights 外部权重（图里按这个名字硬写）。
func (p modelPaths) Weights() string { return p.Model() + weightsFileSuffix }

// Tokenizer 词表文件。
func (p modelPaths) Tokenizer() string { return filepath.Join(p.Dir, tokenizerFile) }

// paths 解析出**放模型文件的那一层**目录与主文件名（只读，绝不创建）。优先级：
//  1. cfg.ModelDir（配置键 ai.kb.modelDir——用户显式指路，唯一能覆盖一切的入口）
//  2. 环境变量 MOWEN_KB_MODELS_DIR
//  3. 从 cwd 向上回溯 .mowen/models/embeddinggemma-2
//  4. 从 exe 目录向上回溯同一处
//
// 3/4 两条都要：go run ./src/cmd/server、从 IDE 的子目录启动、exe 落在项目根或 build/ 下，
// cwd 与 exe 目录谁先命中并不固定（与 engine/onnx/models.go 同一个理由）。
// 找不到时错误里带上「试过了哪些目录」——只说「未找到模型目录」的报错，
// 用户只能靠猜，而猜的方向通常是「我明明下载了」。
func (e *Engine) paths() (modelPaths, error) {
	name := e.modelFileName()
	var tried []string
	if dir := strings.TrimSpace(e.cfg.ModelDir); dir != "" {
		if d, ok := resolveUnder(dir, name); ok {
			return modelPaths{Dir: d, ModelFile: name}, nil
		}
		tried = append(tried, dir+"（ai.kb.modelDir）")
	}
	if dir := strings.TrimSpace(os.Getenv(modelDirEnv)); dir != "" {
		if d, ok := resolveUnder(dir, name); ok {
			return modelPaths{Dir: d, ModelFile: name}, nil
		}
		tried = append(tried, dir+"（"+modelDirEnv+"）")
	}
	for _, base := range []string{cwdUpward(), exeUpward()} {
		if base == "" {
			continue
		}
		if statOK(filepath.Join(base, name)) {
			return modelPaths{Dir: base, ModelFile: name}, nil
		}
		tried = append(tried, base+"（向上探测 .mowen/models/"+modelSubdir+"）")
	}
	return modelPaths{}, fmt.Errorf("未找到 EmbeddingGemma 2 模型目录（要找的文件是 %s）。已试过：%s；"+
		"解决办法：把 q4 导出的三个文件放进仓库的 .mowen/models/%s/，或把配置项 ai.kb.modelDir 指到放它们的那个目录",
		name, strings.Join(tried, " / "), modelSubdir)
}

// resolveUnder 允许 ai.kb.modelDir 指向两种深度：直接放模型文件的那一层，
// 或者 .mowen/models 那样的「模型总目录」。
//
// 为什么要容这第二种：ai.kb.modelDir 与既有的 NUPHUS_MODELS_DIR 长得很像，
// 填的人极可能按「models 根目录」的口径写；此时报错应当指向「再进一层」，
// 而不是让人去把已经摆好的文件挪位置。
func resolveUnder(dir, modelFile string) (string, bool) {
	if statOK(filepath.Join(dir, modelFile)) {
		return dir, true
	}
	sub := filepath.Join(dir, modelSubdir)
	if statOK(filepath.Join(sub, modelFile)) {
		return sub, true
	}
	return "", false
}

func cwdUpward() string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return findModelsSubdirUpward(cwd)
}

func exeUpward() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return findModelsSubdirUpward(filepath.Dir(exe))
}

// findModelsSubdirUpward 从 start 向上回溯，找 .mowen/models/<modelSubdir>。
func findModelsSubdirUpward(start string) string {
	cur := filepath.Clean(start)
	for i := 0; i < upwardProbeDepth; i++ {
		candidate := filepath.Join(cur, ".mowen", "models", modelSubdir)
		if dirOK(candidate) {
			return candidate
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

// modelFileName 本次要加载的主文件名；配置留空＝出厂默认。
//
// 取 Base 是为了让报错里出现的永远是「目录 + 一个文件名」，
// 而不是把用户随手填的绝对路径拼到探测目录后面（那会拼出一个没人能理解的第三种路径）。
func (e *Engine) modelFileName() string {
	name := strings.TrimSpace(e.cfg.ModelFile)
	if name == "" || name == "." {
		return defaultModelFile
	}
	return filepath.Base(filepath.ToSlash(name))
}

// checkFiles 校验模型三件套。dir 是 modelDir 解析出来的那一层，modelFile 是主文件名。
//
// 为什么把权重那份单独解释一句：q4 导出的 174MB 权重**不在** model_q4.onnx 里，
// 而它的文件名是写死在计算图中的（图里 590 个量化张量各自带着 location=model_q4.onnx_data）。
// 于是「给主文件换个名、忘了换兄弟文件」这件事的症状不是「模型不对」，
// 而是 ORT 报一句找不到文件——看起来像没下载全，实际是改名的后果。这一句就把两种猜测分开。
func checkFiles(p modelPaths) error {
	if strings.TrimSpace(p.Dir) == "" {
		return fmt.Errorf("知识库嵌入模型目录为空（不该走到这里：paths 解析应先报错）")
	}
	if p.ModelFile == "" {
		return fmt.Errorf("知识库嵌入模型文件名为空（ai.kb.modelFile 不该被配成空串以外的假值）")
	}
	if !statOK(p.Model()) {
		return fmt.Errorf("缺少嵌入模型文件 %s", p.Model())
	}
	// 只有「权重那份不在」时才去读一次计算图：正常部署这一步只是一次 stat。
	if !statOK(p.Weights()) && usesExternalWeights(p.Model()) {
		return fmt.Errorf("模型 %s 的计算图按名字引用了外部权重 %s（174MB 的量化权重全在那份文件里），但它不在 %s 下；"+
			"要么是没下载全，要么是只改了主文件名——两处必须同名，后者才是图里认的那个名字",
			p.ModelFile, filepath.Base(p.Weights()), p.Dir)
	}
	if !statOK(p.Tokenizer()) {
		return fmt.Errorf("缺少分词器文件 %s", p.Tokenizer())
	}
	return nil
}

// checkEncoderFiles 校验多模态那两个编码器（视觉 / 音频）。
//
// 与 checkFiles 分开查而不是并进「模型三件套」：这两个是**可选**权重，缺它们只意味着
// 图片/音视频进不来，文本检索照常。并进去的症状是「没下编码器 = 整个知识库不可用」，
// 而用户下的那份主模型本来是好的。
func checkEncoderFiles(dir string) error {
	var missing []string
	for _, f := range []string{
		visionModelFile, visionModelFile + weightsFileSuffix,
		audioModelFile, audioModelFile + weightsFileSuffix,
	} {
		if !statOK(filepath.Join(dir, f)) {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("缺少多模态编码器文件 %s（在 %s 下）；这四个文件与主模型同一份 ONNX 导出，"+
			"不装它们图片/音频/视频进不了库，但文本检索不受影响",
			strings.Join(missing, "、"), dir)
	}
	return nil
}

// usesExternalWeights 判断 ONNX 图里是否引用了「主文件名+_data」那份外部权重。
//
// 判据是把文件名当字节串在图里找：外部数据的 location 是以**字符串值**存进 protobuf 的，
// 文件名出现在图里＝这份模型确实把权重放在了外面。读整个文件（q4 那份额外文件不到 0.5MB）
// 换掉「硬要求权重存在」这条会误伤自包含导出（单文件导出的模型根本没有 _data）的规则。
func usesExternalWeights(modelPath string) bool {
	data, err := os.ReadFile(modelPath)
	if err != nil {
		// 读不动就不下判断：主文件刚才已经 stat 过，真正的加载会给出比这里更准的错误。
		return false
	}
	return bytes.Contains(data, []byte(filepath.Base(modelPath)+weightsFileSuffix))
}

func statOK(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// dirOK 目录在不在。与 statOK 分成两个名字是刻意的：
// 上一版这里用同一个判据，把「目录」也按「不是目录才算在」来问，
// 于是模型目录永远探测不到——症状不是报错，而是两条金标准测试一起 skip（假绿）。
func dirOK(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
