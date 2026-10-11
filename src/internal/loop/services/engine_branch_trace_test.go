package services

import (
	"encoding/json"
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopnodes "github.com/mowen/mowen-go/src/internal/loop/nodes"
)

// 分支节点的「路由决策」到底给用户看得懂没有（2026-09-23 用户贴截图问「分支节点是否有调用模型来做判断，
// 若是节点缺少提交信息模型参数等」）。三个根因：
//   - 分支节点压根不调模型，可面板既不自证、又空着一块，于是「没有提交信息」被读成「数据丢了」；
//   - 理由只写 `e2e.pass=<bool>`，而 skipped 经 normalizeJudgment 后 Pass=true ⇒ 零产物的「不适用」
//     被渲染成「测试通过」——正好是刚被 R-21 撤掉的那套口径的镜像失效；
//   - 只透出**命中那一条**，排在它之后的规则（例如 e2e:skip）看不出「没轮到它」，
//     于是「为什么不走 skip」在 UI 上无法回答。

// TestBranchRuleReasonTriState 判定理由必须原样表达三态，尤其不能把「不适用」说成「通过」。
func TestBranchRuleReasonTriState(t *testing.T) {
	skipped := &loopnodes.Judgment{Pass: true, Skipped: true, SkipReason: "本轮无可见文件/浏览器产物"}
	passed := &loopnodes.Judgment{Pass: true, Score: 92}
	failed := &loopnodes.Judgment{Pass: false, Score: 40, Issues: []string{"按钮点不动", "标题不对"}}
	cases := []struct {
		name string
		rule *branchRule
		j    *loopnodes.Judgment
		want string
		deny string
	}{
		{"e2e/不适用带原因", &branchRule{Type: "e2e", Verdict: "skip"}, skipped,
			"E2E 判定：不适用（本轮无可见文件/浏览器产物）", "pass="},
		{"e2e/不适用无原因", &branchRule{Type: "e2e", Verdict: "skip"},
			&loopnodes.Judgment{Pass: true, Skipped: true}, "E2E 判定：不适用（未给出原因）", "pass="},
		{"e2e/通过", &branchRule{Type: "e2e", Verdict: "pass"}, passed, "E2E 判定：测试通过（score=92）", "不适用"},
		{"e2e/不通过带问题数", &branchRule{Type: "e2e", Verdict: "fail"}, failed,
			"E2E 判定：测试不通过（score=40，问题 2 条）", "不适用"},
		{"judge/不适用", &branchRule{Type: "judge", Verdict: "pass"}, skipped, "判定：不适用（score=0）", "pass="},
		{"judge/不通过", &branchRule{Type: "judge", Verdict: "fail"}, failed, "判定：不通过（score=40）", "判定：通过"},
	}
	for _, c := range cases {
		got := branchRuleReason(c.rule, newRuleEnv(c.j, "", 0))
		if got != c.want {
			t.Errorf("%s：理由期望 %q，实际 %q", c.name, c.want, got)
		}
		// 「pass=true」这种裸布尔串是本次修的病根，任何一条都不许再吐出来。
		if strings.Contains(got, c.deny) && c.deny != "" {
			t.Errorf("%s：理由里不该再出现 %q，实际 %q", c.name, c.deny, got)
		}
	}
	if r := branchRuleReason(&branchRule{Type: "e2e"}, newRuleEnv(nil, "", 0)); r != "e2e 结果缺失" {
		t.Errorf("无判定时应如实说缺失，实际 %q", r)
	}
}

