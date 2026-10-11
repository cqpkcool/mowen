package app

// 图标上那一次左键在组合根这一侧的两格判据。
//
// 与被测对象的关系：tray 包里那条 Dispatch 用例用的是假 Actions（六个计数器），
// 这里钉的是「宿主有没有把那两格真的接上、接的是不是同一个方向」。
// 这两格的坏法都不在屏幕上：漏接的话左键恒等于菜单第一行（按下去永远只是带回窗口，
// 窗开着时也带），而 impl.go 少填一个字段是**编译过、测试全绿**的 —— 结构体字面量允许漏字段，
// 漏掉的那一格拿到 nil，而 nil 在这里是一条合法的退路（见 Actions.WindowVisible 的注释）。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/tray"
)

// 左键那一下走的是哪一条：看得见 → 收掉；看不见 → 走「打开主界面」那条原路。
//
// 三条判据各有各的反面，而且都不是「按了没反应」那种一眼的坏：
//   - 收窗那条漏了 ⇒ 与菜单第一行同形（用户第二次按同一个图标，屏幕上多一扇浏览器？）；
//   - 反过来漏了可见性这一问 ⇒ 菜单第一行「打开主界面」也会开始收窗，那是把「带界面来」
//     听成了「把眼前这个挪开」；
//   - 所以第三格钉「这一路没去问 reveal、也没起进程」——两条路不许在中间互相渗漏。
func TestIconClickWiringTogglesTheWindow(t *testing.T) {
	fx := newFixture(t)
	fx.onScreen = func() bool { fx.onScreenN++; return true }
	fx.start(t, nil, nil)
	if err := tray.Dispatch(tray.IDIconClick, fx.state(t), fx.deps.Actions); err != nil {
		t.Fatalf("窗在屏幕上时左键该把它收掉，实际报错：%v", err)
	}
	if fx.winHideN != 1 {
		t.Errorf("隐藏被调了 %d 次（应为 1）", fx.winHideN)
	}
	if fx.revealN != 0 {
		t.Errorf("左键那一下还去问了「有没有窗口可带回」（%d 次）：那是「打开主界面」那一条路", fx.revealN)
	}
	if lines := fx.book.lines(); len(lines) != 0 {
		t.Errorf("收窗那一下起了外部进程：%v", lines)
	}
	// 现量：两次点击之间用户可能自己把窗藏了或最小化了，所以每一下都要重新问一遍。
	if err := tray.Dispatch(tray.IDIconClick, fx.state(t), fx.deps.Actions); err != nil {
		t.Fatalf("第二次左键报错：%v", err)
	}
	if fx.onScreenN != 2 {
		t.Errorf("问了 %d 次可见性，应为 2 次（每次点击现量一遍，不许记帐）", fx.onScreenN)
	}

	// 另一头：看不见窗时左键**不许**去收，而是走带回界面那一条（含起浏览器的退路）。
	fx2 := newFixture(t)
	fx2.start(t, nil, nil) // 夹具默认：窗不在、可带回的答案也是「没有窗」
	if err := tray.Dispatch(tray.IDIconClick, fx2.state(t), fx2.deps.Actions); err != nil {
		t.Fatalf("看不见窗时左键该走打开主界面：%v", err)
	}
	if fx2.winHideN != 0 {
		t.Errorf("窗本来就不在屏幕上，却收它 %d 次", fx2.winHideN)
	}
	if fx2.onScreenN != 1 {
		t.Errorf("左键没有先问可见性（问到 %d 次）", fx2.onScreenN)
	}
	if fx2.revealN != 1 {
		t.Errorf("退路没有走到「带回窗口/叫浏览器」那一段（问到 %d 次）", fx2.revealN)
	}
}

