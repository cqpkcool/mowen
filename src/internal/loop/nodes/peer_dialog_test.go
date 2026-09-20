package nodes

import (
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// asSpeaker 把上下文切到某个带 speaker 的 model 节点（同一 run 级 Dialog）。
func asSpeaker(ctx *NodeContext, id, speaker string) {
	cfg := ""
	if speaker != "" {
		cfg = `{"speaker":"` + speaker + `"}`
	}
	ctx.Node = &loopdao.LoopNode{ID: id, Type: loopdao.LoopNodeModel, WorkConfigJSON: cfg}
	ctx.NodeRun = &loopdao.LoopNodeRun{RunID: "run", NodeID: id}
}

// TestPeerDebateSpeakerRotationReachesModel 架构 6 的反「互相点赞」机制只在
// 轮转说明真的落进 userText 时才成立：文档点名的失效模式是「下一位分不清哪句是谁说的」。
// 这里跑提案者→批评者→提案者三次生成，逐次核对模型看到了什么。
func TestPeerDebateSpeakerRotationReachesModel(t *testing.T) {
	ctx, stub := injectCtx(loopdao.LoopNodeModel, "n-proposer", `{"speaker":"提案者"}`, nil, true)
	model := func(id, sp, reply string) {
		t.Helper()
		asSpeaker(ctx, id, sp)
		stub.given = append(stub.given, reply)
		if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
			t.Fatalf("model Execute 出错：%v", err)
		}
	}

	model("n-proposer", "提案者", "方案：按租户分表")
	first := stub.prompts[len(stub.prompts)-1]
	if !strings.Contains(first, "多角色讨论第 1 轮") || !strings.Contains(first, "由「提案者」先发言") {
		t.Fatalf("首轮应标注首位发言者，实际 %q", first)
	}

	model("n-critic", "批评者", "缺陷：跨租户报表要 join 全部分表")
	second := stub.prompts[len(stub.prompts)-1]
	for _, want := range []string{"多角色讨论第 2 轮", "上一位发言者是「提案者」", "请以「批评者」的职责", "不要无原则附和"} {
		if !strings.Contains(second, want) {
			t.Fatalf("批评者应收到针对提案者的挑错指令 %q，实际 %q", want, second)
		}
	}

	// 第二轮回到提案者：必须知道自己上次被谁批评，否则「逐条回应批评」无从谈起。
	model("n-proposer", "提案者", "已按批评改为汇总表 + 分表明细")
	third := stub.prompts[len(stub.prompts)-1]
	if !strings.Contains(third, "上一位发言者是「批评者」") || !strings.Contains(third, "请以「提案者」的职责") {
		t.Fatalf("提案者第二轮应知道批评者刚发言，实际 %q", third)
	}
	if got := ctx.Dialog.TurnsOf(); got != 3 {
		t.Fatalf("轮次应累计到 3（count turns 规则据此限轮收敛），实际 %d", got)
	}
}

// TestPeerDebateRotationSurvivesInjectMerge 轮转说明与上游投递（judge 的失败归因）
// 走同一通道，必须共存而不是互相覆盖——批评者既要知道轮到自己，也要知道上次共识判定挑出的缺陷。
func TestPeerDebateRotationSurvivesInjectMerge(t *testing.T) {
	ctx, stub := injectCtx(loopdao.LoopNodeModel, "n-proposer", `{"speaker":"提案者"}`,
		[]string{"初版方案", `{"pass":false,"score":40,"issues":["没考虑并发写入"]}`, "修订方案", "再修订"}, true)
	f := NewFactory()
	run := func(nodeType, id, cfg string) {
		t.Helper()
		e, err := f.Get(nodeType)
		if err != nil {
			t.Fatalf("工厂取不到 %s：%v", nodeType, err)
		}
		ctx.Node = &loopdao.LoopNode{ID: id, Type: nodeType, WorkConfigJSON: cfg}
		ctx.NodeRun = &loopdao.LoopNodeRun{RunID: "run", NodeID: id}
		if _, _, err := e.Execute(ctx); err != nil {
			t.Fatalf("%s Execute 出错：%v", nodeType, err)
		}
	}
	run(loopdao.LoopNodeModel, "n-proposer", `{"speaker":"提案者"}`)
	ctx.SetLastOutput("方案：按租户分表")
	run(loopdao.LoopNodeJudge, "n-consensus", "")
	run(loopdao.LoopNodeModel, "n-critic", `{"speaker":"批评者"}`)

	got := stub.prompts[len(stub.prompts)-1]
	if !strings.Contains(got, "没考虑并发写入") {
		t.Fatalf("批评者应收到失败归因，实际 %q", got)
	}
	if !strings.Contains(got, "多角色讨论第 2 轮") {
		t.Fatalf("归因不该挤掉轮转说明，实际 %q", got)
	}
	if strings.Index(got, "没考虑并发写入") > strings.Index(got, "多角色讨论第 2 轮") {
		t.Fatalf("应先失败归因、后轮转说明，实际 %q", got)
	}
	// 一次性消费：第三轮不该再把同一份归因灌进上下文。
	run(loopdao.LoopNodeModel, "n-proposer", `{"speaker":"提案者"}`)
	if strings.Contains(stub.prompts[len(stub.prompts)-1], "没考虑并发写入") {
		t.Fatalf("归因应一次性消费，不该在后续每轮重复灌入")
	}
}

// TestModelWithoutSpeakerHasNoDialogNoise 未配 speaker 的普通 model 节点
// 不该收到任何讨论标注（标准/ReAct 画布的模型节点靠这条保持原样）。
func TestModelWithoutSpeakerHasNoDialogNoise(t *testing.T) {
	ctx, stub := injectCtx(loopdao.LoopNodeModel, "n-plain", `{"tools":{"enabled":true}}`,
		[]string{"普通回答"}, true)
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("Execute 出错：%v", err)
	}
	if strings.Contains(stub.prompts[0], "多角色讨论") {
		t.Fatalf("无 speaker 节点不该被注入轮转说明，实际 %q", stub.prompts[0])
	}
	if ctx.Dialog.TurnsOf() != 0 {
		t.Fatalf("无 speaker 不该累计轮次，实际 %d", ctx.Dialog.TurnsOf())
	}
}
