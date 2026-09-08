//go:build windows

package common

import (
	"os"
	"path/filepath"
	"strings"
)

// longPathThreshold 超过该长度后 Windows 的 MAX_PATH(260) 会让普通路径创建失败。
// 取 240 留足尾部余量：目录本身还要拼上一层文件名。
const longPathThreshold = 240

// mkdirAll Windows 建目录。
//
// 普通调用失败且路径较长时，改用 \\?\ 扩展长度前缀重试一次：
// 该前缀可绕过 MAX_PATH（最长约 32767），要求绝对路径且使用反斜杠。
// 这是「容错率」的关键一环——深层 node_modules 或长中文路径在 Windows 上很常见。
func mkdirAll(p string) error {
	if p == "" {
		return os.ErrInvalid
	}
	err := os.MkdirAll(p, 0o755)
	if err == nil || len(p) < longPathThreshold {
		return err
	}
	if ext, ok := extendedLengthPath(p); ok && ext != p {
		if err2 := os.MkdirAll(ext, 0o755); err2 == nil {
			return nil
		}
	}
	return err
}

// writeFile Windows 写文件，同样具备长路径降级重试。
func writeFile(p string, data []byte, perm os.FileMode) error {
	if p == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil && len(p) < longPathThreshold {
		return err
	}
	err := os.WriteFile(p, data, perm)
	if err == nil || len(p) < longPathThreshold {
		return err
	}
	if ext, ok := extendedLengthPath(p); ok && ext != p {
		if err2 := os.WriteFile(ext, data, perm); err2 == nil {
			return nil
		}
	}
	return err
}

// extendedLengthPath 把绝对路径转成 \\?\ 前缀形式（UNC 走 \\?\UNC\）。
func extendedLengthPath(p string) (string, bool) {
	if strings.HasPrefix(p, `\\?\`) {
		return p, false
	}
	abs := p
	if !filepath.IsAbs(abs) {
		a, err := filepath.Abs(abs)
		if err != nil {
			return "", false
		}
		abs = a
	}
	abs = filepath.Clean(abs)
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(abs, `\\`), true
	}
	return `\\?\` + abs, true
}
