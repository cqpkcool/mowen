package handler

import (
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// ToolCallProbeHandler 「工具调用」自检（能力自检弹窗的第四个页签）：真发一轮带工具的模型请求。
//
// 与 /api/tools/execute 的分工先写清（两条路由都在 /api/tools 下，很容易看串）：
//   - /api/tools/execute 只执行工具，**模型不参与**，判的是「这枚工具本身跑不跑得动」；
//   - 本路由判的是协议现场——出站体里有没有 tools 与 parallel_tool_calls=false、模型回的
//     finish_reason 是什么、它交出的 tool_calls 能不能被本仓执行，以及「自报调工具却一枚
//     可执行调用都没交」那条提醒在主循环口径下会不会触发。
//
// 执行侧刻意与主循环同形（逐枚 Invoke、按模型给的顺序），否则这一页报的「本仓会怎样」是假的。
type ToolCallProbeHandler struct {
	tools        tsvc.ToolRegistry
	modelConfigs daosvc.IModelConfigDao
	config       cfg.ConfigService
	// workdirOf 把 workerId 解析成工具执行目录。工厂注入的是与 /api/tools/execute 同一份
	// resolveToolExecuteWorkdir —— 工作目录在本仓只有一套口径，这里不另数一遍。
	workdirOf func(workerID string) string
}

// NewToolCallProbeHandler 构造。workdirOf 为 nil 时回退全局工作区（测试与降级装配用）。
func NewToolCallProbeHandler(tools tsvc.ToolRegistry, modelConfigs daosvc.IModelConfigDao,
	config cfg.ConfigService, workdirOf func(workerID string) string) *ToolCallProbeHandler {
	if workdirOf == nil {
		workdirOf = func(string) string { return config.Workspace() }
	}
	return &ToolCallProbeHandler{tools: tools, modelConfigs: modelConfigs, config: config, workdirOf: workdirOf}
}

// Register 挂载路由。
func (h *ToolCallProbeHandler) Register(r *services.Router) {
	r.Post("/api/tools/call-protocol", h.probe)
}

// probe 请求体：
//   - prompt    必填，这一轮唯一的用户消息；
//   - toolNames 必填，下发给模型的工具（至少一枚），按给的顺序组 tools 数组；
//   - modelId   可选，取模型配置值表里那条；留空用全局默认模型；
//   - workerId  可选，决定工具在哪份工作目录里跑（与 /api/tools/execute 同源）。
//
// 返回 data：
//
//	ok / error           本次探测本身是否跑完（模型没配好、调不通都回 200 + ok=false + error，
//	                     与 /api/ai/config/probe 同一条口径：这些正是本页要给人看的东西）
//	finishReason         模型给的结束原因原文
//	toolCalls            模型交出的调用（id / type / function{name,arguments}），执行前的原样
//	executed             本仓逐枚执行的结果（id / name / ok / output / durationMs），与 toolCalls 同序
//	droppedCorrupt       参数残缺（撞 max_tokens）被丢弃的调用数，与主循环 DropCorruptToolCalls 同口径
//	announced            model.ChatResponse.AnnouncedToolCalls 的读数（摘完残缺之后再判，与主循环同序）
//	nudged               主循环这一轮会不会补那条提醒（announced && droppedCorrupt == 0）
//	declaredSerial       出站体里 parallel_tool_calls 是否真的是布尔 false
func (h *ToolCallProbeHandler) probe(c *services.Ctx) error {
	prompt := strings.TrimSpace(c.Str("prompt"))
	if prompt == "" {
		c.Fail(400, common.CodeBadRequest, "缺少参数: prompt")
		return nil
	}
	specs, names, missing := h.toolSpecs(c.Arr("toolNames"))
	if len(missing) > 0 {
		c.Fail(400, common.CodeBadRequest, "注册表里没有这些工具："+strings.Join(missing, "、"))
		return nil
	}
	if specs.Size() == 0 {
		c.Fail(400, common.CodeBadRequest, "至少勾选一枚工具")
		return nil
	}
	mc, mcErr := h.resolveModelConfig(c.Str("modelId"))
	if mcErr != nil {
		rethrow(mcErr, "读取模型配置失败")
	}

	req := &model.ChatRequest{
		Model:       mc.Model,
		Messages:    []model.ChatMessage{model.UserMessage(prompt)},
		Tools:       specs,
		Temperature: mc.Temperature,
		MaxTokens:   mc.MaxTokens,
		Thinking:    mc.Thinking,
		// 与 agent 共同漏斗（buildChatRequest）同一位：执行侧逐条串行，协议就必须声明串行。
		SerialToolExecution: true,
		ReasoningEffort:     mc.ReasoningEffort,
	}
	// declaredSerial 取「真的会被发出去那一份」序列化结果，不抄上面那个 true：
	// 抄常量的话，哪天门把这一位漏在序列化之外，这一页照样报「已声明」。
	sent := req.ToJSON()
	pc := sent.Get("parallel_tool_calls")
	declaredSerial := false
	if b, ok := pc.(bool); ok && !b {
		declaredSerial = true
	}

	data := jsonx.NewObject()
	data.Put("ok", false)
	data.Put("provider", mc.Provider)
	data.Put("model", mc.Model)
	data.Put("baseUrl", mc.BaseURL)
	data.Put("toolCount", specs.Size())
	data.Put("toolNames", jsonx.StrArray(names))
	data.Put("declaredSerial", declaredSerial)
	t0 := time.Now().UnixMilli()

	client, cerr := impl.Create(mc)
	if cerr != nil {
		data.Put("error", cerr.Error())
		data.Put("latencyMs", time.Now().UnixMilli()-t0)
		c.Ok(data)
		return nil
	}
	resp, chatErr := client.Chat(req)
	if chatErr != nil {
		data.Put("error", chatErr.Error())
		data.Put("latencyMs", time.Now().UnixMilli()-t0)
		c.Ok(data)
		return nil
	}

	// 顺序与主循环逐字相同：先摘残缺调用，再判「自报调工具却没交调用」。两处一换，
	// 「全部调用都残缺」这一形会同时命中两条判据，凭空多一条提醒（见 loop_session 那段注释）。
	dropped := resp.DropCorruptToolCalls()
	announced := resp.AnnouncedToolCalls()

	ctx := tsvc.OfConfig(h.workdirOf(c.Str("workerId")), h.config)
	tcs := jsonx.NewArray()
	execs := jsonx.NewArray()
	for _, tc := range resp.ToolCalls {
		tcs.Add(tc.ToJSON())
		r := h.tools.Invoke(tc.Name, tc.Args(), ctx)
		execs.Add(jsonx.NewObject().
			Put("id", tc.ID).
			Put("name", r.Name).
			Put("ok", r.Ok).
			Put("output", r.Output).
			Put("durationMs", r.DurationMs))
	}

	data.Put("ok", true)
	data.Put("finishReason", resp.FinishReason)
	data.Put("content", resp.Content)
	data.Put("reasoning", resp.Reasoning)
	data.Put("toolCalls", tcs)
	data.Put("executed", execs)
	data.Put("droppedCorrupt", dropped)
	data.Put("announced", announced)
	data.Put("nudged", announced && dropped == 0)
	data.Put("usage", resp.UsageJSON())
	data.Put("latencyMs", time.Now().UnixMilli()-t0)
	c.Ok(data)
	return nil
}

// toolSpecs 把勾选的工具名收成两样东西：发给模型的原生 tools 数组，与它们按请求顺序的名字清单。
// 第三个返回值是「注册表里查不到」的名字：一枚都不许静默跳过——少发一枚工具而页面仍报
// 「已发送 N 枚」，模型当然不会调它，用户只会以为模型不听话。
func (h *ToolCallProbeHandler) toolSpecs(names jsonx.Array) (jsonx.Array, []string, []string) {
	specs := jsonx.NewArray()
	kept := make([]string, 0, names.Size())
	missing := make([]string, 0)
	for i := 0; i < names.Size(); i++ {
		name := strings.TrimSpace(names.Str(i))
		if name == "" {
			continue
		}
		t := h.tools.Get(name)
		if t == nil {
			missing = append(missing, name)
			continue
		}
		specs.Add(t.Spec())
		kept = append(kept, name)
	}
	return specs, kept, missing
}

// resolveModelConfig 选模型配置：modelId 非空取值表里那条，否则取全局默认。
// 两者都没有时返回 BizError（400），把「先去配一条」这句话直接交给页面。
func (h *ToolCallProbeHandler) resolveModelConfig(modelID string) (cfg.ModelConfig, error) {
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
