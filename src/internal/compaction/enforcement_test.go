package compaction

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件钉 §4.4 的 enforcement=clip 保底：阶梯四级各自「不值就不做」，合起来可能原样交出
// 一份超限请求（§8 G1 实测：92,710 vs 阈值 92,480，只差 230）。保底回答的是另一半问题——
// 「再不动手就把超限请求发出去」。
//   - normalizeEnforcement：错值落安全档（clip），只有字面 observe 才退回旧行为；
//   - rescueClip：保护清单（system/user/notice/失败信号/尾部窗）一条不碰、工具组整组同进同出、
//     跨界组放弃、候选耗尽时读数诚实（met=false 且 est 如实停在阈值上方）、输入数组不被就地改写；
//   - CompactPass 接线：clip 只在阶梯没达标时补刀且一次模型调用都不烧；observe 逐字节维持旧
//     fail-open；没裁掉任何一组时不落 stage、不发事件。

func TestEnforce_NormalizeOnlyObservePassesThrough(t *testing.T) {
	for _, v := range []string{EnforceClip, "", "clip ", "Block", "observe-ish"} {
		if got := normalizeEnforcement(v); got != EnforceClip {
			t.Fatalf("%q 应收敛到 clip（错值落安全档），got %q", v, got)
		}
	}
	if got := normalizeEnforcement(EnforceObserve); got != EnforceObserve {
		t.Fatalf("observe 必须原样通过（那是用户明确选的旧行为），got %q", got)
	}
}

// TestEnforce_ParamsFromConfigCarriesEnforcement 配置这一腿：默认必须是 clip。
// enforcement 刻意不进 Effective（没人能填的旋钮不回显），所以它只能从 ConfigService 这条路
// 进到 Params——这一格断了，保底就在线上永远不进场而面板上一切正常。
func TestEnforce_ParamsFromConfigCarriesEnforcement(t *testing.T) {
	c := ladderCfg(t, 10_000, 0.85, 100_000)
	if got := c.ContextEnforcement(); got != EnforceClip {
		t.Fatalf("缺省档位必须是 clip，got %q", got)
	}
	if got := ParamsFromConfig(c).enforcement; got != EnforceClip {
		t.Fatalf("ParamsFromConfig 没把 enforcement 接上：got %q", got)
	}
	off := ladderCfg(t, 10_000, 0.85, 100_000, jsonx.NewObject().Put("contextEnforcement", EnforceObserve))
	if got := ParamsFromConfig(off).enforcement; got != EnforceObserve {
		t.Fatalf("覆盖值 observe 没走通 merged：got %q", got)
	}
}

func estChars(ms []model.ChatMessage) int {
	n := 0
	for _, m := range ms {
		n += len([]rune(m.Content))
	}
	return n
}

// clipRounds n 组「assistant(一次调用)+tool 结果」，打头一条 user；runes[i] 是第 i 组结果的字数。
func clipRounds(runes []int) []model.ChatMessage {
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("需", 20))}
	for i, r := range runes {
		id := itoaStr(i)
		msgs = append(msgs,
			model.ChatMessage{Role: model.RoleAssistant, Content: "思",
				ToolCalls: []model.ToolCall{{ID: id, Type: "function", Name: "read_file", Arguments: `{}`}}},
			model.ToolMessage(id, "read_file", strings.Repeat("结", r)))
	}
	return msgs
}

// TestEnforce_RescueClipDropsWholeOldestGroupsOnly 只按**完整组**从最旧往下丢：
// 丢到第 1 组（2 条）即达标就收手，尾部保护窗与打头 user 一条不少；输入数组不被就地改写
// （那份历史还要落库与做压缩前评估）。
func TestEnforce_RescueClipDropsWholeOldestGroupsOnly(t *testing.T) {
	p := ParamsFromConfig(ladderCfg(t, 10_000, 0.85, 100_000)) // ProtectRecentTurns=2
	msgs := clipRounds([]int{200, 200, 200, 200, 200})         // est=1020，阈值 830 ⇒ 丢一组
	before := dump(msgs)
	out, dropped, estAfter, met := rescueClip(msgs, p, 830, estChars)
	if !met {
		t.Fatal("候选充足时必须达标")
	}
	if dropped != 2 {
		t.Fatalf("应只丢最旧一组（assistant+tool 共 2 条）：dropped=%d", dropped)
	}
	if estAfter > 830 {
		t.Fatalf("达标时读数必须落进阈值：%d", estAfter)
	}
	if dump(msgs) != before {
		t.Fatal("rescueClip 就地改写了调用方的历史：落库与压缩前评估会被污染")
	}
	if out[0].Role != model.RoleUser || strings.Count(dump(out), "|思") != 4 {
		t.Fatalf("剩余应是打头 user + 4 组：%q", firstN(dump(out), 80))
	}
	assertPairing(t, out)
}

