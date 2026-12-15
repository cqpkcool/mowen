// 「把某次成功执行时的 workloop 画布整份固化进工作流，供『立即运行』原样回放」的纯数据层。
//
// 背景：workflow 的 runGeneric 原本只把画布压成一句任务文本，交给员工**当前**那张 agentloop
// 画布去跑。用户改过画布、或压根换了执行员工，重新执行就不是上次那个过程了。这里改成的形状是：
//
//	生成时：把 agentloop_nodes 的全部列 + agentloop_edges 的全部列（含 seq）写进 graph_json；
//	回放时：runner 把这份快照还原成 loopdao.GraphSnapshot，经 RunOptions.GraphOverride 交给引擎，
//	        引擎本轮不读当前画布、也不 seeds，逐节点按固化的类型与属性执行。
//
// 两套画布词表刻意不合并：工作流编辑器用 `loop_<type>` 前缀（前端 WF_NODE_META 只负责显示），
// 引擎用无前缀的原始 type。转换只在这一份文件里，别在别处再写一遍。
package workflow

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

const (
	// ReplayNodeConfigKey 每个回放节点把 workloop 节点的**全部**属性原样放在 config 里。
	ReplayNodeConfigKey = "loopNode"
	// ReplayMetaConfigKey 画布级元信息（mode / loopType / maxIterations）挂在入口节点。
	ReplayMetaConfigKey = "loopMeta"
	// ReplayTypePrefix 前端显示用的类型前缀，去掉它就是引擎注册的原始节点类型。
	ReplayTypePrefix = "loop_"
	// InputNodeID / InputConfigKey 「聊天录入」节点：工作流的可复用入口。
	// 默认内容写成原会话输入的任务原文；不改直接运行＝重放，改了＝新需求走同一流程。
	// 这枚节点不是 workloop 节点，ReplaySnapshotFromWorkflow 会跳过它，只有文本参与执行。
	InputNodeID     = "wf_exp_input"
	InputConfigKey  = "inputText"
	inputNodeShiftX = 200
)

// HasInputNode 画布上有没有聊天录入节点。
func HasInputNode(wf *Workflow) bool {
	if wf == nil {
		return false
	}
	for _, n := range wf.Graph.Nodes {
		if n.Type == NodeInput {
			return true
		}
	}
	return false
}

// InputDefaultFromWorkflow 录入节点的默认内容（原会话输入的任务原文）。
// 老一代经验工作流没有这枚节点：回落到 ReplayTask 的原任务原文，运行弹窗照样能预填，
// 不至于让用户对着一个空框猜「上次到底提交了什么」。
func InputDefaultFromWorkflow(wf *Workflow) string {
	if wf != nil {
		for _, n := range wf.Graph.Nodes {
			if n.Type != NodeInput {
				continue
			}
			if v, ok := n.Config[InputConfigKey]; ok {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return s
				}
			}
		}
	}
	return ReplayTask(wf)
}

// SetWorkflowInputDefault 把录入节点的默认内容改掉（节点属性窗保存时用）。
func SetWorkflowInputDefault(wf *Workflow, text string) bool {
	if wf == nil {
		return false
	}
	for i := range wf.Graph.Nodes {
		if wf.Graph.Nodes[i].Type != NodeInput {
			continue
		}
		if wf.Graph.Nodes[i].Config == nil {
			wf.Graph.Nodes[i].Config = map[string]any{}
		}
		wf.Graph.Nodes[i].Config[InputConfigKey] = text
		return true
	}
	return false
}

// ReplayTaskWithInput 本轮交给流程的任务文本。
// input 非空＝用户在聊天录入节点写的新需求（不带原任务的附件提示，那属于上一次执行）；
// 空＝按默认内容重放。两者走的是同一张固化流程，差别只有入口文本。
func ReplayTaskWithInput(wf *Workflow, input string) string {
	if s := strings.TrimSpace(input); s != "" {
		return s
	}
	return ReplayTask(wf)
}

