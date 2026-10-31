package styleedit

// 单一出处围栏：样式表那一族的「谁能写它」必须只有一处。
//
// 为什么用扫源码的方式判而不是靠用例：这三条都是**包结构**的约束，行为用例证不了它。
// 一旦有人把顺序表抄一份、或者从第二个包直接改样式表，用例照样全绿——
// 坏的是「改一处生效、改两处漂移」这件事，而它只在源码的形状上看得见。
//
// 三条各自盯一种走偏：
//  ① 样式表那三张顺序表只许在 wml（声明）与 styleedit（使用）里出现。
//     第二处使用者要么反向 import impl（成环），要么抄一份（必然漂移）——抄的那一半在这儿拦。
//  ② 全仓只有 wordproc/impl 可以 import 本包：样式编辑的入口只有排版引擎那一处，
//     工具层与画布节点都得从 Engine 进，不许绕过 changed/存盘那套约定直接改字节。
//  ③ 本包的四件形状（接口 / 实现类 / 工厂 / 编译期闸门）各就一处——
//     架构要求是「独立包 + 接口 + 实现 + 工厂」，缺一件都不算独立成包。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// styleTables 样式表结构专用的三张顺序表：谁能引用它们，谁就能改写样式表。
var styleTables = map[string]bool{
	"StyleOrder": true, "DocDefaultsOrder": true, "StylesRootOrder": true,
}

// styleeditImport 本包的导入路径，逐字出现在引用方的 import 块里。
const styleeditImport = "github.com/mowen/mowen-go/src/internal/wordproc/styleedit"

// srcRoot 本仓的 src/ 目录。测试的工作目录是本包目录，所以往上找那个叫 src 的祖先。
func srcRoot(t *testing.T) string {
	t.Helper()
	at, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("取不到工作目录：%v", err)
	}
	for {
		if filepath.Base(at) == "src" {
			return at
		}
		up := filepath.Dir(at)
		if up == at {
			t.Fatalf("这个测试不在 src/ 底下，无法定位仓库源码根：%s", at)
		}
		at = up
	}
}

// scanGoFiles 逐个交给 fn 处理 src/ 下全部非测试的 .go 文件（绝对路径）。
//
// 排除 *_test.go 是刻意的：测试里出现「DocDefaultsOrder」多半是在注释或台账文案里点名，
// 把它算成一次引用会让围栏在没人改结构时自己变红。
func scanGoFiles(t *testing.T, fn func(path string, file *ast.File)) {
	t.Helper()
	root := srcRoot(t)
	fset := token.NewFileSet()
	err := filepath.Walk(root, func(p string, info fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			base := info.Name()
			if strings.HasPrefix(base, ".") || base == "testdata" || base == "build_tmp" || base == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, p, nil, 0)
		if perr != nil {
			t.Errorf("%s 解析不过：%v（围栏要求源码可解析，先修编译）", p, perr)
			return nil
		}
		fn(p, f)
		return nil
	})
	if err != nil {
		t.Fatalf("扫源码失败：%v", err)
	}
}

// inDir 路径是否落在仓库内某个相对目录下（相对路径以 src/ 为基准）。
func inDir(t *testing.T, path, relDir string) bool {
	t.Helper()
	rel, err := filepath.Rel(srcRoot(t), path)
	if err != nil {
		return false
	}
	return strings.HasPrefix(filepath.ToSlash(rel), filepath.ToSlash(relDir)+"/")
}

