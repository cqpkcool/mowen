package web

// docs/project-function-map.md 的死钉围栏。
//
// 为什么要给一份「文档」加测试：这份文档是本轮清理（删表 / 删死码 / 删零调用接口）的
// **唯一依据**。依据本身没人核对过，就等于让一次删除决策建立在一份可能已经陈旧的清单上
// —— 而文档类产物的失效方式恰好是静默的：代码改了、文档没改，读的人看不出来。
//
// 四组双向集合核对（F-1 路由 / F-2 表 / F-3 节点与预设 / F-6 前端分片）+ 一组引用存活核对（F-4）
// + 一组注册原文核对（F-5）：
//   - 双向：文档多写一条（幻觉）和少写一条（漏记）都判红。单向「文档里的都在代码里」
//     只治得了前者，而清理时真正危险的是后者 —— 漏记的表会被当成"没人用"删掉。
//   - 正对照：每组都断言识别到的条目数量级（路由 ≥100、表 ≥20…）。少了这一条，
//     「章节标题被改名 → 切出空集 → 双向比对两边都空 → 通过」就是典型的假绿。
//   - F-4 单独有一个"必须失败"的对照用例（TestFunctionMapCitationCheckerDetectsDeadPins），
//     因为死钉检测器本身也会以同一种方式失灵：路径解析全挂时，它同样会报"零条引用有问题"。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/embed"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/nodes"
)

const functionMapDocPath = "../../../docs/project-function-map.md"

// fenceDocPaths 受 F-4 死钉检测的文档集合。
//
// 优化方案也在这里：它的每一条「删这行 / 改这处」都是 `file:line` 形态的承重引用，
// 一旦行号漂了而没人知道，实施时就会照着错的出处改错的地方。F-1~F-3 只切功能地图的章节，
// 方案文档不参与（它没有路由表/表清单那种形状）。
// imgproc 能力清单也在这里：它是前端接这些能力时的唯一入口清单，行号漂了前端就会照着
// 错的出处接线。它内部的引用一律写全路径 —— api.go / registry.go / factory.go 在仓库里
// 都有同名的别的文件，裸名会被 resolveRef 判成歧义引用。
var fenceDocPaths = []string{functionMapDocPath, "../../../docs/project-optimization-plan.md",
	"../../../docs/imgproc-capability-inventory.md"}

// minCitationsPerDoc 每份文档至少要有这么多处可识别的 file:line 引用。
//
// 它只防一种坏法：文档改了写法（比如把 `a.go:12` 写成 `a.go L12`），正则认不出任何引用，
// 于是 F-4 在空集上「全部通过」。两份文档实际各有上百处，掉到几十以下只可能是格式漂移。
const minCitationsPerDoc = 25

// ───────────────────────── 文档切片 ─────────────────────────

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", rel, err)
	}
	return lf(string(b))
}

func repoRootOf(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatalf("定位仓库根失败：%v", err)
	}
	return root
}

// readFunctionMapSection 取 [startHeading, endHeading) 之间的正文。
//
// 标题找不到时 Fatal 而不是返回空串：返回空串会让下面所有「双向比对」变成
// 「空集 == 空集」的真命题，围栏就此静默失明。
func readFunctionMapSection(t *testing.T, startHeading, endHeading string) string {
	t.Helper()
	doc := readRepoFile(t, functionMapDocPath)
	i := strings.Index(doc, startHeading)
	if i < 0 {
		t.Fatalf("功能地图里没有标题 %q（改名了？围栏要跟着改，但别把它删掉）", startHeading)
	}
	j := strings.Index(doc[i+len(startHeading):], endHeading)
	if j < 0 {
		t.Fatalf("功能地图里 %q 之后找不到结束标题 %q", startHeading, endHeading)
	}
	return doc[i+len(startHeading) : i+len(startHeading)+j]
}

// ───────────────────────── F-1 路由面 ─────────────────────────

var docRouteRow = regexp.MustCompile(`(?m)^\|\s*(GET|POST|PUT|DELETE)\s*\|\s*(/[^\s|]+)\s*\|`)

