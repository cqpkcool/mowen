package impl

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/memory"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件是本次防失忆改造的**总验收闸**。
//
// 它刻意不走 mock 大道观量的路子，而是走真实链路：
//   真实 SQLite DAO → 真实 MemoryStore → 真实 execTool（含真实 clip）→ 真实 Compactor → 真实 buildChatRequest
// 唯一被替换的是工具注册表与模型调用（前者喂确定性输出，后者根本不需要真的调用——
// 断言的对象是「提交给模型的 request 里有没有那段话」，模型回什么不重要）。
//
// 场景复刻调研里最常见的失忆投诉：
//   第 2 轮跑终端命令，第 3 轮读文件，中间几十轮噪声对话，
//   然后用户回头追问「刚才那个报错的端口是多少」「那个文件里 KEYFACT 那行说什么」。
// 这两件事的内容分别在 **clip 的尾部之外** 和 **文件正中**，按改造前的实现是必然找不回来的。

const (
	// 终端输出里的关键事实（会被 toolOutputLimit=2000 截掉）
	termSecretPort = "目标地址 127.0.0.1:6379，端口 6379"
	// termSecretMarker 下游模型断言用的短标记：召回片段经过行对齐与窗口裁剪，
	// 完整长句可能因窗口边界而不完整，但地址+端口这个「硬事实」必须整块保留。
	termSecretMarker = "127.0.0.1:6379"
	// 文件正文里的关键事实（放在 ~4000 字符处）
	fileSecretLine = "KEYFACT-8848: 压缩预算按模型窗口推导的唯一下游入口"
)

// secretRegistry 返回确定性大块输出的工具注册表（模拟真实工具：一条几万字符的日志 / 源码）。
type secretRegistry struct {
	outputs map[string]string
}

func (r *secretRegistry) Register(tsvc.Tool)                          {}
func (r *secretRegistry) ReplaceGroup(string, []tsvc.Tool) int        { return 0 }
func (r *secretRegistry) Specs(bool) jsonx.Array                      { return jsonx.NewArray() }
func (r *secretRegistry) SpecsWithPolicy(tsvc.ToolPolicy) jsonx.Array { return jsonx.NewArray() }
func (r *secretRegistry) List() []tsvc.Tool                           { return nil }
func (r *secretRegistry) Get(name string) tsvc.Tool                   { return nil }
func (r *secretRegistry) Invoke(name string, args jsonx.Object, ctx *tsvc.ToolContext) tsvc.ToolResult {
	if out, ok := r.outputs[name]; ok {
		return tsvc.NewToolResult(name, true, out, 0)
	}
	return tsvc.NewToolResult(name, true, "ok", 0)
}

// buildLogOutput 构造一段「很像真实终端输出」的中文长日志，关键事实埋在中后段。
//
// ⚠️ 所有长度按 **rune** 计，不是 byte：clip() 按 rune 截断，若这里按 byte 构造，
// 中文行的 rune 数会远少于预期，关键事实会被算进前 N 个字符而没被真正截掉，
// 整个用例就失去意义（首次运行就是栽在这里）。
func buildLogOutput(totalRunes int, secret string) string {
	var b strings.Builder
	b.WriteString("> frontend@1.0.0 test\n> vitest run\n\n")
	b.WriteString("[info] 准备测试环境…\n[info] 加载配置文件完成\n")
	i := 0
	for runeLen(b.String()) < totalRunes/2 {
		i++
		b.WriteString("[runner] 执行测试用例 case-")
		b.WriteString(itoaPad(i))
		b.WriteString(" … 通过\n")
	}
	b.WriteString("\n[error] 测试报错汇总：连接 Redis 失败\n")
	b.WriteString("[error] ")
	b.WriteString(secret)
	b.WriteString("\nFATAL ECONNREFUSED 连接被对端拒绝\n")
	i = 0
	for runeLen(b.String()) < totalRunes {
		i++
		b.WriteString("[stack]   at RedisClient.connect (node_modules/redis/index.js:")
		b.WriteString(itoaPad(i))
		b.WriteString(")\n")
	}
	return b.String()
}

