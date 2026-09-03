package services

import (
	"encoding/json"
	"strings"

	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/common"
	reflectdao "github.com/mowen/mowen-go/src/internal/reflect/dao"
)

// DraftNode 智能生成图草稿里的单节点描述（R-55）。仅承载「建议值」，不落库；
// 前端据此逐节点调 createNode 落到某张图。tempId 仅用于在 edges 里引用连线两端。
// 概念对齐 v5：节点只配「怎么审视」，不配任何干活字段——干活由进入聊天的 worker 自带配置决定。
type DraftNode struct {
	TempID        string `json:"tempId"`
	Type          string `json:"type"`          // start / middle / end
	TaskDesc      string `json:"taskDesc"`      // 这一站盯什么问题（GV-9）
	ReflectRole   string `json:"reflectRole"`   // 审视角色（换眼睛，强烈建议非空）
	ReflectPrompt string `json:"reflectPrompt"` // 审视角度，写在提示词里
	ReflectModel  string `json:"reflectModel,omitempty"` // 审视模型（换脑子，可选）
	EnableReflect bool   `json:"enableReflect"`
	MaxReviews    int    `json:"maxReviews,omitempty"`
	PassScore     int    `json:"passScore,omitempty"`
	ExhaustAction string `json:"exhaustAction,omitempty"`
}

// DraftEdge 草稿连线：用 tempId 引用两端（生成时尚未有真实节点 id）。
type DraftEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Seq  int    `json:"seq,omitempty"`
}

// Draft 智能生成的图草稿整体结构（R-55）。valid 表示是否通过图校验（GV-1~GV-9），
// 不通过时 violations 给出具体条目，前端必须先改到 valid 才能保存。
type Draft struct {
	Name       string      `json:"name"`
	Nodes      []DraftNode `json:"nodes"`
	Edges      []DraftEdge `json:"edges"`
	Valid      bool        `json:"valid"`
	Violations []Violation `json:"violations"`
}

// GenerateDraft 智能生成一张反思图草稿（R-55）：给定员工与一句自然语言描述，
// 调 LLM 产出节点（含角色/角度/模型建议）与连线，校验后返回可编辑草稿。
// 生成或解析失败时返回一份确定性模板草稿（至少能跑通），不向上抛错——生成器本身是「建议」而非硬依赖。
func (e *Engine) GenerateDraft(workerID, description string) (*Draft, error) {
	host, err := e.deps.Workers.FindByID(workerID)
	if err != nil {
		return nil, err
	}
	if host == nil {
		return nil, common.ErrNotFound("宿主员工不存在: " + workerID)
	}
	mc := cfg.DefaultModelConfig().Merge(host.ModelConfigJSON())
	if e.params.SmartModel != "" {
		mc = mc.Merge(jsonStrObject("model", e.params.SmartModel))
	}
	prompt := buildGeneratePrompt(description)
	w := *host
	w.SystemPrompt = "你是反思流架构师，只输出符合格式的 JSON，不要解释。"
	sess := e.newSession(workerID)
	res := e.runPhaseDirect(sess, &w, mc, "assistant", prompt)
	draft := &Draft{}
	if res != nil && res.Success {
		if d, ok := parseDraft(res.Content); ok {
			draft = d
		}
	}
	if draft == nil || len(draft.Nodes) == 0 {
		draft = fallbackDraft(description)
	}
	// 校验草稿（GV-1~GV-9），结论随响应返回，由前端决定是否可保存。
	draft.Violations = e.validateDraft(draft)
	draft.Valid = len(draft.Violations) == 0
	return draft, nil
}

// buildGeneratePrompt 构造生成指令（R-55）。强制「三段式」输出：name + nodes[] + edges[]。
// 概念对齐 reflect-architecture-v5：节点不干活，干活的是进入聊天的那个 worker，它自带
// 角色/提示词/模型/工具；节点只是思考路径上的「配置检查点」，只告诉 worker 在这一站换什么
// 眼睛（角色/角度/模型）回头审视自己的工作。因此输出只含审视字段（reflect*），
// 严禁输出 workRole / workSystemPrompt 等干活字段。
//
// 例句里 reflectModel 用 "" 占位而非 "(可选,换脑子)"：早期写法里 LLM 会原样回填这段占位
// 文字成「节点反思模型」的真实值，导致落库一个垃圾字符串。前端 rfUsableModel 有兜底判断
// 这里不传就用宿主默认模型配置，但 prompt 这一侧也得避免把 LLM 教坏。
func buildGeneratePrompt(description string) string {
	return "你正在为一个 AI 员工设计一条「思考路径」。\n" +
		"关键前提：干活的是进入聊天的那个 worker，它自带角色、提示词、模型与工具；\n" +
		"节点本身不干活，只负责告诉 worker「在这一站换什么眼睛回头看自己刚才的工作」。\n" +
		"请按下方一句描述，生成一张思考路径配置图草稿。\n\n" +
		"严格只输出一行 JSON（不要任何解释、不要 markdown 代码块），结构如下：\n" +
		"{\n" +
		"  \"name\": \"图的名字\",\n" +
		"  \"nodes\": [\n" +
		"    {\"tempId\":\"n1\",\"type\":\"start\",\"taskDesc\":\"这一站盯什么问题\",\"reflectRole\":\"审视者人设(强烈建议填，换眼睛)\",\"reflectPrompt\":\"这次专盯哪类问题(逻辑漏洞/遗漏/边界/规范...)\",\"reflectModel\":\"\",\"enableReflect\":true,\"maxReviews\":3,\"passScore\":80,\"exhaustAction\":\"continue\"},\n" +
		"    {\"tempId\":\"n2\",\"type\":\"end\",\"taskDesc\":\"收尾整理\",\"reflectRole\":\"\",\"reflectPrompt\":\"\",\"enableReflect\":false}\n" +
		"  ],\n" +
		"  \"edges\": [{\"from\":\"n1\",\"to\":\"n2\",\"seq\":1}]\n" +
		"}\n\n" +
		"约束：\n" +
		"- 至少一个 type=start、至少一个 type=end；中间节点 type=middle。\n" +
		"- 只输出审视相关字段（reflectRole / reflectPrompt / reflectModel）；严禁输出 workRole、workSystemPrompt 等干活字段。\n" +
		"- reflectModel 可选：要给具体模型就传一个 JSON 对象 {\"provider\":\"...\",\"model\":\"...\",\"baseUrl\":\"...\"}；不给就留空字符串 \"\"（前端会自动用宿主员工的默认模型配置），不要用任何「提示文字」「占位例」当模型名。\n" +
		"- 参与反思的节点（enableReflect=true）原则上应给出非空 reflectRole；纯收尾节点可 enableReflect=false。\n" +
		"- edges 用 tempId 引用两端；可有多条出线（分叉），不得成环，不得重复。\n" +
		"- 节点 taskDesc 必填，一句话说明这一站盯什么问题（不是说明要干什么活）。\n\n" +
		"描述：" + description
}