// TestOnlyStyleeditWritesStylesPart ①②：样式表的写侧只有一个包。
func TestOnlyStyleeditWritesStylesPart(t *testing.T) {
	declared := []string{}
	declaredIn := []string{}
	var users []string
	var importers []string
	scanGoFiles(t, func(p string, f *ast.File) {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, n := range vs.Names {
					// 不按包名筛：这条要抓的正是「别处又声明一枚」。按 wml 筛就等于闭眼放过反例。
					if styleTables[n.Name] {
						declared = append(declared, n.Name)
						declaredIn = append(declaredIn, p)
					}
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			se, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if x, ok := se.X.(*ast.Ident); ok && x.Name == "wml" && styleTables[se.Sel.Name] {
				users = append(users, p)
			}
			return true
		})
		for _, im := range f.Imports {
			if strings.Trim(im.Path.Value, `"`) == styleeditImport {
				importers = append(importers, p)
			}
		}
	})

	// 三张表都在 wml 里声明，且各只声明一次：抄第二份顺序表就是抄第二份规范。
	// 按名字逐张数（不是只数总数）：同名重复一枚、另一张整个失踪时，总数照样是 3。
	want := []string{"DocDefaultsOrder", "StyleOrder", "StylesRootOrder"}
	byName := map[string]int{}
	for _, name := range declared {
		byName[name]++
	}
	for _, name := range want {
		if byName[name] != 1 {
			t.Errorf("样式表顺序表 %s 应该恰有 1 枚声明，实际 %d 枚", name, byName[name])
		}
		delete(byName, name)
	}
	for name := range byName {
		t.Errorf("意外的样式表顺序声明：%s", name)
	}
	for _, p := range declaredIn {
		if !inDir(t, p, "internal/wordproc/wml") {
			t.Errorf("%s 声明了样式表顺序表：这三张表的唯一出处在 wml，别处再声明一份就会漂移",
				relFromSrc(t, p))
		}
	}

	for _, u := range uniquePaths(users) {
		if !inDir(t, u, "internal/wordproc/styleedit") {
			t.Errorf("%s 在本包之外引用了样式表的顺序表 %s。\n"+
				"样式表的写侧只许住在 styleedit：从别处直接改样式表会绕过 changed 判定与「一次只存一盘」，"+
				"而抄一份顺序表必然与 wml 那张漂移。请走 styleedit 的入口。", u, relFromSrc(t, u))
		}
	}
	if len(users) == 0 {
		t.Errorf("没有任何文件引用样式表顺序表：写侧多半被删了，围栏不能对「什么都没写」放行")
	}
	for _, ip := range uniquePaths(importers) {
		if !inDir(t, ip, "internal/wordproc/impl") {
			t.Errorf("%s import 了样式编辑包。样式编辑的入口只有排版引擎那一处（impl 的 Type），"+
				"从工具层或画布节点直接进本包就是绕过文件装载与存盘的约定。", relFromSrc(t, ip))
		}
	}
}

// TestPackageHasTheFourPieces ③：独立包的四件形状各就一处。
func TestPackageHasTheFourPieces(t *testing.T) {
	var iface, implType, newFn, defaultFn, gate int
	ast.Inspect(mustParsePackage(t, "."), func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GenDecl:
			for _, spec := range x.Specs {
				switch d := spec.(type) {
				case *ast.TypeSpec:
					if d.Name.Name == "Editor" {
						if _, ok := d.Type.(*ast.InterfaceType); ok {
							iface++
						}
					}
					if d.Name.Name == "docxStyles" {
						implType++
					}
				case *ast.ValueSpec:
					// 编译期闸门：`var _ Editor = (*docxStyles)(nil)`。
					// 只认值为 docxStyles 字面量的那一枚，否则任何 `var _ =` 都能把这条判据喂饱。
					if len(d.Names) == 1 && d.Names[0].Name == "_" &&
						len(d.Values) == 1 && mentions(d.Values[0], "docxStyles") {
						gate++
					}
				}
			}
		case *ast.FuncDecl:
			if x.Recv != nil || !returnsEditor(x) {
				return true
			}
			switch x.Name.Name {
			case "New":
				newFn++
			case "Default":
				defaultFn++
			}
		}
		return true
	})
	for _, c := range []struct {
		what string
		n    int
	}{
		{"接口 Editor", iface}, {"实现类 docxStyles", implType},
		{"工厂 New() Editor", newFn}, {"工厂单例 Default() Editor", defaultFn},
		{"编译期闸门 var _ Editor = (*docxStyles)(nil)", gate},
	} {
		if c.n != 1 {
			t.Errorf("%s 应该恰有一处，实际 %d 处——本包要求「独立包 + 接口 + 实现 + 工厂」四件齐", c.what, c.n)
		}
	}
}

// mentions 这截表达式里有没有出现某个标识符名。
func mentions(n ast.Node, name string) bool {
	found := false
	ast.Inspect(n, func(x ast.Node) bool {
		if id, ok := x.(*ast.Ident); ok && id.Name == name {
			found = true
		}
		return true
	})
	return found
}

// returnsEditor 无参、单返回，且返回类型写的是本包的 Editor。
func returnsEditor(f *ast.FuncDecl) bool {
	if f.Type.Results == nil || len(f.Type.Results.List) != 1 || len(f.Type.Params.List) != 0 {
		return false
	}
	id, ok := f.Type.Results.List[0].Type.(*ast.Ident)
	return ok && id.Name == "Editor"
}

// mustParsePackage 把目录内的非测试文件合成一份 *ast.File（只拼声明，不追类型）。
func mustParsePackage(t *testing.T, dir string) *ast.File {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读不到包目录 %s：%v", dir, err)
	}
	fset := token.NewFileSet()
	pkg := &ast.File{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatalf("%s 解析不过：%v", e.Name(), err)
		}
		pkg.Decls = append(pkg.Decls, f.Decls...)
	}
	if len(pkg.Decls) == 0 {
		t.Fatalf("包目录 %s 里没有可解析的声明", dir)
	}
	return pkg
}

func uniquePaths(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func relFromSrc(t *testing.T, path string) string {
	t.Helper()
	rel, err := filepath.Rel(srcRoot(t), path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}
