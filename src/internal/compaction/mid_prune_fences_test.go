package compaction

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件钉住第三轮·回合 2 的六条修复（评审 D-21 ~ D-26）。
//
// 与 fit_clip_fences_test.go（回合 1）的分工：回合 1 管「喂给摘要器之前」的那段，
// 本文件管**另外三条出口**——确定性注入块（台账/需求）、第 3~4 级的就地改写（中段瘦身、prune）、
// 以及摘要验收补块。其中中段瘦身与 prune 的产物**就是发给模型的那份历史**，
// 所以这里的每条断言都按「真提交路径」的强度写。

// ------------------------------------------------------------ D-22：中段工具结果瘦身

func cjkRunes(n int) string { return strings.Repeat("中", n) }

// TestShrinkMid_CountsCharsNotBytes maxChars 的单位是「字符」（配置面板那一格明写），
// 判长就必须按字符。旧写法判 len()（字节）：一条 1200 字的中文结果在「保留 1500 字」下被整条抹掉。
func TestShrinkMid_CountsCharsNotBytes(t *testing.T) {
	content := cjkRunes(1200) // 1200 字 = 3600 字节
	middle := []model.ChatMessage{model.ToolMessage("c1", "read_file", content)}
	r := &buildmessage.Report{}
	shrinkToolResults(middle, 1500, r)

	if middle[0].Content != content {
		t.Fatalf("1200 字未超过 1500 字预算，不该被折叠，got %.60q…", middle[0].Content)
	}
	if r.ToolResultsShrunk != 0 {
		t.Fatalf("未超预算却记了瘦身数：%+v", r)
	}
}

// TestShrinkMid_KeepsFailureTail 超预算时折叠后**尾部仍在**：run_terminal_cmd 的失败原因在尾部，
// 旧实现把整条换成一句「结果已折叠」，等于在这条路径上默认制造了 R1 根因链。
func TestShrinkMid_KeepsFailureTail(t *testing.T) {
	content := strings.Repeat("构建输出行\n", 400) + "FAILED: 3 个测试不通过，error: 端口被拒绝\n"
	middle := []model.ChatMessage{model.ToolMessage("c1", "run_terminal_cmd", content)}
	shrinkToolResults(middle, 600, &buildmessage.Report{})

	got := middle[0].Content
	if strings.Contains(got, "结果已折叠") {
		t.Fatalf("仍在使用旧的「整条抹掉」写法，got %.80q", got)
	}
	if !strings.Contains(got, "FAILED: 3 个测试不通过") {
		t.Fatalf("折叠后必须保留尾部失败原因，got %.200q…%q", got, got[len(got)-80:])
	}
	if !strings.Contains(got, "原始共") {
		t.Fatalf("折叠必须自报原始规模（唯一截断口径自带），got %.120q", got)
	}
	if utf8.RuneCountInString(got) > 700 {
		t.Fatalf("折叠后应回到预算量级，实际 %d 字", utf8.RuneCountInString(got))
	}
}

// TestShrinkMid_UsesTheOneCanonicalTruncator 中段折叠必须与全项目唯一那份截断口径**逐字节相同**。
// 自己再写一遍「保头」逻辑就是第四份口径的开端（回合 1 的 D-12 家族正是这么长出来的）。
func TestShrinkMid_UsesTheOneCanonicalTruncator(t *testing.T) {
	for _, name := range []string{"read_file", "run_terminal_cmd", "grep", "unknown_tool"} {
		content := strings.Repeat("行内容 here is a line\n", 300)
		middle := []model.ChatMessage{model.ToolMessage("c1", name, content)}
		shrinkToolResults(middle, 800, &buildmessage.Report{})
		want := buildmessage.TruncateToolOutput(content, 800, buildmessage.ToolTruncateMode(name), 60)
		if middle[0].Content != want {
			t.Fatalf("%s 的折叠与规范截断器不一致：\ngot  %.160q\nwant %.160q", name, middle[0].Content, want)
		}
	}
}

// ------------------------------------------------------------ D-23：失败标记不得被窗口劈开

