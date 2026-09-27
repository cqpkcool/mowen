package app

// 桌面开关与「开机自启登记项」之间的那道桥。
//
// 为什么需要它：登录项里钉了什么，开机时就被执行什么。此前它只带 `--rootDir` 与 `--port`，
// 于是「在窗口菜单上点了开机自启」的结果是下一次开机起来一个**没有窗口、没有图标**的后台服务 ——
// 桌面形态恰好在用户最需要它的那一刻（开机）消失了。补法不是往登记项里硬写两个开关：
// `--autostart=enable` 那条命令行路今天服务的仍是无头部署，硬写会让它的语义跟着变。
//
// 因此这里回答的是「**此刻这个进程**以哪张脸在跑」，与 `CurrentEntry` 的口径一致
// （哪个 exe、哪个数据根、哪个端口，都是现值）。谁开着的就登记成谁，两种入口只是取不到
// 现值的途径不同，所以各调一次本函数、吃同一份判据。
//
// 规范化有三条，每一条都对上注册表里那一行的性质：
//   - **只记正形式**：`--tray=false` 与「本来就没有这个开关」是同一件事，写进登记项就是多钉一行
//     没人需要的东西（而 `Matches` 是逐字符比对的，多余的行永远漂）。
//   - **固定顺序**（托盘在前）：两次 enable 之间顺序一换，`Report.Matches` 就说假话（菜单上
//     表现为「已登记但与当前配置不一致」，而用户什么也没改）。
//   - **非法取值不当默认**：`--tray=maybe` 在这一次启动里是**致命**的（服务模式压根起不来），
//     这里跟着报错，让两个入口都能照自己已有的形状处置，而不是悄悄按 false 登记掉。

// desktopFlagOrder 是登记项里桌面开关的固定顺序，也是「哪些开关要随登录项一起带走」的清单。
//
// 收成一处而不是在两个入口各列一遍：以后再加一张脸（例如 `--hidden`）时，漏掉一处就是
// 「界面上开着、开机后不在」那种只有重启一次才看得见的缺陷。
var desktopFlagOrder = []string{trayFlag, windowFlag}

// desktopFlagsFromArgs 从一份原始参数里取出桌面开关，返回规范化后的登记项参数。
//
// 它自己摘开关、不改写传入的切片：调用方手里那份还要继续往下走配置解析。
func desktopFlagsFromArgs(args []string) ([]string, error) {
	on, err := desktopFlagsRequested(args)
	if err != nil {
		return nil, err
	}
	return desktopFlagsOf(on), nil
}

// desktopFlagsRequested 报「这一条命令行上每张脸要不要开」。非法取值直接回 error，
// 不静默按 false 处理：这些开关在别的入口上是致命的（服务模式压根起不来），登记项这边
// 悄悄按默认值写一条，表现就是「命令行明明带了 --window，登记里却没有」。
//
// 单独成一个返回映射的函数（而不是只有上面那个出登记项参数的）：测试要吃一份**构造出来的**
// 命令行，而真跑那条路上只有 main 才知道 `os.Args` —— 把取值这一步留住，判据就能测，
// 而「吃的是 os.Args[1:]」这一条接线交给静态围栏。
func desktopFlagsRequested(args []string) (map[string]bool, error) {
	on := make(map[string]bool, len(desktopFlagOrder))
	for _, flag := range desktopFlagOrder {
		v, _, err := boolFlagRequest(args, flag)
		if err != nil {
			return nil, err
		}
		on[flag] = v
	}
	return on, nil
}

// desktopFlagsOf 把「哪几张脸开着」翻成登记项参数。真机那一条路（runServe）已经解析过开关，
// 直接给它映射，避免同一个 `--window=…` 的取值语法在一条链上被解析两遍。
func desktopFlagsOf(on map[string]bool) []string {
	var out []string
	for _, flag := range desktopFlagOrder {
		if on[flag] {
			out = append(out, flag)
		}
	}
	return out
}
