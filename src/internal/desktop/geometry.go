package desktop

// 窗口的位置与尺寸要记住（#47）：这一格是「同一个 exe」那条裁定欠下的最后一笔手感账。
//
// 原生窗口与浏览器标签的差别不在能不能打开，而在**它会不会回到我放下的地方**：每天开机
// 都从 1280×860 居中重新长出来的窗口，用户前一晚拖到副屏、拉宽的那份形状全不见了 —— 而
// 这件事坏的时候没有任何一处报错，看起来就是「这个应用不记东西」。
//
// 于是本文件回答三个问题，而且都不碰操作系统：
//  1. 存下来的那份形状还**能用**吗（sane / reachableFrom）；
//  2. 读来的那份与默认值之间该取谁（restoreGeometry）；
//  3. 抄录那两档节奏该怎么切（geometryPoll/geometryBusy/geometryTrail 与 paceFor）——
//     切错了看不见，但它咬人的方式与上面两条一样是「刚摆好的那次没记住」。
//
// 真的去读那块虚拟屏幕、真的把窗口搬过去，在 desktop_windows.go 那一侧（只有带壳的构建
// 有窗口可搬）。这里连「屏幕」都收成一份值（VirtualScreen），所以判据能在三平台本机跑，
// 也能造出真机上极难复现的那几种坏：显示器被拔掉、分辨率改小、文件被手改过。
//
// 为什么存 JSON 而不进 SQLite：这不是业务数据，是**这台机器上这张窗**的手感。它该跟着
// 数据根走（换机器/删数据根就该忘），不该参与备份与迁移，更不该为它给 schema 加一级版本。

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// errBadGeometry 只有一种触发方式：调用方要给一个「看不见也点不着」的形状落盘。
// 那是编程错误而不是盘上事故 —— 读回来的那一份坏数据由 LoadGeometry 直接当没有。
var errBadGeometry = errors.New("desktop: 窗口形状不在可用范围内")

// 抄录节奏的三档常量与下面那条判据放在**不带构建约束**的这一侧，不是因为它们与操作系统
// 无关（它们确实无关），而是因为 tagged 那份永远不会进无标签的测试二进制：这条节奏若不
// 抽成纯判断，能验它的就只剩真机轮询的相位 —— 而相位运气已经骗过一次（见 paceFor）。
const (
	// geometryPoll 是「把窗口现在的形状抄回盘上」的**空闲**节奏。
	//
	// 为什么是轮询而不是事件：Wails v2.16 在 Go 侧没有任何「窗口被移动/被缩放」的回调（运行期
	// 事件只往页面发，不往宿主发），而这件事的用户可见成本是「下次开机没回到我放下的地方」。
	// 读三个值加一次比较的代价换掉整条缺失的事件链。
	geometryPoll = time.Second

	// geometryBusy 是「刚刚确实变了」之后的那一档节奏。
	//
	// 为什么值得第二档：这一族唯一看得见的价值是「我刚刚摆好的那一次也记得」。固定一秒的话，
	// 「拖完不到一秒就点关闭」正好把它丢掉 —— 而拖完之后手移到那枚 X 上也就是半秒的事。
	geometryBusy = 200 * time.Millisecond

	// geometryTrail 是记下最后一笔之后还要按快档追打的那段窗口。
	geometryTrail = 2 * time.Second
)

// paceFor 回答「距最后一次真的记下一笔已经过了 quiet，下一拍该等多久」。
//
// 判据的形状值得单说，因为它的第一版是错的：「只有形状真的变过才切快档，静止一拍就退回慢档」
// 听着省，实际是记下最后一笔之后只追**一拍**——那一站若是空的，节奏立刻回到一秒，于是
// 「刚摆好、半秒后又动一下」这第二次挪动整个落在慢档的缝里，要等满一秒才上盘。真机量过一次
// （scratch/wailsdep/drive47.py 场景 2）：同一个断言在旧形状下绿了一轮又红一轮，差别只是
// 那次开机协程的第一拍排在挪窗之前还是之后 —— 靠相位过关的判据不算判据。
//
// 现在改成一段追打窗口：记下最后一笔之后追快档 geometryTrail，其间没再动才回慢档。代价是
// 停手之后多读十次窗口（一次一个还原矩形读数加一次查最小化，微秒级），换来的是
// 「挪完就走」那一段时间上的**确定性**，而不是运气。
func paceFor(quiet time.Duration) time.Duration {
	if quiet < geometryTrail {
		return geometryBusy
	}
	return geometryPoll
}

