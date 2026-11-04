package impl

// 字符属性读数的「解不解主题」这条界线，只在源码的形状上看得见。
//
// 为什么必须用扫源码的方式判：行为用例只能钉**当下接了的那几处**。这一族的两头各自坏法不同——
//   - 把解出来的面名喂进写侧的合并底：屏幕上什么都没错，而那份文件从此改了主题也不跟着走；
//   - 读数那一侧漏接一处：症状是「标题与正文一个字体」，两种夹具各自都能全绿。
// 前者唯一的自动化读者就是这条围栏（TestWriteSideDoesNotMaterializeThemeFont 只覆盖 docx_format 那一条路，
// styleedit 与 docx_edit 两条它看不见）；后者靠「不许在非发射文件里用不解主题的入口」拦住。
//
// 三条各自盯一种走偏，判据都是**集合之间的关系**，不是点名的文件清单：
//   ① 发射器（调 wml.CharSlots 的文件）与解主题的读者（调 wml.ReadCharPrTheme 的文件）不许有交集。
//     CharSlots 是「把这些格子当这一格自己的直接格式写进文件」那一步，而主题记号的本职是
//     「跟着主题走」——一旦解成字面名再进这一步，记号就被钉死了。触发条件是 patch 点了字体那一族
//     （只改中日韩那一支就够），而**只加粗那类补丁不发射 rFonts**、行为用例当场抓不到（台账 A2/D1
//     实测存活过一轮）——所以这条界线只能由围栏守，不能指望甲腿。
//   ② 还用 wml.ReadCharPr（不解主题）的文件必须本身就是发射器。
//     这一条把「唯一正当的理由」写进判据：不解主题只因为它是写侧的合并底。
//     哪天有人在新的读数文件里抄一处 ReadCharPr 来「先看看值」，这里先红，
//     而不是让那一层永远读不到主题、等到有人报「字号对了字体没了」才发现。
//   ③ 每一处 ReadCharPrTheme 都必须真的把解法递进去（第三个实参不许是 nil）。
//     接了入口却传 nil 与「这份文件没有主题」同形：整族面名读成空串，
//     而所有断言「解出来是 X」的用例都会变成断言「是空」。
//
// 三条共用同一次扫描，所以它们不会各自读到不同时刻的源码。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// wordprocRoot 本围栏的扫描范围：整个 wordproc 包树。
//
// 为什么不扫全仓：这三个入口是 wordproc 的包内契约，全仓扫会把别的包里的同名标识符算进来，
// 而那条命中既不是发射器也不是合并底，只会把围栏变成噪声。
func wordprocRoot(t *testing.T) string {
	t.Helper()
	// 测试的工作目录是 impl/，范围往上一级。
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("取不到 wordproc 根目录：%v", err)
	}
	return root
}

// charPrSites 一次扫描的产出：三个入口各自落在哪些文件，以及解主题那一批里有没有递 nil。
type charPrSites struct {
	emit     map[string]bool // 调 wml.CharSlots 的文件
	themed   map[string]bool // 调 wml.ReadCharPrTheme 的文件
	unthemed map[string]bool // 调 wml.ReadCharPr 的文件
	nilArg   []string        // 调了 ReadCharPrTheme 但第三个实参是 nil 的位置
}

// scanCharPrSites 逐个文件收齐三个入口的调用位置。
//
// 只认 `wml.` 限定调用：props.go 自己内部（ReadCharPr 转调 ReadCharPrTheme）是同包直 call，
// 不加限定名，因而不会被算成一次「使用」——那正是想要的：底座包的内部转手不属于契约的两端。
func scanCharPrSites(t *testing.T) charPrSites {
	t.Helper()
	out := charPrSites{emit: map[string]bool{}, themed: map[string]bool{}, unthemed: map[string]bool{}}
	fset := token.NewFileSet()
	err := filepath.Walk(wordprocRoot(t), func(p string, info fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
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
		ast.Inspect(f, func(n ast.Node) bool {
			ce, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			se, ok := ce.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			x, ok := se.X.(*ast.Ident)
			if !ok || x.Name != "wml" {
				return true
			}
			switch se.Sel.Name {
			case "CharSlots":
				out.emit[p] = true
			case "ReadCharPrTheme":
				out.themed[p] = true
				// ③ 的判据：必须给满三个实参，且第三个不是字面 nil。
				// 只数「有没有第三个参数」会放过传一枚恒空函数的那种写法，但那已经要读类型才判得了；
				// 传 nil 是最省事也最隐蔽的坏法（看着像接了），先把它钉住。
				if len(ce.Args) != 3 || isNilIdent(ce.Args[2]) {
					out.nilArg = append(out.nilArg, fset.Position(ce.Pos()).String())
				}
			case "ReadCharPr":
				out.unthemed[p] = true
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 wordproc 失败：%v", err)
	}
	return out
}

// isNilIdent 这枚表达式是不是字面 nil（标识符名恰好是 "nil"）。
func isNilIdent(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "nil"
}

// TestThemeResolutionStaysOnTheReadSide ①②③：解主题只许住在读数那一侧。
func TestThemeResolutionStaysOnTheReadSide(t *testing.T) {
	s := scanCharPrSites(t)

	// 先把三件事各钉一次「非空」：整族被删时这条围栏必须变红，而不是对空集默认成立。
	// 少了这三句，「把主题那套连根拔掉」在围栏眼里就是①②③同时成立。
	if len(s.emit) == 0 {
		t.Errorf("没有任何文件调用 wml.CharSlots：字符写侧多半被删了，围栏不能对「没人在写」放行")
	}
	if len(s.themed) == 0 {
		t.Errorf("没有任何文件调用 wml.ReadCharPrTheme：主题参与被整族拆掉了")
	}
	if len(s.unthemed) == 0 {
		t.Errorf("没有任何文件调用 wml.ReadCharPr：写侧的合并底不该一个都没有，这条围栏就成了空转")
	}

	for p := range s.emit {
		if s.themed[p] {
			t.Errorf("%s 既调 wml.CharSlots 又调 wml.ReadCharPrTheme：发射器不许拿到解出来的主题面名。\n"+
				"合并底一旦带上面名，patch 点了字体那一族（哪怕只改中日韩那一支）就会把"+
				" w:ascii=\"主题面名\" 跟着同一枚 w:rFonts 钉进那一格，这份文件从此改了主题也不跟着走。"+
				"（只加粗那类补丁不发射 rFonts，行为用例抓不到这一族。）请把解主题留在读数侧。", relWordproc(t, p))
		}
	}
	for p := range s.unthemed {
		if !s.emit[p] {
			t.Errorf("%s 用了不解主题的 wml.ReadCharPr，但它不是发射器（该文件没有调用 wml.CharSlots）。\n"+
				"这一入口现在唯一的正当理由是「给写侧当合并底」；读数侧要用它，就等于那一层永远读不到主题，"+
				"症状是主题字体在部分层失灵。请改用 wml.ReadCharPrTheme 并把 ss.theme.latinOf 递进去。",
				relWordproc(t, p))
		}
	}
	for _, at := range s.nilArg {
		t.Errorf("%s 调 wml.ReadCharPrTheme 时第三个实参是 nil（或没给满三个）："+
			"接了入口却不递解法，整族面名会读成空串，与「这份文件没有主题」同形。", at)
	}
}

// relWordproc 报错时给出相对 wordproc 的路径，别让一长串绝对路径淹掉那条真判据。
func relWordproc(t *testing.T, path string) string {
	t.Helper()
	rel, err := filepath.Rel(wordprocRoot(t), path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}
