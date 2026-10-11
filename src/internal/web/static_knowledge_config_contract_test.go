package web

// 知识域节点「面板那一格 ↔ 后端白名单」的跨语言围栏。
//
// 为什么单独成文（与 static_e2e_config_contract_test.go 同一分层逻辑）：这条链上没有任何编译期信号。
// 后端把 kbTopKKey 的值改成 "topKVec"，前端照旧写 o.topK —— go build 过、JS 不报错、画布上那一格
// 填了照样存进 work_config_json，只是执行器一个字都不读。于是「召回条数」变成假旋钮，而它表现的
// 形态是「配了 20 条却只回 5 条」，下一个人会去怀疑向量库而不是配置键名。
//
// 三条判据各管一段，缺一段就放过一类漂移：
//   - 键名集合：Go 的 knowledgeConfigKeys ⇔ 读回分支写进 o 的键（双向）。
//   - 元素 id ⇔ 键名的**配对**：两侧各自从源码推出映射再比对。只比集合相等放过的是「交换律错配」
//     （topK 那一格读写到 minScore），而那恰好是复制粘贴一行分支时最容易犯的形状。
//   - 出厂默认值：面板 hint 里那句「留空 = 继承全局 N」必须等于配置文件与 Go 常量里的现值；
//     「向量库地址」那一格承诺的「出厂是 …」同样只许抄配置文件的现值。
//
// Go 侧一律走语法树：这条围栏要抓的就是「加一个键 / 少一个键 / 常量改名」，正则版本在常量改名后
// 会静默少认一项，而少认一项让双向比对退化回单向。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// goKnowledgeConfigKeys 用 AST 读 nodes/knowledge_config.go 的 knowledgeConfigKeys，
// 返回表里每一项**解析后的字符串值**（顺序即表顺序，也即前端渲染顺序）。
func goKnowledgeConfigKeys(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "../loop/nodes/knowledge_config.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 ../loop/nodes/knowledge_config.go 失败：%v", err)
	}
	strConst := map[string]string{}
	var idents []string
	ast.Inspect(file, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		if len(vs.Names) == 1 && len(vs.Values) == 1 {
			if lit, ok := vs.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, uerr := strconv.Unquote(lit.Value); uerr == nil {
					strConst[vs.Names[0].Name] = s
				}
			}
		}
		if len(vs.Names) == 1 && vs.Names[0].Name == "knowledgeConfigKeys" {
			cl, ok := vs.Values[0].(*ast.CompositeLit)
			if !ok {
				t.Errorf("knowledgeConfigKeys 不再是复合字面量（换成函数或 append 需同步本围栏）")
				return false
			}
			for _, e := range cl.Elts {
				id, ok := e.(*ast.Ident)
				if !ok {
					t.Errorf("knowledgeConfigKeys 里有一项不是标识符：本围栏只认「标识符 → 同包字符串常量」这一种写法")
					continue
				}
				idents = append(idents, id.Name)
			}
		}
		return true
	})
	// 下限闸：认出 0 项时下面的双向比对会变成「空集 == 空集」，那是最安静的假绿。
	if len(idents) < 4 {
		t.Fatalf("只从 knowledgeConfigKeys 认出 %d 个键标识符，扫描已脱节：%v", len(idents), idents)
	}
	out := make([]string, 0, len(idents))
	for _, id := range idents {
		v, ok := strConst[id]
		if !ok {
			t.Fatalf("knowledgeConfigKeys 里的 %s 解不出字符串值：常量被改名、改成 iota 或挪去了别的文件，本围栏已失明", id)
		}
		out = append(out, v)
	}
	return out
}

// goKnowledgeConst 读 knowledge_config.go 里某个常量的值（queryFrom 的两个词汇与注入字数默认值都住在那儿）。
// 兼容两种形状：const 块里的裸声明（带缩进）与顶层 `const NAME = 4000`。
func goKnowledgeConst(t *testing.T, name string) string {
	t.Helper()
	src := readGo(t, "../loop/nodes/knowledge_config.go")
	if m := regexp.MustCompile(`(?m)^\s*(?:const\s+|var\s+)?` + regexp.QuoteMeta(name) + `\s*=\s*"([^"]*)"`).FindStringSubmatch(src); m != nil {
		return m[1]
	}
	if m2 := regexp.MustCompile(`(?m)^\s*(?:const\s+|var\s+)?` + regexp.QuoteMeta(name) + `\s*=\s*(\d+)`).FindStringSubmatch(src); m2 != nil {
		return m2[1]
	}
	t.Fatalf("未能在 knowledge_config.go 里定位常量 %s（改名、改成 iota 或挪去别处需同步本围栏）", name)
	return ""
}

