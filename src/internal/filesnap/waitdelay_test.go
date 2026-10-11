package filesnap

// #91 在 git 这一族的行为判据（整类接线围栏在 internal/common/subproc_drain_fence_test.go）。
//
// 靶子与 browserexec 同一条：exec.CommandContext 到点只 Kill **直接子进程**。这里的直接子进程
// 是 git，而 git 会拉起一堆不跟着走的东西（credential helper、fsmonitor、gpg-agent）——
// 它们继承了同一根 stdout 写端。那些东西还活着时 cmd.Wait() 收不到 EOF，于是
// 「超时」那句人话永远说不出口，而握着这一轮的正是 worker 的调度槽与产出窗口。
//
// 与 browserexec 那一族**故意不同**的口径：那里到点后把 err 抹成 nil、把输出留下（谎报异常
// 会让调用方整轮重跑，重跑最贵）；这里 stdout 是要被当成机器可读清单解析的
// （ls-tree 少一行 = 「那个路径不在基准树里」= 把用户本来就有的文件删掉），
// 所以到点必须继续报**失败**。两个方向各按各的后果挑，不是抄来抄去。
//
// 子进程就是本测试二进制自己：不依赖 git、不依赖 Chrome，跨平台。
//
// 这两格只覆盖 exec 那条「exec 自己拷管道」的路径。cat-file --batch 走的是 StdoutPipe，
// 那条**读侧**的静默上限另有一族（batchread.go + batchread_test.go + batchread_fence_test.go，
// 登记号 #93）：WaitDelay 够不到「读到 EOF 之前」那一段，所以两处是两个靶子，别互相顶账。

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// waitDelayHelperEnv 把同一个测试函数分成「holder / sleeper」两个角色：
// 占管道的孙子必须由被测那条 spawn 拉起（它才是靶子），故角色走环境变量。
const waitDelayHelperEnv = "MOWEN_WAITDELAY_HELPER"

// holdStdoutFor 是孙子握着管道写端多久。刻意**长于**任何用例里的等待闸门（6 秒那道）：
// 缺 WaitDelay 的形状必须表现为「慢得离谱」，而不是碰巧在期限内自己收尾。
// 也刻意只有八秒：那是本测试二进制自己在睡，不用给本机留回收不掉的残留。
const holdStdoutFor = 8 * time.Second

// TestWaitDelayHelper 不是断言，是被下面的用例当子进程拉起的夹具。
// 正常跑套件时没有角色标记，直接跳过（不留下任何进程）。
func TestWaitDelayHelper(t *testing.T) {
	switch os.Getenv(waitDelayHelperEnv) {
	case "":
		t.Skip("只在 WaitDelay 用例里作为子进程运行")
	case "sleeper":
		time.Sleep(holdStdoutFor)
		return
	}

	// holder：先留下一句可见输出（用来判「到点收工不许把已收到的输出一起扔掉」），
	// 再拉一个继承本进程 stdout 的孙子，然后**自己退掉** —— 从这一刻起管道归那个孙子。
	fmt.Fprintln(os.Stdout, "WAITDELAY-TOKEN")
	grand := exec.Command(os.Args[0], "-test.run=TestWaitDelayHelper", "-test.timeout=120s", "-test.count=1")
	grand.Env = append(os.Environ(), waitDelayHelperEnv+"=sleeper")
	// 显式写 os.Stdout 而不是留 nil：留 nil 时 Go 走 os.DefaultStdout 兜底，
	// 本机（Windows）实测那样**不**把管道交给孙子，靶子随之消失。
	grand.Stdout = os.Stdout
	if err := grand.Start(); err != nil {
		t.Fatalf("拉起占管道的孙子失败：%v", err)
	}
	// 刻意不 Wait：本进程一退，管道就只剩那个孙子在握 —— 那正是 #91 的形状。
}

