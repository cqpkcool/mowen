package tray

// systray 的引用必须只留在 Windows 那一侧。
//
// 为什么这条围栏值得单独一份，而不是靠「编译不过自然会知道」：
// fyne.io/systray 的 macOS 实现是 Objective-C（文件里有 #import，走 cgo），
// 而本仓库的桌面路线靠的是 CGO_ENABLED=0 那三档交叉编译（windows/amd64、windows/arm64、linux）。
// 一旦有人在**没有构建约束的文件**里 import 它 —— 比如为了让 mac 也有托盘，
// 或者只是想在跨平台的代码里调一下 systray.SetTooltip —— 交叉编译当场就塌。
// 更糟的是塌的方式：go build 只在被交叉编译的那台机器上失败，
// 而开发机（Windows）上 `go build ./...` 与包测试全都绿。

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const systrayImportPath = "fyne.io/systray"

// importsSystray 认的是**真的 import 那一句**，不是文件里出现了这个路径串。
//
// 为什么不能用文本比对：本文件自己就得写下那个路径（它是判据的主语），文本比对会把自己
// 判成一个跨平台的引用者 —— 一条只会红的围栏最后一定被人加白名单，那才是真的失守。
// 走 parser 还顺带把「注释里提一句 systray」排除掉了，判据更准。
func importsSystray(t *testing.T, path string) bool {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
	if err != nil {
		// 解析不动就交给上一条判据去管（本包的围栏一律读得进自己的源码）；
		// 在这里静默跳过会让一个语法正常但引了 cgo 的文件躲过检查。
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	for _, imp := range f.Imports {
		if strings.Trim(imp.Path.Value, `"`) == systrayImportPath {
			return true
		}
	}
	return false
}

// buildTagOf 取文件顶部那条构建约束（go/build 会把它解析成 Constraint，这里只要原文）。
func buildTagOf(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("打开 %s 失败：%v", path, err)
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := f.Read(buf)
	// 构建约束必须在包声明之前，扫前 4096 字节足够；再往后读到的是正文，
	// 而正文里出现 `//go:build` 是别人的代码片段，不该被当成本文件的约束。
	for _, ln := range strings.Split(string(buf[:n]), "\n") {
		ln = strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "package ") {
			break
		}
		if strings.HasPrefix(ln, "//go:build") || strings.HasPrefix(ln, "// +build") {
			return ln
		}
	}
	return ""
}

func TestSystrayImportIsWindowsOnly(t *testing.T) {
	var importers []string
	scanned := 0
	err := filepath.Walk("..", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		scanned++
		if !importsSystray(t, path) {
			return nil
		}
		importers = append(importers, path)
		tag := buildTagOf(t, path)
		if !strings.Contains(tag, "windows") {
			t.Errorf("%s 引了 %s 却没有 windows 构建约束（本文件顶上是 %q）：macOS 那一侧是 cgo，"+
				"这一句会让 CGO_ENABLED=0 的三档交叉编译当场塌，而开发机上什么都不会红",
				path, systrayImportPath, tag)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历源码失败：%v", err)
	}
	// 两条空集自废：扫了 0 个文件，或者根本没人引它 —— 后者说明壳那一层又退场了，
	// 这条围栏就此失去对象，留着它只会让人以为还有 cgo 风险。
	if scanned < 20 {
		t.Fatalf("只扫了 %d 个 .go 文件，不像整个 internal：这条围栏没有落点", scanned)
	}
	if len(importers) == 0 {
		t.Fatalf("没有任何文件引 %s：托盘的壳不再用它，围栏该跟着换对象，而不是留一条恒真的空判据", systrayImportPath)
	}
	if len(importers) > 3 {
		t.Errorf("引 systray 的文件有 %d 个（%v）：这一层该只在一个壳文件里，散开之后 cgo 风险也散开了",
			len(importers), importers)
	}
}