// waitTrackerReceipt 等那条抄录协程把最后一次挪动写完，最多等 limit。
//
// 两个参数各兜一头，少一条都会在**别人机器上**留下后果：
//   - started 说「这一趟真起了那条协程吗」。协程只在 OnStartup 真的走到那一行时才起，而两种
//     情况下它压根没跑：停止信号抢在建窗口之前的那几百毫秒里（adoptContext 收下上下文就退），
//     以及 wails.Run 在建窗口之前就失败（没有 WebView2 Runtime 的那一种降级，此刻用户等的正是
//     那句解释）。那两种时候 done 永远无人关 ⇒ 不查这一格就是每次退出白等满 limit（#83）。
//   - limit 兜的是另一半：协程起了、那一次写盘却坏了。「等它写完」是为了「刚摆好的那次没记住」，
//     而一次卡住的写盘不该拖住整条收尾序列（服务不收尾、日志不 flush）。
//
// 为什么抽成不带构建约束的纯函数（而不是写在 Run 末尾那三行里）：tagged 那份永远不会进无标签的
// 测试二进制，留在里面能验它的就只剩读盘文本；而这一格的两头都是有后果的行为，值得真的跑一次。
func waitTrackerReceipt(done <-chan struct{}, started bool, limit time.Duration) {
	if !started {
		return
	}
	select {
	case <-done:
	case <-time.After(limit):
	}
}

// saveFailureSays 报这一次写盘失败该不该说给用户，并回说完之后「已经为哪一份形状说过」的新值。
//
// 这一格挡的不是难看，是刷屏。写盘失败的那几种形状（数据根只读、盘上先有一个同名目录、盘满）
// 都是**一直**失败的，而抄录协程重试时 `last` 不前进 —— 于是下一秒同一份形状又被同一道判据
// 放行、又失败、又说一遍。实测（scratch/wailsdep/t84/drive84.py，六秒）：那句话印了 **6 遍**，
// 也就是每秒一遍、直到进程结束；一个工作日约两万八千行 WARN，把日志里真正有用的那几句埋掉。
//
// 只掐重复，不掐重试：盘恢复可写之后那一次挪动仍然要记上（那是这一族唯一看得见的价值），
// 所以 loop 照旧每一拍再试一遍，只是不再把同一个事实播报第二遍。
//
// 语义两条，各有后果：
//   - 换了形状再说一遍：用户又摆了一次，那一次也没记住 —— 这是新事实，不是同一句的重播；
//   - 成功过一次之后这句话重新变成新事实（归零由调用方做，见 trackGeometry 里那句 `noted =`：
//     那一格住在带标签的实现里，本函数看不见「成功」这件事）。
func saveFailureSays(noted, cur WindowGeometry) (say bool, next WindowGeometry) {
	if SameShape(noted, cur) {
		return false, noted
	}
	return true, cur
}

// 一份 remembered 形状要过的那几条下限。它们不是审美，是「这个窗口还回得来吗」：
// 尺寸小到看不见、位置在屏幕外，用户既看不见也拖不回来，只能去任务管理器里杀进程。
const (
	// minRememberedW/H 取的是浏览器最小可用宽度那一档，比 Spec 那对 minWidth/Height 更严：
	// 初始尺寸可以小（还有默认值兜着），但**被记住**的一定是用户真的用过的那一种。
	minRememberedW = 400
	minRememberedH = 300
	// maxRememberedSide 挡的是「文件被手改成 99999」以及多屏拼接出来的荒谬值。
	// 上限之内一律放过：4K 屏铺满就是 3840×2160，那种形状是要被记住的，不该被当成脏数据。
	maxRememberedSide = 16384
	// minGrab 是「至少还剩这么多像素能被点着」。标题条在窗口顶边，所以判据只看顶边那一条
	// 横线与虚拟屏幕的交集：只剩 1 像素可见的窗口等于看不见，而用户不会去拖一条看不见的边。
	minGrab = 80
)

