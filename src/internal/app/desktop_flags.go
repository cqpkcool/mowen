package app

import (
	"github.com/mowen/mowen-go/src/internal/desktop"
	"github.com/mowen/mowen-go/src/internal/tray"
)

// 桌面开关与「开机自启登记项」之间的那道桥，外加「这一次到底开哪几张脸」的唯一判定。
//
// 为什么需要它：登录项里钉了什么，开机时就被执行什么。此前它只带 `--rootDir` 与 `--port`，
// 于是「在窗口菜单上点了开机自启」的结果是下一次开机起来一个**没有窗口**的进程 ——
// （那时图标也还没挂上；#68 之后不写开关就会默认挂图标，见 resolveTrayFlag。）
// 桌面形态恰好在用户最需要它的那一刻（开机）消失了。补法不是往登记项里硬写两个开关：
// 「命令行上没写」今天也仍会挂着一枚图标 —— 被登录项拉起来的那一次驻留，驻留就默认挂图标，
// 真正缺的从来只是那张露面的窗口；而把两张脸一律钉进每一项，会把「与默认不同才写」这条规范化废掉。
//
// 因此这里回答的是「**此刻这个进程**以哪张脸在跑」，与 `CurrentEntry` 的口径一致
// （哪个 exe、哪个数据根、哪个端口，都是现值）。谁开着的就登记成谁，两种入口只是取不到
// 现值的途径不同，所以各调一次本函数、吃同一份判据。
//
// 规范化有三条，每一条都对上注册表里那一行的性质：
//   - **只写与默认不同的那一面**（改判于 2026-09-28，旧那条叫「只记正形式」）：托盘现在是不写
//     就开着的，于是「关掉」第一次成了一件必须写下来的事 —— 不写它，用户下一次开机又会得到
//     一枚他明说不要的图标。反过来，与默认相同的那一面继续省略：默认会变而登记不会，
//     把今天的默认值钉进注册表，明天升级后得到的是一条谁也没写过、却盖住新默认的死形状。
//   - **固定顺序**（托盘在前）：两次 enable 之间顺序一换，`Report.Matches` 就说假话（菜单上
//     表现为「已登记但与当前配置不一致」，而用户什么也没改）。
//   - **非法取值不当默认**：`--tray=maybe` 在这一次启动里是**致命**的（服务模式压根起不来），
//     这里跟着报错，让两个入口都能照自己已有的形状处置，而不是悄悄按 false 登记掉。

// desktopFlagSpec 是一张脸在登记项里的两种写法：开着与关掉。
type desktopFlagSpec struct {
	on  string
	off string
}

// desktopFlagOrder 是登记项里桌面开关的固定顺序，也是「哪些开关要随登录项一起带走」的清单。
//
// 收成一处而不是在两个入口各列一遍：以后再加一张脸（例如 `--hidden`）时，漏掉一处就是
// 「界面上开着、开机后不在」那种只有重启一次才看得见的缺陷。
var desktopFlagOrder = []desktopFlagSpec{
	{on: trayFlag, off: noTrayFlag},
	// 窗口那一面（`--window=false`）今天走不到，而且**改判之后仍然**走不到：开机那条命令行不裸，
	// 于是 bootDefaults 那一侧的窗口恒为假，而「关掉」与默认同形 ⇒ 被 desktopFlagsOf 省略。
	// 2026-10-23 让裸启动也开了一张窗，那一条没被推翻 —— 露面的那一格走的是 registers() 为假的
	// windowDefaulted，登记项里它本来就是「与默认相同」。写全两面是为了这张表**总**能表达开关
	// 的两种取值：少了这一格，将来默认再变一次（例如开机也开窗口）时，登记项会静默地少一行，
	// 而那正是本文件存在的理由要防的那件事。
	{on: windowFlag, off: windowFlag + "=false"},
}

// hostFacts 是「命令行上没写过的那些开关该套什么默认」要用的四份宿主事实。
//
// 收进结构体而不是排成四个函数参数：调用点上一排裸 bool 谁也读不出哪个是哪个，
// 而这一族每个默认都是「哪一种形状该开哪张脸」—— 记反了不报错，只在屏幕上多一扇窗或少一枚图标。
type hostFacts struct {
	// trayPossible 是本平台真的挂得上图标（tray.Supported()：只有 Windows）。
	trayPossible bool
	// shellBuilt 是本次构建真的带桌面壳（两个标签都齐）。
	shellBuilt bool
	// resides 是这一次真的会驻留。冒烟模式跑完就退，给它套上桌面默认只会多两行
	// 「--xxx 在冒烟模式下不生效」，而用户一个字也没提过 xxx。
	resides bool
	// bare 是除了桌面开关以外一个参数都没带 —— 资源管理器里双击图标就是这一种。
	bare bool
}

