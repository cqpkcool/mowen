// Package wechat 微信 1:1 自动回复的接入层：进程内 Go 包，对外只暴露一组 services.Tool。
//
// 设计原则（呼应「不想依赖第三方程序」）：
//   - companion 直接做进 mowen 进程内，不另起进程、不做 MCP 子进程；
//   - 截屏/键鼠走 Windows 自带 DLL（纯 Go syscall，无需 CGO）；
//   - OCR 走系统自带的 powershell.exe + WinRT Windows.Media.Ocr（非第三方）；
//   - 用「接口(Client) + 实现(impl) + 工厂(factory) + 独立包」结构，未来换实现只改工厂。
//
// 当前实现两种 Client：
//   - windowsCompanion：Windows 桌面机，截屏+OCR+UI 自动化（build tag windows）；
//   - mockClient：内存假数据，供单测 / dry-run / 非 Windows 平台。
package wechat

import "time"

// Message 一条微信消息（来自 companion 的 OCR / 桥接解析结果）。
type Message struct {
	// ID 去重键（peerID + ts + contentHash），adapter 据此幂等记账。
	ID string
	// PeerID 客户标识（1:1 会话，对应微信的会话/联系人 id）。
	PeerID string
	// PeerName 客户昵称（展示用）。
	PeerName string
	// Content 消息正文。
	Content string
	// TS 毫秒时间戳。
	TS int64
	// IsGroup 是否群消息（v1 仅处理 1:1，群消息必跳过）。
	IsGroup bool
}

// Config companion 运行配置（由 ai.wechat.* 注入）。
type Config struct {
	// Enabled 总开关（adapter 是否启动轮询）。
	Enabled bool
	// Mode windows / mock。
	Mode string
	// PollIntervalMs 轮询间隔（毫秒），即周期截屏频率。
	PollIntervalMs int
	// DryRun true=只填输入框不真正按发送键（灰度护栏）。
	DryRun bool
	// MaxHistory 单客户会话上下文条数。
	MaxHistory int
	// AutoSend false=只生成回复不发送（wechat_send_message 不真正发送）。
	AutoSend bool
	// TargetWorkerId 承接回复的 worker id（留空则使用默认的 wechat-reply 画布 worker）。
	TargetWorkerId string
}

// withDefaults 补默认值（缺失项回落），避免调用方逐项判空。
func (c Config) withDefaults() Config {
	if c.PollIntervalMs <= 0 {
		c.PollIntervalMs = 3000
	}
	if c.MaxHistory <= 0 {
		c.MaxHistory = 10
	}
	if c.Mode == "" {
		c.Mode = "mock"
	}
	return c
}

// Client 微信接入层契约：进程内的 companion（截屏+OCR+UI）或测试用 mock。
type Client interface {
	// Status 微信是否就绪/已登录；未就绪时 adapter 跳过本轮。
	Status() (ready bool, detail string, err error)
	// ReadNew 拉取自 sinceTS（毫秒）以来的 1:1 新消息（已去重，"仅客户发言"触发）。
	ReadNew(sinceTS int64) ([]Message, error)
	// Send 切到会话、填框、发送（受 DryRun / AutoSend 影响）。
	Send(peerID, text string) error
	// History 返回某会话最近 n 条上下文（含双向）。
	History(peerID string, n int) ([]Message, error)
}

// now 暴露为函数变量，便于测试回拨时间（mock 内用真实时间即可，这里仅统一口径）。
var now = time.Now