// workflowInputLabel 运行记录里点名这一轮的输入来源：用户改了录入节点，还是按默认重放。
// 两者摘要其余部分一模一样，不写这一句就分不清「又跑了一次原任务」和「换了新需求」。
func workflowInputLabel(input string) string {
	if s := strings.TrimSpace(input); s != "" {
		return "用户录入「" + TruncateRunes(firstLine(s), 80) + "」"
	}
	return "原任务重放（未改录入节点）"
}

// prependInputNode 在固化画布前面插一枚「聊天录入」，并把原图整体右移一列。
// 只生成一次：重复提炼同一条工作流时不再叠加第二枚。
func prependInputNode(g *WorkflowGraph, defaultText string) {
	if g == nil || len(g.Nodes) == 0 || HasInputNode(&Workflow{Graph: *g}) {
		return
	}
	for i := range g.Nodes {
		g.Nodes[i].X += inputNodeShiftX
	}
	entry := ""
	for _, n := range g.Nodes {
		if n.Type == ReplayTypePrefix+loopdao.LoopNodeStart || n.Type == NodeStart {
			entry = n.ID
			break
		}
	}
	if entry == "" {
		entry = g.Nodes[0].ID
	}
	g.Nodes = append([]GraphNode{{
		ID: InputNodeID, Type: NodeInput, Name: "聊天录入", X: 40, Y: 40,
		Config: map[string]any{InputConfigKey: defaultText},
	}}, g.Nodes...)
	if entry != "" {
		g.Edges = append([]GraphEdge{{ID: "e_exp_input", From: InputNodeID, To: entry, Seq: 0}}, g.Edges...)
	}
}

// ExperienceReplayGraph 把一份 agentloop 画布快照转成工作流画布。
// 节点一个不少、属性一列不丢：LoopNode 的 23 个字段整体落进 config.loopNode。
func ExperienceReplayGraph(snap *loopdao.GraphSnapshot, p *ExperiencePlaybook) (WorkflowGraph, error) {
	if snap == nil || len(snap.Nodes) == 0 {
		return WorkflowGraph{}, fmt.Errorf("workloop 画布是空的，没有可固化的节点")
	}
	pbCfg, err := playbookConfig(p)
	if err != nil {
		return WorkflowGraph{}, err
	}
	entry := 0
	for i, n := range snap.Nodes {
		if n != nil && n.Type == loopdao.LoopNodeStart {
			entry = i
			break
		}
	}
	g := WorkflowGraph{Nodes: make([]GraphNode, 0, len(snap.Nodes)), Edges: make([]GraphEdge, 0, len(snap.Edges))}
	for i, n := range snap.Nodes {
		if n == nil {
			continue
		}
		m, err := loopNodeConfig(n)
		if err != nil {
			return WorkflowGraph{}, fmt.Errorf("节点 %s 的属性序列化失败：%w", n.ID, err)
		}
		c := map[string]any{ReplayNodeConfigKey: m}
		if i == entry {
			for k, v := range pbCfg {
				c[k] = v
			}
			c[ReplayMetaConfigKey] = map[string]any{
				"mode": snap.Mode, "loopType": snap.LoopType, "maxIterations": snap.MaxIterations,
			}
		}
		name := strings.TrimSpace(n.TaskDesc)
		if name == "" {
			name = n.Type
		}
		g.Nodes = append(g.Nodes, GraphNode{
			ID: n.ID, Type: ReplayTypePrefix + n.Type, Name: name,
			X: n.PosX, Y: n.PosY, Config: c,
		})
	}
	for _, e := range snap.Edges {
		if e == nil {
			continue
		}
		g.Edges = append(g.Edges, GraphEdge{ID: e.ID, From: e.FromNode, To: e.ToNode, Seq: e.Seq})
	}
	return g, nil
}

