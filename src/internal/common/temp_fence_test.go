package common

// temp_fence_test.go：暂存中枢的整类围栏（2026-10-27 裁定「临时文件一律进 <数据根>/temp」）。
// 它扫**产品代码**（非 _test），钉两条：
//  1. 不许再出现直写系统临时目录的 os.MkdirTemp("", …) / os.CreateTemp("", …)，
//     也不许该走中枢的文件半路改口去调 os.TempDir()——暂存一律走 common.MkdirTemp/TempRoot。
//     例外只有登记表里那两族，且每行必须写明为什么合法。
//  2. 登记表不许漂成传说：每一行都必须在源码里真命中那一条调用，调用改/删了却留着行 ⇒ 红。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// tempFenceAllowlist 允许不走中枢的 (文件, 函数)，只收「宿主判据」一族：
// 问的是「系统临时目录在哪」（判断 exe 是不是 go-build 产物、浏览器发现链的一档候选），
// 把答案换成数据根 temp 会让判据自己失效。
//
// 「同卷原子写」一族（psdedit / docproc/ooxml / filesnap 的 .tmp 伴生文件）**不在表里也不该在**：
// 它们的 dir 实参是目标文件自己的目录而非空串，规则 1 从形状上就放行——
// 登记它们等于往表里塞永远命中不了的行，「查漂」判据会立刻假红。
// 这条分界不是洁癖：把跨目录 rename 会失败的原子写硬塞进中枢，等于把
// 「宁可留下 .tmp 也不能毁原件」的保证改成「改名失败当场截断重写」。
var tempFenceAllowlist = map[string]string{
	"internal/common/throwaway.go|LooksLikeThrowawayBuild":    "宿主判据：os.TempDir 问的是系统临时目录",
	"internal/autostart/autostart.go|LooksLikeThrowawayBuild": "宿主判据：同上（登录项那一侧的同一个问题）",
	"internal/htmlprint/discover.go|ResolvePrintBrowser":      "宿主判据：发现链把系统临时目录当一档候选",
	"internal/htmlprint/discover.go|triedList":                "宿主判据：同上（回执要念候选次序）",
}

// srcRoot 由本文件位置回推两级（…/src/internal/common → …/src）。
func srcRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("拿不到本文件路径")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
}

func TestTempHubFence(t *testing.T) {
	root := srcRoot(t)
	seen := map[string]bool{}
	hits := 0
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "vendor", "static", "resources", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if rel == "internal/common/temp.go" {
			return nil // 它自己就是中枢
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, p, nil, 0)
		if perr != nil {
			t.Errorf("解析 %s 失败：%v", rel, perr)
			return nil
		}
		fnAt := func(line int) string {
			name := "<file>"
			for _, fd := range f.Decls {
				fn, ok := fd.(*ast.FuncDecl)
				if !ok {
					continue
				}
				s, e := fset.Position(fn.Pos()).Line, fset.Position(fn.End()).Line
				if s <= line && line <= e {
					name = fn.Name.Name
				}
			}
			return name
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "os" {
				return true
			}
			pos := fset.Position(call.Pos())
			fn := fnAt(pos.Line)
			switch sel.Sel.Name {
			case "MkdirTemp", "CreateTemp":
				// 只有「落点写死空串＝系统临时目录」这一种形态在禁止之列；
				// 同卷原子写传的是目标目录，形状上就分得开。
				if len(call.Args) == 0 {
					return true
				}
				lit, isLit := call.Args[0].(*ast.BasicLit)
				if !isLit || lit.Value != `""` {
					return true
				}
			case "TempDir":
				// 继续往下：TempDir 只许登记表里的文件调。
			default:
				return true
			}
			key := rel + "|" + fn
			if _, allowed := tempFenceAllowlist[key]; allowed {
				seen[key] = true
				return true
			}
			t.Errorf("%s:%d 直写 os.%s（函数 %s）——暂存一律走 common.MkdirTemp/TempRoot；"+
				"确属「同卷原子写」或「宿主判据」两族才许登记进 tempFenceAllowlist 并写明理由",
				rel, pos.Line, sel.Sel.Name, fn)
			hits++
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 src 失败：%v", err)
	}
	for key := range tempFenceAllowlist {
		if !seen[key] {
			t.Errorf("登记表行 %q 在源码里没再命中——调用已改/已删，把这一行从 tempFenceAllowlist 收掉", key)
		}
	}
	if len(seen) == 0 && hits == 0 {
		t.Fatal("围栏一条 os.* 都没扫到：src 根推错了，还是登记表全成了传说？")
	}
}
