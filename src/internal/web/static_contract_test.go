package web

// 前后端「画布元数据」契约测试。
//
// 为什么需要（与 route_dump_test.go 同一类缺口）：前端是 go:embed 进二进制的多文件 SPA，
// 后端加一种节点类型 / 分支规则类型时，前端没有任何编译期信号——只会在画布上静默失能：
//   - 调色板漏一项 → 节点建不出来；
//   - 分支规则下拉漏一项 → 打开既有节点再保存，会把这条规则**改写成别的类型**（本轮就发现
//     toolcalls 规则在旧下拉框里根本无法表达）；
//   - 轨迹标签漏一项 → 节点跑完在逐轮明细里显示成英文裸类型。
// 因此这里把权威定义直接从 Go 源码里抽出来比对，而不是在测试里再抄一份清单。

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/web/webstatic"
)

// readStatic 读嵌入的前端文件（测试工作目录 = 本包目录）。
// 走 webstatic.Read 而非直接读 embed：文件被拆成 static/split/<name>/ 分片时，这里拿到的
// 仍是浏览器会拿到的同一份拼接结果，契约测试因此不必跟着文件结构改。
func readStatic(t *testing.T, name string) string {
	t.Helper()
	b, err := webstatic.Read(staticFS, "static/"+name)
	if err != nil {
		t.Fatalf("读取 static/%s 失败：%v", name, err)
	}
	return string(b)
}

// readGo 读同模块其它包的源码（权威定义所在处）。
func readGo(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", rel, err)
	}
	return string(b)
}

// readGoPkg 拼接一个 Go 包目录下全部非测试源码。
// 需要它是因为权威定义可能被拆到同包的多个文件里（engine.go → engine_run/engine_branch/engine_cancel）；
// 按包读而不是按文件读，符号就能在包内自由搬家，不会再打破这里的正则 pin。
func readGoPkg(t *testing.T, dir string) string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取目录 %s 失败：%v", dir, err)
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		names = append(names, e.Name())
	}
	if len(names) == 0 {
		t.Fatalf("%s 下没有 .go 源文件", dir)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(readGo(t, dir+"/"+n))
		b.WriteByte('\n')
	}
	return b.String()
}

// jsArrayStrings 抽出 `var NAME = ['a', 'b']` 里的字符串字面量。
func jsArrayStrings(t *testing.T, src, name string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?s)var\s+` + regexp.QuoteMeta(name) + `\s*=\s*\[(.*?)\]`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("前端未找到数组 %s（被改名或删除？契约测试需要一并更新）", name)
	}
	var out []string
	for _, s := range regexp.MustCompile(`'([^']*)'|"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
		if s[1] != "" {
			out = append(out, s[1])
		} else {
			out = append(out, s[2])
		}
	}
	return out
}

// goConstValues 抽出 `LoopNodeXxx = "value"` 形态常量的取值集合。
func goConstValues(t *testing.T, src, prefix string) []string {
	t.Helper()
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(prefix) + `\w*\s*=\s*"([^"]+)"`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("Go 源码里未抽到 %s* 常量（改名或换写法需同步本测试）", prefix)
	}
	return out
}

