package handler

// 本文件守护「新建员工时带上角色预设的建议画布」这条 HTTP 契约。
//
// 它要防的两个失效都是静默的：create 漏读 loopType ⇒ 员工照旧拿标准循环，
// 而预设卡上明明白白写着 e2e-test，列表与画布两边各说一套；
// update 也认这一格 ⇒ 用户套一张预设到已有员工身上，辛苦手绘的画布被整条重铺
// （这是当初拍板「只在创建时铺」的理由，必须有用例钉着，不然下一个人会「顺手补齐」）。

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	wsvc "github.com/mowen/mowen-go/src/internal/web/services"
)

// workerGraphShape 从库里现量某员工的画布类型与节点数。
// 刻意不读 HTTP 响应：响应里没有这一格，从响应猜等于没验落库。
func workerGraphShape(t *testing.T, f *dao.Factory, workerID string) (string, int) {
	t.Helper()
	graph, nodes, _, err := loopdao.ListLoopGraph(f.DB(), workerID)
	if err != nil {
		t.Fatalf("ListLoopGraph(%s): %v", workerID, err)
	}
	if graph == nil {
		t.Fatalf("员工 %s 没有画布：创建时根本没 seeds", workerID)
	}
	return graph.LoopType, len(nodes)
}

// createWorkerViaHTTP 建一名员工并回它的 id。
func createWorkerViaHTTP(t *testing.T, router *wsvc.Router, body string) string {
	t.Helper()
	code, resp := doReq(t, router, "POST", "/api/ai/workers", body)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("创建员工失败：code=%d resp=%v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	id, _ := data["id"].(string)
	if id == "" {
		t.Fatalf("创建没回 id：%v", resp)
	}
	return id
}

// TestWorkerCreateCarriesPresetCanvasType 创建带 loopType ⇒ 库里那张画布就是那一类，
// 且铺的是那张图的节点数（类型记对了但图没换，等于画布面板一重铺就露馅）。
func TestWorkerCreateCarriesPresetCanvasType(t *testing.T) {
	router, f := newWorkerCrudRouter(t, "seedtype.db")

	id := createWorkerViaHTTP(t, router, `{"name":"e2e 前端员工","loopType":"`+loopdao.LoopTypeE2ETest+`"}`)
	gotType, gotNodes := workerGraphShape(t, f, id)
	if gotType != loopdao.LoopTypeE2ETest {
		t.Errorf("loop_type 应记成 e2e-test，实际=%q", gotType)
	}

	// 基准：没带这一格的员工（=今天的行为）应当是标准循环，且节点数与上面那张不同。
	// 若哪天两类模板节点数撞了，这条会退化成只看类型，所以下面再单独钉「基准必须是 standard」。
	baseID := createWorkerViaHTTP(t, router, `{"name":"没带画布的员工"}`)
	baseType, baseNodes := workerGraphShape(t, f, baseID)
	if baseType != loopdao.LoopTypeStandard {
		t.Fatalf("不带 loopType 应铺标准循环，实际=%q", baseType)
	}
	if gotNodes == baseNodes {
		t.Errorf("e2e-test 铺出的节点数与标准循环相同（%d），类型八成没真生效", gotNodes)
	}

	// 不表态（显式空串）也走 standard：前端「清空这一格」发回来的就是空串。
	unsetID := createWorkerViaHTTP(t, router, `{"name":"清空画布的员工","loopType":""}`)
	if ut, _ := workerGraphShape(t, f, unsetID); ut != loopdao.LoopTypeStandard {
		t.Errorf("显式不表态应铺标准循环，实际=%q", ut)
	}
}

// TestWorkerCreateRejectsUnknownCanvasType 认不出的类型当场 400 且不建员工：
// 静默回落 standard 会让用户以为选了那张图，而「建了个不对的员工」比保存失败更难收拾。
func TestWorkerCreateRejectsUnknownCanvasType(t *testing.T) {
	router, f := newWorkerCrudRouter(t, "badtype.db")

	before, err := f.Workers.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	code, resp := doReq(t, router, "POST", "/api/ai/workers", `{"name":"类型写错的员工","loopType":"photoshop-loop"}`)
	if code != 400 {
		t.Fatalf("非法 loopType 应 400，实际 code=%d resp=%v", code, resp)
	}
	after, _ := f.Workers.List()
	if len(after) != len(before) {
		t.Errorf("被拦下的创建仍建出了员工：%d → %d", len(before), len(after))
	}
}

// TestWorkerUpdateIgnoresCanvasType 已有员工绝不因套预设被重铺画布。
//
// 更新接口刻意不认 loopType：用户手绘的图（以及画布面板上切好的类型）只有一个主人，
// 就是画布本身。预设那一格只在「新建员工」这一下生效。
func TestWorkerUpdateIgnoresCanvasType(t *testing.T) {
	router, f := newWorkerCrudRouter(t, "updatetype.db")

	id := createWorkerViaHTTP(t, router, `{"name":"手绘过画布的员工","loopType":"`+loopdao.LoopTypePSDesigner+`"}`)
	typeBefore, nodesBefore := workerGraphShape(t, f, id)

	code, resp := doReq(t, router, "PUT", "/api/ai/workers/"+id,
		`{"name":"手绘过画布的员工","loopType":"`+loopdao.LoopTypeSimple+`"}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("带 loopType 的更新不该失败（这一格在更新里是被忽略的）：code=%d resp=%v", code, resp)
	}
	typeAfter, nodesAfter := workerGraphShape(t, f, id)
	if typeBefore != loopdao.LoopTypePSDesigner {
		t.Fatalf("夹具前提不成立：创建后 loop_type=%q", typeBefore)
	}
	if typeAfter != loopdao.LoopTypePSDesigner || nodesAfter != nodesBefore {
		t.Errorf("更新把已有员工的画布重铺了：%q/%d → %q/%d", typeBefore, nodesBefore, typeAfter, nodesAfter)
	}
}
