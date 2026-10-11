package services_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// newSeededCanvasEngine 用**出厂画布**（standard：model 节点自己带压缩入口）搭一台引擎，
// 返回节点 DAO 与按类型取节点/取执行记录的闭包。
//
// 刻意不自己拼一张理想化的小图：要测的就是「出厂那张图上的模型节点，压缩参数填下去走不走得通」，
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

// TestModelNodeOverridesReachSession 出厂画布上的模型节点：压缩面板里填的参数必须真的走到压缩入口。
//
// 这条链路曾经断过——节点覆盖只刷新模型/系统提示，六个压缩参数一个都没下传，于是「填了等于没填」，
// 而且节点照常跑完、水位照旧，没有任何一处会报错。所以断言点不能停在「节点执行成功」，
// 必须停在被包装会话**收到的那一份 overrides** 上。
//
// 三类键各留一个代表，构成完整口径：
//   - 白名单参数：原样下传（值也不能被改写）；
//   - compressMode：走的是节点配置字段而不是覆盖集，必须落到入口的第一个参数；
//     （键名不叫 mode：model 的 workConfig 是一个共享的包，见 nodes/compress_config.go）
//   - 拼错的键：不得下传（白名单是唯一接线声明）。
//
// 撤掉独立压缩节点后丢掉的一格，如实记在这里：被忽略的键原先会在压缩节点的轨迹行里回显成
// ignoredKeys；模型节点的 NodeRun 只有「模型的回复」这一个出口，没有那个位置。现在只有
// 下面这条「不下传」的断言守着我。
func TestModelNodeOverridesReachSession(t *testing.T) {
	ls := &scriptedLS{}
	eng, nodeDao, wid, nodeOf, runsOf := newSeededCanvasEngine(t, ls)

	mn := nodeOf(loopdao.LoopNodeModel)
	if mn == nil {
		t.Fatal("出厂 standard 画布上没有模型节点")
	}
	mn.WorkConfigJSON = `{"compressMode":"detect","contextTokenBudget":32000,` +
		`"contextCompactTriggerPercent":0.6,"contextHeadProtect":4,"contextTokenBudgt":9}`
	if _, err := nodeDao.Update(mn); err != nil {
		t.Fatal(err)
	}

	run, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done，实际 %s / %s", run.Status, run.ErrorMsg)
	}

	// 入口长在模型节点上 ⇒ 本节点每执行一次就交一次口径。
	// scriptedLS 第 1 轮要工具、第 2 轮出答案 ⇒ 模型节点跑两次（第二次是工具结果回喂后的那一轮）。
	nrs := runsOf(run.ID, mn.ID)
	if len(nrs) != 2 {
		t.Fatalf("模型节点执行记录应 2 条，实际 %d", len(nrs))
	}
	for i, nr := range nrs {
		if nr.Status != loopdao.LoopStatusDone {
			t.Fatalf("模型节点第 %d 次执行状态=%s err=%s", i+1, nr.Status, nr.ErrorMsg)
		}
	}
	if len(ls.compactCalls) != len(nrs) {
		t.Fatalf("每次模型节点执行都该交一次口径：calls=%d 执行=%d", len(ls.compactCalls), len(nrs))
	}

	want := map[string]any{"contextTokenBudget": float64(32000), "contextCompactTriggerPercent": 0.6, "contextHeadProtect": float64(4)}
	for i, got := range ls.compactCalls {
		at := "第 " + strconv.Itoa(i+1) + " 次模型节点执行"
		if got.Mode != compaction.ModeDetect {
			t.Fatalf("%s：mode 未下传到入口：got %q want %q", at, got.Mode, compaction.ModeDetect)
		}
		// 白名单参数逐键等值（不是「包含」：值被中途改写也一样看不见）。
		if got.Overrides == nil {
			t.Fatalf("%s：覆盖参数为空：节点面板填的值没走到压缩入口", at)
		}
		if len(got.Overrides.Keys()) != len(want) {
			t.Fatalf("%s：覆盖参数集合不符：got %v want %v", at, got.Overrides.Keys(), want)
		}
		for k, v := range want {
			if !jsonxEqual(got.Overrides.Get(k), v) {
				t.Fatalf("%s：覆盖参数 %s 值不符：got %#v want %#v", at, k, got.Overrides.Get(k), v)
			}
		}
		if got.Overrides.Has("contextTokenBudgt") {
			t.Fatalf("%s：拼错的键被下传了（白名单没拦住）：%v", at, got.Overrides.Keys())
		}
		// 归属：这一次压缩是为「本节点紧接着的那次模型调用」做的，不是为画布上某个独立节点。
		if got.Scope.RunID != run.ID || got.Scope.NodeID != mn.ID {
			t.Fatalf("%s：口径归属错节点：got %+v want run=%s node=%s", at, got.Scope, run.ID, mn.ID)
		}
	}
}

// TestModelNodeWithoutOverridesInheritsGlobal 模型节点的压缩面板什么都不填时不得下传任何覆盖：
// 空覆盖集的语义是「全部继承全局/worker 面板」，一旦模板或前端把留空序列化成 0，
// 就等于替用户把压缩预算关掉了（contextTokenBudget=0 是总开关）。
func TestModelNodeWithoutOverridesInheritsGlobal(t *testing.T) {
	ls := &scriptedLS{}
	eng, _, wid, nodeOf, _ := newSeededCanvasEngine(t, ls)
	mn := nodeOf(loopdao.LoopNodeModel)
	if mn == nil {
		t.Fatal("出厂 standard 画布上没有模型节点")
	}
	// 出厂模型节点没配过 compressMode：直接跑，断言下传的是默认 auto + 空覆盖。
	run, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done，实际 %s / %s", run.Status, run.ErrorMsg)
	}
	if len(ls.compactCalls) != 2 {
		t.Fatalf("模型节点跑两次就该交两次口径，实际 %d 次", len(ls.compactCalls))
	}
	for _, got := range ls.compactCalls {
		if got.Mode != compaction.ModeAuto {
			t.Fatalf("未配置时 mode=%q want auto", got.Mode)
		}
		if got.Overrides != nil && !got.Overrides.IsEmpty() {
			t.Fatalf("留空却下传了覆盖参数（会把全局配置盖掉）：%v", got.Overrides.Keys())
		}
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