// TestPrune_ErrorSignalNeverSplitsAMarker 头尾窗口各自为政时，**起点落在窗口内、尾巴伸出窗口**
// 的标记两边都匹配不上（实测：长度 8300、标记位于 4201..4206 时旧实现返回 false），后果是第 2 级
// 把一条**失败**的结果换成占位符——不变量 3 在最该生效的长日志上有个 6~12 字节宽的洞。
// ASCII 标记同样会中，所以这不是 CJK 专属，是「窗口不重叠」专属。
//
// 口径要写准：修的是「凡起点落在头窗 4096 字节内（或终点落在尾窗内）的标记，必须完整可见」。
// 中段本来就看不到，那是既有的取舍（见下一条用例）。
func TestPrune_ErrorSignalNeverSplitsAMarker(t *testing.T) {
	total := 9000 // > 2×4096，确保走窗口分支
	if pruneMarkerSlackBytes != longestPruneMarkerLen()-1 {
		t.Fatalf("窗口重叠量必须是「最长标记字节数 − 1」的现算值，got %d（写死常数正是这个洞长期存在的原因）", pruneMarkerSlackBytes)
	}
	for _, marker := range []string{"no such file", "找不到", "error"} {
		n := len(marker)
		// 头窗：凡**起点落在头窗内、尾部伸出边界**的标记必须完整可见
		for start := pruneSignalWindowBytes - n + 1; start < pruneSignalWindowBytes; start++ {
			if start+n > total {
				continue
			}
			s := signalAt(total, start, marker)
			if !hasPruneErrorSignal(s) {
				t.Fatalf("标记 %q 起点 %d（落在头窗内、尾部伸出 %d 字节）未被识别", marker, start, start+n-pruneSignalWindowBytes)
			}
		}
		// 尾窗：凡**终点落进尾窗**（跨越 total-4096 这条边界）的标记必须完整可见
		boundary := total - pruneSignalWindowBytes
		for start := boundary - n + 1; start < boundary; start++ {
			if start < 0 {
				continue
			}
			s := signalAt(total, start, marker)
			if !hasPruneErrorSignal(s) {
				t.Fatalf("标记 %q 起点 %d 终点 %d（跨越尾窗边界 %d）未被识别", marker, start, start+n, boundary)
			}
		}
	}
}

// signalAt 构造一条长度恰为 total 字节、标记位于 start 的输出（填充全是 ASCII，偏移即字节数）。
func signalAt(total, start int, marker string) string {
	pre := strings.Repeat("x", start)
	rest := strings.Repeat("y", total-start-len(marker))
	return pre + marker + rest
}

// longestPruneMarkerLen 词表里最长标记的字节数（用例据此扫边界邻域，不写死常数）。
func longestPruneMarkerLen() int {
	m := 0
	for _, k := range pruneErrorMarkers {
		if len(k) > m {
			m = len(k)
		}
	}
	return m
}

// TestPrune_MiddleOfHugeOutputIsKnownBlindSpot 本函数**只看头尾两段**，中段是写在注释里的取舍。
// 这条用例断言的是「确实看不到」——它给那个取舍封口，别让围栏偷偷承诺更大的窗口
// （哪天真要扩窗口，这条会红，届时是改设计而不是顺手改断言）。
func TestPrune_MiddleOfHugeOutputIsKnownBlindSpot(t *testing.T) {
	total := 40000
	start := total/2 - 2000 // 离两个窗口都很远
	s := signalAt(total, start, "no such file")
	if hasPruneErrorSignal(s) {
		t.Fatalf("中段信号本该看不到（既有限制），用例需要同步改成新窗口口径")
	}
}

// ------------------------------------------------------------ D-26：收益闸 / 报告 / 文案同一个数

