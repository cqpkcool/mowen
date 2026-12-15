package workflow

// 「固化 workloop 全图 → 回放」的往返围栏。
//
// 这里盯的是最容易静默退化的两件事：
//   ① LoopNode 有 23 列，少固化一列（系统提示词 / 工具白名单 / 分支规则 / 阈值）界面上看不出来，
//      但回放时那个节点的行为就变了；
//   ② 边上的 seq 是同起点多出边的求值顺序，丢了会让分支画布走错路，而图上完全看不出来。
import (
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

func replayFixture() *loopdao.GraphSnapshot {
	return &loopdao.GraphSnapshot{
		Mode:          "strict",
		LoopType:      "standard",
		MaxIterations: 24,
		Nodes: []*loopdao.LoopNode{
			{ID: "n1", WorkerID: "w1", Type: loopdao.LoopNodeStart, OrderNo: 1, TaskDesc: "开始",
				WorkModelJSON: `{"apiKey":"sk-super-secret","model":"m"}`, PosX: 10, PosY: 20},
			{ID: "n2", WorkerID: "w1", Type: loopdao.LoopNodeModel, OrderNo: 2, TaskDesc: "模型思考·成稿",
				WorkRole: "撰写者", WorkSystemPrompt: "你是周报助手", WorkMode: "assistant",
				WorkConfigJSON: `{"tools":{"enabled":true,"selected":["doc_read","doc_write"]}}`,
				WorkUserMemory: "记住用户偏好", WorkClientConfig: `{"timeout":30}`,
				EnableReflect: true, ReflectRole: "审稿", ReflectPrompt: "逐条复核",
				ReflectModelJSON: `{"apiKey":"sk-reflect-secret","model":"r"}`,
				PassScore:        80, PosX: 220, PosY: 20},
			{ID: "n3", WorkerID: "w1", Type: loopdao.LoopNodeBranch, OrderNo: 3, TaskDesc: "判定走向",
				BranchCondJSON: `{"rules":[{"type":"toolcalls","when":"any","to":"n4"}],"default":"n5"}`,
				PosX:           430, PosY: 20},
			{ID: "n4", WorkerID: "w1", Type: loopdao.LoopNodeTools, OrderNo: 4, TaskDesc: "执行工具", PosX: 640, PosY: 20},
			{ID: "n5", WorkerID: "w1", Type: loopdao.LoopNodeEnd, OrderNo: 5, TaskDesc: "结束", PosX: 850, PosY: 20},
		},
		Edges: []*loopdao.LoopEdge{
			{ID: "e1", WorkerID: "w1", FromNode: "n1", ToNode: "n2", Seq: 1},
			{ID: "e2", WorkerID: "w1", FromNode: "n2", ToNode: "n3", Seq: 1},
			// 同一源节点两条出边，seq 决定求值顺序；丢掉就等于替用户重排分支。
			{ID: "e3", WorkerID: "w1", FromNode: "n3", ToNode: "n4", Seq: 1},
			{ID: "e4", WorkerID: "w1", FromNode: "n3", ToNode: "n5", Seq: 2},
			{ID: "e5", WorkerID: "w1", FromNode: "n4", ToNode: "n5", Seq: 1},
		},
	}
}

func replayPlaybook() *ExperiencePlaybook {
	return &ExperiencePlaybook{
		Version: ExperienceVersion, Title: "周报导出", Summary: "先读后写",
		Steps: []string{"读原始产出", "导出文档"}, Tools: []string{"doc_read"},
		Source:      ExperienceSource{WorkerID: "w1", SessionID: "s1", TaskText: "整理本周周报并导出成文档"},
		GeneratedBy: GeneratedByLLM,
	}
}

func TestExperienceReplayGraphKeepsEveryNodeAndAttribute(t *testing.T) {
	snap := replayFixture()
	g, err := ExperienceReplayGraph(snap, replayPlaybook())
	if err != nil {
		t.Fatalf("构造回放画布：%v", err)
	}
	if len(g.Nodes) != len(snap.Nodes) || len(g.Edges) != len(snap.Edges) {
		t.Fatalf("节点/连线一个都不能少：nodes=%d/%d edges=%d/%d",
			len(g.Nodes), len(snap.Nodes), len(g.Edges), len(snap.Edges))
	}
	if g.Nodes[1].Type != ReplayTypePrefix+loopdao.LoopNodeModel || g.Nodes[1].Name != "模型思考·成稿" {
		t.Fatalf("节点类型/任务说明没带上：%+v", g.Nodes[1])
	}
	if g.Nodes[1].X != 220 || g.Nodes[1].Y != 20 {
		t.Fatalf("坐标没固化：x=%d y=%d", g.Nodes[1].X, g.Nodes[1].Y)
	}
	ln, ok := g.Nodes[1].Config[ReplayNodeConfigKey].(map[string]any)
	if !ok {
		t.Fatalf("节点缺 %s：%v", ReplayNodeConfigKey, g.Nodes[1].Config)
	}
	want := map[string]any{
		"workSystemPrompt": "你是周报助手",
		"workRole":         "撰写者",
		"workMode":         "assistant",
		"workConfigJson":   `{"tools":{"enabled":true,"selected":["doc_read","doc_write"]}}`,
		"workUserMemory":   "记住用户偏好",
		"workClientConfig": `{"timeout":30}`,
		"branchCondJson":   "",
		"enableReflect":    true,
		"reflectPrompt":    "逐条复核",
		"reflectRole":      "审稿",
		"orderNo":          float64(2),
	}
	for k, v := range want {
		if got := ln[k]; got != v {
			t.Errorf("属性 %s 丢了：want=%v got=%v", k, v, got)
		}
	}
	if v, _ := ln["passScore"].(float64); v != 80 {
		t.Errorf("判定阈值没带上：%v", ln["passScore"])
	}
	if v, _ := ln["workConfigJson"].(string); !strings.Contains(v, "doc_write") {
		t.Errorf("工具白名单没带上：%v", v)
	}
	// branch 节点的分支规则必须整份留下，否则回放时选边会退化成默认出边。
	bl, _ := g.Nodes[2].Config[ReplayNodeConfigKey].(map[string]any)
	if v, _ := bl["branchCondJson"].(string); !strings.Contains(v, `"to":"n4"`) {
		t.Errorf("分支规则没带上：%v", v)
	}
	// 密钥不许因为「生成一条工作流」多一处明文落点。
	for _, i := range []int{0, 1} {
		cfg, _ := g.Nodes[i].Config[ReplayNodeConfigKey].(map[string]any)
		for _, k := range []string{"workModelJson", "reflectModelJson"} {
			if s, _ := cfg[k].(string); strings.Contains(s, "sk-super-secret") || strings.Contains(s, "sk-reflect-secret") {
				t.Errorf("节点 %d 的 %s 泄了明文 apiKey：%s", i, k, s)
			}
		}
	}
	// playbook 仍挂在入口节点，「经验」徽标与「应用到当前会话」不能因为改画布而失效。
	if _, ok := g.Nodes[0].Config[ExperienceConfigKey]; !ok {
		t.Fatal("入口节点没带 playbook")
	}
	if _, ok := g.Nodes[0].Config[ReplayMetaConfigKey]; !ok {
		t.Fatal("入口节点没带画布级元信息")
	}
	if g.Edges[3].Seq != 2 {
		t.Fatalf("出边 seq 丢了：%+v", g.Edges[3])
	}
}

func TestReplaySnapshotRoundTrip(t *testing.T) {
	snap := replayFixture()
	g, err := ExperienceReplayGraph(snap, replayPlaybook())
	if err != nil {
		t.Fatal(err)
	}
	wf := &Workflow{Name: "周报经验", WorkerID: "w2", Graph: g}
	back, err := ReplaySnapshotFromWorkflow(wf)
	if err != nil || back == nil {
		t.Fatalf("读不回回放快照：err=%v snap=%v", err, back)
	}
	if !IsReplayWorkflow(wf) || ReplayNodeCount(wf) != len(snap.Nodes) {
		t.Fatalf("回放判据不对：is=%v count=%d", IsReplayWorkflow(wf), ReplayNodeCount(wf))
	}
	if back.Mode != "strict" || back.LoopType != "standard" || back.MaxIterations != 24 {
		t.Fatalf("画布级元信息往返丢了：%+v", back)
	}
	if len(back.Nodes) != len(snap.Nodes) || len(back.Edges) != len(snap.Edges) {
		t.Fatalf("往返少东西：nodes=%d edges=%d", len(back.Nodes), len(back.Edges))
	}
	if back.Nodes[1].WorkSystemPrompt != "你是周报助手" || back.Nodes[1].PassScore != 80 ||
		back.Nodes[1].EnableReflect != true || back.Nodes[2].BranchCondJSON == "" {
		t.Fatalf("节点属性往返丢了：%+v", back.Nodes[1])
	}
	if back.Nodes[1].Type != loopdao.LoopNodeModel || strings.HasPrefix(back.Nodes[1].Type, ReplayTypePrefix) {
		t.Fatalf("回放给引擎的必须是无前缀原始类型，实际 %q", back.Nodes[1].Type)
	}
	if back.Edges[3].Seq != 2 || back.Edges[2].Seq != 1 {
		t.Fatalf("出边顺序往返丢了：%+v / %+v", back.Edges[2], back.Edges[3])
	}
	if got := ReplayTask(wf); got != "整理本周周报并导出成文档" {
		t.Fatalf("回放该用原任务原文，实际 %q", got)
	}
	// 换员工执行时节点 WorkerID 要跟着换，且不能污染快照本身（下一轮还能回放）。
	forWorker := back.ForWorker("w2")
	if forWorker.Nodes[0].WorkerID != "w2" || back.Nodes[0].WorkerID != "w1" {
		t.Fatalf("ForWorker 没深拷贝：new=%s old=%s", forWorker.Nodes[0].WorkerID, back.Nodes[0].WorkerID)
	}
}

func TestReplaySnapshotRejectsBrokenNodeAndIgnoresPlainGraph(t *testing.T) {
	// 手建的普通三节点画布不是回放画布，不能误判后把整轮执行改道。
	plain, err := ExperienceGraph(replayPlaybook())
	if err != nil {
		t.Fatal(err)
	}
	if snap, err := ReplaySnapshotFromWorkflow(&Workflow{Graph: plain}); err != nil || snap != nil {
		t.Fatalf("普通画布不该被当成回放画布：err=%v snap=%v", err, snap)
	}
	if IsReplayWorkflow(&Workflow{Graph: plain}) {
		t.Fatal("普通画布不该显示成可回放")
	}
	// 一个节点的属性坏了要整份报错，绝不跳过它继续跑（少了分支节点会静默走默认出边）。
	g, err := ExperienceReplayGraph(replayFixture(), replayPlaybook())
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes[1].Config[ReplayNodeConfigKey] = "{不是 JSON"
	if _, err := ReplaySnapshotFromWorkflow(&Workflow{Graph: g}); err == nil {
		t.Fatal("坏属性必须报错，不能沉默跳过")
	}
	// 边 seq 全 0（老画布 / 前端新连的线）要按出现顺序补齐。用一张干净图，
	// 上面那张已经故意弄坏了节点属性。
	g2, err := ExperienceReplayGraph(replayFixture(), replayPlaybook())
	if err != nil {
		t.Fatal(err)
	}
	g2.Edges = g2.Edges[:4]
	for i := range g2.Edges {
		g2.Edges[i].Seq = 0
	}
	snap, err := ReplaySnapshotFromWorkflow(&Workflow{Graph: g2})
	if err != nil || snap == nil {
		t.Fatalf("全 0 seq 应能补序：err=%v", err)
	}
	if snap.Edges[2].Seq != 1 || snap.Edges[3].Seq != 2 {
		t.Fatalf("补序不对：%+v / %+v", snap.Edges[2], snap.Edges[3])
	}
}
