package handler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// TestWorkerByID_CacheAndInvalidate 验证 per-worker 配置缓存行为：
//  1. 首次读取后写缓存；未失效前即使 DB 已变更，WorkerByID 仍返回旧值（命中缓存）。
//  2. 调用 InvalidateWorkerCache 后，再次读取重新查询 DB，返回最新值。
//  3. 返回值是缓存对象的浅拷贝，调用方修改返回值不会污染共享缓存（并发安全）。
func TestWorkerByID_CacheAndInvalidate(t *testing.T) {
	dir, err := os.MkdirTemp("", "mowen-worker-cache")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	defer os.RemoveAll(dir)

	factory, err := dao.NewFactory(filepath.Join(dir, "w.db"))
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer factory.Close()

	const wid = "w-cache-1"
	oldConfig := `{"loopThreshold":50}`
	newConfig := `{"loopThreshold":99}`
	w, err := factory.Workers.Create(&daosvc.Worker{
		ID:         wid,
		Name:       "缓存测试员工",
		Config:     oldConfig,
		WorkingDir: dir,
	})
	if err != nil || w == nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}

	h := &WorkerHandler{workers: factory.Workers}

	// 1) 首次读取命中 DB 并写缓存
	first := h.WorkerByID(wid)
	if first == nil {
		t.Fatal("WorkerByID 首次读取返回 nil")
	}
	if first.Config != oldConfig {
		t.Fatalf("首次读取配置应为 %s，实际 %s", oldConfig, first.Config)
	}

	// 2) 直接改 DB 配置（模拟其它路径更新），未失效前缓存应仍返回旧值
	if _, err := factory.Workers.Update(&daosvc.Worker{
		ID:         wid,
		Name:       "缓存测试员工",
		Config:     newConfig,
		WorkingDir: dir,
	}); err != nil {
		t.Fatalf("更新 worker 失败: %v", err)
	}
	cached := h.WorkerByID(wid)
	if cached == nil {
		t.Fatal("WorkerByID 缓存读取返回 nil")
	}
	if cached.Config != oldConfig {
		t.Fatalf("失效前应命中缓存返回旧配置 %s，实际 %s", oldConfig, cached.Config)
	}

	// 3) 失效后重新读取 DB 应返回最新值
	h.InvalidateWorkerCache(wid)
	refreshed := h.WorkerByID(wid)
	if refreshed == nil {
		t.Fatal("WorkerByID 失效后读取返回 nil")
	}
	if refreshed.Config != newConfig {
		t.Fatalf("失效后应返回新配置 %s，实际 %s", newConfig, refreshed.Config)
	}

	// 4) 返回值是浅拷贝：修改返回值不污染后续读取
	refreshed.Name = "被篡改的名字"
	again := h.WorkerByID(wid)
	if again.Name != "缓存测试员工" {
		t.Fatalf("返回副本被污染：期望原始名，实际 %s", again.Name)
	}

	// 5) 不存在的 worker 返回 nil（不 panic）
	if h.WorkerByID("no-such-worker") != nil {
		t.Fatal("不存在的 worker 应返回 nil")
	}
}
