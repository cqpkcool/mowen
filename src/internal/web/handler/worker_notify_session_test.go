package handler

import (
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// notifySessionMessages 必须发一条 session_messages 事件，且带上 workerId + sessionId。
//
// 这条链路修的是「微信自动回复要手动点 worker 刷新才看得到」：微信触发的运行没有客户端
// SSE 生产者，只有这条事件能把「这个会话有新内容」告诉正在观看它的标签页。
// 事件类型名 / 字段名是前后端契约（前端按 type === 'session_messages' 且 sessionId 匹配处理），
// 所以这里连字段一起钉住，改名改值都会红。
func TestNotifySessionMessagesPublishesEvent(t *testing.T) {
	bus := common.NewWebEventBus()
	sub := bus.Subscribe()
	defer bus.Unsubscribe(sub)

	h := &WorkerHandler{events: bus}
	h.notifySessionMessages("w1", "wechat-customer")

	select {
	case ev := <-sub.Ch:
		if ev.Type != common.EventSessionMessages {
			t.Fatalf("事件类型应为 %q，实际 %q", common.EventSessionMessages, ev.Type)
		}
		if ev.WorkerID != "w1" || ev.SessionID != "wechat-customer" {
			t.Fatalf("事件应带 (w1, wechat-customer)，实际 (%q, %q)", ev.WorkerID, ev.SessionID)
		}
	case <-time.After(time.Second):
		t.Fatal("未收到 session_messages 事件")
	}

	// sessionId 为空时不推：前端只按 sessionId 匹配，推了就是纯噪声。
	h.notifySessionMessages("w1", "")
	select {
	case ev := <-sub.Ch:
		t.Fatalf("sessionId 为空时不应推送，实际收到 %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
}

// 事件总线未注入（单测隔离 / 降级场景）时空操作，不得 panic。
func TestNotifySessionMessagesNilBusSafe(t *testing.T) {
	h := &WorkerHandler{}
	h.notifySessionMessages("w1", "wechat-customer")
}
