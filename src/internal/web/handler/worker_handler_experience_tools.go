package handler

// 经验提炼辅助能力的 function calling 工具注册。
//
// 单独成片而不是塞进 worker_handler.go：那一本已顶到仓库 1000 行体量围栏的上沿，
// 这里只做「注册」，经验 handler 的构造仍在 WorkerHandler.Register。

import tsvc "github.com/mowen/mowen-go/src/internal/tool/services"

// RegisterExperienceTools 把「读执行轨迹 / 整理流水线 / 试跑 / 修复」四枚辅助能力
// 注册成 function calling 工具，管理工具面板与模型都能看见。
// ⚠ 必须在 Register 之后调用：经验 handler 是在 Register 里才构造出来的。
func (h *WorkerHandler) RegisterExperienceTools(reg tsvc.ToolRegistry) int {
	if h == nil || reg == nil || h.experience == nil {
		return 0
	}
	tools := h.experience.ExperienceTools()
	for _, t := range tools {
		reg.Register(t)
	}
	return len(tools)
}
