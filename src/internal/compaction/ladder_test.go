package compaction

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	cfgpkg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件钉的是四级阶梯自己的形状。每一条都对应一个「不钉就会以别的形式回到线上」的失效：
//   - 便宜那两级必须**一条都不删**，省够之后不再往上涨（否则每轮多烧一次模型调用）；
//   - 第 3、4 级是互为备选的两套重写，**不能把第 3 级的产物再喂给第 4 级**（实测会把
//     [上下文已压缩] 叠成两条、最后一条 user 都不剩，上游对这种请求直接 400）；
//   - 但两级都要吃第 1~2 级的产物：折叠过的原文才是「还剩下什么」，让引擎重压没折叠过的
//     那一份等于把便宜一级的成果扔掉重来；
//   - 贵那一级只有**更省**才许顶掉已有结果，且顶掉时读数是被采纳那一级那份（不是两级相加）；
//   - 回滚那一次要同时给得出两个数：真的发出去那份、以及被扔掉那份；
//   - 最后一条不是形状而是**账**：同一条增长曲线，接上阶梯比只用整段摘要少烧的模型调用次数。

// ladderCfg 造一份阶梯用的生效配置：阈值、折叠上限与 prune 三道旋钮都给显式值，
// 免得用例里出现「其实测的是某个默认值」。pruneMinGainTokens 给到千万级 = 把第 2 级关掉，
// 需要它的那一级单独调低（它是唯一能整条改写的便宜一级，不隔离就没法证明阶梯停在哪）。
//
// extra 走同一个 patch 而不是再套一层 MergedConfig：外层合并读不到内层的覆盖值（会退回默认），
// 两次覆盖必须是同一份 jsonx.Object。
func ladderCfg(t *testing.T, budget int, percent float64, maxChars int, extra ...jsonx.Object) cfgpkg.ConfigService {
	t.Helper()
	patch := jsonx.NewObject().
		Put("contextTokenBudget", budget).
		Put("contextCompactTriggerPercent", percent).
		Put("contextToolResultMaxChars", maxChars).
		Put("pruneMinChars", 1_000).
		Put("pruneMinGainTokens", 10_000_000).
		Put("pruneProtectTurns", 2)
	for _, e := range extra {
		patch.PutAll(e)
	}
	return cfgpkg.NewMergedConfig(cfgpkg.NewAiManagementConfig(t.TempDir()), patch)
}

// ladderStub 替身构建器：只实现 BuildContext，因此**不满足 middleDropper**，
// 阶梯按能力探测跳过第 3 级——这正是「那一层不提供这种动作时怎么办」的分支。
type ladderStub struct {
	n       int
	req     buildmessage.Request
	buildIn []model.ChatMessage
	out     []model.ChatMessage
	rpt     *buildmessage.Report
	err     error
}

func (s *ladderStub) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	s.n++
	s.req = req
	s.buildIn = req.History
	return s.out, s.rpt, s.err
}

// ladderBoth 同时提供第 3、4 级的替身：两级各给一份产物，才能钉住「互为备选、谁省用谁」。
type ladderBoth struct {
	mid      []model.ChatMessage
	build    []model.ChatMessage
	midN     int
	buildN   int
	buildIn  []model.ChatMessage
	buildReq buildmessage.Request
	midReq   buildmessage.Request
}

func (s *ladderBoth) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	s.buildN++
	s.buildReq = req
	s.buildIn = req.History
	return s.build, &buildmessage.Report{Truncated: true, Dropped: 1}, nil
}

func (s *ladderBoth) dropMid(history []model.ChatMessage, req buildmessage.Request, _ *buildmessage.Report) ([]model.ChatMessage, *buildmessage.Report) {
	s.midN++
	s.midReq = req
	return s.mid, &buildmessage.Report{Truncated: true, Dropped: 2}
}

const (
	markerMid   = "第3级产物"
	markerBuild = "第4级产物"
)

