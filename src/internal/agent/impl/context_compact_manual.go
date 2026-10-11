package impl

import (
	"encoding/json"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/compaction"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// maxManualInjectedBlocks 一次压缩最多能往历史里**新插**几条消息。
//
// 引擎产出的「不是从输入原样搬来」的那几样是有穷清单：[历史摘要]、[原始需求]/<user_queries>、
// 工作台账、已读文件清单、任务进度、[上下文已压缩] 提醒 —— 各一条，八格是这份清单的两倍余量。
//
// 这个数只用来当**配对失败的探测器**，不参与任何决策，理由见 CompactSessionNow 里那句账。
const maxManualInjectedBlocks = 8

// CompactSessionNow 把某个会话的历史**现在**压一次，并把被折掉的那几条软移出模型上下文。
//
// 它存在的理由是一条架构事实：自动压缩链路只在内存里动手，每一轮都从 messages 原始行重新组装
// （见 context_compact.go 的 submitPass 注释「不动 s.messages、不动 DB」），而且会话对象是
// **每轮新建**的。所以「压一次但不写回」在这个系统里等于没压 —— 面板数字当场变小，下一轮从原始
// 行重组又弹回去。要让一次按下真的生效，只有把结果落回 messages 这一条路。
//
// 落回的只有「哪几条不再进上下文」这一个决定（in_context 1→0）：
//   - 行不删。聊天气泡、ListHistory、逐轮追踪全部照旧，原文留在库里可整批置回；
//   - 第 1~2 级那种「把工具输出截断」的改写**不落回**。它改的是 content，写回去就是拿一句
//     带「已折叠」标记的话覆盖库里的原文，而那一级一条消息都没省掉 —— 用不可逆的覆盖去换
//     一个不落库的读数，不划算。它继续留在每轮那条路上。
//
// 读数（messages_compactions）在**真的折掉了行**之后重算一次并落库（见 refreshManualReading）：
// 面板那些数字量的就是「这一份上下文有多大」，上下文被这次按下改掉而读数不动，等于按钮没有反馈。
// 重算走的是提交侧同一条漏斗的 ModeDetect，所以它不引入第二个口径，也不花一次模型调用。
// 顶部那枚大百分比例外：它是 provider 回传的真实发送量，量的已经是过去那份请求，
// 所以这次一并归零 —— 面板如实回到「— · 尚无回传」，下一轮真提交再填回真数。
// 本次动作的完整前后两份消息仍照旧落进 context_compactions（Audit），「压完剩下什么」在那里查；
// 而**这一次移出了哪几行**（folded_ids_json，v16）也落那一行 —— 它是 RestoreContextRows 的原料：
// 没有那份名单，「撤销这一次」只能靠人逐条认出哪些已经不进了。
func (a *DefaultAgent) CompactSessionNow(req *agentsvc.AgentRequest) (*agentsvc.ManualCompactResult, error) {
	if req == nil || req.Worker == nil || req.Session == nil {
		return nil, common.ErrBadRequest("手动压缩请求不完整：worker / session 缺失")
	}
	sid := req.Session.ID
	// 一次读取同时拿消息与行 id：分两次读同一张表的话，「第 i 条对第 i 行」就成了需要竞争的假设，
	// 而它错位时的后果是把还在上下文里的消息置成 in_context=0 —— 一次静默失忆。
	before, ids := a.memory.LoadContextRows(sid)
	res := &agentsvc.ManualCompactResult{Before: len(before), Kept: len(before)}
	if len(ids) != len(before) {
		// 结构上不该发生（同一个循环里 append 两次），真发生了就是记忆层被换成了别的实现。
		return nil, common.ErrInternal("上下文消息与行 id 条数不一致，拒绝压缩", nil)
	}
	if len(before) == 0 {
		res.Blocked = "empty_context"
		return res, nil
	}

	effCfg := resolveContextConfig(a.config, req.Worker)
	anchor, anchorBase, prevEst := 0, 0, 0
	if usage := a.conversationDao.GetContextUsage(sid); usage != nil {
		// 锚点与自动路径取同一对列（sent_tokens + 同轮 est_before）：判据加的那份增量，
		// 阶梯的历史预算也要减同一份，否则两条路用两套货币，压完仍然超线。
		// prevEst 顺手记下这一次读到的 est_before：它就是回包里的「压之前」。
		anchor, anchorBase, prevEst = usage.SentTokens, usage.EstBefore, usage.EstBefore
	}
	preLoop := len(before)
	ms := append([]model.ChatMessage(nil), before...)
	// 审计行由引擎组好、由本函数落。为什么不在这里直接把 AppendCompaction 递进去：
	// 引擎在 CompactPass 内部就调了回调（compaction/pass.go 那一处），而「移出了哪几行」要等
	// 函数返回、配对算出名单之后才知道 —— 先落库就永远填不上那份名单。
	// 于是这一路把行**接住**，等下面算完再落；行的构造仍然只有 historyAuditRow 那一处。
	var auditRow *daosvc.ContextCompactionRow
	// auditFolded 只在 FoldOutOfContext 真的写成功之后才填。四条提前返回（没动手 / 名单没通过对账 /
	// 只改写文本 / 写库失败）落的那一行名单为空，说的是实情：那时库里确实一条都没移出。
	var auditFolded []string
	defer func() {
		if auditRow == nil {
			return
		}
		auditRow.FoldedIDsJSON = foldedIDsJSON(auditFolded)
		a.conversationDao.AppendCompaction(auditRow)
	}()
	in := compaction.PassInput{
		State:        compaction.NewState(effCfg),
		Cfg:          effCfg,
		Mode:         compaction.ModeForce,
		Messages:     &ms,
		SystemPrompt: req.Worker.SystemPrompt,
		Tools:        a.computeToolSpecs(req),
		Model:        modelSpecOf(req.Model, req.Stream),
		Summarizer:   newLLMSummarizer(a, req),
		SessionID:    sid,
		WorkerID:     req.WorkerID(),
		PreLoopCount: &preLoop,
		Anchor:       anchor,
		AnchorBase:   anchorBase,
		Scope:        compaction.Scope{Target: daosvc.CompactTargetHistory},
		Build:        a.contextBuilder(),
		Audit:        func(row *daosvc.ContextCompactionRow) { auditRow = row },
		Event:        func(kind string, kv ...any) { a.dbg.Event(sid, kind, kv...) },
	}
	rep := a.compactSvc.CompactPass(in)
	res.Stage = rep.Stage
	res.Blocked = rep.Blocked
	// 这一次按下去「之前」的读数 = 面板当前那一列的值，不是上面那次 force 的 est_before：
	// 后者量的是不含本轮注入块的那份历史，与面板量的不是同一份，两个数摆在一句提示里就是两套货币。
	res.EstBefore = prevEst
	res.SummaryCalls = rep.SummaryCallCount
	res.Kept = rep.MessagesAfter
	if !rep.Acted {
		// 阶梯一级都没提交（压完反而更大被回滚 / 没有可压的东西 / 预算旋钮关着）：
		// 一条都不写，把「为什么没动」原样交回去。
		return res, nil
	}

	folded := manualFoldTargets(before, ids, ms)
	// 对账：after = before − 移出 + 新插的块。新插的块是有穷清单（见 maxManualInjectedBlocks），
	// 所以这一项既不能为负、也不能超过那份清单。超出就是配对没认出一条本该算「还在上下文」的消息
	// ——此时宁可这一次按下什么都不改，也不能按一份可疑的名单去写库。
	injected := len(ms) - len(before) + len(folded)
	if injected < 0 || injected > maxManualInjectedBlocks {
		res.Refused = "manual_fold_pairing_unverified"
		a.dbg.Event(sid, "context_compact_skipped", "stage", rep.Stage,
			"reason", res.Refused, "injected", injected, "limit", maxManualInjectedBlocks)
		return res, nil
	}
	if len(folded) == 0 {
		// 动的是第 1~2 级那种就地改写：一条消息都没省掉，没有可落库的东西。
		res.Blocked = "rewrite_only"
		return res, nil
	}
	n, err := a.conversationDao.FoldOutOfContext(sid, folded)
	if err != nil {
		return nil, err
	}
	// 写成功才把名单交给审计行：撤销那一次靠的就是这一份 id 清单，
	// 记一份「打算移出但没写进去」的名单会让撤销按钮去放回从没被移出的行。
	auditFolded = folded
	res.Folded = n
	res.Kept = res.Before - n
	// 折完之后必须把读数那一行一起换掉：面板上的 est_before / 分类明细全是按**压之前那份上下文**
	// 量的，不改它按下去就一个数字都不动（而这正是这个按钮唯一的可见反馈）。
	res.EstAfter, res.ReadingUpdated = a.refreshManualReading(req, effCfg, sid, res.Kept)
	return res, nil
}

// refreshManualReading 折叠落库之后重算一遍读数并写回 messages_compactions，返回新估算。
//
// 走的是提交侧那同一条漏斗（CompressForSubmit → usageRow），只是把模式设成 ModeDetect：
// 只报水位，绝不调用组装、绝不改消息，也不花一次模型调用。换一条自己算的路就是第二个货币 ——
// 面板上的数与下一次真提交量出来的数会开始互相对不上。
//
// 第二个返回值 false 表示这一行**没写**：组装请求失败，或重读到的条数与「移出后应剩」不符
// （写库的效果与报告不一致）。这时面板上还是压之前那份读数，这个事实会一路递到按钮回包里的
// readingUpdated，而不是让用户对着一堆旧数字自己猜按没按下。
func (a *DefaultAgent) refreshManualReading(req *agentsvc.AgentRequest, effCfg cfg.ConfigService, sid string, wantKept int) (int, bool) {
	// 重新读一次，而不是拿内存里那份 ms 去量：ms 是引擎的输出，带着本轮才会注入的摘要块；
	// 而这一行读数要说的是「下一轮从 messages 原始行重组出来的那份请求有多大」——
	// 问这个问题的正确方式是把下一轮要问的那条查询再问一遍。
	kept := a.memory.LoadContext(sid)
	if len(kept) != wantKept {
		a.dbg.Event(sid, "context_compact_reading_skipped",
			"reason", "kept_count_mismatch", "want", wantKept, "got", len(kept))
		return 0, false
	}
	cr, e := a.buildChatRequest(req, req.Worker.SystemPrompt, kept, a.computeToolSpecs(req))
	if e != nil || cr == nil {
		a.dbg.Event(sid, "context_compact_reading_skipped", "reason", "build_failed")
		return 0, false
	}
	_, row, rep := a.compactSvc.CompressForSubmit(compaction.SubmitInput{
		Req:    cr,
		Params: compaction.ParamsFromConfig(effCfg),
		Mode:   compaction.ModeDetect,
		// 锚点给 0：上一轮那条 sent_tokens 量的是压之前的请求，下面正要把它归零。
		// 再拿它去补增量就是拿旧请求的尺寸给新请求定价（判据那侧的同一对列，见 submitPass）。
		Anchor:       0,
		AnchorBase:   0,
		WindowTokens: windowTokensOf(effCfg),
		Pass: compaction.PassInput{
			// 全新的一份计数状态：上面那一次 force 已经把它用过一轮，复用会把「这次手动压过」
			// 记成两次。detect 不调用组装也不摘要，所以这里既不带 Build 也不带 Summarizer ——
			// 空着就是「这一路结构上不可能动手」，而不是靠注释承诺。
			State:     compaction.NewState(effCfg),
			Cfg:       effCfg,
			SessionID: sid,
			WorkerID:  req.WorkerID(),
		},
	})
	// acted=false：只覆盖读数那组。压缩那五列（含 compress_count）说的是「提交前压过几次」，
	// 手动这一次不在那条路上，它的证据在 context_compactions 审计行里。
	a.conversationDao.UpsertContextUsage(row, false)
	// 旧的真实发送量不再描述这份上下文了 —— 归零，面板如实回到「尚无回传」，等下一轮 provider 填回。
	a.conversationDao.ClearContextUsageSentTokens(sid)
	return rep.EstBefore, true
}

// msgIdentityKey 一条消息在「压缩前后」之间保持不变的身份三元组。
//
// 阶梯第 3、4 级是按 head/中段/tail **整组搬运**，被保留的那几条是原样副本，role + content +
// tool_call_id 三样都不变；第 1~2 级只改 role=tool 的 content（tool_call_id 保留）。
// 所以这个键配上「tool 那一级用 tool_call_id 兜一层」就足以把前后两份对上，
// 而兜底那一层正是为了不把「只是被截断过」的工具结果误判成「被丢掉了」。
func msgIdentityKey(m model.ChatMessage) string {
	return m.Role + "\x00" + m.ToolCallID + "\x00" + m.Content
}

// manualFoldTargets 算出「压缩后不再代表任何一条输入」的那些行 id。
//
// 方向是**从输出回看输入**，不是反过来数下标：引擎会注入摘要/台账/原始需求这些新块，
// 也会整组搬走中段，两边都不保序也不保长。一条输入只有在输出里找不到一个还没被认领的
// 同身份副本时才算被折掉。
//
// 重复内容（同一句「好的」出现两次）按 FIFO 认领：哪一条被记成「折掉了」不确定，
// 但两条内容一致，移出哪一条对模型都是同一份上下文 —— 条数与读数仍然精确。
func manualFoldTargets(before []model.ChatMessage, ids []string, after []model.ChatMessage) []string {
	used := make([]bool, len(before))
	byKey := make(map[string][]int, len(before))
	byToolCall := make(map[string]int)
	for i, m := range before {
		k := msgIdentityKey(m)
		byKey[k] = append(byKey[k], i)
		if m.Role == model.RoleTool && m.ToolCallID != "" {
			byToolCall[m.ToolCallID] = i
		}
	}
	// 第一遍：身份三元组完全一致。
	for _, m := range after {
		for _, i := range byKey[msgIdentityKey(m)] {
			if !used[i] {
				used[i] = true
				break
			}
		}
	}
	// 第二遍：还落空的 role=tool 按 tool_call_id 认领 —— 那是第 1~2 级截断过的同一条结果，
	// 它仍在上下文里，绝不能被折掉。
	for _, m := range after {
		if m.Role != model.RoleTool || m.ToolCallID == "" {
			continue
		}
		if i, ok := byToolCall[m.ToolCallID]; ok && !used[i] {
			used[i] = true
		}
	}
	out := make([]string, 0)
	for i := range before {
		if !used[i] {
			out = append(out, ids[i])
		}
	}
	return out
}

// foldedIDsJSON 移出名单落审计列的形状：JSON 字符串数组，空清单存空串而不是 "[]"。
//
// 空串与 "[]" 都表示「这一次一条没移出」，选空串是为了让 v16 之前那批存量行（这一列由
// ensureColumn 补出来，恒为空串）与新写的「没动手」行长得一模一样 —— 否则界面上要分出
// 「那次没记名单」和「那次真的没移出」两种灰态，而前者根本不是一个事实。
func foldedIDsJSON(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	b, _ := json.Marshal(ids)
	return string(b)
}

// RestoreContextRows 把被手动压缩软移出的行放回模型上下文，并同批重算读数。
//
// 它是 CompactSessionNow 的逆操作，也是全仓第一条把 in_context 写回 1 的路。两条口径直接抄折叠那一路：
//   - **行本来就没删**，所以这里没有任何「找回原文」的动作，只是把一列翻回来；
//   - 改过上下文内容就必须同批换读数（refreshManualReading：走提交侧同一条漏斗的 ModeDetect，
//     并把 provider 那条旧回传归零）。只改一列不动面板，就是 2026-10-06 那次裁定点名要避免的假按钮。
//
// ids 为空 = 放回这个会话当前全部已移出的行（HTTP 那个「全部恢复」按钮的约定）。
// 这个解释只在这一层：DAO 的 RestoreIntoContext 收到空清单仍然返回 0 条，不当成「全部」。
func (a *DefaultAgent) RestoreContextRows(req *agentsvc.AgentRequest, ids []string) (*agentsvc.ManualRestoreResult, error) {
	if req == nil || req.Worker == nil || req.Session == nil {
		return nil, common.ErrBadRequest("放回上下文的请求不完整：worker / session 缺失")
	}
	sid := req.Session.ID
	res := &agentsvc.ManualRestoreResult{}
	if usage := a.conversationDao.GetContextUsage(sid); usage != nil {
		// 与折叠那一路同一个出处：回包里的「压之前」= 面板当前那一列，不是引擎自己量的一份。
		res.EstBefore = usage.EstBefore
	}
	target := ids
	if len(target) == 0 {
		all, err := a.conversationDao.ListOutOfContext(sid)
		if err != nil {
			return nil, err
		}
		for _, m := range all {
			target = append(target, m.ID)
		}
	}
	res.Requested = len(target)
	if len(target) == 0 {
		res.Blocked = "nothing_to_restore"
		return res, nil
	}
	// 动手前先数一次「现在在上下文里有几条」。它加「改到几条」就是放回后应剩的条数，
	// 而 refreshManualReading 会独立重读一遍去对这笔账 —— 尺子必须来自被写的那一列之外，
	// 否则就是让写口自己报成功（与折叠那一路的 Before - n 同形）。
	beforeKept := a.conversationDao.CountContext(sid)
	n, err := a.conversationDao.RestoreIntoContext(sid, target)
	if err != nil {
		return nil, err
	}
	res.Restored = n
	if n == 0 {
		// 点名的那些行本来就都在上下文里（重复点、或名单来自别的会话）：一条没改，
		// 读数也不许重算 —— 重算会把 sent_tokens 归零，而这次按下什么都没发生。
		res.Blocked = "already_in_context"
		res.Kept = beforeKept
		return res, nil
	}
	res.Kept = beforeKept + n
	effCfg := resolveContextConfig(a.config, req.Worker)
	res.EstAfter, res.ReadingUpdated = a.refreshManualReading(req, effCfg, sid, res.Kept)
	return res, nil
}
