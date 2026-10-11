package tray

// 图标上那一次左键的判据：它和菜单第一行**共用一条路**（invoke → Dispatch），只在最前面多问
// 一句「窗此刻看得见吗」。所以这一族要钉的不是「左键能隐藏」这一件事，而是那一句问话的
// 全部边界 —— 它什么时候成立、什么时候必须不成立、成立而没人接住时怎么响。
//
// 每一条都只在桌面上暴露：判据写反了，包测试与编译全绿，用户看到的是「按一下窗没了」或
// 「按一下什么都没发生」，而这两种都点不出报错。

import (
	"errors"
	"strings"
	"testing"
)

// bookkeeping 记「哪几件事真的发生了、各几次」，并且让可见性成一个可控的开关。
type bookkeeping struct {
	ran     map[string]int
	shown   func() bool
	hides   int
	hideErr error
	opened  string
}

func newBookkeeping(visible bool) *bookkeeping {
	b := &bookkeeping{ran: map[string]int{}, shown: func() bool { return visible }}
	return b
}

func (b *bookkeeping) actions() Actions {
	return Actions{
		OpenMain: func(url string) error {
			b.ran[IDOpenMain]++
			b.opened = url
			return nil
		},
		WindowVisible: b.shown,
		HideWindow: func() error {
			b.hides++
			return b.hideErr
		},
	}
}

func TestIconClickHidesASeenWindow(t *testing.T) {
	b := newBookkeeping(true)
	if err := Dispatch(IDIconClick, readyState(), b.actions()); err != nil {
		t.Fatalf("窗就摆在眼前时左键该把它收掉，实际报错：%v", err)
	}
	if b.hides != 1 {
		t.Errorf("隐藏被调了 %d 次，应为 1 次", b.hides)
	}
	if b.ran[IDOpenMain] != 0 {
		t.Errorf("隐藏那一下同时去开主界面了（%d 次）：一次点击做两件事，表现为窗闪一下又回来", b.ran[IDOpenMain])
	}
}

func TestIconClickOpensWhenNothingIsOnScreen(t *testing.T) {
	b := newBookkeeping(false)
	if err := Dispatch(IDIconClick, readyState(), b.actions()); err != nil {
		t.Fatalf("看不见窗时左键该走「打开主界面」那条路，实际报错：%v", err)
	}
	if b.hides != 0 {
		t.Errorf("窗本来就不在屏幕上，还去收它 %d 次", b.hides)
	}
	// 递出去的是**现值里那份地址**，与菜单第一行同一个口径：两处各拿一份地址的分手表现是
	// 「左键打开的是昨天那个端口」。
	if b.opened != readyState().BaseURL {
		t.Errorf("递给窗口/浏览器的是 %q，应为现值 %q", b.opened, readyState().BaseURL)
	}
}

// TestMenuRowNeverHides 钉住这一族里最容易被「顺手统一」的一条差别：菜单第一行的承诺是
// 「把界面带给你」，窗已经开着时再问一次可见性会把它读成「该收掉」——用户点「打开主界面」
// 却发现窗不见了。所以这一行**不许**碰 WindowVisible。
func TestMenuRowNeverHides(t *testing.T) {
	b := newBookkeeping(true)
	if err := Dispatch(IDOpenMain, readyState(), b.actions()); err != nil {
		t.Fatalf("菜单那一行报错：%v", err)
	}
	if b.hides != 0 {
		t.Errorf("点「打开主界面」却把窗收掉了 %d 次：可见性那句问话漏到了菜单行上", b.hides)
	}
	if b.ran[IDOpenMain] != 1 {
		t.Errorf("菜单那一行没走到 OpenMain（%d 次）", b.ran[IDOpenMain])
	}
}

func TestIconClickWithoutVisibilityProbeIsJustOpenMain(t *testing.T) {
	// 无壳构建：这两个口子都是 nil，左键必须与加这一族之前一字不差 —— 等于菜单第一行。
	b := newBookkeeping(true)
	acts := b.actions()
	acts.WindowVisible = nil
	if err := Dispatch(IDIconClick, readyState(), acts); err != nil {
		t.Fatalf("没接可见性探针时左键该退回打开主界面，实际报错：%v", err)
	}
	if b.hides != 0 || b.ran[IDOpenMain] != 1 {
		t.Errorf("隐藏 %d 次 / 打开 %d 次，应为 0 / 1", b.hides, b.ran[IDOpenMain])
	}
}

func TestIconClickMissingHideWiringNamesTheAction(t *testing.T) {
	b := newBookkeeping(true)
	acts := b.actions()
	acts.HideWindow = nil
	err := Dispatch(IDIconClick, readyState(), acts)
	if err == nil {
		t.Fatal("可见性说「窗在」、却没人能收它，这一下报的是成功：按下去没反应且无日志")
	}
	if !strings.Contains(err.Error(), "隐藏主界面") {
		t.Errorf("报错该点名是哪件事没接线：%v", err)
	}
}

func TestIconClickHideFailureIsNeverSilent(t *testing.T) {
	b := newBookkeeping(true)
	b.hideErr = errors.New("这一刻没有可收起的主窗口")
	err := Dispatch(IDIconClick, readyState(), b.actions())
	if err == nil || !strings.Contains(err.Error(), "没有可收起的主窗口") {
		t.Fatalf("隐藏失败必须原样递出去（宿主拿它去提示），实际：%v", err)
	}
}

func TestIconClickWithNoAddressStillReports(t *testing.T) {
	// 与 TestDispatchOpenMainNeedsAnAddress 同形，但这一条管的是左键那一路：窗不在、服务也没
	// 起来时，那一下必须说话，而不是悄悄什么都不做。
	b := newBookkeeping(false)
	st := readyState()
	st.Serving = false
	st.BaseURL = ""
	err := Dispatch(IDIconClick, st, b.actions())
	if err == nil || !strings.Contains(err.Error(), "没起") {
		t.Fatalf("服务没起来时左键该报错，实际：%v", err)
	}
	if b.hides != 0 {
		t.Errorf("没有地址还去动窗口：%d 次", b.hides)
	}
}
