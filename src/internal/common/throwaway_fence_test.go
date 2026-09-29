package common

// 「一个判据只许有一处定义」这条围栏。
//
// 为什么要它：这一族两次出过同一件事——判据写得没错，但被抄成第二份，两份各自演化，
// 于是同一个 exe 在登录项那一侧是「跑完就没」、在数据根那一侧是「正经安装位置」。
// 光靠上面的行为测试拦不住这件事：抄走的那一份在自己的包里照样测得绿。
// 所以这里按**整个 src/internal** 扫：认得 go-build 那一类目录的代码只许有一处。
//
// 扫之前先洗注释，这一条不是讲究：这一族每一条「不要那样写」都写在邻近的注释里，
// 不洗的话「文档里提了一句 go-build」会红成「有人抄了第二份判据」，
// 而那种红会把人教成去删注释（删掉的都是理由，不是代码）。

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// soleDefinitionOf 判据的唯一出处：文件（相对 src/）+ 该文件里必须在代码里出现的关键串。
type soleDefinitionOf struct {
	file   string
	marker string
}

// throwawaySoleDefinitions 三条各自只能有一处：段名判据、路径折叠、以及对外那一句调用。
// 加了第二份却忘了同步第一份，是这个仓库里最贵的一类分叉。
var throwawaySoleDefinitions = []soleDefinitionOf{
	{"internal/common/throwaway.go", `"go-build"`},
	{"internal/common/throwaway.go", `func foldPathForCompare(`},
}

// TestThrowawayCriteriaHaveOneDefinition 全仓库（非测试 .go）里这些关键串只许出现在登记的那个文件。
func TestThrowawayCriteriaHaveOneDefinition(t *testing.T) {
	root, err := filepath.Abs("../..") // 模块根 = src/
	if err != nil {
		t.Fatalf("定位模块根失败：%v", err)
	}
	// hits[marker] = 命中的相对路径清单。一次扫描收集所有标记，别再为每条判据走一遍盘。
	hits := map[string][]string{}
	scanned := 0
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		raw, e := os.ReadFile(p)
		if e != nil {
			return nil
		}
		scanned++
		code := stripCommentsForFence(string(raw))
		for _, sd := range throwawaySoleDefinitions {
			if strings.Count(code, sd.marker) > 0 {
				hits[sd.marker] = append(hits[sd.marker], rel)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("扫描 src/ 失败：%v", err)
	}
	// 空集真是这类围栏最坏的失败形状：读不到源码、路径写错、洗注释洗过了头，都会让它永远绿。
	if scanned < 100 {
		t.Fatalf("整套 src/ 只扫到 %d 个非测试 .go 文件，判据不可信（别改阈值，查 WalkDir 的选路）", scanned)
	}
	for _, sd := range throwawaySoleDefinitions {
		got := hits[sd.marker]
		if len(got) != 1 || got[0] != sd.file {
			t.Errorf("判据 %s 有 %d 处：%v，期望只有 %s", sd.marker, len(got), got, sd.file)
		}
	}
}

// TestThrowawayCheckersDelegateToTheOneDefinition 钉两个下游真的在调唯一出处。
// 接线断了不会编译失败——旧写法在各自包里照样自测自绿，于是「一个 exe 两个答案」回来了。
func TestThrowawayCheckersDelegateToTheOneDefinition(t *testing.T) {
	cases := []struct {
		pkg, file, head string
		// 必须出现的调用形状。写成正则并容忍换行与尾逗号：gofmt 会把长实参拆成多行，
		// 按字面串比的话「排版」会红成「接线断了」，那种红会把人教成「别换行」。
		want *regexp.Regexp
		// 不许在自己包里抄回来的串（各自的旧写法）
		mustNot []string
	}{
		{"config", "aimgmt.go", "func defaultRootDir(",
			regexp.MustCompile(`common\.ThrowawayBuildDir\(\s*exePath\s*,\s*tempDir\s*,?\s*\)`),
			[]string{`"go-build"`, "withinDir(", "os.TempDir"}},
		{"autostart", "autostart.go", "func LooksLikeThrowawayBuild(",
			regexp.MustCompile(`common\.ThrowawayBuildDir\(\s*exePath\s*,\s*os\.TempDir\(\s*\)\s*,?\s*\)`),
			[]string{`"go-build"`, "pathKey(", "strings.Split"}},
	}
	for _, tc := range cases {
		src := stripCommentsForFence(readSiblingForFence(t, tc.pkg, tc.file))
		body := funcBodyForFence(t, src, tc.head)
		t.Run(tc.pkg+" 递事实不抄判据", func(t *testing.T) {
			if !tc.want.MatchString(body) {
				t.Errorf("%s 的 %s 不再调用唯一出处（少了 %s）：两处各算一份迟早分叉", tc.pkg, tc.head, tc.want)
			}
			for _, bad := range tc.mustNot {
				if strings.Contains(body, bad) {
					t.Errorf("%s 的 %s 里出现了 %q：判据被抄回了本包", tc.pkg, tc.head, bad)
				}
			}
		})
	}
}

// 排版不该被当成接线断了：把上面那条调用拆成 gofmt 的多行写法，判据必须照旧绿。
// （这一格是补出来的，不是讲究：按字面串比的第一版在真换行之后会恒红，而红的那个人没做错任何事。）
func TestDelegatePinReadsTheCallNotItsLayout(t *testing.T) {
	rx := regexp.MustCompile(`common\.ThrowawayBuildDir\(\s*exePath\s*,\s*tempDir\s*,?\s*\)`)
	wrapped := "\t\tdir = common.ThrowawayBuildDir(\n\t\t\texePath,\n\t\t\ttempDir,\n\t\t)\n"
	if !rx.MatchString(wrapped) {
		t.Errorf("拆成多行的同一条调用被判成没接线：%s", wrapped)
	}
	if rx.MatchString("\t\tdir = common.ThrowawayBuildDir(exePath, \"\")\n") {
		t.Error("临时目录那份事实没递进去（成了空串），这条必须红")
	}
}

// readSiblingForFence 读同模块另一个包的源码。围栏测试的靶子不在本包时按「包目录 + 文件名」读，
// 别按行号：这一族的行号会随注释漂移。
func readSiblingForFence(t *testing.T, pkg, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", pkg, name))
	if err != nil {
		t.Fatalf("读不到 %s/%s（围栏测试要以包目录为工作目录跑）：%v", pkg, name, err)
	}
	return string(raw)
}

// funcBodyForFence 按大括号配对切出函数体原文（从 head 起，含 head 那一行的后半段）。
func funcBodyForFence(t *testing.T, src, head string) string {
	t.Helper()
	i := strings.Index(src, head)
	if i < 0 {
		t.Fatalf("源码里找不到 %q", head)
	}
	open := strings.Index(src[i:], "{")
	if open < 0 {
		t.Fatalf("%q 后面没有函数体", head)
	}
	depth := 0
	for j := i + open; j < len(src); j++ {
		switch src[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[i+open+1 : j]
			}
		}
	}
	t.Fatalf("%q 的函数体没有闭合的大括号", head)
	return ""
}

