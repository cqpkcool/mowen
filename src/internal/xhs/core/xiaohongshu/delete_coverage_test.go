package xiaohongshu

import (
	"os"
	"strings"
	"testing"
)

// P0 围栏（2026-11-22 用户裁定）：v17「首屏 1 轮没命中就收尾」被真实截图诊断证实漏删
// —— 状态树首屏只有 10 条一级评论，滚 2 轮 20 条、滚 5 轮 30 条，1 轮收工等于
// 第 11 条之后的评论永远没被检查。现在必须以「已加载评论数不再增长 / 到底」收尾。
//
// 同时：状态树加载失败（导航 34s、0|0|0）以前被静默当成「没有自己的评论」，
// 现在必须重试并最终返回明确 error，不许伪装成 0 条。
func TestStatic_CommentCoverageAndLoadFailure(t *testing.T) {
	src, err := os.ReadFile("delete_in_place.go")
	if err != nil {
		t.Fatalf("读取 delete_in_place.go 失败: %v", err)
	}
	s := string(src)
	for _, frag := range []string{
		`MaxStagnantRounds`,       // 新的收尾阈值：评论数连续不增长
		`countComments`,           // 递归统计已加载评论数（含楼中楼）
		`maxSeenComments`,         // 只记峰值，删除导致总数下降不算停滞
		`stagnantRounds`,          // 连续不增长轮数
		`loadCommentRefs`,         // 带重试的状态树读取
		`评论数据加载失败`,                // 失败必须如实报错
		`detailReadAttempts`,      // 不能只读一次就判 0 条
		`return res, fmt.Errorf(`, // 加载失败要带 error 返回（已删数不丢）
		`checkEndContainer(page)`, // 到底标记仍作为 Done 依据
		// 2026-11-22 追加：没删净绝不许结束。收尾前必须复核「自己的评论是否归零」，
		// 任何提前退出路径都要再验一次，验证不过一律带 error 返回。
		`remainingCommentRefs`,
		`verifyNoMyCommentsLeft`,
		`deletedIDs`,
		`res.Remaining = left`,
		`if left > 0 || res.Failed > 0 || !cleanStable {`,
		`该篇未删净：`,
	} {
		if !strings.Contains(s, frag) {
			t.Fatalf("静态围栏失败：缺少 %q", frag)
		}
	}
	for _, bad := range []string{
		`zeroLimit := cfg.MaxEmptyRounds`,
		`zeroLimit = 1`,
		`if detail, derr := detailAction.extractFeedDetail(page, feedID); derr == nil`,
		`连续%d轮未发现自己的评论`,
		`page.MustNavigate(url)`,    // Must 失败是 panic，retry 接不住
		`res.Done = res.EndReached`, // 只看 THE END 标记就判完成，删没删净根本没验
	} {
		if strings.Contains(s, bad) {
			t.Fatalf("检测到已推翻的旧逻辑回退：%q", bad)
		}
	}

	// 并发页签下无界 WaitLoad 会让整批卡死十分钟，必须有界。
	ready, err := os.ReadFile("page_ready.go")
	if err != nil {
		t.Fatalf("读取 page_ready.go 失败: %v", err)
	}
	rs := string(ready)
	if !strings.Contains(rs, `Timeout(feedReadyTimeout).WaitLoad`) {
		t.Fatal("详情页 load 等待必须有界（Timeout + WaitLoad）")
	}
	if strings.Contains(rs, `page.MustWaitLoad()`) {
		t.Fatal("检测到无界 MustWaitLoad 回退")
	}
}

