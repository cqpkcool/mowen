package web

// 代码质量评分尺（常驻门禁）。
//
// 命题：把「这仓库现在写得怎么样」变成一个**每次从代码树现算**的数，而不是口头结论。
// 门槛是严格大于（score > 99），失败输出里逐条点名扣分落在哪个文件哪一行。
//
// 为什么长驻在测试里而不是一次性脚本：脚本跑过一次就没人再跑，而这类退化（死码、被盖掉的
// 样式声明、抱着锁做库调用）恰恰是「下一次改动顺手加回来」的。它进 `go test ./...` 之后，
// 任何人新加一条都会红。
//
// 七族规则与被扣的东西（权重是**这尺子自己的刻度**，改代码才能改分数，改权重不算进步）：
//   R1 抱着锁做数据库调用        每处 −6   后果：SQLite 只有单连接，一次被钉住的写会把整条链一起拖住
//   R2 每帧整串重写 DOM          每处 −4   后果：输出越长每帧越贵，形状是 O(n²) 字节
//   R3 引用从未定义的 CSS 变量    每处 −3   后果：声明静默不生效，页面上少一格样式而无处报错
//   R4 死 CSS 规则（类名零命中）  每处 −2   后果：删不掉又不起作用，改样式时要连它一起想
//   R5 被后一份盖掉的 CSS 声明    每处 −1   后果：同片里前一那份是静默 no-op，读代码的人会以为它在生效
//   R6 Go 零调用符号             每处 −2   后果：死码；判据数的是**标识符出现次数**，不是名字表相
//   R7 前端零调用函数            每处 −1.5 后果：同上（前端分片是交付单元，删了才少一份要维护的面）
//
// 两条口径上的自我约束：
//   - 「零调用」= 该标识符在整份语料里只出现 1 次（就是声明那一处）。接口方法声明、字符串里的
//     名字、路由表里的引用都算出现，所以这条只会抓到真的没人碰的符号。
//   - 每族都留了**带理由的豁免登记**（见下面三张表）。登记必须写清为什么；表里条目指向已消失
//     的位置时，TestQualityExemptionTablesAreNotStale 会判红，免得豁免名单自己变成死码。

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

// qualityGate 门槛：分数必须**严格大于**这个数。
const qualityGate = 99.0

// 七族规则的权重（每命中一处扣这么多）。
const (
	wLockOverDB       = 6.0
	wWholeStringWrite = 4.0
	wUndefinedCssVar  = 3.0
	wDeadCssRule      = 2.0
	wShadowedCssDecl  = 1.0
	wDeadGoSymbol     = 2.0
	wDeadJsFunction   = 1.5
)

// defect 一条扣分项。rule 是族名，where 精确到「文件:行」，detail 说清扣的是什么。
type defect struct {
	rule   string
	where  string
	detail string
	weight float64
}

// lockOverDBAllowlist 已知「抱着锁做库调用」且**有意如此**的位置 → 理由。
// 键是「相对路径|锁变量全文|被调用的方法名」。新增条目必须写清为什么这里必须持锁做 I/O。
var lockOverDBAllowlist = map[string]string{
	// DataStore.ExecTx 自己就是那条串行闸：它拿 ds.mu 包住 db 调用正是设计目的（单连接），
	// 抓它等于抓「SQLite 只有一个连接」这条事实。
	"internal/dao/impl/datasource.go|ds.mu|Begin": "这一层就是数据根的串行闸，锁内开事务是它的职责",
}

// deadGoAllowlist 已知「标识符只出现一次但其实有读者」的符号名 → 理由。
// 只放真被反射/生成器读走的那些；放普通死码进来等于把尺子调宽。
var deadGoAllowlist = map[string]string{}

// deadJsAllowlist 同上，键是前端函数名（window 上挂的、e2e 按名字调的都在这里登记）。
var deadJsAllowlist = map[string]string{}

// deadCssAllowlist 已知「类名在 HTML/JS 里零命中但仍要留」的选择器名 → 理由
// （例如由第三方库注入、或按字符串模板拼出来的类名）。
var deadCssAllowlist = map[string]string{}

// cssVarAllowlist 已知「CSS 里引用了但定义在别处」的自定义属性名 → 理由
// （例如 JS 里 setProperty 动态写入、登记不到定义表上的那种）。
var cssVarAllowlist = map[string]string{}

type qualityFile struct {
	rel   string
	body  string
	lines []string
}

// qualityCorpus 一次遍历把要量的东西都装进来，后面七族都读这份内存快照。
type qualityCorpus struct {
	goSrc    []qualityFile // 非测试 Go 生产文件
	goAll    []qualityFile // 全部 .go（含测试）：算标识符出现次数用语料这一份
	frontend []qualityFile // static 下的 js/css/html（跳 vendor）
	jsAll    []qualityFile // 前端 js + html：算前端标识符出现次数
	vendor   []qualityFile // static 下的三方库：只当 DOM 生产者，不进评分
}

