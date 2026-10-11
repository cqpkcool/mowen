package desktop

// 壳的纯逻辑层测试：任何平台都编译、都跑。
//
// 分成两层这件事本身是这个包能进仓库的前提 —— 窗口、注册表、原生菜单在 CI 里一个都碰不得
// （口径同开机自启那一族：一台机器只有一个 HKCU\...\Run，测试写它就是改开发机的开机行为）。
// 所以「三行菜单齐不齐、那一行该写什么话、灰不灰、有没有勾、没有 Runtime 时怎么判」
// 全部住在不依赖平台的这一层，也全部在这里被钉住。

import (
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/tray"
)

func baseSpec() Spec {
	return Spec{
		Title:  "mowen",
		URL:    "http://127.0.0.1:8080/",
		Width:  1200,
		Height: 800,
		State:  func() (tray.State, error) { return readyState(), nil },
		Actions: tray.Actions{
			SetAutostart: func(bool) error { return nil },
		},
	}
}

func readyState() tray.State {
	return tray.State{
		GOOS:    "windows",
		Serving: true,
		BaseURL: "http://127.0.0.1:8080",
		Port:    8080,
		Autostart: tray.AutostartState{
			Supported: true, CanEnable: true, CanDisable: true,
		},
	}
}

func TestSpecValidateRejectsUnusableWindow(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Spec)
		want   string
	}{
		{"空标题", func(s *Spec) { s.Title = "   " }, "标题为空"},
		{"没有地址", func(s *Spec) { s.URL = "" }, "没有给服务地址"},
		{"地址不是 http", func(s *Spec) { s.URL = "file:///D:/web/index.html" }, "只接受 http/https"},
		{"地址没有主机", func(s *Spec) { s.URL = "http:///x" }, "没有主机"},
		{"没接 State", func(s *Spec) { s.State = nil }, "State"},
		{"没接 SetAutostart", func(s *Spec) { s.Actions.SetAutostart = nil }, "SetAutostart"},
	}
	for _, c := range cases {
		sp := baseSpec()
		c.mutate(&sp)
		err := sp.Validate()
		if err == nil {
			t.Errorf("%s：Validate 放行了，后果是开出一个用户认不出/无处可去的窗口", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：报的是 %q，期望里面提到 %q", c.name, err.Error(), c.want)
		}
	}
	if err := baseSpec().Validate(); err != nil {
		t.Errorf("齐全的 Spec 被拒了：%v", err)
	}
}

// 三行必须齐全、顺序固定。这一条是「凡是 X 都要 Y」那类裁定的落点：
// 少一行不会报错，只会让用户以为桌面版比网页版少功能。
func TestMenuRowsCarriesTheThreeRuledItems(t *testing.T) {
	rows := MenuRows(readyState())
	var got []string
	for _, r := range rows {
		got = append(got, r.ID)
	}
	want := []string{tray.IDOpenMain, tray.IDAutostart, tray.IDQuit}
	if len(got) != len(want) {
		t.Fatalf("菜单有 %d 行 %v，应为恰好 %d 行 %v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 行是 %q，应为 %q", i+1, got[i], want[i])
		}
	}
}

