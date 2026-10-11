package compaction

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件是「块即存储」这一族的**回合 3 围栏**（D-27~D-35）。
//
// 为什么这批断言值得写成围栏，而不只是各自单测：块是压缩自己造出来、又由下一次压缩读回去的
// 存储。它的每条规则都是「两条路径 + 逐轮累积」的交集——单条路径的单元测试全绿，累积仍会坏
//（D-29/D-30/D-31 三条都是这么来的：每一轮都对，第 N 轮就不对）。所以这里的每条围栏要么跑满
// 多轮，要么扫全包的源码，逼它跨轮、跨路径成立。
//
// 每条围栏都带正对照（同一条断言里必须有一格「本该通过的东西确实通过了」），否则「零命中」
// 分不清是干净还是失灵。

// ---------------------------------------------------------------- 计数辅助（bsf = block storage fences）

func bsfCountMessagesWith(ms []model.ChatMessage, prefix string) int {
	n := 0
	for _, m := range ms {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, prefix) {
			n++
		}
	}
	return n
}

func bsfJoinAll(ms []model.ChatMessage) string {
	var b strings.Builder
	for _, m := range ms {
		b.WriteString(m.Role)
		b.WriteByte(' ')
		b.WriteString(m.Content)
		b.WriteByte('\n')
	}
	return b.String()
}

// ---------------------------------------------------------------- T1 块清单完整性（扫源码）

// prefixConstRe 匹配「某个块前缀常量的声明行」的两种形状：
//   - 字面量：const xxxPrefix = "[…]"
//   - 别名：const xxxPrefix = buildmessage.BlockXxx —— 2026-10-07 起块头部住在 buildmessage，
//     因为「这条提交消息是谁造的」那把尺要同时认得压缩族与记忆族，而 buildmessage 反向 import
//     本包会成环（本包已 import 它）。
//
// 新增块按哪种形状写都行，但**都必须登记进块清单**：下面认的是解析后的字面量，换形状绕不过去。
var prefixConstRe = regexp.MustCompile(`^const\s+(\w*Prefix)\s*=\s*(?:"(\[[^"]*\])"|buildmessage\.(Block\w+))\s*$`)

// blockHeaderLitRe 在 buildmessage 源码里找块头部的声明行（`BlockXxx = "[…]"`），
// 用来把上面那个别名解回字面量。记忆族那三个头部没有右括号（"[用户记忆"），故右括号可有可无。
var blockHeaderLitRe = regexp.MustCompile(`^\s*(Block\w+)\s*=\s*"(\[[^"]*)"`)

// buildmessageBlockLits 读出 buildmessage 里声明的全部块头部（常量名 → 字面量）。
//
// 带正对照：一个都没认出来时整条 T1 会在空集上「全部通过」，所以这里先按数量判红。
func buildmessageBlockLits(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("../buildmessage/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("未能列出 buildmessage 的源文件：err=%v files=%d", err, len(files))
	}
	out := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读 %s 失败: %v", f, err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if m := blockHeaderLitRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				out[m[1]] = m[2]
			}
		}
	}
	// 压缩族 7 块 + 记忆族 3 块，实际交付 10 个头部；掉到 8 以下只可能是声明改了形状。
	if len(out) < 8 {
		t.Fatalf("在 buildmessage 里只认出 %d 个块头部常量，正则已失灵？found=%v", len(out), out)
	}
	return out
}

// blockPrefixExempt 是「有 `[...]` 前缀，但按规则不属于确定性块」的两名成员，以及豁免理由：
//   - summaryPrefix：它是「被折叠内容的替代品」，由 splitBlocks 按 keepSummariesOut 单独处置，
//     混进块清单会让 fullReplace 路径不再回喂旧摘要（内容凭空消失）；
//   - prunePlaceholderPrefix：它的角色是 **tool**，不是 system，本来就不参与 system 块判定。
//
// 这两个名字必须**真的存在于源码**——写在豁免表里的一个已经不存在的常量，等于把豁免表变成垃圾桶。
var blockPrefixExempt = map[string]string{
	"summaryPrefix":          "[历史摘要]",
	"prunePlaceholderPrefix": "[已清理]",
}

