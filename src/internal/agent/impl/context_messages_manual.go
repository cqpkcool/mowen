package impl

import (
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件是「上下文消息管理」能力（用量面板 → 上下文消息弹窗）的五个动作：
// 编辑原文 / 新增 / 点名软移出 / 彻底删除 / 整表去首尾空白。两条铁律与压缩 / 放回那两路逐字相同（见接口注释）：
//   1. 凡是落库层面动了上下文的组成，读数必须走 refreshManualReading 同一条漏斗换——
//      只改行不动面板，就是「按了没反应」的假按钮；
//   2. 范围永远按 (session_id, in_context=1) 圈定，已移出的行归 RestoreContextRows 那族管。

// msgCtxUsageEstBefore 面板当前那一列的值（回包里的「操作之前」）。
// 与 CompactSessionNow / RestoreContextRows 同一个出处，三个按钮的「之前」才能摆在一起读。
func (a *DefaultAgent) msgCtxUsageEstBefore(sid string) int {
	if usage := a.conversationDao.GetContextUsage(sid); usage != nil {
		return usage.EstBefore
	}
	return 0
}

// EditContextMessage 编辑某条在上下文里的消息原文，tokens 按新原文重算（统一口径 EstimateTokens），
// 并同批重算读数。条数不变，wantKept 就是操作前的 CountContext。
func (a *DefaultAgent) EditContextMessage(req *agentsvc.AgentRequest, id, content string) (*agentsvc.ContextMsgResult, error) {
	if req == nil || req.Worker == nil || req.Session == nil {
		return nil, common.ErrBadRequest("编辑上下文消息的请求不完整：worker / session 缺失")
	}
	if id == "" {
		return nil, common.ErrBadRequest("缺少消息 id")
	}
	sid := req.Session.ID
	res := &agentsvc.ContextMsgResult{EstBefore: a.msgCtxUsageEstBefore(sid)}
	beforeKept := a.conversationDao.CountContext(sid)
	// 改原文前先数一次：改不到了（不存在 / 已移出 / 别的会话）必须如实报，
	// 读数也不许重算——重算会把 sent_tokens 归零，而这次按下什么都没发生。
	n, err := a.conversationDao.UpdateMessageContent(sid, id, content, buildmessage.EstimateTokens(content))
	if err != nil {
		return nil, err
	}
	if n == 0 {
		res.Blocked = "row_not_in_context"
		res.Kept = beforeKept
		return res, nil
	}
	res.Changed = int(n)
	res.Kept = beforeKept
	effCfg := resolveContextConfig(a.config, req.Worker)
	res.EstAfter, res.ReadingUpdated = a.refreshManualReading(req, effCfg, sid, res.Kept)
	return res, nil
}

// AddContextMessage 新增一条自定义消息（不产生聊天气泡展示行——这一族管理的是上下文行，
// 与注入块同形；要「发言」走聊天输入框）。落库成功与否不能信 AppendMessage 的静默契约，
// 用 CountContext 前后差对账，差 1 才算数。
func (a *DefaultAgent) AddContextMessage(req *agentsvc.AgentRequest, role, content string) (*agentsvc.ContextMsgResult, error) {
	if req == nil || req.Worker == nil || req.Session == nil {
		return nil, common.ErrBadRequest("新增上下文消息的请求不完整：worker / session 缺失")
	}
	switch role {
	case "user", "assistant", "system":
	default:
		return nil, common.ErrBadRequest("不支持的消息角色: " + role + "（仅 user / assistant / system）")
	}
	sid := req.Session.ID
	res := &agentsvc.ContextMsgResult{EstBefore: a.msgCtxUsageEstBefore(sid)}
	beforeKept := a.conversationDao.CountContext(sid)
	a.conversationDao.AppendMessage(&daosvc.MessageRow{
		SessionID:  sid,
		Role:       role,
		Content:    content,
		Source:     "manual",
		SourceName: "手工录入",
		InContext:  true,
		Tokens:     buildmessage.EstimateTokens(content),
	})
	if after := a.conversationDao.CountContext(sid); after == beforeKept+1 {
		res.Changed = 1
		res.Kept = after
		effCfg := resolveContextConfig(a.config, req.Worker)
		res.EstAfter, res.ReadingUpdated = a.refreshManualReading(req, effCfg, sid, res.Kept)
	} else {
		// AppendMessage 对「会话父行不存在」是静默跳过：这里必须把静默翻译成看得见的失败。
		res.Blocked = "add_failed"
		res.Kept = beforeKept
		a.dbg.Event(sid, "ctx_msg_add_failed", "role", role, "before", beforeKept, "after", after)
	}
	return res, nil
}

// TrimContextMessages 整表去掉在上下文里的每一行正文**首尾**空白（空格 / 制表 / 换行）。
//
// 与另外四个动作的两处不同，都源自「它按内容判、不点名」：
//   - 没有 ids 参数：判据就是 trim 前后不相等那一条，界面侧那枚按钮的可用态用同一把尺现推，
//     所以点下去要么改到行、要么如实报 nothing_to_trim，不会出现「亮着却按了个空」；
//   - 整行都是空白的**跳过**：把它 trim 成空串等于凭空造出一条空正文行，而那种行的归宿是
//     「清空空正文」那枚的删除口，不是这里。两枚各管一段，界面上一句「有字的行一条都不许动」。
//
// 条数不变（只改 content 与 tokens 两列），wantKept 就是动手前的 CountContext，与编辑那一路同形。
func (a *DefaultAgent) TrimContextMessages(req *agentsvc.AgentRequest) (*agentsvc.ContextMsgResult, error) {
	if req == nil || req.Worker == nil || req.Session == nil {
		return nil, common.ErrBadRequest("去掉首尾空白的请求不完整：worker / session 缺失")
	}
	sid := req.Session.ID
	res := &agentsvc.ContextMsgResult{EstBefore: a.msgCtxUsageEstBefore(sid)}
	beforeKept := a.conversationDao.CountContext(sid)
	rows, err := a.conversationDao.ListInContextRows(sid)
	if err != nil {
		return nil, err
	}
	changed := 0
	for _, m := range rows {
		if m == nil {
			continue
		}
		trimmed := strings.TrimSpace(m.Content)
		if trimmed == m.Content || trimmed == "" {
			continue
		}
		n, err := a.conversationDao.UpdateMessageContent(sid, m.ID, trimmed, buildmessage.EstimateTokens(trimmed))
		if err != nil {
			return nil, err
		}
		changed += int(n)
	}
	if changed == 0 {
		// 一条都没得去：不许重算读数（重算会把 provider 的 sent_tokens 归零，而这次按下什么都没发生）。
		res.Blocked = "nothing_to_trim"
		res.Kept = beforeKept
		return res, nil
	}
	res.Changed = changed
	res.Kept = beforeKept
	effCfg := resolveContextConfig(a.config, req.Worker)
	res.EstAfter, res.ReadingUpdated = a.refreshManualReading(req, effCfg, sid, res.Kept)
	return res, nil
}

// RemoveContextRows 把点名的那几条软移出上下文（in_context 1→0，行不删，可放回）。
// 与 RestoreContextRows 互为逆操作：同一把尺（CountContext 在动手前读）、同一个读数漏斗。
func (a *DefaultAgent) RemoveContextRows(req *agentsvc.AgentRequest, ids []string) (*agentsvc.ContextMsgResult, error) {
	if req == nil || req.Worker == nil || req.Session == nil {
		return nil, common.ErrBadRequest("移出上下文的请求不完整：worker / session 缺失")
	}
	if len(ids) == 0 {
		return nil, common.ErrBadRequest("缺少要移出的消息 id")
	}
	sid := req.Session.ID
	res := &agentsvc.ContextMsgResult{EstBefore: a.msgCtxUsageEstBefore(sid)}
	beforeKept := a.conversationDao.CountContext(sid)
	n, err := a.conversationDao.FoldOutOfContext(sid, ids)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		// 点名的行一条都不在上下文里（已移出 / 属别的会话 / 已删除）：如实报。
		res.Blocked = "row_not_in_context"
		res.Kept = beforeKept
		return res, nil
	}
	res.Changed = n
	res.Kept = beforeKept - n
	effCfg := resolveContextConfig(a.config, req.Worker)
	res.EstAfter, res.ReadingUpdated = a.refreshManualReading(req, effCfg, sid, res.Kept)
	return res, nil
}

