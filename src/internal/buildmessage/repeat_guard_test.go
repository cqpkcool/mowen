package buildmessage

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// rebuildHist 构造「同一路径被整份写入 n 次」的历史，每次写入规模取自 sizes。
func rebuildHist(path string, sizes []int) []model.ChatMessage {
	ms := []model.ChatMessage{model.UserMessage("写文件")}
	for i, n := range sizes {
		id := "w" + string(rune('a'+i))
		ms = append(ms,
			bigAssistant([]model.ToolCall{{ID: id, Name: "write_file", Arguments: `{"file_path":"` + path + `"}`}}),
			model.ToolMessage(id, "write_file", "已创建 "+path+"，共 "+itoaStr(n)+" 行 / "+itoaStr(n*40)+" 字符。"),
		)
	}
	return ms
}

func itoaStr(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// TestDetectRepeatRebuild_SimilarSizes 规模相近的多次整份写入 = 疑似从零重建。
// 这正是 2026-09-10 事故的特征：同一份 HTML 被从零重建 4 次（856/933/885/858 行）。
func TestDetectRepeatRebuild_SimilarSizes(t *testing.T) {
	sigs := DetectRepeatRebuild(rebuildHist("solar-system.html", []int{856, 933, 885, 858}))
	if len(sigs) != 1 {
		t.Fatalf("应产出 1 条信号，got %d：%v", len(sigs), sigs)
	}
	s := sigs[0]
	if s.Path != "solar-system.html" || s.WriteCount != 4 {
		t.Fatalf("信号应为 solar-system.html/4 次，got %+v", s)
	}
	if !s.Similar {
		t.Fatalf("规模 856/933/885/858 相近，应判定 Similar=true，got sizes=%v", s.Sizes)
	}
}

// TestDetectRepeatRebuild_GrowingSizes 规模显著增长 = 正常迭代精修，不得误报
// （误报会导致模型被无谓警告，甚至诱发「不敢写」的反向问题）。
func TestDetectRepeatRebuild_GrowingSizes(t *testing.T) {
	sigs := DetectRepeatRebuild(rebuildHist("report.md", []int{100, 900}))
	if len(sigs) != 1 {
		t.Fatalf("应产出 1 条信号，got %d", len(sigs))
	}
	if sigs[0].Similar {
		t.Fatalf("规模 100→900 是渐进增长，不应判为重建，got sizes=%v", sigs[0].Sizes)
	}
}

// TestDetectRepeatRebuild_SingleWriteIsNotRepeat 只写一次不构成重复。
func TestDetectRepeatRebuild_SingleWriteIsNotRepeat(t *testing.T) {
	if sigs := DetectRepeatRebuild(rebuildHist("a.html", []int{500})); len(sigs) != 0 {
		t.Fatalf("单次写入不应产出信号，got %v", sigs)
	}
}

// TestDetectRepeatRebuild_IncrementalEditIgnored search_replace 是增量修改，不计入重建判定。
func TestDetectRepeatRebuild_IncrementalEditIgnored(t *testing.T) {
	ms := []model.ChatMessage{
		model.UserMessage("改文件"),
		bigAssistant([]model.ToolCall{{ID: "e1", Name: "search_replace", Arguments: `{"file_path":"a.html"}`}}),
		model.ToolMessage("e1", "search_replace", "已修改 a.html，共 900 行。"),
		bigAssistant([]model.ToolCall{{ID: "e2", Name: "search_replace", Arguments: `{"file_path":"a.html"}`}}),
		model.ToolMessage("e2", "search_replace", "已修改 a.html，共 905 行。"),
	}
	if sigs := DetectRepeatRebuild(ms); len(sigs) != 0 {
		t.Fatalf("增量修改不应被判为重建，got %v", sigs)
	}
}

// TestLedger_RepeatWarningAnnotated 命中重建时台账须显式警示（P2-1：只提示，不终止）。
func TestLedger_RepeatWarningAnnotated(t *testing.T) {
	l := buildWorkLedger(rebuildHist("solar-system.html", []int{856, 933, 885}))
	s := l.String()
	if !strings.Contains(s, "重复重建") {
		t.Fatalf("台账应对疑似重复重建加警示，got %q", s)
	}
	if !strings.Contains(s, "read_file") {
		t.Fatalf("警示应指明「先 read_file 再增量改」，got %q", s)
	}
}

// TestLedger_NoRepeatWarningWhenGrowing 渐进增长不得加警示（避免噪声与误伤）。
func TestLedger_NoRepeatWarningWhenGrowing(t *testing.T) {
	l := buildWorkLedger(rebuildHist("report.md", []int{100, 900}))
	s := l.String()
	if strings.Contains(s, "重复重建") {
		t.Fatalf("渐进增长不应加重复警示，got %q", s)
	}
}

// TestLedgerSizeOf 规模解析（宁可解析不到也不误取无关数字）。
func TestLedgerSizeOf(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"已创建 solar-system.html，共 858 行 / 38080 字符。", 858},
		{"已覆盖写入 a.md，共 12 行。", 12},
		{"已创建 b.bin，共 4096 字符。", 4096},
		{"ok", 0},
		{"", 0},
	}
	for _, c := range cases {
		if got := ledgerSizeOf(c.in); got != c.want {
			t.Fatalf("ledgerSizeOf(%q) = %d，want %d", c.in, got, c.want)
		}
	}
}
