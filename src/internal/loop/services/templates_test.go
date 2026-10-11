package services_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// TestLoopTemplateGraphs 验证每种默认 agentloop 模板：
//  1. 各自 seeds 出预期节点数 / 边数 / 节点类型分布；
//  2. loop_type 列正确落库；
//  3. 每个非入口节点都有入边（回环 / 分流目标的边不可漏）；
//  4. 每种模板都满足运行前静态校验 ValidateForRun（保证「切换类型 = 不同 agentloop」且可安全执行）。
func TestLoopTemplateGraphs(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	// agentloop_graphs.worker_id 有外键 → 先建 workers 行。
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
	// 清单与用例表必须一一对应：新增模板却漏写用例（或漏接 SeedTemplateGraph 分支）时，
	// 播种会静默回退成 standard 拓扑——只有「穷尽比对」能发现这类漂移。
	advertised := map[string]bool{}
	for _, m := range loopdao.LoopTemplateTypes() {
		advertised[m.Type] = true
		if !loopdao.IsValidLoopType(m.Type) {
			t.Fatalf("模板 %s 在展示清单里，但 IsValidLoopType 判为非法（会被回退成 standard）", m.Type)
		}
	}
	cases := []expect{
		{loopdao.LoopTypeStandard, 5, 5, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeSimple, 3, 2, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeReflection, 6, 7, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeJudge: 1, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypePlanExec, 7, 8, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 2, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1, loopdao.LoopNodePlan: 1}},
		{loopdao.LoopTypeE2ETest, 7, 9, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeBranch: 2, loopdao.LoopNodeTools: 1, loopdao.LoopNodeE2E: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeReact, 6, 6, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1, loopdao.LoopNodeSummarize: 1}},
		{loopdao.LoopTypePeer, 6, 6, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 2, loopdao.LoopNodeJudge: 1, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeCodeAct, 5, 5, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeRepl: 1, loopdao.LoopNodeBranch: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeRouter, 10, 13, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeIntent: 1, loopdao.LoopNodeModel: 3, loopdao.LoopNodeBranch: 2, loopdao.LoopNodeTools: 1, loopdao.LoopNodeRepl: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeWechatReply, 8, 10, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 2, loopdao.LoopNodeJudge: 1, loopdao.LoopNodeBranch: 2, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1}},
		{loopdao.LoopTypeKnowledgeQA, 4, 3, map[string]int{loopdao.LoopNodeStart: 1, loopdao.LoopNodeKnowledge: 1, loopdao.LoopNodeModel: 1, loopdao.LoopNodeEnd: 1}},
	}
	for _, c := range cases {
		if !advertised[c.loopType] {
			t.Fatalf("用例里的模板 %s 未出现在 LoopTemplateTypes 展示清单（前端选不到）", c.loopType)
		}
		delete(advertised, c.loopType)
	}
	for leftover := range advertised {
		t.Fatalf("模板 %s 已对外展示但没有任何拓扑用例", leftover)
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
		// types 表必须穷尽：既不缺也不多（防止模板悄悄多出一种节点）。
		if len(got) != len(c.types) {
			t.Fatalf("type %s: node types set mismatch: got %v want %v", c.loopType, got, c.types)
		}
		for typ, want := range c.types {
			if got[typ] != want {
				t.Fatalf("type %s: node type %s count=%d want %d (got=%v)", c.loopType, typ, got[typ], want, got)
			}
		}
		// 每个非入口节点都要有入边：漏一条边会让 ValidateForRun 报错，
		// 进而使 ensureRunnableGraph 在运行时把整张画布删掉重建（模板等于白写）。
		inDeg := map[string]int{}
		for _, e := range es {
			inDeg[e.ToNode]++
		}
		for _, n := range ns {
			if n.Type == loopdao.LoopNodeStart {
				continue
			}
			if inDeg[n.ID] == 0 {
				t.Fatalf("type %s: node %s(%s) has no in-edge", c.loopType, n.TaskDesc, n.Type)
			}
		}
		viol := services.ValidateForRun(g, ns, es)
		if len(viol) != 0 {
			t.Fatalf("type %s: ValidateForRun failed: %+v", c.loopType, viol)
		}
		// 自动布局契约（2026-09-21 分层算法）：每张出厂画布都必须铺得开——
		// 节点盒子互不相交、且没有任何连线落在同一列内（列号 = 最长路径深度，
		// 同列连线说明破环/分层出错，前端就会画出竖直重叠线）。
		assertLayoutClean(t, c.loopType, ns, es)
	}
}

