package autostart

// Verdict 是「这个登录项现在开着没有、能不能开、开不了的话为什么」这一个问题的一份结论。
//
// 为什么要有这一份而不是各处自己折：同一个问题现在有**三个**问的人 ——
// 界面开关（GET /api/desktop/autostart）、命令行（--autostart=status）、系统托盘的菜单行与角标。
// 三处各写一遍 `supported && 理由为空` 的话，早晚会有一处漏掉「随机端口」那一支，
// 而它的表现是三块屏幕上同一件事给出三种说法：界面能点、CLI 说不予登记、托盘显示已启用。
//
// 所以判据只写在这里一次，三个入口都从这份结论说话。
type Verdict struct {
	Platform   string // 目标平台（windows / darwin / linux / …）
	Supported  bool   // 本平台有没有登录项这种形态
	Registered bool   // 现在登记着没有
	Matches    bool   // 登记内容与当前配置一致
	StaleExe   bool   // 登记指向的 exe 已不在盘上
	CanEnable  bool   // 此刻点「开启」是有意义的
	CanDisable bool   // 此刻点「关闭」是有意义的
	Reason     string // 不能开启时说实话；能开启时为空
	Location   string // 登记落在哪个文件/键
	Display    string // 给人看的那一行登记内容
	Hint       string // 该平台的手工兜底说明
	Summary    string // 一行结论（CLI 与界面共用措辞）
	ExePath    string // 当前进程的可执行文件
	RootDir    string // 数据根
	Port       int    // 此刻真在监听的端口；<=0 表示随机端口
}

// RandomPortReason 是「端口没定下来」那一句实话。
//
// 单独命名是因为随机端口登记的后果看不见：开机起来的是**另一个端口**，
// 而用户手里的图标、PWA 快捷方式都指向原来那个 —— 于是它变成一枚死图标，
// 而这恰恰是开机自启这项功能要消灭的东西。宁可不登记，也不制造死图标。
const RandomPortReason = "当前服务监听在随机端口上，登记了开机也不会指向同一个地址"

// NotPinnableNow 是「此刻这条值不值得登记」那一句，两个入口与 Judge 共用。
//
// 端口那一支单独收在这里：它是**宿主进程才知道**的条件（配置里写着 8080、实际飘到 8081，
// 或者干脆是随机端口），而漏掉这一支的后果看不见 —— 开机起来的是另一个端口，
// 用户手里的图标与 PWA 快捷方式全都点不开。
func NotPinnableNow(port int, exePath string) string {
	if port <= 0 {
		return RandomPortReason
	}
	return NotPinnable(exePath)
}

// Judge 把「本机现值」折成一份结论。port 必须是**此刻真在监听**的那个端口，
// 不是配置里的期望值 —— 端口被占而飘到别处的机器上，钉错端口等于登记一个没人听的口。
func Judge(t Target, e Entry, r Report, port int) Verdict {
	supported := Supported(t)
	reason := NotPinnableNow(port, e.ExePath)
	return Verdict{
		Platform:   t.GOOS,
		Supported:  supported,
		Registered: r.Registered,
		Matches:    r.Matches,
		StaleExe:   r.StaleExe,
		// 判据只管 enable：Reason 说的是「往后再登记的一条值不值」，而撤销永远值得 ——
		// 端口飘了、exe 是临时构建，恰恰是用户想把那条目摘掉的时候。
		CanEnable:  supported && reason == "",
		CanDisable: supported && r.Registered,
		Reason:     reason,
		Location:   r.Plan.Location,
		Display:    r.Plan.Display(),
		Hint:       r.Plan.Hint,
		Summary:    r.Describe(),
		ExePath:    e.ExePath,
		RootDir:    e.RootDir,
		Port:       port,
	}
}
