package handler

// 登录项要带上「这个进程此刻正开着哪几张桌面脸」。
//
// 这一族此前漏的是最直白的一件事：登记项只钉了 `--rootDir` 与 `--port`，于是用户明明是在
// 原生窗口的菜单上、在托盘图标上点下「开机自启」的，下次开机起来的却是一个**没有窗口**的进程
// （写这一段时图标也不挂 —— #68 之后「不写开关就默认挂图标」，那句话就只剩窗口那一半成立）。
// 桌面形态恰好在开机那一刻消失，而屏幕上此刻的一切都说它开着。
//
// 三条用例的分工：第一条测 handler 把调用方给好的现值钉进 Entry 并落到给人核对的那一行；
// 第二条测「没有桌面脸时一字不变」（与开机那条命令行的默认同形 ⇒ 一个字也不钉；
// 注意同形不等于无头，Windows 上它开机仍挂着图标，判据在 app 包的 resolveTrayFlag）；
// 第三条测**默认装口**（真连 autostart 包的那一份）没有把它丢掉 —— 前两条吃的都是假口，
// 少了第三条，接线断在真口上时它们照样全绿。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/autostart"
)

// withShellFlags 给夹具 handler 换上一份「此刻开着的桌面脸」。
//
// 不新造一个构造器：那会有第二份夹具装配（exe / 数据根 / 假口）跟着长出来，
// 而两副夹具从中间分叉是这类测试最典型的失效方式（测的不再是线上那份形状）。
func withShellFlags(h *DesktopAutostartHandler, flags ...string) *DesktopAutostartHandler {
	h.shellFlags = flags
	return h
}

// TestAutostartRegistrationCarriesTheDesktopFaces 开着托盘与窗口时点下那一次开启，
// 登记命令行里必须真的带着这两个开关。
func TestAutostartRegistrationCarriesTheDesktopFaces(t *testing.T) {
	f := &fakeView{}
	h := withShellFlags(newAutostartHandler(t, 8080, f), "--tray", "--window")

	_, _, _, data := getAutostart(t, h)
	if len(f.gotEntries) == 0 {
		t.Fatal("没拿到传给 autostart 的 Entry")
	}
	got := strings.Join(f.gotEntries[0].Args, " ")
	// 端口与桌面开关是同一条登记项里的两件事，缺一件都不是用户点下的那一个东西。
	for _, want := range []string{"--port=8080", "--tray", "--window"} {
		if !strings.Contains(got, want) {
			t.Errorf("登记参数缺 %s：%q", want, got)
		}
	}
	// display 是给人核对的那一行，也是平台侧真正落地那一行的可读形状：
	// 只测 Args 不够 —— 那条链上任何一环把开关吞掉，Args 这层都还是绿的。
	display := data.Str("display")
	for _, want := range []string{"--tray", "--window"} {
		if !strings.Contains(display, want) {
			t.Errorf("display 里没有 %s（用户就在这一行里核对开机到底会跑什么）：%q", want, display)
		}
	}
	// 开关排在端口之后：登记项的既有形状是「exe --rootDir … --port …」，尾巴上追加不该插到中间
	// —— 那会让一条今天已登记着的行在只看端口的老脚本眼里换了位置。
	if i := strings.Index(display, "--port"); i > strings.Index(display, "--tray") {
		t.Errorf("开关插到了端口前面：%q", display)
	}
}

// TestAutostartWithoutDesktopFacesStaysHeadless 没开任何桌面脸时登记项一字不变。
func TestAutostartWithoutDesktopFacesStaysHeadless(t *testing.T) {
	f := &fakeView{}
	h := newAutostartHandler(t, 8080, f)
	getAutostart(t, h)
	got := strings.Join(f.gotEntries[0].Args, " ")
	if got != "--port=8080" {
		t.Errorf("无桌面脸时登记参数该只有端口，实际 %q", got)
	}
}

// TestAutostartDefaultViewKeepsTheArgs 默认装口（真连 autostart.CurrentEntry / BuildPlan 的那一份）
// 必须原样收下参数并把它建进登记项。
func TestAutostartDefaultViewKeepsTheArgs(t *testing.T) {
	e, err := defaultAutostartView().entry(`D:\mowen\data`, []string{"--port=8080", "--tray", "--window"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(e.Args, " ") != "--port=8080 --tray --window" {
		t.Errorf("默认装口改了登记参数：%v", e.Args)
	}
	if e.RootDir != `D:\mowen\data` {
		t.Errorf("数据根没照抄：%q", e.RootDir)
	}
	plan, err := autostart.BuildPlan(autostart.Target{GOOS: "windows", Home: `C:\Users\alen`}, e)
	if err != nil {
		t.Fatalf("带桌面开关的登记项建不出方案：%v", err)
	}
	for _, want := range []string{"--tray", "--window", "--port=8080"} {
		if !strings.Contains(plan.Content, want) {
			t.Errorf("落地的登记内容里没有 %s：%q", want, plan.Content)
		}
	}
}
