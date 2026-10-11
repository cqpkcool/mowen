package handler

// 本文件钉住 /context-usage 面板端点的对外形状（方案 docs/context-compression-redesign.md §4）。
//
// 这个端点曾经的失效形态不是「报错」，而是**报出一个能看的假数**：工具段按对话消息 ×30% 编、
// 连接器段硬编码 0、字符再乘 2.5 换成第三套 token。所以这里的断言重点不是「有值」，而是三条：
//   1. 每一格都等于 messages_compactions 那一行的某一列（端点不现算任何一个数）；
//   2. 没有那一行就是**没有读数**（available=false），不回落成一套本地估算；
//   3. 量不到的格子返回 JSON null 而不是 0（0 是「量出来就是 0」，两回事）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	wsvc "github.com/mowen/mowen-go/src/internal/web/services"
)

// newCtxUsageFixture 临时库 + 一个 worker / 会话 + 只注册查询路由的 handler。
func newCtxUsageFixture(t *testing.T) (*wsvc.Router, *dao.Factory, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "mowen-ctx-usage")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	factory, err := dao.NewFactory(filepath.Join(dir, "usage.db"))
	if err != nil {
		os.RemoveAll(dir)
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: "w-ctx", Name: "用量员工", SystemPrompt: "你是助手"}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	if err := factory.Sessions.Insert(&daosvc.WorkerSession{ID: "s-ctx", WorkerID: "w-ctx", Title: "t", Mode: "agent", Status: "active"}); err != nil {
		t.Fatalf("播种会话失败: %v", err)
	}
	owner := NewWorkerHandler(nil, nil, nil, factory.Workers, factory.Sessions, factory.Conversations,
		nil, nil, factory.Tasks, factory.Cycles, nil, nil, nil, nil)
	router := wsvc.NewRouter()
	NewWorkerQueryHandler(owner).register(router)
	return router, factory, func() { factory.Close(); os.RemoveAll(dir) }
}