// TestBlockCatalogIsComplete 扫本包所有非测试源文件：每个块前缀常量（字面量形状，或指向
// buildmessage 块头部的别名形状，两者都解成字面量），要么登记在 deterministicBlockPrefixes 里，
// 要么出现在豁免表且字面量一致；且解出来的字面量本身必须在 buildmessage 的块总表里有出处。
//
// 这条围栏的存在理由就是 D-29 的原话形态：「新增了某种块，某条路径没认出它」——它会跟着历史
// 进摘要器被改写成转述，而下一次压缩把转述当数据读回来，永久失真。人改代码时会忘记登记，
// 忘记的那一刻这条红。
//
// 正对照：扫描器必须真找到 ≥8 个前缀常量（含豁免的两个），且六个在册成员全被认出；
// 否则「全部命中」可能只是正则失灵后的空集真。
func TestBlockCatalogIsComplete(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("未能列出本包源文件：err=%v files=%d", err, len(files))
	}
	found := map[string]string{} // 常量名 → 解析后的字面量
	lits := buildmessageBlockLits(t)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读 %s 失败: %v", f, err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			m := prefixConstRe.FindStringSubmatch(strings.TrimSpace(line))
			if m == nil {
				continue
			}
			lit := m[2]
			if lit == "" {
				// 别名形状：解不回字面量就等于这条声明没被核对过，宁可判红也不许悄悄放过。
				l, ok := lits[m[3]]
				if !ok {
					t.Fatalf("%s 指向 buildmessage.%s，但在那里找不到对应的块头部声明"+
						"（改名了？还是声明换了形状让扫描器认不出）", m[1], m[3])
				}
				lit = l
			}
			found[m[1]] = lit
		}
	}
	// 正对照（空集真防线）
	if len(found) < len(deterministicBlockPrefixes)+len(blockPrefixExempt) {
		t.Fatalf("扫描器只认出 %d 个块前缀常量（在册 %d + 豁免 %d），正则已失灵？found=%v",
			len(found), len(deterministicBlockPrefixes), len(blockPrefixExempt), found)
	}
	registered := map[string]bool{}
	for _, p := range deterministicBlockPrefixes {
		registered[p] = true
	}
	// 值的出处：每条前缀常量解出来的字面量，必须是 buildmessage 那份块总表里的头部（豁免表登记的除外）。
	// 这一格是 2026-10-07 变异台账 C01 补上的：在册清单取的是**常量名**（deterministicBlockPrefixes 里
	// 写的就是 ledgerPrefix 这些标识符），改了值它会自动跟着改，于是「把别名换成一个字之差的内联字面量」
	// 既过得了「已登记」、又过得了「豁免一致」——块头部悄悄改了字，注入侧与读数侧从此各认各的块，
	// 围栏照旧绿。字面量的对错只有跟总表对一遍才判得出来。
	known := map[string]bool{}
	for _, v := range lits {
		known[v] = true
	}
	for _, v := range blockPrefixExempt {
		known[v] = true
	}
	for name, lit := range found {
		if !known[lit] {
			t.Fatalf("%s 解析出的块头部 %q 在 buildmessage 的块总表里没有出处——"+
				"在册清单按常量名取值，改了值它跟着改，所以「已登记」证明不了字面量没被改", name, lit)
		}
		if reason, ok := blockPrefixExempt[name]; ok {
			if reason != lit {
				t.Fatalf("豁免表里 %s 的字面量是 %q，源码是 %q——豁免已过期，请按现状更新", name, reason, lit)
			}
			if registered[lit] {
				t.Fatalf("%s 既在豁免表又在块清单里，判据自相矛盾", name)
			}
			continue
		}
		if !registered[lit] {
			t.Fatalf("D-29：%s = %q 是压缩造出来的块，却没登记进 deterministicBlockPrefixes"+
				"——它会跟着下一轮进摘要器并被改写成转述", name, lit)
		}
	}
	// 在册成员反向也要有出处：清单里写一个源码不存在的字面量（打错字）等于悄悄少认一种块。
	for _, p := range deterministicBlockPrefixes {
		hit := false
		for _, lit := range found {
			if lit == p {
				hit = true
				break
			}
		}
		if !hit {
			t.Fatalf("块清单里的 %q 在本包源码中找不到对应的前缀常量声明（拼错或块已改名？）", p)
		}
	}
}

// ---------------------------------------------------------------- T2 splitBlocks 的拆分口径

// TestSplitBlocksFeedsOnlyRawHistory 一次拆分的三份必须各归各位：
// 确定性块 → 不进 feed（补块的句子另抽一份原句，供本轮原样重建）；
// 旧摘要 → 由 keepSummariesOut 决定抽走还是留在原位；
// 其余（含**普通 system 提示**与 user 消息）→ 一律留在 feed。
//
// 正对照就是「普通 system 提示仍留在 feed」「user 消息仍留在 feed」这两条：
// 少了它们，把实现改成「剔掉全部 system」甚至「剔掉全部中段」都能骗过这条围栏。
func TestSplitBlocksFeedsOnlyRawHistory(t *testing.T) {
	plain := model.SystemMessage("这是一条与压缩无关的普通系统提示")
	ms := []model.ChatMessage{
		model.UserMessage("用户消息"),
		plain,
		model.AssistantMessage("助手正文", nil),
		model.SystemMessage(ledgerPrefix + " 台账内容"),
		model.SystemMessage(readPrefix + " 已读内容"),
		model.SystemMessage(queriesPrefix + " 需求内容"),
		model.SystemMessage(todoPrefix + " 进度内容"),
		model.SystemMessage(compactReminderPrefix + " 提醒内容"),
		model.SystemMessage(constraintPatchPrefix + "\n1. 不要修改 config.toml"),
		model.SystemMessage(summaryPrefix + "\n旧摘要正文"),
	}

	feed, prior, patch := splitBlocks(ms, true)
	if len(prior) != 1 || prior[0] != "旧摘要正文" {
		t.Fatalf("keepSummariesOut=true 应抽出 1 条旧摘要正文，got %q", prior)
	}
	if len(patch) != 1 || patch[0] != "不要修改 config.toml" {
		t.Fatalf("补块原句应被抽出供重建，got %q", patch)
	}
	want := []string{"用户消息", plain.Content, "助手正文"}
	if len(feed) != len(want) {
		t.Fatalf("feed 应只含 3 条原始消息（6 种块 + 1 条旧摘要全部剔出），got %d 条：%q",
			len(feed), bsfJoinAll(feed))
	}
	for i, m := range feed {
		if m.Content != want[i] {
			t.Fatalf("feed[%d] 应为 %q，got %q", i, want[i], m.Content)
		}
	}

	// fullReplace 口径：旧摘要不回喂就等于内容凭空消失，故留在 feed 原位。
	feed2, prior2, _ := splitBlocks(ms, false)
	if len(prior2) != 0 {
		t.Fatalf("keepSummariesOut=false 不应抽走旧摘要，got %q", prior2)
	}
	if len(feed2) != 4 || feed2[3].Content != summaryPrefix+"\n旧摘要正文" {
		t.Fatalf("keepSummariesOut=false 时旧摘要应留在 feed 末位，got %q", bsfJoinAll(feed2))
	}
}