// pruneMeasure 跑一次「必然动手」的 prune，返回净值与毛值，供边界断言使用（不写死估算器常数）。
func pruneMeasure(t *testing.T, ms []model.ChatMessage) (net, gross, count int) {
	t.Helper()
	out, rep := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 100, MinGainTokens: 1})
	if !rep.Done {
		t.Fatalf("夹具应能触发清理，rep=%+v", rep)
	}
	phSum := 0
	for i, m := range out {
		if m.Role == model.RoleTool && strings.HasPrefix(m.Content, prunePlaceholderPrefix) {
			phSum += buildmessage.EstimateMessageTokens(m)
			count++
			gross += buildmessage.EstimateMessageTokens(ms[i])
		}
	}
	net = rep.GainTokens
	if net != gross-phSum {
		t.Fatalf("报告里的 GainTokens(%d) 应等于「原文实测 − 占位符实测」(%d)", net, gross-phSum)
	}
	return
}

// TestPrune_GateUsesRealPlaceholderCost 闸门用的必须是**实测净收益**。
// 旧写法在闸上猜每条占位符 200 token（实测远高），于是在净值明明低于防抖动线时照样动手。
func TestPrune_GateUsesRealPlaceholderCost(t *testing.T) {
	ms := pruneFixture(8, cjkRunes(1500))
	net, gross, count := pruneMeasure(t, ms)
	if count < 4 {
		t.Fatalf("夹具至少应有 %d 条被清理才谈得上边界，got %d", 4, count)
	}
	if net >= gross {
		t.Fatalf("净收益不该大于毛收益：net=%d gross=%d", net, gross)
	}
	// 阈值恰好等于净值 → 必须动手；比净值多 1 → 必须不动手。一个数都不写死。
	if _, rep := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 100, MinGainTokens: net}); !rep.Done {
		t.Fatalf("阈值=%d（等于净收益）时应当动手", net)
	}
	out, rep := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 100, MinGainTokens: net + 1})
	if rep.Done {
		t.Fatalf("阈值=%d 高于净收益却仍然动手（旧实现的 200 猜测就是这么越线的）", net+1)
	}
	for i := range ms {
		if out[i].Content != ms[i].Content {
			t.Fatalf("不动手时不得改动任何消息，第 %d 条被改", i)
		}
	}
	// 阳性对照：毛收益（旧闸门比的量）确实高于阈值 net+1，否则上面那条断言测的是「谁都不够」。
	if gross <= net+1 {
		t.Fatalf("夹具没有区分力：gross=%d net=%d", gross, net)
	}
}

// TestPrune_PlaceholderAdvertisesOnlyItsOwnSize 占位符不得再播报「本次共清理 N 条、释放约 M token」
// 那种按条数重复、且填的是没扣成本毛值的句子；它只描述自己这一条的原始规模，且规模按字符算。
func TestPrune_PlaceholderAdvertisesOnlyItsOwnSize(t *testing.T) {
	content := cjkRunes(1500) // 1500 字 = 4500 字节
	out, rep := PruneToolOutputs(pruneFixture(6, content), PruneOption{ProtectRecentTurns: 2, MinChars: 100, MinGainTokens: 1})
	if !rep.Done {
		t.Fatalf("应发生清理，rep=%+v", rep)
	}
	ph := toolContents(out)[0]
	if strings.Contains(ph, "本次共清理") || strings.Contains(ph, "释放约") {
		t.Fatalf("占位符仍在播报整批毛收益（每条重复一遍、且没扣占位符自身成本）：\n%s", ph)
	}
	if !strings.Contains(ph, "原始 1500 字符") {
		t.Fatalf("占位符自述的原始规模应按字符计（4500 是字节数）：\n%.160s", ph)
	}
}

