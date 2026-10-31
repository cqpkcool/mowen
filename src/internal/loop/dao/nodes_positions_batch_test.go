package dao_test

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	impl "github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// B2（第 5 轮）：批量存坐标那一条 UPDATE 必须同时守住三件事——
// **只动这一批**（跨 worker 的 id 改不到、批外的节点保持原样）、
// **只动坐标**（旧形状逐条 Update 是 21 列全量覆盖，会把拖拽期间别人改过的提示词一起抹掉）、
// **只打一次库**（往返数才是这一改的全部意义：SQLite 只有单连接，2N 次串行往返就是松手那一下的卡顿）。
//
// 三条各有一格判据，缺任何一条都判红；其中「只打一次库」只能静态量（形状围栏），
// 因为拿耗时当判据在一台忙起来的机器上会自己变红。

// positionsEnv 铺两个 worker 与各自的画布父行（外键链 agentloop_nodes → agentloop_graphs → workers）。
func positionsEnv(t *testing.T) (loopdao.LoopNodeDao, *sql.DB) {
	t.Helper()
	ds, err := impl.NewDataStore(t.TempDir() + "/pos.db")
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	db := ds.DB()
	// 与同包其它测试一致：生产是单连接，测试放开连接池规避 Windows WAL -shm 的单句柄锁。
	db.SetMaxOpenConns(4)

	now := int64(1789040000000)
	for _, wid := range []string{"w-mine", "w-other"} {
		if _, e := db.Exec(
			`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?)`,
			wid, wid, "assistant", "sys", 1, "{}", "agent", now, now); e != nil {
			t.Fatalf("播种 worker %s 失败: %v", wid, e)
		}
		if _, e := db.Exec(
			`INSERT INTO agentloop_graphs(worker_id, enabled, mode, max_iterations, status, layout_version, loop_type, updated_at)
			 VALUES(?,?,?,?,?,?,?,?)`,
			wid, 1, "strict", 0, "idle", 0, "standard", now); e != nil {
			t.Fatalf("播种画布父行 %s 失败: %v", wid, e)
		}
	}
	_, nodes, _, _, _ := loopdao.NewSqliteLoopDaos(db)
	if got := len(mustList(t, nodes, "w-mine")); got != 0 {
		t.Fatalf("夹具起点不该有节点，实得 %d：这份库是脏的，判决不作数", got)
	}
	return nodes, db
}

func mustList(t *testing.T, nodes loopdao.LoopNodeDao, wid string) []*loopdao.LoopNode {
	t.Helper()
	list, err := nodes.ListByWorker(wid)
	if err != nil {
		t.Fatalf("列 %s 的节点失败: %v", wid, err)
	}
	return list
}

// seedNode 铺一个带「坐标以外的内容」的节点：那两列内容是用来验「只动坐标」的靶子。
func seedNode(t *testing.T, nodes loopdao.LoopNodeDao, id, wid string, x, y int) {
	t.Helper()
	_, err := nodes.Create(&loopdao.LoopNode{
		ID: id, WorkerID: wid, Type: "agent",
		TaskDesc: "任务描述-" + id, WorkSystemPrompt: "系统提示-" + id,
		PosX: x, PosY: y,
	})
	if err != nil {
		t.Fatalf("播种节点 %s 失败: %v", id, err)
	}
}

// readBack 一次取回坐标与两列内容，让「该变的变了」和「不该变的一个没变」在同一条判据里对账。
func readBack(t *testing.T, nodes loopdao.LoopNodeDao, id string) (int, int, string, string) {
	t.Helper()
	n, err := nodes.FindByID(id)
	if err != nil || n == nil {
		t.Fatalf("读不回节点 %s（%v）", id, err)
	}
	return n.PosX, n.PosY, n.TaskDesc, n.WorkSystemPrompt
}

func TestUpdatePositionsWritesOnlyTheBatchAndOnlyCoordinates(t *testing.T) {
	nodes, _ := positionsEnv(t)
	seedNode(t, nodes, "n1", "w-mine", 10, 20)
	seedNode(t, nodes, "n2", "w-mine", 30, 40)
	seedNode(t, nodes, "n3", "w-mine", 50, 60) // 属于同一个 worker，但不在这批里
	seedNode(t, nodes, "n4", "w-other", 70, 80)

	affected, err := nodes.UpdatePositions("w-mine", []loopdao.NodePos{
		{ID: "n1", PosX: 100, PosY: 200},
		{ID: "n2", PosX: 300, PosY: 400},
		{ID: "n4", PosX: 999, PosY: 999}, // 别人的节点：归属校验在 WHERE worker_id=? 上挡掉
	})
	if err != nil {
		t.Fatalf("批量存坐标失败: %v", err)
	}
	if affected != 2 {
		t.Errorf("改到 %d 行，期望 2（跨 worker 那一条必须被挡在外面）", affected)
	}

	if x, y, desc, prompt := readBack(t, nodes, "n1"); x != 100 || y != 200 ||
		desc != "任务描述-n1" || prompt != "系统提示-n1" {
		t.Errorf("n1 变成 (%d,%d) desc=%q prompt=%q：坐标没写进、或连带内容被这次写抹了", x, y, desc, prompt)
	}
	if x, y, _, _ := readBack(t, nodes, "n2"); x != 300 || y != 400 {
		t.Errorf("n2 变成 (%d,%d)，期望 (300,400)", x, y)
	}
	// 批外与跨 worker 的两条：一格管「IN 列表被改松」，一格管「WHERE 的 worker_id 被改松」。
	if x, y, _, _ := readBack(t, nodes, "n3"); x != 50 || y != 60 {
		t.Errorf("n3 不在批次里却被改成 (%d,%d)：WHERE 的 IN 列表大概与 CASE 分支不同源了", x, y)
	}
	if x, y, _, _ := readBack(t, nodes, "n4"); x != 70 || y != 80 {
		t.Errorf("n4 是别人的节点却被改成 (%d,%d)：归属校验从 WHERE 上掉了", x, y)
	}
}

