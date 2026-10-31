package web

// 分层压缩节点（compress）面板 ↔ 后端的跨语言围栏。
//
// 与 static_compact_contract_test.go（模型节点的上下文压缩）刻意分成两份：那份钉的是「7 类共用的压缩段」，
// 本文件钉的是新节点自己的四个旋钮。两族键名相近（都叫 maxChars/focus），合在一起写就会出现
// 「改了 A 族的清单，B 族的对照跟着假绿」——分层依据同 e2e 那份（static_e2e_config_contract_test.go）。

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// jsCondBranch 抽出前端里 `<key> === '<typ>'` 分支的函数体。
// 卡片渲染用 n.type、配置 Tab 与读回用 t，三种写法都要能定位（定位不到 = 那条链断了）。
func jsCondBranch(t *testing.T, src, key, typ string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)(?:else )?if \(` + regexp.QuoteMeta(key) + ` === '` + regexp.QuoteMeta(typ) +
		`'\) \{(.*?)\n[ \t]{4,}\}`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("未定位到 %s === '%s' 分支（该类型从这条链上掉下来 = 面板填了不落库 / 卡片不说人话）", key, typ)
	}
	return m[1]
}

// goStructJSONKeys 抽出结构体字段上的 json 标签集合（后端真正消费的键，不在测试里手抄）。
func goStructJSONKeys(t *testing.T, src, typeName string) []string {
	t.Helper()
	body := regexp.MustCompile(`(?s)type ` + regexp.QuoteMeta(typeName) + ` struct \{.*?\n\}`).FindString(src)
	if body == "" {
		t.Fatalf("未定位到 Go 侧 struct %s（改名或换写法需同步本测试）", typeName)
	}
	var keys []string
	for _, m := range regexp.MustCompile(`json:"(\w+)"`).FindAllStringSubmatch(body, -1) {
		keys = append(keys, m[1])
	}
	return keys
}