// WindowGeometry 是一张窗的形状：左上角 + 宽高 + 有没有最大化。
//
// Maximised 单独记一格而不是从宽高反推：那四个数字在任何状态下都是「普通位置」（见
// placementRectFor），最大化这件事在矩形里看不见。缺了这一位，落地那一步会拿一张本该
// 铺满的窗去 SetWindowPos，用户下次开机看到的是自己放小的那个尺寸。
type WindowGeometry struct {
	X         int  `json:"x"`
	Y         int  `json:"y"`
	W         int  `json:"w"`
	H         int  `json:"h"`
	Maximised bool `json:"maximised"`
}

// VirtualScreen 是这台机器上所有显示器拼出来的那个外接矩形（含负坐标：主屏左边的副屏
// 坐标是负的，而把窗口拖到副屏正是这一格最常见的用法）。
//
// 它装的是「一块矩形」而不是「那块虚拟屏」这一件事：恢复路径还要用它带**单块显示器的可用
// 矩形**（见 fitRememberedInto），货币与坐标口径完全一样，所以不再另起一个同形结构。
type VirtualScreen struct {
	X int
	Y int
	W int
	H int
}

// sane 报这份形状本身是不是一个「还能用」的窗口。
//
// 最大化那一种只判尺寸：位置在这种形状上没有意义（它由工作区决定），所以不能因为它落在
// 负坐标就整份作废 —— 那会让「关机时开着最大化」的人第二天回到一个默认大小的窗。
func (g WindowGeometry) sane() bool {
	if g.W < minRememberedW || g.H < minRememberedH {
		return false
	}
	if g.W > maxRememberedSide || g.H > maxRememberedSide {
		return false
	}
	// 坐标也要有个边界：JSON 里写 1e18 会在 CreateWindow 那一刻变成说不清位置在哪的窗口。
	const maxCoord = 1 << 24
	if g.X < -maxCoord || g.X > maxCoord || g.Y < -maxCoord || g.Y > maxCoord {
		return false
	}
	return true
}

// reachableFrom 报这份形状还回不回得来 —— 判据是**顶边**与那块屏幕有没有足够的交集。
//
// 只判顶边不判整块矩形：底边被屏幕下沿切掉一截是正常用法（任务栏、贴底），而顶边没了就
// 没有标题条可拖，用户唯一的出路是杀进程。整块矩形都落在屏幕外同样回不来，那条也在这里判。
func (g WindowGeometry) reachableFrom(v VirtualScreen) bool {
	if v.W <= 0 || v.H <= 0 {
		// 屏幕读数拿不到（虚拟机、驱动还没起来）：宁可用默认值，也不要把窗口搬到一个谁也
		// 不知道存不存在的地方 —— 读不到时猜的方向只有保守那边可接受。
		return false
	}
	left, top := v.X, v.Y
	right, bottom := v.X+v.W, v.Y+v.H
	// 顶边那条横线 [x, x+w] 与 y 都要落在屏幕内，且至少还剩 minGrab 那么宽。
	if g.Y < top || g.Y >= bottom {
		return false
	}
	grab := g.W
	if g.X < left {
		grab -= left - g.X
	}
	if g.X+g.W > right {
		grab -= (g.X + g.W) - right
	}
	return grab >= minGrab
}