// stripCommentsForFence 把行注释与块注释洗成空；字符串与字符字面量原样保留（"go-build" 是被判的东西，不是注释）。
//
// 这一份比 config 包里那一条更讲究，因为它扫的是**整个 src/**：单个文件里出不了的形状
// （字符字面量 '"'"、文件末尾没收口的串）在这里是必然会撞上的。撞上的形状要么正确带过，
// 要么老实写回原文 —— 切越界会把围栏自己 panic 成一片红，而那种红谁都不会去看内容。
func stripCommentsForFence(src string) string {
	var out strings.Builder
	for i := 0; i < len(src); {
		switch {
		case src[i] == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case src[i] == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				i = len(src)
			} else {
				i += 2 + end + 2
			}
		case src[i] == '"' || src[i] == '`' || src[i] == '\'':
			q := src[i]
			j := i + 1
			for j < len(src) && src[j] != q {
				// 反引号是原始串，里面的反斜杠不转义；只有 " 和 ' 要跳过 \\。
				if q != '`' && src[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(src) {
				// 串到文件末尾都没收口：整段原样带过，别再往前切一刀。
				out.WriteString(src[i:])
				i = len(src)
			} else {
				out.WriteString(src[i : j+1])
				i = j + 1
			}
		default:
			out.WriteByte(src[i])
			i++
		}
	}
	return out.String()
}

// 洗注释这条自己也要被证：它一旦把字符串里的 "//" 当注释切掉，上面那条就成了
// 「读不到判据所以永远不报」的假围栏 —— 那种绿比红更贵。
func TestStripCommentsForFenceKeepsStringsAndDropsComments(t *testing.T) {
	cases := []struct{ in, want string }{
		{"\tif seg == \"go-build\" { // 这一句才是判据\n", "\tif seg == \"go-build\" { \n"},
		{"\t// 注释里提一句 go-build 不算抄\n", "\t\n"},
		{"\t/* 块注释里有 \"go-build\" */x()", "\tx()"},
		{"\t_ = `原始串里的 // 不算注释`\n", "\t_ = `原始串里的 // 不算注释`\n"},
		// 这两条是整仓扫描撞出来的（不是设想）：字符字面量 '"x'' 里那个引号会把「串」起个头，
		// 不处理就一路吞到下一个引号，判据吞进「看不见」的那一段 ⇒ 围栏静默失明。
		{"\tif r == '\"' { x() }\n", "\tif r == '\"' { x() }\n"},
		{"\t_ = \"文件末尾没收口的串", "\t_ = \"文件末尾没收口的串"},
		// 原始串里的反斜杠不转义：把它当转义符会让收尾的反引号错一位，同样吞掉后面的代码。
		{"\t_ = `C:\\path\\` + \"go-build\"\n", "\t_ = `C:\\path\\` + \"go-build\"\n"},
	}
	for _, tc := range cases {
		if got := stripCommentsForFence(tc.in); got != tc.want {
			t.Errorf("stripCommentsForFence(%q) = %q，期望 %q", tc.in, got, tc.want)
		}
	}
}
