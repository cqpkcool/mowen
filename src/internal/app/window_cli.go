package app

// 桌面窗口的接线（组合根这一侧）。
//
// 分工照 --tray 那一族：窗口该开成什么形状、菜单上那三行说什么话、点下去做什么，全在
// desktop 与 tray 两个包里以纯函数存在。本文件只做两件事 —— 把宿主进程的事实（已经起来的
// 那个监听地址、登录项的现值）喂给它们，以及把窗口的要求接回宿主（写登录项、窗口收掉自己
// 之后继续走宿主那一条唯一的收尾序列）。
//
// 本文件唯一一处与线程有关的安排写在 forwardStopSignal 上：窗口会把主线程一路占住到关闭
// （Wails 的窗口和消息循环必须在同一条线程上），所以「有人按了 Ctrl+C」只能提前安排一条
// 协程去读信号。读到的后果不是「自己收尾」，而是「请窗口收掉自己」—— 收尾序列仍然只有
// runServe 里那一份；两条各走一半的退出路径迟早漏同一步，而漏掉的那一步只在别人的机器上暴露。

import (
	"errors"
	"os"
	"runtime"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/desktop"
	"github.com/mowen/mowen-go/src/internal/tray"
)

const windowFlag = "--window"

const (
	// windowTitle 与 manifest.webmanifest 的 name 是同一句话：PWA 装出来的那个独立窗口和
	// 这个原生窗口会在任务栏上并排出现，同一个应用不能有两种名字。
	windowTitle = "Mowen AI 工作台"
	// 初始尺寸：主界面是「左画布 + 右对话」两栏，比 800×600 那种默认值窄就叠在一起了。
	windowWidth  = 1280
	windowHeight = 860
)

// windowRequest 从参数里摘出 --window，返回「写成什么样」与剩下的参数。
//
// 摘干净的道理与 --tray 同一条：配置层看到一个天外来客参数，最好的情况是被忽略，
// 最坏的是它以后被某个同名参数认领。`--window=false` 同样要留 —— 登录项里带着 --window 之后，
// 用户想「这一次只跑服务」时应该能在命令行上推翻它，而不是去改注册表。
//
// 这一族没有否定拼法（不写 `--no-window`）：窗口本来就是不写不开的那一张脸，
// 加一种拼法只会多出「两种写法谁赢」这一格，而它一个用户也不服务。
func windowRequest(args []string) (flagValue, []string, error) {
	return readFlag(args, windowFlag, "")
}

// launchFacts 是「这条命令行上没写 --window」时定默认所需的三份宿主事实。
//
// 刻意收在结构体里而不是函数参数上：两个裸 bool 的调用点写出来是
// `resolveWindowFlag(false, true, true, false)`，没有人能在读的时候知道哪个是哪个，
// 而这一族的默认恰恰是「哪一种形状该开窗口」这种一旦记反就没人发现的事。
type launchFacts struct {
	// shellBuilt 是这次的构建真的带桌面壳（两个标签都齐）。没有壳时默认开窗只会留下一句
	// 「本次构建没有桌面外壳」，而更要紧的是它会跟着进登录项（见 desktop_flags.go 那一段：
	// 登记的是「这一进程与开机默认不同的那一面」，开不起来的窗口正是这么一条差异 —— 一条开机后必然落空的登记。
	shellBuilt bool
	// bare 是除了桌面开关以外一个参数都没带。在资源管理器里双击图标就是这一种。
	bare bool
	// trayOn 是**已经定下来的**那张托盘脸。窗口默认排在其后不是省事，是改判的内容：
	// 2026-09-28 起裸启动默认只起托盘、不开窗，于是「裸启动就开窗」这条旧默认只在
	// 托盘真的没开的时候才成立（`--no-tray`、或本平台挂不上图标）。
	// 它必须是解析完托盘之后再递进来的**结果**，不能是「命令行上写没写过 --tray」——
	// 拿写法当事实的话，默认起托盘的那一次会被判成「没有托盘」，窗口就跟着旧默认开出来了。
	trayOn bool
}