// buildFileOutput 构造一段很长的源码文本，关键行埋在中段（同样按 rune 计）。
func buildFileOutput(totalRunes int, secret string) string {
	var b strings.Builder
	b.WriteString("package impl\n\n// 本文件由多轮失忆回归用例生成\n")
	i := 0
	for runeLen(b.String()) < totalRunes/2 {
		i++
		b.WriteString("func辅助函数")
		b.WriteString(itoaPad(i))
		b.WriteString("() {}\n")
	}
	b.WriteString("\n// ")
	b.WriteString(secret)
	b.WriteString("\nfunc entry() {}\n")
	i = 0
	for runeLen(b.String()) < totalRunes {
		i++
		b.WriteString("// trailing comment line ")
		b.WriteString(itoaPad(i))
		b.WriteString("\n")
	}
	return b.String()
}

// runeLen rune 数（中文主力场景下的「字符数」正解）。
func runeLen(s string) int { return len([]rune(s)) }

func itoaPad(n int) string {
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	for len(s) < 4 {
		s = "0" + s
	}
	return s
}

// amnesiaFixture 一个装好的测试环境。
type amnesiaFixture struct {
	t   *testing.T
	f   *dao.Factory
	mem msvc.MemoryStore
	a   *DefaultAgent
	sid string
	uid string // 用户独一无二的 id（避免并发测试串会话）
}

