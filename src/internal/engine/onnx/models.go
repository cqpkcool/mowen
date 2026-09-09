//go:build cgo

package onnx

import (
	"fmt"
	"os"
	"path/filepath"
)

// resolveModelsDir 解析已存在的模型目录（只读，不创建）。优先级：
//  1. 环境变量 NUPHUS_MODELS_DIR（最高优先级，便于覆盖）
//  2. 项目本地目录 ./.mowen/models（运行时态，随仓库/工作区管理，优先于系统目录）
//  3. 用户数据目录 data_dir/Nuphus/models（降级兜底）
//  4. exe 相对 desktop/models、cwd 相对 desktop/models（兼容 nuphus 旧布局）
func resolveModelsDir() (string, error) {
	if dir := os.Getenv("NUPHUS_MODELS_DIR"); dir != "" {
		if _, err := os.Stat(dir); err == nil {
			return dir, nil
		}
	}
	// 项目本地 .mowen/models：cwd 直接命中（server 从项目根启动），
	// 以及 exe 回溯到项目根（二进制常落在 .build/ 下）。
	if cwd, err := os.Getwd(); err == nil {
		local := filepath.Join(cwd, ".mowen", "models")
		if _, err := os.Stat(local); err == nil {
			return local, nil
		}
	}
	if exe, err := os.Executable(); err == nil {
		local := filepath.Join(filepath.Dir(exe), "..", ".mowen", "models")
		if _, err := os.Stat(local); err == nil {
			return local, nil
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
