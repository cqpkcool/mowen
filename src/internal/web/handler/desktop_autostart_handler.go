package handler

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/autostart"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// DesktopAutostartHandler 桌面形态的开机自启路由 /api/desktop/autostart。
//
// 为什么必须有这条 HTTP 面：--autostart 只在命令行里，而装成 PWA 的用户不会去翻终端文档 ——
// 没有入口的桌面能力等于没做。浏览器自己写不了登录项（那是操作系统注册表 / LaunchAgents），
// 只能由这个已经跑着的进程代做。
//
// 代做的边界因此必须钉死：**只有用户显式点下开关才写**。GET 是纯读，
// POST 也只认 enable / disable 两个动作，服务启动路径上一律不碰（见 autostartView 的计数测试）。
type DesktopAutostartHandler struct {
	config cfg.ConfigService
	port   int
	// shellFlags 是**这个进程此刻正以哪几张脸在跑**（`--tray` / `--window` 的正形式）。
	// 登录项钉的是「开机后究竟要跑什么」，缺了它，在窗口菜单上点的这一次开启，
	// 下次开机起来就少了一张脸（窗口那一半 —— 图标倒还挂着：不写开关就按默认挂，见 resolveTrayFlag）。
	shellFlags []string
	api        autostartView
}

// autostartView 是本 handler 对 autostart 包的全部依赖面 —— 五个函数指针，默认实现直连真包。
//
// 做成可换装的原因和注册表本身的性质一样：一台机器只有一个 HKCU\...\Run，
// 测试往里写就是改开发机的登录项。所以读写全走这个口，测试装一个假口把
// 「GET 不写」「只写一次」「写完回读」三条钉住，真注册表在包测试里一次都不碰。
type autostartView struct {
	target  func() (autostart.Target, error)
	entry   func(rootDir string, args []string) (autostart.Entry, error)
	status  func(autostart.Target, autostart.Entry) (autostart.Report, error)
	enable  func(autostart.Target, autostart.Entry) error
	disable func(autostart.Target, autostart.Entry) error
}

func defaultAutostartView() autostartView {
	return autostartView{
		target:  autostart.CurrentTarget,
		entry:   autostart.CurrentEntry,
		status:  autostart.Status,
		enable:  autostart.Enable,
		disable: autostart.Disable,
	}
}

// NewDesktopAutostartHandler 装配桌面自启路由。port 是**这个进程此刻真的在监听**的端口
// （由 app.Build 传入的 portOf 结果），不是 config.Port() —— 钉错的端口等于登记一个没人听的口。
// shellFlags 同理是现值算出来的**偏离清单**：这一进程与开机那条命令行的不同之处（`--tray` /
// `--no-tray` / `--window` / `--no-window`），由调用方规范化后传入，
// 本函数只把它原样搬进登记项 —— 判据若在这里再解析一遍，两个入口迟早分叉。
func NewDesktopAutostartHandler(config cfg.ConfigService, port int, shellFlags ...string) *DesktopAutostartHandler {
	return &DesktopAutostartHandler{config: config, port: port, shellFlags: shellFlags, api: defaultAutostartView()}
}

func (h *DesktopAutostartHandler) Register(r *services.Router) {
	r.Get("/api/desktop/autostart", h.statusRoute)
	r.Post("/api/desktop/autostart", h.actionRoute)
}

// statusRoute 只读：回来自界面的每次打开菜单。
func (h *DesktopAutostartHandler) statusRoute(c *services.Ctx) error {
	target, entry, err := h.current()
	if err != nil {
		c.Fail(500, "AUTOSTART_UNAVAILABLE", err.Error())
		return nil
	}
	report, err := h.api.status(target, entry)
	if err != nil {
		c.Fail(500, "AUTOSTART_UNREADABLE", err.Error())
		return nil
	}
	c.Ok(h.payload(autostart.Judge(target, entry, report, h.port)))
	return nil
}

// actionRoute 处理界面上的那一次点击。写完必须回读再报 —— Enable 返回 nil
// 不等于登记真的落上了（同一口径见 --autostart CLI）。
func (h *DesktopAutostartHandler) actionRoute(c *services.Ctx) error {
	action := strings.ToLower(strings.TrimSpace(c.Str("action")))
	if action != "enable" && action != "disable" {
		c.Fail(400, "BAD_ACTION", "action 只能是 enable 或 disable")
		return nil
	}
	target, entry, err := h.current()
	if err != nil {
		c.Fail(500, "AUTOSTART_UNAVAILABLE", err.Error())
		return nil
	}
	if !autostart.Supported(target) {
		c.Fail(400, "PLATFORM_UNSUPPORTED",
			fmt.Sprintf("平台 %s 没有开机自启形态，请把服务加进该平台的登录启动项", target.GOOS))
		return nil
	}
	// 判据只管 enable：blocked 说的是「往后再登记的一条值不值」，而撤销永远值得 ——
	// 端口飘了、exe 是临时构建，恰恰是用户想把那条目摘掉的时候。
	if action == "enable" {
		if reason := h.blocked(entry); reason != "" {
			c.Fail(409, "AUTOSTART_NOT_PINNABLE", reason)
			return nil
		}
	}
	if action == "enable" {
		err = h.api.enable(target, entry)
	} else {
		err = h.api.disable(target, entry)
	}
	if err != nil {
		c.Fail(500, "AUTOSTART_WRITE_FAILED", err.Error())
		return nil
	}
	report, err := h.api.status(target, entry)
	if err != nil {
		c.Fail(500, "AUTOSTART_UNREADABLE", err.Error())
		return nil
	}
	c.Ok(h.payload(autostart.Judge(target, entry, report, h.port)))
	return nil
}