// parseDraft 从模型自由文本里抽取草稿 JSON。容错：剥离 ```json 围栏与前后废话，只取第一个 {...} 块。
func parseDraft(text string) (*Draft, bool) {
	t := strings.TrimSpace(text)
	t = strings.TrimPrefix(t, "```json")
	t = strings.TrimPrefix(t, "```")
	t = strings.TrimSuffix(t, "```")
	// 截到第一个 { 与最后一个 } 之间，容忍前后多余文本。
	start := strings.Index(t, "{")
	end := strings.LastIndex(t, "}")
	if start < 0 || end <= start {
		return nil, false
	}
	body := t[start : end+1]
	var raw struct {
		Name  string `json:"name"`
		Nodes []DraftNode `json:"nodes"`
		Edges []DraftEdge `json:"edges"`
	}
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return nil, false
	}
	if len(raw.Nodes) == 0 {
		return nil, false
	}
	// 规整：空 tempId 补默认；enableReflect 缺省按 true（参与反思）。
	for i := range raw.Nodes {
		if raw.Nodes[i].TempID == "" {
			raw.Nodes[i].TempID = "n" + itoa(i+1)
		}
		if raw.Nodes[i].Type == "" {
			raw.Nodes[i].Type = reflectdao.NodeTypeMiddle
		}
	}
	d := &Draft{Name: raw.Name, Nodes: raw.Nodes, Edges: raw.Edges}
	if d.Name == "" {
		d.Name = "智能生成的反思图"
	}
	return d, true
}

// validateDraft 把草稿映射成内存图跑一遍图校验（GV-1~GV-9），返回违反项。
func (e *Engine) validateDraft(d *Draft) []Violation {
	nodes := make([]*reflectdao.Node, 0, len(d.Nodes))
	idSet := map[string]bool{}
	for _, dn := range d.Nodes {
		idSet[dn.TempID] = true
		nodes = append(nodes, &reflectdao.Node{
			ID:            dn.TempID,
			Type:          dn.Type,
			TaskDesc:      dn.TaskDesc,
			ReflectRole:   dn.ReflectRole,
			ReflectPrompt: dn.ReflectPrompt,
			EnableReflect: dn.EnableReflect,
			MaxReviews:    dn.MaxReviews,
			PassScore:     dn.PassScore,
			ExhaustAction: dn.ExhaustAction,
		})
	}
	edges := make([]*reflectdao.Edge, 0, len(d.Edges))
	for _, de := range d.Edges {
		if !idSet[de.From] || !idSet[de.To] {
			continue // 端点缺失由 GV 校验（连线指向不存在节点）兜底
		}
		edges = append(edges, &reflectdao.Edge{FromNode: de.From, ToNode: de.To, Seq: de.Seq})
	}
	// 草稿无真实 graph 行，用空图占位即可（校验只依赖 nodes/edges）。
	g := &reflectdao.Graph{}
	return ValidateGraph(g, nodes, edges)
}

// fallbackDraft 生成/解析失败时的确定性模板：start(审视) → end(收尾)。
// 保证至少可落库、可运行，让用户在模板上改。只含审视配置，不含任何干活配置。
func fallbackDraft(description string) *Draft {
	name := "思考路径草稿"
	if description != "" {
		name = "思考路径：" + truncate(description, 20)
	}
	return &Draft{
		Name: name,
		Nodes: []DraftNode{
			{TempID: "n1", Type: reflectdao.NodeTypeStart, TaskDesc: "审视刚完成的工作是否存在逻辑漏洞、遗漏的边界情况与规范偏离", EnableReflect: true,
				ReflectRole: "严谨的复审者", ReflectPrompt: "检查实现是否存在逻辑漏洞、遗漏的边界情况与规范偏离", MaxReviews: 3, PassScore: 80, ExhaustAction: "continue"},
			{TempID: "n2", Type: reflectdao.NodeTypeEnd, TaskDesc: "收尾整理与交付", EnableReflect: false},
		},
		Edges: []DraftEdge{{From: "n1", To: "n2", Seq: 1}},
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
