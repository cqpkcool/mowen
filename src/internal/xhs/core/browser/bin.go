package browser

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/sirupsen/logrus"
)

// resolveBrowserBin 返回要使用的浏览器二进制路径，以及它是不是内置 CloakBrowser。
//
// 背景：内置浏览器（CloakBrowser）认识 --fingerprint 系列 flag，能给出稳定指纹；
// 系统 Chrome 不认识这些 flag，硬传会导致小红书在导航时把页面关掉，表现为 CDP
// 的 -32000 "Inspected target navigated or closed"。所以这里优先复用系统 Chrome
// （省 150MB 下载），并让调用方据此跳过指纹 flag、改用 stealthJS。
// 找不到系统 Chrome 时才回退到内置浏览器下载链路。
func resolveBrowserBin() (binPath string, bundled bool, err error) {
	// 1. 显式指定优先级最高
	if p := strings.TrimSpace(os.Getenv("XHS_CHROME_BIN")); p != "" {
		if _, e := os.Stat(p); e == nil {
			logrus.Infof("复用指定浏览器（XHS_CHROME_BIN）: %s", p)
			return p, false, nil
		}
		logrus.Warnf("XHS_CHROME_BIN 指向的文件不存在: %s", p)
	}

	// 2. 常见系统 Chrome / Edge 安装位置
	for _, p := range systemChromeCandidates() {
		if _, e := os.Stat(p); e == nil {
			logrus.Infof("复用系统浏览器（跳过内置下载）: %s", p)
			return p, false, nil
		}
	}

	// 3. 回退内置浏览器（会按需下载 + 校验）
	bin, e := EnsureBrowser()
	if e != nil {
		return "", false, e
	}
	return bin, true, nil
}

func systemChromeCandidates() []string {
	switch runtime.GOOS {
	case "windows":
		roots := []string{
			os.Getenv("ProgramFiles"),
			os.Getenv("ProgramFiles(x86)"),
			os.Getenv("LOCALAPPDATA"),
		}
		rel := []string{
			filepath.Join("Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join("Microsoft", "Edge", "Application", "msedge.exe"),
		}
		var out []string
		for _, r := range roots {
			if r == "" {
				continue
			}
			for _, s := range rel {
				out = append(out, filepath.Join(r, s))
			}
		}
		return out
	case "darwin":
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	default: // linux
		return []string{
			"/usr/bin/google-chrome", "/usr/bin/google-chrome-stable",
			"/usr/bin/chromium", "/usr/bin/chromium-browser", "/opt/google/chrome/chrome",
		}
	}
}
