package humanize

// 静态围栏：humanize.Click 必须给整条点击链绑定有界超时。
// 历史坑：rod 的 WaitInteractable/WaitEnabled 用元素自身 ctx 重试；批删 page ctx 是 10 分钟，
// 一个"看着可见、实际被遮挡/在动画中"的按钮（小红书"展开更多回复"）会让 Click 卡到 ctx 超时，
// 表现为整个删除流程跑一分钟一条不删。修复后 Click 必须 elem.Timeout(常量)，常量须 > 0 且有限。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"
	"time"
)

func TestClickBindsBoundedTimeout(t *testing.T) {
	if clickInteractableTimeout <= 0 || clickInteractableTimeout > 10*time.Second {
		t.Fatalf("clickInteractableTimeout=%v，应是 (0,10s] 的有界值", clickInteractableTimeout)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join("input.go"), nil, 0)
	if err != nil {
		t.Fatalf("解析 input.go 失败: %v", err)
	}
	var click *ast.FuncDecl
	ast.Inspect(file, func(n ast.Node) bool {
		if fn, ok := n.(*ast.FuncDecl); ok && fn.Name.Name == "Click" {
			click = fn
		}
		return true
	})
	if click == nil {
		t.Fatal("找不到 Click 函数")
	}

	// Click 体内必须出现 elem = elem.Timeout(clickInteractableTimeout)
	found := false
	ast.Inspect(click.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Timeout" {
			return true
		}
		if len(call.Args) == 1 {
			if id, ok := call.Args[0].(*ast.Ident); ok && id.Name == "clickInteractableTimeout" {
				found = true
			}
		}
		return true
	})
	if !found {
		t.Fatal("humanize.Click 未用 clickInteractableTimeout 绑定有界超时，会回归到无限等待卡死")
	}
}
