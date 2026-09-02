package common

import (
	"os"
	"path/filepath"
	"strings"
)

// ResolveWorkingDir 解析 worker 工作目录：
//   - raw 空白 → 退回 fallbackWorkspace
//   - raw 绝对 → 校验通过则使用，否则退回 fallbackWorkspace
//   - raw 相对 → 按进程工作目录解析
//
// 结果取绝对值并 normalize；创建目录失败时退回 fallbackWorkspace（不做二次创建）。
//
// 【安全】raw 可能来自模型输出（create_worker 的 workingDir 参数）。
// 早期实现对绝对路径原样采纳并 MkdirAll，模型传入 `/` 或 `C:\` 就能让该 worker 的
// 全部文件工具读写整个文件系统，绕过 ToolContext.Resolve 的越界防护。
// 这里对文件系统根与系统敏感目录做拦截，越界一律退回工作区并记录 WARN。
func ResolveWorkingDir(raw string, fallbackWorkspace string) string {
	var p string
	if IsBlank(raw) {
		p = fallbackWorkspace
	} else {
		q := strings.TrimSpace(raw)
		if filepath.IsAbs(q) {
			p = q
		} else {
			wd, err := os.Getwd()
			if err != nil {
				wd = "."
			}
			p = filepath.Join(wd, q)
		}
	}
	p = AbsNorm(p)
	if forbidden, why := IsForbiddenWorkingDir(p); forbidden {
		pathLog.Warn("拒绝使用危险工作目录「" + p + "」（" + why + "），回退到工作区")
		return AbsNorm(fallbackWorkspace)
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return AbsNorm(fallbackWorkspace)
	}
	return p
}

// pathLog 路径工具日志。
var pathLog = LogOf("PathUtil")

// forbiddenRootNames 不允许作为工作目录的文件系统根 / 盘符根。
var forbiddenRootNames = map[string]bool{
	"/":      true,
	"\\":     true,
	"/etc":   true,
	"/bin":   true,
	"/sbin":  true,
	"/usr":   true,
	"/boot":  true,
	"/dev":   true,
	"/proc":  true,
	"/sys":   true,
	"/lib":   true,
	"/lib64": true,
	"/root":  true,
	"/var":   true,
}

// forbiddenDirSuffixes Windows 侧的系统目录（小写匹配，含盘符根与系统根）。
var forbiddenDirSuffixes = []string{
	`:\\`, `:/`, `\windows`, `/windows`,
	`\windows\system32`, `/windows/system32`,
	`\program files`, `/program files`,
	`\programdata`, `/programdata`,
}

// IsForbiddenWorkingDir 判断该绝对路径是否禁止作为 worker 工作目录，返回 (是否禁止, 原因)。
//
// 拦截范围刻意收敛在「文件系统根 + 系统敏感目录」：既挡住模型把沙箱根设成 `/` 或 `C:\`，
// 又不误伤用户把工作目录指向工作区之外的合法项目路径。
func IsForbiddenWorkingDir(absPath string) (bool, string) {
	p := AbsNorm(absPath)
	if p == "" || p == "." {
		return true, "空路径"
	}
	lower := strings.ToLower(filepath.ToSlash(p))
	// 文件系统根 / 盘符根：C:\、C:/、/、//
	vol := filepath.VolumeName(p)
	if vol != "" {
		rest := strings.Trim(lower, "/")
		if rest == strings.ToLower(strings.TrimSuffix(filepath.ToSlash(vol), ":")) || rest == strings.ToLower(filepath.ToSlash(vol)) {
			return true, "盘符根目录"
		}
	}
	if lower == "/" || lower == "//" {
		return true, "文件系统根"
	}
	if forbiddenRootNames[lower] {
		return true, "系统敏感目录"
	}
	for _, s := range forbiddenDirSuffixes {
		if strings.HasSuffix(lower, s) || lower == strings.TrimSuffix(s, "\\") {
			if s == `:\\` || s == `:/` {
				continue // 盘符根已在上面单独判定
			}
			return true, "系统敏感目录"
		}
	}
	// 家目录下的凭据目录
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		h := strings.ToLower(filepath.ToSlash(AbsNorm(home)))
		if lower == h {
			return true, "用户家目录（范围过大）"
		}
		if strings.HasPrefix(lower, h+"/.ssh") || strings.HasPrefix(lower, h+"/.aws") ||
			strings.HasPrefix(lower, h+"/.gnupg") {
			return true, "凭据目录"
		}
	}
	return false, ""
}

// AbsNorm 取绝对路径并规范化（等价 Java toAbsolutePath().normalize()）。
func AbsNorm(p string) string {
	if p == "" {
		p = "."
	}
	a, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(a)
}

// IsWithin 判断 child 是否位于 parent 目录内（含自身）。用于工具越权检查。
//
// Windows 下路径大小写不敏感，比较时统一小写；同时通过 filepath.Rel 排除 ".." 逃逸。
func IsWithin(parent, child string) bool {
	p := AbsNorm(parent)
	c := AbsNorm(child)
	rel, err := filepath.Rel(p, c)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// EnsureDir 创建目录（含父级），失败返回错误。
func EnsureDir(p string) error { return os.MkdirAll(p, 0o755) }

// EnsureParentDir 创建文件所在父目录。
func EnsureParentDir(file string) error {
	d := filepath.Dir(file)
	if d == "" || d == "." {
		return nil
	}
	return os.MkdirAll(d, 0o755)
}

// Exists 判断路径是否存在。
func Exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// IsDir 判断是否为目录。
func IsDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
