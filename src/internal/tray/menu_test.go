package tray

import (
	"strings"
	"testing"
)

// 这组测试钉的是「菜单上有什么」和「按下那一条会发生什么」之间的一一对应。
// 二者之间没有任何编译期联系：id 改名、少接一个动作、灰掉与可点写反 ——
// 表现都只有一种：那一行按下去什么都没有。所以判据必须是**成对**的，而不是「字符串在场」。

func readyState() State {
	return State{
		GOOS: "windows", Serving: true, BaseURL: "http://127.0.0.1:8080", Port: 8080,
		RootDir: `D:\mowen`,
		Autostart: AutostartState{
			Supported: true, CanEnable: true, Registered: false, CanDisable: false,
			Location: `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`,
		},
	}
}

func TestBuildMenuHasEveryActionRowInOrder(t *testing.T) {
	got := BuildMenu(readyState())
	var ids []string
	for _, it := range got {
		if !it.Separator {
			ids = append(ids, it.ID)
		}
	}
	want := []string{IDOpenMain, IDPanel, IDAddressLine, IDAutostart, IDQuit}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("菜单行的顺序/数量变了：\n got %v\nwant %v", ids, want)
	}
	// 分隔线必须真的存在（没有它，五项会挤成一坨，读起来像五个同权动作）。
	seps := 0
	for _, it := range got {
		if it.Separator {
			seps++
		}
	}
	if seps < 3 {
		t.Errorf("菜单只分了 %d 段，至少该有 3 条分隔线", seps)
	}
}

func TestBuildMenuGreetsNothingWhenNotServing(t *testing.T) {
	st := readyState()
	st.Serving = false
	st.BaseURL = ""
	items := BuildMenu(st)
	for _, it := range items {
		switch it.ID {
		case IDOpenMain, IDPanel, IDAddressLine:
			if it.Enabled {
				t.Errorf("%s 在服务没起来时还是可点的：按下去只会得到一个错误气泡", it.ID)
			}
		}
	}
	// 退出必须永远可点 —— 服务卡住时它是用户唯一的出口。
	if !itemByID(items, IDQuit).Enabled {
		t.Error("退出被灰掉了：那等于把这个进程锁死")
	}
	if !strings.Contains(itemByID(items, IDAddressLine).Label, "未就绪") {
		t.Errorf("未就绪时那一行该说实话：%s", itemByID(items, IDAddressLine).Label)
	}
}

// TestAutostartMenuItemVoicePerState 四种现值各有说法；写错的表现是用户照着字面意思点。
func TestAutostartMenuItemVoicePerState(t *testing.T) {
	cases := []struct {
		name        string
		a           AutostartState
		wantLabel   string
		wantEnabled bool
		wantChecked bool
	}{
		{
			name: "未开启且可以开启", a: AutostartState{Supported: true, CanEnable: true},
			wantLabel: "未开启", wantEnabled: true,
		},
		{
			name: "已开启且指向正确", a: AutostartState{Supported: true, Registered: true, Matches: true, CanDisable: true},
			wantLabel: "已开启", wantEnabled: true, wantChecked: true,
		},
		{
			// 这一格是整族的要害：换过安装目录/端口之后，菜单必须明说「点一下对齐」。
			name: "已开启但指向别处", a: AutostartState{Supported: true, Registered: true, CanEnable: true, Location: "x"},
			wantLabel: "不一致", wantEnabled: true, wantChecked: true,
		},
		{
			name: "本平台不支持", a: AutostartState{Supported: false},
			wantLabel: "本平台暂不支持", wantEnabled: false,
		},
		{
			// 灰掉必须带原因：只留一句「开机自启（无法开启）」，用户只会以为功能坏了。
			name: "没登记且开不了", a: AutostartState{Supported: true, Reason: "当前服务监听在随机端口上"},
			wantLabel: "随机端口", wantEnabled: false,
		},
		{
			name: "漂移了但对齐不了", a: AutostartState{Supported: true, Registered: true, Reason: "跑的是临时构建"},
			wantLabel: "临时构建", wantEnabled: false, wantChecked: true,
		},
		{
			// 比「指向别处」更糟的一种：那条路径上的程序**整个不在盘上**，开机压根不会起来。
			// 界面那侧（12c-desktop-autostart.js）早就把这两种分成两句话，托盘不能含糊。
			name: "登记的程序已不在", a: AutostartState{Supported: true, Registered: true, CanEnable: true, StaleExe: true},
			wantLabel: "已不在", wantEnabled: true, wantChecked: true,
		},
		{
			name: "程序已不在且改不回", a: AutostartState{Supported: true, Registered: true, StaleExe: true, Reason: "随机端口"},
			wantLabel: "已不在", wantEnabled: false, wantChecked: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := readyState()
			st.Autostart = c.a
			it := itemByID(BuildMenu(st), IDAutostart)
			if it.Enabled != c.wantEnabled {
				t.Errorf("Enabled=%v，期望 %v（label=%q）", it.Enabled, c.wantEnabled, it.Label)
			}
			if it.Checked != c.wantChecked {
				t.Errorf("Checked=%v，期望 %v", it.Checked, c.wantChecked)
			}
			if !strings.Contains(it.Label, c.wantLabel) {
				t.Errorf("标签该含 %q，实际 %q", c.wantLabel, it.Label)
			}
		})
	}
}