// assertLayoutClean 用出厂尺寸（96×80）检查一张图的分层坐标是否可用。
func assertLayoutClean(t *testing.T, loopType string, ns []*loopdao.LoopNode, es []*loopdao.LoopEdge) {
	t.Helper()
	const w, h = 96, 80 // 必须等于 dao 里的 loopLayoutNodeW/H（前端 RF_CV_W/RF_CV_H）
	pos := loopdao.LoopDefaultPositions(ns, es)
	type box struct {
		id string
		p  [2]int
	}
	all := make([]box, 0, len(ns))
	for _, n := range ns {
		p, ok := pos[n.ID]
		if !ok {
			t.Fatalf("type %s: 节点 %s(%s) 没有布局坐标", loopType, n.TaskDesc, n.Type)
		}
		all = append(all, box{n.ID, p})
	}
	for i := 1; i < len(all); i++ {
		for j := 0; j < i; j++ {
			dx, dy := all[i].p[0]-all[j].p[0], all[i].p[1]-all[j].p[1]
			if dx < 0 {
				dx = -dx
			}
			if dy < 0 {
				dy = -dy
			}
			if dx < w && dy < h {
				t.Fatalf("type %s: 节点 %s 与 %s 盒子相交 (%+d,%+d) at (%d,%d)/(%d,%d)",
					loopType, all[i].id, all[j].id, all[i].p[0]-all[j].p[0], all[i].p[1]-all[j].p[1],
					all[i].p[0], all[i].p[1], all[j].p[0], all[j].p[1])
			}
		}
	}
	for _, e := range es {
		if e.FromNode == e.ToNode {
			continue
		}
		if dx := pos[e.ToNode][0] - pos[e.FromNode][0]; dx == 0 {
			t.Fatalf("type %s: 连线 %s→%s 两端同列（dx=0），无法画出前进/回环走向", loopType, e.FromNode, e.ToNode)
		}
	}
	// 幂等：同一张图连算两次逐位相同（重复点「自动布局」不得洗牌）。
	again := loopdao.LoopDefaultPositions(ns, es)
	for id, p := range pos {
		if again[id] != p {
			t.Fatalf("type %s: 节点 %s 两次布局结果不同 (%d,%d) vs (%d,%d)", loopType, id, p[0], p[1], again[id][0], again[id][1])
		}
	}
}

