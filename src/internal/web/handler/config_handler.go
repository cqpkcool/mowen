package handler

import (
	"sort"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// ConfigHandler 全局模型配置路由 /api/ai/config/*。返回的 apiKey 一律脱敏。
// 对应 Java com.mowen.chatroom.web.handler.ConfigHandler。
type ConfigHandler struct {
	modelConfigs daosvc.IModelConfigDao
	workersDao   daosvc.IWorkersDao
}

func NewConfigHandler(modelConfigs daosvc.IModelConfigDao, workersDao daosvc.IWorkersDao) *ConfigHandler {
	return &ConfigHandler{modelConfigs: modelConfigs, workersDao: workersDao}
}

func (h *ConfigHandler) Register(r *services.Router) {
	r.Get("/api/ai/config/model", h.getModel)
	r.Put("/api/ai/config/model", h.putModel)
	r.Get("/api/ai/config/kinds", h.kinds)
	r.Post("/api/ai/config/probe", h.probe)
	r.Post("/api/ai/config/devenv-detect", h.detectDevEnv)
	r.Get("/api/ai/config/models", h.listModels)
	r.Post("/api/ai/config/models", h.createModel)
	r.Put("/api/ai/config/models/:id", h.updateModel)
	r.Delete("/api/ai/config/models/:id", h.deleteModel)
}

func (h *ConfigHandler) getModel(c *services.Ctx) error {
	row, err := h.modelConfigs.GetGlobalDefault()
	if err != nil || row == nil {
		c.Ok(jsonx.NewObject())
		return nil
	}
	c.Ok(row.ToModelConfig().ToSafeJSON())
	return nil
}

func (h *ConfigHandler) putModel(c *services.Ctx) error {
	body := c.Body()
	row, err := h.modelConfigs.GetGlobalDefault()
	if err != nil {
		rethrow(err, "读取默认模型失败")
	}
	if row == nil {
		row = &daosvc.GlobalDefaultModelRow{}
	}
	current := row.ToModelConfig()
	updated := current.Merge(body)
	row.ApplyModelConfig(&updated)
	if serr := h.modelConfigs.SaveGlobalDefault(row); serr != nil {
		rethrow(serr, "保存默认模型失败")
	}
	c.Ok(row.ToModelConfig().ToSafeJSON())
	return nil
}

func (h *ConfigHandler) kinds(c *services.Ctx) error {
	c.Ok(jsonx.StrArray(sortedKinds()))
	return nil
}

func sortedKinds() []string {
	ks := impl.Kinds()
	sort.Strings(ks)
	return ks
}

func (h *ConfigHandler) listModels(c *services.Ctx) error {
	list, err := h.modelConfigs.List()
	if err != nil {
		rethrow(err, "列出模型配置失败")
	}
	arr := jsonx.NewArray()
	for _, m := range list {
		arr.Add(m.ToJSON())
	}
	c.Ok(arr)
	return nil
}

func (h *ConfigHandler) createModel(c *services.Ctx) error {
	body := c.Body()
	row := modelRowFromBody(body)
	if strings.TrimSpace(row.Name) == "" {
		panic(common.ErrBadRequest("缺少 name"))
	}
	created, err := h.modelConfigs.Create(row)
	if err != nil {
		rethrow(err, "创建模型配置失败")
	}
	log.Info("新建模型配置 " + created.Provider + "/" + created.Model)
	c.Ok(created.ToJSON())
	return nil
}

func (h *ConfigHandler) updateModel(c *services.Ctx) error {
	id := c.Param("id")
	row, err := h.modelConfigs.FindByID(id)
	if err != nil || row == nil {
		panic(common.ErrNotFound("模型配置不存在: " + id))
	}
	body := c.Body()
	current := row.ToModelConfig()
	updated := current.Merge(body)
	row.ApplyModelConfig(&updated)
	if strings.TrimSpace(body.Str("name")) != "" {
		row.Name = body.Str("name")
	}
	if body.Has("sortOrder") {
		row.SortOrder = body.Int("sortOrder")
	}
	if _, uerr := h.modelConfigs.Update(row); uerr != nil {
		rethrow(uerr, "更新模型配置失败")
	}
	log.Info("更新模型配置 " + id)
	c.Ok(row.ToJSON())
	return nil
}

func (h *ConfigHandler) deleteModel(c *services.Ctx) error {
	id := c.Param("id")
	if err := h.modelConfigs.Delete(id); err != nil {
		rethrow(err, "删除模型配置失败")
	}
	log.Info("删除模型配置 " + id)
	c.OkEmpty()
	return nil
}

// probe 探活：用当前（或请求体给定的）配置调一次 /models。
// 当请求体包含 workerId 时，优先以该 worker 的 model_config 为基座（含其独立 apiKey），
// 再叠加请求体中的 provider/baseUrl 等字段；否则回退到全局默认模型配置。
func (h *ConfigHandler) probe(c *services.Ctx) error {
	body := c.Body()
	mc := h.resolveProbeModelConfig(body)
	data := jsonx.NewObject()
	data.Put("provider", mc.Provider)
	data.Put("model", mc.Model)
	data.Put("baseUrl", mc.BaseURL)
	t0 := time.Now().UnixMilli()
	client, cerr := impl.Create(mc)
	if cerr != nil {
		data.Put("ok", false)
		data.Put("error", cerr.Error())
		data.Put("latencyMs", time.Now().UnixMilli()-t0)
		c.Ok(data)
		return nil
	}
	models, lerr := client.ListModels()
	if lerr != nil {
		data.Put("ok", false)
		data.Put("error", lerr.Error())
	} else {
		data.Put("ok", true)
		data.Put("endpoint", mc.Endpoint())
		data.Put("models", models)
	}
	data.Put("latencyMs", time.Now().UnixMilli()-t0)
	c.Ok(data)
	return nil
}

// detectDevEnv 探测本机开发环境（操作系统 + 工具链路径 + 成品「开发环境说明」文本）。
// 纯读操作：只 LookPath / 读环境变量 / 读系统版本，不写任何配置 ——
// 落库由前端拿结果填进「开发环境」各输入框后走既有的 PUT /api/ai/config（用户点「保存」）。
func (h *ConfigHandler) detectDevEnv(c *services.Ctx) error {
	d := cfg.DetectDevEnv()
	data := jsonx.NewObject()
	data.Put("os", d.OS)
	data.Put("arch", d.Arch)
	data.Put("osVersion", d.OSVersion)
	data.Put("pythonPath", d.PythonPath)
	data.Put("goPath", d.GoPath)
	data.Put("javaPath", d.JavaPath)
	data.Put("mavenPath", d.MavenPath)
	data.Put("nodePath", d.NodePath)
	data.Put("envDesc", d.EnvDesc)
	data.Put("detectedAt", d.DetectedAt)
	c.Ok(data)
	return nil
}

// resolveProbeModelConfig 计算探活使用的最终模型配置：
//   - 若 body 含 workerId 且能找到 worker：以 worker 自身 model_config 为基座（含独立 apiKey），
//     并清除可能被前端掩码占位符污染的 apiKey；空配置 / 显式 inherit 则回退全局默认。
//   - 否则以全局默认模型配置为基座。
//
// 最后叠加 body 中的 provider/baseUrl 等字段，允许前端指定本次探活的端点。
func (h *ConfigHandler) resolveProbeModelConfig(body jsonx.Object) cfg.ModelConfig {
	var base jsonx.Object
	if h.workersDao != nil {
		if wid := body.Str("workerId"); wid != "" {
			if w, err := h.workersDao.FindByID(wid); err == nil && w != nil {
				base = w.ModelConfigJSON()
				if cfg.IsMaskedKey(base.Str("apiKey")) {
					base.Put("apiKey", "")
				}
			}
		}
	}
	if base == nil || base.IsEmpty() || base.Bool("inherit") {
		if row, _ := h.modelConfigs.GetGlobalDefault(); row != nil {
			base = row.ToModelConfig().ToJSON()
		}
	}
	if base == nil {
		base = jsonx.NewObject()
	}
	return cfg.ModelConfig{}.Merge(base).Merge(body)
}

func modelRowFromBody(body jsonx.Object) *daosvc.ModelConfigRow {
	mc := cfg.ModelConfig{}.Merge(body)
	row := &daosvc.ModelConfigRow{}
	row.ApplyModelConfig(&mc)
	row.Name = body.Str("name")
	row.BuiltIn = body.Bool("builtIn")
	row.SortOrder = body.Int("sortOrder")
	return row
}
