package web

// docs/git-management.md 的「文档↔代码↔测试」三方存活围栏（R12）。
//
// 为什么要钉一份文档：这份文档是 git 管理域的唯一出处，而它的失效方式是**静默**的——
// 用例被改名、路由被搬走、分片被重命名（`18-branch-pop.js` → `16b-branch-pop.js` 本周就发生过一次），
// 文档原样留着，读的人照着死钉去找就找不到。仓库外还有一份变异台账（scratch/gitmut/run_all.py），
// 它不在 CI 视野里，文档是它唯一的仓库内镜像。
//
// 三条口径抄自功能地图围栏（function_map_fence_test.go）的实战教训：
//   - 每个面都断言**识别到的条目数量级**（防「章节改名 → 切出空集 → 空集对空集 = 真」的假绿）；
//   - 路由核对前先把整行 `//` 注释剥掉——不剥的话文档腔的注释会替真实注册点作弊；
//   - 检测器自己配一条「必须失败」的对照用例：死钉检测器失灵的方式和它检测的缺陷一模一样。

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
)

const gitDocPath = "../../../docs/git-management.md"

var (
	gitDocTestRe   = regexp.MustCompile(`Test[A-Za-z0-9_]+`)
	gitDocRouteRe  = regexp.MustCompile(`/workspace/[a-z][a-z-]*`)
	gitDocFileRe   = regexp.MustCompile(`[A-Za-z0-9_./-]+\.(?:go|js|sh)\b`)
	gitGoLineCom   = regexp.MustCompile(`(?m)^\s*//.*$`)
	gitCorpusOnce  sync.Once
	gitTestSrcAll  string   // 所有 src/internal/**/*_test.go 拼接
	gitRepoFiles   []string // 仓库内相对路径（斜杠形），排除噪声目录
	gitDocErr      error
)

func gitCorpora(t *testing.T) (testSources string, repoFiles []string) {
	t.Helper()
	gitCorpusOnce.Do(func() {
		root := "../../../"
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", "tmp", "vendor", "dist", "build_tmp", "bak":
					return filepath.SkipDir
				}
				return nil
			}
			// 注意：WalkDir 会 Clean 根路径（"../../../" → "../.."），别拿 TrimPrefix(root) 还原相对路径。
			rel := filepath.ToSlash(p)
			gitRepoFiles = append(gitRepoFiles, rel)
			if strings.HasSuffix(rel, "_test.go") && strings.Contains(rel, "/src/internal/") {
				b, rerr := os.ReadFile(filepath.FromSlash(p))
				if rerr != nil {
					gitDocErr = rerr
					return nil
				}
				gitTestSrcAll += lf(string(b))
			}
			return nil
		})
	})
	if gitDocErr != nil {
		t.Fatalf("收集测试语料失败：%v", gitDocErr)
	}
	return gitTestSrcAll, gitRepoFiles
}