// DeleteContextRows 彻底删除点名的那些在上下文里的消息行（真 DELETE）。界面侧负责二次确认
// （两段式 + confirm=true）；服务端只负责「删没删到」如实报 + 读数同批换。
// 单条与多选同一个口子：Changed 是真正删到的行数，一条都没删到（含重复删）时报 row_not_in_context。
func (a *DefaultAgent) DeleteContextRows(req *agentsvc.AgentRequest, ids []string) (*agentsvc.ContextMsgResult, error) {
	if req == nil || req.Worker == nil || req.Session == nil {
		return nil, common.ErrBadRequest("删除上下文消息的请求不完整：worker / session 缺失")
	}
	if len(ids) == 0 {
		return nil, common.ErrBadRequest("缺少消息 id")
	}
	sid := req.Session.ID
	res := &agentsvc.ContextMsgResult{EstBefore: a.msgCtxUsageEstBefore(sid)}
	beforeKept := a.conversationDao.CountContext(sid)
	n, err := a.conversationDao.DeleteMessagesHard(sid, ids)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		res.Blocked = "row_not_in_context"
		res.Kept = beforeKept
		return res, nil
	}
	res.Changed = n
	res.Kept = beforeKept - n
	effCfg := resolveContextConfig(a.config, req.Worker)
	res.EstAfter, res.ReadingUpdated = a.refreshManualReading(req, effCfg, sid, res.Kept)
	return res, nil
}
