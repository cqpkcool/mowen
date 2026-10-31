//go:build windows

package tray

// 自绘弹层 **Win32 那一半**的形状围栏（#99）。
//
// 为什么这一族只能是静态格（口径同 tray_fyne_shape_windows_test.go 顶上那一段）：每一条都要
// 一个真桌面会话才暴露，而本仓库所有测试一律不碰真通知区域。更要紧的是它们的失效表现
// 全都不是「测试里能看到的错」：
//   - 句柄清理顺序反了 → 别的线程往野句柄投消息，PostMessage 不报错，可能落进我们的 Wails 主窗
//     （现场：网页里莫名多了一次右键）；
//   - 区域对象双重释放 → GDI 句柄表被写坏，症状是「过一会儿桌面画不出东西」，没人会想起托盘；
//   - 混进绝对坐标 → 菜单只在从屏幕下沿往上弹那一格跑出屏幕；
//   - 每帧现造 GDI 对象漏删一格 → 攒几小时后整台机器的绘制开始失败。
//
// 判据层（颜色、度量、布局、命中、键盘导航）都不在这里 —— 那些住在没有构建约束的
// popup_style.go / popup_layout.go，有行为用例。这一份文件只该被按形状钉：它做决定之外的
// 那部分没有任何平台无关的测法。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const popupWindowsFile = "popup_windows.go"

// popupFuncBody 取剥完注释之后那一个函数（或方法）的体。与 shellFuncBody 同一手，
// 但报错要点名自己这一份文件：判据红的时候，读信息的人不该被指向另一个文件。
func popupFuncBody(t *testing.T, code, name string) string {
	t.Helper()
	i := strings.Index(code, "func "+name+"(")
	if i < 0 {
		t.Fatalf("%s 里找不到 %s：这一侧换了名字，判据要一起改", popupWindowsFile, name)
	}
	rest := code[i:]
	j := strings.Index(rest, "\n}")
	if j < 0 {
		t.Fatalf("%s 的 %s 认不出收尾", popupWindowsFile, name)
	}
	return rest[:j]
}

// TestPopupHandleIsClearedBeforeTheWindowDies 钉住收尾的顺序。
//
// closePopup（把 popupHWND 归零）必须排在 DestroyWindow **之前**。反过来的那一段窗口里，
// systray 那条线程可能读到一枚已经销毁的句柄并往里 PostMessage —— 那个调用既不报错也不解释，
// 消息可能落进**另一张同进程的窗**（我们的 Wails 主窗），现场是网页里莫名多了一次右键输入。
// 这一格是跨线程的那条唯一接缝，所以顺序、和「活跃状态一起清掉」两条都要钉。
func TestPopupHandleIsClearedBeforeTheWindowDies(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	fn := popupFuncBody(t, code, "showPopupMenu")
	deferAt := strings.Index(fn, "closePopup()")
	destroy := strings.Index(fn, "procDestroyWindow.Call")
	if deferAt < 0 || destroy < 0 {
		t.Fatalf("收尾里认不出 closePopup（%d）或 DestroyWindow（%d）：这条围栏没有落点了", deferAt, destroy)
	}
	if deferAt > destroy {
		t.Error("closePopup 排在 DestroyWindow 之后：那一段窗口里别的线程能拿到一枚野句柄并往里投消息")
	}
	if !strings.Contains(fn, "activePopup = nil") {
		t.Error("没清 activePopup：下一次弹层开始前，wndProc 还能摸到上一次那张状态表")
	}
	// 两样 GDI 收尾也在这一个 defer 里：分开写就会出现「有一条提前 return 的路径忘了收」。
	for _, need := range []string{"p.freeGDI()", "deleteObject(font)"} {
		if !strings.Contains(fn[deferAt:], need) {
			t.Errorf("收尾里没有 %s：漏一次就是每次右键漏一枚 GDI 对象，攒到的是整台机器画不出东西", need)
		}
	}
}