// rounds n 轮 assistant(带工具调用)+tool 结果，外加一条打头的 user 需求。
// bigFirst 那几轮的工具结果按 bigRunes 造，其余按 smallRunes——最近几轮是保护区，
// 想让便宜那两级「省得下」就得让保护区小、非保护区大。
func rounds(n, bigFirst, bigRunes, smallRunes int) []model.ChatMessage {
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("需", 20))}
	for i := 0; i < n; i++ {
		id := itoaStr(i)
		runes := smallRunes
		if i < bigFirst {
			runes = bigRunes
		}
		msgs = append(msgs, model.ChatMessage{
			Role:      model.RoleAssistant,
			Content:   "思",
			ToolCalls: []model.ToolCall{{ID: id, Type: "function", Name: "read_file", Arguments: `{}`}},
		})
		msgs = append(msgs, model.ToolMessage(id, "read_file", strings.Repeat("结", runes)))
	}
	return msgs
}

// chatter 一大段「工具结果之外」的正文：便宜两级碰不到它，只有引擎那两级能搬走。
func chatter(n, runes int) []model.ChatMessage {
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("需", 20))}
	for i := 0; i < n; i++ {
		id := itoaStr(i)
		msgs = append(msgs, model.ChatMessage{
			Role:      model.RoleAssistant,
			Content:   strings.Repeat("思", runes),
			ToolCalls: []model.ToolCall{{ID: id, Type: "function", Name: "read_file", Arguments: `{}`}},
		})
		msgs = append(msgs, model.ToolMessage(id, "read_file", "ok"))
	}
	return msgs
}

// countingSumm 只数次数的摘要替身（第 4 级真跑到时才会被调）。
type countingSumm struct{ calls *int }

func (s countingSumm) Summarize([]model.ChatMessage) string {
	*s.calls++
	return "简短摘要"
}

// ladderPass 跑一次会话侧压缩，返回报告、压完的消息与「摘要器真被调了几次」。
func ladderPass(t *testing.T, c cfgpkg.ConfigService, build ContextBuilder, msgs []model.ChatMessage, mode string) (Report, []model.ChatMessage, int) {
	t.Helper()
	summCalls := 0
	in := PassInput{
		State: NewState(c), Cfg: c, SessionID: "s-ladder", Round: 1, Mode: mode,
		Messages: &msgs, SystemPrompt: "SYS", Build: build,
		Summarizer: countingSumm{calls: &summCalls},
	}
	rep := New().CompactPass(in)
	return rep, msgs, summCalls
}

func dump(ms []model.ChatMessage) string {
	var b strings.Builder
	for _, m := range ms {
		b.WriteString(m.Role)
		b.WriteByte('|')
		b.WriteString(m.Content)
		b.WriteByte('\n')
	}
	return b.String()
}