// ReplaySnapshotFromWorkflow 从工作流画布还原可运行的 agentloop 图。
// 返回 (nil, nil) = 这不是回放工作流（手建/站点/自动投递画布照走原来的路径）。
// 只要有一个节点坏了就整份报错，绝不「跳过坏节点继续跑」——少一个分支节点，
// 回放到那里就会静默走默认出边，正是最难查的那种偏差。
func ReplaySnapshotFromWorkflow(wf *Workflow) (*loopdao.GraphSnapshot, error) {
	if wf == nil || wf.GraphUnreadable {
		return nil, nil
	}
	snap := &loopdao.GraphSnapshot{}
	ids := map[string]bool{}
	for _, n := range wf.Graph.Nodes {
		raw, ok := n.Config[ReplayNodeConfigKey]
		if !ok || raw == nil {
			continue
		}
		ln, err := decodeLoopNode(raw)
		if err != nil {
			return nil, fmt.Errorf("节点 %s 的 workloop 属性读不出来：%w", n.ID, err)
		}
		if ln.ID == "" {
			ln.ID = n.ID
		}
		if ln.Type == "" {
			ln.Type = strings.TrimPrefix(n.Type, ReplayTypePrefix)
		}
		if ln.Type == "" || ln.ID == "" {
			return nil, fmt.Errorf("节点 %s 缺类型或 id，回放会走错节点", n.ID)
		}
		snap.Nodes = append(snap.Nodes, ln)
		ids[ln.ID] = true
		if meta, ok := n.Config[ReplayMetaConfigKey]; ok {
			applyReplayMeta(snap, meta)
		}
	}
	if len(snap.Nodes) == 0 {
		return nil, nil
	}
	for _, e := range wf.Graph.Edges {
		if !ids[e.From] || !ids[e.To] {
			continue
		}
		snap.Edges = append(snap.Edges, &loopdao.LoopEdge{
			ID: e.ID, FromNode: e.From, ToNode: e.To, Seq: e.Seq,
		})
	}
	normalizeReplayEdgeSeq(snap.Edges)
	return snap, nil
}

// IsReplayWorkflow 列表 / 工具栏判「这条能不能原样回放」。
func IsReplayWorkflow(wf *Workflow) bool {
	snap, err := ReplaySnapshotFromWorkflow(wf)
	return err == nil && snap != nil
}

// ReplayNodeCount 摘要里点名固化了多少节点；坏画布返回 0。
func ReplayNodeCount(wf *Workflow) int {
	snap, err := ReplaySnapshotFromWorkflow(wf)
	if err != nil || snap == nil {
		return 0
	}
	return len(snap.Nodes)
}

// ReplayTask 回放时交给模型节点的任务文本。
// 用**原任务原文**而不是重新拼的步骤清单：模型节点收到的输入与上次一致，
// 配合固化的节点提示词 / 工具白名单 / 分支规则，才谈得上「还原上次的工作过程」。
func ReplayTask(wf *Workflow) string {
	if wf == nil {
		return ""
	}
	if p, ok := PlaybookFromWorkflow(wf); ok {
		base := ""
		if t := strings.TrimSpace(p.Source.TaskText); t != "" {
			base = t
		} else if t := strings.TrimSpace(p.Summary); t != "" {
			base = t
		}
		if base != "" {
			// 原任务带 PDF/Office 时，回放过去只看得到一句文字。附件正文不随工作流保存
			// （可能几万字），但至少要把「上次有这些输入」说清楚，模型/用户不会误以为
			// 这一轮和上次读的是同一份材料。
			if names := p.Source.Execution.AttachmentNames; len(names) > 0 {
				base += "\n（上次执行附带了 " + itoa(len(names)) + " 个附件：" +
					strings.Join(names, "、") + "；本工作流未保存附件正文，需要时请重新上传）"
			}
			return base
		}
	}
	return "按工作流「" + wf.Name + "」固化下来的 workloop 画布执行"
}

