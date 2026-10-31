package impl

// 这一组用例钉的是 Close 里那句等待的**上限**：子进程不给 EOF 时，「退出进程」这件事不能交到它手里。
//
// 缺陷本体：Kill 只杀直接子进程，而 npx / uvx 这类包装器自己起的孙子进程继承了 stdout 的写端，
// 那根管道永不 EOF，读取协程永不回工 —— 旧接线 `<-t.readerDone` 没有上限，于是整条收尾链
// （McpRegistry.Stop → app 的 cleanup）一起卡住。那时托盘和窗口都已经收掉了：屏幕上什么都没有，
// 进程却死活不退出，还握着数据根的锁和监听端口，此后每一次双击都被判成「已有实例在跑」。
// 本机前提由一次性探针量出来（scratch/mcpclose/probe.go：杀掉 cmd.exe 之后 12 秒读不到 EOF）。
//
// 时间断言一律写成「在 D 内必须答回来」，绝不写「至少花了 D」——后者在一台忙起来的机器上会自己变红。

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
)

// withCloseWait 临时调小上限，返回时恢复（与 chat 的 shutdownWaitBudget 同一个手法）。
func withCloseWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := stdioCloseWait
	stdioCloseWait = d
	t.Cleanup(func() { stdioCloseWait = old })
}

// logMirror 给本格开一份自己的运行日志镜像，并在本格收尾时**先排空再放句柄**。
//
// 两件事都得做，只做其一都会给出假结果：
//   - 排空：日志走带缓冲的 channel、由常驻 writer 落盘。不冲的话上一格那句 WARN 可能直到
//     下一格已经把镜像打开之后才被 writer 写出，于是落进**邻居**的文件里，把
//     「正常退出的子进程不许说那句超时话」那一格判红（本机真漏过一次）；
//   - 放句柄：#86 那条判据在这里同样成立 —— 句柄还握着，TempDir 就删不动。
//
// 每格都跑这一个周期，格与格之间的 channel 就是空的，读到的镜像只可能是本格的日志。
func logMirror(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		common.FlushLog()
		common.CloseLog()
	})
	common.SetLogDir(dir)
	return dir
}

// stallStated 报告镜像里有没有那句「子进程没让 stdout 收尾」。
func stallStated(t *testing.T, dir string) bool {
	t.Helper()
	common.FlushLog()
	b, err := os.ReadFile(filepath.Join(dir, "log", "server.log"))
	if err != nil {
		t.Fatalf("读不到日志镜像：%v", err)
	}
	return strings.Contains(strings.ReplaceAll(string(b), "\r\n", "\n"), "没让 stdout 收尾")
}

// stalledTransport 造一台「有读取协程、但那协程永远不会收工」的传输：readerDone 一直开着、cmd 为空。
// 这是 pump 卡在 ReadString 上的等价物。
//
// 为什么不拿真孙子进程进套件：那条路要么每次都留一个进程在机上，要么**静悄悄地不走超时那一支**。
// 本机量过：`cmd /c ping -n 6 127.0.0.1` 一 Open 就 Close，Kill 落在 ping 还没来得及被 cmd 派生出来
// 之前，管道唯一的握有者就是那个直接被杀掉的 cmd.exe —— 于是立刻 EOF、10ms 返回、什么都不说，
// 用例照样全绿而它压根没测到超时分支（假绿）。前提本身由一次性探针量并记在下面那段注释里
// （scratch/mcpclose/probe.go：杀掉 cmd.exe 之后 12 秒读不到 EOF），不进套件。
func stalledTransport(id string) *StdioTransport {
	tr := NewStdioTransport(model.NewBuilder(id).Build())
	tr.readerDone = make(chan struct{})
	return tr
}

// echoSpec 是「打一行就自己退出」的那条命令行，两个平台各给一份。
func echoSpec() (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/c", "echo", "hi"}
	}
	return "echo", []string{"hi"}
}

