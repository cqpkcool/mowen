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
	minSeq   int                        // 缓存里现存的最小 seq（0 = 空）；头部淘汰靠它认「掉的是头」
	totalRun int                        // 缓存里全部 docs 的 size 之和（副仓体量上限的唯一读数）
	indexed  []*buildmessage.IndexedDoc // 预分词后的历史原文（召回候选）
	docs     []buildmessage.ArchiveDoc  // 与 indexed 一一对应的原始文档
	entities []string                   // 会话级关键实体（跨存档累积，供锚点块）
	seenEnt  map[string]bool            // entities 的去重集（增量追加时必须跨批次存活）

	recallKey   string // 召回块缓存键
	recallBlock string // 召回块缓存
}

// archiveStateFields 副仓状态字段清单：整档重建必须清空的那些。
// 不含 recallKey / recallBlock——那两个按 key 命中，键里带了 maxSeq 与条数，重建后自然会重算。
var archiveStateFields = []string{"minSeq", "maxSeq", "totalRun", "indexed", "docs", "entities", "seenEnt"}

// resetArchive 把副仓状态清干净（整档重建前的那一步）。
//
// 为什么写成方法而不是就地一行赋值：字段会加（这次就加了 minSeq / totalRun），
// 就地赋值那一行没人能看出漏了谁——漏掉的字段会把已经消失的原文留在索引里，
// 编译、测试构造、日志全都不报。配套围栏见 recall_incremental_test.go：
// 它按 archiveStateFields 逐条核对本方法的方法体。
func (e *sessionRecall) resetArchive() {
	e.minSeq = 0
	e.maxSeq = 0
	e.totalRun = 0
	e.indexed = nil
	e.docs = nil
	e.entities = nil
	e.seenEnt = nil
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
	// 条数上限在这一侧执法（字节的另一半在缓存里量，见 enforceArchiveBytes）。
	// 为什么用 seq 跨度而不是 COUNT(*)：seq 由取号临界区保证稠密且同号唯一
	// （uq_context_archives_session_id_seq），所以「最新号 − 保留数」就是允许存活的跨度，
	// 一条走索引的 DELETE 就够；为配额再多问一次库，等于把治理成本挂回热路径。
	// 淘汰只从头部按 seq 旧到新，且 cut>1 才动手——上限是「别无限涨」，不是「把原文清光」。
	if maxRows := c.ContextArchiveMaxRows(); maxRows > 0 && row.Seq > maxRows {
		if cut := row.Seq - maxRows*archiveEvictPercent/100; cut > 1 {
			if _, err := a.conversationDao.PruneArchiveBefore(sessionID, cut); err != nil {
				log.Error("副仓配额淘汰失败 sessionId=" + sessionID + ": " + err.Error())
			}
		}
	}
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

// userMemoryMaxTokens 用户记忆块的 token 上限（与锚点块同一形状：硬编码、不可配）。
//
// 为什么比 anchorMaxTokens 小：用户记忆是「用户手写、每次调用都注入」的常驻内容，
// 它的体量由人决定，而人写起来没有上界意识。给得越小，越能逼着这一栏保持「几条硬约定」的形态，
// 而不是变成第二个系统提示词。超出部分截断并留可见标记——静默丢一半比明说更糟。
const userMemoryMaxTokens = 1500

// userMemoryMarkerTokens 为尾部「…[其余内容因预算省略]」标记预留的 token 数。
//
// 存在的原因是 TrimToTokens 把标记加在预算之外：不给这块预留，「块 ≤ 预算」就是句假话。
const userMemoryMarkerTokens = 16

// buildMemoryMessages 组装本轮要插入的记忆块（可能返回空）。
//
// 返回的每项都应当作为 **system 消息** 插入到「系统提示之后、历史之前」的位置
// （本轮没有系统提示时就是「历史之前」的最开头，见 injectAntiAmnesia）：
//   - 放在系统提示之后：模型读到 system 提示后立刻读到「本会话的长期事实」，位置稳定；
//   - 不挤掉 conv[0]：不能盖掉 ensureSystemPrefix 对 [历史摘要] 的处理（conv[0] 语义）；
//   - 不写回 messages：这是本设计的核心不变量（见 buildChatRequest 注释）。
//
// 三块的顺序按「变化频率从低到高」排：用户记忆（用户手写，几乎不变）→ 长期记忆锚点
// （随历史增长缓慢变化）→ 召回块（每轮提问一变就变）。越靠前越稳定，前缀缓存才可能命中；
// 把最 volatile 的召回块放最后，是让前两块在跨轮之间保持逐字一致。
func (a *DefaultAgent) buildMemoryMessages(sessionID string, messages []model.ChatMessage,
	c cfg.ConfigService, w *daosvc.Worker) []model.ChatMessage {
	if a == nil || c == nil || sessionID == "" {
		return nil
	}
	umOn := c.ContextUserMemoryEnabled()
	anchorOn := c.ContextAnchorEnabled()
	recallOn := c.ContextRecallEnabled() && a.conversationDao != nil
	if !umOn && !anchorOn && !recallOn {
		return nil
	}
	e := a.rt().get(sessionID)

	// 可见文本体量（先只算大小，避免每轮都拼一个几十万字符的字符串）：
	// 它参与召回缓存键；真正的可见文本只在缓存未命中时才拼装。
	visLen := visibleSize(messages)

	// ⚠️ 必须在拼任何块之前把副仓并进缓存：锚点块读的 e.entities 是 loadArchive 的产物。
	// 旧形状里这件事是**顺带**发生的——召回块先拼，它调的 loadArchive 把 entities 填上，
	// 锚点块才因此有内容。一旦两块顺序调换（下面就是按「变化频率从低到高」重排过），
	// 锚点块会静默退化成「只有原始需求 + 约束」，而编译、测试构造、日志都不会报。
	// 本次实测正是这个形状：被 clip 掉的 127.0.0.1:6379 原本靠实体列表回到上下文，
	// 顺序一换就整块消失，TestMultiTurnNoAmnesia 直接判红。
	// 所以这里显式加载一次，且不依赖调用顺序；加载点只有这一处，recallBlock 直接用已就绪的状态。
	if anchorOn || recallOn {
		a.loadArchive(sessionID, e)
		// 体量上限跟着加载走：docs 已经在内存里了，这是唯一一处零成本的字节读数。
		a.enforceArchiveBytes(sessionID, e, c)
	}

	var out []model.ChatMessage
	if umOn {
		if block := userMemoryBlock(resolveUserMemory(c, w)); block != "" {
			out = append(out, model.SystemMessage(block))
		}
	}
	if anchorOn {
		if block := anchorBlock(messages, e.entities); block != "" {
			out = append(out, model.SystemMessage(block))
		}
	}
	if recallOn {
		if block := a.recallBlock(sessionID, messages, c, e, visLen); block != "" {
			out = append(out, model.SystemMessage(block))
		}
	}
	return out
}

// userMemoryBlock 把用户设定的记忆拼成常驻 system 块；空文本返回空（不留空占位块）。
//
// 措辞刻意是「用户设定，优先级高于你的习惯」：这一块的读者是模型，它需要知道这不是参考资料
// 而是必须遵守的设定；否则模型会在它与系统提示词冲突时自行折中。
func userMemoryBlock(text string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return ""
	}
	const head = buildmessage.BlockUserMemory + " · 用户设定]\n以下是本员工的使用者设定的长期约定，优先级高于你的默认习惯；" +
		"与本次提问冲突时以本次提问为准，与系统提示词冲突时以本块为准并向用户说明。\n\n"
	// TrimToTokens 的语义是「正文裁到预算内，再在尾部追加省略标记」——即产物会**略超**入参预算。
	// 所以这里给标记本身留出余量，保证「块 ≤ userMemoryMaxTokens」这条判据是真的，
	// 而不是靠把断言写松一档来迁就实现。
	reserve := buildmessage.EstimateTokens(head) + userMemoryMarkerTokens
	body := buildmessage.TrimToTokens(t, userMemoryMaxTokens-reserve)
	return head + body
}