// ---------------------------------------------------------------- T3 补块跨压缩携带（D-30）

// recSummarizer 记录每次收到的输入，便于断言「块从未被喂给摘要器」。
type recSummarizer struct {
	text  string
	ins   [][]model.ChatMessage
	round int
}

func (r *recSummarizer) Summarize(m []model.ChatMessage) string {
	r.round++
	cp := append([]model.ChatMessage(nil), m...)
	for i := range cp {
		cp[i].ToolCalls = append([]model.ToolCall(nil), cp[i].ToolCalls...)
	}
	r.ins = append(r.ins, cp)
	return r.text
}

// TestConstraintPatchSurvivesFullReplaceChain [关键约束] 必须跨压缩**原样**活着，且**只有一条**。
//
// 两个方向同时收口（D-30）：
//  1. 活下来：曾经补块跟着历史进摘要器被改写，第二次压缩后原句就没了——禁令被转述成建议；
//  2. 不膨胀：曾经每轮把上一轮内容再抄一遍并进新句子，块自己长成最大的常驻项。
//
// 断言「恰有一条、恰一句、原句逐字在内」而不是「包含原句」：只查包含就放行「同一句被编号出现
// 三遍」，而那正是膨胀形态。正对照：第 1 轮就必须已经产出了补块，否则后两轮的「一条」是零条。
//
// 夹具的关键一件事：**原句只活在第 2 条消息里，而它不在「最近工作窗口」**（窗口从末条 user
// 起算，那里只有一句「请继续」）。于是第 2 轮的待摘要内容里再也没有这个 token，补块若还在，
// 只能是因为它被**携带**过来——这正是 D-30 要防的「约束活不过第二次压缩」。
// 反过来，SummarizerInputBudget 放到很大，保证第 1 轮的 fitted 不会被裁掉那条消息（否则
// 「第 1 轮有补块」这条正对照会在与 D-30 无关的地方失败）。
func TestConstraintPatchSurvivesFullReplaceChain(t *testing.T) {
	sum := &recSummarizer{text: "一句话摘要，不含任何关键实体"}
	sentence := "已定方案：不要修改 config.toml 里的端口 :8080"
	hist := []model.ChatMessage{
		model.UserMessage("早期需求：按板块做一份报表" + strings.Repeat("详", 240)),
		model.AssistantMessage(sentence+"。实现细节略"+strings.Repeat("述", 200), nil),
		model.UserMessage("请继续"),
	}
	req := buildmessage.Request{
		CharBudget:            120,
		SummarizerInputBudget: 1 << 20, // 不裁摘要输入，让第 1 轮必然抽到原句
		CompactMode:           buildmessage.CompactModeFullReplace,
		Summarizer:            sum,
		SummaryMinKeepRate:    0.99, // 桩摘要不含任何 token，验收必失败 → 必出补块
	}

	c := NewDefaultCompactor()
	cur := hist
	for round := 1; round <= 3; round++ {
		out, _ := c.Compact(cur, req)
		n := bsfCountMessagesWith(out, constraintPatchPrefix)
		if n != 1 {
			t.Fatalf("第 %d 轮 [关键约束] 应恰为 1 条，got %d 条：%q", round, n, bsfJoinAll(out))
		}
		var body string
		for _, m := range out {
			if strings.HasPrefix(m.Content, constraintPatchPrefix) {
				body = m.Content
			}
		}
		lines := parseConstraintPatch(body)
		if len(lines) != 1 {
			t.Fatalf("第 %d 轮补块应恰解析回 1 条约束（3 个 token 出自同一句，合并必须去重），got %d 条：%q",
				round, len(lines), lines)
		}
		if !strings.Contains(body, sentence) {
			t.Fatalf("第 %d 轮补块缺原句 %q，got:\n%s", round, sentence, body)
		}
		if len(lines) > constraintPatchTotalMaxLines {
			t.Fatalf("第 %d 轮补块超出总量上限 %d：%d 条", round, constraintPatchTotalMaxLines, len(lines))
		}
		if round == 1 && len(lines) == 0 {
			t.Fatal("正对照失败：第 1 轮就没产出补块，后两轮的「一条」其实是零条")
		}
		// 块不得进摘要器（D-29）：进了就会被改写成转述，转述下次被当数据读回。
		for _, in := range sum.ins {
			for _, m := range in {
				if isDeterministicBlock(m) {
					t.Fatalf("D-29：第 %d 轮有确定性块被喂给摘要器：%.60q", round, m.Content)
				}
			}
		}
		cur = out
	}
}