// TestCodeQualityScoreIsAboveTheGate 现算分数；<= 门槛就逐条点名。
func TestCodeQualityScoreIsAboveTheGate(t *testing.T) {
	corpus := qLoadCorpus(t)
	defects := collectQualityDefects(corpus)
	score := 100.0
	for _, d := range defects {
		score -= d.weight
	}
	byRule := map[string]int{}
	for _, d := range defects {
		byRule[d.rule]++
	}
	var rules []string
	for r := range byRule {
		rules = append(rules, r)
	}
	sort.Strings(rules)
	t.Logf("语料：Go 生产 %d / Go 全部 %d / 前端 %d / 三方库（只当 DOM 生产者）%d",
		len(corpus.goSrc), len(corpus.goAll), len(corpus.frontend), len(corpus.vendor))
	for _, r := range rules {
		t.Logf("  %s 命中 %d 处", r, byRule[r])
	}
	for _, d := range defects {
		t.Logf("扣 %.1f  %s  %s  %s", d.weight, d.rule, d.where, d.detail)
	}
	// 只列前 40 条：再多的话输出会把「改掉它们」这句话挤到看不见的地方。
	if len(defects) > 40 {
		t.Logf("……另有 %d 条同族扣分（改掉整族即可，不必逐条数）", len(defects)-40)
	}
	if score <= qualityGate {
		t.Fatalf("代码质量 %.2f ≤ 门槛 %.2f（扣分 %d 条）。上面逐条列出的就是扣分项，"+
			"改掉它们而不是改这套权重/门槛/豁免表。", score, qualityGate, len(defects))
	}
	t.Logf("代码质量 %.2f > %.2f ✓", score, qualityGate)
}

// TestEveryQualityRuleHasTeeth 自证：每条规则喂一份**必然该扣分**的样本，必须真扣到分。
//
// 为什么这条是承重的：一条读错列、切错正则的规则会「永远不命中」，于是分数一路绿而它什么都没量。
// 这里当场造坏样本，让每条规则各红一次。
func TestEveryQualityRuleHasTeeth(t *testing.T) {
	cases := []struct {
		name    string
		collect func(qualityCorpus) []defect
		bad     qualityCorpus
	}{
		{"R1 锁内做库调用", ruleLockOverDB, qualityCorpus{goSrc: []qualityFile{
			qf("a.go", "func f() {\n\tm.mu.Lock()\n\tdefer m.mu.Unlock()\n\t_, _ = m.db.Exec(\"x\")\n}")}}},
		{"R2 每帧整串重写", ruleWholeStringWrite, qualityCorpus{frontend: []qualityFile{
			qf("a.js", "b.textContent += s;\n")}}},
		{"R3 引用未定义 CSS 变量", ruleUndefinedCssVar, qualityCorpus{frontend: []qualityFile{
			qf("a.css", ".x { color: var(--never-defined-here); }\n")}}},
		{"R4 死 CSS 规则", ruleDeadCssRule, qualityCorpus{frontend: []qualityFile{
			qf("a.css", ".rule-has-teeth-probe { color: red; }\n")}}},
		{"R5 被盖掉的 CSS 声明", ruleShadowedCssDecl, qualityCorpus{frontend: []qualityFile{
			qf("a.css", ".dup-probe { color: red; }\n.dup-probe { color: blue; }\n")}}},
		{"R6 Go 零调用符号", ruleDeadGoSymbol, qualityCorpus{
			goSrc: []qualityFile{qf("a.go", "func probeNeverCalledAnywhere() {}\n")},
			goAll: []qualityFile{qf("a.go", "func probeNeverCalledAnywhere() {}\n")}}},
		{"R7 前端零调用函数", ruleDeadJsFunction, qualityCorpus{
			frontend: []qualityFile{qf("a.js", "function probeNeverCalledAnywhere() {}\n")},
			jsAll:    []qualityFile{qf("a.js", "function probeNeverCalledAnywhere() {}\n")}}},
	}
	for _, c := range cases {
		got := c.collect(c.bad)
		if len(got) == 0 {
			t.Errorf("%s 在坏样本上一条都没抓到：这条规则什么都没量", c.name)
			continue
		}
		t.Logf("%s：坏样本扣 %d 条 ✓", c.name, len(got))
	}
}

// TestDeadCssRuleDoesNotFlagConcatenatedClasses R4 的另一头：拼出来的类名不许判死。
//
// 只有「会扣分」那一面的自证是不够的 —— 一条把整片样式都判死的规则同样能恒绿地跑在别的树上。
// 这一格把两种拼接形状各钉一次，并把一条真空死规则钉在同一个样本里，要求它照旧扣分。
func TestDeadCssRuleDoesNotFlagConcatenatedClasses(t *testing.T) {
	c := qualityCorpus{
		frontend: []qualityFile{qf("a.css", ".cap-badge-core { color: red; }\n.pill-tone { color: red; }\n.truly-dead-class { color: red; }\n")},
		jsAll: []qualityFile{
			qf("a.js", "h += '<span class=\"cap-badge-' + escHtml(g) + '\">';\n"),
			qf("b.js", "h += `<i class=\"pill-${tone}\">`;\n"),
		},
	}
	var got []string
	for _, d := range ruleDeadCssRule(c) {
		got = append(got, d.detail)
	}
	if len(got) != 1 || !strings.Contains(got[0], "truly-dead-class") {
		t.Fatalf("拼接类名被误判，或真空规则被放过：%v", got)
	}
}

