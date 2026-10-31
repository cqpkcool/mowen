package app

// 系统托盘的接线（组合根这一侧）。
//
// 分工照开机自启那一族：所有「此刻该显示什么、那一次点击该做什么」的判断都在 tray 包里
// 以纯函数存在（BuildMenu / ToggleTarget / MainCommand / trayState 的形状），本文件只做两件事 ——
// 把宿主进程的事实喂给它们，以及把托盘的要求接回宿主进程（退出、浏览器、登录项）。
//
// 因此这里对操作系统的全部入口都收在 trayEnv 一个结构体里，默认指向真系统：
// 测试装一套假的 trayEnv，就能在**没有桌面会话、没有注册表、没有浏览器**的开发机上
// 把整条接线跑完。反过来，任何一件接漏了（忘了 Quit），
// 表现都是托盘上那一行按下去没反应 —— 所以每条接线都有点名测试，见 tray_cli_test.go 与 tray_cli_faces_test.go。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mowen/mowen-go/src/internal/autostart"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/desktop"
	"github.com/mowen/mowen-go/src/internal/tray"
)

const trayFlag = "--tray"

// noTrayFlag 是「这一次不要托盘」的写法。
//
// 它与 `--tray=false` 是同一句话的两种拼法，为什么要多这一种：托盘从 2026-09-28 起是**不写就开着**
// 的默认，于是「关掉」变成一件需要写下来的事 —— 登录项里那一行必须能把它表达出来
// （见 desktop_flags.go：登记的是与默认不同的那一面），而 `--tray=false` 塞进注册表里
// 读起来像出了错。两种拼法都收，登记只写短的那一种。
const noTrayFlag = "--no-tray"

// trayShutdownWait 是「等托盘收尾」的上限，见 trayHandle.Shutdown：
// 一层壳不该把服务的关闭流程挂死。
const trayShutdownWait = 3 * time.Second

// flagValue 是「这条命令行上某个开关被写成什么样」。两格缺一不可。
//
// 只有一个 bool 的世界里「没写」与「写了 false」长得一模一样（都是假），而有了默认值之后
// 它们要的处置正好相反：前者要套默认，后者要推翻默认。#49 那一批就是靠 boolFlagNamed +
// boolFlagRequest 两次遍历凑出这一格；现在遍历只有一次，written 就顺手记下来了。
type flagValue struct {
	written bool
	on      bool
}

// trayRequest 从参数里摘出托盘开关（`--tray` / `--tray=true|false` / `--no-tray`），
// 返回写成什么样与剩下的参数。
//
// 开关必须在这里被摘干净，不能留在 rest 里：配置层看到一个天外来客参数，
// 最好的情况是被忽略（无人知道它被忽略了），最坏的是它以后被某个同名参数认领。
// 同一族的 --autostart 撞过这一条，台账里留着 AC4 那一格。
//
// 显式关掉有两种写法要留：`--tray=false` 与 `--no-tray`。登录项里带着 `--tray` 之后，
// 用户想「这一次只跑服务」时应该能在命令行上推翻它，而不是去改注册表。
func trayRequest(args []string) (flagValue, []string, error) {
	return readFlag(args, trayFlag, noTrayFlag)
}

// readFlag 摘掉一个只认 true/false 的开关，一趟遍历同时给出「写没写过」「写成了什么」
// 与剩下的参数。
//
// --tray 与 --window 共用它：同一族开关该只有一种语法，两处各写一遍的话，以后给一个
// 加写法而另一个没有，用户在命令行上学到的是「看运气」。offAlias 给空串就是没有否定拼法。
//
// written 与 on 分家是为了让「没写」不再冒充「写了 false」—— 见 flagValue。
func readFlag(args []string, flag, offAlias string) (v flagValue, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for _, a := range args {
		switch {
		case a == flag:
			v = flagValue{written: true, on: true}
		case offAlias != "" && a == offAlias:
			v = flagValue{written: true, on: false}
		case strings.HasPrefix(a, flag+"="):
			raw := strings.TrimSpace(strings.TrimPrefix(a, flag+"="))
			on, e := strconv.ParseBool(raw)
			if e != nil {
				return flagValue{}, nil, fmt.Errorf("%s 的取值只能是 true 或 false，收到 %q", flag, raw)
			}
			v = flagValue{written: true, on: on}
		case offAlias != "" && strings.HasPrefix(a, offAlias+"="):
			// 不放过这一格是因为放过去更坏：这条参数会**留在 rest 里**往下走，
			// 而「一个开关带取值」在这个应用里没有第二种解释（`--no-tray=false` 到底是
			// 「不开」还是「不是不开」？），猜哪一样都是替用户决定。
			return flagValue{}, nil, fmt.Errorf("%s 是开关，不接取值（要关掉请只写 %s，要开着写 %s）", offAlias, offAlias, flag)
		default:
			rest = append(rest, a)
		}
	}
	return v, rest, nil
}