// 下面两个用例不碰 git：s.gitBin 直接指向本测试二进制，exec 那条 spawn 路径照走，
// 靶子（管道什么时候才算真的关）与用不用 git 无关，装了 git 的机器与没装的判的是同一件事。
func newSelfExec() *Snapshooter {
	s := &Snapshooter{}
	s.gitBin = os.Args[0]
	return s
}

// scratchDir 是子进程的工作目录。刻意不用 t.TempDir：那个孙子把 cwd 也继承了过去，
// Windows 上「活进程握着的目录」删不掉，用例本身全绿却栽在收尾的自动清理上。
func scratchDir() string { return os.TempDir() }

// helperArgs 是**参数**清单（不含程序名）：exec 那一条把 s.gitBin 当程序，argv[0] 再放一份
// 二进制路径会被子进程当成多余的位置参数，-test.run 就不再限制用例 —— 子进程会把整包跑一遍。
func helperArgs() []string {
	return []string{"-test.run=TestWaitDelayHelper", "-test.timeout=120s", "-test.count=1"}
}

// withDrainWait 临时调小上限，用例结束后原样放回（跨用例不串味）。
func withDrainWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := gitDrainWait
	gitDrainWait = d
	t.Cleanup(func() { gitDrainWait = old })
}

// TestExecReportsTimeoutWhenGrandchildHoldsStdout 是被修的那个形状：
// 直接子进程早退、管道仍被它拉起的东西握着 ⇒ 「超时」那一句必须真的说出口。
func TestExecReportsTimeoutWhenGrandchildHoldsStdout(t *testing.T) {
	withDrainWait(t, 2*time.Second)
	t.Setenv(waitDelayHelperEnv, "holder")
	started := time.Now()
	stdout, err := newSelfExec().exec(1, scratchDir(), scratchDir(), helperArgs())
	elapsed := time.Since(started)

	if err == nil {
		t.Fatal("没有报错：Wait 被孙子的管道钉住时，超时那句人话就说不出 —— 调用方永远吊在那里")
	}
	if !strings.Contains(err.Error(), "超时") {
		t.Fatalf("报的是别的错（%v）：上限生效了，但没有落成「超时」这句话", err)
	}
	if !strings.Contains(stdout, "WAITDELAY-TOKEN") {
		t.Errorf("已经收到的 stdout 被扔掉（%q）：调用方拿它做「这一轮什么都没改」的判断", stdout)
	}
	// 1s 超时 + 2s 上限，留足子进程自身启动的一两百毫秒。旧形状要等那八秒睡满才放手。
	if elapsed > 6*time.Second {
		t.Fatalf("等了 %s 才返回：WaitDelay 没生效（期望三秒量级）", elapsed)
	}
}

// TestExecKeepsFailureWhenPipeLingersAfterChildExit 是另一半：git 已经干净退出、只是管道没关，
// 到点后必须**报失败**并把「少了最后一截」说出来 —— 这里把 err 抹成 nil 的话，
// 一份被截断的 ls-tree 会被当成完整清单用。
func TestExecKeepsFailureWhenPipeLingersAfterChildExit(t *testing.T) {
	withDrainWait(t, 300*time.Millisecond)
	t.Setenv(waitDelayHelperEnv, "holder")
	started := time.Now()
	stdout, err := newSelfExec().exec(60, scratchDir(), scratchDir(), helperArgs())
	elapsed := time.Since(started)

	if err == nil {
		t.Fatal("把「管道没关干净」报成成功：调用方会把截断的 stdout 当完整清单，回退会删掉用户本来就有的文件")
	}
	if !strings.Contains(err.Error(), "管道到点没关干净") {
		t.Fatalf("报的是别的错（%v）：上限生效了，但没落成能指向子进程的那句人话", err)
	}
	if !strings.Contains(stdout, "WAITDELAY-TOKEN") {
		t.Errorf("已经收到的 stdout 被扔掉（%q）：排障时看不到「收到过什么」", stdout)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("等了 %s：上限没兜住，快速退出的那一类被拖成长等待", elapsed)
	}
}
