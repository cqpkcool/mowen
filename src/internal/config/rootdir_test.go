package config

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
)

// 这一族管的是「命令行与配置都没写根时，那份数据落在哪儿」。
//
// 为什么要单独写透：这一条判据的后果不在启动那一刻，而在**下一次**——数据根换了地方，用户
// 看到的是「我昨天建的任务不见了」，而他做过的动作只是换了个方式打开同一个程序。

func TestDefaultRootDirAnchorsToTheExecutableNotTheCwd(t *testing.T) {
	const userTemp = `C:\Users\alen\AppData\Local\Temp`
	cases := []struct {
		name string
		exe  string
		temp string
		want string
	}{
		{"安装目录里的 exe：根钉在它旁边",
			`D:\tools\mowen\server.exe`, userTemp, `D:\tools\mowen\.mowen`},
		{"go run 那份 exe 在临时构建目录里：不算安装位置，照旧按 cwd",
			userTemp + `\go-build1234\b001\exe\server.exe`, userTemp, ".mowen"},
		// 这一条是 drive64 实测来的（不是设想）：GOTMPDIR 一设，go run 那份 exe 就**不在 %TEMP% 下面**，
		// 而是落在构建缓存 %LOCALAPPDATA%\go-build\f9\…-d\server.exe。只盯 %TEMP% 的判据会把它
		// 当成安装位置 ⇒ 数据根钉进缓存里，go clean -cache 一把带走，而且每改一次代码换一套数据。
		{"构建缓存里的 exe（不在 %TEMP% 下）：同样不算安装位置",
			`C:\Users\alen\AppData\Local\go-build\f9\f9029a5181ab7944-d\server.exe`, userTemp, ".mowen"},
		{"exe 目录与临时目录是同一个", `C:\Temp\server.exe`, `C:\Temp`, ".mowen"},
		{"临时目录只是字面起头相同（C:\\Temporary）：那不是在里面",
			`C:\Temporary\mowen\server.exe`, `C:\Temp`, `C:\Temporary\mowen\.mowen`},
		{"拿不到 exe 位置（os.Executable 失败）：退化成 cwd 那一份，不是空串",
			"", `C:\Temp`, ".mowen"},
		{"相对路径的 exe：同样不当安装位置", "server.exe", `C:\Temp`, ".mowen"},
		{"没有临时目录这份事实时按安装位置处理", `D:\mowen\server.exe`, "", `D:\mowen\.mowen`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := defaultRootDir(tc.exe, tc.temp); got != tc.want {
				t.Errorf("defaultRootDir(%q, %q) = %q，期望 %q", tc.exe, tc.temp, got, tc.want)
			}
		})
	}
}

// 空串是这一族最糟的失败形状：根为空会让下面拼出来的路径落到文件系统根上
// （config.properties、desktop-window.json 从此写在 C:\ 或 D:\ 那里）。
func TestDefaultRootDirNeverReturnsEmpty(t *testing.T) {
	sep := string(filepath.Separator)
	for _, tc := range [][2]string{{"", ""}, {"  ", "  "}, {".", ""}, {"server.exe", "C:" + sep + "Temp"}} {
		if got := defaultRootDir(tc[0], tc[1]); strings.TrimSpace(got) == "" {
			t.Errorf("defaultRootDir(%q, %q) 回了空串：那会把数据根拼到文件系统根上", tc[0], tc[1])
		}
	}
}

