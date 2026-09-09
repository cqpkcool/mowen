//go:build cgo

package onnx

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

var (
	ortOnce sync.Once
	ortErr  error
)

// setupOrt 在任一本地引擎使用前调用：设置 onnxruntime 共享库路径并初始化全局环境（仅一次）。
//
// 库路径可用 ONNXRUNTIME_LIB_PATH（dll 全路径）或 ONNXRUNTIME_LIB_DIR（所在目录）指定；
// 否则尝试若干候选位置；都找不到时交由 yalue 按默认规则（onnxruntime.dll 须在 PATH / exe 旁）加载。
//
// 注意：yalue/onnxruntime_go 与 onnxruntime 1.29.0 配套，本机已安装
// F:\Program\onnxruntime-win-x64-1.29.0（lib/onnxruntime.dll）。可设置
// ONNXRUNTIME_LIB_PATH=F:\Program\onnxruntime-win-x64-1.29.0\lib\onnxruntime.dll 显式指定。
func setupOrt() error {
	ortOnce.Do(func() {
		if p := dllPath(); p != "" {
			ort.SetSharedLibraryPath(p)
		}
		if err := ort.InitializeEnvironment(); err != nil {
			ortErr = fmt.Errorf("初始化 onnxruntime 环境失败: %w", err)
			return
		}
	})
	return ortErr
}

// dllPath 解析 onnxruntime.dll 路径（优先环境变量，其次候选目录）。
func dllPath() string {
	if p := os.Getenv("ONNXRUNTIME_LIB_PATH"); p != "" {
		return normalizeLibPath(p)
	}
	if dir := os.Getenv("ONNXRUNTIME_LIB_DIR"); dir != "" {
		return normalizeLibPath(filepath.Join(dir, "onnxruntime.dll"))
	}
	cands := []string{
		"onnxruntime.dll",
		filepath.Join("lib", "onnxruntime.dll"),
		filepath.Join("bin", "onnxruntime.dll"),
		"F:/Program/onnxruntime-win-x64-1.29.0/lib/onnxruntime.dll",
		"F:/Program/onnxruntime-win-x64-1.29.0/bin/onnxruntime.dll",
	}
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
			return c
		}
	}
	// 与模型同目录
	if dir, err := resolveModelsDir(); err == nil {
		if p := filepath.Join(dir, "onnxruntime.dll"); statOK(p) {
			return p
		}
	}
	return ""
}

func statOK(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// normalizeLibPath 把形如 /x/... 的 POSIX 风格盘符路径转成 Windows 形式 X:/...，
// 因为 Windows LoadLibraryW 无法识别 /x/ 这种盘符写法（会当成当前盘根下的相对路径）。
// 例如 /f/Program/onnxruntime.dll -> F:/Program/onnxruntime.dll。
func normalizeLibPath(p string) string {
	if len(p) >= 3 && p[0] == '/' && p[2] == '/' {
		drive := strings.ToUpper(string(p[1]))
		return drive + ":/" + p[3:]
	}
	return p
}
