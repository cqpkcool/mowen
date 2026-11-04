package applypilot

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// 第 18 轮 Q-5：确定性回放的判据。
//
// 这一族单测钉的全是「不许假装交出去了」那一条：四种没开始跑的形状各说各话、中途坏掉要点名
// 第几步与哪个工具、跑完要交出站点那句回执、顺序必须就是序列里那一串。真 Chrome 进不了单测，
// 所以执行侧用 recordingStepRunner 替身——判据本身与浏览器无关，也正因如此才钉得住。

// recordingStepRunner 记录型替身：把真收到的每一步留档（顺序即回放顺序），按脚本好的错误回话。
type recordingStepRunner struct {
	// got 依次收到的那几步（含参数原样），断言顺序与传参就靠它。
	got []SiteStep
	// errs 第 i 步要回的错误；nil 或这份表没覆盖到 = 这一步成功。
	errs []error
	// outs 第 i 步回的输出文本；越界 = 回一个缺省文本。
	outs []string
}

// RunStep 实现 StepRunner。
func (r *recordingStepRunner) RunStep(_ context.Context, step SiteStep) (string, error) {
	r.got = append(r.got, step)
	i := len(r.got) - 1
	if i < len(r.errs) && r.errs[i] != nil {
		return r.out(i), r.errs[i]
	}
	return r.out(i), nil
}

// out 第 i 步的文本（脚本没给就回一句可辨认的缺省，供 happy path 断言「取的是最后一步」）。
func (r *recordingStepRunner) out(i int) string {
	if i < len(r.outs) {
		return r.outs[i]
	}
	return "第" + itoa(i+1) + "步输出"
}

// replayReadyFlow 一份 ready 的序列（回放唯一认的状态）。
func replayReadyFlow(steps ...SiteStep) *SiteFlow {
	return &SiteFlow{
		ID:         "sf_test_1",
		WorkflowID: "wf_1",
		NodeID:     "node_src",
		Site:       "zhipin.com",
		Status:     SiteFlowReady,
		Steps:      steps,
	}
}

// replayStep 一步浏览器操作，后面成对给参数（args 只放断言用得上的那一两格）。
func replayStep(tool string, kv ...string) SiteStep {
	args := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		args[kv[i]] = kv[i+1]
	}
	return SiteStep{Tool: tool, Summary: "做" + tool, Args: args}
}

// TestReplayFlow_NilFlowNamesItself 没有序列这一档：不能只是 Applied=false，要说出「根本不存在」。
func TestReplayFlow_NilFlowNamesItself(t *testing.T) {
	res, err := ReplayFlow(context.Background(), &recordingStepRunner{}, nil)
	if res == nil {
		t.Fatal("结果都不回了，调用方拿什么显示病因")
	}
	if res.Applied {
		t.Error("没有序列却报 Applied=true")
	}
	if err == nil {
		t.Error("Applied=false 却回 nil error：只查 err 的调用方会把它读成跑通了")
	}
	if !strings.Contains(res.Cause, "不存在") {
		t.Errorf("病因没说出是「没有这一份」：%q", res.Cause)
	}
	if res.Cause == "" || res.Cause != err.Error() {
		t.Errorf("Cause=%q 与 error=%v 必须是同一句话", res.Cause, err)
	}
	if res.StepsRun != 0 || res.FailedAt != 0 {
		t.Errorf("一步都没跑却记了 StepsRun=%d FailedAt=%d", res.StepsRun, res.FailedAt)
	}
}

// TestReplayFlow_EmptyStepsAndBadStatusEachSayApart 三种「还没轮到回放」的形状各点名自己：
// 序列是空的、状态还在 generating、状态是 failed（还要把这一行自己的病因带出来）。
// 并成一句「不能回放」就等于让用户去猜该等还是该重新生成。
func TestReplayFlow_EmptyStepsAndBadStatusEachSayApart(t *testing.T) {
	cases := []struct {
		name string
		f    *SiteFlow
		want []string
	}{
		{"空序列", &SiteFlow{ID: "sf_empty", Status: SiteFlowReady}, []string{"一步都没有"}},
		{"还在生成", &SiteFlow{ID: "sf_gen", Status: SiteFlowGenerating,
			Steps: []SiteStep{replayStep("browser_navigate", "url", "https://zhipin.com")}},
			[]string{"generating", "不是 ready"}},
		{"生成失败", &SiteFlow{ID: "sf_bad", Status: SiteFlowFailed, Cause: "这一轮一次工具都没调用",
			Steps: []SiteStep{replayStep("browser_navigate", "url", "https://zhipin.com")}},
			[]string{"failed", "一次工具都没调用"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runner := &recordingStepRunner{}
			res, err := ReplayFlow(context.Background(), runner, c.f)
			if res.Applied || err == nil {
				t.Fatalf("这一档必须既报没投出去又回错误：%+v err=%v", res, err)
			}
			for _, w := range c.want {
				if !strings.Contains(res.Cause, w) {
					t.Errorf("病因里没点名「%s」：%q", w, res.Cause)
				}
			}
			if len(runner.got) != 0 {
				t.Errorf("状态不合格却把 %d 步交给了浏览器", len(runner.got))
			}
			if res.StepsRun != 0 || res.FailedAt != 0 {
				t.Errorf("没跑一步却记了 StepsRun=%d FailedAt=%d", res.StepsRun, res.FailedAt)
			}
		})
	}
}

