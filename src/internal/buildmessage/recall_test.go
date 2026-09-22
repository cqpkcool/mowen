package buildmessage

import (
	"strings"
	"testing"
)

// ------------------------------------------------------------ 分词

// TestTokenize_CJKBigram 验证中文无需分词器的 bigram 做法：
// 这是整个软召回的地基——切不出来，后面所有打分都是空的。
func TestTokenize_CJKBigram(t *testing.T) {
	terms := Tokenize("数据库连接超时")
	if len(terms) < 5 {
		t.Fatalf("期望至少 5 个 bigram，实际 %v", terms)
	}
	for _, want := range []string{"数据", "连接", "超时"} {
		found := false
		for _, got := range terms {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("缺少 bigram %q，实际=%v", want, terms)
		}
	}
}

// TestTokenize_KeepsNegation 否定词不得被停用词表滤掉——
// 「不要修改配置」一旦丢掉否定前置词，召回到的语义就是反的。
func TestTokenize_KeepsNegation(t *testing.T) {
	terms := Tokenize("不要修改 package.json")
	has := false
	for _, te := range terms {
		if te == "不要" {
			has = true
		}
	}
	if !has {
		t.Fatalf("「不要」被当作停用词滤掉了，terms=%v", terms)
	}
	foundPath := false
	for _, te := range terms {
		if te == "package" {
			foundPath = true
		}
	}
	if !foundPath {
		t.Fatalf("ASCII 词未正确切出，terms=%v", terms)
	}
}

// ------------------------------------------------------------ C2 实体级硬召回

// TestRecall_HardEntityAlwaysWins 用户在提问里念到某个已知实体时，该文档必须排在首位，
// 且不受「正文完全不相关」影响——这是本次改造唯一 100% 确定性的承诺。
func TestRecall_HardEntityAlwaysWins(t *testing.T) {
	target := ArchiveDoc{
		Seq:      2,
		ToolName: "read_file",
		Content:  "一堆与本次提问毫无关系的正文：春种一粒粟，秋收万颗子。四季轮回，寒来暑往。",
		Entities: []string{"default_agent.go"},
	}
	docs := []ArchiveDoc{target}
	// 5 条「软相关」文档：正文塞满 query 里的词，但没有那个实体
	for i := 3; i <= 7; i++ {
		docs = append(docs, ArchiveDoc{
			Seq:      i,
			ToolName: "grep_" + string(rune('a'+i)),
			Content:  " default_agent 这个文件里到处都是 default_agent 的引用 default_agent default_agent ",
		})
	}
	idx := IndexArchive(docs)
	query := "default_agent.go 里那个函数具体怎么改？"
	hits := Recall(idx, query, "", RecallOption{MaxItems: 6})
	if len(hits) == 0 {
		t.Fatalf("硬召回未产生任何结果")
	}
	if hits[0].Doc.Seq != target.Seq {
		t.Fatalf("实体命中的文档应排首位，实际首条 Seq=%d", hits[0].Doc.Seq)
	}
	if !hits[0].Hard {
		t.Fatalf("首条应标记为 Hard=true（实体级硬召回）")
	}
	if len(hits[0].Matched) == 0 || hits[0].Matched[0] != "default_agent.go" {
		t.Fatalf("应回填命中实体，实际=%v", hits[0].Matched)
	}
}

// ------------------------------------------------------------ C3 软召回

