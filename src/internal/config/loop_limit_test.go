package config

import (
	"strconv"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestLoopLimits_LongRunDefaults 锁定「24 小时以上长任务」的引擎侧默认参数：
// ai.loop.timeLimitMs=48h、ai.loop.maxModelCalls=20000、ai.loop.maxNodeExecs=0（交给引擎按画布宽度推导）。
// 这三个值同时是 engine.Params 的兜底来源（app/impl.go 读取后注入引擎）。
func TestLoopLimits_LongRunDefaults(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())

	const wantMs = int64(48 * 60 * 60 * 1000)
	if got := c.LoopTimeLimitMs(); got != wantMs {
		t.Fatalf("LoopTimeLimitMs 应为 48h(%d ms)，got %d", wantMs, got)
	}
	// 24h 连续任务按 1~2 分钟一轮约 700~1400 轮，叠加 judge/validate/intent/e2e 的额外调用，
	// 5000 会在时长预算用完前提前撞 limit，故默认放宽到 20000。
	if got := c.LoopMaxModelCalls(); got != 20000 {
		t.Fatalf("LoopMaxModelCalls 应为 20000，got %d", got)
	}
	if got := c.LoopMaxNodeExecs(); got != 0 {
		t.Fatalf("LoopMaxNodeExecs 默认应为 0（自动推导），got %d", got)
	}
	// 用户可改上限不超过 7 天（schema max），但默认即 48h。
	if got := c.MaxLoopRounds(); got != 2000 {
		t.Fatalf("MaxLoopRounds 默认应为 2000（长任务放宽），got %d", got)
	}
}

// TestSseIdleDefaultsAreLive 锁住一类静默失效的默认值：properties 解析器只求 key=value 字面量、
// 不求值表达式，历史上 ai.sse.idleMs / ai.queue.evictIdleMs 写成 "60*60"，ParseInt 失败后
// 静默回落成 0——消费端 SSE 的空闲保活窗口直接归零（无任务即断流），队列回收退化成 300s 下限。
// 长任务在工具执行 / 上下文压缩期间会长时间不出帧，这类「默认值为 0」比配错更大的杀伤。
func TestSseIdleDefaultsAreLive(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())

	if got := c.SseIdleMs(); got <= 0 {
		t.Fatalf("SseIdleMs 必须为正（秒），got %d —— 为 0 说明默认值无法被解析，空闲保活已失效", got)
	}
	if got := c.QueueEvictIdleMs(); got <= 0 {
		t.Fatalf("QueueEvictIdleMs 必须为正（秒），got %d", got)
	}
	if got := c.ResumeMaxWaitMs(); got <= 0 {
		t.Fatalf("ResumeMaxWaitMs 必须为正（秒），got %d", got)
	}
}

// TestNumericDefaultsAreLiterals 遍历前端可编辑的全部数值型配置项，断言其在默认资源里
// 的字面量确实可被按声明类型解析（int/long/float/enum/bool 之外的表达式一律视为回归）。
// 「写了个算术表达式」在解析层是静默失败并回落 def 的，所以必须靠这条测试兜住，而不是靠 review。
func TestNumericDefaultsAreLiterals(t *testing.T) {
	for _, f := range fields {
		switch f.typ {
		case "int", "long":
			raw := defaultOf(f.prop)
			if raw == "" {
				t.Errorf("%s: 默认资源缺该键，UI 量程 %v~%v 无法回显默认值", f.prop, f.min, f.max)
				continue
			}
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				t.Errorf("%s: 默认值 %q 不是可解析的整数字面量（解析失败会静默回落 0）", f.prop, raw)
				continue
			}
			if n < int64(f.min) || (f.max > 0 && n > int64(f.max)) {
				t.Errorf("%s: 默认值 %d 落在 UI 量程 [%v, %v] 之外", f.prop, n, f.min, f.max)
			}
		case "float":
			raw := defaultOf(f.prop)
			if raw == "" {
				continue
			}
			if _, err := strconv.ParseFloat(raw, 64); err != nil {
				t.Errorf("%s: 默认值 %q 不是可解析的浮点字面量", f.prop, raw)
			}
		}
	}
}

// TestMergedConfig_LoopLimitsPassthrough 验证 mergedConfig 回落基类的长任务默认。
func TestMergedConfig_LoopLimitsPassthrough(t *testing.T) {
	base := NewAiManagementConfig(t.TempDir())
	m := NewMergedConfig(base, nil)
	if m.LoopTimeLimitMs() != 48*60*60*1000 {
		t.Fatalf("merged LoopTimeLimitMs 应回落 48h，got %d", m.LoopTimeLimitMs())
	}
	if m.LoopMaxModelCalls() != 20000 {
		t.Fatalf("merged LoopMaxModelCalls 应回落 20000，got %d", m.LoopMaxModelCalls())
	}
	if m.LoopMaxNodeExecs() != 0 {
		t.Fatalf("merged LoopMaxNodeExecs 应回落 0，got %d", m.LoopMaxNodeExecs())
	}
	// worker 级覆盖必须生效（长任务常需给单个 worker 更大预算）。
	ov := jsonx.NewObject()
	ov.Put("loopMaxModelCalls", 3000).Put("loopMaxNodeExecs", 50000).Put("loopTimeLimitMs", int64(3600000))
	w := NewMergedConfig(base, ov)
	if w.LoopMaxModelCalls() != 3000 {
		t.Fatalf("worker 覆盖 loopMaxModelCalls 未生效，got %d", w.LoopMaxModelCalls())
	}
	if w.LoopMaxNodeExecs() != 50000 {
		t.Fatalf("worker 覆盖 loopMaxNodeExecs 未生效，got %d", w.LoopMaxNodeExecs())
	}
	if w.LoopTimeLimitMs() != 3600000 {
		t.Fatalf("worker 覆盖 loopTimeLimitMs 未生效，got %d", w.LoopTimeLimitMs())
	}
}
