package wechat

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// NewReadTool 构造 wechat_read_messages 工具：读取微信里自某时间戳以来的 1:1 客户新消息。
func NewReadTool(cli Client) services.Tool {
	return &readTool{
		BaseTool: services.NewBaseTool(
			"wechat_read_messages",
			"读取微信里自某时间戳以来的 1:1 客户新消息（已去重，仅对方发言触发）。"+
				"返回消息数组，每条含 peer_id / peer_name / content / ts。用于了解客户最新诉求。",
			true, "wechat",
			services.Schema(services.Obj(
				"since_ts", services.Num("只返回该毫秒时间戳之后的消息；不传或 0 表示尽可能取最近的未读"),
				"limit", services.Num("最多返回多少条，默认 20"),
			)),
		),
		cli: cli,
	}
}

type readTool struct {
	*services.BaseTool
	cli Client
}

func (t *readTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	since := int64(args.Int("since_ts"))
	limit := args.IntOr("limit", 20)
	msgs, err := t.cli.ReadNew(since)
	if err != nil {
		return "读取微信消息失败: " + err.Error(), nil
	}
	if limit > 0 && len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	arr := jsonx.NewArray()
	for _, m := range msgs {
		arr.Add(jsonx.NewObject().
			Put("id", m.ID).
			Put("peer_id", m.PeerID).
			Put("peer_name", m.PeerName).
			Put("content", m.Content).
			Put("ts", m.TS).
			Put("is_group", m.IsGroup))
	}
	return arr.String(), nil
}

// NewSendTool 构造 wechat_send_message 工具：把回复填框并发送（受 DryRun / AutoSend 影响）。
//
// 模型在画布内自主调用本工具完成发送；peer_id 由 adapter 注入到 prompt，模型照原样回填。
func NewSendTool(cli Client) services.Tool {
	return &sendTool{
		BaseTool: services.NewBaseTool(
			"wechat_send_message",
			"向指定微信客户发送一条文本回复。参数 peer_id 为 adapter 在提示词中给出的客户标识，"+
				"text 为回复正文。注意：仅在确认回复合规、且已通过安全闸门后才调用本工具。",
			false, "wechat",
			services.Schema(services.Obj(
				"peer_id", services.Str("目标客户标识（peer_id），必须原样使用提示词中给出的那个"),
				"text", services.Str("要发送给客户的回复正文"),
			)),
		),
		cli: cli,
	}
}

type sendTool struct {
	*services.BaseTool
	cli Client
}

func (t *sendTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	peerID := strings.TrimSpace(args.Str("peer_id"))
	text := strings.TrimSpace(args.Str("text"))
	if peerID == "" {
		return "缺少 peer_id，无法确定发给哪位客户", nil
	}
	if text == "" {
		return "缺少 text，没有可发送的内容", nil
	}
	if err := t.cli.Send(peerID, text); err != nil {
		return "发送失败: " + err.Error(), nil
	}
	return fmt.Sprintf("已提交发送（peer=%s）", peerID), nil
}

// NewHistoryTool 构造 wechat_get_history 工具：读取某会话最近 n 条上下文。
func NewHistoryTool(cli Client) services.Tool {
	return &historyTool{
		BaseTool: services.NewBaseTool(
			"wechat_get_history",
			"读取某微信客户最近 n 条会话上下文（含历史回复），用于让模型掌握来龙去脉。",
			true, "wechat",
			services.Schema(services.Obj(
				"peer_id", services.Str("目标客户标识（peer_id）"),
				"n", services.Num("最多返回多少条，默认 10"),
			)),
		),
		cli: cli,
	}
}

type historyTool struct {
	*services.BaseTool
	cli Client
}

func (t *historyTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	peerID := strings.TrimSpace(args.Str("peer_id"))
	n := args.IntOr("n", 10)
	if peerID == "" {
		return "缺少 peer_id", nil
	}
	msgs, err := t.cli.History(peerID, n)
	if err != nil {
		return "读取历史失败: " + err.Error(), nil
	}
	arr := jsonx.NewArray()
	for _, m := range msgs {
		arr.Add(jsonx.NewObject().
			Put("peer_id", m.PeerID).
			Put("content", m.Content).
			Put("ts", m.TS))
	}
	return arr.String(), nil
}