func firstN(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

// TestLadder_Level1_StopsEarlyAndKeepsEveryMessage 第 1 级省够就必须收手：条数一条不少、
// 后面三级一次都不跑（含模型调用一次都不烧）。
//
// 这一条钉的是 P2 全部收益的来源：升级闸写反（各级无条件跑完）时多数轮次会一路走到第 4 级，
// 「压缩」又变回那把唯一的重锤子。
func TestLadder_Level1_StopsEarlyAndKeepsEveryMessage(t *testing.T) {
	c := ladderCfg(t, 2_000, 0.85, 100) // 阈值 1700；折叠上限 100 字符
	msgs := rounds(6, 4, 5_000, 50)     // 前 4 轮的工具结果超长且在保护区外
	before := len(msgs)
	stub := &ladderStub{out: []model.ChatMessage{model.UserMessage("不该被用到")}, rpt: &buildmessage.Report{Truncated: true}}
	rep, got, summ := ladderPass(t, c, stub, msgs, ModeAuto)

	if rep.Stage != StageClipTool || !rep.Acted {
		t.Fatalf("应停在第 1 级，got stage=%q acted=%v blocked=%s", rep.Stage, rep.Acted, rep.Blocked)
	}
	if len(got) != before {
		t.Fatalf("折叠一条消息都不该删：%d→%d", before, len(got))
	}
	if rep.Clipped != 4 || rep.Pruned != 0 {
		t.Fatalf("应折掉保护区外那 4 条、一条没清：clipped=%d pruned=%d", rep.Clipped, rep.Pruned)
	}
	if stub.n != 0 || summ != 0 {
		t.Fatalf("省够之后不得再往上走：BuildContext %d 次、摘要 %d 次", stub.n, summ)
	}
	last := got[len(got)-1]
	if last.Role != model.RoleTool || strings.Contains(last.Content, clipMark) {
		t.Fatalf("最近一轮的工具结果不得折叠：%q", firstN(last.Content, 30))
	}
	first := got[2] // 第一条工具结果
	if !strings.Contains(first.Content, clipMark) || !strings.HasPrefix(first.Content, "结结结") {
		t.Fatalf("旧工具结果应截成「开头若干字 + 折叠标记」：%q", firstN(first.Content, 40))
	}
}

// TestLadder_Level4_OnlyWhenCheapLevelsCannotHelp 前两级无从下手（没有可折可清的工具结果）、
// 注入的构建器又不提供第 3 级时，阶梯一路走到第 4 级，last_stage 读到 summarize_all。
func TestLadder_Level4_OnlyWhenCheapLevelsCannotHelp(t *testing.T) {
	c := ladderCfg(t, 400, 0.85, 100) // 阈值 340
	msgs := chatter(12, 300)
	stub := &ladderStub{out: []model.ChatMessage{model.UserMessage(markerBuild)}, rpt: &buildmessage.Report{Truncated: true}}
	rep, got, _ := ladderPass(t, c, stub, msgs, ModeAuto)

	if rep.Stage != StageSummarizeAll || !rep.Acted {
		t.Fatalf("应走到第 4 级，got stage=%q acted=%v blocked=%s", rep.Stage, rep.Acted, rep.Blocked)
	}
	if stub.n != 1 {
		t.Fatalf("第 4 级应恰好一次：build=%d", stub.n)
	}
	// 摘要器必须真的挂在第 4 级那份请求上（替身不会自己去调模型，所以这里验的是接线）。
	if stub.req.Summarizer == nil {
		t.Fatal("第 4 级的请求没带摘要器：这一级的定义就是「整段交给模型摘要」")
	}
	if dump(got) != model.RoleUser+"|"+markerBuild+"\n" {
		t.Fatalf("最终那份必须是第 4 级的产物：%q", firstN(dump(got), 60))
	}
}

// TestLadder_EngineLevelsDoNotCompound 第 3、4 级互为备选：第 4 级必须收到**基线那份**，
// 而不是第 3 级的产物；最终留下的必须是更省的第 3 级。
//
// 这条是探针实测出来的那个坑的显影剂：级联时引擎在已压过的数组上再压一遍，head/tail 保护区
// 被算成空，交出去的四条全是 system、一条 user 都不剩（上游对这种请求直接 400）。
func TestLadder_EngineLevelsDoNotCompound(t *testing.T) {
	c := ladderCfg(t, 400, 0.85, 100) // 阈值 340
	msgs := chatter(12, 300)
	// 第 3 级省到 420（仍高于阈值 340 ⇒ 升级闸放行第 4 级）；第 4 级只省到 920。
	mid := []model.ChatMessage{model.UserMessage(markerMid), model.UserMessage(strings.Repeat("尾", 400))}
	build := []model.ChatMessage{model.UserMessage(markerBuild), model.UserMessage(strings.Repeat("尾", 900))}
	both := &ladderBoth{mid: mid, build: build}
	rep, got, _ := ladderPass(t, c, both, msgs, ModeAuto)

	if rep.Stage != StageDropMid {
		t.Fatalf("第 3 级更省时应停在第 3 级，got stage=%q", rep.Stage)
	}
	if both.midN != 1 || both.buildN != 1 {
		t.Fatalf("两级各该试一次（第 4 级由升级闸触发）：dropMid=%d BuildContext=%d", both.midN, both.buildN)
	}
	if strings.Contains(dump(both.buildIn), markerMid) {
		t.Fatal("第 4 级收到的是第 3 级的产物：两级被级联了，注入块会叠、保护区会算空")
	}
	if strings.Contains(dump(got), markerBuild) {
		t.Fatal("第 4 级那份更肥，绝不能被提交")
	}
	if !strings.Contains(dump(got), markerMid) {
		t.Fatal("最终那份必须是第 3 级的产物")
	}
	if rep.Dropped != 2 {
		t.Fatalf("引擎读数只许记被采纳那一级（第 3 级丢 2 条），不得与第 4 级累加：got %d", rep.Dropped)
	}
	// 第 3 级不带摘要器 = 它的「便宜」是定义而不是巧合：带上了就会在一次 supposedly 免费的
	// 中段搬运里偷偷烧掉一轮模型调用，而 SummaryCallCount 停在 0 没人会发现。
	if both.midReq.Summarizer != nil {
		t.Fatal("第 3 级的请求带了摘要器：这一级的定义就是一次模型调用都不烧")
	}
	// 目标水位是「阈值 − 固定段」，不是配置里那份整页预算：拿整份预算当目标，压完的整份请求
	// 仍然超线（400 > 340），于是每一轮判据都重新成立 —— 那正是「每轮白烧一次调用」的成因。
	if both.midReq.TokenBudget > rep.Threshold || both.buildReq.TokenBudget > rep.Threshold {
		t.Fatalf("引擎两级的目标水位必须落在阈值 %d 以内：dropMid=%d BuildContext=%d",
			rep.Threshold, both.midReq.TokenBudget, both.buildReq.TokenBudget)
	}
	if both.midReq.CharBudget != 0 || both.midReq.CompactMode != buildmessage.CompactModeHeadTail {
		t.Fatalf("第 3 级只按 token 走 head/tail 搬运，got charBudget=%d mode=%q",
			both.midReq.CharBudget, both.midReq.CompactMode)
	}
}

// TestLadder_RollbackReportsBothSizes 回滚那一次必须同时给得出两个数：
// 真的发出去那份（就是原样，est_after == est_before）与被扔掉那份（would_be_after）。
//
// 只留一个数就必然说谎：把 4 万写进 est_after，面板显示一条「压完变大还提交了」的记录；
// 把它抹平成 est_before，「水位超了却没压下去」就没有答案。
func TestLadder_RollbackReportsBothSizes(t *testing.T) {
	c := ladderCfg(t, 400, 0.85, 100)
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("长", 3_000))}
	grow := []model.ChatMessage{model.UserMessage(strings.Repeat("肥", 40_000))}
	stub := &ladderStub{out: grow, rpt: &buildmessage.Report{Truncated: true}}
	in := PassInput{State: NewState(c), Cfg: c, SessionID: "s", Round: 1,
		Messages: &msgs, SystemPrompt: "SYS", Build: stub}
	before := buildmessage.EstimateRequestTokens(in.load(msgs))
	rep := New().CompactPass(in)

	if rep.Acted || rep.Blocked != BlockedWouldGrow {
		t.Fatalf("变大的结果必须回滚并报 would_grow，got acted=%v blocked=%s", rep.Acted, rep.Blocked)
	}
	if rep.EstBefore != before || rep.EstAfter != before {
		t.Fatalf("未动手时 est_before 与 est_after 必须是同一个数：%d / %d（基线 %d）", rep.EstBefore, rep.EstAfter, before)
	}
	if want := buildmessage.EstimateRequestTokens(in.load(grow)); rep.WouldBeAfter != want {
		t.Fatalf("would_be_after 必须是被扔掉那份的大小：want %d got %d", want, rep.WouldBeAfter)
	}
	if len(msgs) != 1 || msgs[0].Content != strings.Repeat("长", 3_000) {
		t.Fatal("回滚后消息必须维持原样")
	}
	if rep.Stage != "" {
		t.Fatalf("一次都没采纳时 stage 必须留空（last_stage 不能读成「压过了」），got %q", rep.Stage)
	}
}

