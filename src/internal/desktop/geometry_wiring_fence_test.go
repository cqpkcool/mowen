package desktop

// 窗口形状这一族里「壳那一侧的接线」那半边判据（#47，#81 从 geometry_test.go 拆出）。
//
// 为什么单独一份文件：这里每一条读的都是**带标签实现**的源码文本
// （geometry_windows.go / desktop_windows.go 带 `windows && desktop` 构建约束，
// 无标签测试二进制里根本没有那两个文件，编译与包测试对它们一个字都说不）。
// 换成行为判据在这台机器上没有等价物 —— 一条删掉接线的改动会让包测试全绿、
// 台账全绿，只有真机上那个窗口不跳。读盘文本是这一层唯一的屏障，
// 所以它与「纯函数表驱动」那一半边分开摆：以后加判据时先问「这条能不能真的执行」，
// 不能就进这份文件。
//
// 代价也说清楚：这份文件里的格子是静态格，「整包测试全绿」对它一个字都没说，
// 台账里对应的那一族（O 族与 PR 族）静态格占比偏高。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// ── 壳那一侧的接线（读带标签的实现，无标签构建也能跑）──────────────

// TestGeometryAppliesBeforeTrackingStarts 钉住「搬窗口」排在「起抄录协程」之前，以及退出
// 序列真的等那份写盘回执。
//
// 两条各有其失效样子，而且都只在真机上看得见：
//   - 搬窗口排在起抄录之后：抄录协程记下的第一帧就是「还没搬」的那个位置，用户先看见一张
//     居中窗、再看见它自己跳走，而那一跳随后被当成用户的手动挪动写回盘 —— 「记住位置」
//     这件事的全部价值就是「它在我放下的地方」，那一下跳动正好把这件事说破；
//   - 不等回执：最后一次挪动落在「协程还在写、进程已经退」之间，表现同样是「刚摆好的那次
//     没记住」。等必须有上限（geometryStopWait），否则一次坏掉的写盘会拖住整个退出序列；
//   - 而起没起那条协程是要**问**的，不是假定的：它只在 OnStartup 真走到那一行时才起，两种退出
//     里它压根没跑（停止信号落在建窗口之前的那几百毫秒 / wails.Run 建窗口半路失败）。那时
//     geomDone 永远无人关 ⇒ 无条件等就是每次白等满上限（#83）。
//     这份文件只钉接线（谁问谁、按什么顺序），那一次等多久由
//     TestWaitTrackerReceiptOnlyWaitsWhenTheTrackerRan 真的跑出来量。
//
// 判据读盘上那份文件而不是编译进来的那一份：无标签构建里这个文件不存在于二进制，
// 没有第二处能拦（与本包 TestPendingQuitClosesTheAdoptPath 同一条口径）。
//
// 【这一格原先还钉第四条：搬窗口必须排在通知宿主之前】2026-10-07 之后那条通知没了 ——
// 交付的 exe 是 GUI 子系统，名下压根没有控制台，`Spec.OnReady` 连同它唯一的用途
// （藏掉那张黑窗）一起退场。顺序判据因此少一条腿，而留下来这三条自己就说得通：
// 抄录协程一开跑就在读窗口位置，所以搬窗口必须先发生。
func TestGeometryAppliesBeforeTrackingStarts(t *testing.T) {
	flat := collapse(desktopCode(t, "desktop_windows.go"))
	apply := strings.Index(flat, collapse("s.applyGeometry(ctx)"))
	mark := strings.Index(flat, collapse("s.geomTracking = true"))
	track := strings.Index(flat, collapse("go s.trackGeometry(ctx)"))
	if apply < 0 || mark < 0 || track < 0 {
		t.Fatalf("搬窗口的接线认不出：apply=%d 记下协程=%d track=%d", apply, mark, track)
	}
	// 「记下协程起了」必须夹在搬窗口与起协程**之间**：
	//   - 挪到 go 之后：Run 末尾可能读到「没起」，于是等最后一次写盘那条保险在退得最快的那一次
	//     里静默失效 —— 表现正是「刚摆好的那次没记住」；
	//   - 挪到 applyGeometry 之前（比如并进上面那段收上下文的锁里）：停止信号落在建窗口之前那
	//     一刀走的正是提前 return，那时协程根本不会起，标志却已经为真 ⇒ #83 那次空等原样回来。
	if !(apply < mark && mark < track) {
		t.Errorf("搬窗口/记下起了协程/起抄录三条不再按顺序（%d/%d/%d）", apply, mark, track)
	}
	for _, need := range []string{
		"geomStop:make(chanstruct{}),geomDone:make(chanstruct{})}",
		collapse("close(s.geomStop)"),
		collapse("started := s.geomTracking"),
		collapse("waitTrackerReceipt(s.geomDone, started, geometryStopWait)"),
		collapse("app.stopGeometryTracking()"),
		collapse("return runErr"),
	} {
		if !strings.Contains(flat, need) {
			t.Errorf("实现里少了 %q（去掉空白后应能整段读到）", need)
		}
	}
	// 两个通道必须**同时**建：只建一个的话 close(nil) panic 在退出路径上，
	// 而那条 panic 会吃掉后面整条收尾序列（服务不收尾、日志不 flush）。
	if strings.Contains(flat, "geomStop:make(chanstruct{})}") {
		t.Error("shell 只建了 geomStop 没建 geomDone：Run 末尾那一句会永远等不到回执")
	}
	// 等不等问的是那一份现值，不是当场再算一遍：递一个真的字面量进去，那条闸门就只是装饰
	// （而 Run 末尾读盘看着还是「有在等」）。
	if strings.Contains(flat, collapse("waitTrackerReceipt(s.geomDone, true")) {
		t.Error("waitTrackerReceipt 被硬编码成「一定起过」：#83 那次空等就回来了")
	}
}

