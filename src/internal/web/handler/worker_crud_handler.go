package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

var wcrudLog = common.LogOf("WorkerCrudHandler")

// WorkerCrudHandler worker（单聊）增删改查路由。
// 对应 Java com.mowen.chatroom.web.handler.WorkerCrudHandler。
type WorkerCrudHandler struct {
	owner *WorkerHandler
}

func NewWorkerCrudHandler(owner *WorkerHandler) *WorkerCrudHandler {
	return &WorkerCrudHandler{owner: owner}
}

func (h *WorkerCrudHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Post(p, h.create)
		r.Get(p, h.list)
		r.Get(p+"/:id", h.detail)
		r.Put(p+"/:id", h.update)
		r.Delete(p+"/:id", h.remove)
	}
}

func (h *WorkerCrudHandler) create(c *services.Ctx) error {
	b := c.Body()
	w := &daosvc.Worker{}
	w.Name = c.Require("name", "name")
	w.Role = firstNonBlank(c.Str("role"), "assistant")
	w.SystemPrompt = c.Str("systemPrompt", "system_prompt")
	w.Mode = firstNonBlank(c.Str("mode"), h.owner.config.DefaultMode())
	// 工作目录未提供或留空时，默认 ./.mowen/workspace/<worker名拼音大写字母>，并自动创建。
	w.WorkingDir = strings.TrimSpace(c.Str("workingDir", "working_dir"))
	if w.WorkingDir == "" {
		w.WorkingDir = WorkerDefaultWorkingDir(w.Name)
	}
	w.ConfigDir = c.Str("configDir", "config_dir")
	// 模型配置：以默认配置（model_defaults 全量快照）为基座，叠加请求显式字段，
	// 作为该 worker 的「独立副本」存储（无 inherit 字段）。请求未提供时即等于默认配置；
	// apiKey 前端无法回传明文，缺失/空串时保留基座值，避免独立化后丢密钥。
	modelBase := h.resolveModelConfigBase(w)
	modelIn := jsonx.ParseObject(jsonField(b, "modelConfig", "model_config"))
	if modelIn == nil {
		modelIn = jsonx.NewObject()
	}
	w.ModelConfig = jsonx.ToString(mergeModelConfig(modelBase, modelIn))
	w.MemoryConfig = jsonField(b, "memoryConfig", "memory_config")
	w.Config = jsonField(b, "config", "worker_config")
	w.UserMemory = c.Str("userMemory", "user_memory")
	w.ClientConfig = c.Str("clientConfig", "client_config")
	// 新建员工时「按所选角色预设的建议画布铺图」。与预设那边同一把判据（含非法值当场 400，不静默回落）：
	// 只在这一刻生效——已存在的员工走 update，那儿没有这一格，绝不因为套了张预设卡就被重铺画布
	// （用户手绘的图会被 SeedAgentLoopOfType 的幂等闸跳过，但重铺入口本身不该存在）。
	if v, ok := presetLoopTypeArg(b); ok {
		w.SeedLoopType = v
	}
	// 自动创建工作目录（默认 ./.mowen/workspace/<拼音> 或显式指定），不存在则建。
	ensureWorkerWorkingDir(h.owner, w.WorkingDir)
	if _, err := h.owner.workers.Create(w); err != nil {
		rethrow(err, "创建 worker 失败")
	}
	log.Info("创建 worker " + w.ID + " / " + w.Name)
	o := w.ToJSON()
	o.Put("visionEnabled", h.effectiveVision(w))
	o.Put("wechatEnabled", h.owner.EffectiveConfig(w.ID).WeChatEnabled())
	o.Put("busy", false)
	c.Ok(o)
	return nil
}

func (h *WorkerCrudHandler) list(c *services.Ctx) error {
	list, err := h.owner.workers.List()
	if err != nil {
		rethrow(err, "列出 worker 失败")
	}
	arr := jsonx.NewArray()
	for _, w := range list {
		o := w.ToJSON()
		o.Put("visionEnabled", h.effectiveVision(w))
		o.Put("wechatEnabled", h.owner.EffectiveConfig(w.ID).WeChatEnabled())
		o.Put("busy", len(h.owner.dispatcher.RunningItems(w.ID)) > 0)
		arr.Add(o)
	}
	c.Ok(arr)
	return nil
}

