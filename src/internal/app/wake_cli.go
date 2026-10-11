package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/instancelock"
	"github.com/mowen/mowen-go/src/internal/tray"
)

// 第二个实例被单实例锁拒掉之后该做的事（组合根这一侧）。
//
// 那一刻的处境很具体：用户又双击了一次图标，屏幕上什么都没发生 —— 因为这一进程只往
// <rootDir>/log/server.log 里写一句就退出了（退出码 3 是给自动拉起器看的，不是给人的），
// 而交付的 exe 是 GUI 子系统：双击起来的那一闪之后，屏幕上连一张能印字的窗都没有。
// 所有商用桌面应用在这一步做的都是同一件事：把已经在跑的那一个叫回前台。
// 跨进程没有别的通道 —— 但锁的身份文件里存着对方的服务地址，于是 HTTP 是现成的那条路，
// 接口住在 web/handler/desktop_open_handler.go 的 revealRoute（与 open-url 同两道闸门）。
//
// 这里只发一次请求、把结果印成一句人话，**不做任何退路**：起浏览器是对面那个进程的决定
// （它才知道自己此刻有没有窗口、有没有托盘），第二个进程自己起浏览器会在屏幕上留下
// 一张不该存在的脸。
//
// 但有一件事只有这一个进程能做，所以它排在发请求之前：把「抢前台」的权限交出去
// （tray.AllowForeground）。Windows 的前台锁只放行前台进程与它授权过的进程，而被叫醒的
// 那一个不是前台进程 —— 不交这一步，对面那一次 SetForegroundWindow 就会被系统拒掉，
// 屏幕上什么都不变（真机实测到的 #54）。

// revealPath 是持有者那条「请把主界面带回屏幕上」接口的路径。
const revealPath = "/api/desktop/reveal"

// wakeTimeout 是等对方回话的上限。两秒：对方是一个正常在跑的服务，一次带回前台的
// z 序调整是毫秒级的事；到点没回话说明那条口根本没人听（对方是旧版本、或地址已经失效），
// 再多等只是让「双击没反应」这件事更久。
const wakeTimeout = 2 * time.Second

// wakeEnv 是这一步对操作系统与网络的全部依赖面（两个指针，默认实现真发请求、真动前台权）。
//
// 可换装的理由与上一族同一条：默认实现要打一条真连接，包测试里跑一次就把测试跑成了
// 一个依赖对端在线的集成测试 —— 而这一格要的判据是「按对方的几种回话分别说什么话」，
// 与真的 TCP 无关。grant 那一格同理，只是理由更硬：它的默认实现会**真的动本机的前台权**。
type wakeEnv struct {
	post  func(url string) (mode string, foreground bool, err error)
	grant func(pid int) error
}

func defaultWakeEnv() wakeEnv {
	return wakeEnv{post: postReveal, grant: tray.AllowForeground}
}

