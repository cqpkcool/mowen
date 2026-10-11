package services_test

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// helloQnLS 演的是 2026-09-22 那次真实事故里的模型行为，而不是一个配合的理想模型：
// 正常提问只回文本（零产物）；但只要提示词里出现 A 闸门当年的回炉文案（「可测产物」「请先用工具」
// 「write_file」），它就照指示去写文件——于是产物落进清单，A 闸门永久不再命中，
// 一次 hello 滚成 14 次模型执行 / 175.5s（run lr-mucu0cfendaf7ec，凭空造出一整套数据分析项目）。
//
// 桩必须这么"不配合"，围栏才有意义：配合的模型在任何一版实现下都只会走两轮，
// 抓不到「把补齐交付物当成新任务」这条真正的点火路径。
type helloQnLS struct {
	stubCompact
	prompts []string // 每次 ModelStep 收到的 userText（顺序即模型被叫起来的顺序）
	compl   int      // 「看到回炉文案就去写文件」的次数
}

func (s *helloQnLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.prompts = append(s.prompts, userText)
	if m := e2eAskPathRe.FindStringSubmatch(userText); m != nil {
		// e2e 节点按路径要 spec：照给（不落盘，ToolsStep 只记录）。
		return &model.ChatResponse{Content: "按要求交付 spec",
			ToolCalls: []model.ToolCall{fileWriteCall(m[1])}}, nil
	}
	for _, bait := range []string{"可测产物", "请先用工具", "write_file"} {
		if strings.Contains(userText, bait) {
			s.compl++
			return &model.ChatResponse{Content: "好的，我先把交付物写下来",
				ToolCalls: []model.ToolCall{fileWriteCall("report.txt")}}, nil
		}
	}
	return &model.ChatResponse{Content: "你好！有什么可以帮你的？"}, nil
}

func (s *helloQnLS) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *helloQnLS) SessionID() string                                     { return "sess-hello-qn" }
func (s *helloQnLS) Close()                                                {}

// TestZeroArtifactChatRunsModelOnce 是 e2e-test 画布上「一句 hello」的**工作量上界**：
// 整轮只允许 1 次模型执行、0 次工具执行、1 次 e2e 进入，且 e2e 以「不适用」跳过收口。
//
// 为什么必须在引擎级、用出厂画布测：nodes 包单测只能证明闸门自身零成本，而事故出在**回炉那条边**上
// （e2e:fail→model 让模型又生成一轮，并把它推进「补交付物」的任务里）。上界要钉的是整条链的总花费，
// 只有真图跑得起来才算数。同理，判据不能用「耗时」——本机假会话快到并列，要用**执行次数**。
//
// 上界=1 的依据是产品口径：三态判定里「本轮没有可测产物」属**不适用**，既不是通过也不是不通过，
// 因此不该触发任何修复回环（见 nodes.E2EExecutor 的 A 闸门注释）。
func TestZeroArtifactChatRunsModelOnce(t *testing.T) {
	fakeEnvTriple(t) // 把「本机有没有浏览器」钉成有：否则环境闸门先 skip，测不到 A 闸门那条路

	ls := &helloQnLS{}
	eng, nodeOf, runsOf := newE2ECanvasEngine(t, ls)

	run, err := eng.RunForWorker("w-e2e-ask", "hello", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done，实际 %s / %s（模型提示词 %q）", run.Status, run.ErrorMsg, ls.prompts)
	}

	// ① 上界：模型执行次数 == 1（纯问答该烧的那一次，不多不少）。
	if n := len(ls.prompts); n != 1 {
		t.Fatalf("零产物问答轮次的模型执行次数应为 1，实际 %d（提示词 %q）", n, ls.prompts)
	}
	modelNode := nodeOf(loopdao.LoopNodeModel)
	if modelNode == nil {
		t.Fatal("出厂 e2e-test 画布上没有 model 节点")
	}
	if n := len(runsOf(run.ID, modelNode.ID)); n != 1 {
		t.Fatalf("model 节点应执行 1 次，实际 %d 次（提示词 %q）", n, ls.prompts)
	}
	// ② 回炉那条边不能被点着：模型一次都不该看到闸门的文案。
	if ls.compl > 0 {
		t.Fatalf("模型 %d 次看到「去补交付物」的回炉文案并照做（这就是 14 次调用的起点），提示词 %q",
			ls.compl, ls.prompts)
	}
	toolsNode := nodeOf(loopdao.LoopNodeTools)
	if toolsNode == nil {
		t.Fatal("出厂 e2e-test 画布上没有 [执行工具] 节点")
	}
	if n := len(runsOf(run.ID, toolsNode.ID)); n != 0 {
		t.Fatalf("纯问答轮次不该有任何工具执行，实际 %d 次（提示词 %q）", n, ls.prompts)
	}

	// ③ e2e 只进一次，结论是三态里的「不适用」，且如实写进产出可见（不是静默 skip）。
	e2eNode := nodeOf(loopdao.LoopNodeE2E)
	entries := runsOf(run.ID, e2eNode.ID)
	if len(entries) != 1 {
		t.Fatalf("e2e 节点应只进 1 次（零产物直接跳过，不回炉重测），实际 %d 次：%v", len(entries), entriesOf(entries))
	}
	nr := entries[0]
	if !strings.Contains(nr.JudgeJSON, `"skipped":true`) {
		t.Fatalf("零产物应落 skipped（不适用）判定，前端成本徽章据此显示「跳过·未调LLM」：%s", nr.JudgeJSON)
	}
	if strings.Contains(nr.JudgeJSON, `"pass":false`) {
		t.Fatalf("零产物不得写成 pass=false（那是「测试不通过」，会走 fail→model）：%s", nr.JudgeJSON)
	}
	if !strings.Contains(nr.Output, "不适用") {
		t.Fatalf("e2e 节点产出应如实说明本轮未覆盖（不适用），用户在节点执行明细要看得见，实际 %q", nr.Output)
	}
}
