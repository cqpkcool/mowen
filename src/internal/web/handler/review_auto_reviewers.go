package handler

import (
	"strings"
	"time"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	revmodel "github.com/mowen/mowen-go/src/internal/reviewer/model"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// ------------------------------------------------------------ 评审员：批量操作

// clearReviewers 清空本员工的全部评审员（删除 reviewers 行，评审员不再跨员工共享）。
//
// 【无工作室化】评审员直接归属员工（reviewers.worker_id），不存在「同时归属多个工作室」的情况，
// 因此这里直接删除本体，而不是旧版的「仅解绑归属」。历史跑次 / 决策记录保留（仍可审计）。
func (h *ReviewHandler) clearReviewers(c *services.Ctx) error {
	workerID := c.Param("workerId")
	if workerID == "" {
		panic(common.ErrBadRequest("workerId 必填"))
	}
	n, err := h.reviewers.DeleteByWorker(workerID)
	if err != nil {
		rethrow(err, "清空评审员失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewers, WorkerID: workerID})
	c.Ok(jsonx.NewObject().Put("deleted", n).Put("workerId", workerID))
	return nil
}

// autoGenerateReviewers 调下游 LLM（function calling，工具名=propose_reviewers）按员工人设
// 推荐 3 个互补评审员，并直接创建为该员工名下的评审员（需求 11.4：可自动生成评审员）。
//
// LLM 模型来源：员工的 modelConfig（未配回退全局默认）—— 让员工自己推荐评审自己的委员，
// 语义最连贯。推荐 3 个（互补视角最常见的最小集）；上限 5 个由 prompt 强约束。
// 生成前先清空该员工名下已有评审员（避免重复/冲突）；失败容错：任一提案不合法 / 创建失败不阻塞其他提案。
func (h *ReviewHandler) autoGenerateReviewers(c *services.Ctx) error {
	workerID := c.Param("workerId")
	if workerID == "" {
		panic(common.ErrBadRequest("workerId 必填"))
	}
	if h.owner == nil || h.owner.workers == nil {
		panic(common.ErrInternal("worker 数据层未就绪", nil))
	}
	worker, err := h.owner.workers.FindByID(workerID)
	if err != nil {
		rethrow(err, "查询员工失败")
	}
	if worker == nil {
		panic(common.ErrNotFound("员工不存在: " + workerID))
	}

	// 1) 模型配置：worker 优先，未配回退全局默认
	mc, mcErr := resolveWorkerModelConfig(worker, h.owner)
	if mcErr != nil {
		rethrow(mcErr, "解析执行员工模型配置失败")
	}
	cli, cliErr := modelClientFactory(mc)
	if cliErr != nil {
		// 错误信息必带「执行员工=名字/ID + provider」—— 避免用户配错 worker（配到另一个
		// 没绑定的 worker 上）时，toast 只说"模型未配置"，用户再点编辑执行员工又配错目标。
		// modelClientFactory 返的 err 多半已是 BizError（带 code=MODEL_NOT_CONFIGURED），
		// 用 WrapBizError 显式覆盖 message 但保留 code，让前端 toast 看到完整上下文。
		prefix := "初始化模型客户端失败（执行员工=" + worker.Name + "/" + worker.ID +
			"，provider=" + mc.Provider + "）："
		panic(common.WrapBizError("MODEL_NOT_CONFIGURED", prefix+cliErr.Error(), cliErr))
	}

	// 2) 自动生成前先清空本员工名下已有评审员，避免旧评审员与新推荐重复/冲突。
	// 历史跑次 / 决策保留（仅删 reviewers 行），与「清空」按钮语义一致。
	clearedCount, _ := h.reviewers.DeleteByWorker(workerID)

	// 已清空，existing 为空；保留空集合供 prompt / 去重用。
	existing := []*revmodel.Reviewer{}
	existingNames := make(map[string]bool)

	// 3) 调 LLM（真 function calling）。此时工作室无归属，直接从空集开始推荐。
	// 复用最优 buildmessage 算法（与 worker / 评审员 agent 同源）统一装配请求体：
	// 归一化 + ToolChoice 透传，避免手工拼装与主线算法不一致。
	cr, berr := buildmessage.Default().BuildRequest(
		[]clientmodel.ChatMessage{
			clientmodel.SystemMessage(autoReviewerSystemPrompt()),
			clientmodel.UserMessage(autoReviewerUserPrompt(worker, existing)),
		},
		buildmessage.Request{
			Model:      buildmessage.ModelSpec{Model: mc.Model, MaxTokens: 8192},
			ToolSpecs:  autoReviewerToolSchema(),
			ToolChoice: "required",
		},
	)
	if berr != nil {
		rethrow(berr, "构造评审员推荐请求失败")
	}
	resp, chatErr := cli.Chat(cr)
	if chatErr != nil {
		rethrow(chatErr, "调用 LLM 失败")
	}
	if !resp.HasToolCalls() {
		c.Fail(500, common.CodeInternal,
			"LLM 未通过 function calling 返回任何提案（finish_reason="+resp.FinishReason+
				"，content 前 100 字："+truncateRunes(resp.Content, 100)+"）")
		return nil
	}

	// 4) 收集 + 验证 + 创建（任一失败不阻塞其他）
	created := jsonx.NewArray()
	failed := jsonx.NewArray()
	orderNo := 0

	// 强制 tool_choice=required + 单工具 schema 下，模型应返回一次 propose_reviewers 调用。
	proposals := extractReviewerProposals(resp, failed)
	if proposals == nil && failed.Size() == 0 {
		c.Fail(500, common.CodeInternal,
			"LLM 未通过 function calling 返回合法的 reviewers 数组（finish_reason="+resp.FinishReason+
				"，content 前 100 字："+truncateRunes(resp.Content, 100)+"）")
		return nil
	}

	for _, prop := range proposals {
		if propErr := validateReviewerProposal(prop); propErr != nil {
			failed.Add(jsonx.NewObject().Put("name", prop.Name).Put("reason", propErr.Error()))
			continue
		}
		finalName, nameErr := ensureUniqueReviewerName(prop.Name, existingNames)
		if nameErr != nil {
			failed.Add(jsonx.NewObject().Put("name", prop.Name).Put("reason", nameErr.Error()))
			continue
		}
		orderNo++
		now := time.Now().UnixMilli()
		rv := &revmodel.Reviewer{
			WorkerID: workerID,
			Name:     finalName,
			Role:     prop.Role,
			OrderNo:  orderNo, // 串行顺序：按提案顺序 1..N
			// 最大评审次数：默认 3（需求 11.2），自动生成的评审员一律用默认值。
			MaxRevisions: revmodel.DefaultMaxRevisions,
			SystemPrompt: prop.SystemPrompt,
			// 直接复制绑定 worker 的 modelConfig：避免再依赖空的「全局默认」导致评审员
			// 跑起来「未配置可用模型」报错。worker 没配时复制 "{}"，与手工评审员留空语义一致。
			ModelConfig:  copyOrEmpty(worker.ModelConfig),
			ToolConfig:   "{}",
			WorkingDir:   worker.WorkingDir, // 直接继承执行员工目录
			Enabled:      true,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		createdRv, crErr := h.reviewers.Create(rv)
		if crErr != nil {
			failed.Add(jsonx.NewObject().Put("name", finalName).Put("reason", "创建失败: "+crErr.Error()))
			orderNo--
			continue
		}
		existingNames[finalName] = true
		created.Add(jsonx.NewObject().
			Put("id", createdRv.ID).
			Put("name", finalName).
			Put("role", prop.Role).
			Put("orderNo", orderNo).
			Put("maxRevisions", createdRv.EffectiveMaxRevisions()))
	}

	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewers, WorkerID: workerID})
	c.Ok(jsonx.NewObject().
		Put("created", created).
		Put("failed", failed).
		Put("cleared", clearedCount).
		Put("modelProvider", mc.Provider).
		Put("modelName", mc.Model).
		Put("workerId", worker.ID).
		Put("workerName", worker.Name))
	return nil
}

// ------------------------------------------------------------ helpers

// resolveWorkerModelConfig 解析 worker 自己的 modelConfig JSON；空 / 解析失败回退全局默认。
func resolveWorkerModelConfig(worker *daosvc.Worker, owner *WorkerHandler) (config.ModelConfig, error) {
	mc := config.DefaultModelConfig()
	if s := strings.TrimSpace(worker.ModelConfig); s != "" && s != "{}" {
		if obj := jsonx.ParseObject(s); obj != nil {
			if v := obj.Str("provider"); v != "" {
				mc.Provider = v
			}
			if v := obj.Str("model"); v != "" {
				mc.Model = v
			}
			if v := obj.Str("baseUrl"); v != "" {
				mc.BaseURL = v
			}
			if v := obj.Str("apiKey"); v != "" {
				mc.APIKey = v
			}
		}
	}
	// 回退：worker 没配 / 配了但 provider/model 为空 → 用 owner 的全局默认
	if owner != nil && (mc.Provider == "" || mc.Model == "") {
		// owner 暂未暴露全局默认 modelConfig 解析；保守做法：继续走 client.Create，
		// 让它在 baseUrl/model 缺失时返回 MODEL_NOT_CONFIGURED（对齐 CreateWithKind 行为）。
	}
	return mc, nil
}

// autoReviewerSystemPrompt 顾问角色：基于执行员工人设推荐 3 个互补评审员。
//
// 输出格式由「propose_reviewer」工具严格约束；不允许输出纯文本/JSON——必须经由工具调用。
// 该约束同时把"提案结构化"和"反幻觉"合二为一：模型想表达什么，都得通过 function calling 写下来。
func autoReviewerSystemPrompt() string {
	return "你是「模拟人评审委员会」设计顾问，擅长为单一执行员工（AI 员工）配置一组互补的评审员。\n" +
		"\n" +
		"## 任务\n" +
		"我会给你：\n" +
		"· 该执行员工的名称、角色、系统提示词、当前模式。\n" +
		"· 已有的评审员名单（避免重复或同质）。\n" +
		"\n" +
		"请按其人设推荐 **3 个** 互补的评审员（最多 5 个；不要更少——单一视角的评审没有价值）。\n" +
		"每个评审员必须围绕执行员工**不容易自审**的角度设计：\n" +
		"  - 不能与执行员工的核心职责重叠（例如：员工是「后端开发」，就别再配「写代码审查员」，要配他**自审盲区**的方向：可维护性 / 性能 / 安全性 / 边界与错误处理 / 接口契约 等）。\n" +
		"  - 三个角度之间应**互相独立**（不重复），且**覆盖广**（视角尽量不重叠）。\n" +
		"  - 角色定位要具体（不是「代码质量」这种空话），比如「API 接口契约与边界条件审查」「性能与资源泄漏审查」「可读性与命名一致性审查」。\n" +
		"\n" +
		"## 输出方式（硬性）\n" +
		"**严格按以下规则**：必须**调用一次 `propose_reviewers` 工具**，参数 `reviewers` 是一个 JSON 数组，包含 3 个互补评审员（最多 5 个），每个元素必须有 `name`、`role`、`systemPrompt` 三个字段。\n" +
		"不允许用自然语言描述、不允许用 markdown / JSON 块——你的回复**只能**是一次 propose_reviewers 工具调用。\n" +
		"调用完成后**不要**输出任何结尾说明、总结、寒暄。\n" +
		"\n" +
		"## systemPrompt 写法\n" +
		"每个评审员的 systemPrompt 要包含：\n" +
		"  1. **评审视角**（1 句话）：本评审员从什么角度看执行员工的产出。\n" +
		"  2. **关注点**（3-5 条 bullet）：具体要查的维度。\n" +
		"  3. **判定标准**：什么算 PASS，什么算 FAIL（明确给出，避免「还行」/「可能」这种含糊词）。\n" +
		"  4. **只读边界**：你只能读取与试用，绝不允许修改任何文件或执行破坏性操作。\n" +
		"\n" +
		"长度 ≥ 80 字。**不要写「检查代码质量」「关注最佳实践」这种套话**——具体到维度与边界。\n"
}

// autoReviewerUserPrompt 把员工信息 + 已有评审员拼成 user message。
func autoReviewerUserPrompt(worker *daosvc.Worker, existing []*revmodel.Reviewer) string {
	var b strings.Builder
	b.WriteString("## 执行员工信息\n")
	b.WriteString("- 名称：")
	b.WriteString(worker.Name)
	b.WriteString("\n- 角色：")
	if worker.Role == "" {
		b.WriteString("（未填）")
	} else {
		b.WriteString(worker.Role)
	}
	b.WriteString("\n- 模式：")
	if worker.Mode == "" {
		b.WriteString("assistant")
	} else {
		b.WriteString(worker.Mode)
	}
	b.WriteString("\n- 系统提示词：\n```\n")
	if strings.TrimSpace(worker.SystemPrompt) == "" {
		b.WriteString("（空）")
	} else {
		b.WriteString(worker.SystemPrompt)
	}
	b.WriteString("\n```\n\n## 已有评审员（避免重名/同质）\n")
	if len(existing) == 0 {
		b.WriteString("（暂无）\n")
	} else {
		for _, r := range existing {
			b.WriteString("- ")
			b.WriteString(r.Name)
			if r.Role != "" {
				b.WriteString("（")
				b.WriteString(r.Role)
				b.WriteString("）")
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("\n## 请按 system prompt 规则推荐 3 个互补评审员（用 propose_reviewers 工具调用，参数 reviewers 为数组）。\n")
	return b.String()
}

// autoReviewerToolSchema 返回 OpenAI 兼容的 function schema：一次性提交 3-5 个评审员。
//
// 由数组一次性返回所有提案，避免模型因「多次调用」理解偏差或 token 截断导致只返回 1-2 个。
// 后端（parseReviewerProposals + validateReviewerProposal）做真实校验与兜底。
func autoReviewerToolSchema() jsonx.Array {
	arr := jsonx.NewArray()
	tool := jsonx.NewObject()
	tool.Put("type", "function")
	fn := jsonx.NewObject()
	fn.Put("name", "propose_reviewers")
	fn.Put("description", "提交 3-5 个互补评审员提案。参数 reviewers 是一个数组，每个元素含 name/role/systemPrompt。")
	params := jsonx.NewObject()
	params.Put("type", "object")
	props := jsonx.NewObject()

	reviewers := jsonx.NewObject()
	reviewers.Put("type", "array")
	reviewers.Put("minItems", 3)
	reviewers.Put("maxItems", 5)

	item := jsonx.NewObject()
	item.Put("type", "object")
	itemProps := jsonx.NewObject()
	itemProps.Put("name", jsonx.NewObject().Put("type", "string").Put("description", "评审员英文短名，工作室内唯一；建议 snake_case（如 api_contract_reviewer）"))
	itemProps.Put("role", jsonx.NewObject().Put("type", "string").Put("description", "一句话中文角色定位（具体到视角，不是套话）"))
	itemProps.Put("systemPrompt", jsonx.NewObject().Put("type", "string").Put("description", "评审员系统提示词：含评审视角、关注点、判定标准、只读边界，长度 ≥ 80 字"))
	item.Put("properties", itemProps)
	item.Put("required", jsonx.StrArray([]string{"name", "role", "systemPrompt"}))
	item.Put("additionalProperties", false)

	reviewers.Put("items", item)
	props.Put("reviewers", reviewers)
	params.Put("properties", props)
	params.Put("required", jsonx.StrArray([]string{"reviewers"}))
	params.Put("additionalProperties", false)
	fn.Put("parameters", params)
	tool.Put("function", fn)
	arr.Add(tool)
	return arr
}

// reviewProposal 工具调用参数（解析后的扁平结构）。
type reviewProposal struct {
	Name         string
	Role         string
	SystemPrompt string
}

func parseReviewerProposal(o jsonx.Object) *reviewProposal {
	if o == nil {
		return nil
	}
	name := strings.TrimSpace(o.Str("name"))
	role := strings.TrimSpace(o.Str("role"))
	sp := strings.TrimSpace(o.Str("systemPrompt"))
	if name == "" || role == "" || sp == "" {
		return nil
	}
	return &reviewProposal{Name: name, Role: role, SystemPrompt: sp}
}

// parseReviewerProposals 解析 propose_reviewers 工具调用参数中的 reviewers 数组。
func parseReviewerProposals(o jsonx.Object) []*reviewProposal {
	if o == nil {
		return nil
	}
	arr := o.Arr("reviewers")
	if arr == nil {
		return nil
	}
	var out []*reviewProposal
	for _, item := range arr.Objects() {
		if p := parseReviewerProposal(item); p != nil {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// extractReviewerProposals 从响应中提取 propose_reviewers 调用的 reviewers 数组。
// 错误项追加到 failed；返回 nil 表示未找到合法提案（此时调用方应检查 failed 长度）。
func extractReviewerProposals(resp *clientmodel.ChatResponse, failed jsonx.Array) []*reviewProposal {
	for _, tc := range resp.ToolCalls {
		if !strings.EqualFold(tc.TypeOr("function"), "function") {
			failed.Add(jsonx.NewObject().Put("name", "?").Put("reason", "非 function 类型工具调用"))
			continue
		}
		if tc.Name != "propose_reviewers" {
			failed.Add(jsonx.NewObject().Put("name", "?").Put("reason", "工具名不匹配: "+tc.Name))
			continue
		}
		if !tc.ArgsValid() {
			failed.Add(jsonx.NewObject().Put("name", "?").Put("reason", "参数 JSON 不合法（可能撞 max_tokens 被截断）"))
			continue
		}
		if proposals := parseReviewerProposals(tc.Args()); len(proposals) > 0 {
			return proposals
		}
	}
	return nil
}

// validateReviewerProposal 业务校验：name 格式、systemPrompt 长度。
func validateReviewerProposal(p *reviewProposal) error {
	if !validReviewerName(p.Name) {
		return common.ErrBadRequest("name 格式不合法（需 ^[a-z][a-z0-9_]{1,32}$，全小写蛇形）")
	}
	if n := len([]rune(p.SystemPrompt)); n < 30 {
		return common.ErrBadRequest("systemPrompt 过短（< 30 字符）")
	}
	return nil
}

// validReviewerName 评审员 name 格式：英文小写蛇形，2-33 字符。
func validReviewerName(s string) bool {
	if len(s) < 2 || len(s) > 33 {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9' && i > 0:
		case r == '_' && i > 0:
		default:
			return false
		}
	}
	return true
}

// ensureUniqueReviewerName 若与 existing 冲突则加 _2、_3……直到不冲突。
func ensureUniqueReviewerName(name string, existing map[string]bool) (string, error) {
	if !existing[name] {
		return name, nil
	}
	for i := 2; i < 1000; i++ {
		candidate := name + "_" + itoaSmall(i)
		if !existing[candidate] {
			return candidate, nil
		}
	}
	return "", common.ErrInternal("重名消解超过上限", nil)
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// itoaSmall 小整数 → 字符串（避免与包内 util.go 的 itoa 同名）。
func itoaSmall(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// copyOrEmpty 复制 worker.ModelConfig：空串时返回 "{}"，避免存 NULL 触发下游解析错。
// 不会 trim 真实内容（用户填的 "  abc  " 可能是 worker 端另一种表达）。
func copyOrEmpty(s string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return "{}"
	}
	return s
}