// TestEnforce_RescueClipNeverTouchesProtectedRoles system / user / notice 一条都不碰：
// 宁可 met=false 如实交出超限读数，也不裁身份边界与任务本体。
func TestEnforce_RescueClipNeverTouchesProtectedRoles(t *testing.T) {
	p := ParamsFromConfig(ladderCfg(t, 10_000, 0.85, 100_000))
	msgs := []model.ChatMessage{
		model.SystemMessage(strings.Repeat("摘", 300)),
		model.UserMessage(strings.Repeat("需", 300)),
		model.NewChatMessage(model.RoleNotice, strings.Repeat("告", 300)),
		model.UserMessage(strings.Repeat("求", 300)),
	}
	before := dump(msgs)
	out, dropped, estAfter, met := rescueClip(msgs, p, 100, estChars)
	if dropped != 0 || met || len(out) != len(msgs) {
		t.Fatalf("保护角色一条不许动：dropped=%d met=%v len=%d", dropped, met, len(out))
	}
	if dump(out) != before {
		t.Fatal("候选耗尽时输出必须与原样等价")
	}
	if estAfter != 1200 {
		t.Fatalf("met=false 时读数要诚实停在阈值上方，got %d", estAfter)
	}
}

// TestEnforce_RescueClipKeepsErrorSignalGroups 含失败信号的工具结果整组不许抹掉——
// 即便阈值只差这一点、即便它是窗外唯一候选（裁定与第 2 级同源：抹掉「已失败」让模型重蹈覆辙）。
func TestEnforce_RescueClipKeepsErrorSignalGroups(t *testing.T) {
	p := ParamsFromConfig(ladderCfg(t, 10_000, 0.85, 100_000))
	// 窗外只有第 0、1 组（turns=2 ⇒ 后两组进保护窗）；第 0 组结果含「失败」。
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("需", 20))}
	add := func(id, result string) {
		msgs = append(msgs,
			model.ChatMessage{Role: model.RoleAssistant, Content: "思",
				ToolCalls: []model.ToolCall{{ID: id, Type: "function", Name: "run_cmd", Arguments: `{}`}}},
			model.ToolMessage(id, "run_cmd", result))
	}
	add("0", "构建失败 exit 1") // 13 字符，含失败信号
	add("1", strings.Repeat("结", 300))
	add("2", "ok")
	add("3", "ok")
	// est=352；阈值 52 ⇒ 若错误判据失灵，第 0 组（opener 1 + 结果 15）会被当候选裁掉——
	// 它必须整组保留，唯一该丢的是第 1 组（丢后 est=43 达标）。两头都钉：错误组不碰、正常组照丢。
	out, dropped, estAfter, met := rescueClip(msgs, p, 52, estChars)
	if !met || dropped != 2 || estAfter > 52 {
		t.Fatalf("应丢掉第 1 组（正常）达标：met=%v dropped=%d est=%d", met, dropped, estAfter)
	}
	if !strings.Contains(dump(out), "构建失败") {
		t.Fatal("含失败信号的组被裁了")
	}
	if out[0].Role != model.RoleUser || out[1].Role != model.RoleAssistant {
		t.Fatalf("第 0 组应原样在位：%q", firstN(dump(out), 60))
	}
	if strings.Count(dump(out), "|思") != 3 {
		t.Fatalf("被裁的只许是第 1 组，其余三组都在：%d", strings.Count(dump(out), "|思"))
	}
	assertPairing(t, out)
}