// TestReceiptWaitIsBounded 钉住「等那份写盘回执」那一条 select 的两面都在。
//
// 为什么这一条只能钉文本、而上面那三格可以真跑：要抓的坏法是**把上限那一支整条删掉**，而那一种
// 坏在测试里就是让 select 永远等一个不会来的 close ⇒ 用例挂到 go test 的十分钟超时，顺带把整轮
// 台账一起拖住。所以「两支收口、没有 default」在这里按原文钉；「上限真的兜得住」由
// TestWaitTrackerReceiptOnlyWaitsWhenTheTrackerRan 第三格量 —— 那一格抓的是上限被换大，
// 那种坏法只是等得久一点，不会挂。
func TestReceiptWaitIsBounded(t *testing.T) {
	flat := collapse(desktopCode(t, "geometry.go"))
	head := collapse("func waitTrackerReceipt(done <-chan struct{}, started bool, limit time.Duration) {")
	at := strings.Index(flat, head)
	if at < 0 {
		// 空集自废：认不出函数头时下面每一条都无从可查，必须响，不能悄悄绿。
		t.Fatal("认不出 waitTrackerReceipt 的函数头：这一条判据扫到了空集")
	}
	body := flat[at+len(head):]
	if end := strings.Index(body, collapse("func ")); end >= 0 {
		body = body[:end] // 下一份文件级函数就是右边界
	}
	for _, need := range []string{
		collapse("if !started {\n\t\treturn\n\t}"),
		collapse("select {"),
		collapse("case <-done:"),
		collapse("case <-time.After(limit):"),
	} {
		if !strings.Contains(body, need) {
			t.Errorf("waitTrackerReceipt 里少了 %q：等回执那一条 select 不再两面收口", need)
		}
	}
	if strings.Contains(body, collapse("default:")) {
		t.Error("等回执那一条 select 多了 default：协程起了但还没来得及写的每一次退出都会当场放弃等待")
	}
}