// TestReplayFlow_NilRunnerSaysEngineAbsent 执行器没装配：这一档必须说得出「浏览器没接上」，
// 不能被读成「这份序列坏了」——序列好着，是我们这台机器跑不了它。
func TestReplayFlow_NilRunnerSaysEngineAbsent(t *testing.T) {
	f := replayReadyFlow(
		replayStep("browser_navigate", "url", "https://zhipin.com"),
		replayStep("browser_click", "selector", "#apply"),
	)
	res, err := ReplayFlow(context.Background(), nil, f)
	if res.Applied || err == nil {
		t.Fatalf("执行器为空却报成功：%+v err=%v", res, err)
	}
	for _, w := range []string{"执行器未装配", "Chrome"} {
		if !strings.Contains(res.Cause, w) {
			t.Errorf("病因没点名「%s」：%q", w, res.Cause)
		}
	}
	if !strings.Contains(res.Cause, "2 步一步都没跑") {
		t.Errorf("病因没说清这一份的 2 步一步没动：%q", res.Cause)
	}
}

// TestReplayFlow_MidSequenceFailureNamesStepAndTool 第 2 步坏了：FailedAt 是 1 基的那一步、
// 病因带工具名与执行侧那句话的原文，而且停在原地不再往下点。
func TestReplayFlow_MidSequenceFailureNamesStepAndTool(t *testing.T) {
	inner := errors.New("启动 Chrome 失败（请确认已安装 Chrome 且可被发现）")
	f := replayReadyFlow(
		replayStep("browser_navigate", "url", "https://zhipin.com"),
		replayStep("browser_click", "selector", "#apply"),
		replayStep("browser_extract"),
	)
	runner := &recordingStepRunner{errs: []error{nil, inner}}
	res, err := ReplayFlow(context.Background(), runner, f)

	if res.Applied || err == nil {
		t.Fatalf("中间一步坏了却报成功：%+v err=%v", res, err)
	}
	if res.FailedAt != 2 {
		t.Errorf("FailedAt=%d，想要 2（1 基的那一步）", res.FailedAt)
	}
	if res.StepsRun != 1 {
		t.Errorf("StepsRun=%d，想要 1（坏掉之前跑完的那一步）", res.StepsRun)
	}
	for _, w := range []string{"第 2 步", "browser_click", inner.Error()} {
		if !strings.Contains(res.Cause, w) {
			t.Errorf("病因没点名「%s」：%q", w, res.Cause)
		}
	}
	if !errors.Is(err, inner) {
		t.Error("病因把执行侧那句错误包丢了，调用方分不出是引擎坏了还是站点坏了")
	}
	if len(runner.got) != 2 {
		t.Errorf("失败后还继续点了 %d 步（想要停在第 2 步，共交出 2 步）", len(runner.got))
	}
}

// TestReplayFlow_FailedStepKeepsItsPartialOutput 失败那一步吐出的半截页面文本要留着：
// 那是「页面确实动过」的唯一现场证据，清成空串会让审核的人无从判这一家收到没有。
func TestReplayFlow_FailedStepKeepsItsPartialOutput(t *testing.T) {
	f := replayReadyFlow(
		replayStep("browser_navigate", "url", "https://zhipin.com"),
		replayStep("browser_submit"),
	)
	runner := &recordingStepRunner{
		errs: []error{nil, errors.New("找不到提交按钮")},
		outs: []string{"已打开职位页", "投递中…"},
	}
	res, _ := ReplayFlow(context.Background(), runner, f)
	if res.Output != "投递中…" {
		t.Errorf("Output=%q，想要失败那一步给出的半截文本", res.Output)
	}
}