// TestToggleTarget 那一次点击到底写什么。RegisterAndDrift 判成 disable 是本族最贵的错：
// 用户看着一条写着「已开启」的勾选项点下去，指向别处的那条登记就永远留在盘上。
func TestToggleTarget(t *testing.T) {
	base := AutostartState{Supported: true, CanEnable: true, CanDisable: true}
	cases := []struct {
		name    string
		a       AutostartState
		wantOn  bool
		wantErr string
	}{
		{"未开启→开启", base, true, ""},
		{"已开启且一致→关闭", func() AutostartState { s := base; s.Registered = true; s.Matches = true; return s }(), false, ""},
		{"已开启但漂移→重新对齐", func() AutostartState { s := base; s.Registered = true; return s }(), true, ""},
		{"不支持→报错", AutostartState{}, false, "没有开机自启形态"},
		{"未开启且开不了→报错并带原因", AutostartState{Supported: true, CanEnable: false, Reason: "随机端口"}, false, "随机端口"},
		{"漂移但对齐不了→报错", AutostartState{Supported: true, Registered: true, CanDisable: true, Reason: "临时构建"}, false, "临时构建"},
		{"已开启但摘不掉→报错", AutostartState{Supported: true, Registered: true, Matches: true, CanDisable: false}, false, "无法确认"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := readyState()
			st.Autostart = c.a
			on, err := ToggleTarget(st)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("期望报错含 %q，实际 err=%v", c.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("不该报错：%v", err)
			}
			if on != c.wantOn {
				t.Errorf("点击应写 on=%v，实际 %v", c.wantOn, on)
			}
		})
	}
}

// TestMenuPromiseIsTheClickDirection 菜单那句「点一下…」与 ToggleTarget 判的方向必须同一件事。
//
// 这一族最坏的形状不是说法不清楚，而是**行上写着改回、那一下却把登记摘掉**：用户按字面点了，
// 第二天开机那条指向别处的登记照样在盘上，而屏幕上从头到尾没出现过「取消」二字。
// 界面那侧（12c-desktop-autostart.js 的 wantOff）有一条同形判据，托盘这一侧此前没有。
func TestMenuPromiseIsTheClickDirection(t *testing.T) {
	on := func(a AutostartState) (bool, error) {
		st := readyState()
		st.Autostart = a
		return ToggleTarget(st)
	}
	labelOf := func(a AutostartState) string {
		st := readyState()
		st.Autostart = a
		return itemByID(BuildMenu(st), IDAutostart).Label
	}
	drift := AutostartState{Supported: true, Registered: true, CanEnable: true}
	stale := AutostartState{Supported: true, Registered: true, CanEnable: true, StaleExe: true}
	cases := []struct {
		name string
		a    AutostartState
	}{
		{"未开启", AutostartState{Supported: true, CanEnable: true}},
		{
			// CanEnable 与 CanDisable 同时为真才是本机健康的形状（端口定死、exe 不在构建缓存里）：
			// 只给 CanDisable 会让「谓词被放宽」那一类变异在这里走不到承诺分支，白给一格绿。
			name: "已开启且一致",
			a:    AutostartState{Supported: true, Registered: true, Matches: true, CanEnable: true, CanDisable: true},
		},
		{"漂移", drift},
		{"漂移且已不在", stale},
		{"漂移但对齐不了", AutostartState{Supported: true, Registered: true, Reason: "随机端口"}},
		{"漂移且已不在、对齐不了", AutostartState{Supported: true, Registered: true, StaleExe: true, Reason: "随机端口"}},
		{
			// 理论上到不了的一格（Windows 删不掉正在跑的 exe；非 Windows 没有托盘形态），
			// 但它正是「说法与动作分家」那颗雷的探测器：谁把 stale 那一支挪到「已开启」之前、
			// 条件又不带 realigns，这一格当场红 —— 而那格错法是菜单写着改回、那一下在摘登记。
			name: "指向本机、可那条路径上的程序已不在",
			a:    AutostartState{Supported: true, Registered: true, Matches: true, StaleExe: true, CanDisable: true},
		},
	}
	scanned := 0
	for _, c := range cases {
		label := labelOf(c.a)
		if !strings.Contains(label, "开机自启") {
			t.Fatalf("用例 %q 的标签 %q 不是那一行（空集不算通过）", c.name, label)
		}
		scanned++
		writes, err := on(c.a)
		if strings.Contains(label, "点一下") {
			if err != nil {
				t.Errorf("%q：标签写着「点一下」，那一下却报错 %v", c.name, err)
				continue
			}
			if !writes {
				t.Errorf("%q：标签写着「点一下改回/对齐」，ToggleTarget 却判成摘登记", c.name)
			}
			continue
		}
		// 不承诺「点一下」的行只许是两种：一句「已开启」（那一下是取消），或整行灰着/报错。
		if err == nil && !writes && !strings.Contains(label, "已开启") {
			t.Errorf("%q：那一下真的是摘登记（on=false），标签却没说这是「已开启」：%q", c.name, label)
		}
		if err == nil && writes && strings.Contains(label, "已开启") {
			t.Errorf("%q：标签写着「已开启」，那一下却又去登记一遍：%q", c.name, label)
		}
	}
	if scanned < len(cases) {
		t.Fatalf("只扫到 %d/%d 行：判据空转", scanned, len(cases))
	}
}

