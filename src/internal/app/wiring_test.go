package app

import (
	"os"
	"strings"
	"testing"
)

// TestBuildWiresLoopStatusLockFixes 静态围栏：画布「运行中：只读」的两处修复必须真的被装配调用。
//
// 二者都是「实现了但没人调」最容易复发的形状——DAO 与引擎字段都在，行为却一点没变：
//   - ResetRunningToIdle：上次进程在 run 中途消失会留下永久 running，开机必须对账；
//   - NotifyLoopStatus：聊天主链路的 run 不经 web handler，没人替它发 agent_loops，
//     开着的画布弹窗就收不到解锁通知。
func TestBuildWiresLoopStatusLockFixes(t *testing.T) {
	raw, err := os.ReadFile("impl.go")
	if err != nil {
		t.Fatalf("读取 impl.go 失败: %v", err)
	}
	src := string(raw)
	for _, want := range []string{
		"ResetRunningToIdle()",
		"NotifyLoopStatus:",
		"common.EventAgentLoops",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("装配缺失：%s 未被调用/注入（画布只读锁的修复会静默失效）", want)
		}
	}
}

// TestBuildDoesNotWaitForMcpHandshake 静态围栏：MCP 握手不许挡在 net.Listen 之前，
// 而且挪到后台之后工具组必须补灌第二次。
//
// 两条合起来才是一条完整的判据 —— 只测「不在开机路径上等」会放过一个更糟的版本：
// `AllTools()` 是**开机一次性快照**（不是活的视图），少灌第二次就是 MCP 工具永远进不了
// 全局注册表，而 /api/mcp/status 面板照样显示「已连接、N 个工具」。那种改法比不改更坏。
func TestBuildDoesNotWaitForMcpHandshake(t *testing.T) {
	raw, err := os.ReadFile("impl.go")
	if err != nil {
		t.Fatalf("读取 impl.go 失败: %v", err)
	}
	src := string(raw)
	if strings.Contains(src, "mcp.Start(") {
		t.Fatal("Build 又用回阻塞式 mcp.Start：一台不响应的服务器能把端口挡住整整一个握手超时")
	}
	if !strings.Contains(src, "mcp.Create(config)") {
		t.Fatal("Build 没有走 mcp.Create（只装配不建连）")
	}
	// 后台协程：Start 之后必须再来一次 ReplaceGroup。
	at := strings.Index(src, "mcpReg.Start()")
	if at < 0 {
		t.Fatal("找不到后台握手协程里的 mcpReg.Start()")
	}
	// 「在后台」这件事本身也要能变红：只看 Start() 在不在，把 `go func(){` 划掉换成就地调用
	// （阻塞开机）这条围栏照样绿 —— 那正是本回合要修的原病。取 Start() 前那一段紧挨着的代码，
	// 去掉空白后必须正好是 `go func() {`（先掐尾部空白，行尾 CRLF/LF 都在这里失去发言权）。
	tail := src[:at]
	if len(tail) > 40 {
		tail = tail[len(tail)-40:]
	}
	tail = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, tail)
	if !strings.HasSuffix(tail, "gofunc(){") {
		t.Fatalf("mcpReg.Start() 不在后台协程里（紧邻代码=%q，期望 go func(){）：一台不响应的服务器会把端口挡住整个握手超时", tail)
	}
	if !strings.Contains(src[at:], `tools.ReplaceGroup("mcp"`) {
		t.Fatal("握手完成之后没把 MCP 工具灌进注册表：工具永远不可见")
	}
	if n := strings.Count(src, `tools.ReplaceGroup("mcp"`); n != 2 {
		t.Fatalf("MCP 工具组的灌入次数=%d，期望 2（开机占位一次 + 握手完成一次）", n)
	}
}

// TestBuildWiresKnowledgeDomain 静态围栏：知识域三处接线必须都在，缺一处就是一种静默。
//
// 这条链路最容易「编译照过、单测照绿、线上没装」：Service 与画布节点都不 import 实现类，
// 选型全靠 init 注册表，所以
//   - 少一行 `_ "…/kb/gemma"`（或 qdrant）：工厂只会拿到降级替身，节点报「知识库不可用」，
//     而替身的原因文案说得头头是道，看起来就像环境真没就位；
//   - 不调 kb.SetShared：节点每次执行都拿到 nil 服务，画布上那一格恒报「未装配」；
//   - 装配了却不进 cleanup：那条 HTTP 连接池要活到进程被杀。
//     「收了依赖却不递下去」在本仓有先例（见上一条 MCP 围栏测的正是同一族形状）。
func TestBuildWiresKnowledgeDomain(t *testing.T) {
	raw, err := os.ReadFile("impl.go")
	if err != nil {
		t.Fatalf("读取 impl.go 失败: %v", err)
	}
	src := string(raw)
	for _, want := range []string{
		`_ "github.com/mowen/mowen-go/src/internal/kb/gemma"`,
		`_ "github.com/mowen/mowen-go/src/internal/kb/qdrant"`,
		"kb.SetShared(",
		// 这一行是「两枚缺省」的电源：kb.Service.DefaultCorpusDir 只在 WorkspaceRoot 非空时才推得出
		// 目录。漏递它不崩、也不报装配缺失——症状只是缺省整条失效，节点改报「连工作目录都推不出来」，
		// 而 kb 包自己的单测是把 WorkspaceRoot 手工递进 Config 的，永远不会红。所以这一族只能静态判。
		"kbConf.WorkspaceRoot = config.Workspace()",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("知识域装配缺失：%s 不在 impl.go 里", want)
		}
	}
	// Close 必须排在关库之前，且在 cleanup 那一段里（写在别处等于没退出处）。
	at := strings.Index(src, "kbSvc.Close()")
	if at < 0 {
		t.Fatal("kbSvc.Close() 缺失：知识域的向量库连接池没人收，退出只能靠进程被杀")
	}
	if db := strings.Index(src, "factory.Close()"); db < 0 || at > db {
		t.Fatal("kbSvc.Close() 排在 factory.Close() 之后：库句柄先归还，知识域收尾就没有确定的运行环境")
	}
	if !strings.Contains(src[:at], "cleanup := func()") {
		t.Fatal("kbSvc.Close() 不在 cleanup 里：那条调用点在退出路径上跑不到")
	}
}
