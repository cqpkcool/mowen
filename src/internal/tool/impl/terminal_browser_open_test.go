package impl

import (
	"os"
	"strings"
	"testing"
)

// TestParseBrowserOpen_OnlySinglePlainOpen 红线：只接管「单条纯 open」，
// 复合命令、带管道/重定向/query 的命令一律交回 shell 原样执行。
func TestParseBrowserOpen_OnlySinglePlainOpen(t *testing.T) {
	yes := []struct {
		cmd, prefix, url string
	}{
		{"agent-browser open https://www.51job.com/", "agent-browser", "https://www.51job.com/"},
		{"agent-browser --session job51 --headed open https://www.51job.com/",
			"agent-browser --session job51 --headed", "https://www.51job.com/"},
		{"  agent-browser --session job51 open \"https://www.51job.com/\"  ",
			"agent-browser --session job51", "https://www.51job.com/"},
		{"agent-browser --session job51 --headed open https://www.51job.com/ 2>&1 | more",
			"agent-browser --session job51 --headed", "https://www.51job.com/"},
	}
	for _, c := range yes {
		got, ok := parseBrowserOpen(c.cmd)
		if !ok || got.prefix != c.prefix || got.url != c.url {
			t.Fatalf("%q → %+v,%v；期望 prefix=%q url=%q", c.cmd, got, ok, c.prefix, c.url)
		}
	}
	no := []string{
		"",
		"echo hi",
		"agent-browser --session job51 snapshot -i -c",
		"agent-browser --session job51 open",
		"agent-browser --session job51 open https://x.com/?a=1&b=2",
		`agent-browser --session job51 open https://www.51job.com/ | find "51job"`,
		"agent-browser --session job51 fill @e218 \"Java\" && agent-browser --session job51 click @e187",
		"type extract.js | agent-browser --session job51 eval --stdin",
	}
	for _, c := range no {
		if got, ok := parseBrowserOpen(c); ok {
			t.Fatalf("%q 不该被接管，却解析成 %+v", c, got)
		}
	}
}

func TestSameBrowserURL(t *testing.T) {
	yes := [][2]string{
		{"https://www.51job.com/", "https://www.51job.com/"},
		{"https://www.51job.com/?from=nav", "https://www.51job.com/"},
		{"https://www.51job.com", "www.51job.com"},
		{"HTTPS://WWW.51JOB.COM/", "https://www.51job.com"},
	}
	for _, p := range yes {
		if !sameBrowserURL(p[0], p[1]) {
			t.Fatalf("%q 与 %q 应算同一页", p[0], p[1])
		}
	}
	no := [][2]string{
		{"https://we.51job.com/pc/search?keyword=Java", "https://www.51job.com/"},
		{"https://www.51job.com/pc/search?keyword=Java", "https://www.51job.com/pc/search?keyword=Go"},
		{"about:blank", "https://www.51job.com/"},
	}
	for _, p := range no {
		if sameBrowserURL(p[0], p[1]) {
			t.Fatalf("%q 与 %q 不该算同一页", p[0], p[1])
		}
	}
}

func TestDecideBrowserOpen(t *testing.T) {
	const target = "https://www.51job.com/"
	probe := func(code int, url string) string {
		return "$ agent-browser --session job51 get url\n(cwd=D:\\work, exit=" +
			itoaForTest(code) + ", 84ms)\n" + url
	}
	if d, cur := decideBrowserOpen(target, probe(0, "https://www.51job.com/"), nil); d != browserOpenReuse ||
		cur != "https://www.51job.com/" {
		t.Fatalf("已打开且无报错应复用，得到 d=%v cur=%q", d, cur)
	}
	if d, _ := decideBrowserOpen(target, probe(0, "https://www.baidu.com/"), nil); d != browserOpenDoIt {
		t.Fatalf("当前是别的站点应照常 open（同标签导航），得到 %v", d)
	}
	if d, _ := decideBrowserOpen(target, probe(1, "Browser not launched"), nil); d != browserOpenReopen {
		t.Fatalf("探测报错应关闭重开，得到 %v", d)
	}
	if d, _ := decideBrowserOpen(target, probe(-1, "[超时 6s，进程已被终止]"), nil); d != browserOpenDoIt {
		t.Fatalf("探测超时不能贸然 close（浏览器可能正半启动），得到 %v", d)
	}
	if d, _ := decideBrowserOpen(target, "", os.ErrNotExist); d != browserOpenReopen {
		t.Fatalf("探测起不来应关闭重开，得到 %v", d)
	}
	// 现场真实输出（桌面库 context_archives seq12）：get url 在 daemon 不存在时会
	// auto-launch 一个 about:blank 浏览器。这不能当成「51job 已经打开」。
	realLaunch := "$ agent-browser --session job51 get url\n" +
		"(cwd=D:\\work, exit=0, 447ms)\nabout:blank\n[agent-browser] launched browser"
	if d, _ := decideBrowserOpen(target, realLaunch, nil); d != browserOpenDoIt {
		t.Fatalf("auto-launch 出来的 about:blank 不算目标页，应照常 open，得到 %v", d)
	}
	// 现场真实输出（seq16）：纯 URL 行，落在搜索结果页 ≠ 首页目标。
	realSearch := "$ agent-browser --session job51 get url\n(cwd=D:\\work, exit=0, 136ms)\n" +
		"https://we.51job.com/pc/search?jobArea=090200&keyword=Java&searchType=2"
	if d, _ := decideBrowserOpen(target, realSearch, nil); d != browserOpenDoIt {
		t.Fatalf("搜索结果页不该被当成首页已打开，得到 %v", d)
	}
}