// TestPrune_SkipsMessagesWhosePlaceholderIsLonger 净收益必须**逐条**判：
// 一条刚过 MinChars 的中文结果，换成「200 字预览 + 两行取回指引」的占位符反而更长。
// 旧实现只在整批层面用一个猜来的 200 判一次，这种条目照样被换掉——清理反噬。
//
// 夹具是混合的：只要有一批净赚的消息把总收益顶过门槛，闸门就放行，
// 于是「净亏损的那几条有没有被单独跳过」只能靠混合尺寸才能看出来（全亏损时总门槛自己就挡住了）。
func TestPrune_SkipsMessagesWhosePlaceholderIsLonger(t *testing.T) {
	long := cjkRunes(4000)  // 净赚
	short := cjkRunes(120)  // 过 MinChars，但占位符比原文更长 = 净亏
	ms := []model.ChatMessage{model.UserMessage("任务")}
	for i := 0; i < 6; i++ {
		id := "call-" + string(rune('a'+i))
		body := long
		if i >= 3 && i <= 5 {
			body = short
		}
		ms = append(ms, model.AssistantMessage("", []model.ToolCall{{ID: id, Name: "grep", Arguments: `{"pattern":"abc"}`}}))
		ms = append(ms, model.ToolMessage(id, "grep", body))
	}
	out, rep := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 100, MinGainTokens: 1000})
	if !rep.Done {
		t.Fatalf("第 1 条净赚 3000+ token，总额应过门槛，rep=%+v", rep)
	}
	cts := toolContents(out)
	if !strings.HasPrefix(cts[0], prunePlaceholderPrefix) {
		t.Fatalf("大块结果应被清理，got %.60q", cts[0])
	}
	for i := 3; i < 6; i++ {
		if cts[i] != short {
			t.Fatalf("第 %d 条换成占位符反而更长（净亏损），不该被清理：got %.60q", i+1, cts[i])
		}
	}
}

// ------------------------------------------------------------ D-21：台账计数不得随压缩上涨

// TestWorkLedger_CountDoesNotGrowAcrossCompressions 台账块与它所记录的写调用**会同时存在于历史里**
// （head/tail 都原样保留），旧实现先吸收块、再重扫调用，等于同一份证据记两遍：
// 实测同一次写入的 created 逐轮 = 1 / 2 / 3。
func TestWorkLedger_CountDoesNotGrowAcrossCompressions(t *testing.T) {
	evidence := []model.ChatMessage{
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "write_file", Arguments: `{"file_path":"a.html"}`}}),
		model.ToolMessage("c1", "write_file", "已创建 a.html，共 12 行。"),
		bigAssistant([]model.ToolCall{{ID: "c2", Name: "search_replace", Arguments: `{"file_path":"a.html"}`}}),
		model.ToolMessage("c2", "search_replace", "已更新 a.html。"),
	}
	cur := append([]model.ChatMessage{}, evidence...)
	for round := 1; round <= 4; round++ {
		l := buildWorkLedger(cur)
		it := l.items["a.html"]
		if it == nil {
			t.Fatalf("第 %d 轮应记到 a.html，items=%v", round, keysOf(l.items))
		}
		if it.created != 1 || it.edited != 1 {
			t.Fatalf("第 %d 轮 created=%d edited=%d：同一次写入不该每压一次各加一次（应恒为 1/1）", round, it.created, it.edited)
		}
		if round == 1 {
			// 阳性对照：夹具确实同时具备「块 + 可见证据」两个源，否则上面测的是空转。
			if s := l.String(); !strings.Contains(s, "新建 1 次") {
				t.Fatalf("第一轮台账就该写下「新建 1 次」，got %q", s)
			}
		}
		// 下一轮的历史 = 本轮产出的台账块（常驻） + 同一批证据
		cur = append([]model.ChatMessage{model.SystemMessage(l.String())}, evidence...)
	}
}

