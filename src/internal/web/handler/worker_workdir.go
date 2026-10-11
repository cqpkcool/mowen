package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
)

// WorkerDefaultWorkingDir 由 common 包实现（汉字转拼音大写）。此处仅作包内便捷转发。
func WorkerDefaultWorkingDir(name string) string {
	return common.WorkerDefaultWorkingDir(name)
}

// ensureWorkerWorkingDir 若 worker 工作目录尚不存在则自动创建，复用 common.ResolveWorkingDir
// 的解析与 MkdirAll 逻辑（应用派生的默认形状按数据根重解，用户填的相对路径仍按进程 cwd 解析）。
// 创建失败不阻断主流程，仅记录日志——真正落地时的兜底由 Agent 运行时再次解析创建。
func ensureWorkerWorkingDir(h *WorkerHandler, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	resolved := common.ResolveWorkingDir(raw, h.config.Workspace())
	if resolved != "" {
		log.Info("确保 worker 工作目录存在: " + resolved)
	}
}