// TestPopupRegionIsDeletedOnlyOnFailure 钉住 SetWindowRgn 那枚区域对象的**所有权**。
//
// 文档写的是「成功则区域归窗口所有」。所以：
//   - 无条件删 = 双重释放（GDI 句柄表写坏，症状出现在别处）；
//   - 只在失败时删是对的，但那条失败分支不删就是每次右键漏一枚区域对象。
//
// 两种坏法都不报错，都只在跑久了之后以「桌面怪现象」的形式回来。
//
// 最后一格钉的是**紧邻关系**而不是「两句之间出现过 ret == 0」：后者拿「把删除移出 if 分支、
// 放在同一函数里更后面」这一刀骗得过去 —— 文字上仍然「在 SetWindowRgn 之后」、仍然「含
// ret == 0」，语义上却变成无条件删，也就是双重释放。
func TestPopupRegionIsDeletedOnlyOnFailure(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	fn := popupFuncBody(t, code, "showPopupWindow")
	if n := strings.Count(fn, "deleteObject(rgnRaw)"); n != 1 {
		t.Fatalf("deleteObject(rgnRaw) 出现 %d 次（应为 1）：两次就是双重释放，零次就是每次右键漏一枚", n)
	}
	cut := strings.Index(fn, "procSetWindowRgn.Call")
	if cut < 0 {
		t.Fatal("showPopupWindow 里不再调 SetWindowRgn：这条围栏没有落点了")
	}
	fail := strings.Index(fn[cut:], "ret == 0 {")
	if fail < 0 {
		t.Fatal("认不出「SetWindowRgn 失败」那一句的分支头：这一侧改了写法，判据要跟着改")
	}
	if next := strings.TrimLeft(fn[cut+fail+len("ret == 0 {"):], " \t\n\r"); !strings.HasPrefix(next, "deleteObject(rgnRaw)") {
		t.Errorf("失败分支里紧跟的第一句是 %q，应为 deleteObject(rgnRaw)：删的那一句一旦挪出这个分支就变成无条件删（双重释放）", firstLineOf(next))
	}
}

// firstLineOf 只取第一行，给上面那条错误信息用：整段余文能把人带偏到别的地方去。
func firstLineOf(s string) string {
	if i := strings.IndexAny(s, "\n\r"); i >= 0 {
		return s[:i]
	}
	return s
}

// TestPopupPositionsBeforeItShows 钉住露面那一串的四步顺序。
//
// 每一步反了都有一种确定的难看现场：
//   - ShowWindow 先于 SetWindowPos：菜单在默认位置（0,0）闪一下再跳过去；
//   - ShowWindow 先于 SetWindowRgn：看得见一次「没裁 → 裁上」的跳变（方角那一张菜单上是边缘
//     那一圈底色闪一下，圆角时代是角上闪一下，形状换了而这一格管的事没换）；
//   - SetCapture 排在 ShowWindow 之前：拿不到捕获，「点了菜单外面」那条收起路径就此失效，
//     只剩失焦那一格兜底（远程桌面里连那一格都不一定来）。
func TestPopupPositionsBeforeItShows(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	fn := popupFuncBody(t, code, "showPopupWindow")
	steps := []struct {
		needle string
		label  string
	}{
		{"procSetWindowPos.Call", "定位置"},
		{"procCreateRectRgn.Call", "造区域"},
		{"showWindow(hwnd, swShow)", "露面"},
		{"procSetCapture.Call", "捕获鼠标"},
	}
	prev := -1
	for _, s := range steps {
		at := strings.Index(fn, s.needle)
		if at < 0 {
			t.Fatalf("%s（%s）没找到：这一侧的步骤少了，判据要跟着改而不是留着当装饰", s.label, s.needle)
		}
		if at < prev {
			t.Errorf("%s 排在了上一步之前：%s→%s 这条序列反了就会闪一下", s.label, steps[0].label, s.label)
		}
		prev = at
	}
}

// TestPopupPaintNeverUsesAbsoluteCoordinates 钉住「坐标系只有一种」。
//
// 窗口自己从 (0,0) 起，行矩形在 layout.Rows[i].Top 里本来就是相对顶边的。绘制那一侧一旦
// 混进 Bounds.Top / Bounds.Left（绝对屏幕坐标），菜单就整体偏移一个屏幕高度 —— 而它只在
// 「从屏幕下沿往上弹」这一格看得见，开发机上一次都碰不到。
// 宽度与高度**可以**读（那是相对量），所以这里点名的只有那两条绝对沿。
func TestPopupPaintNeverUsesAbsoluteCoordinates(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	// 名单跟着绘制侧的函数走：drawCheck 随那枚勾一起删了（2026-10-12，微信形状），
	// 补上 paint —— 它现在只是转发，但「把偏移量算进 paint 里」正是这一格要拦的那一手。
	for _, name := range []string{"(p *popupState) draw", "(p *popupState) drawText", "(p *popupState) paint"} {
		fn := popupFuncBody(t, code, name)
		for _, banned := range []string{"Bounds.Top", "Bounds.Left"} {
			if strings.Contains(fn, banned) {
				t.Errorf("%s 里出现了 %s：绘制侧只该用客户端坐标，混进绝对坐标的表现是菜单跑出屏幕", name, banned)
			}
		}
	}
}

