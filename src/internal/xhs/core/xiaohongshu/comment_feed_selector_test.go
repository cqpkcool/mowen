package xiaohongshu

import (
	"os"
	"strings"
	"testing"
)

// rod 的 Page.Element 底层是 querySelector，只认 CSS 选择器；Puppeteer 风格的
// text/删除 会让整条选择器抛 SyntaxError，导致「删除评论」永远点不到（循环删除
// 每轮 0 成功）。这里钉死源码里不得再出现这种选择器，并保留 JS 标记式定位。
func TestDeleteCommentUsesCSSSelectorsOnly(t *testing.T) {
	src, err := os.ReadFile("comment_feed.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, banned := range []string{"text/删除", "text/确认", "text/确定"} {
		if strings.Contains(s, banned) {
			t.Errorf("comment_feed.go 不得使用 rod 不支持的 Puppeteer 选择器 %q", banned)
		}
	}
	for _, required := range []string{
		"func markVisibleTextElement(",
		"func waitVisibleTextElement(",
		"data-mowen-del-menu",
		"data-mowen-del-confirm",
		`[class*="foot-btn"]`, // 真实确认按钮是 div.foot-btn.strong，不是 button
	} {
		if !strings.Contains(s, required) {
			t.Errorf("comment_feed.go 缺少删除链路的必备实现 %q", required)
		}
	}
}
