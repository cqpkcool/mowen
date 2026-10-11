package web

// 路由表 dump：给「前后端路由交叉审计」提供**运行期真实**路由表。
//
// 为什么需要：本项目前端是 go:embed 进二进制的单文件 SPA，前端调了而后端没注册的接口
// 没有任何编译期/启动期信号，只会在点击时静默 404（曾因此漏掉 reviewers/:rid/toggle）。
// 静态解析 Go 源码里的 r.Get/Post(...) 不可靠（for _, p := range PREFIXES 这类写法会漏前缀），
// 所以改为把装配好的路由表原样 dump 出来。
//
// 默认跳过（常规 go test 不应产生文件副作用）；需要时：
//   DUMP_ROUTES=1 go test ./internal/web/ -run TestDumpRoutes -v
//
// 交叉审计（前端分片 / e2e ↔ 路由表）现在由两处承担：本包的 TestRouteTableSync（表 ↔ 真实装配）
// 与 docs/project-function-map.md 的 §2「调用方」列（围栏 function_map_fence_test.go F-1）。
// 原先挂在 build_tmp/ 下的两个 node 审计脚本已随该目录一起删除，别再往那儿找。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/web/handler"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

func TestDumpRoutes(t *testing.T) {
	if os.Getenv("DUMP_ROUTES") == "" {
		t.Skip("设置 DUMP_ROUTES=1 才会导出路由表（避免常规测试产生文件副作用）")
	}

	router := services.NewRouter()

	// 与 factory.Create 等价的装配，但全部传 nil：Register 只绑定闭包、不触碰依赖，
	// 因此得到的路由表与生产完全一致。
	wh := handler.NewWorkerHandler(&chat.SessionOutputBus{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	wh.Register(router)
	handler.NewConfigHandler(nil, nil).Register(router)
	handler.NewBasicInfoHandler(nil).Register(router)
	handler.NewFsHandler(nil).Register(router)
	handler.NewUploadHandler(nil).Register(router)
	handler.NewRolePresetHandler(nil, wh, nil).Register(router)
	handler.NewReviewHandler(nil, wh, nil, nil, nil, nil).Register(router)

	// 可选扩展（mcp / skills / tools / debug）：生产里由 cmd/server 装配后传入，
	// 这里传 nil 只为把路由模式也纳进审计。
	handler.NewMcpHandler(nil, nil, nil).Register(router)
	handler.NewSkillHandler(nil, nil, nil).Register(router)
	handler.NewDebugHandler(nil).Register(router)
	// 调试代理（评审跑次「▶ 测试本次请求」弹窗用）。
	handler.NewTestRequestHandler().Register(router)
	// agent loop 画布：生产里条件注册（需 engine 非空），这里全 nil 装配纳入审计，与 RouteTable 对齐。
	handler.NewAgentLoopHandler(nil, wh, nil, nil, nil, nil, nil, nil).Register(router)
	router.Get("/api/tools", func(c *services.Ctx) error { return nil })
	router.Post("/api/tools/execute", func(c *services.Ctx) error { return nil })

	router.Get("/api/health", func(c *services.Ctx) error { return nil })

	routes := router.Routes()
	out, err := json.MarshalIndent(routes, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// build_tmp/ 不在版本控制里（且已不存在）：不建目录就直接写，会让这条诊断通道每次都以
	// "文件写不出去" 的形式失败 —— 而它是 DUMP_ROUTES 唯一的用途。
	path := "../../../build_tmp/routes_dump.json"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir dump 目录: %v", err)
	}
	if err := os.WriteFile(path, out, 0644); err != nil {
		t.Fatalf("write dump: %v", err)
	}
	t.Logf("已导出 %d 条路由 → build_tmp/routes_dump.json", len(routes))
}
