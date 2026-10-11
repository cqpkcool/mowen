package compaction

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// ledgerText 取消息列表里的工作台账文本（无则空串）。
func ledgerText(ms []model.ChatMessage) string {
	for _, m := range ms {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, ledgerPrefix) {
			return m.Content
		}
	}
	return ""
}

// bigAssistant 构造一条足够长的 assistant 消息，确保整段超过预算触发真实压缩。
func bigAssistant(tcs []model.ToolCall) model.ChatMessage {
	return model.AssistantMessage(strings.Repeat("x", 400), tcs)
}

// TestWorkLedgerInjectedInFullReplace 压缩后必须注入一条工作台账，列出本会话已产出的文件，
// 并显式提示「勿重复创建」——这是「压缩后失忆→重做整个交付物」的根因修复。
func TestWorkLedgerInjectedInFullReplace(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("用html模拟太阳系"),
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "write_file", Arguments: `{"file_path":"solar-system.html"}`}}),
		model.ToolMessage("c1", "write_file", "已创建 solar-system.html，共 858 行 / 38080 字符。"),
	}
	req := buildmessage.Request{CharBudget: 100, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	out, _ := NewDefaultCompactor().Compact(hist, req)

	if n := ledgerCountOf(out); n != 1 {
		t.Fatalf("应恰好注入 1 条工作台账，got %d", n)
	}
	led := ledgerText(out)
	if !strings.Contains(led, "solar-system.html") {
		t.Fatalf("台账应列出已产出文件，got %q", led)
	}
	if !strings.Contains(led, "勿重复创建") {
		t.Fatalf("台账应含「勿重复创建」提示，got %q", led)
	}
}

// TestWorkLedgerAccumulatesAcrossCompactions 多轮压缩后台账必须保持「恰好 1 条」且跨压缩累积：
// 旧文件不能被丢掉，新文件要被纳入。否则模型仍会在旧文件上失忆重做。
func TestWorkLedgerAccumulatesAcrossCompactions(t *testing.T) {
	req := buildmessage.Request{CharBudget: 100, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	c := NewDefaultCompactor()

	hist := []model.ChatMessage{
		model.UserMessage("用html模拟太阳系"),
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "write_file", Arguments: `{"file_path":"solar-system.html"}`}}),
		model.ToolMessage("c1", "write_file", "已创建 solar-system.html，共 858 行。"),
	}
	out1, _ := c.Compact(hist, req)

	hist2 := append([]model.ChatMessage{}, out1...)
	hist2 = append(hist2,
		model.UserMessage("继续"),
		bigAssistant([]model.ToolCall{{ID: "c2", Name: "write_file", Arguments: `{"file_path":"racing-game.html"}`}}),
		model.ToolMessage("c2", "write_file", "已创建 racing-game.html，共 500 行。"),
	)
	out2, _ := c.Compact(hist2, req)

	if n := ledgerCountOf(out2); n != 1 {
		t.Fatalf("多轮压缩后台账应保持 1 条，got %d", n)
	}
	led := ledgerText(out2)
	if !strings.Contains(led, "solar-system.html") {
		t.Fatalf("台账应跨压缩累积保留旧文件 solar-system.html，got %q", led)
	}
	if !strings.Contains(led, "racing-game.html") {
		t.Fatalf("台账应包含新文件 racing-game.html，got %q", led)
	}
}

// TestWorkLedgerFromToolResultOnly 只有工具结果（无 assistant 的 ToolCalls）时，
// 也应从结果文本「已创建 xxx」提取出台账（历史被摘要后常见形态）。
func TestWorkLedgerFromToolResultOnly(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("用html模拟太阳系"),
		bigAssistant(nil),
		model.ToolMessage("c1", "write_file", "已覆盖写入 solar-system.html，共 885 行。"),
	}
	req := buildmessage.Request{CharBudget: 100, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	out, _ := NewDefaultCompactor().Compact(hist, req)

	if n := ledgerCountOf(out); n != 1 {
		t.Fatalf("应注入 1 条工作台账，got %d", n)
	}
	if led := ledgerText(out); !strings.Contains(led, "solar-system.html") {
		t.Fatalf("仅凭工具结果也应提取出台账，got %q", led)
	}
}

