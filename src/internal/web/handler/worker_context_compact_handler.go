package handler

import (
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// compactBlockedText 「没动手的原因」的人话说法。
//
// 未知取值原样带出（不翻译成「成功」也不翻译成「失败」）：compaction 那边新增一个 blocked
// 词汇时，这里漏接只会让面板显示一个英文码，而不是显示一句假话。
var compactBlockedText = map[string]string{
	"empty_context":      "这个会话还没有进入上下文的消息",
	"budget_off":         "上下文预算旋钮是关着的（ai.context.tokenBudget），压不动",
	"not_due":            "还没到该压的水位",
	"nothing_to_compact": "没有可折叠的中段（首尾保护区已经覆盖整段历史）",
	"build_failed":       "上下文组装失败，本次未改动任何消息",
	"would_grow":         "试压出来的那份反而更长，已按「压完不得变大」退回原样",
	"disabled":           "这个入口的压缩开关是关着的",
	"rewrite_only":       "只折叠了工具输出的文本，没有整条移出消息（那种改写不落库），所以本次库里一条都没动",
}

// compactNow 手动压一次这个会话的历史，并把被折掉的那几条软移出模型上下文。
//
// 与自动路径的分工：自动那一条每轮从 messages 原始行重组、只在内存里折一次（所以面板上
// 「压完又涨回去」是设计而非缺陷）；这一条是用户明确下令「这一次就按压出来的那份继续聊下去」，
// 于是它必须落库，而落库的只有 in_context 这一列 —— 行不删，聊天气泡一条不少。
// 2026-09-25 按用户裁定删掉的那套「按分类手工压缩」（compress-context 接口 + 分类勾选 +
// 文本对比窗体）不是这个：那一条按分类**模拟**出一份「压完会是这样」的读数写进用量表，
// 是一份没有对应真实请求的假数。这一条写的每一个数都出自同一条提交侧漏斗（ModeDetect 量
// 压完之后真会发出去的那份请求），并且把 provider 那条旧回传归零而不是冒充它。
func (h *WorkerQueryHandler) compactNow(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	// sid 来自请求体 ⇒ 必须先校验归属，否则传别人的 sessionId 就能压掉别人的上下文
	// （与 clear 同一道闸，同一个原因）。
	s := h.owner.mustOwnedSession(c, w, sid)
	// 2026-10-08 用户裁定「立即生效」：运行中不再拒绝（此前那道 409 已删）。
	//
	// 那道闸原本的理由仍然成立 —— 压的是「哪几条进上下文」，中途换掉会让已经发出去的那份请求
	// 与库里剩什么分叉；但它被明确选掉了，于是分叉这件事改由「读数口径」自己兜住：折叠之后
	// refreshManualReading 会把 estBefore/estAfter 按新上下文重新量过并把 provider 那条
	// sent_tokens 归零，所以面板不会拿旧发送量冒充新请求（见同目录 compactResultText 那一句）。
	// 影响范围也就限定在「本轮的后续回合」——回合之间重新组装请求，压完的名单从下一回合起生效。
	compactor, ok := h.owner.agent.(agentsvc.ManualCompactor)
	if !ok {
		rethrow(common.ErrInternal("当前 agent 实现不支持手动压缩", nil), "手动压缩不可用")
	}
	res, err := compactor.CompactSessionNow(h.owner.compactRequest(w, s))
	if err != nil {
		rethrow(err, "手动压缩失败")
		return nil
	}
	out := jsonx.NewObject()
	out.Put("sessionId", sid)
	out.Put("before", res.Before)
	out.Put("kept", res.Kept)
	out.Put("folded", res.Folded)
	out.Put("stage", res.Stage)
	out.Put("blocked", res.Blocked)
	out.Put("blockedText", compactBlockedTextOf(res))
	out.Put("estBefore", res.EstBefore)
	out.Put("estAfter", res.EstAfter)
	// 面板那一行读数有没有跟着这次折叠一起换掉。false = 折是折了、数字还是旧的，
	// 这个区别必须在回包里看得见，否则「按了没反应」又一次没人认领。
	out.Put("readingUpdated", res.ReadingUpdated)
	out.Put("summaryCalls", res.SummaryCalls)
	out.Put("refused", res.Refused)
	c.Ok(out)
	return nil
}

// compactBlockedTextOf 这一次按下的人话交代。
//
// 顺序有讲究：refused（名单没通过对账）优先于 blocked —— 那一次阶梯真的动了手，
// 只是拒绝写库，说成「没到该压的水位」是假话。
func compactBlockedTextOf(res *agentsvc.ManualCompactResult) string {
	if res.Refused != "" {
		return "压缩结果与库里的行没能对上账，本次一条都没移出（详情见诊断日志）"
	}
	if res.Folded > 0 {
		return ""
	}
	if t := compactBlockedText[res.Blocked]; t != "" {
		return t
	}
	if res.Blocked != "" {
		return res.Blocked
	}
	return ""
}

// compactRequest 为这一次压缩拼出「与下一轮真跑起来时同一份」的运行参数：
// 同一个模型配置、同一个模式（它决定工具策略，而工具声明要进判据的水位）。
// 这三样任何一样取错，压出来的名单就和下一轮实际看到的对不上。
func (h *WorkerHandler) compactRequest(w *daosvc.Worker, s *daosvc.WorkerSession) *agentsvc.AgentRequest {
	eff := h.workerConfig(w)
	return &agentsvc.AgentRequest{
		Worker:  w,
		Session: s,
		Model:   h.workerModelConfig(w),
		Mode:    firstNonBlank(s.Mode, w.Mode, eff.DefaultMode()),
		Stream:  true,
	}
}

// contextCompactions 列出这个会话压过哪几次（新→旧），每一次带前后两份读数与移出条数。
//
// 这是 context_compactions 第一次有人读（此前它只写不读，是设计——审计流）。
// 刻意不回 before_json / after_json 那两份全文：单行可达 2 MiB，而界面上那两个体积取自
// len_before / len_after。那两份是**按内容截过断**的快照（compaction.clampedMessagesJSON），
// 摆进「压缩前后对比」等于放一份看着像原文其实残缺的东西 —— 逐条原文一律走 context-folded，
// 那一支读的是 messages 现值，才是真原文。
func (h *WorkerQueryHandler) contextCompactions(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	h.owner.mustOwnedSession(c, w, sid)
	rows, err := h.owner.conversations.ListCompactions(sid, c.QInt("limit", 0))
	if err != nil {
		rethrow(err, "列出压缩记录失败")
		return nil
	}
	arr := jsonx.NewArray()
	for _, r := range rows {
		o := jsonx.NewObject()
		o.Put("id", r.ID)
		o.Put("target", r.Target)
		o.Put("mode", r.Mode)
		o.Put("round", r.Round)
		// runId：画布那一路才有的归属（自动路径为空）。展开明细要说清「哪一次执行压的」，
		// 否则同一会话里节点压缩与阶梯压缩的记录长得一模一样。
		o.Put("runId", r.RunID)
		o.Put("acted", r.Acted)
		o.Put("blocked", r.Blocked)
		o.Put("blockedText", compactBlockedText[r.Blocked])
		o.Put("reason", r.Reason)
		o.Put("estBefore", r.EstBefore)
		o.Put("estAfter", r.EstAfter)
		o.Put("threshold", r.Threshold)
		o.Put("lenBefore", r.LenBefore)
		o.Put("lenAfter", r.LenAfter)
		o.Put("ratio", r.Ratio)
		// params：这一次**真正生效**的那份参数快照（预算/触发比例/头部保护…，含节点级覆盖）。
		// 复盘「为什么这一次压成这样」问的就是它；没有它，翻到一条压坏了的记录也不知道当时
		// 是哪颗旋钮拧到了哪里。列表那一读本来就带着这列（compactionLightCols），只是没往下发。
		o.Put("params", r.ParamsJSON)
		// 只给条数，不给名单：名单在本接口里逐行重复一遍没有读者，
		// 而「这一条属于哪一次」由 context-folded 那侧带着 compactionId 出来，一次配对。
		o.Put("folded", len(r.FoldedIDs()))
		o.Put("createdAt", r.CreatedAt)
		arr.Add(o)
	}
	out := jsonx.NewObject()
	out.Put("sessionId", sid)
	out.Put("items", arr)
	c.Ok(out)
	return nil
}

// contextFolded 列出这个会话当前已移出模型上下文的行（带未截断原文），每行标出它属于哪一次压缩。
//
// 与 context-usage 的分工：那一支按秒轮询，所以它只带一个计数（outOfContext）；
// 这一支只在弹窗打开时读一次，所以敢把整段原文带回来 —— 人要看清被移走的是什么才敢放回。
//
// 归属只用来分组，读不出来不报错：v16 之前的存量审计行没有名单那一列，
// 那些行在这里统一落「未记名单」，而不是让弹窗因为一份补不回来的历史名单整体失败。
func (h *WorkerQueryHandler) contextFolded(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	h.owner.mustOwnedSession(c, w, sid)
	rows, err := h.owner.conversations.ListOutOfContext(sid)
	if err != nil {
		rethrow(err, "列出已移出的消息失败")
		return nil
	}
	// 新→旧，一条只认第一次遇到的名单：同一行可能被 A 折掉、被放回、又被 B 折掉，
	// 现在这个 in_context=0 是**最近那一次**造成的，标到 A 头上就是撒谎。
	comps, _ := h.owner.conversations.ListCompactions(sid, 0)
	claim := make(map[string]string, len(rows))
	for _, cp := range comps {
		if !cp.Acted {
			continue
		}
		for _, id := range cp.FoldedIDs() {
			if _, ok := claim[id]; !ok {
				claim[id] = cp.ID
			}
		}
	}
	arr := jsonx.NewArray()
	tokens := 0
	for _, m := range rows {
		o := m.ToJSON()
		o.Put("compactionId", claim[m.ID])
		arr.Add(o)
		tokens += m.Tokens
	}
	out := jsonx.NewObject()
	out.Put("sessionId", sid)
	out.Put("count", len(rows))
	// 这一列的量是「放回它们之后上下文会大多少」的唯一依据，不给出来的话
	// 「全部恢复」就是一次不知道代价的按钮。
	out.Put("tokens", tokens)
	out.Put("unattributed", len(rows)-len(claim))
	out.Put("items", arr)
	c.Ok(out)
	return nil
}

// restoreBlockedText 「放回」那一次一条都没改到的原因。与 compactBlockedText 分家：
// 那一张表说的是「为什么没压」，套在这里会说出反方向的话。
var restoreBlockedText = map[string]string{
	"nothing_to_restore": "这个会话没有已移出上下文的记录",
	"already_in_context": "点名的那几条本来就都还在上下文里，一条都没改",
}

// contextRestore 把被手动压缩移出的行放回上下文，并同批重算读数。
//
// 与 compact-now 共用三道闸、同一个理由：先校验 sessionId 归属（它来自请求体），
// 本轮还在跑就拒绝（中途改 in_context 会让「本轮发了什么」与「库里剩什么」分叉），
// 以及 agent 不实现这个能力时明确报错而不是当成「放完了」。
//
// ids 为空 = 放回这个会话当前全部已移出的行（前端那个「全部恢复」）。
func (h *WorkerQueryHandler) contextRestore(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	s := h.owner.mustOwnedSession(c, w, sid)
	if h.owner.cancels.Busy(sid) || h.owner.cancels.Busy(w.ID) {
		rethrow(common.ErrConflict("本轮仍在运行，等这一轮结束后再放回"), "本轮仍在运行")
	}
	restorer, ok := h.owner.agent.(agentsvc.ManualRestorer)
	if !ok {
		rethrow(common.ErrInternal("当前 agent 实现不支持放回上下文", nil), "放回上下文不可用")
	}
	arr := c.Arr("ids")
	ids := make([]string, 0, arr.Size())
	for i := 0; i < arr.Size(); i++ {
		if v := arr.Str(i); v != "" {
			ids = append(ids, v)
		}
	}
	res, err := restorer.RestoreContextRows(h.owner.compactRequest(w, s), ids)
	if err != nil {
		rethrow(err, "放回上下文失败")
		return nil
	}
	out := jsonx.NewObject()
	out.Put("sessionId", sid)
	out.Put("requested", res.Requested)
	out.Put("restored", res.Restored)
	out.Put("kept", res.Kept)
	out.Put("blocked", res.Blocked)
	out.Put("blockedText", restoreBlockedTextOf(res))
	out.Put("estBefore", res.EstBefore)
	out.Put("estAfter", res.EstAfter)
	out.Put("readingUpdated", res.ReadingUpdated)
	c.Ok(out)
	return nil
}

// restoreBlockedTextOf 这一次放回的人话交代，口径与 compactBlockedTextOf 一致：
// 未知取值原样带出，不翻译成成功也不翻译成失败。
func restoreBlockedTextOf(res *agentsvc.ManualRestoreResult) string {
	if res.Restored > 0 {
		return ""
	}
	if t := restoreBlockedText[res.Blocked]; t != "" {
		return t
	}
	return res.Blocked
}
