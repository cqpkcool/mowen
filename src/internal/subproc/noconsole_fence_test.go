package subproc

// 整类围栏：仓库里每一处 exec.Command / exec.CommandContext 都必须过一遍 NoConsole。
//
// 为什么这一条要静态钉、而不是靠真机看屏幕：漏掉一处的症状是「跑到那个工具时闪一下黑窗」，
// 它不写日志、不报错、不进任何断言 —— 只有用户看得见。而这一族的调用点散在 git 快照、ripgrep、
// node runner、媒体处理、MCP stdio、后台 shell、OCR 这些互不相干的包里，
// 谁新增一处都不会想起另一处曾经踩过。
//
// 四条腿，缺一条这格就会假绿：
//  1. 逐个调用点查「三行之内有没有 subproc.NoConsole」；
//  2. 下限闸：扫到的调用点数少于 minSpawnSites 就 Fatalf（正则漂了 ⇒ 扫到空集合还算通过，
//     那是文本围栏最常见的失效形状）；
//  3. 正对照：已知那一处（filesnap 跑 git 的）必须被扫到，否则说明扫描根本没在跑；
//  4. 逐文件的「挂载数 ≥ 起进程数」：光看窗口会漏掉一种假绿 —— 同一文件里两处 spawn 挨着，
//     只挂了后面那一处，前面那处照样在三行窗口里读到别人的挂载。计数对不上就点名那个文件。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// minSpawnSites 是 2026-10-07 实测的调用点数（19 处）的下限，不是精确账：
// 新增调用点会让它变多（合法），而正则失配会让它掉到 0（必须红）。
const minSpawnSites = 15

var spawnRe = regexp.MustCompile(`\bexec\.Command(Context)?\(`)

func repoSrcRoot(t *testing.T) string {
	t.Helper()
	// 本包在 <repo>/src/internal/subproc，源码根是 <repo>/src。
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("算不出源码根：%v", err)
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		t.Fatalf("源码根 %s 不在（围栏扫不到文件时必须响，不能默默全绿）：%v", root, err)
	}
	return root
}

// fenceLines 折行尾：本仓工作树是 CRLF（792 份 .go 里 697 份带回车），
// 而不折的话带换行的锚点在 CRLF 正文里根本对不上 —— 症状是假绿，不是报错。
func fenceLines(b []byte) []string {
	return strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
}

func TestEverySpawnSiteGoesThroughNoConsole(t *testing.T) {
	root := repoSrcRoot(t)
	sites, missing := 0, 0
	var posControl bool
	err := filepath.Walk(root, func(path string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if fi.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := fenceLines(b)
		rel, _ := filepath.Rel(root, path)
		fileSites := 0
		for i, ln := range lines {
			if !spawnRe.MatchString(ln) {
				continue
			}
			fileSites++
			sites++
			if strings.Contains(rel, "filesnap.go") {
				posControl = true
			}
			// 三行之内：构造与挂载必须挨着。隔远了就等于没挂 —— 中间任何一条 return 都绕过它。
			hi := i + 4
			if hi > len(lines) {
				hi = len(lines)
			}
			if strings.Contains(strings.Join(lines[i:hi], "\n"), "subproc.NoConsole(") {
				continue
			}
			missing++
			t.Errorf("%s:%d 起了子进程却没挂 subproc.NoConsole：%s", rel, i+1, strings.TrimSpace(ln))
		}
		if calls := strings.Count(strings.Join(lines, "\n"), "subproc.NoConsole("); fileSites > 0 && calls < fileSites {
			missing++
			t.Errorf("%s 里 %d 处 spawn 只有 %d 处 subproc.NoConsole：有一处的挂载被邻近那处顶了包（窗口逐处看是看不出这种假绿的）", rel, fileSites, calls)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫源码根失败：%v", err)
	}
	if !posControl {
		t.Fatal("正对照没走到：filesnap.go 里那处 git 调用没被扫到，说明扫描本身没在跑（空集不算通过）")
	}
	if sites < minSpawnSites {
		t.Fatalf("只扫到 %d 处 exec.Command（下限 %d）：正则大概漂了，这一格已经量不到东西", sites, minSpawnSites)
	}
	if missing == 0 {
		t.Logf("全仓 %d 处 spawn 调用点，逐处都挂了 subproc.NoConsole", sites)
	}
}