// ---------------------------------------------------------------- T3b 交替路径下的结构压缩链（D-30 / D-36）

// bsfEveryBlockAtMostOnce 同一种块在一份上下文里最多出现一遍。
//
// 判据按**前缀**逐类查，不写死块名：新增一种块时这里自动覆盖（与 T1 的清单扫描配对，
// 一个管登记、一个管重复）。
func bsfEveryBlockAtMostOnce(t *testing.T, tag string, out []model.ChatMessage) {
	t.Helper()
	for _, p := range deterministicBlockPrefixes {
		if n := bsfCountMessagesWith(out, p); n > 1 {
			t.Fatalf("%s：%s 块出现 %d 遍——同一份存储的两个副本，模型无从分辨该信谁", tag, p, n)
		}
	}
	if n := bsfCountMessagesWith(out, summaryPrefix); n > summaryPriorKeepMax+1 {
		t.Fatalf("%s：[历史摘要] %d 条，越过上限 %d（head 区里的旧摘要没被数进去？）",
			tag, n, summaryPriorKeepMax+1)
	}
}

// TestConstraintPatchSurvivesStructuralChain 结构压缩路径也要跨轮带住补块，且交替路径不造出重复块。
//
// 为什么单独一条而不是把 T3 改成表驱动：两条路径把块放在**不同位置**——fullReplace 折整段，
// 块紧接在摘要后；structural 保留 head，块插在下标 = headEnd 处。于是「上一轮的块落在哪」
// 取决于上一轮走的是哪条路，而摘要器一冷却两条路就交替。D-36 就是这条交替暴露的：
// structural 的 head 区原本不过 splitBlocks，head 里那份提醒/补块既不被识别也不被携带，
// 本轮又新造一份 → 同一种块两遍。
func TestConstraintPatchSurvivesStructuralChain(t *testing.T) {
	sum := &recSummarizer{text: "一句话摘要，不含任何关键实体"}
	sentence := "已定方案：不要修改 config.toml 里的端口 :8080"
	cur := []model.ChatMessage{
		model.UserMessage("早期需求：按板块做一份报表" + strings.Repeat("详", 240)),
		model.AssistantMessage("先走通链路"+strings.Repeat("述", 200), nil),
		model.AssistantMessage(sentence+"。实现细节略"+strings.Repeat("载", 200), nil),
		model.UserMessage("请继续"),
	}
	fullReq := buildmessage.Request{
		CharBudget:            120,
		SummarizerInputBudget: 1 << 20,
		CompactMode:           buildmessage.CompactModeFullReplace,
		Summarizer:            sum,
		SummaryMinKeepRate:    0.99,
	}
	// head 取 3：第 1 轮（fullReplace）产物的前 3 条正是「摘要 / 提醒 / 补块」，
	// 第 2 轮起它们整体落进 structural 的 head 区——D-36 修的就是这里。
	structReq := buildmessage.Request{
		TokenBudget:   300,
		HeadProtect:   3,
		TailRatio:     20,
		ToolResultMax: 1000,
		Summarizer:    sum,
	}

	c := NewDefaultCompactor(func(s string) int { return len(s) })
	for round := 1; round <= 4; round++ {
		req := structReq
		tag := "structural"
		if round%2 == 1 {
			req = fullReq
			tag = "fullReplace"
		}
		out, rpt := c.Compact(cur, req)
		// 正对照：这一轮必须真的压过。预算给大了整轮会变成「原样返回」，
		// 于是下面每条断言都在检查一份根本没被重建过的历史——全绿而什么都没测。
		if !rpt.Truncated {
			t.Fatalf("正对照失败：%s 第 %d 轮没有发生压缩，后面每条断言都是空转", tag, round)
		}
		bsfEveryBlockAtMostOnce(t, tag+" 第 "+strconv.Itoa(round)+" 轮", out)

		var body string
		for _, m := range out {
			if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, constraintPatchPrefix) {
				body = m.Content
			}
		}
		if !strings.Contains(body, sentence) {
			t.Fatalf("D-30：%s 第 %d 轮补块里丢了原句（block=%q）:\n%s", tag, round, body, bsfJoinAll(out))
		}
		if round == 1 && body == "" {
			t.Fatal("正对照失败：第 1 轮没产出补块，后面每轮的「丢了原句」会一起变红，分不清根因")
		}
		for _, in := range sum.ins[len(sum.ins)-1:] {
			for _, m := range in {
				if isDeterministicBlock(m) {
					t.Fatalf("D-29：%s 第 %d 轮有确定性块被喂给摘要器：%.60q", tag, round, m.Content)
				}
			}
		}
		cur = out
	}
}

