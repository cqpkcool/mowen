package services

// 分层压缩节点在「测试此节点」追踪里的形状（buildNodeTrace 的 compress 分支）。
//
// 单独成文而不是塞进 engine_testnode_test.go：那条判据只有一件事——追踪取的是**最后一次**模型步骤，
// 与 nodes/compress.go 里「只有归并那次占 request_json」一字不差。取第一次的话，面板上「本节点提交了什么」
// 显示的是某一段的抽要点提示词，而落库的 request_json 是归并那一份，两屏永远对不上。

import (
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// compressTraceFixture 造一次「若干次下游调用」的记录，返回聚焦后的追踪。
func compressTraceFixture(t *testing.T, steps []*traceStep) *NodeIOTrace {
	t.Helper()
	rec := &testRecorder{}
	rec.SetNode("n-c")
	for _, s := range steps {
		if s.Kind == "tool" {
			rec.AddTool(s.ToolCalls, s.Stop, "", s.Err)
			continue
		}
		rec.AddModel(s.UserText, s.Request, s.Response, s.Err)
	}
	st := newRunState(0)
	st.lastOutput = "- 归并后的蒸馏记录"
	nr := &loopdao.LoopNodeRun{
		RunID: "run", NodeID: "n-c", Status: loopdao.LoopStatusDone,
		Output:       st.lastOutput,
		ResponseJSON: `{"blocks":3,"degraded":0,"blocked":"not_shorter"}`,
	}
	node := &loopdao.LoopNode{ID: "n-c", Type: loopdao.LoopNodeCompress}
	return (&Engine{}).buildNodeTrace(node, nr, rec, st,
		map[string]*loopdao.LoopNode{"n-c": node}, map[string][]*loopdao.LoopEdge{})
}

func modelStep(userText, content string) *traceStep {
	return &traceStep{Kind: "model",
		UserText: userText,
		Request:  &model.ChatRequest{Model: "fake", Messages: []model.ChatMessage{{Role: "user", Content: userText}}},
		Response: &model.ChatResponse{Content: content, FinishReason: "stop"}}
}

func TestCompressTraceTakesLastModelStep(t *testing.T) {
	tr := compressTraceFixture(t, []*traceStep{
		modelStep("抽要点：第 1/3 段", "- 甲段要点"),
		modelStep("抽要点：第 2/3 段", "- 乙段要点"),
		modelStep("抽要点：第 3/3 段", "- 丙段要点"),
		modelStep("归并：把它们归并成一份统一的蒸馏记录", "- 归并后的蒸馏记录"),
	})

	sub := tr.Submitted.JSON()
	if !strings.Contains(sub, "把它们归并成一份统一的蒸馏记录") {
		t.Fatalf("submitted 不是归并那一次的提交（面板与 request_json 会两屏对不上）：%s", sub)
	}
	for _, claims := range []string{"第 1/3 段", "第 2/3 段", "第 3/3 段"} {
		if strings.Contains(sub, claims) {
			t.Fatalf("submitted 里出现了抽要点那一次的提示词 %q：%s", claims, sub)
		}
	}
	// 返回的正文取自同一次（最后一次）调用，不是第一段要点。
	if ret := tr.Returned.JSON(); !strings.Contains(ret, "归并后的蒸馏记录") || strings.Contains(ret, "甲段要点") {
		t.Fatalf("returned 不是归并那一次的返回：%s", ret)
	}
	// 调用数是「段数 + 1」的直接证据：面板要说清这次点了多少个模型。
	for _, o := range []jsonx.Object{tr.Submitted, tr.Returned} {
		if !strings.Contains(o.JSON(), `"modelCalls":4`) {
			t.Fatalf("追踪里没写 modelCalls=4：%s", o.JSON())
		}
	}
	// flowing 交给下游的就是那份蒸馏记录；报告（含 blocked 原因）挂在 returned.state。
	if !strings.Contains(tr.Flowing.JSON(), "归并后的蒸馏记录") {
		t.Fatalf("flowing 没带上游产出：%s", tr.Flowing.JSON())
	}
	if !strings.Contains(tr.Returned.JSON(), "not_shorter") {
		t.Fatalf("returned 里没有节点报告（blocked/skipped 是「为什么没压」的唯一出口）：%s", tr.Returned.JSON())
	}
}

func TestCompressTraceSurvivesToolStepAndError(t *testing.T) {
	// 中间混一条非模型步骤、最后一次的响应为错误：追踪仍要落在最后一次模型调用上，且如实报错误。
	tr := compressTraceFixture(t, []*traceStep{
		modelStep("抽要点：第 1/2 段", "- 甲段要点"),
		{Kind: "tool", ToolCalls: []model.ToolCall{{ID: "c1", Name: "search"}}},
		{Kind: "model", UserText: "归并那一次",
			Request: &model.ChatRequest{Model: "fake", Messages: []model.ChatMessage{{Role: "user", Content: "归并那一次"}}},
			Err:     errors.New("归并调用炸了")},
	})
	if !strings.Contains(tr.Submitted.JSON(), "归并那一次") {
		t.Fatalf("混入工具步骤后取错了那次调用：%s", tr.Submitted.JSON())
	}
	if !strings.Contains(tr.Returned.JSON(), "归并调用炸了") {
		t.Fatalf("最后一次调用报错时 returned 没落错误：%s", tr.Returned.JSON())
	}
	if !strings.Contains(tr.Submitted.JSON(), `"modelCalls":2`) {
		t.Fatalf("modelCalls 不该把工具步骤算进去：%s", tr.Submitted.JSON())
	}
}