// TestRecall_PrunedContentIsRetrievable 被 clip 砍掉的中后段必须能召回。
//
// ★ 回归锁：本用例在首次实跑时**失败过**，暴露了 bestSnippets 的「尾对齐窗口缺失」缺陷——
//   等步长滑动只生成到最后一个整窗，文档末尾不足一窗的那一截永远进不了候选，
//   而工具输出的错误堆栈 / 断言汇总 / exit code 恰恰都在最尾部。
//   这与 clip() 「保头丢尾」是同款错误在召回侧的翻版，故本用例刻意把事实埋在**最后一屏之内**。
func TestRecall_PrunedContentIsRetrievable(t *testing.T) {
	var b strings.Builder
	b.WriteString("> vitest run\n")
	for b.Len() < 3000 {
		b.WriteString("[runner] case ok\n")
	}
	b.WriteString("\n[error] 连接 Redis 失败，目标地址 127.0.0.1:6379，端口 6379\n")
	full := b.String()

	docs := []ArchiveDoc{{
		Seq:      1,
		ToolName: "run_terminal_cmd",
		Content:  full,
		Size:     len([]rune(full)),
		IsError:  true,
	}}
	idx := IndexArchive(docs)
	hits := Recall(idx, "刚才那个终端报错的端口是多少？连接 Redis 失败那个", "", RecallOption{MaxItems: 5})
	if len(hits) == 0 {
		t.Fatalf("软召回未命中")
	}
	joined := strings.Join(hits[0].Snippets, "\n")
	if !strings.Contains(joined, "6379") {
		t.Fatalf("召回片段未覆盖关键事实（端口），片段=\n%s", joined)
	}
	// 片段必须是原文的一段，不能是全文回填（否则等于没裁剪）
	if len([]rune(joined)) > 2000 {
		t.Fatalf("片段体量应远小于原文 %d，实际 %d", len([]rune(full)), len([]rune(joined)))
	}
}

// TestRecall_SnippetPreservesCase 片段必须切自**原文**：
// 标识符大小写敏感，把 KEYFACT-8848 回填成 keyfact-8848 等于召回了错误答案。
func TestRecall_SnippetPreservesCase(t *testing.T) {
	doc := ArchiveDoc{
		Seq:      1,
		ToolName: "read_file",
		Content:  "func mid() {}\n// KEYFACT-8848: 关键入口\nfunc entry() {}\n" + strings.Repeat("// pad\n", 400),
	}
	idx := IndexArchive([]ArchiveDoc{doc})
	hits := Recall(idx, "KEYFACT-8848 那行说什么", "", RecallOption{MaxItems: 3})
	if len(hits) == 0 {
		t.Fatalf("未召回")
	}
	joined := strings.Join(hits[0].Snippets, "\n")
	if !strings.Contains(joined, "KEYFACT-8848") {
		t.Fatalf("片段里的标识符被改写了大小写：\n%s", joined)
	}
}

// TestRecall_SkipsAlreadyVisible 已在上下文里的内容不该重复注入（同一段不付两次 token）。
func TestRecall_SkipsAlreadyVisible(t *testing.T) {
	body := "这里写满了错误端口 6379 与 Redis 地址,重复注入毫无意义。" + strings.Repeat("填充内容。", 200)
	doc := ArchiveDoc{Seq: 1, ToolName: "run_terminal_cmd", Content: body}
	idx := IndexArchive([]ArchiveDoc{doc})
	hits := Recall(idx, "错误端口 6379 Redis 地址", body, RecallOption{MaxItems: 3})
	if len(hits) != 0 {
		t.Fatalf("已可见内容应被去重丢弃，实际召回 %d 条", len(hits))
	}
}

// TestRecall_RecencyNotAbsolute 新鲜度衰减必须**有下限**：
// 第 2 轮的初始配置往往是第 20 轮排查问题的关键，不能因为年代久远永远沉底。
func TestRecall_RecencyNotAbsolute(t *testing.T) {
	strongOld := ArchiveDoc{
		Seq:      1,
		ToolName: "tool_old",
		Content:  "数据库连接超时的根因是连接池上限，数据库连接超时，数据库连接超时，数据库连接超时。",
	}
	weakNew := ArchiveDoc{
		Seq:      20,
		ToolName: "tool_new",
		Content:  "数据库连接超时这个词只出现一次。后面都是别的无关内容。",
	}
	idx := IndexArchive([]ArchiveDoc{strongOld, weakNew})
	hits := Recall(idx, "数据库连接超时", "", RecallOption{MaxItems: 2})
	if len(hits) < 2 {
		t.Fatalf("两条都应有机会进入结果，实际 %d 条", len(hits))
	}
	if hits[0].Doc.Seq != strongOld.Seq {
		t.Fatalf("强相关的旧内容应压过弱相关的新内容（Seq=%d 排在前面）", hits[0].Doc.Seq)
	}
}

