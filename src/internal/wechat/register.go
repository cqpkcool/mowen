package wechat

import tsvc "github.com/mowen/mowen-go/src/internal/tool/services"

// Register 把 3 个微信工具注册进 "wechat" 分组（进程内，零外部依赖）。
// 工具名：wechat_read_messages / wechat_send_message / wechat_get_history。
func Register(reg tsvc.ToolRegistry, cli Client) {
	if reg == nil || cli == nil {
		return
	}
	reg.Register(NewReadTool(cli))
	reg.Register(NewSendTool(cli))
	reg.Register(NewHistoryTool(cli))
}
