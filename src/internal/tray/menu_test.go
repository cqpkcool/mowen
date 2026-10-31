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
	want := []string{IDOpenMain, IDOpenBrowser, IDAutostart, IDQuit}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("菜单行的顺序/数量变了：\n got %v\nwant %v", ids, want)
	}
	// 分隔线必须真的存在（没有它，几项会挤成一坨，读起来像几个同权动作）。
	seps := 0
	for _, it := range got {
		if it.Separator {
			seps++
		}
	}
	// 2026-10-12 之前这里写的是 `< 3`，因为「自启」上下各有一条、而上面那条被发了两遍。
	// 现在三段之间各一条 ⇒ 2 条；下限仍然留 2 而不是 1，是为了让「整段没分隔线」那种退化照样红。
	if seps != 2 {
		t.Errorf("菜单分了 %d 段（分隔线 %d 条），应为 3 段 2 条：多了就是用户报的那道宽缝", seps+1, seps)
	}
}

// TestBuildMenuNeverEmitsAdjacentSeparators 钉住「相邻两条分隔线」在任何现值下都不出现，
// 也钉住首尾各不许有一条。
//
// 【为什么形状那一格不够】TestBuildMenuShapeIsFixed 的 want 里确实只写了一条 "-"，但它只扫
// 自己那一份样本列表；BuildMenu 的分支住在 autostartItem 里，一共六种现值各有说法。
// 「某一种现值多冒一条」正是这一族唯一会被漏掉的形状：分隔线在 Item 里只是一个 bool，
// 没有高度、不参与 id、不参与分派 —— 编译、启动、菜单重建全都不响，只有画出来才读得到。
// 用户 2026-10-12 报的「菜单之间空隙太宽」量的就是它（items 末尾一条 + append 又一条）。
//
// 【为什么首尾一起管】顶上一条读起来是「描边下面先一段空白」，与中间连发是同一种病；
// 只拦中间，下一次改动就会把那条留到顶上。
func TestBuildMenuNeverEmitsAdjacentSeparators(t *testing.T) {
	var states []State
	base := readyState()
	for _, a := range []AutostartState{
		{Supported: false},
		{Supported: true, CanEnable: true},
		{Supported: true, Registered: true, Matches: true, CanDisable: true},
		{Supported: true, Registered: true, Matches: false, CanEnable: true},
		{Supported: true, Registered: true, Matches: false, Reason: "端口被占用"},
		{Supported: true, Registered: true, Matches: true, StaleExe: true, CanDisable: true},
		{Supported: true, Registered: true, Matches: true},
	} {
		s := base
		s.Autostart = a
		states = append(states, s)
	}
	// 服务没起来那两种：地址两行灰掉，形状一模一样，但走的是另一条 ready 分支。
	for _, s := range states[:2] {
		off := s
		off.Serving = false
		off.BaseURL = ""
		states = append(states, off)
	}
	if len(states) < 9 {
		t.Fatalf("现值样本只有 %d 份：这一格退化成了抽查", len(states))
	}

	for i, st := range states {
		items := BuildMenu(st)
		if len(items) == 0 {
			t.Fatalf("样本 %d 的菜单是空的：这一族的围栏正在检一个空集合", i)
		}
		if items[0].Separator {
			t.Errorf("样本 %d：菜单第一行是分隔线（顶边下面一段空白）", i)
		}
		if items[len(items)-1].Separator {
			t.Errorf("样本 %d：菜单最后一行是分隔线（退出下面一段空白）", i)
		}
		for j := 1; j < len(items); j++ {
			if items[j].Separator && items[j-1].Separator {
				t.Errorf("样本 %d：第 %d、%d 行是连发的两条分隔线，那一段空隙就是别的段的三倍宽", i, j-1, j)
			}
		}
	}
}