// TestLadder_GrowRejectionKeepsCheapLevelsGains 第 4 级被 would_grow 退回时，第 1 级折叠出来的那份
// **确定性**成果必须原样留下：回滚的范围是「这一级自己的产物」，不是整场阶梯。
//
// 这条钉的是 ladder.go 里 finish 的 `return inMs, estIn, false, BlockedWouldGrow`（inMs 是这一级
// 自己的输入，也就是当时的冠军）与 run 里的 `if !adopted { continue }`。把它写成「任何一级失败就
// 整体回滚」时面板照样显示一次压缩（blocked=would_grow），但发给上游的是没折叠过的原文——便宜那
// 一级省下的几万字白省了，而账面一条都看不出来。第 4 级不许动正是因为它是唯一会花钱的那一级。
//
// enforcement 在这里钉成 observe：本用例只测阶梯的冠军语义，保底那一段的 stage 覆盖另有归属
// （见 TestCompactPass_ClipRescuesWhenLadderWhiffs）。
func TestLadder_GrowRejectionKeepsCheapLevelsGains(t *testing.T) {
	c := ladderCfg(t, 2_000, 0.85, 100,
		jsonx.NewObject().Put("contextEnforcement", EnforceObserve)) // 阈值 1700；折叠上限 100 字符
	msgs := rounds(8, 6, 5_000, 50)
	msgs = append(msgs, chatter(20, 300)[1:]...) // 大段正文：便宜两级碰不到 ⇒ 必须一路走到第 4 级
	grow := []model.ChatMessage{model.UserMessage(strings.Repeat("肥", 40_000))}
	stub := &ladderStub{out: grow, rpt: &buildmessage.Report{Truncated: true}}
	rep, got, _ := ladderPass(t, c, stub, msgs, ModeAuto)

	if stub.n != 1 {
		t.Fatalf("夹具没造出来：第 1 级折叠后仍超线，第 4 级应被试一次，got BuildContext=%d", stub.n)
	}
	if rep.Clipped == 0 {
		t.Fatal("夹具没造出来：第 1 级没折叠过，本用例就没在测级间衔接")
	}
	if rep.Stage != StageClipTool || !rep.Acted {
		t.Fatalf("第 4 级被退回后必须停在第 1 级：stage=%q acted=%v blocked=%q", rep.Stage, rep.Acted, rep.Blocked)
	}
	if rep.Blocked != "" {
		t.Fatalf("已经提交了折叠过的那一份，blocked 必须清空（它的答案是「没动手的原因」）：%q", rep.Blocked)
	}
	if !strings.Contains(dump(got), clipMark) {
		t.Fatalf("交出去的是没折叠过的原文：第 1 级的成果被第 4 级的失败连累回滚了 %q", firstN(dump(got), 60))
	}
	if rep.EstAfter >= rep.EstBefore {
		t.Fatalf("折叠过的那一份读数必须真的变小：%d → %d", rep.EstBefore, rep.EstAfter)
	}
	if strings.Contains(dump(got), "肥") {
		t.Fatal("被 would_grow 退回的那一份被提交了")
	}
	// 被扔掉那份的大小单独记在 would_be_after：它是「第 4 级这次更肥」的唯一可见证据。
	if rep.WouldBeAfter <= rep.EstAfter {
		t.Fatalf("would_be_after 应大于真正提交那份的读数（%d ≤ %d）", rep.WouldBeAfter, rep.EstAfter)
	}
}

