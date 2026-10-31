package impl

import (
	"database/sql"
	"testing"
)

// v19 的夹具画法：先在新库里**手工建出旧出厂图**（9 节点 / 11 边，名字与 2026-10-21 换形前那张逐字相同），
// 关库、重开让 NewDataStore 把迁移链跑一遍，再断言升级后的图。
// 播种是幂等跳过（已存在画布就不 seed），所以这一步模拟的正是老用户升级那一刻。

// v19OldGraphSQL 一张旧出厂形状的 resume-template 画布。
// 前缀参数化：同一个夹具要建两遍（一张原样、一张被用户改过名字），列出的值只有 id 前缀不同。
func v19OldGraphSQL(prefix, workerID string) []string {
	return []string{
		`INSERT INTO agentloop_graphs(worker_id,loop_type,updated_at) VALUES('` + workerID + `','resume-template',1)`,
		`INSERT INTO agentloop_nodes(id,worker_id,type,order_no,task_desc,created_at,updated_at) VALUES
			('` + prefix + `s','` + workerID + `','start',1,'开始',1,1),
			('` + prefix + `t1','` + workerID + `','model',2,'思考（整理简历成稿）',1,1),
			('` + prefix + `b1','` + workerID + `','branch',3,'成稿分流',1,1),
			('` + prefix + `td','` + workerID + `','tools',4,'工具（写简历成稿）',1,1),
			('` + prefix + `t2','` + workerID + `','model',5,'思考（渲染简历）',1,1),
			('` + prefix + `tr','` + workerID + `','tools',6,'工具（渲染简历）',1,1),
			('` + prefix + `j','` + workerID + `','judge',7,'校验交付',1,1),
			('` + prefix + `b2','` + workerID + `','branch',8,'交付验收分流',1,1),
			('` + prefix + `e','` + workerID + `','end',9,'结束',1,1)`,
		`INSERT INTO agentloop_edges(id,worker_id,from_node,to_node,seq,created_at) VALUES
			('` + prefix + `e1','` + workerID + `','` + prefix + `s','` + prefix + `t1',1,1),
			('` + prefix + `e2','` + workerID + `','` + prefix + `t1','` + prefix + `b1',1,1),
			('` + prefix + `e3','` + workerID + `','` + prefix + `b1','` + prefix + `t2',1,1),
			('` + prefix + `e4','` + workerID + `','` + prefix + `b1','` + prefix + `td',2,1),
			('` + prefix + `e5','` + workerID + `','` + prefix + `td','` + prefix + `t1',1,1),
			('` + prefix + `e6','` + workerID + `','` + prefix + `t2','` + prefix + `tr',1,1),
			('` + prefix + `e7','` + workerID + `','` + prefix + `t2','` + prefix + `j',2,1),
			('` + prefix + `e8','` + workerID + `','` + prefix + `tr','` + prefix + `j',1,1),
			('` + prefix + `e9','` + workerID + `','` + prefix + `j','` + prefix + `b2',1,1),
			('` + prefix + `e10','` + workerID + `','` + prefix + `b2','` + prefix + `e',1,1),
			('` + prefix + `e11','` + workerID + `','` + prefix + `b2','` + prefix + `t2',2,1)`,
	}
}