func TestBuildMenuGreetsNothingWhenNotServing(t *testing.T) {
	st := readyState()
	st.Serving = false
	st.BaseURL = ""
	items := BuildMenu(st)
	for _, it := range items {
		switch it.ID {
		case IDOpenMain, IDOpenBrowser:
			if it.Enabled {
				t.Errorf("%s 在服务没起来时还是可点的：按下去只会得到一个错误气泡", it.ID)
			}
		}
	}
	// 退出必须永远可点 —— 服务卡住时它是用户唯一的出口。
	if !itemByID(items, IDQuit).Enabled {
		t.Error("退出被灰掉了：那等于把这个进程锁死")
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
		{IDOpenBrowser, func(a *Actions) { a.OpenInBrowser = nil }, "在浏览器中打开"},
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

func TestDispatchOpenBrowserNeedsAnAddress(t *testing.T) {
	// 与上面那条同形，但这一行是新加的：它拿的是 State.BaseURL，而地址只有真的在监听才有。
	// 少了这一格，「服务没起来」时的菜单上会出现一行点下去静默成功的浏览器入口。
	st := readyState()
	st.Serving = false
	err := Dispatch(IDOpenBrowser, st, fakeActions(map[string]int{}))
	if err == nil || !strings.Contains(err.Error(), "没起") {
		t.Fatalf("服务没起来时在浏览器中打开该报错，实际：%v", err)
	}
	// 齐了接线时必须把**现值里那份地址**递出去，不是拿一个写死的口：两处地址分叉的表现是
	// 「浏览器打开的是昨天那个端口」。
	ran := map[string]int{}
	var got string
	acts := fakeActions(ran)
	acts.OpenInBrowser = func(url string) error { ran[IDOpenBrowser]++; got = url; return nil }
	if err := Dispatch(IDOpenBrowser, readyState(), acts); err != nil {
		t.Fatalf("就绪时不该报错：%v", err)
	}
	if got != readyState().BaseURL {
		t.Errorf("递给浏览器的地址是 %q，应为现值 %q", got, readyState().BaseURL)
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

// TestTooltipTellsReadyFromNotReady 悬停文字只报「在不在跑」这一件事：
// 自 2026-10-08 起托盘不再显示服务地址，未就绪时要说实话，就绪时不许再说「未就绪」。
func TestTooltipTellsReadyFromNotReady(t *testing.T) {
	st := readyState()
	if got := Tooltip(st); strings.Contains(got, "未就绪") {
		t.Errorf("服务在跑时悬停文字不该说未就绪：%s", got)
	}
	st.Serving = false
	if got := Tooltip(st); !strings.Contains(got, "未就绪") {
		t.Errorf("没在服务时悬停文字该说实话：%s", got)
	}
}

func TestDepsValidateNamesWhatIsMissing(t *testing.T) {
	if err := (Deps{}).Validate(); err == nil || !strings.Contains(err.Error(), "State") {
		t.Errorf("空 Deps 该点名缺 State，实际：%v", err)
	}
	wired := func() Actions {
		return Actions{
			OpenMain:      func(string) error { return nil },
			OpenInBrowser: func(string) error { return nil },
			Quit:          func() {},
		}
	}
	d := Deps{State: func() (State, error) { return readyState(), nil }, Actions: wired()}
	if err := d.Validate(); err != nil {
		t.Errorf("接齐了还报错：%v", err)
	}
	for _, drop := range []func(*Actions){
		func(a *Actions) { a.OpenMain = nil },
		func(a *Actions) { a.OpenInBrowser = nil },
		func(a *Actions) { a.Quit = nil },
	} {
		dd := Deps{State: d.State, Actions: wired()}
		drop(&dd.Actions)
		if err := dd.Validate(); err == nil {
			t.Error("少一件接线却通过了校验")
		}
	}
}

func fakeActions(ran map[string]int) Actions {
	return Actions{
		OpenMain:      func(string) error { ran[IDOpenMain]++; return nil },
		OpenInBrowser: func(string) error { ran[IDOpenBrowser]++; return nil },
		SetAutostart:  func(bool) error { ran[IDAutostart]++; return nil },
		Quit:          func() { ran[IDQuit]++ },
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