// autostartFace 是托盘对登录项那一条路由的全部要求。
//
// 用它而不是直接用 handler，是为了让 app 侧的接线测试不必接真注册表 —— 读还好说，
// Toggle 会**写** HKCU\...\Run，而一台机器只有一个。判据仍然只有一份：
// 真实现就是 DesktopAutostartHandler 的 Verdict / Toggle 两个方法。
type autostartFace interface {
	Verdict() (autostart.Verdict, error)
	Toggle(on bool) error
}

// trayStateReader 把「此刻的登录项现值 + 服务此刻在不在这个地址上」翻成菜单用的 tray.State。
//
// 托盘和窗口菜单共用它，而且登录项现值与 HTTP 面同源：一次读取，几张脸（托盘菜单行、
// 窗口菜单行、网页开关）说法必然一致。这个映射有十几个字段，两处各写一遍的下场是
// 以后给 Verdict 加一面旗子时只有一边生效 —— 那时「菜单能点而界面说不能」又回来了。
func trayStateReader(auto autostartFace, status func() (serving bool, baseURL string)) func() (tray.State, error) {
	return func() (tray.State, error) {
		v, err := auto.Verdict()
		if err != nil {
			return tray.State{}, err
		}
		serving, url := status()
		return tray.State{
			GOOS:    v.Platform,
			Serving: serving,
			BaseURL: url,
			Port:    v.Port,
			RootDir: v.RootDir,
			Autostart: tray.AutostartState{
				Supported:  v.Supported,
				Registered: v.Registered,
				Matches:    v.Matches,
				StaleExe:   v.StaleExe,
				CanEnable:  v.CanEnable,
				CanDisable: v.CanDisable,
				Reason:     v.Reason,
				Location:   v.Location,
				Summary:    v.Summary,
			},
		}, nil
	}
}

// trayEnv 是本族对操作系统的五个入口，默认全指向真系统。
type trayEnv struct {
	run    func(context.Context, tray.Deps) error
	finder func() tray.BrowserFinder
	spawn  tray.ProcessLauncher
	clip   func(string) error
	fg     func(pid int) error
}

func defaultTrayEnv() trayEnv {
	return trayEnv{
		run:    tray.Run,
		finder: tray.DefaultFinder,
		spawn:  tray.SpawnLauncher,
		clip:   tray.CopyToClipboard,
		fg:     tray.ForegroundByPID,
	}
}

// nonBlockingQuit 把「托盘上按了退出」翻译成「给自己发一个停止信号」。
//
// 为什么走信号而不是直接收尾或 os.Exit：退出序列只有一条（翻未就绪 → 收托盘 → 停服务 →
// 释放实例锁 → flush 日志），从托盘另开一条必漏步骤，而漏掉的那一步只在别人的机器上暴露。
//
// 发送必须带 default：调用它的是托盘某一行点击自己的那条协程，而信号那一侧随时可能已经不再读这条通道。
// 往一个此刻没人读的通道里阻塞发送，表现不是报错而是图标整个冻住 —— 连「退出」都按不动。
func nonBlockingQuit(sig chan<- os.Signal) func() {
	return func() {
		select {
		case sig <- syscall.SIGTERM:
		default:
		}
	}
}

// trayOptions 是起一次托盘所需的宿主事实。
type trayOptions struct {
	Config cfg.ConfigService
	Auto   autostartFace
	// Status 现取现值：serving 在关闭序列里会翻成假，托盘不能拿着旧地址继续画菜单。
	Status func() (serving bool, baseURL string)
	// Quit 结束宿主进程。实现方要保证它是非阻塞的（见 startTray 里那一句）。
	Quit func()
	// Reveal 问一句「此刻有没有一张原生窗口，有的话带回屏幕上」。Shown 为假才去叫浏览器。
	//
	// 它是宿主事实而不是 trayEnv 的一项：有没有窗口、窗口归谁管，是**窗口那一族**的答案，
	// 托盘只是被告知。挂在 trayEnv 上等于「托盘自己决定去哪要窗口」，那两个包之间就多了一条
	// 没有形状的联系，而 --window 那族对壳的入口本来就有 windowEnv 这张表。
	//
	// 回执是两格的（desktop.RevealResult），而这一行只读 Shown 那一格：用户刚刚亲手点过
	// 托盘菜单，「抢没抢到前台」对他不是新闻 —— 窗口就在眼前，看得见。第二格是给**唤醒**
	// 那条路用的（第二个实例在另一个进程里，只能靠回执说话，见 wake_cli.go）。
	Reveal func() desktop.RevealResult
	// OnScreen 问「此刻那张原生窗在屏幕上看得见吗」，HideWindow 把它从屏幕上收掉。
	// 两个都归**窗口那一族**回答，托盘只是被告知 —— 与上面 Reveal 同一条理由，所以也挂在这一处。
	// 不给（nil）就是「这一族在本机构不上」：图标上那一次左键于是恒等于「打开主界面」。
	OnScreen   func() bool
	HideWindow func() bool
}