// TestWorkLedger_ReallyNewWriteStillIncrements 合并取 max 不是「冻结计数」：
// 历史里真多了一次写入，次数必须上涨。这条是上一条的对照组，防止有人用「只信块」来过 D-21。
func TestWorkLedger_ReallyNewWriteStillIncrements(t *testing.T) {
	block := model.SystemMessage(ledgerPrefix + " 已产出：\n- a.html | 新建 1 次 | 最近: 共 5 行\n")
	hist := []model.ChatMessage{
		block,
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "write_file", Arguments: `{"file_path":"a.html"}`}}),
		model.ToolMessage("c1", "write_file", "已创建 a.html，共 12 行。"),
		bigAssistant([]model.ToolCall{{ID: "c2", Name: "search_replace", Arguments: `{"file_path":"a.html"}`}}),
		model.ToolMessage("c2", "search_replace", "已更新 a.html。"),
	}
	l := buildWorkLedger(hist)
	it := l.items["a.html"]
	if it == nil {
		t.Fatalf("应记到 a.html")
	}
	if it.created != 1 {
		t.Fatalf("新建次数应停在 1（块与可见证据是同一件事），got %d", it.created)
	}
	if it.edited != 1 {
		t.Fatalf("本轮新增的 search_replace 应记为 1 次修改，got %d", it.edited)
	}
	// 注记取**当前历史里**那一条：块里那条（共 5 行）必然不比可见的写调用更新，回填它等于报旧账。
	if strings.Contains(it.note, "共 5 行") {
		t.Fatalf("块里的陈旧注记不得覆盖本轮可见结果，got %q", it.note)
	}
}

// TestWorkLedger_BlockOnlyPathSurvivesFirst 块里独有（其调用已从历史里消失）的路径必须照收，
// 且插到 order **最前**——它们必然更早，而「保头 = 主交付物」依赖这个顺序。
func TestWorkLedger_BlockOnlyPathSurvivesFirst(t *testing.T) {
	block := model.SystemMessage(ledgerPrefix + " 已产出：\n- main.html | 新建 2 次, 修改 5 次 | 最近: 共 858 行\n")
	hist := []model.ChatMessage{
		block,
		bigAssistant([]model.ToolCall{{ID: "c9", Name: "write_file", Arguments: `{"file_path":"late.html"}`}}),
	}
	l := buildWorkLedger(hist)
	it := l.items["main.html"]
	if it == nil {
		t.Fatalf("块里独有的路径必须跨压缩保留，items=%v", keysOf(l.items))
	}
	if it.created != 2 || it.edited != 5 {
		t.Fatalf("块里的计数应原样保留，got %+v", it)
	}
	if it.note != "共 858 行" {
		t.Fatalf("块里的注记应被吸收，got %q", it.note)
	}
	if len(l.order) == 0 || l.order[0] != "main.html" {
		t.Fatalf("更早（仅存在于块里）的路径应排在最前，order=%v", l.order)
	}
	if l.before != 1 {
		t.Fatalf("before 应记录「既有台账块里的路径数」= 1，got %d", l.before)
	}
}

// TestWorkLedger_ReadListNotDoubleCounted 已读清单同毛病：块里的路径不能再算一次。
// 读取次数虽然不渲染，但「同一份证据记两遍」这个错误不该只在一处修。
func TestWorkLedger_ReadListNotDoubleCounted(t *testing.T) {
	block := model.SystemMessage(readPrefix + " 已读：\n- a.go\n")
	hist := []model.ChatMessage{
		block,
		bigAssistant([]model.ToolCall{{ID: "r1", Name: "read_file", Arguments: `{"file_path":"a.go"}`}}),
		model.ToolMessage("r1", "read_file", "package compaction"),
	}
	l := buildWorkLedger(hist)
	if l.readItems["a.go"] != 1 {
		t.Fatalf("同一次读取不该因台账块而计成 %d 次", l.readItems["a.go"])
	}
	// 块里独有的已读路径也要保留，并排在清单最前
	hist2 := []model.ChatMessage{
		model.SystemMessage(readPrefix + " 已读：\n- old.go\n"),
		bigAssistant([]model.ToolCall{{ID: "r2", Name: "read_file", Arguments: `{"file_path":"new.go"}`}}),
	}
	l2 := buildWorkLedger(hist2)
	if l2.readItems["old.go"] != 1 || len(l2.readOrder) == 0 || l2.readOrder[0] != "old.go" {
		t.Fatalf("块里独有的已读路径应保留且排最前，reads=%v order=%v", l2.readItems, l2.readOrder)
	}
}

// ------------------------------------------------------------ D-24：需求块保头 + 保尾

