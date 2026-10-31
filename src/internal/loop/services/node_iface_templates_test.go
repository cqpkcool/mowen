package services_test

// 出厂画布 ⇔ 节点接口判据的一致性用例。
//
// 为什么单独一条用例：连线兼容判据（dao.EdgeVerdictOf）只拦「新建连线」，不进
// ValidateForRun，所以播种路径本身不会因为判据而失败——**它红不了**。
// 于是「出厂模板里其实存在一条不兼容的边」这件事只有在这里能被发现：
// 用户一打开默认画布、想照原样补一条同类连线就会被拒，而卡片上的「接口」页签
// 又写着这种连法合法，两张脸从此分叉。
//
// 分母取 LoopTemplateTypes()（对外展示的模板清单）而不是判据表自己：
// 新增模板自动被覆盖，新增节点类型漏接线时这里会报「模板没被播种出来」。

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

func TestFactoryCanvasesSatisfyInterfaceMatrix(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	now := time.Now().UnixMilli()
	for i, meta := range loopdao.LoopTemplateTypes() {
		wid := "if" + strconv.Itoa(i)
		// agentloop_graphs.worker_id 有外键：先建 workers 行（Insert 不再吞外键错，见优化方案 T-18）。
		if _, e := db.Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)`, wid, "iface-"+wid, now, now); e != nil {
			t.Fatalf("insert worker: %v", e)
		}
		if err := loopdao.SeedAgentLoopOfType(db, wid, meta.Type, loopdao.WorkerConfig{}); err != nil {
			t.Fatalf("模板 %s 播种失败: %v", meta.Type, err)
		}
		_, ns, es, e := loopdao.ListLoopGraph(db, wid)
		if e != nil {
			t.Fatalf("模板 %s 读图失败: %v", meta.Type, e)
		}
		byID := map[string]*loopdao.LoopNode{}
		for _, n := range ns {
			byID[n.ID] = n
		}
		if len(es) == 0 {
			t.Fatalf("模板 %s 播种出了零条连线：夹具或播种分支坏了，本用例就成了恒绿", meta.Type)
		}
		for _, e := range es {
			fn, tn := byID[e.FromNode], byID[e.ToNode]
			if fn == nil || tn == nil {
				t.Fatalf("模板 %s 有一条连线端点不在节点表里", meta.Type)
			}
			ok, reason := loopdao.EdgeVerdictOf(fn.Type, tn.Type)
			if !ok {
				t.Errorf("模板 %s 的出厂连线「%s(%s) → %s(%s)」被接口判据拒绝：%s\n"+
					"要么判据与该模板不符，要么这条边本就不该在出厂图里——两者都得在这儿说清楚。",
					meta.Type, fn.TaskDesc, fn.Type, tn.TaskDesc, tn.Type, reason)
			}
		}
		fmt.Printf("模板 %s：%d 条连线全部兼容\n", meta.Type, len(es))
	}
}