// TestPopupGDIObjectsAreBuiltOncePerPopup 钉住那四枚对象的生命周期。
//
// 一次鼠标移动就是一次整窗重画，一秒几十次。把 CreateSolidBrush/CreatePen 挪进 draw 的话，
// 漏删哪一格没人能发现，而发现的时候是「桌面画不出东西了」这种整台机器级别的故障 ——
// 用户正在看的那张菜单只是最后一个症状。所以：造在 newGDI、删在 freeGDI，画的那两帧只 select。
//
// 禁的两串都要：`procCreate*` 是直接调，`create*(` 是这一族自己的薄封装 —— 只禁前者的话，
// 「在 draw 里调用 createSolidBrush(...)」这一刀照样绿，而它造成的泄漏与直接调完全相同。
//
// 【造/删那两条为什么按「名字配对」数，而不是钉一个总数】2026-10-12 那张菜单换成微信形状时
// 勾两枚（一支笔 + 一枚笔刷）整删，表里从六枚掉到四枚。钉死「应为 6」的那一格当时只能跟着改数，
// 而改数正是它最坏的失效方式：有人**漏接**一枚新对象时，把 6 改成 5 就绿了，泄漏照旧。
// 现在钉的是「newGDI 里每一枚 p.xxx = create…() 都必须在 freeGDI 里被点名」，数量只当下限闸。
func TestPopupGDIObjectsAreBuiltOncePerPopup(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	for _, name := range []string{"(p *popupState) draw", "(p *popupState) drawText", "(p *popupState) paint"} {
		fn := popupFuncBody(t, code, name)
		for _, banned := range []string{
			"procCreateSolidBrush", "procCreatePen", "procCreateFont",
			"createSolidBrush(", "createPen(", "createPopupFont(",
		} {
			if strings.Contains(fn, banned) {
				t.Errorf("%s 里现造 %s：那是每帧一次的对象分配，漏删一格就是攒到桌面级故障才看得见", name, banned)
			}
		}
	}
	newGDI := popupFuncBody(t, code, "(p *popupState) newGDI")
	freeGDI := popupFuncBody(t, code, "(p *popupState) freeGDI")
	var made []string
	for _, line := range splitLines(newGDI) {
		m := gdiAssign.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		made = append(made, m[1])
		if !strings.Contains(freeGDI, "p."+m[1]) {
			t.Errorf("newGDI 造了 p.%s 而 freeGDI 没删它：一次右键漏一枚 GDI 对象，攒到的是整机绘制失败", m[1])
		}
	}
	if len(made) < 4 { // 微信形状那四枚：底、悬停、分隔线、描边。少一枚 = 这一格在检空集合
		t.Fatalf("newGDI 只认出 %d 枚 GDI 对象（弹层至少要 4 枚）：配对那条规矩自己失效了", len(made))
	}
}

// gdiAssign 认 newGDI 里「p.名字 = createSolidBrush(...)/createPen(...)」那一行，取出字段名。
var gdiAssign = regexp.MustCompile(`p\.([a-zA-Z]+)\s*=\s*create(SolidBrush|Pen)\(`)

// TestPopupMeasurementSkipsSeparatorText 钉住量字那一侧**不替分隔线量宽**。
//
// 为什么判据侧那一格（TestSeparatorTextWidthDoesNotWidenTheMenu）不够：它钉的是 layoutPopup
// 「不许拿分隔线的 TextW 参加宽度」，而分隔线的 TextW 是 measureEntries 量出来的 —— 这一侧改成
// 「分隔线也量」，判据那一侧看到的仍然是一条合法的输入（一个数字），整包测试照绿。
// 表现是菜单右边多一条空白，只有画出来才看得见。两处都得有格子，缺一处就是一条静默的分裂。
func TestPopupMeasurementSkipsSeparatorText(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	fn := popupFuncBody(t, code, "measureEntries")
	at := strings.Index(fn, "textWidth(")
	if at < 0 {
		t.Fatal("measureEntries 里不再调 textWidth：量字换地方了，这条围栏要跟着改口径")
	}
	guard := fn[:at]
	if !strings.Contains(guard, "Separator") {
		t.Errorf("量字那一句前面的把关里没有 Separator（%q）：分隔线被量出一个宽度，菜单右边就多一条空白", strings.TrimSpace(guard))
	}
}

// TestPopupMessageLoopExitsOnEveryReading 钉住 track() 的两个出口。
//
// GetMessage 返回 -1 通常意味着这张窗在中间被销毁了。只认 0 不认负数的话，循环会**继续转**：
// 一条不吃 CPU 也不放手的死循环，而它的表现是「托盘再也点不动」——那条协程正是弹层
// 与 perform 共用的那一条，它卡住之后连「退出」都点不到。
// 判据按源码那一行钉，不靠注释里那句「-1 也要退」。
func TestPopupMessageLoopExitsOnEveryReading(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	fn := popupFuncBody(t, code, "(p *popupState) track")
	if !strings.Contains(fn, "int16(r) < 0") {
		t.Error("track 不再单独判 GetMessage 的 -1：那种时候继续转是死循环，现场是托盘整个点不动")
	}
	if !strings.Contains(fn, "r == 0") {
		t.Error("track 不判 0（WM_QUIT）：菜单收不起来")
	}
	if strings.Count(fn, "return") < 1 {
		t.Error("track 里没有 return：那两个出口都只是说说")
	}
}

