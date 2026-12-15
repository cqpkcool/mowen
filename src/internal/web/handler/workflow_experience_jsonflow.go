// 「把 jsonflow 交由 AI 整理」的调用层（用户 2026-11-08）。
//
// 与 refinePipelineWithLoop 那轮 agentloop 是两件事：
//   - refine 让模型**审阅/裁剪初稿步骤**（产出 steps）；
//   - 这里让模型**读最小结构化记录（只有调用序列与参数来源）**，只回答两件事：
//     ① 哪些工具参数当初是 AI 根据用户提示词生成的，换任务必须重新生成；
//     ② 哪些步骤是错误 / 冗余 / 一次性探索，该从流程里去掉。
//     然后由代码侧从同一份清洗骨架派生出录制式与智能式两条流程。
//
// ⚠ 用户 2026-11-09 两轮裁定「推理过程不要」「最终答案这些也不要，能去的都去了」：
// 喂进去的 JSON 只有 taskText + steps（seq/kind/tool/args/params.key/params.origin），
// 没有推理、最终答复、工具清单、统计、工具返回原文、标签与参数解释。删步判断只能依据
// 确切参数，不能臆测动机，也不能靠一段自由文本替模型补背景。
//
// 模型不可用 / 输出不合法一律退 RuleJSONFlowPlan，绝不因为「AI 没参与」就不生成流程；
// 病因原样上屏，界面不许把规则兜底说成「模型整理过」。
package handler