// fitToWorkArea 把**初始**宽高夹进主显示器的工作区，返回这一次该用的那对值。
//
// 为什么必须有这一夹：`clampSize` 只把尺寸往**下**限抬（Spec.Width 小于 minWidth 时抬到 minWidth），
// 一头 Upper 都没有。于是「初始尺寸比屏幕还大」那一种形状会原样递给 Wails，
// 而 Windows 的处理方式不是「等比缩到屏内」—— 实测（scratch/wailsdep/drive57.py）它把过大的
// 宽度夹到「整屏 + 一圈隐形边框」再按**工作区**居中，结果顶边落到屏幕外 29 物理像素：
// 无边框窗口的三枚窗口钮和品牌那条栏的上沿，第一次开机就看不见。那种坏法没有报错，用户唯一的
// 出路是去任务管理器杀进程，所以在**开窗之前**夹住比事后搬回来便宜得多。
//
// 【两套货币，这一条函数的正职就是把它们对齐】（2026-10-23 修，登记为待裁缺陷 Q1）
//   - w/h 是**逻辑**像素（96 DPI 那一档）。options.App.Width/Height 交给 Wails 之后，winc 在
//     SetSize 里按窗口自己的 DPI 放大成物理像素才贴给 MoveWindow（`ScaleWithDPI = pixels*dpi/96`，
//     v2.16 的 window.go:112 与 winc/controlbase.go:214 两处读过源码）；
//   - areaW/areaH 是**物理**像素：本进程被 wails 的 init 声明成 system-DPI-aware，
//     GetMonitorInfo 的工作区因此就是物理读数（实测见下面那条）。
//
// 直接拿 w 比 areaW 就是拿逻辑比物理，上限**松了 dpi/96 倍**。本机（2560x1600 @150%）量不出后果：
// 工作区物理 2560x1540、换算出的逻辑上限 1706x1026，默认 1280x860 两种算法都不夹。但 1920x1080
// 配 150% 那一档笔电是实打实的：默认 860 逻辑高换算成 1290 物理高，而**整块屏才 1080 物理高**，
// 旧判据看到的却是 860 < 工作区高（约 1014）⇒ 判它「放得下」，窗顶边被推到屏外两百多像素，
// 与 drive57 那一次同一种坏法、只是更狠。三枚窗口钮与品牌条的上沿看不见，且没有任何一处报错。
//
// 换算方向选**先向下取整**：先把上限换算成逻辑（`area*96/dpi`，向下取整）再夹，于是
// 「夹完的那个逻辑值 × dpi/96」恒 <= area —— Wails 那一头也是截断除法，两边都往小偏。
// 反向做法（把 w 换成物理再比、结果再除回来）要截断两次，会把窗做得比必要的更小一格。
// 这条恒等式由性质测试钉住，不许退化成「看着像换了单位」。
//
// 屏幕读数赢过 minWidth：工作区比下限还小时（远端桌面、虚拟机回 640x480），一个比 640 窄但
// 完整可见的窗口，好过一个 640 宽却被切掉头的那一个 —— 「看不见」永远比「小」严重。
// （Wails 自己那对 MinWidth/MinHeight 仍按逻辑贴，同一种货币混用另有其处，登记在案、这里不管。）
//
// 读数拿不到时**一个都不改**，两档各指一个方向：
//   - areaW/areaH <= 0（一块屏都没认出来）：不夹，宁可按原尺寸开窗，也不要因为一次失败的探测
//     把窗口弄成 0x0 那种更糟的形状；
//   - dpi <= 0：按 96 处理，也就是**退回不换算**（= 修之前那个偏松 dpi/96 倍的上限）。一次失败
//     的 DPI 探测不该把窗缩成一条缝，宁可留着旧行为 —— 旧行为只在「初始尺寸本来就比屏幕大」
//     那一种形状上才有后果，而那一档本来就归上面那条读数管。
func fitToWorkArea(w, h, areaW, areaH, dpi int) (int, int) {
	if areaW <= 0 || areaH <= 0 {
		return w, h
	}
	if dpi <= 0 {
		dpi = 96
	}
	if limitW := areaW * 96 / dpi; w > limitW {
		w = limitW
	}
	if limitH := areaH * 96 / dpi; h > limitH {
		h = limitH
	}
	return w, h
}