// matchRuleCaseTypes 抽出 matchRule 外层 switch 的规则类型集合（权威定义）。
// 只取缩进一级的 `case "x":`——嵌套在 when/op 里的分支同样写作 case，但它们不是规则类型。
func matchRuleCaseTypes(t *testing.T, src string) []string {
	t.Helper()
	body := regexp.MustCompile(`(?s)func matchRule\(.*?\n\tdefault:\n`).FindString(src)
	if body == "" {
		t.Fatal("未定位到 matchRule 函数体（签名或结构变更需同步本测试）")
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^\tcase "([a-z0-9]+)":`).FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatal("matchRule 未抽到任何规则类型")
	}
	return out
}

func eqSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	g, w := append([]string{}, got...), append([]string{}, want...)
	sort.Strings(g)
	sort.Strings(w)
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("%s 不一致：前端=%v 后端=%v", what, g, w)
	}
}

// TestStaticPaletteMatchesBackendNodeTypes 调色板必须与后端节点类型常量一一对应（不多不少）。
// 后端新增一种节点而前端漏改时，节点在画布上根本创建不出来，且不会有任何报错。
func TestStaticPaletteMatchesBackendNodeTypes(t *testing.T) {
	want := goConstValues(t, readGo(t, "../loop/dao/entities.go"), "LoopNode")
	got := jsArrayStrings(t, readStatic(t, "agentloop.js"), "AL_PALETTE")
	eqSet(t, "节点调色板 AL_PALETTE ↔ loopdao.LoopNode*", got, want)
}

// TestStaticRuleEditorCoversEngineRuleTypes 分支规则编辑器必须能表达引擎支持的全部规则类型。
// 这里抓的是最坏的一类漂移：下拉框少一项 → 用户打开既有节点点保存，那条规则被静默改写成默认类型。
func TestStaticRuleEditorCoversEngineRuleTypes(t *testing.T) {
	src := readStatic(t, "agentloop.js")
	want := matchRuleCaseTypes(t, readGoPkg(t, "../loop/services"))
	got := jsArrayStrings(t, src, "AL_RULE_TYPE_ORDER")
	eqSet(t, "规则类型下拉 AL_RULE_TYPE_ORDER ↔ engine.matchRule", got, want)

	// 每种需要「值」的规则都必须有：值字段名 + 中文标签（否则渲染出无意义的空控件）。
	for _, typ := range want {
		if typ == "always" {
			continue
		}
		if !reHas(src, `AL_RULE_VAL_ATTR\s*=\s*\{[^}]*\b`+typ+`\s*:`) {
			t.Fatalf("规则类型 %s 在前端 AL_RULE_VAL_ATTR 里没有值字段映射", typ)
		}
		if !reHas(src, `AL_RULE_TYPE_LABEL\s*=\s*\{[^}]*\b`+typ+`\s*:`) {
			t.Fatalf("规则类型 %s 在前端 AL_RULE_TYPE_LABEL 里没有中文标签", typ)
		}
	}
	// count 规则的四个统计口径与五种比较符必须与后端 countRuleTarget/op switch 对齐，
	// 否则配出来的规则在后端永不吃到（of 拼错）或直接不命中（op 拼错）。
	eqSet(t, "count 统计口径", jsObjectKeys(src, "AL_RULE_COUNT_OF"),
		[]string{"exec", "attempts", "streak", "turns"})
	eqSet(t, "count 比较符", jsObjectKeys(src, "AL_RULE_COUNT_OP"),
		[]string{"lt", "le", "gt", "ge", "eq"})
	// skip 三态：判定/E2E 规则的下拉必须有「不适用」，否则用户只能把 skip 表达成 fail → 无解修复回环。
	for _, typ := range []string{"judge", "e2e"} {
		if !reHas(src, `(?m)`+typ+`\s*:\s*\[[^\]]*'skip'`) {
			t.Fatalf("规则 %s 的候选值缺 skip（三态判定在 UI 上不可表达）", typ)
		}
	}
}

// reHas 正则命中判定。
func reHas(src, pattern string) bool { return regexp.MustCompile(pattern).MatchString(src) }

// hasJSKey 判定 JS 对象字面量里是否存在某个键（单行与多行写法都覆盖）。
func hasJSKey(src, key string) bool { return reHas(src, `[,{]\s*`+regexp.QuoteMeta(key)+`\s*:`) }

// jsObjectKeys 抽出对象字面量 `var NAME = { a: '...', b: '...' }` 的键集合。
func jsObjectKeys(src, name string) []string {
	m := regexp.MustCompile(`(?s)var\s+` + regexp.QuoteMeta(name) + `\s*=\s*\{(.*?)\}`).FindStringSubmatch(src)
	if m == nil {
		return nil
	}
	var out []string
	for _, k := range regexp.MustCompile(`[,{]\s*([a-z]+)\s*:`).FindAllStringSubmatch("{"+m[1], -1) {
		out = append(out, k[1])
	}
	return out
}

// TestStaticNodeTypeLabelsEverywhere 每种节点类型都要在「节点卡片标签 / 弹窗描述 / 弹窗帮助 /
// 逐轮明细类型名 / 运行详情标签」五处有中文名。漏一处的表现各不相同，但都会让用户看到裸英文。
func TestStaticNodeTypeLabelsEverywhere(t *testing.T) {
	types := goConstValues(t, readGo(t, "../loop/dao/entities.go"), "LoopNode")
	al := readStatic(t, "agentloop.js")
	app := readStatic(t, "app.js")
	trace := readStatic(t, "trace.js")
	appMap := jsObjectRegion(t, app, "function nodeTypeLabel(type) {\n    var map = ")
	traceMap := jsObjectRegion(t, trace, "var NODE_TYPE_LABEL = ")
	for _, typ := range types {
		if !strings.Contains(al, "t === '"+typ+"'") {
			t.Fatalf("agentloop.js alNodeLabel 缺节点类型 %s（画布卡片会显示裸类型）", typ)
		}
		for _, obj := range []string{"NODE_DESCRIPTIONS", "NODE_HELP"} {
			region := regexp.MustCompile(`(?s)var\s+` + obj + `\s*=\s*\{(.*?)\n  \};`).FindString(al)
			if region == "" {
				t.Fatalf("未定位到前端对象 %s", obj)
			}
			if !hasJSKey("{"+region, typ) {
				t.Fatalf("%s 缺节点类型 %s", obj, typ)
			}
		}
		if !hasJSKey(appMap, "'"+typ+"'") {
			t.Fatalf("app.js nodeTypeLabel 缺节点类型 %s", typ)
		}
		if !hasJSKey(traceMap, typ) {
			t.Fatalf("trace.js NODE_TYPE_LABEL 缺节点类型 %s", typ)
		}
	}
}

// jsObjectRegion 截出「以 prefix 开头的对象字面量」正文（用于把键检查限定在该对象内，
// 避免同名键在别处出现而被误判为已覆盖）。
func jsObjectRegion(t *testing.T, src, prefix string) string {
	t.Helper()
	i := strings.Index(src, prefix)
	if i < 0 {
		t.Fatalf("前端未找到对象：%s", prefix)
	}
	rest := src[i+len(prefix):]
	end := strings.Index(rest, "\n  };")
	if end < 0 {
		end = strings.Index(rest, "};")
	}
	if end < 0 {
		t.Fatalf("对象 %s 未正常闭合", prefix)
	}
	return "{" + rest[:end]
}

// jsOrGoStrings 抽出源码片段里的字符串字面量（单/双引号两种写法），只保留含非 ASCII 的——
// 即真正给用户看的文案。JSON 字段名（intent/pass/score/issues）与 typeof 的类型名
// （string/number）两侧本就不必一致，滤掉才不会把契约退化成「逐字符抄一遍」。
func jsOrGoStrings(src string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`'([^'\n]*)'|"([^"\n]*)"`).FindAllStringSubmatch(src, -1) {
		s := m[1]
		if s == "" {
			s = m[2]
		}
		if strings.IndexFunc(s, func(r rune) bool { return r > 127 }) >= 0 {
			out = append(out, s)
		}
	}
	return out
}