// 收窗回假（那一刻窗刚好不在了）必须变成一句 error 冒出去，而不是静默。
//
// 静默的版本是这一族最贵的一种：托盘左键按下去屏幕上什么都不动，日志里一个字都没有，
// 用户只能重试 —— 而 retry 到的是同一条静默。
func TestIconClickHideRefusalReports(t *testing.T) {
	fx := newFixture(t)
	fx.onScreen = func() bool { return true }
	fx.hideWin = func() bool { fx.winHideN++; return false }
	fx.start(t, nil, nil)
	err := tray.Dispatch(tray.IDIconClick, fx.state(t), fx.deps.Actions)
	if err == nil {
		t.Fatal("收窗明确回了「没有窗可收」，Dispatch 却报成功")
	}
	if !strings.Contains(err.Error(), "没有可收起的主窗口") {
		t.Errorf("报错该说的是这一刻没有窗，实际：%v", err)
	}
}

// TestEveryTrayOptionFieldIsFilledAtTheGate 钉住「起托盘那一个调用点把 trayOptions 每一格都填了」。
//
// 为什么是整类判据而不是给左键那两格单写一条：Go 的结构体字面量**允许漏字段**，漏掉的那一格
// 拿到零值，而这里几乎每一格的零值都是一条合法的退路（nil 闭包 =「这一族在本机构不上」）。
// 于是「加一个宿主事实、忘了在唯一的调用点接上」的表现是功能静默消失：托盘照挂、菜单照画、
// 编译与包测试全绿 —— 正是本族反复付过学费的那一种。按字段清单两侧对账，以后再加一格不必回来加判据。
func TestEveryTrayOptionFieldIsFilledAtTheGate(t *testing.T) {
	fields := structFieldNames(t, "tray_cli.go", "trayOptions")
	// 下限闸：清单一旦解析成空（改了名、换了写法），上面那条就成了「什么都没说」的绿。
	if len(fields) < 7 {
		t.Fatalf("trayOptions 只认出 %d 个字段（%v）：解析的形状变了，这条围栏已经失效", len(fields), fields)
	}
	filled := compositeKeys(t, "impl.go", "trayOptions")
	for _, f := range fields {
		if !filled[f] {
			t.Errorf("起托盘那一个调用点没填 %s：那一格拿到 nil，而 nil 在这里是「本机构不上」那条合法退路 —— 功能静默消失，没有一处报错", f)
		}
	}
	for f := range filled {
		if !hasString(fields, f) {
			t.Errorf("调用点填了 %s，而 trayOptions 已经没有这一格：这条判据与结构体分叉了", f)
		}
	}
}

// structFieldNames 认出一个结构体声明里的字段名（按声明顺序）。
func structFieldNames(t *testing.T, file, name string) []string {
	t.Helper()
	var out []string
	ast.Inspect(mustParseFile(t, file), func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != name {
			return true
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			t.Fatalf("%s 不是结构体", name)
		}
		for _, fl := range st.Fields.List {
			for _, id := range fl.Names {
				out = append(out, id.Name)
			}
		}
		return false
	})
	if len(out) == 0 {
		t.Fatalf("%s 里认不出结构体 %s：判据的靶子没了", file, name)
	}
	return out
}

// compositeKeys 交出某文件里对某结构体的**那一个**字面量所填的键。
// 出现 0 个或 2 个都当场红：这条围栏钉的是「唯一的调用点」，多点等于没有点。
func compositeKeys(t *testing.T, file, name string) map[string]bool {
	t.Helper()
	keys := map[string]bool{}
	hits := 0
	ast.Inspect(mustParseFile(t, file), func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		id, ok := lit.Type.(*ast.Ident)
		if !ok || id.Name != name {
			return true
		}
		hits++
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				t.Fatalf("%s 里 %s 的字面量出现了位置参数：这条围栏读不出谁是谁，改成具名字段", file, name)
			}
			if k, ok := kv.Key.(*ast.Ident); ok {
				keys[k.Name] = true
			}
		}
		return true
	})
	if hits != 1 {
		t.Fatalf("%s 里 %s 的字面量有 %d 个（应为 1）：起托盘的入口不再唯一，这条围栏钉不住那一个", file, name, hits)
	}
	return keys
}

func mustParseFile(t *testing.T, file string) *ast.File {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", file, err)
	}
	return parsed
}

func hasString(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
