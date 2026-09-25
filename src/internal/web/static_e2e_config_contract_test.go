package web

// E2E 节点「配置」Tab 三个旋钮的跨语言围栏 + alSelectField 空值孪生项守卫 +
// 节点帮助 e2e 小节的陈旧形状围栏。
//
// 为什么单独成文（与 static_compact_contract_test.go 同一分层逻辑）：这三条钉的都是
// 「面板填了 → 执行器真读」这一条链，而不是压缩口径；e2e 曾因文案让用户去调
// maxIterations、面板上却没有输入而烧真金白银（见 e2e.go 强制收敛 SkipReason 那句）。

import (
	"regexp"
	"strings"
	"testing"
)

// jsFnRange 抽出顶层缩进两格的前端函数体（split 分片拼接后仍是这个缩进惯例）。
func jsFnRange(t *testing.T, src, name string) string {
	t.Helper()
	body := regexp.MustCompile(`(?s)function\s+` + regexp.QuoteMeta(name) + `\(.*?\n  \}`).FindString(src)
	if body == "" {
		t.Fatalf("前端未定位到函数 %s（改名或换缩进需同步本测试）", name)
	}
	return body
}

// jsBranchBody 抽出 if/else-if 链里 `t === '<typ>'` 的那一段分支体（两种写法都认）。
func jsBranchBody(t *testing.T, fnBody, typ string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)(?:else )?if \(t === '` + regexp.QuoteMeta(typ) + `'\) \{(.*?)(\n    \}|\n  \})`)
	m := re.FindStringSubmatch(fnBody)
	if m == nil {
		t.Fatalf("函数体里未找到 t === '%s' 分支（该类型从读回链上掉下来 = 面板填了不落库）", typ)
	}
	return m[1]
}

// TestStaticE2EPanelKeysMatchExecutorConsumption E2E「配置」Tab 写入 workConfig 的键，
// 必须与 e2e.go 两个取值函数实际反序列化的键一一对应。
//
// 判据两侧都从源码抽，不在测试里手抄清单：前端多发一个键 = 假旋钮（填了没人读），
// 后端多读一个键 = 永远没人配的暗参数——两个方向都只在运行期暴露。
func TestStaticE2EPanelKeysMatchExecutorConsumption(t *testing.T) {
	read := jsBranchBody(t, jsFnRange(t, readStatic(t, "agentloop.js"), "alReadNodeConfig"), "e2e")
	var panel []string
	for _, m := range regexp.MustCompile(`o\.(\w+) = `).FindAllStringSubmatch(read, -1) {
		panel = append(panel, m[1])
	}
	if len(panel) == 0 {
		t.Fatal("alReadNodeConfig 的 e2e 分支没写任何 workConfig 键（读回链断了）")
	}
	// 读回必须按元素 id 取值：id 与「配置」Tab 里的输入一一对不上，读回就是永远空的假链。
	for _, id := range []string{"alCfgE2EMaxIter", "alCfgE2ETimeoutMs"} {
		if !strings.Contains(read, "val(m, '"+id+"')") {
			t.Fatalf("e2e 读回分支没有从 %s 取值（面板改了 id 而读回还用旧名 = 填了不落库）", id)
		}
	}

	goSrc := readGo(t, "../loop/nodes/e2e.go")
	var consumed []string
	for _, fn := range []string{"e2eMaxIterations", "e2eSpecTimeoutMs"} {
		body := regexp.MustCompile(`(?s)func ` + fn + `\(.*?\n\}`).FindString(goSrc)
		if body == "" {
			t.Fatalf("未定位到 Go 侧 %s（改名需同步本测试）", fn)
		}
		for _, m := range regexp.MustCompile(`json:"(\w+)"`).FindAllStringSubmatch(body, -1) {
			consumed = append(consumed, m[1])
		}
	}
	eqSet(t, "E2E 面板键 ↔ e2e.go 消费键", panel, consumed)

	// passScore 不走 workConfig 而是节点的独立列：保存路径必须为 e2e 发它，
	// Go 侧两条判定路径必须读它（applyPassScore）。
	save := readStatic(t, "agentloop.js")
	if regexp.MustCompile(`payload\.passScore = parseInt\(val\(m, 'alCfgE2EPassScore'\)`).FindString(save) == "" {
		t.Fatal("保存路径没有为 e2e 发 passScore：分数线输入框成了摆设")
	}
	if n := strings.Count(goSrc, "applyPassScore(ctx.Node, j)"); n < 2 {
		t.Fatalf("e2e.go 只有 %d 处 applyPassScore（两条判定路径都应过阈值，少一处 = 另一条路径的分数线不生效）", n)
	}
}

// TestStaticE2EConfigTabHasAllThreeKnobs 面板侧必须真有这三个输入：
// 强制收敛文案让用户「提高节点 maxIterations 配置」，面板却没有那一格，就是本测试要拦的假旋钮。
func TestStaticE2EConfigTabHasAllThreeKnobs(t *testing.T) {
	tab := jsBranchBody(t, jsFnRange(t, readStatic(t, "agentloop.js"), "alNodeConfigTab"), "e2e")
	var ids []string
	for _, m := range regexp.MustCompile(`alNumberField\('(\w+)'`).FindAllStringSubmatch(tab, -1) {
		ids = append(ids, m[1])
	}
	// 精确集合比对：Contains 挡不住「加后缀改名」这类变异（旧名仍是新名的前缀）。
	eqSet(t, "e2e「配置」Tab 输入 id", ids, []string{"alCfgE2EMaxIter", "alCfgE2ETimeoutMs", "alCfgE2EPassScore"})
}

// TestStaticSelectFieldNoTwinBlankOption alSelectField 的占位项必须有空值守卫。
//
// 曾经的失效形状：选项表里已含 value '' 的一项，调用方又传 placeholder → 下拉里出现两个
// 「（不指定）」，current 为空时两项同时 selected。守卫按整类给（判据在函数内部），
// 新增调用点无论带不带 placeholder 都不会再长出孪生项。
func TestStaticSelectFieldNoTwinBlankOption(t *testing.T) {
	body := jsFnRange(t, readStatic(t, "agentloop.js"), "alSelectField")
	if !strings.Contains(body, "hasBlank") {
		t.Fatal("alSelectField 的空值孪生守卫（hasBlank）不在了：带 value '' 选项表的调用点会长出两个占位项")
	}
	if regexp.MustCompile(`if \(placeholder !== undefined && !hasBlank\) html \+= '<option value=""`).FindString(body) == "" {
		t.Fatal("alSelectField 的占位项插入条件没有同时校验 placeholder 与 !hasBlank")
	}
}