// TestUpdatePositionsEmptyAndDuplicate 空批次与重复 id：都不许报错，重复时后写的赢。
//
// 「后写的赢」是与旧逐条写同一条口径（旧形状连着 Update 两次同一个 id，第二次覆盖第一次）。
// 少了这条判据，把去重写成「保留第一条」的改动在真机上看不出来 —— 前端一次拖拽多选
// 恰好不会重复提交同一个 id，但撤销/重做那一路会。
func TestUpdatePositionsEmptyAndDuplicate(t *testing.T) {
	nodes, _ := positionsEnv(t)
	seedNode(t, nodes, "n1", "w-mine", 10, 20)

	for name, batch := range map[string][]loopdao.NodePos{
		"空批次":    nil,
		"只有空 id": {{ID: "", PosX: 7, PosY: 7}},
	} {
		affected, err := nodes.UpdatePositions("w-mine", batch)
		if err != nil {
			t.Errorf("%s 报错: %v（空批次不该是一次失败的写）", name, err)
		}
		if affected != 0 {
			t.Errorf("%s 改了 %d 行，期望 0", name, affected)
		}
		if x, y, _, _ := readBack(t, nodes, "n1"); x != 10 || y != 20 {
			t.Errorf("%s 之后 n1 变成 (%d,%d)，期望原样不动", name, x, y)
		}
	}

	// 空 worker id：这一批根本不该落到任何一行上（与「别人拿不到我的画布」同一条边界）。
	if affected, err := nodes.UpdatePositions("", []loopdao.NodePos{{ID: "n1", PosX: 1, PosY: 1}}); err != nil || affected != 0 {
		t.Errorf("空 workerID 改了 %d 行（err=%v），期望 0 行", affected, err)
	}
	if x, y, _, _ := readBack(t, nodes, "n1"); x != 10 || y != 20 {
		t.Errorf("空 workerID 那一次把 n1 改成 (%d,%d)", x, y)
	}

	affected, err := nodes.UpdatePositions("w-mine", []loopdao.NodePos{
		{ID: "n1", PosX: 111, PosY: 111},
		{ID: "n1", PosX: 222, PosY: 222},
	})
	if err != nil {
		t.Fatalf("重复 id 的批次报错: %v", err)
	}
	if affected != 1 {
		t.Errorf("重复 id 算成 %d 行，期望 1（同一行只该被写一次）", affected)
	}
	if x, y, _, _ := readBack(t, nodes, "n1"); x != 222 || y != 222 {
		t.Errorf("重复 id 的结果是 (%d,%d)，期望后写的 (222,222)", x, y)
	}
}

// TestFenceUpdatePositionsIsOneStatement 形状围栏：批量那条实现里只许一次 d.db.Exec。
//
// 为什么必须静态量：把实现改回「for 里逐条 Update」在行为上仍然全绿（上面的格子只问结果不问次数），
// 而卡顿恰恰长在次数上 —— 这一格就是那条次数判据。
func TestFenceUpdatePositionsIsOneStatement(t *testing.T) {
	b, err := readSourceFile(t, "sqlite.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n") // 行尾混装：不归一就切不到函数封口，围栏会静默扩成整份文件
	i := strings.Index(src, "func (d *sqliteLoopNodeDao) UpdatePositions(")
	if i < 0 {
		t.Fatal("找不到 UpdatePositions 的实现：这条围栏的定位需要更新")
	}
	body := src[i:]
	if j := strings.Index(body, "\n}\n"); j > 0 {
		body = body[:j]
	}
	if got := strings.Count(body, "d.db.Exec("); got != 1 {
		t.Errorf("UpdatePositions 里有 %d 次 d.db.Exec（应为 1）：往返数就是这一改的全部意义，退回逐条写等于没改", got)
	}
	for _, bad := range []string{"d.FindByID(", "d.Update(", "FindByID(p.ID)"} {
		if strings.Contains(body, bad) {
			t.Errorf("UpdatePositions 里出现了 %s：那是一次额外的按 id 取回，2N 次往返就是这么长回来的", bad)
		}
	}
	// 空集自废：整份实现被删空的话上面几条都会「全绿」，所以要正面确认它还在拼 CASE。
	for _, need := range []string{"CASE id", "WHERE worker_id = ?", "AND id IN ("} {
		if !strings.Contains(body, need) {
			t.Errorf("UpdatePositions 里缺了 %q：一条批量 UPDATE 的形状已经不完整", need)
		}
	}
	// 两条 CASE 都不许带 ELSE 原列：写了就会把「WHERE 被改松」盖成一次无害的 no-op。
	if strings.Contains(body, "ELSE pos_x") || strings.Contains(body, "ELSE pos_y") {
		t.Error("CASE 里写了 ELSE 原列：那种改松会被静默吞掉，而这两列是 NOT NULL，本该当场报约束错")
	}
}

// readSourceFile 读同包的一份源码给形状围栏用（测试的工作目录就是包目录）。
func readSourceFile(t *testing.T, name string) ([]byte, error) {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读 %s 失败（围栏的定位需要更新？）：%v", name, err)
	}
	return b, nil
}