// jsReadBackKeyIDs 从 alReadNodeConfig 的 knowledge 分支推出「workConfig 键名 → 元素 id」映射。
//
// 映射靠中间变量串起来：`var kroot = val(m, 'alCfgKbRoot')…` 与 `o.kbRootPath = kroot` 分两行，
// 逐行 Contains 认不出这种跨行的归属，所以先建 tmp→id，再建 key→tmp，最后复合。
func jsReadBackKeyIDs(t *testing.T) map[string]string {
	t.Helper()
	body := jsBranchBody(t, jsFnRange(t, readStatic(t, "agentloop.js"), "alReadNodeConfig"), "knowledge")
	tmpToID := map[string]string{}
	for _, m := range regexp.MustCompile(`var (\w+) = [^\n]*?val\(m, '(\w+)'`).FindAllStringSubmatch(body, -1) {
		tmpToID[m[1]] = m[2]
	}
	keyToTmp := map[string]string{}
	for _, m := range regexp.MustCompile(`o\.(\w+) = (\w+)\b`).FindAllStringSubmatch(body, -1) {
		keyToTmp[m[1]] = m[2]
	}
	if len(tmpToID) < 4 || len(keyToTmp) < 4 {
		t.Fatalf("读回分支只认出 %d 个取值语句 / %d 处写键（形状已脱节，比对会失真）", len(tmpToID), len(keyToTmp))
	}
	out := map[string]string{}
	for k, tmp := range keyToTmp {
		id, ok := tmpToID[tmp]
		if !ok {
			t.Fatalf("读回把 o.%s 写成了中间变量 %s，而它不是任何 val(m, '…') 的取值：这一键的来源不是一个输入框", k, tmp)
		}
		out[k] = id
	}
	return out
}

// jsRenderKeyIDs 从 alNodeConfigTab 的 knowledge 分支推出「元素 id → workConfig 键名」映射。
//
// 判据住在标签本身：每一格的标签都把后端键名写在括号里（`数据目录(kbRootPath)`），
// 于是配对有盘上出处，不必在测试里手抄一张对照表（手抄的那张证不了值没被改）。
// 逐行取是因为一个 return 里拼了七格，整块 Contains 会把「A 格的 id 配 B 格的键」看成命中。
func jsRenderKeyIDs(t *testing.T) map[string]string {
	t.Helper()
	block := jsTypeBlock(t, readStatic(t, "agentloop.js"), "knowledge")
	out := map[string]string{}
	for _, line := range strings.Split(block, "\n") {
		var ids, keys []string
		for _, m := range regexp.MustCompile(`id="(\w+)"|Field\('(\w+)'`).FindAllStringSubmatch(line, -1) {
			if m[1] != "" {
				ids = append(ids, m[1])
			} else {
				ids = append(ids, m[2])
			}
		}
		for _, m := range regexp.MustCompile(`\(([a-z][a-zA-Z0-9]*)\)`).FindAllStringSubmatch(line, -1) {
			keys = append(keys, m[1])
		}
		if len(ids) == 0 && len(keys) == 0 {
			continue
		}
		if len(ids) != 1 || len(keys) != 1 {
			t.Fatalf("配置 Tab 这一格的 id/键名标注数量不是 1 对 1（id=%v 键=%v）：本围栏靠「一行一格」取配对，请先看清这一行拼了几格", ids, keys)
		}
		if _, dup := out[ids[0]]; dup {
			t.Fatalf("元素 id %s 出现两次：两格共用一个 id 时读回只会拿到先渲染的那一份", ids[0])
		}
		out[ids[0]] = keys[0]
	}
	if len(out) < 4 {
		t.Fatalf("配置 Tab 的 knowledge 块只认出 %d 格，扫描已脱节：%v", len(out), out)
	}
	return out
}