// NewExperienceWorkflowWithGraph 生成一条「带可回放画布」的经验工作流。
// snap 为空时回落到老的三节点 SOP 画布（例如该员工还没有 agentloop 画布），
// 保证提炼功能在任何装配状态下都不会白点一次。
func NewExperienceWorkflowWithGraph(name, workerID, folderID string, p *ExperiencePlaybook, snap *loopdao.GraphSnapshot) (*Workflow, error) {
	if p == nil {
		return nil, fmt.Errorf("经验为空，无法构造工作流")
	}
	var g WorkflowGraph
	var err error
	if snap != nil && len(snap.Nodes) > 0 {
		g, err = ExperienceReplayGraph(snap, p)
	} else {
		g, err = ExperienceGraph(p)
	}
	if err != nil {
		return nil, err
	}
	// 默认录入内容 = 原会话输入的任务原文。任务原文缺失时退到经验摘要，
	// 与 ReplayTask 的兜底同源，不让运行弹窗出现一个空框。
	def := strings.TrimSpace(p.Source.TaskText)
	if def == "" {
		def = strings.TrimSpace(p.Summary)
	}
	prependInputNode(&g, def)
	if strings.TrimSpace(name) == "" {
		name = p.Title
	}
	return &Workflow{
		Name:      strings.TrimSpace(name),
		Enabled:   true,
		Trigger:   TriggerManual,
		WorkerID:  workerID,
		FolderID:  folderID,
		Graph:     g,
		CreatedAt: time.Now().UnixMilli(),
	}, nil
}

// loopNodeConfig 序列化 LoopNode 的全部列。模型配置两格必须脱敏：graph_json 会原样
// 下发到前端，明文 apiKey 不该因为「生成了一条工作流」就多一处落点。引擎运行时本来
// 就恒用 worker 的现行模型（nodes/override.go），这两格只作信息留存。
func loopNodeConfig(n *loopdao.LoopNode) (map[string]any, error) {
	b, err := json.Marshal(n)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for _, k := range []string{"workModelJson", "reflectModelJson"} {
		if raw, ok := m[k].(string); ok && strings.TrimSpace(raw) != "" {
			m[k] = cfg.MaskModelConfigJSON(jsonx.ParseObject(raw)).JSON()
		}
	}
	return m, nil
}

// decodeLoopNode 兼容画布编辑器里被粘成 JSON 字符串的形状。
func decodeLoopNode(raw any) (*loopdao.LoopNode, error) {
	var b []byte
	switch v := raw.(type) {
	case string:
		b = []byte(v)
	default:
		var err error
		b, err = json.Marshal(v)
		if err != nil {
			return nil, err
		}
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, fmt.Errorf("属性是空的")
	}
	var n loopdao.LoopNode
	if err := json.Unmarshal(b, &n); err != nil {
		return nil, err
	}
	return &n, nil
}

func applyReplayMeta(snap *loopdao.GraphSnapshot, raw any) {
	b, err := json.Marshal(raw)
	if err != nil {
		return
	}
	var o jsonx.Object
	if err := json.Unmarshal(b, &o); err != nil {
		return
	}
	if v := o.Str("mode"); v != "" {
		snap.Mode = v
	}
	if v := o.Str("loopType"); v != "" {
		snap.LoopType = v
	}
	if v := o.Int("maxIterations"); v > 0 {
		snap.MaxIterations = v
	}
}

// normalizeReplayEdgeSeq 全 0 时按同一源节点上的连线出现顺序补 1..N。
// 老画布 / 前端新增的连线没有 seq，不补的话多出边的求值顺序会退化成「谁先被拖上去」。
func normalizeReplayEdgeSeq(edges []*loopdao.LoopEdge) {
	allZero := true
	for _, e := range edges {
		if e.Seq != 0 {
			allZero = false
			break
		}
	}
	if !allZero {
		return
	}
	seen := map[string]int{}
	for _, e := range edges {
		seen[e.FromNode]++
		e.Seq = seen[e.FromNode]
	}
}
