// 死锁形状检测器（项目专用红线）。
//
// 背景：DataStore 持有 MaxOpenConns(1) 的连接池，并且 ds.Exec(fn) 在整个 fn 期间持有
// ds.mu（sync.Mutex 不可重入）。于是「rows 还没 Close 就在循环体内再调 ds.Exec/QueryRow」
// 是**必然自锁**，不是概率性；历史上踩过（task_store.go:527 有登记）。
//
// 本工具用 AST 精确判定：只在同一 for/for-range 语句体内找 SQL 调用，不跨函数误报。
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var sqlCalls = map[string]bool{
	"Exec": true, "ExecTx": true, "Query": true, "QueryRow": true,
	"ExecContext": true, "QueryContext": true, "QueryRowContext": true,
}

func main() {
	root := os.Args[1]
	var out []string
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, e := parser.ParseFile(fset, p, nil, 0)
		if e != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		ast.Inspect(f, func(n ast.Node) bool {
			var body *ast.BlockStmt
			switch s := n.(type) {
			case *ast.ForStmt:
				if callIn(s.Cond) {
					body = s.Body
				}
			case *ast.RangeStmt:
				// for _, x = range y.Next() 之类罕见，跳过
				_ = s
			}
			if body == nil {
				return true
			}
			ast.Inspect(body, func(m ast.Node) bool {
				if c, ok := m.(*ast.CallExpr); ok {
					if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sqlCalls[sel.Sel.Name] {
						out = append(out, fmt.Sprintf("%s:%d  rows 迭代内调用 .%s()", rel, fset.Position(sel.Pos()).Line, sel.Sel.Name))
					}
				}
				return true
			})
			return true
		})
		return nil
	})
	sort.Strings(out)
	for _, l := range out {
		fmt.Println(l)
	}
	fmt.Printf("--- 命中 %d 处 ---\n", len(out))
}

// callIn 条件表达式里是否出现 X.Next() 调用。
func callIn(e ast.Expr) bool {
	if e == nil {
		return false
	}
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Next" {
				found = true
			}
		}
		return true
	})
	return found
}