// 开机自启那一行的四种现值必须原样透过来的 —— 窗口这边重新拼一份标签就是两份真相。
func TestMenuRowsEchoesTheAutostartVerdictFromTray(t *testing.T) {
	cases := []struct {
		name        string
		autostart   tray.AutostartState
		wantChecked bool
		wantEnabled bool
		wantLabel   string
	}{
		{
			name:        "已开启且指向正确",
			autostart:   tray.AutostartState{Supported: true, Registered: true, Matches: true, CanDisable: true},
			wantChecked: true, wantEnabled: true, wantLabel: "已开启",
		},
		{
			name:      "指向与当前配置不一致",
			autostart: tray.AutostartState{Supported: true, Registered: true, CanEnable: true},
			// 这一行的承诺是「点一下对齐」，所以它既是勾着的、也是可点的 —— 两个都得透传，
			// 否则用户看到一行灰着的勾选项，会以为开机自启已经没事了。
			wantChecked: true, wantEnabled: true, wantLabel: "不一致",
		},
		{
			name:        "未开启",
			autostart:   tray.AutostartState{Supported: true, CanEnable: true},
			wantEnabled: true, wantLabel: "未开启",
		},
		{
			name:        "本平台没有登录项",
			autostart:   tray.AutostartState{},
			wantEnabled: false, wantLabel: "本平台暂不支持",
		},
	}
	for _, c := range cases {
		st := readyState()
		st.Autostart = c.autostart
		rows := MenuRows(st)
		if len(rows) != 3 {
			t.Fatalf("%s：只有 %d 行", c.name, len(rows))
		}
		row := rows[1]
		if !strings.Contains(row.Label, c.wantLabel) {
			t.Errorf("%s：标签是 %q，应带着托盘给的那句 %q", c.name, row.Label, c.wantLabel)
		}
		if row.Checked != c.wantChecked {
			t.Errorf("%s：勾是 %v，应为 %v", c.name, row.Checked, c.wantChecked)
		}
		if row.Enabled != c.wantEnabled {
			t.Errorf("%s：可点是 %v，应为 %v（灰掉而不写原因，用户只会以为功能坏了）", c.name, row.Enabled, c.wantEnabled)
		}
	}
}

// 服务还没起来时「打开主界面」必须是灰的，而不是按下去弹「没有地址可打开」。
func TestMenuRowsGreysOpenMainBeforeServing(t *testing.T) {
	st := readyState()
	st.Serving = false
	st.BaseURL = ""
	rows := MenuRows(st)
	if rows[0].Enabled {
		t.Error("服务未就绪时「打开主界面」还是可点的：点下去只会得到一句报错，而那句话本来可以说在点击之前")
	}
}

// 模型里少一行时必须报错，不能安静地画一张少一块的菜单。
func TestMenuRowsFailsLoudlyWhenAnItemIsMissing(t *testing.T) {
	// 用 tray.BuildMenu 的真实输出反推判据落点：三行都在时不该报错（上面已证），
	// 这里证明的是 windowMenuRows 与模型同源 —— 若有人改名而没同步，这条会红。
	for _, id := range windowMenuRows {
		found := false
		for _, it := range tray.BuildMenu(readyState()) {
			if it.ID == id {
				found = true
			}
		}
		if !found {
			t.Errorf("windowMenuRows 点名的 %q 在 tray.BuildMenu 里已经不存在了：窗口菜单会静默少这一行", id)
		}
	}
}

func TestClampSizeKeepsWindowReadable(t *testing.T) {
	cases := []struct {
		in, min, want int
		adjusted      bool
	}{
		{0, minWidth, minWidth, true},
		{-40, minWidth, minWidth, true},
		{minWidth - 1, minWidth, minWidth, true},
		{1440, minWidth, 1440, false},
	}
	for _, c := range cases {
		got, adj := clampSize(c.in, c.min)
		if got != c.want || adj != c.adjusted {
			t.Errorf("clampSize(%d,%d) = (%d,%v)，应为 (%d,%v)", c.in, c.min, got, adj, c.want, c.adjusted)
		}
	}
}