// TestShadowedCssDeclRespectsAtRuleLayers R5 的另一头：跨 @ 层的同名选择器不许判成互相盖掉。
//
// 这一格钉的是真实形状：`05-fullscreen-config-tables.css` 里 `ctxPopFadeIn` 与 `fmFadeIn`
// 两条动画各写一遍 `from { opacity }`，不分层的话会被读成「前一份不生效」——
// 而动画是各自跑的，两条都算数。同一条声明真被盖掉那一种（同一个 @media 块里连写两遍）
// 必须照旧扣分，所以样本里把它也钉了一枚。
func TestShadowedCssDeclRespectsAtRuleLayers(t *testing.T) {
	layers := qualityCorpus{frontend: []qualityFile{qf("a.css",
		"@keyframes fade-in { from { opacity: 0; } to { opacity: 1; } }\n"+
			"@keyframes slide-up { from { opacity: 0; } }\n"+
			".row { padding: 10px; }\n"+
			"@media (max-width: 720px) { .row { padding: 4px; } }\n")}}
	if got := ruleShadowedCssDecl(layers); len(got) != 0 {
		t.Fatalf("跨层的同名选择器被误判为互相盖掉：%v", got)
	}

	dup := qualityCorpus{frontend: []qualityFile{qf("a.css",
		"@media (max-width: 720px) {\n  .row { padding: 4px; padding: 6px; }\n}\n")}}
	got := ruleShadowedCssDecl(dup)
	if len(got) != 1 || !strings.HasSuffix(got[0].where, ":2") {
		t.Fatalf("同一块里真被盖掉的那一条没抓到或点数错了：%+v", got)
	}
	if !strings.Contains(got[0].detail, "@media") {
		t.Errorf("扣分说明里没带上所在的 @ 层，读的人没法判断是哪一上下文：%s", got[0].detail)
	}
}

// TestDeadCssRuleCountsGoHtmlEmitters R4 的第三头：类名由 Go 拼进 HTML 时也算「有人在用」。
//
// 文档预览（Word/Excel/PPT）的 DOM 是 sheetproc/slideproc/wordproc 在 Go 里拼出来的，
// 只把前端当生产者的话 `.ws-tbl`、`.wp-header` 这一整族真在渲染的样式会被判成死规则。
func TestDeadCssRuleCountsGoHtmlEmitters(t *testing.T) {
	c := qualityCorpus{
		frontend: []qualityFile{qf("a.css", ".ws-tbl { border-collapse: collapse; }\n.truly-dead-class { color: red; }\n")},
		jsAll:    []qualityFile{qf("a.js", "var x = 1;\n")},
		goSrc: []qualityFile{qf("internal/sheetproc/html.go",
			"func f() { b.WriteString(`<table class=\"ws-tbl\">`) }\n")},
	}
	var got []string
	for _, d := range ruleDeadCssRule(c) {
		got = append(got, d.detail)
	}
	if len(got) != 1 || !strings.Contains(got[0], "truly-dead-class") {
		t.Fatalf("Go 拼出来的类名没算进生产者，或真空规则被放过：%v", got)
	}
}

// TestDeadCssRuleCountsGoFormatStrings 拼接的第四种形状：Go 的格式串（`ws-sh-%s`）。
//
// 这一族有独立的库内判据（frontend_deadcode_test.go 那条「拼出来的族」），尺子这边只钉
// 「它不会把拼出来的类名判死」这一头，并留一条真空规则确认牙还在。
func TestDeadCssRuleCountsGoFormatStrings(t *testing.T) {
	c := qualityCorpus{
		frontend: []qualityFile{qf("a.css",
			".ws-sh-hole { border: 1px dashed red; }\n.ws-sh-table { width: 100%; }\n.truly-dead-class { color: red; }\n")},
		jsAll: []qualityFile{qf("a.js", "var x = 1;\n")},
		goSrc: []qualityFile{qf("internal/slideproc/html.go",
			"func f() { fmt.Fprintf(&b, `<div class=\"ws-sh ws-sh-%s\" style=\"%s\">`, kind, css) }\n")},
	}
	var got []string
	for _, d := range ruleDeadCssRule(c) {
		got = append(got, d.detail)
	}
	if len(got) != 1 || !strings.Contains(got[0], "truly-dead-class") {
		t.Fatalf("Go 格式串拼出来的类名被误判，或真空规则被放过：%v", got)
	}
}

// TestUndefinedCssVarIgnoresFallbacks R3 的另一头：给了兜底值的引用不算静默失效。
//
// `var(--panel-3, #45494B)` 在变量缺席时按兜底值渲染，视觉结果与写死一致；把它扣分的话
// 尺子会报出一片假警（这一族原先 44 处全属此类）。真没兜底的那一条必须照旧扣分。
func TestUndefinedCssVarIgnoresFallbacks(t *testing.T) {
	c := qualityCorpus{frontend: []qualityFile{qf("a.css",
		".a { color: var(--probe-not-defined, #fff); }\n"+
			".b { color: var(--probe-outer, var(--probe-inner, 1px)); }\n"+
			".c { background: var(--probe-truly-dead); }\n")}}
	got := ruleUndefinedCssVar(c)
	if len(got) != 1 || !strings.Contains(got[0].detail, "--probe-truly-dead") {
		t.Fatalf("有兜底值的引用被误判，或真没兜底的那条被放过：%+v", got)
	}
	if !strings.HasSuffix(got[0].where, ":3") {
		t.Errorf("扣分点行的不是那一条声明：%s", got[0].where)
	}
}

// TestUndefinedCssVarCountsGoInlineStyleDefs 定义处包括 Go 拼的内联 style：
// 文档预览把 `--ws-fx:0.4` 这类量直接写进 style 属性，只看前端语料会把它判成没定义。
func TestUndefinedCssVarCountsGoInlineStyleDefs(t *testing.T) {
	c := qualityCorpus{
		frontend: []qualityFile{qf("a.css",
			".a { width: calc(100% / var(--probe-live-var, 1)); }\n.b { width: var(--probe-live-var); }\n")},
		goSrc: []qualityFile{qf("internal/slideproc/html.go",
			"func f() { fmt.Fprintf(&b, `style=\"--probe-live-var:%s\"`, x) }\n")},
	}
	if got := ruleUndefinedCssVar(c); len(got) != 0 {
		t.Fatalf("Go 内联 style 里定义过的变量被判成没定义：%+v", got)
	}
}