// buildManyQueries 造 n 条各不相同的用户需求。
func buildManyQueries(n int) []model.ChatMessage {
	out := make([]model.ChatMessage, 0, n+1)
	out = append(out, model.SystemMessage("系统提示不参与"))
	for i := 0; i < n; i++ {
		out = append(out, model.UserMessage("需求" + itoaLocal(i)))
	}
	return out
}

// TestUserQueries_KeepsLatestWhenOverCap 旧实现是 out[:10]——只保最早 10 条，
// 于是第 11 轮之后那些**修正性约束**（「只要中文界面，不要英文按钮」）永久消失。
func TestUserQueries_KeepsLatestWhenOverCap(t *testing.T) {
	hist := buildManyQueries(12) // 需求0..需求11
	out := (&DefaultCompactor{}).attachUserQueries(hist, hist, nil)
	q := queriesText(out)
	if q == "" {
		t.Fatal("应注入 [原始需求] 块")
	}
	for _, want := range []string{"需求0", "需求11", "需求10", "需求7"} {
		if !strings.Contains(q, want) {
			t.Fatalf("块里应保留 %s（头 5 + 尾 5），got:\n%s", want, q)
		}
	}
	if strings.Contains(q, "需求6") {
		t.Fatalf("中缝那条本该被省略（省略位必须可验证），got:\n%s", q)
	}
	// 省略说明必须恰好一条，且位置在真正缺掉的那一段中间
	if n := strings.Count(q, "未列出"); n != 1 {
		t.Fatalf("省略说明应恰好 1 条，got %d 次:\n%s", n, q)
	}
	iHead, iOmit, iTail := strings.Index(q, "需求4"), strings.Index(q, "未列出"), strings.Index(q, "需求7")
	if !(iHead >= 0 && iOmit > iHead && iTail > iOmit) {
		t.Fatalf("省略说明应插在头部与尾部之间（head=%d omit=%d tail=%d）:\n%s", iHead, iOmit, iTail, q)
	}
}

// TestUserQueries_OmissionLineIsNotReIngested 省略说明**不能以 "- " 开头**：
// collectUserQueries 会把块里每条 `- ` 行当成一条需求回读，写成列表项等于凭空造出一条
// 用户从没提过的需求，并随压缩永存。
func TestUserQueries_OmissionLineIsNotReIngested(t *testing.T) {
	hist := buildManyQueries(12)
	out := (&DefaultCompactor{}).attachUserQueries(hist, hist, nil)
	q := queriesText(out)
	relaunched := collectUserQueries(out)
	for _, s := range relaunched {
		if strings.Contains(s, "未列出") || strings.Contains(s, "容量已满") {
			t.Fatalf("省略说明被当成需求回读了（下一次压缩它会「变成」一条用户需求）：%q\n块内容:\n%s", s, q)
		}
	}
	// 块本身的容量是 头5+尾5：写成 12 行就是「块随压缩无界增长」的开端
	lines := 0
	for _, ln := range strings.Split(q, "\n") {
		if strings.HasPrefix(ln, "- ") {
			lines++
		}
	}
	if lines != queriesHeadKeep+queriesTailKeep {
		t.Fatalf("12 条需求溢出后块里应恰好列出 %d 条（头 5 + 尾 5），got %d:\n%s", queriesHeadKeep+queriesTailKeep, lines, q)
	}
}

// ------------------------------------------------------------ D-25：补块只扫一遍历史