// postReveal 请对面那个实例把主界面带回屏幕上，回它给的 mode（window / browser / none）
// 与「有没有真的抢到前台」。
func postReveal(url string) (string, bool, error) {
	client := &http.Client{Timeout: wakeTimeout}
	req, err := http.NewRequest(http.MethodPost, url, nil) // 这条口不读请求体：要问的只有「你在不在」
	if err != nil {
		return "", false, err
	}
	// 不发 Origin：这条接口的两道闸门里，同源那一道认的是「无 Origin = 非浏览器的本机客户端」，
	// 而这一个进程正是那一种。伪造一个自家 origin 反而会把口径写歪。
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, errRevealStatus(resp.StatusCode)
	}
	// 全仓的成功响应都裹一层信封（{"ok":true,"data":{...}}，见 services/respond.go），
	// 所以 mode 在 data 里而不是顶层 —— 按顶层解会得到一个空串，
	// 三种回话就此再也分不开（日志里只剩「回了一个不认识的形状」）。
	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			Mode string `json:"mode"`
			// 指针是为了分得清「对面说了没抢到前台」与「对面压根没有这一格」（后者见下面那句判定）。
			Foreground *bool `json:"foreground"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", false, err
	}
	if !body.OK {
		return "", false, errors.New("对面回了 200，但那条口自己说没做成")
	}
	// foreground 只在 mode=window 时有意义（另两档对面压根没有窗口，不该替它答这一格）。
	// 键缺失（nil）只可能是对面跑着旧版本的 exe，而旧版本对 window 一律说「带回前台了」——
	// 我们没有比它更好的读数，于是照它那一句话转述，不替它编一句更悲观的。
	foreground := body.Data.Mode == "window" && (body.Data.Foreground == nil || *body.Data.Foreground)
	return body.Data.Mode, foreground, nil
}

// errRevealStatus 记下「对面回了话，但没放行」。
type errRevealStatus int

func (e errRevealStatus) Error() string { return "状态码 " + strconv.Itoa(int(e)) }

// busyHolder 从被拒的锁错误里取出**对方自己写的**那个服务地址。
//
// 不在这里重新算端口：持有者可能是随机端口（--port=0），猜不出来；而身份文件里那一份
// 是它 Start 成功之后亲手写下的（见 impl.go 里 SetBaseURL 那一行的顺序）。
// 读不到时回空串，由调用方走那句「请从托盘找回」—— 空地址不该被拼成一条请求。
func busyHolder(err error) string {
	var busy *instancelock.BusyError
	if errors.As(err, &busy) {
		return busy.Holder.BaseURL
	}
	return ""
}

// busyHolderPID 取持有者的进程 id：把前台权交给它要用到这一个数字。
//
// 与地址同源（都是对方 Start 成功之后亲手写进身份文件的那一份），读不到时回 0，
// 由调用方跳过授权那一步 —— 0 不是一个进程 id，递进去只会白得一次失败。
func busyHolderPID(err error) int {
	var busy *instancelock.BusyError
	if errors.As(err, &busy) && busy.Holder.Pid > 0 {
		return int(busy.Holder.Pid)
	}
	return 0
}

// wakeRunningInstance 在被拒的那一刻叫醒已经活着的那一个，回一句可以直接印出来的说明。
//
// holder 取自锁的身份文件（instancelock.Identity.BaseURL），是**对方自己写的**那个地址，
// 不是这里重新算出来的：端口可能由系统随机分配，猜不出来。pid 同源于同一份身份文件。
// 回的那句话只进日志，但它的形状是有讲究的 —— 几种 mode 分别对应「窗口回来了 /
// 窗口回来了但没抢到前台 / 给你开了浏览器 / 对面根本没有桌面入口」，用户事后翻日志要能分清
// 是哪一种，而排查这件事的人（通常是我自己）要能看出请求到底有没有发出去。
func wakeRunningInstance(env wakeEnv, holder string, pid int) string {
	holder = strings.TrimRight(strings.TrimSpace(holder), "/")
	if holder == "" {
		return "对方身份里没有服务地址（锁文件是旧版本写的？），请从托盘图标找回已经开着的那一个"
	}
	// 授权排在发请求**之前**：对面处理这条请求时会调 SetForegroundWindow，而 Windows 的前台锁
	// 只放行「前台进程 + 被前台进程授权过的进程」。这一刻有权授权的只有我们（用户刚双击起来的
	// 这一个：把它拉起来的是当时那个前台进程，那正是文档化的放行条件之一 —— 见 #52 那一族）。
	//
	// 失败不补救也不改口：交不出去意味着用户已经切到别的窗口上去了，那种情况下对面本来也抢不到
	// 前台，而它会如实回 foreground=false，于是下面那句话自己就把实情说清楚了。
	if pid > 0 {
		_ = env.grant(pid)
	}
	mode, foreground, err := env.post(holder + revealPath)
	if err != nil {
		return "已通知那个实例，但它没有把界面带回来：" + err.Error() + "（服务地址 " + holder + "）"
	}
	switch mode {
	case "window":
		if foreground {
			return "已把那个实例的窗口带回前台（服务地址 " + holder + "）"
		}
		// 这一句是 #54 修掉的那个谎的反面。原本无论抢没抢到前台都说「已带回前台」，
		// 而真机上被拒是常态：屏幕上什么都没变，日志却在说变过了。
		return "那个实例的窗口已经回到屏幕上，但 Windows 没把前台交给它（前台锁）：" +
			"任务栏图标在闪，点一下就回来（服务地址 " + holder + "）"
	case "browser":
		return "那个实例没有窗口，已用默认浏览器打开它的主界面（" + holder + "）"
	case "none":
		return "那个实例没开桌面入口，屏幕上不会有任何变化；请直接使用地址 " + holder
	default:
		return "那个实例回了一个不认识的形状：" + mode
	}
}