// TestStaticKnowledgePanelKeysMatchBackendWhitelist 键名集合双向对齐，且两侧推出的配对一致。
func TestStaticKnowledgePanelKeysMatchBackendWhitelist(t *testing.T) {
	goKeys := goKnowledgeConfigKeys(t)
	read := jsReadBackKeyIDs(t)
	render := jsRenderKeyIDs(t)

	var readKeys []string
	for k := range read {
		readKeys = append(readKeys, k)
	}
	eqSet(t, "知识域面板写回的 workConfig 键 ↔ 后端 knowledgeConfigKeys", readKeys, goKeys)

	// 配对方向：id 集合两侧必须同一份（读回用了配置 Tab 没渲染的 id = 永远取空；
	// Tab 渲染了读回不取的 id = 假旋钮），且每个 id 挂到的键名两侧相同。
	var renderIDs []string
	for id := range render {
		renderIDs = append(renderIDs, id)
	}
	var readIDs []string
	for _, id := range read {
		readIDs = append(readIDs, id)
	}
	eqSet(t, "知识域配置 Tab 的元素 id ↔ 读回分支取的元素 id", renderIDs, readIDs)
	for key, id := range read {
		if render[id] != key {
			t.Fatalf("配对错位：读回把 o.%s 取自 %s，而配置 Tab 里 %s 那一格标注的是 %s —— 两格交换了读写目标",
				key, id, id, render[id])
		}
	}
	// 白名单里每一枚键都必须在标签上被点名（面板靠标签告诉用户这格落到哪个键）。
	for _, k := range goKeys {
		hit := false
		for _, key := range render {
			if key == k {
				hit = true
				break
			}
		}
		if !hit {
			t.Fatalf("后端认 %s 而面板没有任何一格标注它：那一格在画布上永远配不到", k)
		}
	}
}

// TestStaticKnowledgeQueryFromVocabulary queryFrom 的两个取值必须与 Go 常量同源，且缺省那一值不发键。
//
// 这一格是下拉框，词汇漂移的后果最隐蔽：面板写 `latest`、后端认 `last` 时，
// knowledgeCfgOf 的 switch 落到缺省分支＝按任务原话检索，而用户明明选的是「上游产出」——
// 不报错、看起来生效，召回质量却一路不对。
func TestStaticKnowledgeQueryFromVocabulary(t *testing.T) {
	task := goKnowledgeConst(t, "kbQueryFromTask")
	last := goKnowledgeConst(t, "kbQueryFromLast")
	block := jsTypeBlock(t, readStatic(t, "agentloop.js"), "knowledge")
	for _, v := range []string{task, last} {
		if !strings.Contains(block, `{ value: '`+v+`'`) {
			t.Fatalf("配置 Tab 的 queryFrom 下拉里没有 %q（后端认它，面板上选不到）", v)
		}
	}
	if n := strings.Count(block, "{ value: '"); n != 2 {
		t.Fatalf("queryFrom 下拉有 %d 个候选，后端只有 task/last 两种取数口径：多出来那一项会被 knowledgeCfgOf 静默回落", n)
	}
	read := jsReadBackKeyIDs(t)
	if len(read) < 4 {
		t.Fatalf("读回分支只建立 %d 组「键 ↔ 元素」配对", len(read))
	}
	body := jsBranchBody(t, jsFnRange(t, readStatic(t, "agentloop.js"), "alReadNodeConfig"), "knowledge")
	// 缺省值不发键（与 compressMode=auto 同一口径）：那条判据的字面量必须就是 Go 侧的缺省常量。
	if !strings.Contains(body, "=== '"+task+"'") {
		t.Fatalf("读回分支没有按 %q 判缺省（knowledgeCfgOf 的缺省正是它）：每个新建节点都会带一份「什么都没改」的配置，或更糟——缺省值改了就没人删键", task)
	}
}

