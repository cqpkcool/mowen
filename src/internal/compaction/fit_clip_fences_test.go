package compaction

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 第三轮复审（评审 D-12 ~ D-18）的围栏。这一批全部落在「压缩引擎自己那一段」：
// 编译绿、测试绿、面板绿，但交给摘要器的那份输入是错的。
//
// 每条围栏都配了**阳性对照**（同一夹具在不该动手时确实不动手），否则用例可能测的是早退分支。

// fitOne 把单条消息压进给定 token 预算，返回喂给摘要器的那一份。
func fitOne(t *testing.T, m model.ChatMessage, budget int) []model.ChatMessage {
	t.Helper()
	return NewDefaultCompactor().fitForSummarizer([]model.ChatMessage{m}, budget)
}

// D-12：截断不许切出非法 UTF-8。
//
// 旧实现是 `m.Content[:maxChars]` —— maxChars 名义是字符、实际是字节，3 字节一个汉字，
// 边界必然落在半个字上。同一份仓库里 rune 安全的写法已经出现 7 次，这三处是漏网的。
func TestFit_ClippingKeepsValidUTF8(t *testing.T) {
	body := strings.Repeat("上下文压缩逻辑审查", 400) // 全 CJK，切点必落在多字节序列中间
	// 阳性对照：预算足够时一个字都不该动
	if got := fitOne(t, model.ToolMessage("c1", "read_file", body), 100_000); len(got) != 1 || got[0].Content != body {
		t.Fatalf("未超预算却改动了内容，got %d 条", len(got))
	}
	for _, budget := range []int{64, 300, 1200, 5000} {
		got := fitOne(t, model.ToolMessage("c1", "read_file", body), budget)
		if len(got) == 0 {
			t.Fatalf("budget=%d 时拟合片段为空", budget)
		}
		if !utf8.ValidString(got[0].Content) {
			t.Fatalf("budget=%d：截断产出非法 UTF-8（评审 D-12）", budget)
		}
	}
}

// D-13：工具输出的**尾部**（失败原因所在）不许被压缩路径整段扔掉。
//
// buildmessage/truncate.go 是全项目唯一的工具输出截断口径，它存在的理由就是根因链 R1：
// 终端与构建日志的结果在尾部，纯头部截断让模型永远看不到为什么失败。压缩器此前自己
// 掐了一份头，于是「错误尾部被裁 → 摘要里没有这条失败事实 → 模型按摘要重跑同一条命令」。
func TestFit_ToolLogKeepsItsFailureTail(t *testing.T) {
	const failLine = "FATAL: connection refused (exit 1)"
	head := strings.Repeat("Downloading dependency slice ... done\n", 300)
	body := head + failLine + "\n"
	const budget = 600
	got := fitOne(t, model.ToolMessage("c1", "run_terminal_cmd", body), budget)
	if len(got) == 0 {
		t.Fatal("拟合片段为空")
	}
	if !strings.Contains(got[0].Content, failLine) {
		t.Fatalf("终端输出的失败尾部被压缩路径丢掉（评审 D-13）：产出末尾 %q",
			tailOf(got[0].Content, 120))
	}
	// 阳性对照：read_file 是「保头」形态，不该出现中段省略标记
	if !strings.Contains(got[0].Content, "中段已省略") {
		t.Fatal("run_terminal_cmd 应走保头+保尾形态（含中段省略标记）")
	}
	headOnly := fitOne(t, model.ToolMessage("c2", "read_file", body), budget)
	if strings.Contains(headOnly[0].Content, "中段已省略") {
		t.Fatalf("read_file 应保头，不该走中段截断形态")
	}
}