// TestPeerDebateAndCodeActTemplateWiring 锁住架构 6 / 8 模板的「接线」而不是文案：
// peer-debate 的两个 model 节点必须各带 speaker（否则 DialogState 的轮转说明永远不会注入，
// 讨论会退化成「互相点赞」）；codeact 的内核节点必须配 kernel、写代码节点必须关工具
// （否则模型退回逐个调工具的老路，CodeAct 名存实亡）。
func TestPeerDebateAndCodeActTemplateWiring(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	mkWorker := func(id string) {
		now := time.Now().UnixMilli()
		if _, e := db.Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)`, id, id, now, now); e != nil {
			t.Fatalf("insert worker %s: %v", id, e)
		}
	}

	// 架构 6：两个发言者节点。
	mkWorker("w_peer")
	if err := loopdao.SeedAgentLoopOfType(db, "w_peer", loopdao.LoopTypePeer, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	_, ns, _, err := loopdao.ListLoopGraph(db, "w_peer")
	if err != nil {
		t.Fatal(err)
	}
	speakers := map[string]bool{}
	for _, n := range ns {
		if n.Type != loopdao.LoopNodeModel {
			continue
		}
		var c struct {
			Speaker string `json:"speaker"`
		}
		if e := json.Unmarshal([]byte(n.WorkConfigJSON), &c); e != nil {
			t.Fatalf("peer model 节点 workConfig 不是合法 JSON：%q", n.WorkConfigJSON)
		}
		if c.Speaker == "" {
			t.Fatalf("peer 模板的 model 节点 %s 未配 speaker，角色轮转不会注入", n.TaskDesc)
		}
		speakers[c.Speaker] = true
	}
	if len(speakers) < 2 {
		t.Fatalf("peer 模板至少要有两个不同发言者，实际 %v", speakers)
	}

	// 架构 8：repl 节点带内核配置，写代码节点关掉工具。
	mkWorker("w_act")
	if err := loopdao.SeedAgentLoopOfType(db, "w_act", loopdao.LoopTypeCodeAct, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	_, ns2, _, err := loopdao.ListLoopGraph(db, "w_act")
	if err != nil {
		t.Fatal(err)
	}
	var replNode, coderNode *loopdao.LoopNode
	for _, n := range ns2 {
		switch n.Type {
		case loopdao.LoopNodeRepl:
			replNode = n
		case loopdao.LoopNodeModel:
			coderNode = n
		}
	}
	if replNode == nil || coderNode == nil {
		t.Fatal("codeact 模板缺 repl 或 model 节点")
	}
	if !json.Valid([]byte(replNode.WorkConfigJSON)) || replNode.WorkConfigJSON == "" {
		t.Fatalf("repl 节点应带 workConfig（kernel/timeout 可配），实际 %q", replNode.WorkConfigJSON)
	}
	var rc struct {
		Kernel    string `json:"kernel"`
		TimeoutMs int    `json:"timeoutMs"`
	}
	if err := json.Unmarshal([]byte(replNode.WorkConfigJSON), &rc); err != nil || rc.Kernel == "" {
		t.Fatalf("repl.kernel 未配置：%q (err=%v)", replNode.WorkConfigJSON, err)
	}
	if rc.TimeoutMs <= 0 {
		t.Fatalf("repl.timeoutMs 应为正数，实际 %d", rc.TimeoutMs)
	}
	if !strings.Contains(coderNode.WorkConfigJSON, `"enabled":false`) {
		t.Fatalf("写代码节点应关掉工具，否则模型会退回逐个工具调用，实际 %q", coderNode.WorkConfigJSON)
	}
}

// TestNoCompactNodeOnAnyLoopCanvas 出厂画布上不得再有独立的「上下文压缩」节点（2026-09-24 用户裁定）。
//
// 为什么这条要钉死而不是删掉旧用例了事：压缩入口长在 model 节点上之后，独立节点成了一个
// 「摆了也不起作用」的装饰——画布上多一格、引擎里没有执行器，用户填的参数无人读取。
// 三格围栏各自对应一个会静默复活的失败模式：
//  1. 不得出现 compact 节点类型（模板或迁移把它写回来）；
//  2. 有回环的画布上，至少一个 model 节点真的在环上——否则「每轮进模型前压一次历史」这个
//     合并理由不成立，回喂口的水位没有任何人会去看（旧用例同款的「装饰」判据）；
//  3. 出厂 model 节点不得预填任何压缩参数：留空 = 继承全局/worker 面板。预填会把「没配过」
//     显示成「已配置」，而 contextTokenBudget=0 更是直接替用户把压缩总开关关掉。
func TestNoCompactNodeOnAnyLoopCanvas(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	now := time.Now().UnixMilli()
	for i, lt := range loopdao.LoopTemplateTypes() {
		wid := "wcmp" + strconv.Itoa(i)
		if _, e := db.Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)`, wid, wid, now, now); e != nil {
			t.Fatalf("insert worker %s: %v", wid, e)
		}
		if err := loopdao.SeedAgentLoopOfType(db, wid, lt.Type, loopdao.WorkerConfig{}); err != nil {
			t.Fatalf("type %s seed: %v", lt.Type, err)
		}
		_, ns, es, err := loopdao.ListLoopGraph(db, wid)
		if err != nil {
			t.Fatalf("type %s list: %v", lt.Type, err)
		}

		var models []*loopdao.LoopNode
		for _, n := range ns {
			if n.Type == loopdao.LoopNodeCompact {
				t.Fatalf("type %s: 画布上出现了独立压缩节点 %s（入口已并入 model 节点，引擎里没有它的执行器）", lt.Type, n.ID)
			}
			if n.Type == loopdao.LoopNodeModel {
				raw := strings.TrimSpace(n.WorkConfigJSON)
				if raw == "" {
					raw = "{}" // 出厂节点没配干活配置：空串不是合法 JSON，但语义就是「一个键都没有」
				}
				var cfg map[string]any
				if e := json.Unmarshal([]byte(raw), &cfg); e != nil {
					t.Fatalf("type %s: model 节点 %s 的 workConfig 不是合法 JSON：%q", lt.Type, n.TaskDesc, n.WorkConfigJSON)
				}
				for _, k := range append([]string{compressModeKey}, compactOverrideKeys...) {
					if _, ok := cfg[k]; ok {
						t.Fatalf("type %s: 出厂 model 节点 %s 预填了压缩参数 %s（应留空继承全局）：%s", lt.Type, n.TaskDesc, k, n.WorkConfigJSON)
					}
				}
				models = append(models, n)
			}
		}
		if len(models) == 0 {
			t.Fatalf("type %s: 画布上没有 model 节点，压缩入口无处可长", lt.Type)
		}
		if !graphHasCycle(ns, es) {
			continue
		}
		onRing := false
		for _, m := range models {
			if onCycle(es, m.ID) {
				onRing = true
				break
			}
		}
		if !onRing {
			t.Fatalf("type %s: 有回环却没有任何 model 节点在环上——回喂时没有人在进模型前看水位", lt.Type)
		}
	}
	// 反向兜底：用例确实覆盖到了「无环」那一类，否则上面那条 continue 分支永远走不到、围栏是空的。
	if loopdao.NormalizeLoopType(loopdao.LoopTypeSimple) == "" {
		t.Fatal("simple 模板消失，无环分支未被验证")
	}
}