// TestStaticKnowledgePanelDefaultsMatchConfig 面板 hint 里承诺的出厂值必须就是配置里的现值。
//
// 三处货币（properties 文件、Go 常量、面板那句中文）里漂一处，用户看到的都是「留空就是 N」而实际不是。
// topK/minScore 住在全局配置（节点留空＝继承），maxContextChars 的缺省住在 nodes 包常量里
// —— 刻意不给它配全局键，理由写在 knowledge_config.go 那一行上面。
func TestStaticKnowledgePanelDefaultsMatchConfig(t *testing.T) {
	props := readGo(t, "../config/resources/ai-default-specs.properties")
	block := jsTypeBlock(t, readStatic(t, "agentloop.js"), "knowledge")
	for _, tc := range []struct{ key, want string }{
		{"ai.kb.defaultTopK", "继承全局"},
		{"ai.kb.defaultMinScore", "继承全局"},
	} {
		m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(tc.key) + `=(\S+)`).FindStringSubmatch(props)
		if m == nil {
			t.Fatalf("配置文件里没有 %s", tc.key)
		}
		if !strings.Contains(block, tc.want+" "+m[1]) {
			t.Fatalf("面板 hint 没写出 %s 的现值 %s（留空到底继承成什么，这一格只靠这句话交代）", tc.key, m[1])
		}
	}
	dflt := goKnowledgeConst(t, "kbDefaultContextChars")
	if !strings.Contains(block, "留空 = "+dflt) {
		t.Fatalf("「注入字数上限」那格的 hint 没跟上 Go 侧 kbDefaultContextChars=%s", dflt)
	}
	// 反向：hint 里不许出现第二个数字冒充同一格的缺省。
	if n := len(regexp.MustCompile(`留空 = 继承全局`).FindAllString(block, -1)); n != 2 {
		t.Fatalf("hint 里有 %d 句「留空 = 继承全局」，与上面逐条核对的两枚键数量不符", n)
	}
	// 「向量库地址」这一格留空时走的是全机默认，而那句默认只住在配置文件里。
	// 面板把地址写成字面量时，改端口的人只改了一处、画布上那格还在说旧地址——
	// 用户照它填就等于把请求发去一台已经没有进程在听的机器。
	base := regexp.MustCompile(`(?m)^ai\.kb\.qdrantBaseUrl=(\S+)`).FindStringSubmatch(props)
	if base == nil {
		t.Fatal("配置文件里没有 ai.kb.qdrantBaseUrl：面板那格的「出厂是…」没得对照了")
	}
	if !strings.Contains(block, "全机默认（出厂是 "+base[1]+"）") {
		t.Fatalf("面板那格没写出全机默认地址的现值 %s（留空到底连到哪儿，这一格只靠这句话交代）", base[1])
	}
	// 这一句只能有一处：两处各抄一份地址时，改配置只能同时改对两处才不骗人。
	if n := strings.Count(block, "全机默认"); n != 1 {
		t.Fatalf("knowledge 那一段出现 %d 处「全机默认」，这一承诺的出处应当只有地址 hint 一句", n)
	}
}

// TestStaticKnowledgeNotCompactEntry 「知识域节点不调模型」这条承诺的 UI 侧一半。
//
// 后端那一半在 static_compact_contract_test.go（压缩入口名单 ⇔ 接了 newNodeCompactionTrace 的执行器）。
// 这里钉的是反面：knowledge 可以进「配置」Tab（它有七格真旋钮），但绝不能进压缩入口名单——
// 进了就是给一颗一个字都不送给模型的节点挂上「压缩口径」，而那一节的六个旋钮没有读取者。
func TestStaticKnowledgeNotCompactEntry(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	if !strings.Contains(strings.Join(jsArrayStrings(t, al, "AL_CONFIG_TAB_TYPES"), ","), "knowledge") {
		t.Fatal("knowledge 不在 AL_CONFIG_TAB_TYPES 里：它有七格配置却在「配置」Tab 不渲染，而读回分支照旧写键")
	}
	for _, ty := range jsArrayStrings(t, al, "AL_COMPACT_TYPES") {
		if ty == "knowledge" {
			t.Fatal("knowledge 进了压缩入口名单：它不调模型，那一段压缩旋钮没有读取者（假旋钮）")
		}
	}
}

