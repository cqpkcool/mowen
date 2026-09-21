package impl

import (
	"strconv"
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件是「防失忆」能力的运行期装配层：把 dao 的无损副仓、buildmessage 的召回/锚点引擎
// 与 agent 主循环接起来。算法本身（打分、分词、片段定位、锚点抽取）全在 buildmessage 包，
// 这里是「什么时候写 / 什么时候注入 / 怎么缓存」的策略层。
//
// 三件工作：
//  1. archiveToolOutput —— 工具输出在 clip 之前写副仓（C1 无损）；
//  2. buildMemoryMessages —— 每轮模型调用前组装 [长期记忆] + [召回记忆]（C4 / C2·C3）；
//  3. 会话级缓存 —— 同一轮的多次模型调用只算一次召回，且不写回 messages（防逐轮膨胀）。

// ------------------------------------------------------------ 运行期状态

// sessionRecall 单个会话的召回缓存。
type sessionRecall struct {
	maxSeq   int                        // 已加载到副仓的最大 seq（用于增量判断）
	indexed  []*buildmessage.IndexedDoc // 预分词后的历史原文（召回候选）
	docs     []buildmessage.ArchiveDoc  // 与 indexed 一一对应的原始文档
	entities []string                   // 会话级关键实体（跨存档累积，供锚点块）

	anchorKey   string // 锚点块缓存键
	anchorBlock string // 锚点块缓存
	recallKey   string // 召回块缓存键
	recallBlock string // 召回块缓存
}

// recallRuntime 会话级召回状态的容器（进程内单例，跨会话共享同一把锁）。
type recallRuntime struct {
	mu sync.Mutex
	m  map[string]*sessionRecall
}

func newRecallRuntime() *recallRuntime {
	return &recallRuntime{m: map[string]*sessionRecall{}}
}

// maxRecallSessions 缓存的会话上限。超出后整体清空（而不是挑最旧的逐个淘汰：
// 会话级状态很小，重建成本远低于维护 LRU 的复杂度；且真实并发会话数远低于该值）。
const maxRecallSessions = 64

func (r *recallRuntime) get(sessionID string) *sessionRecall {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.m[sessionID]
	if !ok {
		if len(r.m) >= maxRecallSessions {
			r.m = map[string]*sessionRecall{}
		}
		e = &sessionRecall{}
		r.m[sessionID] = e
	}
	return e
}

// rt 惰性获取 DefaultAgent 的召回运行期状态（并发安全；构造不变也是 nil 安全）。
func (a *DefaultAgent) rt() *recallRuntime {
	a.rrOnce.Do(func() {
		if a.rr == nil {
			a.rr = newRecallRuntime()
		}
	})
	return a.rr
}

// ------------------------------------------------------------ C1：工具原文写入无损副仓

// archiveToolOutput 把工具输出的**完整原文**写入 context_archives。
//
// ⚠️ 调用时机是整套防失忆机制的成败关键：必须在 clip/truncateOutput **之前**调用。
// 一旦把截断后的版本入库，副仓就退化成 messages 表的副本，后续无论召回还是锚点都拿不到被砍掉的部分。
//
// fail-open：任何异常（配置为关、DAO 为空、会话不存在）都静默跳过，
// 绝不因「存档失败」打断工具执行主流程——副仓是增强能力，不是主链路依赖。
func (a *DefaultAgent) archiveToolOutput(sessionID, toolCallID, toolName, argsJSON, fullOutput string, c cfg.ConfigService) {
	if a == nil || sessionID == "" || a.conversationDao == nil {
		return
	}
	if c == nil || !c.ContextArchiveEnabled() {
		return
	}
	if strings.TrimSpace(fullOutput) == "" {
		return
	}
	// 实体抽取范围：参数（含路径/命令）+ 输出前 4000 字符。
	// 不扫全文是刻意的——路径、错误码这类强信号几乎总在前几屏，
	// 而对 100k 字符全文跑 10 条正则属无谓开销。
	probe := argsJSON
	if len([]rune(fullOutput)) > 0 {
		r := []rune(fullOutput)
		n := len(r)
		if n > 4000 {
			n = 4000
		}
		probe += " " + string(r[:n])
	}
	row := &daosvc.ContextArchiveRow{
		SessionID:  sessionID,
		Kind:       daosvc.ArchiveKindTool,
		ToolCallID: toolCallID,
		ToolName:   toolName,
		ArgsBrief:  firstRunes(argsJSON, 200),
		Content:    fullOutput,
		Entities:   strings.Join(buildmessage.ExtractEntities(probe, 40), " "),
		IsError:    looksLikeError(fullOutput),
		Size:       len([]rune(fullOutput)),
	}
	a.conversationDao.AppendArchive(row)
}

// errorSignals 失败信号关键词（与 guard.abnormalMarkers 同源思路，但此处只需布尔判定）。
var errorSignals = []string{
	"error", "failed", "fatal", "panic", "exception", "traceback", "denied", "not found",
	"错误", "失败", "异常", "报错", "拒绝", "不存在", "找不到", "无法", "堆栈",
}

// looksLikeError 输出是否含失败信号（用于召回时的加权与 UI 标注）。
func looksLikeError(s string) bool {
	if s == "" {
		return false
	}
	n := len(s)
	if n > 8192 {
		// 失败原因常在尾部；只取头尾各一段做判定（避免扫全文）
		head := s[:4096]
		tail := s[n-4096:]
		for _, k := range errorSignals {
			if strings.Contains(strings.ToLower(head), k) || strings.Contains(strings.ToLower(tail), k) {
				return true
			}
		}
		return false
	}
	low := strings.ToLower(s)
	for _, k := range errorSignals {
		if strings.Contains(low, k) {
			return true
		}
	}
	return false
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ------------------------------------------------------------ 注入：长期记忆 + 召回记忆

// anchorMaxTokens 锚点块的 token 上限。
//
// 取固定值而非配置项，是刻意的控制：锚点块「每次模型调用都注入」的性质决定了它必须小且恒定，
// 一旦可配就容易被调大，逐步挤压真实对话历史的空间。
const anchorMaxTokens = 2000

// buildMemoryMessages 组装本轮要插入的记忆块（可能返回空）。
//
// 返回的每项都应当作为 **system 消息** 插入到「系统提示之后、历史之前」的位置：
//   - 放在系统提示之后：模型读到 system 提示后立刻读到「本会话的长期事实」，位置稳定；
//   - 不放开头：不能挤掉 ensureSystemPrefix 对 [历史摘要] 的处理（conv[0] 语义）；
//   - 不写回 messages：这是本设计的核心不变量（见 buildChatRequest 注释）。
func (a *DefaultAgent) buildMemoryMessages(sessionID string, messages []model.ChatMessage, c cfg.ConfigService) []model.ChatMessage {
	if a == nil || c == nil || sessionID == "" {
		return nil
	}
	anchorOn := c.ContextAnchorEnabled()
	recallOn := c.ContextRecallEnabled() && a.conversationDao != nil
	if !anchorOn && !recallOn {
		return nil
	}
	e := a.rt().get(sessionID)

	// 可见文本体量（先只算大小，避免每轮都拼一个几十万字符的字符串）：
	// 它参与召回缓存键；真正的可见文本只在缓存未命中时才拼装。
	visLen := visibleSize(messages)

	var out []model.ChatMessage
	if recallOn {
		if block := a.recallBlock(sessionID, messages, c, e, visLen); block != "" {
			out = append(out, model.SystemMessage(block))
		}
	}
	if anchorOn {
		if block := anchorBlock(messages, e.entities); block != "" {
			out = append(out, model.SystemMessage(block))
		}
	}
	return out
}

// recallBlock 计算（并缓存）本轮的召回块。
func (a *DefaultAgent) recallBlock(sessionID string, messages []model.ChatMessage,
	c cfg.ConfigService, e *sessionRecall, visLen int) string {
	a.loadArchive(sessionID, e)
	if len(e.indexed) == 0 {
		return ""
	}
	query := lastUserText(messages)
	if strings.TrimSpace(query) == "" {
		return ""
	}
	// 缓存键的四要素：副仓是否新增 + 提问是否变化 + 上下文体量是否显著增长。
	// 「体量分桶」而非精确值，是为了让同一轮内新增的工具结果不会每次都触发重算，
	// 但跨轮的大幅变化又能及时反映到去重判断上。
	key := strconv.Itoa(e.maxSeq) + "|" + strconv.Itoa(len(query)) + "|" +
		hash32(query) + "|" + strconv.Itoa(visLen/4096)
	if e.recallKey == key {
		return e.recallBlock
	}
	// 缓存未命中才拼装可见文本（一次几十万字符的拼接，不该每轮白做）。
	visible := visibleBlob(messages)
	opt := buildmessage.RecallOption{
		MaxItems:     c.ContextRecallMaxItems(),
		MaxTokens:    c.ContextRecallMaxTokens(),
		SnippetChars: c.ContextRecallSnippetChars(),
	}
	hits := buildmessage.Recall(e.indexed, query, visible, opt)
	block, tokens := buildmessage.BuildRecallBlock(hits)
	e.recallKey = key
	e.recallBlock = block
	if tokens > 0 {
		log.Info("[anti-amnesia] session=" + sessionID + " 召回 " + strconv.Itoa(len(hits)) +
			" 条 / " + strconv.Itoa(tokens) + " token")
	}
	return block
}

// loadArchive 增量加载副仓到会话缓存（按 maxSeq 变化触发重建）。
func (a *DefaultAgent) loadArchive(sessionID string, e *sessionRecall) {
	if a == nil || a.conversationDao == nil {
		return
	}
	cur := a.conversationDao.MaxArchiveSeq(sessionID)
	if cur == e.maxSeq && len(e.docs) > 0 {
		return
	}
	rows, err := a.conversationDao.ListArchive(sessionID, 0)
	if err != nil || len(rows) == 0 {
		e.maxSeq = cur
		return
	}
	docs := make([]buildmessage.ArchiveDoc, 0, len(rows))
	entities := map[string]bool{}
	var entList []string
	for _, r := range rows {
		var es []string
		for _, x := range strings.Fields(r.Entities) {
			if !entities[strings.ToLower(x)] {
				entities[strings.ToLower(x)] = true
				entList = append(entList, x)
			}
			es = append(es, x)
		}
		docs = append(docs, buildmessage.ArchiveDoc{
			Seq:       r.Seq,
			ToolName:  r.ToolName,
			ArgsBrief: r.ArgsBrief,
			Content:   r.Content,
			Entities:  es,
			IsError:   r.IsError,
			Size:      r.Size,
			CreatedAt: r.CreatedAt,
		})
	}
	if len(entList) > 40 {
		entList = entList[:40]
	}
	e.docs = docs
	e.indexed = buildmessage.IndexArchive(docs)
	e.entities = entList
	e.maxSeq = cur
}

// anchorBlock 组装 [长期记忆] 块（原始需求 + 用户约束原句 + 会话实体）。
//
// 全部由确定性规则抽取，不调用 LLM——这一条既是成本考虑，也是正确性考虑：
// 「不要修改 package.json」如果被 LLM 复述成「可调整 package.json 配置」，
// 语义就反了；而用户原句直接贴回去不会失真。
func anchorBlock(messages []model.ChatMessage, sessionEntities []string) string {
	var userTexts []string
	firstNeed := ""
	for _, m := range messages {
		if m.Role != model.RoleUser {
			continue
		}
		t := strings.TrimSpace(m.Content)
		if t == "" {
			continue
		}
		if firstNeed == "" {
			firstNeed = firstRunes(t, 1200)
		}
		if len(userTexts) < 40 {
			userTexts = append(userTexts, firstRunes(t, 2000))
		}
	}
	// 仅有长期记忆还不够：把用户提过的实体也并进来（例如他问过的关键文件）。
	ents := sessionEntities
	if len(ents) > 40 {
		ents = ents[:40]
	}
	in := buildmessage.AnchorInput{
		OriginalNeed: firstNeed,
		Constraints:  buildmessage.ExtractConstraints(userTexts, 8),
		Entities:     ents,
	}
	block, _ := buildmessage.AnchorBlock(in)
	if block == "" {
		return ""
	}
	// 兜底裁剪：宁可给半截（至少保住原始需求），也不要整块因预算消失。
	return buildmessage.TrimToTokens(block, anchorMaxTokens)
}

// visibleSize 当前窗口里可见内容的字符总量（不拼字符串，仅求和）。
// 用于召回缓存键的「体量分桶」：便宜到可以每次都算，又足以反映上下文的显著增长。
func visibleSize(messages []model.ChatMessage) int {
	n := 0
	for _, m := range messages {
		n += len(m.Content) + len(m.Reasoning)
		for _, tc := range m.ToolCalls {
			n += len(tc.Arguments)
		}
	}
	return n
}

// visibleBlob 拼出「当前窗口里已经可见的全部文本」，供召回去重。
// 从尾部累计、总量封顶，避免长会话下每轮拼一个几百 KB 的字符串。
func visibleBlob(messages []model.ChatMessage) string {
	const capChars = 300_000
	var parts []string
	acc := 0
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		n := len(m.Content) + len(m.Reasoning)
		for _, tc := range m.ToolCalls {
			n += len(tc.Arguments)
		}
		if n == 0 {
			continue
		}
		parts = append(parts, m.Reasoning, m.Content)
		acc += n
		if acc > capChars {
			break
		}
	}
	if len(parts) == 0 {
		return ""
	}
	// 拼好后反转回正序（内容顺序不影响 contains 判定，保持正序便于排查）
	var sb strings.Builder
	for i := len(parts) - 1; i >= 0; i-- {
		sb.WriteString(parts[i])
		sb.WriteString("\n")
	}
	return sb.String()
}

// lastUserText 取最后一条 user 消息正文（作为「本轮意图」）。
// 多轮会话里模型看到的内容也可能被 user 消息包起来（如评审反馈），这里一视同仁。
func lastUserText(messages []model.ChatMessage) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == model.RoleUser {
			return messages[i].Content
		}
	}
	return ""
}

// hash32 FNV-1a 32 位：仅用于「提问是否变化」的缓存键，非安全用途。
func hash32(s string) string {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return strconv.FormatUint(uint64(h), 36)
}
