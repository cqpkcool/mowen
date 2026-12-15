package impl

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 【红线】agent-browser 的 open 是「导航当前页」，但每次冷启动 daemon 都会先造一枚
// 新 page，Chrome 自己那枚 about:blank「新标签页」还留着 ⇒ 用户看到两个标签；
// 更糟的是模型/流水线把「上一条 open 超时被杀」误读成没打开，紧接着又 open 一次
// （现场日志 seq 11 exit=-1 → seq 13 又开一次），窗口越跑越多。
//
// 规则（用户 2026-11-08）：调用打开函数时，页面已经打开且没报错就不要再打开；
// 会话失联/报错时才「关闭重新打开」，且重开后把多余的空白标签收掉，保持单标签。
//
// 落点选在 run_terminal_cmd 工具层而不是工作流执行器：agentloop 里模型自主调工具、
// 经验提炼的试跑、工作流「立即运行」/定时运行都从同一个 ToolRegistry.Invoke 进来，
// 一处生效全覆盖。只认「单条、无管道/串联、纯 open」的命令，别的命令零影响。
// 整条钩子可用 MOWEN_BROWSER_OPEN_REUSE=0 关掉，便于现场回退。

// browserRun 是「跑一条辅助命令」的注入点：生产走 runViaBackground，单测给假实现。
type browserRun func(cmd string) (string, error)

type browserOpenCommand struct {
	prefix string // "agent-browser --session xxx --headed"（含命令名，不含 open 与 URL）
	url    string
}

var (
	// 只认独立子命令 open；[^|&;<>]* 让带管道/重定向的复合命令整体不匹配。
	browserOpenRe = regexp.MustCompile(`(?i)^\s*(agent-browser\b[^|&;<>]*?)\sopen\s+(\S+)\s*$`)
	exitCodeRe    = regexp.MustCompile(`exit=(-?\d+)`)
	browserURLRe  = regexp.MustCompile(`https?://[^\s"'<>)\]]+`)
)

// parseBrowserOpen 解析单条 agent-browser open。拿不准就返回 false，交回 shell 原样跑。
// stripBrowserOutputPipe 剥掉模型爱加的纯输出管道（`2>&1 | more` / `| tee` 等）。
// 现场 seq 11 就是被 `| more` 卡到 180s 超时、页面其实早已打开，
// 模型误以为失败又 open 一次 ⇒ 多一个标签。这种管道只做分页/落盘，对自动化毫无意义，
// 既在**识别**时剥（判断是否可被接管），也在**实际执行**时剥（见 withBrowserOpenReuseUsing），
// 杜绝「卡超时 → 误判失败 → 重复开」的连锁。
func stripBrowserOutputPipe(cmd string) string {
	s := strings.TrimSpace(cmd)
	low := strings.ToLower(s)
	for _, suffix := range []string{
		"2>&1 | tee", "2>&1|tee", "| tee", "|tee",
		"2>&1 | more", "2>&1|more", "| more", "|more",
		"2>&1 | less", "2>&1|less", "| less", "|less",
	} {
		if strings.HasSuffix(low, suffix) {
			return strings.TrimSpace(s[:len(s)-len(suffix)])
		}
	}
	return s
}

func parseBrowserOpen(cmd string) (browserOpenCommand, bool) {
	core := stripBrowserOutputPipe(cmd)
	// cmd.exe 里单个 & 也是命令分隔符；带 query 参数的 URL 一律不接管，交回 shell。
	if containsShellOperator(core) || strings.Contains(core, "&") {
		return browserOpenCommand{}, false
	}
	m := browserOpenRe.FindStringSubmatch(core)
	if len(m) != 3 {
		return browserOpenCommand{}, false
	}
	target := strings.Trim(strings.TrimSpace(m[2]), `"'`)
	if target == "" || strings.HasPrefix(target, "-") {
		return browserOpenCommand{}, false
	}
	prefix := strings.TrimSpace(m[1])
	// 前缀里不该再冒出第二个 agent-browser（例如 "agent-browser ... && agent-browser ..."）。
	if strings.Count(strings.ToLower(prefix), "agent-browser") != 1 {
		return browserOpenCommand{}, false
	}
	return browserOpenCommand{prefix: prefix, url: target}, true
}

type browserOpenDecision int

const (
	browserOpenDoIt   browserOpenDecision = iota // 正常执行原命令
	browserOpenReuse                             // 页面已打开且无报错：跳过，不新开标签
	browserOpenReopen                            // 探测报错：先 close 旧会话再执行原命令
)

// decideBrowserOpen 纯决策，便于单测覆盖，不碰任何进程。
//
// 「关闭重新打开」只在**明确失联**时做：探测超时 / 被终止时浏览器可能正半启动，
// 此时贸然 close 会把刚拉起来的窗口又拆掉，反而制造更多标签；那种情况老实跑原 open。
func decideBrowserOpen(target, probeOut string, probeErr error) (browserOpenDecision, string) {
	if probeErr != nil {
		return browserOpenReopen, ""
	}
	if terminalExitCode(probeOut) != 0 {
		if looksStaleBrowserSession(probeOut) {
			return browserOpenReopen, ""
		}
		return browserOpenDoIt, ""
	}
	cur := firstBrowserURL(probeOut)
	if cur == "" || !sameBrowserURL(cur, target) {
		// 当前页不是目标：原 open 会在同一枚标签里导航，不会新建标签，照常跑。
		return browserOpenDoIt, cur
	}
	return browserOpenReuse, cur
}