// TestInitialWindowSizeGoesThroughTheWorkAreaClamp 钉住 #57 那两条接线：夹在**递给别人之前**，
// 而读工作区那条路不许换成「问自己所在会话」的那一条。
//
// 为什么文本判据非有不可：这两头一条在 tagged 实现里（不进任何测试二进制），一条只在
// 「初始尺寸真的比屏幕大」的那几种机器上才有后果（150% 缩放的 1920x1080、1366x768 的笔记本）。
// 本机 2560x1600 上把整条链删掉，包测试、真机复验与台账**全都照样绿** —— 表现是别人的电脑上
// 那个窗口没有顶边。所以这里钉三件事：
//  1. 顺序：两次 clampSize（下限）→ fitToWorkArea（上限）→ 才交给 options.App 的 Width/Height。
//     夹在赋值之后等于没夹（Wails 已经拿那份尺寸把窗建出来了），夹在 clampSize 之前会让
//     小屏上的结果被下限又抬回去、重新超出屏幕；
//  2. 上限那一步真的把**工作区**当输入，而不是整块虚拟屏幕 —— 后者含任务栏那一条，
//     等高的那次开窗会把顶边压在任务栏底下，等于把这一夹要救的那条栏又弄没一次；
//  3. 读数走 MonitorFromWindow(GetDesktopWindow()) + GetMonitorInfoW，且 cbSize 设了。
//     cbSize 漏设时 GetMonitorInfoW 一律回 FALSE、不报错，于是这一夹静默退化成「不夹」，
//     而那正是它存在的唯一理由（SystemParametersInfo 那一条答的是调用方所在会话的工作区，
//     断开的会话里它回过一张 640x480 的幻影桌面，见 scratch/winprobe 的读数对照）。
//  4. 换算系数是**现问**的（fitToWorkArea 收到 systemDPI()，而 systemDPI 走 GetDC+GetDeviceCaps）。
//     2026-10-23 之前这一夹缺的就是这一维：Spec 是逻辑像素、工作区是物理像素，直接一比
//     就把上限放大了 dpi/96 倍，本机 2560x1600@150% 上量不出后果、1920x1080@150% 上顶边出屏。
func TestInitialWindowSizeGoesThroughTheWorkAreaClamp(t *testing.T) {
	run := collapse(desktopCode(t, "desktop_windows.go"))
	lo, hi, use := strings.Index(run, collapse("width, _ := clampSize(spec.Width, minWidth)")),
		strings.Index(run, collapse("height, _ := clampSize(spec.Height, minHeight)")),
		strings.Index(run, collapse("width, height = fitToWorkArea(width, height, areaW, areaH, systemDPI())"))
	appW := strings.Index(run, collapse("Width: width,"))
	appH := strings.Index(run, collapse("Height: height,"))
	if lo < 0 || hi < 0 || use < 0 || appW < 0 || appH < 0 {
		t.Fatalf("接线认不出：下限 %d/%d 上限 %d 交给 Wails %d/%d", lo, hi, use, appW, appH)
	}
	if !(use > lo && use > hi) {
		t.Errorf("上限那一夹排到了下限之前（%d vs %d/%d）：小屏上结果会被 minWidth 又抬回屏幕外", use, lo, hi)
	}
	if !(use < appW && use < appH) {
		t.Errorf("上限那一夹排到了交给 Wails 之后（%d vs %d/%d）：窗已经按超限尺寸建好了", use, appW, appH)
	}

	// 工作区只读一次、在夹之前读：夹两遍会各问一次屏幕，中间那一刻换了显示器就是
	// 「宽按旧屏、高按新屏」那一种没人能复现的形状。
	if !strings.Contains(run, collapse("areaW, areaH := primaryWorkArea()")) {
		t.Error("Run 里没有读工作区那一步：上限那一夹拿到的是零值，等于没夹")
	}
	if strings.Count(run, collapse("primaryWorkArea()")) != 1 {
		t.Errorf("工作区被读了 %d 次：应当正好一次（见上）", strings.Count(run, collapse("primaryWorkArea()")))
	}
	// 换算系数必须是**现问**的，不许有第二个出处、更不许写死 150%。上面那条上限的 needle 已经
	// 要求 fitToWorkArea 收到 systemDPI()，这里钉它自己那一条读数路径：一旦有人把它换成
	// 一份常量或一份从别处抄来的 dpi，跨货币那一夹就又松回去了（Q1，2026-10-23 修的正是它）。
	geomDPI := collapse(desktopCode(t, "geometry_windows.go"))
	if n := strings.Count(geomDPI, collapse("func systemDPI() int {")); n != 1 {
		t.Errorf("systemDPI 定义了 %d 次（应当正好一处）：两套 dpi 读数就是两套货币", n)
	}
	for _, need := range []string{
		collapse("r, _, _ := procGetDeviceCaps.Call(hdc, logPixelsX)"),
		collapse("procGetDC.Call(0)"),
	} {
		if !strings.Contains(geomDPI, need) {
			t.Errorf("DPI 读数少了 %q：与本包注释引用的那条 GetDpiForWindow 通路脱钩，两套货币无从对齐", need)
		}
	}
	if strings.Contains(geomDPI, collapse("procGetDpiForWindow")) {
		t.Error("这里改去问 GetDpiForWindow：开窗之前没有句柄可问（见 systemDPI 的注释）")
	}

	// 下限只抬两次（一维一次），而且**全在上限那一夹之前**：夹完之后又抬一次下限，小屏
	// （工作区比 minWidth 还窄的远程桌面）上会把刚夹进去的尺寸重新顶出屏幕 —— 于是这一夹
	// 白做，而那正好是它要救的那一种机器。
	if n := strings.Count(run, collapse("clampSize(")); n != 2 {
		t.Errorf("clampSize 被用了 %d 次（应当正好 2 次，且都在上限那一夹之前）：夹完再抬下限会让小屏上的窗口重新超出", n)
	}

	// 读屏那三个函数（workAreaOfMonitor / primaryWorkArea / workAreaNear）连成一段来看：
	// MONITORINFO 那一步只许有**一个生产者**，两条问法（按桌面窗口问主屏、按一个点问就近那块屏）
	// 都从它走。切开看的话 cbSize 那个坑就会被抄成第二份 —— 而抄错的那一份不报错，只是读数永远拿不到。
	geom := collapse(desktopCode(t, "geometry_windows.go"))
	head := collapse("func workAreaOfMonitor(hmon uintptr) VirtualScreen {")
	at := strings.Index(geom, head)
	if at < 0 {
		t.Fatal("读 MONITORINFO 那个函数不见了（或改了名）：两条上限会一起退化成不夹")
	}
	body := geom[at:]
	if end := strings.Index(body, collapse("func applyGeometry")); end >= 0 {
		body = body[:end]
	}
	for _, need := range []string{
		collapse("mi := monitorInfo{cbSize: uint32(unsafe.Sizeof(monitorInfo{}))}"),
		collapse("procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi)))"),
		// 用的是 rcWork 而不是 rcMonitor：后者含任务栏那一条。
		collapse("X: int(mi.rcWork.Left)"),
		collapse("Y: int(mi.rcWork.Top)"),
		collapse("W: int(mi.rcWork.Right - mi.rcWork.Left)"),
		collapse("H: int(mi.rcWork.Bottom - mi.rcWork.Top)"),
		// 开窗之前那一条问主屏。
		collapse("desktop, _, _ := procGetDesktopWindow.Call()"),
		collapse("procMonitorFromWindow.Call(desktop, monitorDefaultToPrimary)"),
		// 恢复那一条问**那份形状所在那块屏**（副屏拔掉时回最近的一块）。
		collapse("procMonitorFromPoint.Call(uintptr(unsafe.Pointer(&pt)), monitorDefaultToNearest)"),
	} {
		if !strings.Contains(body, need) {
			t.Errorf("读屏那一段少了 %q（去掉空白后应能整段读到）", need)
		}
	}
	// 两处问法各自只许调用那一个生产者一次，而且不许有人绕过它自己抄 MONITORINFO。
	if n := strings.Count(body, collapse("workAreaOfMonitor(hmon)")); n != 2 {
		t.Errorf("workAreaOfMonitor 被调了 %d 次（两条问法各一次）：多了就是有人自己抄了一遍读屏", n)
	}
	if n := strings.Count(geom, collapse("monitorInfo{cbSize:")); n != 1 {
		t.Errorf("MONITORINFO 那份结构体被建了 %d 次（应当只有一处）：cbSize 那个坑就会被抄成第二份", n)
	}
	// 反向：那两条「看着也能用」的读数不许混进来 —— 一条含任务栏，一条问的是会话。
	for _, banned := range []string{
		collapse("smCXVirtual"), collapse("smCYVirtual"),
		collapse("SystemParametersInfo"), collapse("rcMonitor.Right"),
	} {
		if strings.Contains(body, banned) {
			t.Errorf("读屏那一段里出现了 %q：工作区既不能含任务栏，也不能问自己所在的那个会话", banned)
		}
	}
	// cbSize 漏设是这一族最难归因的一种坏：API 回 FALSE 而不报错，判据那头只看「<=0 就不夹」，
	// 于是整条上限静默失效。所以函数体里必须真有一句设它的（上面那条已含，这里再钉一次
	// 「设了才调用」的顺序，防止有人把 cbSize 挪到调用之后）。
	if strings.Index(body, collapse("cbSize:")) > strings.Index(body, collapse("procGetMonitorInfoW.Call")) {
		t.Error("cbSize 在 GetMonitorInfoW 调用之后才设：这一次调用会直接回 FALSE")
	}
	// 开窗之前那一条**不许**改用按点问的那一条：那一刻还没有任何位置输入，而夹初始尺寸要的
	// 就是「窗口会落在主屏」这个默认事实（两条各管一头，混用等于把两条判据都作废）。
	pHead := collapse("func primaryWorkArea() (int, int) {")
	pAt := strings.Index(geom, pHead)
	if pAt < 0 {
		t.Fatal("primaryWorkArea 不见了（或改了名）：开窗之前的那一夹没有上限读数可用")
	}
	pBody := geom[pAt:]
	if end := strings.Index(pBody[len(pHead):], "func"); end >= 0 {
		pBody = pBody[:len(pHead)+end]
	}
	if strings.Contains(pBody, collapse("procMonitorFromPoint")) {
		t.Error("primaryWorkArea 改用按点问屏了：开窗之前没有位置可问，那一条必须问主屏")
	}
	// 反过来也一样：恢复那一条不许退回按桌面窗口问主屏 —— 那张窗本来停在副屏上时，
	// 按主屏夹会把一张明明放得下的窗每天缩一次。
	aHead := collapse("func workAreaNear(x, y int) VirtualScreen {")
	aAt := strings.Index(geom, aHead)
	if aAt < 0 {
		t.Fatal("workAreaNear 不见了（或改了名）：恢复路径就没有「那份形状在哪块屏」这个读数")
	}
	aBody := geom[aAt:]
	if end := strings.Index(aBody[len(aHead):], "func"); end >= 0 {
		aBody = aBody[:len(aHead)+end]
	}
	if strings.Contains(aBody, collapse("procGetDesktopWindow")) ||
		strings.Contains(aBody, collapse("monitorDefaultToPrimary")) {
		t.Error("workAreaNear 又去问主屏了：副屏上那张放得下的窗会被每天缩一次")
	}
}