// TestFunctionMapRoutesMatchRouteTable 文档 §2 的路由集合 ↔ RouteTable。
func TestFunctionMapRoutesMatchRouteTable(t *testing.T) {
	doc := map[string]bool{}
	for _, m := range docRouteRow.FindAllStringSubmatch(readFunctionMapSection(t, "## 2. HTTP API 面", "\n## 3. "), -1) {
		doc[strings.ToUpper(m[1])+" "+m[2]] = true
	}
	if len(doc) < 100 {
		t.Fatalf("正对照失败：文档 §2 只认出 %d 条路由行，远低于 100 —— 正则或表格式和文档不符，此时的「漏」全是假的", len(doc))
	}

	code := map[string]bool{}
	for _, d := range RouteTable {
		code[d.Method+" "+d.Pattern] = true
	}
	if len(code) < 100 {
		t.Fatalf("正对照失败：RouteTable 只有 %d 条", len(code))
	}

	for _, k := range fmSortedKeys(code) {
		if !doc[k] {
			t.Errorf("代码里有路由 %s，文档 §2 没记 —— 清理时它会被当成不存在的东西处理", k)
		}
	}
	for _, k := range fmSortedKeys(doc) {
		if !code[k] {
			t.Errorf("文档 §2 列了 %s，RouteTable 里没有（幻觉，或表↔代码围栏漏了这条）", k)
		}
	}
}

// ───────────────────────── F-2 数据表面 ─────────────────────────

// docFirstColName 认 Markdown 表格首格的反引号名。
//
// 允许连字符不是随手加的：§4 的 type 里有 plan-execute / peer-debate / e2e-test，
// 缺了 `-` 会静默少认三条（第一版就是这么只认出 5/9 个预设）。
var docFirstColName = regexp.MustCompile("(?m)^\\|\\s*`([a-z][a-z0-9_-]*)`\\s*\\|")

var ddlCreateTable = regexp.MustCompile("(?im)^\\s*CREATE TABLE(?: IF NOT EXISTS)?\\s+`?([a-z_][a-z0-9_]*)`?")

// TestFunctionMapTablesMatchDDL 文档 §7 的表清单 ↔ schema-unified.sql 的 CREATE TABLE。
func TestFunctionMapTablesMatchDDL(t *testing.T) {
	doc := map[string]bool{}
	for _, m := range docFirstColName.FindAllStringSubmatch(readFunctionMapSection(t, "## 7. 数据表", "\n## 8. "), -1) {
		doc[m[1]] = true
	}
	if len(doc) < 20 {
		t.Fatalf("正对照失败：文档 §7 只认出 %d 个表名", len(doc))
	}

	ddl := map[string]bool{}
	for _, m := range ddlCreateTable.FindAllStringSubmatch(embed.SchemaSQL, -1) {
		ddl[m[1]] = true
	}
	if len(ddl) < 20 {
		t.Fatalf("正对照失败：DDL 里只有 %d 个 CREATE TABLE，正则可能没对上 schema-unified.sql 的写法", len(ddl))
	}

	for _, k := range fmSortedKeys(ddl) {
		if !doc[k] {
			t.Errorf("DDL 里有表 %s，文档 §7 没记 —— §10 的「没用到就删」判据会看不见它", k)
		}
	}
	for _, k := range fmSortedKeys(doc) {
		if !ddl[k] {
			t.Errorf("文档 §7 列了表 %s，DDL 里没有 —— 大概已经删掉了，文档该跟着删这一行", k)
		}
	}
}

// ───────────────────────── F-3 节点类型与架构预设 ─────────────────────────

// TestFunctionMapNodeTypesMatchRegistry 文档 §3 ↔ 执行器注册表，§4 ↔ 预设清单。
func TestFunctionMapNodeTypesMatchRegistry(t *testing.T) {
	types := nodes.NewFactory().Types()
	if len(types) < 10 {
		t.Fatalf("正对照失败：执行器只注册了 %d 种节点", len(types))
	}
	reg := map[string]bool{}
	for _, ty := range types {
		reg[ty] = true
	}

	docNodes := map[string]bool{}
	for _, m := range docFirstColName.FindAllStringSubmatch(readFunctionMapSection(t, "## 3. 画布节点类型", "\n## 4. "), -1) {
		docNodes[m[1]] = true
	}
	if len(docNodes) < 10 {
		t.Fatalf("正对照失败：文档 §3 只认出 %d 个节点类型行", len(docNodes))
	}
	for _, k := range fmSortedKeys(reg) {
		if !docNodes[k] {
			t.Errorf("引擎注册了节点类型 %s，文档 §3 没记", k)
		}
	}
	for _, k := range fmSortedKeys(docNodes) {
		if !reg[k] {
			t.Errorf("文档 §3 列了节点类型 %s，执行器注册表里没有 —— 画布上选了它就是运行期报未知类型", k)
		}
	}

	presets := map[string]bool{}
	for _, meta := range loopdao.LoopTemplateTypes() {
		presets[meta.Type] = true
	}
	if len(presets) < 8 {
		t.Fatalf("正对照失败：架构预设只有 %d 个", len(presets))
	}
	docPresets := map[string]bool{}
	for _, m := range docFirstColName.FindAllStringSubmatch(readFunctionMapSection(t, "## 4. 内置架构预设", "\n## 5. "), -1) {
		docPresets[m[1]] = true
	}
	if len(docPresets) < 8 {
		t.Fatalf("正对照失败：文档 §4 只认出 %d 个预设行（第一版就是因为正则不吃连字符只认出 5 个）", len(docPresets))
	}
	for _, k := range fmSortedKeys(presets) {
		if !docPresets[k] {
			t.Errorf("架构预设 %s 在代码里，文档 §4 没记", k)
		}
	}
	for _, k := range fmSortedKeys(docPresets) {
		if !presets[k] {
			t.Errorf("文档 §4 列了架构预设 %s，代码里没有", k)
		}
	}
}