// D-14：喂给摘要器的预算单位是 token，不是字节。
//
// 旧写法把 token 数当字节上限切：纯 ASCII 少留 4 倍、纯中文少留 3 倍，方向一致是「多裁」。
// 判据用 ASCII 夹具（差异最大的一档）：截断后仍应留住接近 budget/4 的 token 量。
func TestFit_BudgetIsCountedInTokensNotBytes(t *testing.T) {
	// 夹具必须**真的超预算**：200 段 ASCII 只有约 1900 token，配 budget=4000 会在段 0 原样返回，
	// 用例测的是「没触发截断」那条早退分支——变异体当然抓不到（第一轮变异验证就是这么暴露的）。
	body := strings.Repeat("abc def ghi jkl mno pqrs tuvw xyz01 ", 2000) // ≈19000 token，纯 ASCII
	const budget = 4000
	got := fitOne(t, model.ToolMessage("c1", "read_file", body), budget)
	if len(got) == 0 {
		t.Fatal("拟合片段为空")
	}
	kept := buildmessage.EstimateTokens(got[0].Content)
	// 段 2 的目标是 budget/4 = 1000 token；留出截断说明的余量，只要求留住一半以上。
	// 旧实现在这里只留约 250 token（budget/4 字节 ÷ 4），这条断言必然红。
	if kept < (budget/4)/2 {
		t.Fatalf("token 预算被当成字节上限使用（评审 D-14）：目标 %d token，实得 %d", budget/4, kept)
	}
	if kept > budget {
		t.Fatalf("截断后仍超整份预算：%d > %d", kept, budget)
	}
}

// D-20：段 3 必须能缩「只带工具调用参数」的消息。
//
// 一条 assistant 的 write_file 调用可以把整份文件正文塞在 arguments 里（实测事故中是 38 KB），
// 而它的 Content 是空的。旧段 2 只认 role=tool、旧段 3 只改 Content/Reasoning，
// 这种消息两级都裁不动，fitForSummarizer 交回一份仍然超预算的片段——函数名里的「兜底」
// 在最需要它的那一种输入上失效。
func TestFit_EmergencyStageShrinksToolCallArguments(t *testing.T) {
	args := `{"file_path":"a.html","content":"` + strings.Repeat("x", 60_000) + `"}`
	assistant := model.AssistantMessage("", []model.ToolCall{{ID: "c1", Name: "write_file", Arguments: args}})
	const budget = 800
	// 阳性对照：不超预算时不动手
	if got := fitOne(t, assistant, 100_000); buildmessage.EstimateTokens(got[0].ToolCalls[0].Arguments) < buildmessage.EstimateTokens(args) {
		t.Fatal("未超预算却改动了工具参数")
	}
	got := fitOne(t, assistant, budget)
	if len(got) == 0 || len(got[0].ToolCalls) == 0 {
		t.Fatalf("消息被整条丢掉：got %d 条", len(got))
	}
	if s := NewDefaultCompactor().sizeOfMessage(got[0]); s > budget {
		t.Fatalf("工具调用参数裁不动，交回超预算片段（评审 D-20）：size=%d > budget=%d", s, budget)
	}
	if !utf8.ValidString(got[0].ToolCalls[0].Arguments) {
		t.Fatal("工具参数截断产出非法 UTF-8")
	}
}

// D-15：任务进度快照必须「先排序、后截断」。
//
// todo_write 每次提交全量清单，长任务里 completed 项按原始顺序堆在前面。旧实现先截 30 条
// 再排序，于是超过 30 条时 in_progress 那一条被整个挤掉——而「第一眼看到现在该做什么」
// 正是这个快照存在的唯一理由。
func TestTodoSnapshot_KeepsInProgressWhenOverCap(t *testing.T) {
	items := make([]todoItem, 0, todoMaxItems+10)
	for i := 0; i < todoMaxItems+9; i++ {
		items = append(items, todoItem{Title: "已完成步骤" + itoaLocal(i), Status: "completed"})
	}
	items = append(items, todoItem{Title: "现在要做的那一步", Status: "in_progress"})
	text := renderTodoSnapshot(items)
	if !strings.Contains(text, "[in_progress] 现在要做的那一步") {
		t.Fatalf("超上限时 in_progress 项被截掉（评审 D-15）：\n%s", text)
	}
	// 阳性对照：未超上限时一条不少
	few := renderTodoSnapshot([]todoItem{{Title: "只有这一条", Status: "in_progress"}})
	if !strings.Contains(few, "只有这一条") || strings.Contains(few, "项已省略") {
		t.Fatalf("未超上限却动了内容：\n%s", few)
	}
}

