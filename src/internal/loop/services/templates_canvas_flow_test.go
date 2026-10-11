package services_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// 这一组是「画布流程矩阵」（engine_canvas_matrix_test.go）测出的三条红格的**结构侧**契约。
//
// 矩阵测的是行为（跑一遍看走哪条边、烧几次调用），这里钉的是拓扑（边的求值顺序、节点的工具开关）：
// 行为测试能发现「闸不生效」，但报不出「是哪条边把它遮蔽了」；拓扑契约反过来——改错一行顺序
// 立刻红，且红话说得清。两者一起才封住：只留拓扑会漏掉引擎侧的行为漂移，只留矩阵要人读日志。

// cmSeedGraph 播种一张指定类型的出厂画布，返回其节点与边（每个用例一份独立临时库）。
func cmSeedGraph(t *testing.T, loopType string) ([]*loopdao.LoopNode, []*loopdao.LoopEdge) {
	t.Helper()
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	db := ds.DB()
	const wid = "w_tpl"
	now := time.Now().UnixMilli()
	if _, e := db.Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)`, wid, wid, now, now); e != nil {
		t.Fatalf("insert worker: %v", e)
	}
	if err := loopdao.SeedAgentLoopOfType(db, wid, loopType, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	_, ns, es, err := loopdao.ListLoopGraph(db, wid)
	if err != nil {
		t.Fatal(err)
	}
	return ns, es
}

// TestReflectionCapEdgeOutranksToolEdge 钉死 reflection 的收敛顺序：
// 「连败达 3 轮 → end」必须排在「有工具调用 → tools」**之前**。
//
// 出厂拓扑原来把 tools 边放在 seq=1，于是模型每轮都挂工具时，那道 Reflexion 收敛兜底被永久遮蔽：
// 实测连败到全局调用上限才停（40 次调用 / 97 次节点执行）。修好后同一格 6 次调用 / 14 次执行自收敛。
// 引擎按「出边 seq 升序 × 指向该边的规则首条命中」选路（见 engine_branch.go），
// 所以**同一目标边内部的规则无法互相比优先级**——只有边能排序。这条契约因此同时钉两处：
// 出边 seq、以及规则清单里的先后。
func TestReflectionCapEdgeOutranksToolEdge(t *testing.T) {
	ns, es := cmSeedGraph(t, loopdao.LoopTypeReflection)
	var branch, model, tools, end, judge *loopdao.LoopNode
	for _, n := range ns {
		switch n.Type {
		case loopdao.LoopNodeBranch:
			branch = n
		case loopdao.LoopNodeModel:
			model = n
		case loopdao.LoopNodeTools:
			tools = n
		case loopdao.LoopNodeEnd:
			end = n
		case loopdao.LoopNodeJudge:
			judge = n
		}
	}
	if branch == nil || model == nil || tools == nil || end == nil || judge == nil {
		t.Fatalf("reflection 模板缺节点：branch=%v model=%v tools=%v end=%v judge=%v", branch, model, tools, end, judge)
	}

	seqOf := map[string]int{}
	for _, e := range es {
		if e.FromNode == branch.ID {
			seqOf[e.ToNode] = e.Seq
		}
	}
	if len(seqOf) != 3 {
		t.Fatalf("[判定分流] 应有 3 条出边（end / tools / model 回环），实际 %d 条", len(seqOf))
	}
	if !(seqOf[end.ID] < seqOf[tools.ID] && seqOf[tools.ID] < seqOf[model.ID]) {
		t.Fatalf("出边顺序必须是 end(%d) < tools(%d) < model(%d)：连败闸要先于「有工具」判定，"+
			"否则它会永久遮蔽收敛兜底", seqOf[end.ID], seqOf[tools.ID], seqOf[model.ID])
	}

	var cond struct {
		Rules []struct {
			Type    string `json:"type"`
			Of      string `json:"of"`
			Verdict string `json:"verdict"`
			Op      string `json:"op"`
			Max     int    `json:"max"`
			To      string `json:"to"`
		} `json:"rules"`
		Default string `json:"default"`
	}
	if err := json.Unmarshal([]byte(branch.BranchCondJSON), &cond); err != nil {
		t.Fatalf("解析 branchCondJSON 失败: %v (raw=%s)", err, branch.BranchCondJSON)
	}
	if len(cond.Rules) != 3 {
		t.Fatalf("期望 3 条规则（连败→end / 有工具→tools / 判负未达上限→model），实际 %d 条：%s", len(cond.Rules), branch.BranchCondJSON)
	}
	cap0 := cond.Rules[0]
	if cap0.Type != "count" || cap0.Of != "attempts" || cap0.Op != "ge" || cap0.Verdict != "fail" || cap0.To != end.ID {
		t.Fatalf("首条规则必须是「judge 连败≥上限 → end」，实际 %+v", cap0)
	}
	if cap0.Max != 3 {
		t.Fatalf("连败上限应为 dao 里的 maxReflectionRounds=3，实际 %d", cap0.Max)
	}
	if r := cond.Rules[1]; r.Type != "toolcalls" || r.To != tools.ID {
		t.Fatalf("第二条规则必须是 toolcalls:any→[执行工具]（调用不因判负而蒸发），实际 %+v", r)
	}
	if r := cond.Rules[2]; r.Type != "count" || r.Op != "lt" || r.To != model.ID {
		t.Fatalf("第三条规则必须是「判负且未达上限 → 回 model 重做」，实际 %+v", r)
	}
	// pass 不单列：它落在 default 上。单列会把「通过但仍挂着的工具调用」抢去 end。
	if cond.Default != end.ID {
		t.Fatalf("default 应指向 end（判负达上限交出当前最好结果 / 判定通过），实际 %s", cond.Default)
	}
	for i, r := range cond.Rules {
		if r.Type == "judge" {
			t.Fatalf("规则 %d 又出现了 judge:verdict 单列规则，它会抢走「通过但还有工具待执行」那一轮", i)
		}
	}
}

// cmHasNodeOf 画布上是否存在某类节点。
func cmHasNodeOf(ns []*loopdao.LoopNode, nodeType string) bool {
	for _, n := range ns {
		if n.Type == nodeType {
			return true
		}
	}
	return false
}

// TestNoToolNodeCanvasDisablesModelTools 钉死「图上没有 [执行工具] 节点 ⇒ 干活节点必须关工具」。
//
// 不关的后果实测过：worker 的工具集照旧下发 → 模型真的产出 write_file → 画布上没人接 →
// 调用原地蒸发，run 照样以 done 收尾（simple 4 格 + peer-debate 4 格）。
// 这是**画布级不变量**，比逐模板点名强：新增模板若忘了挂 tools 节点，这里立刻红。
func TestNoToolNodeCanvasDisablesModelTools(t *testing.T) {
	for _, loopType := range []string{
		loopdao.LoopTypeSimple, loopdao.LoopTypePeer, loopdao.LoopTypeCodeAct,
	} {
		t.Run(loopType, func(t *testing.T) {
			ns, _ := cmSeedGraph(t, loopType)
			if cmHasNodeOf(ns, loopdao.LoopNodeTools) {
				t.Fatalf("%s 画布上有 [执行工具] 节点，本契约只覆盖无工具画布（该模板已改拓扑？）", loopType)
			}
			var got int
			for _, n := range ns {
				if n.Type != loopdao.LoopNodeModel {
					continue
				}
				got++
				if !toolsDisabledBy(n.WorkConfigJSON) {
					t.Fatalf("%s 的模型节点 %s 没关工具（workConfig=%s）：模型会产出无人执行的 write_file",
						loopType, n.TaskDesc, n.WorkConfigJSON)
				}
			}
			if got == 0 {
				t.Fatalf("%s 画布上找不到模型节点，本用例失去意义", loopType)
			}
		})
	}
}

// TestPeerSpeakersKeepTheirTurnLabel 钉住 peer-debate 的一处易失点：
// workConfig 是**整份覆盖**，加 tools 键时若漏掉 speaker，DialogState 的角色轮转说明就静默失效，
// 提案者/批评者会退化成「同一个人在自问自答」（架构 6 的头号易失效点）。
func TestPeerSpeakersKeepTheirTurnLabel(t *testing.T) {
	ns, _ := cmSeedGraph(t, loopdao.LoopTypePeer)
	var speakers []string
	for _, n := range ns {
		if n.Type != loopdao.LoopNodeModel {
			continue
		}
		if !toolsDisabledBy(n.WorkConfigJSON) {
			t.Fatalf("讨论节点 %s 没关工具（workConfig=%s）", n.TaskDesc, n.WorkConfigJSON)
		}
		var cfg struct {
			Speaker string `json:"speaker"`
		}
		if err := json.Unmarshal([]byte(n.WorkConfigJSON), &cfg); err != nil {
			t.Fatalf("解析 %s 的 workConfig 失败: %v (raw=%s)", n.TaskDesc, err, n.WorkConfigJSON)
		}
		if cfg.Speaker == "" {
			t.Fatalf("讨论节点 %s 丢了 speaker（workConfig=%s）：轮转说明不再注入，两个角色会互相附和", n.TaskDesc, n.WorkConfigJSON)
		}
		speakers = append(speakers, cfg.Speaker)
	}
	if len(speakers) != 2 {
		t.Fatalf("peer-debate 应有 2 个讨论角色，实际 %d", len(speakers))
	}
	if speakers[0] == speakers[1] {
		t.Fatalf("两个讨论角色的 speaker 重名（%v）：DialogState 分不清谁在说话", speakers)
	}
}

// toolsDisabledBy 判定该节点的 workConfig 是否显式关掉了工具能力。
//
// 口径与生产一致（default_agent_capability.go：工具「未配置或显式 true」才算开）：
// 只有 tools.enabled=false 才算关。其余一律算开。
func toolsDisabledBy(workConfigJSON string) bool {
	var cfg struct {
		Tools *struct {
			Enabled *bool `json:"enabled"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(workConfigJSON), &cfg); err != nil || cfg.Tools == nil || cfg.Tools.Enabled == nil {
		return false
	}
	return !*cfg.Tools.Enabled
}