// TestStaticKnowledgeRecallCopyMatchesExecutor 卡片说明与配置页的中文必须说中执行器的真实形状。
//
// 三条都是这一族历史上学到的失效形态（「文案很合理但已不成立」）：
//   - 空召回到底注不注入：不注入时模型会凭记忆作答，而用户以为资料给过了。
//   - 前置缺失到底报不报错：写成「静默零召回」，用户就分不清「没答案」与「查不了」。
//   - 首次建索引会不会发生：不说清第一次慢，第一个用户会以为卡死。
func TestStaticKnowledgeRecallCopyMatchesExecutor(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	goSrc := readGo(t, "../loop/nodes/knowledge.go")
	desc := nodeDescOf(t, al, "knowledge")
	block := jsTypeBlock(t, al, "knowledge")

	// 判据侧先自证：Execute 走的是 Inject，且注的就是那份拼装文本。
	exec := regexp.MustCompile(`(?s)func \(e \*KnowledgeExecutor\) Execute\(.*?\n\}`).FindString(goSrc)
	if exec == "" {
		t.Fatal("未定位到 KnowledgeExecutor.Execute（改名或换签名需同步本围栏）")
	}
	if !strings.Contains(exec, "ctx.Inject(inject)") {
		t.Fatal("knowledge 执行器不再把拼装好的资料块递给 ctx.Inject：RAG 通道断了，而面板还在承诺「投递给下游模型」")
	}
	// 空召回也注入 —— 判据与文案两头同批钉。
	if !reHas(goSrc, `(?s)if len\(hits\) == 0 \{\s*inject = kbEmptyRecallNotice`) {
		t.Fatal("knowledge.go 里空召回那一段不再置 inject：模型会凭记忆作答，而画布上没有任何地方说明资料没给过")
	}
	for _, want := range []string{"不调用任何模型", "召回为空不算错误"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("knowledge 卡片说明缺了 %q：这两句是这颗节点与下游模型的分工承诺，改执行器时要同批改文案", want)
		}
	}
	for _, want := range []string{"报错", "首次"} {
		if !strings.Contains(block, want) {
			t.Fatalf("配置页缺了 %q 那句：缺前置时报错还是零召回、第一次为什么慢，用户在画布上都得看得见", want)
		}
	}
	// 反向：文案不许退回「静默召回零条」那一版（那正是本节点要区分开的两种失败）。
	if strings.Contains(desc, "静默返回空") || strings.Contains(block, "静默返回空") {
		t.Fatal("知识域文案又承诺起「静默返回空」：前置缺失走的是报错收尾，每一条致命出口都留原因")
	}
}