// v19MidGraphSQL 2026-10-21 上午那一版的出厂图（10 节点 / 11 边，含 doc-convert）。
//
// 这一张也是待替换的旧形状：doc-convert 随「渲染+转换合并」退场后**没有执行器**，
// 留在画布上的表现就是「点运行 → 报未知节点类型」，而不是「照旧跑出四种交付」。
func v19MidGraphSQL(prefix, workerID string) []string {
	return []string{
		`INSERT INTO agentloop_graphs(worker_id,loop_type,updated_at) VALUES('` + workerID + `','resume-template',1)`,
		`INSERT INTO agentloop_nodes(id,worker_id,type,order_no,task_desc,created_at,updated_at) VALUES
			('` + prefix + `s','` + workerID + `','start',1,'开始',1,1),
			('` + prefix + `t1','` + workerID + `','model',2,'思考（整理简历素材）',1,1),
			('` + prefix + `b1','` + workerID + `','branch',3,'成稿分流',1,1),
			('` + prefix + `td','` + workerID + `','tools',4,'工具（读素材）',1,1),
			('` + prefix + `mc','` + workerID + `','model-constraint',5,'约束生成（合模板 JSON）',1,1),
			('` + prefix + `tr','` + workerID + `','template-render',6,'渲染网页简历',1,1),
			('` + prefix + `dc','` + workerID + `','doc-convert',7,'转换交付文件',1,1),
			('` + prefix + `j','` + workerID + `','judge',8,'校验交付',1,1),
			('` + prefix + `b2','` + workerID + `','branch',9,'交付验收分流',1,1),
			('` + prefix + `e','` + workerID + `','end',10,'结束',1,1)`,
		`INSERT INTO agentloop_edges(id,worker_id,from_node,to_node,seq,created_at) VALUES
			('` + prefix + `e1','` + workerID + `','` + prefix + `s','` + prefix + `t1',1,1),
			('` + prefix + `e2','` + workerID + `','` + prefix + `t1','` + prefix + `b1',1,1),
			('` + prefix + `e3','` + workerID + `','` + prefix + `b1','` + prefix + `mc',1,1),
			('` + prefix + `e4','` + workerID + `','` + prefix + `b1','` + prefix + `td',2,1),
			('` + prefix + `e5','` + workerID + `','` + prefix + `td','` + prefix + `t1',1,1),
			('` + prefix + `e6','` + workerID + `','` + prefix + `mc','` + prefix + `tr',1,1),
			('` + prefix + `e7','` + workerID + `','` + prefix + `tr','` + prefix + `dc',1,1),
			('` + prefix + `e8','` + workerID + `','` + prefix + `dc','` + prefix + `j',1,1),
			('` + prefix + `e9','` + workerID + `','` + prefix + `j','` + prefix + `b2',1,1),
			('` + prefix + `e10','` + workerID + `','` + prefix + `b2','` + prefix + `e',1,1),
			('` + prefix + `e11','` + workerID + `','` + prefix + `b2','` + prefix + `t1',2,1)`,
	}
}

// v19Open 建库：两张 resume-template 画布都播成旧形状，w_mod 那张随后被「用户改过一个节点的名字」。
//
// worker 必须带 model_config_json：迁移重播种时要从这一行继承反思模型配置，
// 传零值会让判定节点回落全局默认模型（无 provider/model/apiKey）而鉴权失败——
// 这条继承本身就是被测对象之一（见 workerConfigForLoop 那段注释）。
func v19Open(t *testing.T) (*DataStore, string) {
	t.Helper()
	path := t.TempDir() + "/v19.db"
	ds, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("建库失败: %v", err)
	}
	stmts := []string{
		`INSERT INTO workers(id,name,role,system_prompt,mode,model_config_json,created_at,updated_at) VALUES
			('w_old','w_old','W角色','W提示词','agent','{"provider":"openai","model":"gpt-4"}',1,1),
			('w_mod','w_mod','W角色','W提示词','agent','{"provider":"openai","model":"gpt-4"}',1,1),
			('w_edge','w_edge','W角色','W提示词','agent','{"provider":"openai","model":"gpt-4"}',1,1),
			('w_mid','w_mid','W角色','W提示词','agent','{"provider":"openai","model":"gpt-4"}',1,1)`,
	}
	stmts = append(stmts, v19OldGraphSQL("o_", "w_old")...)
	stmts = append(stmts, v19OldGraphSQL("m_", "w_mod")...)
	stmts = append(stmts, v19OldGraphSQL("x_", "w_edge")...)
	stmts = append(stmts, v19MidGraphSQL("d_", "w_mid")...)
	// 用户动过的痕迹一：把成稿那一格改了名。签名按「类型|名字」逐条比，这一改就让整张画布退出替换范围。
	stmts = append(stmts, `UPDATE agentloop_nodes SET task_desc='我的成稿格' WHERE id='m_t1'`)
	// 用户动过的痕迹二：删掉判负回炉那一条边（节点一个没变、名字一个没改）。
	// 只比节点多重集时这一张会被当成「没动过」而整张重建——用户删掉的那条边于是又长了回来。
	stmts = append(stmts, `DELETE FROM agentloop_edges WHERE id='x_e11'`)
	if e := ds.Exec(func(db *sql.DB) error {
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				return err
			}
		}
		return nil
	}); e != nil {
		t.Fatalf("播种 v19 夹具失败: %v", e)
	}
	return ds, path
}