// TestRememberedShapeIsClampedBeforeItReachesWin32 钉住那一夹在恢复路径上的位置与形状。
//
// 三条都是只有真窗口才量得出来的坏法，所以读源码判（`desktopCode` 先剥注释，`collapse` 去空白）：
//   - 排在 SetWindowPos 之后：超限那份已经贴到窗上了，夹与不夹只改变了返回给抄录协程的数 ——
//     用户看到的就是 drive58 那一格（右下角在屏外）；
//   - 排在最大化那一支**之前**：那一种形状不往屏幕上贴（它只写系统的还原矩形，见下面那条
//     新围栏），所以屏幕上那一支的夹取必须在 !Maximised 那一支里 —— 排在一起会把一份本该
//     铺满的窗按普通尺寸贴上去；
//   - 用错那条读屏：按主屏夹会把停在副屏上的一张放得下的窗每天缩一次；按整块虚拟屏夹会把
//     任务栏那一条也算进上限（workAreaNear 与 primaryWorkArea 的分工见上一条围栏）。
func TestRememberedShapeIsClampedBeforeItReachesWin32(t *testing.T) {
	geom := collapse(desktopCode(t, "geometry_windows.go"))
	head := collapse("func (s *shell) applyGeometry(ctx context.Context) (WindowGeometry, bool) {")
	at := strings.Index(geom, head)
	if at < 0 {
		t.Fatal("认不出 applyGeometry 的函数头")
	}
	body := geom[at:]
	if end := strings.Index(body[len(head):], "func"); end >= 0 {
		body = body[:len(head)+end]
	}
	zoom := strings.Index(body, collapse("if g.Maximised {"))
	clamp := strings.Index(body, collapse("if fitted := fitRememberedInto(g, area); !SameShape(fitted, g) {"))
	near := strings.Index(body, collapse("area := workAreaNear(g.X, g.Y)"))
	move := strings.Index(body, collapse("if !setWindowRect(hwnd, g.X, g.Y, g.W, g.H) {"))
	if zoom < 0 || clamp < 0 || near < 0 || move < 0 {
		t.Fatalf("恢复路径那一夹的接线认不出：最大化=%d 问屏=%d 夹=%d 贴窗=%d", zoom, near, clamp, move)
	}
	if !(zoom < near && near < clamp && clamp < move) {
		t.Errorf("顺序不再是「最大化那一支 → 问屏 → 夹 → 贴窗」（%d/%d/%d/%d）：夹在贴窗之后等于没夹，"+
			"夹在最大化之前会把那一种形状还原时小一圈", zoom, near, clamp, move)
	}
	for _, need := range []string{
		collapse("g = fitted"),
		// 夹过就要说一句：那是「我明明把它放在 4K 上，怎么自己缩了」唯一的解释（#48 同一条口径）。
		collapse("[desktop] 记住的形状比那块屏大"),
	} {
		if !strings.Contains(body, need) {
			t.Errorf("那一夹少了 %q", need)
		}
	}
	// 只许一处调用，而且不许借用开窗之前那一条：那一条只吃两个尺寸，用它就等于只夹尺寸不搬位置。
	if n := strings.Count(geom, collapse("fitRememberedInto(")); n != 1 {
		t.Errorf("fitRememberedInto 被用了 %d 次（恢复路径只有一处）：多出来的是不是绕过 plan 直接贴窗了", n)
	}
	if strings.Contains(body, collapse("fitToWorkArea(")) {
		t.Error("恢复路径用了 fitToWorkArea：那一条只管初始宽高，用它就等于右下角继续在屏外")
	}
	// 问屏的入参必须是**那份形状的位置**，不是 0,0，也不是当前窗口的位置（此刻窗还在上次落地的地方）。
	if !strings.Contains(body, collapse("workAreaNear(g.X, g.Y)")) {
		t.Error("workAreaNear 的入参不是那份形状的位置：问到的就不是它打算落的那块屏")
	}
}

// TestMaximisedShapeLandsInTheRestoreSlot 是 #81 在带标签那一层的接线围栏。
//
// 这一格为什么必须是文本判据：那个文件带 `windows && desktop`，不进任何一份测试二进制，而
// 它错了的表现（点「还原」落在默认居中位）包测试量不到、真机也只有在那一天最大化过才看得见。
// 三件事各挡一种坏法：
//   - 最大化那一种**只写还原矩形，不往屏幕上贴**：顺序判据（先贴屏幕上就意味着窗被缩成普通尺寸）；
//   - 贴的必须是**夹过的那一份**（placed），不是账本原文（g）：老账本那份 2582x1562@-11,-11
//     会被原样钉进还原矩形，右下角在屏外，而这一族自己刚立的那条规矩（见 drive58）说不许；
//   - SetWindowPlacement 那一步**不许硬写 showCmd**：那一位是「此刻是最小化/最大化/普通」，
//     写成普通值会让一张正在最大化的窗当场缩回去 —— 用户看见的是窗口自己跳了一下，
//     而这一族的承诺是「我不动你屏幕上的东西」。
func TestMaximisedShapeLandsInTheRestoreSlot(t *testing.T) {
	geom := collapse(desktopCode(t, "geometry_windows.go"))
	head := collapse("func (s *shell) applyGeometry(ctx context.Context) (WindowGeometry, bool) {")
	at := strings.Index(geom, head)
	if at < 0 {
		t.Fatal("认不出 applyGeometry 的函数头")
	}
	body := geom[at:]
	if end := strings.Index(body[len(head):], "func"); end >= 0 {
		body = body[:len(head)+end]
	}
	zoom := strings.Index(body, collapse("wailsruntime.WindowMaximise(ctx)"))
	place := strings.Index(body, collapse("if placed, ok := placementRectFor(g, workAreaNear(g.X, g.Y)); ok {"))
	write := strings.Index(body, collapse("if hwnd == 0 || !setNormalRect(hwnd, placed.X, placed.Y, placed.W, placed.H) {"))
	move := strings.Index(body, collapse("if !setWindowRect(hwnd, g.X, g.Y, g.W, g.H) {"))
	if zoom < 0 || place < 0 || write < 0 || move < 0 {
		t.Fatalf("最大化那一支的接线认不出：最大化=%d 夹=%d 写还原矩形=%d 贴屏幕=%d", zoom, place, write, move)
	}
	if !(zoom < place && place < write && write < move) {
		t.Errorf("顺序不再是「最大化 → 夹 → 写还原矩形 → (普通那一支才)贴屏幕」（%d/%d/%d/%d）："+
			"写还原矩形排在 WindowMaximise 之前会被最大化那一步盖掉，写到屏幕上则窗直接被缩成普通尺寸",
			zoom, place, write, move)
	}
	// 没写进去要有一句日志：那是「我最大化过，怎么还原到别处去了」唯一的线索（#48 同一条口径）。
	if !strings.Contains(body, collapse("[desktop] 最大化那份还原矩形没写进去")) {
		t.Error("最大化那一种的还原矩形写失败时一句话都不说")
	}
	// setNormalRect 自己：先问后写，且只改 rcNormal。
	get := strings.Index(geom, collapse("procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))"))
	set := strings.Index(geom, collapse("procSetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))"))
	if get < 0 || set < 0 {
		t.Fatal("GetWindowPlacement / SetWindowPlacement 有一条不见了")
	}
	if strings.Contains(geom, collapse("wp.showCmd =")) {
		t.Error("setNormalRect 硬写了 showCmd：一张最大化的窗会在这一次调用里当场缩回去")
	}
	// 两处读 placement：normalRect 一次、setNormalRect 的「先问」一次。写只有一次。
	if n := strings.Count(geom, collapse("procGetWindowPlacement.Call")); n != 2 {
		t.Errorf("GetWindowPlacement 被调了 %d 次（读一次、写之前问一次），多出来的是有人绕过了 normalRect", n)
	}
	if n := strings.Count(geom, collapse("procSetWindowPlacement.Call")); n != 1 {
		t.Errorf("SetWindowPlacement 被调了 %d 次（只在写还原矩形那一步）", n)
	}
	// 采样那一头必须读还原矩形，而不是任何「此刻屏幕上」的读数。
	if !strings.Contains(geom, collapse("x, y, w, h, ok := normalRect(hwnd)")) {
		t.Error("currentGeometry 没在问还原矩形")
	}
}

