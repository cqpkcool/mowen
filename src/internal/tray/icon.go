package tray

// 托盘图标的**形状**不在这里 —— 它和 PWA 安装图标、标签页 favicon、exe 文件图标是同一枚记号，
// 定义在 internal/brandmark。那四条路线此前各持一份形状（托盘是代码画的 #4A86E8 几何 M，
// 网页与安装图标是另一套手写的 #2F6FEB 字体 M），表现就是同一个应用在桌面上有四种样子。
// 收成一份之后：改记号只改 brandmark，资产由 cmd/genicons 从它重算，围栏逐格比对。
//
// 托盘拿的是**字节**而不是位图：shell 那侧（LoadImage + LR_DEFAULTSIZE）只认 .ico 文件，
// 而 brandmark.EncodeICO 一次装进 16/20/24/32/48/64/128/256 八档，系统按当前 DPI 挑原生那一档 ——
// 缩放糊掉的那个 M 就此不再存在。这也是为什么本包不再按 DPI 现画：
// 八档在 onReady 里一次画好，之后只换那两串字节（见 tray_fyne_windows.go 的 icons 槽位）。

// AutostartNeedsAlert 把登录项现值折成「要不要挂角标」这一个判断。
//
// 单列成函数是因为它的**否定**同样重要：一切正常时不许挂角标。常驻的红色警示如果会误报，
// 用户三天之后就当它不存在了 —— 那时真出了漂移也没人再看它。
func AutostartNeedsAlert(a AutostartState) bool {
	if !a.Supported || !a.Registered {
		// 没开启不是故障，是用户的选择。
		return false
	}
	return !a.Matches || a.StaleExe
}
