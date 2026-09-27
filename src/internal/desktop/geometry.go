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
// 停手之后多读十次窗口（一次一个 GetWindowRect 加一次查最小化，微秒级），换来的是
// 「挪完就走」那一段时间上的**确定性**，而不是运气。
func paceFor(quiet time.Duration) time.Duration {
	if quiet < geometryTrail {
		return geometryBusy
	}
	return geometryPoll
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
// Maximised 单独记一格而不是从宽高反推：最大化时读到的宽高是「工作区」那份尺寸，
// 拿它当普通尺寸存回去，还原那一刻窗口会比用户放下的样子小一圈（任务栏那条被算进去了），
// 而用户只会觉得「它自己缩回去了」。
type WindowGeometry struct {
	X         int  `json:"x"`
	Y         int  `json:"y"`
	W         int  `json:"w"`
	H         int  `json:"h"`
	Maximised bool `json:"maximised"`
}

// VirtualScreen 是这台机器上所有显示器拼出来的那个外接矩形（含负坐标：主屏左边的副屏
// 坐标是负的，而把窗口拖到副屏正是这一格最常见的用法）。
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
// 最大化那一种只要 Apply=true 就够了：它的位置与宽高由工作区决定，落地那一步只调
// WindowMaximise，不去搬也不去设尺寸 —— 用读来的那份宽高去贴一张最大化窗，还原那一刻会小一圈。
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
