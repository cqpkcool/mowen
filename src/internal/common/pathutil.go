package common

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// ResolveWorkingDir 解析 worker 工作目录：
//   - raw 是应用派生的**默认形状**（./.mowen/workspace/<拼音>）→ 按数据根重解：落到 fallbackWorkspace 之下
//   - raw 空白 → 退回 fallbackWorkspace
//   - raw 绝对 → 校验通过则使用，否则退回 fallbackWorkspace
//   - raw 相对（用户自己填的）→ 按进程工作目录解析
//
// 【为什么默认形状不走 cwd】（2026-10-07 #64）那串 `./.mowen/workspace/<拼音>` 是创建 worker 时
// 写进库的，之后每次读都按**读那一刻的 cwd** 解析：同一个 worker，换个 cwd 就换一套目录，
// 实测两处目录都被真建出来，而 <rootDir>\workspace 同时存在 = 第二套货币。
// 桌面版更坏：经登录项（HKCU Run 键）自启时 cwd 由 Explorer 决定，不受我们控制，
// 默认工作区要么散到安装目录旁，要么命中 IsForbiddenWorkingDir 后整类 worker 静默并回共享工作区。
// 这里按**形状**认（不迁移存量行），落点选 fallbackWorkspace（= <rootDir>/workspace）之下 —— 与兜底同一套货币。
//
// 结果取绝对值并 normalize；创建目录失败时退回 fallbackWorkspace（不做二次创建）。
//
// 【安全】raw 可能来自模型输出（create_worker 的 workingDir 参数）。
// 早期实现对绝对路径原样采纳并 MkdirAll，模型传入 `/` 或 `C:\` 就能让该 worker 的
// 全部文件工具读写整个文件系统，绕过 ToolContext.Resolve 的越界防护。
// 这里对文件系统根与系统敏感目录做拦截，越界一律退回工作区并记录 WARN。
func ResolveWorkingDir(raw string, fallbackWorkspace string) string {
	// 默认形状 → 重写成数据根下的绝对路径，后面那条绝对分支照旧做禁用判定。
	// fallbackWorkspace 空白（装配不全的测试桩）时不重映射，保持老行为，免得把相对路径拼成根下目录。
	if !IsBlank(fallbackWorkspace) {
		if tail, ok := WorkerDefaultTail(raw); ok {
			raw = filepath.Join(fallbackWorkspace, filepath.FromSlash(tail))
		}
	}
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
//
// Windows 下自动兜底 MAX_PATH(260) 超长路径（见 mkdirAll 的平台实现），
// 使深层级项目（node_modules 嵌套等）在 Windows 上也能创建成功。
func EnsureDir(p string) error { return mkdirAll(p) }

// WriteFile 写文件（覆盖语义），Windows 下对超长路径自动降级重试。
func WriteFile(p string, data []byte, perm os.FileMode) error { return writeFile(p, data, perm) }

// ------------------------------------------------------------ 路径文本清洗（跨平台容错）

var multiSlashRe = regexp.MustCompile(`/{2,}`)

// quotePairs 需要成对剥除的引号（含中英文弯引号）。
var quotePairs = []struct{ open, close string }{
	{`"`, `"`}, {`'`, `'`}, {"`", "`"},
	{"“", "”"}, {"‘", "’"}, {"《", "》"},
}

// StripQuotes 去掉首尾成对的引号。
//
// 模型 / 前端经常把路径整段带引号传过来（`"src/a.txt"`、`'src/a.txt'`、`` `src/a.txt` ``、
// 中文引号 `“src/a.txt”`），不处理就会生成名为 `"src` 的目录。
func StripQuotes(s string) string {
	for {
		t := strings.TrimSpace(s)
		stripped := false
		for _, p := range quotePairs {
			if len(t) < len(p.open)+len(p.close) {
				continue
			}
			if strings.HasPrefix(t, p.open) && strings.HasSuffix(t, p.close) {
				s = t[len(p.open) : len(t)-len(p.close)]
				stripped = true
				break
			}
		}
		if !stripped {
			return t
		}
	}
}

// CleanUserPath 把「模型 / 前端 / 终端」传入的任意路径文本清洗成可安全拼接的形式。
//
// 三平台统一的容错点：
//   - 去首尾空白与成对引号（见 StripQuotes）
//   - 去 file:// / file:/// 前缀（模型常把编辑器复制的 URL 当路径传）
//   - 反斜杠统一为正斜杠，使 Windows 风格路径在 Linux/macOS 上同样可读
//   - 折叠连续分隔符；去掉末尾分隔符（保留根 "/"、盘符根 "C:/"、UNC "//host/share"）
//   - 保留绝对路径形态（含盘符与 UNC），相对路径原样返回
func CleanUserPath(raw string) string {
	s := StripQuotes(raw)
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "file://") {
		rest := strings.TrimSpace(s[len("file://"):])
		// file:///C:/a/b -> /C:/a/b，去掉多余的那根前导斜杠
		if len(rest) >= 3 && rest[0] == '/' && isDriveLetter(rest[1]) && rest[2] == ':' {
			rest = rest[1:]
		}
		s = rest
	} else if strings.HasPrefix(lower, "file:") {
		s = strings.TrimSpace(s[len("file:"):])
	}
	s = strings.ReplaceAll(s, `\`, "/")
	if s == "" {
		return ""
	}
	unc := strings.HasPrefix(s, "//") && !strings.HasPrefix(s, "///")
	s = multiSlashRe.ReplaceAllString(s, "/")
	if unc {
		s = "/" + s
	}
	vol := filepath.VolumeName(s)
	trimmed := strings.TrimRight(s, "/")
	switch {
	case trimmed == "":
		if vol != "" {
			return vol + "/"
		}
		return "/"
	case vol != "" && trimmed == vol:
		return vol + "/"
	}
	return trimmed
}

func isDriveLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// PathSegments 把相对路径拆成有效分段（跳过空段与 "."），保留 ".." 供调用方判定越界。
func PathSegments(rel string) []string {
	parts := strings.Split(strings.ReplaceAll(rel, `\`, "/"), "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		out = append(out, p)
	}
	return out
}

// windowsReservedNames Windows 设备保留名（小写，无扩展名）。这些名字在 Windows 上
// 无论带什么扩展名都无法作为文件/目录名创建（NUL.txt、con.log 一样非法）。
var windowsReservedNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"conin$": true, "conout$": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// IsWindowsReservedName 判断文件名是否命中 Windows 设备保留名（CON / NUL / COM1 / LPT1 ...）。
// 纯函数，与运行平台无关，方便测试；判断是否需要在当前平台规避请用 IsReservedName。
func IsWindowsReservedName(name string) bool {
	base := strings.TrimSpace(name)
	if i := strings.LastIndex(base, "."); i >= 0 {
		base = base[:i] // NUL.txt / con.log 同样非法
	}
	return windowsReservedNames[strings.ToLower(strings.TrimSpace(base))]
}

// IsReservedName 当前平台下该文件名是否属于保留名（仅 Windows 生效）。
func IsReservedName(name string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	return IsWindowsReservedName(name)
}

var invalidNameCharsWindows = strings.NewReplacer(
	"<", "_", ">", "_", ":", "_", `"`, "_", "|", "_", "?", "_", "*", "_",
)

// SanitizeSegment 把单个路径分段修正为「当前平台可创建」的形态，返回 (修正后的名字, 是否被修正)。
//
// 容错策略是「修正后继续做」而不是直接报错：模型经常把标题里的冒号、问号、竖线
// 直接当成文件名（如 `报告: 最终版?.md`），在 Windows 上这会导致整批创建失败。
// 修正结果必须由调用方明确回显给模型，避免它以为用的是原始名字。
func SanitizeSegment(seg string) (string, bool) {
	orig := seg
	s := strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return '_'
		}
		return r
	}, strings.TrimSpace(seg))
	if runtime.GOOS == "windows" {
		s = invalidNameCharsWindows.Replace(s)
		// Windows 会静默丢弃名字末尾的点与空格，可能引发同名冲突，直接裁掉。
		s = strings.TrimRight(s, ". ")
		if s == "" {
			s = "_"
		}
	}
	return s, s != orig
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
