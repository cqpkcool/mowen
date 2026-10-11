package services

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	bgsvc "github.com/mowen/mowen-go/src/internal/bg/services"
	"github.com/mowen/mowen-go/src/internal/common"
	config "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// ToolContext 一次工具执行的上下文。
//
// 核心职责是把文件操作锁在工作目录内。worker 的 working_dir 为空时退回全局 workspace，
// 任何解析结果越界一律拒绝。
type ToolContext struct {
	workingDir string // 绝对、规范化后的工作目录
	workerID   string
	sessionID  string
	convDao    daosvc.IConversationDao
	bg         bgsvc.IBackgroundStore
	cancel     func() bool
	config     config.ConfigService // 全局配置（开发者环境等），可能为 nil，工具需做防御
}

// New 完整构造。
func New(workingDir, workerID, sessionID string,
	convDao daosvc.IConversationDao, bg bgsvc.IBackgroundStore, cancel func() bool) *ToolContext {
	wd := resolveWorkingDir(workingDir)
	if cancel == nil {
		cancel = func() bool { return false }
	}
	return &ToolContext{
		workingDir: wd,
		workerID:   workerID,
		sessionID:  sessionID,
		convDao:    convDao,
		bg:         bg,
		cancel:     cancel,
	}
}

// resolveWorkingDir 把工作目录解析为绝对、规范化、并尽可能解析符号链接的形式。
//
// 工作目录本身若是软链（如 macOS 的 /tmp→/private/tmp、用户把 workspace 软链到别处），
// 若不在此处解析，则 Resolve 内部的软链二次围栏（common.IsWithin(c.workingDir, resolved)）
// 会把「已解析真实路径」与「未解析的工作目录」比较，导致工作区内合法文件被误判为「目录之外」而拒绝。
// 因此仅在构造时 best-effort 解析一次工作目录，使后续两次 IsWithin 都在「已解析空间」比较，逻辑自洽。
// 解析失败（目录尚不存在 / 竞态 / 权限）回退到 AbsClean 值，不改变原有放行语义。
func resolveWorkingDir(workingDir string) string {
	abs, err := filepath.Abs(filepath.Clean(workingDir))
	if err != nil {
		abs = filepath.Clean(workingDir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != "" {
		return resolved
	}
	return abs
}

// Of 简化构造：无会话上下文（冒烟 / 手动调用 / 文件 HTTP 层），不接入后台任务系统。
func Of(workingDir string) *ToolContext {
	return New(workingDir, "", "", nil, nil, nil)
}

// OfConfig 带全局配置的构造（工具执行路径用，便于读取开发者环境等配置）。
func OfConfig(workingDir string, cfg config.ConfigService) *ToolContext {
	c := New(workingDir, "", "", nil, nil, nil)
	c.config = cfg
	return c
}

// Config 全局配置（可能为 nil，工具需做防御）。
func (c *ToolContext) Config() config.ConfigService { return c.config }

// WorkingDir 绝对工作目录。
func (c *ToolContext) WorkingDir() string { return c.workingDir }

// SetWorkingDir 运行中刷新工作目录（worker 保存后 worker 配置立即生效用）。
// 仅 best-effort 归一化，不改变其他字段（会话 / DAO / 取消信号）。
func (c *ToolContext) SetWorkingDir(dir string) { c.workingDir = resolveWorkingDir(dir) }

// WorkerID worker id。
func (c *ToolContext) WorkerID() string { return c.workerID }

// SessionID 会话 id。
func (c *ToolContext) SessionID() string { return c.sessionID }

// ConversationDao 会话 DAO（可能为 nil，工具需做防御）。
func (c *ToolContext) ConversationDao() daosvc.IConversationDao { return c.convDao }

// Bg 后台任务存储（进程级单例，可能为 nil，工具需做防御）。
func (c *ToolContext) Bg() bgsvc.IBackgroundStore { return c.bg }

// Cancelled 用户是否已点「停止」。长耗时工具应轮询。
func (c *ToolContext) Cancelled() bool { return c.cancel() }

// Resolve 解析路径并校验必须落在工作目录内。
//
// 会先做一次「模型输入清洗」（common.CleanUserPath）：去引号、去 file:// 前缀、
// 反斜杠转正斜杠、折叠/去除末尾分隔符；再剥离模型常见的重复前缀：
// 工作目录名为 proj 时，模型给出 proj/a.txt 应等价于 a.txt，否则会写成 proj/proj/a.txt。
//
// 【跨平台容错】Windows / macOS 的默认卷大小写不敏感，模型给出 "D:\WORK\PROJ\x.txt"
// 而工作目录是 "D:\Work\Proj" 时，精确前缀比较会把合法路径误拒。这里保留一条宽松分支，
// 但必须再用「磁盘真实路径」兜一次（见 withinLoose），因此不会放过任何真正的越界。
func (c *ToolContext) Resolve(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("路径为空")
	}
	cleaned := common.CleanUserPath(raw)
	if strings.TrimSpace(cleaned) == "" {
		return "", errors.New("路径为空")
	}
	norm := normalizePath(cleaned, filepath.Base(c.workingDir))
	abs := norm
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(c.workingDir, norm)
	}
	abs = filepath.Clean(abs)
	if !c.withinExact(abs) && !c.withinLoose(abs) {
		return "", fmt.Errorf("拒绝访问工作目录之外的路径: %s（工作目录 %s）", abs, c.workingDir)
	}
	// 【安全】符号链接逃逸防护：上面的前缀比较只作用于「未解析链接」的路径文本。
	// 工作区内一个指向 /etc 或 ~/.ssh 的软链，即可让 read_file / write_file / search_replace
	// 读写沙箱外任意文件。这里对已解析路径再做一次包含性校验。
	if resolved, err := resolveExisting(abs); err == nil && resolved != "" {
		if !common.IsWithin(c.workingDir, resolved) {
			return "", fmt.Errorf("拒绝通过符号链接访问工作目录之外的路径: %s（实际指向 %s）", abs, resolved)
		}
	}
	return abs, nil
}

