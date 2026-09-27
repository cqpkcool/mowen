package app

import (
	"fmt"
	"os"
	"strings"

	"github.com/mowen/mowen-go/src/internal/autostart"
	cfg "github.com/mowen/mowen-go/src/internal/config"
)

const autostartFlag = "--autostart"

// autostartModes 是 --autostart 接受的动作，也是用法提示的唯一出处。
var autostartModes = []string{"enable", "disable", "status"}

func isAutostartMode(mode string) bool {
	for _, m := range autostartModes {
		if m == mode {
			return true
		}
	}
	return false
}

// autostartRequest 从参数里摘出 --autostart=<mode>（也支持空格分开的两截写法），
// 返回动作与剩下的参数。没带这个开关时 ok=false，交给常规 serve/smoke 分派。
func autostartRequest(args []string) (mode string, rest []string, ok bool) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, autostartFlag+"="):
			mode = strings.TrimSpace(strings.TrimPrefix(a, autostartFlag+"="))
		case a == autostartFlag:
			if i+1 < len(args) {
				mode = strings.TrimSpace(args[i+1])
				i++
			}
		default:
			rest = append(rest, a)
			continue
		}
		ok = true
	}
	return mode, rest, ok
}

// RunAutostart 处理开机自启的三条命令，返回进程退出码。
//
// 全程不碰数据库、不起监听：这是一条登记命令，不是服务命令。
// 只有 enable/disable 会写注册表/用户目录文件，且必须显式带参数才写 ——
// 服务端启动路径上绝不隐式改用户的登录项。
func (s *serverApp) RunAutostart(mode string, args []string) int {
	if !isAutostartMode(mode) {
		fmt.Fprintf(os.Stderr, "未知的 --autostart 动作: %q（可用：%s）\n", mode, strings.Join(autostartModes, " / "))
		return 1
	}
	config := cfg.CreateFromArgs(args)
	target, err := autostart.CurrentTarget()
	if err != nil {
		fmt.Fprintf(os.Stderr, "开机自启不可用: %v\n", err)
		return 1
	}
	if !autostart.Supported(target) {
		fmt.Fprintf(os.Stderr, "平台 %s 没有开机自启形态，请自行把服务加进该平台的登录启动项\n", target.GOOS)
		return 1
	}
	// 端口一并钉进登记项：PWA 图标的地址是安装那一刻的 origin，开机起了别的端口，
	// 图标点开就是「无法访问」。代价是改了端口要重新 enable 一次 ——
	// 这条漂移 --autostart status 会报出来（登记的命令行与当前配置不一致）。
	//
	// 取的是 portOf(...) 而不是 config.Port()：前者才是「这个进程此刻真的会监听的口」
	// （--port 命令行覆盖 > MOWEN_PORT > 配置文件）。e2e 抓到过这里写死 config.Port()
	// 的后果 —— 带 --port=8446 启动登记出 8080，图标指向的地址开机后没人监听。
	//
	// 桌面开关同理带**这一条命令行里显式说过的**那几张脸（`--tray` / `--window`）：命令行上没写
	// 就仍是无头登记 —— 今天 `--autostart=enable` 的主流用法是部署一个后台服务，硬写两个开关
	// 会把那条路的语义改掉。取的是 os.Args 整条而不是摘过一遍的 rest：本分支自己的参数里就写着
	// 用户要的那张脸，而两种写法（`--tray` 与 `--tray=true`）的判据只有一份（见 desktop_flags.go）。
	desktopFlags, derr := desktopFlagsFromArgs(os.Args[1:])
	if derr != nil {
		fmt.Fprintf(os.Stderr, "开机自启不可用: %v\n", derr)
		return 1
	}
	entry, err := autostart.CurrentEntry(config.RootDir(),
		append([]string{fmt.Sprintf("--port=%d", portOf(args, config.Port()))}, desktopFlags...))
	if err != nil {
		fmt.Fprintf(os.Stderr, "开机自启不可用: %v\n", err)
		return 1
	}

	switch mode {
	case "enable":
		// 临时构建（go run 的落点）写进登录项，等于亲手造一枚新的死图标 —— 正是这项功能
		// 要消灭的东西。界面上同一句实话来自 NotPinnable，两边不会分叉。
		if why := autostart.NotPinnable(entry.ExePath); why != "" {
			fmt.Fprintf(os.Stderr, "启用开机自启失败: %s\n", why)
			return 1
		}
		if err := autostart.Enable(target, entry); err != nil {
			fmt.Fprintf(os.Stderr, "启用开机自启失败: %v\n", err)
			return 1
		}
	case "disable":
		if err := autostart.Disable(target, entry); err != nil {
			fmt.Fprintf(os.Stderr, "撤销开机自启失败: %v\n", err)
			return 1
		}
	}

	// 三条动作都回读一遍再报：报的是此刻登记上的内容，不是「我以为写了什么」。
	report, err := autostart.Status(target, entry)
	if err != nil {
		fmt.Fprintf(os.Stderr, "回读开机自启登记失败: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "数据根目录 = %s\n", config.RootDir())
	fmt.Fprintf(os.Stdout, "%s\n", report.Describe())
	if report.Plan.Hint != "" {
		fmt.Fprintf(os.Stdout, "提示：%s\n", report.Plan.Hint)
	}
	return 0
}
