//go:build windows

package tray

// #85 的行为用例：托盘每秒重取现值，读不到时那句话**只说一遍**，但一次重试都不少。
//
// 为什么这一族能写成行为测试、而第 4 维那族只能读盘文本：本文件只带 `windows` 约束，
// 它**在这台机器的测试二进制里**（`go test ./internal/tray` 就跑得到），而 refresh 失败那一支
// 一次都不碰 systray（apply 都没走到）⇒ 屏幕上不会多出图标，判据是真的在执行。
// 「测试里一个真桌面会话都不碰」那条口径仍然守着：成功那一支才要 systray，本文件不进去。
//
// cadence 是这条缺陷的量纲：trayRefreshEvery = 一秒。所以「每一拍重播同一句」买的不是
// 28,800 行/工作日（#84 那一族），是 86,400 行。

import (
	"errors"
	"strings"
	"testing"
)

// TestRefreshSaysTheSameFailureOnce 是缺陷本体：三拍同一个失败，只该说一遍。
func TestRefreshSaysTheSameFailureOnce(t *testing.T) {
	var notes []string
	boom := errors.New(`打开注册表 HKCU\Software\Microsoft\Windows\CurrentVersion\Run 失败: Access is denied.`)
	tr := &fyneTray{deps: Deps{
		State:  func() (State, error) { return State{}, boom },
		Notify: func(title, text string) { notes = append(notes, title+"\x00"+text) },
	}}
	for i := 0; i < 3; i++ {
		tr.refresh()
	}
	if len(notes) != 1 {
		t.Fatalf("三拍同一个失败报了 %d 遍（应为 1 遍）：一秒一拍，一天就是 %d 行同一句话", len(notes), 86400*len(notes)/3)
	}
	if !strings.HasPrefix(notes[0], "读不到服务状态\x00") {
		t.Errorf("报出来的是 %q：标题一丢，日志里只剩一串 error 文本，没人知道是哪一层读不到", notes[0])
	}
	if !strings.Contains(notes[0], "Access is denied") {
		t.Errorf("正文没带上原始那句：%q —— 「只掐重复」不是把原因也掐掉", notes[0])
	}
}

// TestRefreshSaysADifferentFailure 钉「同一句」判的是事实、不是次数：
// 换了一个原因就是新事实，值得再说一遍（用户换了机器、被拒的是另一个键，那是另一件事）。
// a→b→a 三遍都要说：中间那次「变过」把格子换了，最后那一次 a 相对的是 b，不是它自己。
func TestRefreshSaysADifferentFailure(t *testing.T) {
	errs := []error{
		errors.New("打开注册表 HKCU\\... 失败: Access is denied."),
		errors.New("读取注册表值 HKCU\\...\\Mowen 失败: The data is invalid."),
		errors.New("打开注册表 HKCU\\... 失败: Access is denied."),
	}
	var notes []string
	i := 0
	tr := &fyneTray{deps: Deps{
		State: func() (State, error) {
			e := errs[i]
			if i < len(errs)-1 {
				i++
			}
			return State{}, e
		},
		Notify: func(_, text string) { notes = append(notes, text) },
	}}
	for range errs {
		tr.refresh()
	}
	if len(notes) != 3 {
		t.Fatalf("a→b→a 只说了 %d 遍（应为 3 遍）：判据把「换了一个原因」也当成了重播", len(notes))
	}
}

// TestRefreshForgetLetsTheSameFailureSpeakAgain 钉「只掐重复」的下半句：不掐重试。
//
// 为什么这一格只能对着 sayOnce / forgetFailures 打、不能走 refresh：refresh 成功那一支要
// 走 apply，而 apply 要碰 systray（真建一张菜单）。测试里一个真桌面会话都不碰，所以
// 「读取恢复了」这件事在这里只能由它的下游 —— 格子被清空 —— 来证。
// 上面那条围栏钉的是「成功那一支确实叫了 forgetFailures」，两条合起来才是完整的一条链。
func TestRefreshForgetLetsTheSameFailureSpeakAgain(t *testing.T) {
	tr := &fyneTray{}
	fact := `打开注册表 HKCU\Software\Microsoft\Windows\CurrentVersion\Run 失败: Access is denied.`
	if !tr.sayOnce(fact) {
		t.Fatal("第一遍没说：这一条失败从一开始就没有出口")
	}
	if tr.sayOnce(fact) {
		t.Fatal("第二遍就说了：一秒一拍的重播没被掐住")
	}
	tr.forgetFailures()
	if !tr.sayOnce(fact) {
		t.Error("恢复过一次之后同样的失败不再说话：「坏了 → 好了 → 又坏」是两起事故，第二起值得一行")
	}
}

