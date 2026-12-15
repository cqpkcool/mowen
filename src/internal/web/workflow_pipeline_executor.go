// 「线性调用流水线」的两枚执行缝在 web 层的真实现。
//
// 为什么住在装配层：全局 ToolRegistry、员工工作目录、模型配置 DAO 都只在这一层拿得到；
// 领域包（workflow）只声明 PipelineExecutor 接口，单测不必起工具层与模型客户端。
//
// 与旧 runReplay 的根本差别：这里没有 GraphOverride、没有 agentloop 引擎、没有分支与回边。
// 工具步骤按固化参数直调一次工具；模型步骤把上次**实发的 request 原文**重放一次，
// 并且刻意丢掉 tools / tool_choice 声明——这一轮只许产出文本，不许再返回 tool_calls
// 把流程带回「模型决定调什么工具」的思考循环（用户 2026-11-07 裁定）。
package web

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	bg "github.com/mowen/mowen-go/src/internal/bg"
	bgsvc "github.com/mowen/mowen-go/src/internal/bg/services"
	clientimpl "github.com/mowen/mowen-go/src/internal/client/impl"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// 编译期确认：接口签名一漂移，装配处立刻编译不过，而不是回一句假成功。
var _ workflow.PipelineExecutor = (*workflowPipelineExecutor)(nil)

type workflowPipelineExecutor struct {
	tools        tsvc.ToolRegistry
	config       cfg.ConfigService
	workers      daosvc.IWorkersDao
	modelConfigs daosvc.IModelConfigDao
	// background 让 run_terminal_cmd / get_task_output 这类「经后台任务系统托管」的工具
	// 在流水线里也能跑。构造时留 nil 表示取进程级单例；单测可塞替身，不必起真子进程。
	background bgsvc.IBackgroundStore
}

// newWorkflowPipelineExecutor 构造；缺依赖不在这里报，由每一步点名是哪一格没装配。
func newWorkflowPipelineExecutor(tools tsvc.ToolRegistry, config cfg.ConfigService,
	workers daosvc.IWorkersDao, modelConfigs daosvc.IModelConfigDao) *workflowPipelineExecutor {
	return &workflowPipelineExecutor{tools: tools, config: config,
		workers: workers, modelConfigs: modelConfigs}
}

// InvokeTool 按固化参数直调一次工具。
//
// 注册表把失败压成 ToolResult.Ok=false 的一句文本（见 impl.DefaultToolRegistry.Invoke），
// 这里必须还原成 error —— 回一条 nil 就等于替这一步报「成了」，整条流水线会带着半截状态往下跑。
func (e *workflowPipelineExecutor) InvokeTool(ctx context.Context, workerID, name string,
	args map[string]string) (string, error) {
	if e == nil || e.tools == nil {
		return "", errors.New("工具注册表未装配，这一步没执行")
	}
	if e.config == nil {
		return "", errors.New("全局配置未装配，定不出员工工作目录，这一步没执行")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("这一步没有工具名（固化数据里那一格是空的）")
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("这一步 %q 没开始：%w", name, err)
	}
	o := jsonx.NewObject()
	for k, v := range args {
		o.Put(k, v)
	}
	// ⚠ 第 5 参是后台任务存储。过去这里传 nil，于是固化轨迹里凡带 run_terminal_cmd
	// 的一步，回放时必报「后台任务系统未初始化，无法执行命令」（工具本身没错，是上下文缺依赖）。
	// 会话 id 给一条稳定前缀：后台任务按会话计数上限，空串会把所有流水线轮次挤进同一组。
	bgStore := e.background
	if bgStore == nil {
		bgStore = bg.Instance()
	}
	c := tsvc.New(resolveToolExecuteWorkdir(e.config, e.workers, workerID), workerID,
		"wf-pipeline-"+workerID, nil, bgStore, func() bool { return ctx.Err() != nil })
	c.SetWorkRoot(e.config.WorkDir())
	c.SetUploadsDir(e.config.UploadsDir())
	res := e.tools.Invoke(name, o, c)
	if !res.Ok {
		out := strings.TrimSpace(res.Output)
		if out == "" {
			out = "工具回了失败，却没给出任何详情"
		}
		return res.Output, errors.New(out)
	}
	// ⚠ 终端工具的 runViaBackground 无论退出码是多少都返回 nil error，
	// 注册表只会把 Ok 置成 true。流水线里若直接放行，命令压根没跑成功也会被当成
	// 「这一格执行完了」：现场就是浏览器没打开、没搜 Java，台账却写 ok，生成前试跑
	// 也跟着假跑通。这里在流水线执行缝把退出码还原成失败，普通对话链不受影响。
	if cause := terminalOutputFailure(name, res.Output); cause != "" {
		return res.Output, errors.New(cause)
	}
	return res.Output, nil
}