// resolveWindowFlag 定「这一次到底开不开窗口」。
//
// 三条口径按优先级：命令行上显式写过（`--window=false` 也算写过）永远由它说了算；
// 没写过时，托盘开着就不开窗（新默认，2026-09-28 的改判）；托盘没开才回到旧那条
// ——「带壳构建 + 裸启动」才开。
//
// 为什么信号不是「控制台是不是我们自己的」（那一族判据就在 tray 包里，看着正好）：登录项
// 拉起的那一次同样是**自己一张控制台**，而它带的正是要无头的那一份形状 —— 拿控制台当信号
// 会在别人的开机桌面上凭空放出一个窗口，而这件事只在别人开机那天看得见。裸启动这条判据认
// 的是意图：什么都没带 = 要的就是这个应用本身，与「从哪儿被拉起来」无关。
// 反过来，`server.exe --rootDir d:/x` 带着参数，于是仍是无头 —— 那是有人在配置自己起进程，
// 不是双击图标要看界面的人。
func resolveWindowFlag(written, explicit bool, f launchFacts) bool {
	if written {
		return explicit
	}
	if f.trayOn {
		return false
	}
	return f.shellBuilt && f.bare
}

// windowEnv 是这一族对壳的五个入口，默认全指向真系统（run/quit/reveal 在 desktop 包，
// hide 与 open 在 tray 包 —— 藏控制台与「把地址交给默认浏览器」那两句本来就是托盘那一族先写的）。
//
// 用五个函数而不是接口：这五件事没有「一组实现」，只有「真的」与「测试里那几个计数器」。
// run 在未带 desktop 标签的构建里就是那个直接返回 ErrUnsupported 的桩，所以默认构建的
// 测试连「窗口」二字都碰不到 —— 真开窗口的那一段代码在测试二进制里根本不存在。
//
// open 单独提出来挂在表上（而不是在降级分支里直接调 tray.SpawnLauncher）的理由与 hide 同一条：
// 默认实现会**真的在本机上起一个浏览器进程**，包测试里跑一次就是给开发机弹一扇窗。
type windowEnv struct {
	run    func(desktop.Spec) error
	quit   func()
	reveal func() desktop.RevealResult
	hide   func() error
	open   func(url string) error
}

func defaultWindowEnv() windowEnv {
	return windowEnv{
		run:    desktop.Run,
		quit:   desktop.RequestQuit,
		reveal: desktop.Reveal,
		hide:   tray.HideConsole,
		open:   openInDefaultBrowser,
	}
}

// openInDefaultBrowser 把地址交给系统默认浏览器：命令行由 tray.DefaultBrowserCommand 构造
// （与托盘那一行「打开主界面」同一份），起进程由 tray.SpawnLauncher 做。
//
// 写成具名函数而不是 defaultWindowEnv 里的一个字面闭包，为的是让「默认口指向真实现」这一条
// 能被静态钉住 —— 那个形状与 `open: func(string) error { return nil }` 在字面闭包下长得一样，
// 围栏认不出（同族的 run/quit/reveal/hide 全是裸函数值，正因为它们都认得出）。
//
// 不记账也不 Close：这是一次性动作，SpawnLauncher 自己起协程去 Wait，所以不留僵尸进程。
func openInDefaultBrowser(url string) error {
	exe, args, err := tray.DefaultBrowserCommand(runtime.GOOS, url)
	if err != nil {
		return err
	}
	_, err = tray.SpawnLauncher(exe, args)
	return err
}

// windowOptions 是开一个窗口所需的宿主事实。
type windowOptions struct {
	// URL 只能来自**已经起来的那个监听**：BaseURL 在 Start 成功之前不存在，所以开窗
	// 一定排在监听之后，而不是反过来 —— 先开窗会停在「连不上」那一页上。
	URL string
	// HideOnClose 只有在同时起了托盘时才该为真：没有托盘那张脸，窗口一关用户手里
	// 就再也没有任何把手 —— 服务还在跑，却没人能把它带回屏幕上。
	HideOnClose bool
	// HasTray 是「这个进程还挂着托盘那张脸」的事实，与 HideOnClose 取自同一个值（宿主那边的
	// trayOn），但它是**事实**而 HideOnClose 是**由它推出的一条行为**，所以分开写：
	// 降级时要不要交给默认浏览器，问的是「用户手里还有没有把手」，不是「关窗该不该藏」。
	// 把两者合成一个字段，以后 HideOnClose 因为别的理由改动一下就顺带改了这条，且无人察觉。
	HasTray bool
	// RootDir 是数据根：窗口「上次被放在哪儿」那份 JSON 就落在它下面。路径由
	// desktop.GeometryFileOf 拼，宿主只给根 —— 两边各拼一遍文件名的话，写的一方和
	// 读的一方迟早分成两个文件，而表现是「记住了但下次开机没回来」（静默）。
	RootDir string
	Auto    autostartFace
	Status  func() (serving bool, baseURL string)
}