// D-15 附带：未登记状态不该抢「现在该做什么」那一格。
func TestTodoSnapshot_UnknownStatusSortsLast(t *testing.T) {
	items := []todoItem{
		{Title: "拼错的状态", Status: "done"},
		{Title: "正在做的", Status: "in_progress"},
		{Title: "已完成的", Status: "completed"},
	}
	text := renderTodoSnapshot(items)
	iUnknown := strings.Index(text, "拼错的状态")
	iActive := strings.Index(text, "正在做的")
	if iUnknown < 0 || iActive < 0 {
		t.Fatalf("三条都该出现：\n%s", text)
	}
	if iUnknown < iActive {
		t.Fatalf("未知状态排到了 in_progress 之前（map 零值与它并列）：\n%s", text)
	}
}

// D-16：逐次压缩审计的两份 JSON 必须有体积上界。
//
// 提交侧的 messages_compactions 早就为**完全同形状**的两份 JSON 写了体积闸，本表漏了：
// 92K token 阈值的历史约 37 万字符，压缩前后各一份 = 一次 ~70 万字符的行，每压一次多一行。
func TestHistoryAuditRow_BothSnapshotsAreBounded(t *testing.T) {
	const each = 4000
	var big []model.ChatMessage
	for i := 0; i < 300; i++ {
		big = append(big, model.ToolMessage("c"+itoaLocal(i), "read_file", strings.Repeat("汉字与ascii混排 abcdefghij", each/8)))
	}
	small := []model.ChatMessage{model.UserMessage("任务目标")}
	row := historyAuditRow(PassInput{SessionID: "s"}, Report{Acted: true}, big, small)
	if utf8.RuneCountInString(row.BeforeJSON) < 100 {
		t.Fatal("快照被清空，不是被摘要")
	}
	if n := len(row.BeforeJSON); n > usageJSONByteCap {
		t.Fatalf("压缩前快照无体积上界（评审 D-16）：%d 字节 > %d", n, usageJSONByteCap)
	}
	if n := len(row.AfterJSON); n > usageJSONByteCap {
		t.Fatalf("压缩后快照无体积上界：%d 字节", n)
	}
	// 摘要化必须**自述**：这张表没有 truncated 列，读的人只能从 JSON 本身看出这是残缺版本。
	if !strings.Contains(row.BeforeJSON, "快照已截断") && !strings.Contains(row.BeforeJSON, "未展开") {
		t.Fatal("被摘要化的快照没有留下任何自述")
	}
	// 阳性对照：小历史原样落库，不带任何截断自述。
	plain := historyAuditRow(PassInput{SessionID: "s"}, Report{Acted: true}, small, small)
	if strings.Contains(plain.BeforeJSON, "快照已截断") || strings.Contains(plain.BeforeJSON, "未展开") {
		t.Fatalf("未超限的快照被无谓摘要化：%s", plain.BeforeJSON)
	}
	if !strings.Contains(plain.BeforeJSON, "任务目标") {
		t.Fatal("小快照丢了原文")
	}
	// 逐条封顶也压不进去的那种规模（几万条）：走「整段不展开」这条唯一有硬上界的退路。
	var huge []model.ChatMessage
	for i := 0; i < 30000; i++ {
		huge = append(huge, model.UserMessage("第"+itoaLocal(i)+"轮：请继续按台账做最小增量修改"))
	}
	row2 := historyAuditRow(PassInput{SessionID: "s"}, Report{Acted: true}, huge, small)
	if n := len(row2.BeforeJSON); n > usageJSONByteCap {
		t.Fatalf("条数极端时快照失去硬上界：%d 字节", n)
	}
	if !strings.Contains(row2.BeforeJSON, "未展开") {
		t.Fatalf("条数极端时应改走整段不展开并自述，got 前 200 字 %s", row2.BeforeJSON[:min(200, len(row2.BeforeJSON))])
	}
}

// D-18：must-keep 词表不许有重复条目。
//
// 词表按频次取前 mustKeepMaxTokens 个 token；同一个词写两遍会让它的权重凭空翻倍，
// 把另一个真该保护的实体挤出名额。
func TestMustKeepWordListHasNoDuplicates(t *testing.T) {
	seen := map[string]bool{}
	for _, w := range mustKeepModalWords {
		if seen[w] {
			t.Fatalf("mustKeepModalWords 有重复条目 %q（评审 D-18）", w)
		}
		seen[w] = true
	}
}

// tailOf 取末尾若干字符（失败断言里给出上下文，别只说「没有」）。
func tailOf(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}