// TestStalledChildDoesNotBlockProcessExit 正身：读取协程永不回工时，Close 必须在上限内答回来，
// 并且要把为什么答回来**说出口**。
//
// 三条附带判据把「假收尾」也堵住：① Close 该做的正事（记成已关）仍然做了；
// ② readerDone 必须由协程自己关 —— Close 顺手把它 close 掉等于把同一句等待挪到别处，
// 表面看「返回了」，实际是把还没收尾的协程丢在一条已被人宣布关闭的通道上；
// ③ 超时那一支不许沉默（见 stallStated）。
func TestStalledChildDoesNotBlockProcessExit(t *testing.T) {
	dir := logMirror(t)
	tr := stalledTransport("stalled")
	withCloseWait(t, 20*time.Millisecond)

	mustAnswerWithin(t, 2*time.Second, "StdioTransport.Close()", tr.Close)

	tr.stateMu.Lock()
	closed := tr.closed
	tr.stateMu.Unlock()
	if !closed {
		t.Error("Close 没把自己记成已关：第二次进来还会再等一轮上限")
	}
	select {
	case <-tr.readerDone:
		t.Error("Close 把没收尾的读取协程假装成收尾了（自己 close readerDone 就等于没修这一条）")
	default:
	}
	if !stallStated(t, dir) {
		t.Error("卡住了却什么都不说：用户只看到「等了很久还是没关」，而那一行是唯一能指向子进程的证据")
	}
}

// TestProductionBudgetIsExitSized 生产的默认上限本身要在「退出进程」这个量级里。
//
// 前面每一格都把上限临时调小了，那是为了让用例跑得快 —— 代价是**默认值没人判**：
// 台账的 MC4 把 stdioCloseWait 改成五分钟，两层全绿，因为用例根本不吃那个值。
// 而用户等的是那个值：收尾链上任何一处用默认上限，双击到进程真退出之间就多等五分钟，
// 屏幕上是「点了没反应」，不是「在收尾」。这一格不调小，用量级判：五秒内必须答回来。
//
// 判据写成「必须在 D 内答回来」，不写「至少花了 D」：前者只在上限被写大时变红，
// 后者在一台忙起来的机器上会自己变红。
//
// D 取 20s 而不是贴着 2s：这一格量的是**默认值的名头**，不该顺手把调度时序也当判据。
// 本机整仓并发跑时见过 Close 用满 2s 之后还要 ~3.7s 才被答回来（5s 的闸门就是那样变红的），
// 20s 留了 ~10 倍余量，而「上限被写成分钟级」那一路照样在 20s 判红（台账的 MC4）。
func TestProductionBudgetIsExitSized(t *testing.T) {
	dir := logMirror(t)
	tr := stalledTransport("default-budget")
	mustAnswerWithin(t, 20*time.Second, "Close()（按生产默认上限等）", tr.Close)
	if !stallStated(t, dir) {
		t.Error("按默认上限走到超时分支却什么都不说")
	}
}

// TestQuickChildDoesNotDrawTheStallNotice 反方向的格子：子进程正常退出时**不许**说那句超时话。
//
// 判据取镜像文件里那一行在不在，不吃时序、不比时长。
//
// 「上限被写成 1ns」这一族变异它只能**碰运气**抓（台账的 MC2 量出来的）：两条 case 都就绪时
// Go 的 select 是随机挑一条，于是同一份代码一会儿红一会儿绿 —— 那种判据不能当唯一出口。
// 真正的判据是 `TestFenceCloseWaitIsTheDeclaredBudget`：上限必须写成 `time.After(stdioCloseWait)`，
// 换成任何别的表达式（1ns、写死的两秒）当场判红，且不吃调度。
func TestQuickChildDoesNotDrawTheStallNotice(t *testing.T) {
	dir := logMirror(t)

	name, args := echoSpec()
	tr := NewStdioTransport(model.NewBuilder("quick").Command(name).Args(args).Build())
	if err := tr.Open(); err != nil {
		t.Fatalf("子进程没起来（%s %v）：%v", name, args, err)
	}
	tr.Close() // 用生产上限：这一格要的是「正常关闭走的是 readerDone 那一支」

	if stallStated(t, dir) {
		t.Errorf("正常退出的子进程被判成卡住（上限被写小了的形状）")
	}
}
