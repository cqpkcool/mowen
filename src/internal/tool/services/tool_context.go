package services

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	bgsvc "github.com/mowen/mowen-go/src/internal/bg/services"
	"github.com/mowen/mowen-go/src/internal/common"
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

// WorkingDir 绝对工作目录。
func (c *ToolContext) WorkingDir() string { return c.workingDir }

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
// 会先剥离模型常见的重复前缀：工作目录名为 proj 时，模型给出 proj/a.txt 应等价于 a.txt，
// 否则会写成 proj/proj/a.txt。
func (c *ToolContext) Resolve(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("路径为空")
	}
	norm := normalizePath(raw, filepath.Base(c.workingDir))
	abs := norm
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(c.workingDir, norm)
	}
	abs = filepath.Clean(abs)
	if abs != c.workingDir && !strings.HasPrefix(abs, c.workingDir+string(os.PathSeparator)) {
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
func (c *ToolContext) ResolveForWrite(raw string) (string, error) {
	abs, err := c.Resolve(raw)
	if err != nil {
		return "", err
	}
	if parent := filepath.Dir(abs); parent != "" {
		_ = os.MkdirAll(parent, 0o755)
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
func normalizePath(raw, dirName string) string {
	norm := strings.ReplaceAll(raw, `\`, "/")
	for strings.HasPrefix(norm, "./") {
		norm = norm[2:]
	}
	if dirName != "" {
		if norm == dirName {
			return ""
		}
		for strings.HasPrefix(norm, dirName+"/") {
			norm = norm[len(dirName)+1:]
		}
	}
	return norm
}
