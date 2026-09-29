package app

import (
	"bufio"
	"os"
	"os/signal"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/tray"
)

// 启动失败时，双击起来的那张黑色控制台窗口原本只活几十毫秒。
//
// 实测来的：把一个写不进磁盘的数据根交给它（`--rootDir=C:\Program Files\...`），从新控制台
// 拉起，进程从 CreateProcess 到退出码 1 用掉 **77ms**，中间一字不差地打了三行有用的日志
// （哪一条路失败、失败的路径、操作系统给的原因）。资源管理器双击就是这个形状：黑窗闪一下、
// 什么都没留下，用户手里剩下的是「双击没反应，再双击还是没反应」。
//
// 这条与 #48（窗口开不出来时要有看得见的解释）是同一族的两半：那一条管「窗口立起来了但
// 页面不对」，这一条管「连窗口那一步都没走到」。走不通的方向也记一下：给它弹一个错误对话框
// 违反「不要弹额外窗体」那条裁定，而且弹出来的东西在启动失败时同样可能起不来。

// consolePauseEnv 是这一族对 OS 的五个入口，默认全指向真系统。
//
// 为什么判据、动作、连递话那句都要挂在表上：这段代码只在「双击 + 启动失败」那一格里跑，
// 而包测试既没有控制台也不能等一次按键。默认实现里任意一格填错都不报错
// （`waitForEnter: func() error { return nil }` 一声不响），所以只能静态钉 ——
// 见 TestFailStartupPinsHoldOnEveryStartupFailure 里那五条默认口。
type consolePauseEnv struct {
	consoleOurs    func() bool
	stdinIsConsole func() bool
	waitForEnter   func() error
	sleep          func(time.Duration)
	// log 是递那句话的唯一出口（真的那句是 common 的异步日志）。留在表上而不是让
	// holdFailedConsole 直接调 log.Info：变异体里把这一句删掉时，测试要看得见少了一行话，
	// 而不是只看见「等了一次回车」——后者在真机上才是缺陷，在测试里两个版本都算过。
	log func(string)
}

func defaultConsolePauseEnv() consolePauseEnv {
	return consolePauseEnv{
		consoleOurs:    tray.ConsoleIsOwn,
		stdinIsConsole: stdinIsConsole,
		waitForEnter:   waitForEnter,
		sleep:          time.Sleep,
		log:            serverInfoLine,
	}
}

// holdWithoutKeyboard 是「键盘读不进来」时留给用户读字的时间。
//
// 这一路不是设想出来的：真机 A 组（scratch/wailsdep/drive52.py）把 stdin 换成一个
// 「是字符设备、一读就错」的句柄，`ReadString` 当场报 "The handle is invalid."，
// 于是等回车那层直接失效 —— 什么都不补的话，用户看到的仍然是「黑窗闪一下就没」，
// 也就是这条改动要修的缺陷原样复发。15 秒按「一眼读得完三行字」给，不按
// 「等人走过来坐下」给；后者由真键盘那一路负责。
const holdWithoutKeyboard = 15 * time.Second

// serverInfoLine 递那一句的默认出口。写成具名函数而不是一个字面闭包，与同族那五句同一个
// 理由：默认口里出现 `log: func(string) {}` 时，「指向真实现」那条静态围栏认不出来，
// 而表现是黑窗留住了、用户却读不到为什么。
func serverInfoLine(s string) { common.LogOf("Server").Info("[desktop] " + s) }

// shouldHoldConsole 定「这一次失败要不要把黑窗留住」。四个条件缺一个都不留：
//
//   - wantsFace：只有来要一个界面的人才会「双击没反应」（判据只住在 faceWanted 那一处）。
//     这里原先写的是 windowOn，而 2026-09-28 把裸启动的默认改成「起托盘、不开窗」之后，
//     出厂形状下双击的那一个人 windowOn 恒为假 —— 整族保险一次都没触发过，而他看到的仍然
//     是黑窗闪一下就没（真机读数与两条正对照见 scratch/wailsdep/drive82.py）。
//     无头的服务与登录项本来就该只留日志，给它留一张没人看的窗口 = 开机桌面上多一个必须
//     手动关掉的东西。
//   - bare：命令行上什么都没带才是双击（或与之等价的「就是要这个应用本身」）。带了参数却
//     失败的人是自己敲的，那几行日志本来就停在他自己的屏幕上，再留住一次就是替他做一个决定。
//   - consoleOurs：名单里还有别人 = 那是用户自己的终端窗口，我们只是里面的一条命令，
//     把提示打进别人的终端然后卡住它，等于当着开发者的面把他的 shell 冻住。
//   - stdinIsConsole：句柄被重定向（管道、NUL、文件）时没有人能按键，等到了 EOF 也只是
//     立刻往下走；脚本与 e2e 正是这个形状，所以这一条把它们整族隔开。
//
// 判据里没有「控制台是不是我们自己的」当窗口默认值那一类角色 —— resolveWindowFlag 拒绝过
// 它（登录项那一次同样是自己一张控制台），这里用它问的是完全不同的问题：不是「该不该开窗」，
// 而是「留下的这行字有没有人看得见」。
func shouldHoldConsole(wantsFace, bare, consoleOurs, stdinConsole bool) bool {
	return wantsFace && bare && consoleOurs && stdinConsole
}

// failStartup 是三条启动失败路径共用的收尾：说清原因 → 该留住黑窗就留住 → 交出退出码 1。
//
// 收成一句而不是在三处各写两行的理由与同族那条一样：三条各写一遍的话，以后加第四条
// 「启动失败」的人会只抄打日志那一句，而漏掉的那半**只在双击时看得见** —— 也就是最不该
// 出错的场合。
func (s *serverApp) failStartup(err error, wantsFace, bare bool) int {
	common.LogOf("Server").Errorf("启动失败: %v", err)
	holdFailedConsole(defaultConsolePauseEnv(), wantsFace, bare)
	return 1
}

// holdFailedConsole 在启动失败路径上把那句话补给用户，然后等一次回车。
//
// 只加一句话、不改退出码：调用方照旧交出 1，所以脚本与登录项看到的进程行为一字未变
// （把它们隔开的是 stdinIsConsole 那一条，不是另一套开关）。
func holdFailedConsole(e consolePauseEnv, wantsFace, bare bool) {
	if !shouldHoldConsole(wantsFace, bare, e.consoleOurs(), e.stdinIsConsole()) {
		return
	}
	e.log("上面几行是没开起来的原因。按回车关掉这个窗口。")
	if err := e.waitForEnter(); err != nil {
		// 读不进来不是第二次失败，只是那一下没等到：退出码仍是调用方交出的那一个。
		// 但这一句必须补上，否则上一句「按回车」成了空承诺 —— 用户按什么都不会有反应。
		e.log("这个窗口接不到键盘，那它自己留 15 秒（不影响退出码）：" + err.Error())
		e.sleep(holdWithoutKeyboard)
	}
}

func stdinIsConsole() bool {
	st, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// waitForEnter 读一行键盘输入；Ctrl+C 与关闭窗口的信号同样算「看见了」。
//
// 读协程不取消：等不到回车时这个函数由信号那一路返回，调用方紧接着就 return 1，
// 进程随之结束 —— 给一个只活到退出前几毫秒的读循环加撤销机制，只是多一条会分叉的路径。
func waitForEnter() error {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	defer signal.Stop(stop)

	seen := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(os.Stdin)
		_, err := reader.ReadString('\n')
		seen <- err
	}()

	select {
	case err := <-seen:
		return err
	case <-stop:
		return nil
	}
}