// TestConstraintPatch_ScansHistoryOnce 补块找原句必须是**一次扫描**取回全部 token 的首句，
// 并且找齐即停。旧实现对每个 missing token（最多 20 个）都把整份历史重切一遍句：
// 800 条 × 20 = 16,000 次切句，全落在「已经决定花钱重摘要」这条慢路径上。
//
// 断言方式：把包内切句注入点换成带计数器的版本，数「切了几次句」。两个方向都要钉：
//   - 全部 token 在前几条就齐 → 计数必须远小于历史条数（否则仍在整篇重扫）；
//   - 阳性对照：token 只出现在最后一条 → 计数必须等于扫过的条数（证明计数器真的在数，
//     也证明第一条断言测的不是「没找到所以没扫」）。
func TestConstraintPatch_ScansHistoryOnce(t *testing.T) {
	filler := make([]model.ChatMessage, 0, 800)
	for i := 0; i < 797; i++ {
		filler = append(filler, model.UserMessage("第 "+itoaLocal(i)+" 轮 ordinary content without keywords"))
	}
	count := func(src []model.ChatMessage, missing []string) (sweeps int, block string) {
		orig := splitSentences
		defer func() { splitSentences = orig }()
		splitSentences = func(s string) []string {
			sweeps++
			return orig(s)
		}
		return sweeps, strings.Join(constraintPatchLines(missing, src), "\n")
	}

	// 1) token 全在开头三条：找到即停，后面的 797 条不该被碰
	head := append([]model.ChatMessage{
		model.UserMessage("must never touch main.go"),
		model.UserMessage("不得修改 package.json。"),
		model.AssistantMessage("cannot 继续。", nil),
	}, filler...)
	sweeps, block := count(head, []string{"不得", "never", "main.go", "cannot"})
	if sweeps > 20 {
		t.Fatalf("切句被调 %d 次：没有「找齐即停」，仍在整篇重扫（历史共 %d 条）", sweeps, len(head))
	}
	for _, want := range []string{"不得修改 package.json", "must never touch main.go"} {
		if !strings.Contains(block, want) {
			t.Fatalf("补块应贴出含缺失 token 的原句 %q，got:\n%s", want, block)
		}
	}

	// 2) 阳性对照：token 只在最后一条，必须一路扫到底
	tail := append(append([]model.ChatMessage{}, filler...), model.UserMessage("务必保留 stderr 日志"))
	sweeps2, block2 := count(tail, []string{"务必"})
	if sweeps2 < len(tail)-5 {
		t.Fatalf("计数器没有区分力：只扫了 %d 次（历史 %d 条）", sweeps2, len(tail))
	}
	if !strings.Contains(block2, "务必保留 stderr 日志") {
		t.Fatalf("扫到末尾也应取回原句，got:\n%s", block2)
	}
	// system 块不参与（台账/进度/需求由确定性路径保留）
	if _, b := count([]model.ChatMessage{model.SystemMessage("务必不要动这个块"), model.UserMessage("无关句子")}, []string{"务必"}); strings.Contains(b, "务必不要动") {
		t.Fatalf("补块不得从 system 块里取句")
	}
}

// TestConstraintPatch_SameSentencesAsPerTokenRescan 一次扫描的产出必须与「逐 token 重扫」的
// 参考实现逐条相同，否则这条优化只是把 bug 挪了个位置。
func TestConstraintPatch_SameSentencesAsPerTokenRescan(t *testing.T) {
	src := []model.ChatMessage{
		model.SystemMessage("[工作台账] 系统块不参与"),
		model.UserMessage("不要修改 package.json。另外 main.go 里的 MustKeepEntityRe 也要动。"),
		model.AssistantMessage("好的。cannot 继续。", nil),
		model.UserMessage("must 保留：错误处理不能少"),
	}
	missing := []string{"不要", "must", "cannot", "main.go", "不存在的词"}

	got := firstSentencesForTokens(missing, src)
	for _, tok := range missing {
		want := referenceFirstSentence(src, strings.ToLower(tok))
		if got[strings.ToLower(tok)] != want {
			t.Fatalf("token %q：一次扫描 got %q，参考实现 want %q", tok, got[strings.ToLower(tok)], want)
		}
	}
}

// referenceFirstSentence 回合 2 之前的实现形状（每个 token 重扫全文），只用于对拍。
func referenceFirstSentence(src []model.ChatMessage, tok string) string {
	for _, m := range src {
		if m.Role == model.RoleSystem {
			continue
		}
		for _, seg := range splitSentences(m.Content) {
			if strings.Contains(strings.ToLower(seg), tok) {
				return truncateRunes(strings.TrimSpace(seg), constraintPatchMaxSentenceChars)
			}
		}
	}
	return ""
}