// TestPopupFinishIsIdempotentAndNeverEatsTheChoice 钉住 finish 那一句。
//
// 两次 finish 会在同一轮里前后脚到：点「退出」的那一刻我们先收到 LBUTTONUP（记下 id），
// 紧接着窗口失焦（wmKillFocus）。没有那道闸，第二次会把第一次的决定抹成空串 ——
// 表现是「我明明点中了退出，菜单没了，服务还在跑」，而这四个字是本族最贵的。
// 收起走的是 PostQuitMessage（投给**自己这条线程**的队列），不是直接改循环的格子。
func TestPopupFinishIsIdempotentAndNeverEatsTheChoice(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	fn := popupFuncBody(t, code, "(p *popupState) finish")
	if !strings.Contains(fn, "if p.done {") {
		t.Error("finish 不再幂等：紧随其后的那一次 wmKillFocus 会把用户选中的那一行抹掉")
	}
	guard := strings.Index(fn, "if p.done {")
	assign := strings.Index(fn, "p.chosen = chosen")
	if assign < guard {
		t.Error("写 chosen 排在幂等闸之前：那道闸形同虚设")
	}
	if !strings.Contains(fn, "procPostQuitMessage.Call") {
		t.Error("finish 没让那条消息循环收尾：track 会一直转，弹层协程再也接不到第二次右键")
	}
}

// TestPopupDoesNotEraseItsBackground 钉住 WM_ERASEBKGND 那一格回 1。
//
// 内容全在 WM_PAINT 里画。擦一次背景就会在**没被圆角裁掉的那一圈**上闪一块系统底色
// （默认是白），而这一轮要修的正是「托盘里那张白色的菜单」——把白底从 HMENU 赶出去，
// 又让 WM_ERASEBKGND 把它请回来，是这一族最像回退的回退。
func TestPopupDoesNotEraseItsBackground(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	fn := popupFuncBody(t, code, "popupWndProc")
	at := strings.Index(fn, "case wmEraseBkgnd:")
	if at < 0 {
		t.Fatal("popupWndProc 里不再处理 wmEraseBkgnd：那一格会走 DefWindowProc，于是每帧先擦一次系统底色")
	}
	seg := fn[at:]
	if next := strings.Index(seg[1:], "case "); next > 0 {
		seg = seg[:next+1]
	}
	if !strings.Contains(seg, "return 1") {
		t.Error("WM_ERASEBKGND 没有回 1：系统会替我们擦一次背景，菜单边缘闪白底")
	}
}

// ───────────────────── 常量名 ↔ 文档值（#100）─────────────────────