// currentHostFacts 取此刻这个进程的三份事实。bare 由调用方给：只有它手里有**摘完开关之后**
// 的那一份参数，而「裸不裸」判的就是那一份（桌面开关不该把自己挤成「带了参数」）。
//
// resides 在这里恒为真，唯一的例外（冒烟）由调用方就地改那一格 —— 与其在这里多收一个裸 bool，
// 不如让唯一要说「不驻留」的那一行自己写出来。
func currentHostFacts(bare bool) hostFacts {
	return hostFacts{trayPossible: tray.Supported(), shellBuilt: desktop.ShellBuilt(), resides: true, bare: bare}
}

// faceRequest 是「这条命令行把两张脸各写成什么样」连同定默认的宿主事实。
//
// 它是本文件两个入口（runServe 的现值、`--autostart=enable` 的命令行）唯一共同喂给判据的东西：
// 两张脸各自都可能「没写」，没写时要套的默认由 facts 定。
type faceRequest struct {
	tray   flagValue
	window flagValue
	facts  hostFacts
}

// resolveTrayFlag 定「这一次到底挂不挂图标」。
//
// 显式写过永远由它说了算（`--no-tray` 与 `--tray=false` 都算写过，`--tray` 算是真）；
// 没写过时，本平台挂得上、且这一次真的会驻留，才挂着。
//
// 为什么托盘的默认不看 bare：「后台服务默认最小化到托盘」是对**驻留的那一段进程**说的，
// 与它是被双击起来还是被脚本带参数拉起来无关 —— 而窗口那一张脸看的正是 bare（裸启动=要界面）。
// 两张脸的信号不同不是不整齐，是它们回答的问题不同：托盘问「有没有常驻把手」，窗口问「要不要现在给我看」。
func resolveTrayFlag(written, explicit bool, f hostFacts) bool {
	if written {
		return explicit
	}
	return f.trayPossible && f.resides
}

// facePlan 是「这个进程真的开哪几张脸」的结果，比一张 map 多一点形状信息：
// 窗口那一张是个具名取值（不建 / 明写而建 / 裸启动而建），而登记项只关心中间那一种。
type facePlan struct {
	tray   bool
	window windowFace
}

// registrationView 把这份计划翻成登记项要比对的那份「哪几张脸开着」的映射。
//
// 窗口那一格递的是 registers() 而不是 startsVisible()：裸启动那张露面的窗是**这一趟**的形状，
// 开机那条命令行不裸（必然带着 --rootDir 与 --port），把它登记下去就是往别人的开机桌面上
// 放一扇必须手动关掉的窗 —— 2026-10-23 的裁定是开机拉起的那一次仍然只挂托盘。
// 于是「屏幕上有一张窗」与「登记项里写 --window」从这一天起是两件事，两者各有一个谓词。
//
// 这一格同时是 desktopFlagsOf 第一条规范化规矩（与默认相同的那一面继续省略）能成立的前提：
// bootDefaults 里 bare 恒为假 ⇒ 开机那一趟的窗口恒为 windowNone，而裸启动这一趟算出来的
// 也是「不登记」，两边一致 ⇒ 那一条差异不会被写进注册表。
func (p facePlan) registrationView() map[string]bool {
	return map[string]bool{trayFlag: p.tray, windowFlag: p.window.registers()}
}

// planFaces 是「这个进程真的开哪几张脸」的唯一判定，两个入口都走它。
//
// 两张脸自 2026-10-23 起互不相干（窗口只看 bare，不再看托盘的结果），所以这里没有先后可言。
// 曾经有过一条：窗口的默认要吃**已经定下来的**托盘结果，那时先后写反的表现是屏幕上凭空多出
// 一扇窗，编译与单测都不响，只有一格静态围栏看得见。改判把那格围栏连同它守的接线一起删了 ——
// 两张脸不再互相遮蔽，也就没有「顺序错了没人说话」这件事。
func planFaces(r faceRequest) facePlan {
	return facePlan{
		tray:   resolveTrayFlag(r.tray.written, r.tray.on, r.facts),
		window: resolveWindowFace(r.window.written, r.window.on, r.facts),
	}
}

// desktopFaces 是 planFaces 的登记投影，保留这个名字给「只关心哪几张脸开着」的两处入口
// （bootDefaults 与命令行那条登记路）与它们的表测试。
func desktopFaces(r faceRequest) map[string]bool { return planFaces(r).registrationView() }