// TestLadder_ForceIgnoresEscalationGates force 的语义是「这一份明确压一次」：
// 水位远低于任何一级自己的线时也必须走到第 4 级。同一份数据在 auto 下一次都不该动。
func TestLadder_ForceIgnoresEscalationGates(t *testing.T) {
	c := ladderCfg(t, 5_000_000, 0.85, 100) // 阈值 4.25M：这份夹具远在其下
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("长", 200))}
	short := []model.ChatMessage{model.UserMessage("已压")}

	autoStub := &ladderStub{out: short, rpt: &buildmessage.Report{Truncated: true}}
	if _, _, summ := ladderPass(t, c, autoStub, msgs, ModeAuto); autoStub.n != 0 || summ != 0 {
		t.Fatalf("auto 且未达阈值时一次都不该动：build=%d summ=%d", autoStub.n, summ)
	}
	forceStub := &ladderStub{out: short, rpt: &buildmessage.Report{Truncated: true}}
	rep, _, _ := ladderPass(t, c, forceStub, msgs, ModeForce)
	if rep.Stage != StageSummarizeAll || !rep.Acted || forceStub.n != 1 {
		t.Fatalf("force 必须无视升级闸走一次：stage=%q acted=%v build=%d", rep.Stage, rep.Acted, forceStub.n)
	}
}

