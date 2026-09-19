package services_test

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// TestLoopTemplateGraphs 验证五种默认 agentloop 模板：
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
		{loopdao.LoopTypeReflection, 6, 7, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeJudge: 1, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypePlanExec, 6, 6, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 2, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeE2ETest, 7, 8, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeBranch: 2, loopdao.LoopNodeTools: 1, loopdao.LoopNodeE2E: 1, loopdao.LoopNodeEnd: 1}},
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

// TestApplyDerivesReflectFromWorkConfig 验证反思配置（角色/提示词/模型）的派生规则：
//  1. WorkerConfig 未显式给 Reflect* 时，自动从同组干活配置派生——这是 worker 创建路径
//     （WorkersDao.Create）的默认形态，曾因漏填导致种子节点反思模型为空、judge 节点回落全局默认模型；
//  2. 显式给了 Reflect* 时优先使用，支持「换模型/换角色再审」；
//  3. 节点自身已设置时不覆盖。
func TestApplyDerivesReflectFromWorkConfig(t *testing.T) {
	wc := loopdao.WorkerConfig{
		Role:          "W角色",
		SystemPrompt:  "W提示词",
		Mode:          "plan",
		ModelConfig:   `{"provider":"openai","model":"gpt-4","apiKey":"sk-plain"}`,
		MemoryConfig:  `{"window":10}`,
		Config:        `{"tools":{"disabled":["x"]}}`,
		UserMemory:    "W用户记忆",
		ClientConfig:  "W客户配置",
		// 刻意不填 ReflectRole / ReflectPrompt / ReflectModel。
	}

	// 1) 派生：反思配置 = worker 的干活配置。
	n := &loopdao.LoopNode{}
	wc.Apply(n)
	if n.ReflectRole != "W角色" {
		t.Fatalf("ReflectRole=%q want W角色 (应从 Role 派生)", n.ReflectRole)
	}
	if n.ReflectPrompt != "W提示词" {
		t.Fatalf("ReflectPrompt=%q want W提示词 (应从 SystemPrompt 派生)", n.ReflectPrompt)
	}
	if n.ReflectModelJSON != wc.ModelConfig {
		t.Fatalf("ReflectModelJSON=%q want %q (应从 ModelConfig 派生，含明文 apiKey)", n.ReflectModelJSON, wc.ModelConfig)
	}
	// 干活模型本身也应复制，两者一致。
	if n.WorkModelJSON != wc.ModelConfig {
		t.Fatalf("WorkModelJSON=%q want %q", n.WorkModelJSON, wc.ModelConfig)
	}

	// 2) 显式反思配置优先（换模型/换角色再审）。
	wc2 := wc
	wc2.ReflectRole = "审查员"
	wc2.ReflectPrompt = "请审查"
	wc2.ReflectModel = `{"provider":"anthropic","model":"claude"}`
	n2 := &loopdao.LoopNode{}
	wc2.Apply(n2)
	if n2.ReflectRole != "审查员" || n2.ReflectPrompt != "请审查" {
		t.Fatalf("显式反思配置未生效: role=%q prompt=%q", n2.ReflectRole, n2.ReflectPrompt)
	}
	if n2.ReflectModelJSON != wc2.ReflectModel {
		t.Fatalf("ReflectModelJSON=%q want %q", n2.ReflectModelJSON, wc2.ReflectModel)
	}
	// 干活配置不受反思配置影响。
	if n2.WorkModelJSON != wc.ModelConfig {
		t.Fatalf("WorkModelJSON 被反思配置污染: %q", n2.WorkModelJSON)
	}

	// 3) 节点已设置的值不被覆盖。
	n3 := &loopdao.LoopNode{ReflectRole: "节点审查员", ReflectPrompt: "节点提示词", ReflectModelJSON: `{"model":"node"}`}
	wc.Apply(n3)
	if n3.ReflectRole != "节点审查员" || n3.ReflectPrompt != "节点提示词" || n3.ReflectModelJSON != `{"model":"node"}` {
		t.Fatalf("节点显式反思配置被覆盖: %+v", n3)
	}
}