// win32ConstTable 是弹层用到的每一枚系统常量的**官方值**（Winuser.h），连同它在文档里的意思。
//
// 这张表与 popup_windows.go 里那份声明**独立**抄在本文件里：判据若从被检的那一份读值，
// 就等于让那份文件给自己作证。
//
// 【钉的是值，不是调用形状】DT_LEFT 恰好是零，所以「把 dtLeft 从那次 OR 里删掉」与留着它
// 完全等价 —— 等价变异钉不住，那种格子也就不写。真正会咬人的是**名字与值分家**：0x1 顶着
// dtLeft 这个名字，画出来是 DT_CENTER，仍然是一张深色、行高正确、看着挺整齐的菜单，
// 只有跟页面并排比才发现每一行都往中间挤（#100 的现场就是那张截图）。与 COLORREF 那枚字节序
// 同族：错了不响，而且错了也好看。
var win32ConstTable = []struct {
	name string
	want int64
	says string // 文档里这个名字是什么意思
}{
	{"wsPopup", 0x80000000, "WS_POPUP：无边框窗"},
	{"wsExTopmost", 0x00000008, "WS_EX_TOPMOST"},
	{"wsExTool", 0x00000080, "WS_EX_TOOLWINDOW：不进 Alt-Tab 也不占任务栏"},
	{"csVRedraw", 0x0001, "CS_VREDRAW：高度一变整窗重画"},
	{"csHRedraw", 0x0002, "CS_HREDRAW：宽度一变整窗重画"},
	{"swpNoSize", 0x0001, "SWP_NOSIZE"},
	{"swpShowWin", 0x0040, "SWP_SHOWWINDOW"},
	{"swShow", 5, "SW_SHOW"},
	{"wmPaint", 0x000F, "WM_PAINT"},
	{"wmEraseBkgnd", 0x0014, "WM_ERASEBKGND"},
	{"wmSetCursor", 0x0020, "WM_SETCURSOR：鼠标移动时**先于** WM_MOUSEMOVE 到达（#101 的光标那一格）"},
	{"wmMouseMove", 0x0200, "WM_MOUSEMOVE"},
	{"wmLButtonUp", 0x0202, "WM_LBUTTONUP"},
	{"wmRButtonDown", 0x0204, "WM_RBUTTONDOWN"},
	{"wmKeyDown", 0x0100, "WM_KEYDOWN"},
	{"wmKillFocus", 0x0008, "WM_KILLFOCUS"},
	{"wmAppDismiss", 0x8000, "WM_APP：区间起点，往上的那一段归应用自己"},
	{"vkEscape", 0x1B, "VK_ESCAPE"},
	{"vkReturn", 0x0D, "VK_RETURN"},
	{"vkUp", 0x26, "VK_UP"},
	{"vkDown", 0x28, "VK_DOWN"},
	{"htClient", 1, "HTCLIENT：WM_SETCURSOR 的 lParam 低 16 位里那个「落在客户区」的命中代码"},
	{"idcArrow", 32512, "IDC_ARROW（32513 是 IBeam、32514 是 Wait —— 编号差一是一枚完全不同的光标）"},
	{"idcHand", 32649, "IDC_HAND（32648 是 IDC_NO，那个「禁止」圆圈；这一枚差一就有确定的难看现场）"},
	{"dtLeft", 0x0000, "DT_LEFT（零值；0x1 是 DT_CENTER、0x2 是 DT_RIGHT）"},
	{"dtVCenter", 0x0004, "DT_VCENTER：须与 DT_SINGLELINE 同用"},
	{"dtSingleLine", 0x0020, "DT_SINGLELINE"},
	{"dtEndEllipsis", 0x8000, "DT_END_ELLIPSIS"},
	{"dtNoPrefix", 0x0800, "DT_NOPREFIX：不吃 `&` 助记符（0x400 是 DT_PATH_ELLIPSIS）"},
	{"transparent", 1, "TRANSPARENT（SetBkMode）"},
	{"nullPen", 8, "NULL_PEN"},
	{"nullBrush", 2, "NULL_BRUSH"},
	{"psSolid", 0, "PS_SOLID"},
	{"logPixelsX", 88, "GetDeviceCaps 的 LOGPIXELSX"},
	{"monitorNearest", 2, "MonitorFromPoint 的 MonitorNearest"},
	{"smXVirtualScreen", 76, "SM_XVIRTUALSCREEN"},
	{"smYVirtualScreen", 77, "SM_YVIRTUALSCREEN"},
	{"smCXVirtualScr", 78, "SM_CXVIRTUALSCREEN"},
	{"smCYVirtualScr", 79, "SM_CYVIRTUALSCREEN"},
	{"fwNormal", 400, "FW_NORMAL"},
	{"defaultCharset", 1, "DEFAULT_CHARSET"},
	{"outDefaultPrecis", 0, "OUT_DEFAULT_PRECIS"},
	{"clipDefaultPrecis", 0, "CLIP_DEFAULT_PRECIS"},
	{"antialiasedQuality", 3, "ANTIALIASED_QUALITY（4 是 CLEARTYPE）"},
	{"ffDontCare", 0, "FF_DONTCARE 与 DEFAULT_PITCH 都是零值"},
}

// popupConstNotFromWinuser 是本文件里**不来自系统头文件**的那几枚整数常量，各自另有出处。
// 空着也比「干脆不做反向检查」强：反向那一半管的是「新加一枚标志位而没人对过文档」。
//
// 2026-10-12 这张表清空：里面原来只有 popupCheckWidthCSS（勾的笔宽），它随那枚勾一起退场了。
// 留着空表而不是删掉整段：删了表，反向那一半就变成「每一枚都得进 Winuser 对照表」，
// 而将来必然会有自己定的数（行高倍数、度量档）落进这个文件。
var popupConstNotFromWinuser = map[string]string{}

// popupIntConsts 用 AST 读出本文件里所有「一枚名字 = 一个整数字面量」的包级常量。
//
// 走 AST 而不是正则扫文本（本仓库那条老规矩）：把 `dtLeft = 0x0000` 重排成同一块里的
// `dtLeft, dtVCenter = 0x0000, 0x0004` 那种写法，文本扫会**认不出这一枚常量**，于是这一格
// 静默变成「少检一枚」而不是红。
func popupIntConsts(t *testing.T) map[string]int64 {
	t.Helper()
	src, err := os.ReadFile(popupWindowsFile)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", popupWindowsFile, err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), popupWindowsFile, src, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", popupWindowsFile, err)
	}
	out := map[string]int64{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, sp := range gd.Specs {
			vs, ok := sp.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
				continue // 多名多值那一类本文件没有；有的时候这一格会退化成「少检一枚」，故另加体量闸
			}
			lit, ok := vs.Values[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.INT {
				continue // 字符串常量（popupWindowClass）不归这张表管
			}
			n, err := strconv.ParseInt(strings.ReplaceAll(lit.Value, "_", ""), 0, 64)
			if err != nil {
				t.Fatalf("%s 的字面量 %q 读不出整数：%v", vs.Names[0].Name, lit.Value, err)
			}
			out[vs.Names[0].Name] = n
		}
	}
	return out
}

