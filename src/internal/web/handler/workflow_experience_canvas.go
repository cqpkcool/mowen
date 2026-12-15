package handler

// 「提炼读取可切换的 agentloop 画布」（2026-11-09 用户裁定）。
//
// 提炼过程此前是一段完全写死的同步 agentloop：模型候选只读员工 / 全局默认模型，
// system prompt 是常量，循环轮数写死 6。用户要能「点开看它用的画布、更改切换画布」，
// 并且切换要真实改变提炼行为，而不只是弹一个只读预览。
//
// 这里的做法：不复用 loopsvc.Engine（它写会话 / 消息 / chat_events / loop_runs 台账，
// 工具白名单也从员工行读，正是当初刻意绕开它的原因），只把**当前那张画布的配置**
// 读进来作为提炼循环的输入：
//
//	① 画布节点上的 WorkModel 覆盖 → 提炼模型的首选候选（员工模型作基线再 Merge 画布覆盖）；
//	② 画布节点的 WorkSystemPrompt / TaskDesc / WorkRole → 追加进提炼器 system prompt 的取向段；
//	③ 画布 MaxIterations → 提炼循环最多几轮（clamp 2..12）；
//	④ 画布类型 / 节点 / 连线 / 模板清单 → 回包给弹窗显示与切换。
//
// 产物仍是「按真实轨迹整理出来的线性流水线」，绝不把这张画布固化成产物图
// （见 static_experience_fence_test.go 的两条反向围栏）。读不到画布时给一份
// 默认档案并带 cause 上屏，不阻断提炼：画布是取向输入，不是生成前提。

import (
	"strconv"
	"strings"

	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// experienceCanvasProfile 一次提炼实际采用的那张画布的配置摘要。
// Model 只在这份内存档案里流转，ToJSON 绝不外泄 apiKey。
type experienceCanvasProfile struct {
	LoopType  string
	Label     string
	Mode      string
	NodeCount int
	EdgeCount int
	MaxRounds int
	Model     cfg.ModelConfig
	Prompt    string
	NodeTypes []string
	Source    string // canvas | fallback
	Cause     string
}

// canvasProfileOf 读某员工当前那张 agentloop 画布，派生提炼用的配置档案。
// graphOf 是 Register 阶段就装配好的闭包（loopEngine.GraphSnapshotOf），单测可塞固定快照。
func (x *WorkflowExperienceHandler) canvasProfileOf(workerID string) *experienceCanvasProfile {
	p := &experienceCanvasProfile{
		LoopType:  loopdao.LoopTypeStandard,
		Label:     experienceCanvasLabel(loopdao.LoopTypeStandard),
		MaxRounds: experienceLoopMaxRounds,
		Source:    "fallback",
		Cause:     "这位员工还没有可读的 agentloop 画布",
		NodeTypes: []string{},
	}
	if x != nil && x.workerModelOf != nil {
		p.Model = x.workerModelOf(workerID)
	}
	if x == nil || x.graphOf == nil {
		p.Cause = "agentloop 画布读取器未装配"
		return p
	}
	snap, err := x.graphOf(strings.TrimSpace(workerID))
	if err != nil {
		p.Cause = err.Error()
		return p
	}
	if snap == nil || len(snap.Nodes) == 0 {
		p.Cause = "agentloop 画布里没有节点"
		return p
	}
	p.Source, p.Cause = "canvas", ""
	p.LoopType = loopdao.NormalizeLoopType(snap.LoopType)
	p.Label = experienceCanvasLabel(p.LoopType)
	p.Mode = snap.Mode
	p.NodeCount = len(snap.Nodes)
	p.EdgeCount = len(snap.Edges)
	p.MaxRounds = experienceCanvasRounds(snap.MaxIterations)

	var hints []string
	modelPicked := false
	for _, n := range snap.Nodes {
		if n == nil {
			continue
		}
		p.NodeTypes = append(p.NodeTypes, n.Type)
		// 第一个带干活模型覆盖的节点说了算：画布上改了模型，提炼就换模型。
		// 以员工模型为基线再 Merge，超时 / 重试 / token 等未配项仍继承员工配置。
		if !modelPicked {
			if wm := n.WorkModel(); len(wm) > 0 {
				p.Model = p.Model.Merge(wm)
				modelPicked = true
			}
		}
		text := strings.TrimSpace(n.WorkSystemPrompt)
		if text == "" {
			text = strings.TrimSpace(n.TaskDesc)
		}
		if text == "" {
			continue
		}
		tag := strings.TrimSpace(n.Type)
		if role := strings.TrimSpace(n.WorkRole); role != "" {
			tag += "/" + role
		}
		hints = append(hints, "\n- ["+tag+"] "+experienceClip(text, 160))
		if len([]rune(strings.Join(hints, ""))) > 900 {
			break
		}
	}
	p.Prompt = experienceClip(strings.Join(hints, ""), 900)
	return p
}

// experienceCanvasRounds 把画布迭代上限折成提炼循环轮数：0 用旧默认 6，
// 上下封顶 2..12，避免画布上误填一个巨大数字让提炼空转。
func experienceCanvasRounds(iter int) int {
	if iter <= 0 {
		return experienceLoopMaxRounds
	}
	if iter < 2 {
		return 2
	}
	if iter > 12 {
		return 12
	}
	return iter
}

func experienceCanvasLabel(loopType string) string {
	for _, m := range loopdao.LoopTemplateTypes() {
		if m.Type == loopType {
			return m.Label
		}
	}
	return loopType
}

func experienceCanvasTemplates() jsonx.Array {
	arr := jsonx.NewArray()
	for _, m := range loopdao.LoopTemplateTypes() {
		arr.Add(jsonx.NewObject().
			Put("type", m.Type).
			Put("label", m.Label).
			Put("description", m.Description))
	}
	return arr
}

// experienceClip 按 rune 截断，别把中文切出半个字符。
func experienceClip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// experienceCanvasPromptBlock 追加到提炼器 system prompt 末尾的画布取向段。
// 刻意写成「参考取向」而不是覆盖：线性 / 动作保真 / 只交 steps 是硬约束，
// 切换画布不该让模型绕过它们（否则一次提炼又会退回凭空造步骤）。
func experienceCanvasPromptBlock(p *experienceCanvasProfile) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【本次提炼所依据的 agentloop 画布（可切换）】\n")
	b.WriteString("类型：" + p.Label + "（" + p.LoopType + "）｜节点 " + strconv.Itoa(p.NodeCount) +
		" 个 / 连线 " + strconv.Itoa(p.EdgeCount) + " 条｜画布迭代上限 → 本轮最多 " +
		strconv.Itoa(p.MaxRounds) + " 轮\n")
	if p.Model.Usable() {
		b.WriteString("画布指定的模型：" + strings.TrimSpace(p.Model.Provider+"/"+p.Model.Model) + "\n")
	}
	if p.Prompt != "" {
		b.WriteString("画布节点的角色与提示词（只作取向参考）：" + p.Prompt + "\n")
	}
	if p.Source != "canvas" {
		b.WriteString("⚠ 没读到这位员工的画布（" + p.Cause + "），本轮按默认配置提炼。\n")
	}
	b.WriteString("请按这张画布的判断取向取舍步骤（例如它偏重规划、反思还是单步直答）；" +
		"但上方「严格线性、动作保真、只交 steps JSON」是硬约束，画布不覆盖它们。")
	return b.String()
}

