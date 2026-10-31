package dao

// 节点接口声明表自身的判据。
//
// 这一族测试要防的是「判据静默失效」的三种形状：
//   - 表里少一类节点：EdgeVerdictOf 对未登记类型**放行**，于是新节点类型天生不受任何约束，
//     而页签上那一格是空的——全绿，没有任何一处会报错；
//   - 某条必需通道没有任何节点写入：判据永远判不兼容，那张卡片在画布上连不上任何上游；
//   - 被拒的类型对多了一对或少了一对：判据收紧会拦掉出厂画布的连法，判据放松等于没写。
//     所以下面把被拒清单**穷尽**登记（多一条少一条都判红），而不是只抽查几条。
//
// 分母刻意在这里重抄一份（wantTypes 那张表），而不是 range ifaceTypeKeys——
// 拿被检对象当分母时，表里少一项，用例跟着少一项，照样全绿。

import (
	"strings"
	"testing"
)

// wantTypes 前端 AL_PALETTE 的逐字镜像：类型键与中文名两处都比。
// 新增节点类型必须同时进 ifaceSpecs / ifaceTypeKeys 与这张表，漏任何一处这里判红。
var wantTypes = []struct {
	key   string
	label string
}{
	{LoopNodeStart, "开始"},
	{LoopNodeModel, "模型"},
	{LoopNodeTools, "工具"},
	{LoopNodePlan, "规划"},
	{LoopNodeSummarize, "观察摘要"},
	{LoopNodeCompress, "分层压缩"},
	{LoopNodeKnowledge, "知识库检索"},
	{LoopNodeWordTemplate, "Word 样式加载"},
	{LoopNodeModelConstraint, "模型调用约束"},
	{LoopNodeRepl, "代码执行"},
	{LoopNodeJudge, "判定"},
	{LoopNodeBranch, "分支"},
	{LoopNodeIntent, "意图"},
	{LoopNodeValidate, "闸门"},
	{LoopNodeE2E, "E2E测试"},
	{LoopNodeTemplateRender, "渲染并导出"},
	{LoopNodeEnd, "结束"},
}

// TestNodeInterfaceTableCoversEveryType 表必须穷尽 17 类节点，顺序与键、中文名都对得上。
func TestNodeInterfaceTableCoversEveryType(t *testing.T) {
	if len(ifaceSpecs) != len(ifaceTypeKeys) {
		t.Fatalf("ifaceSpecs %d 条与 ifaceTypeKeys %d 条不同序：类型键会与声明错位", len(ifaceSpecs), len(ifaceTypeKeys))
	}
	if len(wantTypes) != len(ifaceTypeKeys) {
		t.Fatalf("本用例的分母（%d）与表里的类型数（%d）不一致：有一类没登记或被漏删", len(wantTypes), len(ifaceTypeKeys))
	}
	for i, w := range wantTypes {
		if ifaceTypeKeys[i] != w.key {
			t.Errorf("第 %d 类键是 %s，期望 %s（顺序即前端 AL_PALETTE 顺序）", i, ifaceTypeKeys[i], w.key)
		}
		if got := LoopNodeLabel(w.key); got != w.label {
			t.Errorf("类型 %s 的中文名是 %q，期望 %q", w.key, got, w.label)
		}
	}
	for _, n := range NodeInterfaces() {
		if n.Summary == "" {
			t.Errorf("类型 %s 没有接口小结：页签顶部会空一格", n.Type)
		}
	}
	// 退役的 compact 不在表里：它只服务 v10 迁移与防复活围栏，画布上新建不出来。
	if _, ok := specOf(LoopNodeCompact); ok {
		t.Error("退役类型 compact 不该再进接口表")
	}
}

// TestNodeInterfaceRowShapeIsConsistent 逐条声明的内部一致性：
// 必需通道要有输入侧说明、写入通道要有输出侧说明、所有通道名都要在 sigOrder 里登记过。
func TestNodeInterfaceRowShapeIsConsistent(t *testing.T) {
	for i, s := range ifaceSpecs {
		typ := ifaceTypeKeys[i]
		for _, r := range s.requires {
			if _, ok := s.reads[r]; !ok {
				t.Errorf("%s：必需输入 %s 没有输入侧说明（页签上会显示成空白一行）", typ, r)
			}
		}
		for _, w := range s.writes {
			if _, ok := s.writeNotes[w]; !ok {
				t.Errorf("%s：写入通道 %s 没有输出侧说明", typ, w)
			}
			if _, ok := s.codeRefs[w]; !ok {
				t.Errorf("%s：写入通道 %s 没有真实读写点（代码出处）", typ, w)
			}
		}
		for ch := range s.reads {
			if indexOfSig(ch) < 0 {
				t.Errorf("%s：输入侧引用了未登记的通道 %s", typ, ch)
			}
			// 输入表每一格都要有真读取点：只写「读得到 / 读不到」而不指到代码，
			// 页签就变成一份没人核对过的说明书（这一族要治的正是这个）。
			if strings.TrimSpace(s.readRefOf(ch)) == "" {
				t.Errorf("%s：输入通道 %s 没有读取点（readRefs/codeRefs 两格都空）", typ, ch)
			}
		}
		for ch := range s.writeNotes {
			if !hasSignal(s.writes, ch) {
				t.Errorf("%s：给 %s 写了输出说明，但它不在 writes 里（说明挂在一格不存在的输出上）", typ, ch)
			}
		}
		if s.label == "" {
			t.Errorf("第 %d 类节点没有中文名", i)
		}
	}
}