// ───────────────────────── F-4 引用死钉 ─────────────────────────

// citationRe 同时吃全路径与裸文件名两种引用；行号取冒号后第一个数字
// （`x.go:34-49` 取 34、`x.go:19,26` 取 19）—— 判的是"这个出处还在不在"，不是"范围对不对"。
var citationRe = regexp.MustCompile(`([A-Za-z0-9_\-./]+\.(?:go|js|css|html|sql|properties|md)):(\d+)`)

// fileIndex 仓库内可引用文件清单（裸文件名 → 真实路径）。
type fileIndex struct {
	byName map[string][]string
	all    []string
}

// resolveRef 把文档里写的引用名解析成仓库内相对路径。
//
// 两种写法都要能落地，否则 F-4 会把作者的简写当成"死钉"来报错，噪音大到人直接关掉它：
//   - 全路径（含 `/`）：按后缀唯一匹配 —— 允许省略 src/ 前缀，但要求剩下的那段在仓库里唯一。
//   - 裸文件名：要求全仓库唯一，否则拒绝并提示改写全路径（factory.go 有 8 份，赌不得）。
func (idx *fileIndex) resolveRef(ref string) ([]string, error) {
	if !strings.Contains(ref, "/") {
		switch hits := idx.byName[ref]; len(hits) {
		case 1:
			return hits, nil
		case 0:
			return nil, fmt.Errorf("仓库里没有名为 %s 的文件", ref)
		default:
			return nil, fmt.Errorf("裸文件名 %s 在仓库里有 %d 份（%s），请改写全路径", ref, len(hits), fmHead(hits, 4))
		}
	}
	var hits []string
	for _, p := range idx.all {
		if p == ref || strings.HasSuffix(p, "/"+ref) {
			hits = append(hits, p)
		}
	}
	switch len(hits) {
	case 1:
		return hits, nil
	case 0:
		return nil, fmt.Errorf("文件不存在（引用写法 %s）", ref)
	default:
		return nil, fmt.Errorf("引用 %s 有 %d 个候选（%s），不是唯一后缀", ref, len(hits), fmHead(hits, 4))
	}
}

// checkCitation 判定一处引用是否存活，返回 "" 表示没问题，否则返回原因。
//
// 检测器与它的阳性对照共用这一个函数：对照若走另一条代码路径，就只能证明
// "那个特例被硬编码拦住了"，证明不了检测器本身没坏。
func checkCitation(root, ref, lineStr string) string {
	idx := citationIndex(root)
	hits, err := idx.resolveRef(ref)
	if err != nil {
		return err.Error()
	}
	full := filepath.Join(root, filepath.FromSlash(hits[0]))
	b, err := os.ReadFile(full)
	if err != nil {
		return "读取失败：" + err.Error()
	}
	line, err := strconv.Atoi(lineStr)
	if err != nil {
		return "行号不是数字：" + lineStr
	}
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if line < 1 || line > len(lines) {
		return fmt.Sprintf("行号 %d 越界（文件共 %d 行）", line, len(lines))
	}
	if strings.TrimSpace(lines[line-1]) == "" {
		return fmt.Sprintf("%s:%d 指向空行 —— 要么行号漂了，要么钉错了位置", hits[0], line)
	}
	return ""
}

var (
	citationIdxOnce sync.Once
	citationIdx     *fileIndex
)

// citationIndex 复用同一份索引（全仓库 walk 一次即可，多引用点共享）。
func citationIndex(root string) *fileIndex {
	citationIdxOnce.Do(func() { citationIdx = buildCitationIndex(root) })
	return citationIdx
}

