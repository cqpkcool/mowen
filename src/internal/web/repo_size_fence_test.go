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
	"regexp"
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
	"internal/loop/services/templates_test.go":    "测试文件：同上",
	// 这个分片装的是 renderNodeTree——整棵节点树的渲染，无法从中间安全切开（分片已逐字节验证）。
	// 拆它属于「会改行为的重构」，不在本轮档位内。
	// ⚠ 这里**不写具体行数**：原来钉的「1,094 行」在 2026-09-23 那次 +89 之后就没再对过，
	// 而围栏只做 >maxFileLines 的单档判定、不核对这句话 ⇒ 一句会烂掉的精确数字比没有数字更坏。
	"internal/web/static/split/app.js/10-timeline-node-tree.js": "renderNodeTree 是千行级不可分割整体，拆开需改行为",
	// 2026-10-24「模板库改树」把整棵模板库树（列举/目录增删/内置归位/选中/预览/删除/上传落目录）
	// 都收进这一片；与树形无关的旧平表逻辑已整体替换，拆成两片会切断 alResumeTemplateBuild 与
	// alRtpRenderNode/alRtpCreateDir 等一族互相引用的闭包，拆开需改行为，不在本轮档位内。
	"internal/web/static/split/agentloop.js/04a-resume-template-panel.js": "模板库树形 UI 全部闭包收在一片，拆开需改行为",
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

// ───────────────────────── 分片命名与拼接顺序 ─────────────────────────

// splitShardOrder 分片拼接顺序契约的一条：两位零填充序号 + 可选小写字母修订位（05b 排在 05 与
// 06 之间，靠的就是字典序恰好等于这个语义序）。fs.ReadDir 按名升序返回，所以「解析出的序号严格
// 递增」等价于「浏览器拿到的拼接顺序 = 编号顺序」。一个写成 9-x.js 的文件会排到 16c 之后，
// 静默把 bundle 的执行顺序打乱 —— 这里拦的就是它。
type splitShardOrder struct {
	ord      int
	revision string
}

var splitShardName = regexp.MustCompile(`^(\d{2})([a-z]?)-([a-z0-9][a-z0-9.-]*)$`)

// parseSplitShardName 解析分片文件名（不含扩展名）。名字不合形状返回 false。
func parseSplitShardName(name string) (splitShardOrder, bool) {
	m := splitShardName.FindStringSubmatch(name)
	if m == nil {
		return splitShardOrder{}, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return splitShardOrder{}, false
	}
	return splitShardOrder{ord: n, revision: m[2]}, true
}

// TestSplitShardNamesAndOrder 每个分片目录内的文件命名/顺序/扩展名三条同时成立。
//
// 为什么单独钉扩展名：embed 的是 all:static，杂文件（README、编辑器备份）一旦落进分片目录
// 就会被原样拼进产物 —— 失效方式是页面里多出一段注释，没人报错。
func TestSplitShardNamesAndOrder(t *testing.T) {
	dir := filepath.Join("static", "split")
	targets, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", dir, err)
	}
	checked := 0
	for _, tg := range targets {
		if !tg.IsDir() {
			continue
		}
		target := tg.Name()
		targetExt := filepath.Ext(target) // "app.js"→".js"；index.html 的分片刻意无扩展名
		sub, err := os.ReadDir(filepath.Join(dir, target))
		if err != nil {
			t.Fatalf("读取分片目录 %s 失败：%v", target, err)
		}
		prev := -1
		seenRev := map[int]string{}
		for _, e := range sub { // os.ReadDir 已按文件名升序
			if e.IsDir() {
				t.Errorf("static/split/%s/%s：分片目录里不允许再套目录（webstatic.Read 会跳过它，放个空目录就能假装有分片）", target, e.Name())
				continue
			}
			checked++
			name := e.Name()
			ext := filepath.Ext(name)
			stem := strings.TrimSuffix(name, ext)
			cur, ok := parseSplitShardName(stem)
			if !ok {
				t.Errorf("static/split/%s/%s：不符合「NN[x]-小写名」形状，拼出来会落在意料之外的位置或被当杂文件混进产物", target, name)
				continue
			}
			if targetExt != "" && ext != "" && ext != targetExt {
				t.Errorf("static/split/%s/%s：扩展名 %s 与交付目标 %s 不符", target, name, ext, targetExt)
			}
			if targetExt == "" && ext != "" {
				// 目标本身无扩展名（index.html 的分片就叫 01-head-layout）时不猜它的"应然"扩展名
				t.Logf("提示：static/split/%s/%s 带扩展名 %s（index.html 分片惯例是无扩展名）", target, name, ext)
			}
			// 合法惯例：同序号可带递增修订位（05 → 05b → 05c）。文件名里 '-'(0x2D) 排在
			// 任何小写字母前，所以名序天然保证「无修订位在前」。这里只钉真正会坏事的一条：
			// 序号回退意味着名序不再等于编号序。
			if prev >= 0 && cur.ord < prev {
				t.Errorf("static/split/%s/%s：序号 %02d 比前一片（%02d）小，名序≠序号，浏览器拼出来的顺序是错的", target, name, cur.ord, prev)
			}
			if cur.revision != "" {
				if p, has := seenRev[cur.ord]; has && p >= cur.revision {
					t.Errorf("static/split/%s/%s：修订位 %q 未递增（前一片是 %q）", target, name, cur.revision, p)
				}
				seenRev[cur.ord] = cur.revision
			}
			prev = cur.ord
		}
	}
	if checked < 30 { // 正对照：四个目标共 40+ 片，掉下 30 只可能是目录被搬空或正则没吃进去
		t.Fatalf("正对照失败：全部分片目录只认出 %d 个文件", checked)
	}
}

// TestParseSplitShardNameShapes 阳性对照：解析器本身必须认得已知坏名字。
// 没有这条，TestSplitShardNamesAndOrder 报绿可能只是因为解析恒 false→全被 skip 前 continue 掉。
func TestParseSplitShardNameShapes(t *testing.T) {
	ok := []struct {
		in  string
		ord int
		rev string
	}{
		{"01-util", 1, ""},
		{"05b-local-queue", 5, "b"},
		{"10-timeline-node-tree", 10, ""},
		{"16c-md-code-tools", 16, "c"},
	}
	for _, c := range ok {
		got, pass := parseSplitShardName(c.in)
		if !pass || got.ord != c.ord || got.revision != c.rev {
			t.Errorf("parseSplitShardName(%q)=(%v,%v)，期望 ord=%d rev=%q", c.in, got, pass, c.ord, c.rev)
		}
	}
	bad := []string{
		"9-x",       // 单位序号：名序会排到 16c 之后
		"100-x",     // 三位
		"0A-x",      // 非数字修订位
		"README.md", // 杂文件
		"-lead",     // 缺序号
		"05",        // 缺连字符与名
	}
	for _, in := range bad {
		if _, pass := parseSplitShardName(in); pass {
			t.Errorf("阳性对照失败：坏名字 %q 被解析器放行", in)
		}
	}
}
