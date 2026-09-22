package services_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// newSeededCanvasEngine 用**出厂画布**（standard：回喂口上真的挂着 compact 节点）搭一台引擎，
// 返回节点 DAO 与按类型取节点/取执行记录的闭包。
//
// 刻意不自己拼一张理想化的小图：要测的就是「出厂那条边上的压缩节点，参数填下去走不走得通」，
// 图换了测的就不再是用户看到的那张画布。
func newSeededCanvasEngine(t *testing.T, ls *scriptedLS) (
	eng *services.Engine, nodeDao loopdao.LoopNodeDao, wid string,
	nodeOf func(typ string) *loopdao.LoopNode,
	runsOf func(runID, nodeID string) []*loopdao.LoopNodeRun,
) {
	t.Helper()
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid = "w-canvas"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "canvas", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	eng = services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())
	return eng, n, wid,
		func(typ string) *loopdao.LoopNode {
			ns, err := n.ListByWorker(wid)
			if err != nil {
				t.Fatal(err)
			}
			for _, nd := range ns {
				if nd.Type == typ {
					return nd
				}
			}
			return nil
		},
		func(runID, nodeID string) []*loopdao.LoopNodeRun {
			list, err := rn.ListByRun(runID)
			if err != nil {
				t.Fatal(err)
			}
			var out []*loopdao.LoopNodeRun
			for _, nr := range list {
				if nr.NodeID == nodeID {
					out = append(out, nr)
				}
			}
			return out
		}
}

// TestCompactNodeOverridesReachSession 出厂画布上的压缩节点：面板里填的参数必须真的走到压缩入口。
//
// 这条链路曾经断过——节点覆盖只刷新模型/系统提示，十个压缩参数一个都没下传，于是「填了等于没填」，
// 而且节点照常跑完、水位照旧，没有任何一处会报错。所以断言点不能停在「节点执行成功」，
// 必须停在被包装会话**收到的那一份 overrides** 上。
//
// 三类键各留一个代表，构成完整口径：
//   - 白名单参数：原样下传（值也不能被改写）；
//   - mode：走的是节点配置字段而不是覆盖集，必须落到入口的第一个参数；
//   - 拼错的键：不得下传，且必须在轨迹里回显成 ignoredKeys（否则用户无从发现旋钮没接线）。
func TestCompactNodeOverridesReachSession(t *testing.T) {
	ls := &scriptedLS{}
	eng, nodeDao, wid, nodeOf, runsOf := newSeededCanvasEngine(t, ls)

	cp := nodeOf(loopdao.LoopNodeCompact)
	if cp == nil {
		t.Fatal("出厂 standard 画布上没有压缩节点（回喂口的默认接线被改掉了）")
	}
	cp.WorkConfigJSON = `{"mode":"detect","contextTokenBudget":32000,` +
		`"contextCompactTriggerPercent":0.6,"contextHeadProtect":4,"contextTokenBudgt":9}`
	if _, err := nodeDao.Update(cp); err != nil {
		t.Fatal(err)
	}

	run, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done，实际 %s / %s", run.Status, run.ErrorMsg)
	}

	// 出厂画布每轮回喂压一次：scriptedLS 第 1 轮要工具、第 2 轮出答案 → 恰好经过压缩节点一次。
	if len(ls.compactCalls) != 1 {
		t.Fatalf("压缩节点应被执行 1 次，实际 %d 次", len(ls.compactCalls))
	}
	got := ls.compactCalls[0]
	if got.Mode != agentsvc.CompactModeDetect {
		t.Fatalf("mode 未下传到入口：got %q want %q", got.Mode, agentsvc.CompactModeDetect)
	}
	// 白名单参数逐键等值（不是「包含」：值被中途改写也一样看不见）。
	want := map[string]any{"contextTokenBudget": float64(32000), "contextCompactTriggerPercent": 0.6, "contextHeadProtect": float64(4)}
	if got.Overrides == nil {
		t.Fatal("覆盖参数为空：节点面板填的值没走到压缩入口")
	}
	if len(got.Overrides.Keys()) != len(want) {
		t.Fatalf("覆盖参数集合不符：got %v want %v", got.Overrides.Keys(), want)
	}
	for k, v := range want {
		if !jsonxEqual(got.Overrides.Get(k), v) {
			t.Fatalf("覆盖参数 %s 值不符：got %#v want %#v", k, got.Overrides.Get(k), v)
		}
	}
	if got.Overrides.Has("contextTokenBudgt") {
		t.Fatalf("拼错的键被下传了（白名单没拦住）：%v", got.Overrides.Keys())
	}

	// 用户可见的那一半：被忽略的键必须出现在节点执行记录里。
	nrs := runsOf(run.ID, cp.ID)
	if len(nrs) != 1 {
		t.Fatalf("压缩节点执行记录应 1 条，实际 %d", len(nrs))
	}
	if nrs[0].Status != loopdao.LoopStatusDone {
		t.Fatalf("压缩节点执行状态=%s err=%s", nrs[0].Status, nrs[0].ErrorMsg)
	}
	var payload struct {
		IgnoredKeys []string       `json:"ignoredKeys"`
		Overrides   map[string]any `json:"overrides"`
		Report      struct {
			Mode string `json:"mode"`
		} `json:"report"`
	}
	if err := json.Unmarshal([]byte(nrs[0].ResponseJSON), &payload); err != nil {
		t.Fatalf("压缩节点 ResponseJSON 不是合法 JSON：%v (%s)", err, nrs[0].ResponseJSON)
	}
	if strings.Join(payload.IgnoredKeys, ",") != "contextTokenBudgt" {
		t.Fatalf("拼错的键未回显为 ignoredKeys，实际 %v", payload.IgnoredKeys)
	}
	if len(payload.Overrides) != len(want) {
		t.Fatalf("回显的 overrides 与会下传的不符：%v", payload.Overrides)
	}
	if payload.Report.Mode != agentsvc.CompactModeDetect {
		t.Fatalf("报告里的 mode 未反映节点配置：%q", payload.Report.Mode)
	}
	// 轨迹行必须看得见水位与「未压缩原因」，否则这个节点在轨迹里就只是一行空白。
	if !strings.Contains(nrs[0].Output, "检测·") || !strings.Contains(nrs[0].Output, agentsvc.CompactBlockedNotDue) {
		t.Fatalf("轨迹输出应含检测前缀与未动手原因，实际 %q", nrs[0].Output)
	}
	if !strings.Contains(nrs[0].Output, "contextTokenBudgt") {
		t.Fatalf("轨迹输出应直接写明被忽略的参数名，实际 %q", nrs[0].Output)
	}
}

