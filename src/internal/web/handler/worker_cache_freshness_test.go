package handler

// 第 9 轮 · P1-D 的**行为判据**：workers 的那份读穿缓存与库能不能各说各话。
//
// 形状是这样的：WorkerByID 是读穿缓存，只在「保存 / 删除 worker / 改工作目录」三处失效；
// 而 workers 行还有**第四个写出口** `UpdateDefaultSession`（删默认会话时清指针、
// 首次对话惰性生成指针），它写完不失效。于是进程内存里那份快照可以继续说「默认会话是 X」，
// 而库里已经写着 ''。单看这一条只是回显旧值，真正的后果在第二步：
// `update` 的基座就是**这份缓存快照**，而 DAO 的 Update 是**整行写回**
// （13 个列一个不落，default_session_id 在列）。所以任何一次「保存员工设置」都会把
// 那个已经提交到库里的指针**覆盖回旧快照里的值** —— 用户视角：我刚删掉的会话又变回默认会话。
//
// 于是两腿都要判，缺一不可：
//   腿1 写出口之后，读数必须与库一致（否则面板那一格显示的是内存里的旧世界）；
//   腿2 紧随其后的一次无关保存，不许把刚提交的列写回旧值（这才是「有用户可见后果」那一步）。
//
// 另一支（resolveSession 里惰性生成指针后不失效 ⇒ 陈旧快照能把指针抹回空）由
// workers_write_invalidate_fence_test.go 按整类覆盖：那条要走到聊天派发，路由层起不动它。

import (
	"path/filepath"
	"testing"

	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	wsvc "github.com/mowen/mowen-go/src/internal/web/services"
)

// newCacheFreshnessRouter 同一份 owner 上同时挂 worker CRUD 与会话路由——
// 本用例判的就是「两条路由共用同一份读穿缓存」这件事，分开起 owner 就证不了。
func newCacheFreshnessRouter(t *testing.T, db string) (*wsvc.Router, *dao.Factory) {
	t.Helper()
	dir := t.TempDir()
	factory, err := dao.NewFactory(filepath.Join(dir, db))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = factory.Close() })
	owner := NewWorkerHandler(nil, cfg.Create(dir), factory.ModelConfigs, factory.Workers, factory.Sessions,
		factory.Conversations, nil, nil, factory.Tasks, factory.Cycles, nil, nil, nil, nil)
	router := wsvc.NewRouter()
	NewWorkerCrudHandler(owner).register(router)
	NewSessionHandler(owner).register(router)
	return router, factory
}

func dbDefaultSession(t *testing.T, factory *dao.Factory, wid string) string {
	t.Helper()
	w, err := factory.Workers.FindByID(wid)
	if err != nil || w == nil {
		t.Fatalf("回读 worker 失败: %v", err)
	}
	return w.DefaultSessionID
}

// TestDeleteDefaultSession_LeavesNoStalePointerBehind 删掉默认会话这条写出口之后，
// 缓存读数必须跟着变，且紧随的一次无关保存不许把指针写回来。
func TestDeleteDefaultSession_LeavesNoStalePointerBehind(t *testing.T) {
	router, factory := newCacheFreshnessRouter(t, "v9-cache.db")

	// 夹具：建一个 worker 和一个会话，并把指针指向它（指针的存在是前置条件，不是被判的产品路径；
	// 被判的是**清指针**那一步之后读数还准不准）。
	const sid = "sess-v9-default"
	w, err := factory.Workers.Create(&daosvc.Worker{
		ID: "w-v9", Name: "缓存新鲜度员工", DefaultSessionID: sid, WorkingDir: t.TempDir(),
	})
	if err != nil || w == nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	if _, err := factory.Sessions.Ensure(sid, w.ID, "默认会话", "agent"); err != nil {
		t.Fatalf("建会话失败: %v", err)
	}
	if dbDefaultSession(t, factory, w.ID) != sid {
		t.Fatalf("前置条件不成立：库里指针没指过去，本用例将无事可判")
	}

	// 先把缓存烘热（detail 走 mustWorker → WorkerByID），快照里带着 sid。
	echo := crudEcho(t, router, "GET", "/api/ai/workers/"+w.ID, "")
	if echo["defaultSessionId"] != sid {
		t.Fatalf("前置：首次读数应回显 %s，实际 %v", sid, echo["defaultSessionId"])
	}

	// 产品路径：删掉那张被指着为默认的会话 ⇒ deleteSession 把库里的指针清空。
	if code, resp := doReq(t, router, "DELETE", "/api/ai/workers/"+w.ID+"/sessions/"+sid, ""); code != 200 || resp["ok"] != true {
		t.Fatalf("删除默认会话失败：code=%d resp=%v", code, resp)
	}
	if got := dbDefaultSession(t, factory, w.ID); got != "" {
		t.Fatalf("前置：删除后库里的指针应已清空，实际 %q", got)
	}

	// 腿1：库已经改了，读数（面板那一格）必须跟着改。
	echo = crudEcho(t, router, "GET", "/api/ai/workers/"+w.ID, "")
	if echo["defaultSessionId"] != "" {
		t.Fatalf("删掉默认会话后，%s 仍把旧会话 id 当默认值回显（库里已是空串）："+
			"读穿缓存没有跟着这次写出口失效，面板显示的是内存里的旧世界：%v", "GET /api/ai/workers/:id", echo["defaultSessionId"])
	}

	// 腿2：一次与指针毫无关系的保存（只改 mode），不许把刚提交的指针覆盖回旧快照里的值。
	crudEcho(t, router, "PUT", "/api/ai/workers/"+w.ID, `{"mode":"plan"}`)
	if got := dbDefaultSession(t, factory, w.ID); got != "" {
		t.Fatalf("这一次只改 mode 的保存把库里的默认会话指针写回了 %q（删除后本该是空串）"+
			"：update 的基座是缓存快照，而 DAO 的 Update 是整行写回 ⇒ 「刚删掉的默认会话」被静默撤销，"+
			"而下一次不带 sessionId 的聊天会落回那张已软删的会话", got)
	}
}
