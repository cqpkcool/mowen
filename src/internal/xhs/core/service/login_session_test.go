package service

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoginSessionsPendingLifecycle(t *testing.T) {
	var l loginSessions
	if l.Pending() {
		t.Fatal("初始不应有待扫码会话")
	}

	canceled := false
	seq1 := l.start(func() { canceled = true })
	if !l.Pending() {
		t.Fatal("start 后必须标记待扫码，CheckLoginStatus 才能短路")
	}

	// 开新会话会取消旧会话；旧会话 finish 不能把新会话的登记清掉。
	seq2 := l.start(func() {})
	if !canceled {
		t.Fatal("新会话应取消旧会话")
	}
	l.finish(seq1)
	if !l.Pending() {
		t.Fatal("旧会话 finish 不应清掉新会话的 pending")
	}

	l.finish(seq2)
	if l.Pending() {
		t.Fatal("最后一个会话结束后 pending 必须清零")
	}
}

// 回归围栏：扫码期间 CheckLoginStatus 绝不能开浏览器。
// 实测前端每 3 秒轮询一次登录态时，第二个浏览器访问 explore 会让二维码
// 6~8 秒内失效（页面「二维码已过期」，qrcode/userinfo 返回 930012）。
func TestCheckLoginStatusShortCircuitsWhileQrPending(t *testing.T) {
	s := &XiaohongshuService{}
	stopped := make(chan struct{})
	s.logins.start(func() { close(stopped) })

	start := time.Now()
	got, err := s.CheckLoginStatus(context.Background())
	if err != nil {
		t.Fatalf("扫码期间检查登录不应报错: %v", err)
	}
	if got == nil || got.IsLoggedIn {
		t.Fatalf("扫码期间应直接返回未登录，实际 %+v", got)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("扫码期间必须立即返回，不该启动浏览器（耗时 %s）", elapsed)
	}
}

// 静态围栏：短路判断必须放在 newBrowser() 之前，否则仍会 invalidate 二维码。
func TestCheckLoginStatusPendingGuardBeforeBrowser(t *testing.T) {
	b, err := os.ReadFile("service.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	fn := strings.Index(src, "func (s *XiaohongshuService) CheckLoginStatus")
	if fn < 0 {
		t.Fatal("找不到 CheckLoginStatus")
	}
	guard := strings.Index(src[fn:], "s.logins.Pending()")
	nb := strings.Index(src[fn:], "newBrowser()")
	if fn < 0 || guard < 0 || nb < 0 || guard > nb {
		t.Fatal("CheckLoginStatus 中必须在 newBrowser 之前检查 s.logins.Pending()")
	}
}