// goConstInt 读出 Go 侧一条数字常量（distillDefaultChunkChars = 3000 这类）。
func goConstInt(t *testing.T, src, name string) int {
	t.Helper()
	m := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*=\s*(\d+)`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("未定位到 Go 常量 %s（改名后本围栏会安静失明）", name)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("常量 %s 不是十进制数字：%q", name, m[1])
	}
	return n
}

// TestStaticCompressPanelKeysMatchExecutorConsumption 面板写进 workConfig 的键 ↔ compressWorkConfig 的 json 标签。
//
// 两侧都从源码现抽：前端多发一个键 = 假旋钮（填了没人读），后端多读一个键 = 永远没人配的暗参数。
func TestStaticCompressPanelKeysMatchExecutorConsumption(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	read := jsCondBranch(t, jsFnRange(t, al, "alReadNodeConfig"), "t", "compress")
	var panel []string
	for _, m := range regexp.MustCompile(`o\.(\w+) = `).FindAllStringSubmatch(read, -1) {
		panel = append(panel, m[1])
	}
	if len(panel) == 0 {
		t.Fatal("alReadNodeConfig 的 compress 分支没写任何 workConfig 键（读回链断了）")
	}

	goSrc := readGo(t, "../loop/nodes/compress.go")
	eqSet(t, "分层压缩面板键 ↔ compressWorkConfig 标签", panel, goStructJSONKeys(t, goSrc, "compressWorkConfig"))
}

// TestStaticCompressConfigTabKnobsAreReadBack 「配置」Tab 里每一格都必须被读回，且只有这几格。
//
// 精确集合比对（不是 Contains）：给 id 加后缀改名会让旧格子变成永不被读的摆设，而 Contains 挡不住它。
func TestStaticCompressConfigTabKnobsAreReadBack(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	tab := jsCondBranch(t, jsFnRange(t, al, "alNodeConfigTab"), "t", "compress")
	var ids []string
	for _, m := range regexp.MustCompile(`al(?:Number|Textarea)Field\('(\w+)'`).FindAllStringSubmatch(tab, -1) {
		ids = append(ids, m[1])
	}
	eqSet(t, "分层压缩「配置」Tab 输入 id", ids,
		[]string{"alCfgDistillChunk", "alCfgDistillCap", "alCfgDistillMax", "alCfgDistillFocus"})

	read := jsCondBranch(t, jsFnRange(t, al, "alReadNodeConfig"), "t", "compress")
	for _, id := range []string{"alCfgDistillChunk", "alCfgDistillCap", "alCfgDistillMax"} {
		if !strings.Contains(read, "num('"+id+"'") {
			t.Fatalf("读回分支没有从 %s 取数字（面板改了 id 而读回还用旧名 = 填了不落库）", id)
		}
	}
	if !strings.Contains(read, "val(m, 'alCfgDistillFocus')") {
		t.Fatal("读回分支没有从 alCfgDistillFocus 取值：蒸馏口径那一格成了摆设")
	}
}

// TestStaticCompressKnobNumbersMatchGoConsts 面板与卡片上的默认值/下限，数字必须与后端常量一字不差。
//
// 后端 compressCfg 是逐字段兜底（越界只回落到那一项的默认），面板按同一形状兜；三个出口
// （配置 Tab、读回、卡片那一行）各写一遍字面量就会分叉——存进去 100、后端实际吃 3000、卡片显示第三个数。
func TestStaticCompressKnobNumbersMatchGoConsts(t *testing.T) {
	goSrc := readGo(t, "../loop/nodes/compress.go")
	chunk := goConstInt(t, goSrc, "distillDefaultChunkChars")
	capN := goConstInt(t, goSrc, "distillDefaultMaxChunks")
	maxChars := goConstInt(t, goSrc, "distillDefaultMaxChars")
	floor := goConstInt(t, goSrc, "distillMinChunkChars")
	iChunk, iCap, iMax, iFloor := strconv.Itoa(chunk), strconv.Itoa(capN), strconv.Itoa(maxChars), strconv.Itoa(floor)

	al := readStatic(t, "agentloop.js")
	tab := jsCondBranch(t, jsFnRange(t, al, "alNodeConfigTab"), "t", "compress")
	read := jsCondBranch(t, jsFnRange(t, al, "alReadNodeConfig"), "t", "compress")
	card := jsCondBranch(t, al, "n.type", "compress")

	cases := []struct {
		where, src, needle string
	}{
		{"配置 Tab 段预算兜底", tab, "cfg.chunkChars >= " + iFloor + " ? cfg.chunkChars : " + iChunk},
		{"配置 Tab 段数兜底", tab, "cfg.maxChunks > 0 ? cfg.maxChunks : " + iCap},
		{"配置 Tab 归并长度兜底", tab, "cfg.maxChars > 0 ? cfg.maxChars : " + iMax},
		// min 属性也得对上：面板允许填进去的最小数就是后端那个下限，否则「面板填得进、后端吃不下」。
		// 2026-10-31：调用多了一枚占位符实参（缺省提示进了输入框），这里只把尾部从 `)` 放宽成 `, `。
		{"配置 Tab 段预算的 min 属性", tab, ", " + iFloor + ", 500,"},
		{"读回落回默认（段预算）", read, "num('alCfgDistillChunk', " + iChunk + ")"},
		{"读回落回默认（段数）", read, "num('alCfgDistillCap', " + iCap + ")"},
		{"读回落回默认（归并长度）", read, "num('alCfgDistillMax', " + iMax + ")"},
		{"读回的下限判据", read, "dc < " + iFloor + " ? " + iChunk + " : dc"},
		{"卡片那一行（段预算）", card, "cc2.chunkChars >= " + iFloor + " ? cc2.chunkChars : " + iChunk},
		{"卡片那一行（段数）", card, "cc2.maxChunks > 0 ? cc2.maxChunks : " + iCap},
		{"卡片那一行（归并长度）", card, "cc2.maxChars > 0 ? cc2.maxChars : " + iMax},
	}
	for _, c := range cases {
		if !strings.Contains(c.src, c.needle) {
			t.Errorf("%s 与后端常量分叉了：那一处找不到 %q（改了 Go 常量必须同批改配置 Tab / 读回 / 卡片三处）",
				c.where, c.needle)
		}
	}
	// 下限判据的形状本身也要钉住：把它换成「直接发 dc」，上面的数字对照全绿但兜底没了。
	if !strings.Contains(read, "o.chunkChars = dc < ") {
		t.Fatal("读回分支的段预算兜底不再是 o.chunkChars = dc < … ? … : dc 这个形状，上面的下限对照失效")
	}
}

// TestStaticCompressReportKeysAndTerminalPaths 报告键齐全，且每条「交东西出去」的收尾都过同一个 done。
//
// 这条钉的是本节点最容易静默失效的一点：退回原文那两条路径（归并失败、压完变大）如果只 MarkDone
// 不落 response_json，面板上就只剩「原文原样出去」，用户与排查者都看不见 blocked 的原因。
func TestStaticCompressReportKeysAndTerminalPaths(t *testing.T) {
	goSrc := readGo(t, "../loop/nodes/compress.go")
	body := regexp.MustCompile(`(?s)func \(e \*CompressExecutor\) Execute\(.*?\n\}`).FindString(goSrc)
	if body == "" {
		t.Fatal("未定位到 CompressExecutor.Execute")
	}

	var written []string
	for _, m := range regexp.MustCompile(`report\["(\w+)"\]`).FindAllStringSubmatch(body, -1) {
		written = append(written, m[1])
	}
	// 初始化那份 map 里的键同样是报告的一部分（从字面量抽，别手抄一份清单当对照）。
	if lit := regexp.MustCompile(`(?s)report := map\[string\]any\{(.*?)\n\t\}`).FindStringSubmatch(body); lit != nil {
		for _, m := range regexp.MustCompile(`"(\w+)":`).FindAllStringSubmatch(lit[1], -1) {
			written = append(written, m[1])
		}
	}
	eqSet(t, "Execute 写进报告的键", written,
		[]string{"blocked", "blocked", "claimChars", "degraded", "raw", "skipped", "toChars",
			"chunkChars", "maxChunks", "maxChars", "fromChars", "blocks"})

	// 三条「没压 / 少压」的取值必须真的写出来（值比键更容易被改掉而无人察觉）。
	for _, v := range []string{"fits_in_one_block", "reduce_failed", "not_shorter"} {
		if !strings.Contains(body, `"`+v+`"`) {
			t.Fatalf("报告里没有取值 %q：那一条失效路径就只剩下猜", v)
		}
	}

	// 收尾漏斗唯一：除了「上游本来就是空的」那一条，四条 passed 出口都必须走 done()。
	if n := strings.Count(body, "return done("); n != 4 {
		t.Fatalf("passed 出口走 done() 的有 %d 处（期望 4：单段透传/归并失败/压完变大/成功）——"+
			"少一处就是某条路径不落读数，面板看不见为什么没压", n)
	}
	if n := strings.Count(body, "ctx.MarkDone("); n != 2 {
		t.Fatalf("MarkDone 出现 %d 处（期望 2：done 内部一处 + 空输入一处）：又多出一处绕开报告的收尾", n)
	}
	if n := regexp.MustCompile(`(?m)^\t\tctx\.MarkDone\(last\)$`).FindAllString(body, -1); len(n) != 1 {
		t.Fatalf("裸 ctx.MarkDone(last) 有 %d 处（只允许空输入那一条）", len(n))
	}
}

// TestStaticCompressDoesNotJoinCompactFamily 钉住 2026-10 那条裁定：分层压缩是**新能力**，不是撤销 #177。
//
// #177 删掉的是那个叫 compact 的独立压缩节点，把「上下文压缩」并进了 7 类调模型的节点。新节点走的是
// 另一条路（自己切段、自己烧调用），既不读也不写那一族配置。哪天有人把它塞进 AL_COMPACT_TYPES，
// 面板会给它挂一节根本不生效的压缩段，而 static_compact_contract_test.go 那族清单会替这个错误背书。
func TestStaticCompressDoesNotJoinCompactFamily(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	list := regexp.MustCompile(`var AL_COMPACT_TYPES = \[([^\]]*)\]`).FindStringSubmatch(al)
	if list == nil {
		t.Fatal("未定位到 AL_COMPACT_TYPES（改名后本条对照失明）")
	}
	if strings.Contains(list[1], "'compress'") {
		t.Fatal("compress 被加进了 AL_COMPACT_TYPES：本节点不读上下文压缩那一族配置，挂了就是假旋钮")
	}
	if strings.Contains(readGo(t, "../loop/nodes/compress.go"), "newNodeCompactionTrace") {
		t.Fatal("compress.go 调了 newNodeCompactionTrace：分层压缩不该套用模型节点那套上下文压缩通路")
	}
	// 退役键 compact 仍然只能待在退役清单里，别和新的 compress 混为一谈。
	if strings.Contains(al, "'compact'") {
		t.Fatal("agentloop.js 里又出现了退役类型 compact")
	}
}
