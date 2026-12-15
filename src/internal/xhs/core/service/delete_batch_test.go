package service

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// 并发围栏（2026-11-22 用户要求「开个线程同时删」，随后要求「开几个 page 由节点配置，默认 5」）：
// N 路独立浏览器，worker pool 按下标写回结果。
// 绝不能回退到「一个 browser 多 page 并发」——实测共享 CDP websocket 会让
// 部分页签永久 hang，且 ctx 取消拦不住已挂起的 Runtime.evaluate，整批卡死十分钟。
func TestStatic_BatchDeleteUsesConcurrentBrowsers(t *testing.T) {
	src, err := os.ReadFile("service.go")
	if err != nil {
		t.Fatalf("读取 service.go 失败: %v", err)
	}
	s := string(src)
	for _, frag := range []string{
		`resolveConcurrency`,
		`DefaultDeleteConcurrency`,
		`MaxDeleteConcurrency`,
		`sync.WaitGroup`,
		`jobs := make(chan int)`,
		`out[i] = OneFeedClean{`,
		`launch := func()`, // 每路独立 browser
		`b, p := launch()`,
		`feedCleanOutcome`,
		`batchDelLog.Infof("并发批删启动`,
		`perFeedTimeout`,
		`context.WithTimeout(ctx, perFeedTimeout)`,
		`time.After(perFeedTimeout)`,                   // 外层 select 才能强制跳过卡住的 CDP 调用
		`b.Close()`,                                    // 超时强杀浏览器回收
		`action = xiaohongshu.NewCommentFeedAction(p)`, // 重建后重绑 action
		// 每篇独立的已删评论账本：补跑时防止对同一条评论重复下手
		`AlreadyDeletedIDs []string`,
		`perFeedCfg := config`,
		`perFeedCfg.AlreadyDeletedIDs = f.AlreadyDeletedIDs`,
		`myID, myName, perFeedCfg)`,
	} {
		if !strings.Contains(s, frag) {
			t.Fatalf("静态围栏失败：缺少 %q", frag)
		}
	}
	for _, bad := range []string{
		`out = append(out, OneFeedClean{`,                       // 顺序 append 会随完成顺序乱序
		`pages := make([]*rod.Page, 0, workers)`,                // 共享单 browser 多 page 并发，已证伪
		`timedOut := feedCtx.Err() == context.DeadlineExceeded`, // 同步等结果时超时检查永远走不到
		// 并发路径里直接传共享 config 会丢掉逐篇的已删账本
		`DeleteMyCommentsInPlace(feedCtx, f.FeedID, f.XsecToken, myID, myName, config)`,
	} {
		if strings.Contains(s, bad) {
			t.Fatalf("检测到已证伪的并发实现回退：%q", bad)
		}
	}
}

// 用户裁定：并发路数由节点配置，默认 5 个 page，可配 1~10；填 1 退回顺序。
func TestResolveConcurrency(t *testing.T) {
	cases := []struct {
		name   string
		feeds  int
		want   int
		expect int
	}{
		{"空列表", 0, 0, 1},
		{"只有一篇", 1, 0, 1},
		{"两篇不超发", 2, 0, 2},
		{"默认五路", 10, 0, 5},
		{"填 1 退回顺序", 10, 1, 1},
		{"节点配 3 路", 10, 3, 3},
		{"节点配 8 路", 10, 8, 8},
		{"超过上限压到 10", 10, 99, 10},
		{"负数按默认", 10, -3, 5},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := resolveConcurrency(c.feeds, c.want); got != c.expect {
				t.Fatalf("feeds=%d want=%d：期望 %d，实际 %d", c.feeds, c.want, c.expect, got)
			}
		})
	}
}

// 并发默认/上限只能有一处真相。上层零输入全量删除若再写死一套数字，
// 节点配的 5 路会被悄悄改回 3 路，界面显示与实际路数还会对不上。
func TestStatic_ConcurrencyDefaultsHaveSingleSource(t *testing.T) {
	svc, err := os.ReadFile("service.go")
	if err != nil {
		t.Fatalf("读取 service.go 失败: %v", err)
	}
	up, err := os.ReadFile("../../delete_my_comments_everywhere.go")
	if err != nil {
		t.Fatalf("读取上层 delete_my_comments_everywhere.go 失败: %v", err)
	}
	for _, re := range []string{`DefaultDeleteConcurrency\s*=\s*5\b`, `MaxDeleteConcurrency\s*=\s*10\b`} {
		if !regexp.MustCompile(re).Match(svc) {
			t.Errorf("并发常量回归：service.go 里找不到 %q（默认 5 路 / 上限 10 路）", re)
		}
	}
	ups := string(up)
	for _, frag := range []string{
		`coresvc.DefaultDeleteConcurrency`,
		`coresvc.MaxDeleteConcurrency`,
	} {
		if !strings.Contains(ups, frag) {
			t.Errorf("上层必须复用 core/service 的并发常量，缺少 %q", frag)
		}
	}
	if regexp.MustCompile(`everywhere(DefaultConcurrency|ConcurrencyCap)\s*=\s*\d`).MatchString(ups) {
		t.Error("上层又在写死并发数字：默认路数会与节点配置漂移")
	}
}