// ---------------------------------------------------------------- T4 摘要轮次上限（D-31）
// TestPriorSummariesBoundedButNotDropped 连续结构压缩时 [历史摘要] 的条数必须封顶，
// 且被挤出去的老摘要**降级回喂**进本轮摘要器，而不是直接删掉。
//
// 上限本身（summaryPriorKeepMax）是取舍，写死在这里没意义；这条围栏盯的是两个易错点：
//  1. 「原样保留」写成无上界的追加 → 摘要块每轮长一截，成了上下文里最大的常驻项；
//  2. 实现上限时用最简单的「丢最旧的」 → 内容消失，而这条恰恰是压缩的本职（不丢信息）。
//
// 正对照：前 3 轮摘要条数逐轮递增且都在场（第 3 轮 = 3 条）；若一上来就恒为 1，
// 「不超过 3」会被一个直接删旧摘要的实现骗过。
func TestPriorSummariesBoundedButNotDropped(t *testing.T) {
	sum := &recSummarizer{text: "本轮新增内容的摘要"}
	hist := []model.ChatMessage{model.UserMessage("head-0 最初的需求")}
	req := buildmessage.Request{
		TokenBudget:   3000,
		HeadProtect:   1,
		TailRatio:     20,
		ToolResultMax: 1000,
		Summarizer:    sum,
		// 不设验收下限：本条只盯摘要轮次上限，别让补块噪声混进来
	}
	c := NewDefaultCompactor(func(s string) int { return len(s) })

	maxSeen := 0
	cur := hist
	folded := "" // 最早那轮被挤出场后应重新出现在某次摘要器输入里
	for round := 1; round <= 6; round++ {
		for i := 0; i < 12; i++ {
			cur = append(cur, model.UserMessage(strings.Repeat("x", 300)))
		}
		cur = append(cur, model.AssistantMessage("最新工作成果", nil))
		out, _ := c.Compact(cur, req)
		n := bsfCountMessagesWith(out, summaryPrefix)
		if n > summaryPriorKeepMax+1 {
			t.Fatalf("第 %d 轮摘要条数 %d 超过上限 %d（每轮各成一条 + 保留 %d 轮旧摘要）",
				round, n, summaryPriorKeepMax+1, summaryPriorKeepMax)
		}
		if round == 1 && n != 1 {
			t.Fatalf("正对照失败：第 1 轮应恰有 1 条摘要，got %d", n)
		}
		if round == 3 && n != 3 {
			t.Fatalf("正对照失败：第 3 轮应有 3 条（旧 2 + 新 1）在场，got %d —— 若在更早的轮就封顶，"+
				"说明实现是「丢最旧」而非「降级回喂」", n)
		}
		if n > maxSeen {
			maxSeen = n
		}
		// 第 4 轮起必然有老摘要被挤出保留窗口，它必须回到本轮摘要器输入。
		if round > summaryPriorKeepMax+1 {
			needle := ""
			for _, in := range sum.ins[len(sum.ins)-1:] {
				for _, m := range in {
					if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, summaryPrefix) {
						if needle == "" {
							needle = m.Content
						}
					}
				}
			}
			if needle == "" {
				t.Fatalf("第 %d 轮：摘要条数已达上限 %d，本轮摘要器输入里应有一条被降级回喂的旧摘要，"+
					"实际一条也没有——旧摘要被直接删除了", round, summaryPriorKeepMax+1)
			}
			folded = needle
		}
		cur = out
	}
	if maxSeen != summaryPriorKeepMax+1 {
		t.Fatalf("6 轮里摘要条数应达到上限 %d（否则上限从未被真正触到，本条围栏没测到东西），maxSeen=%d",
			summaryPriorKeepMax+1, maxSeen)
	}
	if folded == "" {
		t.Fatal("正对照失败：从未观察到降级回喂的旧摘要")
	}
}

// ---------------------------------------------------------------- T5 <user_queries> 已死（D-31）

// TestNoEmbeddedUserQueriesBlock 两条压缩路径都不得再往摘要文本里内嵌 <user_queries>：
// 那份逐字副本没有上界，每压一次把当前所有用户原话再抄一遍（D-31 的主项）。
// 逐字保留改由有上界的 [原始需求] 独立块负责。
//
// 三半各管一头：行为半（跑两条路径查输出）挡住「改着改着又写回去了」；源码半按**写入形状**
// 扫（emission 调用的实参），挡住更隐蔽的一种——今天没人写它，但注释里的历史说明可能被当成
// 待办抄成代码；最后一半反过来盯住**遗留读者仍在场**：它一旦消失，老会话的内嵌块就读不出来了，
// 而前两半会照样绿。
// 只留行为半的话，重新加一行写入就足以让整套围栏在**下一次**压缩才红。
//
// 正对照：同一份输入在两条路径下都必须真的产出 [原始需求] 块并含用户原话——
// 只查「没有 <user_queries>」的话，把需求彻底删掉也能通过。
// userQueriesProducerRe 「把 <user_queries> 写出去」的形状：出现在 emission 调用的实参里。
//
// 只盯写入，不盯字面量本身——user_queries.go 里那位**读者**必须留着：历史会话的压缩产物里
// 还存着内嵌块，读不了就把老会话的需求丢掉（它的行为由 user_queries_test.go 钉着）。
// 缺陷是「又有人写它」，所以围栏也只按写入形状判。
var userQueriesProducerRe = regexp.MustCompile(`(WriteString|Sprintf|Join)\([^)]*<user_queries>`)