// fitRememberedInto 把**盘上记住的那一份**收进它此刻所在那块屏的可用矩形：只有装不下的那一类才动它。
//
// 与 fitToWorkArea 的分工不是重复，是两条入口各自的问题不同：那一条管「还没开窗，spec 里那对
// 初始宽高该不该小一点」（在 Wails 自己那一步之前，只有尺寸没有位置可言）；这一条管「一次
// SetWindowPos 要贴上去的那个矩形」，所以它既管尺寸也管位置。
//
// area 是**那份形状所在那块屏**去掉任务栏之后的矩形（绝对坐标，副屏在主屏右边时 X 是几千、
// 左边时负坐标都正常），不是主屏那一份。理由很具体：一份 3000x2000 的形状完全可能来自接了
// 4K 副屏的那台机器、且那张窗就停在副屏上；按主屏夹会把一张本来放得下的窗每天缩一次，
// 而按就近那块屏夹在同一天拔掉副屏之后才会真的夹。
//
// 这里的读数与盘上那份形状是**同一套货币**（都是物理像素）：应用进程调过 SetProcessDPIAware，
// 实测同一台 150% 机器上，进程外那份探针量到的主显示器工作区是 1707x1027，而按应用自己的视角
// 是 2560x1540；同一个窗口它量到的宽高与进程外量到的比值正好 1.5（scratch/dpicurrency 与
// scratch/wailsdep/drive60.py）。所以两边直接比，不需要换算 —— 但**外部**探针的读数不能直接
// 和盘上那份比，那是两套货币。
//
// 为什么放得下时必须**逐字节原样**返回：贴着一块屏的右边缘或下沿停放是日常用法（那种窗的顶边
// 还剩一大截可拖，reachableFrom 判它「回得来」是对的）。在这里顺手把坐标归零、把宽高撑满，
// 等于把「回到我放下的地方」改成「回到我觉得舒服的地方」—— 而那句承诺是本族唯一看得见的价值。
// 尺寸放得下、位置越出去那一半同样不改：那是同一个「停放」的形状，靠顶边那条栏拖回来是正常操作。
//
// 装不下时的顺序是先夹尺寸、再把矩形整体拉回屏内，两步都要做：只夹尺寸的话，一份
// 3000x2000@2000,1200 夹成 2560x1540 之后右下角仍在屏外（实测落地右下角 (1731,1091)，
// 见 scratch/wailsdep/drive58.py 那一格）。
//
// 读数拿不到（宽高 <=0）时**一个都不改**，与 fitToWorkArea 同一个方向：一次失败的探测不该把
// 用户放下的窗搬到谁都不知道在哪的地方。最大化那一种今天也归这里管了（盘上那四个数字自 #81
// 起是「还原之后该落在哪」那份普通矩形，见 placementRectFor 与 WindowGeometry.Maximised）。
func fitRememberedInto(g WindowGeometry, area VirtualScreen) WindowGeometry {
	if area.W <= 0 || area.H <= 0 {
		return g
	}
	if g.W <= area.W && g.H <= area.H {
		return g
	}
	if g.W > area.W {
		g.W = area.W
	}
	if g.H > area.H {
		g.H = area.H
	}
	if g.X+g.W > area.X+area.W {
		g.X = area.X + area.W - g.W
	}
	if g.X < area.X {
		g.X = area.X
	}
	if g.Y+g.H > area.Y+area.H {
		g.Y = area.Y + area.H - g.H
	}
	if g.Y < area.Y {
		g.Y = area.Y
	}
	return g
}

// placementRectFor 报「账本上那份 maximised=true 的形状，还原之后该落在哪一份普通矩形」。
//
// 这一格存在的理由是一次真机读数（scratch/t81/drive81.py）：窗被最大化之后，抄录协程原先拿
// GetWindowRect 量到的是**最大化那一刻的矩形再加 Win32 那圈隐形外沿**（在 2560x1600 的机器上
// 量到 2582x1562@-11,-11），于是盘上那四个数字把用户原先放下的 1200x840@180,135 整个顶掉了 ——
// 普通位置在数据结构里根本不存在。后果要到**下一次开机**才看得见：窗按账本回到最大化（对的），
// 而用户点「还原」那一下落在默认居中位（错的），等于这一族最贵的那句承诺「回到我放下的地方」
// 在最大化过的那一天起就作废。
//
// 采样那一头改成读窗口自己存的那份 normal 位置（GetWindowPlacement 的 rcNormalPosition，与
// 判据同一套物理像素货币），所以新账本里 maximised=true 时那四个数字仍然是普通位置；这一格
// 管的是**读到那份账本之后要不要动它**：
//   - 装不下就夹，用的必须是同一个 fitRememberedInto —— 这里再写一遍「怎么夹」就是两套判据，
//     迟早和普通那一记分叉；
//   - 那份矩形连 sane() 都过不了时回 false，调用方因此**一个字都不写**：窗停在系统给的位置，
//     还原那一下落在默认位。这比把一个说不清在哪的矩形钉进窗口的好位置里强。
//
// 旧账本（最大化矩形那一版写下的）会走到第一条：夹成那块屏的工作区，于是还原后是「铺满」，
// 而不是谁都不知道在哪 —— 一次开机就自愈成新口径。
func placementRectFor(g WindowGeometry, area VirtualScreen) (WindowGeometry, bool) {
	if !g.sane() {
		return WindowGeometry{}, false
	}
	return fitRememberedInto(g, area), true
}

