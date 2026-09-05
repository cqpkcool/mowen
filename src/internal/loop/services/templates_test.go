package services_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// TestLoopTemplateGraphs 验证四种默认 agentloop 模板：
//  1. 各自 seeds 出预期节点数 / 边数 / 节点类型分布；
//  2. loop_type 列正确落库；
//  3. 每种模板都满足运行前静态校验 ValidateForRun（保证「切换类型 = 不同 agentloop」且可安全执行）。
func TestLoopTemplateGraphs(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	// worker_agentloop.worker_id 有外键 → 先建 workers 行。
	now := time.Now().UnixMilli()
	mkWorker := func(id, name string) {
		if _, e := db.Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)`, id, name, now, now); e != nil {
			t.Fatalf("insert worker %s: %v", id, e)
		}
	}

	type expect struct {
		loopType string
		nodes    int
		edges    int
		types    map[string]int
	}
	cases := []expect{
		{loopdao.LoopTypeStandard, 5, 5, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeSimple, 3, 2, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeReflection, 5, 5, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeJudge: 1, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypePlanExec, 6, 5, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 2, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1}},
	}
	for i, c := range cases {
		wid := "w" + strconv.Itoa(i)
		mkWorker(wid, "worker-"+wid)
		if err := loopdao.SeedAgentLoopOfType(db, wid, c.loopType, loopdao.WorkerConfig{}); err != nil {
			t.Fatalf("type %s seed error: %v", c.loopType, err)
		}
		g, ns, es, e := loopdao.ListLoopGraph(db, wid)
		if e != nil {
			t.Fatalf("type %s list graph: %v", c.loopType, e)
		}
		if g == nil {
			t.Fatalf("type %s: loop row nil", c.loopType)
		}
		if g.LoopType != c.loopType {
			t.Fatalf("type %s: LoopType=%q want %q", c.loopType, g.LoopType, c.loopType)
		}
		if len(ns) != c.nodes {
			t.Fatalf("type %s: nodes=%d want %d", c.loopType, len(ns), c.nodes)
		}
		if len(es) != c.edges {
			t.Fatalf("type %s: edges=%d want %d", c.loopType, len(es), c.edges)
		}
		got := map[string]int{}
		for _, n := range ns {
			got[n.Type]++
		}
		for typ, want := range c.types {
			if got[typ] != want {
				t.Fatalf("type %s: node type %s count=%d want %d (got=%v)", c.loopType, typ, got[typ], want, got)
			}
		}
		viol := services.ValidateForRun(g, ns, es)
		if len(viol) != 0 {
			t.Fatalf("type %s: ValidateForRun failed: %+v", c.loopType, viol)
		}
	}
}

// TestLoopTypeNormalize 验证未知/空类型回退 standard。
func TestLoopTypeNormalize(t *testing.T) {
	if loopdao.NormalizeLoopType("") != loopdao.LoopTypeStandard {
		t.Fatal("empty -> standard")
	}
	if loopdao.NormalizeLoopType("bogus") != loopdao.LoopTypeStandard {
		t.Fatal("bogus -> standard")
	}
	if loopdao.NormalizeLoopType(loopdao.LoopTypeReflection) != loopdao.LoopTypeReflection {
		t.Fatal("reflection stable")
	}
	if !loopdao.IsValidLoopType(loopdao.LoopTypePlanExec) {
		t.Fatal("plan-execute valid")
	}
	if loopdao.IsValidLoopType("nope") {
		t.Fatal("nope invalid")
	}
}

// TestSeedCopiesWorkerConfig 验证「加载默认画布」时，worker 的对应配置项被复制到节点的干活配置：
//  1. standard 模板的 model 节点默认复用 worker 的角色/提示词/模式/模型/记忆/用户记忆/客户配置；
//  2. plan-execute 模板显式设置的角色/提示词（规划者/执行者）保留，不被 worker 覆盖，
//     但 worker 的模型配置等仍被拷贝进去。
func TestSeedCopiesWorkerConfig(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	mkWorker := func(id string) {
		now := time.Now().UnixMilli()
		mc := `{"provider":"openai","model":"gpt-4"}`
		mem := `{"window":10}`
		cfg := `{"tools":{"disabled":["x"]},"skills":{"disabled":["y"]}}`
		if _, e := db.Exec(`INSERT INTO workers(id,name,role,system_prompt,mode,model_config,memory_config,config,user_memory,client_config,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, id, "W角色", "W提示词", "plan", mc, mem, cfg, "W用户记忆", "W客户配置", now, now); e != nil {
			t.Fatalf("insert worker %s: %v", id, e)
		}
	}
	wc := loopdao.WorkerConfig{
		Role:         "W角色",
		SystemPrompt: "W提示词",
		Mode:         "plan",
		ModelConfig:  `{"provider":"openai","model":"gpt-4"}`,
		MemoryConfig: `{"window":10}`,
		Config:       `{"tools":{"disabled":["x"]},"skills":{"disabled":["y"]}}`,
		UserMemory:   "W用户记忆",
		ClientConfig: "W客户配置",
	}

	// 1) standard：model 节点应继承 worker 全部对应配置。
	mkWorker("wc_std")
	if err := loopdao.SeedAgentLoopOfType(db, "wc_std", loopdao.LoopTypeStandard, wc); err != nil {
		t.Fatal(err)
	}
	_, ns, _, e := loopdao.ListLoopGraph(db, "wc_std")
	if e != nil {
		t.Fatal(e)
	}
	var model *loopdao.LoopNode
	for _, n := range ns {
		if n.Type == loopdao.LoopNodeModel {
			model = n
		}
	}
	if model == nil {
		t.Fatal("standard: no model node")
	}
	if model.WorkRole != "W角色" {
		t.Fatalf("standard model.WorkRole=%q want W角色", model.WorkRole)
	}
	if model.WorkSystemPrompt != "W提示词" {
		t.Fatalf("standard model.WorkSystemPrompt=%q want W提示词", model.WorkSystemPrompt)
	}
	if model.WorkMode != "plan" {
		t.Fatalf("standard model.WorkMode=%q want plan", model.WorkMode)
	}
	if model.WorkModelJSON != wc.ModelConfig {
		t.Fatalf("standard model.WorkModelJSON=%q want %q", model.WorkModelJSON, wc.ModelConfig)
	}
	if model.WorkMemoryConfigJSON != wc.MemoryConfig {
		t.Fatalf("standard model.WorkMemoryConfigJSON=%q want %q", model.WorkMemoryConfigJSON, wc.MemoryConfig)
	}
	if model.WorkConfigJSON != wc.Config {
		t.Fatalf("standard model.WorkConfigJSON=%q want %q", model.WorkConfigJSON, wc.Config)
	}
	if model.WorkUserMemory != "W用户记忆" || model.WorkClientConfig != "W客户配置" {
		t.Fatalf("standard model user/client memory not copied: %q / %q", model.WorkUserMemory, model.WorkClientConfig)
	}

	// 2) plan-execute：模板角色保留，worker 模型配置仍拷贝。
	mkWorker("wc_plan")
	if err := loopdao.SeedAgentLoopOfType(db, "wc_plan", loopdao.LoopTypePlanExec, wc); err != nil {
		t.Fatal(err)
	}
	_, ns2, _, e2 := loopdao.ListLoopGraph(db, "wc_plan")
	if e2 != nil {
		t.Fatal(e2)
	}
	var planNode *loopdao.LoopNode
	for _, n := range ns2 {
		if n.Type == loopdao.LoopNodeModel && n.TaskDesc == "规划" {
			planNode = n
		}
	}
	if planNode == nil {
		t.Fatal("plan-execute: no 规划 node")
	}
	if planNode.WorkRole != "规划者" {
		t.Fatalf("plan-execute plan.WorkRole=%q want 规划者 (模板值应保留)", planNode.WorkRole)
	}
	if planNode.WorkModelJSON != wc.ModelConfig {
		t.Fatalf("plan-execute plan.WorkModelJSON=%q want %q (worker 模型应拷贝)", planNode.WorkModelJSON, wc.ModelConfig)
	}

	// 3) Apply 应把节点空 / 仅 "{}" 的 workConfig 视为未提供，仍拷贝 worker 配置。
	//    修复：前端创建节点时若传入空对象，不应覆盖掉默认继承。
	emptyNode := &loopdao.LoopNode{WorkConfigJSON: "{}"}
	wc.Apply(emptyNode)
	if emptyNode.WorkConfigJSON != wc.Config {
		t.Fatalf("Apply 空 JSON workConfig 未继承 worker: got %q want %q", emptyNode.WorkConfigJSON, wc.Config)
	}
	nilNode := &loopdao.LoopNode{WorkConfigJSON: ""}
	wc.Apply(nilNode)
	if nilNode.WorkConfigJSON != wc.Config {
		t.Fatalf("Apply 空串 workConfig 未继承 worker: got %q want %q", nilNode.WorkConfigJSON, wc.Config)
	}
}
