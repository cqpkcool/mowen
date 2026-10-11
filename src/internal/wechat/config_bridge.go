package wechat

import "github.com/mowen/mowen-go/src/internal/config"

// ConfigFromService 从配置服务读出微信接入配置。
// 传入全局 ConfigService 得全局默认；传入 worker 的 mergedConfig 得该 worker 的
// 有效配置（worker 覆盖优先，缺失回落全局）——「点启动」时用后者驱动监听。
func ConfigFromService(s config.ConfigService) Config {
	return Config{
		Enabled:        s.WeChatEnabled(),
		Mode:           s.WeChatMode(),
		PollIntervalMs: s.WeChatPollIntervalMs(),
		DryRun:         s.WeChatDryRun(),
		MaxHistory:     s.WeChatMaxHistory(),
		AutoSend:       s.WeChatAutoSend(),
		TargetWorkerId: s.WeChatTargetWorkerId(),
	}
}