// TestWithBrowserOpenReuse_AlreadyOpenDoesNotOpenAgain 现场回归：
// seq 11 超时后 seq 13 又 open 一次，钩子必须在第二次直接复用。
func TestWithBrowserOpenReuse_AlreadyOpenDoesNotOpenAgain(t *testing.T) {
	t.Setenv("MOWEN_BROWSER_OPEN_REUSE", "")
	const cmd = "agent-browser --session job51 --headed open https://www.51job.com/"
	var calls []string
	run := func(c string) (string, error) {
		calls = append(calls, c)
		if strings.HasSuffix(c, " get url") {
			return "$ " + c + "\n(cwd=D:\\work, exit=0, 84ms)\n✓ 招聘网  https://www.51job.com/", nil
		}
		return "", nil
	}
	baseRun := false
	out, err := withBrowserOpenReuseUsing(cmd, run, func(eff string) (string, error) {
		baseRun = true
		_ = eff
		return "$ " + cmd + "\n(cwd=D:\\work, exit=0, 2ms)\nok", nil
	})
	if err != nil || baseRun {
		t.Fatalf("复用路径不该再执行 open：err=%v baseRun=%v", err, baseRun)
	}
	if !strings.Contains(out, "未重复打开") || strings.Contains(out, "exit=") {
		t.Fatalf("复用输出形状不对（不能带 exit= 免得被验真误判）：%q", out)
	}
	if len(calls) != 1 || !strings.HasSuffix(calls[0], " get url") {
		t.Fatalf("只应跑一次只读探测：%v", calls)
	}
}

// TestWithBrowserOpenReuse_PipedOpenStillReuses 现场 seq 11：命令被 `| more`
// 拖到超时（页面其实已打开）。只要页面健康就必须短路，连那条会卡住的管道都不跑。
func TestWithBrowserOpenReuse_PipedOpenStillReuses(t *testing.T) {
	t.Setenv("MOWEN_BROWSER_OPEN_REUSE", "")
	const cmd = "agent-browser --session job51 --headed open https://www.51job.com/ 2>&1 | more"
	run := func(c string) (string, error) {
		return "$ " + c + "\n(cwd=D:\\work, exit=0, 90ms)\nhttps://www.51job.com/", nil
	}
	baseRun := false
	out, err := withBrowserOpenReuseUsing(cmd, run, func(eff string) (string, error) {
		baseRun = true
		_ = eff
		return "", nil
	})
	if err != nil || baseRun || !strings.Contains(out, "未重复打开") {
		t.Fatalf("带输出管道的 open 也应复用：err=%v baseRun=%v out=%q", err, baseRun, out)
	}
}

// TestWithBrowserOpenReuse_ReopenClosesStaleSessionAndCleansBlankTab
// 「关闭重新打开」：探测报错先 close，重开成功后收掉 Chrome 自带的空白标签。
func TestWithBrowserOpenReuse_ReopenClosesStaleSessionAndCleansBlankTab(t *testing.T) {
	t.Setenv("MOWEN_BROWSER_OPEN_REUSE", "")
	const cmd = "agent-browser --session job51 open https://www.51job.com/"
	var calls []string
	run := func(c string) (string, error) {
		calls = append(calls, c)
		switch {
		case strings.HasSuffix(c, " get url"):
			return "$ " + c + "\n(cwd=D:\\work, exit=1, 12ms)\nBrowser not launched", nil
		case strings.HasSuffix(c, " tab list --json"):
			return "$ " + c + "\n(cwd=D:\\work, exit=0, 9ms)\n" +
				`{"tabs":[{"tabId":"t1","url":"about:blank","title":"新标签页"},` +
				`{"tabId":"t2","url":"https://www.51job.com/","title":"招聘网","active":true}]}`, nil
		default:
			return "$ " + c + "\n(cwd=D:\\work, exit=0, 3ms)\nok", nil
		}
	}
	out, err := withBrowserOpenReuseUsing(cmd, run, func(eff string) (string, error) {
		// 实际执行的命令必须已剥掉 `| more`，否则会被卡到超时。
		if strings.Contains(eff, "| more") || strings.Contains(eff, "| tee") {
			t.Fatalf("实际执行命令不该还带输出管道：%q", eff)
		}
		return "$ " + eff + "\n(cwd=D:\\work, exit=0, 2ms)\n✓ 招聘网  https://www.51job.com/", nil
	})
	if err != nil || !strings.Contains(out, "exit=0") {
		t.Fatalf("原 open 应照常执行：err=%v out=%q", err, out)
	}
	joined := strings.Join(calls, " | ")
	for _, want := range []string{"close", " tab list --json", " tab close t1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺少 %q：调用序列 %s", want, joined)
		}
	}
	if strings.Contains(joined, "tab close t2") {
		t.Fatalf("业务页不能被关掉：%s", joined)
	}
}

