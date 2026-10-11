package tray

// 菜单的**增量刷新**。
//
// 为什么需要这一层：旧的 Win32 实现是「用户右键那一刻现取现值、现搭一张 HMENU」，
// 所以菜单永远是那一刻的真话。换成 systray 之后这条路断了 —— 它的菜单是一张**先建好、
// 之后只能改属性**的原生菜单，而且在 Windows 上连「菜单即将弹出」这个时机都不给
// （库里的 TrayOpenedCh 只有 macOS 与 D-Bus 那两个实现会发，Windows 那侧一次都不发）。
// 于是只剩两个办法：按周期重取现值并写回、以及**只写真的变了的行**。
//
// 【#99 之后这一层管的是谁】屏幕上那张右键菜单现在是我们自己画的弹层，它在弹出那一刻现取现值
// （showPopup），不经过这一层。这一层继续维护的是 systray 那张**已经看不见**的菜单对象——
// 留着它不是因为还有人在屏幕上看，而是因为它的属性只能增量改、改错会崩掉宿主，而那一套规矩
// （下面 ①② 两条）今天仍然成立。删它是另一整族的事，判据、行为用例与那条 panic 的退路要一起走。
//
// 「只写真的变了的行」不是优化，是正确性：每次刷新都整张重建的话，
// ① shell 每次重登记会让通知区域重排（图标在别家之间跳位置），
// ② 更致命的是 systray 的 Remove 会 close 那一行的 ClickedCh，而它的 wndProc 是在
// 另一个线程上往那个 channel **非阻塞发送**——用户正好在那一瞬间点了一行，就是
// 「send on closed channel」的 panic，而 panic 在 shell 的回调线程上＝整个服务没掉。
// 所以这张表的判据是：形状（行数、分隔线位置、每行的 id）从第一次挂上之后**不许再变**，
// 变了的内容一律走 Edits。形状真需要变的时候（改 BuildMenu 的行列结构）撞的是这条围栏，
// 而不是别人机器上的一次随机崩溃。

// ItemEdit 是「把已经挂在屏幕上的第 Index 行改成这个样子」。
type ItemEdit struct {
	Index int
	Item  Item
}

// MenuPlan 是从「屏幕上那张」迁到 next 要做的事。
type MenuPlan struct {
	// Rebuild 为真表示**形状**对不上：唯一的出路是整张重建（只该发生在第一次挂上时）。
	Rebuild bool
	// Edits 只在 Rebuild 为假时有意义：那些内容真的变了的行，按下标给出。
	Edits []ItemEdit
}

// PlanMenu 比较两次菜单形状，返回要做的最小动作。纯函数，三个平台上都能测。
//
// prev 传 nil 表示「屏幕上还没有东西」⇒ Rebuild。分隔线不参与内容比较（它没有可改的属性）。
func PlanMenu(prev, next []Item) MenuPlan {
	if len(prev) != len(next) {
		return MenuPlan{Rebuild: true}
	}
	for i := range next {
		if prev[i].Separator != next[i].Separator || prev[i].ID != next[i].ID {
			return MenuPlan{Rebuild: true}
		}
	}
	var edits []ItemEdit
	for i, it := range next {
		if it.Separator {
			continue
		}
		p := prev[i]
		if p.Label != it.Label || p.Enabled != it.Enabled || p.Checked != it.Checked {
			edits = append(edits, ItemEdit{Index: i, Item: it})
		}
	}
	return MenuPlan{Edits: edits}
}
