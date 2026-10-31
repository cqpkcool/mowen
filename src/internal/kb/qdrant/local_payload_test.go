// 载荷回显那一格的用例（local_collections.go 的 payloadJSONOf）。
//
// 这一格是「点集合名 → 展开某一条的完整载荷」唯一的产地。它存在的理由写在 kb.PointSample 上：
// 管理面看得见的集合完全可能是别的程序建的、字段形状我们根本不认，那一片空里只有这一段原样
// JSON 说得出真话。所以判据分两半，缺一不可：
//   - **排得开**（多行、每个键一行）：单行那段在界面上就是一根横向滚动条，2026-10-12 用户截图
//     报的就是这一眼 —— 载荷里最宽的是那条 Windows 长路径，读它得左右拖。
//   - **不改写**（数字与字符串的字面逐字节原样）：这一格是排查外来集合的唯一线索，把 1e300 打成
//     1.0000000000000000e+300、把大整数打成 float64 能表示的那个数，就是让一句假实话替真数据说话。
//     这一半正是「用 json.Marshal(map) 重序列化」那条路的死穴，所以它得单独钉。
package qdrant

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestPayloadJSONOfIsMultiLine 钉「排得开」那一半。
func TestPayloadJSONOfIsMultiLine(t *testing.T) {
	raw := json.RawMessage(`{"kb_id":"kb-1","doc_id":"d-1","source_path":"D:\\dev\\a.md","source_name":"a.md","chunk_idx":0,"text":"# 标题\n\n正文"}`)
	got := payloadJSONOf(raw)
	if !strings.Contains(got, "\n") {
		t.Fatalf("载荷回显是单行的（界面上就是一根横向滚动条）：\n%s", got)
	}
	lines := strings.Split(strings.TrimSpace(got), "\n")
	// 六个键 + 首尾两枚花括号 = 8 行；少一行就说明有键被并回同一行。
	if len(lines) != 8 {
		t.Errorf("排出来 %d 行，期望 8 行（六个键各一行 + 两枚花括号）：\n%s", len(lines), got)
	}
	for _, key := range []string{"kb_id", "doc_id", "source_path", "source_name", "chunk_idx", "text"} {
		if !strings.Contains(got, `"`+key+`"`) {
			t.Errorf("少键 %q", key)
		}
	}
	// 每行只许挂一枚键：一行里出现两枚「":」就是把两个键并排了。
	for i, ln := range lines {
		if n := strings.Count(ln, `":`); n > 1 {
			t.Errorf("第 %d 行并着 %d 个键：%s", i+1, n, ln)
		}
	}
	// 排行不许改内容：解回来必须与输入的字段值逐格相等（这是「只是排版」的证明）。
	var back map[string]any
	if err := json.Unmarshal([]byte(got), &back); err != nil {
		t.Fatalf("排完不再是合法 JSON：%v", err)
	}
	if back["source_path"] != `D:\dev\a.md` || back["text"] != "# 标题\n\n正文" {
		t.Errorf("值被排版顺手改写了：%v", back)
	}
}

// TestPayloadJSONOfKeepsLiteralsByteForByte 钉「不改写」那一半：数字与转义的字面必须逐字节出现。
func TestPayloadJSONOfKeepsLiteralsByteForByte(t *testing.T) {
	// 这三枚数是「重新序列化」最擅长改坏的：超出 float64 精确范围的大整数、比 double 还长的尾数、
	// 以及科学计数法。手拼或 Marshal(map) 都会在其中至少一枚上留下不同的字面。
	const big = `{"n":12345678901234567890,"f":0.123456789012345678901234567890,"e":1e300,` +
		`"s":"引号\"反斜杠\\与<尖括号>","u":"中文"}`
	got := payloadJSONOf(json.RawMessage(big))
	for _, lit := range []string{"12345678901234567890", "0.123456789012345678901234567890", "1e300",
		`引号\"反斜杠\\与<尖括号>`, "中文"} {
		if !strings.Contains(got, lit) {
			t.Errorf("字面 %q 没原样出现（被重新序列化改写过）：\n%s", lit, got)
		}
	}
	// 服务端给什么键序就画什么键序：排序会把「这就是库里那一格的样子」变成「我们替它整理过」。
	if i, j := strings.Index(got, `"n"`), strings.Index(got, `"s"`); i < 0 || j < 0 || i > j {
		t.Errorf("键序变了：n 在 %d、s 在 %d\n%s", i, j, got)
	}
}

// TestPayloadJSONOfDegenerateInputs 那三格边界各有一条只在这里才成立的口径。
func TestPayloadJSONOfDegenerateInputs(t *testing.T) {
	if got := payloadJSONOf(nil); got != "" {
		t.Errorf("没有 payload 时期望空串（界面据此画那句「这条点没有载荷」），实得 %q", got)
	}
	// 不是合法 JSON 也要把原文递出去：抹成空串等于在传输路上把那一格判成「没有」。
	for _, bad := range []string{`{`, `not json at all`, `[1,2,`} {
		if got := payloadJSONOf(json.RawMessage(bad)); got != bad {
			t.Errorf("非法输入 %q 实得 %q（期望原样递出）", bad, got)
		}
	}
	// 已经是多行的原文不必再排一遍：排第二遍会在缩进上叠缩进。
	already := "{\n  \"a\": 1\n}"
	if got := payloadJSONOf(json.RawMessage(already)); got != already {
		t.Errorf("已缩进的原文实得 %q（期望一字不动）", got)
	}
}