// TestStaticNodeHelpE2ENoStaleEvalShape 节点帮助的 e2e 小节不得再声称「独立 eval 会话」。
//
// 与 app.js 里同款围栏（static_contract_test.go 的 e2e 小节标题检查）对齐到 agentloop.js：
// 2026-09-22 拆掉节点内循环后 ask 阶段走主会话、工具交画布执行；帮助 Tab 说旧形状，
// 用户就会在轨迹里找不到「E2E 节点自己执行工具」这一步而下意识怀疑运行坏了。
func TestStaticNodeHelpE2ENoStaleEvalShape(t *testing.T) {
	src := readStatic(t, "agentloop.js")
	block := regexp.MustCompile(`(?s)e2e: \{.*?\n    \}`).FindString(src)
	if block == "" {
		t.Fatal("未定位到 NODE_HELP 的 e2e 小节")
	}
	for _, stale := range []string{"独立 eval 会话", "eval-{runId}-{nodeId}", "在独立临时会话"} {
		if strings.Contains(block, stale) {
			t.Fatalf("节点帮助 e2e 小节又出现陈旧形状 %q：ask 阶段走主会话，工具由画布 [执行工具] 节点执行", stale)
		}
	}
	if !strings.Contains(block, "主会话") {
		t.Fatal("节点帮助 e2e 小节没提「主会话」：改回独立会话或被整段删薄都应响")
	}
}
