package handler

// 连线兼容判据在 HTTP 层的两条出口（2026-10-17）。
//
// 为什么要单独测这一层，而不是只测 dao：判据本体（dao.EdgeVerdictOf）已经有整份拒绝清单与
// 出厂模板用例守着，但「画布上拖一根线到底会不会被拦」取决于**这一条 handler 有没有真的去调它**——
// 把 createEdge 里那两行硬写的类型比较换掉、或者换了却忘了 panic，dao 侧全绿、用户在页面上照样乱连。
// 同理，GET /node-interfaces 是前端唯一的数据来源：它要是返回了一份缺格子的矩阵，前端查表
// 查不到就只能放行，而这种「查不到就放行」在 dao 侧根本看不见。
//
// 夹具刻意**播种出厂 standard 模板**而不是手搓 5 个节点：这样节点 id、类型、既有连线都与真实
// 画布一致，「重复连线」那道既有检查与新增的兼容检查在同一条路径上各自命中，谁顶掉了谁看得见。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/chat"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// ifaceWorkerID 夹具员工 id。
const ifaceWorkerID = "wk-iface-http"

// ifaceEnv 一次 HTTP 对照的环境：真库 + 真 loop DAO + 装好路由的 router。
type ifaceEnv struct {
	router   *services.Router
	nodeDao  loopdao.LoopNodeDao
	edgeDao  loopdao.LoopEdgeDao
	nodeIDBy map[string]string // 节点类型 → 出厂 standard 图里的 id（start/model/branch/tools/end）
}

// ifaceSetup 建环境。engine 传 nil：本文件只走建边与读接口声明两条路径，都不碰运行。
func ifaceSetup(t *testing.T) *ifaceEnv {
	t.Helper()
	dir := t.TempDir()
	factory, err := dao.NewFactory(filepath.Join(dir, "mowen.db"))
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { factory.Close() })
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: ifaceWorkerID, Name: "接口判据员工"}); err != nil {
		t.Fatalf("建测试员工失败: %v", err)
	}
	// 出厂 standard 图（start→model→branch→{tools,end}，tools→model 回环）由播种路径建出来，
	// 顺带把 agentloop_graphs 行也写好——createEdge 的 ensureLoop 因此不会重复播种。
	if err := loopdao.SeedAgentLoopOfType(factory.DB(), ifaceWorkerID, loopdao.LoopTypeStandard, loopdao.WorkerConfig{}); err != nil {
		t.Fatalf("播种出厂画布失败: %v", err)
	}
	loops, nodes, edges, runs, nodeRuns := loopdao.NewSqliteLoopDaos(factory.DB())
	wh := NewWorkerHandler(&chat.SessionOutputBus{}, cfg.CreateFromArgs([]string{"--rootDir", dir}),
		nil, factory.Workers, nil, nil, nil, nil, nil, nil)
	h := NewAgentLoopHandler(nil, wh, loops, nodes, edges, runs, nodeRuns, nil, nil)
	router := services.NewRouter()
	h.Register(router)

	ns, err := nodes.ListByWorker(ifaceWorkerID)
	if err != nil {
		t.Fatalf("读出厂节点失败: %v", err)
	}
	byType := map[string]string{}
	for _, n := range ns {
		byType[n.Type] = n.ID
	}
	for _, ty := range []string{loopdao.LoopNodeStart, loopdao.LoopNodeModel, loopdao.LoopNodeBranch,
		loopdao.LoopNodeTools, loopdao.LoopNodeEnd} {
		if byType[ty] == "" {
			t.Fatalf("出厂 standard 图里缺 %s 节点，夹具与模板已不一致（本文件的拒绝格会因此变成恒绿）", ty)
		}
	}
	return &ifaceEnv{router: router, nodeDao: nodes, edgeDao: edges, nodeIDBy: byType}
}

// ifaceReq 发一次请求，返回状态码与包络里的 message。
func ifaceReq(t *testing.T, env *ifaceEnv, method, path, body string) (int, map[string]any, string) {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, r)
	var env2 struct {
		OK      bool           `json:"ok"`
		Data    map[string]any `json:"data"`
		Message string         `json:"message"`
	}
	if w.Body.Len() > 0 {
		if e := json.Unmarshal(w.Body.Bytes(), &env2); e != nil {
			t.Fatalf("响应不是 JSON code=%d body=%s: %v", w.Code, w.Body.String(), e)
		}
	}
	return w.Code, env2.Data, env2.Message
}

func ifaceEdgePath() string { return "/api/ai/workers/" + ifaceWorkerID + "/agentloop/edges" }

