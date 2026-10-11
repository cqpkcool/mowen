package compaction

// 本文件钉优化方案 §3 的健壮性不变量里此前**没有对应用例**的那几条：
//   - 1 任何压缩失败维持原消息，绝不上抛；
//   - 8 空 / 全 NOTICE / 单条输入不 panic。
//
// 其余几条已有归属，这里不重复：工具组原子（compactor 的 tail 用例）、压完不得变大
// （wouldGrow + 阶梯回滚）、至少留一条 user（fullreplace 的三条 user 保留用例）、
// 缺读数退回纯估算（anchorTo 的五格边界）、一次性块不累积（splitForResummary）。
//
// 为什么这些边界值得单独一份：它们全是「什么都不发生」的分支。判据、阶梯、审计的用例
// 都跑在**有内容可压**的现场上，于是「传进来一份空/畸形现场」这类形状一旦退化，
// 坏法是抛 panic 打断整轮任务（47 分钟的长任务就是这么没的），而不是算错一个数。

import (
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// TestCompactPass_NilGuardsReturnReadingNotPanic 缺现场（nil 状态 / nil 消息指针 / nil 门面）时
// 必须回一份能落库的报告，而不是 panic，也不是什么都不返回。
//
// 三种 nil 各自的来历都是真的：State 为 nil = 调用方忘了初始化（测试桩、老会话重建）；
// Messages 为 nil = 会话侧那格还没接；Service 为 nil = 门面没注入（DAO 之外的可选装配）。
func TestCompactPass_NilGuardsReturnReadingNotPanic(t *testing.T) {
	c := paramsCfg(t, 1000, 0.85)
	msgs := []model.ChatMessage{model.UserMessage("就一句")}

	cases := []struct {
		name string
		svc  *Service
		in   PassInput
	}{
		{"缺状态", New(), PassInput{Cfg: c, Mode: ModeAuto, Messages: &msgs, SessionID: "s-nil-1"}},
		{"缺消息指针", New(), PassInput{State: NewState(c), Cfg: c, Mode: ModeAuto, SessionID: "s-nil-2"}},
		{"门面为 nil", nil, PassInput{State: NewState(c), Cfg: c, Mode: ModeAuto, Messages: &msgs, SessionID: "s-nil-3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep := tc.svc.CompactPass(tc.in)
			// 兜底点排在 Budget / Effective 两格填好**之后**：调用方拿到的一定是「没动手」，
			// 但仍看得见当次口径（日志与面板靠它答「按哪套参数判的」）。
			if rep.Acted || rep.WouldAct {
				t.Fatalf("%s：缺现场绝不能声称动了手或该动手：%+v", tc.name, rep)
			}
			if rep.Budget != 1000 || rep.Effective.ContextTokenBudget != 1000 {
				t.Fatalf("%s：口径两格应在兜底之前就填好（否则事后无从知道按什么判）：%+v", tc.name, rep.Effective)
			}
			if rep.Mode != ModeAuto {
				t.Fatalf("%s：模式要原样回显（缺省补 auto 这件事只有一个出处）：%q", tc.name, rep.Mode)
			}
		})
	}
}

// TestCompact_EdgeInputsKeepEveryMessageOrNothingAtAll 引擎在最畸形现场上的两条底线：
// 不 panic，且**绝不静默造出内容**（没东西可压时原样交回，让调用方自己决定）。
//
// 全 NOTICE 这一格是真实形状：NOTICE（🧹 那条播报）只在用户界面出现、绝不进模型输入，
// 而一份「除了播报什么都没剩下」的历史是压缩链路上完全可能的一站。
func TestCompact_EdgeInputsKeepEveryMessageOrNothingAtAll(t *testing.T) {
	cases := []struct {
		name string
		hist []model.ChatMessage
		// wantLen 压缩后的条数上界断言：-1 = 只要求不 panic 且不新增内容。
		wantLen int
	}{
		{"空历史", nil, 0},
		{"全 NOTICE", []model.ChatMessage{
			{Role: model.RoleNotice, Content: "🧹 已压缩上下文"},
			{Role: model.RoleNotice, Content: "🧹 已压缩上下文"},
		}, 0},
		{"单条短消息在预算内", []model.ChatMessage{model.UserMessage("很短的一句")}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := NewDefaultCompactor().Compact(tc.hist, buildmessage.Request{CharBudget: 4000})
			if tc.wantLen >= 0 && len(out) != tc.wantLen {
				t.Fatalf("%s：条数应为 %d，实际 %d（角色=%v）", tc.name, tc.wantLen, len(out), rolesOf(out))
			}
			for _, m := range out {
				if m.Role == model.RoleNotice {
					t.Fatalf("NOTICE 绝不进模型输入，压缩后却还留着：%q", m.Content)
				}
			}
		})
	}
}

