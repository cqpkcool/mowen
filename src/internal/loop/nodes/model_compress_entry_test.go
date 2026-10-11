package nodes

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/compaction"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// compactLS 在 scriptSession 之上补齐画布压缩入口要探测的两个能力：交口径（Configurer）、落审计（AuditReporter）。
//
// 它只「记账」不「做事」：CompactionEffective 原样回吐测试给的那份数，于是节点若绕过会话自己算阈值，
// 这里当场就能对出答案（见 TestModelCompressEntryUsesSessionEffective）。
type compactLS struct {
	*scriptSession
	given  compaction.NodeConfig
	eff    compaction.Effective
	audits []*daosvc.ContextCompactionRow
}

func (s *compactLS) SetNodeCompaction(in compaction.NodeConfig) { s.given = in }
func (s *compactLS) CompactionEffective() compaction.Effective  { return s.eff }
func (s *compactLS) TakeLastCompaction() *compaction.Report     { return nil }
func (s *compactLS) AppendCompactionAudit(row *daosvc.ContextCompactionRow) {
	s.audits = append(s.audits, row)
}

// longInject 一份必然越过小阈值的上游投递（中文约 1 字 ≈ 1 token）。
func longInject() string { return strings.Repeat("很长的上游观察，逐条罗列。", 120) }

func compressCtx(t *testing.T, workCfg string, script []string, eff compaction.Effective) (*NodeContext, *compactLS) {
	t.Helper()
	ctx, script0 := injectCtx(loopdao.LoopNodeModel, "n-work", workCfg, script, true)
	ls := &compactLS{scriptSession: script0, eff: eff}
	ctx.LS = ls
	// 压那份投递的调用与本轮真实调用**不在同一条会话上**（见 TestModelCompressEntryUsesDedicatedEvalSession）。
	// 这里仍让工厂回同一个桩：桩按脚本下标吐内容，于是 prompts 的顺序就是「先摘要器、后本轮模型」，
	// 而审计行与回显口径都记在这一个对象上。会话是否真的分开，由那条专测钉，不靠这里顺带证明。
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		return ls, nil
	}
	return ctx, ls
}

// smallBudget 一份「一定越过线」的口径：预算 1000、触发比例 0.5 → 阈值 500 token。
func smallBudget() compaction.Effective {
	return compaction.Effective{ContextTokenBudget: 1000, ContextCompactTriggerPercent: 0.5}
}

// TestModelCompressEntryReachesModel 压缩入口压的那一份，必须是模型真的收到的那一份。
//
// 这条是本轮改造的命门：独立节点摘掉后，入口只能作用在「本轮要交给模型的投递」上。若它仍去压
// lastOutput（内容通道），模型看到的还是原文、下游拿到的又是模型自己的回复——那次压缩谁都没读到，
// 审计表里却记了一行「压过了」。所以断言的是**顺序**：桩先被摘要器调用一次（返回压缩稿），
// 紧接着模型收到的 userText 必须是压缩稿而不是原文。
func TestModelCompressEntryReachesModel(t *testing.T) {
	original := longInject()
	ctx, ls := compressCtx(t, `{"compressMode":"force"}`, []string{"压缩后的要点", "收到，开始改造"}, smallBudget())
	ctx.Inject(original)

	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	if len(ls.prompts) != 2 {
		t.Fatalf("期望两次模型调用（摘要器 + 本轮模型），实际 %d：%q", len(ls.prompts), ls.prompts)
	}
	if !strings.Contains(ls.prompts[1], "压缩后的要点") {
		t.Fatalf("模型没收到压缩后的那份投递，入口压的东西进不了上下文：%q", ls.prompts[1])
	}
	if strings.Contains(ls.prompts[1], original) {
		t.Fatalf("模型仍收到整份原文（压缩白烧了一次调用）：%q", ls.prompts[1])
	}
	// 摘要器那次调用必须计入 run 级次数，否则节点自称没调模型（画布熔断与预算告知都会算错）。
	if *ctx.Calls != 2 {
		t.Fatalf("摘要器那次调用未计入 run 级 calls：got %d want 2", *ctx.Calls)
	}
	if len(ls.audits) != 1 {
		t.Fatalf("期望落一条 input 压缩审计，实际 %d 条", len(ls.audits))
	}
	row := ls.audits[0]
	if row == nil || row.NodeID != "n-work" || !row.Acted {
		t.Fatalf("审计行归属/结论不对：%+v", row)
	}
	if !strings.Contains(row.BeforeJSON, "很长的上游观察") {
		t.Fatalf("审计行没记下压缩前的那份原文：%q", row.BeforeJSON)
	}
}

