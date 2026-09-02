package config

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestMergedConfig_PerWorkerIndependence 验证逐 worker 配置覆盖层：
//   - worker 局部覆盖优先于全局默认；
//   - 覆盖只影响该 worker 视图，不改写全局，也不泄漏到其它 worker；
//   - 只读字段（路径）始终取自全局，不可被覆盖。
func TestMergedConfig_PerWorkerIndependence(t *testing.T) {
	base := NewAiManagementConfig(t.TempDir())
	globalQueue := base.QueueMaxPerSession()
	globalMode := base.DefaultMode()

	// worker A 的局部覆盖
	ovA := jsonx.NewObject()
	ovA.Put("queueMaxPerSession", globalQueue+123)
	ovA.Put("defaultMode", "plan")
	a := NewMergedConfig(base, ovA)

	// worker B：空覆盖（完全继承全局）
	b := NewMergedConfig(base, jsonx.NewObject())

	// A 生效覆盖
	if got := a.QueueMaxPerSession(); got != globalQueue+123 {
		t.Fatalf("A.queueMaxPerSession = %d, want %d", got, globalQueue+123)
	}
	if got := a.DefaultMode(); got != "plan" {
		t.Fatalf("A.defaultMode = %q, want plan", got)
	}

	// 全局未被改写（无泄漏）
	if got := base.QueueMaxPerSession(); got != globalQueue {
		t.Fatalf("base.queueMaxPerSession mutated = %d, want %d (覆盖不应改写全局)", got, globalQueue)
	}
	if got := base.DefaultMode(); got != globalMode {
		t.Fatalf("base.defaultMode mutated = %q, want %q", got, globalMode)
	}

	// B 不受 A 影响，回落全局
	if got := b.QueueMaxPerSession(); got != globalQueue {
		t.Fatalf("B.queueMaxPerSession = %d, want global %d (B 不应受 A 覆盖影响)", got, globalQueue)
	}
	if got := b.DefaultMode(); got != globalMode {
		t.Fatalf("B.defaultMode = %q, want global %q", got, globalMode)
	}

	// A 在 B 创建后仍保持自身覆盖（A 不变量不被 B 破坏）
	if got := a.QueueMaxPerSession(); got != globalQueue+123 {
		t.Fatalf("A.queueMaxPerSession changed after B = %d, want %d", got, globalQueue+123)
	}

	// 只读字段始终取全局，覆盖无法改变路径
	if a.Workspace() != base.Workspace() {
		t.Fatalf("A.Workspace 被覆盖改变: %q != %q", a.Workspace(), base.Workspace())
	}
}