// TestCompact_SingleOversizedMessageKeepsAUser 只剩一条、且它本身就超预算时：宁可超也要留着它。
//
// 这条钉的是不变量 4 的最坏形状：上游网关对「没有 user 角色」直接 400 判死整轮 loop，
// 而「上下文里只剩一条超长用户输入」是压缩退化后完全能到达的状态。
// 丢它换来的「达标」是假的——那一轮根本发不出去。
func TestCompact_SingleOversizedMessageKeepsAUser(t *testing.T) {
	hist := []model.ChatMessage{model.UserMessage(strings.Repeat("很", 5000))}
	out, _ := NewDefaultCompactor().Compact(hist, buildmessage.Request{CharBudget: 100})
	users := 0
	for _, m := range out {
		if m.Role == model.RoleUser {
			users++
		}
	}
	if users == 0 {
		t.Fatalf("超预算也不能把唯一的 user 丢掉（上游会 400 判死整轮），实际剩 %d 条：%q", len(out), rolesOf(out))
	}
}

// TestCompactText_CompressorErrorKeepsOriginal 摘要器报错时原样交回，且原因可解释。
//
// 与「模型没吐正文」(fromModel=false) 同一条处置：两条都是 build_failed。
// 这条之所以关键：错误若上抛，画布节点会失败、整轮任务被打挂——压缩是护栏，
// 护栏自己搭不起来绝不能反过来把被保护的东西判死。
func TestCompactText_CompressorErrorKeepsOriginal(t *testing.T) {
	original := strings.Repeat("上游观察内容。", 200)
	rep, got := CompactText(TextInput{
		Text:   original,
		Params: Params{tokenBudget: 1000, triggerPercent: 0.5},
		Mode:   ModeAuto,
		Compress: func(string) (string, bool, error) {
			return "半截结果（上游已报错）", true, errStub
		},
	})
	if rep == nil {
		t.Fatal("有文本就必须有报告（nil 只留给空投递）")
	}
	if got != original {
		t.Fatal("摘要器报错时必须原样交回")
	}
	if rep.Blocked != BlockedBuildFailed {
		t.Fatalf("未动手的原因应记 build_failed（护栏自己搭不起来），got %q", rep.Blocked)
	}
	if rep.Acted {
		t.Fatal("报错不可能算动手")
	}
}

// TestCompactPass_EmptyBuildResultKeepsMessages 阶梯交出空结果时维持原消息，不落「压过了」的账。
//
// 这是不变量 1 最深的一手：报告说 acted 而消息没变（或变空）时，坏法是把整份历史清空——
// 模型下一轮收到的就只剩系统提示。
func TestCompactPass_EmptyBuildResultKeepsMessages(t *testing.T) {
	c := paramsCfg(t, 1000, 0.5)
	msgs := []model.ChatMessage{
		model.UserMessage(strings.Repeat("问", 900)),
		model.AssistantMessage(strings.Repeat("答", 900), nil),
	}
	before := append([]model.ChatMessage{}, msgs...)
	rep := New().CompactPass(PassInput{
		State: NewState(c), Cfg: c, Mode: ModeAuto, Messages: &msgs,
		SessionID: "s-empty-build", SystemPrompt: "SYS",
		Build: stubBuilder{out: nil, rpt: &buildmessage.Report{}},
	})
	if rep.Acted {
		t.Fatalf("空结果不得记为动手：%+v", rep)
	}
	if rep.Blocked != BlockedBuildFailed {
		t.Fatalf("空结果的原因应是 build_failed，got %q", rep.Blocked)
	}
	if len(msgs) != len(before) {
		t.Fatalf("原消息被改动了：%d 条 → %d 条", len(before), len(msgs))
	}
	for i := range before {
		if msgs[i].Content != before[i].Content {
			t.Fatalf("第 %d 条被就地改写（失败必须一字不动）", i)
		}
	}
}

// rolesOf 失败信息用的角色串（只看角色，避免把 5000 字内容整段打进日志）。
func rolesOf(ms []model.ChatMessage) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Role)
	}
	return out
}

// errStub 摘要器故障用的错误值。
var errStub = errors.New("摘要器故障（用例注入）")
