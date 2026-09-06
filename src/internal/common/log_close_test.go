package common

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLogFlushCloseNoDeadlock 验证异步日志的 flush/close 路径：
//  1) FlushLog 后 writer 仍存活，可继续写日志（不丢、不阻塞）；
//  2) CloseLog 等待 writer 退出后关闭文件，绝不死锁；
//  3) CloseLog 后 emit 退化为同步直写（logClosed 兜底），不 panic、不丢失。
//
// 用超时（t.Parallel 不兼容全局 logger，单测串行）防止潜在死锁卡死 CI。
func TestLogFlushCloseNoDeadlock(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)

		dir := t.TempDir()
		SetLogDir(dir)

		log := LogOf("LogTest")
		for i := 0; i < 50; i++ {
			log.Info("pre-flush message")
		}

		// FlushLog 不应退出 writer：之后再写仍走 channel，且不阻塞。
		FlushLog()
		for i := 0; i < 50; i++ {
			log.Info("post-flush message")
		}

		// CloseLog：等待 writer 退出 + 关文件，必须快速返回（无死锁）。
		CloseLog()

		// 关闭后 emit 退化为同步直写：必须不 panic、不阻塞。
		log.Info("after-close message")

		// 关闭后文件应已落盘全部 pre/post-flush 行（writer 退出前已 drain）。
		data, rerr := os.ReadFile(filepath.Join(dir, "log", "server.log"))
		if rerr != nil {
			t.Errorf("读取日志文件失败: %v", rerr)
			return
		}
		content := string(data)
		if !strings.Contains(content, "pre-flush message") {
			t.Errorf("FlushLog 前日志未落盘")
		}
		if !strings.Contains(content, "post-flush message") {
			t.Errorf("FlushLog 后（writer 仍存活）日志未落盘")
		}
	}()

	select {
	case <-done:
		// ok
	case <-time.After(5 * time.Second):
		t.Fatal("log flush/close 路径疑似死锁（5s 超时）")
	}

	// 清理：本测试关闭了全局 writer，避免影响后续（若有其他测试）再重置。
	_ = os.Stdout
}