// TestLadder_FixedSegmentFillsThreshold 固定段（系统提示 + 工具声明）自己就撑满阈值时，
// 第 3 级按定义无从下手（历史预算非正 ⇒ 一次都不该试），但**不能因此取消第 4 级**：
// 它压的是固定段之外的一切，预算也得退回 ContextRequest 那份正值——
// 换算出非正数会把整段历史清空。
func TestLadder_FixedSegmentFillsThreshold(t *testing.T) {
	c := ladderCfg(t, 1_000, 0.85, 100) // 阈值 850
	tools := toolArray(strings.Repeat("t", 40_000))
	msgs := rounds(4, 0, 0, 50)
	both := &ladderBoth{
		mid:   []model.ChatMessage{model.UserMessage(markerMid)},
		build: []model.ChatMessage{model.UserMessage(markerBuild)},
	}
	in := PassInput{State: NewState(c), Cfg: c, SessionID: "s", Round: 1,
		Messages: &msgs, SystemPrompt: "SYS", Tools: tools, Build: both,
		Summarizer: countingSumm{calls: new(int)}}
	rep := New().CompactPass(in)

	if rep.Stage != StageSummarizeAll {
		t.Fatalf("固定段撑满阈值时仍应让第 4 级一试，got stage=%q blocked=%s", rep.Stage, rep.Blocked)
	}
	if historyBudget(rep.Threshold, buildmessage.EstimateRequestTokens(in.load(nil)), 0) > 0 {
		t.Fatal("夹具没造出来：固定段估算应已撑满阈值")
	}
	if both.midN != 0 {
		t.Fatalf("历史预算非正时第 3 级一次都不该试（丢光中段也进不去）：midN=%d", both.midN)
	}
	if both.buildReq.TokenBudget <= 0 {
		t.Fatalf("第 4 级的预算必须是正值，got %d", both.buildReq.TokenBudget)
	}
}