// TestStaticJudgeTextMatchesGoFormatter 判定文案的两份实现必须同口径。
//
// 后端 judgeText 把 judge_json 预置成 chat_events 轨迹行文本，前端 fmtJudge 在另一条路径上
// 渲染同一份 JSON——各写一份的漂移表现是「同一节点在两个视图里一个显示识别意图、一个显示
// 判定未通过」（本轮修掉的就是这个：judgeText 缺 intent 分支，把只有分类标签的判定印成
// 「未通过」）。这里比对两侧函数体的展示文案集合，任一侧改词或删分支即红。
func TestStaticJudgeTextMatchesGoFormatter(t *testing.T) {
	goSrc := readGo(t, "../web/handler/trace_recorder.go")
	goBody := regexp.MustCompile(`(?s)func judgeText\(.*?\n\}\n`).FindString(goSrc)
	if goBody == "" {
		t.Fatal("未定位到 Go 侧 judgeText 函数体（改名或换写法需同步本测试）")
	}
	jsBody := regexp.MustCompile(`(?s)function fmtJudge\(.*?\n  \}`).FindString(readStatic(t, "trace.js"))
	if jsBody == "" {
		t.Fatal("未定位到前端 fmtJudge 函数体")
	}
	// 意图节点走独立文案分支：两侧都必须先看 intent 是不是字符串。
	if !strings.Contains(goBody, `Get("intent")`) {
		t.Fatal("Go judgeText 未先看 intent 字段 → 意图节点会被印成「判定：未通过」")
	}
	if !strings.Contains(jsBody, "typeof j.intent === 'string'") {
		t.Fatal("前端 fmtJudge 未先看 intent 字段")
	}
	eqSet(t, "判定展示文案 judgeText ↔ fmtJudge", jsOrGoStrings(goBody), jsOrGoStrings(jsBody))
}

// ----------------------------------------------------------------------------------
// 上下文压缩节点：面板 ↔ 后端白名单 ↔ worker 面板词汇/量程/默认值 三方对齐
// ----------------------------------------------------------------------------------

// jsFieldObjects 抽出数组字面量里每个 `{ key: 'x', min: 3 }` 单项（一项一行、值为字面量的写法）。
func jsFieldObjects(t *testing.T, src, name string) []map[string]string {
	t.Helper()
	m := regexp.MustCompile(`(?s)var\s+` + regexp.QuoteMeta(name) + `\s*=\s*\[(.*?)\n  \];`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("前端未找到数组 %s（被改名或换成多行写法需同步本测试）", name)
	}
	var out []map[string]string
	for _, item := range regexp.MustCompile(`\{[^{}\n]*\}`).FindAllString(m[1], -1) {
		o := map[string]string{}
		for _, kv := range regexp.MustCompile(`(\w+):\s*'([^']*)'|(\w+):\s*([-\d.]+)`).FindAllStringSubmatch(item, -1) {
			if kv[1] != "" {
				o[kv[1]] = kv[2]
			} else {
				o[kv[3]] = kv[4]
			}
		}
		out = append(out, o)
	}
	if len(out) == 0 {
		t.Fatalf("数组 %s 里没抽到任何项", name)
	}
	return out
}

