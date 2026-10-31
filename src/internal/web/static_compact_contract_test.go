package web

// 上下文压缩入口 / 判定文案的前后端契约围栏（自 static_contract_test.go 按职责拆出，
// 2026-09-25：原文件随压缩通用化的围栏涨到 1,243 行，撞破体量上限）。
// 共享原语（readStatic / readGo / readGoPkg / eqSet / jsArrayStrings / jsObjectKeys /
// jsObjectRegion / goConstValues / goStructJSONTags / contractSnippet …）仍留在
// static_contract_test.go 里，同包内直接调用。

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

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
// 上下文压缩入口（模型节点「配置」Tab 的压缩段）：
// 面板 ↔ 后端白名单 ↔ worker 面板词汇/量程/默认值 三方对齐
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
	// fields 全表 2026-10-27 搬到同包 aimgmt_fields.go（单文件千行的体量围栏），两处都得读。
	src := readGo(t, "../config/aimgmt.go") + readGo(t, "../config/aimgmt_fields.go")
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		out[m[2]] = aimgmtRow{prop: m[1], min: m[3], label: m[6]}
	}
	if len(out) < 10 {
		t.Fatalf("只从 aimgmt.go / aimgmt_fields.go 抽到 %d 行面板字段（写法变更需同步本测试）", len(out))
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

// TestStaticCompactPanelMatchesNodeWhitelist 模型节点压缩面板上的每一项参数都必须真的接到后端，
// 并且用词/量程/默认值与 worker 面板同源。
//
// 三个方向各对应一类真实故障，且都不会报错：
//   - 面板多出后端不认的键 → 合并覆盖时无人认领，用户填了不生效（假旋钮）；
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
	want := goSliceStrings(t, readGo(t, "../loop/nodes/compress_config.go"), "compactOverrideKeys")
	eqSet(t, "压缩面板 AL_COMPACT_FIELDS ↔ nodes/compress_config.go compactOverrideKeys", got, want)
	// 模式键也钉一次：它刻意不叫 mode（model 的 workConfig 是共享的包，顶层另有 work_mode）。
	if !reHas(readGo(t, "../loop/nodes/compress_config.go"), `compressModeKey\s*=\s*"compressMode"`) {
		t.Fatal("后端 compressModeKey 已改名，前端下拉与读回都要跟着改")
	}
	if !strings.Contains(al, "'alCfgCompressMode', '压缩方式(compressMode)'") {
		t.Fatal("压缩方式下拉的字段名/标签与后端 compressModeKey 不再同源")
	}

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
// 漏一个的表现都是裸英文串进用户界面：下拉里选不到节点卡片标题上写着的模式、
// 节点执行明细里出现「未压缩（below_min_reduction）」。
func TestStaticCompactVocabularyMatchesGo(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	app := readStatic(t, "app.js")
	svc := readGo(t, "../compaction/params.go")
	modes := goConstValues(t, svc, "Mode")
	blocked := goConstValues(t, svc, "Blocked")

	eqSet(t, "压缩模式下拉 ↔ agent CompactMode*",
		func() []string {
			var v []string
			for _, o := range jsFieldObjects(t, al, "AL_COMPACT_MODE_OPTIONS") {
				v = append(v, o["value"])
			}
			return v
		}(), modes)

	// 节点执行明细里三张中文表的键必须各自覆盖全量（缺一个就是界面上的裸英文）。旧名 cModeText/cBlockedText
	// 随 2026-09-24「压缩读数进节点执行明细」改判搬进 10-timeline-node-tree.js 并统一加 AL_ 前缀（dock 面板
	// 删除后它们是那三格的唯一中文表宿主），reason 表随 compaction.Reason* 一并钉上。
	for name, want := range map[string][]string{
		"AL_COMPACT_MODE_TEXT":    modes,
		"AL_COMPACT_BLOCKED_TEXT": blocked,
		"AL_COMPACT_REASON_TEXT":  goConstValues(t, svc, "Reason"),
	} {
		reg := regexp.MustCompile(`(?s)var\s+` + name + `\s*=\s*\{(.*?)\n  \}`).FindString(app)
		if reg == "" {
			t.Fatalf("app.js 未找到中文表 %s（改名/换缩进需同步本测试）", name)
		}
		var keys []string
		for _, m := range regexp.MustCompile(`(?m)^\s+([a-z][A-Za-z_]*)\s*:`).FindAllStringSubmatch(reg, -1) {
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
		// 类型键允许连字符（word-template 那一类）：漏了杠就是「分支真写了，名单里查不到这一项」，
		// 而 eqSet 会把它报成两边各少/多一项，指错方向。
		for _, m := range regexp.MustCompile(`t === '([a-z0-9-]+)'`).FindAllStringSubmatch(body, -1) {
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

// TestStaticCompactDetailKeysMatchReport 节点执行明细里的「上下文压缩」段只能读后端真有的字段。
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
	tags := goStructJSONTags(t, readGo(t, "../compaction/params.go"), "Report")
	tagSet := map[string]bool{}
	for _, g := range tags {
		tagSet[g] = true
	}
	for _, r := range refs {
		if !tagSet[r] {
			t.Fatalf("app.js 读了 report.%s，但 CompactReport 没有该 json 标签（面板会显示 undefined）", r)
		}
	}
	// 那一行走的是 InputReport：它回答的是「独立节点当年压的那份产出被压了没有」。
	// 读错一个键就是历史轨迹里那一行永远显示 undefined，而 v10 之后的新数据不会再经过这段渲染，
	// 没有新数据能替我们发现它。
	inpRefs := regexp.MustCompile(`cInp\.([A-Za-z]+)`).FindAllStringSubmatch(sec, -1)
	if len(inpRefs) < 5 {
		t.Fatalf("压缩明细段只读到 %d 个 input 字段，「上游那份产出」的读数已经不再展示", len(inpRefs))
	}
	inpTags := map[string]bool{}
	for _, g := range goStructJSONTags(t, readGo(t, "../compaction/text.go"), "InputReport") {
		inpTags[g] = true
	}
	for _, m := range inpRefs {
		if !inpTags[m[1]] {
			t.Fatalf("app.js 读了 input.%s，但 InputReport 没有该 json 标签（面板会显示 undefined）", m[1])
		}
	}
	// 报告外层那四个键是「独立压缩节点」当年 marshal 进 ResponseJSON 的形状，节点已随 v10 撤除，
	// 后端不再有生产者。因此这一格只能钉单向：前端必须继续读，读不到就是历史轨迹缺一行，
	// 而新数据永远不会暴露它（模型节点的报告走 context_compactions 与用量面板，是另一条路）。
	for _, k := range []string{"report", "input", "ignoredKeys", "overrides"} {
		if !strings.Contains(app, "cState."+k) {
			t.Fatalf("app.js 不再读 cState.%s：v10 之前落库的压缩轨迹会静默缺这一格，没有新数据能发现", k)
		}
	}
}

// TestStaticCompactTraceRendersCompressedData 独立压缩节点时代（v10 之前）的轨迹必须仍看得见压出了什么。
//
// 这一整段渲染的只有历史：当年那个节点在压过自己那份数据时，把 NodeRun.Output 整个换成了压缩后的
// 文本，所以前端必须在 input.acted 成立时把 nr.output 原文贴出来——只贴水位那一行，用户看到的就是
// 「压了，但压出了什么」的空洞。v10 之后新数据不再经过这里（压缩入口长在模型节点上，压的是本轮那份
// 上游投递，读数落在 context_compactions 与用量面板），因此这一格同样是**单向钉**：前端必须继续读，
// 读不到就是历史轨迹缺内容，而新数据永远不会暴露它。
// 于是这里钉三件事：① 读过 input.acted，② 压过时把 nr.output 原文贴出来，
// ③ 标题不得再承诺「不改流向下游的那份文本」——那句话对当年的行为就是错的，
// 它会让翻历史的人以为那一轮下游拿到的还是原文。
func TestStaticCompactTraceRendersCompressedData(t *testing.T) {
	app := readStatic(t, "app.js")
	sec := regexp.MustCompile(`(?s)var cRep = cState\.report.*?\n      \}`).FindString(app)
	if sec == "" {
		t.Fatal("未定位到 app.js 的压缩明细段（改名或换写法需同步本测试）")
	}
	if !strings.Contains(sec, "cInp.acted") {
		t.Fatalf("压缩明细段不再判断 input.acted，历史那份产出的结论消失了")
	}
	if !regexp.MustCompile(`cInp\.acted && nr\.output`).MatchString(sec) {
		t.Fatalf("历史轨迹压过时未展示压缩后的那份文本（nr.output）：只剩水位，用户看不到压出了什么")
	}
	if strings.Contains(sec, "不改流向下游") {
		t.Fatalf("压缩明细段仍在承诺「不改流向下游的那份文本」，与当年 in.Acted 时改写 NodeRun.Output 的行为相反")
	}
}

// goStripLineComments 只剥整行 // 注释：文档注释里抄着接线示例（`tr := newNodeCompactionTrace(ctx)`），
// 按源码推名单时它不能算一处调用点。
func goStripLineComments(src string) string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// goCompactTraceTypes 从后端执行器源码推出两份名单：接了压缩读数的节点类型、其中有「压历史」通道的类型。
//
// 口径：① 某 <X>Executor 所在文件里有非注释的 newNodeCompactionTrace(ctx)；② 复用别人执行器的类型
// 随宿主一起算（validate 内嵌 JudgeExecutor，走的是同一手 runEval）；③ 历史通道看谁调了 takeHistory。
// 为什么在这手抄而不是在这里再写一份字面表：抄的那份在后端加第八类时会静默放行，而漏接线正是这次
// 通用化要消灭的形态——某类节点压了，看板上却没有它那一格。
func goCompactTraceTypes(t *testing.T) (wired, history []string) {
	t.Helper()
	const dir = "../loop/nodes"
	vals := map[string]string{}
	for _, m := range regexp.MustCompile(`LoopNode(\w+)\s*=\s*"([^"]+)"`).FindAllStringSubmatch(readGoPkg(t, "../loop/dao"), -1) {
		vals["LoopNode"+m[1]] = m[2]
	}
	src := map[string]string{}  // 执行器 → 所在文件（剥注释）
	host := map[string]string{} // 执行器 → 它内嵌复用的那个执行器
	typ := map[string]string{}  // 执行器 → 节点类型字面值
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", dir, err)
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		body := goStripLineComments(readGo(t, dir+"/"+name))
		for _, m := range regexp.MustCompile(`type (\w+Executor) struct`).FindAllStringSubmatch(body, -1) {
			src[m[1]] = body
		}
		for _, m := range regexp.MustCompile(`type (\w+Executor) struct \{\s*(\w+Executor)\s*\}`).FindAllStringSubmatch(body, -1) {
			host[m[1]] = m[2]
		}
		for _, m := range regexp.MustCompile(`func \(\w+ \*(\w+Executor)\) Type\(\) string \{ return loopdao\.(\w+) \}`).FindAllStringSubmatch(body, -1) {
			typ[m[1]] = vals[m[2]]
		}
	}
	reaches := func(exec, call string) bool {
		for i := 0; exec != "" && i < 8; i++ {
			if strings.Contains(src[exec], call) {
				return true
			}
			exec = host[exec]
		}
		return false
	}
	var names []string
	for k := range src {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, exec := range names {
		if !reaches(exec, "newNodeCompactionTrace(ctx)") {
			continue
		}
		if typ[exec] == "" {
			t.Fatalf("%s 接了压缩读数，但没能从它的 Type() 里解析出节点类型（执行器命名或 Type() 写法变了？本测试需同步）", exec)
		}
		wired = append(wired, typ[exec])
		if reaches(exec, ".takeHistory(ctx") {
			history = append(history, typ[exec])
		}
	}
	if len(wired) == 0 {
		t.Fatal("后端一个接了压缩读数的执行器都没扫到（扫描口径失效，别把这条删掉放行）")
	}
	return wired, history
}

// checkJSKeysRead 把前端按 `某个宿主.<key>` 读出的键与后端结构体的 json 标签对答案：
// 读了后端没有的 = 界面上一个 undefined；后端有而前端不再读 = 那一格静默消失（两个方向各有各的话）。
// hosts 传多个是因为同一份报告会被几个局部变量分别读（小节里叫 cTrace，文案函数里叫 ct）。
func checkJSKeysRead(t *testing.T, what string, hosts []string, body, goFile, typeName string, mustRead []string) {
	t.Helper()
	alt := make([]string, len(hosts))
	for i, h := range hosts {
		alt[i] = regexp.QuoteMeta(h)
	}
	seen := map[string]bool{}
	// 前面必须是非标识符字符：少了这道边界，"Object.keys(...)" 会被当成读了 ct.keys。
	for _, m := range regexp.MustCompile(`(?:^|[^\w$.])(?:` + strings.Join(alt, "|") + `)([A-Za-z]+)`).FindAllStringSubmatch(body, -1) {
		seen[m[1]] = true
	}
	if len(seen) == 0 {
		t.Fatalf("%s 一处也没读 %v 的字段：这一格整段没了", what, hosts)
	}
	tags := map[string]bool{}
	for _, g := range goStructJSONTags(t, readGo(t, goFile), typeName) {
		tags[g] = true
	}
	missing := map[string]bool{}
	for k := range seen {
		if !tags[k] {
			missing[k] = true
		}
	}
	if len(missing) > 0 {
		t.Fatalf("%s 读了 %s 没有的 json 标签：%v（界面上就是 undefined）", what, typeName, sortedKeys(missing))
	}
	unread := map[string]bool{}
	for _, k := range mustRead {
		if !seen[k] {
			unread[k] = true
		}
	}
	if len(unread) > 0 {
		t.Fatalf("%s 不再读 %v：%s 仍在产出，那一格却已从看板上消失", what, sortedKeys(unread), typeName)
	}
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestStaticNodeCompactTraceKeysMatchBackend 节点执行明细新增的「上下文占用」小节只能读后端真有的字段。
//
// 这一格与老数据那段（TestStaticCompactDetailKeysMatchReport）是两条完全独立的通道：老段读的是
// v10 前 compact 节点 marshal 的形状（后端已无生产者，只能单向钉），新段读的是
// node_run.response_json.compaction —— 由 nodes/compress_config.go 的 nodeCompactionTrace 现场产出。
// 键名对不上不会有任何报错，只有界面上的一排 undefined。
func TestStaticNodeCompactTraceKeysMatchBackend(t *testing.T) {
	app := readStatic(t, "app.js")

	sec := regexp.MustCompile(`(?s)if \(AL_COMPACT_ENTRY_TYPES\.indexOf\(nodeType\) >= 0\) \{(.*?)\n      \}`).FindString(app)
	if sec == "" {
		t.Fatal("未定位到节点执行明细的「上下文占用」小节（换判据或改缩进需同步本测试）")
	}
	// 四格一处都不能少：这次通用化交付的就是这四行真读数。
	for _, kv := range []string{
		"makeKV('压缩模式', compactModeText(cTrace.mode))",
		"makeKV('本轮压历史', compactHistoryText(nodeType, cTrace))",
		"makeKV('本轮压流程数据', compactInputText(cTrace))",
		"makeKV('本次生效参数', compactEffectiveText(cTrace))",
	} {
		if !strings.Contains(sec, kv) {
			t.Fatalf("「上下文占用」小节不再产出 %s：%s", kv, contractSnippet(sec, 0))
		}
	}
	// 「没有读数」与「这一轮没压」必须分两格说：存量轨迹（压缩入口并入调 LLM 节点之前）走的是前者。
	if !strings.Contains(sec, "if (!cTrace)") {
		t.Fatal("「上下文占用」小节不再区分「压根没有读数」：v10 之前的节点轨迹会被读成「这轮没压」")
	}

	hist := jsFn(t, app, "function compactHistoryText(nodeType, ct) {")
	flow := jsFn(t, app, "function compactInputText(ct) {")
	eff := jsFn(t, app, "function compactEffectiveText(ct) {")
	cfgGo := "../loop/nodes/compress_config.go"

	checkJSKeysRead(t, "压缩读数（小节 + 三格文案函数）", []string{"cTrace.", "ct."}, sec+hist+flow+eff, cfgGo, "nodeCompactionTrace",
		[]string{"mode", "history", "input", "effective"})
	checkJSKeysRead(t, "本轮压历史", []string{"hr."}, hist, "../compaction/params.go", "Report",
		[]string{"acted", "reason", "blocked", "wouldAct", "mode", "estBefore", "estAfter", "budget", "threshold", "messagesBefore", "messagesAfter", "summaryCallCount"})
	checkJSKeysRead(t, "本轮压流程数据", []string{"ir."}, flow, "../compaction/text.go", "InputReport",
		[]string{"acted", "reason", "blocked", "wouldAct", "estBefore", "estAfter", "threshold", "charsBefore", "charsAfter"})

	// 三态文案的分叉：detect 只报水位、off 压根不接线，两条都不能被并成「未压」。
	if !strings.Contains(hist, "hr.mode === 'detect' && hr.wouldAct") {
		t.Fatal("「本轮压历史」不再区分 detect（判据成立但不动手）：水位与结论混成一句")
	}
	if !strings.Contains(flow, "ct.mode === 'off'") {
		t.Fatal("「本轮压流程数据」不再区分 off 档：off 是「这里没人压」，写成「未压」就是在撒谎")
	}
	// 生效参数回显的是零值套（会话桩不实现 Configurer）时必须说话，否则界面上是一行空的 `k=`。
	if !strings.Contains(eff, "keys.every") {
		t.Fatal("「本次生效参数」不再判全零值：桩会话会把一串 0 原样贴给用户")
	}
}

// TestStaticCompactNodeTypeListsAgree 四份压缩节点名单 + 后端接线必须是同一套口径。
//
// 画布图标能不能点、点开配置页有没有压缩段（agentloop 的 AL_COMPACT_TYPES）、节点执行明细出不出这一节
// （app 的 AL_COMPACT_ENTRY_TYPES）、那一格写「不适用」还是「未触发」（两份 AL_COMPACT_HISTORY_TYPES）
// ——历史上这是四处各抄一遍的字面表。漏一类的表现全都不报错：图标看着能点、点开是空的；
// 节点压了却在看板上没有那一格；或者给压根没有历史通道的那五类写成「这轮没压」，
// 让人去拧一个不该有的旋钮。
func TestStaticCompactNodeTypeListsAgree(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	app := readStatic(t, "app.js")
	canvas := jsArrayStrings(t, al, "AL_COMPACT_TYPES")
	detail := jsArrayStrings(t, app, "AL_COMPACT_ENTRY_TYPES")
	goWired, goHistory := goCompactTraceTypes(t)

	eqSet(t, "画布压缩入口名单 ↔ 节点执行明细压缩小节名单", canvas, detail)
	eqSet(t, "压缩入口名单 ↔ 后端接了 newNodeCompactionTrace 的执行器", canvas, goWired)

	hCanvas := jsArrayStrings(t, al, "AL_COMPACT_HISTORY_TYPES")
	hDetail := jsArrayStrings(t, app, "AL_COMPACT_HISTORY_TYPES")
	eqSet(t, "两份「有历史通道」名单（画布文案 / 节点执行明细文案）", hCanvas, hDetail)
	eqSet(t, "有历史通道的类型 ↔ 后端调 takeHistory 的执行器", hCanvas, goHistory)

	subset := func(what string, sub, sup []string) {
		t.Helper()
		in := map[string]bool{}
		for _, s := range sup {
			in[s] = true
		}
		var out []string
		for _, s := range sub {
			if !in[s] {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			t.Fatalf("%s：%v 不在前者里——图标能点开却没有压缩段，或压缩段没有可点开的入口", what, out)
		}
	}
	subset("有历史通道 ⊆ 压缩入口", hCanvas, canvas)
	// repl 有配置页（内核与超时）却没有压缩段：名单必须挂在配置 Tab 名单之下。
	subset("压缩入口 ⊆ 配置 Tab", canvas, jsArrayStrings(t, al, "AL_CONFIG_TAB_TYPES"))

	// 三份消费点一处都不能少：图标能不能点（画布渲染）、点开有没有压缩段（配置页拼接）、
	// 保存时读不读回 workConfig。少第二处 = 图标点开是空的；少第三处 = 「面板填得明明白白，
	// 保存下来什么也没有」——与 AL_CONFIG_TAB_TYPES 那条同形，只是这回管的是压缩段。
	if n := strings.Count(al, "AL_COMPACT_TYPES.indexOf("); n != 3 {
		t.Fatalf("压缩入口名单的消费点应为 3 处（图标指针 / 配置段拼接 / 保存读回），实际 %d 处 —— 少的那一处就是假入口或假旋钮", n)
	}
	for _, wire := range []string{
		`var compact = AL_COMPACT_TYPES.indexOf(t) >= 0 ? alCompactSectionHTML(cfg, t) : '';`,
		`if (AL_COMPACT_TYPES.indexOf(t) >= 0) alReadCompactConfig(m, o);`,
	} {
		if !strings.Contains(al, wire) {
			t.Fatalf("agentloop.js 的压缩段接线换了写法：%s（名单判据必须整段查，按类型各抄一条分支就是新增一类要抄一遍）", wire)
		}
	}
}

// TestStaticNoRetiredCompactKnobs 退出压缩判据的参数与原因，不得在画布前端残留。
//
// 与 config/aimgmt_drift_test.go 的 2b 同一裁定、同一失效形态，只是这里管的是画布节点面板：
// 四个参数（压缩间隔 / 周期新增门槛 / 最小可压下限 / 收缩护栏比例）与三个「为什么没压」的原因
// （cooldown / below_min_*）在代码里已经无人读取，界面上留着就是「填了没反应」的假旋钮。
// 连注释与帮助文案一起禁，是因为这些文案本身在向用户承诺不存在的行为。
//
// 刻意不含 "cooldown" 裸词：app.js 的 SSE busy/idle 冷却窗（DONE_COOLDOWN_MS）与压缩无关。
func TestStaticNoRetiredCompactKnobs(t *testing.T) {
	retired := []string{
		"contextCompactEvery", "contextCompactMinNewTokens",
		"contextCompactMinCompactableTokens", "contextCompactMaxReductionRatio",
		"below_min_compactable", "below_min_reduction",
		"到点才压", "到间隔", "收缩护栏", "最小可压", "新增门槛", "冷却与判据",
		"压缩间隔", "口径与护栏",
		// 关于 lastOutput 的两条旧承诺：那是独立压缩节点时代写下的文案。现在的入口既不读也不写
		// lastOutput（它压的是本轮那份要交给模型的上游投递），留着任何一条都在承诺不存在的行为。
		"不读 lastOutput", "不改 lastOutput",
	}
	for _, asset := range []string{"agentloop.js", "app.js"} {
		src := readStatic(t, asset)
		for _, w := range retired {
			if i := strings.Index(src, w); i >= 0 {
				t.Fatalf("%s 残留已退出判据的压缩口径 %q：%s", asset, w, contractSnippet(src, i))
			}
		}
	}
}

// contractSnippet 截出命中处附近的一小段原文，失败信息要能直接指到那一行。
func contractSnippet(src string, i int) string {
	from := i - 60
	if from < 0 {
		from = 0
	}
	to := i + 80
	if to > len(src) {
		to = len(src)
	}
	return strings.ReplaceAll(strings.TrimSpace(src[from:to]), "\n", " / ")
}

// jsStripLineComments 去掉整行 // 注释：注释里出现 `<div>` / `</div>` 是给人看的说明，
// 不参与拼 HTML，若不先剥掉就会把「数标签配平」这类断言带偏（本仓库就曾在注释里写 `</div>`）。
func jsStripLineComments(src string) string {
	re := regexp.MustCompile(`(?m)^[ \t]*//.*$`)
	return re.ReplaceAllString(src, "")
}