// CenteredTopLeft 报把一张 w×h 的窗居中放进 area（一块工作区）时的左上角。
//
// 为什么住在纯函数这一侧：「居中怎么算」三平台都一样长，而「那块工作区有多大」只有带壳的
// 构建问得到（geometry_windows.go）。读数拿不到（宽高 <=0）回 false，调用方一个字都不动 ——
// 一次失败的探测不该把窗搬到谁都不知道在哪的地方，与本族其它读数同一个方向。
//
// 比工作区还大的窗夹回那块屏的左上角：一个负坐标的「居中位」比看得见糟得多。
func CenteredTopLeft(area VirtualScreen, w, h int) (x, y int, ok bool) {
	if area.W <= 0 || area.H <= 0 || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	x = area.X + (area.W-w)/2
	y = area.Y + (area.H-h)/2
	if x < area.X {
		x = area.X
	}
	if y < area.Y {
		y = area.Y
	}
	return x, y, true
}

// initialFillPercent 是「没有可用记忆时这张窗占多大一块工作区」。
//
// 九成这个数是两端夹出来的：铺满（100）等于替用户做了「最大化」那个决定，而这一族另有一条
// 最大化的账（WindowGeometry.Maximised），两个入口表达同一件事迟早分叉；再小一档（八成以下）
// 在 1366×768 那种笔记本上会把主界面那两栏（左画布 + 右对话）压到叠起来。九成在 1920×1080 的
// 工作区上是 1728×925，两栏都放得下，四周还留得出一条能看出「这是一张窗、可以拖」的边。
const initialFillPercent = 90

// InitialGeometry 报「没有可恢复的记忆时，这张窗第一次该多大、在哪」：主屏工作区的九成，居中。
//
// 为什么要这一格（2026-10-23 的裁定：双击就该看到合适的主界面）：一张按固定尺寸建出来的窗，
// 在 4K 上是桌面上的一小块、在 1366×768 上又几乎顶到边 —— 两种都不是「合适」，而跟着这块屏
// 走才是。它排在**恢复**之后：用户放下的那份形状永远赢过这个默认，否则「记住位置」这条承诺
// 在第一次改判之后就被自己人抹掉了。
//
// 两条边界各有其方向，都是「猜错只有保守那边可接受」：
//   - 工作区读数拿不到（宽高 <=0：虚拟机、驱动还没起来、断开的会话里那条 API 回过幻影桌面）
//     ⇒ ok=false，调用方一个字都不动，窗口留在 Wails 按 Spec.Width/Height 建出来并居中的那一份上；
//   - 九成算下来连 sane() 都过不了（工作区比 400×300 大不了多少）⇒ 同样 ok=false，
//     那一刻兜底尺寸（已被 fitToWorkArea 夹过）比算出来的这一份更可能看得见。
//
// 居中一律问 CenteredTopLeft，不自己再算一遍：两套居中算法迟早分叉，而分叉的表现是
// 「窗口偏一点点」这种没人会去报的坏。
//
// Maximised 恒为假：这一格给的是「普通窗」那一份形状，最大化是用户自己的动作，
// 这一族为它单独记一格（见 WindowGeometry.Maximised）。
func InitialGeometry(area VirtualScreen) (WindowGeometry, bool) {
	w, h := area.W*initialFillPercent/100, area.H*initialFillPercent/100
	x, y, ok := CenteredTopLeft(area, w, h)
	if !ok {
		return WindowGeometry{}, false
	}
	g := WindowGeometry{X: x, Y: y, W: w, H: h}
	if !g.sane() {
		return WindowGeometry{}, false
	}
	return g, true
}

// RestorePlan 是「这一次要不要把窗口搬到记住的那个位置」的答案。
//
// Apply 为假**包括**「没有文件」「文件坏了」「那份形状回不来」三种，也**不等于**「把它
// 改成默认位置」—— 而是「一句都不做，让 Wails 自己那套初始位置生效」。这一格必须留得下来：
// 初装那天没有可恢复的形状，如果此时按默认值去 SetPosition，窗口会从 Wails 的居中位被搬到
// 屏幕左上角，等于「记住位置」这件事反过来把第一次启动的形状弄坏了。
type RestorePlan struct {
	Apply    bool
	Geometry WindowGeometry
}