// trayHandle 是「图标已经交出去了」之后宿主手里的那张收据。
type trayHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
	// main 是「打开主界面」那一张 app 模式窗。收尾时收掉它 —— 漏掉的话，
	// 屏幕上会留一扇指向已死端口的窗。
	main *tray.Panel
}

// startTray 装好托盘并起它的循环，**不阻塞**：循环跑在托盘包自己那条（被锁进单个 OS 线程的）协程上。
//
// 浏览器只在这里找一次。找不到不报错、也不让启动失败 —— 「打开主界面」窗只是托盘的一行菜单，
// 而 mainExe 留空的效果正是「那一行走系统默认打开方式」，比静默把那一行藏掉诚实
// （用户会去问「我昨天的自启开关去哪了」）。
func startTray(env trayEnv, o trayOptions) *trayHandle {
	log := common.LogOf("Tray")
	ctx, cancel := context.WithCancel(context.Background())

	// 主界面那张窗是一个管理器：一个管理器只记一张窗，连点只会把它带到前台。
	mainWin := tray.NewMainWindow(env.spawn, env.fg)
	mainExe, err := env.finder().Find()
	if err != nil {
		// Find 那句话已经带上「仍可用系统默认浏览器打开」，别再复述一遍。
		log.Warnf("[tray] 找不到可用的浏览器，「打开主界面」窗暂时起不来：%v", err)
	}
	// 只找一次是刻意的：第二次 Find 会在点击那一刻多花一次磁盘探测，而它的回答不会更准。
	rootDir := o.Config.RootDir()

	// reveal 是「这一行按下去要不要把原生窗口带回来」的判定，宿主不给就没有窗口这一说：
	// 与 Auto/Status/Quit 一样是必须接线的一项，缺了它按下去会当场 panic 在那一行的点击协程里 ——
	// 那比静默退回浏览器好，因为静默退回正是这条路径一开始要修的缺陷。
	reveal := o.Reveal
	// 左键那一下的两个入口照 reveal 的写法提成局部量：Actions 里那两个闭包活到进程结束，
	// 而 o 是一份会被人当参数传进来的值 —— 抓住字段而不是抓住整份 options，
	// 读接线的人就不必去猜「那个闭包里的 o 还是不是这一份」。
	onScreen := o.OnScreen
	hideWindow := o.HideWindow

	deps := tray.Deps{
		State: trayStateReader(o.Auto, o.Status),
		Actions: tray.Actions{
			OpenMain: func(url string) error {
				// 三档，按「用户屏幕上该出现哪张脸」排：
				//
				// ① 先问原生窗。今天问得到的只有一种：`--window --tray` 一起开、而用户按了标题栏
				// 那枚 X —— HideOnClose 把它藏起来而不是销毁，菜单跟着窗口一起不见了，这一行是
				// 用户手里剩下的唯一把手，它若径直去叫浏览器，屏幕上多出一张脸，而本该带回的
				// 那张再也回不来。
				if reveal().Shown {
					return nil
				}
				// ② 没有原生窗 → 起一张**自己的** app 模式窗（无标签页、无地址栏，尺寸与原生壳同源）。
				// 这一档是 2026-10-07 按用户裁定加的：此前这一行与「在浏览器中打开」交回的是同一条
				// `rundll32 … FileProtocolHandler`，于是两行菜单在屏幕上长得一模一样 —— 用户报的
				// 「打开主界面与用浏览器打开 一样呢？」正是这件事。分工现在是：这一行 = 应用的一张窗，
				// 那一行 = 默认浏览器里的一个标签页（要地址栏、要 F12 的时候用那条）。
				//
				// 走 mainWin 而不是直接 spawn：这张窗也要能被第二次点击复用。裸 spawn 一条
				// `--app=…` 的话，第三次点就是三个浏览器进程。
			if mainExe != "" {
				mainURL, e := tray.MainWindowURL(url)
				if e != nil {
					return e
				}
				spec := tray.PanelSpec{Exe: mainExe, URL: mainURL, ProfileDir: tray.MainProfileDir(rootDir)}
				// 弹出的主窗体按主屏工作区居中（2026-10-19 用户裁定：点托盘 = 主窗体落在桌面中间）。
				// 读不到工作区时不带这枚参数，让浏览器用它的默认位（tray.MainWindowPositionFlag
				// 自己兜这一格）。
				if pos := tray.MainWindowPositionFlag(); pos != "" {
					spec.ExtraArgs = []string{pos}
				}
				return mainWin.Show(spec)
			}
				// ③ 本机没有可记账的浏览器（没装 Edge/Chrome）：照旧交给系统默认打开方式。
				//
				// 这一档不能省 —— 少了它，「没装 Edge 的机器」上这一行就只剩一句报错，而菜单上
				// 明明写着它。系统默认打开方式不依赖那次查找，所以它比②低一档却始终可用。
				exe, args, err := tray.DefaultBrowserCommand(runtime.GOOS, url)
				if err != nil {
					return err
				}
				_, err = env.spawn(exe, args)
				return err
			},
			OpenInBrowser: func(url string) error {
				// 这一行**不问窗口**，永远交给默认浏览器 —— 它存在的理由就是「我此刻要的是
				// 浏览器那张脸」（要地址栏、要 F12、要把某一页单独开成标签）。
				//
				// 走 openInDefaultBrowser 那一份，与窗口开不出来时的降级是同一条口；上面
				// OpenMain 的退路却直接拿 tray.DefaultBrowserCommand + env.spawn 自己拼，那不是
				// 重复：那一条要被夹具的 spawn book 记到账上（本包 TestTrayActionsWired 靠那笔账
				// 说「这一行真的起了一条浏览器命令行」），而 openInDefaultBrowser 里用的是
				// 真的 SpawnLauncher。两种接法各有各的用处，别在以后把它们并成一处。
				return openInDefaultBrowser(url)
			},
			// 图标上那一次左键的两个入口。两个都**不进 Validate**（无壳构建压根没有窗口这一族），
			// 缺任何一边，tray 那一侧就把左键当成「与菜单那一行同一条路」处理 —— 那正是
			// --window=false 时该有的行为，而不是「按了没反应」。
			WindowVisible: onScreen,
			HideWindow: func() error {
				if hideWindow == nil {
					return errors.New("没有接线隐藏主窗口，左键那一下没做成")
				}
				if !hideWindow() {
					// 看得见（上面刚问过）与收得掉之间隔着一次窗口销毁：那一刻标题栏的 X
					// 可能正把这张窗收掉。说清「没做成」，不假装成功。
					return errors.New("这一刻没有可收起的主窗口（它可能刚好被收掉了）")
				}
				return nil
			},
			SetAutostart: func(on bool) error {
				if err := o.Auto.Toggle(on); err != nil {
					return err
				}
				// 写完由下一次 State() 回读（tray.perform 就是这么做角标刷新的），
				// 这里不回读：读一次注册表是托盘那边刷新时本来就要做的事。
				return nil
			},
			Quit: o.Quit,
		},
		Notify:       func(title, text string) { log.Warnf("[tray] %s：%s", title, text) },
	}
	// 不在这里再调一次 deps.Validate()：tray.Run 进去就调，而它报出来的那条正是
	// 「接线漏了」。在这里挡一道只会多出一条没人走到的分支，测试那边直接断言 Validate 通过。
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := env.run(ctx, deps); err != nil {
			switch {
			case errors.Is(err, tray.ErrUnsupported):
				log.Info("[tray] 本平台没有托盘形态，服务照常运行")
			case errors.Is(err, context.Canceled):
				// 正常收尾：是宿主的退出序列让它停的。把它报成故障，会让人在关闭日志里
				// 找一个并不存在的故障 —— 而这一次点击和这一次取消都做得对。
				log.Info("[tray] 托盘已随宿主收尾")
			default:
				// 起不来、或者起来后消息循环提前结束，一律不致命：
				// 托盘是一层壳，服务才是被装起来的那个东西。
				log.Warnf("[tray] 托盘不可用（服务照常运行）：%v", err)
			}
		}
	}()
	return &trayHandle{cancel: cancel, done: done, main: mainWin}
}

// Shutdown 收掉托盘与主界面窗，在 Server.Stop 之前调用。
//
// 两处的顺序都是刻意的：
//   - 先摘图标再关服务 —— 反过来会留下一个「图标还在、点开了却是连不上」的窗口，
//     而摘图标只有在托盘还活着时才做得到；
//   - 等托盘收尾有**上限**：托盘是一层壳，绝不能因为它卡住（例如右键菜单正开在屏幕上，
//     shell 要等那段菜单轨道结束才让循环退出）就把整个服务的关闭流程挂死。
func (h *trayHandle) Shutdown(wait time.Duration) {
	if h == nil {
		return
	}
	h.cancel()
	select {
	case <-h.done:
	case <-time.After(wait):
		common.LogOf("Tray").Warnf("[tray] 消息循环 %v 内没有收尾，先继续关闭服务", wait)
	}
	if err := h.main.Close(); err != nil {
		// 窗口进程杀不掉只意味着屏幕上多留一个连不上服务的窗口，不值得因此中断收尾。
		common.LogOf("Tray").Warnf("[tray] 关闭窗口进程失败：%v", err)
	}
}