// TestLadder_EngineLevelsEatTheCheapOnesProduct 第 1 级折叠完的那一份必须是引擎那两级的输入：
// 让引擎去重压没折叠过的原文，等于把便宜一级的成果扔掉重来。
//
// 这条钉的是 run 里 `if !lv.rewritesAll { base, estBase = next, estNext }` 那一行。删掉它，
// 阶梯仍然「压得动」，面板上看不出任何异常，只有发给上游的体积白大了一圈。
func TestLadder_EngineLevelsEatTheCheapOnesProduct(t *testing.T) {
	c := ladderCfg(t, 2_000, 0.85, 100) // 阈值 1700；折叠上限 100 字符
	msgs := rounds(8, 6, 5_000, 50)
	msgs = append(msgs, chatter(20, 300)[1:]...) // 工具结果之外的大段正文：便宜两级碰不到，必须一路走到第 4 级
	stub := &ladderStub{out: []model.ChatMessage{model.UserMessage(markerBuild)}, rpt: &buildmessage.Report{Truncated: true}}
	rep, _, _ := ladderPass(t, c, stub, msgs, ModeAuto)

	if rep.Stage != StageSummarizeAll || stub.n != 1 {
		t.Fatalf("夹具应一路走到第 4 级：stage=%q build=%d blocked=%s", rep.Stage, stub.n, rep.Blocked)
	}
	if rep.Clipped == 0 {
		t.Fatal("夹具没造出来：第 1 级应真的折叠过（否则本用例没在测级间衔接）")
	}
	if !strings.Contains(dump(stub.buildIn), clipMark) {
		t.Fatal("第 4 级收到的是没折叠过的原文：第 1 级的成果被扔掉了")
	}
}

// TestLadder_PriceierLevelAdoptsOnlyWhenSmaller 第 4 级顶掉第 3 级只在**更省**时成立；
// 顶掉时读数是覆盖写的（记被采纳那一级），不是两级相加。
//
// 这条与 EngineLevelsDoNotCompound 是一对：那一侧测「贵的没赢」，这一侧测「贵的赢了」。
// 只有一侧时，`r.rep.Dropped = rpt.Dropped` 写成 `+=` 不会有人发现——因为只有两侧都被采纳过，
// 累加才会真的把同一段中段数两遍。
func TestLadder_PriceierLevelAdoptsOnlyWhenSmaller(t *testing.T) {
	c := ladderCfg(t, 400, 0.85, 100) // 阈值 340
	msgs := chatter(12, 300)
	// 第 3 级省到 620，第 4 级省到 220 ⇒ 贵的这一级这次更省，应当顶掉它。
	mid := []model.ChatMessage{model.UserMessage(markerMid), model.UserMessage(strings.Repeat("尾", 600))}
	build := []model.ChatMessage{model.UserMessage(markerBuild), model.UserMessage(strings.Repeat("尾", 200))}
	both := &ladderBoth{mid: mid, build: build}
	rep, got, _ := ladderPass(t, c, both, msgs, ModeAuto)

	if rep.Stage != StageSummarizeAll || !rep.Acted {
		t.Fatalf("第 4 级更省时应换它：stage=%q acted=%v", rep.Stage, rep.Acted)
	}
	if strings.Contains(dump(got), markerMid) {
		t.Fatal("最终那份必须是第 4 级的产物")
	}
	if rep.Dropped != 1 {
		t.Fatalf("读数只记被采纳那一级（第 4 级丢 1 条），不得与第 3 级相加：got %d", rep.Dropped)
	}
}