// TestEnforce_RescueClipSkipsGroupsStraddlingProtection 横跨保护窗边界的组整组放弃。
// 夹具刻意用**交错**形状（并行工具循环里结果会晚到）：组 A 的 opener@3 认领两条结果，
// 0a@4 紧跟其后、0b 却住在 @9（窗内）——中间隔着别的组。按「连续前缀 + 前缀尾越界」判跨界
// 会被这种排列绕开：前缀 3..4 整个在窗外 ⇒ 判成可丢，裁掉 opener 就把窗内那条 0b 撕成孤儿，
// 反过来单独裁 0b 又交出悬空调用，两种都是上游 400 的形状。这里要求组 A 整组放弃，
// 并用配对不变量兜住两头。
func TestEnforce_RescueClipSkipsGroupsStraddlingProtection(t *testing.T) {
	p := ParamsFromConfig(ladderCfg(t, 10_000, 0.85, 100_000)) // turns=2
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("需", 20))}
	// @1/@2 组 D：整组在窗外。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "d", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("d", "read_file", strings.Repeat("丁", 30)))
	// @3 组 A：opener 调用 0a/0b；@4 只回了 0a，0b 的结果晚到（@9，窗内）⇒ A 横跨边界。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "0a", Type: "function", Name: "read_file", Arguments: `{}`},
			{ID: "0b", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("0a", "read_file", strings.Repeat("甲", 200)))
	// @5/@6 组 B：opener 与结果都在窗外（它不跨界，是用来对照的那一组——该被丢掉）。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "1", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("1", "read_file", strings.Repeat("结", 200)))
	// @7/@8 组 E：倒数第二个 assistant，窗从它起算。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "e", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("e", "read_file", strings.Repeat("戊", 10)))
	// @9 组 A 的晚到成员，落在窗内第一条。
	msgs = append(msgs, model.ToolMessage("0b", "read_file", strings.Repeat("乙", 200)))
	// @10/@11 组 C：最后一组，整组在窗内。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "2", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("2", "read_file", strings.Repeat("尾", 10)))
	start := pruneProtectedStart(msgs, 2)
	if start != 7 { // E 是倒数第二个 assistant：窗压在 @7 起，A 的 0b（@9）住在窗内
		t.Fatalf("夹具没造出来：保护窗应压在晚到结果 0b 之前起算，got start=%d", start)
	}
	// 阈值 30 远低于任何剩余形状 ⇒ 能丢的都丢完仍超线，met 必须为假、读数诚实。
	out, dropped, estAfter, met := rescueClip(msgs, p, 30, estChars)
	if dropped != 4 || met {
		t.Fatalf("只该丢整组在窗外的 D 与 B（各 2 条），A 跨界：dropped=%d met=%v", dropped, met)
	}
	if strings.Count(dump(out), "|思") != 3 {
		t.Fatalf("三个 assistant（A/E/C）必须全在位：%q", firstN(dump(out), 80))
	}
	if strings.Contains(dump(out), "丁") || strings.Contains(dump(out), "结") {
		t.Fatalf("窗外的 D、B 没被丢掉：%q", firstN(dump(out), 80))
	}
	for _, w := range []string{"甲", "乙", "戊", "尾"} {
		if !strings.Contains(dump(out), w) {
			t.Fatalf("%s 该保留——窗内的晚到结果被连着窗外前缀一起裁走了：%q", w, firstN(dump(out), 80))
		}
	}
	if estAfter <= 30 {
		t.Fatalf("met=false 时读数要如实停在阈值上方，got %d", estAfter)
	}
	assertPairing(t, out)
}

