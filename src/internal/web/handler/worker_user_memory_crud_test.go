package handler

import (
	"path/filepath"
	"testing"

	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	wsvc "github.com/mowen/mowen-go/src/internal/web/services"
)

// newWorkerCrudRouter 起一个只挂 worker CRUD 的路由 + 真 SQLite。
// 其余依赖一律给真 DAO、给不了的传 nil：本文件只走增/查/改三条腿，不碰调度与聊天。
func newWorkerCrudRouter(t *testing.T, db string) (*wsvc.Router, *dao.Factory) {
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
	return router, factory
}

// 三处读数：HTTP 回显（前端真正看得见的那一份）、DB 列（落没落盘）、以及**换一个 handler 实例**
// 之后的回显（证明活在库里而不是活在进程内缓存里）。
func crudEcho(t *testing.T, router *wsvc.Router, method, path, body string) map[string]any {
	t.Helper()
	code, resp := doReq(t, router, method, path, body)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("%s %s 失败：code=%d resp=%v", method, path, code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	if data == nil {
		t.Fatalf("%s %s 回了成功却没有 data：%v", method, path, resp)
	}
	return data
}

// TestWorkerUserMemoryCRUDRoundTrip 用户记忆这条 UI 承诺的持久化往返。
//
// 阶段 1 把「留空即继承全局默认」定成口径，于是这一族最坏的失效形状有四个，各自都要一格：
//   ① 写了没落库（列没接上 / 键名对不上）→ 用户每天填一遍，重启全没；
//   ② 改了不生效（update 分支漏认这个键）→ 面板显示新值、注入的还是旧值；
//   ③ 一次没带这个键的 PUT 把它顺手抹掉 → 面板分栏提交时静默丢记忆；
//   ④ 清空不生效（`has()` 那条分支对空串放行与否）→ 「一致则留空」的前端根本清不掉 worker 的
//      覆盖值，继承链断在最后一公里：明明该回落全局，却永远带着那一份旧记忆。
//
// 每一格都按「HTTP 回显 + 真库列」两项一起对：只看响应会放过「内存里改了、没写盘」，
// 只看库会放过「写了盘但回显用的是另一个键名，前端读不到」。
func TestWorkerUserMemoryCRUDRoundTrip(t *testing.T) {
	router, factory := newWorkerCrudRouter(t, "um.db")

	// 腿1 建：UI 的 userMemory → workers.user_memory 列
	created := crudEcho(t, router, "POST", "/api/ai/workers",
		`{"name":"记忆往返员工","userMemory":"用户偏好中文回复，包管理器用 pnpm"}`)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("创建没回 id：%v", created)
	}
	if got := created["userMemory"]; got != "用户偏好中文回复，包管理器用 pnpm" {
		t.Fatalf("创建响应没回显 userMemory（前端会以为没保存上）：%v", got)
	}
	row, err := factory.Workers.FindByID(id)
	if err != nil {
		t.Fatalf("回读 worker 失败: %v", err)
	}
	if row.UserMemory != "用户偏好中文回复，包管理器用 pnpm" {
		t.Fatalf("userMemory 没落进 workers.user_memory 列，实际 %q", row.UserMemory)
	}

	// 腿2 查：detail 的驼峰与下划线两种写法都要有（前端两处读法并存）
	detail := crudEcho(t, router, "GET", "/api/ai/workers/"+id, "")
	if detail["userMemory"] != row.UserMemory || detail["user_memory"] != row.UserMemory {
		t.Fatalf("detail 回显与库里不一致：userMemory=%v user_memory=%v，库里 %q",
			detail["userMemory"], detail["user_memory"], row.UserMemory)
	}

	// 腿3 改：新值必须同时进库和进出参（update 分支漏认这个键时，回显还是那份旧值）
	upd := crudEcho(t, router, "PUT", "/api/ai/workers/"+id, `{"userMemory":"用户是数据工程师，第一次碰这个仓库"}`)
	if upd["userMemory"] != "用户是数据工程师，第一次碰这个仓库" {
		t.Fatalf("更新没生效：%v", upd["userMemory"])
	}
	row, _ = factory.Workers.FindByID(id)
	if row.UserMemory != "用户是数据工程师，第一次碰这个仓库" {
		t.Fatalf("更新只活在响应里，库里仍是 %q", row.UserMemory)
	}

	// 腿4 不带这个键的 PUT 不许顺手抹掉它（面板每栏各自提交，漏键即静默丢记忆）
	crudEcho(t, router, "PUT", "/api/ai/workers/"+id, `{"mode":"plan"}`)
	row, _ = factory.Workers.FindByID(id)
	if row.UserMemory != "用户是数据工程师，第一次碰这个仓库" {
		t.Fatalf("一次没带 userMemory 的更新把记忆抹掉了，库里现在是 %q", row.UserMemory)
	}

	// 腿5 清空：留空＝回落全局默认，这是「一致则留空」的发车动作，必须真能清空
	cleared := crudEcho(t, router, "PUT", "/api/ai/workers/"+id, `{"userMemory":""}`)
	if cleared["userMemory"] != "" {
		t.Fatalf("清空没回显空串（前端会把它当没改）：%q", cleared["userMemory"])
	}
	row, _ = factory.Workers.FindByID(id)
	if row.UserMemory != "" {
		t.Fatalf("留空没落库，库里仍是 %q：继承链断在这里，该 worker 会永远带着那份旧记忆", row.UserMemory)
	}
}
