package app

// 系统托盘的接线（组合根这一侧）。
//
// 分工照开机自启那一族：所有「此刻该显示什么、那一次点击该做什么」的判断都在 tray 包里
// 以纯函数存在（BuildMenu / ToggleTarget / PanelCommand / trayState 的形状），本文件只做两件事 ——
// 把宿主进程的事实喂给它们，以及把托盘的要求接回宿主进程（退出、剪贴板、浏览器、登录项）。
//
// 因此这里对操作系统的全部入口都收在 trayEnv 一个结构体里，默认指向真系统：
// 测试装一套假的 trayEnv，就能在**没有桌面会话、没有注册表、没有浏览器**的开发机上
// 把整条接线跑完。反过来，任何一件接漏了（忘了 Quit、忘了 CopyAddress），
// 表现都是托盘上那一行按下去没反应 —— 所以每条接线都有点名测试，见 tray_cli_test.go。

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
	"github.com/mowen/mowen-go/src/internal/tray"
)

const trayFlag = "--tray"

// trayShutdownWait 是「等消息循环收尾」的上限，见 trayHandle.Shutdown：
// 一层壳不该把服务的关闭流程挂死。
const trayShutdownWait = 3 * time.Second

// trayRequest 从参数里摘出 --tray，返回「要不要挂图标」与剩下的参数。
//
// 开关必须在这里被摘干净，不能留在 rest 里：配置层看到一个天外来客参数，
// 最好的情况是被忽略（无人知道它被忽略了），最坏的是它以后被某个同名参数认领。
// 同一族的 --autostart 撞过这一条，台账里留着 AC4 那一格。
//
// --tray=false 是要留的写法：登录项里带着 --tray 之后，用户想「这一次开着控制台跑一下」
// 时应该能在命令行里推翻它，而不是去改注册表。
func trayRequest(args []string) (on bool, rest []string, err error) {
	return boolFlagRequest(args, trayFlag)
}

// boolFlagRequest 摘掉一个只认 true/false 的开关，返回「要不要」与剩下的参数。
//
// --tray 与 --window 共用它：同一族开关该只有一种语法，两处各写一遍的话，以后给一个
// 加写法（例如 --tray=panel）而另一个没有，用户在命令行上学到的是「看运气」。
func boolFlagRequest(args []string, flag string) (on bool, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for _, a := range args {
		switch {
		case a == flag:
			on = true
		case strings.HasPrefix(a, flag+"="):
			raw := strings.TrimSpace(strings.TrimPrefix(a, flag+"="))
			v, e := strconv.ParseBool(raw)
			if e != nil {
				return false, nil, fmt.Errorf("%s 的取值只能是 true 或 false，收到 %q", flag, raw)
			}
			on = v
		default:
			rest = append(rest, a)
		}
	}
	return on, rest, nil
}