// goSliceStrings 抽出 `var NAME = []string{"a", "b"}` 的字面量集合（后端白名单的权威定义）。
func goSliceStrings(t *testing.T, src, name string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?s)var\s+` + regexp.QuoteMeta(name) + `\s*=\s*\[\]string\{(.*?)\}`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("Go 源码里未找到 %s（改名或换写法需同步本测试）", name)
	}
	var out []string
	for _, q := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(m[1], -1) {
		out = append(out, q[1])
	}
	if len(out) == 0 {
		t.Fatalf("%s 是空表", name)
	}
	return out
}

// aimgmtRow worker 配置面板（aimgmt.go）里一行字段声明。
type aimgmtRow struct {
	prop  string // 配置键，如 ai.context.tokenBudget
	min   string // 量程下限
	label string // 面板上的中文名
}

// aimgmtRows getter 名 → 面板声明。量程两列取字面量，因此表里用表达式（如 7*24*…）的行会被跳过。
func aimgmtRows(t *testing.T) map[string]aimgmtRow {
	t.Helper()
	out := map[string]aimgmtRow{}
	re := regexp.MustCompile(`\{"(ai\.[\w.]+)", "(\w+)", "\w+", ([-\d.]+), ([-\d.]+), "([^"]*)", "([^"]*)"`)
	for _, m := range re.FindAllStringSubmatch(readGo(t, "../config/aimgmt.go"), -1) {
		out[m[2]] = aimgmtRow{prop: m[1], min: m[3], label: m[6]}
	}
	if len(out) < 10 {
		t.Fatalf("只从 aimgmt.go 抽到 %d 行面板字段（写法变更需同步本测试）", len(out))
	}
	return out
}

// propDefaults 配置键 → ai-default-specs.properties 里的默认值。
func propDefaults(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^([\w.]+)=(.*)$`).FindAllStringSubmatch(
		readGo(t, "../config/resources/ai-default-specs.properties"), -1) {
		out[m[1]] = strings.TrimSpace(m[2])
	}
	if len(out) < 10 {
		t.Fatalf("只抽到 %d 条配置默认值", len(out))
	}
	return out
}

// panelLabelBase 去掉标签尾部括号补充说明后的基名（中英文括号都认）。
// 节点面板把「怎么填」写在输入框占位上，基名才是要与 worker 面板对齐的词汇。
func panelLabelBase(s string) string {
	for _, pair := range [][2]string{{"（", "）"}, {"(", ")"}} {
		if !strings.HasSuffix(s, pair[1]) {
			continue
		}
		if i := strings.LastIndex(s, pair[0]); i > 0 {
			return s[:i]
		}
	}
	return s
}

// TestStaticCompactPanelMatchesNodeWhitelist 压缩节点面板上的每一项参数都必须真的接到后端，
// 并且用词/量程/默认值与 worker 面板同源。
//
// 三个方向各对应一类真实故障，且都不会报错：
//   - 面板多出后端不认的键 → 落进 ignoredKeys，用户填了不生效（假旋钮）；
//   - 后端支持、面板没有 → 只能改全局，节点级覆盖形同虚设；
//   - 标签/量程/默认值抄歪 → 同一个参数在两个界面上叫不同名字、填出后端拒绝的值，
//     或「留空 = 继承全局」的提示写着与真实默认不同的数。
func TestStaticCompactPanelMatchesNodeWhitelist(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	fields := jsFieldObjects(t, al, "AL_COMPACT_FIELDS")
	var got []string
	for _, f := range fields {
		got = append(got, f["key"])
	}
	want := goSliceStrings(t, readGo(t, "../loop/nodes/compact.go"), "compactOverrideKeys")
	eqSet(t, "压缩面板 AL_COMPACT_FIELDS ↔ nodes/compact.go compactOverrideKeys", got, want)

	rows, defs := aimgmtRows(t), propDefaults(t)
	seen := map[string]bool{}
	for _, f := range fields {
		k := f["key"]
		if seen[k] {
			t.Fatalf("面板字段 %s 出现两次（保存时后一份会静默盖掉前一份）", k)
		}
		seen[k] = true
		row, ok := rows[k]
		if !ok {
			t.Fatalf("面板字段 %s 不是 aimgmt.go 里任何配置 getter → 后端合并覆盖时无人认领", k)
		}
		if base := panelLabelBase(f["label"]); base != panelLabelBase(row.label) {
			t.Fatalf("面板字段 %s 的中文名与 worker 面板不一致：节点=%q 面板=%q", k, base, panelLabelBase(row.label))
		}
		if f["min"] != row.min {
			t.Fatalf("面板字段 %s 的量程下限与后端 schema 不一致：节点=%q 面板=%q（填到后端量程外会被拒绝或静默回落）", k, f["min"], row.min)
		}
		d, ok := defs[row.prop]
		if !ok {
			t.Fatalf("配置 %s（%s）在 ai-default-specs.properties 里没有默认值", row.prop, k)
		}
		if f["def"] != d {
			t.Fatalf("面板字段 %s 的「留空 = 继承全局」提示值与真实默认不符：提示=%q 默认=%q", k, f["def"], d)
		}
	}
}

// TestStaticCompactVocabularyMatchesGo 压缩模式与「为什么没压」的原因，前后端必须是同一套词。
//
// 漏一个的表现都是裸英文串进用户界面：节点卡片显示 detect 却在下拉里选不到、
// 逐轮明细里出现「未压缩（below_min_reduction）」。
func TestStaticCompactVocabularyMatchesGo(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	app := readStatic(t, "app.js")
	svc := readGo(t, "../agent/services/compact.go")
	modes := goConstValues(t, svc, "CompactMode")
	blocked := goConstValues(t, svc, "CompactBlocked")

	eqSet(t, "压缩模式下拉 ↔ agent CompactMode*",
		func() []string {
			var v []string
			for _, o := range jsFieldObjects(t, al, "AL_COMPACT_MODE_OPTIONS") {
				v = append(v, o["value"])
			}
			return v
		}(), modes)

	// 逐轮明细里两张中文表的键必须各自覆盖全量（缺一个就是界面上的裸英文）。
	for name, want := range map[string][]string{"cModeText": modes, "cBlockedText": blocked} {
		reg := regexp.MustCompile(`(?s)var\s+` + name + `\s*=\s*\{(.*?)\n        \}`).FindString(app)
		if reg == "" {
			t.Fatalf("app.js 未找到中文表 %s（改名/换缩进需同步本测试）", name)
		}
		var keys []string
		for _, m := range regexp.MustCompile(`(?m)^\s+([a-z_]+)\s*:`).FindAllStringSubmatch(reg, -1) {
			keys = append(keys, m[1])
		}
		eqSet(t, "app.js "+name+" ↔ Go 常量", keys, want)
	}
}