// v19Reopen 关库重开，让 NewDataStore 把整条迁移链（含 v19）再跑一遍。
func v19Reopen(t *testing.T, path string) *DataStore {
	t.Helper()
	opened, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("重开（跑迁移）失败: %v", err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	return opened
}

// v19NodeNames 某张画布的「类型|节点名」清单（排序后逐条可比），用于断言换形结果。
func v19NodeNames(t *testing.T, ds *DataStore, workerID string) []string {
	t.Helper()
	var out []string
	e := ds.Exec(func(db *sql.DB) error {
		rows, err := db.Query("SELECT type, task_desc FROM agentloop_nodes WHERE worker_id=? ORDER BY type, task_desc", workerID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var typ, name string
			if err := rows.Scan(&typ, &name); err != nil {
				return err
			}
			out = append(out, typ+"|"+name)
		}
		return rows.Err()
	})
	if e != nil {
		t.Fatalf("读节点清单失败: %v", e)
	}
	return out
}

// TestMigrateV19_ReplacesUntouchedFactoryCanvas 未被改过的那张换成新形状（9 节点，含两枚新类型）。
func TestMigrateV19_ReplacesUntouchedFactoryCanvas(t *testing.T) {
	ds, path := v19Open(t)
	if n := countWhere(t, ds, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_old'`); n != 9 {
		t.Fatalf("夹具应建出 9 个节点的旧图，实际 %d 个", n)
	}
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	opened := v19Reopen(t, path)

	got := v19NodeNames(t, opened, "w_old")
	want := map[string]bool{
		"start|开始": true, "model|思考（整理简历素材）": true, "branch|成稿分流": true,
		"tools|工具（读素材）": true, "model-constraint|约束生成（合模板 JSON）": true,
		"template-render|渲染并导出简历": true,
		"judge|校验交付": true, "branch|交付验收分流": true, "end|结束": true,
	}
	if len(got) != len(want) {
		t.Fatalf("换形后节点数=%d want %d（实际清单 %v）", len(got), len(want), got)
	}
	for _, k := range got {
		if !want[k] {
			t.Errorf("换形后的画布上还有 %q：这一格不属于新形状", k)
		}
	}
	// 边数随合并减到 10，且新链的两条出边都在（约束 → 渲染并导出 → 验收）。
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_edges WHERE worker_id='w_old'`); n != 10 {
		t.Fatalf("换形后边数=%d want 10", n)
	}
	// doc-convert 那一类已合并退场：留在画布上会因为找不到执行器直接报「未知节点类型」。
	for _, typ := range []string{"model-constraint", "template-render"} {
		if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_old' AND type=?`, typ); n != 1 {
			t.Fatalf("新类型 %s 应有 1 枚，实际 %d 枚", typ, n)
		}
	}
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_old' AND type='doc-convert'`); n != 0 {
		t.Fatalf("换形后还有 %d 枚 doc-convert：它已合并进 template-render", n)
	}
	// 继承 worker 的反思模型：判定节点没配独立模型时必须拿到 worker 那一份明文模型配置，
	// 否则运行期鉴权失败（这个坑在 worker 创建路径上踩过一次）。
	if n := countWhere(t, opened,
		`SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_old' AND type='judge' AND reflect_model_json LIKE '%gpt-4%'`); n != 1 {
		t.Fatal("[校验交付] 没有继承 worker 的模型配置：迁移里传零值 WorkerConfig 会让判定节点鉴权失败")
	}
}

