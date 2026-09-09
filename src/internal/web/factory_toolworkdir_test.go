package web

// /api/tools/execute 工作目录解析单测：
// 能力自检入口移入 worker 弹窗「工具」页签后，工具测试须以「该 worker 的工作目录」执行
// （与 agent 运行时同源解析），workerId 缺失 / DAO 未装配 / worker 不存在时退回全局工作区。

import (
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// fakeToolCfg 只覆写 Workspace()，其余方法不应被 resolveToolExecuteWorkdir 触碰。
type fakeToolCfg struct {
	config.ConfigService
	ws string
}

func (f *fakeToolCfg) Workspace() string { return f.ws }

// fakeToolWorkers 只覆写 FindByID；db 为 nil 时视为 DAO 未装配场景由调用方传 nil。
type fakeToolWorkers struct {
	daosvc.IWorkersDao
	w *daosvc.Worker
}

func (f *fakeToolWorkers) FindByID(id string) (*daosvc.Worker, error) {
	if f.w != nil && f.w.ID == id {
		return f.w, nil
	}
	return nil, nil
}

func TestResolveToolExecuteWorkdir(t *testing.T) {
	ws := t.TempDir()
	cfg := &fakeToolCfg{ws: ws}

	custom := filepath.Join(t.TempDir(), "worker-home")
	workers := &fakeToolWorkers{w: &daosvc.Worker{ID: "w1", Name: "数据分析助手", WorkingDir: custom}}

	// 1) 带 workerId 且 worker 存在 → 使用该 worker 的工作目录
	if got := resolveToolExecuteWorkdir(cfg, workers, "w1"); got != filepath.Clean(custom) {
		t.Fatalf("worker 有自定义工作目录时应使用它，got=%s want=%s", got, filepath.Clean(custom))
	}

	// 2) worker 未配置 workingDir → 按 worker 名分配默认目录 ./.mowen/workspace/<拼音大写>
	defWorkers := &fakeToolWorkers{w: &daosvc.Worker{ID: "w2", Name: "ShuJu"}}
	got2 := resolveToolExecuteWorkdir(cfg, defWorkers, "w2")
	wantSuffix := filepath.Join(".mowen", "workspace", "SHUJU")
	if filepath.Base(got2) != "SHUJU" || !filepath.IsAbs(got2) {
		t.Fatalf("缺省工作目录应解析为 .mowen/workspace/<拼音大写> 绝对路径，got=%s (期望后缀 %s)", got2, wantSuffix)
	}

	// 3) workerId 为空 → 全局工作区
	if got := resolveToolExecuteWorkdir(cfg, workers, ""); got != filepath.Clean(ws) {
		t.Fatalf("workerId 为空应退回全局工作区，got=%s", got)
	}
	// 4) workerId 查不到 → 全局工作区
	if got := resolveToolExecuteWorkdir(cfg, workers, "nope"); got != filepath.Clean(ws) {
		t.Fatalf("worker 不存在应退回全局工作区，got=%s", got)
	}
	// 5) workers DAO 未装配（nil，兼容测试装配）→ 全局工作区
	if got := resolveToolExecuteWorkdir(cfg, nil, "w1"); got != filepath.Clean(ws) {
		t.Fatalf("DAO 未装配应退回全局工作区，got=%s", got)
	}
}
