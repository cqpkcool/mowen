// 「智能流程」每个智能步骤的运行时参数生成（用户 2026-11-08 裁定：每格各调一次模型）。
//
// 与 CallModel 那条「重放实发 request」的缝是两回事：这里**不重放任何历史请求**，
// 而是拿本轮用户的新提示词、这一步的工具名、录制下来的参数样例与前一步真实结果，
// 让模型只回答「这一格该填什么值」。步骤序列、调哪个工具、最后的产出模型格全部不变，
// 所以智能流程仍然不进 agentloop 的思考循环。
//
// 参数集合恒定是硬约束：模型只许改声明为 Smart 的那几枚键，缺的用录制值补齐，
// 多出来的键一律丢弃。否则模型顺手加个 --headed 或删掉 path，动作就跟着漂了。
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	clientimpl "github.com/mowen/mowen-go/src/internal/client/impl"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

var _ workflow.PipelineStepPlanner = (*workflowPipelineExecutor)(nil)

const stepPlannerMarker = "【智能流程参数生成】"

func stepPlannerSystemPrompt() string {
	return stepPlannerMarker + `
你只负责给「录制好的流程」里的某一个步骤，按本轮用户的新任务重新生成几枚参数值。

严格规则：
1. 只输出一个 JSON 对象，键＝要求你生成的参数名，值＝字符串。不要代码块、不要解释。
2. 只许生成被点名的那几枚参数。录制参数里的其它键（路径、会话、定位符、命令语法骨架）
   一律不要动，也不要出现在你的输出里。
3. 值要贴合本轮用户的新任务：任务里的关键词、站点、目标对象变了，你就跟着变；
   但命令结构、参数格式、引号、定位写法要照着「录制值」保持，否则这一步执行不了。
4. 若新任务没提到某个参数该是什么，就照抄录制值。
5. 值必须是字符串（哪怕看起来像数字/布尔），不要嵌套对象或数组。`
}

func stepPlannerUserPrompt(taskText, tool string, args map[string]string,
	smart []workflow.PipelineSmartParam, prevOutput string) string {
	var b strings.Builder
	b.WriteString("本轮用户的新任务：\n" + strings.TrimSpace(taskText) + "\n\n")
	b.WriteString("这一步要调用的工具：" + tool + "\n")
	b.WriteString("录制当时的完整参数：\n" + jsonxArgs(args) + "\n\n")
	b.WriteString("需要你按新任务重新生成的参数（只许改这些）：\n")
	for i, s := range smart {
		b.WriteString(fmt.Sprintf("%d. key=%q hint=%s\n   录制值：%s\n",
			i+1, s.Key, strings.TrimSpace(s.Hint), truncateForPlan(s.Original, 400)))
	}
	if s := strings.TrimSpace(prevOutput); s != "" {
		b.WriteString("\n前一步真实返回（截短，供你判断上下文）：\n" + truncateForPlan(s, 500) + "\n")
	}
	b.WriteString("\n只输出 JSON 对象，例如 {\"command\":\"...\"}。")
	return b.String()
}

func jsonxArgs(args map[string]string) string {
	if len(args) == 0 {
		return "{}"
	}
	b, err := json.Marshal(args)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func truncateForPlan(s string, n int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\r", "")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// PlanStepParams 单个智能步骤调用一次模型，返回合并后的完整参数集 + 降级说明。
//
// 软失败（模型连不上 / 输出不合法）按录制参数继续执行，但把病因放进 note 带回运行摘要：
// 用户要的是「流程能产出结果」，不能因为一台本地代理没起来就让整条流程断在半路；
// 同时绝不静默——摘要里会明写「智能参数降级」，不把录制值冒充成按新任务生成的值。
// 硬错误（ctx 取消、没配模型）才返回 error 中断，避免带着半截状态往下跑。
func (e *workflowPipelineExecutor) PlanStepParams(ctx context.Context, workerID, taskText, tool string,
	args map[string]string, smart []workflow.PipelineSmartParam, prevOutput string) (map[string]string, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", fmt.Errorf("参数生成没开始：%w", err)
	}
	if len(smart) == 0 {
		return args, "", nil
	}
	mc, err := e.modelConfigOf(workerID)
	if err != nil {
		return nil, "", err // 没配模型是配置问题，明确报错比每次静默降级好排查
	}
	soft := func(cause string) (map[string]string, string, error) {
		return args, "第 1 步起按录制参数执行（" + cause + "）", nil
	}
	cli, err := clientimpl.Create(mc)
	if err != nil {
		return soft("创建模型客户端失败：" + err.Error())
	}
	cr := &clientmodel.ChatRequest{
		Model: mc.Model,
		Messages: []clientmodel.ChatMessage{
			clientmodel.SystemMessage(stepPlannerSystemPrompt()),
			clientmodel.UserMessage(stepPlannerUserPrompt(taskText, tool, args, smart, prevOutput)),
		},
		Temperature: 0.2,
		MaxTokens:   1024,
		Stream:      false,
	}
	resp, err := cli.Chat(cr)
	if err != nil {
		return soft("模型调用失败：" + err.Error())
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return soft("模型没有返回参数 JSON")
	}
	generated, err := parseGeneratedParams(resp.Content)
	if err != nil {
		return soft(err.Error())
	}
	return mergeGeneratedParams(args, smart, generated), "", nil
}

// parseGeneratedParams 剥掉围栏，只接受「对象里值能转字符串」的宽松形状。
func parseGeneratedParams(raw string) (map[string]string, error) {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "```"); i >= 0 {
		s = s[i+3:]
		if j := strings.Index(s, "```"); j >= 0 {
			s = s[:j]
		}
		if nl := strings.IndexByte(s, '\n'); nl >= 0 && !strings.HasPrefix(strings.TrimSpace(s), "{") {
			s = s[nl+1:]
		}
	}
	s = strings.TrimSpace(s)
	i, j := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}')
	if i < 0 || j <= i {
		return nil, fmt.Errorf("模型返回值不是 JSON 对象：%s", truncateForPlan(s, 160))
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s[i:j+1]), &m); err != nil {
		return nil, fmt.Errorf("模型返回的参数 JSON 解析失败：%w", err)
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		switch x := v.(type) {
		case string:
			out[k] = x
		case nil:
			out[k] = ""
		default:
			b, err := json.Marshal(x)
			if err != nil {
				continue
			}
			out[k] = string(b)
		}
	}
	return out, nil
}

// mergeGeneratedParams 参数集合恒定：只覆盖声明为 Smart 的键，且只接受非空新值；
// 模型漏掉的键照用录制值，多出来的键一律丢弃。
func mergeGeneratedParams(args map[string]string, smart []workflow.PipelineSmartParam,
	generated map[string]string) map[string]string {
	out := make(map[string]string, len(args))
	for k, v := range args {
		out[k] = v
	}
	for _, s := range smart {
		v, ok := generated[s.Key]
		if !ok || strings.TrimSpace(v) == "" {
			continue // 用录制值兜底
		}
		out[s.Key] = v
	}
	return out
}
