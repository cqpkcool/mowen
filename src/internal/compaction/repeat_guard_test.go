package compaction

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
	sigs := detectRepeatRebuild(rebuildHist("solar-system.html", []int{856, 933, 885, 858}))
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
	sigs := detectRepeatRebuild(rebuildHist("report.md", []int{100, 900}))
	if len(sigs) != 1 {
		t.Fatalf("应产出 1 条信号，got %d", len(sigs))
	}
	if sigs[0].Similar {
		t.Fatalf("规模 100→900 是渐进增长，不应判为重建，got sizes=%v", sigs[0].Sizes)
	}
}

// TestDetectRepeatRebuild_SingleWriteIsNotRepeat 只写一次不构成重复。
func TestDetectRepeatRebuild_SingleWriteIsNotRepeat(t *testing.T) {
	if sigs := detectRepeatRebuild(rebuildHist("a.html", []int{500})); len(sigs) != 0 {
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
	if sigs := detectRepeatRebuild(ms); len(sigs) != 0 {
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

// TestParseWriteSize 规模必须**带着单位**被取出（评审 D-27）。
//
// 旧实现是「在『共』和『行』之间找第一个整数」，于是「原始共 38080 字符 / 858 行」
// 取回 38080 却按**行数**记 —— 三次这样的写入比 max/min 就是行与字符之比（这里 44 倍），
// 于是同一份文件反复重写这条永远判不出「规模相近」，重复重建的警示在最该响的场景里沉默。
func TestParseWriteSize(t *testing.T) {
	cases := []struct {
		in        string
		wantChars int
		wantLines int
	}{
		{"已创建 solar-system.html，共 858 行 / 38080 字符。", 38080, 858},
		{"已覆盖写入 a.md，共 12 行。", 0, 12},
		{"已创建 b.bin，共 4096 字符。", 4096, 0},
		{"ok", 0, 0},
		{"", 0, 0},
		// 被截断的结果：尾部混进来的原文数字不得顶掉规模自述
		{"[已截断 4500 字符；原始共 38080 字符 / 858 行]\n样例见第 7 行", 38080, 858},
		// 阶梯第 1 级的折叠标记同样带单位
		{clipMark + "38080 字符，需要原文可整条重取]", 38080, 0},
	}
	for _, c := range cases {
		got := parseWriteSize(c.in)
		if got.chars != c.wantChars || got.lines != c.wantLines {
			t.Fatalf("parseWriteSize(%q) = %+v，want {chars:%d lines:%d}", c.in, got, c.wantChars, c.wantLines)
		}
	}
}

// TestSizesSimilar_MixedUnits 同一批写入里单位不齐（有的只报行、有的只报字符）时，
// 只要**某一个单位**内部相近就得判定相近——旧实现把两个单位的数混进同一个列表比大小，
// 结果是「858 行 / 860 行 / 38080 字符」这种明显重复也报不出来。
func TestSizesSimilar_MixedUnits(t *testing.T) {
	if !sizesSimilar([]writeSize{{lines: 858}, {lines: 860}, {chars: 38080}}) {
		t.Fatal("行数相近即算规模相近，不得被那条只报字符的拉偏")
	}
	if sizesSimilar([]writeSize{{lines: 100}, {lines: 900}}) {
		t.Fatal("100 行 vs 900 行是渐进增长，不算重复")
	}
	if sizesSimilar([]writeSize{{lines: 858}}) {
		t.Fatal("只有一条带数字的样本同样判不了相似（宁可漏报也不误报）——" +
			"「样本不足」要按**该单位下的样本数**判，不是按有没有 writeSize")
	}
	if sizesSimilar([]writeSize{{}}) {
		t.Fatal("只有一条样本判不了相似（宁可漏报也不误报）")
	}
}