// TestBranchDecisionTraceStates 规则清单要按**真实求值顺序**逐条给状态，且目标要带名字。
//
// 夹具就是 e2e-test 出厂画布的「测试收敛」：出边 seq 为 tools=1 / model=2 / end=3，
// 规则顺序为 toolcalls:any→tools、e2e:fail→model、e2e:pass→end、e2e:skip→end。
// 输入取零产物轮次（skipped、无工具调用）——这正是截图那一轮。
func TestBranchDecisionTraceStates(t *testing.T) {
	node := &loopdao.LoopNode{ID: "n-conv", Type: loopdao.LoopNodeBranch, TaskDesc: "测试收敛",
		BranchCondJSON: `{"rules":[
			{"to":"n-tools","type":"toolcalls","when":"any"},
			{"to":"n-model","type":"e2e","verdict":"fail"},
			{"to":"n-end","type":"e2e","verdict":"pass"},
			{"to":"n-end","type":"e2e","verdict":"skip"}
		],"default":"n-end"}`}
	byID := map[string]*loopdao.LoopNode{
		"n-tools": {ID: "n-tools", Type: loopdao.LoopNodeTools, TaskDesc: "执行工具"},
		"n-model": {ID: "n-model", Type: loopdao.LoopNodeModel, TaskDesc: "模型思考"},
		"n-end":   {ID: "n-end", Type: loopdao.LoopNodeEnd, TaskDesc: "结束"},
		"n-conv":  node,
	}
	outs := []*loopdao.LoopEdge{{ToNode: "n-tools", Seq: 1}, {ToNode: "n-model", Seq: 2}, {ToNode: "n-end", Seq: 3}}
	env := newRuleEnv(&loopnodes.Judgment{Pass: true, Skipped: true, SkipReason: "本轮无可见文件/浏览器产物"}, "答案正文", 0)

	got := routeNextNode(node, map[string][]*loopdao.LoopEdge{"n-conv": outs}, byID, env)
	if got != "n-end" {
		t.Fatalf("前置条件不成立：零产物应走 end，实际 %q", got)
	}
	trace := branchDecisionTrace(node, outs, byID, env, got)

	type row struct {
		Label  string `json:"label"`
		To     string `json:"to"`
		ToName string `json:"toName"`
		ToType string `json:"toType"`
		State  string `json:"state"`
	}
	var rows []row
	if err := json.Unmarshal([]byte(trace.Arr("rules").JSON()), &rows); err != nil {
		t.Fatalf("rules 不是数组：%v（%s）", err, trace.JSON())
	}
	// 4 条规则 + 1 行 default 兜底，顺序 = 出边 seq 升序 → 该出边的规则数组顺序。
	want := []row{
		{"有工具", "n-tools", "执行工具", "tools", "miss"},
		{"E2E 测试:fail", "n-model", "模型思考", "model", "miss"},
		{"E2E 测试:pass", "n-end", "结束", "end", "hit"},
		{"E2E 测试:skip", "n-end", "结束", "end", "unreached"},
		{"默认", "n-end", "结束", "end", "miss"},
	}
	if len(rows) != len(want) {
		t.Fatalf("规则行数期望 %d，实际 %d：%+v", len(want), len(rows), rows)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("第 %d 行期望 %+v，实际 %+v", i+1, want[i], rows[i])
		}
	}
	// 「skip 规则未轮到」是本轮的关键可见性：normalizeJudgment 让 Pass=true，e2e:pass 先命中，
	// 所以 e2e:skip 永远不会被求值——面板必须说出来，而不是让人以为判定错了。
	if rows[3].State != "unreached" {
		t.Errorf("e2e:skip 应标为未轮到，实际 %q", rows[3].State)
	}

	sig := trace.Obj("signals")
	if sig.Int("toolCalls") != 0 || sig.Int("outputChars") != len([]rune("答案正文")) {
		t.Fatalf("信号快照缺工具调用数或输出字符数：%s", sig.JSON())
	}
	if v := sig.Obj("judge").Str("verdict"); v != "不适用" {
		t.Errorf("信号快照的判定应渲染成「不适用」，实际 %q", v)
	}
	if r := sig.Obj("judge").Str("skipReason"); !strings.Contains(r, "无可见文件") {
		t.Errorf("skipReason 必须随快照透出（用户据此知道这轮为什么没测），实际 %q", r)
	}
	if sig.Int("planRemaining") != 0 {
		t.Errorf("无计划节点时 planRemaining 应为 0（nil 安全），实际 %d", sig.Int("planRemaining"))
	}
}

// TestBranchDecisionTraceDefaultFallback 规则全不命中时才轮到 default：那一行必须标 hit，
// 而规则各行都该是 miss。反过来，有规则命中时即使 default 指向同一目标也不许标 hit
// （否则用户会把「按规则走」读成「兜底随便走」，这是两套因果）。
func TestBranchDecisionTraceDefaultFallback(t *testing.T) {
	node := &loopdao.LoopNode{ID: "n-b", Type: loopdao.LoopNodeBranch, TaskDesc: "分支",
		BranchCondJSON: `{"rules":[{"to":"n-x","type":"score","min":90}],"default":"n-x"}`}
	byID := map[string]*loopdao.LoopNode{
		"n-b": node, "n-x": {ID: "n-x", Type: loopdao.LoopNodeEnd, TaskDesc: "结束"},
	}
	outs := []*loopdao.LoopEdge{{ToNode: "n-x", Seq: 1}}
	env := newRuleEnv(&loopnodes.Judgment{Pass: true, Score: 10}, "", 0)

	trace := branchDecisionTrace(node, outs, byID, env, "n-x")
	rows := trace.Arr("rules")
	if rows.Size() != 2 {
		t.Fatalf("应有 1 条规则 + 1 行默认，实际 %d：%s", rows.Size(), trace.JSON())
	}
	if got := rows.Obj(0).Str("state"); got != "miss" {
		t.Errorf("score 规则未达阈值应标未命中，实际 %q", got)
	}
	if got := rows.Obj(1).Str("state"); got != "hit" {
		t.Errorf("无规则命中时应由 default 兜底并标命中，实际 %q", got)
	}
	if got := rows.Obj(1).Str("label"); got != "默认" {
		t.Errorf("兜底行标签应为「默认」，实际 %q", got)
	}
}

// TestBranchDecisionTraceNoRulesConfigured 用户手画的分支可能一条规则都没配（全放行）。
// 这时清单要能区分「没规则」与「规则都不命中」，否则评估依据一节会挂出一个空壳。
func TestBranchDecisionTraceNoRulesConfigured(t *testing.T) {
	node := &loopdao.LoopNode{ID: "n-b", Type: loopdao.LoopNodeBranch, TaskDesc: "分支"}
	byID := map[string]*loopdao.LoopNode{"n-b": node, "n-x": {ID: "n-x", Type: loopdao.LoopNodeEnd, TaskDesc: "结束"}}
	outs := []*loopdao.LoopEdge{{ToNode: "n-x", Seq: 1}}
	trace := branchDecisionTrace(node, outs, byID, newRuleEnv(nil, "", 0), "n-x")
	if n := trace.Arr("rules").Size(); n != 0 {
		t.Fatalf("无规则时不该编出行来，实际 %d 条：%s", n, trace.JSON())
	}
	if v := trace.Obj("signals").Obj("judge").Str("verdict"); v != "无判定" {
		t.Errorf("上游没有判定时应写「无判定」，实际 %q", v)
	}
}