// faceWanted 答的是「拉起这个进程的人是不是来要一张界面的」：要么他明写了窗口，要么这是
// 一次裸启动（双击图标）。
//
// 2026-10-23 之后第二项与「窗口开着」在带壳的构建上重合了（裸启动本身就开一张看得见的窗），
// 于是那一半只在**没有壳**的构建上还有独立内容：那时托盘可能挂着而窗口压根建不出来，
// 对面那一个实例仍然能替用户把界面叫出来（reveal 会退到浏览器那一档）。
//
// 为什么这一句必须只有一处：同一个问题曾经有两个下游要问 —— 被单实例锁拒掉之后要不要去叫醒对面
// 那一个（impl.go），以及启动失败时那张黑窗要不要留住（当时的 startup_console.go）。两条各写一遍的
// 时候，2026-09-28 那条改判（裸启动默认起托盘、不开窗）只搬动了前者，后者仍写着 `windowOn &&
// bare`。于是「双击图标、数据根又读不了」的人手里只剩一张闪一下就没了的黑窗，而 #52 立起来的
// 那道整族保险在**出厂默认形状下一次都不会触发**（真机读数：0.13 秒退出、日志里那两句话根本没
// 出现，见 scratch/wailsdep/drive82.py 的 A 组；正对照是同形状的 `--window`，它留住了）。
// 2026-10-07 之后第二个下游没了（交付的 exe 是 GUI 子系统，名下压根没有黑窗可留），而这条规矩
// 留着：判据只许有一份写法，第二个下游哪天回来，要么读这份现值、要么重新裁定一次。
//
// bare 写在判据**里面**而不是留给调用方各 AND 一次：要问这句话的人要的其实是同一句 ——
// 被脚本带参数拉起来的人看的是日志，不该有人替他往屏幕上放东西。
//
// 判据里没有「这一次是不是开机」那一格：被登录项拉起来的那条命令行必然带着 --rootDir 与 --port
// （见 bootDefaults 顶注），bare 自己就把它挡在外面了 —— 开机桌面上凭空多出一张必须手动关掉的
// 窗口，正是这条判据从头到尾要防的那个方向。
func faceWanted(windowOn, trayOn, bare bool) bool {
	return windowOn || (trayOn && bare)
}

// bootDefaults 是「开机时那条命令行自己会得到的形状」：只有 exe + `--rootDir` + `--port`，
// 桌面开关一个都没写。登记项与它比，只把不同的那一面钉进注册表。
//
// bare 在这里恒为假是**拼出来的那条命令行**决定的（见 autostart_cli.go 里 append 的那两项），
// 不是猜的。resides 恒为真：被登录项拉起来的那一次就是要驻留。
func bootDefaults(f hostFacts) map[string]bool {
	f.bare = false
	f.resides = true
	return desktopFaces(faceRequest{facts: f})
}

// desktopFlagsFromArgs 从一份原始参数里取出桌面开关，返回规范化后的登记项参数。
//
// 它自己摘开关、不改写传入的切片：调用方手里那份还要继续往下走配置解析。
//
// 本机事实在这里取（托盘挂不挂得上、构建带不带壳），真跑那一条路就是这么接的；
// 判据本身在 desktopFlagsForRegistration 里，测试吃的是**递进去的**那份 facts ——
// 否则同一份用例在 Windows 上是绿的、在 Linux 上是红的，而红的看起来像产品坏了。
func desktopFlagsFromArgs(args []string) ([]string, error) {
	return desktopFlagsForRegistration(args, currentHostFacts(false))
}

// desktopFlagsForRegistration 是「这条命令行起来的那个进程，该怎样被登记进登录项」。
//
// 这里的 bare 恒随 facts 传入的那一份（真实现给假），理由与 bootDefaults 同一条：
// 这一条路是 `--autostart=enable`，它登记的那一条命令行必然带着 --rootDir 与 --port。
func desktopFlagsForRegistration(args []string, facts hostFacts) ([]string, error) {
	on, err := desktopFlagsRequested(args, facts)
	if err != nil {
		return nil, err
	}
	return desktopFlagsOf(on, bootDefaults(facts)), nil
}

// desktopFlagsRequested 报「这条命令行起来的那个进程会开着哪几张脸」。非法取值直接回 error，
// 不静默按 false 处理：这些开关在别的入口上是致命的（服务模式压根起不来），登记项这边
// 悄悄按默认值写一条，表现就是「命令行明明带了 --window，登记里却没有」。
//
// 单独成一个返回映射的函数（而不是只有上面那个出登记项参数的）：测试要吃一份**构造出来的**
// 命令行，而真跑那条路上只有 main 才知道 `os.Args` —— 把取值这一步留住，判据就能测，
// 而「吃的是 os.Args[1:]」这一条接线交给静态围栏。
func desktopFlagsRequested(args []string, facts hostFacts) (map[string]bool, error) {
	trayV, rest, err := trayRequest(args)
	if err != nil {
		return nil, err
	}
	windowV, _, err := windowRequest(rest)
	if err != nil {
		return nil, err
	}
	return desktopFaces(faceRequest{tray: trayV, window: windowV, facts: facts}), nil
}

// desktopFlagsOf 把「哪几张脸开着」与「开机那条命令行本来会得到哪几张」一比，翻成登记项参数。
//
// 真机那一条路（runServe）已经解析过开关，直接给它映射，避免同一个 `--window=…` 的取值语法
// 在一条链上被解析两遍。
func desktopFlagsOf(on, dflt map[string]bool) []string {
	var out []string
	for _, spec := range desktopFlagOrder {
		cur, def := on[spec.on], dflt[spec.on]
		if cur == def {
			continue
		}
		if cur {
			out = append(out, spec.on)
			continue
		}
		out = append(out, spec.off)
	}
	return out
}