// TestStaticConfigTabTypesShareOneList 「配置」Tab 的可见性、表单渲染、读回 workConfig 三处
// 必须同源。历史上这两处各写一份 if 链：新增一种带配置表单的节点若漏掉保存路径那一处，
// 表现是「面板填得明明白白，保存下来什么也没有」。
func TestStaticConfigTabTypesShareOneList(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	types := jsArrayStrings(t, al, "AL_CONFIG_TAB_TYPES")
	branchTypes := func(fn string) []string {
		body := regexp.MustCompile(`(?s)function\s+` + fn + `\(.*?\n  \}`).FindString(al)
		if body == "" {
			t.Fatalf("未定位到前端函数 %s（签名或缩进变更需同步本测试）", fn)
		}
		var out []string
		for _, m := range regexp.MustCompile(`t === '([a-z0-9]+)'`).FindAllStringSubmatch(body, -1) {
			out = append(out, m[1])
		}
		return out
	}
	eqSet(t, "AL_CONFIG_TAB_TYPES ↔ alNodeConfigTab 分支", types, branchTypes("alNodeConfigTab"))
	eqSet(t, "AL_CONFIG_TAB_TYPES ↔ alReadNodeConfig 分支", types, branchTypes("alReadNodeConfig"))
	// 两处消费点（Tab 可见性 + 保存读回）都必须查同一份名单，而不是各自再抄一遍类型。
	if n := strings.Count(al, "AL_CONFIG_TAB_TYPES.indexOf(t) >= 0"); n != 2 {
		t.Fatalf("配置 Tab 名单的消费点应为 2 处（可见性 + 保存），实际 %d 处", n)
	}
}

// goStructJSONTags 抽出某个结构体里所有 `json:"name"` 标签名。
func goStructJSONTags(t *testing.T, src, typeName string) []string {
	t.Helper()
	body := regexp.MustCompile(`(?s)type\s+` + regexp.QuoteMeta(typeName) + `\s+struct\s*\{(.*?)\n\}`).FindStringSubmatch(src)
	if body == nil {
		t.Fatalf("Go 源码里未找到结构体 %s", typeName)
	}
	var out []string
	for _, m := range regexp.MustCompile(`json:"([A-Za-z]+)`).FindAllStringSubmatch(body[1], -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("结构体 %s 没有 json 标签", typeName)
	}
	return out
}

// TestStaticCompactDetailKeysMatchReport 逐轮明细里的「上下文压缩」段只能读后端真有的字段。
//
// 这条是前后端之间唯一没有编译期保护的一段：app.js 按名字取 report.xxx，后端改字段/漏字段的表现
// 是面板上一排 undefined，或某个信息（比如「为什么没压」）永久消失。
// 因此取子集口径：面板读的每个键都必须在后端存在（反向不要求——后端可以留字段不上界面）。
func TestStaticCompactDetailKeysMatchReport(t *testing.T) {
	app := readStatic(t, "app.js")
	sec := regexp.MustCompile(`(?s)var cRep = cState\.report.*?\n      \}`).FindString(app)
	if sec == "" {
		t.Fatal("未定位到 app.js 的压缩明细段（改名或换写法需同步本测试）")
	}
	var refs []string
	for _, m := range regexp.MustCompile(`cRep\.([A-Za-z]+)`).FindAllStringSubmatch(sec, -1) {
		refs = append(refs, m[1])
	}
	if len(refs) < 8 {
		t.Fatalf("压缩明细段只读到 %d 个 report 字段，明显缺失（水位/结论/生效值都应可见）", len(refs))
	}
	tags := goStructJSONTags(t, readGo(t, "../agent/services/compact.go"), "CompactReport")
	tagSet := map[string]bool{}
	for _, g := range tags {
		tagSet[g] = true
	}
	for _, r := range refs {
		if !tagSet[r] {
			t.Fatalf("app.js 读了 report.%s，但 CompactReport 没有该 json 标签（面板会显示 undefined）", r)
		}
	}
	// 报告外层三个键由节点自己 marshal，同样必须对得上。
	node := readGo(t, "../loop/nodes/compact.go")
	for _, k := range []string{"report", "ignoredKeys", "overrides"} {
		if regexp.MustCompile(`"`+k+`":`).FindString(node) == "" {
			t.Fatalf("compact.go 不再往 ResponseJSON 写 %q，但 app.js 仍在读它", k)
		}
		if !strings.Contains(app, "cState."+k) {
			t.Fatalf("app.js 不再读 cState.%s，后端字段已无人认领", k)
		}
	}
}