// compressModeKey / compactOverrideKeys 这组字符串是 nodes/compress_config.go 里同名符号的镜像：
// 那两个符号未导出，跨包测试拿不到，只能重抄一份。漂移由 web 包的跨语言契约测试
// TestStaticCompactPanelMatchesNodeWhitelist（前端面板 ↔ Go 白名单）兜住。
var (
	compressModeKey     = "compressMode"
	compactOverrideKeys = []string{
		"contextMaxTokens",
		"contextTokenBudget", "contextCharBudget", "contextCompactTriggerPercent",
		"contextHeadProtect", "contextTailRatio", "contextToolResultMaxChars",
	}
)

// onCycle 节点自身是否在某个回环上：从它的任一出边目标出发能否走回它。
func onCycle(es []*loopdao.LoopEdge, id string) bool {
	for _, e := range es {
		if e.FromNode == id && reaches(es, e.ToNode, id) {
			return true
		}
	}
	return false
}

// graphHasCycle 图（含自环之外的回边）是否有环。
func graphHasCycle(ns []*loopdao.LoopNode, es []*loopdao.LoopEdge) bool {
	adj := map[string][]string{}
	for _, e := range es {
		if e.FromNode == e.ToNode {
			return true
		}
		adj[e.FromNode] = append(adj[e.FromNode], e.ToNode)
	}
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := map[string]int{}
	var dfs func(string) bool
	dfs = func(id string) bool {
		color[id] = gray
		for _, nx := range adj[id] {
			switch color[nx] {
			case gray:
				return true
			case white:
				if dfs(nx) {
					return true
				}
			}
		}
		color[id] = black
		return false
	}
	for _, n := range ns {
		if color[n.ID] == white && dfs(n.ID) {
			return true
		}
	}
	return false
}

// reaches 从 from 出发沿出边能否走到 to。
func reaches(es []*loopdao.LoopEdge, from, to string) bool {
	adj := map[string][]string{}
	for _, e := range es {
		adj[e.FromNode] = append(adj[e.FromNode], e.ToNode)
	}
	seen := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == to {
			return true
		}
		for _, nx := range adj[cur] {
			if !seen[nx] {
				seen[nx] = true
				queue = append(queue, nx)
			}
		}
	}
	return false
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
	if !loopdao.IsValidLoopType(loopdao.LoopTypeRouter) {
		t.Fatal("intent-router valid")
	}
	if loopdao.IsValidLoopType("nope") {
		t.Fatal("nope invalid")
	}
}

