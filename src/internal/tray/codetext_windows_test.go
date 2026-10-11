//go:build windows

package tray

// 这一份只放一个共用 helper：本包所有「读带标签实现的源码文本」的静态围栏都要用它。
//
// 为什么这些判据只能读盘上那份文本：它们钉的是 `windows && desktop` 那几份实现
// （tray_fyne_windows.go / popup_windows.go），而无标签的测试二进制里根本没有那些文件，
// 编译与包测试对它们一个字都说不。
//
// 它原先住在 console_windows_test.go 里（那一份随「藏控制台」整族在 2026-10-07 退场），
// 而它有 29 个调用点分散在五份存活的围栏文件里 —— 所以搬出来单独一份，不塞进任何一个调用者。

import (
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"strings"
	"testing"
)

// codeTextOf 交出剥掉注释的代码文本。判据要读的是语句，而这一族每一条「不要那样做」
// 都在邻近的注释里被解释过一遍 —— 不剥注释的话，钉「不许出现某一句」的围栏会被
// 那句解释自己的注释命中。
func codeTextOf(t *testing.T, path string) string {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", path, err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	f.Comments = nil
	var sb strings.Builder
	if err := printer.Fprint(&sb, token.NewFileSet(), f); err != nil {
		t.Fatalf("打印 %s 失败：%v", path, err)
	}
	return sb.String()
}
