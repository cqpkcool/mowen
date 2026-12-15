package handler

// 「提炼读取可切换的 agentloop 画布」的回归（2026-11-09 用户裁定）。
//
// 钉的只有一件事：切换画布必须**真的**改变提炼循环的输入（模型候选 / system prompt /
// 循环轮数），而不是弹一个只读预览。同时钉住两条边界：读不到画布不阻断提炼、
// 画布配置绝不外泄 apiKey、产物也不因读画布而变回 workloop 图。

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

func canvasFixture(loopType string, iter int, modelJSON, prompt string, nodes int) *loopdao.GraphSnapshot {
	ns := make([]*loopdao.LoopNode, 0, nodes)
	for i := 0; i < nodes; i++ {
		n := &loopdao.LoopNode{
			ID: "n" + strconv.Itoa(i), WorkerID: "w1", Type: loopdao.LoopNodeModel,
			WorkRole: "整理者", WorkSystemPrompt: prompt,
		}
		if i == 0 {
			n.WorkModelJSON = modelJSON
		}
		ns = append(ns, n)
	}
	return &loopdao.GraphSnapshot{Mode: "strict", LoopType: loopType, MaxIterations: iter, Nodes: ns}
}

func canvasHandlerWith(snap *loopdao.GraphSnapshot) *WorkflowExperienceHandler {
	return &WorkflowExperienceHandler{
		workerModelOf: func(string) cfg.ModelConfig {
			return cfg.ModelConfig{Provider: "openai", Model: "worker", BaseURL: "http://w/v1", APIKey: "secret-key"}
		},
		graphOf: func(string) (*loopdao.GraphSnapshot, error) { return snap, nil },
	}
}

// 换一张画布：类型 / 节点数 / 迭代上限 / 模型覆盖 / 节点提示词都要跟着换，
// 而且这些差异必须出现在 prompt 取向段与回包里。
func TestExperienceCanvasProfileSwitchingChangesRefineInputs(t *testing.T) {
	a := canvasFixture(loopdao.LoopTypeStandard, 18,
		`{"provider":"openai","model":"canvas-a","baseUrl":"http://a/v1"}`, "先规划再执行", 5)
	b := canvasFixture(loopdao.LoopTypeReflection, 4,
		`{"provider":"openai","model":"canvas-b","baseUrl":"http://b/v1"}`, "每轮回灌失败归因", 7)
	cur := a
	x := &WorkflowExperienceHandler{
		workerModelOf: canvasHandlerWith(a).workerModelOf,
		graphOf:       func(string) (*loopdao.GraphSnapshot, error) { return cur, nil },
	}
	pa := x.canvasProfileOf("w1")
	cur = b
	pb := x.canvasProfileOf("w1")

	if pa.Source != "canvas" || pb.Source != "canvas" {
		t.Fatalf("两张画布都没读到：a=%+v b=%+v", pa, pb)
	}
	if pa.LoopType != loopdao.LoopTypeStandard || pb.LoopType != loopdao.LoopTypeReflection {
		t.Fatalf("画布类型没跟着切换：%s / %s", pa.LoopType, pb.LoopType)
	}
	if pa.NodeCount != 5 || pb.NodeCount != 7 || pa.MaxRounds != 12 || pb.MaxRounds != 4 {
		t.Fatalf("节点数 / 迭代上限没折算对：a=(%d,%d) b=(%d,%d)",
			pa.NodeCount, pa.MaxRounds, pb.NodeCount, pb.MaxRounds)
	}
	if pa.Model.Model != "canvas-a" || pb.Model.Model != "canvas-b" {
		t.Fatalf("画布上的模型覆盖没生效：%s / %s", pa.Model.Model, pb.Model.Model)
	}
	// 未配的项要继承员工模型，不能因为读了画布就把 apiKey / 超时丢光。
	if pa.Model.APIKey != "secret-key" || pa.Model.BaseURL != "http://a/v1" {
		t.Fatalf("画布模型没以员工配置为基线 Merge：%+v", pa.Model)
	}
	blockA, blockB := experienceCanvasPromptBlock(pa), experienceCanvasPromptBlock(pb)
	if blockA == blockB || !strings.Contains(blockB, "自审回环") ||
		!strings.Contains(blockB, "每轮回灌失败归因") {
		t.Fatalf("切换后的画布取向没进 system prompt：a=%q b=%q", blockA, blockB)
	}
	if !strings.Contains(blockB, "硬约束") {
		t.Fatalf("画布段没写清「不覆盖线性 / 动作保真」：%q", blockB)
	}
	// 回包给弹窗的形状：模板清单要全量，apiKey 绝不出包。
	oa, ob := pa.ToJSON(), pb.ToJSON()
	if oa.Str("loopType") == ob.Str("loopType") || len(oa.Arr("templates")) < 10 {
		t.Fatalf("切换没反映到回包 / 模板清单不全：a=%v b=%v", oa.Str("loopType"), len(oa.Arr("templates")))
	}
	if strings.Contains(oa.JSON(), "secret-key") {
		t.Fatal("画布档案回包泄露了 apiKey 明文")
	}
}

