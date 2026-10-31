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
	// 钉的是**那一整条语句**而不是方法名：本文件现在还有第二处「kbSvc.Close()」出现在解释
	// 退出语义的注释里，只判方法名会把第一条判据（「在 cleanup 之前」）读到一个注释行上。
	at := strings.Index(src, "_ = kbSvc.Close()")
	if at < 0 {
		t.Fatal("kbSvc.Close() 缺失：知识域的向量库连接池没人收，退出只能靠进程被杀")
	}
	if db := strings.Index(src, "_ = factory.Close()"); db < 0 || at > db {
		t.Fatal("kbSvc.Close() 排在 factory.Close() 之后：库句柄先归还，知识域收尾就没有确定的运行环境")
	}
	if !strings.Contains(src[:at], "cleanup := func()") {
		t.Fatal("kbSvc.Close() 不在 cleanup 里：那条调用点在退出路径上跑不到")
	}
}

// TestBuildAutoStartsQdrantOffTheBootPath 静态围栏：启动时那一次「检测＋按需拉起向量库」必须
// 真的被接上，而且必须接在后台。
//
// 为什么只能静态判（同上面知识域那条的理由）：kb.AutoStartLocal 与它里面那三条闸在 kb 包里
// 全都有单测，替身管理器跑得过每一条分支——**唯独量不到装配点有没有调它**。漏这一句的症状不是
// 报错，是「行为回到本批之前」：向量库不再开机自起，用户第一次点知识库节点拿到一句「连不上」，
// 而 ai.kb.autoStart 那一行在配置里明明写着 true。
//
// 四条各自有后果的判据：
//   - 必须跑在 `go func(){` 里：等就绪最长 20 秒，而 Build() 一路跑到 runServe 才 net.Listen，
//     就地调用就是「进程起来了、端口二十秒不建」——与 MCP 那条围栏测的同一形状；
//   - 调用点只许一处：多一处就是多一个会自己起进程的地方（第二处没人知道它在跑）；
//   - 必须排在 DataRoot 递进去**之后**：那一格是「本机那份程序在哪儿」的唯一出处，
//     顺序倒了 ⇒ 管理器退化成 unavailableLocal，日志会说一句与配置无关的「未装配」；
//   - 失败那一路必须有 Warnf、成功那一路必须有 Infof：吞掉 error 的话，「启动时到底试没试过」
//     在日志里没有痕迹，而这是用户排查时唯一能问的东西；只留失败那一路则变成「面板看得见、日志看不见」。
func TestBuildAutoStartsQdrantOffTheBootPath(t *testing.T) {
	raw, err := os.ReadFile("impl.go")
	if err != nil {
		t.Fatalf("读取 impl.go 失败: %v", err)
	}
	src := string(raw)
	// 一整行逐字钉：那个 `go` 与那句调用是一件事的两半，合在一支里才既拦得住「整段没接上」，
	// 也拦得住「接上了但挪回开机路径」——后者比不改更坏（启动多等二十秒且端口还没建）。
	at := strings.Index(src, "go func() { autoStartKbLocal(kbSvc) }()")
	if at < 0 {
		t.Fatal("装配缺失：启动那一次的向量库自动拉起没接在后台协程上（整条能力静默失效，配置里那行 true 白写）")
	}
	// 调用点只许有一处，且必须在 2.6) 那一段的装配成功分支里。
	if n := strings.Count(src, "autoStartKbLocal("); n != 2 {
		t.Fatalf("autoStartKbLocal 出现 %d 次，期望 2（定义一次 + 调用一次）：多一处就是多一个会自己起进程的地方", n)
	}
	if root := strings.Index(src, "kbConf.DataRoot = config.RootDir()"); root < 0 || root > at {
		t.Fatal("自动拉起排在 DataRoot 递进去之前：那份配置里还没有数据根，管理器只会答「未装配」")
	}
	if shared := strings.Index(src, "kb.SetShared(kbSvc)"); shared < 0 || shared > at {
		t.Fatal("自动拉起排在 SetShared 之前：那一刻还没有对外可用的知识服务，面板读到的状态与刚起的孩子对不上")
	}
	body := funcBody(t, src, "autoStartKbLocal")
	for _, want := range []string{
		"kb.AutoStartBudget",
		"svc.AutoStartLocal(ctx)",
		`Warnf("[kb] %s", msg)`,
		`Infof("[kb] %s", msg)`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("自动拉起那一段少了 %s：\n%s", want, body)
		}
	}
	// 到点必须有人管：没有 WithTimeout 的那一版会在退出时还卡在探测/等就绪上，
	// 而 cleanup 里 kbSvc.Close() 那 5 秒收回上限正是发给「孩子可能正在起」那种状态的。
	if !strings.Contains(body, "context.WithTimeout(context.Background(), kb.AutoStartBudget)") {
		t.Fatal("ctx 不是带 kb.AutoStartBudget 上限的：等就绪那一段没人拿住，退出时这段还挂着")
	}
}