// boolFlagNamed 报这份参数里有没有**显式写过**这个开关（`--x` 与 `--x=false` 都算写过）。
//
// 为什么 boolFlagRequest 给不了这一格：它回的是取值，于是「没写」与「写了 false」在它那里
// 长得一模一样（都是假）。对今天的 --tray 无所谓，对有了默认的 --window 就是全部区别 ——
// 用户显式写下的那句推翻默认，是「默认」这个词唯一还能成立的条件。
func boolFlagNamed(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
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

// trayEnv 是本族对操作系统的六个入口，默认全指向真系统。
type trayEnv struct {
	run    func(context.Context, tray.Deps) error
	hide   func() error
	finder func() tray.BrowserFinder
	spawn  tray.ProcessLauncher
	clip   func(string) error
	fg     func(pid int) error
}

func defaultTrayEnv() trayEnv {
	return trayEnv{
		run:    tray.Run,
		hide:   tray.HideConsole,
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
// 发送必须带 default：调用它的是托盘消息循环那一个线程（tray.Run 内部锁定的 OS 线程）。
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
	// Reveal 问一句「此刻有没有一张原生窗口，有的话带回前台」。回假才去叫浏览器。
	//
	// 它是宿主事实而不是 trayEnv 的一项：有没有窗口、窗口归谁管，是**窗口那一族**的答案，
	// 托盘只是被告知。挂在 trayEnv 上等于「托盘自己决定去哪要窗口」，那两个包之间就多了一条
	// 没有形状的联系，而 --window 那族对壳的入口本来就有 windowEnv 这张表。
	Reveal func() bool
}

// trayHandle 是「图标已经交出去了」之后宿主手里的那张收据。
type trayHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
	panel  *tray.Panel
}

// startTray 装好托盘并起消息循环，**不阻塞**：循环跑在自己的（由 tray.Run 内部锁定的）线程上。
//
// 浏览器只在这里找一次。找不到不报错、也不让启动失败 —— 面板只是托盘的一行菜单，
// 而 PanelExe 留空的效果正是「那一行按下去，气泡说明为什么按不动」，
// 比静默把那一行藏掉诚实（用户会去问「我昨天的自启开关去哪了」）。
func startTray(env trayEnv, o trayOptions) *trayHandle {
	log := common.LogOf("Tray")
	ctx, cancel := context.WithCancel(context.Background())

	panel := tray.NewPanel(env.spawn, env.fg)
	panelExe, err := env.finder().Find()
	if err != nil {
		// Find 那句话已经带上「主界面仍可用默认浏览器打开」，别再复述一遍。
		log.Warnf("[tray] 状态面板暂时起不来：%v", err)
	}

	// reveal 是「这一行按下去要不要把原生窗口带回来」的判定，宿主不给就没有窗口这一说：
	// 与 Auto/Status/Quit 一样是必须接线的一项，缺了它按下去会当场炸在消息循环里 ——
	// 那比静默退回浏览器好，因为静默退回正是这条路径一开始要修的缺陷。
	reveal := o.Reveal

	deps := tray.Deps{
		State: trayStateReader(o.Auto, o.Status),
		Actions: tray.Actions{
			OpenMain: func(url string) error {
				// 先问窗口：`--window --tray` 一起开时，X 掉的那一下只是把它藏起来，
				// 而菜单跟着窗口一起不见了 —— 这一行是用户手里剩下的唯一把手。它若径直去叫
				// 浏览器，屏幕上就多出一张脸，而本该带回来的那张仍在原地藏着（再也回不来）。
				// 没有窗口时 Reveal 恒假：没带 --window、没带壳的构建、窗口已经被关掉，
				// 三种情况都照旧走浏览器，与加这一句之前一字不差。
				if reveal() {
					return nil
				}
				exe, args, err := tray.DefaultBrowserCommand(runtime.GOOS, url)
				if err != nil {
					return err
				}
				_, err = env.spawn(exe, args)
				return err
			},
			CopyAddress: env.clip,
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
		Panel:        panel,
		PanelExe:     panelExe,
		PanelProfile: tray.PanelProfileDir(o.Config.RootDir()),
		Notify:       func(title, text string) { log.Warnf("[tray] %s：%s", title, text) },
		// 图标真的挂上了才藏控制台。顺序在这条回调里而不在本函数里，是因为
		// 「挂上了」这个事实只有消息循环知道（NIM_ADD 的返回值）。
		OnReady: func() {
			if err := env.hide(); err != nil {
				log.Warnf("[tray] 控制台没能藏起来：%v（服务照常跑，只是窗口还留着）", err)
			}
		},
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
	return &trayHandle{cancel: cancel, done: done, panel: panel}
}

// Shutdown 收掉托盘与面板窗口，在 Server.Stop 之前调用。
//
// 两处的顺序都是刻意的：
//   - 先摘图标再关服务 —— 反过来会留下一个「图标还在、点开了却是连不上」的窗口，
//     而 NIM_DELETE 只在消息循环还活着时才做得到；
//   - 等消息循环有**上限**：托盘是一层壳，绝不能因为它卡住（例如右键菜单正开在屏幕上，
//     WM_CLOSE 要等菜单轨道结束才派发）就把整个服务的关闭流程挂死。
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
	if err := h.panel.Close(); err != nil {
		// 面板进程杀不掉只意味着屏幕上多留一个连不上服务的窗口，不值得因此中断收尾。
		common.LogOf("Tray").Warnf("[tray] 关闭面板窗口失败：%v", err)
	}
}
