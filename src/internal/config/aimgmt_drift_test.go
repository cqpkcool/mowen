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
		"ai.context.compactEvery",
		"ai.context.compactTriggerPercent",
		"ai.context.compactMinSavedTokens",
		"ai.context.compactMinNewTokens",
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
		"contextCompactMinSavedTokens", "contextCompactMinNewTokens",
		"reviewerTimeoutMs", "reviewerMaxLoopRounds", "reviewAsync",
	} {
		if !have[n] {
			t.Fatalf("前端 schema 缺失字段 %s（fields 表漏登记）", n)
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
	for _, k := range []string{"ai.context.compactMinNewTokens", "review.async", "ai.agent.modelRetryCount"} {
		if !strings.Contains(string(raw), k+"=") {
			t.Fatalf("自愈回写缺失 %s", k)
		}
	}
	if got := c.ContextCompactMinNewTokens(); got != 4000 {
		t.Fatalf("缺失键应按内置默认补齐，got %d want 4000", got)
	}
	if got := c.ReviewerMaxLoopRounds(); got != 8 {
		t.Fatalf("评审键应补齐，got %d want 8", got)
	}
	// 回环：补齐后的键可经 UpdateConfig 修改并生效
	patch := jsonx.NewObject()
	patch.Put("contextCompactMinNewTokens", 7777)
	c.UpdateConfig(patch)
	if got := c.ContextCompactMinNewTokens(); got != 7777 {
		t.Fatalf("补齐键回环失败，got %d want 7777", got)
	}
}
