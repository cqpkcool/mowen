package handler

import (
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	wsvc "github.com/mowen/mowen-go/src/internal/web/services"
)

// insertFailsSessions 让 Insert 如实失败，其余方法透传真 DAO。
//
// 为什么用替身而不是把真库搞到「父行缺失」：真 DAO 的那条分支由 dao/impl 的
// TestEnsure_FailsWithoutWorkerRow 负责证明；本文件只管一件事 —— 端点拿到错误后
// 不能照样回 200。
type insertFailsSessions struct {
	daosvc.IWorkerSessionDao
}

func (insertFailsSessions) Insert(*daosvc.WorkerSession) error {
	return common.ErrNotFound("workers 行不存在: w-new")
}

// TestCreateSession_DoesNotReportSuccessOnInsertFailure 建会话失败必须回错误，
// 而不是回一个带 id 的 200。
//
// 后者是整条链最难查的形态：前端拿到 id 就以为会话建好了，之后每一条消息都在
// 记忆层命中「父会话行不存在」→ 只记一条 Warn 就跳过，用户视角是「聊了一堆，什么都没留下」。
func TestCreateSession_DoesNotReportSuccessOnInsertFailure(t *testing.T) {
	dir := t.TempDir()
	factory, err := dao.NewFactory(filepath.Join(dir, "s.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	defer factory.Close()

	if _, err := factory.Workers.Create(&daosvc.Worker{ID: "w-new", Name: "新建会话员工"}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	owner := NewWorkerHandler(nil, cfg.Create(dir), nil, factory.Workers, insertFailsSessions{factory.Sessions},
		factory.Conversations, nil, nil, factory.Tasks, factory.Cycles, nil, nil, nil, nil)
	router := wsvc.NewRouter()
	NewSessionHandler(owner).register(router)

	code, resp := doReq(t, router, "POST", "/api/ai/workers/w-new/sessions", `{"title":"占位会话"}`)
	if code == 200 || resp["ok"] == true {
		t.Fatalf("落库失败却回了成功（code=%d resp=%v）：前端会拿着这个 phantom 会话 id 继续聊", code, resp)
	}
	if code != 404 {
		t.Fatalf("父行缺失应回 404（NOT_FOUND），实际 code=%d resp=%v", code, resp)
	}
	if n := len(mustListSessions(t, factory, "w-new")); n != 0 {
		t.Fatalf("报错的同时库里却有 %d 行会话", n)
	}
}

func mustListSessions(t *testing.T, factory *dao.Factory, workerID string) []*daosvc.WorkerSession {
	t.Helper()
	list, err := factory.Sessions.ListByWorker(workerID)
	if err != nil {
		t.Fatalf("列出会话失败: %v", err)
	}
	return list
}

// TestCreateSession_WritesTheRowItHandsBack 回给前端的那个 id 必须在库里数得到。
//
// 只断言 200 不够：吞掉写失败的旧实现同样回 200，而且回显的就是它自己生成的 id。
func TestCreateSession_WritesTheRowItHandsBack(t *testing.T) {
	dir := t.TempDir()
	factory, err := dao.NewFactory(filepath.Join(dir, "ok.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	defer factory.Close()

	if _, err := factory.Workers.Create(&daosvc.Worker{ID: "w-ok", Name: "正常员工"}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	owner := NewWorkerHandler(nil, cfg.Create(dir), nil, factory.Workers, factory.Sessions,
		factory.Conversations, nil, nil, factory.Tasks, factory.Cycles, nil, nil, nil, nil)
	router := wsvc.NewRouter()
	NewSessionHandler(owner).register(router)

	code, resp := doReq(t, router, "POST", "/api/ai/workers/w-ok/sessions", `{"title":"真会话"}`)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("建会话应 200/ok，实际 code=%d resp=%v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	sid, _ := data["id"].(string)
	if sid == "" {
		t.Fatalf("响应没带回话 id：%v", resp)
	}
	if s, err := factory.Sessions.FindByID(sid); err != nil || s == nil {
		t.Fatalf("回给前端的会话 %s 不在库里（err=%v）：报成功与有那一行必须是同一件事", sid, err)
	}
}