// TestQualityExemptionTablesAreNotStale 豁免表里的条目必须还指着真东西。
//
// 少了这一格，三张表会变成「删掉的代码留下的第二份死码」：条目还在、位置早没了，
// 而尺子照样绿。
func TestQualityExemptionTablesAreNotStale(t *testing.T) {
	corpus := qLoadCorpus(t)
	// 键的头部是文件路径：文件不在语料里就说明这条豁免已经空转。
	for key := range lockOverDBAllowlist {
		rel := strings.SplitN(key, "|", 2)[0]
		if !qHasFile(corpus.goSrc, rel) {
			t.Errorf("豁免条目 %s 指向的文件不在语料里：这条豁免已经空转，删掉它", key)
		}
	}
	for name := range deadGoAllowlist {
		if !qGoSymbolExists(corpus, name) {
			t.Errorf("deadGoAllowlist 登记的 %s 在代码里已经不存在：删掉这条豁免", name)
		}
	}
	for name := range deadJsAllowlist {
		if !qJsSymbolExists(corpus, name) {
			t.Errorf("deadJsAllowlist 登记的 %s 在代码里已经不存在：删掉这条豁免", name)
		}
	}
	for name := range deadCssAllowlist {
		if !qCssRuleExists(corpus, name) {
			t.Errorf("deadCssAllowlist 登记的 %s 在样式里已经不存在：删掉这条豁免", name)
		}
	}
}

// ---- 语料装载 ----

// qf 造一个内存文件（自证那一格用）。
func qf(rel, body string) qualityFile {
	return qualityFile{rel: rel, body: body, lines: strings.Split(strings.TrimSuffix(body, "\n"), "\n")}
}

func qHasFile(files []qualityFile, rel string) bool {
	for _, f := range files {
		if f.rel == rel {
			return true
		}
	}
	return false
}

// qLoadCorpus 从模块根（src/）走一遍，按四类装进内存。行尾一律归一成 LF。
func qLoadCorpus(t *testing.T) qualityCorpus {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("定位模块根失败：%v", err)
	}
	var c qualityCorpus
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, e := filepath.Rel(root, filepath.ToSlash(p))
		if e != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "internal/web/static/vendor/") {
			// 三方库**只当 DOM 生产者**收进来：mermaid 渲染的 SVG 用 `.cluster`/`.edgePaths`/
			// `.labelBkg` 这类它自己造的名字，不算进语料的话，给它配色的每一条样式都会被判成死规则。
			// 不进评分语料：别人的代码不是这一族尺子要扣分的对象。
			if strings.HasSuffix(rel, ".js") || strings.HasSuffix(rel, ".css") {
				c.vendor = append(c.vendor, qReadFile(t, p, rel))
			}
			return nil
		}
		if strings.Contains(rel, "/vendor/") {
			return nil
		}
		switch {
		case strings.HasSuffix(rel, ".go"):
			f := qReadFile(t, p, rel)
			c.goAll = append(c.goAll, f)
			if !strings.HasSuffix(rel, "_test.go") && !strings.Contains(rel, "/testdata/") {
				c.goSrc = append(c.goSrc, f)
			}
		case strings.Contains(rel, "internal/web/static/"):
			// index.html 拆出来的分片**没有扩展名**（split/index.html/01-head-layout 那种），
			// 只按扩展名收会把整棵 DOM 漏在语料外 —— 于是每一条样式都「零命中」，
			// 尺子会报出一片假死规则（一把全红的尺子和一把全绿的尺子一样没用）。
			ext := filepath.Ext(rel)
			if ext != ".js" && ext != ".css" && ext != ".html" && !strings.Contains(rel, "split/index.html/") {
				return nil
			}
			f := qReadFile(t, p, rel)
			c.frontend = append(c.frontend, f)
			if ext != ".css" {
				c.jsAll = append(c.jsAll, f)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("遍历源码树失败：%v", err)
	}
	if len(c.goSrc) < 100 || len(c.frontend) < 10 {
		t.Fatalf("语料像是空转的：Go 生产 %d 份、前端 %d 份（定位写错了会让整尺子恒绿）",
			len(c.goSrc), len(c.frontend))
	}
	return c
}

// qReadFile 读一份文件并把行尾归一；读失败判红而不是跳过（跳过的文件等于凭空「合规」）。
func qReadFile(t *testing.T, abs, rel string) qualityFile {
	t.Helper()
	b, err := os.ReadFile(abs)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	body := strings.ReplaceAll(string(b), "\r\n", "\n")
	return qualityFile{rel: rel, body: body, lines: strings.Split(strings.TrimSuffix(body, "\n"), "\n")}
}

// ---- 七族规则 ----

// collectQualityDefects 七族各跑一遍，汇总成一个列表。
func collectQualityDefects(c qualityCorpus) []defect {
	var out []defect
	for _, fn := range []func(qualityCorpus) []defect{
		ruleLockOverDB, ruleWholeStringWrite, ruleUndefinedCssVar, ruleDeadCssRule,
		ruleShadowedCssDecl, ruleDeadGoSymbol, ruleDeadJsFunction,
	} {
		out = append(out, fn(c)...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].rule != out[j].rule {
			return out[i].rule < out[j].rule
		}
		return out[i].where < out[j].where
	})
	return out
}

// qDbCallRe 抱着锁时要避开的库调用形状（单连接 SQLite：一次被钉住的往返会拖住整条链）。
var qDbCallRe = regexp.MustCompile(`\.(Exec|ExecContext|Query|QueryRow|QueryContext|QueryRowContext|Begin|BeginTx)\(`)

