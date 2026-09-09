package compression

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
)

// TestRecordNotTruncated 未发生截断时不计数，但预算/体量/时间戳仍刷新（旁路指标实时性）。
func TestRecordNotTruncated(t *testing.T) {
	reset()
	defer reset()
	Record("s1", &buildmessage.Report{EstimatedChars: 1200, Dropped: 5}, 48000)
	got := Get("s1")
	if got.Count != 0 {
		t.Fatalf("未截断不应计数，got count=%d", got.Count)
	}
	if got.Compressed {
		t.Fatal("未截断不应标记 Compressed")
	}
	if got.LastEstimatedChars != 1200 || got.LastBudgetChars != 48000 {
		t.Fatalf("预算/体量应刷新，got est=%d budget=%d", got.LastEstimatedChars, got.LastBudgetChars)
	}
	if got.LastAt == 0 {
		t.Fatal("LastAt 应被刷新")
	}
	if got.LastDropped != 0 {
		t.Fatalf("未截断不应记录 Dropped，got %d", got.LastDropped)
	}
}

// TestRecordTruncatedCounts 截断计数，并刷新明细。
func TestRecordTruncatedCounts(t *testing.T) {
	reset()
	defer reset()
	Record("s2", &buildmessage.Report{
		Truncated: true, Dropped: 3, ToolResultsShrunk: 2, Compacted: 1, EstimatedChars: 9000,
	}, 48000)
	got := Get("s2")
	if got.Count != 1 || !got.Compressed {
		t.Fatalf("截断应计数 1，got count=%d compressed=%v", got.Count, got.Compressed)
	}
	if got.LastDropped != 3 || got.LastShrunk != 2 || got.LastCompacted != 1 {
		t.Fatalf("明细不符: %+v", got)
	}
	if got.LastEstimatedChars != 9000 {
		t.Fatalf("压缩后体量不符: %d", got.LastEstimatedChars)
	}
}

// TestRecordAccumulates 二次截断累加计数（面板要显示「自动压缩 N 次」）。
func TestRecordAccumulates(t *testing.T) {
	reset()
	defer reset()
	Record("s3", &buildmessage.Report{Truncated: true, Dropped: 1, EstimatedChars: 8000}, 48000)
	Record("s3", &buildmessage.Report{Truncated: true, Dropped: 4, EstimatedChars: 7000}, 48000)
	Record("s3", &buildmessage.Report{EstimatedChars: 6000}, 48000) // 未截断，只刷新
	got := Get("s3")
	if got.Count != 2 {
		t.Fatalf("两次截断应累加到 2，got %d", got.Count)
	}
	if got.LastDropped != 4 {
		t.Fatalf("未截断的第三次不应覆盖 LastDropped（应保持第二次的 4），got %d", got.LastDropped)
	}
	if got.LastEstimatedChars != 6000 {
		t.Fatalf("未截断仍应刷新体量，got %d", got.LastEstimatedChars)
	}
}

// TestGetZeroValue 未知会话返回非 nil 零值快照（调用方直接取字段不会 panic）。
func TestGetZeroValue(t *testing.T) {
	reset()
	defer reset()
	got := Get("never-existed")
	if got == nil {
		t.Fatal("Get 不应返回 nil")
	}
	if got.Count != 0 || got.Compressed || got.LastAt != 0 {
		t.Fatalf("零值快照不符: %+v", got)
	}
	if Get("") == nil {
		t.Fatal("空 sessionID 也应返回非 nil")
	}
}

// TestRecordIgnoresNil 空会话 / 空报表静默忽略（旁路指标不能影响主链路）。
func TestRecordIgnoresNil(t *testing.T) {
	reset()
	defer reset()
	Record("", &buildmessage.Report{Truncated: true}, 48000)
	Record("s4", nil, 48000)
	if Get("").Count != 0 || Get("s4").Count != 0 {
		t.Fatal("空入参不应产生记录")
	}
}

// TestRecordReasons P5：触发原因分布仅在 Truncated 时累加，未截断不污染分布。
func TestRecordReasons(t *testing.T) {
	reset()
	defer reset()
	// 两次 overBudget 触发、一次 periodic 触发（均截断）→ 分布应为 overBudget×2 / periodic×1
	Record("s6", &buildmessage.Report{Truncated: true, Dropped: 1, EstimatedChars: 8000}, 48000, "overBudget")
	Record("s6", &buildmessage.Report{Truncated: true, Dropped: 2, EstimatedChars: 7000}, 48000, "overBudget")
	Record("s6", &buildmessage.Report{Truncated: true, Dropped: 3, EstimatedChars: 6000}, 48000, "periodic")
	// 未截断：只刷新体量，不应累加任何原因
	Record("s6", &buildmessage.Report{EstimatedChars: 5000}, 48000, "overBudget")
	got := Get("s6")
	if got.Count != 3 {
		t.Fatalf("截断计数应为 3，got %d", got.Count)
	}
	if got.Reasons["overBudget"] != 2 || got.Reasons["periodic"] != 1 {
		t.Fatalf("原因分布不符: %+v", got.Reasons)
	}
	// 变长参数缺省时 Reasons 保持为空（兼容既有调用点）
	reset()
	Record("s7", &buildmessage.Report{Truncated: true, EstimatedChars: 4000}, 48000)
	if Get("s7").Reasons != nil {
		t.Fatalf("未传原因时 Reasons 应为 nil，got %+v", Get("s7").Reasons)
	}
}

// TestPersister 持久化钩子：Record 落库、Get 未命中内存时回源。
func TestPersister(t *testing.T) {
	reset()
	defer reset()
	defer SetPersister(nil, nil)

	store := map[string]*Snapshot{}
	SetPersister(
		func(id string, s *Snapshot) { store[id] = clone(s) },
		func(id string) *Snapshot { return clone(store[id]) },
	)
	Record("s5", &buildmessage.Report{Truncated: true, Dropped: 2, EstimatedChars: 5000}, 48000)
	if store["s5"] == nil || store["s5"].Count != 1 {
		t.Fatalf("Record 未落库: %+v", store["s5"])
	}
	// 清掉内存态，验证 Get 能从持久化回源
	reset()
	got := Get("s5")
	if got.Count != 1 || got.LastDropped != 2 {
		t.Fatalf("Get 未回源: %+v", got)
	}
	// 回源结果回填内存：改库不改内存，再 Get 应仍是回填值（内存优先）
	if snap := Get("s5"); snap.Count != 1 {
		t.Fatalf("回填失败: %+v", snap)
	}
}