// TestEveryEnabledMenuItemIsDispatched 是这一族的**总闸**：
// 菜单里每一行可点的，都必须真的有一个动作在等它 —— 反之必须报错，不许静默。
func TestEveryEnabledMenuItemIsDispatched(t *testing.T) {
	st := readyState()
	st.Autostart.Registered = false
	ran := map[string]int{}
	acts := fakeActions(ran)
	for _, it := range BuildMenu(st) {
		if it.Separator || !it.Enabled {
			continue
		}
		if err := Dispatch(it.ID, st, acts); err != nil {
			t.Errorf("菜单里 %q 是可点的，但按下去报错：%v", it.Label, err)
			continue
		}
		if ran[it.ID] != 1 {
			t.Errorf("按 %q 之后记账本里是 %d 次动作，期望 1 次", it.ID, ran[it.ID])
		}
	}
}

func TestDispatchUnknownIDIsNeverSilent(t *testing.T) {
	// BuildMenu 与 Dispatch 对不上 id（改名只改了一边）时，唯一能发现它的地方就是这里。
	err := Dispatch("opne-main", readyState(), fakeActions(map[string]int{}))
	if err == nil {
		t.Fatal("拼错的 id 按下去了却「成功」：这就是「点了没反应」的成因")
	}
	if !strings.Contains(err.Error(), "opne-main") {
		t.Errorf("报错里该带上那个 id，方便定位：%v", err)
	}
}

func TestDispatchMissingWiringNamesTheAction(t *testing.T) {
	cases := []struct {
		id   string
		drop func(*Actions)
		what string
	}{
		{IDOpenMain, func(a *Actions) { a.OpenMain = nil }, "打开主界面"},
		{IDPanel, func(a *Actions) { a.ShowPanel = nil }, "状态面板"},
		{IDAddressLine, func(a *Actions) { a.CopyAddress = nil }, "复制地址"},
		{IDAutostart, func(a *Actions) { a.SetAutostart = nil }, "开机自启"},
		{IDQuit, func(a *Actions) { a.Quit = nil }, "退出"},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			acts := fakeActions(map[string]int{})
			c.drop(&acts)
			err := Dispatch(c.id, readyState(), acts)
			if err == nil {
				t.Fatalf("%s 没接线却报成功", c.id)
			}
			if !strings.Contains(err.Error(), c.what) {
				t.Errorf("报错该点名是哪件事没接线（%s），实际：%v", c.what, err)
			}
		})
	}
}

func TestDispatchOpenMainNeedsAnAddress(t *testing.T) {
	st := readyState()
	st.Serving = false
	err := Dispatch(IDOpenMain, st, fakeActions(map[string]int{}))
	if err == nil || !strings.Contains(err.Error(), "没起") {
		t.Fatalf("服务没起来时打开主界面该报错，实际：%v", err)
	}
}