// terminalExitRe 对上 run_terminal_cmd 输出头里的 (cwd=..., exit=N, 123ms)。
var terminalExitRe = regexp.MustCompile(`exit=(-?\d+)`)

// isTerminalTool 只圈「会经后台任务系统跑命令」的那几枚：别名带 func_ 前缀也算。
func isTerminalTool(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(n, "terminal") || strings.Contains(n, "shell") ||
		strings.HasSuffix(n, "_cmd")
}

// terminalOutputFailure 把被工具吞掉的失败还原成病因；空串表示这一步真的跑成了。
func terminalOutputFailure(name, out string) string {
	if !isTerminalTool(name) {
		return ""
	}
	if m := terminalExitRe.FindStringSubmatch(out); m != nil && m[1] != "0" {
		return "命令没有成功执行（exit=" + m[1] + "）：" + terminalOutputTail(out)
	}
	for _, mark := range []string{
		"[已被用户停止]", "[已被终止]", "[超时 ", "[后台任务已启动]",
	} {
		if strings.Contains(out, mark) {
			return "命令没有真正跑完（" + strings.TrimSpace(mark) + "）：" + terminalOutputTail(out)
		}
	}
	return ""
}

// terminalOutputTail 试跑失败要回灌 LLM，输出只截一段，别把上千行日志塞进提示词。
func terminalOutputTail(out string) string {
	s := strings.TrimSpace(strings.ReplaceAll(out, "\r", ""))
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	return strings.ReplaceAll(s, "\n", " ")
}

// CallModel 用固化那份实发 request 单次调模型。
//
// entryText 只替换第一条 user 消息的内容（＝流水线第 1 步聊天录入的文本）；
// 其余 messages、工具参数、温度与 token 上限一律按固化原文，绝不重新拼提示词。
// tools / tool_choice 声明整体丢掉：这一轮模型不许再返回 tool_calls。
func (e *workflowPipelineExecutor) CallModel(ctx context.Context, workerID, requestJSON,
	entryText string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("模型生成没开始：%w", err)
	}
	req, err := pipelineChatRequest(requestJSON, entryText)
	if err != nil {
		return "", err
	}
	mc, err := e.modelConfigOf(workerID)
	if err != nil {
		return "", err
	}
	cli, err := clientimpl.Create(mc)
	if err != nil {
		return "", fmt.Errorf("创建模型客户端失败：%w", err)
	}
	resp, err := cli.Chat(req)
	if err != nil {
		return "", fmt.Errorf("模型调用失败：%w", err)
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return "", errors.New("模型没有返回文本（这次不能开启新一轮工具决策，空答复算失败）")
	}
	return strings.TrimSpace(resp.Content), nil
}

