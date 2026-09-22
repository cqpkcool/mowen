package handler

import (
	"encoding/json"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// copyWorkerConfig 新建节点时，未显式提供的干活配置从 worker 上复制（节点级覆写默认等于 worker 现状）。
//
// 只补空字段，不覆盖前端显式传入的值；modelConfig / memoryConfig 为 JSON 字符串，
// 空 / "{}" 视为未提供。复制在服务端用 workers 表明文完成——前端拿到的 modelConfig 已脱敏，
// 绝不能经前端回传明文。
// workerConfigOf 取 worker 的可继承配置（供节点干活配置复制）。查不到返回零值。
func (h *AgentLoopHandler) workerConfigOf(wid string) loopdao.WorkerConfig {
	w, err := h.owner.WorkersDao().FindByID(wid)
	if err != nil || w == nil {
		return loopdao.WorkerConfig{}
	}
	return loopdao.WorkerConfig{
		Role:         w.Role,
		SystemPrompt: w.SystemPrompt,
		Mode:         w.Mode,
		ModelConfig:  w.ModelConfig,
		MemoryConfig: w.MemoryConfig,
		Config:       w.Config,
		UserMemory:   w.UserMemory,
		ClientConfig: w.ClientConfig,
		// 反思配置默认等于 worker 自身的干活配置；节点可在弹窗里覆写。
		ReflectRole:   w.Role,
		ReflectPrompt: w.SystemPrompt,
		ReflectModel:  w.ModelConfig,
	}
}

func (h *AgentLoopHandler) copyWorkerConfig(wid string, n *loopdao.LoopNode) {
	h.workerConfigOf(wid).Apply(n)
}

// workerModelJSON 取 worker 落库的明文模型配置（含真实 apiKey），查不到返回空串。
//
// 只能用于服务端内部合并——worker 出口给前端的 modelConfig 一律经 MaskModelConfigJSON 脱敏，
// 绝不能拿前端回传的脱敏值当基座，否则明文密钥会被掩码串覆盖。
func (h *AgentLoopHandler) workerModelJSON(wid string) string {
	w, err := h.owner.WorkersDao().FindByID(wid)
	if err != nil || w == nil {
		return ""
	}
	return w.ModelConfig
}

// nodeModelBase 取节点模型配置的合并基座：优先节点自身已落库的明文配置，
// 为空（未单独配置）则回落 worker 的明文配置，保证「留空不修改」时密钥不丢。
func (h *AgentLoopHandler) nodeModelBase(wid, existing string) string {
	if !emptyJSON(existing) {
		return existing
	}
	if base := h.workerModelJSON(wid); base != "" {
		return base
	}
	return existing
}

// emptyJSON JSON 字符串是否为空（"" / "{}" / 空白）。
func emptyJSON(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || s == "{}"
}

// mergeModelJSONKeepKey 把前端传入的模型配置叠加到 base 上，并保留 base 的明文 apiKey。
//
// 语义与 worker 的 mergeModelConfig 一致：节点模型配置含明文 apiKey，而出口给前端一律脱敏
// （apiKey 变掩码串 + apiKeySet 标志），前端编辑时「留空不修改」即不回传 apiKey。
// 若此处整体覆盖，用户改一次温度就会把真实密钥抹成掩码串或空值，模型调用随即鉴权失败。
// override 中 apiKey 缺失 / 空串 / 恰为 base 密钥的掩码值，三种情况都保留 base 的明文。
func mergeModelJSONKeepKey(base, incoming string) string {
	if emptyJSON(incoming) {
		return base
	}
	bo, io := jsonx.ParseObject(base), jsonx.ParseObject(incoming)
	if io == nil {
		return base
	}
	if bo == nil {
		return incoming
	}
	out := bo.Copy()
	out.PutAll(io)
	keepBaseKey := true
	if av := io.Get("apiKey"); av != nil {
		if s, ok := av.(string); ok && strings.TrimSpace(s) != "" {
			// 脱敏串回传（等于 base 密钥的掩码）视为「未修改」，同样保留明文
			if bv, ok2 := bo.Get("apiKey").(string); ok2 && s == cfg.MaskKey(bv) {
				keepBaseKey = true
			} else {
				keepBaseKey = false
			}
		}
	}
	if keepBaseKey {
		if ev := bo.Get("apiKey"); ev != nil {
			out.Put("apiKey", ev)
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return base
	}
	return string(b)
}

func (h *AgentLoopHandler) createNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	if _, err := h.ensureLoop(wid); err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.pushUndo(wid)
	b := c.Body()
	n := &loopdao.LoopNode{
		WorkerID:             wid,
		Type:                 c.Str("type"),
		OrderNo:              c.Num("orderNo", 0),
		TaskDesc:             c.Str("taskDesc", "task_desc"),
		WorkModelJSON:        jsonField(b, "workModel", "work_model"),
		WorkRole:             c.Str("workRole", "work_role"),
		WorkSystemPrompt:     c.Str("workSystemPrompt", "work_system_prompt"),
		WorkMode:             c.Str("workMode", "work_mode"),
		WorkMemoryConfigJSON: jsonField(b, "workMemoryConfig", "work_memory_config"),
		WorkConfigJSON:       jsonField(b, "workConfig", "work_config"),
		WorkUserMemory:       c.Str("workUserMemory", "work_user_memory"),
		WorkClientConfig:     c.Str("workClientConfig", "work_client_config"),
		ReflectRole:          c.Str("reflectRole", "reflect_role"),
		ReflectPrompt:        c.Str("reflectPrompt", "reflect_prompt"),
		ReflectModelJSON:     jsonField(b, "reflectModel", "reflect_model"),
		PassScore:            c.Num("passScore", 0),
		BranchCondJSON:       jsonField(b, "branchCond", "branch_cond"),
		PosX:                 c.Num("posX", 0),
		PosY:                 c.Num("posY", 0),
	}
	if v := b.Get("enableReflect"); v != nil {
		n.EnableReflect = toBool(v)
	} else if v := b.Get("enable_reflect"); v != nil {
		n.EnableReflect = toBool(v)
	} else if n.Type == loopdao.LoopNodeJudge || n.Type == loopdao.LoopNodeValidate {
		// 判定节点默认启用独立反思配置（与模板 seeds 行为一致），
		// 使「给判定节点单独配审查模型/提示词」在画布手动新增时也能开箱即用。
		n.EnableReflect = true
	}
	h.copyWorkerConfig(wid, n)
	// 前端显式传了模型配置时，与 worker 明文配置合并（保留 apiKey，见 mergeModelJSONKeepKey）。
	// 必须在 copyWorkerConfig 之后：先按「填空白」语义继承 worker 配置，再做密钥保全合并。
	if has(b, "workModel", "work_model") {
		n.WorkModelJSON = mergeModelJSONKeepKey(h.workerModelJSON(wid), jsonField(b, "workModel", "work_model"))
	}
	if has(b, "reflectModel", "reflect_model") {
		n.ReflectModelJSON = mergeModelJSONKeepKey(h.workerModelJSON(wid), jsonField(b, "reflectModel", "reflect_model"))
	}
	created, err := h.nodes.Create(n)
	if err != nil {
		rethrow(err, "创建节点失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(created.ToJSON())
	return nil
}

func (h *AgentLoopHandler) updateNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	nid := c.Param("nid")
	n, err := h.nodes.FindByID(nid)
	if err != nil {
		rethrow(err, "查询节点失败")
	}
	if n == nil || n.WorkerID != wid {
		panic(common.ErrNotFound("节点不存在: " + nid))
	}
	h.pushUndo(wid)
	b := c.Body()
	if has(b, "type") {
		n.Type = c.Str("type")
	}
	if has(b, "orderNo") {
		n.OrderNo = c.Num("orderNo", n.OrderNo)
	}
	if has(b, "taskDesc", "task_desc") {
		n.TaskDesc = c.Str("taskDesc", "task_desc")
	}
	if has(b, "workModel", "work_model") {
		n.WorkModelJSON = mergeModelJSONKeepKey(h.nodeModelBase(wid, n.WorkModelJSON), jsonField(b, "workModel", "work_model"))
	}
	if has(b, "workRole", "work_role") {
		n.WorkRole = c.Str("workRole", "work_role")
	}
	if has(b, "workSystemPrompt", "work_system_prompt") {
		n.WorkSystemPrompt = c.Str("workSystemPrompt", "work_system_prompt")
	}
	if has(b, "workMode", "work_mode") {
		n.WorkMode = c.Str("workMode", "work_mode")
	}
	if has(b, "workMemoryConfig", "work_memory_config") {
		n.WorkMemoryConfigJSON = jsonField(b, "workMemoryConfig", "work_memory_config")
	}
	if has(b, "workConfig", "work_config") {
		n.WorkConfigJSON = jsonField(b, "workConfig", "work_config")
	}
	if has(b, "workUserMemory", "work_user_memory") {
		n.WorkUserMemory = c.Str("workUserMemory", "work_user_memory")
	}
	if has(b, "workClientConfig", "work_client_config") {
		n.WorkClientConfig = c.Str("workClientConfig", "work_client_config")
	}
	if has(b, "reflectRole", "reflect_role") {
		n.ReflectRole = c.Str("reflectRole", "reflect_role")
	}
	if has(b, "reflectPrompt", "reflect_prompt") {
		n.ReflectPrompt = c.Str("reflectPrompt", "reflect_prompt")
	}
	if has(b, "reflectModel", "reflect_model") {
		n.ReflectModelJSON = mergeModelJSONKeepKey(h.nodeModelBase(wid, n.ReflectModelJSON), jsonField(b, "reflectModel", "reflect_model"))
	}
	if has(b, "passScore") {
		n.PassScore = c.Num("passScore", n.PassScore)
	}
	if has(b, "branchCond", "branch_cond") {
		n.BranchCondJSON = jsonField(b, "branchCond", "branch_cond")
	}
	if v := b.Get("enableReflect"); v != nil {
		n.EnableReflect = toBool(v)
	} else if v := b.Get("enable_reflect"); v != nil {
		n.EnableReflect = toBool(v)
	}
	if has(b, "posX", "pos_x") {
		n.PosX = c.Num("posX", n.PosX)
	}
	if has(b, "posY", "pos_y") {
		n.PosY = c.Num("posY", n.PosY)
	}
	updated, err := h.nodes.Update(n)
	if err != nil {
		rethrow(err, "更新节点失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(updated.ToJSON())
	return nil
}

func (h *AgentLoopHandler) deleteNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	nid := c.Param("nid")
	n, err := h.nodes.FindByID(nid)
	if err != nil {
		rethrow(err, "查询节点失败")
	}
	if n == nil || n.WorkerID != wid {
		panic(common.ErrNotFound("节点不存在: " + nid))
	}
	h.pushUndo(wid)
	if n.Type == loopdao.LoopNodeStart || n.Type == loopdao.LoopNodeEnd {
		// 允许删除多余的开始 / 结束节点，但至少要保留一个，避免入口 / 出口被全部破坏。
		all, err := h.nodes.ListByWorker(wid)
		if err != nil {
			rethrow(err, "查询节点失败")
		}
		count := 0
		for _, node := range all {
			if node.Type == n.Type {
				count++
			}
		}
		if count <= 1 {
			panic(common.ErrBadRequest("必须保留至少一个" + n.Type + "节点"))
		}
	}
	if err := h.nodes.Delete(nid); err != nil {
		rethrow(err, "删除节点失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.OkEmpty()
	return nil
}

// testNode 单节点测试：从画布入口沿真实路由跑到目标节点（非持久化运行），
// 捕获每个节点对下游 LLM 的调用，返回「提交了什么数据 / 返回了什么数据 / 流入下个节点什么」。
// 与整轮运行（/run）共享引擎逻辑，但只跑到目标节点、不落库、带 I/O 探针。
func (h *AgentLoopHandler) testNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	nid := c.Param("nid")
	task := c.Str("task")
	if task == "" {
		panic(common.ErrBadRequest("缺少测试任务 task"))
	}
	n, err := h.nodes.FindByID(nid)
	if err != nil {
		rethrow(err, "查询节点失败")
	}
	if n == nil || n.WorkerID != wid {
		panic(common.ErrNotFound("节点不存在: " + nid))
	}
	if h.engine == nil {
		panic(common.ErrBadRequest("agent loop 引擎未初始化"))
	}
	res, e := h.engine.TestNode(wid, nid, task)
	if e != nil {
		// ErrLoopDisabled 等是非致命错误：仍把错误信息回传给前端（便于在测试面板提示），
		// 而不是抛 500。其它错误照常上抛。
		if e == loopsvc.ErrLoopDisabled {
			c.Ok(jsonx.NewObject().
				Put("workerId", wid).
				Put("nodeId", nid).
				Put("reached", false).
				Put("error", "agent loop 画布未启用（请先在画布开关打开严格模式）"))
			return nil
		}
		rethrow(e, "测试节点失败")
	}
	c.Ok(res.ToJSON())
	return nil
}

// ---------------------------------------------------------- 连线
