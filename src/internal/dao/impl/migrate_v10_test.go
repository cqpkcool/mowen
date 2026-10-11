package impl

import (
	"database/sql"
	"encoding/json"
	"testing"
)

// v10 夹具的画法：先在新库里建出「合并前」的存量现场（独立压缩节点 + 指向它的连线与分流规则），
// 关库、重开让迁移跑，再断言升级后的图。播种是幂等跳过，所以这一步模拟的正是老用户升级那一刻。

func v10MustExec(t *testing.T, ds *DataStore, stmts []string) {
	t.Helper()
	if e := ds.Exec(func(db *sql.DB) error {
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				return err
			}
		}
		return nil
	}); e != nil {
		t.Fatalf("播种 v10 夹具失败: %v", e)
	}
}

// v10Seed 三张画布：
//   - w1：出厂那条线性回喂段，压缩节点单入单出、下游是模型节点 → 该带参接管；
//     下游模型节点自己填过 contextTokenBudget，且留空了一个 contextCharBudget，两条都不该被动。
//   - w2：压缩节点一出两路（用户自己改过图）→ 形状不规则，摘节点但不带参。
//   - w3：单入单出，但下游模型节点的 workConfig 是一份**坏 JSON**（用户手改过、改坏了）→
//     照样摘、照样接，但一个键都不往里写：覆盖它等于替用户丢掉那份改坏过的手改现场。
func v10Seed(t *testing.T, ds *DataStore) {
	t.Helper()
	v10MustExec(t, ds, []string{
		`INSERT INTO workers(id,name,created_at,updated_at) VALUES('w1','w1',1,1),('w2','w2',1,1),('w3','w3',1,1)`,
		`INSERT INTO agentloop_graphs(worker_id,updated_at) VALUES('w1',1),('w2',1),('w3',1)`,
		// —— w1 ——
		`INSERT INTO agentloop_nodes(id,worker_id,type,work_config_json,created_at,updated_at) VALUES
			('n_start','w1','start','{}',1,1),
			('n_model','w1','model','{}',1,1),
			('n_branch','w1','branch','{}',1,1),
			('n_compact','w1','compact','{"mode":"detect","contextTokenBudget":32000,"contextHeadProtect":4,"contextCharBudget":"","contextCompactEvery":3}',1,1),
			('n_after','w1','model','{"speaker":"助手","contextTokenBudget":9999}',1,1),
			('n_end','w1','end','{}',1,1)`,
		`INSERT INTO agentloop_edges(id,worker_id,from_node,to_node,seq,created_at) VALUES
			('e1','w1','n_start','n_model',1,1),
			('e2','w1','n_model','n_branch',1,1),
			('e3','w1','n_branch','n_compact',2,1),
			('e4','w1','n_compact','n_after',1,1),
			('e5','w1','n_after','n_end',1,1)`,
		// 分流规则里有一条指着压缩节点：节点没了之后这条规则永远不命中，必须跟着改指下游。
		`UPDATE agentloop_nodes SET branch_cond_json='{"rules":[{"type":"toolcalls","when":"any","to":"n_compact"}],"default":"n_end"}' WHERE id='n_branch'`,
		// —— w2：一出两路 ——
		`INSERT INTO agentloop_nodes(id,worker_id,type,work_config_json,created_at,updated_at) VALUES
			('m_start','w2','start','{}',1,1),
			('m_compact','w2','compact','{"mode":"force","contextHeadProtect":6}',1,1),
			('m_model','w2','model','{}',1,1),
			('m_other','w2','model','{}',1,1),
			('m_end','w2','end','{}',1,1)`,
		`INSERT INTO agentloop_edges(id,worker_id,from_node,to_node,seq,created_at) VALUES
			('f1','w2','m_start','m_compact',1,1),
			('f2','w2','m_compact','m_model',1,1),
			('f3','w2','m_compact','m_other',2,1)`,
		// —— w3：下游那格是坏 JSON（少了收尾的 `}`）——
		`INSERT INTO agentloop_nodes(id,worker_id,type,work_config_json,created_at,updated_at) VALUES
			('k_start','w3','start','{}',1,1),
			('k_compact','w3','compact','{"mode":"force","contextTokenBudget":123}',1,1),
			('k_model','w3','model','{"speaker":"助手",',1,1),
			('k_end','w3','end','{}',1,1)`,
		`INSERT INTO agentloop_edges(id,worker_id,from_node,to_node,seq,created_at) VALUES
			('h1','w3','k_start','k_compact',1,1),
			('h2','w3','k_compact','k_model',1,1)`,
	})
}