func newAmnesiaFixture(t *testing.T, tag string) *amnesiaFixture {
	t.Helper()
	dir := t.TempDir()
	f, err := dao.NewFactory(dir + "/worker.db")
	if err != nil {
		t.Fatalf("NewFactory 失败: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })

	w, err := f.Workers.Create(&daosvc.Worker{
		Name: "amnesia-" + tag, SystemPrompt: "你是一个本地助手", WorkingDir: dir,
	})
	if err != nil {
		t.Fatalf("create worker 失败: %v", err)
	}
	sid := "session-" + tag
	if _, err = f.Sessions.Ensure(sid, w.ID, "多轮失忆回归", "agent"); err != nil {
		t.Fatalf("ensure session 失败: %v", err)
	}

	memSvc := memory.NewMemoryStore(f.Conversations, f.Sessions)
	cfg := config.Create(dir)
	// 显式确认默认开关处于开启态（历史上多次出现「机制写好了但开关默认关」导致静默失效）
	if !cfg.ContextArchiveEnabled() {
		t.Fatalf("默认配置里 ai.context.archiveEnabled 应为 true")
	}
	if !cfg.ContextRecallEnabled() {
		t.Fatalf("默认配置里 ai.context.recallEnabled 应为 true")
	}
	a := NewDefaultAgent(cfg, f.Conversations, memSvc, &secretRegistry{outputs: map[string]string{}})
	a.dbg = common.NewDebugLog(false, dir)

	return &amnesiaFixture{t: t, f: f, mem: memSvc, a: a, sid: sid, uid: tag}
}

// runTool 跑一次真实 execTool（含真实截断），并把结果按真实路径落库到 messages。
// 这是整个测试的「水源」：只有走了真实 execTool，才能证明副仓是在截断 **之前**写的。
func (fx *amnesiaFixture) runTool(name, args string, fullOutput string, toolOutputLimit int) {
	fx.t.Helper()
	reg := fx.a.tools.(*secretRegistry)
	reg.outputs[name] = fullOutput
	result := &agentsvc.ChatResult{SessionID: fx.sid}
	ctx := tsvc.New(fx.t.TempDir(), "w1", fx.sid, fx.f.Conversations, nil, func() bool { return false })
	msgs := []model.ChatMessage{}
	tc := model.ToolCall{ID: "call-" + name, Name: name, Arguments: args}
	fx.a.execTool(result, agentsvc.NOOP, ctx, &msgs, tc, toolOutputLimit, 200, 60)
}

// ------------------------------------------------------------ 断言 1：C1 无损副仓（真实 execTool 路径）

func TestArchiveWrittenBeforeClip(t *testing.T) {
	fx := newAmnesiaFixture(t, "c1")
	full := buildLogOutput(6000, termSecretPort)
	fx.runTool("run_terminal_cmd", `{"command":"npm test"}`, full, 2000)

	rows, err := fx.f.Conversations.ListArchive(fx.sid, 0)
	if err != nil {
		t.Fatalf("读取副仓失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("期望副仓 1 条，实际 %d 条", len(rows))
	}
	if rows[0].Content != full {
		t.Fatalf("副仓内容不是原文（长度=%d，原文长度=%d）——很可能是写在了 clip 之后",
			len(rows[0].Content), len(full))
	}
	if !strings.Contains(rows[0].Content, termSecretPort) {
		t.Fatalf("副仓原文不含关键事实 %q", termSecretPort)
	}
	if rows[0].ToolName != "run_terminal_cmd" {
		t.Fatalf("副仓工具名错误: %q", rows[0].ToolName)
	}
	if !rows[0].IsError {
		t.Fatalf("输出含「报错/FATAL」，IsError 应为 true")
	}
	if rows[0].Size != len([]rune(full)) {
		t.Fatalf("size 字段应为原文字符数 %d，实际 %d", len([]rune(full)), rows[0].Size)
	}

	// 反向确认：落进 messages 的那份**确实是截断版**，且已丢掉关键事实。
	// 这条断言是「为什么要建副仓」的实证——如果没有它，第 N 轮之后这个端口号就永远没了。
	ctxMsgs := fx.mem.LoadContext(fx.sid)
	found := false
	var clipped string
	for _, m := range ctxMsgs {
		if m.Role == model.RoleTool {
			clipped = m.Content
			found = true
		}
	}
	if !found {
		t.Fatalf("messages 里应有工具结果消息")
	}
	if len([]rune(clipped)) > 2200 {
		t.Fatalf("messages 里的应为截断版（≤2000+省略标记），实际 %d 字符", len([]rune(clipped)))
	}
	if strings.Contains(clipped, termSecretPort) {
		t.Fatalf("截断版不该仍含关键事实——否则本用例失去意义（请把事实埋得更深）")
	}
}

// ------------------------------------------------------------ 主场景：12 轮会话

// TestMultiTurnNoAmnesia 多轮不失忆主回归。
//
// 12 轮：首轮提出需求与约束 → 第 2/3 轮产出含关键事实的大块工具输出 →
// 中间 6 轮噪声 → 第 11/12 轮回头追问那两个事实。
// newTwelveTurnScenario 搭好 12 轮场景并返回「第 11 轮开始时的上下文」。
//
// 这里产出的是**已经压缩过**的上下文（compacted），正是最容易失忆的形态。
func newTwelveTurnScenario(t *testing.T, tag string) (fx *amnesiaFixture, compacted []model.ChatMessage, req *agentsvc.AgentRequest) {
	t.Helper()
	fx = newAmnesiaFixture(t, tag)
	const toolLimit = 2000

	// —— 第 1 轮：原始需求 + 两条硬约束（必须在任意后续轮都还在）——
	fx.mem.AppendUser(fx.sid, "帮我做一个 XX 工具。注意：不要修改 package.json，必须用 pnpm 装依赖。", nil, nil)
	fx.mem.AppendAssistant(fx.sid, &model.ChatResponse{Content: "好的，我先看一下项目结构。"})

	// —— 第 2 轮：终端命令，关键事实在中后段（会被 clip 掉）——
	fx.mem.AppendUser(fx.sid, "跑一下测试看看", nil, nil)
	fx.mem.AppendAssistant(fx.sid, &model.ChatResponse{Content: "执行中"})
	fx.runTool("run_terminal_cmd", `{"command":"npm test"}`, buildLogOutput(6000, termSecretPort), toolLimit)
	fx.mem.AppendAssistant(fx.sid, &model.ChatResponse{Content: "测试失败，Redis 连不上。"})

	// —— 第 3 轮：读文件，关键行在中段——
	fx.mem.AppendUser(fx.sid, "看看 default_agent.go 的实现", nil, nil)
	fx.mem.AppendAssistant(fx.sid, &model.ChatResponse{Content: "我读一下"})
	fx.runTool("read_file", `{"path":"src/internal/agent/impl/default_agent.go"}`,
		buildFileOutput(6000, fileSecretLine), toolLimit)
	fx.mem.AppendAssistant(fx.sid, &model.ChatResponse{Content: "看完了。"})

	// —— 第 4~10 轮：噪声（制造足够体量，让 BuildContext 必须压缩）——
	for i := 4; i <= 10; i++ {
		fx.mem.AppendUser(fx.sid, "继续第 "+itoaPad(i)+" 步，把这一轮的改动补上。", nil, nil)
		fx.mem.AppendAssistant(fx.sid, &model.ChatResponse{Content: "已完成第 " + itoaPad(i) + " 步。"})
		fx.runTool("run_terminal_cmd", `{"command":"echo step `+itoaPad(i)+`"}`,
			"[info] 步骤 "+itoaPad(i)+" 执行完成，输出若干行日志……\n"+buildLogOutput(1500, ""), toolLimit)
	}

	// —— 组装第 11 轮：先跑一次真实 BuildContext（压缩必须发生）——
	cfg := fx.a.config
	history := fx.mem.LoadContext(fx.sid)
	historyLenBefore := len(history)
	compacted, rpt, err := fx.a.compactSvc.BuildContext(buildmessage.Request{
		History:               history,
		CharBudget:            cfg.ContextCharBudget(),
		TokenBudget:           3000, // 远小于实际体量 → 必然触发结构压缩
		HeadProtect:           cfg.ContextHeadProtect(),
		TailRatio:             cfg.ContextTailRatio(),
		ToolResultMax:         cfg.ContextToolResultMaxChars(),
		CompactMode:           buildmessage.CompactModeFullReplace,
		SummarizerInputBudget: 1500,
	})
	if err != nil {
		t.Fatalf("BuildContext 失败: %v", err)
	}
	if !rpt.Truncated {
		t.Fatalf("第 11 轮的上下文未被压缩（historyLen=%d）——本用例需要压缩发生才有说服力", historyLenBefore)
	}
	t.Logf("压缩前 %d 条 → 压缩后 %d 条（Compacted=%d, Dropped=%d）", historyLenBefore, len(compacted), rpt.Compacted, rpt.Dropped)

	req = &agentsvc.AgentRequest{
		Worker:  &daosvc.Worker{Config: "{}"},
		Session: &daosvc.WorkerSession{ID: fx.sid},
		Model:   config.DefaultModelConfig(),
		Mode:    "assistant",
	}
	return fx, compacted, req
}

// TestMultiTurnNoAmnesia 多轮不失忆主回归：
// 首轮提出需求与约束 → 第 2/3 轮产出含关键事实的大块工具输出（会被 clip 砍掉）→
// 中间 6 轮噪声 → 第 11/12 轮回头追问那两个事实。
func TestMultiTurnNoAmnesia(t *testing.T) {
	fx, compacted, req := newTwelveTurnScenario(t, "main")

	// ---------- 第 11 轮：软召回（提问里没有实体，只有语义描述）----------
	msgs11 := append(append([]model.ChatMessage{}, compacted...),
		model.UserMessage("刚才那个终端报错的端口是多少？把 Redis 的地址也一起给我。"))
	cr11, err := fx.a.buildChatRequest(req, "", msgs11, nil)
	if err != nil {
		t.Fatalf("buildChatRequest 失败: %v", err)
	}
	blob11 := joinedMessages(cr11.Messages)

	if !strings.Contains(blob11, "[召回记忆") {
		t.Fatalf("第 11 轮没有注入召回块——软召回未按用户意图取回历史原文")
	}
	if !strings.Contains(blob11, "6379") {
		t.Fatalf("第 11 轮：被 clip 掉的关键事实（端口 6379 / 127.0.0.1:6379）没有被召回\n"+
			"这是本次改造要根治的失忆本体。召回块=\n%s", recallBlockOf(cr11))
	}
	if !strings.Contains(blob11, "run_terminal_cmd") {
		t.Fatalf("召回块应标注来源工具名，实际=\n%s", recallBlockOf(cr11))
	}
	// ---------- C4：长期记忆锚点必须在（含否定词，不能只有名词）----------
	if !strings.Contains(blob11, "[长期记忆") {
		t.Fatalf("第 11 轮没有注入长期记忆锚点块")
	}
	anchor := anchorBlockOf(cr11)
	if !strings.Contains(anchor, "不要修改 package.json") {
		t.Fatalf("锚点块应含用户约束原句「不要修改 package.json」（含否定词），实际=\n%s", anchor)
	}
	if !strings.Contains(anchor, "必须用 pnpm") {
		t.Fatalf("锚点块应含用户约束原句「必须用 pnpm」，实际=\n%s", anchor)
	}
	if !strings.Contains(anchor, "做一个 XX 工具") {
		t.Fatalf("锚点块应含原始需求原文，实际=\n%s", anchor)
	}

	// ---------- 第 12 轮：硬召回（提问里含实体 default_agent.go）----------
	msgs12 := append(append([]model.ChatMessage{}, compacted...),
		model.UserMessage("src/internal/agent/impl/default_agent.go 里 KEYFACT-8848 那行具体说什么？"))
	cr12, err := fx.a.buildChatRequest(req, "", msgs12, nil)
	if err != nil {
		t.Fatalf("buildChatRequest 失败: %v", err)
	}
	blob12 := joinedMessages(cr12.Messages)
	if !strings.Contains(blob12, "KEYFACT-8848") {
		t.Fatalf("第 12 轮：实体级硬召回未命中，文件正文关键行没找回来\n召回块=\n%s", recallBlockOf(cr12))
	}
	if !strings.Contains(blob12, fileSecretLine) {
		t.Fatalf("第 12 轮：召回的不是关键行原文，实际=\n%s", recallBlockOf(cr12))
	}
	// 硬召回必须在 Top1（不参与打分竞争）
	rk := recallBlockOf(cr12)
	if idxHead := strings.Index(rk, "## 1."); idxHead < 0 ||
		strings.Index(rk, "default_agent.go") > strings.Index(rk, "KEYFACT-8848")+len(fileSecretLine) {
		t.Fatalf("实体命中的文档应排在召回块首位，实际=\n%s", rk)
	}

	// ---------- 不膨胀：同一轮重复组装，结果必须逐字一致 ----------
	cr12b, _ := fx.a.buildChatRequest(req, "", msgs12, nil)
	if len(cr12b.Messages) != len(cr12.Messages) {
		t.Fatalf("重复组装请求结果不一致（%d vs %d）——记忆块被写回 messages 会逐轮膨胀",
			len(cr12.Messages), len(cr12b.Messages))
	}
	for i := range cr12.Messages {
		if cr12.Messages[i].Content != cr12b.Messages[i].Content {
			t.Fatalf("第 %d 条消息内容不一致——召回结果不稳定", i)
		}
	}
	// 记忆块不得出现在 messages 里（只活在请求里）
	for _, m := range msgs12 {
		if strings.HasPrefix(m.Content, "[召回记忆") || strings.HasPrefix(m.Content, "[长期记忆") {
			t.Fatalf("记忆块不应写回 messages")
		}
	}

	// ---------- 预算：召回块不得超过配置上限 ----------
	want := fx.a.config.ContextRecallMaxTokens()
	if got := buildmessage.EstimateTokens(recallBlockOf(cr12)); got > want {
		t.Fatalf("召回块 token=%d 超出预算 %d", got, want)
	}
}

// naiveReaderModel 一个「只会读上下文、绝不臆造」的下游模型桩。
//
// 为什么需要它：前面的断言只证明「请求里含有那段事实」，但用户真正关心的是
// 「提交到下游 LLM 之后模型能不能答上来」。本桩把这条链补完——
// 它只在收到的 messages 里找事实，找不到就说「不知道」。
// 于是「模型答不答得出」==「我们到底送没送去」，断言因此具备端到端意义。
//
// 注意它比真实模型更苛刻：真实模型还能靠 prior 猜，本桩不行。
// 所以「本桩答得出」是「真实模型答得出」的充分条件。
func naiveReaderModel(ms []model.ChatMessage, facts []string) string {
	ctx := joinedMessages(ms)
	var got []string
	for _, f := range facts {
		if strings.Contains(ctx, f) {
			got = append(got, f)
		}
	}
	if len(got) == 0 {
		return "抱歉，我在当前上下文中没有找到相关信息。"
	}
	return "根据上下文：" + strings.Join(got, "；")
}

// TestDownstreamModelDoesNotForget 端到端：把组装好的请求交给下游模型桩，
// 它必须能在第 11 / 12 轮答出第 2 / 3 轮的事实；同时给出**对照**——
// 关掉召回后同一模型必然答不出，证明差别确实来自本次改造而非测试构造。
func TestDownstreamModelDoesNotForget(t *testing.T) {
	fx, compacted, req := newTwelveTurnScenario(t, "e2e")

	turn11 := append(append([]model.ChatMessage{}, compacted...),
		model.UserMessage("刚才那个终端报错的端口是多少？把 Redis 的地址也一起给我。"))
	turn12 := append(append([]model.ChatMessage{}, compacted...),
		model.UserMessage("src/internal/agent/impl/default_agent.go 里 KEYFACT-8848 那行具体说什么？"))

	// —— 实验组：召回开启 ——
	cr11, err := fx.a.buildChatRequest(req, "", turn11, nil)
	if err != nil {
		t.Fatalf("buildChatRequest 失败: %v", err)
	}
	ans11 := naiveReaderModel(cr11.Messages, []string{termSecretMarker})
	if !strings.Contains(ans11, termSecretMarker) {
		t.Fatalf("第 11 轮：下游模型看完了我们提交的全部上下文仍答不出 Redis 地址与端口——失忆未根治\n"+
			"回答=%q\n召回块=\n%s", ans11, recallBlockOf(cr11))
	}

	cr12, err := fx.a.buildChatRequest(req, "", turn12, nil)
	if err != nil {
		t.Fatalf("buildChatRequest 失败: %v", err)
	}
	ans12 := naiveReaderModel(cr12.Messages, []string{fileSecretLine})
	if !strings.Contains(ans12, fileSecretLine) {
		t.Fatalf("第 12 轮：下游模型答不出文件里的关键行——硬召回未生效\n回答=%q", ans12)
	}

	// —— 对照组：关掉召回与锚点，同一模型必须答不出 ——
	// 这条断言的价值在于排除「测试构造本身太松」：如果关掉开关模型照样答得出，
	// 说明这两个事实本来就在上下文里，前面所有断言都是假阳性。
	off := &offConfig{fx.a.config}
	aOff := NewDefaultAgent(off, fx.f.Conversations, fx.mem, &secretRegistry{outputs: map[string]string{}})
	aOff.dbg = common.NewDebugLog(false, t.TempDir())
	cr11off, err := aOff.buildChatRequest(req, "", turn11, nil)
	if err != nil {
		t.Fatalf("对照组 buildChatRequest 失败: %v", err)
	}
	if offAns := naiveReaderModel(cr11off.Messages, []string{termSecretMarker}); strings.Contains(offAns, termSecretMarker) {
		t.Fatalf("对照组也答出了端口——说明该事实本就在上下文里，本用例的断言是假阳性")
	}

	// 锚点失效的后果：约束丢失（这是「模型后来改了 package.json」的直接成因）
	if !strings.Contains(naiveReaderModel(cr11.Messages, []string{"不要修改 package.json"}), "不要修改 package.json") {
		t.Fatalf("长期记忆锚点未生效：约束「不要修改 package.json」没进上下文")
	}
}

// ------------------------------------------------------------ 边界与 fail-safe

// TestMemoryBlocksRespectFlagsAndBudget 开关关闭 / 异常情况不应改变请求结构。
func TestMemoryBlocksRespectFlagsAndBudget(t *testing.T) {
	fx := newAmnesiaFixture(t, "off")
	fx.mem.AppendUser(fx.sid, "第一轮需求", nil, nil)
	fx.runTool("run_terminal_cmd", `{"command":"x"}`, buildLogOutput(4000, termSecretPort), 2000)

	req := &agentsvc.AgentRequest{
		Worker:  &daosvc.Worker{Config: "{}"},
		Session: &daosvc.WorkerSession{ID: fx.sid},
		Model:   config.DefaultModelConfig(),
	}
	msgs := []model.ChatMessage{
		model.UserMessage("第一轮需求"),
		model.UserMessage("刚才那个端口是多少？"),
	}

	base, err := fx.a.buildChatRequest(req, "", msgs, nil)
	if err != nil {
		t.Fatalf("buildChatRequest 失败: %v", err)
	}
	withMemory := len(base.Messages)

	// 关掉两个开关：注入内容应当消失，且不得报错。
	off := &offConfig{fx.a.config}
	a2 := NewDefaultAgent(off, fx.f.Conversations, fx.mem, &secretRegistry{outputs: map[string]string{}})
	a2.dbg = common.NewDebugLog(false, t.TempDir())
	offed, err := a2.buildChatRequest(req, "", msgs, nil)
	if err != nil {
		t.Fatalf("关闭开关后 buildChatRequest 报错: %v", err)
	}
	if len(offed.Messages) >= withMemory {
		t.Fatalf("关闭开关后消息数应减少（%d → %d）", withMemory, len(offed.Messages))
	}

	// DAO 为 nil 时不该 panic（测试桩 / 只读场景）
	a3 := NewDefaultAgent(fx.a.config, nil, fx.mem, &secretRegistry{outputs: map[string]string{}})
	a3.dbg = common.NewDebugLog(false, t.TempDir())
	if _, err = a3.buildChatRequest(req, "", msgs, nil); err != nil {
		t.Fatalf("conversationDao=nil 时应安全降级，实际报错: %v", err)
	}
}

// offConfig 把防失忆相关的开关关掉，其余回落原配置（对照组用）。
type offConfig struct{ config.ConfigService }

func (o *offConfig) ContextArchiveEnabled() bool { return false }
func (o *offConfig) ContextRecallEnabled() bool  { return false }
func (o *offConfig) ContextAnchorEnabled() bool  { return false }

// ------------------------------------------------------------ 工具函数

func joinedMessages(ms []model.ChatMessage) string {
	var b strings.Builder
	for _, m := range ms {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

func recallBlockOf(cr *model.ChatRequest) string {
	for _, m := range cr.Messages {
		if strings.HasPrefix(m.Content, "[召回记忆") {
			return m.Content
		}
	}
	return ""
}

func anchorBlockOf(cr *model.ChatRequest) string {
	for _, m := range cr.Messages {
		if strings.HasPrefix(m.Content, "[长期记忆") {
			return m.Content
		}
	}
	return ""
}
