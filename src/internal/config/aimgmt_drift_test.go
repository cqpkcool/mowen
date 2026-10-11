package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestConfigDriftGuard 防漂移护栏：新增可配置项必须同时登记 fields（UI 可编辑）
// 与 userFileKeys（可落盘），否则出现「改了不生效/重启丢失」。
func TestConfigDriftGuard(t *testing.T) {
	// 1) userFileKeys 必须全覆盖本次补齐的关键键
	for _, k := range []string{
		"ai.agent.modelRetryCount",
		"ai.context.tokenBudget",
		"ai.context.compactTriggerPercent",
		"ai.context.enforcement",
		"ai.context.compactMode",
		"ai.context.compactSummarizerBudget",
		"reviewer.timeoutMs", "reviewer.maxLoopRounds", "review.async",
	} {
		found := false
		for _, uk := range userFileKeys {
			if uk == k {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("userFileKeys 缺失 %s（修改不会被持久化）", k)
		}
	}

	// 2) fields（AllConfig schema）必须可见
	c := NewAiManagementConfig(t.TempDir())
	have := map[string]bool{}
	for _, it := range c.AllConfig().Arr("schema").Objects() {
		have[it.Str("name")] = true
	}
	for _, n := range []string{
		"contextTokenBudget", "contextCompactTriggerPercent",
		"contextEnforcement",
		"contextCompactSummarizerBudget",
		"reviewerTimeoutMs", "reviewerMaxLoopRounds", "reviewAsync",
	} {
		if !have[n] {
			t.Fatalf("前端 schema 缺失字段 %s（fields 表漏登记）", n)
		}
	}

	// 2b) 已退出压缩判据的闸**不得**回到面板：判据只剩「预算 × 触发比例」，
	// 面板上多一个代码里没人读的旋钮，就是历史上「填了等于没填」的复现。
	for _, n := range []string{
		"contextCompactEvery", "contextCompactMinNewTokens",
		"contextCompactMinCompactableTokens", "contextCompactMaxReductionRatio",
		"contextCompactMinSavedTokens",
	} {
		if have[n] {
			t.Fatalf("压缩字段 %s 已退出判据（代码里无人读），不得出现在前端 schema", n)
		}
	}

	// 3) sseIdleMs 默认 3600 必须在 fields 上限内，否则 UpdateConfig 落盘即被静默夹取
	var maxIdle float64
	for _, it := range c.AllConfig().Arr("schema").Objects() {
		if it.Str("name") == "sseIdleMs" {
			maxIdle = it.Float("max")
		}
	}
	if maxIdle < 3600 {
		t.Fatalf("sseIdleMs 上限 %v < 默认 3600，落盘会被静默夹取", maxIdle)
	}
}

// TestEnforcementKnobIsLive enforcement 这一格钉的是「面板改的值真能被读回来」：注册行、accessor
// 读的键名、userFileKeys 三处任何一处对不上，上面那条护栏都只查到「登记过」，查不到「读的是同一个键」
// ——那正是历史上「填了等于没填」的形态。
func TestEnforcementKnobIsLive(t *testing.T) {
	dir := t.TempDir()
	c := NewAiManagementConfig(dir)
	if got := c.ContextEnforcement(); got != "clip" {
		t.Fatalf("出厂默认应是 clip（保底那一档），got %q", got)
	}
	patch := jsonx.NewObject()
	patch.Put("contextEnforcement", "observe")
	c.UpdateConfig(patch)
	if got := c.ContextEnforcement(); got != "observe" {
		t.Fatalf("面板改值后读回旧值：accessor 的键名与注册行对不上，got %q", got)
	}
	raw, err := os.ReadFile(filepath.Join(dir, userFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "ai.context.enforcement=observe") {
		t.Fatalf("改值没落盘（选了 observe 的人重启后会被静默改回 clip）：%s", lineWith(string(raw), "ai.context.enforcement"))
	}
	if got := NewAiManagementConfig(dir).ContextEnforcement(); got != "observe" {
		t.Fatalf("重启读回应为 observe，got %q", got)
	}
}

func lineWith(raw, key string) string {
	for _, l := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), key) {
			return strings.TrimSpace(l)
		}
	}
	return "(整行都不在文件里)"
}

// TestBackfillMissingDefaults 老版本 config.properties 缺新键时启动应自愈补齐且不覆盖用户值。
func TestBackfillMissingDefaults(t *testing.T) {
	dir := t.TempDir()
	legacy := "# legacy seed\nai.server.port=8099\nai.agent.maxLoopRounds=300\n"
	if err := os.WriteFile(filepath.Join(dir, userFileName), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	c := NewAiManagementConfig(dir)
	if got := c.MaxLoopRounds(); got != 300 {
		t.Fatalf("用户值应保留，got %d want 300", got)
	}
	// 磁盘应被自愈回写：缺失的新键出现在文件中
	raw, err := os.ReadFile(filepath.Join(dir, userFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ai.context.compactSummarizerBudget", "review.async", "ai.agent.modelRetryCount"} {
		if !strings.Contains(string(raw), k+"=") {
			t.Fatalf("自愈回写缺失 %s", k)
		}
	}
	if got := c.ContextCompactTriggerPercent(); got != 0.85 {
		t.Fatalf("缺失键应按内置默认补齐，got %v want 0.85", got)
	}
	if got := c.ReviewerMaxLoopRounds(); got != 8 {
		t.Fatalf("评审键应补齐，got %d want 8", got)
	}
	// 回环：补齐后的键可经 UpdateConfig 修改并生效
	patch := jsonx.NewObject()
	patch.Put("contextCompactTriggerPercent", 0.7)
	c.UpdateConfig(patch)
	if got := c.ContextCompactTriggerPercent(); got != 0.7 {
		t.Fatalf("补齐键回环失败，got %v want 0.7", got)
	}
}