func v10WorkConfig(t *testing.T, ds *DataStore, nodeID string) map[string]any {
	t.Helper()
	var raw string
	e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(`SELECT work_config_json FROM agentloop_nodes WHERE id=?`, nodeID).Scan(&raw)
	})
	if e != nil {
		t.Fatalf("读节点 %s 的 workConfig 失败: %v", nodeID, e)
	}
	var out map[string]any
	if e := json.Unmarshal([]byte(raw), &out); e != nil {
		t.Fatalf("节点 %s 的 workConfig 迁移后不是合法 JSON（%q）: %v", nodeID, raw, e)
	}
	return out
}

// countWhere 数满足条件的行数（迁移是否幂等、有没有留下悬空连线，都用它判）。
func countWhere(t *testing.T, ds *DataStore, q string, args ...any) int {
	t.Helper()
	var n int
	e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(q, args...).Scan(&n)
	})
	if e != nil {
		t.Fatalf("计数失败（%s）: %v", q, e)
	}
	return n
}

// openV10Again 关库重开，让 NewDataStore 把整条迁移链再跑一遍。
func openV10Again(t *testing.T, path string) *DataStore {
	t.Helper()
	reopened, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("重开（跑迁移）失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	return reopened
}

func TestMigrateV10_TakeoverKeepsExistingParamsAndRetargetsRules(t *testing.T) {
	ds := newConvTestStore(t)
	// newConvTestStore 已经播了 worker/session，这里只补画布。
	v10Seed(t, ds)
	if n := countWhere(t, ds, `SELECT COUNT(1) FROM agentloop_nodes WHERE type='compact'`); n != 3 {
		t.Fatalf("夹具应建出 3 个独立压缩节点（合并前的存量现场），实际 %d 个", n)
	}
	path := ds.DBPath()
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}

	opened := openV10Again(t, path)

	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE type=?`, "compact"); n != 0 {
		t.Fatalf("独立压缩节点应全部摘掉（引擎已无该类型的执行器，留着就是跑到那格即 error），剩 %d 个", n)
	}
	// 摘掉之后不允许出现悬空连线：外键是级联删除，但中途显式删过一遍，所以这里查的是
	// 「迁移自己造出来的边」有没有指向已经不存在的节点。
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_edges e
		LEFT JOIN agentloop_nodes a ON a.id=e.from_node LEFT JOIN agentloop_nodes b ON b.id=e.to_node
		WHERE a.id IS NULL OR b.id IS NULL`); n != 0 {
		t.Fatalf("迁移后存在 %d 条悬空连线，该画布会被 ValidateForRun 判非法", n)
	}

	// 一进一出：n_branch 直连 n_after，且沿用「进入边」的 seq=2（换了 seq 会改画布走法）。
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_edges WHERE from_node='n_branch' AND to_node='n_after' AND seq=2`); n != 1 {
		t.Fatalf("n_branch 应直连 n_after 并保留原进入边 seq=2，实际 %d 条", n)
	}
	// 原来进出压缩节点的两条边不得残留。
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_edges WHERE from_node='n_compact' OR to_node='n_compact'`); n != 0 {
		t.Fatalf("压缩节点的连线应随之消失，剩 %d 条", n)
	}

	cfg := v10WorkConfig(t, opened, "n_after")
	if cfg["compressMode"] != "detect" {
		t.Fatalf("旧节点的 mode 应改名为 compressMode 搬过来（同名两个含义是必然踩的坑），got %#v", cfg["compressMode"])
	}
	// 模型节点自己填过 9999：迁移不得替它改成上游的 32000。
	if cfg["contextTokenBudget"] != float64(9999) {
		t.Fatalf("下游已有的同名键一律保留原值，got %#v", cfg["contextTokenBudget"])
	}
	if cfg["contextHeadProtect"] != float64(4) {
		t.Fatalf("没填过的参数该搬过来，got %#v", cfg["contextHeadProtect"])
	}
	if _, ok := cfg["contextCharBudget"]; ok {
		t.Fatal("留空 = 继承全局，不该把空串搬成一次覆盖")
	}
	// contextCompactEvery 在新白名单里已经没有代码读它：搬过去就是给用户一个假旋钮。
	if _, ok := cfg["contextCompactEvery"]; ok {
		t.Fatal("已退出判据的参数不得搬进模型节点（面板上有、代码里没有的假旋钮）")
	}
	if cfg["speaker"] != "助手" {
		t.Fatalf("模型节点原有的其他键不得被动，got %#v", cfg["speaker"])
	}

	var branchCfg string
	if e := opened.Exec(func(db *sql.DB) error {
		return db.QueryRow(`SELECT branch_cond_json FROM agentloop_nodes WHERE id='n_branch'`).Scan(&branchCfg)
	}); e != nil {
		t.Fatalf("读分流规则失败: %v", e)
	}
	var cond struct {
		Rules []struct {
			To string `json:"to"`
		} `json:"rules"`
		Default string `json:"default"`
	}
	if e := json.Unmarshal([]byte(branchCfg), &cond); e != nil {
		t.Fatalf("分流规则迁移后不是合法 JSON（%q）: %v", branchCfg, e)
	}
	if len(cond.Rules) != 1 || cond.Rules[0].To != "n_after" {
		t.Fatalf("指向压缩节点的分流规则应改指它的下游，否则那条边永远不命中、静默走 default，got %q", branchCfg)
	}
	if cond.Default != "n_end" {
		t.Fatalf("没指向被摘节点的目标一律不动，got %q", cond.Default)
	}
}