// 2026-11-22 真实账号围栏：站点会给同一 page 连续打开的第二篇以后的笔记返回
// 一个 __INITIAL_STATE__ 存在、note.noteDetailMap 却消失的壳，评论仍渲染在 DOM。
// 主循环和终检都必须同口径走 DOM 兜底，不能把看得见的自己的评论整篇跳过。
// 另外单篇超时撞上 rod Must* 会 panic，必须在并发 worker 里隔离，不能带崩进程。
func TestStatic_DOMFallbackAndPanicGuard(t *testing.T) {
	src, err := os.ReadFile("delete_in_place.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		`readCommentRefsFromDOM`,
		`domCommentRef`,
		`状态树未就绪，改用 DOM 读取`,
		`终检状态树不可用，改用 DOM 复核`,
		// 2026-11-23 真实账号围栏：状态树只留首屏 10 条，滚进 DOM 的楼中楼
		// 回复不在状态树里。主循环和终检都必须状态树+DOM 取并集，评论数取
		// 两者最大值，否则「首屏没有我的评论」会被误判成删净、4 轮就收尾。
		`mergeCommentRefs`,
		`if domCount > loaded {`,
	} {
		if !strings.Contains(string(src), frag) {
			t.Fatalf("DOM 兜底围栏失败：缺少 %q", frag)
		}
	}
	svc, err := os.ReadFile("../service/service.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		`safeDeleteInPlace`,
		`recover()`,
		`单篇处理内部异常已隔离`,
	} {
		if !strings.Contains(string(svc), frag) {
			t.Fatalf("单篇 panic 隔离围栏失败：缺少 %q", frag)
		}
	}
	feed, err := os.ReadFile("feed_detail.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(feed), "page.MustEval(") {
		t.Fatal("详情页滚动路径不该再出现 page.MustEval（超时会 panic 带崩批删进程）")
	}
	for _, frag := range []string{
		`ErrRateLimited`, `error_code=300013`, `Too many requests`,
	} {
		if !strings.Contains(string(feed), frag) {
			t.Fatalf("风控 300013 识别围栏失败：缺少 %q", frag)
		}
	}
}

func TestCountCommentsIncludesSubComments(t *testing.T) {
	list := []Comment{
		{ID: "a", SubComments: []Comment{{ID: "a1"}, {ID: "a2"}}},
		{ID: "b"},
		{ID: "c", SubComments: []Comment{{ID: "c1"}}},
	}
	if got := countComments(list); got != 6 {
		t.Fatalf("评论总数应含楼中楼：期望 6，实际 %d", got)
	}
	if got := countComments(nil); got != 0 {
		t.Fatalf("空列表应为 0，实际 %d", got)
	}
}

func TestNormalizeStagnantRounds(t *testing.T) {
	if got := (InPlaceDeleteConfig{}).normalize().MaxStagnantRounds; got != 3 {
		t.Fatalf("MaxStagnantRounds 默认应为 3，实际 %d", got)
	}
	if got := (InPlaceDeleteConfig{MaxStagnantRounds: 7}).normalize().MaxStagnantRounds; got != 7 {
		t.Fatalf("显式配置应被保留，实际 %d", got)
	}
}

// 扫码确认后，手机端有时只更新 __INITIAL_STATE__、头部用户入口还没重画。
// WaitForLogin 必须双通道检测，不能只看 DOM 选择器。
func TestStaticWaitForLoginHasStateChannel(t *testing.T) {
	b, err := os.ReadFile("login.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "__INITIAL_STATE__") || !strings.Contains(s, "info.guest") {
		t.Fatal("WaitForLogin 缺少 __INITIAL_STATE__ 登录用户检测通道")
	}
}

// 扫码已成功保存 cookie、账号却被临时风控时，CheckLoginStatus 必须识别风控页并
// 报 ErrRateLimited，绝不能静默当成"未登录"——否则前端门禁无限弹码、删除永不执行。
func TestIsRiskControlPageCaptchaAndLimit(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{`https://www.xiaohongshu.com/website-login/captcha?verifyType=124`, true},
		{`Security Verification`, true},
		{`Requests too frequent. Try again after 1 minute.`, true},
		{`https://www.xiaohongshu.com/explore?error_code=300013`, true},
		{`安全限制`, true},
		{`https://www.xiaohongshu.com/explore 小红书`, false},
	}
	for _, c := range cases {
		if got := isRiskControlPage(c.raw); got != c.want {
			t.Errorf("isRiskControlPage(%q) = %v, want %v", c.raw, got, c.want)
		}
	}
}

// CheckLoginStatus 必须双通道判登录（DOM + __INITIAL_STATE__），且命中风控要抛 ErrRateLimited。
func TestStaticCheckLoginStatusDualChannelAndRisk(t *testing.T) {
	b, err := os.ReadFile("login.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, frag := range []string{
		"isRiskControlPage(lastRisk)",
		"ErrRateLimited",
		"domUser",
		"stateUser",
		"__INITIAL_STATE__",
	} {
		if !strings.Contains(s, frag) {
			t.Fatalf("CheckLoginStatus 双通道/风控判定围栏缺失 %q", frag)
		}
	}
}