// TestCompactNodeWithoutOverridesInheritsGlobal 节点什么都不填时不得下传任何覆盖：
// 空覆盖集的语义是「全部继承全局/worker 面板」，一旦模板或前端把留空序列化成 0，
// 就等于替用户把压缩预算关掉了（contextTokenBudget=0 是总开关）。
func TestCompactNodeWithoutOverridesInheritsGlobal(t *testing.T) {
	ls := &scriptedLS{}
	eng, _, wid, nodeOf, _ := newSeededCanvasEngine(t, ls)
	cp := nodeOf(loopdao.LoopNodeCompact)
	if cp == nil {
		t.Fatal("出厂 standard 画布上没有压缩节点")
	}
	// 出厂 workConfig 就是 {"mode":"auto"}：不改它，直接跑，断言下传的是空覆盖。
	run, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done，实际 %s / %s", run.Status, run.ErrorMsg)
	}
	if len(ls.compactCalls) != 1 {
		t.Fatalf("压缩节点应被执行 1 次，实际 %d 次", len(ls.compactCalls))
	}
	got := ls.compactCalls[0]
	if got.Mode != agentsvc.CompactModeAuto {
		t.Fatalf("出厂节点 mode=%q want auto", got.Mode)
	}
	if got.Overrides != nil && !got.Overrides.IsEmpty() {
		t.Fatalf("留空却下传了覆盖参数（会把全局配置盖掉）：%v", got.Overrides.Keys())
	}
}

// jsonxEqual 比较 jsonx 反序列化出的值与期望值：JSON 数字统一是 float64，布尔/字符串按原样。
func jsonxEqual(got, want any) bool {
	switch w := want.(type) {
	case float64:
		g, ok := got.(float64)
		return ok && g == w
	default:
		return got == want
	}
}
