package tray

import (
	"errors"
	"strings"
	"testing"
)

// 点击那一路的判据：一次点击 = 现读现判再接线，而且失败必须带着自己的名字。
//
// 这一段原本长在托盘 shell 的方法里、只在 Windows 上编译；收成平台无关的函数之后，
// 「菜单上写着能做、点下去什么都没有」这一族表现第一次变得可以在开发机上测穿。
// 三条各自有后果的口径：
//   - 刷新标志只有自启那一行该为真（写完必须回读，其余行没有可回读的东西）；
//   - 现值每次点击重读一次（缓存过的事实会在按下那一刻说假话，而这一族改的是开机行为）；
//   - 报失败时标题跟着错误走（「读不到服务状态」与「操作没有完成」是两件事）。

type clickBook struct {
	opened  []string
	browser []string
	wrote   []bool
	quitN   int
	stateN  int
	urls    []string // State 每次被叫到时该回哪个地址
	stateEr error
}

func (b *clickBook) deps() Deps {
	i := 0
	state := func() (State, error) {
		b.stateN++
		if b.stateEr != nil {
			return State{}, b.stateEr
		}
		st := readyState()
		if i < len(b.urls) {
			st.BaseURL = b.urls[i]
		}
		i++
		return st, nil
	}
	return Deps{
		State: state,
		Actions: Actions{
			OpenMain: func(url string) error {
				b.opened = append(b.opened, url)
				if len(b.opened) == 1 && b.stateEr == nil && strings.Contains(url, "boom") {
					return errors.New("浏览器起不来")
				}
				return nil
			},
			OpenInBrowser: func(url string) error {
				b.browser = append(b.browser, url)
				return nil
			},
			SetAutostart: func(on bool) error { b.wrote = append(b.wrote, on); return nil },
			Quit:         func() { b.quitN++ },
		},
	}
}

func TestInvokeRefreshOnlyForTheRowThatWritesBack(t *testing.T) {
	cases := []struct {
		id   string
		want bool
		why  string
	}{
		{IDAutostart, true, "SetAutostart 返回 nil 不等于登记真的落上了，菜单上的勾必须立刻回读现值"},
		{IDOpenMain, false, "带回界面不改变任何现值"},
		{IDOpenBrowser, false, "在浏览器里打开同样不改变任何现值"},
		{IDQuit, false, "这一行之后进程就没了"},
	}
	for _, tc := range cases {
		book := &clickBook{}
		d := book.deps()
		refresh, err := invoke(tc.id, d)
		if err != nil {
			t.Errorf("%s 这一步不该失败：%v", tc.id, err)
			continue
		}
		if refresh != tc.want {
			t.Errorf("%s 的刷新标志是 %v，应为 %v（%s）", tc.id, refresh, tc.want, tc.why)
		}
	}
}

// TestInvokeReReadsStateOnEveryClick 钉住「执行永远不用缓存」这条口径 ——
// 菜单是轮询刷的（一秒内的真话），所以点击这一步必须自己再读一次，
// 否则一秒的窗口期内服务起来/停掉，点下去的就是按旧现值决定的动作。
func TestInvokeReReadsStateOnEveryClick(t *testing.T) {
	book := &clickBook{urls: []string{"http://127.0.0.1:8421", "http://127.0.0.1:8422"}}
	d := book.deps()
	if _, err := invoke(IDOpenMain, d); err != nil {
		t.Fatalf("第一次点击失败：%v", err)
	}
	if _, err := invoke(IDOpenMain, d); err != nil {
		t.Fatalf("第二次点击失败：%v", err)
	}
	if book.stateN != 2 {
		t.Errorf("两次点击只读了 %d 份现值：点击那一路用上了别处的缓存", book.stateN)
	}
	if len(book.opened) != 2 || book.opened[1] != "http://127.0.0.1:8422" {
		t.Errorf("第二次打开用的地址是 %v，应为最新那一份（8422）", book.opened)
	}
}

// TestInvokeOpenBrowserUsesTheFreshAddress 那一行拿的也是**现值**里的地址，而且走的不是
// OpenMain 那条接线。
//
// 两条各有失效面：递旧地址 = 「浏览器打开的是昨天那个端口」；两行共用一条接线 = 菜单上写着
// 两件事、点哪一下都是同一件，而这一族新加的这张窗恰恰要求两者分得开（一行带回原生窗，
// 一行无论如何要浏览器）。
func TestInvokeOpenBrowserUsesTheFreshAddress(t *testing.T) {
	cb := &clickBook{urls: []string{"http://127.0.0.1:8441"}}
	d := cb.deps()
	if _, err := invoke(IDOpenBrowser, d); err != nil {
		t.Fatalf("浏览器这一行应能走通：%v", err)
	}
	if len(cb.browser) != 1 || cb.browser[0] != "http://127.0.0.1:8441" {
		t.Errorf("递给浏览器的地址是 %v，应为刚读到的那一份", cb.browser)
	}
	if len(cb.opened) != 0 {
		t.Errorf("浏览器那一行却走了 OpenMain 那条接线（%v）：菜单两行的分工在点击这一步就没了", cb.opened)
	}
}