// TestRecall_DiversityPerTool 同一个工具的 N 次调用不得占满召回预算
// （一次轮询 10 次同一命令会把其它来源挤出去）。
func TestRecall_DiversityPerTool(t *testing.T) {
	var docs []ArchiveDoc
	for i := 1; i <= 8; i++ {
		docs = append(docs, ArchiveDoc{
			Seq:      i,
			ToolName: "run_terminal_cmd",
			Content:  "数据库连接超时 端口 6379 失败错误堆栈 第 " + string(rune('0'+i)) + " 次重试。",
		})
	}
	docs = append(docs, ArchiveDoc{
		Seq: 99, ToolName: "read_file",
		Content: "数据库连接超时 端口 6379 的配置文件来源。",
	})
	idx := IndexArchive(docs)
	hits := Recall(idx, "数据库连接超时 端口 6379", "", RecallOption{MaxItems: 8, MaxPerTool: 2})
	perTool := map[string]int{}
	for _, h := range hits {
		perTool[h.Doc.ToolName]++
	}
	if perTool["run_terminal_cmd"] > 2 {
		t.Fatalf("同工具召回条数超过 MaxPerTool=2，实际 %d", perTool["run_terminal_cmd"])
	}
}

// TestRecall_BlockLabeledAsHistorical 块必须显式声明「这是历史原文、不是本轮新产物」，
// 否则模型会把它当作刚刚执行完的结果，做出重复执行或错误时序判断。
func TestRecall_BlockLabeledAsHistorical(t *testing.T) {
	doc := ArchiveDoc{Seq: 5, ToolName: "run_terminal_cmd", Content: "端口 6379 报错端口 6379 失败。", Size: 12345, ArgsBrief: `{"command":"npm test"}`}
	idx := IndexArchive([]ArchiveDoc{doc})
	hits := Recall(idx, "端口 6379 报错", "", RecallOption{MaxItems: 3})
	block, tokens := BuildRecallBlock(hits)
	if block == "" || tokens == 0 {
		t.Fatalf("组装出的块不应为空")
	}
	for _, want := range []string{"历史原文片段", "不是本轮新产生的结果", "第 5 次工具调用", "run_terminal_cmd", "12345"} {
		if !strings.Contains(block, want) {
			t.Fatalf("召回块缺少关键标注 %q，块=\n%s", want, block)
		}
	}
	// 空结果必须产出空块（不能造出一个空标题占位置）
	if b, _ := BuildRecallBlock(nil); b != "" {
		t.Fatalf("无召回结果时不应产出块")
	}
}

// TestRecall_RespectsTokenBudget 召回块不得超过预算。
func TestRecall_RespectsTokenBudget(t *testing.T) {
	var docs []ArchiveDoc
	for i := 1; i <= 10; i++ {
		docs = append(docs, ArchiveDoc{
			Seq: i, ToolName: "tool_" + string(rune('a'+i)),
			Content: strings.Repeat("数据库连接超时的排查日志，端口 6379。", 300),
		})
	}
	idx := IndexArchive(docs)
	hits := Recall(idx, "数据库连接超时 端口 6379", "", RecallOption{MaxItems: 10, MaxTokens: 1200})
	_, tokens := BuildRecallBlock(hits)
	if tokens > 1200 {
		t.Fatalf("召回块 token=%d 超出预算 1200", tokens)
	}
}