// TestWorkLedgerNotInjectedWhenNoWrites 无任何文件产出时不应注入台账（避免噪声）。
func TestWorkLedgerNotInjectedWhenNoWrites(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("只读查询"),
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"path":"a.txt"}`}}),
		model.ToolMessage("c1", "read_file", "文件 a.txt 内容……"),
	}
	req := buildmessage.Request{CharBudget: 100, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	out, _ := NewDefaultCompactor().Compact(hist, req)
	if n := ledgerCountOf(out); n != 0 {
		t.Fatalf("无写工具调用时不应注入台账，got %d", n)
	}
}

// TestWorkLedgerCappedKeepsHeadAndTail 台账自身有界，且溢出时**保头 + 保尾**（P0-3 修正）。
//
// 旧行为是「只保留最近 N 个」，于是**最旧的主交付物**（任务一开始就写的主文件，之后全是增量修改）
// 会第一个被丢——恰好丢掉最该保护的东西。现改为头部保留主交付物 + 尾部保留最近工作，中缝标注省略。
func TestWorkLedgerCappedKeepsHeadAndTail(t *testing.T) {
	l := newWorkLedger()
	total := ledgerHeadKeep + ledgerTailKeep + 5
	for i := 0; i < total; i++ {
		l.touch("f"+strconv.Itoa(i)+".html", true, "")
	}
	s := l.String()
	// 溢出说明**只出现一次**（评审 D-17）：此前同一条信息在顶部与省略位置各写一遍，
	// 而台账是跨压缩常驻的系统消息，重复的部分每轮都占额度。
	if n := strings.Count(s, ledgerOmittedMark); n != 1 {
		t.Fatalf("溢出说明应恰好出现 1 次，got %d 次，text=%q", n, s)
	}
	// 头部：主交付物（最早的 f0）必须保留
	if !strings.Contains(s, "- f0.html") {
		t.Fatalf("最早的（主）交付物应保留，got %q", s)
	}
	// 尾部：最近工作必须保留
	if !strings.Contains(s, "- f"+strconv.Itoa(total-1)+".html") {
		t.Fatalf("最新文件应保留，got %q", s)
	}
	// 中段：被省略
	mid := ledgerHeadKeep + 2
	if strings.Contains(s, "- f"+strconv.Itoa(mid)+".html") {
		t.Fatalf("中段文件应被省略，got %q", s)
	}
	fileLines := 0
	for _, ln := range strings.Split(s, "\n") {
		if strings.HasPrefix(ln, "- ") {
			fileLines++
		}
	}
	if fileLines > ledgerHeadKeep+ledgerTailKeep {
		t.Fatalf("台账文件行数应 ≤ %d，actual=%d", ledgerHeadKeep+ledgerTailKeep, fileLines)
	}
}

// TestWorkLedgerPathNormalizationSingleCount 同一文件的写法差异（./ 前缀）不得造成重复计数：
// 主源（工具调用参数 "./solar-system.html"）与备源（结果文本 "solar-system.html"）须按同一归一化去重。
func TestWorkLedgerPathNormalizationSingleCount(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("写文件"),
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "write_file", Arguments: `{"file_path":"./solar-system.html"}`}}),
		model.ToolMessage("c1", "write_file", "已创建 solar-system.html，共 100 行。"),
	}
	l := buildWorkLedger(hist)
	it := l.items["solar-system.html"]
	if it == nil {
		t.Fatalf("应按归一化后的路径建账，items=%v", l.items)
	}
	if it.created != 1 {
		t.Fatalf("工具调用(./前缀)与结果(无前缀)应合并为 1 次新建，actual created=%d", it.created)
	}
	// 只查「那一条 =1」不够：./ 前缀没去掉时会多出一条 `./solar-system.html`，
	// 上面两条断言照样全绿，而台账却播报「产出过两个文件」（D-34 的正身）。
	if len(l.items) != 1 {
		t.Fatalf("D-34：同一文件的两种拼法应合成 1 个条目，got %d：%v", len(l.items), l.items)
	}
}

// TestWorkLedgerIngestRoundTrip 台账文本可被自身解析还原（跨压缩累积的正确性基础）。
func TestWorkLedgerIngestRoundTrip(t *testing.T) {
	l := newWorkLedger()
	l.touch("solar-system.html", true, "共 858 行")
	l.touch("solar-system.html", false, "")
	l.touch("racing-game/index.html", true, "")
	s := l.String()

	l2 := newWorkLedger()
	l2.ingest(s)

	it := l2.items["solar-system.html"]
	if it == nil {
		t.Fatal("ingest 应还原 solar-system.html")
	}
	if it.created != 1 || it.edited != 1 {
		t.Fatalf("ingest 应还原计数 created=1 edited=1，got %+v", it)
	}
	if l2.items["racing-game/index.html"] == nil {
		t.Fatal("ingest 应还原子目录文件 racing-game/index.html")
	}
}

// ---------------------------------------------------------------- P0-3 新增用例（副作用账本）

// TestLedger_TerminalCmdDetected run_terminal_cmd 是最常见的建文件方式，必须进台账（G4 主缺口）。
func TestLedger_TerminalCmdDetected(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{`cat > a.html <<EOF
hello
EOF`, "a.html"},
		{"echo hello > b.txt", "b.txt"},
		{"echo hello >> c.log", "c.log"},
		{"touch d.md", "d.md"},
		{"mkdir -p out/img", "out/img"},
		{"cp src.txt dst.txt", "src.txt"},
	}
	for _, c := range cases {
		hist := []model.ChatMessage{
			model.UserMessage("用终端建文件"),
			bigAssistant([]model.ToolCall{{ID: "c1", Name: "run_terminal_cmd", Arguments: `{"command":` + mustJSONQuote(c.cmd) + `}`}}),
			model.ToolMessage("c1", "run_terminal_cmd", "ok"),
		}
		l := buildWorkLedger(hist)
		if l.items[c.want] == nil {
			t.Fatalf("run_terminal_cmd %q 应记入台账 %q，items=%v", c.cmd, c.want, keysOf(l.items))
		}
	}
}

// TestLedger_TerminalReadCmdIgnored 读命令不得记账：误记会污染台账并误导模型。
func TestLedger_TerminalReadCmdIgnored(t *testing.T) {
	for _, cmd := range []string{"cat a.html", "ls -la", "grep foo bar.txt", "head -20 a.log", "tail -f x.log"} {
		hist := []model.ChatMessage{
			model.UserMessage("读文件"),
			bigAssistant([]model.ToolCall{{ID: "c1", Name: "run_terminal_cmd", Arguments: `{"command":` + mustJSONQuote(cmd) + `}`}}),
			model.ToolMessage("c1", "run_terminal_cmd", "ok"),
		}
		l := buildWorkLedger(hist)
		if len(l.items) != 0 {
			t.Fatalf("读命令 %q 不应记账，items=%v", cmd, keysOf(l.items))
		}
	}
}

// TestLedger_TerminalQuotedRedirectIgnored 引号内的 > 不得被误判为重定向（防误记）。
func TestLedger_TerminalQuotedRedirectIgnored(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("搜索"),
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "run_terminal_cmd", Arguments: `{"command":"grep \"a>b\" f.txt"}`}}),
		model.ToolMessage("c1", "run_terminal_cmd", "ok"),
	}
	l := buildWorkLedger(hist)
	if len(l.items) != 0 {
		t.Fatalf("引号内的 > 不应被当作重定向，items=%v", keysOf(l.items))
	}
}

// TestLedger_CreateDirsAndEntityToolsDetected 此前遗漏的副作用工具必须进台账。
func TestLedger_CreateDirsAndEntityToolsDetected(t *testing.T) {
	cases := []struct{ name, args, want string }{
		{"create_dirs", `{"dirs":["a/b"],"target_directory":"a/b"}`, "a/b"},
		{"create_worker", `{"name":"w1"}`, "w1"},
		{"create_role_preset", `{"name":"r1"}`, "r1"},
	}
	for _, c := range cases {
		hist := []model.ChatMessage{
			model.UserMessage("建实体"),
			bigAssistant([]model.ToolCall{{ID: "c1", Name: c.name, Arguments: c.args}}),
			model.ToolMessage("c1", c.name, "ok"),
		}
		l := buildWorkLedger(hist)
		if l.items[c.want] == nil {
			t.Fatalf("%s 应记入台账 %q，items=%v", c.name, c.want, keysOf(l.items))
		}
	}
}

// TestLedger_MediaToolDetected 媒体产出工具（重复跑 = 重复烧算力 + 覆盖产出）必须进台账。
func TestLedger_MediaToolDetected(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("合并 pdf"),
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "pdf_merge", Arguments: `{"inputs":["a.pdf"],"output":"out.pdf"}`}}),
		model.ToolMessage("c1", "pdf_merge", "ok"),
		bigAssistant([]model.ToolCall{{ID: "c2", Name: "video_cut", Arguments: `{"output":"clip.mp4"}`}}),
		model.ToolMessage("c2", "video_cut", "ok"),
	}
	l := buildWorkLedger(hist)
	for _, want := range []string{"out.pdf", "clip.mp4"} {
		if l.items[want] == nil {
			t.Fatalf("媒体产出应记入台账 %q，items=%v", want, keysOf(l.items))
		}
	}
}

// TestLedger_ReadListSeparate 只读工具进「已读」清单，不进「已产出」清单。
func TestLedger_ReadListSeparate(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("读源码"),
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"file_path":"compactor.go"}`}}),
		model.ToolMessage("c1", "read_file", "package buildmessage"),
	}
	l := buildWorkLedger(hist)
	if len(l.items) != 0 {
		t.Fatalf("read_file 不应进「已产出」，items=%v", keysOf(l.items))
	}
	if l.readItems["compactor.go"] == 0 {
		t.Fatalf("read_file 应进「已读」清单，reads=%v", l.readItems)
	}
	if l.ReadString() == "" || !strings.Contains(l.ReadString(), readPrefix) {
		t.Fatalf("已读清单应能渲染，got %q", l.ReadString())
	}
}