func looksStaleBrowserSession(out string) bool {
	low := strings.ToLower(out)
	for _, needle := range []string{
		"not launched", "no browser", "no active session", "session not found",
		"target closed", "tab_gone", "connection refused", "daemon", "stale",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func terminalExitCode(out string) int {
	m := exitCodeRe.FindStringSubmatch(out)
	if len(m) != 2 {
		return -1
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return -1
	}
	return n
}

// terminalBody 取终端输出正文，剥掉 "$ 命令" 与 "(cwd=..., exit=N, Xms)" 头。
// 复用分支要贴探测结果给模型看，但**绝不能把 exit= 带进正文**：下游的终端验真
// 见到 exit≠0 会把「复用」判成失败（即便这里是 exit=0 也不留歧义）。
func terminalBody(out string) string {
	keep := make([]string, 0, 3)
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "$ ") || exitCodeRe.MatchString(line) {
			continue
		}
		keep = append(keep, line)
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

func firstBrowserURL(out string) string {
	return strings.TrimRight(browserURLRe.FindString(out), ".,;:)'\"")
}

// sameBrowserURL 比较「是不是同一页」：scheme/host/path 相同即算，
// 目标没带 query 时忽略落地页附带的跟踪参数（51job 常补 ?from=xxx）。
func sameBrowserURL(cur, target string) bool {
	a, b := normalizeBrowserURL(cur), normalizeBrowserURL(target)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if !strings.Contains(b, "?") {
		return stripBrowserQuery(a) == stripBrowserQuery(b)
	}
	return false
}

func normalizeBrowserURL(raw string) string {
	s := strings.TrimSpace(strings.Trim(raw, `"'`))
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	if strings.HasSuffix(host, ":80") {
		host = strings.TrimSuffix(host, ":80")
	}
	p := strings.TrimSuffix(u.Path, "/")
	if p == "" {
		p = "/"
	}
	base := u.Scheme + "://" + host + p
	if q := u.Query().Encode(); q != "" {
		return base + "?" + q
	}
	return base
}

func stripBrowserQuery(s string) string {
	if i := strings.Index(s, "?"); i >= 0 {
		return s[:i]
	}
	return s
}

// withBrowserOpenReuse 包住「真正执行原命令」那一步，两个平台的 Execute 共用。
// runBase 收到的是已剥掉输出管道的「有效命令」，这样 `2>&1 | more` 之类不会再把
// open 卡到超时、被模型误判失败而重复开。
func withBrowserOpenReuse(cmd string, ctx *services.ToolContext,
	runBase func(eff string) (string, error)) (string, error) {
	return withBrowserOpenReuseUsing(cmd, probeRunner(ctx), runBase)
}

func withBrowserOpenReuseUsing(cmd string, run browserRun,
	runBase func(eff string) (string, error)) (string, error) {
	if os.Getenv("MOWEN_BROWSER_OPEN_REUSE") == "0" {
		return runBase(cmd)
	}
	parsed, ok := parseBrowserOpen(cmd)
	if !ok {
		return runBase(cmd)
	}

	probeOut, probeErr := run(parsed.prefix + " get url")
	decision, cur := decideBrowserOpen(parsed.url, probeOut, probeErr)
	if decision == browserOpenReuse {
		// 返回形状沿用终端输出（$ 命令 + 结果正文），但**不带 exit=**，
		// 免得下游的终端验真把「复用」误判成一次失败的命令。
		return "$ " + cmd + "\n" +
			"(页面已打开且无报错，复用当前标签，未重复打开) url=" + cur + "\n" +
			terminalBody(probeOut), nil
	}
	if decision == browserOpenReopen {
		// 「关闭重新打开」：只关失联/报错的旧会话，健康会话不会被碰。
		_, _ = run(parsed.prefix + " close")
	}

	// 实际执行时同样剥掉纯输出管道：模型爱加的 `| more` / `| tee` 不改语义，
	// 但会让 open 卡在等待输入直到超时，进而被误判失败、触发重复开。
	out, err := runBase(stripBrowserOutputPipe(cmd))
	if err == nil && terminalExitCode(out) == 0 {
		cleanupExtraTabs(parsed.prefix, parsed.url, run)
	}
	return out, err
}

// probeRunner 用同一个工作区、同一套环境变量跑辅助命令；短超时，别让探测拖住主流程。
func probeRunner(ctx *services.ToolContext) browserRun {
	return func(cmd string) (string, error) {
		a := jsonx.NewObject().Put("command", cmd).Put("timeout", 6)
		return runViaBackground(cmd, a, ctx)
	}
}

// cleanupExtraTabs 冷启动后 Chrome 自带的 about:blank「新标签页」留着没用，
// 关掉它，窗口里只留业务页。
//
// 2026-11-09 现场：一次提炼里被重复真跑了好几遍，窗口攒出「1 个空白 + 3 个半截业务页」，
// 每枚都停在 open / fill 的不同位置。空白标签只是其中一枚，光清它不够；同一次自动化
// 会话里多出来的**同站点非 active 业务页**也要收掉。只认「标签数 ≥ 3」这种明显重复攒出来
// 的局面，正常两枚标签（空白 + 业务页）仍走原来的清理，不动用户手动开的其它站点页面。
// 解析不了 / 命令失败一律静默放过，不影响主流程。
func cleanupExtraTabs(prefix, target string, run browserRun) {
	out, err := run(prefix + " tab list --json")
	if err != nil || terminalExitCode(out) != 0 {
		return
	}
	refs := blankTabRefs(out)
	seen := map[string]bool{}
	for _, r := range refs {
		seen[r] = true
	}
	for _, r := range duplicateTabRefs(out, target) {
		if !seen[r] {
			refs = append(refs, r)
			seen[r] = true
		}
	}
	for i, ref := range refs {
		if i >= 3 { // 最多收 3 枚，避免异常输出把会话拖进长循环
			break
		}
		_, _ = run(prefix + " tab close " + ref)
	}
}

// cleanupBlankTabs 历史入口：只收空白标签。生成链路请走 cleanupExtraTabs，
// 否则重复真跑攒出来的同站点业务页会一直留着（2026-11-09 现场）。
func cleanupBlankTabs(prefix string, run browserRun) {
	cleanupExtraTabs(prefix, "", run)
}

// browserHost 取 URL 的主机名（忽略端口）。URL 不带 scheme 时按 https 补。
func browserHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "about:") || strings.HasPrefix(low, "chrome://") ||
		strings.HasPrefix(low, "data:") {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// duplicateTabRefs 从 `tab list --json` 里挑出「同站点、非 active 的重复业务页」。
// active 那枚是会话绑定的，绝不关；空白页交给 blankTabRefs，这里不重复处理。
func duplicateTabRefs(out, target string) []string {
	i := strings.Index(out, "{")
	if i < 0 {
		return nil
	}
	var root any
	if err := json.NewDecoder(strings.NewReader(out[i:])).Decode(&root); err != nil {
		return nil
	}
	tabs := findTabsArray(root)
	if len(tabs) < 3 {
		return nil
	}
	host := browserHost(target)
	if host == "" {
		return nil
	}
	refs := make([]string, 0, 2)
	for _, t := range tabs {
		m, ok := t.(map[string]any)
		if !ok {
			continue
		}
		pageURL := strings.TrimSpace(strField(m, "url", "URL", "lastUrl"))
		if browserHost(pageURL) != host {
			continue
		}
		if active, ok := m["active"].(bool); ok && active {
			continue
		}
		if ref := strField(m, "tabId", "id", "ref", "targetId"); ref != "" {
			refs = append(refs, ref)
		}
	}
	return refs
}

// blankTabRefs 从 `tab list --json` 输出里挑出「除业务页之外的空白标签」。
// 只有总标签数 > 1 才动手：唯一一枚 about:blank 关掉会让整个浏览器退出。
func blankTabRefs(out string) []string {
	i := strings.Index(out, "{")
	if i < 0 {
		return nil
	}
	var root any
	if err := json.NewDecoder(strings.NewReader(out[i:])).Decode(&root); err != nil {
		return nil
	}
	tabs := findTabsArray(root)
	if len(tabs) < 2 {
		return nil
	}
	refs := make([]string, 0, 1)
	for _, t := range tabs {
		m, ok := t.(map[string]any)
		if !ok {
			continue
		}
		pageURL := strField(m, "url", "URL", "lastUrl")
		title := strField(m, "title", "Title")
		blank := pageURL == "" || strings.HasPrefix(pageURL, "about:blank") ||
			strings.HasPrefix(pageURL, "chrome://newtab") ||
			title == "新标签页" || strings.EqualFold(title, "New Tab")
		if !blank {
			continue
		}
		// active 的那枚别动：agent-browser 的会话就绑在它上面，关掉会连带失联。
		if active, ok := m["active"].(bool); ok && active {
			continue
		}
		if ref := strField(m, "tabId", "id", "ref", "targetId"); ref != "" {
			refs = append(refs, ref)
		}
	}
	return refs
}

func findTabsArray(v any) []any {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if strings.EqualFold(k, "tabs") {
				if arr, ok := child.([]any); ok {
					return arr
				}
			}
			if arr := findTabsArray(child); arr != nil {
				return arr
			}
		}
	case []any:
		for _, child := range x {
			if arr := findTabsArray(child); arr != nil {
				return arr
			}
		}
	}
	return nil
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch s := v.(type) {
			case string:
				return s
			case float64:
				// index 之类的数字用整数形态做 ref。
				if s == float64(int(s)) {
					return strconv.Itoa(int(s))
				}
			}
		}
	}
	return ""
}