// qLockRe 锁的取。`defer X.Unlock()` 那一行算「放」，所以扫描区间的终点是函数封口而不是它。
var qLockRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.]*)\.Lock\(\)`)

// ruleLockOverDB 在「取锁之后、函数封口之前」的区间里出现了库调用 → 扣分。
//
// 为什么按区间而不是按 defer 配对：`m.Lock(); defer m.Unlock()` 是仓库里唯一在用的形状，
// 释放点写在取锁的下一行，真正的临界区一直到函数结束。
func ruleLockOverDB(c qualityCorpus) []defect {
	var out []defect
	for _, f := range c.goSrc {
		heldUntil := -1
		heldBy := ""
		for i, ln := range f.lines {
			trimmed := strings.TrimSpace(ln)
			if m := qLockRe.FindStringSubmatch(trimmed); m != nil && !strings.HasPrefix(trimmed, "//") {
				if heldUntil < 0 {
					heldBy, heldUntil = m[1], funcEndLine(f.lines, i)
				}
			}
			if heldUntil >= 0 && i > heldUntil {
				heldUntil = -1
			}
			if heldUntil < 0 || strings.HasPrefix(trimmed, "//") {
				continue
			}
			cm := qDbCallRe.FindStringSubmatch(trimmed)
			if cm == nil {
				continue
			}
			key := f.rel + "|" + heldBy + "|" + cm[1]
			if reason, ok := lockOverDBAllowlist[key]; ok {
				_ = reason
				continue
			}
			out = append(out, defect{
				rule:   "R1 抱着锁做库调用",
				where:  f.rel + ":" + strconv.Itoa(i+1),
				detail: "锁 " + heldBy + " 还抱着就发了 " + cm[1] + "（单连接 SQLite，这一次往返能把整条链钉住）",
				weight: wLockOverDB,
			})
			heldUntil = -1 // 同一处只扣一次，免得长函数刷出十条
		}
	}
	return out
}

// funcEndLine 从 start 往后找到顶格 `}`，即所在函数的封口。
func funcEndLine(lines []string, start int) int {
	for j := start + 1; j < len(lines); j++ {
		if lines[j] == "}" {
			return j
		}
	}
	return len(lines) - 1
}

// qWholeStringWriteRe 每帧把「到目前为止的整串」重写给 DOM 的两种形状。
var qWholeStringWriteRe = regexp.MustCompile(`\.(textContent|innerHTML)\s*\+=`)

// ruleWholeStringWrite 输出越长每帧越贵（O(n²) 字节），仓里已有的正确形状是
// createTextNode + appendData（只追加增量）。
func ruleWholeStringWrite(c qualityCorpus) []defect {
	var out []defect
	for _, f := range c.frontend {
		if filepath.Ext(f.rel) == ".html" {
			continue
		}
		for i, ln := range f.lines {
			if qWholeStringWriteRe.MatchString(ln) && !strings.Contains(ln, "豁免") {
				out = append(out, defect{rule: "R2 每帧整串重写 DOM", where: f.rel + ":" + strconv.Itoa(i+1),
					detail: strings.TrimSpace(ln), weight: wWholeStringWrite})
			}
		}
	}
	return out
}

// qCssVarUseRe / qCssVarDefRe：引用与定义的形状。setProperty 也算定义（JS 动态写的那种）。
//
// 定义的左边界要收引号：DOM 骨架里 `style="--x: #fff"` 是真定义，只认空白/分号/花括号
// 会把这一族整片读成「从没定义过」——那是量具的错，不是代码的错。
var (
	qCssVarUseRe = regexp.MustCompile(`var\(\s*(--[A-Za-z0-9-]+)`)
	qCssVarDefRe = regexp.MustCompile(`(?:^|[\s;{"'])(--[A-Za-z0-9-]+)\s*:`)
	qCssSetRe    = regexp.MustCompile(`setProperty\(\s*['"](--[A-Za-z0-9-]+)['"]`)
)

// ruleUndefinedCssVar 引用了整棵树里从没定义过的自定义属性，**且 var() 没给兜底值**：
// 那一条声明才是静默不生效的。
//
// 为什么不扣有兜底值的那一种：`var(--panel-3, #45494B)` 在变量缺席时按兜底值渲染，
// 效果与写死的颜色一致 —— 把它算成缺陷等于让尺子报一片假警（这一族 44 处全属此类，
// 是量具的错；改完只剩真正没有兜底、因而真的不生效的那几条）。
func ruleUndefinedCssVar(c qualityCorpus) []defect {
	defined := map[string]bool{}
	for _, f := range qCssVarDefSources(c) {
		for _, m := range qCssVarDefRe.FindAllStringSubmatch(f.body, -1) {
			defined[m[1]] = true
		}
		for _, m := range qCssSetRe.FindAllStringSubmatch(f.body, -1) {
			defined[m[1]] = true
		}
	}
	var out []defect
	for _, f := range c.frontend {
		if filepath.Ext(f.rel) != ".css" {
			continue
		}
		for i, ln := range f.lines {
			for _, m := range qCssVarUseRe.FindAllStringSubmatchIndex(ln, -1) {
				name := ln[m[2]:m[3]]
				if defined[name] || qCssVarHasFallback(ln, m[3]) || cssVarAllowlist[name] != "" {
					continue
				}
				out = append(out, defect{rule: "R3 引用未定义的 CSS 变量", where: f.rel + ":" + strconv.Itoa(i+1),
					detail: name + " 全树没有定义且 var() 没给兜底值：这一条声明不会生效", weight: wUndefinedCssVar})
			}
		}
	}
	return out
}

// qCssVarDefSources 定义的来源：前端三份语料，加上 Go 里出现 `style=` 的非测试文件
// （文档预览把 `--ws-fx:0.4` 这类量直接拼进内联 style，那同样是定义）。
func qCssVarDefSources(c qualityCorpus) []qualityFile {
	out := append([]qualityFile{}, c.frontend...)
	for _, f := range c.goSrc {
		if strings.Contains(f.body, "style=") {
			out = append(out, f)
		}
	}
	return out
}

// qCssVarHasFallback 从变量名的末尾往后看：`, <非空>` 才算真给了兜底值。
// 括号按深度配对，`var(--a, var(--b, 1px))` 这种嵌套不会被逗号截断在中间。
func qCssVarHasFallback(ln string, afterName int) bool {
	i := afterName
	for i < len(ln) && (ln[i] == ' ' || ln[i] == '\t') {
		i++
	}
	if i >= len(ln) || ln[i] != ',' {
		return false
	}
	comma := i
	depth := 0
	for j := comma + 1; j < len(ln); j++ {
		switch ln[j] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return strings.TrimSpace(ln[comma+1:j]) != ""
			}
			depth--
		}
	}
	return false
}

// 一把尺子读 CSS 只用一种形状会错得很难看：按「行尾带 {」找规则头，单行块整族读空；
// 按 `[^{}]*` 配对花括号，@media/@keyframes 里的规则会**丢掉所在的层**，于是
// 「两个不同的动画各写一遍 from 的 opacity」被读成「同一条声明写了两遍」（R5 的假扣分），
// 「@media 里再声明一遍」被读成盖掉了外层那条（其实只在窄屏生效）。
// 所以下面按花括号配对走一遍，并把每一层 @ 的头部留在选择器上当限定词。
var (
	qCssCommentRe  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	qCssDeclRe     = regexp.MustCompile(`[^;{}]+;?`)
	qCssPropNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
)

// qCssWrap 一层 @ 块：头部（当限定词用）与它自己的封口位置。
type qCssWrap struct {
	header string
	end    int
}

// qCssDecl 一条声明：属性名、值、所在行号（1 起）。
type qCssDecl struct {
	prop string
	val  string
	line int
}

// qCssBlock 一条规则：规范化的选择器、它的声明、规则头所在行号。
type qCssBlock struct {
	sel   string
	decls []qCssDecl
	line  int
}

// qCssBlocksOf 把一份 CSS 切成「块 → 声明」两层，行号现算，块的选择器带上它所在的 @ 层。
//
// 为什么要自己切而不按行扫：同一条规则可以写在三行里，也可以整条塞在一行里，
// 按行扫的那套会在后一种形状上静默读空。
func qCssBlocksOf(f qualityFile) []qCssBlock {
	body := qCssWithoutComments(f.body)
	var out []qCssBlock
	var wraps []qCssWrap
	i := 0
	for i < len(body) {
		openRel := strings.IndexByte(body[i:], '{')
		if openRel < 0 {
			break
		}
		open := i + openRel
		close := qMatchingBrace(body, open)
		if close < 0 {
			break
		}
		for len(wraps) > 0 && wraps[len(wraps)-1].end <= open {
			wraps = wraps[:len(wraps)-1]
		}
		header := strings.TrimSpace(body[i:open])
		if header == "" {
			i = close + 1
			continue
		}
		// 有内层花括号的 @（@media/@supports/@layer/@keyframes）不是规则，只当一层限定词压下去。
		if strings.HasPrefix(header, "@") && strings.IndexByte(body[open+1:close], '{') >= 0 {
			wraps = append(wraps, qCssWrap{header: qNormSelector(header), end: close})
			i = open + 1
			continue
		}
		sel := qNormSelector(header)
		if len(wraps) > 0 {
			sel = wraps[len(wraps)-1].header + " > " + sel
		}
		ruleStart := len(body) - len(strings.TrimLeft(body[i:], " \t\r\n"))
		out = append(out, qCssBlock{sel: sel, decls: qCssDeclsOf(body, body[open+1:close], open+1),
			line: 1 + strings.Count(body[:ruleStart], "\n")})
		i = close + 1
	}
	return out
}

// qCssWithoutComments 注释整段抹掉，但**保留行数**：直接换成空串会让后面所有行号往前跳，
// 而这条尺子的每一笔扣分都得指得到人。
func qCssWithoutComments(body string) string {
	var b strings.Builder
	last := 0
	for _, m := range qCssCommentRe.FindAllStringIndex(body, -1) {
		b.WriteString(body[last:m[0]])
		b.WriteString(strings.Repeat("\n", strings.Count(body[m[0]:m[1]], "\n")))
		last = m[1]
	}
	b.WriteString(body[last:])
	return b.String()
}

// qMatchingBrace 从 open 那枚 { 找到配对的 }；不配对返回 -1（读到底，别把尾部当规则）。
func qMatchingBrace(body string, open int) int {
	depth := 0
	for i := open; i < len(body); i++ {
		switch body[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// qCssDeclsOf 切一段声明体；base 是这一段在整份文件里的起始位置，用来现算行号。
func qCssDeclsOf(body, declText string, base int) []qCssDecl {
	var decls []qCssDecl
	for _, dm := range qCssDeclRe.FindAllStringIndex(declText, -1) {
		txt := strings.TrimSpace(declText[dm[0]:dm[1]])
		idx := strings.Index(txt, ":")
		if idx < 0 {
			continue
		}
		prop := strings.TrimSpace(txt[:idx])
		if !qCssPropNameRe.MatchString(prop) {
			continue
		}
		decls = append(decls, qCssDecl{prop: prop, val: strings.TrimSpace(strings.TrimSuffix(txt[idx+1:], ";")),
			line: 1 + strings.Count(body[:base+dm[0]], "\n")})
	}
	return decls
}

// qClassNamesRe 从一个选择器里取出全部类名（.a.b、.a:hover、:not(.a) 都要认）。
var qClassNamesRe = regexp.MustCompile(`\.([A-Za-z_][A-Za-z0-9_-]*)`)

// qIdentClassRe 前端语料的「名字」切分：允许连字符，类名才不会被拆成三段。
//
// 这条是 R4 的命门：按 [A-Za-z0-9_] 切的话，`rf-cv-side` 在 HTML 里变成三个 token，
// 于是每条带连字符的样式都「零命中」——一把全红的尺子和一把全绿的尺子一样没用。
var qIdentClassRe = regexp.MustCompile(`[A-Za-z_$][A-Za-z0-9_$-]*`)

// qFrontendNameCounts 类名与函数名共用一份计数表（切 js + html 语料一次）。
func qFrontendNameCounts(files []qualityFile) map[string]int {
	counts := map[string]int{}
	for _, f := range files {
		for _, tok := range qIdentClassRe.FindAllString(f.body, -1) {
			counts[tok]++
		}
	}
	return counts
}

// qDomProducers 「能把类名放进 DOM」的那一份语料：前端 js + html、三方库（mermaid 自己造出
// .cluster/.labelBkg 这类名字），再加**非测试** Go 文件里出现 `class=` 的那些。
//
// 为什么必须有 Go 那半：文档预览的 HTML 是 Go 拼的（sheetproc/slideproc/wordproc 各发一批
// ws-/wp- 类名），只把前端当生产者的话整族真在用的样式会被判死。测试文件不算生产者 ——
// 那里出现的类名是断言，不是渲染。
func qDomProducers(c qualityCorpus) []qualityFile {
	out := append([]qualityFile{}, c.jsAll...)
	out = append(out, c.vendor...)
	for _, f := range c.goSrc {
		if strings.Contains(f.body, "class=") {
			out = append(out, f)
		}
	}
	return out
}

// 类名可能是**拼出来的**（`'fd-row fd-' + r.k`、`` `pill-${tone}` ``）。这两种形状在语料里
// 出现的是前缀，不是整名，所以「整名零命中」不能直接判死 —— 否则每条拼接样式都会被报成死规则，
// 尺子就退化成噪声发生器（这一族改动只让 R4 更准，没放松任何一处）。
var (
	// 这一条用双引号串而不是反引号串：字符类里要放反引号，Go 的原始串装不下它。
	// 尾部引号 + `+` 才是拼接的形状，**开头不能要求引号** —— 真实形状是
	// `'<span class="cap-badge cap-badge-' + it.group`，前缀左边是个空格；要求引号的话整族拼接样式照样报死。
	qConcatPrefixRe   = regexp.MustCompile("([A-Za-z0-9_-]*-)['\"`]\\s*\\+")
	qTemplatePrefixRe = regexp.MustCompile(`([A-Za-z0-9_-]*-)\$\{`)
	// Go 侧的拼法是格式串：`slideproc/html.go:101` 的 `<div class="ws-sh ws-sh-%s">` ——
	// 不吃这一形状的话 `.ws-sh-hole`/`.ws-sh-table` 两条真在渲染的规则会被判死。
	qFormatPrefixRe = regexp.MustCompile(`([A-Za-z0-9_-]*-)%[sdv]`)
)

// qConcatPrefixes 收集语料里所有「以 - 结尾、后面接变量」的类名前缀。
func qConcatPrefixes(files []qualityFile) map[string]bool {
	out := map[string]bool{}
	for _, f := range files {
		for _, re := range []*regexp.Regexp{qConcatPrefixRe, qTemplatePrefixRe, qFormatPrefixRe} {
			for _, m := range re.FindAllStringSubmatch(f.body, -1) {
				// 下限取 3（一位词根 + 连字符）：`08b-file-diff.js:128` 的 `'fd-row fd-' + r.k` 就是三位前缀，
				// 取 4 会把 `.fd-add`/`.fd-del` 这类真在用的拼接样式照样判死（扣分点名过它们）。
				if len(m[1]) >= 3 {
					out[m[1]] = true
				}
			}
		}
	}
	return out
}

// qPrefixAlive 类名是否被某个拼接前缀盖住。
func qPrefixAlive(prefixes map[string]bool, cls string) bool {
	for p := range prefixes {
		if strings.HasPrefix(cls, p) {
			return true
		}
	}
	return false
}

// ruleDeadCssRule 类选择器的类名在 DOM 生产者里零命中：这条规则不参与渲染，却仍要被人读。
//
// 只在**整棵树**零命中才扣：类名可能出现在任何一份分片里（面板画在 06、样式写在 04），
// 按同文件配对会抓到一堆假死规则。
func ruleDeadCssRule(c qualityCorpus) []defect {
	producers := qDomProducers(c)
	hits := qFrontendNameCounts(producers)
	prefixes := qConcatPrefixes(producers)
	var out []defect
	for _, f := range c.frontend {
		if filepath.Ext(f.rel) != ".css" {
			continue
		}
		reported := map[string]bool{}
		for _, blk := range qCssBlocksOf(f) {
			for _, selCls := range qClassNamesRe.FindAllStringSubmatch(blk.sel, -1) {
				cls := selCls[1]
				if hits[cls] > 0 || qPrefixAlive(prefixes, cls) || deadCssAllowlist[cls] != "" || reported[cls] {
					continue
				}
				reported[cls] = true
				out = append(out, defect{rule: "R4 死 CSS 规则", where: f.rel + ":" + strconv.Itoa(blk.line),
					detail: "." + cls + " 在 DOM 生产者（前端 js/html 与 Go 拼的 HTML）里一次都没出现", weight: wDeadCssRule})
			}
		}
	}
	return out
}

// ruleShadowedCssDecl 同一份文件里，同一选择器把同一属性声明了两遍：前一份是静默 no-op。
//
// 为什么单独一族（而不是并进 R4）：R4 抓的是「整条规则没人用」，这一族抓的是「规则在用、
// 但那一行没在用」—— 后一种在页面上完全看不出来，改样式的人却会去改那一行。
func ruleShadowedCssDecl(c qualityCorpus) []defect {
	var out []defect
	for _, f := range c.frontend {
		if filepath.Ext(f.rel) != ".css" {
			continue
		}
		seen := map[string]int{} // "选择器|属性" -> 上一次出现的行号
		for _, blk := range qCssBlocksOf(f) {
			for _, d := range blk.decls {
				key := blk.sel + "|" + d.prop
				if prev, ok := seen[key]; ok {
					out = append(out, defect{rule: "R5 被后一份盖掉的 CSS 声明", where: f.rel + ":" + strconv.Itoa(prev),
						detail: d.prop + " 在 " + blk.sel + " 上又被第 " + strconv.Itoa(d.line) + " 行声明了一遍：前一份不生效",
						weight: wShadowedCssDecl})
				}
				seen[key] = d.line
			}
		}
	}
	return out
}

// qNormSelector 把选择器压成可比的形状（去多余空白）。
func qNormSelector(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.ReplaceAll(s, ", ", ",")
}

// qWordRe 标识符切分：算「某个名字在语料里出现过几次」就用它。
var qWordRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// qDeadGoDeclRe 包级函数声明（不含方法）：非导出名字才抓，导出的可能给包外/反射用。
var qDeadGoDeclRe = regexp.MustCompile(`^func ([a-z][A-Za-z0-9_]*)\(`)

// ruleDeadGoSymbol 非导出包级函数在整个 .go 语料里只出现一次（就是声明）→ 死码。
func ruleDeadGoSymbol(c qualityCorpus) []defect {
	counts := qTokenCounts(c.goAll)
	var out []defect
	for _, f := range c.goSrc {
		for i, ln := range f.lines {
			m := qDeadGoDeclRe.FindStringSubmatch(ln)
			if m == nil {
				continue
			}
			if deadGoAllowlist[m[1]] != "" || m[1] == "main" || strings.HasPrefix(m[1], "test") {
				continue
			}
			if counts[m[1]] <= 1 {
				out = append(out, defect{rule: "R6 Go 零调用符号", where: f.rel + ":" + strconv.Itoa(i+1),
					detail: m[1] + " 声明之后全树没人提（出现 " + strconv.Itoa(counts[m[1]]) + " 次）",
					weight: wDeadGoSymbol})
			}
		}
	}
	return out
}

// qDeadJsDeclRe 前端函数声明（`function name(` 与 `var name = function`）。
var qDeadJsDeclRe = regexp.MustCompile(`^\s*(?:function ([A-Za-z_$][A-Za-z0-9_$]*)\s*\(|var ([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*function\b)`)

// ruleDeadJsFunction 前端函数在整个 js/html 语料里只出现一次 → 死码。
func ruleDeadJsFunction(c qualityCorpus) []defect {
	counts := qFrontendNameCounts(c.jsAll)
	var out []defect
	for _, f := range c.frontend {
		if filepath.Ext(f.rel) == ".css" {
			continue
		}
		for i, ln := range f.lines {
			m := qDeadJsDeclRe.FindStringSubmatch(ln)
			if m == nil {
				continue
			}
			name := m[1]
			if name == "" {
				name = m[2]
			}
			if deadJsAllowlist[name] != "" || strings.HasPrefix(name, "test") || strings.HasPrefix(name, "alProbe") {
				continue
			}
			if counts[name] <= 1 {
				out = append(out, defect{rule: "R7 前端零调用函数", where: f.rel + ":" + strconv.Itoa(i+1),
					detail: name + " 声明之后前端没人提（出现 " + strconv.Itoa(counts[name]) + " 次）",
					weight: wDeadJsFunction})
			}
		}
	}
	return out
}

// qTokenCounts 语料级标识符计数（一次切完，供两条「零调用」规则共用）。
func qTokenCounts(files []qualityFile) map[string]int {
	counts := map[string]int{}
	for _, f := range files {
		for _, tok := range qWordRe.FindAllString(f.body, -1) {
			counts[tok]++
		}
	}
	return counts
}

// qGoSymbolExists / qJsSymbolExists / qCssRuleExists 给豁免表的新鲜度检查用。
func qGoSymbolExists(c qualityCorpus, name string) bool {
	for _, f := range c.goAll {
		if strings.Contains(f.body, "func "+name+"(") || strings.Contains(f.body, "func ("+name) {
			return true
		}
	}
	return false
}

func qJsSymbolExists(c qualityCorpus, name string) bool {
	for _, f := range c.frontend {
		if strings.Contains(f.body, "function "+name+"(") || strings.Contains(f.body, "var "+name+" =") {
			return true
		}
	}
	return false
}

func qCssRuleExists(c qualityCorpus, cls string) bool {
	for _, f := range c.frontend {
		if strings.Contains(f.body, "."+cls) {
			return true
		}
	}
	return false
}
