package tray

// 读源码用的四个小工具，给 procs_windows_test.go 的「表必须跟着 winapi 走」那一格用。
//
// 放在没有构建约束的文件里：它们只做文本处理，跨平台都能编译；真正调用它们的那一格是
// Windows 专属的（它要读的那个文件带 windows 构建约束）。

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

const winapiSourceFile = "winapi_windows.go"

// procDeclRe 认的是本包唯一的 proc 声明形状：`procXxx = someDLL.NewProc("RealName")`。
//
// 正则收窄到「必须带 NewProc("…")」而不是泛匹配 proc 开头的行：放宽之后注释里那句
// 「Shell_NotifyIcon 在 shell32」也会被认成一条声明，表里就得凭空多列一个不存在的符号。
var procDeclRe = regexp.MustCompile("^\\s*(proc\\w+)\\s*=\\s*(\\w+)\\.NewProc\\(\"([^\"]+)\"\\)$")

func readWinapiSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(winapiSourceFile)
	if err != nil {
		t.Fatalf("读不到 %s（测试的工作目录就是包目录，读不到说明这个包的结构变了）: %v", winapiSourceFile, err)
	}
	if len(b) < 400 {
		t.Fatalf("%s 只有 %d 字节，不像被扫的那一份源码", winapiSourceFile, len(b))
	}
	return string(b)
}

func splitLines(s string) []string {
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// procDecl 从一行里认出一条 proc 声明，返回 (入口点名, DLL 归属, 是否命中)。
func procDecl(line string) (name, dll string, ok bool) {
	m := procDeclRe.FindStringSubmatch(line)
	if m == nil {
		return "", "", false
	}
	return m[3], m[2] + ".dll", true
}

// stripLineComments 去掉行尾注释，但**只在字符串之外**认 `//`。
//
// 为什么要按引号走而不是 `strings.Index(line, "//")` 一刀切：本包源码里有
// `strings.Contains(s, "//")` 这类判据（路径那族），一刀切会把它从中间截断，
// 于是那一行不再是一条声明 —— 少认出的是**被检的那一侧**，围栏会静默变松而不是报错。
//
// 为什么单引号也要处理：rune 字面量 `'"'` 会让「只看双引号」的版本从这一格起就把后面的
// 内容当字符串，一路吞掉真正的结尾。找不到闭合定界符的行**整行原样带走**，不猜 ——
// 宁可多算一行注释，也不要少认一条声明。
func stripLineComments(s string) string {
	lines := splitLines(s)
	for i, line := range lines {
		var b strings.Builder
		var quote byte
		for j := 0; j < len(line); j++ {
			c := line[j]
			if quote != 0 {
				b.WriteByte(c)
				if c == '\\' && quote == '"' && j+1 < len(line) {
					j++
					b.WriteByte(line[j])
					continue
				}
				if c == quote {
					quote = 0
				}
				continue
			}
			if c == '"' || c == '\'' {
				quote = c
				b.WriteByte(c)
				continue
			}
			if c == '/' && j+1 < len(line) && line[j+1] == '/' {
				break
			}
			b.WriteByte(c)
		}
		if quote != 0 {
			lines[i] = line
			continue
		}
		lines[i] = b.String()
	}
	return strings.Join(lines, "\n")
}
