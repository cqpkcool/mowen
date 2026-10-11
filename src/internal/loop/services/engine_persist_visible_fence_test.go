package services

// 落库失败必须可见（本包自己的口径）：engine_run.go 里对 Loops/Runs/NodeRuns.Update 与
// Nodes/Edges.Delete 的每一处调用都必须接住 error 并出声（log.Warnf 或 persistFailed 标记）。
//
// 为什么用静态原文而不是行为测试：这些分支的行为就是「多打一行 WARN」，把全局日志 writer
// 的 stdout 换进测试里会与异步 channel 竞态，flaky 的测试比没有测试更糟。原文钉住裸调形状，
// 谁把 `if _, err :=` 改回 `e.deps.Loops.Update(loop)` 直接红。
//
// 阳性对照必需：扫描器若因剥注释/正则写错而恒不命中，「零裸调」就成了假绿 ——
// 对照用例把同一条规则跑在已知带裸调的字符串上，必须能抓出来。

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// readServiceFileForFence 读本包源文件原文（go test 的工作目录即包目录）。
func readServiceFileForFence(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", name, err)
	}
	return b
}

// barePersistCall 行首就是裸的落库调用（守卫写法 `if _, err := …` / `if derr := …` 不吃掉行首
// 缩进，因此匹配不到）；`_ = e.deps…Delete(` 这种显式丢弃同样按裸调论处 —— 丢弃与不接是同一件事。
var barePersistCall = regexp.MustCompile(`(?m)^[ \t]*(e\.deps\.(Loops|Runs|NodeRuns)\.Update\(|_ = e\.deps\.(Nodes|Edges)\.Delete\()`)

// stripGoComments 粗剥 // 行注释与 /* */ 块注释（够本用途：源串里没有需要保留的假注释字面量；
// 若注释里恰好写 e.deps.XxxUpdate( 行首形状，会被当裸调 —— 宁可误报不可漏报，本仓注释也不该长这样）。
func stripGoComments(src string) string {
	var out []string
	inBlock := false
	for _, line := range strings.Split(src, "\n") {
		if inBlock {
			if i := strings.Index(line, "*/"); i >= 0 {
				inBlock = false
				line = line[i+2:]
			} else {
				continue
			}
		}
		if i := strings.Index(line, "/*"); i >= 0 {
			if j := strings.Index(line[i+2:], "*/"); j >= 0 {
				line = line[:i] + line[i+2+j+2:]
			} else {
				inBlock = true
				line = line[:i]
			}
		}
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func TestEngineRunNoBarePersistUpdates(t *testing.T) {
	src := stripGoComments(string(readServiceFileForFence(t, "engine_run.go")))
	if m := barePersistCall.FindAllString(src, -1); len(m) > 0 {
		t.Fatalf("engine_run.go 存在 %d 处裸的落库 Update（error 被静默丢弃）：%s",
			len(m), strings.Join(m, "\n"))
	}
}

func TestBarePersistCallDetectorWorks(t *testing.T) {
	positive := "\te.deps.Loops.Update(loop)\n\tif _, err := e.deps.Runs.Update(run); err != nil {\n\t\tlog.Warnf(\"x\")\n\t}\n"
	if got := barePersistCall.FindAllString(positive, -1); len(got) != 1 {
		t.Fatalf("阳性对照失败：已知裸调认出 %d 处，期望 1", len(got))
	}
	// `_ = …Delete(` 显式丢弃与不接 error 是同一件事，必须被抓；守卫写法必须不吃进。
	delPositive := "\t_ = e.deps.Nodes.Delete(n.ID)\n\tif derr := e.deps.Edges.Delete(ed.ID); derr != nil {\n\t\tlog.Warnf(\"x\")\n\t}\n"
	if got := barePersistCall.FindAllString(delPositive, -1); len(got) != 1 {
		t.Fatalf("阳性对照失败：已知 `_ = Delete` 裸丢弃认出 %d 处，期望 1", len(got))
	}
	// 注释里出现的形状必须在剥离后消失，否则围栏会被注释里的引用撑成假红。
	commented := "// e.deps.Loops.Update(loop)\n/*\n _ = e.deps.Nodes.Delete(id)\n*/\n"
	if got := barePersistCall.FindAllString(stripGoComments(commented), -1); len(got) != 0 {
		t.Fatalf("注释剥离失败：剥后仍认出 %d 处", len(got))
	}
}