// jsStripLineComments 去掉整行 // 注释：注释里出现 `<div>` / `</div>` 是给人看的说明，
// 不参与拼 HTML，若不先剥掉就会把「数标签配平」这类断言带偏（本仓库就曾在注释里写 `</div>`）。
func jsStripLineComments(src string) string {
	re := regexp.MustCompile(`(?m)^[ \t]*//.*$`)
	return re.ReplaceAllString(src, "")
}

// TestStaticAlTabsClosesItsOwnContainer 节点弹窗的 Tab 容器必须自己关干净。
//
// 为什么单独立一条（而非靠 e2e 兜）：alTabsHTML 拼出的串会被直接塞进 .modal-body，
// 后面紧跟的 .modal-foot 与它**同级**。少关一个 </div> 时 HTML 不报任何错，浏览器只是把
// foot 认作 .modal-body 的子孙 —— 弹窗从此少一行 flex，「保存」按钮在内容高的 Tab 上
// （压缩节点的 10 个参数框、e2e 的工具清单、规则多的分支）被 overflow:hidden 整条裁掉。
// 这类失效没有编译期信号、也没有 API 信号，只有像素，所以在这里断言字符串层面的配平。
func TestStaticAlTabsClosesItsOwnContainer(t *testing.T) {
	src := jsStripLineComments(readStatic(t, "agentloop.js"))
	body := regexp.MustCompile(`(?s)function\s+alTabsHTML\s*\(tabs\)\s*\{(.*?)\n  \}`).FindStringSubmatch(src)
	if body == nil {
		t.Fatal("未定位到 agentloop.js 的 alTabsHTML(tabs)（改名或换签名需同步本测试）")
	}
	fn := body[1]

	open, close := strings.Count(fn, "<div"), strings.Count(fn, "</div>")
	if open != close {
		t.Fatalf("alTabsHTML 的 div 标签不配平：<div>=%d </div>=%d —— 少关的那个会让弹窗 .modal-foot 掉进 .modal-body，按钮被裁", open, close)
	}
	if open < 3 {
		t.Fatalf("alTabsHTML 只数到 %d 个 <div>，结构已变（至少要有 al-tabs / al-tab-bar / al-tab-panels），本测试需一并更新", open)
	}

	// 最外层那一个 </div> 必须真的挂在 return 那一行：只在整体配平不够，
	// 少掉的正是收尾这次调用的那一个（历史故障点就在这行）。
	// 口径从源码推：每个 `var x = '<div ...>';` 声明都留下一个未关的开标签，必须由 return 补关，
	// 再加上 return 自己开的那一个。
	decls := regexp.MustCompile(`(?m)^\s*var\s+\w+\s*=\s*'<div[^>]*>';`).FindAllString(fn, -1)
	ret := regexp.MustCompile(`(?m)^\s*return\s.*$`).FindString(fn)
	if ret == "" {
		t.Fatal("alTabsHTML 未找到 return 语句")
	}
	wantCloses := len(decls) + strings.Count(ret, "<div")
	if got := strings.Count(ret, "</div>"); got != wantCloses {
		t.Fatalf("alTabsHTML 的 return 未关掉最外层容器：需要 %d 个 </div>（%d 个来自未关的 var 声明 + return 自开的 %d 个），实际 %d 个：%s",
			wantCloses, len(decls), strings.Count(ret, "<div"), got, strings.TrimSpace(ret))
	}
}

// jsFuncBody 取前端函数体：从 `header` 起，到下一个同级（4 空格缩进）`function ` 声明前为止。
// 这些画布函数都定义在弹窗工厂内部的同一层缩进上，所以「下一个同级 function」就是它的右边界。
// 定位不到 header 直接 t.Fatal —— 改名必须让本围栏红，不能静默放行。
func jsFuncBody(t *testing.T, src, header string) string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("未定位到前端函数 %q（改名或换签名需同步本测试）", header)
	}
	rest := src[i+len(header):]
	if j := strings.Index(rest, "\n    function "); j >= 0 {
		return src[i : i+len(header)+j]
	}
	return rest
}