// 没有 WebView2 Runtime 的机器是真实存在的（精简系统、LTSC、容器），
// 而这一族的失败模式是「后端进程因为缺一个浏览器组件而退出」——那是最坏的一种。
func TestWebView2Ready(t *testing.T) {
	probeFailed := errors.New("三个登记位置都没读到 pv")
	cases := []struct {
		name    string
		version string
		err     error
		wantErr bool
	}{
		{"正常版本串", "139.0.3405.125", nil, false},
		{"占位的未安装值", "0.0.0.0", nil, true},
		{"空串", "", nil, true},
		{"只有空格", "   ", nil, true},
		{"探针本身失败", "", probeFailed, true},
		{"探针失败但给了版本串", "1.2.3.4", probeFailed, true},
	}
	for _, c := range cases {
		err := webView2Ready(c.version, c.err)
		if c.wantErr {
			if err == nil {
				t.Errorf("%s：判成了可以开窗口", c.name)
				continue
			}
			if !errors.Is(err, ErrNoWebView2) {
				t.Errorf("%s：错误 %v 不是 ErrNoWebView2，调用方按哨兵降级会失手", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s：明明有 Runtime 却报 %v", c.name, err)
		}
	}
}

// 无边框形状告诉页面「该画自己的标题条」的那一段地址片段。
//
// 三条各有一种「静默坏了」的样子：非无边框时也给片段 → 原生标题栏下面多出一条假标题条；
// close 不随 HideOnClose 翻 → 只 `--window` 不 `--tray` 的机器上用户按下关闭钮，窗口不见了
// 而进程还活着（前端据此投的是 hide 而不是 quit）；片段不以 # 开头 → 拼到地址上就把服务
// 地址本身改坏了，页面落在一个 404 上。
func TestShellMarkerOnlyExistsWithoutAFrame(t *testing.T) {
	cases := []struct {
		name      string
		frameless bool
		hide      bool
		want      string
	}{
		{"原生边框：什么都不给", false, false, ""},
		{"原生边框 + 起了托盘：还是什么都不给", false, true, ""},
		{"无边框、没托盘：关闭就是退出", true, false, "#mowen-shell=1&close=quit"},
		{"无边框 + 托盘：关闭只是藏起来", true, true, "#mowen-shell=1&close=hide"},
	}
	for _, c := range cases {
		sp := baseSpec()
		sp.Frameless, sp.HideOnClose = c.frameless, c.hide
		if got := sp.shellMarker(); got != c.want {
			t.Errorf("%s：片段是 %q，应为 %q", c.name, got, c.want)
		}
	}
	// 片段必须能直接拼在服务地址后面：整串的问号只能来自服务地址自己。
	sp := baseSpec()
	sp.Frameless = true
	m := sp.shellMarker()
	if !strings.HasPrefix(m, "#") || strings.Contains(m, "?") {
		t.Errorf("壳标记不是纯片段（%q）：拼到服务地址上会改坏那一页要落的地址", m)
	}
}

// 换源之后驱动窗口的唯一凭据：页面所在那个源的**精确** origin。
//
// 少一位端口就是把闸门开给了同主机所有端口上的页面（本机任意进程都能拿一条
// http://127.0.0.1:<随便什么> 的页面往里投 drag / Q）；带通配符同理。所以这两条是判据，
// 不是顺手的一致性检查。
func TestBindingsOriginIsTheExactOriginOfTheServedURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://127.0.0.1:8080/", "http://127.0.0.1:8080"},
		{"http://127.0.0.1:8080/app/", "http://127.0.0.1:8080"},
		{"https://localhost:8443", "https://localhost:8443"},
		{"http://127.0.0.1:8080/#mowen-shell=1", "http://127.0.0.1:8080"},
		// 解析得出来但没有主机/没有协议：交给 Validate 去拒，这里只回空串（=不设允许的额外源）。
		{"", ""},
		{"http:///x", ""},
		{"file:///D:/web/index.html", ""},
		{"not a url", ""},
	}
	for _, c := range cases {
		sp := baseSpec()
		sp.URL = c.in
		got := sp.bindingsOrigin()
		if got != c.want {
			t.Errorf("bindingsOrigin(%q) = %q，应为 %q", c.in, got, c.want)
			continue
		}
		if strings.Contains(got, "*") {
			t.Errorf("允许的源 %q 里有通配符：窗口控制会对本机任意端口上的页面敞开", got)
		}
	}
}