// buildCitationIndex 索引仓库里的可引用文件（跳过 vendor 与 .git）。
//
// *.md 只索引 docs/ 下的：仓库里 *.md 一大把（依赖说明、模板、快照），全索引会让
// 裸文件名解析歧义爆炸，而功能地图从不引那些。
func buildCitationIndex(root string) *fileIndex {
	idx := &fileIndex{byName: map[string][]string{}}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // 个别目录不可读不影响索引；真漏了会在 F-4 的正对照里显形
		}
		if info.IsDir() {
			switch info.Name() {
			case ".git", "node_modules", "vendor", "bak", "dist", "build_tmp":
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		switch filepath.Ext(rel) {
		case ".go", ".js", ".css", ".html", ".sql", ".properties":
		case ".md":
			if !strings.HasPrefix(rel, "docs/") {
				return nil
			}
		default:
			return nil
		}
		idx.all = append(idx.all, rel)
		idx.byName[filepath.Base(rel)] = append(idx.byName[filepath.Base(rel)], rel)
		return nil
	})
	return idx
}

// TestFunctionMapCitationsAreNotDead 文档里每个 file:line 都要指到真实文件的非空行。
func TestFunctionMapCitationsAreNotDead(t *testing.T) {
	root := repoRootOf(t)
	if len(citationIndex(root).all) < 60 {
		t.Fatalf("正对照失败：仓库源文件索引只有 %d 条 —— walk 没走到 src/，F-4 接下来报的都是假绿",
			len(citationIndex(root).all))
	}
	seen := map[string]bool{}
	pinned := 0
	for _, docPath := range fenceDocPaths {
		info, err := os.Stat(docPath)
		if err != nil || info.Size() == 0 {
			t.Fatalf("正对照失败：%s 读不到（%v）—— 一份不存在的文档会让 F-4 安静地什么都不查", docPath, err)
		}
		refs := citationRe.FindAllStringSubmatch(readRepoFile(t, docPath), -1)
		if len(refs) < minCitationsPerDoc {
			t.Fatalf("正对照失败：%s 只认出 %d 处 file:line 引用（下限 %d），正则大概没对上", docPath, len(refs), minCitationsPerDoc)
		}
		pinned += len(refs)
		for _, m := range refs {
			key := m[1] + ":" + m[2]
			if seen[key] {
				continue
			}
			seen[key] = true
			if reason := checkCitation(root, m[1], m[2]); reason != "" {
				t.Errorf("死钉 %s —— %s（出自 %s）", key, reason, filepath.Base(docPath))
			}
		}
	}
	t.Logf("受检文档 %d 份、共 %d 处 file:line 引用，去重后逐条查存活", len(fenceDocPaths), pinned)
}

// TestFunctionMapCitationCheckerDetectsDeadPins 阳性对照：检测器必须能认出已知的死钉。
//
// 这一条是整个 F-4 的地基。没有它，F-4 报绿可能只是因为路径解析全挂 ——
// 而"全挂"正是它最可能的坏法（文档引用写法千奇百怪，解析器跟不上就整批静默放行）。
func TestFunctionMapCitationCheckerDetectsDeadPins(t *testing.T) {
	root := repoRootOf(t)

	mustFail := []struct{ ref, line, why string }{
		{"routes.go", "999999", "行号越界"},
		{"no_such_file_anywhere_in_this_repo.go", "12", "文件不存在"},
		{"factory.go", "24", "裸文件名歧义（仓库里有多份）"},
		{"src/internal/web/handler/sse.go", "80", "目录记错（sse.go 在 services 下）"},
		{"web/services/sse.go", "999999", "部分路径 + 越界行号"},
	}
	for _, c := range mustFail {
		if reason := checkCitation(root, c.ref, c.line); reason == "" {
			t.Errorf("阳性对照失败：%s（%s）本该报错，检测器放行了", c.ref+":"+c.line, c.why)
		} else {
			t.Logf("对照如预期报红 %s:%s —— %s", c.ref, c.line, c.why)
		}
	}

	if reason := checkCitation(root, "src/internal/web/routes.go", "33"); reason != "" {
		t.Fatalf("阳性对照失败：一处必然存活的全路径引用被误判 —— %s（误判会让 F-4 噪音大到没人看）", reason)
	}
}

