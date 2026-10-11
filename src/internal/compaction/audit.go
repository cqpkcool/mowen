package compaction

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// AuditOf 一行压缩审计（context_compactions）的归属与口径，两种 target 共用。
//
// 为什么单独列一个结构：压会话历史与压节点文本是同一判断层的两个入口，审计表必须能横向对答案
// （谁压的、按什么参数、动的是哪份数据）。各写一套字段映射的话，「加一个归属列只改了一侧」
// 就会让两种 target 的口径悄悄分叉。
type AuditOf struct {
	Scope Scope
	// WorkerID 哪个 worker 的会话。取不到时留空（审计列可空，不是缺数据）。
	WorkerID  string
	SessionID string
	Round     int
	// Mode 本次压缩模式：输入那份沿用历史报告的 mode（一次执行只有一个模式）。
	Mode string
	// Effective 本次真正生效的参数快照（节点覆盖后的值，不是全局默认）。
	Effective Effective
}

// row 组装一行审计：target 说明动的是哪份数据，前后两份 JSON 由调用方给出。
//
// fail-open 口径在落库层（DAO）与本层共同成立：这里任何字段取不到都只写空值，绝不报错——
// 审计是增强能力，绝不能因为记不下而放弃压缩或让画布节点失败。
func (of AuditOf) row(target, beforeJSON, afterJSON string, estBefore, estAfter, threshold int, acted bool, blocked, reason string) *daosvc.ContextCompactionRow {
	paramsJSON, _ := json.Marshal(of.Effective)
	return &daosvc.ContextCompactionRow{
		WorkerID:   of.WorkerID,
		SessionID:  of.SessionID,
		RunID:      of.Scope.RunID,
		NodeID:     of.Scope.NodeID,
		Round:      of.Round,
		Target:     target,
		Mode:       of.Mode,
		ParamsJSON: string(paramsJSON),
		BeforeJSON: beforeJSON,
		AfterJSON:  afterJSON,
		LenBefore:  utf8.RuneCountInString(beforeJSON),
		LenAfter:   utf8.RuneCountInString(afterJSON),
		EstBefore:  estBefore,
		EstAfter:   estAfter,
		Threshold:  threshold,
		Acted:      acted,
		Blocked:    blocked,
		Reason:     reason,
	}
}

// historyAuditRow 会话历史那一侧的审计行（target=history，除非 scope 另有声明）。
//
// after 取压缩函数退出时的消息数组：回滚路径下它与 before 相同，配合 acted=0 + blocked
// 就是「试了，但没提交」的完整现场。
func historyAuditRow(in PassInput, rep Report, before, after []model.ChatMessage) *daosvc.ContextCompactionRow {
	target := in.Scope.Target
	if target == "" {
		target = daosvc.CompactTargetHistory
	}
	beforeJSON := clampedMessagesJSON(before)
	afterJSON := clampedMessagesJSON(after)
	of := AuditOf{
		Scope:     in.Scope,
		WorkerID:  in.WorkerID,
		SessionID: in.SessionID,
		Round:     in.Round,
		Mode:      rep.Mode,
		Effective: rep.Effective,
	}
	return of.row(target, beforeJSON, afterJSON, rep.EstBefore, rep.EstAfter, rep.Threshold, rep.Acted, rep.Blocked, rep.Reason)
}

// InputAuditRow 「本轮那份上游投递」一侧的审计行（target=input，前后两份都是纯文本的 JSON 串）。
//
// 走的是节点的 AuditReporter 出口而不是本包的 DAO：节点包刻意不持有 DAO（它只管画布语义），
// 而前后两份内容与水位只有节点知道，于是节点组好整行、交给会话去落
// （见 compaction.AuditReporter 与 loop/services.tracingSession 的转发）。
//
// target 取报告里的那一份（r.Target），不读 of.Scope.Target：报告由 CompactText 组，恒为 input，
// 而 scope 那侧的空 target 在历史路径有「按 history 处理」的语义（见 historyAuditRow）。
// 两处各写一套就会分叉，所以这里只有一个出处。
func InputAuditRow(of AuditOf, r InputReport, before, after string) *daosvc.ContextCompactionRow {
	return of.row(r.Target, jsonString(before), jsonString(after),
		r.EstBefore, r.EstAfter, r.Threshold, r.Acted, r.Blocked, r.Reason)
}

// clampedMessagesJSON 会话消息的审计序列化：走 ChatMessage.ToJSON（与前端展示、消息落库同一份
// 形状），而不是 encoding/json 直编结构体——后者会把 Go 字段名和每条消息的大片空字段一起写进库。
//
// 为什么自带一层守体积：一份 92K token 阈值的历史约 37 万字符，压缩前后各序列化一次就是
// 一次 ~70 万字符的行，而每压一次多一行。提交侧的 messages_compactions 早就为**完全同形状**的
// 两份 JSON 写了体积闸（submit.go 的 usageSnapshot），本表漏了——同一批数据、同一个理由，
// 却只有两处中的一处守住（评审 D-16）。
//
// 三个旋钮（逐条上限、字节上限、折半下界）与体积闸的退路（整段不展开）全部复用提交侧那一份，
// 不在这里立第二套口径。摘要化后是否动过**不需要新列**：clipOne 与 notExpandedMessages 的文案
// 自带「快照已截断，原文 N 字」，读的人从 JSON 本身就知道看的是残缺版本。
func clampedMessagesJSON(msgs []model.ChatMessage) string {
	for chars := entryCap(len(msgs)); ; chars /= 2 {
		// 每轮重新 ToJSON：clipLeafStrings 就地改树，复用上一次的产物会把「已截断」再截一遍。
		arr := jsonx.NewArray()
		for _, m := range msgs {
			arr.Add(m.ToJSON())
		}
		clipLeafStrings(arr, chars)
		s := arr.String()
		if len(s) <= usageJSONByteCap {
			return s
		}
		if chars <= usageEntryFloor {
			return notExpandedMessages(len(msgs)).String()
		}
	}
}

// jsonString 一份审计载荷的 JSON 序列化（字符串与结构体通吃：审计列要求「存进去就能解析」）。
func jsonString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