// 无边框时不再建那条原生菜单栏：它在那种窗口上不会被画出来（实测读数写在 drawsNativeMenu 上）。
//
// 这一格看着像「只是少建一个对象」，实际判的是有没有一份说谎的菜单模型：继续建就继续维护
// initialMenu/buildMenu/refresh 那条链，而链上每一次状态重算都作用在一张谁也看不见的菜单上。
func TestFramelessShellDoesNotOfferANativeMenu(t *testing.T) {
	sp := baseSpec()
	if !sp.drawsNativeMenu() {
		t.Fatal("默认（有边框）形状不画原生菜单：今天窗口上那条菜单栏会整条消失")
	}
	sp.Frameless = true
	if sp.drawsNativeMenu() {
		t.Error("无边框形状还在建原生菜单：那条栏画不出来，三行成了谁也点不到的对象")
	}
}

// 没有窗口的时候 Reveal 必须回「没显示」—— 调用方（托盘那一行「打开主界面」）据此决定去叫浏览器。
//
// 两个构建都跑这一格：不带标签时它是桩的那一句 `return RevealResult{}`；带 desktop 标签时它是
// 真实现里「activeShell 还没建立」那一条。回真的后果不是报错，是托盘以为窗口已经在前台了、
// 什么都不做，于是用户双击图标屏幕上没有任何反应 —— 那正是这一族要修的那个缺陷的镜像版本。
//
// 顺带钉住零值的另一格：Shown 为假时 Foreground 也必须为假。连窗口都没有却说「抢到前台了」，
// 是比「有窗口没抢到」更难查的一种谎（调用方两句实话都说不出来）。
func TestRevealIsFalseWhenNoWindowIsAlive(t *testing.T) {
	got := Reveal()
	if got.Shown {
		t.Error("窗口还没起来（本包没有跑过 Run），Reveal 却回了 Shown：调用方会以为已经把窗口带到前台了")
	}
	if got.Foreground {
		t.Error("没有窗口，Reveal 却回了 Foreground：那一句「用户看见它了」是凭空说的")
	}
}

// 托盘图标上那一次左键的全部判断力就在这一行真值表上：「看得见」要两条读数一起成立。
//
// 为什么要单独钉最小化那一格（第三行）：Windows 把最小化的窗仍然算 visible —— WS_VISIBLE
// 没被清，IsWindowVisible 照回真。只读那一条的话，一张躺在任务栏里的窗会被判成「看得见」，
// 于是左键那一下把它**收进任务栏**（本来就在里面，等于从视野里消失第二次）。用户此刻要的
// 从来是「把它带回来」。这一半判据在带标签那侧没有行为等价物（真窗才量得出），所以谓词
// 不住在 desktop_windows.go 里，正是为了这一格能跑。
func TestOnScreenNeedsBothReadings(t *testing.T) {
	cases := []struct {
		visible, iconic bool
		want            bool
		why             string
	}{
		{true, false, true, "摆在屏幕上"},
		{true, true, false, "最小化在任务栏里：系统说 visible，用户说的不是"},
		{false, false, false, "藏起来了"},
		{false, true, false, "两条都反对"},
	}
	for _, c := range cases {
		if got := onScreen(c.visible, c.iconic); got != c.want {
			t.Errorf("onScreen(%v,%v)=%v，应为 %v（%s）", c.visible, c.iconic, got, c.want, c.why)
		}
	}
}

// 没有窗口时 Visible 与 Hide 各自该回什么：两个构建都跑这一格（桩回假，带标签那份是
// activeShell 还没建立那一条），口径与上面那条 Reveal 同源。
//
// 两条都是「回真会骗人」的方向：Visible 回真 ⇒ 托盘左键去收一张不存在的窗，屏幕上什么都不动，
// 而日志写着「已隐藏」；Hide 回真 ⇒ 左键那一下回报成功、实际什么都没发生 —— 这一族的教训
// 从头到尾都是「静默的成功比报错贵」。
func TestVisibleAndHideAreFalseWithoutAShell(t *testing.T) {
	if Visible() {
		t.Error("本包没跑过 Run（没有壳），Visible 却回了真")
	}
	if Hide() {
		t.Error("没有壳的时候 Hide 回了真：调用方会以为窗已经被收掉")
	}
}