// windowSpec 把宿主事实翻成壳要的那份描述。
//
// 菜单那三行的判定一律借用 tray 那一份（trayStateReader + tray.BuildMenu）：同一台机器上
// 托盘和窗口是同一个进程的两张脸，「开机自启现在是什么状态、这一行该写什么话」只能有一处答案。
//
// Frameless 在这里写死成真是有前提的，前提由两边一起成立：壳把地址片段带给页面
// （desktop.shellMarker），页面看见片段才画那条自绘标题条。所以删掉这一格不会留下一个
// 「没有把手的窗口」，只会把窗口退回原生边框那一种 —— 两半各自都可回退，这是这套壳唯一
// 一处「改一行就换掉谁在管这张窗」的开关。
func windowSpec(o windowOptions) desktop.Spec {
	return desktop.Spec{
		URL:         o.URL,
		Title:       windowTitle,
		Width:       windowWidth,
		Height:      windowHeight,
		HideOnClose: o.HideOnClose,
		Frameless:   true,
		// 形状记在数据根里而不是进程内存：这一格要跨过的正是「进程没了」那一刻。
		// 空 RootDir 会让文件落到 `<sep>desktop-window.json`（也就是当前工作目录的根），
		// 所以这一句只在这里拼，不给默认值。
		GeometryFile: desktop.GeometryFileOf(o.RootDir),
		State:        trayStateReader(o.Auto, o.Status),
		Actions: tray.Actions{
			// 写完不回读：菜单在点击之后整张重画一遍，那时本来就要读一次登录项。
			SetAutostart: func(on bool) error { return o.Auto.Toggle(on) },
		},
	}
}

// openWindow 开窗口并阻塞到它收掉自己。
//
// 返回真表示「这一次开不出窗口，请照没有窗口那样继续驻留」：这次构建没带壳、本机没有
// WebView2 Runtime、或者壳半路坏了。三种情况都从 --tray 那一族抄同一条口径 ——
// 壳是一层壳，服务才是被装起来的那个东西，缺一个浏览器组件不该让一个后端进程退出。
// 返回假表示窗口正常收掉了（用户点「退出」、或没起托盘时直接关窗），调用方该走收尾。
//
// 三条降级分支在返回真之前都先走 degradeToBrowser 那一句：日志里的解释只有去翻文件的人才看得见，
// 而双击图标那一个人的全部世界就是屏幕上有没有东西。
func openWindow(env windowEnv, o windowOptions, sig chan os.Signal) (keepServing bool) {
	log := common.LogOf("Desktop")
	spec := windowSpec(o)
	// 控制台那张黑窗要等**窗口起来了**再收：开不出来时它是用户唯一还看得见的线索
	// （「本机没有 WebView2 Runtime，服务照常运行」那句就印在上面）。回执由壳给出，
	// 与 --tray 那一族「图标挂上了才 hide」是同一条先后。
	//
	// 藏的过程本身不致命：没能藏只是屏幕上还留着一张丑窗口，不值得把已经起来的窗口关掉。
	//
	// hide 为空时也是「什么都不做」而不是炸在壳的回调里：那一句跑在 Wails 的启动路径上，
	// panic 的代价是整个服务，而漏接线的代价只是一张黑窗还留着 —— 后者可读，也不该让用户付。
	spec.OnReady = func() {
		if env.hide == nil {
			return
		}
		if err := env.hide(); err != nil {
			log.Warnf("[desktop] 控制台没能藏起来：%v（服务照常跑，只是窗口还留着）", err)
		}
	}

	stop := forwardStopSignal(sig, env.quit)
	defer stop()

	err := env.run(spec)
	switch {
	case err == nil:
		log.Info("[desktop] 窗口已关闭")
		return false
	case errors.Is(err, desktop.ErrUnsupported):
		// 不是故障，是这次的构建形状（默认 go build 就没有壳），所以只说一句 Info。
		log.Infof("[desktop] 本次构建没有桌面外壳（要 -tags desktop 才有），服务照常运行")
	case errors.Is(err, desktop.ErrNoWebView2):
		// 哨兵那句话里已经带了「服务照常运行」，别再复述一遍。
		log.Warnf("[desktop] %v（装过 Edge 的机器上就有这个组件）", err)
	default:
		// 半路坏了也要把服务留住：这一刻用户唯一还确定的东西就是那个已经在监听的地址。
		log.Errorf("[desktop] 窗口不可用（服务照常运行）：%v", err)
	}
	degradeToBrowser(log, env, o)
	return true
}