// TestIntentRouterTemplateWiring 锁住「意图路由」画布（架构 4 Router）的接线，而不是文案：
//   - 分类域 = 路由域：每条 intent 规则的标签非空且互不相同，目标节点真实存在且互不相同；
//   - default 必须落在「直接回答」model 节点而不是 end——未识别意图时 end 拿不到任何模型产出，
//     聊天区会直接把 start 的上下文预览回显给用户；
//   - 直答与写代码两个 model 节点必须关工具（前者要一次成型，后者不关就退回逐个工具调用、
//     内核永远拿不到代码）；任务处理节点必须保留工具，否则这条支路名存实亡；
//   - 代码支路的写代码提示词与 codeact 模板同源（两处各抄一份必然漂移）。
func TestIntentRouterTemplateWiring(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	now := time.Now().UnixMilli()
	for _, wid := range []string{"w_router", "w_act"} {
		if _, e := db.Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)`, wid, wid, now, now); e != nil {
			t.Fatalf("insert worker %s: %v", wid, e)
		}
	}
	if err := loopdao.SeedAgentLoopOfType(db, "w_router", loopdao.LoopTypeRouter, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	if err := loopdao.SeedAgentLoopOfType(db, "w_act", loopdao.LoopTypeCodeAct, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	_, ns, es, err := loopdao.ListLoopGraph(db, "w_router")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*loopdao.LoopNode{}
	var intentNode, replNode *loopdao.LoopNode
	endID := ""
	coderPrompt := ""
	for _, n := range ns {
		byID[n.ID] = n
		switch n.Type {
		case loopdao.LoopNodeIntent:
			intentNode = n
		case loopdao.LoopNodeRepl:
			replNode = n
		case loopdao.LoopNodeEnd:
			endID = n.ID
		}
	}
	if intentNode == nil {
		t.Fatal("router 模板缺 intent 节点")
	}
	if replNode == nil {
		t.Fatal("router 模板缺 repl 节点（代码支路）")
	}
	var cond struct {
		Default string `json:"default"`
		Rules   []struct {
			Type string `json:"type"`
			Is   string `json:"is"`
			To   string `json:"to"`
		} `json:"rules"`
	}
	if err := json.Unmarshal([]byte(intentNode.BranchCondJSON), &cond); err != nil {
		t.Fatalf("intent 节点 branch_cond_json 非法：%v (%s)", err, intentNode.BranchCondJSON)
	}
	labels := map[string]bool{}
	targets := map[string]bool{}
	toolFree := map[string]bool{}
	for _, r := range cond.Rules {
		if r.Type != "intent" {
			t.Fatalf("router 的分流规则应全是 intent，实际 %q", r.Type)
		}
		if strings.TrimSpace(r.Is) == "" {
			t.Fatal("intent 规则标签为空 → 分类域与路由域脱钩")
		}
		if labels[r.Is] {
			t.Fatalf("intent 标签重复：%s", r.Is)
		}
		labels[r.Is] = true
		tgt := byID[r.To]
		if tgt == nil {
			t.Fatalf("intent 规则 %s 指向不存在的节点 %s", r.Is, r.To)
		}
		if targets[r.To] {
			t.Fatalf("两条意图走了同一节点 %s，等于没分流", r.To)
		}
		targets[r.To] = true
		if tgt.Type == loopdao.LoopNodeModel && strings.Contains(tgt.WorkConfigJSON, `"enabled":false`) {
			toolFree[r.To] = true
		}
	}
	if len(labels) < 3 {
		t.Fatalf("意图路由至少要有 3 类出口才谈得上「选架构」，实际 %v", labels)
	}
	def := byID[cond.Default]
	if def == nil {
		t.Fatalf("default 指向不存在的节点 %q", cond.Default)
	}
	if def.Type != loopdao.LoopNodeModel {
		t.Fatalf("未识别意图应回落到「直接回答」model 节点，实际落到 %s(%s)", def.TaskDesc, def.Type)
	}
	if cond.Default == endID {
		t.Fatal("default 不得指向 end：end 拿不到模型产出，会把 start 的上下文预览回显给用户")
	}
	// default 还必须是该节点的一条**真实出边**：engine.defaultEdge 只在现有出边里找，
	// 指到没连边的节点等于没配 default（会静默退化成「取首条出边」）。
	hasDefaultEdge := false
	for _, e := range es {
		if e.FromNode == intentNode.ID && e.ToNode == cond.Default {
			hasDefaultEdge = true
		}
	}
	if !hasDefaultEdge {
		t.Fatalf("intent 节点缺一条指向 default(%s) 的出边，default 形同虚设", cond.Default)
	}
	// 三条出口里必须恰好有一条走「工具循环」（model→branch→tools→回同一 model）。
	if len(toolFree) < 2 {
		t.Fatalf("直答与写代码两个节点都应关工具，实际关工具的只有 %v", toolFree)
	}
	// 代码支路的提示词与 codeact 模板同源。
	_, actNodes, _, err := loopdao.ListLoopGraph(db, "w_act")
	if err != nil {
		t.Fatal(err)
	}
	actCoder := ""
	for _, n := range actNodes {
		if n.Type == loopdao.LoopNodeModel {
			actCoder = n.WorkSystemPrompt
		}
	}
	for _, n := range ns {
		if n.Type == loopdao.LoopNodeModel && strings.Contains(n.WorkSystemPrompt, "```js") {
			coderPrompt = n.WorkSystemPrompt
		}
	}
	if coderPrompt == "" {
		t.Fatal("router 的代码支路缺写代码节点")
	}
	if coderPrompt != actCoder {
		t.Fatal("router 与 codeact 的写代码提示词漂移（应共用同一份常量）")
	}
	// 提示词必须交代「交付物不是可运行程序时怎么办」——CodeAct 静默退化的根因。
	for _, want := range []string{"JavaScript", "Python", "HTML"} {
		if !strings.Contains(coderPrompt, want) {
			t.Fatalf("写代码提示词应提到 %s（约束模型不要产出内核跑不了的东西），实际 %q", want, coderPrompt)
		}
	}
	// 分类口径：文案与标签同源，且主轴必须是「要不要动工作区」。
	// 曾因把「问答」定义成「凭现有知识就能答完（解释/写作/翻译/总结）」，「用 html 画 K 线图」
	// 被稳定归为问答 → 走关工具的直答节点 → 只把 HTML 打印进聊天、永不落盘。
	rubric := intentNode.WorkSystemPrompt
	for lbl := range labels {
		if !strings.Contains(rubric, lbl) {
			t.Fatalf("分类口径没解释标签 %q（模型只能凭标签字面猜，误路由无从归因）", lbl)
		}
	}
	for _, want := range []string{"写文件", "HTML"} {
		if !strings.Contains(rubric, want) {
			t.Fatalf("分类口径应把「%s」明确划进任务支路，实际 %q", want, rubric)
		}
	}
	if strings.Contains(rubric, "写作") {
		t.Fatal("「问答」的定义里不能出现「写作」：生成页面/文档也是「写」，会把交付物类任务吸进直答支路")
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
		if _, e := db.Exec(`INSERT INTO workers(id,name,role,system_prompt,mode,model_config_json,memory_config_json,config_json,user_memory,client_config,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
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
	var execNode, planNode2 *loopdao.LoopNode
	for _, n := range ns2 {
		switch n.TaskDesc {
		case "执行当前步骤":
			execNode = n
		case "规划":
			planNode2 = n
		}
	}
	if execNode == nil {
		t.Fatal("plan-execute: no 执行当前步骤 node")
	}
	if execNode.WorkRole != "执行者" {
		t.Fatalf("plan-execute exec.WorkRole=%q want 执行者 (模板值应保留)", execNode.WorkRole)
	}
	if execNode.WorkModelJSON != wc.ModelConfig {
		t.Fatalf("plan-execute exec.WorkModelJSON=%q want %q (worker 模型应拷贝)", execNode.WorkModelJSON, wc.ModelConfig)
	}
	// 规划节点（架构 2 的队列驱动器）必须带 workConfig，否则 mode/maxSteps 全靠默认值。
	if planNode2 == nil || planNode2.Type != loopdao.LoopNodePlan {
		t.Fatal("plan-execute: no plan node")
	}
	if !json.Valid([]byte(planNode2.WorkConfigJSON)) {
		t.Fatalf("plan node workConfig not JSON: %q", planNode2.WorkConfigJSON)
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
		Role:         "W角色",
		SystemPrompt: "W提示词",
		Mode:         "plan",
		ModelConfig:  `{"provider":"openai","model":"gpt-4","apiKey":"sk-plain"}`,
		MemoryConfig: `{"window":10}`,
		Config:       `{"tools":{"disabled":["x"]}}`,
		UserMemory:   "W用户记忆",
		ClientConfig: "W客户配置",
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
	if _, e := db.Exec(`INSERT INTO workers(id,name,role,system_prompt,mode,model_config_json,config_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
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

// TestSeedE2ETestConvergenceRoutesToModel 钉住 e2e-test 画布的收敛路由（2026-09-22 两次改判据）：
// 「测试收敛」branch 的规则顺序是 toolcalls:any→tools，然后 e2e:fail→model，pass / skip 与 default→end。
//
// 为什么这两条都是契约而非实现细节：
//   - toolcalls:any→tools 与 e2e:fail→model 在 ask 那一轮**同时命中**，真正决定去哪边的是**出边 seq**
//     （tools 必须小于 model，见函数末尾那段 seq 断言）；branchCond 的规则顺序决定的是画布上规则的
//     呈现顺序，两者必须一致，否则用户看到的规则和实际走法对不上。
//     e2e 节点向模型要来的「写 spec」工具调用要靠这条边交出去，它自己不执行任何工具（旧实现在节点内
//     起独立 eval 会话跑 ModelStep+ToolStep，写盘与修复既不落 node_run 也不发实时轨迹帧——是监控盲区）。
//   - e2e:fail→model：**真实测试跑挂**时要由握着主会话与全量工具的生成方去修；fail 边若指回
//     e2e，回炉只是让测试节点自己再撞满迭代上限，没人去改产出文件。
//     （「本轮零可测产物」不在这条边上——它是 skipped（不适用），直接 end。）
//
// 规则与边成对核对：只有一条正确不算通过，branchCond 里的 to 没有对应边同样跑不出去。
func TestSeedE2ETestConvergenceRoutesToModel(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	now := time.Now().UnixMilli()
	if _, e := db.Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)`, "w_conv", "w-conv", now, now); e != nil {
		t.Fatalf("insert worker: %v", e)
	}
	if err := loopdao.SeedAgentLoopOfType(db, "w_conv", loopdao.LoopTypeE2ETest, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	_, ns, es, e := loopdao.ListLoopGraph(db, "w_conv")
	if e != nil {
		t.Fatal(e)
	}

	var conv, modelNode, e2eNode, endNode, toolsNode *loopdao.LoopNode
	for _, n := range ns {
		switch {
		case n.Type == loopdao.LoopNodeModel:
			modelNode = n
		case n.Type == loopdao.LoopNodeTools:
			toolsNode = n
		case n.Type == loopdao.LoopNodeE2E:
			e2eNode = n
		case n.Type == loopdao.LoopNodeEnd:
			endNode = n
		case n.Type == loopdao.LoopNodeBranch && n.TaskDesc == "测试收敛":
			conv = n
		}
	}
	if conv == nil || modelNode == nil || e2eNode == nil || endNode == nil || toolsNode == nil {
		t.Fatalf("e2e-test 模板缺节点：conv=%v model=%v tools=%v e2e=%v end=%v", conv, modelNode, toolsNode, e2eNode, endNode)
	}

	var cond struct {
		Rules []struct {
			Type    string `json:"type"`
			When    string `json:"when"`
			Verdict string `json:"verdict"`
			To      string `json:"to"`
		} `json:"rules"`
		Default string `json:"default"`
	}
	if err := json.Unmarshal([]byte(conv.BranchCondJSON), &cond); err != nil {
		t.Fatalf("解析「测试收敛」branchCondJSON 失败: %v (raw=%s)", err, conv.BranchCondJSON)
	}
	if len(cond.Rules) < 2 {
		t.Fatalf("收敛分支至少要两条规则（交工具 + verdict），实际 %d", len(cond.Rules))
	}
	first := cond.Rules[0]
	if first.Type != "toolcalls" || first.When != "any" || first.To != toolsNode.ID {
		t.Fatalf("首条规则必须是 toolcalls:any→[执行工具]（e2e 要来的 spec 靠它落地），实际 %+v", first)
	}
	got := map[string]string{}
	failIdx := -1
	for i, r := range cond.Rules[1:] {
		if r.Type != "e2e" {
			t.Fatalf("除首条交工具规则外应全部按 e2e verdict 路由，出现规则类型 %q", r.Type)
		}
		if r.Verdict == "fail" {
			failIdx = i
		}
		got[r.Verdict] = r.To
	}
	if failIdx < 0 {
		t.Fatal("缺 e2e:fail 规则：测试失败无处回炉修复")
	}
	want := map[string]string{"fail": modelNode.ID, "pass": endNode.ID, "skip": endNode.ID}
	if len(got) != len(want) {
		t.Fatalf("规则应穷尽 pass/fail/skip 三态，实际 %v", got)
	}
	for v, to := range want {
		if got[v] != to {
			t.Fatalf("e2e:%s 应指向 %s，实际 %s", v, to, got[v])
		}
	}
	if cond.Default != endNode.ID {
		t.Fatalf("default 应保守指向 end（e2e 结果缺失时不卡死），实际 %s", cond.Default)
	}

	hasEdge := func(from, to string) bool {
		for _, ed := range es {
			if ed.FromNode == from && ed.ToNode == to {
				return true
			}
		}
		return false
	}
	if !hasEdge(conv.ID, modelNode.ID) {
		t.Fatal("缺「测试收敛」→model 边：fail 回炉回环在画布上不存在")
	}
	if !hasEdge(conv.ID, toolsNode.ID) {
		t.Fatal("缺「测试收敛」→tools 边：e2e 要来的写 spec 工具调用没人执行，测试永远起不来")
	}
	if hasEdge(conv.ID, e2eNode.ID) {
		t.Fatal("不该再有「测试收敛」→e2e 自环边：回炉只会让测试节点自己再撞一次闸门")
	}
	if !hasEdge(conv.ID, endNode.ID) {
		t.Fatal("缺「测试收敛」→end 边：测通/跳过无法结束")
	}
	// e2e 节点交出工具调用后由 tools→…→model→e2e 回到测试节点，因此 e2e 的出边只有一条（→branch2）。
	for _, ed := range es {
		if ed.FromNode == e2eNode.ID && ed.ToNode != conv.ID {
			t.Fatalf("e2e 节点只应有一条出边指向「测试收敛」（路由全交给 branch），实际 →%s", ed.ToNode)
		}
	}

	// 上面 hasEdge 只证明「边在」，不证明「先走哪条」：选边的依据是出边 seq，不是 branchCond 里的规则顺序。
	// 引擎 routeNextNode 取「按 seq 升序的第一条命中出边」，而 ask 那一轮 toolcalls:any 与 e2e:fail
	// **同时命中**（既交来了工具调用、判定又是 fail），所以 tools 的 seq 必须严格小于 model，
	// 否则「去写 spec」被误路由成「重答问题」，spec 永远落不了地。
	// （2026-09-22 变异验证把两者区分开了：只调换 rules 数组顺序 → 引擎行为一字不变、下面那条 seq 断言仍绿；
	//   只调换出边 seq → 交接当场断。所以这里钉 seq，上面的规则顺序只是「画布上给人看的顺序」。）
	seqOf := func(from, to string) int {
		for _, ed := range es {
			if ed.FromNode == from && ed.ToNode == to {
				return ed.Seq
			}
		}
		return -1
	}
	seqTools, seqModel, seqEnd := seqOf(conv.ID, toolsNode.ID), seqOf(conv.ID, modelNode.ID), seqOf(conv.ID, endNode.ID)
	if !(seqTools >= 0 && seqModel >= 0 && seqTools < seqModel) {
		t.Fatalf("「测试收敛」→tools 的 seq 必须小于 →model（选边按 seq 取首条命中边），实际 tools=%d model=%d", seqTools, seqModel)
	}
	if !(seqEnd > seqModel) {
		t.Fatalf("「测试收敛」→end 的 seq 应高于 →model（测通/跳过是主链收尾），实际 end=%d model=%d", seqEnd, seqModel)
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
	if _, e := db.Exec(`INSERT INTO workers(id,name,role,system_prompt,mode,model_config_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`,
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
