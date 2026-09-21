package web

// 路由表 ↔ 真实路由一致性校验：保证 web/routes.go 的 RouteTable 与「生产装配出的真实路由表」
// 永不漂移。任何「代码加了路由没同步表」或「表里多写了不存在的路由」都会让测试失败。
//
// 装配方式与 factory.Create 等价：全部依赖传 nil —— Register 只绑定闭包、不触碰依赖，
// 得到的路由集与生产完全一致。条件注册的路由（loop handler 需 engine 非空、
// team /chat 需 orchestrator 非空）用空桩注入，把它们的路由也纳入审计，使 RouteTable 与真实集对齐。

import (
	"context"
	"sort"
	"testing"

	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/orchestration"
	"github.com/mowen/mowen-go/src/internal/web/handler"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// stubOrchestrator 只用于让 TeamHandler 挂上条件路由 POST /api/ai/teams/:id/chat
// （orch 为 nil 时该路由不注册）。本测试只比对路由集，闭包永不执行。
type stubOrchestrator struct{}

func (stubOrchestrator) Run(context.Context, *orchestration.RunRequest) (*orchestration.RunResult, error) {
	return nil, nil
}

func TestRouteTableSync(t *testing.T) {
	router := services.NewRouter()

	// 与生产等价的 nil 装配（注册只绑闭包，不触依赖）。
	wh := handler.NewWorkerHandler(&chat.SessionOutputBus{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	wh.Register(router)
	handler.NewConfigHandler(nil, nil).Register(router)
	handler.NewBasicInfoHandler(nil).Register(router)
	handler.NewFsHandler(nil).Register(router)
	handler.NewUploadHandler(nil).Register(router)
	handler.NewRolePresetHandler(nil, wh).Register(router)
	handler.NewTeamHandler(nil, nil, nil, stubOrchestrator{}, nil).Register(router)
	handler.NewReviewHandler(nil, wh, nil, nil, nil, nil).Register(router)
	handler.NewMcpHandler(nil, nil, nil).Register(router)
	handler.NewSkillHandler(nil, nil, nil).Register(router)
	handler.NewDebugHandler(nil).Register(router)
	// 调试代理（评审跑次「▶ 测试本次请求」弹窗用）。
	handler.NewTestRequestHandler().Register(router)
	// loop handler 在生产里条件注册；这里全 nil 装配纳入审计。
	handler.NewAgentLoopHandler(nil, wh, nil, nil, nil, nil, nil, nil).Register(router)
	// factory 内联注册的两个系统路由。
	router.Get("/api/tools", func(c *services.Ctx) error { return nil })
	router.Get("/api/health", func(c *services.Ctx) error { return nil })

	real := router.Routes()
	realSet := make(map[string]bool, len(real))
	for _, r := range real {
		realSet[r.Method+" "+r.Pattern] = true
	}
	declSet := make(map[string]bool, len(RouteTable))
	for _, d := range RouteTable {
		declSet[d.Method+" "+d.Pattern] = true
	}

	var missing, extra []string
	for k := range declSet {
		if !realSet[k] {
			missing = append(missing, k)
		}
	}
	for k := range realSet {
		if !declSet[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)

	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("路由表与真实路由不一致（声明表 %d 条 / 真实 %d 条）:\n  声明表多出(代码未注册): %v\n  真实多出(表未登记): %v",
			len(RouteTable), len(real), missing, extra)
	}
}
