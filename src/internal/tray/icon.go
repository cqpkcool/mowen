package tray

// 托盘图标的**形状**不在这里 —— 它和 PWA 安装图标、标签页 favicon、exe 文件图标是同一枚记号，
// 定义在 internal/brandmark。那四条路线此前各持一份形状（托盘是代码画的 #4A86E8 几何 M，
// 网页与安装图标是另一套手写的 #2F6FEB 字体 M），表现就是同一个应用在桌面上有四种样子。
// 收成一份之后：改记号只改 brandmark，资产由 cmd/genicons 从它重算，围栏逐格比对。
//
// 仍然按 DPI 现画、不读磁盘上的位图，理由没变：Windows 给托盘的尺寸是 16/20/24/32 里的某一个，
// 拿一张大图交给 shell 去缩放会糊，而糊掉的 M 在 150% 缩放下几乎认不出（见 trayIconSize）。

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
