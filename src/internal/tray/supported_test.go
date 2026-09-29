package tray

// Supported 这一格从 #68 起是**默认值的前置条件**：不写 --tray 也要挂图标，于是它答错的
// 代价从「主动要托盘的人白等一次」变成「每一个非 Windows 用户的每次默认启动都去等一次回执，
// 并且听到一句『本平台没有托盘形态』—— 而那句话本来是真话，现在成了噪音」。
//
// 判据分两层，缺任何一层都会留下一格永绿：
//   - 纯表（supportedFor）：三档平台各主张一次。少了它，本包的测试在开发机上永远只测
//     windows 那一种答案，linux 那一半没人说过话，`return true` 照样全绿。
//   - 现场读那一跳（Supported 的函数体）：把它写成常量 true 同样编译得过、纯表照样全绿，
//     而真机上「无头部署默认挂图标」这条就再也没人把关。这一跳只有静态判据看得见，
//     所以这里读的是**语法树里的函数体**而不是文本 —— 文本会把注释里同形的那一句也算成接线。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSupportedTableHasAFaceOnlyOnWindows(t *testing.T) {
	cases := []struct {
		goos string
		want bool
		name string
	}{
		{"windows", true, "Windows 有那一层实现"},
		{"linux", false, "linux 的 StatusNotifierWatcher 未验，不做（理由在 tray_other.go 顶上）"},
		{"darwin", false, "mac 那侧是 Objective-C + cgo，会塌掉 CGO_ENABLED=0 的交叉编译"},
		// GOOS 是小写常量，不是给人看的那句话：把它写成大小写不敏感的比对，等于把
		// 「这台机器到底有没有脸」交给字符串运气，而三档交叉编译里没人会红。
		{"Windows", false, "拼错的档位不算"},
	}
	for _, c := range cases {
		if got := supportedFor(c.goos); got != c.want {
			t.Errorf("%s：supportedFor(%q) = %v，期望 %v", c.name, c.goos, got, c.want)
		}
	}
	// 现场那一跳的最便宜一半：本机跑出来必须等于本机 GOOS 在表里的答案。
	if got, want := Supported(), supportedFor(runtime.GOOS); got != want {
		t.Errorf("Supported() = %v，而 GOOS=%s 在表里是 %v：两张答案分叉了", got, runtime.GOOS, want)
	}
}

func TestSupportedReadsTheHostOSNotAConstant(t *testing.T) {
	call := supportedDelegateCall(t)
	if len(call.Args) != 1 {
		t.Fatalf("Supported 递进 supportedFor 的实参有 %d 个：这一跳只该递现场那一份 GOOS", len(call.Args))
	}
	sel, ok := call.Args[0].(*ast.SelectorExpr)
	if !ok {
		t.Fatalf("Supported 不再把现场的平台递进去（实参是 %T）：写成常量之后，非 Windows 的每次默认启动都会去挂一枚挂不上的图标", call.Args[0])
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		t.Fatalf("Supported 的实参不是 runtime.GOOS 那种包限定名（是 %T）：读错了货币，本机上看不出来", sel.X)
	}
	if pkg.Name != "runtime" || sel.Sel.Name != "GOOS" {
		t.Errorf("Supported 的实参是 %s.%s，不是 runtime.GOOS", pkg.Name, sel.Sel.Name)
	}
}

// supportedDelegateCall 取出 Supported 那句 return 本身，并确认它**就是**一次 supportedFor 调用。
//
// 判到「return 的结果表达式」为止，不是「函数体里某处有这么一次调用」：后者会被
// `return supportedFor(runtime.GOOS) || true` 这种恒真改写糊过去 —— 调用还在、实参还是 GOOS，
// 而答案恒真。这一条与 app 那侧 F_ONE 吃收尾逗号是同一条口径（同一类坏法在两层各咬一次）。
//
// 每条认不出都必须自己说话：静默返回 nil 会让上面那条判据变成一条永远绿的空壳，
// 而本文件的存在理由恰恰是「这一格不许静默」。
func supportedDelegateCall(t *testing.T) *ast.CallExpr {
	t.Helper()
	path := filepath.Join(".", "tray.go")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败（判据口径坏了，不是产品坏了）：%v", path, err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, string(src), 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "Supported" || fd.Body == nil {
			continue
		}
		if len(fd.Body.List) != 1 {
			t.Fatalf("Supported 的函数体有 %d 条语句：这一跳今天只有一句「把现场的平台交给那张表」", len(fd.Body.List))
		}
		nres := -1
		if r, ok := fd.Body.List[0].(*ast.ReturnStmt); ok {
			nres = len(r.Results)
		}
		if nres != 1 {
			t.Fatalf("Supported 不是单值 return（第 0 条语句是 %T / 结果 %d 个）：判据读不动，别让它静默放过",
				fd.Body.List[0], nres)
		}
		ret := fd.Body.List[0].(*ast.ReturnStmt)
		call, ok := ret.Results[0].(*ast.CallExpr)
		if !ok {
			t.Fatalf("Supported 的返回值不是直接的调用，而是 %T：套了运算就把恒真改写成『看着还在』", ret.Results[0])
		}
		if id, ok := call.Fun.(*ast.Ident); !ok || id.Name != "supportedFor" {
			t.Fatal("Supported 的函数体里 return 的不是 supportedFor：它被写成常量或别的读数了（纯表全绿而真机行为相反）")
		}
		return call
	}
	t.Fatal("tray.go 里找不到 Supported 的声明：判据的靶子搬家了，跟着搬判据，别删这一格")
	return nil
}