// TestReplayFlow_HappyPathReturnsReceipt 全跑通：Applied=true、步数满格、Output 是最后一步那句
// 站点回执，而且不留病因。
func TestReplayFlow_HappyPathReturnsReceipt(t *testing.T) {
	f := replayReadyFlow(
		replayStep("browser_navigate", "url", "https://zhipin.com"),
		replayStep("browser_type", "selector", "#name"),
		replayStep("browser_click", "selector", "#submit"),
	)
	runner := &recordingStepRunner{outs: []string{"打开成功", "填写成功", "投递成功，我们已收到您的申请"}}
	res, err := ReplayFlow(context.Background(), runner, f)
	if err != nil || !res.Applied {
		t.Fatalf("整份序列跑完了却报没投出去：%+v err=%v", res, err)
	}
	if res.StepsRun != len(f.Steps) {
		t.Errorf("StepsRun=%d，想要 %d", res.StepsRun, len(f.Steps))
	}
	if res.FailedAt != 0 {
		t.Errorf("一步都没坏却记了 FailedAt=%d", res.FailedAt)
	}
	if res.Output != "投递成功，我们已收到您的申请" {
		t.Errorf("Output=%q，想要最后一步那句站点回执", res.Output)
	}
	if res.Cause != "" {
		t.Errorf("跑通了还留着病因：%q", res.Cause)
	}
	// 记账（RunCount / ProvenAt）不归 ReplayFlow：它要保持纯才好测，这里顺手钉住它没越权。
	if f.RunCount != 0 || f.ProvenAt != 0 {
		t.Errorf("ReplayFlow 改了原序列的账：RunCount=%d ProvenAt=%d", f.RunCount, f.ProvenAt)
	}
}

// TestReplayFlow_RunsStepsInGivenOrder 顺序就是序列里的顺序，参数原样交给执行侧。
//
// 这一条是「确定性」二字的全部内容：回放若按 map 顺序或跳着走，那份在同一站上跑通的
// 点击次序就没了（先点「全国」再点「搜索」和反过来是两个结果），库里那句「已验证」也一并作废。
func TestReplayFlow_RunsStepsInGivenOrder(t *testing.T) {
	f := replayReadyFlow(
		replayStep("browser_navigate", "url", "https://zhipin.com/job/1"),
		replayStep("browser_snapshot"),
		replayStep("browser_type", "selector", "#resume"),
		replayStep("browser_upload", "file_path", `C:\resumes\r.docx`),
		replayStep("browser_click", "selector", "#submit"),
	)
	runner := &recordingStepRunner{}
	res, err := ReplayFlow(context.Background(), runner, f)
	if err != nil || !res.Applied {
		t.Fatalf("回放没跑通：%+v err=%v", res, err)
	}
	if len(runner.got) != len(f.Steps) {
		t.Fatalf("执行侧收到 %d 步，序列里有 %d 步", len(runner.got), len(f.Steps))
	}
	for i, want := range f.Steps {
		got := runner.got[i]
		if got.Tool != want.Tool {
			t.Errorf("第 %d 步工具是 %q，序列里写的是 %q", i+1, got.Tool, want.Tool)
		}
		if got.Summary != want.Summary {
			t.Errorf("第 %d 步的说明被换了：%q vs %q", i+1, got.Summary, want.Summary)
		}
		for k, v := range want.Args {
			if got.Args[k] != v {
				t.Errorf("第 %d 步（%s）的参数 %s=%q，想要 %q", i+1, got.Tool, k, got.Args[k], v)
			}
		}
	}
}

// TestReplayFlow_CanceledContextStopsBeforeTheStep 停止/超时打断时也要点得出是哪一步没开始、
// 为什么没开始——那是「我们自己收的手」，不是站点拒了这份申请。
func TestReplayFlow_CanceledContextStopsBeforeTheStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	runner := &recordingStepRunner{}
	cancel()
	f := replayReadyFlow(
		replayStep("browser_navigate", "url", "https://zhipin.com"),
		replayStep("browser_click", "selector", "#apply"),
	)
	res, err := ReplayFlow(ctx, runner, f)
	if res.Applied || err == nil {
		t.Fatalf("这一轮的钟已经到了却报成功：%+v err=%v", res, err)
	}
	if len(runner.got) != 0 {
		t.Errorf("钟到了还交出 %d 步给浏览器", len(runner.got))
	}
	if res.FailedAt != 1 || res.StepsRun != 0 {
		t.Errorf("FailedAt=%d StepsRun=%d，想要停在第 1 步、一步没跑完", res.FailedAt, res.StepsRun)
	}
	if !strings.Contains(res.Cause, "停止") || !strings.Contains(res.Cause, "browser_navigate") {
		t.Errorf("病因没说是被我们收手、也没点名那一步：%q", res.Cause)
	}
}

// TestReplayFlow_FreshRowWithoutIDStillSaysWhichNode 生成链刚 new 出来的那一行没有 id，
// 病因要退到「节点 <node_id>」，不许出现「站点工作流  的状态是…」这种指不出是谁的一句话。
func TestReplayFlow_FreshRowWithoutIDStillSaysWhichNode(t *testing.T) {
	f := &SiteFlow{NodeID: "node_src_9", Status: SiteFlowReady}
	res, err := ReplayFlow(context.Background(), &recordingStepRunner{}, f)
	if err == nil || res.Applied {
		t.Fatalf("空序列报成功了：%+v err=%v", res, err)
	}
	if !strings.Contains(res.Cause, "节点 node_src_9") {
		t.Errorf("病因没指得出是哪枚节点：%q", res.Cause)
	}
}
