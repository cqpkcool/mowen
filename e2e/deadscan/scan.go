// 死码检测器：扫描 Go 源码树，找出「除自身声明外零引用」的顶层声明。
//
// 判死口径（宁可漏报也不误报）：
//  1. 语料 = 全部 .go（分 prod / test 两组）；标识符出现次数 = 所有 ast.Ident 名字符号，
//     方法调用 r.Foo() 的 Sel 也是一个 Ident，所以能被计到。
//  2. 声明处自身那一次要扣掉；同一名字在同一文件多次声明（很少见）按次数扣。
//  3. 方法若被任何 interface 声明过同名方法 → 豁免（可能是在满足接口，没有直接调用点）。
//  4. 知名隐式调用方法名（MarshalJSON/String/Error/Close/ServeHTTP…）豁免。
//  5. main / init / Test* / Benchmark* 豁免。
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type decl struct {
	kind string // func / method / type / const / var
	recv string // 方法的接收者类型
	name string
	pos  token.Position
	n    int // 该文件里这个名字的声明次数
}

var reWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

func relOf(root, p string) string {
	r, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(r)
}

var implicitMethods = map[string]bool{
	"MarshalJSON": true, "UnmarshalJSON": true, "MarshalText": true, "UnmarshalText": true,
	"MarshalYAML": true, "UnmarshalYAML": true, "String": true, "Error": true,
	"Scan": true, "Value": true, "ServeHTTP": true, "Close": true,
	"Read": true, "Write": true, "Seek": true, "Flush": true,
	"GoString": true, "Format": true, "IsZero": true, "Len": true, "Less": true, "Swap": true,
}

func main() {
	root := os.Args[1]
	mode := "prod"
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}

	var prodFiles, testFiles []string
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		if strings.HasSuffix(p, "_test.go") {
			testFiles = append(testFiles, p)
		} else {
			prodFiles = append(prodFiles, p)
		}
		return nil
	})

	// 1) 收集声明
	var decls []decl
	declCount := map[string]int{}
	fset := token.NewFileSet()
	files := append(append([]string{}, prodFiles...), testFiles...)
	for _, p := range files {
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			continue
		}
		isTest := strings.HasSuffix(p, "_test.go")
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				kind := "func"
				recv := ""
				if d.Recv != nil {
					kind = "method"
					recv = recvTypeName(d.Recv)
				}
				if isTest {
					continue
				}
				dd := decl{kind: kind, recv: recv, name: d.Name.Name, pos: fset.Position(d.Name.Pos()), n: 1}
				decls = append(decls, dd)
				declCount[key(dd)]++
			case *ast.GenDecl:
				if isTest {
					continue
				}
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						dd := decl{kind: "type", name: s.Name.Name, pos: fset.Position(s.Name.Pos()), n: 1}
						decls = append(decls, dd)
						declCount[key(dd)]++
					case *ast.ValueSpec:
						kind := "var"
						if d.Tok == token.CONST {
							kind = "const"
						}
						for _, n := range s.Names {
							if n.Name == "_" {
								continue
							}
							dd := decl{kind: kind, name: n.Name, pos: fset.Position(n.Pos()), n: 1}
							decls = append(decls, dd)
							declCount[key(dd)]++
						}
					}
				}
			}
		}
	}

	// 2) 统计引用
	countIn := func(list []string) map[string]int {
		c := map[string]int{}
		for _, p := range list {
			f, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					c[id.Name]++
				}
				return true
			})
		}
		return c
	}
	prodUse := countIn(prodFiles)
	testUse := countIn(testFiles)

	// 2b) Go 字符串字面量里的标识符：围栏测试常按**源码文本**钉住某个声明
	//     （如 popup_shape_windows_test 的 Win32 常量对照表、chat_producing_window_test 的
	//     "func (b *SessionOutputBus) HasBuffer("）。AST 里它不是 Ident，会被误判成死码，
	//     所以单独归成 STRONLY 一类 —— 永不自动删。
	litIdent := map[string]int{}
	for _, p := range files {
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if bl, ok := n.(*ast.BasicLit); ok && bl.Kind == token.STRING {
				for _, m := range reWord.FindAllString(bl.Value, -1) {
					litIdent[m]++
				}
			}
			return true
		})
	}

	// 3) 接口方法名集合（用于豁免「满足接口」的方法）
	ifaceMethods := map[string]bool{}
	for _, p := range files {
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			it, ok := n.(*ast.InterfaceType)
			if !ok {
				return true
			}
			for _, m := range it.Methods.List {
				for _, nm := range m.Names {
					ifaceMethods[nm.Name] = true
				}
			}
			return true
		})
	}

	type row struct {
		d    decl
		prod int
		test int
	}
	var rows []row
	seen := map[string]bool{}
	for _, d := range decls {
		if d.name == "main" || d.name == "init" || d.name == "_" {
			continue
		}
		if strings.HasPrefix(d.name, "Test") || strings.HasPrefix(d.name, "Benchmark") || strings.HasPrefix(d.name, "Example") {
			continue
		}
		if d.kind == "method" && (implicitMethods[d.name] || ifaceMethods[d.name]) {
			continue
		}
		pu := prodUse[d.name] - declCount[key(d)]
		tu := testUse[d.name]
		if pu < 0 {
			pu = 0
		}
		if mode == "prod" && pu > 0 {
			continue
		}
		if mode == "test" && (pu > 0 || tu > 0) {
			continue
		}
		if litIdent[d.name] > 0 {
			fmt.Printf("STRONLY\t%s\t%s\t%s\t%s:%d\n", d.kind, d.recv, d.name, relOf(root, d.pos.Filename), d.pos.Line)
			continue
		}
		k := fmt.Sprintf("%s|%s|%s|%d", d.kind, d.recv, d.name, d.pos.Line)
		if seen[k] {
			continue
		}
		seen[k] = true
		rows = append(rows, row{d: d, prod: pu, test: tu})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].d.kind != rows[j].d.kind {
			return rows[i].d.kind < rows[j].d.kind
		}
		return rows[i].d.pos.Filename < rows[j].d.pos.Filename
	})
	for _, r := range rows {
		d := r.d
		rel, _ := filepath.Rel(root, d.pos.Filename)
		if r.test > 0 {
			fmt.Printf("TESTONLY\t%s\t%s\t%s\t%s:%d\n", d.kind, d.recv, d.name, rel, d.pos.Line)
		} else {
			fmt.Printf("DEAD\t%s\t%s\t%s\t%s:%d\n", d.kind, d.recv, d.name, rel, d.pos.Line)
		}
	}
	fmt.Printf("--- total %d ---\n", len(rows))
}

func key(d decl) string {
	return d.pos.Filename + "|" + d.recv + "|" + d.name
}

func recvTypeName(fl *ast.FieldList) string {
	if fl == nil || len(fl.List) == 0 {
		return ""
	}
	e := fl.List[0].Type
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		default:
			if id, ok := e.(*ast.Ident); ok {
				return id.Name
			}
			return ""
		}
	}
}
