package applypilot

// 本文件定义「自动投简历」Agent Loop 的子 Agent 与运行范式，是《系统设计与实现》文档里
// 「设计 Agent Loop 和各个子 Agent」的代码化落地，也是 workflow 模块「自动投简历」画布的语义来源。
//
// 画布形态对齐 agentloop 默认加载画布（开始 → 模型思考 → 分类 → 工具 → 结束），并把「工具」节点
// 展开为自动投递专属的子 Agent 链：发现 → 匹配评分 → 简历定制 → 人工审核 → 自动投递 → 跟进。

// 子 Agent 的 stage 标识（与 workflow 画布节点类型、前端 WF_NODE_META 共用同一套词表）。
const (
	StageStart     = "wf_start"
	StageModel     = "wf_model"
	StageClassify  = "wf_classify"
	StageDiscover  = "wf_discover"
	StageMatch     = "wf_match"
	StageTailor    = "wf_tailor"
	StageReview    = "wf_review"
	StageApply     = "wf_apply"
	StageFollowUp  = "wf_followup"
	StageEnd       = "wf_end"
)

// SubAgent 一个子 Agent 的定义（角色 + 提示词 + 工具集），对齐 agentloop 画布的节点配置范式。
type SubAgent struct {
	Stage      string   `json:"stage"`       // 与画布节点类型一致
	Name       string   `json:"name"`        // 展示名
	Role       string   `json:"role"`        // 系统提示词中的角色定位
	Prompt     string   `json:"prompt"`      // 该阶段的核心指令
	Tools      []string `json:"tools"`       // 该阶段可调用的工具
	DependsOn  []string `json:"depends_on"`  // 上游 stage（用于画布连边）
}

// AutoApplySubAgents 返回「自动投简历」画布自 开始/模型/分类 之后的工具链子 Agent（有序）。
//
// 顺序与依赖：Discover → Match → Tailor → Review → Apply → FollowUp；其中 Review 默认
// 把决策交回人工（ActReview），Apply 仅在策略显式开启 autoSubmit 时自动执行——与 strategy.go
// 的「绝不代投」闸门同源。
func AutoApplySubAgents() []SubAgent {
	return []SubAgent{
		{
			Stage:     StageDiscover,
			Name:      "职位发现 Agent",
			Role:      "招聘信息检索专家",
			Prompt:   "根据候选人的目标职位与地点，调用招聘站点适配器拉取最新 JD；去重并写入职位库；过滤已失效条目。",
			Tools:     []string{"site_adapter", "job_store"},
			DependsOn: []string{StageClassify},
		},
		{
			Stage:     StageMatch,
			Name:      "简历匹配评分 Agent",
			Role:      "简历-职位匹配分析师",
			Prompt:   "对每条 JD 调用评分算法（技能重合 + 关键词相似 + 规则奖励 × 质量乘子），输出可解释评分明细与缺失技能；按分降序。",
			Tools:     []string{"score_job", "job_store"},
			DependsOn: []string{StageDiscover},
		},
		{
			Stage:     StageTailor,
			Name:      "简历定制 Agent",
			Role:      "简历与求职信撰写专家",
			Prompt:   "对 Top-N 高分 JD，基于候选人简历生成定制版简历与求职信；受 fact-drift 护栏约束，禁止虚构经历。",
			Tools:     []string{"resume_build", "cover_letter", "fact_check"},
			DependsOn: []string{StageMatch},
		},
		{
			Stage:     StageReview,
			Name:      "人工审核 Agent",
			Role:      "投递闸门守门人",
			Prompt:   "对每条待投 JD 套用策略（阈值 + 排除词 + 投递入口），默认产出 ActReview 待人工确认；记录决策理由供审计。",
			Tools:     []string{"review_gate", "notify_human"},
			DependsOn: []string{StageTailor},
		},
		{
			Stage:     StageApply,
			Name:      "自动投递 Agent",
			Role:      "Playwright 表单投递执行器",
			Prompt:   "对通过闸门且被显式批准的 JD，用 Playwright 引擎打开投递页、填表、上传定制简历、提交；记录投递结果。",
			Tools:     []string{"playwright", "application_store"},
			DependsOn: []string{StageReview},
		},
		{
			Stage:     StageFollowUp,
			Name:      "跟进 Agent",
			Role:      "投递后跟进管家",
			Prompt:   "定期拉取投递状态（面试/拒信/已读），更新 application 状态；对长时间无回应者生成跟进话术。",
			Tools:     []string{"status_track", "followup_compose"},
			DependsOn: []string{StageApply},
		},
	}
}

// AgentLoop 返回「自动投简历」Agent Loop 的总览（开始 → 模型 → 分类 → [工具链] → 结束）。
//
// 与 agentloop 默认画布同形：开始触发、模型思考、按「有无工具调用」分发到工具链、工具链收束到结束。
// 工具链即 AutoApplySubAgents() 返回的子 Agent 序列。
func AgentLoop() map[string]any {
	return map[string]any{
		"entry":     []string{StageStart, StageModel, StageClassify},
		"toolchain": AutoApplySubAgents(),
		"exit":      StageEnd,
		"note":      "模型节点每轮判断是否调用工具；无工具调用直接到结束，有工具调用进入工具链后再回到分类/结束。",
	}
}