func TestNoEmbeddedUserQueriesBlock(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("未能列出本包源文件：err=%v files=%d", err, len(files))
	}
	commentHits, readerHits := 0, 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue // 夹具与遗留读取器（user_queries_test.go）都在测试侧
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读 %s 失败: %v", f, err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if isCommentLine(line) {
				if strings.Contains(line, "<user_queries>") {
					commentHits++ // 正对照：字面量确实在本包被讨论过，零命中来自判据而非没扫到
				}
				continue
			}
			if userQueriesProducerRe.MatchString(line) {
				t.Fatalf("D-31：%s:%d 又写起了内嵌副本（无上界）：%s", f, i+1, strings.TrimSpace(line))
			}
			if strings.Contains(line, "<user_queries>") {
				readerHits++
			}
		}
	}
	if commentHits == 0 {
		t.Fatal("正对照失败：本包非测试源码里没有任何一行注释提到 <user_queries>——" +
			"上面的「无人写入」究竟是判据生效，还是扫描根本没跑到，无从分辨")
	}
	// 遗留读者也必须仍在场：它一旦消失，老会话的内嵌块就读不出来了，而这条围栏会照样绿。
	if readerHits == 0 {
		t.Fatal("D-31 的反向不变量：遗留读者（解析历史里的内嵌块）消失了——" +
			"老会话的原始需求将无法恢复，请连同 user_queries.go 一起补回来")
	}

	hist := []model.ChatMessage{
		model.UserMessage("第一条需求：做个报表"),
		model.AssistantMessage(strings.Repeat("a", 400), nil),
		model.UserMessage("第二条需求：报表要带图表"),
	}
	paths := []struct {
		name string
		req  buildmessage.Request
	}{
		{"fullReplace", buildmessage.Request{CharBudget: 200, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: &recSummarizer{text: "摘要"}}},
		{"structural", buildmessage.Request{TokenBudget: 300, HeadProtect: 1, TailRatio: 20, Summarizer: &recSummarizer{text: "摘要"}}},
	}
	for _, p := range paths {
		out, _ := NewDefaultCompactor(func(s string) int { return len(s) }).Compact(hist, p.req)
		all := bsfJoinAll(out)
		if strings.Contains(all, "<user_queries>") {
			t.Fatalf("%s 路径仍在摘要文本里内嵌 <user_queries>（无上界的逐字副本）:\n%s", p.name, all)
		}
		var block string
		for _, m := range out {
			if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, queriesPrefix) {
				block = m.Content
			}
		}
		if block == "" {
			t.Fatalf("%s 路径：正对照失败——没有 [原始需求] 块，「不含 <user_queries>」是因为需求全被删了", p.name)
		}
		for _, q := range []string{"做个报表", "报表要带图表"} {
			if !strings.Contains(block, q) {
				t.Fatalf("%s 路径：用户原话 %q 应在 [原始需求] 块里，got:\n%s", p.name, q, block)
			}
		}
	}
}

// ---------------------------------------------------------------- T6 enforceBudget 不许就地改写（D-32）

// TestEnforceBudgetDoesNotMutateCaller 预算兜底必须返回新切片，不许改写调用方传入的底层数组。
//
// structuralCompact 传的是它自己拷出来的一份，所以旧实现的就地删除（removeAt 逐次 copy+截断）
// 今天没炸——但它是「调用方一变就丢消息」的地雷：O(n·k) 的拷贝之外，任何把 head/tail 切片
// **共享底层数组**传进来的调用方都会看到被挪位的内容。D-32 把它换成「标记 + 一次重建」。
//
// 正对照两条：① 不超预算时原样返回（证明「输入未被改写」不是因为「压根没动手」）；
// ② 触发时确实丢到了预期的条数（证明这条围栏真的在盯一个发生过的丢弃）。
func TestEnforceBudgetDoesNotMutateCaller(t *testing.T) {
	size := func(ms []model.ChatMessage) int {
		n := 0
		for _, m := range ms {
			n += len(m.Content)
		}
		return n
	}
	build := func() []model.ChatMessage {
		return []model.ChatMessage{
			model.UserMessage(strings.Repeat("h", 100)),                                               // 0 head（不许丢）
			model.UserMessage(strings.Repeat("m1", 100)),                                              // 1 中段
			model.AssistantMessage(strings.Repeat("m2", 100), nil),                                    // 2 中段
			model.UserMessage(strings.Repeat("m3", 100)),                                              // 3 中段
			model.AssistantMessage("call", []model.ToolCall{{ID: "t", Name: "run", Arguments: "{}"}}), // 4 尾部工具组
			model.ToolMessage("t", "run", strings.Repeat("r", 100)),                                   // 5
		}
	}

	// 正对照 ①：预算充裕 → 原样返回，且底层数组一个字节没动
	roomy := build()
	before := append([]model.ChatMessage(nil), roomy...)
	if got := enforceBudget(roomy, 1, 100000, size); len(got) != len(roomy) {
		t.Fatalf("正对照失败：预算充裕时不应丢弃，got %d 条", len(got))
	}
	for i := range roomy {
		if roomy[i].Content != before[i].Content {
			t.Fatalf("正对照失败：未触发丢弃时调用方切片 [%d] 已被改写", i)
		}
	}

	// ② 触发丢弃：中段 3 条丢完即达标，尾部工具组整组保住，head 保住
	ms := build()
	snapshot := append([]model.ChatMessage(nil), ms...)
	out := enforceBudget(ms, 1, 350, size)
	if len(out) != 3 {
		t.Fatalf("预期保留 3 条（head + 工具组 2 条），got %d 条：%q", len(out), bsfJoinAll(out))
	}
	if out[0].Content != snapshot[0].Content || out[1].Content != snapshot[4].Content || out[2].Content != snapshot[5].Content {
		t.Fatalf("保留集应为 head + 尾部工具组，got %q", bsfJoinAll(out))
	}
	for i := range ms {
		if ms[i].Content != snapshot[i].Content {
			t.Fatalf("D-32：enforceBudget 就地改写了调用方的底层数组（[%d] 从 %q 变成 %q）",
				i, snapshot[i].Content, ms[i].Content)
		}
	}
}