// modelConfigOf 模型身份沿用工作流绑定的员工：他配了模型就用他的，没配退回全局默认。
// 与「工作目录 / 工具权限从员工身上取」同一条口径；全局默认没设时不许拿示例身份去调。
func (e *workflowPipelineExecutor) modelConfigOf(workerID string) (cfg.ModelConfig, error) {
	mc := cfg.DefaultModelConfig()
	if e != nil && e.modelConfigs != nil {
		if row, err := e.modelConfigs.GetGlobalDefault(); err == nil && row != nil {
			mc = row.ToModelConfig()
		}
	}
	if e != nil && e.workers != nil && strings.TrimSpace(workerID) != "" {
		if w, err := e.workers.FindByID(workerID); err == nil && w != nil {
			o := w.ModelConfigJSON() // 内部构造用；明文 apiKey 绝不进 HTTP 响应
			if v := o.Str("provider"); v != "" {
				mc.Provider = v
			}
			if v := o.Str("model"); v != "" {
				mc.Model = v
			}
			if v := o.Str("baseUrl"); v != "" {
				mc.BaseURL = v
			}
			if v := o.Str("apiKey"); v != "" {
				mc.APIKey = v
			}
		}
	}
	if !mc.Usable() {
		return mc, errors.New("还没设可用的模型配置（baseUrl 与 model 都要填）：" +
			"在 AI 配置里选定默认模型，或给这条工作流绑定的员工配上模型")
	}
	return mc, nil
}

// pipelineChatRequest 把 agentloop_node_runs.request_json 还原成一次可重放的请求。
//
// 只解必要的字段；tools / tool_choice / parallel_tool_calls 一律不带——带上它们，
// 模型会再返回 tool_calls，流水线就又变成了「让 worker 重新思考」。
func pipelineChatRequest(raw, entryText string) (*clientmodel.ChatRequest, error) {
	o := jsonx.ParseObject(strings.TrimSpace(raw))
	if o == nil || o.IsEmpty() {
		return nil, errors.New("这一步没有实发 request 原文（固化数据里是空的），不能凭空拼一份提示词")
	}
	req := &clientmodel.ChatRequest{
		Model:           o.Str("model"),
		Temperature:     o.Float("temperature"),
		MaxTokens:       o.Int("max_tokens"),
		Stream:          false, // 流水线只取一次完整文本，绝不走流式泵
		Thinking:        o.Has("thinking"),
		ReasoningEffort: o.Str("reasoning_effort"),
	}
	msgs := o.Arr("messages")
	for i := 0; i < msgs.Size(); i++ {
		m := msgs.Obj(i)
		cm := clientmodel.ChatMessage{
			Role:       m.Str("role"),
			Content:    pipelineContent(m.Get("content")),
			Name:       m.Str("name"),
			ToolCallID: m.Str("tool_call_id"),
			Reasoning:  m.Str("reasoning_content"),
		}
		for _, tc := range m.Arr("tool_calls").Objects() {
			cm.ToolCalls = append(cm.ToolCalls, clientmodel.ToolCallFromJSON(tc))
		}
		req.Messages = append(req.Messages, cm)
	}
	if len(req.Messages) == 0 {
		return nil, errors.New("实发 request 里一条 messages 都没有，不能凭空拼一份提示词")
	}
	if s := strings.TrimSpace(entryText); s != "" {
		replaced := false
		for i := range req.Messages {
			if req.Messages[i].Role == clientmodel.RoleUser {
				req.Messages[i].Content = s
				replaced = true
				break
			}
		}
		if !replaced {
			// 固化请求没有 user 消息时，新需求不能静默丢掉：补在末尾，
			// 且只补这一条，不改动任何原有消息。
			req.Messages = append(req.Messages, clientmodel.UserMessage(s))
		}
	}
	return req, nil
}

// pipelineContent 多模态 content 数组只把文本块取回；图片 / 文件块的 base64 数据
// 从不落库（见 chat_message.go 的 FileDataKey 纪律），这里也拿不回原件。
func pipelineContent(v any) string {
	switch c := v.(type) {
	case nil:
		return ""
	case string:
		return c
	case jsonx.Array:
		parts := make([]string, 0, len(c))
		for _, raw := range c {
			if o := jsonx.ToObject(raw); o != nil {
				if s := o.Str("text"); s != "" {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, "\n")
	case []any:
		parts := make([]string, 0, len(c))
		for _, raw := range c {
			if o := jsonx.ToObject(raw); o != nil {
				if s := o.Str("text"); s != "" {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return jsonx.ToString(v)
	}
}