// ToJSON 给弹窗 / 回包用的只读形状。模型名只拼 provider / model，apiKey 一律不出包。
func (p *experienceCanvasProfile) ToJSON() jsonx.Object {
	if p == nil {
		p = &experienceCanvasProfile{}
	}
	name := strings.TrimSpace(p.Model.Model)
	if strings.TrimSpace(p.Model.Provider) != "" && name != "" {
		name = strings.TrimSpace(p.Model.Provider) + "/" + name
	}
	o := jsonx.NewObject()
	o.Put("loopType", p.LoopType)
	o.Put("label", p.Label)
	o.Put("mode", p.Mode)
	o.Put("nodeCount", p.NodeCount)
	o.Put("edgeCount", p.EdgeCount)
	o.Put("maxRounds", p.MaxRounds)
	o.Put("modelUsable", p.Model.Usable())
	o.Put("modelName", name)
	o.Put("promptDigest", p.Prompt)
	o.Put("nodeTypes", jsonx.StrArray(p.NodeTypes))
	o.Put("source", p.Source)
	o.Put("cause", p.Cause)
	o.Put("templates", experienceCanvasTemplates())
	return o
}

// canvasProfile 只读接口：切换画布后弹窗重新拉一次，不用重跑整份轨迹预览，
// 免得把用户已经改好的名称 / 步骤冲掉。返回档案 + 可切换的模板清单。
func (x *WorkflowExperienceHandler) canvasProfile(c *services.Ctx) error {
	wid := strings.TrimSpace(c.Body().Str("workerId"))
	c.Ok(x.canvasProfileOf(wid).ToJSON())
	return nil
}
