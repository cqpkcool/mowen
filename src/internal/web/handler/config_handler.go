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
}

func NewConfigHandler(modelConfigs daosvc.IModelConfigDao) *ConfigHandler {
	return &ConfigHandler{modelConfigs: modelConfigs}
}

func (h *ConfigHandler) Register(r *services.Router) {
	r.Get("/api/ai/config/model", h.getModel)
	r.Put("/api/ai/config/model", h.putModel)
	r.Post("/api/ai/config/model", h.putModel)
	r.Get("/api/ai/config/providers", h.providers)
	r.Get("/api/ai/config/kinds", h.kinds)
	r.Get("/api/ai/config/probe", h.probe)
	r.Post("/api/ai/config/probe", h.probe)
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

func (h *ConfigHandler) providers(c *services.Ctx) error {
	c.Ok(jsonx.StrArray(sortedKinds()))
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
func (h *ConfigHandler) probe(c *services.Ctx) error {
	row, _ := h.modelConfigs.GetGlobalDefault()
	mc := cfg.ModelConfig{}
	if row != nil {
		mc = row.ToModelConfig()
	}
	mc = mc.Merge(c.Body())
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

func modelRowFromBody(body jsonx.Object) *daosvc.ModelConfigRow {
	mc := cfg.ModelConfig{}.Merge(body)
	row := &daosvc.ModelConfigRow{}
	row.ApplyModelConfig(&mc)
	row.Name = body.Str("name")
	row.BuiltIn = body.Bool("builtIn")
	row.SortOrder = body.Int("sortOrder")
	return row
}
