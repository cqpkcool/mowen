package browserexec

import (
	"os"
	"regexp"
	"time"
)

// imgRe 匹配 POSIX 绝对路径与 Windows 盘符绝对路径（含常见图片后缀）。
// 修复仅 POSIX 正则漏掉 Windows 原生路径的问题。
var imgRe = regexp.MustCompile(`(?:/[^\"'<>()\s]*\.(?:png|jpe?g|webp|gif))|(?i)(?:[A-Za-z]:\\[^\"'<>()\s]*\.(?:png|jpe?g|webp|gif))`)

// FindScreenshot 在输出里找出最后写入、且执行开始后才存在的图片路径。
//
// 返回截图绝对路径，未找到返回 ""。
func FindScreenshot(output string, since time.Time) string {
	if output == "" {
		return ""
	}
	best := ""
	bestTime := int64(-1)
	for _, p := range imgRe.FindAllString(output, -1) {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			continue
		}
		mod := info.ModTime()
		if mod.Before(since) {
			continue // 忽略执行前就存在的历史截图
		}
		ms := mod.UnixMilli()
		if ms > bestTime {
			bestTime = ms
			best = p
		}
	}
	return best
}
