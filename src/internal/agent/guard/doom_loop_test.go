package guard

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件锁定 P0-4「两级循环检测」的四条性质。核心是第 1 条：
// **输出每次不同时 streak 仍要累加**——这正是旧 StagnationDetector 检测不到的真实打转场景
// （时间戳 / 随机序 / 进度百分比让输出变化，但参数一动没动）。

func doomCall(name, args string) model.ToolCall {
	return model.ToolCall{ID: "call-1", Name: name, Arguments: args}
}

func TestDoomLoop_SameArgsDiffOutput(t *testing.T) {
	d := NewDoomLoopDetector(3, "warn")
	// 三次调用参数完全相同（签名不含输出，故「输出不同」不影响计数）
	_, hit1 := d.Observe(doomCall("grep", `{"pattern":"TODO"}`), tsvc.MUTATING)
	_, hit2 := d.Observe(doomCall("grep", `{"pattern":"TODO"}`), tsvc.MUTATING)
	streak, hit3 := d.Observe(doomCall("grep", `{"pattern":"TODO"}`), tsvc.MUTATING)

	if hit1 || hit2 {
		t.Fatalf("第 1、2 次不应触发（阈值 3），got hit1=%v hit2=%v", hit1, hit2)
	}
	if !hit3 || streak != 3 {
		t.Fatalf("第 3 次同参数调用应触发，got streak=%d hit=%v", streak, hit3)
	}
}

func TestDoomLoop_ReadOnlyExempt(t *testing.T) {
	d := NewDoomLoopDetector(3, "warn")
	for i := 0; i < 6; i++ {
		streak, hit := d.Observe(doomCall("read_file", `{"path":"a.go"}`), tsvc.READ_ONLY)
		if hit || streak != 0 {
			t.Fatalf("只读工具重复调用应豁免（属正常重试），第 %d 次 got streak=%d hit=%v", i+1, streak, hit)
		}
	}
}

func TestDoomLoop_WarnOncePerStreak(t *testing.T) {
	d := NewDoomLoopDetector(3, "warn")
	hits := 0
	for i := 0; i < 8; i++ {
		if _, hit := d.Observe(doomCall("grep", `{"pattern":"TODO"}`), tsvc.MUTATING); hit {
			hits++
		}
	}
	if hits != 1 {
		t.Fatalf("同一 streak 只应告警一次（否则每轮重复打扰模型），got %d 次", hits)
	}
	// 换参数后 streak 复位；再连续 3 次应重新告警一次
	d.Observe(doomCall("grep", `{"pattern":"FIXME"}`), tsvc.MUTATING)
	d.Observe(doomCall("grep", `{"pattern":"FIXME"}`), tsvc.MUTATING)
	if _, hit := d.Observe(doomCall("grep", `{"pattern":"FIXME"}`), tsvc.MUTATING); !hit {
		t.Fatalf("新 streak 应重新告警一次")
	}
}

func TestDoomLoop_IncrementalToolRelaxed(t *testing.T) {
	d := NewDoomLoopDetector(3, "warn")
	// search_replace 属增量编辑工具：连续改同一文件的第 3、4 处是正常迭代，不得告警
	for i := 0; i < 3; i++ {
		if _, hit := d.Observe(doomCall("search_replace", `{"path":"a.go"}`), tsvc.MUTATING); hit {
			t.Fatalf("增量工具第 %d 次不应告警（阈值应放宽），streak 阈值=%d", i+1, d.effectiveThreshold("search_replace"))
		}
	}
	// 放宽倍数生效
	if d.effectiveThreshold("search_replace") != d.threshold*doomLoopRelaxFactor {
		t.Fatalf("增量工具阈值应放宽 %d 倍", doomLoopRelaxFactor)
	}
	// 普通工具仍用原阈值
	if d.effectiveThreshold("run_terminal_cmd") != d.threshold {
		t.Fatalf("普通工具不应放宽")
	}
}

// TestDoomLoop_FeedbackGivesWayOut 告警必须给出「换参数 / 换工具 / 给结论」三条出路。
func TestDoomLoop_FeedbackGivesWayOut(t *testing.T) {
	d := NewDoomLoopDetector(3, "warn")
	msg := d.FeedbackMessage(doomCall("grep", `{"pattern":"TODO","path":"src"}`), 3)
	for _, want := range []string{"grep", "换一组参数", "换用其他工具", "停止调用工具"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("告警文案应含 %q（否则模型只会换个姿势重跑），got %q", want, msg)
		}
	}
}

// TestDoomLoop_ActionFallback 非法动作回落 warn（默认只告警不终止，把决定权留给模型）。
func TestDoomLoop_ActionFallback(t *testing.T) {
	if NewDoomLoopDetector(3, "").Action() != doomLoopActionWarn {
		t.Fatalf("非法动作应回落 warn")
	}
	if NewDoomLoopDetector(3, "pause").IsPause() != true {
		t.Fatalf("pause 动作应被识别")
	}
	if NewDoomLoopDetector(1, "warn").threshold < 2 {
		t.Fatalf("阈值下限应夹到 2（1 次不构成连续）")
	}
}