// TestCreateEdgeRejectsIncompatiblePairs 建边必须按接口判据拒绝，并回 400。
//
// 只断言「被拒」：理由里点了谁的名字在下一条用例里逐格验（那才是「为什么不行」的承重格）。
func TestCreateEdgeRejectsIncompatiblePairs(t *testing.T) {
	env := ifaceSetup(t)
	cases := []struct {
		name string
		from string
		to   string
	}{
		// tools 必需「工具调用」，start 什么都不写。
		{name: "开始→执行工具", from: loopdao.LoopNodeStart, to: loopdao.LoopNodeTools},
		// 结束是循环出口。
		{name: "结束→模型", from: loopdao.LoopNodeEnd, to: loopdao.LoopNodeModel},
		// 开始是执行起点。
		{name: "模型→开始", from: loopdao.LoopNodeModel, to: loopdao.LoopNodeStart},
	}
	for _, c := range cases {
		code, _, msg := ifaceReq(t, env, "POST", ifaceEdgePath(),
			`{"fromNode":"`+env.nodeIDBy[c.from]+`","toNode":"`+env.nodeIDBy[c.to]+`"}`)
		if code != 400 {
			t.Errorf("建边 %s 没被拒：code=%d message=%q", c.name, code, msg)
			continue
		}
		if strings.TrimSpace(msg) == "" {
			t.Errorf("建边 %s 被拒却给了空理由（前端只能弹一句「失败了」）", c.name)
		}
	}
}

// 上面那条只证明「有东西被拒」，这一条才证明拒的理由是接口判据那一份：逐格点名。
func TestCreateEdgeReasonNamesMissingChannel(t *testing.T) {
	env := ifaceSetup(t)
	// start 什么通道都不写，tools 必需「工具调用」→ 理由必须同时说出这两件事。
	// 点名带书名号：不带的话「工具」会被「工具调用」顺带满足，那一格等于没判。
	_, _, msg := ifaceReq(t, env, "POST", ifaceEdgePath(),
		`{"fromNode":"`+env.nodeIDBy[loopdao.LoopNodeStart]+`","toNode":"`+env.nodeIDBy[loopdao.LoopNodeTools]+`"}`)
	for _, needle := range []string{"「工具」", "工具调用", "「开始」"} {
		if !strings.Contains(msg, needle) {
			t.Errorf("拒绝理由没点名 %q：%s", needle, msg)
		}
	}
	// 「结束」不能有出边：理由要说它是出口，而不是含糊的「不能连」。
	_, _, msg = ifaceReq(t, env, "POST", ifaceEdgePath(),
		`{"fromNode":"`+env.nodeIDBy[loopdao.LoopNodeEnd]+`","toNode":"`+env.nodeIDBy[loopdao.LoopNodeModel]+`"}`)
	if !strings.Contains(msg, "出口") {
		t.Errorf("「结束」出边的理由没说它是循环出口：%s", msg)
	}
	// 「开始」不能有入边。
	_, _, msg = ifaceReq(t, env, "POST", ifaceEdgePath(),
		`{"fromNode":"`+env.nodeIDBy[loopdao.LoopNodeModel]+`","toNode":"`+env.nodeIDBy[loopdao.LoopNodeStart]+`"}`)
	if !strings.Contains(msg, "起点") {
		t.Errorf("「开始」入边的理由没说它是执行起点：%s", msg)
	}
}

// TestCreateEdgeStillAcceptsCompatiblePair 反向对照：兼容的那一条必须真能建成。
//
// 少了这条，「把 createEdge 改成无条件拒绝」也能让上面两条全绿。
func TestCreateEdgeStillAcceptsCompatiblePair(t *testing.T) {
	env := ifaceSetup(t)
	before, _ := env.edgeDao.ListByWorker(ifaceWorkerID)
	// model 写「工具调用」，tools 要的正是它；出厂图里没有这条边（图里是 branch→tools）。
	code, _, msg := ifaceReq(t, env, "POST", ifaceEdgePath(),
		`{"fromNode":"`+env.nodeIDBy[loopdao.LoopNodeModel]+`","toNode":"`+env.nodeIDBy[loopdao.LoopNodeTools]+`"}`)
	if code != 200 {
		t.Fatalf("兼容连线被拒 code=%d message=%q", code, msg)
	}
	after, _ := env.edgeDao.ListByWorker(ifaceWorkerID)
	if len(after) != len(before)+1 {
		t.Fatalf("建边成功了但库里没多一条（%d → %d）", len(before), len(after))
	}
}

// ifaceDoc GET /node-interfaces 的包络形状。
type ifaceDoc struct {
	Types  []loopdao.NodeInterface                   `json:"types"`
	Matrix map[string]map[string]loopdao.EdgeVerdict `json:"matrix"`
}