// TestStaticEdgeOverlapDetectionWired 压线判定的承重点必须还在。四条各打一枪（变异验证见注释）：
//  1. renderEdges 每次重画连线都调用 markEdgeOverlaps(geo)，但**拖拽期间跳过**（`if (!cv.drag)`）——
//     它按节点数逐个 querySelector，放进 mousemove 就是「节点数 × 拖动步数」次查找（J⑤）。
//     把守卫删掉 ⇒ 回到逐帧全量检测；把调用整条删掉 ⇒ 描边永不更新。两种都要红。
//  2. 松手时必须用最后一次几何补算一遍（markEdgeOverlaps(_cvGeo)），且排在刷侧栏之前 ——
//     顺序反了侧栏显示的是旧结论。这条同时堵死「为了不逐帧跑而把检测整个删掉」：
//     e2e 侧配套断言「松手后节点查找数 ∈ [节点数, 2×节点数+4]」，删掉就是 0 次、必红。
//  3. markEdgeOverlaps 内部保留「边的自身端点跳过」—— 拿掉它，每条边的两端都会为自己参与的
//     那条线告警（连线本来就接在它的端口上），告警立刻沦为噪声。
//  4. 拖动过程中卡片元素只查一次（按下时缓存进 base、onMove 用 b.el）—— 回到每帧查一遍
//     就等于把 1 省下的开销吃回去一半，所以也要钉住。
//
// 1/3/4 与原有的两处由 e2e 套件 canvas_edge_overlap 的变异体验证过：注掉 1 → 8 项红；废掉 2 → 4 项红。
// 工作量侧的红绿由 e2e/run_ui_budget.sh（G 场景）钉。
func TestStaticEdgeOverlapDetectionWired(t *testing.T) {
	src := jsStripLineComments(readStatic(t, "agentloop.js"))

	edges := jsFuncBody(t, src, "function renderEdges() {")
	if !strings.Contains(edges, "markEdgeOverlaps(geo)") {
		t.Fatal("renderEdges 不再调用 markEdgeOverlaps(geo)：压线描边不会随画布重画更新")
	}
	if regexp.MustCompile(`if\s*\(\s*!cv\.drag\s*\)\s*markEdgeOverlaps\(geo\)`).FindString(edges) == "" {
		t.Fatal("renderEdges 的压线检测不再按拖拽状态跳过：每次 mousemove 都会逐节点查 DOM（J⑤ 的卡顿回来了）")
	}
	if !strings.Contains(edges, "_cvGeo = geo") {
		t.Fatal("renderEdges 不再缓存几何：松手后无从补算压线（_cvGeo 这条链断了）")
	}

	up := jsFuncBody(t, src, "function onUp() {")
	calc := strings.Index(up, "markEdgeOverlaps(_cvGeo)")
	side := strings.Index(up, "updateSide()")
	if calc < 0 {
		t.Fatal("onUp 不再补做压线检测：拖拽期间被跳过的判定再也没人补，描边会停在拖动前的结论")
	}
	if side >= 0 && calc > side {
		t.Fatalf("onUp 里 markEdgeOverlaps(_cvGeo) 排在 updateSide() 之后（%d>%d）：侧栏会显示拖动前的旧结论", calc, side)
	}

	drag := jsFuncBody(t, src, "function startNodeDrag(nid, e) {")
	if !strings.Contains(drag, "el: world.querySelector(") {
		t.Fatal("startNodeDrag 不再缓存被拖卡片元素：onMove 会退化成每帧一次 querySelector")
	}
	move := jsFuncBody(t, src, "function onMove(e) {")
	if strings.Contains(move, "querySelector('.rf-cnode[data-nid=") {
		t.Fatal("onMove 里出现了逐帧的卡片 querySelector：拖 30 步就查 30 次，J⑤ 白修了")
	}
	if !strings.Contains(move, "b.el") {
		t.Fatal("onMove 不再使用按下时缓存的卡片引用 b.el")
	}

	hit := jsFuncBody(t, src, "function markEdgeOverlaps(geo) {")
	if regexp.MustCompile(`if\s*\(\s*g\.from === n\.id \|\| g\.to === n\.id\s*\)\s*continue`).FindString(hit) == "" {
		t.Fatal(`markEdgeOverlaps 丢掉了「边自己的两端 continue」：连线本来就接在端点卡片上，端点会被成片误报`)
	}
	// 采样必须与绘制共用同一套控制点，否则「判压线」和「画出来的线」是两条曲线。
	if !strings.Contains(hit, "RF_CV_ONEDGE_INSET") {
		t.Fatal("markEdgeOverlaps 不再使用 RF_CV_ONEDGE_INSET：擦边角即告警的过敏判定回来了")
	}
	if !strings.Contains(edges, "edgeSamples(") {
		t.Fatal("renderEdges 不再用 edgeSamples 采样：压线判定与绘制的线形会漂移")
	}
}

// goPutKeysAt 取某个 Go 函数体里所有顶层 `o.Put("key"` 的键名（定位失败即 Fatal）。
// 只认顶层对象 o：内层 `item.Put(...)` 是子对象（artifactCalls 的元素）的键，另行断言。
func goPutKeysAt(t *testing.T, src, header string) []string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("未定位到 Go 函数 %q（改名或换写法需同步本测试）", header)
	}
	rest := src[i:]
	j := strings.Index(rest, "\n}")
	if j < 0 {
		t.Fatalf("%q 之后未找到函数结尾", header)
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^\s*o\.Put\("([^"]+)"`).FindAllStringSubmatch(rest[:j], -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("%q 函数体里没有任何 o.Put(\"key\", …)：落库结构已变，本测试需一并更新", header)
	}
	return out
}

