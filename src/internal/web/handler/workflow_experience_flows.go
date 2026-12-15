// 「一次提炼 → 两条独立工作流」的编排（用户 2026-11-08 裁定）。
//
// 顺序很关键：jsonflow 必须基于**试跑通过之后**的那份骨架来造。verifyAndHeal 会在
// 试跑失败时就地归一/裁剪 bp.Steps，若先造 jsonflow，整理结论里的 seq 会和最终落库的
// 步骤对不上，AI 标错参数、删错步骤。两条流程都从同一份已验证骨架派生：
//   - 录制式（主流程）：完整序列、参数一字不改，走原有验证链与回包字段；
//   - 智能式（第二条）：去掉 AI 判定的冗余格，目标参数标成运行时由 AI 生成。
//
// 智能式**不二次试跑**：它的参数本就要在运行时按新提示词生成，生成期再跑一遍只会
// 重复触发浏览器/终端副作用（用户刚反馈过「重复开新标签」），且验证不了运行时的新输入。
// 录制式那次试跑已经证明这条调用序列在当前环境能跑通，两条共用这份证据。
package handler

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// flowPair 一次整理出来的两条流程与过程证据。
type flowPair struct {
	Flow     *workflow.JSONFlow
	Plan     *workflow.JSONFlowPlan
	Recorded *workflow.PipelineBlueprint
	Smart    *workflow.PipelineBlueprint
	// 界面要如实报的账：整理是谁做的、拒绝了什么、为什么回退。
	OrganizeBy    string
	OrganizeCause string
	ModelNote     string
	Rejected      []string
	Reason        string
	// DroppedCount 是整理结论里删掉的「步骤」数，不是 jsonflow 的裁剪轮次（那份记录已移除）。
	DroppedCount int
	SmartParams   int
	SmartSteps    int
}

// trajectoryOf 收集到的运行期读数 → jsonflow / 流水线共用的输入。
// 与 pipelineOf 同源，避免两条链各拼一份 rounds 造成顺序分叉。
// ⚠ BuildJSONFlow 现在只读这里面的 TaskText；其余轨迹读数只服务于流水线骨架，
// 不会渗进 jsonflow / config.jsonFlow / AI 整理提示词（用户 2026-11-09）。
func trajectoryOf(ev *experienceEvidence) workflow.TrajectoryInput {
	if ev == nil {
		return workflow.TrajectoryInput{}
	}
	rounds := make([]workflow.PipelineRound, 0, len(ev.RoundRows))
	for _, t := range ev.RoundRows {
		if t == nil {
			continue
		}
		rounds = append(rounds, workflow.PipelineRound{
			Round: t.Round, LoopDetected: t.LoopDetected, ReturnedContent: t.ReturnedContent,
		})
	}
	return workflow.TrajectoryInput{
		TaskText: ev.TaskText, FinalAnswer: ev.FinalAnswer, SourceRunID: ev.SourceRunID,
		NodeRuns: ev.NodeRunRows, Rounds: rounds, ToolEvents: ev.ToolEvents,
	}
}

// buildFlowPair 造 jsonflow → 交 AI 整理 → 派生两条流程。
// 整理这一段任何一环走不通都退规则初判，**绝不阻断生成**：两条流程照样落地，
// 但病因原样带回界面，不把规则兜底说成「AI 整理过」。
func (x *WorkflowExperienceHandler) buildFlowPair(ev *experienceEvidence,
	bp *workflow.PipelineBlueprint, workerID string) *flowPair {
	traj := trajectoryOf(ev)
	flow := workflow.BuildJSONFlow(traj, bp)
	org := x.organizeJSONFlow(workerID, flow, bp)
	pair := &flowPair{Flow: flow, Plan: org.Plan, Rejected: org.Rejected,
		OrganizeCause: org.Cause, ModelNote: org.ModelNote}
	if org.Plan != nil {
		pair.OrganizeBy = org.Plan.GeneratedBy
		pair.Reason = org.Plan.Reason
		pair.DroppedCount = len(org.Plan.DropSeqs)
	}
	recorded, smart, err := workflow.ApplyFlowPlan(bp, org.Plan)
	if err != nil {
		// 连智能流程都派生不出来（例如 AI 想把流程删到只剩 1 格）：退回录制式骨架，
		// 智能流程用「不删步骤、只标参数」的保守版，保证两条都可用。
		recorded, smart = conservativeFlowPair(bp, org.Plan)
	}
	pair.Recorded, pair.Smart = recorded, smart
	if smart != nil {
		for _, s := range smart.Steps {
			if len(s.Smart) > 0 {
				pair.SmartSteps++
				pair.SmartParams += len(s.Smart)
			}
		}
	}
	return pair
}

