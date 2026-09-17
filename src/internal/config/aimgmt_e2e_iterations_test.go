package config

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestVerifyE2EMaxIterationsConfigurable 护栏：E2E 测试节点迭代上限（默认 12 轮）必须
// ① 出现在前端 schema / values（UI 可编辑）② 默认值来自 ai-default-specs.properties ③
// 能经 UpdateConfig 回环生效并落盘。防止只加 getter、漏登记 fields 表 / renderUserFile keys。
func TestVerifyE2EMaxIterationsConfigurable(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())

	// 1) 默认值：ai.agent.e2eMaxIterations=12（resources/ai-default-specs.properties）
	if got := c.E2EMaxIterations(); got != 12 {
		t.Fatalf("E2EMaxIterations 默认应为 12，实际 %d", got)
	}

	// 2) 前端 schema / values 必须可见
	all := c.AllConfig()
	vals := all.Obj("values")
	have := map[string]bool{}
	for _, it := range all.Arr("schema").Objects() {
		have[it.Str("name")] = true
	}
	if !have["e2eMaxIterations"] {
		t.Fatal("前端 schema 缺失字段 e2eMaxIterations（fields 表漏登记）")
	}
	if !vals.Has("e2eMaxIterations") {
		t.Fatal("前端 values 缺失字段 e2eMaxIterations")
	}

	// 3) renderUserFile 的 keys 列表必须包含该键，否则用户修改不会持久化到 config.properties
	found := false
	for _, k := range userFileKeys {
		if k == "ai.agent.e2eMaxIterations" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("renderUserFile keys 缺失 ai.agent.e2eMaxIterations（修改不会被持久化）")
	}

	// 4) 回环：UpdateConfig 写入后立即生效
	patch := jsonx.NewObject()
	patch.Put("e2eMaxIterations", 6)
	c.UpdateConfig(patch)
	if got := c.E2EMaxIterations(); got != 6 {
		t.Fatalf("E2EMaxIterations 回环失败，got %d want 6", got)
	}
}