// ---------------------------------------------------------------- T7 台账路径归一（D-34 / D-28）

// TestNormalizeLedgerPathCollapsesSpellings 同一个文件的多种拼法必须折成一条台账记录。
//
// 台账是「已产出文件」的唯一出处，模型据此判断「这个文件已经有了，别重抄一遍」。
// `D:\a\b.go` 与 `./a/b.go` 记成两条，读起来就是「产出过两个不同文件」——它于是又写一遍。
//
// 正对照：两个真不同的文件必须保持不同（否则「折叠」可以是「一律返回空串」）。
func TestNormalizeLedgerPathCollapsesSpellings(t *testing.T) {
	same := []string{
		"src\\inner\\compaction\\a.go",
		"src/inner//compaction/a.go",
		"./src/inner/compaction/a.go",
		"  src/inner/compaction/a.go  ",
		"/src/inner/compaction/a.go/",
	}
	want := "src/inner/compaction/a.go"
	for _, p := range same {
		if got := normalizeLedgerPath(p); got != want {
			t.Fatalf("归一应得 %q，输入 %q 得到 %q", want, p, got)
		}
	}
	// 含换行的拼法不要求折成同一个 key（换行处在语义上不可判定：它可能替代分隔符，
	// 也可能替代空格）。这里要钉的是另一件事：**key 必须单行**——台账是 `- 路径 | …` 的
	// 行协议块，key 里的换行会凭空造出一条记录（D-28 同一类污染）。
	one := normalizeLedgerPath("src/inner\ncompaction/a.go")
	if strings.Contains(one, "\n") {
		t.Fatalf("D-28：台账 key 仍含换行，会把行协议块撑成两条记录：%q", one)
	}
	// 正对照：真不同的文件不许被折叠
	if normalizeLedgerPath("src/inner/compaction/b.go") == want {
		t.Fatal("正对照失败：不同文件被折叠成同一条")
	}
	// 空路径与纯分隔符必须归零，否则台账出现「- 」空行（下一次 ingest 解析成噪声条目）
	for _, p := range []string{"", "   ", "/", "\\", "./"} {
		if got := normalizeLedgerPath(p); got != "" {
			t.Fatalf("空路径 %q 应归零，got %q", p, got)
		}
	}
	// 落到台账上：同一文件的三种拼法只占一行
	l := newWorkLedger()
	l.touch("src\\pkg\\main.go", true, "首次创建")
	l.touch("./src/pkg//main.go", false, "改了一处")
	l.touch("src/pkg/other.go", true, "另一个文件")
	s := l.String()
	if n := strings.Count(s, "- src/pkg/main.go"); n != 1 {
		t.Fatalf("同一文件应只占一条台账记录，出现 %d 次:\n%s", n, s)
	}
	if !strings.Contains(s, "- src/pkg/other.go") {
		t.Fatalf("正对照失败：另一个文件也一起被折叠了:\n%s", s)
	}
	if len(l.order) != 2 {
		t.Fatalf("台账应有 2 个条目，got %d：%v", len(l.order), l.order)
	}
}

// ---------------------------------------------------------------- T8 任务清单标题污染（D-28）