func (h *WorkerCrudHandler) detail(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	o := w.ToJSON()
	o.Put("visionEnabled", h.effectiveVision(w))
	o.Put("wechatEnabled", h.owner.EffectiveConfig(w.ID).WeChatEnabled())
	o.Put("busy", len(h.owner.dispatcher.RunningItems(w.ID)) > 0)
	c.Ok(o)
	return nil
}

func (h *WorkerCrudHandler) update(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	b := c.Body()
	if b.Has("name") {
		w.Name = firstNonBlank(c.Str("name"), w.Name)
	}
	if has(b, "role") {
		w.Role = c.Str("role")
	}
	if has(b, "systemPrompt", "system_prompt") {
		w.SystemPrompt = c.Str("systemPrompt", "system_prompt")
	}
	if has(b, "mode") {
		w.Mode = c.Str("mode")
	}
	if has(b, "workingDir", "working_dir") {
		w.WorkingDir = c.Str("workingDir", "working_dir")
		ensureWorkerWorkingDir(h.owner, w.WorkingDir)
	}
	if has(b, "configDir", "config_dir") {
		w.ConfigDir = c.Str("configDir", "config_dir")
	}
	if has(b, "modelConfig", "model_config") {
		// 以 worker 当前配置（或默认配置，若该 worker 尚未独立化）为基座，叠加请求显式字段。
		modelBase := h.resolveModelConfigBase(w)
		modelIn := jsonx.ParseObject(jsonField(b, "modelConfig", "model_config"))
		if modelIn == nil {
			modelIn = jsonx.NewObject()
		}
		w.ModelConfig = jsonx.ToString(mergeModelConfig(modelBase, modelIn))
	}
	if has(b, "memoryConfig", "memory_config") {
		w.MemoryConfig = jsonField(b, "memoryConfig", "memory_config")
	}
	if has(b, "config", "worker_config") {
		w.Config = jsonField(b, "config", "worker_config")
	}
	if has(b, "userMemory", "user_memory") {
		w.UserMemory = c.Str("userMemory", "user_memory")
	}
	if has(b, "clientConfig", "client_config") {
		w.ClientConfig = c.Str("clientConfig", "client_config")
	}
	if _, err := h.owner.workers.Update(w); err != nil {
		rethrow(err, "更新 worker 失败")
	}
	// 配置已变更：失效该 worker 的缓存，使运行中的任务在下一轮/下一次请求重新加载最新配置
	//（如工具禁用列表、运行参数），保存后立即生效而无需新会话。
	h.owner.InvalidateWorkerCache(w.ID)
	o := w.ToJSON()
	o.Put("visionEnabled", h.effectiveVision(w))
	o.Put("wechatEnabled", h.owner.EffectiveConfig(w.ID).WeChatEnabled())
	o.Put("busy", len(h.owner.dispatcher.RunningItems(w.ID)) > 0)
	c.Ok(o)
	return nil
}

func (h *WorkerCrudHandler) remove(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	wid := w.ID
	// 1) 列出该 worker 全部会话
	sessions, err := h.owner.sessions.ListByWorker(wid)
	if err != nil {
		rethrow(err, "列出会话失败")
	}
	// 全 worker 上传文件名集合（最后统一删物理文件，避免每个会话各删一遍、漏删或重复删）
	uploadNames := map[string]bool{}
	// 2) 逐会话：停任务 + 软删会话行 + 级联清关联数据
	for _, s := range sessions {
		h.owner.dispatcher.StopSession(wid, s.ID)
		h.owner.cancels.Cancel(s.ID)
		// 显式清记忆：满足「删除会话⇒副仓/记忆跟着走」的整类不变量围栏（purgeSessionData 内部也会清，
		// 这里保留直调用是为了让 fence 的文本判据认得出清理动作；memory.Clear 幂等，重复调用无害）。
		h.owner.memory.Clear(s.ID)
		// 级联清理该会话的全部关联数据（消息/展示行/逐轮追踪/副仓/压缩记录/任务/运行记录/上传文件名）
		for _, n := range h.owner.purgeSessionData(wid, s.ID) {
			uploadNames[n] = true
		}
		if e := h.owner.sessions.Delete(s.ID); e != nil {
			log.Warn("软删会话失败 " + s.ID + ": " + e.Error())
		}
	}
	// 3) 任务行兜底（防个别会话漏删的任务行）
	h.owner.tasks.DeleteByWorker(wid)
	// 4) worker 级取消信号
	h.owner.cancels.Cancel(wid)
	// 5) 该 worker 正持有微信监听时一并停掉（监听跟随 worker 生命周期）。
	if h.owner.wechatMgr != nil {
		if holder, running := h.owner.wechatMgr.ListenerStatus(); running && holder == wid {
			h.owner.wechatMgr.Stop()
		}
	}
	// 6) worker 级关联表数据（避免员工删了、其专属数据成孤儿）
	if h.owner.loopEngine != nil {
		if derr := h.owner.loopEngine.DeleteByWorker(wid); derr != nil {
			log.Error("删除员工时清理 agentloop 画布失败 worker=" + wid + ": " + derr.Error())
		}
	}
	// 7) 物理删除孤儿上传附件（全 worker 去重后统一删）
	h.owner.deleteUploadFiles(uploadNames)
	// 8) 删除 worker 行
	if err := h.owner.workers.Delete(wid); err != nil {
		rethrow(err, "删除 worker 失败")
	}
	// 失效该 worker 的缓存，避免后续（如并发的回收路径）读到已被删除的陈旧行。
	h.owner.InvalidateWorkerCache(wid)
	log.Info("删除 worker " + wid + "（已停止任务、清理会话/记忆/任务/运行/画布/附件）")
	c.OkEmpty()
	return nil
}