// conservativeFlowPair 兜底：只保留参数标注，不删任何步骤。
func conservativeFlowPair(bp *workflow.PipelineBlueprint,
	plan *workflow.JSONFlowPlan) (*workflow.PipelineBlueprint, *workflow.PipelineBlueprint) {
	if plan == nil {
		plan = &workflow.JSONFlowPlan{Version: 1, GeneratedBy: workflow.FlowPlanByRules}
	}
	safe := *plan
	safe.DropSeqs = nil
	r, s, err := workflow.ApplyFlowPlan(bp, &safe)
	if err != nil {
		// 理论上到不了这里（不删步骤时至少 2 格仍在），真到了就两条都用录制式骨架，
		// 至少不让生成接口 400——界面会看到「智能参数 0 枚」并带病因。
		r = workflow.CloneBlueprintForFlow(bp)
		s = workflow.CloneBlueprintForFlow(bp)
	}
	return r, s
}

// attachFlowMeta 把最小 jsonflow / 整理结论 / 流程类型挂在入口节点 config 上。
// 不改节点数、不改边，旧行读出来没有这几格就是「录制式」，完全向后兼容。
func attachFlowMeta(g *workflow.WorkflowGraph, pair *flowPair, kind string) {
	if g == nil || len(g.Nodes) == 0 || pair == nil {
		return
	}
	if g.Nodes[0].Config == nil {
		g.Nodes[0].Config = map[string]any{}
	}
	g.Nodes[0].Config[workflow.FlowKindConfigKey] = kind
	g.Nodes[0].Config[workflow.JSONFlowConfigKey] = workflow.FlowConfig(pair.Flow)
	g.Nodes[0].Config[workflow.JSONFlowPlanConfigKey] = workflow.FlowPlanJSON(pair.Plan)
}

// saveSmartWorkflow 落第二条（智能式）工作流。它与主流程共享 playbook / 来源 / 员工，
// 但有独立 id、独立名称，可单独运行 / 编辑 / 删除，互不影响。
func (x *WorkflowExperienceHandler) saveSmartWorkflow(main *workflow.Workflow,
	pair *flowPair, baseName, workerID, folderID string) (*workflow.Workflow, string) {
	if main == nil || pair == nil || pair.Smart == nil {
		return nil, "智能流程蓝图为空"
	}
	p, ok := workflow.PlaybookFromWorkflow(main)
	if !ok {
		// 主流程刚建好，playbook 应从它自己的 graph 读；读不到就用一份最小可跑的。
		p = &workflow.ExperiencePlaybook{Version: 1, Title: baseName,
			Steps: []string{"按固化调用链执行", "生成最终答复"}}
	}
	g, err := workflow.PipelineGraph(pair.Smart, p)
	if err != nil {
		return nil, "智能流程画布序列化失败：" + err.Error()
	}
	attachFlowMeta(&g, pair, workflow.FlowKindSmart)
	w := &workflow.Workflow{
		Name: smartFlowName(baseName), Enabled: true, Trigger: workflow.TriggerManual,
		WorkerID: workerID, FolderID: folderID, Graph: g, CreatedAt: time.Now().UnixMilli(),
	}
	if err := x.store.Save(w); err != nil {
		return nil, "智能流程落库失败：" + err.Error()
	}
	return w, ""
}

// recordedFlowName 主流程保持用户填的名字（e2e 与既有习惯都按原名找它），
// 智能流程用后缀区分；两条都在 playbook 里留同一份来源，列表徽标一致。
func smartFlowName(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "已验证执行经验"
	}
	if strings.HasSuffix(base, "·智能") {
		return base
	}
	return base + "·智能"
}