// recallBlock 计算（并缓存）本轮的召回块。
//
// 前置条件：调用方本轮已跑过 loadArchive（唯一漏斗 buildMemoryMessages 的开头负责，
// 且顺序上一定先于本函数）。这里不再自己加载——一处加载才守得住「每轮至多一次状态读数」，
// 也才不会让「谁依赖 e.entities」重新变成靠调用顺序说话的事。
func (a *DefaultAgent) recallBlock(sessionID string, messages []model.ChatMessage,
	c cfg.ConfigService, e *sessionRecall, visLen int) string {
	if len(e.indexed) == 0 {
		return ""
	}
	query := lastUserText(messages)
	if strings.TrimSpace(query) == "" {
		return ""
	}
	// 缓存键的四要素：副仓的**现存形状** + 提问是否变化 + 上下文体量是否显著增长。
	//
	// ⚠️ 这一族的「可见」只许有一个定义者（visibleUnit）：键用的体量与被缓存计算用的文本
	// 一旦字段清单不同，就会出现「键说变了、去重集没变」这种白重算，以及反向的「窗口里明明
	// 已经躺着那段原文，召回块再抄一遍」。围栏按整类守这一点。
	// 分桶的真实作用也要照实说：新增一条**归档**本来就会顶住 maxSeq 那一段键，所以分桶挡不住
	// 它（旧注释把这件事说反了）；分桶真正延迟的是「不入库的那部分窗口增长」——assistant 正文与
	// 推理、以及副仓开关关着时的工具输出——那些变化在跨过一个 4096 字符的档位之前不触发重算。
	//
	// ⚠️ 必须同时带 maxSeq 与条数，只带前者是不够的：配额淘汰只动头部，maxSeq 一个字都不变，
	// 于是缓存里那一块会继续引用**已经从副仓消失**的原文——召回片段谎称自己还有出处。
	key := strconv.Itoa(e.maxSeq) + "/" + strconv.Itoa(len(e.indexed)) + "|" +
		strconv.Itoa(len(query)) + "|" + hash32(query) + "|" + strconv.Itoa(visLen/4096)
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

// loadArchive 把副仓**增量**并进会话缓存。
//
// 旧形状是每轮 `ListArchive(sessionID, 0)`（limit 0 在这里就是「不加 LIMIT」）把整档读出来，
// 再 `IndexArchive` 整档重新分词 —— 而它挂在 buildChatRequest 这条唯一漏斗上，所以代价随会话
// 长度平方增长：一条几万字符的工具原文，在第 30 轮还要再分词一次。`buildmessage/recall.go`
// 里那句「预分词一次（随副仓加载）」写的正是本应存在的形状。
//
// 现在只在 (maxSeq, 行数) 变了时才动，且动的只有新行 + 头部掉的那几条。
// minSeq 不参与「没动过」那条短路（它对不上时必然伴随另一个读数变化），
// 参与的是**形状判断**：掉的是头还是中间，靠它分清。
//
// 「每轮至多一次状态读数」是这里的硬约定：ArchiveStat 只调一次，它同时服务
// 增量判断与体量上限两个读者。再加一次就把这条约定说成假话。
func (a *DefaultAgent) loadArchive(sessionID string, e *sessionRecall) {
	if a == nil || a.conversationDao == nil {
		return
	}
	minCur, cur, cnt, err := a.conversationDao.ArchiveStat(sessionID)
	if err != nil {
		// 第三支读数，与前两支同一口径（第 6 轮给「副仓取数失败」立的出声口径当时只覆盖到取行那两支）。
		// 出声之外还必须在这里就返回：三个 0 与「这个会话没有副仓」在数值上逐字相同，
		// 而下面那句短路在缓存也为空时恰好成立——那样这一轮一次行都不读，整块 [召回记忆] 静默缺席；
		// 缓存不为空时更糟：重建支会把 e.maxSeq 写成 0（它写的是这次读到的 cur），
		// 于是缓存里明明躺着 7 条原文，状态却声称一条都没有。
		// 这里的选择是「本轮什么都不知道，缓存原样留着」：拿最后一次好读数继续召回，
		// 远好过把已经确认存在的原文当成不存在。
		log.Warn("[anti-amnesia] 副仓状态读数取不到 session=" + sessionID + ": " + err.Error())
		return
	}
	if cur == e.maxSeq && cnt == len(e.docs) {
		return // 副仓一个字没动（旧短路只看 seq 与行数，看不出删行）
		// 注：这里刻意不再比 minCur——(maxSeq, 行数) 都对得上时，minSeq 不可能单独漂走
		// （同号唯一 + 只从头部淘汰），多一个条件只是把围栏变成一个杀不掉的摆设。
	}
	// 能走增量的只有两种形状：头部被配额淘汰掉几行、尾部追加了几行。
	// 先数「缓存里 seq 已小于库内最小值」的那几条——唯一索引保证同号不会有两行，
	// 所以这个数就是「头部掉了几条」；剩下的应当与库内行数吻合。
	// 对不上就是中间掉了行（或存量库刚被 v15 重编号），照旧整档重建，绝不假装是增量。
	dropped := archiveHeadCount(e, minCur)
	keep := len(e.docs) - dropped
	if need := cnt - keep; need >= 0 && cur >= e.maxSeq {
		rows, err := a.conversationDao.ListArchiveAfter(sessionID, e.maxSeq)
		if err != nil {
			// 失败必须出声：不推进 maxSeq 是对的（推进了这批行就永远进不了索引），
			// 但「本轮没有新行入库」这件事只有这一处知道。没有这行日志，召回静默停在旧状态时
			// 没人能从账面判断是库读不出来，还是副仓本来就空。
			log.Warn("[anti-amnesia] 副仓增量读取失败 session=" + sessionID +
				" since=" + strconv.Itoa(e.maxSeq) + ": " + err.Error())
			return
		}
		if len(rows) == need {
			if dropped > 0 {
				a.trimArchiveHead(e, minCur) // 只丢头，不重新读一遍剩下的
			}
			a.appendArchive(e, rows)
			e.maxSeq = cur
			if e.minSeq == 0 || minCur < e.minSeq {
				e.minSeq = minCur
			}
			return
		}
	}
	rows, err := a.conversationDao.ListArchiveAfter(sessionID, 0)
	if err != nil {
		// 同上，但这一支更要出声：它前面已经 resetArchive 过一次判断（走重建说明缓存与库对不上），
		// 读失败等于整档都没了，下一轮直接没有召回块。
		log.Warn("[anti-amnesia] 副仓整档重建读取失败 session=" + sessionID + ": " + err.Error())
		return // 同上：失败也不推进
	}
	e.resetArchive()
	a.appendArchive(e, rows)
	e.maxSeq = cur
	if len(e.docs) > 0 {
		e.minSeq = e.docs[0].Seq
	}
}

// archiveHeadCount 缓存里 seq < minCur 的条数，即「头部被清掉了几行」。
// minCur<=0（空库）时一律算 0：那一档走重建路径，不在这里猜。
func archiveHeadCount(e *sessionRecall, minCur int) int {
	if minCur <= 0 {
		return 0
	}
	n := 0
	for _, d := range e.docs {
		if d.Seq < minCur {
			n++
			continue
		}
		break // docs 按 seq 升序，后面的只会更大
	}
	return n
}

// trimArchiveHead 丢掉缓存里 seq < minCur 的那几条（与库里刚发生的头部淘汰对齐），同步体量读数。
//
// indexed 与 docs 一一对应，所以两个切片必须同步缩——只缩一个会让召回拿旧文档配新分数。
func (a *DefaultAgent) trimArchiveHead(e *sessionRecall, minCur int) {
	n := archiveHeadCount(e, minCur)
	if n == 0 {
		return
	}
	for _, d := range e.docs[:n] {
		e.totalRun -= d.Size
	}
	e.docs = append([]buildmessage.ArchiveDoc(nil), e.docs[n:]...)
	e.indexed = append([]*buildmessage.IndexedDoc(nil), e.indexed[n:]...)
	e.minSeq = minCur
}

// archiveEvictPercent 配额淘汰落到上限的几成（80 = 淘汰到 80% 处）。
//
// 取固定值而非配置项，理由与 anchorMaxTokens 同源：可配的余量会变成「调大就挤掉真实历史」
// 的第二个旋钮，而这里唯一需要的性质是别每一轮都动手。
const archiveEvictPercent = 80

// enforceArchiveBytes 每会话副仓体量上限（字节那一半）。
//
// 为什么在缓存这边量、而条数那一半在写入处量：size 的总和只有把整档读进内存才知道，
// 而 loadArchive 已经把它读出来了（这是唯一一处零成本读数）；反过来条数用 seq 跨度就能定，
// 不该为它每轮多问一次库。两半各有唯一的执法点，不重叠、不漏空。
//
// 淘汰只从头部按 seq 旧到新（见 PruneArchiveBefore 的说明：跳中间会打死增量判据）。
// 「至少留最新那一条」不是靠这里的判据撑住的，是结构性的：cut 取自缓存里某一条的 seq，
// DELETE 只砍比它更旧的，那条连同它之后的必然留下——哪怕 target 小到一条都装不下。
//
// len(e.docs)<2 那道早退不是正确性判据（单条时 cut 只会砍到更旧的空区间），它的用处是让
// 「只剩一条」的会话别每轮白跑一条 DELETE；对执法次数的断言（pruneCuts 为空）钉的就是它。
func (a *DefaultAgent) enforceArchiveBytes(sessionID string, e *sessionRecall, c cfg.ConfigService) {
	maxBytes := c.ContextArchiveMaxBytes()
	if maxBytes <= 0 || len(e.docs) < 2 || e.totalRun <= maxBytes {
		return
	}
	target := maxBytes * archiveEvictPercent / 100
	// 从尾部往前累加，找到「后缀体量刚好落回 target」的最靠前的那条，它之前的一律淘汰。
	// idx 的初值必须是**最新那条**：一旦最新那条自己就装不进 target，循环一次都不加分，
	// cut 就落在它身上 → 只砍更旧的。把初值写成头部号（0 位）则一刀砍不掉任何东西，
	// 超预算的会话永久停在预算之上、每轮白挨一次 DELETE——这条判据由
	// TestEnforceArchiveBytesKeepsNewestWhenItAloneExceedsTarget 钉住。
	// 累加只在「装得下」时更新 idx，所以 idx 永远不会落到一条被砍掉就没人留下的位置。
	sum, idx := 0, len(e.docs)-1
	for i := len(e.docs) - 1; i >= 0; i-- {
		if sum+e.docs[i].Size > target {
			break
		}
		sum += e.docs[i].Size
		idx = i
	}
	cut := e.docs[idx].Seq
	n, err := a.conversationDao.PruneArchiveBefore(sessionID, cut)
	if err != nil {
		// 必须出声，且与本函数族里另一支同名动作（archiveToolOutput 的行配额淘汰）同一口径：
		// 这一支失败是**每轮都会再失败**的那种（超预算的会话不会因为这一轮没删成就变小），
		// 不出声就等于「体量上限静默落空」，而它恰是面板上那颗旋钮唯一的执法点。
		// 本轮不动缓存是对的（缓存与库对不上才是更难归因的那一形），下一轮的读数会再给一次机会。
		log.Error("[anti-amnesia] 副仓体量淘汰失败 session=" + sessionID +
			" cut=" + strconv.Itoa(cut) + " 体量=" + strconv.Itoa(e.totalRun) + "/" +
			strconv.Itoa(maxBytes) + ": " + err.Error())
		return
	}
	if n > 0 {
		a.trimArchiveHead(e, cut)
	}
}

// appendArchive 把一批副仓行并进缓存（增量与整档重建共用同一段代码）。
func (a *DefaultAgent) appendArchive(e *sessionRecall, rows []*daosvc.ContextArchiveRow) {
	if e.seenEnt == nil {
		e.seenEnt = map[string]bool{}
	}
	start := len(e.docs)
	for _, r := range rows {
		if r == nil {
			continue
		}
		for _, x := range strings.Fields(r.Entities) {
			if len(e.entities) >= 40 {
				break // 锚点块要小且恒定：实体凑够 40 个就停（旧实现是凑满再截前 40，同形）
			}
			if !e.seenEnt[strings.ToLower(x)] {
				e.seenEnt[strings.ToLower(x)] = true
				e.entities = append(e.entities, x)
			}
		}
		e.docs = append(e.docs, buildmessage.ArchiveDoc{
			Seq:       r.Seq,
			ToolName:  r.ToolName,
			ArgsBrief: r.ArgsBrief,
			Content:   r.Content,
			Entities:  strings.Fields(r.Entities),
			IsError:   r.IsError,
			Size:      r.Size,
			CreatedAt: r.CreatedAt,
		})
		e.totalRun += r.Size // 体量上限的唯一读数：与 docs 同步，别到用时再去扫一遍库
		if e.minSeq == 0 || r.Seq < e.minSeq {
			e.minSeq = r.Seq
		}
	}
	// 只给新行分词。注意 indexed 里的 Doc 是指针：下一次 append 若让 e.docs 扩容，旧指针就指向
	// 被复制走的原数组 —— 内容仍逐字节相同（本缓存从不改写已加载的文档），但**别指望就地改
	// e.docs[i] 能被索引看到**（要改就得同时改 e.indexed[i].Doc 指向的那份）。
	e.indexed = append(e.indexed, buildmessage.IndexArchive(e.docs[start:])...)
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

// visibleUnit 一条消息里「窗口已经看得见」的全部内容：思考 + 正文 + 工具调用参数。
//
// 这是「可见」在本文件里的**唯一定义者**。visibleSize 与 visibleBlob 过去各写一遍字段清单，
// 而两份清单不一致（体量那边数了 Arguments，文本那边压根不看它），于是同时错朝两个方向：
//   · 键说「窗口变了」而去重集没变 ⇒ 白花一次几十万字符拼接 + 整轮打分；
//   · 模型自己在 edit_file 参数里逐字写出去的那段原文（正是副仓里存着的那一条），
//     在去重集里永远看不见 ⇒ [召回记忆] 把窗口里已经躺着的内容再抄一遍。
// 现在两者都从这里取，字段只可能出现在这一处；配套围栏见 visible_fieldset_fence_test.go
// （它按整类扫 visible* 这一族，要求字段清单只住在一个函数里）。
//
// 已知局限（→ 待裁 D-16）：参数是 JSON，多行内容进来后带 \n 转义，含换行的片段仍匹配不上，
// 所以这里只把「单行/无需转义」的那部分真正收进可见集。
func visibleUnit(m model.ChatMessage) []string {
	parts := []string{m.Reasoning, m.Content}
	for _, tc := range m.ToolCalls {
		parts = append(parts, tc.Arguments)
	}
	return parts
}

// visibleSize 当前窗口里可见内容的字符总量（不拼字符串，仅求和）。
// 用于召回缓存键的「体量分桶」：便宜到可以每次都算，又足以反映上下文的显著增长。
func visibleSize(messages []model.ChatMessage) int {
	n := 0
	for _, m := range messages {
		for _, p := range visibleUnit(m) {
			n += len(p)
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
		unit := visibleUnit(messages[i])
		n := 0
		for _, p := range unit {
			n += len(p)
		}
		if n == 0 {
			continue
		}
		parts = append(parts, unit...)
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
// 多轮会话里模型看到的内容也可能被 user 消息包起来（如微信客户消息），这里一视同仁。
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