// TestSeedE2EDefaultToolWhitelist 验证「E2E 测试节点」seeds 时即自带工具白名单：
//  1. E2E 节点的 WorkRole 为「E2E测试专家」；
//  2. 其 WorkConfigJSON 含 tools.enabled=true 且 tools.selected 为白名单（selected 语义，不是 disabled 黑名单）；
//  3. selected 与 loop/dao.E2EDefaultToolNames 完全一致（精确集合，不多不少）；
//  4. 即便 worker 全量启用工具（enabled:true），E2E 节点也只暴露白名单内的工具，
//     证明是「节点级白名单覆盖」而非「继承 worker 全量」——这正是「默认选中测试节点应使用的工具」的落地点。
func TestSeedE2EDefaultToolWhitelist(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	now := time.Now().UnixMilli()
	mc := `{"provider":"openai","model":"gpt-4"}`
	// worker 全量启用工具（enabled:true 表示所有内置工具可用），用于反证 E2E 节点不会继承全量。
	workerCfg := `{"tools":{"enabled":true}}`
	if _, e := db.Exec(`INSERT INTO workers(id,name,role,system_prompt,mode,model_config,config,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		"w_e2e", "w-e2e", "W角色", "W提示词", "plan", mc, workerCfg, now, now); e != nil {
		t.Fatalf("insert worker: %v", e)
	}
	wc := loopdao.WorkerConfig{Role: "W角色", SystemPrompt: "W提示词", Mode: "plan", ModelConfig: mc, Config: workerCfg}
	if err := loopdao.SeedAgentLoopOfType(db, "w_e2e", loopdao.LoopTypeE2ETest, wc); err != nil {
		t.Fatal(err)
	}
	_, ns, _, e := loopdao.ListLoopGraph(db, "w_e2e")
	if e != nil {
		t.Fatal(e)
	}
	var e2e *loopdao.LoopNode
	for _, n := range ns {
		if n.Type == loopdao.LoopNodeE2E {
			e2e = n
		}
	}
	if e2e == nil {
		t.Fatal("e2e 模板无 e2e 节点")
	}
	if e2e.WorkRole != "E2E测试专家" {
		t.Fatalf("e2e.WorkRole=%q want E2E测试专家", e2e.WorkRole)
	}
	if e2e.WorkConfigJSON == "" || e2e.WorkConfigJSON == "{}" {
		t.Fatalf("e2e.WorkConfigJSON 为空，未注入默认工具白名单: %q", e2e.WorkConfigJSON)
	}
	var cfg struct {
		Tools struct {
			Enabled  bool     `json:"enabled"`
			Selected []string `json:"selected"`
			Disabled []string `json:"disabled"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(e2e.WorkConfigJSON), &cfg); err != nil {
		t.Fatalf("解析 e2e.WorkConfigJSON 失败: %v (raw=%s)", err, e2e.WorkConfigJSON)
	}
	if !cfg.Tools.Enabled {
		t.Fatalf("e2e tools.enabled 应为 true，实际 %v", cfg.Tools.Enabled)
	}
	if len(cfg.Tools.Selected) == 0 {
		t.Fatal("e2e tools.selected 为空，未默认选中测试节点应使用的工具")
	}
	if len(cfg.Tools.Disabled) != 0 {
		t.Fatalf("e2e 应使用 selected 白名单语义，不应出现 disabled 黑名单: %v", cfg.Tools.Disabled)
	}
	// 精确集合相等：selected 与 E2EDefaultToolNames 一一对应（不多选、不漏选）。
	want := map[string]bool{}
	for _, n := range loopdao.E2EDefaultToolNames {
		want[n] = true
	}
	if len(cfg.Tools.Selected) != len(want) {
		t.Fatalf("e2e selected 数量=%d want %d (可能漏选/多选)", len(cfg.Tools.Selected), len(want))
	}
	for _, s := range cfg.Tools.Selected {
		if !want[s] {
			t.Fatalf("e2e selected 含非默认工具 %q", s)
		}
	}
	// 反证：worker 全量启用，E2E 节点不应简单继承 worker 的 config（白名单限制必须生效）。
	if e2e.WorkConfigJSON == workerCfg {
		t.Fatalf("e2e 节点未覆盖 worker 默认工具配置，白名单限制失效（workConfig=%s）", e2e.WorkConfigJSON)
	}
}

// TestSeedCopiesReflectModel 端到端：创建 worker 的路径（不传 Reflect*）seeds 出的
// judge 节点必须带上 worker 的模型配置（含明文 apiKey），否则判定节点会因无密钥而鉴权失败。
func TestSeedCopiesReflectModel(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	now := time.Now().UnixMilli()
	mc := `{"provider":"openai","model":"gpt-4","apiKey":"sk-plain-key-1234"}`
	if _, e := db.Exec(`INSERT INTO workers(id,name,role,system_prompt,mode,model_config,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`,
		"w_ref", "w-ref", "审查角色", "审查提示词", "plan", mc, now, now); e != nil {
		t.Fatalf("insert worker: %v", e)
	}
	// 模拟 WorkersDao.Create 的调用形态：只给干活配置，不给 Reflect*。
	wc := loopdao.WorkerConfig{Role: "审查角色", SystemPrompt: "审查提示词", Mode: "plan", ModelConfig: mc}
	if err := loopdao.SeedAgentLoopOfType(db, "w_ref", loopdao.LoopTypeReflection, wc); err != nil {
		t.Fatal(err)
	}
	_, ns, _, e := loopdao.ListLoopGraph(db, "w_ref")
	if e != nil {
		t.Fatal(e)
	}
	var judge *loopdao.LoopNode
	for _, n := range ns {
		if n.Type == loopdao.LoopNodeJudge {
			judge = n
		}
	}
	if judge == nil {
		t.Fatal("reflection 模板无 judge 节点")
	}
	if judge.ReflectModelJSON != mc {
		t.Fatalf("judge.ReflectModelJSON=%q want %q (反思模型应复制 worker 使用的模型)", judge.ReflectModelJSON, mc)
	}
	if judge.ReflectPrompt != "审查提示词" {
		t.Fatalf("judge.ReflectPrompt=%q want 审查提示词", judge.ReflectPrompt)
	}
	if judge.WorkModelJSON != mc {
		t.Fatalf("judge.WorkModelJSON=%q want %q", judge.WorkModelJSON, mc)
	}
}
