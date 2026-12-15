package impl

// 2026-11-09 现场：一次提炼里浏览器攒出「1 个空白新标签页 + 3 个半截业务页」，
// 每枚停在不同动作上。原来只收空白标签，业务页会一直累积；这里钉住收拢逻辑：
// 明显重复攒出来的同站点非 active 页一起关掉，active 与别的站点一律不动。

import (
	"strings"
	"testing"
)

const duplicateTabsJSON = `{"tabs":[` +
	`{"tabId":"t0","url":"about:blank","title":"新标签页"},` +
	`{"tabId":"t1","url":"https://we.51job.com/pc/search","title":"招聘网_人才网_找工作"},` +
	`{"tabId":"t2","url":"https://we.51job.com/pc/search?keyword=Java","title":"招聘网_人才网_找工作"},` +
	`{"tabId":"t3","url":"https://we.51job.com/pc/search?keyword=Java","title":"【成都招聘，求职】","active":true},` +
	`{"tabId":"t4","url":"https://www.baidu.com/","title":"百度"}]}`

func tabListOut(body string) string {
	return "$ agent-browser --session job51 tab list --json\n" +
		"(cwd=D:\\work, exit=0, 8ms)\n" + body + "\n"
}

func TestDuplicateTabRefs_OnlyRepeatedNonActiveSameSitePages(t *testing.T) {
	const target = "https://we.51job.com/pc/search"
	refs := duplicateTabRefs(tabListOut(duplicateTabsJSON), target)
	if len(refs) != 2 || refs[0] != "t1" || refs[1] != "t2" {
		t.Fatalf("该收的是两枚非 active 的同站点重复页，实得 %v", refs)
	}
	// 两枚标签属正常局面（空白 + 业务页），只清空白，不动业务页。
	two := `{"tabs":[{"tabId":"t0","url":"about:blank"},` +
		`{"tabId":"t1","url":"https://we.51job.com/pc/search","active":true}]}`
	if got := duplicateTabRefs(tabListOut(two), target); len(got) != 0 {
		t.Fatalf("只有两枚标签时不该收业务页：%v", got)
	}
	if got := duplicateTabRefs("not json", target); len(got) != 0 {
		t.Fatalf("解析失败应静默放过：%v", got)
	}
	if got := duplicateTabRefs(tabListOut(duplicateTabsJSON), ""); len(got) != 0 {
		t.Fatalf("目标 URL 为空时不猜、不关：%v", got)
	}
}

func TestCleanupExtraTabs_KeepsSingleBusinessPage(t *testing.T) {
	const target = "https://we.51job.com/pc/search"
	var calls []string
	cleanupExtraTabs("agent-browser --session job51", target, func(c string) (string, error) {
		calls = append(calls, c)
		if strings.HasSuffix(c, " tab list --json") {
			return tabListOut(duplicateTabsJSON), nil
		}
		return "$ " + c + "\n(cwd=D:\\work, exit=0, 2ms)\nok", nil
	})
	joined := strings.Join(calls, " | ")
	// 空白 t0 + 重复业务页 t1/t2，最多收 3 枚；active 的 t3 与别的站点 t4 必须留着。
	for _, want := range []string{"tab close t0", "tab close t1", "tab close t2"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺少 %q：调用序列 %s", want, joined)
		}
	}
	for _, bad := range []string{"tab close t3", "tab close t4"} {
		if strings.Contains(joined, bad) {
			t.Fatalf("不该关 %q：调用序列 %s", bad, joined)
		}
	}
}

func TestBrowserHost_IgnoresBlankAndPort(t *testing.T) {
	for _, blank := range []string{"", "about:blank", "chrome://newtab", "data:text/html,x"} {
		if h := browserHost(blank); h != "" {
			t.Fatalf("%q 不该有业务主机名，得到 %q", blank, h)
		}
	}
	if browserHost("https://WE.51job.com:443/pc/search") != browserHost("we.51job.com") {
		t.Fatal("同主机不同大小写 / 端口应归为同一个站点")
	}
	if browserHost("https://www.baidu.com/") == browserHost("we.51job.com") {
		t.Fatal("不同站点不该混为一谈")
	}
}