// indexOfSig 通道在 sigOrder 里的位置；-1 表示没登记。
func indexOfSig(name string) int {
	for i, s := range sigOrder {
		if s == name {
			return i
		}
	}
	return -1
}

// TestEveryRequiredSignalHasAWriter 每条被当作必需输入的通道都必须有节点写入它，
// 且「开始」与「结束」都不许是写入者（它们一个不产出、一个是终端）。
func TestEveryRequiredSignalHasAWriter(t *testing.T) {
	needed := map[string]bool{}
	for _, s := range ifaceSpecs {
		for _, r := range s.requires {
			needed[r] = true
		}
	}
	for sig := range needed {
		writers := writersOf(sig)
		if len(writers) == 0 {
			t.Fatalf("必需输入通道 %s 没有任何节点写入：需要它的节点在画布上连不出合法上游", sig)
		}
		for _, w := range writers {
			if w == LoopNodeStart || w == LoopNodeEnd {
				t.Fatalf("通道 %s 的写入者里出现了 %s：开始不产出、结束是终端", sig, w)
			}
		}
	}
}

// TestStartProvidesNothing 「开始」递给下游的通道集必须是空集——
// 整个「开始后面不许接判定/摘要/结束」这条判据的立足点就是它。
func TestStartProvidesNothing(t *testing.T) {
	s, ok := specOf(LoopNodeStart)
	if !ok {
		t.Fatal("表里没有 start")
	}
	if got := providesOf(s); len(got) != 0 {
		t.Fatalf("start 的产出集应为空，实际 %v", got)
	}
	if s.passthrough {
		t.Fatal("start 不该被标成透传：它前面没有任何通道可透传")
	}
}

// blockedPair 一对被接口判据拒绝的连线（from → to）。
type blockedPair struct{ from, to string }

func (b blockedPair) String() string { return b.from + " → " + b.to }

// wantBlocked 被拒类型对的穷尽清单。分四组登记，每组就是一段判据：
//
// A 组：结束是终端，任何出边都不许有（18 对）。
// B 组：开始是起点，任何入边都不许有（end → start 已被 A 组先拦，故 17 对）。
// C 组：「执行工具」只执行 tool_calls，而 tool_calls 只有模型与 E2E 的 ask 阶段写入；
//
//	判定/闸门/E2E/分支/意图分流/模板渲染把它原样透传，所以「分流 → 执行工具」这类出厂连法仍然合法。
//	这一组登记的是**不产 tool_calls、也不透传**的那些：两枚注入型节点（知识库检索 / Word 样式加载）
//	往内容通道和投递通道里写东西，但下游「执行工具」收不到调用请求；
//	模型调用约束（写四格但不透传）与文档转换（改写内容通道）同理。
//
// D 组：内容通道 last_output 由除 start 之外的所有产出/透传节点持有，所以只有 start 供不出。
//
//	Word 样式加载与模型调用约束不在 D 组：它们都不要求任何输入（后者空要求，原料走
//	intentSource 那把尺回落任务原文），所以 start → 它们 合法（与 knowledge 同一形状）。
//
// E 组：两枚分流节点相邻——后者读到的是同一份判定，必然选同一条边。
var wantBlocked = func() []blockedPair {
	var out []blockedPair
	all := []string{
		LoopNodeStart, LoopNodeModel, LoopNodeTools, LoopNodePlan, LoopNodeSummarize,
		LoopNodeCompress, LoopNodeKnowledge, LoopNodeWordTemplate, LoopNodeModelConstraint,
		LoopNodeRepl, LoopNodeJudge, LoopNodeBranch, LoopNodeIntent, LoopNodeValidate, LoopNodeE2E,
		LoopNodeTemplateRender, LoopNodeEnd,
	}
	// A 组
	for _, to := range all {
		out = append(out, blockedPair{LoopNodeEnd, to})
	}
	// B 组
	for _, from := range all {
		if from == LoopNodeEnd {
			continue
		}
		out = append(out, blockedPair{from, LoopNodeStart})
	}
	// C 组
	for _, from := range []string{LoopNodeStart, LoopNodeTools, LoopNodePlan, LoopNodeSummarize,
		LoopNodeCompress, LoopNodeKnowledge, LoopNodeWordTemplate, LoopNodeRepl,
		LoopNodeModelConstraint, LoopNodeTemplateRender} {
		out = append(out, blockedPair{from, LoopNodeTools})
	}
	// D 组：start 后面接不上任何需要那份产出的节点
	for _, to := range []string{LoopNodeSummarize, LoopNodeCompress, LoopNodeRepl,
		LoopNodeJudge, LoopNodeValidate, LoopNodeE2E, LoopNodeTemplateRender,
		LoopNodeEnd} {
		out = append(out, blockedPair{LoopNodeStart, to})
	}
	// E 组
	for _, from := range []string{LoopNodeBranch, LoopNodeIntent} {
		for _, to := range []string{LoopNodeBranch, LoopNodeIntent} {
			out = append(out, blockedPair{from, to})
		}
	}
	return out
}()