// TestMigrateV19_ReplacesMergedAwayDocConvert 2026-10-21 上午那张（含 doc-convert）也要被换掉。
//
// 为什么单开一条：那一版的节点类型现在**没有执行器**，留着的代价不是「少一份 PDF」而是
// 「整轮点运行直接报未知节点类型」。签名命中两张旧表都要替换，这一条钉的是第二张。
func TestMigrateV19_ReplacesMergedAwayDocConvert(t *testing.T) {
	ds, path := v19Open(t)
	if n := countWhere(t, ds, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_mid'`); n != 10 {
		t.Fatalf("夹具应建出 10 个节点的合并前旧图，实际 %d 个", n)
	}
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	opened := v19Reopen(t, path)

	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_mid'`); n != 9 {
		t.Fatalf("换形后节点数=%d want 9（实际清单 %v）", n, v19NodeNames(t, opened, "w_mid"))
	}
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_mid' AND type='doc-convert'`); n != 0 {
		t.Fatalf("还留着 %d 枚 doc-convert：这一类型已合并进 template-render，跑起来会报未知节点类型", n)
	}
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_mid' AND task_desc='渲染并导出简历'`); n != 1 {
		t.Fatal("合并后的那一格没种上：这一张画布会缺渲染并导出那一环")
	}
}

// TestMigrateV19_LeavesUserEditedCanvasAlone 用户改过一个节点名字，整张画布原样留着。
//
// 为什么这一条是承重墙而不是边角：判据放宽成「loop_type 是 resume-template 就重建」，
// 存量库里用户在那张画布上加的每一枚节点、改的每一个名字都会被静默抹掉——播种不变量不许删用户画布。
func TestMigrateV19_LeavesUserEditedCanvasAlone(t *testing.T) {
	ds, path := v19Open(t)
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	opened := v19Reopen(t, path)

	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_mod'`); n != 9 {
		t.Fatalf("被改过的画布不该被动，节点数=%d want 9", n)
	}
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_mod' AND task_desc='我的成稿格'`); n != 1 {
		t.Fatal("用户改的那个节点名字没了：签名判据没有挡住替换")
	}
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_mod' AND type='model-constraint'`); n != 0 {
		t.Fatal("被改过的画布上出现了新节点：替换范围越界")
	}
}

// TestMigrateV19_LeavesDetachedEdgeCanvasAlone 节点一个没改、但删掉过一条边的画布同样不动。
//
// 为什么这一条与「改过名字」那条要各写一遍：签名有两半（节点多重集 + 边数），
// 只钉其中一半时，另一半被摘掉判据都不红——而「用户删掉的那条回炉边长回来了」正是最容易被
// 读成「画布自己坏了」的那种静默改动。
func TestMigrateV19_LeavesDetachedEdgeCanvasAlone(t *testing.T) {
	ds, path := v19Open(t)
	if n := countWhere(t, ds, `SELECT COUNT(1) FROM agentloop_edges WHERE worker_id='w_edge'`); n != 10 {
		t.Fatalf("夹具应把那张画布删成 10 条边，实际 %d", n)
	}
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	opened := v19Reopen(t, path)

	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE worker_id='w_edge'`); n != 9 {
		t.Fatalf("删过边的画布不该被重建，节点数=%d want 9", n)
	}
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_edges WHERE worker_id='w_edge'`); n != 10 {
		t.Fatalf("被用户删掉的那条边回来了（边数=%d want 10）：签名没把边数算进去", n)
	}
}

// TestMigrateV19_Idempotent 二次启动零操作：新形状不再匹配旧签名。
func TestMigrateV19_Idempotent(t *testing.T) {
	ds, path := v19Open(t)
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	first := v19Reopen(t, path)
	names := v19NodeNames(t, first, "w_old")
	if err := first.Close(); err != nil {
		t.Fatalf("二次关库失败: %v", err)
	}
	second := v19Reopen(t, path)
	again := v19NodeNames(t, second, "w_old")
	if len(names) != len(again) {
		t.Fatalf("二次启动把画布又换了一遍：%d → %d", len(names), len(again))
	}
	for i := range names {
		if names[i] != again[i] {
			t.Fatalf("二次启动改了节点 %q → %q（迁移必须只跑一次效果）", names[i], again[i])
		}
	}
}
