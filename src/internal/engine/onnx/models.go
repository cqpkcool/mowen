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

// LocalModelsDir 返回项目本地模型目录（./.mowen/models）。
// 作为下载/CLI 的默认落盘位置，与 resolveModelsDir 第 2 优先级保持一致。
func LocalModelsDir() string {
	if cwd, err := os.Getwd(); err == nil {
		return filepath.Join(cwd, ".mowen", "models")
	}
	return filepath.Join(".mowen", "models")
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

// validateOcrModels 校验 PP-OCRv4 三件套是否齐备。
func validateOcrModels(dir string) error {
	need := []string{detModelFile, recModelFile, dictFile}
	var missing []string
	for _, f := range need {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("PaddleOCR 模型缺失 (%d): %v", len(missing), missing)
	}
	return nil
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