func TestResolveRootDirPrecedence(t *testing.T) {
	sep := string(filepath.Separator)
	exe := func() (string, error) { return "D:" + sep + "install" + sep + "server.exe", nil }
	temp := func() string { return "C:" + sep + "Temp" }

	// 系统属性是进程级的，别的服务测试也可能写过：先清干净，跑完原样还回去。
	old := SysProp("ai.rootDir")
	t.Cleanup(func() { SetSysProp("ai.rootDir", old) })
	SetSysProp("ai.rootDir", "")

	t.Run("命令行显式给定的根压过一切，相对值仍按 cwd 解析", func(t *testing.T) {
		if got := resolveRootDir([]string{"--rootDir", "D:" + sep + "data"}, exe, temp); filepath.Clean(got) != filepath.Clean("D:"+sep+"data") {
			t.Errorf("--rootDir 空格写法没被认出来：%s", got)
		}
		if got := resolveRootDir([]string{"--rootDir=D:" + sep + "data2"}, exe, temp); filepath.Clean(got) != filepath.Clean("D:"+sep+"data2") {
			t.Errorf("--rootDir= 写法没被认出来：%s", got)
		}
		if got := resolveRootDir([]string{"--rootDir", "reldir"}, exe, temp); got != common.AbsNorm("reldir") {
			t.Errorf("调用方给的相对路径应当照 cwd 解析（不是照 exe），得到 %s", got)
		}
		if got := resolveRootDir([]string{"--rootDir", "D:" + sep + "first", "--rootDir", "D:" + sep + "second"}, exe, temp); !strings.HasPrefix(filepath.Clean(got), filepath.Clean("D:"+sep+"first")) {
			t.Errorf("同一面开关写两遍应当按第一个定案，得到 %s", got)
		}
	})

	t.Run("系统属性排在命令行之后、缺省之前", func(t *testing.T) {
		SetSysProp("ai.rootDir", "D:"+sep+"fromprop")
		if got := resolveRootDir(nil, exe, temp); !strings.Contains(filepath.Clean(got), "fromprop") {
			t.Errorf("没给 --rootDir 时应当用 ai.rootDir，得到 %s", got)
		}
		if got := resolveRootDir([]string{"--rootDir=D:" + sep + "fromcli"}, exe, temp); !strings.Contains(filepath.Clean(got), "fromcli") {
			t.Errorf("命令行应当压过系统属性，得到 %s", got)
		}
		SetSysProp("ai.rootDir", "   ")
	})

	t.Run("什么都没写时才轮到缺省根", func(t *testing.T) {
		got := resolveRootDir([]string{"--port=8080"}, exe, temp)
		if want := filepath.Clean("D:" + sep + "install" + sep + ".mowen"); filepath.Clean(got) != want {
			t.Errorf("缺省根应当钉在 exe 目录（%s），得到 %s", want, got)
		}
		if !filepath.IsAbs(got) {
			t.Errorf("缺省根必须是绝对路径，得到 %s", got)
		}
	})

	t.Run("取不到 exe 位置时不炸、也不给空根", func(t *testing.T) {
		got := resolveRootDir(nil, func() (string, error) { return "", errors.New("拿不到") }, temp)
		if strings.TrimSpace(got) == "" || !filepath.IsAbs(got) {
			t.Errorf("os.Executable 失败时应当退化成 cwd 下面那一份绝对路径，得到 %q", got)
		}
	})
}

