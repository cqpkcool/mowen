package browserexec

// #91：WaitDelay 这一族的**行为**判据（接线围栏在 internal/common/subproc_drain_fence_test.go，
// 那里按整类扫，不在这一份文件里各钉各的）。
//
// 靶子（本机实测过）：exec.CommandContext 到点只 Kill **直接子进程**，而这里的直接子进程是个
// 启动器（venv python harness / browser-use / uvx），它拉起来的东西继承了同一根 stdout 写端。
// 那些东西还活着时 cmd.Wait() 收不到 EOF ⇒ 「超时」「已取消」那两句人话永远说不出口，
// 调用方（工具线程、调度槽、产出窗口）一直吊在那里。
//
// 行为层刻意拿**真子进程**验，而不是把等待段做成可注入的字段：这一族要证的正是
// 「OS 描述符什么时候才算真的关掉」，那件事在假句柄上验不出来。子进程就是本测试二进制自己，
// 不依赖 Chrome、不依赖 rg，跨平台。

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// waitDelayHelperEnv 把同一个测试函数分成「holder / sleeper」两个角色：
// 子进程必须由被测的 Exec 拉起（它才是靶子），故角色走环境变量而不是拆成两个函数名。
const waitDelayHelperEnv = "MOWEN_WAITDELAY_HELPER"

// holdStdoutFor 是孙子握着管道写端多久。刻意**长于**任何用例的等待上界（6 秒那道闸门）：
// 缺 WaitDelay 的那个形状必须表现为「慢得离谱」，而不是碰巧在期限内自己收尾。
// 也刻意只有八秒：子进程是本测试二进制自己，让它自己睡过去就好，不给本机留回收不掉的残留。
const holdStdoutFor = 8 * time.Second

// TestWaitDelayHelper 不是断言，是被下面的用例当子进程拉起的夹具。
// 正常跑套件时它没有角色标记，直接跳过（不留下任何进程）。
func TestWaitDelayHelper(t *testing.T) {
	switch os.Getenv(waitDelayHelperEnv) {
	case "":
		t.Skip("只在 WaitDelay 用例里作为子进程运行")
	case "sleeper":
		// stdout 继承自 holder，也就是父用例那根管道；睡着不说话就足够把管道钉住了。
		time.Sleep(holdStdoutFor)
		return
	}

	// holder：先留下一句可见输出（用来判「到点收工不把已收到的输出一起扔掉」），
	// 再拉一个继承本进程 stdout 的孙子，然后**自己退掉** —— 从这一刻起管道的写端归那个孙子。
	fmt.Fprintln(os.Stdout, "WAITDELAY-TOKEN")
	grand := exec.Command(os.Args[0], "-test.run=TestWaitDelayHelper", "-test.timeout=120s", "-test.count=1")
	grand.Env = append(os.Environ(), waitDelayHelperEnv+"=sleeper")
	// 显式写 os.Stdout 而不是留 nil：留 nil 时 Go 走 os.DefaultStdout 那条兜底，
	// 本机（Windows）实测那样**不**把那根管道交给孙子，管道在 holder 退出时就关了，靶子随之消失。
	grand.Stdout = os.Stdout
	if err := grand.Start(); err != nil {
		t.Fatalf("拉起占管道的孙子失败：%v", err)
	}
	// 刻意不 Wait：本进程一退，管道就只剩那个孙子在握 —— 那正是 #91 的形状。
}

// withDrainWait 临时调小上限，并在用例结束后原样放回（跨用例不串味）。
func withDrainWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := procDrainWait
	procDrainWait = d
	t.Cleanup(func() { procDrainWait = old })
}

func helperArgs() []string {
	return []string{os.Args[0], "-test.run=TestWaitDelayHelper", "-test.timeout=120s", "-test.count=1"}
}

func helperEnv() map[string]string {
	return map[string]string{waitDelayHelperEnv: "holder"}
}

// TestExecReportsTimeoutWhenGrandchildHoldsStdout 是被修的那个形状：
// 直接子进程早早退出、管道却仍被它拉起的东西握着 ⇒ 「超时」那一句必须真的说出口。
func TestExecReportsTimeoutWhenGrandchildHoldsStdout(t *testing.T) {
	withDrainWait(t, 2*time.Second)
	started := time.Now()
	_, err := Exec(helperArgs(), "print(1)", 1, nil, helperEnv(), nil)
	elapsed := time.Since(started)

	if err == nil {
		t.Fatal("没有报错：Wait 被孙子的管道钉住时，超时那句人话就说不出 —— 调用方永远吊在那里")
	}
	if !strings.Contains(err.Error(), "超时") {
		t.Fatalf("报的是别的错（%v）：上限生效了，但没有落成「超时」这句话", err)
	}
	// 2s 上限 + 子进程本身的一两百毫秒。旧形状要等那八秒睡满才放手，在这一格判红。
	if elapsed > 6*time.Second {
		t.Fatalf("等了 %s 才返回：WaitDelay 没生效（期望两秒量级）", elapsed)
	}
}

// TestExecKeepsOutputWhenChildExitsEarly 是另一半：上限不许把已经收到的输出一起扔掉，
// 也不许把「进程其实干净退出」说成运行时异常（谎报异常 = 调用方整轮重跑，而重跑最贵）。
func TestExecKeepsOutputWhenChildExitsEarly(t *testing.T) {
	withDrainWait(t, 300*time.Millisecond)
	started := time.Now()
	res, err := Exec(helperArgs(), "print(1)", 60, nil, helperEnv(), nil)
	elapsed := time.Since(started)

	if err != nil {
		t.Fatalf("子进程已干净退出，却报成异常：%v", err)
	}
	if !strings.Contains(res.Output, "WAITDELAY-TOKEN") {
		t.Fatalf("已收集的输出被丢掉了：%q", res.Output)
	}
	if !strings.Contains(res.Stderr, "可能少了最后一截") {
		t.Errorf("输出可能被截断却没有说一句：调用方会把「少了最后一截」当成完整结果用（stderr=%q）", res.Stderr)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("快速退出的子进程被上限拖到 %s：上限只该兜住卡住的那一类", elapsed)
	}
}
