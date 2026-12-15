// Function Graph 模块的唯一后端出口（2026-11-09）。
//
// 这个模块刻意只加两条路由：
//
//	POST /api/ai/fgraph/generate  用 function calling 让模型交出一枚「函数定义」
//	POST /api/ai/fgraph/llm      画布里的 LLM 节点：系统角色 + 提示词（含上游产出）单轮对话
//
// 另外两件复用系统现有能力，不另造第二套口径：
//   - 可用工具清单  → GET  /api/tools（factory 里挂的全局注册表，带 parameters schema）
//   - 逐步测试执行  → POST /api/tools/execute（能力自检同一枚执行口）
//
// 「函数定义」是一份纯数据：name / description / parameters[] / steps[]，
// 不落库、不写工作流表、不进 agentloop。函数打包与工程导入导出全在浏览器端
// （localStorage + Blob），所以这里没有 DAO，也没有第二份「什么算一个函数」的判据。
//
// 请求失败一律回 200 + ok=false + cause：模型没配、连不上、返回里没有 tool_calls
// 都是这个页面要给人看的东西，不该让前端 api() 抛异常砸掉整张画布。前端收到
// ok=false 就退回本地启发式生成，离线也能把流程走完（与能力自检探针同一口径）。
package handler

import (
	"errors"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/functiongraph"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// fgraphToolName 下发给模型的那一枚工具。强制 tool_choice=required：
// 这一趟的目的就是「用 function calling 造一个函数」，模型若自由发挥答一段散文，
// 前端拿不到结构化定义，整条链就断了。
const fgraphToolName = "mowen_create_function"

// FunctionGraphHandler 直接复用 WorkerHandler 已装配的 DAO，不新增 factory setter
// （与 WorkflowExperienceHandler 同一条理由：Register 是唯一装配点）。
type FunctionGraphHandler struct {
	modelConfigs daosvc.IModelConfigDao
	config       cfg.ConfigService
	// store 服务端存档（目录 + 画布）；为 nil 时那一组存档路由统一 503，画布仍可本地编辑。
	store     *functiongraph.Store
	initCause string // 建表/迁移失败的原句，非空时存档组路由 503 并原样上屏病因。
}

// NewFunctionGraphHandler 从主 handler 取依赖；nil 装配下 register 仍只绑闭包，
// 真正取用发生在请求里，那时按 fgNotReadyCause 降级。
func NewFunctionGraphHandler(h *WorkerHandler) *FunctionGraphHandler {
	return &FunctionGraphHandler{
		modelConfigs: h.modelConfigs,
		config:       h.config,
		store:        h.fgStore,
		initCause:    h.fgInitCause,
	}
}

func (h *FunctionGraphHandler) register(r *services.Router) {
	r.Post("/api/ai/fgraph/generate", h.generate)
	r.Post("/api/ai/fgraph/llm", h.llm)
	// 服务端存档组（2026-11-11）：目录/画布树、保存、加载、删除。store 为 nil 时这组降级 503。
	r.Get("/api/ai/fgraph/tree", h.tree)
	r.Post("/api/ai/fgraph/folder", h.saveFolder)
	r.Post("/api/ai/fgraph/save", h.saveCanvas)
	r.Post("/api/ai/fgraph/rename", h.renameItem)
	r.Get("/api/ai/fgraph/load", h.loadCanvas)
	r.Delete("/api/ai/fgraph/delete", h.deleteItem)
}

func (h *FunctionGraphHandler) notReadyCause() string {
	if h == nil || h.modelConfigs == nil {
		return "模型配置值表未装配：请先在「模型配置值表」里选一条全局默认模型"
	}
	return ""
}

// storeUnready 存档组路由降级文案：优先给建表/迁移失败的原句，其次才是含糊的「未装配」。
func (h *FunctionGraphHandler) storeUnready() string {
	if h != nil && strings.TrimSpace(h.initCause) != "" {
		return "Function Graph 服务端存档不可用：" + h.initCause + "（修好数据后重启服务；详见日志）"
	}
	return "Function Graph 服务端存档未装配"
}

// generate 请求体：
//   - description 必填，用户一句话描述要造什么函数；
//   - toolNames   可选，前端从 /api/tools 拉来的可用工具名，只进提示词（不是要模型真调它们）；
//   - modelId     可选，取值表里那条；留空用全局默认模型。
//
// 返回 data：
//
//	ok / cause       本次是否真的由模型交出定义；false 时前端走启发式兜底
//	function         归一化后的函数定义（name/description/parameters/steps），ok=false 时为 nil
//	provider / model 实际用的模型，失败也要带，页面上好知道「刚才问的是谁」
//	toolCallCount    模型这一轮交出的工具调用数（诊断「模型没调工具」用）
//	latencyMs        耗时
//
// 模型端点不可达时不能让这个出口一直挂着：底层 ModelClient 只有 Chat(req)、没有
// context 版本，而 openai_compat 的默认总超时是 600s。真机上一次「没配可达模型」
// 会让请求挂到前端永远停在「正在调用模型…」。见 fgraphChatWithin。
const fgraphChatBudget = 20 * time.Second

// fgraphChatter 只取本模块用得着的那一枚方法，避免把 spi.ModelClient 的流式/探活
// 方法拖进签名，单测里也给得出极小的假客户端。
type fgraphChatter interface {
	Chat(req *model.ChatRequest) (*model.ChatResponse, error)
}

// fgraphChatWithin 用带缓冲 channel + select 给单轮非流式对话加一道硬超时。
// 超时后底层那一轮仍由它自己的 HTTP 超时收尾；这里先返回 error，让 generate 走
// 「200 + ok=false + cause」的既有降级，前端据此退回本地启发式生成。
func fgraphChatWithin(client fgraphChatter, req *model.ChatRequest, budget time.Duration) (*model.ChatResponse, error) {
	type chatOut struct {
		resp *model.ChatResponse
		err  error
	}
	ch := make(chan chatOut, 1)
	go func() {
		resp, err := client.Chat(req)
		ch <- chatOut{resp: resp, err: err}
	}()
	select {
	case out := <-ch:
		return out.resp, out.err
	case <-time.After(budget):
		return nil, errors.New("模型响应超时（" + budget.String() + "），已退回本地生成")
	}
}

func (h *FunctionGraphHandler) generate(c *services.Ctx) error {
	desc := strings.TrimSpace(c.Str("description"))
	if desc == "" {
		c.Fail(400, common.CodeBadRequest, "缺少参数: description")
		return nil
	}
	data := jsonx.NewObject().Put("ok", false)
	t0 := time.Now().UnixMilli()
	finish := func() error {
		data.Put("latencyMs", time.Now().UnixMilli()-t0)
		c.Ok(data)
		return nil
	}
	if cause := h.notReadyCause(); cause != "" {
		data.Put("cause", cause)
		return finish()
	}

	mc, err := h.resolveModelConfig(c.Str("modelId"))
	if err != nil {
		data.Put("cause", err.Error())
		return finish()
	}
	data.Put("provider", mc.Provider).Put("model", mc.Model)

	req := &model.ChatRequest{
		Model:               mc.Model,
		Messages:            []model.ChatMessage{model.UserMessage(fgraphPrompt(desc, c.Arr("toolNames")))},
		Tools:               jsonx.Array{fgraphToolSpec()},
		ToolChoice:          "required",
		Temperature:         mc.Temperature,
		MaxTokens:           mc.MaxTokens,
		Thinking:            mc.Thinking,
		ReasoningEffort:     mc.ReasoningEffort,
		SerialToolExecution: true,
	}
	client, cerr := impl.Create(mc)
	if cerr != nil {
		data.Put("cause", cerr.Error())
		return finish()
	}
	resp, chatErr := fgraphChatWithin(client, req, fgraphChatBudget)
	if chatErr != nil {
		data.Put("cause", chatErr.Error())
		return finish()
	}
	resp.DropCorruptToolCalls()
	data.Put("toolCallCount", len(resp.ToolCalls))
	if len(resp.ToolCalls) == 0 {
		data.Put("cause", "模型这一轮没有交出 function calling（finish_reason=" + resp.FinishReason + "）")
		return finish()
	}

	fn := normalizeFgraphFunction(resp.ToolCalls[0].Args(), desc)
	if fn == nil {
		data.Put("cause", "模型交出的函数定义缺 name 或 steps")
		return finish()
	}
	data.Put("ok", true).Put("function", fn).Put("finishReason", resp.FinishReason)
	return finish()
}

// ─────────────────────────── LLM 节点出口 ───────────────────────────
//
// 画布里的 LLM 节点把「系统角色」和「提示词」拆成两个可编辑字段。提示词里的
// ${upstream} 由前端在上游结果落地后替换好，后端收到的是一段完整文本；上游是对象
// 时前端会 JSON.stringify，所以这里不需要第二套「怎么拼上下文」的判据。
// 刻意**不带 tools / tool_choice**：这一格要的是模型的一段回答文本，不是又一次
// function calling；带上工具会让部分模型只回 tool_calls 而正文为空。
const (
	fgraphLLMMaxSystemBytes = 16 << 10
	fgraphLLMMaxPromptBytes = 64 << 10
)

// fgraphLLMRequest 只做一件事：把 system（可空）排到 user(prompt) 前面。
// 温度未给或越界、max_tokens 未给时回落到所选模型配置的取值。
func fgraphLLMRequest(system, prompt string, mc cfg.ModelConfig, temperature *float64, maxTokens int) *model.ChatRequest {
	msgs := make([]model.ChatMessage, 0, 2)
	if strings.TrimSpace(system) != "" {
		msgs = append(msgs, model.SystemMessage(system))
	}
	msgs = append(msgs, model.UserMessage(prompt))
	temp := mc.Temperature
	if temperature != nil && *temperature >= 0 && *temperature <= 2 {
		temp = *temperature
	}
	tokens := maxTokens
	if tokens <= 0 {
		tokens = mc.MaxTokens
	}
	return &model.ChatRequest{
		Model:           mc.Model,
		Messages:        msgs,
		Temperature:     temp,
		MaxTokens:       tokens,
		Thinking:        mc.Thinking,
		ReasoningEffort: mc.ReasoningEffort,
	}
}

// llm 请求体：system（可选）/ prompt（必填）/ modelId（可选）/ temperature（可选，0~2）/
// maxTokens（可选）。返回 ok / text / cause + 实际模型与耗时；失败一律 200 + ok=false，
// 前端据此给出带病因的降级文本，保证这张图后面的节点还能继续跑。
func (h *FunctionGraphHandler) llm(c *services.Ctx) error {
	prompt := c.Str("prompt")
	if strings.TrimSpace(prompt) == "" {
		c.Fail(400, common.CodeBadRequest, "缺少参数: prompt")
		return nil
	}
	system := c.Str("system")
	if len(system) > fgraphLLMMaxSystemBytes || len(prompt) > fgraphLLMMaxPromptBytes {
		c.Fail(400, common.CodeBadRequest, "系统角色或提示词过长（上限 16KB / 64KB）")
		return nil
	}
	data := jsonx.NewObject().Put("ok", false)
	t0 := time.Now().UnixMilli()
	finish := func() error {
		data.Put("latencyMs", time.Now().UnixMilli()-t0)
		c.Ok(data)
		return nil
	}
	if cause := h.notReadyCause(); cause != "" {
		data.Put("cause", cause)
		return finish()
	}
	mc, err := h.resolveModelConfig(c.Str("modelId"))
	if err != nil {
		data.Put("cause", err.Error())
		return finish()
	}
	data.Put("provider", mc.Provider).Put("model", mc.Model)
	var temp *float64
	if v := c.Body().Get("temperature"); v != nil {
		if f, ok := jsonx.TryFloat(v); ok {
			temp = &f
		}
	}
	req := fgraphLLMRequest(system, prompt, mc, temp, c.Num("maxTokens", 0))
	client, cerr := impl.Create(mc)
	if cerr != nil {
		data.Put("cause", cerr.Error())
		return finish()
	}
	// 与 generate 共用同一道 20s 硬预算：模型端点不可达时不能让这一格永远转圈。
	resp, chatErr := fgraphChatWithin(client, req, fgraphChatBudget)
	if chatErr != nil {
		data.Put("cause", chatErr.Error())
		return finish()
	}
	text := strings.TrimSpace(resp.Content)
	if text == "" {
		data.Put("cause", "模型这一轮没有返回正文（finish_reason="+resp.FinishReason+"）")
		return finish()
	}
	data.Put("ok", true).Put("text", text).
		Put("finishReason", resp.FinishReason).
		Put("systemChars", len([]rune(system))).
		Put("promptChars", len([]rune(prompt))).
		Put("totalTokens", resp.TotalTokens)
	return finish()
}

// resolveModelConfig 与 tool_call_probe_handler.go 同一口径：modelId 非空取值表里那条，
// 否则取全局默认。两处都没有时把「先去配一条」这句话直接交给页面。
func (h *FunctionGraphHandler) resolveModelConfig(modelID string) (cfg.ModelConfig, error) {
	modelID = strings.TrimSpace(modelID)
	if modelID != "" {
		row, err := h.modelConfigs.FindByID(modelID)
		if err != nil {
			return cfg.ModelConfig{}, err
		}
		if row == nil {
			return cfg.ModelConfig{}, common.ErrBadRequest("模型配置不存在: " + modelID)
		}
		return row.ToModelConfig(), nil
	}
	row, err := h.modelConfigs.GetGlobalDefault()
	if err != nil {
		return cfg.ModelConfig{}, err
	}
	if row == nil {
		return cfg.ModelConfig{}, common.ErrBadRequest("还没有全局默认模型：请先在模型配置里选一条，或在本页指定一条")
	}
	return row.ToModelConfig(), nil
}

// fgraphToolSpec 下发给模型的 JSON Schema。刻意让 steps 只装「调用哪枚工具 + 参数模板」：
// 函数是给画布用的可复用单元，不是一段推理记录。
func fgraphToolSpec() jsonx.Object {
	str := func(desc string) jsonx.Object {
		return jsonx.NewObject().Put("type", "string").Put("description", desc)
	}
	param := jsonx.NewObject().Put("type", "object").
		Put("properties", jsonx.NewObject().
			Put("name", str("参数名，snake_case")).
			Put("type", str("类型：string / number / boolean / object")).
			Put("description", str("这个参数的用途")).
			Put("required", jsonx.NewObject().Put("type", "boolean").Put("description", "是否必填"))).
		Put("required", jsonx.Array{"name", "type"})
	step := jsonx.NewObject().Put("type", "object").
		Put("properties", jsonx.NewObject().
			Put("tool", str("这一步调用的工具名，必须来自可用工具清单")).
			Put("args", jsonx.NewObject().Put("type", "object").
				Put("description", "参数模板：值可用 ${input.参数名} / ${upstream} / ${prev} / ${step.N} 引用上游结果").
				Put("additionalProperties", jsonx.NewObject().Put("type", "string")))).
		Put("required", jsonx.Array{"tool", "args"})
	props := jsonx.NewObject().
		Put("name", str("函数名，snake_case，动词开头，例如 fetch_weather_summary")).
		Put("description", str("一句话说明这个函数做什么")).
		Put("parameters", jsonx.NewObject().Put("type", "array").Put("description", "函数入参声明").Put("items", param)).
		Put("steps", jsonx.NewObject().Put("type", "array").Put("description", "按顺序调用的工具步骤，至少一步").Put("items", step))
	return jsonx.NewObject().
		Put("type", "function").
		Put("function", jsonx.NewObject().
			Put("name", fgraphToolName).
			Put("description", "根据用户描述创建一个可复用的函数：声明入参，并把它拆成若干次底层工具调用。").
			Put("parameters", jsonx.NewObject().Put("type", "object").Put("properties", props).
				Put("required", jsonx.Array{"name", "description", "parameters", "steps"})))
}

// fgraphPrompt 把可用工具清单塞进提示词。清单只是「模型能选哪些底层工具」的约束，
// 不是让模型真去调它们 —— 真调用发生在画布测试那一步，走 /api/tools/execute。
func fgraphPrompt(desc string, names jsonx.Array) string {
	var b strings.Builder
	b.WriteString("你在为一个 Function Graph 画布创建可复用函数。请调用 ")
	b.WriteString(fgraphToolName)
	b.WriteString(" 工具，交出一份结构化定义。\n")
	b.WriteString("要求：① name 用 snake_case 动词短语；② parameters 只声明函数对外的入参；")
	b.WriteString("③ steps 按顺序调用底层工具，每一步的 args 用 ${input.参数名} 引用入参、")
	b.WriteString("用 ${upstream} 引用上一步结果；④ 步骤里的 tool 必须来自下面的可用工具清单，不要编造工具名；")
	b.WriteString("⑤ 只交工具调用，不要输出解释文字。\n")
	if names != nil && names.Size() > 0 {
		b.WriteString("\n可用工具清单：\n")
		for i := 0; i < names.Size(); i++ {
			n := strings.TrimSpace(names.Str(i))
			if n != "" {
				b.WriteString("- " + n + "\n")
			}
		}
	}
	b.WriteString("\n用户描述：\n" + desc)
	return b.String()
}

// normalizeFgraphFunction 把模型交出的原始对象收成页面认得的形状。
// 模型偶尔会多给字段、把 steps 写成对象、或把参数写成裸字符串 —— 这里一律只留四样，
// 多出来的字段不进画布（与 jsonflow「最小生成集」同一条克制）。
func normalizeFgraphFunction(raw jsonx.Object, fallbackDesc string) jsonx.Object {
	if raw == nil {
		return nil
	}
	name := strings.TrimSpace(raw.Str("name"))
	if name == "" {
		return nil
	}
	stepsIn := raw.Arr("steps")
	if stepsIn == nil || stepsIn.Size() == 0 {
		return nil
	}
	steps := jsonx.NewArray()
	for i := 0; i < stepsIn.Size(); i++ {
		s := stepsIn.Obj(i)
		if s == nil {
			continue
		}
		tool := strings.TrimSpace(s.Str("tool"))
		if tool == "" {
			continue
		}
		args := s.Obj("args")
		if args == nil {
			args = jsonx.NewObject()
		}
		steps.Add(jsonx.NewObject().Put("tool", tool).Put("args", args))
	}
	if steps.Size() == 0 {
		return nil
	}
	params := jsonx.NewArray()
	pin := raw.Arr("parameters")
	if pin != nil {
		for i := 0; i < pin.Size(); i++ {
			p := pin.Obj(i)
			if p == nil {
				continue
			}
			pn := strings.TrimSpace(p.Str("name"))
			if pn == "" {
				continue
			}
			pt := strings.TrimSpace(p.Str("type"))
			if pt == "" {
				pt = "string"
			}
			params.Add(jsonx.NewObject().
				Put("name", pn).Put("type", pt).
				Put("description", strings.TrimSpace(p.Str("description"))).
				Put("required", p.Bool("required")))
		}
	}
	description := strings.TrimSpace(raw.Str("description"))
	if description == "" {
		description = fallbackDesc
	}
	return jsonx.NewObject().
		Put("name", name).Put("description", description).
		Put("parameters", params).Put("steps", steps)
}

// ─────────────────────────── 服务端存档组（2026-11-11）───────────────────────────
//
// 把 Function Graph 从「纯前端 localStorage」迁到服务端 SQLite：目录 + 画布两层树。
// 这组路由共享一个降级点 storeUnready —— store 为 nil（factory 没挂上）或建表失败
// （initCause 非空）时统一 503，把真实病因带回界面，而不是让前端对着「未装配」猜。

func (h *FunctionGraphHandler) tree(c *services.Ctx) error {
	if h.store == nil {
		c.Fail(503, "SERVICE_UNAVAILABLE", h.storeUnready())
		return nil
	}
	folders, canvases, err := h.store.ListItems()
	if err != nil {
		c.Fail(500, common.CodeInternal, "读取画布列表失败: "+err.Error())
		return nil
	}
	farr := jsonx.NewArray()
	for _, f := range folders {
		farr.Add(jsonx.NewObject().Put("id", f.ID).Put("name", f.Name).Put("parentId", f.ParentID))
	}
	carr := jsonx.NewArray()
	for _, cdef := range canvases {
		carr.Add(jsonx.NewObject().
			Put("id", cdef.ID).Put("name", cdef.Name).Put("folderId", cdef.FolderID).
			Put("updatedAt", cdef.UpdatedAt))
	}
	c.Ok(jsonx.NewObject().Put("folders", farr).Put("canvases", carr))
	return nil
}

func (h *FunctionGraphHandler) saveFolder(c *services.Ctx) error {
	if h.store == nil {
		c.Fail(503, "SERVICE_UNAVAILABLE", h.storeUnready())
		return nil
	}
	name := strings.TrimSpace(c.Str("name"))
	if name == "" {
		c.Fail(400, common.CodeBadRequest, "缺少参数: name")
		return nil
	}
	f, err := h.store.SaveFolder(c.Str("id"), name, c.Str("parentId"))
	if err != nil {
		c.Fail(500, common.CodeInternal, "保存目录失败: "+err.Error())
		return nil
	}
	c.Ok(jsonx.NewObject().
		Put("id", f.ID).Put("name", f.Name).Put("parentId", f.ParentID).
		Put("createdAt", f.CreatedAt).Put("updatedAt", f.UpdatedAt))
	return nil
}

func (h *FunctionGraphHandler) saveCanvas(c *services.Ctx) error {
	if h.store == nil {
		c.Fail(503, "SERVICE_UNAVAILABLE", h.storeUnready())
		return nil
	}
	name := strings.TrimSpace(c.Str("name"))
	if name == "" {
		c.Fail(400, common.CodeBadRequest, "缺少参数: name")
		return nil
	}
	// data 是整份 {graph, functions, settings}；缺失时存空对象，不让保存直接炸。
	dataJSON := "{}"
	if d := c.Body().Obj("data"); d != nil {
		dataJSON = d.JSON()
	}
	cd, err := h.store.SaveCanvas(c.Str("id"), name, c.Str("folderId"), dataJSON)
	if err != nil {
		c.Fail(500, common.CodeInternal, "保存画布失败: "+err.Error())
		return nil
	}
	c.Ok(jsonx.NewObject().
		Put("id", cd.ID).Put("name", cd.Name).Put("folderId", cd.FolderID).
		Put("createdAt", cd.CreatedAt).Put("updatedAt", cd.UpdatedAt))
	return nil
}

func (h *FunctionGraphHandler) loadCanvas(c *services.Ctx) error {
	if h.store == nil {
		c.Fail(503, "SERVICE_UNAVAILABLE", h.storeUnready())
		return nil
	}
	id := strings.TrimSpace(c.Str("id"))
	if id == "" {
		c.Fail(400, common.CodeBadRequest, "缺少参数: id")
		return nil
	}
	cd, ok, err := h.store.GetCanvas(id)
	if err != nil {
		c.Fail(500, common.CodeInternal, "读取画布失败: "+err.Error())
		return nil
	}
	if !ok {
		c.Fail(404, common.CodeNotFound, "画布不存在或已被删除")
		return nil
	}
	data := jsonx.ParseObject(cd.DataJSON)
	if data == nil {
		data = jsonx.NewObject()
	}
	c.Ok(jsonx.NewObject().
		Put("id", cd.ID).Put("name", cd.Name).Put("folderId", cd.FolderID).
		Put("data", data).Put("createdAt", cd.CreatedAt).Put("updatedAt", cd.UpdatedAt))
	return nil
}

// renameItem 只改目录/画布名字。刻意不复用 saveCanvas：后者会把 data_json 整份重写，
// 右键改名时前端手上没有画布正文，一调用就把整张图洗成 {}。
func (h *FunctionGraphHandler) renameItem(c *services.Ctx) error {
	if h.store == nil {
		c.Fail(503, "SERVICE_UNAVAILABLE", h.storeUnready())
		return nil
	}
	id := strings.TrimSpace(c.Str("id"))
	name := strings.TrimSpace(c.Str("name"))
	kind := strings.TrimSpace(c.Str("kind"))
	if id == "" || name == "" {
		c.Fail(400, common.CodeBadRequest, "缺少参数: id / name")
		return nil
	}
	if kind != "folder" && kind != "canvas" {
		c.Fail(400, common.CodeBadRequest, "kind 只能是 folder 或 canvas")
		return nil
	}
	found, err := h.store.RenameItem(id, kind, name)
	if err != nil {
		c.Fail(400, common.CodeBadRequest, "重命名失败: "+err.Error())
		return nil
	}
	if !found {
		c.Fail(404, common.CodeNotFound, "目录或画布不存在")
		return nil
	}
	c.Ok(jsonx.NewObject().Put("id", id).Put("name", name).Put("kind", kind))
	return nil
}

func (h *FunctionGraphHandler) deleteItem(c *services.Ctx) error {
	if h.store == nil {
		c.Fail(503, "SERVICE_UNAVAILABLE", h.storeUnready())
		return nil
	}
	id := strings.TrimSpace(c.Str("id"))
	if id == "" {
		c.Fail(400, common.CodeBadRequest, "缺少参数: id")
		return nil
	}
	kind := strings.TrimSpace(c.Str("kind"))
	var err error
	if kind == "folder" {
		err = h.store.DeleteFolder(id)
	} else {
		err = h.store.DeleteCanvas(id)
	}
	if err != nil {
		c.Fail(500, common.CodeInternal, "删除失败: "+err.Error())
		return nil
	}
	c.OkEmpty()
	return nil
}
