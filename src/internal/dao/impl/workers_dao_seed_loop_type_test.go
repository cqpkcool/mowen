package impl

// 本文件守护「新建员工时按所选画布类型铺图」这一条链的落库形状。
//
// 后果错法有两种，都只在这一条链上：把 SeedAgentLoopOfType 改回 SeedDefaultAgentLoop，
// 预设上选的那张画布就永远不会生效（员工照旧拿标准循环，且没有任何报错）；
// 把类型读错列，图铺对了但 agentloop_graphs.loop_type 记成 standard，
// 画布面板下次显示的仍是「标准循环」。所以两格都要量：类型列 + 真铺出来的节点数。

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// workerLoopGraphShape 取某员工画布的（记录类型、节点数）。
// 节点数从图里现量，不抄常量：模板增删节点时这条判据跟着走，不会变成第二份事实。
func workerLoopGraphShape(t *testing.T, ds *DataStore, workerID string) (string, int) {
	t.Helper()
	graph, nodes, _, err := loopdao.ListLoopGraph(ds.DB(), workerID)
	if err != nil {
		t.Fatalf("ListLoopGraph(%s): %v", workerID, err)
	}
	if graph == nil {
		t.Fatalf("员工 %s 没有画布：创建时根本没 seeds", workerID)
	}
	return graph.LoopType, len(nodes)
}

// mustInsertRefWorker 手插一行 workers 只为了满足 agentloop_graphs 的外键。
// 走原生 INSERT 而不是 WorkersDao.Create：后者自己就会 seeds 一张 standard 图，
// 基准就得不到了。
func mustInsertRefWorker(t *testing.T, ds *DataStore, id string) {
	t.Helper()
	if e := ds.Exec(func(db *sql.DB) error {
		_, err := db.Exec("INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)",
			id, "基准-"+id, 1, 1)
		return err
	}); e != nil {
		t.Fatalf("插基准员工行失败(%s): %v", id, e)
	}
}

// TestWorkersDaoCreateSeedsPresetCanvasType 逐类验「SeedLoopType → 库里那张画布」。
//
// 每条拿「同一类型直接 seeds 出来的规范图」当基准比节点数：这样判据问的是
// 「员工创建这条路铺的图和模板铺的一不一样」，而不是「节点数是不是我抄的那个数」。
func TestWorkersDaoCreateSeedsPresetCanvasType(t *testing.T) {
	ds, err := NewDataStore(filepath.Join(t.TempDir(), "seed.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	defer ds.Close()
	wd := NewWorkersDao(ds)

	for _, m := range loopdao.LoopTemplateTypes() {
		created, e := wd.Create(&services.Worker{Name: "员工-" + m.Type, SeedLoopType: m.Type})
		if e != nil {
			t.Fatalf("创建员工失败(%s): %v", m.Type, e)
		}
		gotType, gotNodes := workerLoopGraphShape(t, ds, created.ID)
		if gotType != m.Type {
			t.Errorf("%s：agentloop_graphs.loop_type 记成了 %q", m.Type, gotType)
		}

		// 基准：同一类型经 SeedAgentLoopOfType 直接铺到另一个 worker id 上。
		// 那条 id 先手插一行 workers：agentloop_graphs.worker_id 有外键，
		// 借来的 id 没有父行会直接撞 FK（这条链上外键是真在生效的，别绕开它）。
		refID := "ref-" + m.Type
		mustInsertRefWorker(t, ds, refID)
		if e := loopdao.SeedAgentLoopOfType(ds.DB(), refID, m.Type, loopdao.WorkerConfig{}); e != nil {
			t.Fatalf("铺基准图失败(%s): %v", m.Type, e)
		}
		refType, refNodes := workerLoopGraphShape(t, ds, refID)
		if refType != m.Type || gotNodes != refNodes {
			t.Errorf("%s：创建员工铺出的节点数=%d，模板铺出的是=%d（画布类型走通了但图不是那张）", m.Type, gotNodes, refNodes)
		}
		if gotNodes == 0 {
			t.Errorf("%s：节点数为 0，seeds 实际没落地", m.Type)
		}
	}
}

// TestWorkersDaoCreateWithoutSeedTypeKeepsStandard 没带类型时必须落在标准循环：
// 「没选预设」与「预设不表态」都该是今天的行为，不能被任何一个缺省改掉。
func TestWorkersDaoCreateWithoutSeedTypeKeepsStandard(t *testing.T) {
	ds, err := NewDataStore(filepath.Join(t.TempDir(), "unset.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	defer ds.Close()
	wd := NewWorkersDao(ds)

	created, e := wd.Create(&services.Worker{Name: "没选画布的员工"})
	if e != nil {
		t.Fatalf("创建员工失败: %v", e)
	}
	gotType, gotNodes := workerLoopGraphShape(t, ds, created.ID)
	if gotType != loopdao.LoopTypeStandard {
		t.Errorf("不表态应铺标准循环，实际 loop_type=%q", gotType)
	}
	if gotNodes == 0 {
		t.Error("标准循环没铺出节点")
	}
	// 另一条：给了个库里认不出的值（例如别的版本写死的名字）也只回落 standard，不报错、不建半张图。
	other, e := wd.Create(&services.Worker{Name: "类型写错的员工", SeedLoopType: "photoshop-loop"})
	if e != nil {
		t.Fatalf("创建员工失败: %v", e)
	}
	if t2, _ := workerLoopGraphShape(t, ds, other.ID); t2 != loopdao.LoopTypeStandard {
		t.Errorf("未知类型应经 NormalizeLoopType 回落 standard，实际=%q", t2)
	}
}

// TestWorkersDaoSeedLoopTypeIsNotPersisted SeedLoopType 只被创建那一句读走：
// workers 表没有这一列，所以它既不该落库、也不该出现在对外 JSON 里
// （出现了，前端就会以为员工的画布类型可以从这里回写）。
func TestWorkersDaoSeedLoopTypeIsNotPersisted(t *testing.T) {
	ds, err := NewDataStore(filepath.Join(t.TempDir(), "nopersist.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	defer ds.Close()
	wd := NewWorkersDao(ds)

	created, e := wd.Create(&services.Worker{Name: "不落库的类型", SeedLoopType: loopdao.LoopTypeWordDoc})
	if e != nil {
		t.Fatalf("创建员工失败: %v", e)
	}
	if s := created.ToJSON().String(); strings.Contains(s, "SeedLoopType") || strings.Contains(s, "seedLoopType") {
		t.Errorf("员工 JSON 泄露了 SeedLoopType：%s", s)
	}
	// 读回来必须是空值：这一列没有被持久化，Update 那条路也不该把它当「当前画布类型」。
	back, e := wd.FindByID(created.ID)
	if e != nil || back == nil {
		t.Fatalf("读回员工失败: %v", e)
	}
	if back.SeedLoopType != "" {
		t.Errorf("SeedLoopType 被存下来了（%q），它只能是创建入参", back.SeedLoopType)
	}
}