// TestEnforce_RescueClipKeepsDanglingOpener 「调用发出去了、结果一条都没有」的 assistant 整组保留。
// 它在形状上就是残缺的（上游会 400），但那是**输入本来的样子**——保底的任务是别把历史撕坏，
// 不是顺手把某一轮的进行中调用抹掉：丢了它，那一轮在模型眼里就凭空消失了，而这条消息本该有结果。
func TestEnforce_RescueClipKeepsDanglingOpener(t *testing.T) {
	p := ParamsFromConfig(ladderCfg(t, 10_000, 0.85, 100_000))
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("需", 20))}
	// @1 悬空：调用叫出去了，全数组没有任何结果认领它（工具循环崩在半路的那种形状）。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "x", Type: "function", Name: "read_file", Arguments: `{}`},
		}})
	// @2/@3 正常组，窗外 ⇒ 唯一该被丢的。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "n", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("n", "read_file", strings.Repeat("丁", 300)))
	// 尾部两组进保护窗。
	for _, id := range []string{"a", "b"} {
		msgs = append(msgs,
			model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
				{ID: id, Type: "function", Name: "read_file", Arguments: `{}`},
			}},
			model.ToolMessage(id, "read_file", strings.Repeat("尾", 10)))
	}
	out, dropped, _, _ := rescueClip(msgs, p, 30, estChars)
	if dropped != 2 {
		t.Fatalf("只该丢正常组（2 条），悬空调用那组不许动：dropped=%d", dropped)
	}
	if strings.Count(dump(out), "|思") != 3 {
		t.Fatalf("悬空 opener 被抹掉了（那一轮凭空消失）：%q", firstN(dump(out), 80))
	}
}

// TestEnforce_RescueClipBoundaryIsInclusive 保护窗的第一格可以是一条**不带调用的 assistant**（模型那轮
// 纯文本回答），它的组区间正好是 [start, start]，此时它是唯一一种「成员刚好压在窗边」的形状。
//
// 说清楚这一格的覆盖面：窗边那条有两道守卫守着——扫描上界 `i < start` 根本不把它当候选，
// 组判据 `l >= start` 又把它整组保留。二者各自都足以让它活下来，所以**单独拆掉任何一道都测不红**
// （台账 E01/E06 两格因此登记为等价变异/冗余守卫）。这一格真正的价值是那条正向断言：
// 窗的第一格是模型刚说完的话，保底不许削它一格。
// 两道守卫一起拆掉才看得出破坏（台账 E01B 那一格的双刀就打在这里）。
func TestEnforce_RescueClipBoundaryIsInclusive(t *testing.T) {
	p := ParamsFromConfig(ladderCfg(t, 10_000, 0.85, 100_000)) // turns=2
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("需", 20))}
	// @1/@2 组 D：整组在窗外，唯一该被丢的。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "d", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("d", "read_file", strings.Repeat("丁", 300)))
	// @3 不带调用的 assistant = 倒数第二个 assistant ⇒ 窗正好从它起算。
	msgs = append(msgs, model.AssistantMessage(strings.Repeat("答", 200), nil))
	// @4/@5 最后一组，整组在窗内。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "e", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("e", "read_file", strings.Repeat("戊", 10)))
	start := pruneProtectedStart(msgs, 2)
	if start != 3 {
		t.Fatalf("夹具没造出来：窗的第一格应是那条不带调用的 assistant，got start=%d", start)
	}
	out, dropped, _, met := rescueClip(msgs, p, 30, estChars)
	if dropped != 2 || met {
		t.Fatalf("只该丢整组在窗外的 D（2 条）：dropped=%d met=%v", dropped, met)
	}
	if !strings.Contains(dump(out), "答") {
		t.Fatalf("窗第一格那条纯文本 assistant 被裁了（保护窗少了一格）：%q", firstN(dump(out), 80))
	}
	assertPairing(t, out)
}