// TestModelCompressEntryUsesDedicatedEvalSession 压那份投递用的是**另一条**会话，不是本轮模型所在的会话。
//
// 为什么值得单钉一手：把摘要器挂在 ctx.LS 上跑（#177 原来的做法）会把「把下面的内容压缩到 N 字以内…」
// 这条元指令和它的答案一并写进本轮真实上下文——模型于是看到自己刚「回答」过一遍压缩请求，
// 而紧接着的 userText 又是那份摘要，同一份内容占两处、水位反而更高。
// 所以断言的是**分布**：主会话整轮只被调用一次（就是本轮那次），摘要器那次落在评估会话上，
// 两边各一本账（审计行只由主会话那条腿落一次，评估会话不落第二份）。
func TestModelCompressEntryUsesDedicatedEvalSession(t *testing.T) {
	original := longInject()
	ctx, main := injectCtx(loopdao.LoopNodeModel, "n-work", `{"compressMode":"force"}`,
		[]string{"收到，开始改造"}, true)
	mainLS := &compactLS{scriptSession: main, eff: smallBudget()}
	evalLS := &compactLS{scriptSession: &scriptSession{given: []string{"压缩后的要点"}}, eff: smallBudget()}
	ctx.LS = mainLS
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		return evalLS, nil
	}
	ctx.Inject(original)

	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	if len(mainLS.prompts) != 1 {
		t.Fatalf("主会话本轮应只有一次模型调用（摘要器那次不许进本轮上下文）：%q", mainLS.prompts)
	}
	if !strings.Contains(mainLS.prompts[0], "压缩后的要点") || strings.Contains(mainLS.prompts[0], original) {
		t.Fatalf("模型没收到压缩后的那份投递：%q", mainLS.prompts[0])
	}
	if len(evalLS.prompts) != 1 || !strings.Contains(evalLS.prompts[0], original) {
		t.Fatalf("摘要器那次没在独立评估会话上跑（或跑错了内容）：%q", evalLS.prompts)
	}
	if *ctx.Calls != 2 {
		t.Fatalf("两次调用（评估会话压一次 + 主会话一次）未全部计入 run 级次数：got %d want 2", *ctx.Calls)
	}
	if len(mainLS.audits) != 1 || len(evalLS.audits) != 0 {
		t.Fatalf("审计行只能落一次（归主会话那条腿）：main=%d eval=%d", len(mainLS.audits), len(evalLS.audits))
	}
}

// TestModelCompressEntryOffKeepsInjection 关着的入口必须一个字都不碰：不烧摘要调用、不落审计行。
//
// off 的语义是「这一处压根没接线」（不是「判据没过」）。它最要命的写法是把一次性通道取出来又忘了
// 放回去——本轮模型就收不到上游那份投递，而画布上看起来一切正常。
func TestModelCompressEntryOffKeepsInjection(t *testing.T) {
	original := longInject()
	ctx, ls := compressCtx(t, `{"compressMode":"off"}`, []string{"不该被调用"}, smallBudget())
	ctx.Inject(original)

	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	if len(ls.prompts) != 1 {
		t.Fatalf("off 模式仍起了摘要器调用：%q", ls.prompts)
	}
	if got := ls.prompts[0]; !strings.Contains(got, original) {
		t.Fatalf("off 模式弄丢了本轮投递：%q", got)
	}
	if len(ls.audits) != 0 {
		t.Fatalf("off 模式不该在压缩审计里占行，实际 %d 条", len(ls.audits))
	}
	if ls.given.Mode != compaction.ModeOff {
		t.Fatalf("口径没交给会话：mode=%q（三条腿都按它决定动不动手）", ls.given.Mode)
	}
}