func TestMigrateV10_OddShapeDetachesWithoutParams(t *testing.T) {
	ds := newConvTestStore(t)
	v10Seed(t, ds)
	path := ds.DBPath()
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	opened := openV10Again(t, path)

	// 一出两路：仍然摘（残留一个跑不了的节点更糟），按 入×出 接上，但不猜哪个下游该带参。
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE id='m_compact'`); n != 0 {
		t.Fatalf("形状不规则的压缩节点也该摘掉，剩 %d 个", n)
	}
	for _, to := range []string{"m_model", "m_other"} {
		if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_edges WHERE from_node='m_start' AND to_node=?`, to); n != 1 {
			t.Fatalf("m_start 应直连 %s（否则下游没有入边，整张画布会被判非法），实际 %d 条", to, n)
		}
	}
	if cfg := v10WorkConfig(t, opened, "m_model"); len(cfg) != 0 {
		t.Fatalf("形状不规则时不得把参数塞进任意一个下游，got %#v", cfg)
	}
}

// v10BrokenCfg w3 下游那格的原样：一份改坏了的 JSON（少了收尾的花括号）。
const v10BrokenCfg = `{"speaker":"助手",`

// TestMigrateV10_BrokenDownstreamConfigIsLeftAlone 坏 JSON 的那一格只准被绕过，不准被重写。
//
// 形状完全合规（单入单出、下游是模型节点），所以带参这条路会走到它面前。此时把压缩参数写进去
// 等于替用户丢掉那份「改坏了但改过」的现场：解析不出东西就无从判断用户原本想写什么，唯一诚实的
// 做法是摘节点、接边，那一格一个字都不动，坏配置留在原处等用户自己发现。
func TestMigrateV10_BrokenDownstreamConfigIsLeftAlone(t *testing.T) {
	ds := newConvTestStore(t)
	v10Seed(t, ds)
	path := ds.DBPath()
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	opened := openV10Again(t, path)

	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_nodes WHERE id='k_compact'`); n != 0 {
		t.Fatalf("下游配置坏了也该摘节点（留着就是一个跑到那格即 error 的节点），剩 %d 个", n)
	}
	if n := countWhere(t, opened, `SELECT COUNT(1) FROM agentloop_edges WHERE from_node='k_start' AND to_node='k_model'`); n != 1 {
		t.Fatalf("摘完必须把 k_start 直连 k_model（否则模型节点没有入边，整张画布被判非法），实际 %d 条", n)
	}
	var raw string
	if e := opened.Exec(func(db *sql.DB) error {
		return db.QueryRow(`SELECT work_config_json FROM agentloop_nodes WHERE id='k_model'`).Scan(&raw)
	}); e != nil {
		t.Fatalf("读 k_model 的 workConfig 失败: %v", e)
	}
	if raw != v10BrokenCfg {
		t.Fatalf("迁移重写了用户那份坏配置（%q → %q）：读不出内容就不该动手", v10BrokenCfg, raw)
	}
}

func TestMigrateV10_Idempotent(t *testing.T) {
	ds := newConvTestStore(t)
	v10Seed(t, ds)
	path := ds.DBPath()
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	first := openV10Again(t, path)
	nodes := countWhere(t, first, `SELECT COUNT(1) FROM agentloop_nodes`)
	edges := countWhere(t, first, `SELECT COUNT(1) FROM agentloop_edges`)
	after := v10WorkConfig(t, first, "n_after")
	if err := first.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}

	second := openV10Again(t, path)
	if n := countWhere(t, second, `SELECT COUNT(1) FROM agentloop_nodes`); n != nodes {
		t.Fatalf("第二次启动不该再动图：节点 %d → %d", nodes, n)
	}
	if n := countWhere(t, second, `SELECT COUNT(1) FROM agentloop_edges`); n != edges {
		t.Fatalf("第二次启动不该再补边：连线 %d → %d", edges, n)
	}
	if got := v10WorkConfig(t, second, "n_after"); !sameJSON(t, after, got) {
		t.Fatalf("第二次启动不得改模型节点的参数：%#v → %#v", after, got)
	}
}

func sameJSON(t *testing.T, a, b map[string]any) bool {
	t.Helper()
	ja, ea := json.Marshal(a)
	jb, eb := json.Marshal(b)
	if ea != nil || eb != nil {
		t.Fatalf("序列化失败: %v / %v", ea, eb)
	}
	return string(ja) == string(jb)
}
