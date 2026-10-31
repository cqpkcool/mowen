package tray

import (
	"strings"
	"testing"
)

// 菜单增量的判据：形状从第一次挂上之后不许再变，内容只能一行一行改。
//
// 这一层是新引的那层壳逼出来的，也是它唯一的护栏 —— 换掉自写的 Win32 之前，菜单是
// 「右键那一刻现搭一张 HMENU」，形状怎么变都不会出事；现在菜单是先建好、之后只改属性的
// 原生对象，运行期重建会与点击撞上同一个 channel（systray 的 Remove 会 close 它，
// 而它的 wndProc 在另一个线程上非阻塞发送）。那是一种开发机上测不出来的崩溃，
// 所以判据全部收成「形状 vs 内容」这两类，逐格钉。

// menuShape 只取形状那一半（下标 → 是分隔线还是哪个 id），标签/勾/灰都是内容。
func menuShape(items []Item) string {
	var sb strings.Builder
	for i, it := range items {
		if i > 0 {
			sb.WriteByte('|')
		}
		if it.Separator {
			sb.WriteByte('-')
			continue
		}
		sb.WriteString(it.ID)
	}
	return sb.String()
}

// rowAt 按 id 找行号，不数下标。
//
// 为什么这份文件里的用例都要经它：下面每一条都靠「第 N 行」来指定被改的那一格，而菜单
// 加一行就会让它们集体指错地方 —— 指错了未必红（比如把一个可点行当成另一个可点行改），
// 于是「形状恒定」这一族自己的用例反倒成了最先失效的那一块。id 才是这一族真正的锚。
func rowAt(t *testing.T, items []Item, id string) int {
	t.Helper()
	for i, it := range items {
		if !it.Separator && it.ID == id {
			return i
		}
	}
	t.Fatalf("菜单里没有 id=%q 的那一行：形状已经变了，下面的判据无从下手", id)
	return -1
}

func sepAt(t *testing.T, items []Item, n int) int {
	t.Helper()
	seen := 0
	for i, it := range items {
		if it.Separator {
			if seen == n {
				return i
			}
			seen++
		}
	}
	t.Fatalf("菜单里没有第 %d 条分隔线：形状已经变了", n+1)
	return -1
}

// TestBuildMenuShapeIsFixed 钉住 BuildMenu 的输出形状：行序固定、下标与 id 一一对应，
// 而且**与现值无关**（不管服务起没起来、登录项四种态哪一种）。
//
// 为什么形状要单独钉、而不满足于上面那条「行序」测试：那一条只看 ready 态，
// 而真正会出事的是「换个现值就少一行」—— 服务停掉时如果地址那一行整行消失，
// 壳那一侧收到的是 Rebuild，而屏幕上已经有一张菜单，它只能拒绝重建并报一行日志，
// 于是用户看到的是「菜单永远停在服务还活着时的样子」。行少一行在界面上毫无痕迹。
//
// 第二行（在浏览器中打开）是 2026-09-29 补的那一张脸：窗口现在启动就建（托盘态先藏着），
// 但「开不出来」那几种（没带壳的构建、本机没有 WebView2 Runtime）仍然要有一条能走的退路，
// 而这一族的形状判据要求它**恒在** —— 只在没窗时才画那一行，等于每次换现值都要重建菜单。
//
// 【2026-10-12：这一段里原来有两个连着的 "-"】那是用户报的「空隙太宽」的真身，不是行距。
// want 现在只留一条 —— 而「别写成两条」这条规矩不能只靠这一格：它管的是**样本 0**，
// 换一种现值就漏的 bug 得由 TestBuildMenuNeverEmitsAdjacentSeparators 去扫所有现值。
func TestBuildMenuShapeIsFixed(t *testing.T) {
	want := strings.Join([]string{
		IDOpenMain, IDOpenBrowser, "-", IDAutostart, "-", IDQuit,
	}, "|")
	states := []State{}
	base := readyState()
	states = append(states, base)

	off := base
	off.Serving = false
	off.BaseURL = ""
	states = append(states, off)

	blank := base
	blank.BaseURL = "   " // 只有空格：也算没起来，但必须还是同一张形状
	states = append(states, blank)

	for _, a := range []AutostartState{
		{Supported: false},
		{Supported: true, CanEnable: true},
		{Supported: true, Registered: true, Matches: true, CanDisable: true},
		{Supported: true, Registered: true, Matches: false, CanEnable: true},
		{Supported: true, Registered: true, Matches: false, Reason: "端口被占用"},
		{Supported: true, Registered: true, Matches: true, StaleExe: true, CanDisable: true},
		{Supported: true, Registered: true, Matches: true, CanDisable: false},
	} {
		s := base
		s.Autostart = a
		states = append(states, s)
	}
	if len(states) < 10 {
		t.Fatalf("现值样本只有 %d 份：这一格退化成了抽查", len(states))
	}

	for i, st := range states {
		if got := menuShape(BuildMenu(st)); got != want {
			t.Errorf("样本 %d（serving=%v url=%q 登录项 %+v）的形状是 %s，应为 %s", i, st.Serving, st.BaseURL, st.Autostart, got, want)
		}
	}
	// 现值两两之间也必须是「只改内容」：壳那一侧据此走 edits 而不是拒绝重建。
	for i := 1; i < len(states); i++ {
		plan := PlanMenu(BuildMenu(states[0]), BuildMenu(states[i]))
		if plan.Rebuild {
			t.Errorf("从样本 0 换到样本 %d 要整张重建：运行期撞上的就是那条「保留上一张」的分支，菜单会停在旧现值", i)
		}
	}
}