// TestNodeInterfacesRouteDeliversFullMatrix 交付的那份矩阵必须**每格都有判决**，
// 因为前端查不到格子时的行为是放行——漏一格就等于漏一种乱连。
func TestNodeInterfacesRouteDeliversFullMatrix(t *testing.T) {
	env := ifaceSetup(t)
	code, data, msg := ifaceReq(t, env, "GET", "/api/ai/workers/"+ifaceWorkerID+"/agentloop/node-interfaces", "")
	if code != 200 {
		t.Fatalf("读接口声明失败 code=%d message=%q", code, msg)
	}
	raw, _ := json.Marshal(data)
	var doc ifaceDoc
	if e := json.Unmarshal(raw, &doc); e != nil {
		t.Fatalf("接口声明解析失败: %v", e)
	}
	// 17 类：2026-10-21 把「文档转换」并进「渲染并导出」之后的数量（前端 AL_PALETTE 同数）。
	n := len(doc.Types)
	if n != 17 {
		t.Errorf("逐类接口声明 = %d 条，期望 17 条（前端 AL_PALETTE 的数量）", n)
	}
	if len(doc.Matrix) != n {
		t.Fatalf("矩阵源类型 = %d 行，期望 %d 行（与声明同数量，一类都不能少）", len(doc.Matrix), n)
	}
	for from, row := range doc.Matrix {
		if len(row) != n {
			t.Fatalf("矩阵 %s 行只有 %d 格，期望 %d 格 —— 前端查不到就放行", from, len(row), n)
		}
		for to, v := range row {
			if !v.OK && strings.TrimSpace(v.Reason) == "" {
				t.Errorf("矩阵格 %s→%s 判为不兼容却没给理由", from, to)
			}
			if v.OK && v.Reason != "" {
				t.Errorf("矩阵格 %s→%s 判为兼容却带着理由（说明两处赋值串了）", from, to)
			}
		}
	}
	// 两格抽查：一拒一放，且拒绝格的理由与 handler 报的是同一句话。
	if v := doc.Matrix[loopdao.LoopNodeStart][loopdao.LoopNodeTools]; v.OK {
		t.Errorf("矩阵把「开始→执行工具」放行了")
	} else if _, _, msg := ifaceReq(t, env, "POST", ifaceEdgePath(),
		`{"fromNode":"`+env.nodeIDBy[loopdao.LoopNodeStart]+`","toNode":"`+env.nodeIDBy[loopdao.LoopNodeTools]+`"}`); !strings.Contains(msg, v.Reason) {
		t.Errorf("页面上的理由与实际拦截的理由不是一份：页面=%q 实际=%q", v.Reason, msg)
	}
	if v := doc.Matrix[loopdao.LoopNodeModel][loopdao.LoopNodeTools]; !v.OK {
		t.Errorf("矩阵把「模型→执行工具」拒了：%s", v.Reason)
	}
}

// TestNodeInterfaceDeclarationsHaveNotes 每一格的说明与代码出处都要有真内容。
//
// 页签是给人看的：一条空 Note 或空 CodeRef 会让这一格变成「看起来有、其实没有」，
// 而那正是这套接口声明要治的病（文案与实际行为分叉）。
func TestNodeInterfaceDeclarationsHaveNotes(t *testing.T) {
	env := ifaceSetup(t)
	_, data, _ := ifaceReq(t, env, "GET", "/api/ai/workers/"+ifaceWorkerID+"/agentloop/node-interfaces", "")
	raw, _ := json.Marshal(data)
	var doc ifaceDoc
	if e := json.Unmarshal(raw, &doc); e != nil {
		t.Fatalf("接口声明解析失败: %v", e)
	}
	for _, ni := range doc.Types {
		if ni.Label == "" || ni.Summary == "" {
			t.Errorf("节点类型 %s 缺中文名或接口小结", ni.Type)
		}
		// 只有两处「空清单」是设计如此：开始没有上游、结束没有下游。其余任一为空意味着
		// 这类节点在画布上一根线都接不上/接不出去，出厂模板早就跑不通了。
		if (len(ni.UpstreamOK) == 0) != (ni.Type == loopdao.LoopNodeStart) {
			t.Errorf("节点类型 %s 的「可接在哪些节点之后」= %d 条（只有开始允许为空）", ni.Type, len(ni.UpstreamOK))
		}
		if (len(ni.DownstreamOK) == 0) != (ni.Type == loopdao.LoopNodeEnd) {
			t.Errorf("节点类型 %s 的「可接哪些节点」= %d 条（只有结束允许为空）", ni.Type, len(ni.DownstreamOK))
		}
		for _, s := range append(append([]loopdao.IfaceSignal{}, ni.Inputs...), ni.Outputs...) {
			if s.Name == "" || s.Label == "" || s.Kind == "" || s.Mode == "" {
				t.Errorf("%s 的接口格 %q 缺字段（名称/中文/类型/取用方式其一为空）", ni.Type, s.Name)
			}
			if strings.TrimSpace(s.Note) == "" {
				t.Errorf("%s 的接口格 %q 没有说明", ni.Type, s.Name)
			}
			if strings.TrimSpace(s.CodeRef) == "" {
				t.Errorf("%s 的接口格 %q 没有代码出处", ni.Type, s.Name)
			}
		}
	}
}