// 没建画布 / DAO 未装配：回落默认档案并带 cause 上屏，绝不阻断提炼。
func TestExperienceCanvasProfileFallsBackWithoutGraph(t *testing.T) {
	x := &WorkflowExperienceHandler{
		graphOf: func(string) (*loopdao.GraphSnapshot, error) {
			return nil, fmt.Errorf("agentloop 画布 DAO 未装配")
		},
	}
	p := x.canvasProfileOf("w1")
	if p.Source != "fallback" || p.Cause == "" || p.MaxRounds != experienceLoopMaxRounds {
		t.Fatalf("回落档案不对：%+v", p)
	}
	if !strings.Contains(experienceCanvasPromptBlock(p), "没读到") {
		t.Fatalf("回落病因没进 system prompt：%q", experienceCanvasPromptBlock(p))
	}
	o := p.ToJSON()
	if o.Str("source") != "fallback" || o.Str("cause") == "" || len(o.Arr("templates")) < 10 {
		t.Fatalf("回落档案回包不完整：%v", o.JSON()[:minIntTest(len(o.JSON()), 200)])
	}
}

// 画布上配的模型要排在候选首位；不带画布时仍按「员工 → 全局默认」的老顺序。
func TestExperienceCanvasModelIsFirstRefineCandidate(t *testing.T) {
	var used []string
	old := modelClientFactory
	modelClientFactory = func(mc cfg.ModelConfig) (spi.ModelClient, error) {
		used = append(used, mc.Model)
		return &loopProbeClient{}, nil
	}
	t.Cleanup(func() { modelClientFactory = old })

	x := &WorkflowExperienceHandler{
		workerModelOf: func(string) cfg.ModelConfig {
			return cfg.ModelConfig{Provider: "openai", Model: "worker", BaseURL: "http://w/v1"}
		},
		modelCfg: func() cfg.ModelConfig {
			return cfg.ModelConfig{Provider: "openai", Model: "global", BaseURL: "http://g/v1"}
		},
	}
	p := &experienceCanvasProfile{
		Model: cfg.ModelConfig{Provider: "openai", Model: "canvas-a", BaseURL: "http://a/v1"},
	}
	chat, _ := x.newRefineChat("w1", p)
	if _, err := chat(&clientmodel.ChatRequest{}); err != nil {
		t.Fatalf("带画布的模型候选调不通：%v", err)
	}
	if len(used) == 0 || used[0] != "canvas-a" {
		t.Fatalf("画布模型没排首位：%v", used)
	}
	used = nil
	chat2, _ := x.newRefineChat("w1", nil)
	if _, err := chat2(&clientmodel.ChatRequest{}); err != nil {
		t.Fatalf("不带画布的模型候选调不通：%v", err)
	}
	if len(used) == 0 || used[0] != "worker" {
		t.Fatalf("不带画布时打乱了原有候选顺序：%v", used)
	}
}

// 画布取向段真的进到发给模型的 system message，且不覆盖提炼器的硬规则。
func TestExperienceCanvasPromptReachesRefinerSystemMessage(t *testing.T) {
	var seen string
	chat := func(cr *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
		if len(cr.Messages) > 0 {
			seen = cr.Messages[0].Content
		}
		return &clientmodel.ChatResponse{Content: loopAnswerJSON()}, nil
	}
	p := &experienceCanvasProfile{
		LoopType: loopdao.LoopTypeReflection, Label: "自审回环（Reflexion）",
		NodeCount: 7, EdgeCount: 6, MaxRounds: 4,
		Prompt: "\n- [model/整理者] 每轮回灌失败归因",
		Source: "canvas",
	}
	r := &experienceRefiner{
		chat: chat, specs: jsonx.NewArray(),
		invoke:      func(string, jsonx.Object) (string, error) { return "ok", nil },
		maxRounds:   p.MaxRounds,
		promptExtra: experienceCanvasPromptBlock(p),
	}
	out := r.Refine(refineInput{WorkerID: "w1", Draft: loopStepsForTest(), Canvas: p})
	if len(out.Steps) != 3 || out.Cause != "" {
		t.Fatalf("挂了画布段后提炼没交出可用 steps：%+v", out)
	}
	if !strings.Contains(seen, "本次提炼所依据的 agentloop 画布") || !strings.Contains(seen, "自审回环") {
		t.Fatalf("画布取向没进 system message：%q", seen)
	}
	if !strings.Contains(seen, "用户任务里的真实动作必须逐格保留") ||
		!strings.Contains(seen, "【流水线提炼器】") {
		t.Fatalf("画布段把提炼器原有硬规则挤掉了：%q", seen)
	}
}

// 用户 2026-11-09 要求把「失败只跑三次」放宽到 8 次；仍是硬闸，不能变成直到跑通。
func TestMaxVerifyAttemptsIsEight(t *testing.T) {
	if maxVerifyAttempts != 8 {
		t.Fatalf("生成前试跑上限应是 8 轮，实际 %d", maxVerifyAttempts)
	}
}

func minIntTest(a, b int) int {
	if a < b {
		return a
	}
	return b
}