// TestStaticKnowledgeRequiredFieldsHaveDefaults 面板说这两格能留空，后端就必须真的补上缺省。
//
// 这一格上最贵的两种漂移都没有编译期信号：
//   - 文案改成「留空也行」而 knowledgeGate 照旧把它当致命项：出厂画布一跑就红，
//     面板上还写着有缺省，下一个人会去查向量库而不是查这一句。
//   - 画布节点与面板那颗按钮各推一份缺省（一边取工作目录、一边取进程 cwd）：同一个人攒出两条台账，
//     后灌那次静默剪掉前一批文档——剪枝本来只认「我这份目录」。
//
// 所以判据两头取、且只认调用点：Go 侧必须出现那两次真实回落调用（常量名、注释都不算），
// 节点与 handler 两个出口都调到同一个 Service 方法；JS 侧必须把两条缺省各自说出来。
func TestStaticKnowledgeRequiredFieldsHaveDefaults(t *testing.T) {
	goSrc := readGo(t, "../loop/nodes/knowledge.go")
	gate := goStripLineComments(regexp.MustCompile(`(?s)func knowledgeGate\(.*?\n\}`).FindString(goSrc))
	if gate == "" {
		t.Fatal("未定位到 knowledgeGate（两格缺省回落与致命出口现在都住在这个函数里，改名或拆走需同步本围栏）")
	}
	for _, want := range []string{"svc.DefaultCorpusDir(workDir, workerName)", "kb.DefaultBaseName(cfg.RootPath)"} {
		if !strings.Contains(gate, want) {
			t.Fatalf("knowledgeGate 的回落链里没有 %s：那一格的缺省不再问唯一出处，画布与面板会各推一份账", want)
		}
	}
	// 反向：库名那一格不许再被判死。留着的后果是「面板写着有缺省、节点报未配置」，
	// 而本轮删掉它恰恰是因为缺省链已经接上。
	if strings.Contains(gate, "未配置库名") {
		t.Fatal("knowledgeGate 还留着「未配置库名」这条致命出口：那一格现在有缺省，报错文案与面板都成了假话")
	}
	// 只有「目录推不出来」那一格可以判死，且那句必须点名去面板哪一格手工填——
	// 报成「未填写」会把装配点没递数据根这件事说成用户的锅。
	if !strings.Contains(gate, "工作目录也推不出来") || !strings.Contains(gate, "kbRootPath") {
		t.Fatalf("knowledgeGate 那条「目录推不出来」的出口没点名面板的 kbRootPath 那一格：%s", gate)
	}

	// HTTP 那一头必须问同一个方法、同一个函数，否则按钮与节点各认一份缺省。
	// 注释剥掉再查：这一族判据要抓的就是「只剩一句注释说它接了」，接口声明上方的文档注释不算调用点。
	hs := goStripLineComments(readGo(t, "handler/knowledge_handler.go"))
	for _, want := range []string{"h.defaultCorpusDir(workerID)", "kb.DefaultBaseName(sourcePath)"} {
		if !strings.Contains(hs, want) {
			t.Fatalf("knowledge_handler.go 的入库路径里没有 %s：面板入库与画布节点的缺省不再是同一条链，同一个人会攒出两条台账", want)
		}
	}

	// 文案侧：两条缺省各有一句，且点名的落点与 Go 侧一致（写成「数据根」「进程目录」都算漂移）。
	block := jsTypeBlock(t, readStatic(t, "agentloop.js"), "knowledge")
	for _, want := range []string{"留空＝这个员工的工作目录", "留空＝那份目录本身"} {
		if !strings.Contains(block, want) {
			t.Fatalf("配置 Tab 里没有 %q 那句：后端补了缺省而面板还在说这两格必填", want)
		}
	}
	if strings.Contains(block, "这两格必须填") {
		t.Fatal("配置 Tab 还写着「这两格必须填」：本轮已给两格接上缺省，这句话会让用户白填一格并以为留空会报错")
	}

	// 出厂画布不许预填这两格：预填＝把刚接上的缺省变成摆设，症状是新画布全都指向同一个不存在
	// 的目录。判据只认赋值语句，不认注释里那些键名（注释本来就在解释这两格留空）。
	seed := readGo(t, "../loop/dao/templates_knowledge.go")
	if reHas(seed, `(?m)^\s*search\.WorkConfigJSON\s*=`) {
		t.Fatal("templates_knowledge.go 又给检索节点预填 workConfig 了：出厂画布该走缺省链，预填会把两枚缺省变成摆设")
	}
}

// TestStaticKnowledgeCitationMarkerSameVocabulary 资料块的编号记法与出厂画布提示词的引用记法同源。
//
// 这是 templates_knowledge.go 那句「两端各写一遍必然对不上」所指的那条链：拼装侧写 `[#1] 来源：…`，
// 提示词侧要求模型「在该句句末标注编号（如 [#1]）」。任一端单独改动都不会有编译期信号，
// 后果是引用整体退化成自由发挥——而画布上看起来一切正常（模型确实在引用，只是编号对不上资料）。
func TestStaticKnowledgeCitationMarkerSameVocabulary(t *testing.T) {
	goSrc := readGo(t, "../loop/nodes/knowledge.go")
	if !reHas(goSrc, `"\[#%d\] `) {
		t.Errorf(`knowledgeBlock 的资料行前缀不再是 "[#%%d] "：编号词汇换了，出厂提示词与本围栏都要跟着换`)
	}
	prompt := readGo(t, "../loop/dao/templates_knowledge.go")
	m := regexp.MustCompile(`(?s)const knowledgeQaPrompt = (.*?\n)\n`).FindStringSubmatch(prompt)
	if m == nil {
		t.Fatal("未定位到 knowledgeQaPrompt（改名或换写法需同步本围栏）")
	}
	if !strings.Contains(m[1], `[#1]`) {
		t.Fatal("出厂提示词里没有 `[#1]` 这个例子：模型拿不到编号词汇，引用就成了自由发挥")
	}
	// 提示词不许改用另一种括号形状（`[1]` 或 `#1`）：那与拼装侧的 `[#k]` 对不上，而两种写法在 UI 上都「看着像」。
	if strings.Contains(m[1], `（如 [1]）`) || strings.Contains(m[1], `（如 #1）`) {
		t.Errorf("提示词里的编号例子换了形状，不再是 [#k]：与 knowledgeBlock 的 `[#%%d] ` 前缀分叉")
	}
}