// TestEdgeVerdictBlockedPairsAreExhaustive 穷尽比对：判据多拦一对、少拦一对，都判红。
func TestEdgeVerdictBlockedPairsAreExhaustive(t *testing.T) {
	want := map[blockedPair]bool{}
	for _, p := range wantBlocked {
		if want[p] {
			t.Fatalf("清单里重复登记 %v", p)
		}
		want[p] = true
	}
	got := map[blockedPair]bool{}
	matrix := EdgeVerdictMatrix()
	for from, row := range matrix {
		for to, v := range row {
			if !v.OK {
				got[blockedPair{from, to}] = true
				if v.Reason == "" {
					t.Errorf("%s → %s 被拒却没有中文理由（前端拖线的告警会是空白）", from, to)
				}
			}
		}
	}
	for p := range want {
		if !got[p] {
			t.Errorf("判据放过了 %v：这条连法本该被拒", p)
		}
	}
	for p := range got {
		if !want[p] {
			t.Errorf("判据新拦了 %v：清单里没有这一对（收紧判据要先把出厂画布逐条重验）", p)
		}
	}
	if len(got) != len(want) {
		t.Errorf("被拒对数 %d，期望 %d", len(got), len(want))
	}
}

// TestEdgeVerdictAllowsFactoryWiring 出厂画布上真实存在的四种连法，逐条点名放行。
// 这一组是判据的反向承重墙：它们一旦被拦，出厂模板就跑不通了。
func TestEdgeVerdictAllowsFactoryWiring(t *testing.T) {
	allow := []blockedPair{
		{LoopNodeStart, LoopNodeModel},
		{LoopNodeStart, LoopNodePlan},
		{LoopNodeStart, LoopNodeKnowledge},
		{LoopNodeStart, LoopNodeIntent},
		{LoopNodeStart, LoopNodeBranch},
		{LoopNodeModel, LoopNodeTools},
		{LoopNodeE2E, LoopNodeTools},
		// 透传三例：分流 / 判定 / 闸门后面接执行工具，出厂模板全靠它们成立。
		{LoopNodeBranch, LoopNodeTools},
		{LoopNodeIntent, LoopNodeTools},
		{LoopNodeJudge, LoopNodeTools},
		{LoopNodeValidate, LoopNodeTools},
		{LoopNodeBranch, LoopNodeE2E},
		{LoopNodeBranch, LoopNodeEnd},
		{LoopNodeJudge, LoopNodeBranch},
		{LoopNodeTools, LoopNodeModel},
		{LoopNodeRepl, LoopNodeBranch},
		{LoopNodeKnowledge, LoopNodeModel},
		{LoopNodeTools, LoopNodeSummarize},
		{LoopNodeModel, LoopNodeEnd},
		// 简历成稿环（出厂那几步）：约束节点不要求输入，所以能直接挂在开始后面；
		// 渲染并导出那一格改写内容通道（交逐条收据），出口节点读的就是它那份。
		{LoopNodeStart, LoopNodeModelConstraint},
		{LoopNodeKnowledge, LoopNodeModelConstraint},
		{LoopNodeModelConstraint, LoopNodeTemplateRender},
		{LoopNodeModelConstraint, LoopNodeEnd},
		{LoopNodeTemplateRender, LoopNodeEnd},
		// 判负回炉：约束节点写判定通道，分支据此把这一份送回约束节点重跑（它自己透传）。
		{LoopNodeModelConstraint, LoopNodeBranch},
		{LoopNodeBranch, LoopNodeModelConstraint},
		{LoopNodeModelConstraint, LoopNodeJudge},
		{LoopNodeTemplateRender, LoopNodeModel},
	}
	for _, p := range allow {
		if ok, reason := EdgeVerdictOf(p.from, p.to); !ok {
			t.Errorf("出厂连法 %s(%s) → %s(%s) 被判拒：%s", p.from, LoopNodeLabel(p.from), p.to, LoopNodeLabel(p.to), reason)
		}
	}
}