// TestGeometryTracksWhileAliveAndNeverAtStop 抄录那条协程自己得收口：回执无条件关、
// 而**每一次读窗口都发生在窗口还活着的时候**。
//
// 「没给文件」那一种也要把 geomDone 关掉 —— Run 末尾等的是这份回执，不关的话每次退出都要
// 空等满 500ms，而那正好是这一族最难归因的一种红（表现为「关窗口之后进程慢半拍才走」）。
//
// 「停机那一刻不再读」这一条是本轮真机跑出来的（2026-09-27，scratch/wailsdep/drive47.py）：
// 旧形状是「geomStop 里补读一次再写」，而那一刻 wails.Run 已经返回、窗口已经销毁 ——
// Wails 读尺寸要按窗口 DPI 换算，已销毁句柄的 DPI 是 0，于是整数除零 panic 带走整个进程。
// 包测试永远演不出这一幕（没有窗口），所以它同时需要这条文本判据与那一跑真机读数。
func TestGeometryTracksWhileAliveAndNeverAtStop(t *testing.T) {
	code := collapse(desktopCode(t, "geometry_windows.go"))
	head := collapse("func (s *shell) trackGeometry(ctx context.Context) {")
	sampleHead := collapse("func (s *shell) sampleGeometry(ctx context.Context) (g WindowGeometry, ok bool) {")
	track, atSample := strings.Index(code, head), strings.Index(code, sampleHead)
	if track < 0 || atSample < 0 {
		t.Fatalf("认不出函数头：track=%d sample=%d", track, atSample)
	}
	// body 只取 trackGeometry 自己那一段。下一份文件级函数就是它的右边界 —— 不切这一刀，
	// sampleGeometry 与 currentGeometry 的函数体也算进来了，下面那条「不许直接读」必假红。
	body := code[track:atSample]
	if !strings.HasPrefix(body[len(head):], collapse("defer close(s.geomDone)")) {
		t.Errorf("trackGeometry 的第一句不是 defer close(geomDone)：早返回的那一条路会把回执吞掉")
	}
	for _, need := range []string{
		collapse("case <-s.geomStop:"),
		collapse("cur, ok := s.sampleGeometry(ctx)"),
		// 三道闸合成一条，而且顺序要紧：读不到 / 没变 / 不值得记，任何一条都不许动 last ——
		// last 不动就意味着下一次判的是「相对上一次记对的那一份变了没有」。
		collapse("if !ok || SameShape(cur, last) || !cur.sane() {"),
		collapse("SaveGeometry(s.spec.GeometryFile, cur)"),
		// 两档节奏：静止一秒、记下最后一笔之后按 200ms 追打一段。少了第二档，「拖完不到一秒
		// 就点关闭」那一种就永久丢一次挪动，而那正是这一族唯一看得见的价值。
		// 判据切档只许走 paceFor 这一句、而且要在 for 的后置语句上（写在分支里的话，
		// 「写失败」那一条会漏 —— 挪动发生了却没记上，下一拍已经退回慢档）；两档本身的意义
		// 由 TestPaceForKeepsTheFastTierForTheWholeTrail 在纯函数上判。
		collapse("moved := time.Now().Add(-geometryTrail)"),
		collapse("for wait := geometryPoll; ; wait = paceFor(time.Since(moved)) {"),
		collapse("case <-time.After(wait):"),
		collapse("last = cur"),
		collapse("moved = time.Now()"),
	} {
		if !strings.Contains(body, need) {
			t.Errorf("抄录协程里少了 %q", need)
		}
	}
	// last 只在**写成功**之后才前进：写在错误分支之前（或者把那条 continue 摘掉）的话，
	// 一次写盘失败就被记成「已经记过了」，之后再也不重试 —— 表现同样是「那次挪动没记住」。
	if !strings.Contains(body, collapse("continue")+"}"+collapse("last = cur")) {
		t.Error("last 不是紧跟在「写成功」之后前进的：写失败那一次会被当成已记账")
	}
	// 「刚刚动过」那个时刻只许在**写成功**之后前进。写在采样闸门那一条分支里（窗口明明安静着，
	// 每拍却都被当成刚动过）的话，追打窗口被无限延长、节奏再也回不到慢档 —— 而这条坏法在
	// paceFor 自己身上完全看不出来，所以只能钉住两处相邻：闸门那条必须是**光一条 continue**。
	if !strings.Contains(body, collapse("if !ok || SameShape(cur, last) || !cur.sane() {")+"continue}") {
		t.Error("采样闸门那条分支里除了 continue 还做了别的事：静止的窗口会被永久追着抄")
	}
	if !strings.Contains(body, collapse("last = cur")+collapse("moved = time.Now()")) {
		t.Error("moved 不是紧跟在 last = cur 之后前进的：记账时刻与写盘成功之间又分了家")
	}
	// geomStop 那一条分支里**一次都不许读窗口**。这不是风格问题，是真机量出来的事故：那一句
	// 跑在 wails.Run 返回之后，窗口已经销毁，而 Wails 读尺寸要按窗口 DPI 换算
	// （`winc.ScaleToDefaultDPI` = `pixels*96/GetDpiForWindow(hwnd)`，已销毁的句柄回 0）
	// ⇒ 整数除零 panic 在这条协程里 ⇒ 整个进程带着没跑完的收尾序列一起没了（退出码 2）。
	// 判据切分支自己那一段：轮询那一条读窗口是天经地义的，整段比会假红。
	stopAt := strings.Index(body, collapse("case <-s.geomStop:"))
	tickAt := strings.Index(body, collapse("case <-time.After(wait):"))
	if stopAt < 0 || tickAt <= stopAt {
		t.Fatalf("认不出 geomStop 与到点那一条的边界：stop=%d tick=%d", stopAt, tickAt)
	}
	if stopBranch := body[stopAt:tickAt]; strings.Contains(stopBranch, "Geometry(ctx)") {
		t.Error("geomStop 分支里还在读窗口：那一刻它已经销毁了，读一次就 panic 一次（退出码 2 + 收尾序列不跑）")
	}
	// 读形状只许走 sampleGeometry 那一条口。直接读 currentGeometry 的那一种坏法很安静：
	// 窗口缩在任务栏里时 Win32 的矩形是系统占位值 (-32000,-32000)，它过得了 sane()（那条判
	// 的是坐标上限，不是这种「藏起来」），于是占位坐标被记进盘上；下次开机 planRestore 认它
	// 「回不来」，连上一次真正放下的位置都一起丢了 —— 用户看到的是「记性还不如没有」。
	if strings.Contains(body, collapse("s.currentGeometry(ctx)")) {
		t.Error("trackGeometry 里直接读了 currentGeometry：绕过采样闸门的那一路会把占位坐标写盘")
	}
	sample := code[atSample:]
	// 兜 panic 那一句必须是**第一个** defer：判据按前缀走，写在两次读窗之后的 recover
	// 拦不到第一次读——那一句自己就会炸。
	if !strings.HasPrefix(sample[len(sampleHead):], collapse("defer func() {")) {
		t.Error("sampleGeometry 的第一句不是那个兜 panic 的 defer：窗口正在销毁时读到的那一次会带走整个进程")
	}
	for _, need := range []string{
		collapse("if recover() != nil {"),
		collapse("g, ok = WindowGeometry{}, false"),
		collapse("if wailsruntime.WindowIsMinimised(ctx) {"),
	} {
		if !strings.Contains(sample, need) {
			t.Errorf("采样闸门里少了 %q", need)
		}
	}
	if strings.Index(sample, collapse("defer func() {")) > strings.Index(sample, "wailsruntime.") {
		t.Error("recover 的 defer 排在了第一次读窗口之后：那次读自己就会 panic")
	}
	// 轮询用的度量必须做过符号绕回：uintptr 直接转 int 时，读不到（-1）会长成一块
	// 宽到离谱的屏幕，于是「该不该搬」那道闸门常开。
	if !strings.Contains(code, collapse("return int(int32(uint32(r)))")) {
		t.Error("GetSystemMetrics 的返回值没有按 32 位有符号绕回")
	}
}