// 这一格钉的是**接线**而不是判据：两个注入点在真路上只有一处调用，填错成 os.Getwd、或者干脆
// 填成常量，编译与上面那几格都照不出来（行为测试吃的是注入的那两份）。于是「缺省根真的跟着
// exe 走」这件事在生产路径上有没有生效，只能静态钉这一条。
func TestResolveRootDirWiresTheRealHostFacts(t *testing.T) {
	src := readGoSourceForFence(t, "aimgmt.go")
	// 读代码之前先洗注释：这一族每一条「不要那样做」都写在邻近的注释里，不洗的话
	// 「注释里提了一句 os.Getwd」就会红成「接线填错了」，而那种红会把人教成去删注释。
	body := stripGoComments(funcBodyOf(t, src, "func ResolveRootDir("))
	// 尾逗号那一条是实测补的，不是讲究：把这一句拆成多行（gofmt 的写法）之后最后一个实参
	// 后面会多一个逗号，`os.TempDir\s*\)` 就成了恒红的判据 —— 那种红会把人教成「别换行」。
	if !regexp.MustCompile(`resolveRootDir\(\s*args\s*,\s*os\.Executable\s*,\s*os\.TempDir\s*,?\s*\)`).MatchString(body) {
		t.Error("ResolveRootDir 不再把真实宿主事实递给 resolveRootDir：这一行填错也编译得过")
	}
	// 注入点接上了不算完，里面还得真的用上：tempDir 那份事实被划掉之后 os.Executable 仍然递进来了，
	// 而「go run 那份 exe 不算安装位置」这条豁免就此静默消失（参数没用上在 Go 里连 unused 都不报）。
	// 这一条读的是**内层**那一份函数体 —— 把它写成读 body（外层）会与上面那条互斥：外层见到
	// defaultRootDir( 恰恰是下一格要判罚的形状。两半各读各的，才钉得住「一层只递事实、一层才算」。
	if !regexp.MustCompile(`defaultRootDir\(\s*path\s*,\s*tempDir\(\s*\)\s*\)`).MatchString(
		stripGoComments(funcBodyOf(t, src, "func resolveRootDir("))) {
		t.Error("resolveRootDir 没把临时目录那份事实递给 defaultRootDir：豁免会静默失效")
	}
	if regexp.MustCompile(`defaultRootDir\(`).MatchString(body) {
		t.Error("缺省根的计算应当只住在 resolveRootDir 里：两处各算一份迟早分叉")
	}
	// 三层来源的读取也要各只有一处：命令行那两层若被抄成第二份，两边会分叉。
	if n := strings.Count(stripGoComments(src), `"ai.rootDir"`); n != 1 {
		t.Errorf(`系统属性这个键在文件里出现 %d 次，应为 1（两处读 = 两条口径）`, n)
	}
}

// stripGoComments 把行注释与块注释洗成空，字符串字面量原样保留（"http://" 那种不是注释）。
func stripGoComments(src string) string {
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
		case src[i] == '"':
			j := i + 1
			for j < len(src) && src[j] != '"' {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			out.WriteString(src[i : j+1])
			i = j + 1
		case src[i] == '`':
			j := strings.IndexByte(src[i+1:], '`')
			if j < 0 {
				j = len(src)
			} else {
				j += i + 2
			}
			out.WriteString(src[i : j+1])
			i = j + 1
		default:
			out.WriteByte(src[i])
			i++
		}
	}
	return out.String()
}

// 洗注释这条本身也要被证：它一旦把字符串里的 "//" 当注释切掉，上面那格就成了
// 「读不到接线所以永远不报」的假围栏 —— 那种绿比红更贵。
func TestStripGoCommentsKeepsStringsAndDropsComments(t *testing.T) {
	cases := []struct{ in, want string }{
		{"\treturn f(a, b) // 走 os.Getwd 也一样\n", "\treturn f(a, b) \n"},
		{`	dir := "http://x/y" // 协议头不是注释` + "\n", `	dir := "http://x/y" ` + "\n"},
		{"/* 块\n多行 */x()", "x()"},
		{"\t// 计算住在 defaultRootDir(见下)\n\treturn resolveRootDir(args, os.Executable, os.TempDir)\n",
			"\t\n\treturn resolveRootDir(args, os.Executable, os.TempDir)\n"},
		{"\t_ = `原始串里有 // 和 /* 都不算注释`\n", "\t_ = `原始串里有 // 和 /* 都不算注释`\n"},
	}
	for _, tc := range cases {
		if got := stripGoComments(tc.in); got != tc.want {
			t.Errorf("stripGoComments(%q) = %q，期望 %q", tc.in, got, tc.want)
		}
	}
}

// readGoSourceForFence 读同包源码。围栏测试的靶子与判据在同一个文件里时，读文件名而不是
// 行号：这一族的行号会随注释漂移（函数地图那一条已经为此专门做过重定位）。
func readGoSourceForFence(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读不到 %s（围栏测试要以包目录为工作目录跑）：%v", name, err)
	}
	return string(raw)
}

// funcBodyOf 按大括号配对切出一个函数体的原文（从 head 起，含 head 那一行的后半段）。
func funcBodyOf(t *testing.T, src, head string) string {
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