// TestModelCompressEntryUsesSessionEffective 节点压自己那份文本，用的必须是会话回显的生效参数。
//
// 节点自己按 workConfig 乘一遍阈值就是第二份判据（与 judge.go 那句「唯一实现」打架），
// 表现是「画布上填的预算只对自己这份生效、历史那侧按全局压」——面板上两份水位永远对不上。
// 桩的 CompactionEffective 固定回 1000×0.5 → 阈值 500，而节点 workConfig 故意写 1：
// 审计行里的阈值取哪个，一眼可辨。
func TestModelCompressEntryUsesSessionEffective(t *testing.T) {
	ctx, ls := compressCtx(t, `{"compressMode":"force","contextTokenBudget":1}`, []string{"压完", "回复"}, smallBudget())
	ctx.Inject(longInject())
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	if got := ls.given.Overrides.Get("contextTokenBudget"); got == nil {
		t.Fatalf("节点覆盖没有交给会话：overrides=%s", ls.given.Overrides.JSON())
	}
	if len(ls.audits) != 1 {
		t.Fatalf("期望一条压缩审计，实际 %d 条", len(ls.audits))
	}
	if got := ls.audits[0].Threshold; got != 500 {
		t.Fatalf("阈值不是会话回显的那份：got %d want 500（节点自己乘了一遍判据？）", got)
	}
}

// TestModelCompressEntryWithoutConfigurer 会话不支持压缩口径时（老测试桩、试跑包装漏转发），
// 投递必须一个字不少地到达模型：入口可以什么都不压，但绝不能把通道吞掉。
func TestModelCompressEntryWithoutConfigurer(t *testing.T) {
	ctx, script0 := injectCtx(loopdao.LoopNodeModel, "n-work", `{"compressMode":"force"}`, []string{"回复"}, true)
	original := longInject()
	ctx.Inject(original)
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	if len(script0.prompts) != 1 || !strings.Contains(script0.prompts[0], original) {
		t.Fatalf("不支持压缩的会话把上游投递弄丢了：%q", script0.prompts)
	}
}

// TestModelCompressEntryWithoutInjectionKeepsChannelClean 本轮没有上游投递时，入口什么都不该留下。
//
// 这一格是审计表口径的边界：context_compactions 里一行「压了 0 token → 0 token」既没人看得懂，
// 也会把面板上的压缩次数虚增。force 档位更要紧——它名义上会起一次模型调用，本轮明明没东西可压。
func TestModelCompressEntryWithoutInjectionKeepsChannelClean(t *testing.T) {
	ctx, ls := compressCtx(t, `{"compressMode":"force"}`, []string{"不该被调用的摘要", "回复"}, smallBudget())
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	if len(ls.prompts) != 1 {
		t.Fatalf("本轮没有投递却仍起了摘要器调用：%q", ls.prompts)
	}
	if len(ls.audits) != 0 {
		t.Fatalf("没有发生的压缩不该在审计表里占行，实际 %d 条", len(ls.audits))
	}
}

