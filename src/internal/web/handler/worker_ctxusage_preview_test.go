package handler

// T-20：`/context-usage` 的「对话消息」预览格不再为了一句话读 500 条整行。
//
// 这条端点是前端按 1.5 秒节流轮询的（流式期间每 1.5 秒一次），而它过去把该 worker 最近 500 条
// 消息**整行**读出来（content / tool_calls / reasoning / trace_json / files_json 全在列里），
// 只为留「最后一条非空正文」的前 300 字。单连接 SQLite 上这次读还要排在模型自己的写后面。
//
// 判据三条：① 端点不再出现在那次批量读上（静态围栏，按函数体切段判）；② 阳性对照打在「尾条是
// 空气泡」与「多条非空取最新」两格上（少了判空会预览空白、少了 DESC 会预览停在最旧那条）；
// ③ segmentsOk / segments / totalChars 三格出自同一次解析（同一次请求里解析两遍，等于让自证
// 断言拿一份数据和它自己的副本比）。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// fenceSource 读端点源码并归一行尾 + 剥掉整行注释。
//
// 剥注释不是洁癖：本文件与被读文件里多处注释**就是在解释被禁的那个旧写法**（"旧写法是
// ListByWorker(id, 500)…"），连着注释一起判等于围栏红在自己同事写下的说明上，而下一次解释
// 这段历史的人只能先把句子删掉 —— 恒红的围栏等于没有围栏。
func fenceSource(t *testing.T, name string) string {
	t.Helper()
	b := readSelf(t, name)
	var kept []string
	for _, line := range strings.Split(strings.ReplaceAll(b, "\r\n", "\n"), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// TestCtxUsageFence_PreviewIsNotABulkRead 判据①：预览那一句不许再用批量读，分段只解析一次。
func TestCtxUsageFence_PreviewIsNotABulkRead(t *testing.T) {
	src := fenceSource(t, "worker_query_handler.go")

	cats := testFuncBody(t, src, "func (h *WorkerQueryHandler) usageCategories(")
	if strings.Contains(cats, "ListByWorker(") {
		t.Fatal("usageCategories 里又出现 ListByWorker：一条 300 字预览不该拉整行，端点还是 1.5 秒一次")
	}
	if !strings.Contains(cats, "LastContentByWorker(") {
		t.Fatal("usageCategories 没走 LastContentByWorker：预览要有单列读数，不然下一步又被换回批量读")
	}

	usage := testFuncBody(t, src, "func (h *WorkerQueryHandler) contextUsage(")
	if n := strings.Count(usage, "ParseArray(row.SegmentsJSON)"); n != 1 {
		t.Fatalf("contextUsage 里 SegmentsJSON 解析了 %d 次，期望 1（segmentsOk 与 segments 必须是同一份）", n)
	}
}

// TestCtxUsagePreviewSkipsEmptyTailAndTakesNewest 判据②：预览是「最新一条非空正文」，两个条件各一格。
func TestCtxUsagePreviewSkipsEmptyTailAndTakesNewest(t *testing.T) {
	router, factory, cleanup := newCtxUsageFixture(t)
	defer cleanup()

	load := usageLoad()
	factory.Conversations.UpsertContextUsage(&daosvc.ContextUsageRow{
		SessionID: "s-ctx", WindowTokens: 128000,
		EstBefore: buildmessage.EstimateRequestTokens(load), Threshold: 108800,
		SegmentsJSON: segmentsJSONOf(t, load),
	}, false)
	long := strings.Repeat("啊", 400)
	factory.Conversations.AppendMessage(&daosvc.MessageRow{
		SessionID: "s-ctx", Role: "user", Content: "早一些的正文", CreatedAt: 100})
	factory.Conversations.AppendMessage(&daosvc.MessageRow{
		SessionID: "s-ctx", Role: "assistant", Content: long, CreatedAt: 200})
	// 尾条是工具行（正文为空）——真实流式里最后落库的往往就是这种，判空少了它预览就是一片空白。
	factory.Conversations.AppendMessage(&daosvc.MessageRow{
		SessionID: "s-ctx", Role: "tool", Content: "", CreatedAt: 300})

	data := ctxUsageData(t, router, "s-ctx")
	got := previewOf(t, data, buildmessage.SegmentMessage)
	if want := string([]rune(long)[:300]) + "…"; got != want {
		t.Fatalf("预览应是**最新**一条非空正文截 300 字（尾条空气泡要跳过）：got 长度 %d、前 3 字 %q，want 长度 %d",
			len([]rune(got)), string([]rune(got)[:min(3, len([]rune(got)))]), len([]rune(want)))
	}
	if len([]rune(got)) != 301 {
		t.Fatalf("预览长度应是 300 字 + 一个省略号，实际 %d 个 rune", len([]rune(got)))
	}
	if !strings.HasPrefix(got, "啊啊啊") {
		t.Fatalf("预览开头不是那条最新正文，说明取到的是别的行（旧 ORDER BY ASC 会停在最旧那条）")
	}
}

// previewOf 取某个分类段的 textPreview（没有这一格就判红，别把缺格当成空串）。
func previewOf(t *testing.T, data map[string]any, name string) string {
	t.Helper()
	cats, _ := data["categories"].([]any)
	for _, raw := range cats {
		m, _ := raw.(map[string]any)
		if m["name"] != name {
			continue
		}
		v, ok := m["textPreview"]
		if !ok {
			t.Fatalf("%s 段没有 textPreview 格：弹窗里那一栏会空掉", name)
		}
		s, _ := v.(string)
		return s
	}
	t.Fatalf("分类段里找不到 %s：%v", name, cats)
	return ""
}

// TestCtxUsageSegmentsComeFromOneParse 判据③：三格同源 —— totalChars 必须等于返回的 segments 里
// 各段 chars 之和，segmentsOk 为真。改回「解析两遍」在数据一致时看不出来，所以这里同时钉读数
// 形状与围栏那条计数（两格一起才咬得住）。
func TestCtxUsageSegmentsComeFromOneParse(t *testing.T) {
	router, factory, cleanup := newCtxUsageFixture(t)
	defer cleanup()

	load := usageLoad()
	factory.Conversations.UpsertContextUsage(&daosvc.ContextUsageRow{
		SessionID: "s-ctx", WindowTokens: 128000,
		EstBefore: buildmessage.EstimateRequestTokens(load), Threshold: 108800,
		SegmentsJSON: segmentsJSONOf(t, load),
	}, false)

	data := ctxUsageData(t, router, "s-ctx")
	if data["segmentsOk"] != true {
		t.Fatalf("分段与总量同源时应报 segmentsOk=true，got %v", data["segmentsOk"])
	}
	segs, _ := data["segments"].([]any)
	if len(segs) != 5 {
		t.Fatalf("期望五段，got %v", data["segments"])
	}
	sum := 0
	for _, raw := range segs {
		m, _ := raw.(map[string]any)
		c, _ := m["chars"].(float64)
		sum += int(c)
	}
	if total, _ := data["totalChars"].(float64); int(total) != sum {
		t.Fatalf("totalChars(%v) 与返回的 segments 各段之和不符(%d)：两格不是同一次解析的结果", total, sum)
	}
}
