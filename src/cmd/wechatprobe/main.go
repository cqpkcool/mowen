//go:build windows

// wechatprobe 一次性真机自检：验证 windowsCompanion 的「找窗口→截屏→OCR→取客户消息」全链。
// 用法： cd src && go run ./cmd/wechatprobe
//      再加 MOWEN_WECHAT_SHOT_DIR=<dir> 可把截屏落盘，便于肉眼核对截到了什么。
package main

import (
	"fmt"
)

func main() {
	c := newCompanion()

	ready, detail, err := c.Status()
	fmt.Printf("① 微信窗口: ready=%v  detail=%q  err=%v\n", ready, detail, err)
	if !ready {
		fmt.Println("   请确认微信桌面端已登录且主窗口未被隐藏。")
		return
	}

	msgs, err := c.ReadNew(0)
	fmt.Printf("② 读取客户消息: n=%d  err=%v\n", len(msgs), err)
	for _, m := range msgs {
		fmt.Printf("   客户最新消息 = %q\n", m.Content)
	}
	if len(msgs) == 0 {
		fmt.Println("   （无内容：可能当前会话没有对方消息，或都在标题栏/输入框/时间戳被过滤）")
	}

	msgs2, err2 := c.ReadNew(0)
	fmt.Printf("③ 内容去重: n=%d  err=%v  （应为 0，表示同一内容不会重复触发画布）\n", len(msgs2), err2)
}