// withinExact 严格包含性判断：路径文本必须以工作目录（含分隔符）为前缀。
func (c *ToolContext) withinExact(abs string) bool {
	if abs == c.workingDir {
		return true
	}
	return strings.HasPrefix(abs, c.workingDir+string(os.PathSeparator))
}

// withinLoose 宽松包含性判断：仅大小写 / 分隔符写法不同时放行。
//
// 必须额外满足「真实路径仍在工作区内」——由 resolveExisting 解析到磁盘上实际存在的
// 最近祖先并用 common.IsWithin 判定。整条路径都不存在（无法自证在沙箱内）时拒绝，
// 因此 Linux 区分大小写的文件系统上不会出现 /HOME/x 混入 /home/x 的逃逸。
func (c *ToolContext) withinLoose(abs string) bool {
	lowerAbs, lowerWd := strings.ToLower(abs), strings.ToLower(c.workingDir)
	if lowerAbs != lowerWd && !strings.HasPrefix(lowerAbs, lowerWd+string(os.PathSeparator)) {
		return false
	}
	resolved, err := resolveExisting(abs)
	if err != nil || resolved == "" {
		return false
	}
	return common.IsWithin(c.workingDir, resolved)
}

// resolveExisting 解析路径上已存在部分的符号链接；路径尚不存在时解析到最近的存在祖先。
// 解析失败（竞态/权限）返回错误，由调用方按「未能验证」处理，不改变原有放行语义。
func resolveExisting(abs string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	// 目标尚不存在（典型于写入新文件）：退一步解析父目录，防止父目录本身是越界软链
	parent := filepath.Dir(abs)
	if parent == abs {
		return "", os.ErrNotExist
	}
	return filepath.EvalSymlinks(parent)
}

// ResolveForWrite 解析并确保父目录存在（写入类工具用）。
//
// 用 common.EnsureDir 而非裸 os.MkdirAll：Windows 下对超长路径自动启用 \\?\ 前缀重试。
func (c *ToolContext) ResolveForWrite(raw string) (string, error) {
	abs, err := c.Resolve(raw)
	if err != nil {
		return "", err
	}
	if parent := filepath.Dir(abs); parent != "" {
		_ = common.EnsureDir(parent)
	}
	return abs, nil
}

// Rel 相对工作目录的展示路径。
func (c *ToolContext) Rel(p string) string {
	rel, err := filepath.Rel(c.workingDir, p)
	if err != nil {
		return p
	}
	if rel == "." {
		return "."
	}
	return filepath.ToSlash(rel)
}

// normalizePath 剥离 ./ 前缀与工作目录名重复前缀，模拟 Java ToolContext.normalize。
//
// raw 进入这里前已由 common.CleanUserPath 清洗过（正斜杠、无尾部分隔符、无引号）。
// Windows / macOS 默认卷大小写不敏感，工作目录名前缀也按大小写不敏感比对，
// 避免 "Proj/a.txt" 被写成 proj/Proj/a.txt。
func normalizePath(raw, dirName string) string {
	norm := strings.ReplaceAll(raw, `\`, "/")
	for strings.HasPrefix(norm, "./") {
		norm = norm[2:]
	}
	if dirName == "" {
		return norm
	}
	if equalsPathName(norm, dirName) {
		return ""
	}
	for hasPathNamePrefix(norm, dirName) {
		norm = norm[len(dirName)+1:]
	}
	return norm
}

// caseInsensitiveNames 当前平台的文件名比对是否大小写不敏感
// （Windows 恒为 true；macOS 默认卷为 true；Linux 严格区分大小写）。
func caseInsensitiveNames() bool {
	return runtime.GOOS == "windows" || runtime.GOOS == "darwin"
}

func equalsPathName(a, b string) bool {
	if caseInsensitiveNames() {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func hasPathNamePrefix(s, prefix string) bool {
	if len(s) <= len(prefix) || s[len(prefix)] != '/' {
		return false
	}
	return equalsPathName(s[:len(prefix)], prefix)
}
