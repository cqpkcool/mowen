package web

// 单文件体量围栏。
//
// 为什么需要：本仓库曾有 6 个 1,000 行以上的单文件（app.js 13,436 / style.css 5,328 /
// engine.go 1,540 / default_agent.go 1,208 / index.html 1,290 …），定位一个函数要滚过几千行，
// 而且这类文件只会单调变长——没有任何信号提醒「这里该拆了」。2026-09 那轮把它们按职责切开
// （Go 同包分文件；前端切成 static/split/<目标>/*.分片，由 webstatic.Read 拼接后下发），
// 这里把成果钉住：任何新的超千行文件、或把已有文件重新堆回千行以上，都直接失败。
//
// 口径：
//   - Go：测试文件同样计入（否则新加一个三千行的测试文件不会有人拦），但按本轮清理档位
//     （只清死码 + 合并重复，不拆测试）保留现状，两个既有超线测试文件登记在 allowlist 里；
//   - 前端：static/ 下全部文件（含 split/ 分片，分片也是真实交付单元），跳过 vendor/；
//   - docs/、e2e/、*.sql 不在范围内（文档长是优点，e2e 套件另有条目数契约）。

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// maxFileLines 单个源文件的行数上限。
const maxFileLines = 1000

// sizeAllowlist 已知超限文件 → 为什么暂不拆。新增条目必须写清理由；文件拆好后条目必须删掉
// （由 TestNoOversizedSourceFiles 的后半段强制，否则名单自己会变成新的死码）。
var sizeAllowlist = map[string]string{
	"internal/review/impl/review_service_test.go": "测试文件：本轮档位为「只清死码+合并重复」，不拆测试",
	"internal/loop/services/templates_test.go":    "测试文件：同上",
	// 这个分片装的是 app.js 里 1,057 行、无法从中间安全切开的 renderNodeTree（分片已逐字节验证）。
	// 拆它属于「会改行为的重构」，不在本轮档位内。
	"internal/web/static/split/app.js/10-timeline-node-tree.js": "renderNodeTree 是 1,057 行不可分割整体，拆开需改行为",
}

type oversizeFile struct {
	rel   string
	lines int
}

// TestNoOversizedSourceFiles 全仓库不得出现超千行的 Go 非测试文件与前端文件。
func TestNoOversizedSourceFiles(t *testing.T) {
	root, err := filepath.Abs("../..") // 模块根 = src/
	if err != nil {
		t.Fatalf("定位模块根失败：%v", err)
	}
	var over []oversizeFile
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !inSizeFenceScope(rel) {
			return nil
		}
		if n := countFileLines(t, p); n > maxFileLines {
			over = append(over, oversizeFile{rel, n})
		}
		return nil
	}); err != nil {
		t.Fatalf("遍历 %s 失败：%v", root, err)
	}

	sort.Slice(over, func(i, j int) bool { return over[i].rel < over[j].rel })
	set := map[string]int{}
	for _, o := range over {
		set[o.rel] = o.lines
	}
	var fresh, stale []string
	for _, o := range over {
		if _, ok := sizeAllowlist[o.rel]; !ok {
			fresh = append(fresh, o.rel+"（"+strconv.Itoa(o.lines)+" 行）")
		}
	}
	for path, why := range sizeAllowlist {
		if _, ok := set[path]; !ok {
			stale = append(stale, path+"（理由："+why+"）")
		}
	}
	sort.Strings(stale)
	if len(fresh) > 0 || len(stale) > 0 {
		t.Fatalf("体量围栏失败：\n超出 %d 行且未登记：%s\n已不再超限、请把 allowlist 条目删掉：%s",
			maxFileLines, strings.Join(fresh, ", "), strings.Join(stale, ", "))
	}
}

// inSizeFenceScope 判定相对路径是否受本围栏约束。
func inSizeFenceScope(rel string) bool {
	switch {
	case strings.HasPrefix(rel, "internal/web/static/vendor/"):
		return false // 第三方库，体量不由我们负责
	case strings.HasPrefix(rel, "internal/web/static/"):
		return true
	case strings.HasPrefix(rel, "testdata/"), strings.HasPrefix(rel, "workspace/"):
		return false
	default:
		return strings.HasSuffix(rel, ".go")
	}
}

// countFileLines 数行（末行无换行符也算一行）。
func countFileLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", path, err)
	}
	b = []byte(strings.TrimRight(string(b), "\n"))
	if len(b) == 0 {
		return 0
	}
	return 1 + strings.Count(string(b), "\n")
}

// TestSplitFragmentsHaveNoOrphanTarget 分片目录必须对应一个真实交付目标。
// 拦两类漂移：目录名写错（目标永远拿不到拼接结果）、整体文件没删（同一资源静默存在两份，
// webstatic.Read 只读分片，改整体文件就成了「改了没反应」的经典坑）。
func TestSplitFragmentsHaveNoOrphanTarget(t *testing.T) {
	dir := filepath.Join("static", "split")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", dir, err)
	}
	if len(ents) == 0 {
		t.Fatalf("%s 下没有任何分片目录：本轮拆分已丢失", dir)
	}
	for _, e := range ents {
		if !e.IsDir() {
			t.Fatalf("static/split/%s：分片根下只允许「目标名」目录", e.Name())
		}
		if _, err := staticFS.ReadFile("static/" + e.Name()); err == nil {
			t.Fatalf("static/split/%s/ 与整体文件 static/%s 同时存在：分片应替换整体文件，否则改整体文件永不生效", e.Name(), e.Name())
		}
		sub, err := os.ReadDir(filepath.Join(dir, e.Name()))
		if err != nil || len(sub) == 0 {
			t.Fatalf("static/split/%s/ 里没有分片（空目录只会让拼接结果为空）", e.Name())
		}
	}
}
