package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/instancelock"
)

// 第二个实例被单实例锁拒掉之后该做的事（组合根这一侧）。
//
// 那一刻的处境很具体：用户又双击了一次图标，屏幕上什么都没发生 —— 因为这一进程只往
// stdout 与日志文件里各写一句就退出了（退出码 3 是给自动拉起器看的，不是给人的），
// 而从资源管理器双击起来时那个控制台黑窗闪过去之后什么都不剩。
// 所有商用桌面应用在这一步做的都是同一件事：把已经在跑的那一个叫回前台。
// 跨进程没有别的通道 —— 但锁的身份文件里存着对方的服务地址，于是 HTTP 是现成的那条路，
// 接口住在 web/handler/desktop_open_handler.go 的 revealRoute（与 open-url 同两道闸门）。
//
// 这里只发一次请求、把结果印成一句人话，**不做任何退路**：起浏览器是对面那个进程的决定
// （它才知道自己此刻有没有窗口、有没有托盘），第二个进程自己起浏览器会在屏幕上留下
// 一张不该存在的脸。

// revealPath 是持有者那条「请把主界面带回屏幕上」接口的路径。
const revealPath = "/api/desktop/reveal"

// wakeTimeout 是等对方回话的上限。两秒：对方是一个正常在跑的服务，一次带回前台的
// z 序调整是毫秒级的事；到点没回话说明那条口根本没人听（对方是旧版本、或地址已经失效），
// 再多等只是让「双击没反应」这件事更久。
const wakeTimeout = 2 * time.Second

// wakeEnv 是这一步对网络的全部依赖面（一个指针，默认实现真发请求）。
//
// 可换装的理由与上一族同一条：默认实现要打一条真连接，包测试里跑一次就把测试跑成了
// 一个依赖对端在线的集成测试 —— 而这一格要的判据是「按对方的三种回话分别说什么话」，
// 与真的 TCP 无关。
type wakeEnv struct {
	post func(url string) (mode string, err error)
}

func defaultWakeEnv() wakeEnv {
	return wakeEnv{post: postReveal}
}

// postReveal 请对面那个实例把主界面带回屏幕上，回它给的 mode（window / browser / none）。
func postReveal(url string) (string, error) {
	client := &http.Client{Timeout: wakeTimeout}
	req, err := http.NewRequest(http.MethodPost, url, nil) // 这条口不读请求体：要问的只有「你在不在」
	if err != nil {
		return "", err
	}
	// 不发 Origin：这条接口的两道闸门里，同源那一道认的是「无 Origin = 非浏览器的本机客户端」，
	// 而这一个进程正是那一种。伪造一个自家 origin 反而会把口径写歪。
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errRevealStatus(resp.StatusCode)
	}
	// 全仓的成功响应都裹一层信封（{"ok":true,"data":{...}}，见 services/respond.go），
	// 所以 mode 在 data 里而不是顶层 —— 按顶层解会得到一个空串，
	// 三种回话就此再也分不开（日志里只剩「回了一个不认识的形状」）。
	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			Mode string `json:"mode"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", err
	}
	if !body.OK {
		return "", errors.New("对面回了 200，但那条口自己说没做成")
	}
	return body.Data.Mode, nil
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

// wakeRunningInstance 在被拒的那一刻叫醒已经活着的那一个，回一句可以直接印出来的说明。
//
// holder 取自锁的身份文件（instancelock.Identity.BaseURL），是**对方自己写的**那个地址，
// 不是这里重新算出来的：端口可能由系统随机分配，猜不出来。
// 回的那句话只进日志，但它的形状是有讲究的 —— 三种 mode 分别对应「窗口回来了 /
// 给你开了浏览器 / 对面根本没有桌面入口」，用户事后翻日志要能分清是哪一种，
// 而排查这件事的人（通常是我自己）要能看出请求到底有没有发出去。
func wakeRunningInstance(env wakeEnv, holder string) string {
	holder = strings.TrimRight(strings.TrimSpace(holder), "/")
	if holder == "" {
		return "对方身份里没有服务地址（锁文件是旧版本写的？），请从托盘图标找回已经开着的那一个"
	}
	mode, err := env.post(holder + revealPath)
	if err != nil {
		return "已通知那个实例，但它没有把界面带回来：" + err.Error() + "（服务地址 " + holder + "）"
	}
	switch mode {
	case "window":
		return "已把那个实例的窗口带回前台（服务地址 " + holder + "）"
	case "browser":
		return "那个实例没有窗口，已用默认浏览器打开它的主界面（" + holder + "）"
	case "none":
		return "那个实例没开桌面入口，屏幕上不会有任何变化；请直接使用地址 " + holder
	default:
		return "那个实例回了一个不认识的形状：" + mode
	}
}