// ctxUsageData 打一次面板端点，返回 data 那层。
func ctxUsageData(t *testing.T, router *wsvc.Router, sid string) map[string]any {
	t.Helper()
	code, resp := doReq(t, router, "GET", "/api/ai/workers/w-ctx/context-usage?sessionId="+sid, "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("面板端点应 200/ok，实际 code=%d resp=%v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	if data == nil {
		t.Fatalf("面板端点未返回对象：%v", resp)
	}
	return data
}

// usageLoad 一份最小可量的请求载荷：系统块 + 一条用户消息（工具段刻意留空，见用例 5 的 0 vs null）。
func usageLoad() buildmessage.RequestLoad {
	return buildmessage.RequestLoad{
		System:   "你是助手，请按需求交付文件",
		Messages: []model.ChatMessage{{Role: model.RoleUser, Content: "帮我写一个太阳系页面"}},
	}
}

// usageLoadWithMemory 同上，但带上那两条「每次调用前置注入、不落库」的记忆块。
//
// 为什么单列一份夹具：注入块不在 messages 表里，端点要按**头部前缀**把它们从消息流里认出来
// 并拆成 user_memory / memory 两段。用不带注入块的载荷跑，两段恒为 0，
// 「识别前缀」这件事坏了也照样绿——那正是过去「用户记忆那一栏写了但看不见花了多少」的形状。
func usageLoadWithMemory() buildmessage.RequestLoad {
	load := usageLoad()
	load.Messages = append(load.Messages,
		model.SystemMessage(buildmessage.BlockUserMemory+" · 用户设定]\n不要修改 package.json，必须用 pnpm。"),
		model.SystemMessage(buildmessage.BlockAnchor+" · 本会话固定锚点]\n## 原始需求\n做一个太阳系页面"),
		model.SystemMessage(buildmessage.BlockRecall+" · 本会话较早轮次的原文片段]\n## 1. 第 2 次工具调用 · grep"),
	)
	return load
}

// segmentsJSONOf 走**真生产者**序列化分段：本文件因此钉的是「端点读的是这一列」，
// 而不是「端点认识我手写的字符串」——手写字面量会把分段键名的漂移整个吞掉。
func segmentsJSONOf(t *testing.T, load buildmessage.RequestLoad) string {
	t.Helper()
	b, err := json.Marshal(buildmessage.RequestSegments(load))
	if err != nil {
		t.Fatalf("序列化分段失败: %v", err)
	}
	return string(b)
}

// TestContextUsage_NoRowSaysNoReading 没有那一行 = 没有读数：available=false，且一个数字键都不给。
//
// 为什么钉"不给数字键"：前端过去在拿不到读数时会退回本地估算（方案 §5 的 V-4 复发点）。
// 只要这里还捎一个 0，面板就可能把兜底数排版成实测数；键不存在则任何回落都会当场露形。
func TestContextUsage_NoRowSaysNoReading(t *testing.T) {
	router, _, cleanup := newCtxUsageFixture(t)
	defer cleanup()

	data := ctxUsageData(t, router, "s-ctx")
	if data["available"] != false {
		t.Fatalf("无用量行时应如实 available=false，got %v", data["available"])
	}
	if detail, _ := data["detail"].(string); detail == "" {
		t.Fatal("available=false 必须带一句为什么没读数，否则面板只能显示空白")
	}
	if cats, _ := data["categories"].([]any); len(cats) != 0 {
		t.Fatalf("无读数时不该给出分类段，got %d 段", len(cats))
	}
	for _, k := range []string{"usedTokens", "sentTokens", "estAfter", "threshold", "totalTokens", "maxTokens", "segmentsOk"} {
		if _, ok := data[k]; ok {
			t.Fatalf("无读数时不应下发数字键 %s（前端会把它当成实测值排版）", k)
		}
	}
}

// TestContextUsage_EveryCellEqualsAColumnOfTheRow 逐格对账：端点只是那一行的投影。
func TestContextUsage_EveryCellEqualsAColumnOfTheRow(t *testing.T) {
	router, factory, cleanup := newCtxUsageFixture(t)
	defer cleanup()

	load := usageLoad()
	est := buildmessage.EstimateRequestTokens(load)
	row := &daosvc.ContextUsageRow{
		SessionID:     "s-ctx",
		WindowTokens:  128000,
		EstBefore:     est,
		Threshold:     108800,
		SegmentsJSON:  segmentsJSONOf(t, load),
		CompressCount: 3,
		LastStage:     "summarize_all",
		EstAfter:      est + 1, // 只要求「不等于 est_before」：读错列才会看不出来
		BeforeJSON:    `{"messages":["a"]}`,
		AfterJSON:     `{"messages":["b"]}`,
		Truncated:     true,
		UpdatedAt:     1234567,
	}
	// compress_count 由 SQL 自增，不吃结构体里的字段（并发提交互相吞计数的老坑）。
	// 所以这里压三次才得到 3：一次都写不进 3，也证明了这个键不是"读改写算出来的"。
	for i := 0; i < 3; i++ {
		factory.Conversations.UpsertContextUsage(row, true)
	}
	row.CompressCount = 3

	data := ctxUsageData(t, router, "s-ctx")
	if data["available"] != true {
		t.Fatalf("有读数时应 available=true，got %v", data["available"])
	}
	if data["sessionId"] != "s-ctx" {
		t.Fatalf("sessionId 应回显读的是哪个会话，got %v", data["sessionId"])
	}
	want := map[string]any{
		"totalTokens":   float64(row.WindowTokens),
		"maxTokens":     float64(row.WindowTokens),
		"usedTokens":    float64(row.EstBefore),
		"estAfter":      float64(row.EstAfter),
		"threshold":     float64(row.Threshold),
		"compressCount": float64(row.CompressCount),
		"lastStage":     row.LastStage,
		"truncated":     true,
		"beforeJson":    row.BeforeJSON,
		"afterJson":     row.AfterJSON,
		"updatedAt":     float64(row.UpdatedAt),
		"segmentsOk":    true,
	}
	for k, v := range want {
		if got := data[k]; got != v {
			t.Fatalf("%s 应等于那一行的列值 %v，got %v", k, v, got)
		}
	}
	// 「已存储 N tokens」这一格旧口径是 messages 表的字符估算，新口径是整份请求的估算：
	// 两者同名不同源就会重现「两格对不上」。usedTokens 必须吃 est_before，不接受第二次计算。
	if used, _ := data["usedTokens"].(float64); used != float64(est) {
		t.Fatalf("usedTokens 必须是 est_before（整份请求口径），got %v want %d", used, est)
	}
	// autoCompressed 这类"再算一遍的布尔"不得复活：面板要压几次就读 compress_count。
	if _, ok := data["autoCompressed"]; ok {
		t.Fatal("端点不该自己派生 autoCompressed（读 compressCount 即可，多一个口径就多一处漂移）")
	}
	comp, _ := data["compression"].(map[string]any)
	if comp == nil {
		t.Fatal("未返回 compression 子对象")
	}
	if comp["count"] != float64(3) || comp["lastStage"] != "summarize_all" || comp["estAfter"] != float64(row.EstAfter) {
		t.Fatalf("compression 子对象应镜像同一行的压缩列，got %v want count=3/estAfter=%d", comp, row.EstAfter)
	}
	if _, ok := comp["lastDropped"]; ok {
		t.Fatal("compression 里不得再出现 lastDropped/lastShrunk/lastCompacted/reasons（那份逐条明细已随快照包退场）")
	}
}

// TestContextUsage_SentSourceHasTwoValuesOnly 分子只有「provider 回传过」与「没回传」两态。
//
// 旧实现有第三种："compression" / "estimate"——同一格里塞三个口径，读的人不知道这个数能不能信。
func TestContextUsage_SentSourceHasTwoValuesOnly(t *testing.T) {
	router, factory, cleanup := newCtxUsageFixture(t)
	defer cleanup()

	load := usageLoad()
	factory.Conversations.UpsertContextUsage(&daosvc.ContextUsageRow{
		SessionID: "s-ctx", WindowTokens: 128000,
		EstBefore: buildmessage.EstimateRequestTokens(load), Threshold: 108800,
		SegmentsJSON: segmentsJSONOf(t, load),
	}, false)

	data := ctxUsageData(t, router, "s-ctx")
	if data["sentSource"] != "none" {
		t.Fatalf("provider 未回传时 sentSource 应是 none，got %v", data["sentSource"])
	}
	if data["sentTokens"] != float64(0) {
		t.Fatalf("没回传就是没有读数，sentTokens 应为 0（面板据此显示「无读数」而不是造一个数），got %v", data["sentTokens"])
	}

	factory.Conversations.SetContextUsageSentTokens("s-ctx", 4242)
	data = ctxUsageData(t, router, "s-ctx")
	if data["sentSource"] != "usage" || data["sentTokens"] != float64(4242) {
		t.Fatalf("回传后应 sentSource=usage / sentTokens=4242，got %v / %v", data["sentSource"], data["sentTokens"])
	}
}

// TestContextUsage_SegmentMismatchIsMarkedNotSmoothed 自证断言 1 的接法：Σ分段 ≠ est_before 时
// 必须把 segmentsOk=false 交出去，而不是在这里抹平——截图那种「两格对不上」就是被抹平出来的。
func TestContextUsage_SegmentMismatchIsMarkedNotSmoothed(t *testing.T) {
	router, factory, cleanup := newCtxUsageFixture(t)
	defer cleanup()

	factory.Conversations.UpsertContextUsage(&daosvc.ContextUsageRow{
		SessionID: "s-ctx", WindowTokens: 128000,
		EstBefore:    buildmessage.EstimateRequestTokens(usageLoad()) + 1, // 故意差 1
		Threshold:    108800,
		SegmentsJSON: segmentsJSONOf(t, usageLoad()),
	}, false)

	data := ctxUsageData(t, router, "s-ctx")
	if data["segmentsOk"] != false {
		t.Fatalf("分段与总量不等时必须报异常标记，got %v", data["segmentsOk"])
	}
	if n, _ := data["segments"].([]any); len(n) != 5 {
		t.Fatalf("segments 原样给出五段供面板展开，got %v", data["segments"])
	}
}

// TestContextUsage_FiveMeasuredOneNull 六格的读数形状：五格实测、一格 null。
//
// null 与 0 的分工是本用例的重点：工具段这轮真的是 0 token，它就得是 0；
// 用户记忆/记忆注入这两格本轮也是 0（夹具没放注入块），同样是 0 而不是 null——
// 「这次没花」和「这格从来量不出来」必须能分开。只有连接器那一格是 null。
func TestContextUsage_FiveMeasuredOneNull(t *testing.T) {
	router, factory, cleanup := newCtxUsageFixture(t)
	defer cleanup()

	load := usageLoad()
	factory.Conversations.UpsertContextUsage(&daosvc.ContextUsageRow{
		SessionID: "s-ctx", WindowTokens: 128000,
		EstBefore: buildmessage.EstimateRequestTokens(load), Threshold: 108800,
		SegmentsJSON: segmentsJSONOf(t, load),
	}, false)

	data := ctxUsageData(t, router, "s-ctx")
	cats, _ := data["categories"].([]any)
	if len(cats) != 6 {
		t.Fatalf("面板六格，got %d", len(cats))
	}
	byName := map[string]map[string]any{}
	var order []string
	for _, raw := range cats {
		m, _ := raw.(map[string]any)
		name, _ := m["name"].(string)
		byName[name] = m
		order = append(order, name)
	}
	wantOrder := []string{buildmessage.SegmentSystem, buildmessage.SegmentTools, buildmessage.SegmentMessage,
		buildmessage.SegmentUserMemory, buildmessage.SegmentMemory, "connectors"}
	for i := range wantOrder {
		if order[i] != wantOrder[i] {
			t.Fatalf("分类顺序/name 与段键不一致：%v vs %v", order, wantOrder)
		}
	}
	// 段键必须与 buildmessage 的常量同源（用例开头就是按常量序列化的，这里再钉一次读取侧）
	if buildmessage.SegmentSystem != "system" || buildmessage.SegmentTools != "tools" || buildmessage.SegmentMessage != "messages" {
		t.Fatalf("段键变了要同步面板：system/tools/messages，got %q/%q/%q",
			buildmessage.SegmentSystem, buildmessage.SegmentTools, buildmessage.SegmentMessage)
	}
	for _, name := range wantOrder[:5] {
		m := byName[name]
		if _, ok := m["tokens"]; !ok {
			t.Fatalf("%s 段应有 tokens 键（量到的那五格）", name)
		}
		tok, _ := m["tokens"].(float64)
		pct, ok := m["pct"].(float64)
		if !ok {
			t.Fatalf("%s 段的 pct 应是数字，got %v", name, m["pct"])
		}
		if want := tok * 100.0 / 128000.0; pct != want {
			t.Fatalf("%s 段占比必须与顶部同一个分母：got %v want %v", name, pct, want)
		}
		if name == buildmessage.SegmentTools && tok != 0 {
			t.Fatalf("本用例没有工具声明，工具段应实测为 0（0 与 null 的分工不能含混），got %v", tok)
		}
		if src, _ := m["source"].(string); src == "" {
			t.Fatalf("%s 段必须写明文本来源", name)
		}
	}
	for _, name := range wantOrder[5:] {
		m := byName[name]
		for _, k := range []string{"tokens", "chars", "pct"} {
			v, ok := m[k]
			if !ok {
				t.Fatalf("%s 段必须显式给出 %s:null（缺键与 null 在前端是两种渲染）", name, k)
			}
			if v != nil {
				t.Fatalf("%s 段没有可独立计量的读数，%s 必须是 null 而不是 %v（0 会被读成「量出来就是 0」）", name, k, v)
			}
		}
		if src, _ := m["source"].(string); src == "" {
			t.Fatalf("%s 段必须说明为什么没有读数", name)
		}
	}
}

// TestContextUsage_MemoryBlocksGetOwnReading 注入型记忆块必须单列，且不能算进「对话消息」。
//
// 三条各有靶子：
//   ① 用户记忆那格有真读数 —— 靶子：RequestLoadOf 不认 [用户记忆 前缀（改头部文案就会犯）。
//   ② 对话消息段**不含**注入块 —— 靶子：把 Memory 并进 Messages 计数，面板就会说「用户没花 token」。
//   ③ Σ 五段 == 总量 —— 靶子：分段口径与整份口径分家（这条同时是整块读数的自证断言）。
func TestContextUsage_MemoryBlocksGetOwnReading(t *testing.T) {
	router, factory, cleanup := newCtxUsageFixture(t)
	defer cleanup()

	load := usageLoadWithMemory()
	factory.Conversations.UpsertContextUsage(&daosvc.ContextUsageRow{
		SessionID: "s-ctx", WindowTokens: 128000,
		EstBefore: buildmessage.EstimateRequestTokens(load), Threshold: 108800,
		SegmentsJSON: segmentsJSONOf(t, load),
	}, false)

	data := ctxUsageData(t, router, "s-ctx")
	byName := map[string]map[string]any{}
	for _, raw := range data["categories"].([]any) {
		m, _ := raw.(map[string]any)
		byName[m["name"].(string)] = m
	}
	tok := func(k string) float64 {
		v, ok := byName[k]["tokens"].(float64)
		if !ok {
			t.Fatalf("%s 段没有数字读数：%v", k, byName[k])
		}
		return v
	}
	if data["segmentsOk"] != true {
		t.Fatalf("Σ分段必须等于总量，got %v（分段与总量分家时这屏读数不可用）", data["segmentsOk"])
	}
	if v := tok(buildmessage.SegmentUserMemory); v <= 0 {
		t.Fatalf("用户记忆段读数为 %v——注入块没被认出来，那一栏花了多少上下文在面板上是隐形的", v)
	}
	if v := tok(buildmessage.SegmentMemory); v <= 0 {
		t.Fatalf("记忆注入段（锚点+召回）读数为 %v", v)
	}
	// 对话消息段只剩夹具里那一条真·历史消息：注入块一条都不许混进来。
	msgTok := tok(buildmessage.SegmentMessage)
	onlyHistory := buildmessage.EstimateRequestTokens(buildmessage.RequestLoad{
		Messages: []model.ChatMessage{{Role: model.RoleUser, Content: "帮我写一个太阳系页面"}}})
	if int(msgTok) != onlyHistory {
		t.Fatalf("对话消息段应等于「去掉注入块后的历史」=%d，got %d", onlyHistory, int(msgTok))
	}
	// 三条注入块都该被认出：两段读数之和 > 0，且整份请求的头部一个字没少。
	sum := tok(buildmessage.SegmentSystem) + msgTok + tok(buildmessage.SegmentTools) +
		tok(buildmessage.SegmentUserMemory) + tok(buildmessage.SegmentMemory)
	if int(sum) != int(data["usedTokens"].(float64)) {
		t.Fatalf("Σ五段 %d ≠ 总量 %v", int(sum), data["usedTokens"])
	}
}

// TestContextUsage_ReadingIsPerSession 读的是「那一个会话」的那一行，不是「那一个 worker」的某一行。
//
// 这条本来不必单列：端点从一开始就按 sessionId 查。但前端曾经**不带**这个参数（#178 一起修的缺陷），
// 于是「在 A 会话里聊、面板显示 default 会话的用量」——读数是真的，只是不是这个会话的，界面上完全看不出来。
// 所以这里要钉的是「两个会话的读数确实是两回事」：default 没有行时，带了 sid 才有数、不带就没有。
// 反过来说，端点若把回落写成"顺手取该 worker 的任意一行"，第一个断言就会红。
func TestContextUsage_ReadingIsPerSession(t *testing.T) {
	router, factory, cleanup := newCtxUsageFixture(t)
	defer cleanup()

	load := usageLoad()
	factory.Conversations.UpsertContextUsage(&daosvc.ContextUsageRow{
		SessionID: "s-ctx", WindowTokens: 128000,
		EstBefore: buildmessage.EstimateRequestTokens(load), Threshold: 108800,
		SegmentsJSON: segmentsJSONOf(t, load),
	}, false)

	if data := ctxUsageData(t, router, "s-ctx"); data["available"] != true || data["sessionId"] != "s-ctx" {
		t.Fatalf("按会话查应有该会话的读数并回显 sessionId，got %v / %v", data["available"], data["sessionId"])
	}
	// 缺参数才回落 default：该 worker 的 default 会话没有行，于是如实「没有读数」，
	// 不许顺着 worker 找出「另一个会话的那一行」来凑一个数。
	code, resp := doReq(t, router, "GET", "/api/ai/workers/w-ctx/context-usage", "")
	if code != 200 || resp["ok"] != true {
		t.Fatalf("缺 sessionId 时应回落 default 会话并 200，实际 code=%d resp=%v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	if data["available"] != false {
		t.Fatalf("default 会话没有读数，不该报 available=true（那意味着按 worker 捞了别的会话的行）：%v", data)
	}
	if sid, _ := data["sessionId"].(string); sid != "" {
		t.Fatalf("available=false 时不该回显 sessionId，got %q", sid)
	}
}

// TestContextUsage_RetiredProducersAreGone 旧的两条现算路径不得复活：
//   - internal/compression 那份进程内 map（与表并存的第二份真相）；
//   - 端点自己扫 messages 表 + charToToken=2.5 换算 + 工具段按 ×0.3 编数。
//
// 静态断言而不是行为断言：这些写法删掉之后行为上不会有任何报错，只会在下一次有人"顺手加回来"时复发。
//
// 判据吃**剥掉注释之后**的源码：本文件上方那段历史说明就写着 charToToken 与 ×30%，
// 连着注释一起判等于把自己钉死，下一次写"这里过去是假的"都要先删句子。
func TestContextUsage_RetiredProducersAreGone(t *testing.T) {
	b, err := os.ReadFile("worker_query_handler.go")
	if err != nil {
		t.Fatalf("读取端点源码失败：%v", err)
	}
	var kept []string
	for _, line := range strings.Split(string(b), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		kept = append(kept, line)
	}
	src := strings.Join(kept, "\n")
	for _, gone := range []string{"compression.Get", "compressionToJSON", "charToToken", "* 0.3", "0.3 *", "LatestRoundTokens"} {
		if strings.Contains(src, gone) {
			t.Fatalf("面板端点里不得再出现 %q（方案 §4：读数一律来自 messages_compactions 那一行）", gone)
		}
	}
	if _, err := os.Stat(filepath.Join("..", "..", "compression")); !os.IsNotExist(err) {
		t.Fatal("internal/compression 包必须整体退场（一份与表并存的进程内 map 就是第二份真相）")
	}
}