func TestPlanMenuFirstBuildIsTheOnlyRebuild(t *testing.T) {
	next := BuildMenu(readyState())
	if got := PlanMenu(nil, next); !got.Rebuild || len(got.Edits) != 0 {
		t.Errorf("屏幕上还没有东西时应给一次从零建表：%+v", got)
	}
	// 同一张形状第二次不能再判成重建：这条是「每 tick 全量重挂」那条路的第一道闸。
	if got := PlanMenu(next, next); got.Rebuild || len(got.Edits) != 0 {
		t.Errorf("一模一样还给重建或还给改动：%+v", got)
	}
}

func TestPlanMenuShapeChangesAreRebuild(t *testing.T) {
	prev := BuildMenu(readyState())
	clone := append([]Item(nil), prev...)

	cases := []struct {
		name string
		mut  func([]Item) []Item
	}{
		{"少一行", func(it []Item) []Item { return it[:len(it)-1] }},
		{"多一行", func(it []Item) []Item {
			return append(append([]Item(nil), it...), Item{ID: "extra", Label: "新行", Enabled: true})
		}},
		{"分隔线换成可点行", func(it []Item) []Item {
			out := append([]Item(nil), it...)
			out[sepAt(t, out, 0)] = Item{ID: "extra", Label: "这里本来是一条分隔线", Enabled: true}
			return out
		}},
		{"两行的 id 对调", func(it []Item) []Item {
			out := append([]Item(nil), it...)
			i, j := rowAt(t, out, IDOpenMain), rowAt(t, out, IDOpenBrowser)
			out[i].ID, out[j].ID = out[j].ID, out[i].ID
			return out
		}},
		{"一行变成空 id", func(it []Item) []Item {
			out := append([]Item(nil), it...)
			out[rowAt(t, out, IDAutostart)] = Item{Label: "没有 id 的行", Enabled: true}
			return out
		}},
	}
	for _, tc := range cases {
		next := tc.mut(clone)
		if got := PlanMenu(prev, next); !got.Rebuild {
			t.Errorf("%s：形状都变了却没判成重建（%+v）——按 edits 改下去会把旧 id 留在屏幕上", tc.name, got)
		}
	}
}

func TestPlanMenuContentChangesAreEdits(t *testing.T) {
	prev := BuildMenu(readyState())
	cases := []struct {
		name string
		id   string
		mut  func(*Item)
	}{
		{"只改标签", IDOpenMain, func(it *Item) { it.Label = "打开主界面（换个说法）" }},
		{"只改灰亮", IDOpenBrowser, func(it *Item) { it.Enabled = false }},
		{"只改勾", IDAutostart, func(it *Item) { it.Checked = true }},
	}
	for _, tc := range cases {
		index := rowAt(t, prev, tc.id)
		next := append([]Item(nil), prev...)
		next[index] = func() Item { it := prev[index]; tc.mut(&it); return it }()
		got := PlanMenu(prev, next)
		if got.Rebuild {
			t.Errorf("%s：内容变化被判成重建（%+v）——那等于每次改个标签就摘一次图标", tc.name, got)
			continue
		}
		if len(got.Edits) != 1 {
			t.Errorf("%s：应只报 1 行改动，实际 %d 行（%+v）——全量重写会让正开着的菜单闪，还会让 shell 重排通知区域", tc.name, len(got.Edits), got.Edits)
			continue
		}
		if got.Edits[0].Index != index {
			t.Errorf("%s：改动落在第 %d 行，应为第 %d 行", tc.name, got.Edits[0].Index, index)
		}
		if got.Edits[0].Item != next[index] {
			t.Errorf("%s：edits 给出的是旧样子，写回屏幕等于什么都没改", tc.name)
		}
	}
}

// TestPlanMenuSeparatorRowsNeverProduceEdits 分隔线那一格没有可改的属性，
// 把它算进 edits 会让 edit() 拿到一个 nil 菜单项（本包那侧靠 `mi == nil` 兜住，
// 但判据应当是「根本不产生这种改动」，而不是「产生了也不会崩」）。
func TestPlanMenuSeparatorRowsNeverProduceEdits(t *testing.T) {
	prev := BuildMenu(readyState())
	next := append([]Item(nil), prev...)
	sep := sepAt(t, prev, 0)
	next[sep] = Item{Separator: true, Label: "分隔线上写了字", Enabled: true, Checked: true, ID: next[sep].ID}
	got := PlanMenu(prev, next)
	if got.Rebuild || len(got.Edits) != 0 {
		t.Errorf("分隔线的 label/enabled/checked 变了不该有任何动作：%+v", got)
	}
}