// degradeToBrowser 在窗口开不出来的那一刻，把已经在监听的那个地址交给系统默认浏览器。
//
// 这一格补的是「解释只写在日志里」这个缺陷。三种降级的说法各不同（构建没带壳 / 缺 WebView2
// Runtime / 壳半路坏了），但它们的共同点是屏幕上**什么都没有**：双击图标的人得到的是一张
// 控制台黑窗（没有 --tray 时它还在），上面印着几行中文日志，而他要的是那个界面。
// 交给默认浏览器是这一族唯一已有的退路 —— 服务本来就是一页 Web 应用，PWA 那条路线留着
// 正是为了这一刻：换一扇窗看到同一个界面，比看到一句解释好。
//
// 三条不做的事各有理由，而且都是「做了会更糟」那种：
//   - 挂着托盘时不开（HasTray）：那时用户手里已经有一个屏幕上的把手，托盘那一行「打开主界面」
//     自己就会先问窗口、再叫浏览器（见 startTray 里 OpenMain 那段）。宿主替它弹一次，
//     撞的是「不要弹额外窗体」那条裁定 —— 用户没点任何东西，屏幕上就多出一扇浏览器。
//   - 没地址时不开（URL 为空 = 随机端口那一格，见 DesktopHomeURL 同一口径）：编一个
//     http://127.0.0.1:0/ 出去，用户得到的是一张「连不上此网站」的浏览器页，比黑窗更误导。
//   - 没接线时不开（env.open 为 nil）：漏接线只是一句日志，当场炸在关闭路径上则是整个服务。
//
// 叫浏览器本身失败也不改结果：这一句的失败形态是「屏幕上还是什么都没有」，日志要说清是
// 哪一层没起来（默认浏览器起不来与服务坏了是两件不同的事），而驻留照旧。
func degradeToBrowser(log *common.Log, env windowEnv, o windowOptions) {
	if o.HasTray || env.open == nil || strings.TrimSpace(o.URL) == "" {
		return
	}
	if err := env.open(o.URL); err != nil {
		log.Warnf("[desktop] 也没能在默认浏览器里打开主界面（服务照常运行）：%v", err)
		return
	}
	log.Infof("[desktop] 已在默认浏览器里打开 %s，原生窗口这次开不出来（服务照常运行）", o.URL)
}

// forwardStopSignal 在窗口占住主线程的那段时间里替宿主读停止信号，读到就请窗口收掉自己。
//
// 读的是宿主那一条 sig：窗口开着的时候没人读它，而「收到停止信号」与「用户自己关了窗口」
// 之后要做的是同一件事。另开一条 signal.Notify 通道反而更糟 —— 两份注册、两条退出路径。
//
// 读完必须把信号放回通道。信号可能落在窗口还没建起来的那几百毫秒里（Ctrl+C 抢在 WebView2
// 初始化之前），那时窗口关不掉，宿主随即退回「没有窗口的驻留」，靠的正是同一条通道里的
// 那一次信号；不放过，用户只能去任务管理器里杀进程，而杀掉就没有 flush。
// sig 带一位缓冲，所以放回不会阻塞。
func forwardStopSignal(sig chan os.Signal, quit func()) (stop func()) {
	done := make(chan struct{})
	go func() {
		select {
		case s := <-sig:
			quit()
			select {
			case sig <- s:
			default:
			}
		case <-done:
		}
	}()
	return func() { close(done) }
}