// TestLedger_DeadEntriesRemoved edit_file / apply_patch 在本仓库不存在，不得留在白名单里（死条目会误导维护）。
func TestLedger_DeadEntriesRemoved(t *testing.T) {
	for _, dead := range []string{"edit_file", "apply_patch"} {
		if _, ok := ledgerWriteTools[dead]; ok {
			t.Fatalf("死条目 %s 不应再出现在台账白名单（本仓库无此工具）", dead)
		}
		if isWrite, _ := isLedgerWriteTool(dead); isWrite {
			t.Fatalf("isLedgerWriteTool(%s) 应为 false", dead)
		}
	}
}

// TestLedger_ReadListIngestRoundTrip 已读清单需跨压缩累积（与台账同理）。
func TestLedger_ReadListIngestRoundTrip(t *testing.T) {
	l := newWorkLedger()
	l.touchRead("a.go")
	l2 := newWorkLedger()
	l2.ingestReads(l.ReadString())
	if l2.readItems["a.go"] == 0 {
		t.Fatalf("已读清单应可被 ingest 还原，reads=%v", l2.readItems)
	}
}

func keysOf(m map[string]*ledgerItem) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// mustJSONQuote 把字符串转义为 JSON 字面量（测试用，便于构造含换行的命令）。
func mustJSONQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// ledgerCountOf 台账消息条数（测试本地助手）。
//
// 它曾是包级导出函数 LedgerMessageCount，生产零读者 —— 公开面被测试需要撑大。
// 放在测试文件里，断言强度不变，包外少一格符号。
func ledgerCountOf(ms []model.ChatMessage) int {
	n := 0
	for _, m := range ms {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, ledgerPrefix) {
			n++
		}
	}
	return n
}