// TestWriteFailureIsThrottledThroughThePureDecision 钉住 #84 的接线那半边：失败分支真的**问**
// 那份纯判据、问来的 say 真的括住了那句 WARN、说过之后真的记下、成功之后真的归零。
//
// 为什么这一格只能读盘文本：判据本体（saveFailureSays）住在无标签的 geometry.go 里，它的真值表
// 由 TestSaveFailureSaysOncePerShape 真的跑过；但「loop 有没有去问它」全在 geometry_windows.go，
// 那一份不进任何测试二进制。删掉闸门的坏法（把 Warnf 挪到 if 外面、或者根本不调判据）在包测试
// 与台账里都是一个字都说不，而它的表现是别人机器上的日志被同一句话埋掉。
//
// 反面对照（注释里出现同样的字不该打红）：下面那条「不许内联再写一遍」的判据读的是
// desktopCode 那份**先剥过注释**的文本，所以本文件与实现里的说明文字怎么写都不算；
// 只有真的写进代码才会红。这一格由台账 SF 族的 GREEN 格守着（改注释、判据必须不变红）。
func TestWriteFailureIsThrottledThroughThePureDecision(t *testing.T) {
	code := collapse(desktopCode(t, "geometry_windows.go"))
	head := collapse("func (s *shell) trackGeometry(ctx context.Context) {")
	next := collapse("func (s *shell) sampleGeometry(ctx context.Context) (g WindowGeometry, ok bool) {")
	at, atNext := strings.Index(code, head), strings.Index(code, next)
	if at < 0 || atNext <= at {
		// 空集自废：切不出那一段，下面每一条都无从可查，必须响，不能悄悄绿。
		t.Fatalf("认不出 trackGeometry 与它右边那份函数头的边界：track=%d sample=%d", at, atNext)
	}
	body := code[at+len(head) : atNext]
	for _, need := range []string{
		collapse("noted := WindowGeometry{}"),
		collapse("if say, next := saveFailureSays(noted, cur); say {"),
		collapse("noted = next"),
	} {
		if !strings.Contains(body, need) {
			t.Errorf("抄录协程里少了 %q", need)
		}
	}
	// 那句 WARN 必须在闸门**里面**，判据按相邻原文走：把 say 那一条闸门拆掉（无条件说）、
	// 或者把 Warnf 挪到 if 之外，都会立刻断在这里 —— 两种坏法的表现都是刷屏原样回来。
	gate := collapse("if say, next := saveFailureSays(noted, cur); say {") +
		collapse("noted = next") + collapse(`log.Warnf("[desktop] 窗口形状没存下来：%v", err)`)
	if !strings.Contains(body, gate) {
		t.Error("那句 WARN 没有紧跟在「问过判据、记下这一份」之后：节流闸门形同虚设（#84 的每秒一遍就是这么来的）")
	}
	// 这句话只许有一处出处：第二处一定绕过了判据（不然它就是多余的），而两处的说法迟早分叉。
	if n := strings.Count(body, collapse("窗口形状没存下来")); n != 1 {
		t.Errorf("「窗口形状没存下来」在抄录协程里有 %d 处出处：只许有被闸门括住的那一处", n)
	}
	// 成功之后必须归零，而且排在「记上这一笔」之后 —— 归零写进写失败那一支等于从没归零：
	// 盘一度可写、之后又坏掉的那一次（拔盘、别人占了文件）就该再说一遍，那是新事实。
	if !strings.Contains(body, collapse("last = cur")+collapse("moved = time.Now()")+collapse("noted = WindowGeometry{}")) {
		t.Error("写成功之后没把「已经为哪一份说过」归零：那句话以后再说就永远是重复，第二次故障会被静默")
	}
	// 节流只掐「说」，不掐「试」：失败分支仍然要 continue、last 仍然不前进。摘掉那一条 continue
	// 的话，一次写盘失败就被记成「已经记过了」，盘恢复可写之后也再也不会补上 —— 那比刷屏贵得多。
	if !strings.Contains(body, collapse("continue")+"}"+collapse("last = cur")) {
		t.Error("写失败那一条分支不再阻止记账：节流顺带把重试也掐了（挪动永久记不上）")
	}
	// 判据不许在这一侧再写一遍：内联的 SameShape(noted, cur) 编译得过、也能把上面每一条正向
	// 判据全喂饱（它本来就是从那里面抄来的），但从这一刻起有两套说法 —— 无标签那份的用例全绿，
	// 而带标签这一份从此没有任何测试二进制能跑它。
	if strings.Contains(body, collapse("SameShape(noted")) {
		t.Error("trackGeometry 里内联重写了节流判据：判据必须只住在 saveFailureSays 那一处")
	}
}

