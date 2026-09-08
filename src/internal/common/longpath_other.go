//go:build !windows

package common

import (
	"os"
	"path/filepath"
)

// mkdirAll 非 Windows 平台无 MAX_PATH 限制，直接走 os.MkdirAll。
func mkdirAll(p string) error {
	if p == "" {
		return os.ErrInvalid
	}
	return os.MkdirAll(p, 0o755)
}

// writeFile 非 Windows 平台直接写。
func writeFile(p string, data []byte, perm os.FileMode) error {
	if p == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, perm)
}