import (
	"encoding/json"
	"fmt"
	"strings"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

const flowOrganizerMarker = "【jsonflow 整理器】"

func flowOrganizerSystemPrompt() string {
	return flowOrganizerMarker + `
你在整理一份「jsonflow」——一次成功执行的**最小结构化记录**（不含模型推理过程）：
  taskText = 当初的用户任务原文（用来认出哪些参数值承载目标）；
  steps    = 线性调用流水线的格子（seq 从 0 递增）；工具格带 tool 与确切参数 args；
  params   = 工具格每枚参数的来源初判，只有 key 与 origin（ai / fixed / env）。

⚠ 除了上面这些，什么都没有：没有 thoughts / dropped，也没有最终答复、工具清单、统计、
   工具返回原文、步骤标签、轮号、模型原文、参数值与判定理由。
   不要臆测模型当时想了什么，也不要引用「被裁掉的轮次」或凭空补背景；
   只依据 taskText、args 与 params.origin 作判断；droppedReasons 写你删掉哪个 seq、为什么。

请真的分析，最后只输出一个 JSON 对象：
{
  "reason": "你判出了什么、为什么",
  "smart": [
    {"seq": 3, "params": [{"key":"command","hint":"按新任务里的站点与关键词重写这条打开命令","original":"录制值"}]}
  ],
  "dropSeqs": [1, 2],
  "droppedReasons": ["第 2 步是列目录探环境，与产出无关，去掉"]
}

判断规则：
1. **参数来源**：逐格看 args。值里含原任务关键词（搜索词、站点、目标对象、用户要填的文字）
   的那一枚参数，当初是 AI 按用户提示词生成的 ⇒ 放进 smart，并写清 hint「按新任务的什么重新生成」。
   固定语法、命令名、定位符（@eNNN / CSS 选择器）、路径、会话名、开关一律**不要**放进 smart，
   它们换任务也不变，交给模型重写反而会跑不通。
2. **删步骤**：只删错误轮、空转轮、一次性环境摸索（列目录、查版本、找命令、读临时文件）。
   ⚠ 承载用户真实动作的命令格（open / snapshot / fill / click / press）**绝不许删**，
   也不许建议把动作合并成一条直达结果页 URL 的命令。
   ⚠ 不许删 seq=0 的 input 入口、kind=model 的产出格、kind=output 的产出核对格。
3. seq 指 steps 里的 seq（从 0 开始），只引用真实存在的 seq；key 必须是那一格 args 里真实存在的键。
4. 只输出 JSON 对象本身，不要代码块围栏、不要解释文字。`
}

func flowOrganizerUserPrompt(flow *workflow.JSONFlow, bp *workflow.PipelineBlueprint) string {
	var b strings.Builder
	b.WriteString("这是那次执行的最小结构化 jsonflow（只有调用序列与参数来源）：\n")
	b.WriteString(workflow.JSONFlowSummary(flow))
	b.WriteString("\n\n这是当前线性流水线的步骤骨架（请按 seq 引用，不要重写步骤）：\n")
	if bp != nil {
		for _, s := range bp.Steps {
			b.WriteString(fmt.Sprintf("- seq=%d kind=%s", s.Seq, s.Kind))
			if s.Kind == workflow.StepKindTool {
				b.WriteString(" tool=" + s.Tool + " args=" + truncateFix(argsJSONCompact(s.Args), 400))
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("\n请按系统提示里的规则交出整理 JSON。")
	return b.String()
}

func argsJSONCompact(args map[string]string) string {
	if len(args) == 0 {
		return "{}"
	}
	b, err := json.Marshal(args)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// flowOrganizer 一轮一次性整理。chat 收成字段，单测可塞 stub，不必起真模型。
type flowOrganizer struct {
	chat experienceLoopChat
}

type flowOrganizeOutcome struct {
	Plan      *workflow.JSONFlowPlan
	Rejected  []string
	Cause     string
	ModelNote string
}

// Organize 调一次模型 → 解析 → 代码侧校验 → 出整理结论。任何一环走不通都转 Cause。
func (o *flowOrganizer) Organize(flow *workflow.JSONFlow, bp *workflow.PipelineBlueprint) *flowOrganizeOutcome {
	out := &flowOrganizeOutcome{}
	if o == nil || o.chat == nil {
		out.Cause = "整理器模型未装配"
		return out
	}
	cr := &clientmodel.ChatRequest{
		Messages: []clientmodel.ChatMessage{
			clientmodel.SystemMessage(flowOrganizerSystemPrompt()),
			clientmodel.UserMessage(flowOrganizerUserPrompt(flow, bp)),
		},
		Temperature: 0.2,
		MaxTokens:   3072,
	}
	resp, err := o.chat(cr)
	if err != nil {
		out.Cause = "jsonflow 整理模型调用失败：" + err.Error()
		return out
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		out.Cause = "jsonflow 整理模型没有返回内容"
		return out
	}
	p, err := workflow.ParseFlowPlan(resp.Content)
	if err != nil {
		out.Cause = "jsonflow 整理结果不合法：" + err.Error()
		return out
	}
	out.Rejected = workflow.ValidateFlowPlan(p, bp)
	out.Plan = p
	return out
}

// organizeJSONFlow 生成侧的唯一入口：先让模型整理，走不通就退确定性规则，
// 但无论哪条路都返回一份可用的 plan（两条流程照样生成）。
func (x *WorkflowExperienceHandler) organizeJSONFlow(workerID string, flow *workflow.JSONFlow,
	bp *workflow.PipelineBlueprint) *flowOrganizeOutcome {
	if x == nil {
		o := &flowOrganizer{}
		out := o.Organize(flow, bp)
		out.Plan = workflow.RuleJSONFlowPlan(flow, bp)
		return out
	}
	// jsonflow 整理器复用那套「模型懒回退」调用体，但不带画布取向：它只按最小记录
	// 判参数来源，画布提示词 / 轮数与这一步无关，传 nil 保持原有候选顺序。
	chat, noteFn := x.newRefineChat(workerID, nil)
	out := (&flowOrganizer{chat: chat}).Organize(flow, bp)
	if out.Plan == nil {
		out.Plan = workflow.RuleJSONFlowPlan(flow, bp)
		if out.Cause != "" {
			out.Cause += "；已按确定性规则整理（参数来源初判 + 一次性探索步骤剔除）"
		}
	}
	if noteFn != nil {
		out.ModelNote = noteFn()
	}
	return out
}