// TestNoMemoryFallsToTheInitialPlacement 钉住「没有可用记忆那一次真的去摆初始形状」这一整段接线。
//
// 为什么只有文本能钉：applyGeometry 住在带标签的文件里，未带标签的测试二进制压根不编译它，
// 而它要的是一张真窗（selfWindow / SetWindowPos）—— 纯判据那半边（InitialGeometry）已经在
// geometry_center_test.go 里有表了，这里钉的是**从判据到 Win32 那三行**：
//   - 放弃恢复那一条必须通向 applyInitialGeometry，而不是像 2026-10-23 之前那样「一个字都不动」
//     把 Wails 的固定尺寸留在屏幕上（用户那句「双击打开程序应该根据屏幕大小显示合适的主界面」
//     判的就是这一格；删掉 return 那一句的话四张表全绿，只有别人的 4K 上多一小块窗）；
//   - 摆的那一次必须是**一次** SetWindowPos 到位（与 hide/还原那几处同一口径），且不动 z 序；
//   - 读那块屏走 primaryWorkAreaScreen 这一个生产者：多一处读屏就多一处 cbSize 抄错的机会，
//     而抄错了不报错，只是读数永远拿不到（见上一条围栏里那个坑）。
//
// 三条反向判据各拦一种「悄悄回到旧形状」：账本没接线时跳过初始摆放（那一格与账本无关）、
// 初始摆放去用恢复那条夹取（fitRememberedInto 只管记住的那份）、以及 centerIfHidden 那族
// 整删之后又长回来（它会在每次左键点托盘时把用户放下的位置抹成居中）。
func TestNoMemoryFallsToTheInitialPlacement(t *testing.T) {
	src := desktopCode(t, "geometry_windows.go")
	run := collapse(src)

	// 一、恢复那一条的放弃分支通向初始摆放，且排在读账本之后（先问有没有记忆，再决定摆哪一份）。
	guard := strings.Index(run, collapse("if !plan.Apply {"))
	call := strings.Index(run, collapse("return s.applyInitialGeometry(log)"))
	read := strings.Index(run, collapse("plan := planRestore(saved, found, virtualScreen())"))
	if guard < 0 || call < 0 || read < 0 {
		t.Fatalf("放弃恢复那一段认不出：读账本=%d 守卫=%d 调用=%d", read, guard, call)
	}
	if !(read < guard && guard < call) {
		t.Errorf("顺序不对（读账本=%d 守卫=%d 调用=%d）：先摆后问等于把记住的位置当第二步", read, guard, call)
	}
	// 账本没接线只跳过读盘，不跳过摆放。
	if !strings.Contains(run, collapse(`if s.spec.GeometryFile != "" {`)) {
		t.Error("读账那一步不再看 GeometryFile 那一格：账本没接线时整条摆放会被一起跳过")
	}

	// 二、摆的那三行：判据 → 找窗 → 一次到位。
	body := shellFunc(t, src, "applyInitialGeometry")
	collapsed := collapse(body)
	for _, need := range []string{
		collapse("ini, ok := InitialGeometry(primaryWorkAreaScreen())"),
		collapse("hwnd := selfWindow()"),
		collapse("if !setWindowRect(hwnd, ini.X, ini.Y, ini.W, ini.H) {"),
	} {
		if !strings.Contains(collapsed, need) {
			t.Errorf("初始摆放少了 %q（去掉空白后应能整段读到）", need)
		}
	}
	// 三条退路都不许硬试：搬错地方比不搬糟糕得多。
	if n := strings.Count(collapsed, collapse("return WindowGeometry{}, false")); n != 3 {
		t.Errorf("初始摆放的放弃分支应当正好三条（判据回假、找不到窗、搬被拒），实得 %d 条", n)
	}
	// 反向：这一支不许借用恢复那条夹取，也不许写账本 —— 那份默认位不该被钉成永久记忆。
	for _, ban := range []string{collapse("fitRememberedInto("), collapse("SaveGeometry("), collapse("LoadGeometry(")} {
		if strings.Contains(collapsed, ban) {
			t.Errorf("applyInitialGeometry 里出现了 %s：初始那一份既不该借恢复那条夹取，也不该记账", ban)
		}
	}

	// 三、读那块屏只有一个生产者，且原点按 Windows 那条不变量填 0,0。
	if !strings.Contains(run, collapse("func primaryWorkAreaScreen() VirtualScreen {")) {
		t.Fatal("primaryWorkAreaScreen 不见了（或改了名）：初始摆放没有那块屏的读数可用")
	}
	pbody := collapse(shellFunc(t, src, "primaryWorkAreaScreen"))
	if !strings.Contains(pbody, collapse("w, h := primaryWorkArea()")) {
		t.Error("primaryWorkAreaScreen 不再走 primaryWorkArea()：读屏那一步又多了一个生产者，cbSize 那个坑就会被抄成第二份")
	}
	if !strings.Contains(pbody, collapse("return VirtualScreen{X: 0, Y: 0, W: w, H: h}")) {
		t.Error("primaryWorkAreaScreen 的原点不再填 0,0：主屏原点在 Windows 里恒为 (0,0)，填别的就是把居中算到别人屏上去")
	}
	// 这个生产者自己也只读一次屏：读两遍会各问一次，中间换了显示器就是「宽按旧屏、高按新屏」。
	if n := strings.Count(pbody, collapse("primaryWorkArea()")); n != 1 {
		t.Errorf("primaryWorkAreaScreen 里读了 %d 次工作区（应为 1）", n)
	}

	// 四、反向整族：centerIfHidden 已经随「建而不露面」一起删了（2026-10-23）。
	// 它回来一次，左键点托盘那一下就把用户放下的位置抹成居中，而且抄录协程会把这一跳记进盘上。
	if strings.Contains(run, collapse("centerIfHidden")) {
		t.Error("geometry_windows.go 里又出现了 centerIfHidden：那一族在 2026-10-23 已整删，居中现在只排在没有记忆那一次")
	}
}