// TestStaticE2EDetailKeysMatchRecord 详情面板的 E2E 小节只能读 e2e 节点真落库的键。
//
// 背景（缺陷③）：e2e 节点此前从不写 RequestJSON / ResponseJSON，而 app.js 早已按
// responseJson.content、responseJson.toolCalls 渲染——两侧「格式都对」却对不上号，
// 面板里「提交给 LLM 的请求 / LLM 返回结果 / 工具执行结果」三节恒空，
// 用户据此判定「E2E 节点没调用工具」。这条围栏把两侧的键名双向钉死：
//   - 后端 Put 出来的键必须有人在界面上读（否则等于白落库）；
//   - 前端读的键必须有人在后端写（否则面板永远空白，且不会有任何报错）。
func TestStaticE2EDetailKeysMatchRecord(t *testing.T) {
	node := readGo(t, "../loop/nodes/e2e.go")
	app := readStatic(t, "app.js")

	written := map[string]bool{}
	for _, hdr := range []string{"func recordE2EResponse(", "func recordE2EGate("} {
		for _, k := range goPutKeysAt(t, node, hdr) {
			written[k] = true
		}
	}
	for _, k := range []string{"artifacts", "artifactCalls", "specWritten", "specPath", "iteration", "maxIterations", "skippedBeforeModel", "skipReason"} {
		if !written[k] {
			t.Fatalf("e2e.go 不再往 ResponseJSON 写 %q：详情面板对应的 E2E 信息会静默消失", k)
		}
	}
	for k := range written {
		if !strings.Contains(app, "e2eResp."+k) {
			t.Fatalf("e2e.go 落了 %q 但 app.js 不读它：数据进了库、用户看不见", k)
		}
	}
	// artifactCalls 的元素是子对象（顶层扫描刻意不含它），两个键同样必须两侧对得上：
	// 后端 item.Put("name"/"paths") ⇔ 前端 t.name / t.paths。
	for _, pair := range [][2]string{{`item.Put("name"`, "t.name"}, {`item.Put("paths"`, "t.paths"}} {
		if !strings.Contains(node, pair[0]) {
			t.Fatalf("e2e.go 不再写子对象键 %s：工具调用条目会显示成 unknown / 无路径", pair[0])
		}
		if !strings.Contains(app, pair[1]) {
			t.Fatalf("app.js 不再读 %s：后端落的工具调用条目在界面上不可见", pair[1])
		}
	}

	sec := regexp.MustCompile(`(?s)if \(nodeType === 'e2e'\) \{.*?\n      \}`).FindString(app)
	if sec == "" {
		t.Fatal("未定位到 app.js 的 e2e 小节（nodeType 判断改名需同步本测试）")
	}
	// ChatResponse.ToJSON 自带的键（非本节点显式 Put）。
	fromModel := map[string]bool{"content": true, "reasoning": true, "toolCalls": true, "finishReason": true, "usage": true}
	refs := 0
	for _, m := range regexp.MustCompile(`e2eResp\.([A-Za-z_][A-Za-z0-9_]*)`).FindAllStringSubmatch(sec, -1) {
		k := m[1]
		refs++
		if written[k] || fromModel[k] {
			continue
		}
		t.Fatalf("app.js 读了 responseJson.%s，但 e2e 节点从不写它：该节会恒空", k)
	}
	if refs < 8 {
		t.Fatalf("app.js 的 e2e 小节只读了 %d 个 responseJson 键，明显缺失（产物清单/工具调用/spec 都应可见）", refs)
	}

	// 「评估请求 / 响应」小节必须**按内容**判空，而不是按「responseJson 非空」判。
	// 三条早退闸门也会写 responseJson（skippedBeforeModel / skipReason / artifacts），
	// 按非空判 ⇒ 闸门路径挂出一个标题声称「问过模型」、正文却全空的小节
	// （e2e_detail_panel 套件的 D5 在真浏览器里就是这样抓到的）。
	// 上面的键名双向比对抓不到这种失效（content 本就在模型回包白名单里），故直接钉守卫式。
	if !strings.Contains(sec, "if (e2eReqMsgs.length || e2eResp.content) {") {
		t.Fatal("app.js 的「模型请求 / 响应」小节不再按「请求消息数 || 模型 content」判空：会挂出声称问过模型、内容全空的空小节")
	}
	if !strings.Contains(sec, "var e2eReqMsgs = (e2eReq.messages && e2eReq.messages.length) ? e2eReq.messages : [];") {
		t.Fatal("app.js 里 e2eReqMsgs 的取值式变了：它与守卫式同承重，改一处必须同步改本断言")
	}
	// 小节标题不得再声称「独立 eval 会话」：2026-09-22 拆掉节点内循环后，ask 阶段走的是**主会话**，
	// 工具调用交画布 [执行工具] 节点执行。judge/validate 节点仍用 eval 会话，所以只禁 e2e 这一段。
	// 这类失效键名比对抓不到——标题是纯文案，却直接决定用户怎么看「E2E 到底测了什么」。
	if strings.Contains(sec, "eval 会话") {
		t.Fatal("app.js 的 e2e 小节标题又声称「独立 eval 会话」：e2e 节点现在走主会话单次调用，工具由画布执行")
	}

	// 落库链路本身：Execute 里必须真的调用两个记录函数，且请求侧靠 lastRequestExposer 探测。
	for _, call := range []string{"recordE2EResponse(ctx", "recordE2ERequest(ctx", "recordE2EGate(ctx"} {
		if !strings.Contains(node, call) {
			t.Fatalf("e2e.go 不再调用 %s：落库链路断开，面板回到恒空状态", call)
		}
	}
	if !strings.Contains(node, "lastRequestExposer") {
		t.Fatal("recordE2ERequest 不再通过 lastRequestExposer 取请求：RequestJSON 会退化成空")
	}
}
