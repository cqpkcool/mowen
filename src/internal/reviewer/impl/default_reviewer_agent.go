// Package impl 评审员独立 agent 层实现（深抽：独立 agent loop）。
package impl

import (
	"regexp"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/impl"
	cmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	bgsvc "github.com/mowen/mowen-go/src/internal/bg/services"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/reviewer/model"
	"github.com/mowen/mowen-go/src/internal/reviewer/services"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

var log = common.LogOf("ReviewerAgent")

// DefaultReviewerAgent 评审员 agent：自带独立 agent loop。
//
// 与 worker 的差异：
//   - Mode 固定 ask（只读，禁止改员工产物）；
//   - 工具策略 = PolicyReadOnly 叠加本评审员 tool_config.disabled（硬约束 mask mutating）；
//   - 消息上下文来自 worker 的 session+task（ctx.SessionID/TaskID），不读其它 task；
//   - 跑次对话落独立 reviewer_messages 表，不混入 worker message。
type DefaultReviewerAgent struct {
	reviewer *model.Reviewer
	config   config.ConfigService
	tools    tsvc.ToolRegistry
	convDao  daosvc.IConversationDao
	bg       bgsvc.IBackgroundStore
}

var _ services.ReviewerAgent = (*DefaultReviewerAgent)(nil)

// Review 执行一次评审（自带独立 agent loop）。
func (a *DefaultReviewerAgent) Review(ctx *services.ReviewerContext) (*services.ReviewerResult, error) {
	mc := config.DefaultModelConfig().Merge(a.reviewer.ModelConfigJSON())
	if !mc.Usable() {
		return nil, common.ErrInternal("评审员未配置可用模型: "+a.reviewer.ID, nil)
	}
	// 解析任务链各环的产物文件清单（从 worker 的 chat_events 提取 write_file/search_replace 记录）。
	// 这是评审范围收敛的关键数据：评审员只评审「链上的回复文本 + 这些产物文件」，
	// 不再有能力（list_dir/grep 已被 PolicyReviewOnly 禁用）也无动机（prompt 显式声明范围）扫描整个工作目录。
	// 取链上并集（需求 8.8）：评审员需要打开上一轮产出的文件核对「改没改对」，但链外文件一律不可读。
	ctx.ArtifactsByTask = a.parseChainArtifacts(ctx.SessionID, chainTaskIDs(ctx))
	ctx.ArtifactFiles = unionArtifacts(ctx)

	// 工具策略：
	//   - 无产物文件（纯对话，如问候）→ PolicyNone：不给任何文件工具，纯文本评审，杜绝「遍历目录误判」；
	//   - 有产物文件 → PolicyReviewOnly（禁用 list_dir/grep）+ 本评审员 disabled 黑名单；
	//     允许 read_file，但下方 tool 循环会叠加「产物白名单」校验，只允许读 ArtifactFiles 内文件。
	var base tsvc.ToolPolicy
	if len(ctx.ArtifactFiles) == 0 {
		base = tsvc.PolicyNone
	} else {
		base = tsvc.PolicyReviewOnly
	}
	policy := base
	if denied := reviewerDisabled(a.reviewer); len(denied) > 0 {
		policy = tsvc.PolicyFilter(base, denied)
	}
	toolSpecs := a.tools.SpecsWithPolicy(policy)

	// 复用最优 buildmessage 算法（与 worker 同源）：每轮模型调用前做轻量归一化
	// （孤儿工具对修复 + 系统提示去重 + 多模态降级），避免评审员多轮工具循环里出现拆散的 tool 对触发 400。
	builder := buildmessage.Default()

	// 评审级独立超时（P1-3 修 R-6）：覆盖 mc.TimeoutMs 为 reviewer.timeoutMs（默认 120s，
	// 与 worker 的 model.timeoutMs 解耦）。底层 client.Chat 的非流式 http.Client.Timeout 即受此约束，
	// 端点挂起时按此上限放弃，回上层走「评审调用失败」红线分支（Decision=error，不回灌 worker）。
	mc.TimeoutMs = a.config.ReviewerTimeoutMs()
	client, err := impl.Create(mc)
	if err != nil {
		return nil, err
	}
	// 取消探针（P1-3 修 R-5）：接真实 ctx.Cancel（经 owner.Cancels().Cancelled 透传），
	// 替换原恒 false 的写法 → 用户在评审中点「停止」能真正中止工具调用。
	toolCtx := tsvc.New(a.workingDir(ctx), "rev-"+a.reviewer.ID, ctx.RunID, a.convDao, a.bg, ctx.Cancel)

	messages := a.buildMessages(ctx)
	// 评审员内部 agent loop 上限（P1-3 ③）：用独立的 reviewer.maxLoopRounds（默认 8），
	// 不复用 worker 的 ai.agent.maxLoopRounds（默认 300），避免模型不吐 VERDICT 时空转到 300 轮。
	maxRounds := a.config.ReviewerMaxLoopRounds()
	if maxRounds < 1 {
		maxRounds = 8
	}
	result := &services.ReviewerResult{}
	// 节点执行明细：实际解析出的模型配置 + 实际下发的工具规格 + 实际请求端点（JSON 字符串，便于落库 reviewer_runs）。
	result.ModelConfigJSON = mc.ToJSON().String()
	result.ToolSpecsJSON = toolSpecs.String()
	// 请求端点 = <baseUrl>/chat/completions（同一跑次各轮复用同一端点，client 仅创建一次）。
	result.RequestURL = mc.Endpoint()
	// token 累计（多轮 agent loop 累加 prompt/completion/total）。
	var up, uc, ut int
	seq := 0
	limit := a.config.ToolOutputLimit()
	for round := 1; round <= maxRounds; round++ {
		// 取消探针（P1-3 修 R-5）：用户点「停止」后本轮开头即中止，避免再发一次模型调用。
		// 注：client.Chat 是阻塞调用（无 context 注入），若取消发生在调用途中，则本轮仍会跑完，
		// 下一轮开头才被拦下；该轮耗时受 reviewer.timeoutMs（默认 120s）上限约束，不会无限拖长。
		if ctx.Cancel != nil && ctx.Cancel() {
			return nil, services.ErrReviewerCancelled
		}
		cr, berr := builder.BuildRequest(messages, buildmessage.Request{
			Model: buildmessage.ModelSpec{
				Model:       mc.Model,
				Temperature: mc.Temperature,
				MaxTokens:   mc.MaxTokens,
			},
			ToolSpecs: toolSpecs,
		})
		if berr != nil {
			return nil, berr
		}
		// 落库「本轮提交给大模型的数据来源」：发送前的请求体 messages（system 人设 + 任务链 + 评审 prompt + 历史轮 assistant/tool）。
		// 角色 request 在明细时间线中单独渲染为「提交数据来源」，与模型返回（assistant）/ 工具结果（tool）区分，
		// 解决「评审员节点明细看不到提交了什么数据」的问题。
		seq++
		reqMsg := &model.ReviewerMessage{
			RunID: ctx.RunID, ReviewerID: a.reviewer.ID, Role: "request",
			Content:    cr.ToJSON().Arr("messages").JSON(),
			Seq:        seq,
			CreatedAt:  time.Now().UnixMilli(),
		}
		result.Messages = append(result.Messages, reqMsg)
		if ctx.OnMessage != nil {
			ctx.OnMessage(reqMsg)
		}
		resp, err := client.Chat(cr)
		if err != nil {
			return nil, err
		}
		// 调用返回后再探一次取消（P1-3 修 R-5）：client.Chat 是阻塞调用且无 context 注入，
		// 若用户在评审员「思考」途中点了停止，本轮虽已拿到模型响应，也应丢弃并中止，
		// 否则单轮评审会无视停止信号把结论落库并继续走 gate（表现为「停止不生效」）。
		if ctx.Cancel != nil && ctx.Cancel() {
			return nil, services.ErrReviewerCancelled
		}
		up += resp.PromptTokens
		uc += resp.CompletionTokens
		ut += resp.TotalTokens
		seq++
		// 逐条即时落库（P1-2 修 R-8）：每产出一条 assistant 消息即经 OnMessage 落库 reviewer_messages，
		// 取代「整次跑完再批量落库」，评审中途崩溃/重启不丢过程。
		// ToolCalls 必须随 assistant 落库：模型请求的工具调用（name + arguments）是「调用了什么工具」维度的数据来源，
		// 早期实现只存 Content/Reasoning 把它丢掉，导致明细里工具调用永远为空。
		m := &model.ReviewerMessage{
			RunID: ctx.RunID, ReviewerID: a.reviewer.ID, Role: "assistant",
			Content: resp.Content, Reasoning: resp.Reasoning, ToolCalls: toolCallsJSON(resp.ToolCalls), Seq: seq, CreatedAt: time.Now().UnixMilli(),
		}
		result.Messages = append(result.Messages, m)
		if ctx.OnMessage != nil {
			ctx.OnMessage(m)
		}
		messages = append(messages, resp.ToAssistantMessage())
		// 评审过程不再下发给前端（用户不可见）：仅落库 reviewer_messages（上方 ctx.OnMessage），
		// 前端只显示「评审中」状态气泡。故此处不再触发任何逐轮广播。
		if resp.HasToolCalls() {
			for _, tc := range resp.ToolCalls {
				// 产物白名单：评审员即便拿到 read_file，也只允许读本 task 的产物文件（ArtifactFiles）。
				// 越界读取一律拒绝，从工具层彻底堵死「翻看无关老文件」的可能。
				if tc.Name == "read_file" && !artifactAllowed(ctx.ArtifactFiles, tc.Args().Str("target_file"), toolCtx) {
					seq++
					out := "拒绝读取：该文件不在本次 task 的产物清单内。评审范围仅限 worker 本次 task 的回复与产出文件，不得读取工作目录中其它文件。"
					mt := &model.ReviewerMessage{
						RunID: ctx.RunID, ReviewerID: a.reviewer.ID, Role: "tool",
						Content: out, Seq: seq, CreatedAt: time.Now().UnixMilli(),
					}
					result.Messages = append(result.Messages, mt)
					if ctx.OnMessage != nil {
						ctx.OnMessage(mt)
					}
					messages = append(messages, cmodel.ToolMessage(tc.ID, tc.Name, out))
					continue
				}
				r := a.tools.Invoke(tc.Name, tc.Args(), toolCtx)
				seq++
				out := clip(r.Output, limit)
				mt := &model.ReviewerMessage{
					RunID: ctx.RunID, ReviewerID: a.reviewer.ID, Role: "tool",
					Content: out, Seq: seq, CreatedAt: time.Now().UnixMilli(),
				}
				result.Messages = append(result.Messages, mt)
				if ctx.OnMessage != nil {
					ctx.OnMessage(mt)
				}
				messages = append(messages, cmodel.ToolMessage(tc.ID, tc.Name, out))
			}
			continue
		}
		// 无工具调用 → 解析决策并结束。
		verdict, findings, reason := parseReviewerVerdict(resp.Content)
		result.Content = resp.Content
		result.Decision = verdict
		result.Comments = reason
		result.Evidence = findingsToEvidence(findings)
		result.Score = scoreOf(verdict)
		result.TokenUsageJSON = jsonx.NewObject().
			Put("promptTokens", up).
			Put("completionTokens", uc).
			Put("totalTokens", ut).String()
		return result, nil
	}
	result.Content = "（评审达到最大轮数仍未产出结论）"
	result.Decision = "fail"
	result.Comments = "评审未收敛"
	return result, nil
}

// chainTaskIDs 评审内容覆盖的任务 id 列表：整条链（根任务 → 当前任务）。
// 链信息缺失时退化为「仅当前 task」，保证老数据 / 单测路径不受影响。
func chainTaskIDs(ctx *services.ReviewerContext) []string {
	if len(ctx.Chain) == 0 {
		return []string{ctx.TaskID}
	}
	ids := make([]string, 0, len(ctx.Chain))
	for _, c := range ctx.Chain {
		if c.ID != "" {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return []string{ctx.TaskID}
	}
	return ids
}

// chainActorLabel 返回某条消息的「发起者角色名」（需求 8.2）。
// 消息自身不存来源（chat_events 无 source 列），来源由**所属 task** 决定：
// 根任务的提问 =「我」；评审子任务的提问 =「评审员 XXX」。取不到时按 user 兜底为「我」。
func chainActorLabel(ctx *services.ReviewerContext, taskID string) string {
	for _, c := range ctx.Chain {
		if c.ID != taskID {
			continue
		}
		if c.Source == "reviewer" {
			name := strings.TrimSpace(c.SourceName)
			if name == "" {
				name = "评审委员会"
			}
			return "评审员 " + name
		}
		name := strings.TrimSpace(c.SourceName)
		if name == "" {
			name = "我"
		}
		return name
	}
	return "我"
}

// buildMessages 构造模型上下文：评审员人设 + 整条任务链的「提问/回答消息」+ 评审 prompt。
//
// 评审内容 = 整条任务链（需求 8.4），而非单个 task：
// 评审员必须看到「我最初要什么 → 各轮评审员提了什么 → 员工怎么改的 → 本轮交的这版」，
// 否则无从判断「上一轮提的毛病到底改没改对」。
//
// 评审范围收敛（需求文档「七、评审范围约束」）在此依然成立，只是视野从单 task 放大到链：
//   - 纳入：user（提问，带发起者角色名前缀）+ assistant（员工回复，即评审对象）；
//   - 排除：notice/error（系统展示消息，与评审无关）、tool（中间工具执行日志，非「回答」，
//     且会让上下文膨胀、诱发越界翻看；文件产物由下方 ArtifactFiles 清单以 read_file 白名单形式提供）。
func (a *DefaultReviewerAgent) buildMessages(ctx *services.ReviewerContext) []cmodel.ChatMessage {
	msgs := make([]cmodel.ChatMessage, 0)
	if a.reviewer.SystemPrompt != "" {
		msgs = append(msgs, cmodel.SystemMessage(a.reviewer.SystemPrompt))
	}
	// 一次读回整条链的消息（按 seq 升序），不读链外任何 task。
	if rows, err := a.convDao.ListChatLogByTasks(ctx.SessionID, chainTaskIDs(ctx)); err == nil {
		for _, m := range rows {
			if m.Role == "notice" || m.Role == "error" || m.Role == "tool" {
				continue
			}
			content := m.Content
			if m.Role == "user" {
				// 提问消息统一带上发起者角色名：评审员据此分清「用户原始需求」与「某位委员的反馈」。
				content = "[" + chainActorLabel(ctx, m.TaskID) + "] " + m.Content
			}
			msgs = append(msgs, cmodel.NewChatMessage(m.Role, content))
		}
	}
	msgs = append(msgs, cmodel.UserMessage(a.buildReviewPrompt(ctx)))
	return msgs
}

func (a *DefaultReviewerAgent) buildReviewPrompt(ctx *services.ReviewerContext) string {
	var b strings.Builder
	b.WriteString("你是一名评审委员，角色：")
	b.WriteString(firstNonBlank(a.reviewer.Role, "reviewer"))
	b.WriteString("。\n请对下面这名员工（AI 员工）刚完成的产物做私密评审。你只能读取与试用，绝不允许修改任何文件或执行破坏性操作。\n\n")
	// 任务链结构（需求 8.4）：让评审员清楚本次评审覆盖哪几环、每一环是谁发起的。
	// 这是判断「上一轮提的毛病改没改对」的前提——只看最新一轮会丢掉原始需求与历史修订。
	b.WriteString("【任务链 - 本次评审的完整来龙去脉】\n")
	if len(ctx.Chain) == 0 {
		b.WriteString("1. 当前 task " + ctx.TaskID + "（来源未标注）：员工本轮的回答即评审对象。\n")
	} else {
		for i, c := range ctx.Chain {
			actor := strings.TrimSpace(c.SourceName)
			if actor == "" {
				actor = "我"
			}
			if c.Source == "reviewer" {
				actor = "评审员 " + actor
			}
			tail := ""
			if c.ID == ctx.TaskID {
				tail = "  ← 本轮待验收"
			}
			b.WriteString("第 " + itoa(i+1) + " 环 task " + c.ID + "（" + actor + "）" + tail + "\n")
		}
	}
	b.WriteString("\n上方会话消息按时间顺序给出：带 [我] 的是用户原始需求，带 [评审员 XXX] 的是某位委员上一轮提的反馈，")
	b.WriteString("assistant 消息是员工的回答。最后一环的员工回答就是你现在要验收的这版。\n\n")
	// 评审范围硬约束（B 缺陷修复核心）：只评「链上的回复文本 + 下方产物清单」，
	// 严禁主动扫描/搜索/读取工作目录中的其它文件（那些文件与本次任务无关，不应纳入评审）。
	b.WriteString("【评审范围 - 严格遵守】\n")
	b.WriteString("1. 你只能对上方「任务链各环的回复文本」与下方「产物文件清单」中的内容进行评审。\n")
	b.WriteString("2. 严禁使用任何工具扫描、搜索或读取工作目录中「清单之外」的文件（无论它们是否「看起来有问题」）。\n")
	b.WriteString("3. 若下方产物清单为空，表示本次任务仅为对话回复，无文件产出——你应只依据上方会话中的回复文本评审，绝不要去翻看目录里的其它文件。\n\n")
	// 纯对话任务（无文件产物）特别容易触发「角色错位」：用户只是问候/闲聊，
	// 但评审员仍按专业审查员角色挑刺（如要求问候体现性能审查定位）。
	// 这里显式给出红线：无产物时只审回答是否得体、是否理解意图，绝不用专业审查标准去卡问候。
	if len(ctx.ArtifactFiles) == 0 {
		b.WriteString("【纯对话任务的评审原则】\n")
		b.WriteString("本次任务无文件产物，属于纯对话交互（如问候、闲聊、简单询问），用户并未要求员工产出代码/文档/页面等具体可交付物。\n")
		b.WriteString("评审时只关注：员工回答是否得体、是否理解用户意图、是否存在事实错误或安全隐患。\n")
		b.WriteString("严禁用你作为专业审查员的角色标准（如性能、架构、资源加载等）去要求一段问候或闲聊也必须体现该专业定位。\n")
		b.WriteString("除非员工回答明显冒犯、跑题或拒绝服务，否则应判 PASS。\n\n")
	}
	b.WriteString("【员工本轮回答（评审对象）】\n")
	if ctx.ExecutorSummary != "" {
		b.WriteString(ctx.ExecutorSummary)
	} else {
		b.WriteString("（见上方会话中最后一环的 assistant 回复；前面的内容仅供你判断「答得对不对、上轮毛病改没改」）\n")
	}
	b.WriteString("\n【产物文件清单（任务链各环产出的并集，评审如需细读只允许读这些）】\n")
	if len(ctx.ArtifactFiles) > 0 {
		// 按环分组输出，让评审员看得出「哪一环动了哪些文件」。
		for _, id := range chainTaskIDs(ctx) {
			files := ctx.ArtifactsByTask[id]
			if len(files) == 0 {
				continue
			}
			b.WriteString("- task " + id + "：" + strings.Join(files, "、") + "\n")
		}
	} else {
		b.WriteString("（无文件产物，纯对话 task）\n")
	}
	b.WriteString("\n【输出格式要求】严格按以下格式输出（便于机器解析），不要输出额外内容：\n")
	b.WriteString("VERDICT: PASS 或 FAIL（只有通过才写 PASS；有任何问题写 FAIL）\n")
	b.WriteString("REASON: 一句话结论（用户视角，说明是否达标）\n")
	b.WriteString("FINDINGS:\n")
	b.WriteString("- 文件:行号 具体问题（最多列 3 条；无具体位置时写 - 总体 问题描述）\n")
	return b.String()
}

// parseChainArtifacts 从 worker 整条任务链的 chat_events 中提取产物文件相对路径，按环分组返回。
//
// worker 调用 write_file 返回「已创建/已覆盖写入 <rel>，共 N 行 / M 字符。」、
// search_replace 返回「已修改 <rel>，替换 N 处。」——这些 tool 结果已随 task_id 落 chat_events。
// 正则提取 <rel> 部分（相对工作目录的路径），按 task_id 分组去重，即「每一环改动了哪些文件」。
//
// 该清单驱动两层收敛：
//   - 全链为空（纯对话 task，如问候）→ Review 走 PolicyNone，评审员无文件工具可用；
//   - 非空 → Review 走 PolicyReviewOnly + read_file 白名单，评审员只能读清单内文件（链上并集）。
func (a *DefaultReviewerAgent) parseChainArtifacts(sessionID string, taskIDs []string) map[string][]string {
	out := make(map[string][]string)
	if a.convDao == nil || sessionID == "" || len(taskIDs) == 0 {
		return out
	}
	rows, err := a.convDao.ListChatLogByTasks(sessionID, taskIDs)
	if err != nil {
		log.Warnf("评审产物清单解析失败（按任务链读 chat_events）session=%s: %v", sessionID, err)
		return out
	}
	re := artifactExtractRe
	seen := make(map[string]map[string]bool)
	for _, m := range rows {
		if m == nil || m.Role != "tool" || m.TaskID == "" {
			continue
		}
		if seen[m.TaskID] == nil {
			seen[m.TaskID] = make(map[string]bool)
		}
		for _, fm := range re.FindAllStringSubmatch(m.Content, -1) {
			rel := strings.TrimSpace(fm[1])
			if rel == "" || seen[m.TaskID][rel] {
				continue
			}
			seen[m.TaskID][rel] = true
			out[m.TaskID] = append(out[m.TaskID], rel)
		}
	}
	return out
}

// unionArtifacts 把各环产物清单合并成一份有序并集（按任务链顺序），作为 read_file 白名单。
// 同一文件在多环被改动时只出现一次（取首次出现的那一环）。
func unionArtifacts(ctx *services.ReviewerContext) []string {
	seen := make(map[string]bool)
	out := make([]string, 0)
	for _, id := range chainTaskIDs(ctx) {
		for _, f := range ctx.ArtifactsByTask[id] {
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// artifactAllowed 判断评审员请求的 read_file 目标是否在本次 task 产物白名单内。
// target 可为相对路径或绝对路径；统一按「相对工作目录的展示路径」与白名单比较，
// 同时允许白名单内文件的绝对/相对两种写法命中。
func artifactAllowed(allowed []string, target string, toolCtx *tsvc.ToolContext) bool {
	if len(allowed) == 0 {
		return false // 无产物清单：任何文件读取都不允许
	}
	t := strings.TrimSpace(target)
	if t == "" {
		return false
	}
	var rel string
	if abs, err := toolCtx.Resolve(t); err == nil {
		rel = toolCtx.Rel(abs)
	} else {
		rel = t // 解析失败也按原串比较（兜底）
	}
	rel = strings.TrimSpace(rel)
	for _, f := range allowed {
		ff := strings.TrimSpace(f)
		if rel == ff || t == ff {
			return true
		}
	}
	return false
}

func (a *DefaultReviewerAgent) workingDir(ctx *services.ReviewerContext) string {
	// 回退链（评审员不能独立设置工作目录，按 binding employee → workspace 兜底）：
	//   1. reviewer.WorkingDir（保留字段，允许极少数情况下手动覆盖）
	//   2. ctx.ExecutorWorkingDir（绑定员工 executor_worker.workingDir），经 ResolveWorkingDir 解析
	//   3. 空值 → ResolveWorkingDir 退回 config.Workspace()（与员工 agent 的 workingDirOf 对齐）
	//
	// 【关键】必须与员工 DefaultAgent.workingDirOf 走同一条 ResolveWorkingDir 链路，
	// 否则员工 WorkingDir 为空时：员工写到 <root>/workspace/ 而评审员去 <root>/ 找 → 文件找不到。
	if a.reviewer.WorkingDir != "" {
		return a.reviewer.WorkingDir
	}
	if ctx != nil && strings.TrimSpace(ctx.ExecutorWorkingDir) != "" {
		return common.ResolveWorkingDir(ctx.ExecutorWorkingDir, a.config.Workspace())
	}
	return common.ResolveWorkingDir("", a.config.Workspace())
}

// ---------------- helpers ----------------

// artifactExtractRe 从 tool 结果中提取「已创建/已覆盖写入/已修改 <rel>」的产物相对路径（高频复用，提升为包级常量）。
var artifactExtractRe = regexp.MustCompile(`(?:已创建|已覆盖写入|已修改)\s+([^，。\n]+)`)

var reviewerVerdictRe = regexp.MustCompile(`(?im)VERDICT:\s*(PASS|FAIL|REVISE)`)
var reviewerFindingRe = regexp.MustCompile(`(?m)^\s*-\s*(.+)$`)

// reviewerDisabled 从本评审员 tool_config 的 tools/skills/mcp.disabled 收集黑名单。
func reviewerDisabled(r *model.Reviewer) []string {
	denied := make([]string, 0)
	tcfg := r.ToolConfigJSON()
	for _, key := range []string{"tools", "skills", "mcp"} {
		sub := tcfg.Obj(key)
		arr := sub.Arr("disabled")
		for i := 0; i < arr.Size(); i++ {
			if n := strings.TrimSpace(arr.Str(i)); n != "" {
				denied = append(denied, n)
			}
		}
	}
	return denied
}

// parseReviewerVerdict 从 LLM 输出解析裁决（verdict/findings/reason）。无 VERDICT 行统一归 fail（保守）。
func parseReviewerVerdict(content string) (verdict string, findings []string, reason string) {
	if m := reviewerVerdictRe.FindStringSubmatch(content); m != nil {
		switch strings.ToUpper(m[1]) {
		case "PASS":
			verdict = "pass"
		case "FAIL":
			verdict = "fail"
		case "REVISE":
			verdict = "revise_request"
		default:
			verdict = "fail"
		}
	} else {
		verdict = "fail"
	}
	if idx := strings.Index(content, "FINDINGS:"); idx >= 0 {
		tail := content[idx+len("FINDINGS:"):]
		for _, line := range strings.Split(tail, "\n") {
			if fm := reviewerFindingRe.FindStringSubmatch(line); fm != nil {
				t := strings.TrimSpace(fm[1])
				if t != "" {
					findings = append(findings, t)
				}
			}
		}
	}
	if idx := strings.Index(content, "REASON:"); idx >= 0 {
		tail := content[idx+len("REASON:"):]
		if nl := strings.Index(tail, "\n"); nl >= 0 {
			tail = tail[:nl]
		}
		reason = strings.TrimSpace(tail)
	}
	// P0-4c（R-13）：放开 FINDINGS 硬截断——原 findings[:3] 会让员工最多收到 3 条意见，
	// 评审员列了更多问题时其余须翻面板。放宽到 maxReviewerFindings（默认 5，硬上限 hardFindingsCap=10 兜底）。
	if len(findings) > maxReviewerFindings {
		cap := maxReviewerFindings
		if cap > hardFindingsCap {
			cap = hardFindingsCap
		}
		findings = findings[:cap]
	}
	return verdict, findings, reason
}

// maxReviewerFindings 回灌给员工的评审意见条数上限（默认 5，取代原 3）。
const maxReviewerFindings = 5

// hardFindingsCap 意见条数硬上限，避免一次甩出十几条把聊天区淹没（仅兜底，正常 ≤ maxReviewerFindings）。
const hardFindingsCap = 10

// findingsToEvidence 把 findings 行转成 JSON 数组（每条 {file,line,issue}）。
func findingsToEvidence(findings []string) jsonx.Array {
	arr := jsonx.NewArray()
	for _, f := range findings {
		obj := jsonx.NewObject()
		file, line, issue := splitFinding(f)
		obj.Put("file", file)
		obj.Put("line", line)
		obj.Put("issue", issue)
		arr.Add(obj)
	}
	return arr
}

// finding 解析正则：提到包级编译。
// 早期实现在 splitFinding 内每次调用都 MustCompile 两个正则，
// 而该函数按 finding 逐条调用（每条评审 × 每个评审员），是纯浪费。
var (
	findingFileLineRe = regexp.MustCompile(`^(.+?):(\d+)(?::\s*|\s+)(.*)$`)
	findingFileOnlyRe = regexp.MustCompile(`^(.+?)\s+(.*)$`)
)

func splitFinding(f string) (file, line, issue string) {
	f = strings.TrimSpace(f)
	if m := findingFileLineRe.FindStringSubmatch(f); m != nil {
		return m[1], m[2], m[3]
	}
	if m := findingFileOnlyRe.FindStringSubmatch(f); m != nil {
		return m[1], "", m[2]
	}
	return "", "", f
}

func scoreOf(verdict string) int {
	switch verdict {
	case "pass":
		return 100
	case "revise_request":
		return 60
	default:
		return 0
	}
}

// clip 按**字符**截断。
//
// 【缺陷修复】早期实现用 s[:n] 按字节截断，中文/emoji 会被切成非法 UTF-8，
// 落库后前端解析异常（同项目 agent/impl 的 clip 已按 rune 正确处理，此处对齐）。
func clip(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// toolCallsJSON 把模型请求的工具调用序列化为 JSON 数组字符串（落库 reviewer_messages.tool_calls，
// 供明细「调用了什么工具」维度展示 name + arguments）。无调用时返回 "[]"。
func toolCallsJSON(tcs []cmodel.ToolCall) string {
	arr := jsonx.NewArray()
	for _, tc := range tcs {
		arr.Add(tc.ToJSON())
	}
	return arr.String()
}

// itoa 整数转十进制字符串（评审 prompt 里标注任务链序号用）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func firstNonBlank(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