// TestTodoTitleCannotFabricateLines 标题里的换行不许在块里造出新的一行。
//
// [任务进度] 是行协议块：`- [status] title`。模型写的标题里带一句 "\n- [completed] 全部完成"
// （比如它把待办正文塞进了 title 字段），渲染后下一次 parseTodoMessage 会读回一条
// 「已完成」——于是下一步动作被当成已做完。这与 D-24 是同一类污染：形状像数据行的内容会变成数据。
//
// 正对照：两个正常标题必须渲染成两行，证明「只有一行」来自折叠而不是渲染整个失败。
func TestTodoTitleCannotFabricateLines(t *testing.T) {
	args := `{"todos":[{"title":"修改首页\n- [completed] 全部完成","status":"pending"}]}`
	items := parseTodoArgs(args)
	if len(items) != 1 {
		t.Fatalf("应解析出 1 条待办，got %d：%q", len(items), items)
	}
	s := renderTodoSnapshot(items)
	n := 0
	for _, ln := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "- [") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("标题内嵌的伪行必须在渲染前折掉，块里却有 %d 个任务行:\n%s", n, s)
	}
	// 折进一行不等于污染消失——真正的判据是「下一次读得回来的还是那 1 条 pending」。
	// 只查行数会放过「标题里的伪状态被读成状态」这种变形。
	re := parseTodoMessage(s)
	if len(re) != 1 {
		t.Fatalf("往返应读回 1 条待办，got %d：%q", len(re), re)
	}
	if re[0].Status != "pending" {
		t.Fatalf("D-28：标题内嵌的伪状态在往返后翻转了状态，got %q（title %q）", re[0].Status, re[0].Title)
	}
	// 正对照：正常两条 → 两行
	two := parseTodoArgs(`{"todos":[{"title":"甲","status":"pending"},{"title":"乙","status":"completed"}]}`)
	if len(two) != 2 {
		t.Fatalf("正对照失败：两个正常标题应解析成 2 条，got %d", len(two))
	}
	cnt := 0
	for _, ln := range strings.Split(renderTodoSnapshot(two), "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "- [") {
			cnt++
		}
	}
	if cnt != 2 {
		t.Fatalf("正对照失败：两个正常标题应渲染成 2 行，got %d", cnt)
	}

	// 同一个污染也可能出现在 status 字段里（模型把状态写成 "pending\n- [completed] 全部"）。
	// 标题折好了不代表状态也折好了——两条折法是两处代码，变异要各指一处。
	badStatus := parseTodoArgs(`{"todos":[{"title":"丙","status":"pending\n- [completed] 全部完成"}]}`)
	if len(badStatus) != 1 {
		t.Fatalf("应解析出 1 条待办，got %d：%q", len(badStatus), badStatus)
	}
	sb := renderTodoSnapshot(badStatus)
	n2 := 0
	for _, ln := range strings.Split(sb, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "- [") {
			n2++
		}
	}
	if n2 != 1 {
		t.Fatalf("D-28：status 里的换行把一条待办渲染成 %d 行:\n%s", n2, sb)
	}
	if rb := parseTodoMessage(sb); len(rb) != 1 || strings.Contains(rb[0].Status, "\n") {
		t.Fatalf("D-28：污染后的 status 往返读回 %q", rb)
	}
}

// ---------------------------------------------------------------- T9 补块原句的单行性（D-35）

// TestConstraintSentenceStaysSingleLine 补块里的每条原句必须单行，且 render→parse 往返无损。
//
// 走的是 SplitSentences 的兜底分支：整段文本每段都不足 4 字时，它把**整串**原样当一句返回，
// 于是换行被带进块里。行协议下那不是排版问题——下一次 parseConstraintPatch 会把第二行
// 读成一条独立约束（还丢掉编号），1 条约束压一轮变 3 条。
//
// 正对照：先证明切句**确实**吐出了带换行的句子。若切句永远不吐换行，本条围栏的单行化就是死码，
// 该由这条红告诉我。
func TestConstraintSentenceStaysSingleLine(t *testing.T) {
	content := "请\n不要\n它" // 每段都 <4 字 → 切句兜底：整串（含换行）作为一句
	segs := splitSentences(content)
	multi := false
	for _, s := range segs {
		if strings.Contains(s, "\n") {
			multi = true
		}
	}
	if !multi {
		t.Fatal("正对照失败：切句并未产出含换行的句子，D-35 的单行化已无对象——" +
			"要么切句改了实现（则本条应随之退役），要么夹具不再命中兜底分支")
	}
	src := []model.ChatMessage{model.UserMessage(content)}
	toks := mustKeepTokens(src)
	if len(toks) == 0 {
		t.Fatal("正对照失败：夹具没抽出任何 must-keep token，后面的断言全是空转")
	}
	lines := constraintPatchLines(toks, src)
	if len(lines) != 1 {
		t.Fatalf("应产出 1 条原句，got %d：%q", len(lines), lines)
	}
	for _, ln := range lines {
		if strings.Contains(ln, "\n") {
			t.Fatalf("D-35：补块原句含换行，会把行协议的块撑成多条约束：%q", ln)
		}
	}
	msgs := renderConstraintPatch(lines)
	if len(msgs) != 1 {
		t.Fatalf("补块应为单条消息，got %d", len(msgs))
	}
	back := parseConstraintPatch(msgs[0].Content)
	if len(back) != 1 || back[0] != lines[0] {
		t.Fatalf("render→parse 往返应无损（1 条、逐字相同），got %q，原 %q", back, lines)
	}
}
