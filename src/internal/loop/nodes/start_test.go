package nodes

// 开始节点 request_json 里「任务」那两个键的分工（2026-10-07，面板 A8 那一条红了很久）。
//
// 为什么钉这一格：开始节点**从不**把任务追加进上下文（注入发生在首个 model 节点），
// 于是 text 在「已注入 / 已由调度器落库」那两条分支上是空的，而面板的「任务注入」那一节
// 只读 text ⇒ 凡是跑过第二轮的会话，那一节就只剩一行「状态：已注入（跳过重复）」，
// 任务本身一个字都不露面——一节顶着「任务」的名字却不给任务。
//
// 修法是**加一个只作用于展示的键** task（恒为任务原文），而不是往 text 里回填原文：
// 后者会让这一节开始声称本节点注入了它，正是 [[project-canvas-round2-copy-parity]] 那轮
// 用 TestStaticStartCopyDoesNotClaimInjection 明令禁止的形状。所以本用例同时钉住反面：
// text 与 contextInit.user 在已注入时**必须**还是空的。

import (
	"encoding/json"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

const startProbeTask = "把开始节点的任务文本修好"

// runStartExecutor 只给 StartExecutor 真读的那几个字段，其余留零值（它对 nil 都兜得住）。
func runStartExecutor(t *testing.T, injected bool, userPersisted bool) map[string]any {
	t.Helper()
	if injected && userPersisted {
		t.Fatal("夹具前提：两个标志同时为真代表不了两条分支")
	}
	flag := new(bool)
	*flag = injected
	ctx := &NodeContext{
		NodeRun:       &loopdao.LoopNodeRun{RunID: "run", NodeID: "n_start"},
		Task:          startProbeTask,
		TaskInjected:  flag,
		UserPersisted: userPersisted,
	}
	if _, _, err := (&StartExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("StartExecutor.Execute 报错：%v", err)
	}
	var plan map[string]any
	if err := json.Unmarshal([]byte(ctx.NodeRun.RequestJSON), &plan); err != nil {
		t.Fatalf("request_json 解析不出对象：%v", err)
	}
	return plan
}

func planSection(t *testing.T, plan map[string]any, key string) map[string]any {
	t.Helper()
	sub, ok := plan[key].(map[string]any)
	if !ok {
		t.Fatalf("request_json 里没有 %q 这一节（键名漂了就是面板读空）", key)
	}
	return sub
}

// TestStartTaskKeepsOriginalTextForDisplay 三条分支都必须看得见任务原文。
func TestStartTaskKeepsOriginalTextForDisplay(t *testing.T) {
	cases := []struct {
		name          string
		injected      bool
		userPersisted bool
		wantText      string // 本节点真正追加的那份
	}{
		{"未注入：text 就是原文", false, false, startProbeTask},
		{"首个模型节点已注入：text 空", true, false, ""},
		{"调度器已落库：text 空", false, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan := runStartExecutor(t, c.injected, c.userPersisted)
			task := planSection(t, plan, "taskInjection")
			if got := task["text"]; got != c.wantText {
				t.Fatalf("text=%v，期望 %q（text 的口径是「本节点追加的那份」，不是原文）", got, c.wantText)
			}
			if got := task["task"]; got != startProbeTask {
				t.Fatalf("task=%v，期望恒为任务原文 %q（面板那一节的展示位就靠它）", got, startProbeTask)
			}
			// 反面：展示用的那份不许渗进上下文口径。
			ctxInit := planSection(t, plan, "contextInit")
			if got := ctxInit["user"]; got != c.wantText {
				t.Fatalf("contextInit.user=%v，期望 %q：已注入时这里必须还是空的，"+
					"否则开始节点就在假装自己注入了任务", got, c.wantText)
			}
		})
	}
}