// planRestore 定这份计划。v 是此刻这块虚拟屏幕的读数（拿不到就给零值，见 reachableFrom）。
//
// 最大化那一种的位置与宽高**不由工作区决定**（自 #81 起）：盘上那四个数字是「还原之后该落在
// 哪」那份普通矩形，落地那一步除了 WindowMaximise 还要把它贴进系统的还原矩形（见
// placementRectFor），但**不往屏幕上贴** —— 屏幕上那一块仍归最大化状态管。
//
// 「由工作区决定」这一句是真的去量过的，而不是一句推测，因为它曾经指错过一个不存在的缺陷：
// 最大化时**外框**是「工作区外面再套一圈隐形边框」（实测 150% 机器上 外框=1721x1041@-7,-7 而
// 工作区=1707x1027@0,0），那一圈在普通窗口上是非客户区、被系统推到屏幕外，看着像溢出了一圈。
// 但它不是缺陷：无边框形状下 Wails 自己在 WM_NCCALCSIZE 里把客户区收成那块屏的工作区
// （v2.16 window.go 的 IsMaximised 那一支），量到的客户区是 1706x1026 —— 与工作台面差 1 物理
// 像素，页面一圈没被切掉。所以这一族**不**去接 WM_GETMINMAXINFO（系统预填的那两格本来就等于
// 工作区，接了是抄一遍同一个数），判据只看客户区，见 scratch/wailsdep/drive51.py。
func planRestore(saved WindowGeometry, found bool, v VirtualScreen) RestorePlan {
	if !found || !saved.sane() {
		return RestorePlan{}
	}
	if !saved.Maximised && !saved.reachableFrom(v) {
		return RestorePlan{}
	}
	return RestorePlan{Apply: true, Geometry: saved}
}

// GeometryFileOf 是这一族唯一的文件名出处：写的一方与读的一方各拼一遍字符串，
// 迟早分成两个文件，而表现是「记住了但下次开机没回来」—— 静默，且没人会去 ls 数据根。
//
// 根为空时回空串 = 整族不启用，而不是去拼一个 `/desktop-window.json`：那会把用户的
// 手感写进当前盘符的根目录（没有权限、且换一台机器就找不到），而"忘了窗口放哪儿"比
// 在 C 盘根留一份文件可接受得多。
func GeometryFileOf(rootDir string) string {
	rootDir = strings.TrimRight(rootDir, `/\`)
	if rootDir == "" {
		return ""
	}
	return rootDir + string(os.PathSeparator) + "desktop-window.json"
}

// 手工编辑过的 JSON 会把数字写成字符串（`"w": "1200"`），encoding/json 因此整份报错。
// 这一族的选择是**当成没有这份文件**，而不是尽力猜 —— 猜错的方向是窗口跑到屏幕外，
// 而那份文件本来就是可有可无的手感。

// LoadGeometry 读那份文件。第二个返回值是「有没有读到一份能用的」；读不到（文件不存在、
// JSON 坏掉、字段类型不对）一律回 false，不报错 —— 这一格没有任何一种失败值得打断开窗。
func LoadGeometry(path string) (WindowGeometry, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return WindowGeometry{}, false
	}
	var g WindowGeometry
	if err := json.Unmarshal(raw, &g); err != nil {
		return WindowGeometry{}, false
	}
	if !g.sane() {
		return WindowGeometry{}, false
	}
	return g, true
}

// SaveGeometry 写那份文件。先写临时名再 rename：进程被强杀的那一刻正好落在写的一半上，
// 留下的会是一份截断 JSON —— 那种文件下次读回来是「没有」，用户丢的只是这一次的记住，
// 但同一个文件如果留着半截并被别的工具当成完整数据读了，就不只是手感问题。
func SaveGeometry(path string, g WindowGeometry) error {
	if !g.sane() {
		return &os.PathError{Op: "write", Path: path, Err: errBadGeometry}
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	tmp := path + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// SameShape 报两份读数是不是同一张窗（轮询那边据此决定要不要动盘）。
//
// 逐字段比而不是比结构体相等：将来加字段（比如所属屏幕的序号）时，`a == b` 会跟着编译，
// 而新字段每轮都在变 ⇒ 每秒写一次盘，这正是要避免的那一种「安静地坏掉」。
func SameShape(a, b WindowGeometry) bool {
	return a.X == b.X && a.Y == b.Y && a.W == b.W && a.H == b.H && a.Maximised == b.Maximised
}