func gitDocDedup(matches []string) []string {
	set := map[string]bool{}
	for _, m := range matches {
		set[m] = true
	}
	out := make([]string, 0, len(set))
	for m := range set {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// P-1 文档点名的每一条测试用例都必须真的存在（func 形态，不是注释里的同名词）。
func TestGitDocTestNamesAreLive(t *testing.T) {
	names := gitDocDedup(gitDocTestRe.FindAllString(lf(readRepoFile(t, gitDocPath)), -1))
	if len(names) < 3 {
		t.Fatalf("文档里只认出 %d 条用例名（<3）：扫描正则或文档写法漂了，本围栏失明", len(names))
	}
	src, _ := gitCorpora(t)
	for _, n := range names {
		if !strings.Contains(src, "func "+n+"(") {
			t.Errorf("文档钉死的用例 %s 在任何 *_test.go 里都不存在（被改名/删除了？改文档或改围栏，别删本条）", n)
		}
	}
}

// P-2 文档路由表里的每条 /workspace/* 都真的注册在 handler 源码里（注释不算注册点）。
func gitDocMissingRoutes(doc, handlerSrc string) []string {
	routes := gitDocDedup(gitDocRouteRe.FindAllString(doc, -1))
	stripped := gitGoLineCom.ReplaceAllString(handlerSrc, "")
	var missing []string
	for _, r := range routes {
		if !strings.Contains(stripped, r) {
			missing = append(missing, r)
		}
	}
	return missing
}

func TestGitDocRoutesAreRegistered(t *testing.T) {
	doc := lf(readRepoFile(t, gitDocPath))
	var b strings.Builder
	fs, derr := os.ReadDir("../../../src/internal/web/handler")
	if derr != nil {
		t.Fatalf("读 handler 目录：%v", derr)
	}
	for _, e := range fs {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		bs, rerr := os.ReadFile(filepath.Join("../../../src/internal/web/handler", e.Name()))
		if rerr != nil {
			t.Fatalf("读 %s：%v", e.Name(), rerr)
		}
		b.WriteString(lf(string(bs)))
		b.WriteByte('\n')
	}
	all := gitDocRouteRe.FindAllString(doc, -1)
	if len(gitDocDedup(all)) < 8 {
		t.Fatalf("文档里只认出 %d 条 workspace 路由（<8）：路由表写法漂移，本围栏失明", len(gitDocDedup(all)))
	}
	for _, m := range gitDocMissingRoutes(doc, b.String()) {
		t.Errorf("文档引用的路由 %s 没有注册在任何 handler 源码里（死钉：端点被改名/删除）", m)
	}
}

// P-3 文档引用的每个文件（表格里的测试路径、正文里的分片名）在仓库里都找得到。
func gitDocMissingFilePins(doc string, repoFiles []string) []string {
	paths := gitDocDedup(gitDocFileRe.FindAllString(doc, -1))
	var missing []string
	for _, p := range paths {
		found := false
		for _, f := range repoFiles {
			if f == p || strings.HasSuffix(f, "/"+p) {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, p)
		}
	}
	return missing
}

func TestGitDocFilePinsExist(t *testing.T) {
	doc := lf(readRepoFile(t, gitDocPath))
	_, files := gitCorpora(t)
	if n := len(gitDocDedup(gitDocFileRe.FindAllString(doc, -1))); n < 30 {
		t.Fatalf("文档里只认出 %d 个文件钉（<30）：引用格式漂移，本围栏失明", n)
	}
	for _, m := range gitDocMissingFilePins(doc, files) {
		t.Errorf("文档引用的文件 %s 在仓库里不存在（被改名/删除？§11 表格与正文都要跟着改）", m)
	}
}

// P-4 检测器自检：三个「必挂」注入都必须被认出来。
// 死钉检测器若整体失明（路径解析全挂），它报出的同样是「零条有问题」。
func TestGitDocPinCheckerDetectsDeadPins(t *testing.T) {
	_, files := gitCorpora(t)
	if got := gitDocMissingRoutes("端点 `/workspace/no-such-endpoint-xyz`", "r.Post(p+\"/:id/workspace/branches\", h.x)"); len(got) != 1 || got[0] != "/workspace/no-such-endpoint-xyz" {
		t.Fatalf("路由检测器没认出注入的死钉：%v", got)
	}
	if got := gitDocMissingFilePins("见 `handler/no_such_file_xyz_test.go`", files); len(got) != 1 {
		t.Fatalf("文件检测器没认出注入的死钉：%v", got)
	}
	// 注释里的路由不算注册点：整行注释掉注册的 handler 必须仍被判死。
	if got := gitDocMissingRoutes("/workspace/branches", "// r.Post(p+\"/:id/workspace/branches\", h.x)"); len(got) != 1 {
		t.Fatalf("把注册整行注释掉后路由检测器失明（围栏纪律：先剥整行注释）：%v", got)
	}
}