// ───────────────────────── F-5 factory 内联注册的路由 ─────────────────────────
// TestFunctionMapFactoryInlineRoutesExistInSource 三条 system 路由必须真在 factory.go 里。
//
// 为什么 F-1 不够：F-1 比的是「文档 ↔ RouteTable」，route_table_test 比的是
// 「RouteTable ↔ 装配出的真实路由」。但 RouteTable 和那份装配代码是**两份手抄**，
// 同一批人漏掉同一条时两份一起漏 —— /api/tools/execute 的历史正是这样（§10.3）。
// 只有直接扫注册它的源码，才能把这条链闭合。
func TestFunctionMapFactoryInlineRoutesExistInSource(t *testing.T) {
	src := readRepoFile(t, "factory.go")
	for _, want := range []string{
		`router.Get("/api/health"`,
		`router.Get("/api/tools"`,
		`router.Post("/api/tools/execute"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("factory.go 里找不到 %s —— 但 RouteTable 声称这条路由存在", want)
		}
	}
}

// ───────────────────────── F-6 前端分片地图（§1 计数 + §9 归属） ─────────────────────────

// docShardRef 认文档里的「目标/分片名」引用。要求目标前缀是刻意的：§9 有「`app.js/09-…`、
// `10-…js`」这种简写列法，简写行在双向核对里会被判漏记，逼着地图把每一片都写全名 ——
// 半截名字的引用正是 F-4 阳性对照里"链静默漏匹配"的同族坑。
var docShardRef = regexp.MustCompile(`(app\.js|agentloop\.js|index\.html|style\.css)/(\d{2}[a-z]?-[A-Za-z0-9._-]+)`)

// docShardCount 认 §1 的「app.js/NN-*（17 片）」式声明。
var docShardCount = regexp.MustCompile(`(app\.js|agentloop\.js|index\.html|style\.css)/NN-\*[^（\n]*（(\d+) 片）`)

// TestFunctionMapSplitShardsBidirectional 磁盘分片集合 ⇔ 文档分片引用，双向；外加 §1 片数核对。
//
// 为什么 F-4 盖不住：F-4 只查带 :line 的引用，而 §9 的分片名大多不带行号（`app.js/18-branch-pop.js`
// 这条指向的文件根本不存在的，F-4 就看不见）。「一片没进地图」在下一次清理轮里会被当成无人使用的前端文件。
func TestFunctionMapSplitShardsBidirectional(t *testing.T) {
	doc := readRepoFile(t, functionMapDocPath)

	disk := map[string]bool{}
	counts := map[string]int{}
	targets, err := os.ReadDir(filepath.Join("static", "split"))
	if err != nil {
		t.Fatalf("读取 static/split 失败：%v", err)
	}
	for _, tg := range targets {
		if !tg.IsDir() {
			continue
		}
		sub, err := os.ReadDir(filepath.Join("static", "split", tg.Name()))
		if err != nil {
			t.Fatalf("读取 static/split/%s 失败：%v", tg.Name(), err)
		}
		for _, e := range sub {
			if e.IsDir() {
				continue
			}
			disk[tg.Name()+"/"+e.Name()] = true
			counts[tg.Name()]++
		}
	}
	if len(disk) < 30 {
		t.Fatalf("正对照失败：磁盘只认出 %d 个分片，walk 或目录结构变了", len(disk))
	}

	docRefs := map[string]bool{}
	hits := docShardRef.FindAllStringSubmatch(doc, -1)
	if len(hits) < 25 {
		t.Fatalf("正对照失败：文档只认出 %d 处分片引用（实际磁盘 %d 片），正则大概没对上文档写法", len(hits), len(disk))
	}
	for _, m := range hits {
		key := m[1] + "/" + m[2]
		if !disk[key] {
			t.Errorf("文档引了分片 %s，磁盘上没有这片（§9 的 `18-branch-pop.js` 型幻觉）", key)
		}
		docRefs[key] = true
	}
	for _, k := range fmSortedKeys(disk) {
		if !docRefs[k] {
			t.Errorf("磁盘有分片 %s，文档一次都没提 —— 它在功能地图上不存在，下一轮清理会看不见它", k)
		}
	}

	declared := docShardCount.FindAllStringSubmatch(doc, -1)
	if len(declared) != len(counts) {
		t.Fatalf("§1 的片数声明认出 %d 条，磁盘目标有 %d 个 —— 新增/删除交付目标时 §1 与本围栏要同批改", len(declared), len(counts))
	}
	for _, m := range declared {
		n, _ := strconv.Atoi(m[2])
		if n != counts[m[1]] {
			t.Errorf("§1 声明 %s 共 %d 片，磁盘实际 %d 片", m[1], n, counts[m[1]])
		}
	}
}

// ───────────────────────── 公共小工具 ─────────────────────────

func fmSortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// fmHead 候选路径只列前 n 条：factory.go 有 12 份，全列出来会把真正的报错淹没。
func fmHead(xs []string, n int) string {
	if len(xs) <= n {
		return strings.Join(xs, ", ")
	}
	return strings.Join(xs[:n], ", ") + fmt.Sprintf(", …（共 %d 份）", len(xs))
}