// TestLadder_RealEngine_Level4FiresLessThanLadderless P2 的收益必须是**实测数字**，
// 不是「多数轮次会停在便宜那两级」这句推理。
//
// 做法：把阶梯临时换成 P2 之前的形状（只剩第 4 级这一把锤子），与真四级各跑同一条增长曲线一遍，
// 比较「第 4 级触发次数」与「真烧掉的摘要调用次数」。少一次 = 少一次模型调用，
// 而模型调用是这条链路上唯一花钱的动作。
//
// 夹具刻意不配合：多数轮次塞超长工具结果（第 1~2 级能吸收），每隔几轮塞一段大正文（便宜两级碰不到，
// 只能靠引擎搬走）——两种增长都要有，否则「第 4 级一次都没跑」可能只是因为压根不需要它。
//
// 口径说明：P2 之前 prune 在会话侧是每轮无条件跑的（不在这个测量面里），所以 before 测的是
// 「提交侧只有整段摘要一种动作」那一半的增量，不是端到端的比值。
func TestLadder_RealEngine_Level4FiresLessThanLadderless(t *testing.T) {
	// 让第 2 级真的能用：默认那道「至少省 2 万 token」的门槛是给生产环境的保守值，
	// 这条曲线一轮才长几千，不放开就只有第 1 级在动。
	c := ladderCfg(t, 12_000, 0.85, 100, jsonx.NewObject().
		Put("pruneMinGainTokens", 200).Put("pruneMinChars", 300))

	type tally struct {
		level4 int // 走到第 4 级的轮数（= 花钱的轮数）
		calls  int // 真烧掉的摘要调用
		cheap  int // 停在第 1~2 级的轮数（折叠 / 清理，一条消息都不删）
		mid    int // 停在第 3 级的轮数（丢中段，也不调模型）
		acted  int // 动手过的轮数
	}
	run := func(t *testing.T, steps []ladderStep) tally {
		t.Helper()
		old := ladderSteps
		ladderSteps = steps
		defer func() { ladderSteps = old }()

		var got tally
		msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("需", 40))}
		for i := 0; i < 20; i++ {
			id := itoaStr(i)
			if i%4 == 3 {
				// 正文轮：便宜两级碰不到它。
				msgs = append(msgs,
					model.ChatMessage{Role: model.RoleAssistant, Content: strings.Repeat("思", 900),
						ToolCalls: []model.ToolCall{{ID: id, Type: "function", Name: "edit_file", Arguments: `{}`}}},
					model.ToolMessage(id, "edit_file", "ok"))
			} else {
				// 工具结果轮：一条 2600 字符的结果，折叠 / 清理就能吸收。
				msgs = append(msgs,
					model.ChatMessage{Role: model.RoleAssistant, Content: "读",
						ToolCalls: []model.ToolCall{{ID: id, Type: "function", Name: "read_file", Arguments: `{}`}}},
					model.ToolMessage(id, "read_file", strings.Repeat("结", 2_600)))
			}
			in := PassInput{State: NewState(c), Cfg: c, SessionID: "s-curve", Round: i + 1,
				Messages: &msgs, SystemPrompt: "SYS", Build: New(),
				Summarizer: countingSumm{calls: &got.calls}}
			rep := New().CompactPass(in)
			if !rep.Acted {
				continue
			}
			got.acted++
			switch rep.Stage {
			case StageSummarizeAll:
				got.level4++
			case StageDropMid:
				got.mid++
			case StageClipTool, StagePruneTool:
				got.cheap++
			}
		}
		return got
	}

	fourOnly := []ladderStep{{StageSummarizeAll, 1.0, true}} // P2 之前：只有这一把锤子
	after := run(t, ladderSteps)
	before := run(t, fourOnly)
	t.Logf("P2 前：动手 %d 轮 / 第 4 级 %d 次 / 摘要调用 %d 次；P2 后：动手 %d 轮 / 第 4 级 %d 次 / 摘要调用 %d 次 / 停在第 1~2 级 %d 轮 / 停在第 3 级 %d 轮",
		before.acted, before.level4, before.calls, after.acted, after.level4, after.calls, after.cheap, after.mid)

	if before.level4 < 2 || before.calls < 2 {
		t.Fatalf("夹具没造出来：P2 之前那条曲线应反复走到第 4 级，got level4=%d calls=%d", before.level4, before.calls)
	}
	if after.acted == 0 {
		t.Fatal("夹具没造出来：接上阶梯后一次都没压缩，等于把超限的水位放任不管")
	}
	if after.cheap == 0 {
		t.Fatal("夹具没造出来：一次都没停在第 1~2 级，本用例没测到「先便宜」这一半")
	}
	if after.level4 >= before.level4 || after.calls >= before.calls {
		t.Fatalf("接上阶梯后第 4 级触发次数必须下降：before(%d 次/调用 %d) after(%d 次/调用 %d)",
			before.level4, before.calls, after.level4, after.calls)
	}
}
