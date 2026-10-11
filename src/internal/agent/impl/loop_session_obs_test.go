package impl

// 本文件锁住 M2 的「供给侧」：loopSessionState 作为画布 [执行工具] 节点的唯一观察来源，
// 读出来的必须是「模型这一轮真正收到的那几条 role=tool 消息」——同一条、同一顺序、不掺别的角色。
// 供方与探测方只靠 agentsvc.ToolObservationReader 这一个接口相连，因此这里同时断言
// 生产会话能被该接口命中（方法一旦被改名，探测会静默落空、画布退回旧口径，必须当场红）。

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
)

// TestLastToolObservationsReturnsModelFacingText 两次真实工具调用后的读数必须逐字等于
// 模型收到的那两条 role=tool 正文，且不混入既有历史。
func TestLastToolObservationsReturnsModelFacingText(t *testing.T) {
	cfg := config.Create(t.TempDir())
	st, reg := newTestLoopSession(t, cfg, `{}`)
	defer st.Close()

	// 先塞一段既有历史：观察游标只能取本轮增量，旧消息（含 assistant 自述）绝不得混进读数。
	st.messages = append(st.messages, clientmodel.AssistantMessage("我先把文件写下来", nil))
	st.messages = append(st.messages, clientmodel.ToolMessage("old", "list_dir", "旧一轮的观察"))
	before := len(st.messages)

	stop, reason, err := st.ToolStep([]clientmodel.ToolCall{
		{ID: "c1", Name: "write_file", Arguments: `{"file_path":"a.html","content":"<h1>hi</h1>"}`},
		{ID: "c2", Name: "read_file", Arguments: `{"file_path":"b.txt"}`},
	})
	if err != nil || stop {
		t.Fatalf("ToolStep 应正常执行完，got stop=%v reason=%q err=%v", stop, reason, err)
	}
	if reg.invoked != 2 {
		t.Fatalf("两次调用都应执行（否则读数无从验证），实际 %d", reg.invoked)
	}

	got := st.LastToolObservations()
	// 顺序即调用顺序（下游摘要与 UI 都按此呈现）。
	i1, i2 := strings.Index(got, "unique-output-1"), strings.Index(got, "unique-output-2")
	if i1 < 0 || i2 < 0 || i1 > i2 {
		t.Fatalf("读数应按调用顺序含两次工具输出，实际 %q", got)
	}
	// 不掺别的角色：既有历史里的 assistant 自述与上一轮观察都不该出现。
	for _, ban := range []string{"我先把文件写下来", "旧一轮的观察"} {
		if strings.Contains(got, ban) {
			t.Fatalf("读数混入了非本轮工具观察 %q：%q", ban, got)
		}
	}

	// 与真实上下文逐条对齐：本轮追加了几条 role=tool，读数就该渲染几块，且正文一一对应。
	delta := st.messages[before:]
	var toolMsgs []clientmodel.ChatMessage
	for _, m := range delta {
		if m.Role == clientmodel.RoleTool {
			toolMsgs = append(toolMsgs, m)
			if want := "[" + m.Name + "]\n" + strings.TrimSpace(m.Content); !strings.Contains(got, want) {
				t.Fatalf("模型看到的 %q 观察未逐字出现在读数里（缺少 [工具名] 起头或正文被改动）：\nwant=%q\ngot=%q", m.Name, want, got)
			}
		}
	}
	if len(toolMsgs) != 2 {
		t.Fatalf("本轮应追加 2 条 tool 消息，实际 %d（delta=%d）", len(toolMsgs), len(delta))
	}
	if n := strings.Count(got, "[write_file]") + strings.Count(got, "[read_file]"); n != len(toolMsgs) {
		t.Fatalf("读数块数 %d 与本轮 tool 消息数 %d 不符：%q", n, len(toolMsgs), got)
	}
}

// TestLastToolObservationsOnlyLatestRound 连续两轮：读数只反映最近一次 ToolStep。
// 画布每轮工具执行后各读一次，读到上一轮的产物会让摘要节点压缩错的东西。
func TestLastToolObservationsOnlyLatestRound(t *testing.T) {
	cfg := config.Create(t.TempDir())
	st, _ := newTestLoopSession(t, cfg, `{}`)
	defer st.Close()

	if _, _, err := st.ToolStep([]clientmodel.ToolCall{{ID: "c1", Name: "read_file"}}); err != nil {
		t.Fatalf("第一轮 ToolStep 失败: %v", err)
	}
	if first := st.LastToolObservations(); !strings.Contains(first, "unique-output-1") {
		t.Fatalf("第一轮读数应为 unique-output-1，实际 %q", first)
	}
	if _, _, err := st.ToolStep([]clientmodel.ToolCall{{ID: "c2", Name: "list_dir"}}); err != nil {
		t.Fatalf("第二轮 ToolStep 失败: %v", err)
	}
	second := st.LastToolObservations()
	if strings.Contains(second, "unique-output-1") || !strings.Contains(second, "unique-output-2") {
		t.Fatalf("第二轮读数应只含本轮观察 unique-output-2，实际 %q", second)
	}
}

// TestLastToolObservationsEmptyWithoutCalls 本轮没有工具调用就没有观察：读数必须清空，
// 否则画布会把上一轮的产物当成本轮结果写回数据通道。
func TestLastToolObservationsEmptyWithoutCalls(t *testing.T) {
	cfg := config.Create(t.TempDir())
	st, _ := newTestLoopSession(t, cfg, `{}`)
	defer st.Close()

	if got := st.LastToolObservations(); got != "" {
		t.Fatalf("未执行过 ToolStep 时读数应为空，实际 %q", got)
	}
	if _, _, err := st.ToolStep([]clientmodel.ToolCall{{ID: "c1", Name: "read_file"}}); err != nil {
		t.Fatalf("ToolStep 失败: %v", err)
	}
	if st.LastToolObservations() == "" {
		t.Fatal("执行过工具后读数不应为空")
	}
	if _, _, err := st.ToolStep(nil); err != nil {
		t.Fatalf("空调用 ToolStep 失败: %v", err)
	}
	if got := st.LastToolObservations(); got != "" {
		t.Fatalf("本轮无工具调用时读数应清空，实际 %q", got)
	}
}

// TestLoopSessionSatisfiesObservationReader 探测契约：生产会话必须能被画布侧的能力探测命中。
// 方法一旦被改名，nodes 侧的类型断言会静默落空、观察写回无声失效——这条就是那层静默的兜底。
func TestLoopSessionSatisfiesObservationReader(t *testing.T) {
	cfg := config.Create(t.TempDir())
	st, _ := newTestLoopSession(t, cfg, `{}`)
	defer st.Close()

	var ls agentsvc.LoopSession = st
	if _, ok := ls.(agentsvc.ToolObservationReader); !ok {
		t.Fatal("loopSessionState 未实现 agentsvc.ToolObservationReader ⇒ 画布 [执行工具] 节点读不到观察，M2 回喂静默失效")
	}
}