// TestRefreshFailureNoteIsGuardedByItsOwnLock 钉住那份格子的锁归属。
//
// 这一条的由来值得留着：我起初的判断是「refresh 只有 Run 循环那一条 goroutine 在调，
// 格子不用锁」，而 perform（点了自启那一行之后立刻重读）也调它 —— 两条 goroutine。
// 是这条围栏把那个前提打红的，所以它现在钉的是那个判断留下的三样后果，而不是一句「有一把锁」。
func TestRefreshFailureNoteIsGuardedByItsOwnLock(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	refresh := shellFuncBody(t, code, "(t *fyneTray) refresh")
	say := shellFuncBody(t, code, "(t *fyneTray) sayOnce")
	forget := shellFuncBody(t, code, "(t *fyneTray) forgetFailures")

	// 调用点是「为什么非锁不可」的那条事实。今天它是两处；若哪天只剩一处，说明点击那一条
	// 路径不再立刻重读，理由就变了 —— 报出来让人重新判，而不是顺手把锁留着当装饰。
	if n := strings.Count(code, "t.refresh()"); n < 2 {
		t.Errorf("refresh 的调用点只有 %d 处：格子「两条 goroutine 抢」这个前提不再成立，锁的口径要重判", n)
	}

	// 只有两处碰格子，且两处各自上锁；refresh 自己一个字都不碰 failNote。
	if n := strings.Count(refresh, "t.failNote"); n != 0 {
		t.Errorf("refresh 里直接读写 t.failNote %d 次：格子的锁归属一旦分叉，谁持有它就没人说得清", n)
	}
	if n := strings.Count(say, "t.failNote"); n != 2 {
		t.Errorf("sayOnce 里 t.failNote 出现 %d 次（应为 2：读一次、写完带回去）", n)
	}
	if n := strings.Count(forget, "t.failNote"); n != 1 {
		t.Errorf("forgetFailures 里 t.failNote 出现 %d 次（应为 1：清零）", n)
	}

	// 锁的规矩：读格子、写格子在锁内，把话交出去在锁外。
	lock := strings.Index(say, "t.noteMu.Lock()")
	ask := strings.Index(say, "refreshSays(t.failNote, fact)")
	back := strings.Index(say, "t.failNote = next")
	if lock < 0 || ask < 0 || back < 0 {
		t.Fatalf("sayOnce 的形状认不出（上锁=%d 问判据=%d 写回=%d）：接线换了写法，判据要一起改", lock, ask, back)
	}
	if lock > ask || ask > back {
		t.Error("sayOnce 里「上锁 → 问判据 → 写回」的顺序变了：格子会在没人持锁时被读走")
	}
	if !strings.Contains(say, "defer t.noteMu.Unlock()") {
		t.Error("sayOnce 没有 defer 放锁：锁在宿主闭包外面这一条是靠它守着的")
	}
	if strings.Contains(say, "t.deps.report(") {
		t.Error("report 被移进了持锁那一段：抱着 noteMu 走进宿主的 Notify（日志）是白锁住另一条 goroutine")
	}
	if strings.Contains(say, "t.mu.Lock()") || strings.Contains(refresh, "t.mu.Lock()") {
		t.Error("失败格子改用了 mu：mu 之内只许调 systray 的建表/改属性，这是第 4 维那族围栏钉死的")
	}
	if !strings.Contains(forget, "t.noteMu.Lock()") {
		t.Error("forgetFailures 没上锁就清格子：读取成功那一支与失败那一支会在同一份字符串上竞写")
	}
	// 成功之后要清：下一次再坏是另一起事故，必须重新说一次（这条是「只掐重复不掐重试」的下半句）。
	if !strings.Contains(refresh, "t.forgetFailures()") {
		t.Error("refresh 成功那一支不再清零：修好之后再坏一次会一个字都不说")
	}
	if !strings.Contains(refresh, "t.sayOnce(") {
		t.Error("refresh 的失败那一支绕过了格子：同一句话回到每秒重播")
	}
	// 判据本体只有一处调用：判据住在 refreshSays（无标签、有行为用例），这里只问一次。
	if n := strings.Count(code, "refreshSays("); n != 1 {
		t.Errorf("壳这一侧调用 refreshSays %d 次（应为 1）：判据被抄进第二处，两处会各自漂移", n)
	}
}