// TestWithBrowserOpenReuse_PipedOpenStripsPipeOnActualRun 现场根因回归：
// seq 11 的 `2>&1 | more` 把 open 卡到 180s 超时，模型误以为失败又 open 一次（seq 13）。
// 即便探针判定「当前不是目标页、需照常开」，落到实际执行的命令也必须已剥掉管道，
// 否则同样会卡超时、诱发重复开。
func TestWithBrowserOpenReuse_PipedOpenStripsPipeOnActualRun(t *testing.T) {
	t.Setenv("MOWEN_BROWSER_OPEN_REUSE", "")
	const cmd = "agent-browser --session job51 --headed open https://www.51job.com/ 2>&1 | more"
	var effSeen string
	out, err := withBrowserOpenReuseUsing(cmd, func(c string) (string, error) {
		return "$ " + c + "\n(cwd=D:\\work, exit=0, 84ms)\nhttps://www.baidu.com/", nil
	}, func(eff string) (string, error) {
		effSeen = eff
		if strings.Contains(eff, "| more") || strings.Contains(eff, "| tee") {
			t.Fatalf("实际执行命令不该还带输出管道：%q", eff)
		}
		return "$ " + eff + "\n(cwd=D:\\work, exit=0, 2ms)\n✓ 招聘网  https://www.51job.com/", nil
	})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if effSeen != "agent-browser --session job51 --headed open https://www.51job.com/" {
		t.Fatalf("实际执行命令应是剥掉管道后的形态：%q", effSeen)
	}
	if !strings.Contains(out, "exit=0") {
		t.Fatalf("应正常执行原 open：%q", out)
	}
}

func TestWithBrowserOpenReuse_OtherCommandsUntouched(t *testing.T) {
	t.Setenv("MOWEN_BROWSER_OPEN_REUSE", "")
	run := func(c string) (string, error) {
		t.Fatalf("非 open 命令不该触发任何辅助调用：%q", c)
		return "", nil
	}
	for _, c := range []string{"echo hi", "agent-browser --session job51 snapshot -i -c"} {
		base := 0
		_, _ = withBrowserOpenReuseUsing(c, run, func(eff string) (string, error) {
			base++
			_ = eff
			return "ok", nil
		})
		if base != 1 {
			t.Fatalf("%q 应原样执行一次", c)
		}
	}
}

func TestWithBrowserOpenReuse_EnvSwitchOff(t *testing.T) {
	t.Setenv("MOWEN_BROWSER_OPEN_REUSE", "0")
	run := func(c string) (string, error) {
		t.Fatalf("开关关闭后不该有辅助调用：%q", c)
		return "", nil
	}
	base := 0
	_, _ = withBrowserOpenReuseUsing("agent-browser open https://www.51job.com/", run,
		func(eff string) (string, error) { base++; _ = eff; return "ok", nil })
	if base != 1 {
		t.Fatal("开关关闭后应直接执行原命令")
	}
}

func TestBlankTabRefs(t *testing.T) {
	body := `{"success":true,"data":{"tabs":[` +
		`{"tabId":"t1","url":"about:blank","title":"新标签页"},` +
		`{"tabId":"t2","url":"https://www.51job.com/","title":"招聘网","active":true}]}}`
	got := blankTabRefs("$ agent-browser tab list --json\n(cwd=D:\\work, exit=0, 8ms)\n" + body + "\n")
	if len(got) != 1 || got[0] != "t1" {
		t.Fatalf("应只挑出空白标签 t1：%v", got)
	}
	activeBlank := `{"tabs":[` +
		`{"tabId":"t1","url":"about:blank","active":true},` +
		`{"tabId":"t2","url":"https://www.51job.com/"}]}`
	if r := blankTabRefs(activeBlank); len(r) != 0 {
		t.Fatalf("active 标签即使是空白也不能关（会话绑在它上面）：%v", r)
	}
	only := `{"tabs":[{"tabId":"t1","url":"about:blank"}]}`
	if r := blankTabRefs(only); len(r) != 0 {
		t.Fatalf("只有一枚空白页时不能关（关掉浏览器就退了）：%v", r)
	}
	if r := blankTabRefs("not json at all"); len(r) != 0 {
		t.Fatalf("解析失败应静默放过：%v", r)
	}
}

// itoaForTest 避免测试里再引入一个和生产同名的辅助函数。
func itoaForTest(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}