// TestRecall_BlockTellsHowToFetchFullOriginal 召回块结尾必须把「片段不够完整怎么办」指向
// recall_context + seq，而不是「用相同参数重新调用该工具」。
//
// 片段是窗口化的（SnippetChars 量级），模型看到一半往往会想重跑原命令；
// 而召回的入口本来就带 seq（块里每条都标了「第 N 次工具调用」），精确取回原文即可。
func TestRecall_BlockTellsHowToFetchFullOriginal(t *testing.T) {
	doc := ArchiveDoc{Seq: 7, ToolName: "run_terminal_cmd", Content: "redis 连接被拒绝 端口 6391 的排查日志若干", Size: 30000}
	hits := Recall(IndexArchive([]ArchiveDoc{doc}), "redis 连接被拒绝 6391", "", RecallOption{MaxItems: 3})
	block, _ := BuildRecallBlock(hits)
	for _, want := range []string{"recall_context", "seq=", "第 7 次工具调用"} {
		if !strings.Contains(block, want) {
			t.Fatalf("召回块缺少 %q（模型据此才能精确取回原文），块=\n%s", want, block)
		}
	}
	// 退路必须带前提：recall_context 未注册（被 worker 的工具白名单挡掉）时才重放。
	if i := strings.Index(block, "重新调用"); i >= 0 && !strings.Contains(block[:i], "recall_context") {
		t.Fatalf("「重新调用」必须写成 recall_context 不可用时的退路，块=\n%s", block)
	}
}

// ------------------------------------------------------------ 锚点层

// TestAnchor_ConstraintKeptVerbatim 约束必须**带着否定词**原样保留：
// 「不要修改配置文件」被提炼成要点时最容易丢掉「不要」，语义直接反转。
func TestAnchor_ConstraintKeptVerbatim(t *testing.T) {
	texts := []string{
		"帮我做个工具。不要修改 package.json。顺便说一下今天天气不错。",
		"安装依赖必须用 pnpm，不许用 npm。",
	}
	cons := ExtractConstraints(texts, 8)
	if len(cons) < 2 {
		t.Fatalf("应抽出 2 条约束，实际 %v", cons)
	}
	joined := strings.Join(cons, "\n")
	for _, want := range []string{"不要修改 package.json", "必须用 pnpm"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("约束未保留原句 %q，实际=%v", want, cons)
		}
	}
}

// TestAnchorBlock_OriginalNeedAlwaysPresent 原始需求在任意轮都应出现在锚点块里。
func TestAnchorBlock_OriginalNeedAlwaysPresent(t *testing.T) {
	in := AnchorInput{
		OriginalNeed: "做一个订单对账工具，输出 CSV 报表",
		Constraints:  []string{"不要修改 package.json"},
		Entities:     []string{"default_agent.go", "127.0.0.1:6379"},
	}
	block, _ := AnchorBlock(in)
	for _, want := range []string{"原始需求", "做一个订单对账工具", "不要修改 package.json", "127.0.0.1:6379"} {
		if !strings.Contains(block, want) {
			t.Fatalf("锚点块缺少 %q，块=\n%s", want, block)
		}
	}
	// 全空输入不应产出「## xxx（无）」这种噪声块
	if b, _ := AnchorBlock(AnchorInput{}); b != "" {
		t.Fatalf("空输入应返回空块，实际=%q", b)
	}
}

// TestExtractEntities 实体抽取覆盖：路径 / 端口 / 错误码 / 标识符。
func TestExtractEntities(t *testing.T) {
	got := strings.Join(ExtractEntities(`读取 src/internal/agent/impl/default_agent.go 报 ECONNREFUSED 于 127.0.0.1:6379，见 run_terminal_cmd 与 #1234`, 40), " ")
	for _, want := range []string{"src/internal/agent/impl/default_agent.go", "127.0.0.1:6379", "ECONNREFUSED", "#1234"} {
		if !strings.Contains(got, want) {
			t.Fatalf("未抽到实体 %q，实际=%s", want, got)
		}
	}
}

// TestTrimToTokens 预算裁剪不得把「原始需求」整段弄丢（宁可半截）。
func TestTrimToTokens(t *testing.T) {
	long := strings.Repeat("这是一个很长的原始需求描述。", 500)
	out := TrimToTokens(long, 300)
	if out == "" {
		t.Fatalf("不得返回空")
	}
	if EstimateTokens(out) > 320 {
		t.Fatalf("裁剪后仍超预算：%d token", EstimateTokens(out))
	}
	if !strings.HasPrefix(out, "这是一个很长的原始需求描述。") {
		t.Fatalf("应保留头部（原始需求优先），实际=%q", out[:30])
	}
}
