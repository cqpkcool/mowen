//go:build cgo

package onnx

import (
	"fmt"
	"os"
	"path/filepath"
)

// resolveModelsDir 解析已存在的模型目录（只读，不创建）。优先级：
//  1. 环境变量 NUPHUS_MODELS_DIR（最高优先级，便于覆盖）
//  2. 项目本地目录 .mowen/models：从 cwd 向上回溯查找（兼容 go run ./src/cmd/server、
//     从 IDE 子目录启动、二进制在根目录或 .build/ 等多种启动方式）
//  3. 项目本地目录 .mowen/models：从 exe 目录向上回溯查找
//  4. 用户数据目录 data_dir/Nuphus/models（降级兜底）
//  5. exe/cwd 相对 desktop/models（兼容 nuphus 旧布局）
//
// 目录内需自备模型文件（不再内置下载器）：OCR 三件套 ch_PP-OCRv4_det/rec.onnx +
// ch_PP-OCR_keys_v1.txt 取自 ModelScope RapidAI/RapidOCR v2.0.7；bge-small-zh.onnx
// 与 vocab.txt 需自行导出。文件齐备后工厂才会选中本地引擎，否则回落桩。
func resolveModelsDir() (string, error) {
	if dir := os.Getenv("NUPHUS_MODELS_DIR"); dir != "" {
		if _, err := os.Stat(dir); err == nil {
			return dir, nil
		}
	}
	// 从 cwd 向上回溯，直到根目录，查找 .mowen/models。
	if cwd, err := os.Getwd(); err == nil {
		if d := findModelsDirUpward(cwd); d != "" {
			return d, nil
		}
	}
	// 从 exe 目录向上回溯；可覆盖「二进制在项目根」或「二进制在 .build/ 子目录」两种情况。
	if exe, err := os.Executable(); err == nil {
		if d := findModelsDirUpward(filepath.Dir(exe)); d != "" {
			return d, nil
		}
	}
	if data := userDataModelsDir(); data != "" {
		if _, err := os.Stat(data); err == nil {
			return data, nil
		}
	}
	if exe, err := os.Executable(); err == nil {
		candidates := []string{
			filepath.Join(filepath.Dir(exe), "desktop", "models"),
			filepath.Join(filepath.Dir(exe), "..", "desktop", "models"),
			filepath.Join(filepath.Dir(exe), "..", "..", "desktop", "models"),
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				return c, nil
			}
		}
	}
	cwd, _ := os.Getwd()
	for _, c := range []string{
		filepath.Join(cwd, "desktop", "models"),
		filepath.Join(cwd, "..", "desktop", "models"),
	} {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("未找到模型目录，请设置 NUPHUS_MODELS_DIR 或把模型放到 ./.mowen/models")
}

// iconModelPath 给出图标检测（YOLO）那枚模型的路径，找不到返回空串。
//
// 为什么它不比 resolveModelsDir 那一条「第一个存在的目录」：那条按目录给优先级，本机
// .mowen/models 在第一档就命中，而 icon_detect.onnx 实测住在用户数据目录（第四档）里。
// 只认第一个命中的目录，形状就是「这台机器明明有模型、工厂却长期选桩」—— 唯一的可见症状是
// desktop_perceive 报 icon_available=false，而没有任何一处报错，因为降级本来就是设计行为。
// 这一路按**文件**逐档找（自包含部署仍然优先），NewYoloOnnx 与判据共用这一个出处。
func iconModelPath() string {
	var dirs []string
	if d, err := resolveModelsDir(); err == nil {
		dirs = append(dirs, d)
	}
	if d := userDataModelsDir(); d != "" {
		dirs = append(dirs, d)
	}
	for _, d := range dirs {
		if p := filepath.Join(d, iconModelFile); statOK(p) {
			return p
		}
	}
	return ""
}

// findModelsDirUpward 从 start 目录向上回溯，查找存在的 .mowen/models 目录。
// 最多回溯 8 层，防止在异常深的目录结构中浪费 IO。
func findModelsDirUpward(start string) string {
	cur := filepath.Clean(start)
	for i := 0; i < 8; i++ {
		candidate := filepath.Join(cur, ".mowen", "models")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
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

func userDataModelsDir() string {
	// 跨平台用户数据目录：先试 HOME/AppData，再试常见路径
	if dir := os.Getenv("APPDATA"); dir != "" {
		return filepath.Join(dir, "Nuphus", "models")
	}
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, "Nuphus", "models")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "share", "Nuphus", "models")
	}
	return ""
}

// validateOcrModels 校验出厂那一本（PP-OCRv4）的三件套是否齐备。
//
// 它是 paddleV4Bundle.validate 的一层薄皮，留着是因为 factory_test.go 那条判据按「模型目录
// 里齐不齐」判 local 档会不会被选中；名单本身已经进了 bundle（v6 那一本有自己的三份文件名）。
// 别再往这里加第二份文件名清单——那正是这张表要消灭的东西。
func validateOcrModels(dir string) error {
	return paddleV4Bundle.validate(dir)
}

// validateEmbedModels 校验 BERT 嵌入模型与词表是否齐备。
func validateEmbedModels(dir string) error {
	need := []string{embedModelFile, vocabFile}
	var missing []string
	for _, f := range need {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("BGE 嵌入模型缺失 (%d): %v", len(missing), missing)
	}
	return nil
}