// flowPairResponse 生成回包里新增的字段。所有既有字段一律不动，只追加；
// 前端按这些字段展示「两条流程 + AI 整理结论 + 去掉了什么」。
func flowPairResponse(o jsonx.Object, pair *flowPair, smart *workflow.Workflow,
	smartCause string) jsonx.Object {
	if o == nil {
		o = jsonx.NewObject()
	}
	if pair == nil {
		return o.Put("flowMode", "single")
	}
	rejected := jsonx.NewArray()
	for _, s := range pair.Rejected {
		rejected.Add(s)
	}
	dropped := jsonx.NewArray()
	if pair.Plan != nil {
		for _, s := range pair.Plan.DroppedReasons {
			dropped.Add(s)
		}
	}
	o.Put("flowMode", "paired").
		Put("flowKind", workflow.FlowKindRecorded).
		Put("flowOrganizeBy", pair.OrganizeBy).
		Put("flowOrganizeCause", pair.OrganizeCause).
		Put("flowModelNote", pair.ModelNote).
		Put("flowReason", pair.Reason).
		Put("flowDroppedCount", pair.DroppedCount).
		Put("flowSmartParams", pair.SmartParams).
		Put("flowSmartSteps", pair.SmartSteps).
		Put("flowRejected", rejected).
		Put("flowDroppedReasons", dropped)
	if pair.Recorded != nil {
		o.Put("recordedSteps", len(pair.Recorded.Steps))
	}
	if pair.Smart != nil {
		o.Put("smartStepsTotal", len(pair.Smart.Steps))
	}
	if smart != nil {
		o.Put("smartWorkflowId", smart.ID).
			Put("smartWorkflowName", smart.Name).
			Put("smartWorkflowVerified", false).
			Put("smartWorkflowNote", "智能流程共用录制式那次试跑通过的调用序列；参数在运行时按新提示词生成，故生成时未二次试跑（避免重复触发浏览器/终端副作用）")
	} else {
		o.Put("smartWorkflowCause", smartCause)
	}
	return o
}

// flowPairPreview 预览接口只算不写：给出两条流程的预计格数与规则整理结论，外加
// 最小 jsonflow 原文供只读浏览。真正的 AI 整理留到生成那一步，预览不额外调模型。
// ⚠ 用户 2026-11-09「能去的都去了」：预览不再回报执行轮数、工具格数、参数来源计数，
// 也不回报「思考条数 / 原始轨迹裁剪轮数」——这些统计不参与生成，只是界面文案。
func flowPairPreview(o jsonx.Object, ev *experienceEvidence,
	bp *workflow.PipelineBlueprint) jsonx.Object {
	if o == nil {
		o = jsonx.NewObject()
	}
	if ev == nil || bp == nil {
		return o.Put("flowMode", "single")
	}
	flow := workflow.BuildJSONFlow(trajectoryOf(ev), bp)
	plan := workflow.RuleJSONFlowPlan(flow, bp)
	_, smart, err := workflow.ApplyFlowPlan(bp, plan)
	smartSteps, smartParams := 0, 0
	if err == nil && smart != nil {
		for _, s := range smart.Steps {
			if len(s.Smart) > 0 {
				smartSteps++
				smartParams += len(s.Smart)
			}
		}
	}
	dropped := jsonx.NewArray()
	for _, s := range plan.DroppedReasons {
		dropped.Add(s)
	}
	return o.Put("flowMode", "paired").
		Put("flowEstimatedSmartSteps", smartSteps).
		Put("flowEstimatedSmartParams", smartParams).
		Put("flowEstimatedSmartTotal", len(smartOrNil(smart, bp))).
		Put("flowEstimatedDropCount", len(plan.DropSeqs)).
		Put("flowDroppedReasons", dropped).
		Put("jsonFlowPreview", workflow.FlowConfig(flow))
}

func smartOrNil(smart, bp *workflow.PipelineBlueprint) []workflow.PipelineStep {
	if smart != nil {
		return smart.Steps
	}
	if bp != nil {
		return bp.Steps
	}
	return nil
}

// flowMetaOf 编辑器/列表读到一条工作流时，判断它是录制式还是智能式。
// 老行没有 flowKind 一律按录制式，绝不因为缺字段就把它当坏行。
func flowMetaOf(g workflow.WorkflowGraph) (string, *workflow.JSONFlow) {
	kind := workflow.FlowKindOf(g)
	if len(g.Nodes) == 0 {
		return kind, nil
	}
	raw, ok := g.Nodes[0].Config[workflow.JSONFlowConfigKey]
	if !ok || raw == nil {
		return kind, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return kind, nil
	}
	var f workflow.JSONFlow
	if json.Unmarshal(b, &f) != nil {
		return kind, nil
	}
	return kind, &f
}