// TestPopupWin32ConstantsMatchWinuser 逐枚把名字对到文档值，双向都查。
func TestPopupWin32ConstantsMatchWinuser(t *testing.T) {
	if len(win32ConstTable) < 44 {
		t.Fatalf("系统常量对照表只有 %d 行（弹层用到的有 40 多枚）：清单被删短了，剩下的照样全绿", len(win32ConstTable))
	}
	have := popupIntConsts(t)
	if len(have) < 44 {
		t.Fatalf("从 %s 只认出 %d 枚整数常量：读法失效了（换了声明形状？），这条围栏正在检一个空集合", popupWindowsFile, len(have))
	}
	tabled := make(map[string]bool, len(win32ConstTable))
	for _, c := range win32ConstTable {
		tabled[c.name] = true
		got, ok := have[c.name]
		if !ok {
			t.Errorf("%s 在对照表里，%s 里却认不出这一枚声明：改了名或挪了文件，这条系统规矩就没人对了", c.name, popupWindowsFile)
			continue
		}
		if got != c.want {
			t.Errorf("%s = %#x，而文档里它（%s）是 %#x：名字与值分家的表现不是报错，是一张「看着没问题」的菜单",
				c.name, got, c.says, c.want)
		}
	}
	// 反向：文件里每一枚整数常量都必须在对照表上，或在 allowlist 里说清它另有出处。
	for name := range have {
		if tabled[name] {
			continue
		}
		if _, ok := popupConstNotFromWinuser[name]; ok {
			continue // 出处写在 allowlist 那一句里，而不是干脆不做反向检查
		}
		t.Errorf("%s 没进系统常量对照表：新加一枚标志位而没人对过文档，正是 #100 那一格的来路（要么补表，要么进 allowlist 并写清出处）", name)
	}
}

// TestPopupTextRectStartsAtTheMeasuredTextX 钉住「量出来的文字起点真的被用上」。
//
// 纯判据侧有两条钉 TextX（其中一条还专门扫了非整档 DPI），但它们管不到执行侧：
// drawText 把矩形左边写成 `l.Bounds.Left` 或 `l.itemLeft()`，那两条照样全绿，而屏幕上文字
// 顶回了描边那一格。#100 那一格（值写着居中）撞的就是同一根线：**决定与执行之间没人接线，
// 判据层再准也只是装饰**。所以这里钉矩形两端与那一次调用的对齐标志。
//
// 名字里原来那枚「Gutter」是文字前那一栏图标留的宽，2026-10-12 微信形状之后它整族删了 ——
// 判据本身一个字没改：它钉的从来就是「左边等于 l.TextX 这个已算好的数」，而不是那个数的构成。
//
// dtVCenter 也在这一格里钉：它是**非零**标志，删掉就退成 DT_TOP（文字贴行顶），
// 与页面 `.ctx-item` 的 `align-items: center` 分家 —— 那条与 dtLeft 不同，不是等价变异。
func TestPopupTextRectStartsAtTheMeasuredTextX(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)
	fn := popupFuncBody(t, code, "(p *popupState) drawText")
	rect := fn[strings.Index(fn, "winRect{"):]
	if next := strings.Index(rect, "}"); next > 0 {
		rect = rect[:next]
	}
	for _, need := range []string{"Left: int32(l.TextX)", "Right: int32(l.itemRight())"} {
		if !strings.Contains(rect, need) {
			t.Errorf("文字矩形里没有 %s（矩形：%q）：起点或终点换了别处，纯判据那两条 TextX 就没人接了", need, rect)
		}
	}
	call := fn[strings.Index(fn, "procDrawText.Call"):]
	if !strings.Contains(call, "dtVCenter") {
		t.Error("那次 DrawText 没带 dtVCenter：文字会贴到行顶，而页面那一行是垂直居中的")
	}
}

// ───────────────────── 光标形状（#101，用户裁定 2026-10-08 整层手型）─────────────────────

