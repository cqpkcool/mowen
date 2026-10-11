package nodes

import (
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// TestApplyPassScore 验证节点通过阈值：passScore<=0 表示禁用（完全听模型判定），
// >0 表示分数低于阈值时强制判不通过。模型本就判不通过时不被改写。
func TestApplyPassScore(t *testing.T) {
	// passScore<=0：禁用阈值，完全沿用模型判定。
	j := &Judgment{Pass: true, Score: 50}
	applyPassScore(&loopdao.LoopNode{PassScore: 0}, j)
	if !j.Pass {
		t.Fatalf("passScore=0 不应改变判定，期望 Pass=true")
	}
	applyPassScore(&loopdao.LoopNode{PassScore: -1}, j)
	if !j.Pass {
		t.Fatalf("passScore<0 不应改变判定，期望 Pass=true")
	}

	// passScore>0 且分数达标：保持通过。
	j2 := &Judgment{Pass: true, Score: 90}
	applyPassScore(&loopdao.LoopNode{PassScore: 80}, j2)
	if !j2.Pass {
		t.Fatalf("score>=passScore 应保持 Pass=true")
	}

	// passScore>0 且分数不达标：强制不通过。
	j3 := &Judgment{Pass: true, Score: 60}
	applyPassScore(&loopdao.LoopNode{PassScore: 80}, j3)
	if j3.Pass {
		t.Fatalf("score<passScore 应强制 Pass=false，实际仍为 true")
	}

	// 模型本就判不通过：passScore 不改变结果。
	j4 := &Judgment{Pass: false, Score: 30}
	applyPassScore(&loopdao.LoopNode{PassScore: 80}, j4)
	if j4.Pass {
		t.Fatalf("模型判不通过时不应被改写为通过")
	}

	// nil 安全。
	applyPassScore(nil, j4)
	applyPassScore(&loopdao.LoopNode{PassScore: 80}, nil)
}

// TestJudgeExecutorSkipIsNotFail 判定节点必须把「不适用」归一为「不是失败」——这是 e2e / repl 早就做了、
// 判定节点单独漏掉的一步（面板文案「skip 表示本次评估不适用，不会触发修复回环」依赖它才成立）。
//
// 漏掉时的表现正是 R-16 记录的那个失效形态：verdictHit 的 fail 判据是 `!Pass`，于是
// {pass:false, skipped:true} 既命中 skip 边也命中 fail 边，画布按连线顺序走 fail → model 回环，
// 而 Reflect.Record 对 skipped 直接 return（不计次），回环永不收敛、只能撞全局调用上限。
// 这里走的是执行器整条链（含 passScore 那一步），因为「顺序红线」只有在 runEval 里才成立。
func TestJudgeExecutorSkipIsNotFail(t *testing.T) {
	for _, exec := range []struct {
		name string
		run  func(*NodeContext) (string, string, error)
	}{
		{"judge", func(c *NodeContext) (string, string, error) { return (&JudgeExecutor{}).Execute(c) }},
		{"validate", func(c *NodeContext) (string, string, error) { return (&ValidateExecutor{}).Execute(c) }},
	} {
		ctx, _ := injectCtx(loopdao.LoopNodeJudge, "n-judge", "",
			[]string{`{"pass":false,"skipped":true,"score":0,"skipReason":"项目不是前端，无可测页面"}`}, true)
		ctx.Node.Type = exec.name
		// 阈值 80：skipped 的 score=0 会先被压成 Pass=false，normalize 负责再纠正回来。
		ctx.Node.PassScore = 80
		ctx.SetLastOutput("交付物")
		if _, finish, err := exec.run(ctx); err != nil || finish != "passed" {
			t.Fatalf("%s 期望 passed/nil，实际 %q/%v", exec.name, finish, err)
		}
		j := ctx.LastJudgeVal()
		if j == nil || !j.Skipped {
			t.Fatalf("%s 应保留 skipped，实际 %+v", exec.name, j)
		}
		if !j.Pass {
			t.Fatalf("%s：skipped 必须归一为 Pass=true（否则 branch 的 fail 边会吃它，拖出无解回环），实际 %+v", exec.name, j)
		}
		if j.SkipReason == "" {
			t.Fatalf("%s：normalize 不得丢掉不适用原因，实际 %+v", exec.name, j)
		}
		// 归因不投递：skipped 既不算失败，就不该把「失败归因」灌进下一轮生成。
		if *ctx.PendingInject != "" {
			t.Fatalf("%s：不适用不该投递归因，实际 %q", exec.name, *ctx.PendingInject)
		}
	}
}

// TestNormalizeJudgment 验证三态归一化：skipped（不适用）不是失败，强制 Pass=true。
// 这是「非前端/JS 项目的 E2E 判定不反复重跑」的兜底落点（R-16）。
func TestNormalizeJudgment(t *testing.T) {
	// 1) skipped 强制 Pass=true：命中默认 e2e-test 模板的 e2e:pass→end 直接结束。
	j := &Judgment{Pass: false, Skipped: true, SkipReason: "非前端项目，无可测 UI 页面"}
	normalizeJudgment(j)
	if !j.Pass {
		t.Fatalf("skipped 应强制 Pass=true，实际 Pass=%v", j.Pass)
	}
	if j.SkipReason != "非前端项目，无可测 UI 页面" {
		t.Fatalf("skipped 不应丢弃 SkipReason，实际=%q", j.SkipReason)
	}

	// 2) 调用顺序红线：applyPassScore 之后才 normalize，skipped 且 score=0 被阈值压成 false 后再纠正。
	// 模拟「passScore=80 把 skipped(score=0) 压成 Pass=false」后 normalize 纠正。
	j2 := &Judgment{Pass: false, Score: 0, Skipped: true}
	applyPassScore(&loopdao.LoopNode{PassScore: 80}, j2)
	if j2.Pass {
		t.Fatalf("前置假设失败：applyPassScore 应把 score=0<80 压成 false")
	}
	normalizeJudgment(j2)
	if !j2.Pass {
		t.Fatalf("normalize 须在 applyPassScore 后把 skipped 纠正为 Pass=true，实际 Pass=%v", j2.Pass)
	}

	// 3) 负分纠正为 0（不出现分数异常）。
	j3 := &Judgment{Pass: true, Score: -5, Skipped: true}
	normalizeJudgment(j3)
	if j3.Score != 0 {
		t.Fatalf("skipped 负分应纠正为 0，实际 Score=%d", j3.Score)
	}

	// 4) 非 skipped 不受影响：Pass=false 保持 false（fail 仍走修复回环）。
	j4 := &Judgment{Pass: false, Score: 30}
	normalizeJudgment(j4)
	if j4.Pass {
		t.Fatalf("非 skipped 不应被改成通过，实际 Pass=%v", j4.Pass)
	}

	// 5) nil 安全。
	normalizeJudgment(nil)
}

// TestParseJudgmentSkipped 验证解析对 skipped 的多种模型写法容错。
func TestParseJudgmentSkipped(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		wantSkip bool
		wantPass bool // skipped 时应为 true（normalize 在 executor 内调用，此处仅验证 parse）
		wantMsg  string
	}{
		{
			name:     "skipped 标准写法",
			text:     `{"skipped": true, "skipReason": "纯后端 API 项目", "score": 0}`,
			wantSkip: true,
			wantMsg:  "纯后端 API 项目",
		},
		{
			name:     "skip 简写",
			text:     `{"skip": true, "reason": "非前端，无 UI 页面"}`,
			wantSkip: true,
			wantMsg:  "非前端，无 UI 页面",
		},
		{
			name:     "skip_reason snake",
			text:     `{"skipped": true, "skip_reason": "CLI 工具无可测界面"}`,
			wantSkip: true,
			wantMsg:  "CLI 工具无可测界面",
		},
		{
			name:     "包裹在解释文字中也能提取 JSON",
			text:     "评估结论如下：\n{\"skipped\": true, \"skipReason\": \"算法库无浏览器入口\"}\n以上。",
			wantSkip: true,
			wantMsg:  "算法库无浏览器入口",
		},
		{
			name:     "普通 pass 不被误判 skipped",
			text:     `{"pass": true, "score": 90, "issues": []}`,
			wantSkip: false,
			wantPass: true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := parseJudgment(c.text)
			if j.Skipped != c.wantSkip {
				t.Fatalf("Skipped 期望 %v，实际 %v（text=%s）", c.wantSkip, j.Skipped, c.text)
			}
			if c.wantSkip && j.SkipReason != c.wantMsg {
				t.Fatalf("SkipReason 期望 %q，实际 %q", c.wantMsg, j.SkipReason)
			}
			if !c.wantSkip && j.Pass != c.wantPass {
				t.Fatalf("Pass 期望 %v，实际 %v", c.wantPass, j.Pass)
			}
		})
	}
}
