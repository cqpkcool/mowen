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