func TestInvokeStateFailureNamesItself(t *testing.T) {
	sentinel := errors.New("端口还没定下来")
	book := &clickBook{stateEr: sentinel}
	d := book.deps()
	refresh, err := invoke(IDOpenMain, d)
	if err == nil {
		t.Fatal("读不到现值却报成功：菜单会照旧执行一个基于零值的动作")
	}
	if refresh {
		t.Error("失败了还要刷新：下一步会把同一个错误再走一遍")
	}
	if got := actionTitle(err); got != "读不到服务状态" {
		t.Errorf("标题是 %q：这句与「操作没有完成」是两件事，前者用户什么也不该做", got)
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("错误链被 actionError 截断了：%v", err)
	}
	if len(book.opened) != 0 {
		t.Errorf("读不到现值仍然执行了动作（%v）：拿零值凑一份事实", book.opened)
	}
}

func TestInvokeUnknownRowIsNeverSilent(t *testing.T) {
	for _, id := range []string{"nope", IDStatusLine} {
		book := &clickBook{}
		d := book.deps()
		refresh, err := invoke(id, d)
		if err == nil {
			t.Errorf("%q 按下去静默成功：菜单与分派对不上时没有任何痕迹", id)
			continue
		}
		if refresh {
			t.Errorf("%q 失败还要求刷新", id)
		}
		if got := actionTitle(err); got != "操作没有完成" {
			t.Errorf("%q 的标题是 %q：宿主自己的错不该借「读不到服务状态」那张面孔", id, got)
		}
	}
}

// TestActionTitleKeepsHostText 宿主动作失败时：标题给通用的，正文一个字都不许改。
// 吞掉原文的表现是「操作没有完成」后面什么都没有，用户与运维都无从下手。
func TestActionTitleKeepsHostText(t *testing.T) {
	book := &clickBook{urls: []string{"http://127.0.0.1:8441/boom"}}
	d := book.deps()
	_, err := invoke(IDOpenMain, d)
	if err == nil {
		t.Fatal("浏览器起不来却报成功")
	}
	if got := actionTitle(err); got != "操作没有完成" {
		t.Errorf("标题 %q 抢了宿主那句话的位置", got)
	}
	if !strings.Contains(err.Error(), "浏览器起不来") {
		t.Errorf("宿主那句话被丢了：%v", err)
	}
}

func TestReportUsesHostNotifyAndSurvivesNil(t *testing.T) {
	var got [2]string
	d := Deps{Notify: func(title, text string) { got = [2]string{title, text} }}
	d.report("读不到服务状态", "端口还没定下来")
	if got[0] != "读不到服务状态" || got[1] != "端口还没定下来" {
		t.Errorf("Notify 收到的不是那两段：%v", got)
	}

	// 没接 Notify 时不许 panic（那会让一次点击把整个服务带走），此时退化成写日志。
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		Deps{}.report("标题", "正文")
	}()
	if panicked != nil {
		t.Errorf("没接 Notify 时 report  panic 了：%v", panicked)
	}
}

// TestSnapshotOrZeroDoesNotLieAboutTheRow 取不到现值时给零值，而零值在菜单上画的是
// 一张灰着的菜单。这一格钉的不是那个函数，是它的**方向**：宁可灰掉可点行等服务回来，
// 不能把菜单清空（菜单清空 = 「没有这个功能」的假话，旧实现第一次读取失败留下的正是后者）。
func TestSnapshotOrZeroDoesNotLieAboutTheRow(t *testing.T) {
	st := Deps{State: func() (State, error) { return State{}, errors.New("读不到") }}.snapshotOrZero()
	if st.Serving || st.BaseURL != "" {
		t.Errorf("零值不该有任何现值：%+v", st)
	}
	items := BuildMenu(st)
	line := itemByID(items, IDOpenMain)
	if line.Enabled {
		t.Errorf("读不到现值时「打开主界面」还是可点的（%q）：应当灰着，而不是照旧执行一个基于零值的动作", line.Label)
	}
	if itemByID(items, IDQuit).Enabled != true {
		t.Error("退出那行不许跟着灰掉：服务读不到时它是用户唯一的出口")
	}
}