// TestEdgeVerdictReasonNamesTheMissingInterface 拒绝理由必须点名缺的通道与能给的一方，
// 而不是只说「不兼容」——用户要知道该接什么。
func TestEdgeVerdictReasonNamesTheMissingInterface(t *testing.T) {
	cases := []struct {
		from, to   string
		wantSubstr []string
	}{
		// 点名一律带书名号：不带的话「工具」会被「工具调用请求」顺带满足，那一格就变成恒真。
		{LoopNodePlan, LoopNodeTools, []string{"「工具」", "工具调用请求", "「模型」", "「E2E测试」"}},
		{LoopNodeStart, LoopNodeJudge, []string{"「判定」", "上游产出文本", "「模型」", "「开始」"}},
		{LoopNodeBranch, LoopNodeIntent, []string{"透传", "同一份判定"}},
		// 落地那两枚文件节点：拒绝理由同样要点名缺的通道和能给的那几类，不能只说「不兼容」。
		{LoopNodeModelConstraint, LoopNodeTools, []string{"「工具」", "工具调用请求", "「模型」", "「E2E测试」"}},
		{LoopNodeStart, LoopNodeTemplateRender, []string{"「渲染并导出」", "上游产出文本", "「模型调用约束」"}},
	}
	for _, c := range cases {
		ok, reason := EdgeVerdictOf(c.from, c.to)
		if ok {
			t.Fatalf("%s → %s 本该被拒", c.from, c.to)
		}
		for _, want := range c.wantSubstr {
			if !strings.Contains(reason, want) {
				t.Errorf("%s → %s 的理由里没有 %q：\n%s", c.from, c.to, want, reason)
			}
		}
	}
}

// TestUnknownTypePassesThrough 未登记类型（存量画布里的退役节点）放行：
// 这份判据只服务新建连线，不许把没登记的类型变成连线障碍。
func TestUnknownTypePassesThrough(t *testing.T) {
	for _, from := range []string{"compact", "unknown_type"} {
		if ok, _ := EdgeVerdictOf(from, LoopNodeModel); !ok {
			t.Errorf("未登记类型 %s 到模型被拒：存量画布会连不出边", from)
		}
	}
	// 但终端语义与登记无关：end 作源、start 作目标照旧拦。
	if ok, _ := EdgeVerdictOf("unknown_type", LoopNodeStart); ok {
		t.Error("开始节点收到入边却放行")
	}
	if ok, _ := EdgeVerdictOf(LoopNodeEnd, "unknown_type"); ok {
		t.Error("结束节点发出连线却放行")
	}
}

// TestDocMatrixIsFullyPopulated 交付给前端的份必须 15×15 全填：
// 前端拖线是纯查表，缺格就等于那一格没有判据。
func TestDocMatrixIsFullyPopulated(t *testing.T) {
	doc := NodeInterfaceDocOf()
	if len(doc.Types) != len(wantTypes) {
		t.Fatalf("types %d 条，期望 %d", len(doc.Types), len(wantTypes))
	}
	if len(doc.Matrix) != len(wantTypes) {
		t.Fatalf("矩阵 %d 行，期望 %d", len(doc.Matrix), len(wantTypes))
	}
	for _, from := range ifaceTypeKeys {
		row, ok := doc.Matrix[from]
		if !ok {
			t.Fatalf("矩阵缺行 %s", from)
		}
		if len(row) != len(wantTypes) {
			t.Errorf("矩阵 %s 行只有 %d 格，期望 %d", from, len(row), len(wantTypes))
		}
		for _, to := range ifaceTypeKeys {
			if _, ok := row[to]; !ok {
				t.Errorf("矩阵缺格 %s → %s：前端查不到这一格就不拦", from, to)
			}
		}
	}
	// 页签要能报出「可接的上游 / 下游」，两份清单都得非空（start 的 upstream 天生为空除外）。
	for _, n := range doc.Types {
		if n.Type == LoopNodeStart {
			if len(n.UpstreamOK) != 0 {
				t.Errorf("start 不该有可接的上游：%v", n.UpstreamOK)
			}
		} else if len(n.UpstreamOK) == 0 {
			t.Errorf("%s 没有任何可接的上游类型：那张卡片在画布上连不出合法连线", n.Type)
		}
		if n.Type != LoopNodeEnd && len(n.DownstreamOK) == 0 {
			t.Errorf("%s 没有任何可接的下游类型", n.Type)
		}
	}
}
