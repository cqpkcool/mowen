package web

// 回合2「描述 ↔ 实际」契约围栏。
//
// 为什么需要这一整批：画布上每张卡片的说明、每个 Tab 的提示、节点帮助里的「代码位置」，
// 都是手写的中文与手抄的符号名。它们和代码之间没有任何编译期联系——改执行器的人不会想到
// 回来改一段面板文案，于是文案慢慢变成「读起来很合理但已经不成立」的承诺。本轮实测到的每一条
// （start 自称注入任务、repl 自称认得 ts、e2e 白名单自称含 browser_*、intent 自称会剥 [system]、
// 分支提示把选边次序说成规则列表次序、help 里的文件路径指向早已拆掉的文件）全是这一类。
//
// 因此这里定的不是「某句文案里有没有某个词」，而是**文案与代码互为出处**：
//   - 文案点名的规则类型 / 语言别名 / 工具白名单 / 阈值数字，一律从 Go 源码读出权威集合再比对；
//   - 文案写下的 `src/…go → 符号`，逐个解析、逐个查文件与符号是否真的在那儿（抓路径漂移那一类）；
//   - 已撤销的承诺（[system] 剥离、browser_* 工具、「按规则顺序取首条」）用反向围栏钉住，
//     防止下一次改文案时又写回去。
// 纯措辞断言只在「这个词本身就是口径」时保留，并在注释里写明它防的是哪次事故。

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// nodeDescOf 取 NODE_DESCRIPTIONS 里某个节点的一条说明。
// 卡片说明是用户对「这个节点干什么」的唯一一次阅读机会，所以多条围栏都指向它。
func nodeDescOf(t *testing.T, al, typ string) string {
	t.Helper()
	region := regexp.MustCompile(`(?s)var\s+NODE_DESCRIPTIONS\s*=\s*\{(.*?)\n  \};`).FindStringSubmatch(al)
	if region == nil {
		t.Fatal("未定位到 NODE_DESCRIPTIONS")
	}
	m := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(typ) + `:\s*'(.*?)',?$`).FindStringSubmatch(region[1])
	if m == nil {
		t.Fatalf("NODE_DESCRIPTIONS 里没有 %s 条目", typ)
	}
	return m[1]
}

// jsVarString 抽出 `var NAME = '...'` 的字面量值。
func jsVarString(t *testing.T, src, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(name) + `\s*=\s*'(.*?)'`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("前端未找到字符串常量 %s（被改名或删除？本围栏需要一并更新）", name)
	}
	return m[1]
}

// jsArrayStrings2 抽出 JS 数组字面量里的字符串值；复用 static_contract_test.go 的 jsArrayStrings，
// 只补一条「非空」自证——空集合会让下面每一条 `Contains(文案, 项)` 静默为真（扫源码围栏最常见的假绿形状）。
func jsArrayStrings2(t *testing.T, src, name string) []string {
	t.Helper()
	out := jsArrayStrings(t, src, name)
	if len(out) == 0 {
		t.Fatalf("集合 %s 为空，比对会静默通过", name)
	}
	return out
}

// jsTypeBlock 取节点配置构造里 `if (t === 'typ') { ... }` 整块（面板上这一类节点可见的全部格子）。
// 按块而不是按字符窗口取：文案会随字段增减移动，一个固定宽度的窗口迟早会把隔壁类型的格子读进来，
// 那种「读到隔壁的措辞也算命中」的围栏是假绿。
func jsTypeBlock(t *testing.T, src, typ string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)if \(t === '` + regexp.QuoteMeta(typ) + `'\) \{.*?\n    \}`).FindString(src)
	if m == "" {
		t.Fatalf("未定位到 %s 的配置块（构造形状变了要同步本围栏）", typ)
	}
	return m
}

// moduleFile 把文案里 `src/...` 形态的路径折成本测试的相对路径。
// 测试工作目录 = src/internal/web，往上三级才是仓库根，而文案里的路径自带 src/ 前缀。
func moduleFile(rel string) string { return "../../../" + rel }

// pkgSources 拼接一个包目录下的全部非测试源码（符号可能在同包任意文件里，按包查才不会误报）。
func pkgSources(t *testing.T, dir string) string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取包目录 %s 失败：%v", dir, err)
	}
	var names []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(readGo(t, dir+"/"+n))
	}
	return b.String()
}

// TestStaticNodeHelpCodePathsResolve 节点帮助里每一条「代码位置」都必须真的指得到：文件存在、
// 箭头后写下的符号在该文件所属包里出现。
//
// 这条抓得最狠：engine.go 早在拆分超大文件时拆成 engine_run / engine_branch / engine_cancel，
// 而 help 与代码注释里还留着 `services/engine.go`——用户照着找过去，那个文件不存在。
// 逐条手写 pin 挡不住下一次搬家，所以整段 NODE_HELP 的 code 字段全解析一遍。
func TestStaticNodeHelpCodePathsResolve(t *testing.T) {
	entries := jsObjectEntries(t, readStatic(t, "agentloop.js"), "NODE_HELP")
	cache := map[string]string{}
	syms, files := 0, 0
	for typ, body := range entries {
		m := regexp.MustCompile(`(?s)code:\s*'([^']*)'`).FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("节点 %s 的帮助里没有 code 字段（功能/位置/回灌/产出/请求五项齐全才是这一段的形状）", typ)
		}
		// lastDir 跨分句 carried：validate 写「判定复用 judge.go → runEval」时不给目录，
		// 它的落点就是同一句话前半段那条 src/ 路径所在的包。
		var lastDir string
		for _, seg := range strings.Split(m[1], "；") {
			n, isFile := checkCodeSegment(t, typ, seg, &lastDir, cache)
			syms += n
			if isFile {
				files++
			}
		}
	}
	t.Logf("NODE_HELP 切出 %d 类节点，逐条核对到 %d 个符号 / %d 条路径落点", len(entries), syms, files)
	// 自证扫描真的吃到了东西。2026-10-26 实测（-v 打点见上一行）：NODE_HELP 切出 17 类节点，
	// 逐条核对到 109 个符号、51 条路径落点。放开引号键之前只有 13 类 / 52 个符号 / 32 条落点——
	// word-template / model-constraint / template-render / e2e 四枚整段没被扫到。
	// 数量掉下来意味着解析式与文案形状脱节，那会让整条围栏静默通过（最常见的假绿）；
	// 条目下限 15 是第二道闸：万一上面那条「按收尾数对账」被改坏，切分漏掉那四枚时这里也会红。
	// 两道闸各自的牙口都验过（2026-10-26 变异：切分退回旧正则→分母闸红；分母闸再中性化→条目下限红）。
	if len(entries) < 15 || syms < 80 || files < 40 {
		t.Fatalf("解析结果异常：%d 类节点 / %d 个符号 / %d 条路径落点，围栏可能已静默失效", len(entries), syms, files)
	}
}

