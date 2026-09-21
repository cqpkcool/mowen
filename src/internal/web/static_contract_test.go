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
)

// readStatic 读嵌入的前端文件（测试工作目录 = 本包目录）。
func readStatic(t *testing.T, name string) string {
	t.Helper()
	b, err := staticFS.ReadFile("static/" + name)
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

// matchRuleCaseTypes 抽出 engine.go 里 matchRule 外层 switch 的规则类型集合（权威定义）。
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
	want := matchRuleCaseTypes(t, readGo(t, "../loop/services/engine.go"))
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
