package impl

// 底纹这一族的结构围栏：钉的是「它只能读、不能写」与「三处调用点一枚都不能少」。
//
// 为什么要围栏而不是只靠行为用例：
//   · 三处调用点（段/run/格）里少接一处，纸面上只是某一种底纹不出现——那种坏法要用例覆盖
//     得给每处单独造夹具，而这一条按名字数就行。
//   · 底纹**没有**进写侧的补丁模型（spi.CharPatch / ParaPatch 里没这一位）。这不是巧合：
//     并进去要连带 Overlay 与 doc-format 的字段表一起动，那是契约面。围栏把这条界线钉住，
//     免得将来有人只给读数加了一位、发射器却发不出，长出一个「点了没反应」的假旋钮——
//     那种旋钮在页面上看得见、在后端发不出，正是本仓最忌讳的形状。
//   · 字符那一枚底纹必须排在具名突出色**之后**发射（Word 画的是底纹在上，CSS 同名属性后写的赢）。
//     次序换了外观就变，但两条声明都还在——行为用例只验「两枚色号都在」的话就看不见，
//     所以次序由这里现读源码定（TestShadeWinsOverHighlight 验的是另一头：纸面上真按这个次序发）。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// srcOf 读本包或邻近包里那一枚源文件（围栏一律现读，不抄常量）。
func srcOfShade(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("围栏读不到 %s：%v", rel, err)
	}
	return string(b)
}

// TestShadeNotInTheWritePatchModel 写侧的两个补丁模型里都不许有底纹那一位。
func TestShadeNotInTheWritePatchModel(t *testing.T) {
	for _, p := range []struct {
		name string
		typ  reflect.Type
	}{
		{"spi.CharPatch", reflect.TypeOf(spi.CharPatch{})},
		{"spi.ParaPatch", reflect.TypeOf(spi.ParaPatch{})},
	} {
		if f, ok := p.typ.FieldByName("Shade"); ok {
			t.Errorf("%s 长出了底纹那一位（%s）：写侧发不出它，页面会多个假旋钮。"+
				"真要接进写侧，得同时改发射器与 doc-format 字段表，并删掉这条围栏。", p.name, f.Type)
		}
	}
	// 反向对照：读数那一侧确实有这三枚，否则上面那条「没有」是空话。
	for _, p := range []struct {
		name string
		typ  reflect.Type
	}{
		{"spi.CharLayout", reflect.TypeOf(spi.CharLayout{})},
		{"spi.ParaLayout", reflect.TypeOf(spi.ParaLayout{})},
		{"spi.TableCell", reflect.TypeOf(spi.TableCell{})},
	} {
		if _, ok := p.typ.FieldByName("Shade"); !ok {
			t.Errorf("%s 少了 Shade 这一位：底纹读数无处可放，读侧等于没接", p.name)
		}
	}
}

// TestShadeReadSitesAreTheThreeCallers 三处调用点各一次，多一处少一处都算坏。
func TestShadeReadSitesAreTheThreeCallers(t *testing.T) {
	measure := srcOfShade(t, "docx_measure.go")
	objects := srcOfShade(t, "docx_objects.go")
	if got := strings.Count(measure, "wml.ShadeFill("); got != 2 {
		t.Errorf("docx_measure.go 里 ShadeFill 调用点 %d 处，期望 2（段与 run 各一枚）", got)
	}
	if got := strings.Count(objects, "wml.ShadeFill("); got != 1 {
		t.Errorf("docx_objects.go 里 ShadeFill 调用点 %d 处，期望 1（表格格）", got)
	}
	// 每一处都要真的赋给读数那一位，接错了对象就是「读了但没进 Layout」。
	for _, want := range []string{"pl.Shade = wml.ShadeFill(d.raw, pPr)", "cl.Shade = wml.ShadeFill(d.raw, rPr)"} {
		if !strings.Contains(measure, want) {
			t.Errorf("docx_measure.go 里没有 %s", want)
		}
	}
	if !strings.Contains(objects, "c.Shade = wml.ShadeFill(o.d.raw, tcPr)") {
		t.Error("docx_objects.go 没把格底纹落到 TableCell.Shade")
	}
}

// TestShadeEmissionOrderAndGates 发射侧三条：三处都画、字符那处排在突出色之后；
// 读侧那两条闸（图案档不画、十六进制取值域）不许被顺手放宽。
func TestShadeEmissionOrderAndGates(t *testing.T) {
	html := srcOfShade(t, "docx_html.go")
	// 三处调用点逐枚点名。注意 p/c 这两枚变量名会在别处复用（表格那一枚格也叫 c），
	// 所以「字符底纹排在突出色之后」只能按**出现次序**判，不能按第一次命中的下标判。
	if n := strings.Count(html, "cssHexColor(p.Shade)"); n != 1 {
		t.Errorf("段底纹的发射 %d 处，期望 1", n)
	}
	if n := strings.Count(html, "cssHexColor(c.Shade)"); n != 2 {
		t.Errorf("格底纹与字底纹的发射合起来 %d 处，期望 2（少一枚就是那一族的底色不上纸）", n)
	}
	if n := strings.Count(html, `cs.add("background-color", hex)`); n != 1 {
		t.Errorf("格底纹的发射 %d 处，期望 1（cs 那一枚只该在 td 的样式里出现一次）", n)
	}
	hi := strings.Index(html, "spi.HighlightRGB(c.Highlight)")
	if hi < 0 {
		t.Fatal("版式 HTML 里已经没有具名突出色那处发射，次序判据无从判起")
	}
	if strings.Index(html[hi:], "cssHexColor(c.Shade)") < 0 {
		t.Error("字符底纹的发射没有排在具名突出色之后：换序就成了突出色盖住底纹，而 Word 画的是底纹在上")
	}

	props := srcOfShade(t, "../wml/props.go")
	if !strings.Contains(props, `!strings.EqualFold(v, "clear")`) {
		t.Error("ShadeFill 不再判 w:val：图案档（pct25/diagStripe）会被画成一整块实心")
	}
	if !strings.Contains(props, "len(f) != 6") || !strings.Contains(props, "isHex6(f)") {
		t.Error("ShadeFill 的十六进制取值闸被放宽：那一串要直接落进 style 属性")
	}
	// 围栏自己的正对照：这条判据量得到真东西——把上面任一条改掉就该红。
	fset := token.NewFileSet()
	pf, err := parser.ParseFile(fset, "../wml/props.go", props, parser.DeclarationErrors)
	if err != nil {
		t.Fatalf("props.go 解析不过，围栏无从判起：%v", err)
	}
	var found bool
	ast.Inspect(pf, func(n ast.Node) bool {
		if d, ok := n.(*ast.FuncDecl); ok && d.Name.Name == "ShadeFill" {
			found = true
			return false
		}
		return true
	})
	if !found {
		t.Error("wml 包里已经没有 ShadeFill 了")
	}
}
