package handler

// 执行经验回放的模型指纹读侧。
//
// 单独成片而不是塞进 worker_handler.go：那一本已近千行，再挂一段就撞仓库的
// 1000 行体量围栏。这里只做「读」，装配接线仍在 WorkerHandler.Register。

import "strings"

// workerModelFingerprint 只取 provider/model 两格（绝不带密钥、BaseURL 或任何凭据），
// 给「执行经验回放」在换模型后点名漂移用。取不到就回空串：读不出名册时不编一个假指纹。
// 执行时模型恒取员工当前配置（nodes/override.go 明确不覆盖模型），这份指纹不是用来还原
// 模型，而是让「为什么这次回放跟上次不一样」在界面上说得出口。
func (h *WorkerHandler) workerModelFingerprint(workerID string) string {
	if h.workers == nil || strings.TrimSpace(workerID) == "" {
		return ""
	}
	w, err := h.workers.FindByID(strings.TrimSpace(workerID))
	if err != nil || w == nil {
		return ""
	}
	m := h.workerModelConfig(w)
	p, n := strings.TrimSpace(m.Provider), strings.TrimSpace(m.Model)
	if p == "" && n == "" {
		return ""
	}
	return p + "/" + n
}