// TestEnforce_RescueClipKeepsOrphanResult 一条没有任何调用认领的 tool 结果（上游本就不会收这种形状，
// 但历史里可能带着它）不许被当成「某一组的成员」顺路裁掉，也不许被倒着扣到别组的 opener 头上：
// 定位 opener 只认**最近那条带调用的 assistant**，它不认领就整条放弃。
func TestEnforce_RescueClipKeepsOrphanResult(t *testing.T) {
	p := ParamsFromConfig(ladderCfg(t, 10_000, 0.85, 100_000))
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("需", 20))}
	// @1/@2 组 D（窗外，正常组，唯一该丢的）。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "d", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("d", "read_file", strings.Repeat("丁", 30)))
	// @3 孤儿结果：没有任何 assistant 调用过 orphan。
	msgs = append(msgs, model.ToolMessage("orphan", "read_file", strings.Repeat("孤", 300)))
	// @4 起一条正常组把它推成倒数第二个 assistant ⇒ 窗从 @4 起算，@3 落在窗外。
	msgs = append(msgs,
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "a", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("a", "read_file", strings.Repeat("甲", 10)),
		model.ChatMessage{Role: model.RoleAssistant, Content: "思", ToolCalls: []model.ToolCall{
			{ID: "b", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("b", "read_file", strings.Repeat("尾", 10)))
	if start := pruneProtectedStart(msgs, 2); start != 4 {
		t.Fatalf("夹具没造出来：窗应起在 @4（孤儿那条落在窗外），got start=%d", start)
	}
	out, dropped, _, _ := rescueClip(msgs, p, 30, estChars)
	if dropped != 2 {
		t.Fatalf("只该丢组 D 那两条，孤儿结果整条放弃：dropped=%d", dropped)
	}
	if !strings.Contains(dump(out), "孤") {
		t.Fatalf("孤儿 tool 结果被当作别组的成员裁掉了：%q", firstN(dump(out), 80))
	}
}

// assertPairing 工具组配对不变量：每个 tool_calls 都有结果、每条结果都认得回自己的 opener。
// 拆开任何一侧，OpenAI 兼容端都会直接 400——保底裁过的最终一份必须处处成立。
func assertPairing(t *testing.T, ms []model.ChatMessage) {
	t.Helper()
	called := map[string]bool{}
	returned := map[string]bool{}
	for _, m := range ms {
		switch m.Role {
		case model.RoleAssistant:
			for _, tc := range m.ToolCalls {
				called[tc.ID] = true
			}
		case model.RoleTool:
			returned[m.ToolCallID] = true
		}
	}
	for id := range called {
		if !returned[id] {
			t.Fatalf("悬空调用 %q：opener 被裁了、结果留下了", id)
		}
	}
	for id := range returned {
		if !called[id] {
			t.Fatalf("孤儿结果 %q：结果被裁进了一份没有调用的请求", id)
		}
	}
}

// ---- CompactPass 接线 ----

// enforceWhiff 只提供 BuildContext 且**原样返回输入**：阶梯四级以「压不出任何变化」告终
// （finishEngine 判 nothing_to_compact），正是保底该上场的形状；不实现 middleDropper ⇒ 第 3 级跳过。
type enforceWhiff struct {
	msgs []model.ChatMessage
	n    int
}

func (s *enforceWhiff) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	s.n++
	return s.msgs, &buildmessage.Report{}, nil
}

// TestCompactPass_ClipRescuesWhenLadderWhiffs 阶梯白跑时 clip 档补一次确定性硬裁：
// 裁到达标、**摘要调用为零**（保底的定义就是不花钱）、stage 落 enforce_clip、blocked 清空、
// 打头 user 与尾部保护窗一条不少。
func TestCompactPass_ClipRescuesWhenLadderWhiffs(t *testing.T) {
	c := ladderCfg(t, 10_000, 0.85, 100_000) // 折叠上限十万 ⇒ 第 1 级无可折；pruneMinGainTokens 千万 ⇒ 第 2 级关
	msgs := rounds(6, 0, 0, 1_500)
	stub := &enforceWhiff{msgs: msgs}
	summ := 0
	var reasons []string
	in := PassInput{State: NewState(c), Cfg: c, SessionID: "s", Round: 1,
		Messages: &msgs, SystemPrompt: "SYS", Build: stub,
		Summarizer: countingSumm{calls: &summ},
		Event: func(kind string, kv ...any) {
			for i := 0; i+1 < len(kv); i += 2 {
				if s, ok := kv[i].(string); ok && s == "reason" {
					reasons = append(reasons, kv[i+1].(string))
				}
			}
		}}
	rep := New().CompactPass(in)

	if rep.Stage != StageEnforceClip || !rep.Acted {
		t.Fatalf("阶梯白跑后应由保底接管：stage=%q acted=%v blocked=%q", rep.Stage, rep.Acted, rep.Blocked)
	}
	if rep.Blocked != "" {
		t.Fatalf("保底裁成功之后 blocked 必须清空：got %q", rep.Blocked)
	}
	if summ != 0 || stub.n != 1 {
		t.Fatalf("保底不得烧摘要调用、第 4 级只许试一次：摘要 %d 次、build %d 次", summ, stub.n)
	}
	if rep.Dropped == 0 || rep.MessagesAfter >= rep.MessagesBefore {
		t.Fatalf("应真的裁掉了整组：%d → %d（dropped=%d）", rep.MessagesBefore, rep.MessagesAfter, rep.Dropped)
	}
	est := anchorTo(buildmessage.EstimateRequestTokens(in.load(msgs)), in.Anchor, in.AnchorBase)
	if est > rep.Threshold {
		t.Fatalf("候选充足时裁完必须达标：est=%d threshold=%d", est, rep.Threshold)
	}
	if rep.EstAfter >= rep.EstBefore {
		t.Fatalf("est_after 必须小于压前读数：%d ≥ %d", rep.EstAfter, rep.EstBefore)
	}
	if msgs[0].Role != model.RoleUser {
		t.Fatal("打头 user 被裁了")
	}
	// 每组两条（assistant+tool），剩下的组数 = 6 − dropped/2；账对不上说明裁了散条或漏记数。
	if strings.Count(dump(msgs), "|思") != 6-rep.Dropped/2 {
		t.Fatalf("条数与丢弃数对不上账：dropped=%d", rep.Dropped)
	}
	if strings.Count(dump(msgs), "|思") < 2 {
		t.Fatalf("尾部保护窗应至少留 2 组，got %q", firstN(dump(msgs), 120))
	}
	for _, r := range reasons {
		if r == "clip_exhausted" {
			t.Fatalf("这一轮裁到达标了，不该报 clip_exhausted（耗尽是另一条读数，不能混）")
		}
	}
	assertPairing(t, msgs)
}

// TestCompactPass_ClipSilentWhenLadderBringsItBack 阶梯已经把水位带回阈值之内时，保底不得抢功：
// stage 必须停在阶梯那一级、Dropped 不得凭空多记（面板上「丢了 12 条」的解释不能落在一次没发生的裁剪上）。
func TestCompactPass_ClipSilentWhenLadderBringsItBack(t *testing.T) {
	c := ladderCfg(t, 10_000, 0.85, 100_000) // 阈值 8500
	msgs := rounds(6, 0, 0, 1_500)
	kept := []model.ChatMessage{model.UserMessage("摘要后的很短一段")}
	stub := stubBuilder{out: kept, rpt: &buildmessage.Report{Truncated: true, Compacted: 1, Dropped: 11}}
	var reasons []string
	in := PassInput{State: NewState(c), Cfg: c, SessionID: "s", Round: 1,
		Messages: &msgs, SystemPrompt: "SYS", Build: stub,
		Event: func(kind string, kv ...any) {
			for i := 0; i+1 < len(kv); i += 2 {
				if s, ok := kv[i].(string); ok && s == "reason" {
					reasons = append(reasons, kv[i+1].(string))
				}
			}
		}}
	rep := New().CompactPass(in)
	if rep.Stage != StageSummarizeAll {
		t.Fatalf("阶梯已达标时 stage 不该被保底顶掉：got %q", rep.Stage)
	}
	if rep.Dropped != 11 {
		t.Fatalf("Dropped 只能记阶梯那一级真的丢掉的条数：got %d", rep.Dropped)
	}
	for _, r := range reasons {
		if r == "clip_exhausted" {
			t.Fatal("达标的一轮不该发 clip_exhausted")
		}
	}
}

// TestCompactPass_ClipExhaustedIsVisible 真裁过、仍超线 ⇒ 必须出声：一条 clip_exhausted 事件 +
// est_after 如实停在阈值之上（面板上「裁完还超」是看得见的读数，不是假装达标）。
func TestCompactPass_ClipExhaustedIsVisible(t *testing.T) {
	c := ladderCfg(t, 400, 0.85, 100) // 阈值 340：打头那条巨大的 user 就注定回不去
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("长", 30_000))}
	msgs = append(msgs, rounds(4, 0, 0, 1_500)[1:]...) // 窗外那几组是该被丢的候选
	stub := &enforceWhiff{msgs: msgs}
	var reasons []string
	in := PassInput{State: NewState(c), Cfg: c, SessionID: "s", Round: 1,
		Messages: &msgs, SystemPrompt: "SYS", Build: stub,
		Event: func(kind string, kv ...any) {
			for i := 0; i+1 < len(kv); i += 2 {
				if s, ok := kv[i].(string); ok && s == "reason" {
					reasons = append(reasons, kv[i+1].(string))
				}
			}
		}}
	rep := New().CompactPass(in)
	if rep.Stage != StageEnforceClip || rep.Dropped == 0 {
		t.Fatalf("窗外的组该被保底丢掉：stage=%q dropped=%d", rep.Stage, rep.Dropped)
	}
	if rep.EstAfter <= rep.Threshold {
		t.Fatalf("夹具没造出来：这条阈值本就回不去，读数该停在阈值之上（%d ≤ %d）", rep.EstAfter, rep.Threshold)
	}
	seen := false
	for _, r := range reasons {
		if r == "clip_exhausted" {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("裁过仍超线时必须发 clip_exhausted，got reasons=%v", reasons)
	}
	assertPairing(t, msgs)
}

