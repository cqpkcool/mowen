//go:build !windows

package wordfix

import "errors"

// refreshFields 非 Windows 上没有 Word 自动化可用：这一支只服务 Windows 桌面交付，
// 别的平台上收尾按「本机做不了」处理（原文件不动，用户打开时照旧弹一次、点「是」就有目录）。
func refreshFields(string) error {
	return errors.New("只有 Windows 上装了 Word 才能刷新域")
}