// jsObjectEntries 把 `var NAME = { ... }` 按「缩进 4 空格的 `k: {`」切成条目。
// 不做花括号计数：分片拼接后的 NODE_HELP 就是这个固定形状，切法跟着形状走，
// 才不会因为某条描述里多一个引号就整段错位（那种错位表现为「后面每个节点都查错了包」）。
//
// 键名必须**两种写法都认**：`start: {` 与 `'word-template': {`。带连字符的类型名只能以引号形态
// 出现（JS 里裸的 `word-template` 会被读成减法），而早先这一行只写 `[a-z]+`，于是
// `word-template` / `model-constraint` / `template-render`（带连字符，得加引号）与 `e2e`（键名带数字）
// 四枚节点整段被静默跳过——本围栏唯一的牙口（help 里的 `src/… → 符号`）对它们从来没生效过，
// 2026-10-25 那轮文案同步就是在这块盲区里做的。实测对账：旧切法 13 类 / 52 个符号 / 32 条落点，
// 放开之后 17 类 / 109 个符号 / 51 条落点。
// 光改切法仍然会漂：下一次出现第三种键名形状（双引号、大写、下划线）照样静默。所以这里另加一条
// **与切法无关的分母**——按条目收尾那一行（`    },` 加上最后一条的 `    }`）数出条目数，
// 切出来的条数对不上就判红：宁可红在「切分与形状脱节」上，也不让它绿着漏掉一整类节点。
func jsObjectEntries(t *testing.T, src, name string) map[string]string {
	t.Helper()
	region := regexp.MustCompile(`(?s)var\s+` + regexp.QuoteMeta(name) + `\s*=\s*\{(.*?)\n  \};`).FindStringSubmatch(src)
	if region == nil {
		t.Fatalf("未定位到前端对象 %s", name)
	}
	locs := regexp.MustCompile(`(?m)^    '?([a-z][a-z0-9-]*)'?: \{`).FindAllStringSubmatchIndex(region[1], -1)
	if len(locs) == 0 {
		t.Fatalf("对象 %s 里没切出任何条目", name)
	}
	closings := len(regexp.MustCompile(`(?m)^    \},$`).FindAllString(region[1], -1)) + 1 // 最后一条收尾不带逗号
	if len(locs) != closings {
		t.Fatalf("对象 %s 按收尾数有 %d 条条目，切分只切出 %d 条——有条目的键名形状这条正则认不得，"+
			"整段围栏对它静默跳过（认引号形态的连字符键是这一行的职责）", name, closings, len(locs))
	}
	out := map[string]string{}
	for i, l := range locs {
		end := len(region[1])
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		out[region[1][l[2]:l[3]]] = region[1][l[1]:end]
	}
	return out
}

// fileTokenRe 吃两种写法：`src/...` 全路径（文件或包目录），以及裸文件名 `judge.go`
// （help 里「判定复用 judge.go → runEval」就是这种，目录由同一条文案里上一条 src 路径给出）。
var fileTokenRe = regexp.MustCompile(`src/[A-Za-z0-9_./-]+|[A-Za-z0-9_-]+\.(?:go|mjs|py)`)