// TestShellNeverBuildsAHiddenWindow 钉住「壳里不存在建一张不放上屏幕的窗」这一格，
// 以及运行期那一次收窗仍然有落点。
//
// 这一格的历史是**立/删/立/删**：2026-10-06 那次改判立起来过一整套 StartHidden 接线
// （托盘态默认建窗但先不上屏幕，点托盘「打开主界面」才带回来），2026-10-23 又整族删掉 ——
// 双击图标这个动作本身就是在说「把这个应用给我看」，而 StartHidden 的回答是「给你一枚
// 还要再点一次的图标」。所以判据现在是**反向**的：交给 Wails 的那份描述里不许再出现
// StartHidden，Spec 上也不许长出这一格（见 desktop.go 那侧的围栏）。
//
// 2026-09-29 收窄过的那半判据仍然成立：托盘图标上那一次左键要能把窗收掉（见 shell.hide），
// 那是一次**运行期**的隐藏，与「建窗时就没放上屏幕」是两件事。所以判据不是「整个文件里
// 不许出现 WindowHide」，而是「只许出现在 hide() 那一个函数体里，而且 Run 那一段一次都不许有」
// —— 起窗就先藏一次的旁路照样红，而用户按下去才藏的那一条路不会被误伤。
func TestShellNeverBuildsAHiddenWindow(t *testing.T) {
	src := desktopCode(t, "desktop_windows.go")
	run := collapse(src)
	appAt := strings.Index(run, collapse("wails.Run(&options.App{"))
	hideAt := strings.Index(run, collapse("HideWindowOnClose: spec.HideOnClose,"))
	if appAt < 0 || hideAt < 0 {
		t.Fatalf("交给 Wails 的那份描述认不出：Run=%d 关窗=%d", appAt, hideAt)
	}
	// HideWindowOnClose 必须挨在交给 Wails 的那份描述里：它是「这张窗什么时候在屏幕上露面」
	// 唯一还剩下的那一格，散到别处迟早与建窗那一刻分叉。
	if !(hideAt > appAt && hideAt-appAt < 200) {
		t.Errorf("HideWindowOnClose 没挨着写在交给 Wails 的那份描述里（%d/%d）", appAt, hideAt)
	}
	// 反向：建窗那一刻不许再有任何「先不上屏幕」的说法。两份文件都要问 —— 壳的实现是落点，
	// Spec 是那扇还开着的门（字段留着的话，下一次改判只要接一行就整族复活，而那一行没有围栏）。
	if strings.Contains(run, collapse("StartHidden")) {
		t.Error("desktop_windows.go 里又出现了 StartHidden：那一族在 2026-10-23 已整删")
	}
	if strings.Contains(collapse(desktopCode(t, "desktop.go")), collapse("StartHidden")) {
		t.Error("Spec 上又长出了 StartHidden：递给壳的描述里不该再有「建而不露面」这一格")
	}
	if n := strings.Count(run, collapse("WindowHide")); n != 1 {
		t.Errorf("desktop_windows.go 里 WindowHide 出现 %d 次（只许 hide() 那一次）：多出来的一次就是自建旁路", n)
	}
	runBody := shellFunc(t, src, "Run")
	if strings.Contains(collapse(runBody), collapse("WindowHide")) {
		t.Error("Run（起窗那一段）里出现了 WindowHide：起窗就先藏一次的旁路又回来了，那条路会闪一下")
	}
	if !strings.Contains(collapse(shellFunc(t, src, "hide")), collapse("WindowHide(ctx)")) {
		t.Error("WindowHide 不在 shell.hide 里：运行期那一次收窗没有落点，托盘左键那一下就是空的")
	}
}

// shellFunc 从已经剥掉注释、但**换行还在**的源码里切出一个函数体（按 `func 名字(` 或
// `func (x *T) 名字(` 起，到下一个顶格 `}` 止）。够用就行：本包的函数都是这个形状，
// 切不到就当场红，不会静默给一个空串。
//
// 传进来的必须是未 collapse 的那一份：切法靠两个「换行 + 顶格 }」的判据，而 collapse 把换行
// 全删了 —— 拿折叠过的文本进来，这两条永远认不出，函数会在 t.Fatalf 里红成「换了写法」。
func shellFunc(t *testing.T, code, name string) string {
	t.Helper()
	rx := regexp.MustCompile(`(?m)^func (?:\([^)]*\) )?` + regexp.QuoteMeta(name) + `\(`)
	loc := rx.FindStringIndex(code)
	if loc == nil {
		t.Fatalf("认不出函数 %s：判据的切法已经不对（换了写法要连同这里一起改）", name)
	}
	rest := code[loc[1]:]
	if end := strings.Index(rest, "\n}"); end >= 0 {
		return rest[:end]
	}
	t.Fatalf("函数 %s 找不到结尾的顶格 }", name)
	return ""
}

// desktopCode 读盘上那份带标签实现（判据只看代码，注释先剥掉）。
func desktopCode(t *testing.T, name string) string {
	t.Helper()
	rel := filepath.Join("internal", "desktop", name)
	raw, err := os.ReadFile(filepath.Join(srcRootOf(t), rel))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	return codeOnly(t, rel, string(raw))
}