// TestCompactPass_ObservePreservesOldFailOpen observe 档 = 旧行为一字不动：消息逐字节维持、
// acted=false、stage 留空、blocked 保留阶梯最后一级给出的原因。
func TestCompactPass_ObservePreservesOldFailOpen(t *testing.T) {
	c := ladderCfg(t, 10_000, 0.85, 100_000, jsonx.NewObject().Put("contextEnforcement", EnforceObserve))
	msgs := rounds(6, 0, 0, 1_500)
	snapshot := dump(msgs)
	stub := &enforceWhiff{msgs: msgs}
	in := PassInput{State: NewState(c), Cfg: c, SessionID: "s", Round: 1,
		Messages: &msgs, SystemPrompt: "SYS", Build: stub}
	rep := New().CompactPass(in)

	if rep.Acted || rep.Stage != "" {
		t.Fatalf("observe 档阶梯白跑就不该动手：acted=%v stage=%q", rep.Acted, rep.Stage)
	}
	if rep.Blocked != BlockedNothingToCompact {
		t.Fatalf("blocked 必须是阶梯最后一级给的原因，got %q", rep.Blocked)
	}
	if dump(msgs) != snapshot {
		t.Fatalf("observe 档必须逐字节维持旧 fail-open：%q", firstN(dump(msgs), 60))
	}
}