func TestDispatchAutostartWritesExactlyWhatToggleTargetSays(t *testing.T) {
	// 接线处不能自己再判一遍 on/off —— 两处判断迟早分叉，分叉的代价是一条开机起不来的登记。
	st := readyState()
	st.Autostart = AutostartState{Supported: true, Registered: true, Matches: false, CanEnable: true, CanDisable: true}
	var got []bool
	acts := fakeActions(map[string]int{})
	acts.SetAutostart = func(on bool) error { got = append(got, on); return nil }
	if err := Dispatch(IDAutostart, st, acts); err != nil {
		t.Fatalf("漂移态点击不该失败：%v", err)
	}
	if len(got) != 1 || got[0] != true {
		t.Errorf("漂移态那一次点击必须是「重新登记」(on=true)，实际 %v", got)
	}
}

func TestTooltipCarriesTheAddress(t *testing.T) {
	st := readyState()
	if got := Tooltip(st); !strings.Contains(got, st.BaseURL) {
		t.Errorf("悬停文字该带地址（两个实例并存时唯一能分辨的东西）：%s", got)
	}
	st.Serving = false
	if got := Tooltip(st); !strings.Contains(got, "未就绪") {
		t.Errorf("没在服务时不许继续报地址：%s", got)
	}
}

func TestPanelURLShape(t *testing.T) {
	got, err := PanelURL("http://127.0.0.1:8080/")
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://127.0.0.1:8080/tray.html" {
		t.Errorf("尾斜杠没归一（双斜杠会得到一个 404 的面板窗口，而 404 页和「面板坏了」长得一样）：%s", got)
	}
	for _, bad := range []string{"", "   ", "127.0.0.1:8080", "ftp://x"} {
		if _, err := PanelURL(bad); err == nil {
			t.Errorf("%q 不该被当成可用的面板地址", bad)
		}
	}
}

func TestDepsValidateNamesWhatIsMissing(t *testing.T) {
	if err := (Deps{}).Validate(); err == nil || !strings.Contains(err.Error(), "State") {
		t.Errorf("空 Deps 该点名缺 State，实际：%v", err)
	}
	d := Deps{State: func() (State, error) { return readyState(), nil },
		Actions: Actions{OpenMain: func(string) error { return nil }, Quit: func() {}}}
	if err := d.Validate(); err != nil {
		t.Errorf("接齐了还报错：%v", err)
	}
	for _, drop := range []func(*Deps){func(d *Deps) { d.Actions.OpenMain = nil }, func(d *Deps) { d.Actions.Quit = nil }} {
		dd := d
		dd.Actions = Actions{OpenMain: func(string) error { return nil }, Quit: func() {}}
		drop(&dd)
		if err := dd.Validate(); err == nil {
			t.Error("少一件接线却通过了校验")
		}
	}
}

func TestPanelEnabledNeedsAllThreeInputs(t *testing.T) {
	// PanelExe 故意是一个不存在的文件名：这条测试会真的走到 spawn，
	// 拿 "msedge.exe" 当参数的话，`go test` 会在开发机上弹出一个真浏览器窗口。
	full := Deps{Panel: NewPanel(SpawnLauncher, ForegroundByPID),
		PanelExe: "definitely-not-a-browser.exe", PanelProfile: `D:\mowen\tray-profile`}
	if !full.panelEnabled() {
		t.Fatal("三件齐了应该判可用")
	}
	for _, brk := range []func(*Deps){
		func(d *Deps) { d.Panel = nil },
		func(d *Deps) { d.PanelExe = "" },
		func(d *Deps) { d.PanelProfile = "   " },
	} {
		d := full
		brk(&d)
		if d.panelEnabled() {
			t.Error("少一件还判可用：菜单会给出一个点了必然失败的「状态面板」")
		}
	}
	st := readyState()
	if err := full.ShowPanel(st); err == nil {
		t.Error("用一个不存在的 exe 起面板却报成功 —— 失败被吞了，用户只会觉得「点了没反应」")
	}
	// 三件不齐时必须报**这一件**，而不是拿去 spawn 再报一个 exec 错误。
	full.Panel = nil
	if err := full.ShowPanel(st); err != ErrNoBrowser {
		t.Errorf("缺面板时应回 ErrNoBrowser（菜单那句「面板起不来」靠它），实际：%v", err)
	}
}

func fakeActions(ran map[string]int) Actions {
	return Actions{
		OpenMain:     func(string) error { ran[IDOpenMain]++; return nil },
		ShowPanel:    func() error { ran[IDPanel]++; return nil },
		CopyAddress:  func(string) error { ran[IDAddressLine]++; return nil },
		SetAutostart: func(bool) error { ran[IDAutostart]++; return nil },
		Quit:         func() { ran[IDQuit]++ },
	}
}

func itemByID(items []Item, id string) Item {
	for _, it := range items {
		if it.ID == id {
			return it
		}
	}
	panic("菜单里没有 id=" + id + " 这一行：围栏本身已经失效，先修判据再谈结论")
}