// current 取「此刻这个进程」的登记对象：哪个 exe 在跑、哪个数据根、监听哪个端口。
func (h *DesktopAutostartHandler) current() (autostart.Target, autostart.Entry, error) {
	target, err := h.api.target()
	if err != nil {
		return autostart.Target{}, autostart.Entry{}, err
	}
	entry, err := h.api.entry(h.config.RootDir(), h.entryArgs())
	if err != nil {
		return autostart.Target{}, autostart.Entry{}, err
	}
	return target, entry, nil
}

// entryArgs 钉两件事：端口（只在确定时）与**这一次正开着的那几张桌面脸**。
//
// 端口：随机端口（冒烟模式）登记的地址每次开机都在变，PWA 图标是按 origin 装的，钉了也点不开。
// 桌面开关：登录项里钉的是「开机后究竟要跑什么」这一整行 —— 少了 `--window` / `--tray`，
// 用户明明是在窗口菜单和托盘图标上点的那一下，下次开机起来却少了他当面要的那张脸
// （窗口那一张；#68 之后不写开关也仍默认挂着图标，所以这句话说的不是「什么都不出现」），
// 桌面形态恰好在开机那一刻消失。不在这儿解析、只用调用方给好的现值：
// 一条链上解析两遍 `--tray=maybe`，两遍的处置方式不可能一直一致。
func (h *DesktopAutostartHandler) entryArgs() []string {
	var args []string
	if h.port > 0 {
		args = append(args, fmt.Sprintf("--port=%d", h.port))
	}
	return append(args, h.shellFlags...)
}

// blocked 返回「此刻不该登记」的实话，空串表示可以。两条都是「登记了也白登记」：
// 端口未知（图标指向没人监听的口）、跑的是临时构建（下一次开机前这个文件就没了）。
// 判据不在这里写：与托盘、与 --autostart CLI 共用 autostart.NotPinnableNow，
// 三处口径分叉的表现是「界面上能点、命令行说不予登记」。
func (h *DesktopAutostartHandler) blocked(entry autostart.Entry) string {
	return autostart.NotPinnableNow(h.port, entry.ExePath)
}

// Verdict 是**本进程**对「登录项现在什么状态、能不能开」的一份结论。
//
// 它是给进程内的其他消费者开的（目前就是系统托盘：菜单那一行的措辞、图标上那枚角标），
// 让它们不必自己再折一遍 canEnable / staleExe。界面走的是同一条 Judge，
// 所以「托盘说已启用、界面开关是灰的」这种分裂在这里从结构上就不成立。
//
// 只读：这个方法一次都不写注册表 —— 写只能由用户点下开关那一下触发。
func (h *DesktopAutostartHandler) Verdict() (autostart.Verdict, error) {
	target, entry, err := h.current()
	if err != nil {
		return autostart.Verdict{}, err
	}
	report, err := h.api.status(target, entry)
	if err != nil {
		return autostart.Verdict{}, err
	}
	return autostart.Judge(target, entry, report, h.port), nil
}

// Toggle 是「进程内的另一次点击」—— 目前就是系统托盘菜单里那一行。
//
// 为什么不复用 actionRoute：那条路要负责把判定翻成 HTTP 语义（400 动作不合法 /
// 409 不予登记 / 500 写失败），而托盘只要一句能直接显示成气泡的实话。
// 两者共用的部分是**判据本身**（blocked → autostart.NotPinnableNow、Supported、Entry 的构造），
// 而不是错误码表 —— 所以「界面说不行、托盘按下去却写了」这种分叉在这里不成立。
//
// 写完不回读：托盘在动作之后会重新取一次现值再刷角标（见 tray.perform），
// 而那条现值走的就是 Verdict —— 同一个出处，不必在这里再读一遍。
func (h *DesktopAutostartHandler) Toggle(on bool) error {
	target, entry, err := h.current()
	if err != nil {
		return err
	}
	if !autostart.Supported(target) {
		return fmt.Errorf("平台 %s 没有开机自启形态，请把服务加进该平台的登录启动项", target.GOOS)
	}
	if on {
		if reason := h.blocked(entry); reason != "" {
			return fmt.Errorf("现在不能登记：%s", reason)
		}
		return h.api.enable(target, entry)
	}
	return h.api.disable(target, entry)
}

func (h *DesktopAutostartHandler) payload(v autostart.Verdict) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("platform", v.Platform)
	o.Put("supported", v.Supported)
	o.Put("canEnable", v.CanEnable)
	o.Put("canDisable", v.CanDisable)
	// 为什么不能开：界面直接说这句话，而不是把开关灰掉了事
	if v.Reason != "" {
		o.Put("reason", v.Reason)
	}
	o.Put("exePath", v.ExePath)
	o.Put("rootDir", v.RootDir)
	o.Put("port", v.Port)
	o.Put("registered", v.Registered)
	o.Put("matches", v.Matches)
	o.Put("staleExe", v.StaleExe)
	o.Put("location", v.Location)
	o.Put("display", v.Display)
	o.Put("hint", v.Hint)
	o.Put("summary", v.Summary)
	return o
}