// TestCompactPass_ClipSilentWhenOnlyProtectedRemain 候选只剩保护角色时 clip 不得无中生有：
// 不落 stage、不改 blocked、消息不动；真裁过仍超线才发 clip_exhausted 事件——
// 一条都没裁时旧事件（nothing 那路）之外不得多这一条。
func TestCompactPass_ClipSilentWhenOnlyProtectedRemain(t *testing.T) {
	c := ladderCfg(t, 400, 0.85, 100) // 阈值 340
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("长", 30_000))}
	snapshot := dump(msgs)
	stub := &enforceWhiff{msgs: msgs}
	var kinds []string
	event := func(kind string, kv ...any) {
		kinds = append(kinds, kind)
		for i := 0; i+1 < len(kv); i += 2 {
			if kv[i] == "reason" && kv[i+1] == "clip_exhausted" {
				t.Error("一条都没裁时不该发 clip_exhausted（该事件只在真裁过仍超线时发）")
			}
		}
	}
	in := PassInput{State: NewState(c), Cfg: c, SessionID: "s", Round: 1,
		Messages: &msgs, SystemPrompt: "SYS", Build: stub, Event: event}
	rep := New().CompactPass(in)

	if rep.Acted || rep.Stage != "" {
		t.Fatalf("没裁掉任何一组时不得报动了手：acted=%v stage=%q", rep.Acted, rep.Stage)
	}
	if rep.Blocked == "" {
		t.Fatal("blocked 必须保留阶梯给出的原因")
	}
	if dump(msgs) != snapshot {
		t.Fatal("保护角色的内容一条都不许被裁")
	}
}