// TestPopupCursorCoversTheWholeMenu 钉住「整张菜单里一律手型、菜单外箭头」在 Win32 这一侧
// 真的接上了线。
//
// 【为什么是整层】用户裁定：托盘右键菜单里鼠标一律手型。以前手型只跟可点行（hoverRow >= 0，
// #101 的形状），灰行/分隔线/留白是箭头；现在手型只问「点在不在菜单里」（hitRow 的 inside），
// 与高亮/点选（hoverRow）是两份决定 —— 压在灰行上是手型、点下去菜单保持打开（见 onLeftUp 的
// 注释），这一格如实记在这里，不假装「手型 = 能点」。
//
// 【为什么这一族只有静态格】决定本身（hitRow 的 inside）在 popup_layout.go，那边有行为用例；
// 这里钉的是「决定有没有被接到光标上」，而它的每一种坏法都不报错、且与「压根没写」长得一模一样：
//   - WM_SETCURSOR 里比较命中代码时漏掉低 16 位的截取：lParam 高位是那一点的屏幕坐标，
//     整值比较几乎永远不成立 → 光标恒为箭头（用户的原话只会是「没有手型」，没人会去查掩码）；
//   - 接管与否不靠 setCursor 的回答：设上了手型却又走 DefWindowProc，那边按类光标再设一次箭头，
//     两处抢同一格，谁赢取决于系统先派哪一条；
//   - setCursor 按可点行收窄（读 hoverRow 或 Selectable）：灰行/分隔线/留白退回箭头，
//     整层裁定落空 —— 而这一格在文本上与旧形状只差一个函数名；
//   - setCursor 改读 p.hover：WM_SETCURSOR 排在 WM_MOUSEMOVE **之前**（那张表里它自己就写着），
//     于是光标慢一行 —— 指针都移出菜单了，手型还挂在最后一行上；
//   - 忘了「那枚句柄取没取到」那道闸：LoadCursor 失败交回 0，而 SetCursor(0) 的意思是**隐藏光标**，
//     那张菜单看起来根本没有鼠标；
//   - 取句柄排在类登记之后：wndClassEx 那个 literal 读到的是 0，编译过、跑得动、类光标等于没设。
//
// 【为什么最后一格数的是「整份文件几处 SetCursor」】光标形状一旦有两个调用点，就有两个答案，
// 而页面那条 `cursor: pointer` 对的是哪一处再也说不清 —— #97 那批「两张脸」量的正是这个形状。
func TestPopupCursorCoversTheWholeMenu(t *testing.T) {
	code := codeTextOf(t, popupWindowsFile)

	fn := popupFuncBody(t, code, "popupWndProc")
	at := strings.Index(fn, "case wmSetCursor:")
	if at < 0 {
		t.Fatal("popupWndProc 里没有 WM_SETCURSOR 那一格：光标形状没人接管，菜单上永远是箭头")
	}
	seg := fn[at:]
	if next := strings.Index(seg[1:], "case "); next > 0 {
		seg = seg[:next+1]
	}
	// 命中代码只取 lParam 的**低 16 位**；整值比较会被高位的屏幕坐标带偏，且永不报错。
	for _, need := range []string{"uint16(lParam)", "htClient"} {
		if !strings.Contains(seg, need) {
			t.Errorf("WM_SETCURSOR 那一格里没有 %s：接管范围不再只限客户区（段：%q）", need, strings.TrimSpace(firstLineOf(seg)))
		}
	}
	hand := strings.Index(seg, "p.setCursor()")
	yes := strings.Index(seg, "return 1")
	if hand < 0 || yes < 0 {
		t.Fatalf("WM_SETCURSOR 里认不出 setCursor（%d）或 return 1（%d）：这一侧换了写法，判据要一起改", hand, yes)
	}
	if yes < hand {
		t.Error("WM_SETCURSOR 在真的设光标之前就先回了 TRUE：那一格宣告「光标归我们」却没设过任何东西")
	}
	if !strings.Contains(seg, "defWindowProc(") {
		t.Error("WM_SETCURSOR 没把没接管的那一路交回 DefWindowProc：那种时候光标谁都不设")
	}

	sc := popupFuncBody(t, code, "(p *popupState) setCursor")
	// 手型挂在「在不在菜单里」（hitRow 的 inside）上，不挂在「这一行可不可点」上：
	// 读 hoverRow/Selectable 就是按可点行收窄，灰行/分隔线/留白退回箭头，整层裁定落空。
	if !strings.Contains(sc, "hitRow(") {
		t.Error("setCursor 不问 hitRow：光标形状不再看「点在不在菜单里」，整层手型没有落点")
	}
	if !strings.Contains(sc, "inside") {
		t.Error("setCursor 没读 inside：行号与内外是两回事，只拿行号判，留白那一圈就还是箭头")
	}
	if strings.Contains(sc, "hoverRow(") || strings.Contains(sc, "Selectable") {
		t.Error("setCursor 又按可点行收窄（hoverRow/Selectable）：那是 #101 的旧形状，整层裁定落空")
	}
	// 默认箭头、框里才升级成手型 —— 反过来（默认手型）就是菜单外也手型，而窗外该由类光标给箭头。
	arrowAt := strings.Index(sc, "popupCursorArrow")
	handAt := strings.Index(sc, "popupCursorHand")
	if arrowAt < 0 || handAt < 0 {
		t.Fatalf("setCursor 里认不出箭头（%d）或手型（%d）：两枚形状少一枚", arrowAt, handAt)
	}
	if arrowAt > handAt {
		t.Error("setCursor 里手型排在箭头之前：默认形状变成了手型，菜单外也显示手型")
	}
	if strings.Contains(sc, "p.hover") {
		t.Error("setCursor 读的是上一帧的 p.hover：WM_SETCURSOR 排在 WM_MOUSEMOVE 之前，光标会慢一行")
	}
	if !strings.Contains(sc, "cursorPos()") {
		t.Error("setCursor 没有重新量光标位置：手型落在哪一行由别那一帧的位置决定")
	}
	if !strings.Contains(sc, "popupCursorHand != 0") {
		t.Error("没判手型那枚句柄取没取到：取不到时 SetCursor(0) 是**隐藏光标**，那张菜单看起来没有鼠标")
	}
	if !strings.Contains(sc, "return false") {
		t.Error("setCursor 没有「这次没接管」那条回答：wndProc 只能无条件回 TRUE")
	}
	if !strings.Contains(sc, "procSetCursor.Call(") {
		t.Error("setCursor 没有真的把光标递出去：那两枚句柄只是被读了一遍")
	}
	if n := strings.Count(code, "procSetCursor.Call("); n != 1 {
		t.Errorf("全文件有 %d 处 procSetCursor.Call（应为 1）：两处就是两个答案，页面那条 cursor: pointer 对上了哪一处再也说不清", n)
	}

	// 类光标：兜底那一枚必须是**箭头**，而且取句柄要排在 literal 之前。
	reg := popupFuncBody(t, code, "registerPopupClass")
	for _, need := range []string{"loadSystemCursor(idcArrow)", "loadSystemCursor(idcHand)"} {
		if !strings.Contains(reg, need) {
			t.Errorf("registerPopupClass 里没有 %s：只取一枚的话，另一种形状只在别的机器上静默失效", need)
		}
	}
	hcAt := strings.Index(reg, "HCursor:")
	if hcAt < 0 {
		t.Fatal("registerPopupClass 里没有 HCursor 那一格：窗口类不带光标，客户区之外那一圈由系统定")
	}
	if loadAt := strings.Index(reg, "loadSystemCursor(idcArrow)"); loadAt > hcAt {
		t.Error("取光标句柄排在 wndClassEx 那个 literal 之后：HCursor 读到的是 0，等于没设，而且编译照过")
	}
	if hcLine := firstLineOf(reg[hcAt:]); !strings.Contains(hcLine, "popupCursorArrow") {
		t.Errorf("类光标那一格是 %q，应为 popupCursorArrow：它是菜单之外那一圈与第一帧的兜底，窗里手型由 WM_SETCURSOR 那一格接管", hcLine)
	}

	// 高亮与点选仍读 hoverRow，光标读 hitRow 的 inside —— 三份里两份一份，不许再并回去；
	// 其中「点外面收起」那一条必须仍走 hitRow 的 inside。
	for _, name := range []string{"(p *popupState) onMove", "(p *popupState) onLeftUp"} {
		if !strings.Contains(popupFuncBody(t, code, name), "hoverRow(") {
			t.Errorf("%s 不读 hoverRow：高亮与点选分成了两份决定，能亮的行与能点的行各说各的", name)
		}
	}
	up := popupFuncBody(t, code, "(p *popupState) onLeftUp")
	if !strings.Contains(up, "hitRow(") {
		t.Error("onLeftUp 不再用 hitRow 判「点在了菜单外面」：那条收起路径会被 hoverRow 一起收窄——压在灰行上抬起也收起")
	}

	// 两枚系统光标不许进 GDI 收尾：LoadCursor 对 IDC_* 交回的是**系统共享**句柄。
	if strings.Contains(popupFuncBody(t, code, "(p *popupState) freeGDI"), "popupCursor") {
		t.Error("freeGDI 里删了那两枚光标：那是系统共享句柄，删它影响的是别的窗")
	}
	w := popupFuncBody(t, code, "loadSystemCursor")
	if !strings.Contains(w, "procLoadCursor.Call(0,") {
		t.Error("loadSystemCursor 的第一个参数不是 0：IDC_* 那一串编号走的是 hModule=NULL + MAKEINTRESOURCE 那条惯例")
	}
	if strings.Contains(w, "unsafe.Pointer(&id)") {
		t.Error("把编号当指针传给 LoadCursor：那个数**就是**句柄值，取地址读到的是一枚野指针")
	}
}
