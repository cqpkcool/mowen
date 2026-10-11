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
)

// 本文件是「用户记忆（workers.user_memory）到底有没有读者」的**契约测试**。
//
// 它存在的理由：UI 上有一栏叫「用户记忆」，库里有一列叫 user_memory，CRUD 与模板拷贝都写得通，
// 但只要**没有任何一处把它送进模型请求**，这一栏对用户的承诺就是零——而这类「有界面、有存储、
// 没有读者」的缺陷，任何只看写入路径的测试都抓不到。
//
// 所以本文件的断言对象只有一个：**最终提交给模型的那份 messages**。
// 不看 DAO、不看 handler 返回值、不看前端。
//
// 场景用最朴素的一种：worker 配了一句「一律用 pnpm，禁止 npm」，
// 用户这一轮问的是一句毫不相干的话。若请求里找不到那句话，就是失约。

const (
	umFact   = "本项目一律使用 pnpm 安装依赖，禁止使用 npm。"
	umMarker = "[用户记忆"
)

// umAgent 组一个走真实链路的最小 agent：真实 SQLite → 真实 MemoryStore → 真实 buildChatRequest。
func umAgent(t *testing.T, tag string, workerUserMemory string) (*DefaultAgent, *agentsvc.AgentRequest, string) {
	t.Helper()
	dir := t.TempDir()
	f, err := dao.NewFactory(dir + "/worker.db")
	if err != nil {
		t.Fatalf("NewFactory 失败: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })

	w, err := f.Workers.Create(&daosvc.Worker{
		Name: "um-" + tag, SystemPrompt: "你是一个本地助手", WorkingDir: dir,
		UserMemory: workerUserMemory,
	})
	if err != nil {
		t.Fatalf("create worker 失败: %v", err)
	}
	sid := "session-" + tag
	if _, err = f.Sessions.Ensure(sid, w.ID, "用户记忆契约", "agent"); err != nil {
		t.Fatalf("ensure session 失败: %v", err)
	}
	cfg := config.Create(dir)
	a := NewDefaultAgent(cfg, f.Conversations, memory.NewMemoryStore(f.Conversations, f.Sessions),
		&secretRegistry{outputs: map[string]string{}})
	a.dbg = common.NewDebugLog(false, dir)
	req := &agentsvc.AgentRequest{
		Worker:  w,
		Session: &daosvc.WorkerSession{ID: sid},
		Model:   config.DefaultModelConfig(),
		Mode:    "assistant",
	}
	return a, req, sid
}

// umRequestBlob 组装一轮请求并返回提交给模型的全部消息文本。
func umRequestBlob(t *testing.T, a *DefaultAgent, req *agentsvc.AgentRequest, userText string) *model.ChatRequest {
	t.Helper()
	msgs := []model.ChatMessage{model.UserMessage(userText)}
	cr, err := a.buildChatRequest(req, "", msgs, nil)
	if err != nil {
		t.Fatalf("buildChatRequest 失败: %v", err)
	}
	return cr
}

func umBlockOf(cr *model.ChatRequest) string {
	for _, m := range cr.Messages {
		if strings.HasPrefix(m.Content, umMarker) {
			return m.Content
		}
	}
	return ""
}

// TestUserMemoryReachesModel 核心契约：worker 的用户记忆必须出现在发给模型的请求里。
func TestUserMemoryReachesModel(t *testing.T) {
	a, req, _ := umAgent(t, "reach", umFact)
	cr := umRequestBlob(t, a, req, "帮我看看这个函数怎么写的。")
	if !strings.Contains(joinedMessages(cr.Messages), umFact) {
		t.Fatalf("worker 的 user_memory 没有进入模型请求——这一栏对用户承诺的是「记忆」，实际没有任何读者。\n"+
			"请求全文=\n%s", joinedMessages(cr.Messages))
	}
	// 必须是 system 级常驻块，而不是被拼进用户消息（拼进用户消息会被落库、被压缩二次摘要）。
	blk := umBlockOf(cr)
	if blk == "" {
		t.Fatalf("user_memory 应以 %s 开头的独立 system 块注入，实际请求里没有该块", umMarker)
	}
	if !strings.Contains(blk, umFact) {
		t.Fatalf("用户记忆块内容不含原句：%s", blk)
	}
}

// TestUserMemoryPosition 注入顺序：越稳定越靠前 —— 用户记忆 → 长期记忆 → 召回记忆。
// 前缀缓存命中的前提是「每次调用都变化的那块排在最后」。
func TestUserMemoryPosition(t *testing.T) {
	fx := newAmnesiaFixture(t, "umpost")
	fx.mem.AppendUser(fx.sid, "帮我做一个工具，不要修改 package.json。", nil, nil)
	fx.runTool("run_terminal_cmd", `{"command":"npm test"}`, buildLogOutput(4000, termSecretPort), 2000)
	w, err := fx.f.Workers.Create(&daosvc.Worker{
		Name: "um-pos", UserMemory: umFact, WorkingDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("create worker 失败: %v", err)
	}
	req := &agentsvc.AgentRequest{
		Worker:  w,
		Session: &daosvc.WorkerSession{ID: fx.sid},
		Model:   config.DefaultModelConfig(),
	}
	msgs := []model.ChatMessage{
		model.UserMessage("帮我做一个工具，不要修改 package.json。"),
		model.UserMessage("刚才那个终端报错的端口是多少？"),
	}
	cr, err := fx.a.buildChatRequest(req, "", msgs, nil)
	if err != nil {
		t.Fatalf("buildChatRequest 失败: %v", err)
	}
	var atUser, atAnchor, atRecall = -1, -1, -1
	for i, m := range cr.Messages {
		switch {
		case strings.HasPrefix(m.Content, umMarker):
			atUser = i
		case strings.HasPrefix(m.Content, "[长期记忆"):
			atAnchor = i
		case strings.HasPrefix(m.Content, "[召回记忆"):
			atRecall = i
		}
	}
	if atUser < 0 || atAnchor < 0 || atRecall < 0 {
		t.Fatalf("三块应同时在场（用户记忆=%d 长期=%d 召回=%d）", atUser, atAnchor, atRecall)
	}
	if !(atUser < atAnchor && atAnchor < atRecall) {
		t.Fatalf("顺序应为 用户记忆(%d) < 长期记忆(%d) < 召回记忆(%d)", atUser, atAnchor, atRecall)
	}
}

// TestUserMemoryInheritsGlobalDefault 继承语义：worker 留空 → 用全局默认；全局也空 → 不注入该块。
// 这与前端「与全局默认一致则留空」的输入框约定是同一件事的两端，两端必须给同一个答案。
func TestUserMemoryInheritsGlobalDefault(t *testing.T) {
	a, req, _ := umAgent(t, "inherit", "")
	// 全局默认为空：不该出现该块（也不该出现一个空的 [用户记忆] 占位块）。
	if blk := umBlockOf(umRequestBlob(t, a, req, "随便聊聊")); blk != "" {
		t.Fatalf("worker 与全局默认都为空时不该注入用户记忆块，实际=%q", blk)
	}

	// 配上全局默认后，同一个留空的 worker 必须继承到它。
	a.config.UpdateConfig(jsonx.NewObject().Put("workerDefaults",
		jsonx.NewObject().Put("userMemory", "全局默认记忆：回答一律用中文。")))
	blob := joinedMessages(umRequestBlob(t, a, req, "随便聊聊").Messages)
	if !strings.Contains(blob, "全局默认记忆：回答一律用中文。") {
		t.Fatalf("worker 的 user_memory 留空时应继承全局默认（ai.worker.defaults.userMemory），实际请求里没有")
	}

	// worker 非空则优先于全局默认。
	a2, req2, _ := umAgent(t, "override", "本员工专属：一律用 pnpm。")
	a2.config.UpdateConfig(jsonx.NewObject().Put("workerDefaults",
		jsonx.NewObject().Put("userMemory", "全局默认记忆：回答一律用中文。")))
	blob2 := joinedMessages(umRequestBlob(t, a2, req2, "随便聊聊").Messages)
	if !strings.Contains(blob2, "本员工专属：一律用 pnpm。") {
		t.Fatalf("worker 非空值应生效，实际请求里没有它")
	}
	if strings.Contains(blob2, "全局默认记忆") {
		t.Fatalf("worker 已给出自己的用户记忆，不该再把全局默认叠上去（两处来源会让模型不知听谁的）")
	}
}

// TestUserMemoryOverBudgetIsTruncated 超预算必须截断并留可见标记，且不得静默丢一半。
func TestUserMemoryOverBudgetIsTruncated(t *testing.T) {
	long := "约束一：使用 pnpm。\n"
	for i := 0; i < 400; i++ {
		long += "第" + itoaPad(i) + "条约束：不得在生成物里引入新的运行时依赖，改动必须同时更新锁文件。\n"
	}
	a, req, _ := umAgent(t, "budget", long)
	cr := umRequestBlob(t, a, req, "继续。")
	blk := umBlockOf(cr)
	if blk == "" {
		t.Fatalf("超长用户记忆也应注入（截断后注入），实际整块消失")
	}
	if len([]rune(blk)) >= len([]rune(long)) {
		t.Fatalf("用户记忆块未做预算截断：块 %d rune ≥ 原文 %d rune", len([]rune(blk)), len([]rune(long)))
	}
	if !strings.Contains(blk, "省略") {
		t.Fatalf("截断必须留下可见标记，否则用户以为自己写的都在生效：\n%s", blk)
	}
	if !strings.Contains(blk, "约束一：使用 pnpm") {
		t.Fatalf("截断应保留开头（越靠前越稳定的约定优先保留）")
	}
	if got := buildmessage.EstimateTokens(blk); got > userMemoryMaxTokens {
		t.Fatalf("用户记忆块 token=%d 超出预算 %d", got, userMemoryMaxTokens)
	}
}

// TestUserMemoryToggleOff 开关关掉后该块必须消失，且其余两块不受牵连。
//
// 「加了旋钮就要真生效」：一个默认打开、关掉却没任何变化的开关，比没有开关更糟——
// 它会让人以为自己能控制这一栏。
func TestUserMemoryToggleOff(t *testing.T) {
	a, req, _ := umAgent(t, "toggle", umFact)
	on := umBlockOf(umRequestBlob(t, a, req, "继续。"))
	if on == "" {
		t.Fatalf("前置条件不成立：默认开关下用户记忆块就该在场")
	}

	off := &umOffConfig{a.config}
	a2 := NewDefaultAgent(off, a.conversationDao, a.memory, &secretRegistry{outputs: map[string]string{}})
	a2.dbg = common.NewDebugLog(false, t.TempDir())
	cr := umRequestBlob(t, a2, req, "继续。")
	if blk := umBlockOf(cr); blk != "" {
		t.Fatalf("关掉 ai.context.userMemoryEnabled 后用户记忆块仍在请求里：%q", blk)
	}
	if anchorBlockOf(cr) == "" {
		t.Fatalf("只关用户记忆，[长期记忆] 锚点块不该跟着消失——两个开关管的是两件事")
	}
}

// umOffConfig 只关掉用户记忆注入，其余全部回落基底（开关对照组）。
type umOffConfig struct {
	config.ConfigService
}

func (o *umOffConfig) ContextUserMemoryEnabled() bool { return false }

// TestUserMemoryNotWrittenBackToMessages 不变量：用户记忆块只活在请求里。
// 写回 messages 会随历史落进 chat_events，并在下一次压缩里被二次摘要。
func TestUserMemoryNotWrittenBackToMessages(t *testing.T) {
	a, req, sid := umAgent(t, "wbr", umFact)
	msgs := []model.ChatMessage{model.UserMessage("第一轮"), model.UserMessage("第二轮追问")}
	if _, err := a.buildChatRequest(req, "", msgs, nil); err != nil {
		t.Fatalf("buildChatRequest 失败: %v", err)
	}
	for _, m := range msgs {
		if strings.Contains(m.Content, umMarker) || strings.Contains(m.Content, umFact) {
			t.Fatalf("用户记忆块被写回了入参 messages：%q", m.Content)
		}
	}
	// 同一请求组装两次必须逐字一致（不随轮次膨胀）。
	cr1, _ := a.buildChatRequest(req, "", msgs, nil)
	cr2, _ := a.buildChatRequest(req, "", msgs, nil)
	if len(cr1.Messages) != len(cr2.Messages) {
		t.Fatalf("两次组装消息数不一致（%d vs %d）", len(cr1.Messages), len(cr2.Messages))
	}
	if umBlockOf(cr1) != umBlockOf(cr2) {
		t.Fatalf("用户记忆块两次组装内容不一致")
	}
	// 且不得落进会话历史。
	for _, m := range a.memory.LoadContext(sid) {
		if strings.Contains(m.Content, umMarker) {
			t.Fatalf("用户记忆块不应进入 MemoryStore 历史")
		}
	}
}

// TestUserMemorySitsBeforeTheUserTurn 绝对位置：记忆块必须排在**本轮用户消息之前**，两种形状都判。
//
// 为什么单独钉这一条：上面 TestUserMemoryPosition 比的是三块之间的相对顺序，那种判据对
// 「整叠块被挪到历史之后」是瞎的。而 worker 没填 systemPrompt 时恰好就是那种形状：
// SystemPromptCache.Get("") 返回零值消息、EnsureSystemPrefix 原样返回，请求第 0 条就是用户消息；
// 注入点若写死索引 1，模型会**先读到提问、再读到「必须遵守的设定」**。
// 这不是推想出来的形状——e2e 套件 user_memory 在真进程里量到的就是 [user, 用户记忆, 长期记忆]。
func TestUserMemorySitsBeforeTheUserTurn(t *testing.T) {
	for _, c := range []struct{ tag, systemPrompt string }{
		{"with-sys", "你是一个本地助手"},
		{"no-sys", ""},
	} {
		a, req, _ := umAgent(t, "pos-"+c.tag, umFact)
		cr, err := a.buildChatRequest(req, c.systemPrompt,
			[]model.ChatMessage{model.UserMessage("这轮问的是什么并不重要")}, nil)
		if err != nil {
			t.Fatalf("%s buildChatRequest 失败: %v", c.tag, err)
		}
		memAt, userAt := -1, -1
		for i, m := range cr.Messages {
			if memAt < 0 && strings.HasPrefix(m.Content, umMarker) {
				memAt = i
			}
			if userAt < 0 && m.Role == model.RoleUser {
				userAt = i
			}
		}
		if memAt < 0 || userAt < 0 {
			t.Fatalf("%s：块(%d)或用户消息(%d)不在场，请求全文=\n%s", c.tag, memAt, userAt, joinedMessages(cr.Messages))
		}
		if memAt > userAt {
			t.Fatalf("%s：记忆块排在用户消息之后（块=%d 用户=%d）——常驻设定必须先进模型视野", c.tag, memAt, userAt)
		}
		// 有系统提示时块紧贴其后（下标 1，且不盖掉 conv[0]）；没有系统提示时块就是第 0 条。
		want := 1
		if c.systemPrompt == "" {
			want = 0
		}
		if memAt != want {
			t.Fatalf("%s：期望块在下标 %d，实得 %d（系统提示=%q）", c.tag, want, memAt, c.systemPrompt)
		}
		if want == 1 && (cr.Messages[0].Role != model.RoleSystem || cr.Messages[0].Content != c.systemPrompt) {
			t.Fatalf("%s：conv[0] 必须还是那份系统提示词（被记忆块顶掉＝挤掉 ensureSystemPrefix 的产物），实得 %q",
				c.tag, cr.Messages[0].Content)
		}
	}
}