// checkCodeSegment 校验一段「代码位置」分句：路径存在 + 箭头后的符号在**那一个文件**里出现。
//
// 符号按文件而不是按包查，是这条围栏的牙口所在：本回合真实发生的漂移是
// 「services/engine.go → filterBranchEdges / matchRule」——engine.go 这个文件仍然存在（只是不再装这些函数），
// 按包查会一路绿灯，按文件查才会红。写成 `src/internal/loop/e2erun` 这种**目录**形态的落点，
// 才按整包查（那是明确在说「这个包」）。
// lastDir 由调用方跨分句带入带出，只用于给裸文件名（「判定复用 judge.go → runEval」）定目录。
// 返回核对的符号数与「本句是否有路径」，供调用方自证扫描没有静默脱节。
//
// 一枚箭头只归**它左边最近的那枚落点**，承诺的符号取到下一枚落点为止。这一条不是可有可无的宽松：
// help 里一句分句常常连写两三对「路径 → 符号」（model-constraint 的 code 字段原文：
// 「结构级判据 src/internal/template/render/docdata.go → ValidateDocData、形状与骨架
// src/internal/template/render/contract.go → SchemaHelp / BuiltinSections、出厂模板字节
// src/internal/template/render/render.go → BuiltinBytes」）。早先的实现拿
// 「第一个箭头」配「最后一个落点」，于是第一对符号被拿去查最后一个文件——查不到就判死。
// 2026-10-25 放开引号键之前，那四枚键名不合旧切法的节点从没被这条围栏扫到，这个错配因此一直没现形。
func checkCodeSegment(t *testing.T, typ, seg string, lastDir *string, cache map[string]string) (int, bool) {
	t.Helper()
	hits := fileTokenRe.FindAllStringIndex(seg, -1)
	if len(hits) == 0 {
		return 0, false // 纯中文引导词（「底层」「内核」这类），没有可核对的出处
	}
	// scope 是一枚「落点」：文案里指到的那个文件或包目录，以及它在句中的字节区间。
	type scope struct {
		start, end int
		path       string
		dir        bool
	}
	var scopes []scope
	for _, h := range hits {
		tk := seg[h[0]:h[1]]
		p := tk
		if strings.HasPrefix(tk, "src/") {
			p = moduleFile(tk)
		} else {
			if *lastDir == "" {
				t.Fatalf("节点 %s：裸文件名 %s 之前没有任何 src/ 路径可定目录", typ, tk)
			}
			p = *lastDir + "/" + tk
		}
		st, err := os.Stat(p)
		if err != nil {
			t.Fatalf("节点 %s 的帮助指向 %s，但该路径不存在（%v）——文件搬家或改名后文案没跟上", typ, tk, err)
		}
		scopes = append(scopes, scope{h[0], h[1], p, st.IsDir()})
		if st.IsDir() {
			*lastDir = p
		} else {
			*lastDir = p[:strings.LastIndex(p, "/")]
		}
	}
	// scopeAt 给出「箭头之前最后一枚落点」的下标（-1 = 这一句里箭头前面根本没有落点，那句没承诺可查）。
	scopeAt := func(arrow int) int {
		at := -1
		for k, s := range scopes {
			if s.end <= arrow {
				at = k
				continue
			}
			break
		}
		return at
	}
	checked := 0
	// 逐枚箭头一次拿全再遍历：不用「Index 结果加偏移」那种迭代式——找不到时 -1 加回去会落回旧位置，
	// 把循环变成死循环。
	for _, a := range regexp.MustCompile(`→`).FindAllStringIndex(seg, -1) {
		arrow, after := a[0], a[1]
		k := scopeAt(arrow)
		if k < 0 {
			continue // 这一枚箭头之前没有落点（句首就写「→ 某符号」），没有可核对的出处
		}
		tailEnd := len(seg) // 承诺只属于这一对：后面再出现落点，那句归下一枚
		if k+1 < len(scopes) && scopes[k+1].start > arrow {
			tailEnd = scopes[k+1].start
		}
		if tailEnd <= after {
			continue
		}
		src, ok := cache[scopes[k].path]
		if !ok {
			if scopes[k].dir {
				src = pkgSources(t, scopes[k].path)
			} else {
				src = readGo(t, scopes[k].path)
			}
			cache[scopes[k].path] = src
		}
		for _, piece := range regexp.MustCompile(`[/、+，]`).Split(seg[after:tailEnd], -1) {
			id := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*`).FindString(strings.TrimSpace(piece))
			if id == "" {
				continue // 「（与工具 render_resume 同一台」这类尾注：不是标识符，不归这一格查
			}
			name := id
			if j := strings.LastIndex(name, "."); j >= 0 {
				name = name[j+1:] // ReplExecutor.Execute → Execute（方法名不是顶层标识符）
			}
			checked++
			if !strings.Contains(src, name) {
				t.Fatalf("节点 %s 的承诺「…→ %s」落空：%s 里找不到符号 %s", typ, id, scopes[k].path, name)
			}
		}
	}
	return checked, len(scopes) > 0
}

// TestStaticBranchCopyCoversEngineRuleTypes 分支卡片说明与面板提示必须列全引擎认得的规则类型。
//
// 抓的是 e2e 那一类：后端加了 e2e 判据、下拉也加了，唯独卡片说明没加，于是读说明配画布的人
// 永远不知道「E2E 结果」可以拿来选边。方向是「后端有 → 文案必须有」；反方向由
// static_contract_test.go 里 AL_RULE_TYPE_ORDER 与 matchRule 集合相等那条管。
func TestStaticBranchCopyCoversEngineRuleTypes(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	want := matchRuleCaseTypes(t, readGoPkg(t, "../loop/services"))
	branchDesc := nodeDescOf(t, al, "branch")
	hint := jsVarString(t, al, "AL_RULE_HINT_BRANCH")
	for _, typ := range want {
		// 说明用「judge(...)」这种带括号的写法列每一类；always 没有取值，列成裸词。
		if !strings.Contains(branchDesc, typ+"(") && !(typ == "always" && strings.Contains(branchDesc, "always")) {
			t.Fatalf("引擎认得规则类型 %s，但分支节点卡片说明没提它（读者不会知道可以按它选边）", typ)
		}
		if !strings.Contains(hint, typ+"=") {
			t.Fatalf("引擎认得规则类型 %s，但分支规则提示里没有它：%s", typ, hint)
		}
	}
}

// TestStaticReplCopyMatchesKernelLangList repl 说明里「认得哪些围栏标注」必须与 kernelForLang 一字不差。
//
// 两头都要钉：说明少列一个别名＝用户以为不能跑；说明多列一个别名＝投进内核必然语法错误，
// 而那份失败会被登记成「代码跑挂了」（pass=false），把上游模型拖进一轮毫无意义的修复回环
// ——本回合把 ts / typescript 从「支持」挪到「跳过」，正是因为内核是裸 vm.Script、没有转译步骤。
func TestStaticReplCopyMatchesKernelLangList(t *testing.T) {
	body := regexp.MustCompile(`(?s)func kernelForLang\(.*?\n\}`).FindString(readGo(t, "../loop/nodes/repl.go"))
	if body == "" {
		t.Fatal("未定位到 kernelForLang")
	}
	var langs []string
	for _, m := range regexp.MustCompile(`"([a-z0-9]+)"`).FindAllStringSubmatch(body, -1) {
		langs = append(langs, m[1])
	}
	if len(langs) == 0 {
		t.Fatal("kernelForLang 没抽到任何语言别名（换写法需同步本围栏）")
	}
	replDesc := nodeDescOf(t, readStatic(t, "agentloop.js"), "repl")
	for _, lang := range langs {
		if !strings.Contains(replDesc, lang) {
			t.Fatalf("内核认得围栏标注 %s，但 repl 卡片说明没列它（用户会以为不能跑）", lang)
		}
	}
	// 反向：说明里点名为「跳过」的语言，绝不能同时出现在内核名单里。
	for _, skip := range []string{"ts", "typescript", "html", "sql"} {
		if strings.Contains(body, `"`+skip+`"`) {
			t.Fatalf("repl 说明承诺 %s 按不执行跳过，但 kernelForLang 仍认它（必以语法错误收场并拖出修复回环）", skip)
		}
	}
	// 说明必须把「跳过了什么」讲出来（ts 用缩写点名即可，typescript 是同一个标注的全称）。
	for _, skip := range []string{"ts", "html", "sql", "json"} {
		if !strings.Contains(replDesc, skip) {
			t.Fatalf("repl 说明应点名 %s 属「其余标注一律跳过」（否则用户只看到代码没跑、不知道为什么）", skip)
		}
	}
	// 「没有转译步骤」是整条判据的理由，必须落在真实形状上：Node 内核是裸 vm.Script。
	if !strings.Contains(readGo(t, "../loop/nodes/kernel_harness.mjs"), "vm.Script") {
		t.Fatal("Node 内核不再是 vm.Script，repl 的语言名单判据要重估")
	}
}

// TestStaticE2EDefaultToolCopyMatchesSeed e2e 卡片说的默认白名单必须就是播种进去的那几项，
// 而且不得声称含任何 browser_* 工具：浏览器由节点外部的 runner 驱动，模型在这一格只写 spec。
func TestStaticE2EDefaultToolCopyMatchesSeed(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	front := jsArrayStrings2(t, al, "AL_E2E_DEFAULT_TOOLS")
	seed := goSliceStrings(t, readGo(t, "../loop/dao/templates.go"), "E2EDefaultToolNames")
	eqSet(t, "e2e 默认工具白名单 AL_E2E_DEFAULT_TOOLS ↔ loopdao.E2EDefaultToolNames", front, seed)

	e2eDesc := nodeDescOf(t, al, "e2e")
	for _, tk := range seed {
		if !strings.Contains(e2eDesc, tk) {
			t.Fatalf("e2e 卡片说明应点到默认工具 %s（白名单在文案里只有这一处出处）", tk)
		}
	}
	// 说明必须原话否定 browser_*：这一格的出现过又消失过（用户照着「支持浏览器工具」的旧文案
	// 在 e2e 节点上配了半天，而浏览器实际由节点外部的 runner 驱动）。
	if !strings.Contains(e2eDesc, "不含任何 browser_") {
		t.Fatal("e2e 卡片说明必须明说默认白名单不含任何 browser_ 工具")
	}
	for _, tk := range seed {
		if strings.HasPrefix(tk, "browser_") {
			t.Fatalf("播种的 e2e 默认白名单里出现了 %s，与本围栏的前提（浏览器由外部 runner 驱动）冲突", tk)
		}
	}
}

// TestStaticStartCopyDoesNotClaimInjection 「开始节点把任务注入会话」是本轮抓到的最像真的一条：
// 它确实建立了会话、也确实显示任务，但 start 只把读数写进自己的节点记录，一个字都不进内容通道。
// 承诺错了的后果是用户在 start 上配系统提示词、然后困惑「为什么模型没按它走」。
func TestStaticStartCopyDoesNotClaimInjection(t *testing.T) {
	start := nodeDescOf(t, readStatic(t, "agentloop.js"), "start")
	for _, forbidden := range []string{"把任务注入", "注入任务", "注入用户消息"} {
		if strings.Contains(start, forbidden) {
			t.Fatalf("start 说明又出现了 %q：任务注入发生在首个模型节点，不在这里", forbidden)
		}
	}
	if !strings.Contains(start, "首个「模型」节点") {
		t.Fatal("start 说明必须交代注入真正发生在哪儿，否则「那到底谁注入」又是一个悬案")
	}
	// 判据侧：start 执行器不得写内容通道、不得投递。
	body := regexp.MustCompile(`(?s)func \(e \*StartExecutor\) Execute\(.*?\n\}`).
		FindString(readGo(t, "../loop/nodes/start.go"))
	if body == "" {
		t.Fatal("未定位到 StartExecutor.Execute")
	}
	for _, call := range []string{"ctx.SetLastOutput", "ctx.Inject("} {
		if strings.Contains(body, call) {
			t.Fatalf("start 执行器里出现了 %s，与「不注入」的说明冲突", call)
		}
	}
}

// TestStaticIntentCopyNoStripSystemClaim intent 挂在 start 后面时读到的是任务原文，机制是
// 「内容通道为空 → 回落 ctx.Task」，不是「剥掉 start 的 [system]/[user] 预览」：start 的预览从来
// 进不了内容通道，而 [system] 段在 intentSource 里没有任何处理。说明写成剥离，会让人以为
// 把 start 产出接进来也能分类任务原文。
func TestStaticIntentCopyNoStripSystemClaim(t *testing.T) {
	intent := nodeDescOf(t, readStatic(t, "agentloop.js"), "intent")
	if strings.Contains(intent, "[system]") {
		t.Fatal("intent 说明不得承诺剥掉 [system]：intentSource 只处理 [user]，而那条支路在生产上不可达")
	}
	if !strings.Contains(intent, "任务原文") {
		t.Fatal("intent 说明必须交代「挂在开始节点后面时分类读任务原文」，这是它的真实取数口径")
	}
	if !reHas(readGo(t, "../loop/nodes/intent.go"),
		`if strings\.TrimSpace\(last\) == "" \{\n\s*return strings\.TrimSpace\(ctx\.Task\)`) {
		t.Fatal("intentSource 不再按「空则回落任务原文」取数，本围栏与卡片说明都要跟着改")
	}
}

// TestStaticSummarizeHintMatchesGoConst 摘要节点「多长才压」只能有一个出处。
// 曾写成「超过 1200 字才压缩」，而代码是 `len <= 1200 && mode != rolling` 直接透传——
// 恰好 1200 字时文案说压、代码不压，且 rolling 根本没有这条捷径。
func TestStaticSummarizeHintMatchesGoConst(t *testing.T) {
	sum := readGo(t, "../loop/nodes/summarize.go")
	lit := regexp.MustCompile(`summarizeSkipChars\s*=\s*(\d+)`).FindStringSubmatch(sum)
	if lit == nil {
		t.Fatal("未找到 summarizeSkipChars 常量")
	}
	if !reHas(sum, `len\(\[\]rune\(last\)\) <= summarizeSkipChars`) {
		t.Fatal("summarize 的透传判据不再是 <=，提示文案要跟着重估")
	}
	al := readStatic(t, "agentloop.js")
	seg := jsTypeBlock(t, al, "summarize")
	if !strings.Contains(seg, "不超过 "+lit[1]+" 字") {
		t.Fatalf("摘要提示没有与 Go 侧阈值 %s 对齐的「不超过 N 字」（数字漂移，或判据方向又写反）", lit[1])
	}
	if !strings.Contains(seg, "rolling") {
		t.Fatal("提示要说明 rolling 模式没有这条透传捷径，否则配了 rolling 的人会等一个永远不来的「短产出直接过」")
	}
}

// TestStaticE2EPassScoreCopyIsAssertionDerived e2e 的分数不是模型自述，而是断言结果映射
// （全通过 100 / 无断言 90 / 有失败 0），所以 judge 那句「模型虽判通过但分数不达标」的话术
// 放在 e2e 上是错的：它会让用户以为调高分数线能逼模型改口，实际只改变那条边几乎不会吃的区间。
func TestStaticE2EPassScoreCopyIsAssertionDerived(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	block := jsTypeBlock(t, al, "e2e")
	if !strings.Contains(block, "alCfgE2EPassScore") {
		t.Fatal("e2e 配置块里不再有分数线那一格（本围栏的落点变了）")
	}
	// 「不是模型自述」这句是否认方向的围栏：只查「断言」二字会被隔壁那句（「全部断言通过」）盖住，
	// 把话翻成「分数由模型自述」时照样绿——多段拼接的产出行要按分隔切段，这里同理要分开钉。
	for _, want := range []string{"不是模型自述", "断言", "100", "90"} {
		if !strings.Contains(block, want) {
			t.Fatalf("e2e 分数线提示必须交代分数来自断言映射（缺 %s）", want)
		}
	}
	if strings.Contains(block, "模型虽判通过") {
		t.Fatal("e2e 的 passScore 提示又写成了判定节点的话术")
	}
	e2eGo := readGo(t, "../loop/nodes/e2e.go")
	for _, n := range []string{"j.Score = 100", "j.Score = 90"} {
		if !strings.Contains(e2eGo, n) {
			t.Fatalf("e2e 执行器不再产出「%s」，提示里的分数映射要重估", n)
		}
	}
}

// TestStaticToolsRoleTabHidden 工具节点不该有「角色」Tab：它一个字都不送给模型，系统提示词没有
// 读取者；而下一个模型节点会 ApplyNodeOverride 重置提示词，配了也不生效。曾经这一格可见、可存、
// 不可生效——最坏的一类 UI：把用户引去调一个空旋钮。
//
// 按整类判：可见性条件与保存载荷两处口径必须同时不含 tools（只改一处会留下「Tab 没了但载荷仍发字段」
// 或反之的半修状态），所以这里扫的是全文里所有承载这一决策的行。
func TestStaticToolsRoleTabHidden(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	// 逐格查「哪一类的并集打开了这一格」：条件行与赋值行是一对的，只看赋值行会漏（条件里加一个
	// t === 'tools' 而赋值行不动），只看条件行也会漏（隔壁还有第二处载荷判断）。
	type gate struct {
		name string
		re   string
	}
	for _, g := range []gate{
		{"角色 Tab 可见性", `(?s)if \(([^)]*)\) \{\s*show\.role = true;`},
		{"系统提示词载荷", `(?s)if \(([^)]*)\) \{.{0,120}?payload\.workSystemPrompt =`},
		{"工作模式载荷", `(?s)if \(([^)]*)\) \{.{0,200}?payload\.workMode =`},
	} {
		m := regexp.MustCompile(g.re).FindStringSubmatch(al)
		if m == nil {
			t.Fatalf("未定位到 %s 的判断条件（形状变了要同步本围栏）", g.name)
		}
		if strings.Contains(m[1], "tools") {
			t.Fatalf("工具节点又接上了 %s（它不调模型，这一格没有读取者）：条件=%s", g.name, m[1])
		}
		// 自证这条正则真的咬得住三类：把条件里三类之一删掉，本围栏应当还能看清它在说什么。
		for _, typ := range []string{"model", "e2e", "intent"} {
			if !strings.Contains(m[1], "'"+typ+"'") {
				t.Fatalf("%s 的条件里少了 %s（前三类共用语义已经分叉）：%s", g.name, typ, m[1])
			}
		}
	}
}

// TestStaticBranchOrderCopyMatchesEngine 分支提示要说清「按连线逐条求值、不是规则列表的上下顺序」，
// 且不得把引擎没有的承诺（按规则顺序取首条、面板能调连线次序）写回去。
func TestStaticBranchOrderCopyMatchesEngine(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	hint := jsVarString(t, al, "AL_RULE_HINT_BRANCH")
	if !strings.Contains(hint, "连线") {
		t.Fatalf("分支提示必须交代求值按连线逐条进行（引擎外层循环是出边）：%s", hint)
	}
	if strings.Contains(hint, "规则按顺序取首条命中") {
		t.Fatalf("分支提示又回到「按规则顺序」的说法：%s", hint)
	}
	// 判据侧：外层确实是出边。这条被推翻时上面的文案断言就没意义了，宁可先红。
	eng := readGoPkg(t, "../loop/services")
	if !reHas(eng, `(?s)func filterBranchEdges\(.*?for _, ed := range outs \{\n\t\tfor i := range rules \{`) {
		t.Fatal("filterBranchEdges 的求值次序不再是「外层出边、内层规则」，分支提示与本围栏都要重估")
	}
	// count 徽标必须与后端同款在 max 缺省时回落 min：只写 min 的规则否则显示成「<0」，而实边按阈值在跑。
	if !reHas(al, `AL_RULE_COUNT_OP\[r\.op\] \|\| '<'\) \+\s*\(r\.max \|\| r\.min \|\| 0\)`) {
		t.Fatal("count 连线徽标不再与后端同款回落 min")
	}
	if !reHas(eng, `(?s)case "count":.*?want = r\.Min`) {
		t.Fatal("后端 count 规则不再有 max→min 回落，前端徽标口径要跟着改")
	}
}

// goFuncSource 从「整包源码拼接串」里切出一颗顶层函数的原文（到顶格 `}` 为止）。
// 围栏要看的是**函数体里的事**，按整包 Contains 会被同包另一颗函数或注释里的同形句撑成假绿。
func goFuncSource(t *testing.T, pkgSrc, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?ms)^func ` + regexp.QuoteMeta(name) + `\(.*?^}`).FindString(pkgSrc)
	if m == "" {
		t.Fatalf("nodes 包里找不到 func %s（改名或删除后本围栏要同步）", name)
	}
	return m
}

// TestStaticJudgeSkipOptionDisclosesNoProducer 分支规则的下拉里 `judge=skip` 可选，但判定节点
// 永远不会产出这一态：judgePrompt 只向模型索取 pass/score/issues。缺了这句说明，用户配出来的
// 就是一条永不命中的边（本回合定义的第二类失效：面板给了做不到的选项）。
//
// 三条断言互为出处：① 代码侧确认 judgePrompt 确实不索取 skipped —— 哪天把它加进 prompt，
// 本条立刻红，逼着回来改文案；② 文案承诺的两个产出方（E2E 闸门 / 代码执行跳过）在源码里真写
// Skipped:true，否则那半句是新造的假话；③ 两处文案都得带着这句限定，且不得回到「三类节点都会
// 归一所以三条都能用」的无条件版本。
func TestStaticJudgeSkipOptionDisclosesNoProducer(t *testing.T) {
	nodes := pkgSources(t, "../loop/nodes")

	prompt := goFuncSource(t, nodes, "judgePrompt")
	if !strings.Contains(prompt, `"pass":true/false`) {
		t.Fatal("judgePrompt 要求的 JSON 形状变了：本围栏判据（只索取 pass/score/issues）要重估")
	}
	if strings.Contains(prompt, "skipped") {
		t.Fatal("judgePrompt 开始向模型索取 skipped 了 —— 判定节点能产出这一态，面板那句「基本永不命中」是新的谎")
	}
	// ② 文案点名的两个产出方：代码执行的跳过出口与 E2E 的零成本闸门都真写 Skipped。
	if !reHas(nodes, `(?s)func skipWith\(.*?Judgment\{Pass: true, Skipped: true`) {
		t.Fatal("repl 的 skipWith 不再产出 Skipped 了：文案里「代码执行会自己产出这一态」要跟着改")
	}
	// 文案说的是「四道零成本闸门」，所以 e2e 里的 skipped 产出点至少要有四处；
	// 只判「存在一处」的话，删掉三道闸门照样绿（那一类漏点在上一轮已被抓过）。
	e2eGo := readGo(t, "../loop/nodes/e2e.go")
	nGate := len(regexp.MustCompile(`Skipped:\s*true|\.Skipped = true`).FindAllString(e2eGo, -1))
	if nGate < 4 {
		t.Fatalf("e2e 里只剩 %d 处 skipped 产出点，而文案承诺「四道零成本闸门」——两边要对齐", nGate)
	}

	// 前提自证：那条下拉里真的给了 skip 这一项。选项没了而说明还留着，本围栏就成了空转。
	al := readStatic(t, "agentloop.js")
	judgeOpts := regexp.MustCompile(`(?s)AL_RULE_OPTIONS\s*=\s*\{.*?judge:\s*\[([^\]]*)\]`).FindStringSubmatch(al)
	if judgeOpts == nil || !strings.Contains(judgeOpts[1], "'skip'") {
		t.Fatal("judge 规则的候选里已经没有 skip 了：那句「对判定节点几乎命中不到」在讲一个不存在的选项，文案与本围栏要一起撤")
	}

	// ③ 两处文案。判定节点帮助与分支提示各说一次，漏一处就有一个用户看到半个故事。
	help := jsObjectEntries(t, readStatic(t, "agentloop.js"), "NODE_HELP")
	produce := regexp.MustCompile(`(?s)produce:\s*'(.*?)'`).FindStringSubmatch(help["judge"])
	if produce == nil {
		t.Fatal("NODE_HELP.judge 没有 produce 字段")
	}
	for _, want := range []string{"没有向模型索取 skipped", "judge=skip", "E2E 与代码执行"} {
		if !strings.Contains(produce[1], want) {
			t.Fatalf("判定节点的产出说明里缺了 %q：下拉里那个 skip 选项对判定节点不可达，这句必须说清", want)
		}
	}
	hint := jsVarString(t, readStatic(t, "agentloop.js"), "AL_RULE_HINT_BRANCH")
	for _, want := range []string{"不索取 skipped", "基本永不命中"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("分支提示缺了 %q：归一 ≠ 产出，用户会以为 judge=skip 是一条能用的边", want)
		}
	}
	if strings.Contains(hint, "都把它归一为「不是失败」，不会触发修复回环。求值") {
		t.Fatal("分支提示回到「三类节点都能归一所以三条都能用」的无条件版本（产出方限定那句被删了）")
	}
}

// TestStaticNoStaleGoFileInAgentLoopCopy 面板文案与注释里出现的每一个 `xxx.go`，都必须真在仓里。
//
// 为什么单独立一条：拆分超大文件那一轮把 engine.go / static_contract_test.go 这类名字换掉了，
// 而指路的中文句子（「与后端 services/engine.go branchRule 一一对应」）没人回头改。这类漂移不坏功能，
// 坏的是「照说明去找就找不到」——正是本回合的定义。按 basename 在全仓查存在，而不是逐个 pin 全路径：
// 符号在包里搬家不该红，只有文件真的没了才红。
func TestStaticNoStaleGoFileInAgentLoopCopy(t *testing.T) {
	basenames := map[string]bool{}
	var fulls []string
	// 从模块根（src/）扫：文案里的引用有 `src/internal/...` 全路径、也有 `nodes/xxx.go` 这类
	// 包级相对路径，两种都要能对上，所以把基准点定在它们共同的祖先上。
	err := filepath.Walk("../../", func(path string, info os.FileInfo, e error) error {
		if e != nil || info.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil // 个别目录读不了不影响结论：这里只要「存在过」的集合
		}
		// filepath.Walk 在 Windows 上可能给出反斜杠，先统一成 / 再和文案里的路径比。
		rel := strings.TrimPrefix(filepath.ToSlash(path), "../../")
		basenames[strings.ToLower(info.Name())] = true
		fulls = append(fulls, strings.ToLower(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("扫描仓库源码失败：%v", err)
	}
	if len(fulls) < 100 {
		t.Fatalf("全仓只扫到 %d 个 .go 文件，扫描本身不可信", len(fulls))
	}
	checked := 0
	for _, name := range []string{"agentloop.js", "app.js", "trace.js"} {
		for _, tk := range regexp.MustCompile(`[A-Za-z0-9_./-]+\.go`).FindAllString(readStatic(t, name), -1) {
			checked++
			rel := strings.ToLower(strings.TrimPrefix(tk, "src/"))
			hit := basenames[strings.ToLower(filepath.Base(rel))]
			if strings.Contains(rel, "/") {
				// 文案写了目录就按目录查：只看文件名会让「services/engine.go」这种指错包的引用一直通过
				// （engine.go 确实存在，只是早已不装它点名的那几个函数）。
				hit = false
				for _, f := range fulls {
					if strings.HasSuffix(f, "/"+rel) || f == rel {
						hit = true
						break
					}
				}
			}
			if !hit {
				t.Fatalf("%s 的文案指向 %s，仓库里没有这个文件（改名或删除后文案没跟上）", name, tk)
			}
		}
	}
	// 自证不是空集：这三份前端文案里本来就抄了几十个 .go 引用，掉到个位数说明扫描本身坏了。
	if checked < 20 {
		t.Fatalf("三份前端文案一共只扫到 %d 个 .go 引用，扫描本身不可信", checked)
	}
}

// TestStaticStartPanelReadsBothTaskKeys 是上一条「start 不注入」的另一半：
// 面板的「任务注入」那一节过去只读 taskInjection.text，而 text 按定义在已注入的会话上是空的
// ⇒ 一节顶着「任务」的名字，跑过一轮之后什么都不显示（2026-10-07 的 e2e A8 就是这条）。
// 修法只能加展示键 task，不能往 text 回填——所以这一格两头都钉：前端读得到 task，
// 后端那两个键还在、且语义分工没写反。
func TestStaticStartPanelReadsBothTaskKeys(t *testing.T) {
	shard := "split/app.js/10-timeline-node-tree.js"
	code := jsCodeWithoutLineComments(readStatic(t, shard))
	if !strings.Contains(code, "var taskShow = taskInj.text || taskInj.task;") {
		t.Fatalf("%s 里「任务注入」那一节没有读 taskInjection.task——只读 text 时，"+
			"凡是注入过的会话这一节都是空白（text 的口径是本节点追加的那份，已注入即为空）", shard)
	}

	startGo := readGo(t, "../loop/nodes/start.go")
	for _, put := range []string{`taskObj.Put("text", taskText)`, `taskObj.Put("task", ctx.Task)`} {
		if !strings.Contains(startGo, put) {
			t.Fatalf("start.go 里少了 %s：task/text 两键的分工是这条围栏的前提，少一个前端那个 || 就退化成读空", put)
		}
	}
	// 反向：不许有人图省事把原文回填进 text（那等于让开始节点声称自己注入了任务）。
	if strings.Contains(startGo, `taskObj.Put("text", ctx.Task)`) {
		t.Fatal("start.go 把任务原文直接写进 text 了——text 表示本节点真正追加的那份，回填会让这一节说谎")
	}
}