// ---------------------------------------------------------- 公共小工具

func has(b jsonx.Object, keys ...string) bool {
	for _, k := range keys {
		if b.Has(k) {
			return true
		}
	}
	return false
}

func jsonField(b jsonx.Object, keys ...string) string {
	for _, k := range keys {
		v := b.Get(k)
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok {
			if s == "" {
				return "{}"
			}
			return s
		}
		return jsonx.ToString(v)
	}
	return "{}"
}

func toBool(v any) bool {
	if b, ok := jsonx.TryBool(v); ok {
		return b
	}
	return true
}

// effectiveVision 该 worker 生效模型是否支持视觉（图片输入）。
func (h *WorkerCrudHandler) effectiveVision(w *daosvc.Worker) bool {
	return h.owner.workerModelConfig(w).ImageURLEnabled
}

// resolveModelConfigBase 计算 worker 模型配置基座：
//   - 尚未独立化（model_config 为空 / 显式 inherit:true）的 worker → 以默认配置全量快照为基座
//     （含真实 apiKey），保证创建/迁移时拿到完整独立副本，而非空壳或继承壳。
//   - 已独立的 worker → 以其自身存储为准。
func (h *WorkerCrudHandler) resolveModelConfigBase(w *daosvc.Worker) jsonx.Object {
	o := w.ModelConfigJSON()
	// 若落库 apiKey 已被掩码占位符污染（旧 bug/外部导入），清空它，让后续合并/调用走缺省或重新配置。
	if cfg.IsMaskedKey(o.Str("apiKey")) {
		wcrudLog.Warnf("worker %s model_config.apiKey 为掩码占位符，更新时以空 key 为基座", w.ID)
		o.Put("apiKey", "")
	}
	if o.IsEmpty() || o.Bool("inherit") {
		if g, err := h.owner.modelConfigs.GetGlobalDefault(); err == nil && g != nil {
			return g.ToModelConfig().ToJSON()
		}
		return cfg.DefaultModelConfig().ToJSON()
	}
	return o
}

// mergeModelConfig 将 override 叠加到 base 上；apiKey 在 override 未显式提供有效值时保留 base
// （前端无法回传明文 key，编辑时「留空不修改」即应保留原值，否则独立化后密钥会丢失）。
func mergeModelConfig(base, override jsonx.Object) jsonx.Object {
	if len(override) == 0 {
		return base.Copy()
	}
	out := base.Copy()
	out.PutAll(override)
	av := override.Get("apiKey")
	if av == nil {
		// 未提供 apiKey → 保留 base 的明文
		if ev := base.Get("apiKey"); ev != nil {
			out.Put("apiKey", ev)
		}
	} else if s, ok := av.(string); ok && s == "" {
		// 显式空串（「留空不修改」）→ 保留 base 的明文
		if ev := base.Get("apiKey"); ev != nil {
			out.Put("apiKey", ev)
		}
	} else if s, ok := av.(string); ok && cfg.IsMaskedKey(s) {
		// 掩码字串（前端 MaskKey 后的占位符）→ 视为「未修改」，保留 base 明文，
		// 避免把掩码字符串当作真实 key 落库，导致后续所有调用 401（根因 #1 复发防护）。
		if ev := base.Get("apiKey"); ev != nil {
			out.Put("apiKey", ev)
		}
	}
	// 否则使用 override 提供的真实 apiKey
	return out
}
