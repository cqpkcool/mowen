package impl

import (
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// TestSummarizer_CooldownAfterConsecutiveFailures P1-1：连续失败达阈值才进入冷却，
// 而非「一次失败即永久熔断」。瞬时错误不应把整个会话钉死在高失忆的 structuralCompact 路径上。
func TestSummarizer_CooldownAfterConsecutiveFailures(t *testing.T) {
	s := &llmSummarizer{agent: &DefaultAgent{}}
	for i := 1; i < summaryFailThreshold; i++ {
		s.noteFailure("boom")
		if !s.cooldownUntil.IsZero() {
			t.Fatalf("第 %d 次失败不应进入冷却（阈值=%d）", i, summaryFailThreshold)
		}
	}
	s.noteFailure("boom") // 达到阈值
	if s.cooldownUntil.IsZero() {
		t.Fatalf("连续失败达阈值 %d 应进入冷却", summaryFailThreshold)
	}
	if s.failsTotal != summaryFailThreshold {
		t.Fatalf("failsTotal 应累计为 %d，got %d", summaryFailThreshold, s.failsTotal)
	}
	if s.consecutiveFails != 0 {
		t.Fatalf("进入冷却后连续计数应清零，got %d", s.consecutiveFails)
	}
}

// TestSummarizer_CoolingSkipsCall 冷却窗口内的 Summarize 应直接返回空串（跳过调用，不报错）。
func TestSummarizer_CoolingSkipsCall(t *testing.T) {
	s := &llmSummarizer{
		agent:         &DefaultAgent{},
		req:           &agentsvc.AgentRequest{},
		cooldownUntil: time.Now().Add(time.Minute),
	}
	if got := s.Summarize([]model.ChatMessage{model.UserMessage("x")}); got != "" {
		t.Fatalf("冷却中应返回空串，got %q", got)
	}
}

// TestSummarizer_CooldownIsTimeBounded 冷却必须是**有限时长**而非永久（这是 P1-1 的核心）：
// 冷却截止时刻应落在 (now, now+summaryCooldown] 区间内，而不是一个永不过期的哨兵值。
func TestSummarizer_CooldownIsTimeBounded(t *testing.T) {
	if summaryCooldown <= 0 || summaryCooldown > 10*time.Minute {
		t.Fatalf("summaryCooldown 应为有限且合理的窗口，got %v", summaryCooldown)
	}
	s := &llmSummarizer{agent: &DefaultAgent{}}
	before := time.Now()
	for i := 0; i < summaryFailThreshold; i++ {
		s.noteFailure("boom")
	}
	if s.cooldownUntil.Before(before) {
		t.Fatal("冷却截止时刻不应早于失败发生的时刻")
	}
	if s.cooldownUntil.After(before.Add(summaryCooldown + time.Second)) {
		t.Fatalf("冷却窗口应约为 %v，got 截止=%v", summaryCooldown, s.cooldownUntil)
	}
}

// TestSummarizer_SuccessResetsConsecutiveFails 成功一次即清零连续失败计数。
func TestSummarizer_SuccessResetsConsecutiveFails(t *testing.T) {
	s := &llmSummarizer{agent: &DefaultAgent{}}
	s.noteFailure("boom")
	s.noteFailure("boom")
	if s.consecutiveFails != 2 {
		t.Fatalf("连续失败应为 2，got %d", s.consecutiveFails)
	}
	s.noteSuccess()
	if s.consecutiveFails != 0 {
		t.Fatalf("成功后应清零，got %d", s.consecutiveFails)
	}
}

// TestSummarizer_StructuredPromptSections P0-2：摘要提示词必须强制 9 段结构，
// 其中 §7/§8/§9（Pending Tasks / Current Work / Next Step）是防重复执行的核心。
func TestSummarizer_StructuredPromptSections(t *testing.T) {
	want := []string{
		"## 1. Primary Request and Intent",
		"## 2. Key Technical Concepts",
		"## 3. Files and Code Sections",
		"## 4. Errors and Fixes",
		"## 5. Problem Solving",
		"## 6. All User Messages",
		"## 7. Pending Tasks",
		"## 8. Current Work",
		"## 9. Optional Next Step",
	}
	for _, h := range want {
		if !strings.Contains(summarizationSystemPrompt, h) {
			t.Fatalf("摘要提示词应含结构化段落 %q", h)
		}
	}
	// 9 段结构需要更多输出空间
	if summaryMaxTokens < 4000 {
		t.Fatalf("summaryMaxTokens 应 >= 4000（9 段结构所需），got %d", summaryMaxTokens)
	}
}
