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
// 候选位置（按序）：环境变量 > 当前目录/lib、/bin > F:/Program 硬编码兜底 >
// 「与模型目录同级的 .mowen/onnxruntime/lib/」（自包含部署，推荐）。
// 把 onnxruntime.dll 与 onnxruntime_providers_shared.dll 一并放入该子目录即可，
// 项目不再依赖开发机上的 F:/Program/onnxruntime-... 路径。
func setupOrt() error {
	ortOnce.Do(func() {
		// ORT 的环境是**进程全局**的：同一份二进制里 kb/gemma（EmbeddingGemma 2 嵌入引擎）
		// 也会初始化它，而那家封装对重复初始化返回错误而不是幂等成功。
		// 少了下面这句，症状是「先跑过一次知识库检索，之后 OCR/BGE 全部报
		// 『The onnxruntime has already been initialized』」——两个都对的模块互相指责，
		// 且只在两个域都用过的会话里出现。
		if ort.IsInitialized() {
			return
		}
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
		// 模型目录的同级 .mowen/onnxruntime/lib 子目录（自包含部署：
		// 把 onnxruntime.dll + onnxruntime_providers_shared.dll 一并放入，
		// 不再依赖开发机上的 F:/Program/onnxruntime-... 硬编码路径）。
		if p := filepath.Join(filepath.Dir(dir), "onnxruntime", "lib", "onnxruntime.dll"); statOK(p) {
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