// TestCompressCfgOfReadsPanelVocabulary 面板那六个框 + 一个下拉，读进来到交给会话之间不得变形。
//
// 三条口径都是「用户看得见、代码里没信号」的：
//   - 留空 = 继承全局。把空串当成填了 0，等于用户擦掉一个框就把预算关死了，
//     而下拉还显示 auto —— 表现为「什么都没配，却再也不压」。
//   - 非法模式值回落 auto。一个手打的错值不该把整轮任务打挂（模式本来就是下拉框）。
//   - 白名单之外的键一概不交。已退出判据的参数（如 contextCompactEvery）一旦被交给会话，
//     画布上就又多了一个「填了没人读」的假旋钮，而面板上看着像配过了。
func TestCompressCfgOfReadsPanelVocabulary(t *testing.T) {
	cases := []struct {
		name     string
		cfg      string
		wantMode string
		has      []string
		lacks    []string
	}{
		{"什么都没配 = auto + 全部继承", `{}`, compaction.ModeAuto, nil, nil},
		{"留空的框不下覆盖，填了的才下", `{"contextTokenBudget":"","contextCompactTriggerPercent":60}`,
			compaction.ModeAuto, []string{"contextCompactTriggerPercent"}, []string{"contextTokenBudget"}},
		{"数字 0 是一次真覆盖（不与留空混为一谈）", `{"contextHeadProtect":0}`,
			compaction.ModeAuto, []string{"contextHeadProtect"}, nil},
		{"非法模式值回落 auto", `{"compressMode":"强制压"}`, compaction.ModeAuto, nil, nil},
		{"四个合法档位照原样交", `{"compressMode":"detect"}`, compaction.ModeDetect, nil, nil},
		{"白名单外的键不交给会话", `{"contextCompactEvery":3}`, compaction.ModeAuto, nil, []string{"contextCompactEvery"}},
	}
	for _, c := range cases {
		ctx, _ := injectCtx(loopdao.LoopNodeModel, "n-cfg", c.cfg, nil, true)
		got := compressCfgOf(ctx.Node)
		if got.Mode != c.wantMode {
			t.Errorf("%s：模式 got %q want %q", c.name, got.Mode, c.wantMode)
		}
		for _, k := range c.has {
			if !got.Overrides.Has(k) {
				t.Errorf("%s：应交给会话的 %q 没交过去（overrides=%s）", c.name, k, got.Overrides.JSON())
			}
		}
		for _, k := range c.lacks {
			if got.Overrides.Has(k) {
				t.Errorf("%s：不该交过去的 %q 交了（overrides=%s）", c.name, k, got.Overrides.JSON())
			}
		}
	}
}

// TestCompressCfgOfNeverInventsKeys 白名单就是「哪些参数真的接到了线上」的声明：面板上的框与它同进退。
//
// 名单刻意在这里**重抄一份**而不是 range compactOverrideKeys —— 拿被检对象当分母，白名单少一项时
// 两边一起缩，测试永远绿（本轮变异 N12 就是这么被抓出来又溜掉的）。跨语言那一头由 web 包的
// TestStaticCompactPanelMatchesNodeWhitelist 钉面板 ↔ 白名单，这一头钉白名单 ↔ 真下得去的键。
func TestCompressCfgOfNeverInventsKeys(t *testing.T) {
	panel := []string{
		"contextMaxTokens",
		"contextTokenBudget", "contextCharBudget", "contextCompactTriggerPercent",
		"contextHeadProtect", "contextTailRatio", "contextToolResultMaxChars",
	}
	cfg := `{"compressMode":"auto"`
	for _, k := range panel {
		cfg += `,"` + k + `":1`
	}
	ctx, _ := injectCtx(loopdao.LoopNodeModel, "n-all", cfg+"}", nil, true)
	got := compressCfgOf(ctx.Node)
	for _, k := range panel {
		if !got.Overrides.Has(k) {
			t.Errorf("面板上的 %q 下不去：白名单收了它却没交给会话（overrides=%s）", k, got.Overrides.JSON())
		}
	}
	if len(got.Overrides.Keys()) != len(panel) {
		t.Fatalf("交出去的键必须正好是面板那 %d 项，实际 %v", len(panel), got.Overrides.Keys())
	}
}
