package nuphus

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	cdpinput "github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// runBrowser 执行一次 chromedp 操作；用户点「停止」时（ToolContext.Cancelled()）
// 立即取消本次操作（中断底层 CDP 调用），使停止信号在长浏览器操作（页面加载/
// 元素等待等）中即时生效，不必等操作自然完成或超时。
// timeout > 0 时叠加超时（与既有 timeout_ms 语义一致）。
func runBrowser(tab context.Context, tc *services.ToolContext, timeout time.Duration, actions ...chromedp.Action) error {
	runCtx, cancel := context.WithCancel(tab)
	defer cancel()
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(runCtx, timeout)
		defer cancel()
	}
	if tc != nil {
		go func() {
			ticker := time.NewTicker(150 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-ticker.C:
					if tc.Cancelled() {
						cancel()
						return
					}
				}
			}
		}()
	}
	return chromedp.Run(runCtx, actions...)
}

// ───────────────────────── 23 个浏览器工具（chromedp 实现） ─────────────────────────

// normalizeBrowserURL 对浏览器导航 URL 做容错。
//
// 模型常把工作区里生成的文件以 file:///./solar-system.html 这种「相对路径写在 file://
// 之后」的形式给出：chromedp 会把 /./ 折叠到文件系统根目录，导致打开失败或打开到
// 错误位置。这里把 ./、../ 或裸文件名这类相对写法统一解析到 worker 工作目录之下。
//
// 保留原样的情形（不改动）：
//   - 非 file 协议（http/https/about/data/chrome 等，凡带 scheme 一律原样）
//   - file://host/path 权威形式（带非空主机，如 file://host/share/a.html）
//   - 已是绝对路径的 file://（含盘符 C:/ 或根路径 /home/...）
// fileURLParts 解析 file:// 之后的部分，区分「本地文件」与「远程权威形式」。
//   - 返回 (host, path, isLocal)。
//   - 空主机本地形式：file:///path（rest 以 / 开头）、file://./path、file://../path。
//   - Windows 盘符写法：file://C:/path 或 file:///C:/path（host 形如 X:）也视为本地。
//   - 其余（file://host/share）为远程权威形式，isLocal=false。
func fileURLParts(rest string) (host, path string, isLocal bool) {
	if strings.HasPrefix(rest, "/") {
		return "", rest, true // file:///path：空主机，本地
	}
	if strings.HasPrefix(rest, "./") || strings.HasPrefix(rest, "../") {
		return "", rest, true // file://./path 或 file://../path：相对本地
	}
	// 可能 file://host/path，也可能 file://C:/path
	h := rest
	if i := strings.Index(rest, "/"); i >= 0 {
		h = rest[:i]
	}
	if isWindowsDrive(h) {
		return h, rest[len(h):], true
	}
	return h, "", false // 远程权威形式
}

func normalizeBrowserURL(raw, wd string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return raw
	}
	if strings.HasPrefix(s, "file://") {
		rest := s[len("file://"):]
		host, path, isLocal := fileURLParts(rest)
		if !isLocal {
			return raw // file://host/path 远程权威形式，保持原样
		}
		p := strings.TrimLeft(path, "/") // 去掉主机/空主机后的前导斜杠
		// 相对指示符 ./ 或 ../
		if strings.HasPrefix(p, "./") || strings.HasPrefix(p, "../") {
			if wd == "" {
				return raw
			}
			clean := p
			for strings.HasPrefix(clean, "./") {
				clean = clean[2:]
			}
			clean = strings.TrimPrefix(clean, "../")
			return "file://" + filepath.ToSlash(filepath.Join(wd, clean))
		}
		// Windows 盘符绝对路径（file://C:/... 或 file:///C:/...）：保持原样，仅规范化分隔符
		if isWindowsDrive(host) {
			return "file:///" + filepath.ToSlash(host+path)
		}
		if isWindowsDrive(p) { // file:///C:/path：去掉前导斜杠后 p 形如 C:/path
			return "file:///" + filepath.ToSlash(p)
		}
		// 其余：裸文件名或带子目录的相对路径（如 solar-system.html、solar-system/index.html）
		// 一律解析到 worker 工作目录，避免 chromedp 把 file:///x 折叠到文件系统根导致打不开。
		if wd == "" {
			return raw
		}
		return "file://" + filepath.ToSlash(filepath.Join(wd, p))
	}
	// 非 file 协议（含其它 scheme：http/https/data/about/chrome 等）→ 原样
	if isURIScheme(s) {
		return raw
	}
	// 无 scheme 的裸路径
	if strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") {
		if wd == "" {
			return raw
		}
		clean := s
		for strings.HasPrefix(clean, "./") {
			clean = clean[2:]
		}
		clean = strings.TrimPrefix(clean, "../")
		return "file://" + filepath.ToSlash(filepath.Join(wd, clean))
	}
	if isAbsPathLike(s) {
		return raw // 绝对路径（盘符 / 根路径）保持原样
	}
	// 裸文件名（如 solar-system.html）→ 工作目录
	if wd == "" {
		return raw
	}
	return "file://" + filepath.ToSlash(filepath.Join(wd, s))
}

// resolveBrowserURL 在 normalizeBrowserURL 的字符串归一化之上，对「file:///相对路径
// （可含子目录，如 solar-system.html 或 solar-system/index.html）」额外做存在性回退：
// 先检查字面根位置（根/相对路径）是否存在，不存在则回退到 工作目录/相对路径。
// 绝对路径（Windows 盘符）、相对 ./ ../、远程权威形式等保持归一化结果不变。
func resolveBrowserURL(raw, wd string) string {
	norm := normalizeBrowserURL(raw, wd)
	if !strings.HasPrefix(raw, "file://") {
		return norm
	}
	rest := raw[len("file://"):]
	host, path, isLocal := fileURLParts(rest)
	if !isLocal || host != "" {
		return norm // 远程权威形式 / Windows 盘符绝对路径，不回退
	}
	body := strings.TrimLeft(path, "/") // 去掉前导斜杠后的相对部分
	// 跳过空串与相对 ./ ../（normalize 已解析到工作目录，无需再查根）
	if body == "" || strings.HasPrefix(body, "./") || strings.HasPrefix(body, "../") {
		return norm
	}
	// 字面根位置：file:///x 或 file:///x/y → 根/x 或 根/x/y（Windows 当前盘根 / Unix /x）
	rootLocal := filepath.FromSlash("/" + body)
	if _, err := os.Stat(rootLocal); err == nil {
		return raw // 字面根位置确实存在，直接用原始 URL
	}
	return norm // 否则回退到工作目录版本
}

// resolveInputFile 解析一个「输入」本地文件参数（读取/加载/上传用）。
//
// 与 browserNavigate 的 file:// 容错同源：先经 ctx.Resolve 剥离 file:// 前缀并相对 worker
// 工作目录解析（common.CleanUserPath 已处理 file:///./x、file:///x 等写法），再做存在性
// 校验并返回友好报错。目录会被拒绝。这样所有接收本地文件路径的 function calling 函数都获得
// 与 read_file 一致的 file:// 容错：file:///solar-system.html → 工作目录/solar-system.html。
func resolveInputFile(ctx *services.ToolContext, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("path 不能为空")
	}
	p, err := ctx.Resolve(raw)
	if err != nil {
		return "", err
	}
	info, serr := os.Stat(p)
	if serr != nil {
		if os.IsNotExist(serr) {
			return "", fmt.Errorf("文件不存在：%s（已相对工作目录解析；请确认文件已生成或检查文件名/扩展名）", ctx.Rel(p))
		}
		return "", fmt.Errorf("无法访问文件 %s：%w", ctx.Rel(p), serr)
	}
	if info.IsDir() {
		return "", fmt.Errorf("目标是一个目录而非文件：%s", ctx.Rel(p))
	}
	return p, nil
}

// localPathOfFileURL 把归一化后的 file:// URL 还原成本地文件系统路径。
// 仅对「本地文件」生效，返回 (path, true)；对 file://host/... 权威形式或非法
// file URL 返回 ("", false)。同时识别标准 file:///C:/... 与缺斜杠写法 file://C:/...。
func localPathOfFileURL(u string) (string, bool) {
	if !strings.HasPrefix(u, "file://") {
		return "", false
	}
	rest := u[len("file://"):]
	host, path, isLocal := fileURLParts(rest)
	if !isLocal || path == "" {
		return "", false
	}
	p := strings.TrimLeft(path, "/") // 去掉主机/空主机后的前导斜杠
	local := host
	if host != "" {
		local += "/"
	}
	local += p
	if local == "" {
		return "", false
	}
	return filepath.FromSlash(local), true
}

// validateFileURL 对归一化后的 file:// 地址做存在性校验，给出比 chromedp 原生
// 错误更友好的报错。仅作用于本地文件（非 file://host 权威形式）。文件不存在时
// 提示已尝试把相对路径解析到工作目录，便于排查「文件没生成 / 文件名拼错」。
func validateFileURL(u string) error {
	local, ok := localPathOfFileURL(u)
	if !ok || local == "" {
		return nil
	}
	info, err := os.Stat(local)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("文件不存在：%s\n（已先尝试字面根位置、再回退到 worker 工作目录；请确认该文件已生成，或检查文件名/扩展名拼写）", local)
		}
		return fmt.Errorf("无法访问文件 %s：%w", local, err)
	}
	if info.IsDir() {
		return fmt.Errorf("目标是一个目录而非文件：%s", local)
	}
	return nil
}

func isWindowsDrive(p string) bool {
	if len(p) < 2 {
		return false
	}
	c := p[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return false
	}
	return p[1] == ':'
}

// isURIScheme 判断 s 是否以 URI scheme 开头（如 file:、http:、data:、about:、chrome:）。
// 用此判定而非简单的 "://" 包含，是因为 data:/about: 等只有单个冒号。
func isURIScheme(s string) bool {
	if len(s) == 0 || !isSchemeChar(s[0], true) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == ':' {
			return true
		}
		if !isSchemeChar(c, false) {
			return false
		}
	}
	return false
}

func isSchemeChar(c byte, first bool) bool {
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
		return true
	}
	if first {
		return false
	}
	return (c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.'
}

// isAbsPathLike 判断裸路径是否为绝对路径（盘符 C:、根 / 开头、或 filepath.IsAbs）。
func isAbsPathLike(s string) bool {
	if filepath.IsAbs(s) || strings.HasPrefix(s, "/") {
		return true
	}
	return len(s) >= 2 && s[1] == ':'
}

func browserNavigate(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	url := args.Str("url")
	if url == "" {
		return "", fmt.Errorf("url 必填")
	}
	// 容错：file:///./xxx 这类相对写法解析到工作目录（见 normalizeBrowserURL）
	url = resolveBrowserURL(url, ctx.WorkingDir())
	// 校验解析后的本地文件是否存在，给出友好报错（避免 chromedp 静默失败）
	if err := validateFileURL(url); err != nil {
		return "", err
	}
	if err := bm.ensure(); err != nil {
		return "", err
	}
	// 复用守卫（用户 2026-11-08）：已开同 URL 标签且浏览器健康 → 激活复用，不新开、
	// 不重复导航；失联/报错时 activateTabByURL 返回 reused=false，落到下面导航当前标签。
	if _, reused, err := bm.activateTabByURL(url); err == nil && reused {
		return jsonx.NewObject().Put("navigated", url).Put("reused", true).Put("ok", true).JSON(), nil
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := runBrowser(tab, ctx, 0, chromedp.Navigate(url)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("navigated", url).Put("ok", true).JSON(), nil
}

func browserExec(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	script := args.Str("script")
	if script == "" {
		return "", fmt.Errorf("script 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	var res any
	// 直接执行脚本并返回其结果（nuphus 的 window.__nuphus 助手在纯 chromedp 下不存在，
	// 这里退化为执行任意 JS 并返回 JSON 序列化结果）。
	if err := runBrowser(tab, ctx, 0, chromedp.Evaluate(script, &res)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("result", res).JSON(), nil
}

func browserClick(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	sel := args.Str("selector")
	if sel == "" {
		return "", fmt.Errorf("selector 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	// chromedp 派发的即为浏览器内可信 CDP 鼠标事件（等价 trusted），故不再设 trusted 分支。
	if err := runBrowser(tab, ctx, 0, chromedp.Click(sel, chromedp.ByQuery)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("clicked", sel).Put("ok", true).JSON(), nil
}

func browserType(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	sel := args.Str("selector")
	text := args.Str("text")
	if sel == "" || text == "" {
		return "", fmt.Errorf("selector 与 text 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := runBrowser(tab, ctx, 0, chromedp.SendKeys(sel, text, chromedp.ByQuery)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("typed", text).Put("selector", sel).Put("ok", true).JSON(), nil
}

func browserPress(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	key := args.Str("key")
	if key == "" {
		return "", fmt.Errorf("key 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	// 解析组合键：以 '+' 分隔，最后一个非修饰符 token 为主键，其余为修饰符。
	parts := strings.Split(key, "+")
	var mods []cdpinput.Modifier
	var mainKey string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if m, ok := modifierMap[strings.ToLower(p)]; ok {
			mods = append(mods, m)
			continue
		}
		mainKey = resolveKey(p) // 取最后一个可解析的非修饰符 token 为主键
	}
	if mainKey == "" && len(parts) > 0 {
		// 纯修饰符（如 "Control"）：把末 token 作为主键按下
		mainKey = resolveKey(strings.TrimSpace(parts[len(parts)-1]))
	}
	if mainKey == "" {
		return "", fmt.Errorf("无法解析按键: %s", key)
	}
	var act chromedp.Action = chromedp.KeyEvent(mainKey)
	if len(mods) > 0 {
		act = chromedp.KeyEvent(mainKey, chromedp.KeyModifiers(mods...))
	}
	if err := runBrowser(tab, ctx, 0, act); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("pressed", key).Put("ok", true).JSON(), nil
}

// modifierMap 组合键修饰符名 → CDP Modifier 位。
var modifierMap = map[string]cdpinput.Modifier{
	"control": cdpinput.ModifierCtrl, "ctrl": cdpinput.ModifierCtrl,
	"shift": cdpinput.ModifierShift,
	"alt": cdpinput.ModifierAlt, "option": cdpinput.ModifierAlt,
	"meta": cdpinput.ModifierMeta, "cmd": cdpinput.ModifierMeta,
	"command": cdpinput.ModifierMeta, "win": cdpinput.ModifierMeta, "super": cdpinput.ModifierMeta,
}

// resolveKey 把按键名映射为 chromedp kb 包识别的 rune 字符串；未知名原样返回（单字符即可打字）。
func resolveKey(token string) string {
	if s, ok := keyNameMap[strings.ToLower(token)]; ok {
		return s
	}
	return token
}

// keyNameMap 常见功能键名 → kb 包常量（对应 Chromium DOM Key）。
var keyNameMap = map[string]string{
	"enter": kb.Enter, "return": kb.Enter,
	"tab": kb.Tab,
	"escape": kb.Escape, "esc": kb.Escape,
	"backspace": kb.Backspace,
	"delete": kb.Delete, "del": kb.Delete,
	"space": " ", "spacebar": " ",
	"up": kb.ArrowUp, "down": kb.ArrowDown, "left": kb.ArrowLeft, "right": kb.ArrowRight,
	"home": kb.Home, "end": kb.End,
	"pageup": kb.PageUp, "pagedown": kb.PageDown,
	"insert": kb.Insert,
	"f1": kb.F1, "f2": kb.F2, "f3": kb.F3, "f4": kb.F4,
	"f5": kb.F5, "f6": kb.F6, "f7": kb.F7, "f8": kb.F8,
	"f9": kb.F9, "f10": kb.F10, "f11": kb.F11, "f12": kb.F12,
}

func browserScroll(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	direction := args.StrOr("direction", "down")
	amount := args.IntOr("amount", 500)
	delta := amount
	if direction == "down" {
		delta = -amount
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	js := fmt.Sprintf("window.scrollBy(0, %d)", delta)
	if err := runBrowser(tab, ctx, 0, chromedp.Evaluate(js, nil)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("direction", direction).Put("amount", amount).Put("ok", true).JSON(), nil
}

func browserExtract(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	maxChars := args.IntOr("max_chars", 8000)
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	var text string
	if err := runBrowser(tab, ctx, 0, chromedp.Evaluate("document.body.innerText", &text)); err != nil {
		return "", err
	}
	if len(text) > maxChars {
		text = text[:maxChars]
	}
	return jsonx.NewObject().Put("text", text).Put("chars", len(text)).JSON(), nil
}

func browserScreenshot(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	raw := args.Str("path")
	if raw == "" {
		return "", fmt.Errorf("path 必填（父目录需已存在）")
	}
	// 容错：file:///x、相对路径解析到工作目录（见 ctx.ResolveForWrite，会自动确保父目录存在）
	path, err := ctx.ResolveForWrite(raw)
	if err != nil {
		return "", err
	}
	if filepath.Ext(path) == "" {
		path += ".png"
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	var buf []byte
	if err := runBrowser(tab, ctx, 0, chromedp.CaptureScreenshot(&buf)); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("path", path).Put("bytes", len(buf)).JSON(), nil
}

func browserClose(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	bm.close()
	return jsonx.NewObject().Put("closed", true).JSON(), nil
}

func browserEvaluate(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	script := args.Str("script")
	if script == "" {
		return "", fmt.Errorf("script 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	var res any
	if err := runBrowser(tab, ctx, 0, chromedp.Evaluate(script, &res)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("result", res).JSON(), nil
}

func browserBack(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := runBrowser(tab, ctx, 0, chromedp.NavigateBack()); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("back", true).JSON(), nil
}

func browserForward(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := runBrowser(tab, ctx, 0, chromedp.NavigateForward()); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("forward", true).JSON(), nil
}

func browserWaitFor(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	sel := args.Str("selector")
	if sel == "" {
		return "", fmt.Errorf("selector 必填")
	}
	timeoutMs := args.IntOr("timeout_ms", 5000)
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
		state := args.StrOr("state", "attached")
	var a chromedp.Action
	switch state {
	case "visible":
		a = chromedp.WaitVisible(sel, chromedp.ByQuery)
	case "hidden":
		a = chromedp.WaitNotVisible(sel, chromedp.ByQuery)
	default:
		a = chromedp.WaitEnabled(sel, chromedp.ByQuery)
	}
	if err := runBrowser(tab, ctx, time.Duration(timeoutMs)*time.Millisecond, a); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("waited", sel).Put("state", state).Put("ok", true).JSON(), nil
}

func browserCookiesGet(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	cookies, err := network.GetCookies().Do(tab)
	if err != nil {
		return "", err
	}
	arr := jsonx.NewArray()
	for _, c := range cookies {
		arr.Add(jsonx.NewObject().Put("name", c.Name).Put("value", c.Value).Put("domain", c.Domain).Put("path", c.Path))
	}
	return jsonx.NewObject().Put("cookies", arr).Put("count", len(cookies)).JSON(), nil
}

func browserCookiesSet(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	name := args.Str("name")
	value := args.Str("value")
	if name == "" || value == "" {
		return "", fmt.Errorf("name 与 value 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	act := network.SetCookie(name, value)
	if d := args.Str("domain"); d != "" {
		act = act.WithDomain(d)
	}
	if p := args.Str("path"); p != "" {
		act = act.WithPath(p)
	}
	if err := act.Do(tab); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("name", name).Put("set", true).JSON(), nil
}

func browserImportCookies(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", fmt.Errorf("browser_import_cookies 需要宿主环境注册 Cookie 数据源；纯 Go 实现下不可用，请改用 browser_cookies_set")
}

func browserUpload(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	sel := args.Str("selector")
	raw := args.Str("file_path")
	if sel == "" || raw == "" {
		return "", fmt.Errorf("selector 与 file_path 必填")
	}
	// 容错：file:///./x、file:///x 等写法解析到工作目录（见 resolveInputFile）
	fp, err := resolveInputFile(ctx, raw)
	if err != nil {
		return "", err
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := runBrowser(tab, ctx, 0, chromedp.SetUploadFiles(sel, []string{fp}, chromedp.ByQuery)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("uploaded", fp).Put("ok", true).JSON(), nil
}

func browserDragFiles(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	sel := args.Str("selector")
	raws := args.StrList("file_paths")
	if sel == "" || len(raws) == 0 {
		return "", fmt.Errorf("selector 与 file_paths 必填")
	}
	// 容错：每个文件路径都经 resolveInputFile 解析到工作目录并校验存在（见 resolveInputFile）
	files := make([]string, 0, len(raws))
	for _, r := range raws {
		fp, err := resolveInputFile(ctx, r)
		if err != nil {
			return "", err
		}
		files = append(files, fp)
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	// 纯 chromedp 退化为对文件输入设置文件（Drag&Drop 需原生事件，尽力以 SetUploadFiles 兜底）。
	if err := runBrowser(tab, ctx, 0, chromedp.SetUploadFiles(sel, files, chromedp.ByQuery)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("dropped", files).Put("ok", true).JSON(), nil
}

func browserListDownloads(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	dir := downloadsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("读取下载目录失败(%s): %w", dir, err)
	}
	arr := jsonx.NewArray()
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		arr.Add(jsonx.NewObject().Put("name", e.Name()).Put("path", filepath.Join(dir, e.Name())))
	}
	return jsonx.NewObject().Put("downloads", arr).Put("dir", dir).Put("count", arr.Size()).JSON(), nil
}

func browserNewTab(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	url := args.Str("url")
	// 容错：file:///./xxx 这类相对写法解析到工作目录（见 normalizeBrowserURL）
	url = resolveBrowserURL(url, ctx.WorkingDir())
	// 校验解析后的本地文件是否存在，给出友好报错（避免 chromedp 静默失败）
	if err := validateFileURL(url); err != nil {
		return "", err
	}
	// 复用守卫（用户 2026-11-08）：已开同 URL 标签且浏览器健康 → 激活复用，不开新标签；
	// 否则才真正新建标签。与 terminal_browser_open.go 对 agent-browser CLI 的规则一致。
	if err := bm.ensure(); err != nil {
		return "", err
	}
	if _, reused, err := bm.activateTabByURL(url); err == nil && reused {
		return jsonx.NewObject().Put("url", orDefault(url, "about:blank")).Put("reused", true).Put("ok", true).JSON(), nil
	}
	if _, err := bm.newTab(url); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("url", orDefault(url, "about:blank")).Put("ok", true).JSON(), nil
}

func browserListTabs(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	tabs, err := bm.listTabs()
	if err != nil {
		return "", err
	}
	arr := jsonx.NewArray()
	for _, t := range tabs {
		arr.Add(jsonx.NewObject().Put("index", t["index"]).Put("url", t["url"]).Put("title", t["title"]))
	}
	return jsonx.NewObject().Put("tabs", arr).Put("count", len(tabs)).JSON(), nil
}

func browserSwitchTab(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	index := args.Int("index")
	if err := bm.switchTab(index); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("index", index).Put("switched", true).JSON(), nil
}

// downloadsDir Chrome 默认下载目录（尽力推断）。
func downloadsDir() string {
	if d := os.Getenv("NUPHUS_DOWNLOADS_DIR"); d != "" {
		return d
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "Downloads")
	}
	return "."
}

// sameTabURL 比较两 URL 是否同一页：scheme/host/path 相同即算；
// 若任一方不带 query，则忽略落地页附带的跟踪参数（如 51job 的 ?from=xxx）；
// 双方都带 query 时要求 query 也一致。空串 / 解析不出 host 直接判否。
// 用于 browser_navigate / browser_new_tab 的「已打开就复用、不新开标签」判定。
func sameTabURL(a, b string) bool {
	ka, kb := tabURLKey(a), tabURLKey(b)
	if ka == "" || kb == "" {
		return false
	}
	if ka == kb {
		return true
	}
	if !strings.Contains(a, "?") || !strings.Contains(b, "?") {
		ka = stripQuery(ka)
		kb = stripQuery(kb)
	}
	return ka == kb
}

// tabURLKey 把 URL 归一成「scheme://host/path(?query)」用于比较：
// host 转小写、去 :80、path 去尾斜杠；带 query 时编码后带上。
func tabURLKey(raw string) string {
	s := strings.TrimSpace(raw)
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

func stripQuery(s string) string {
	if i := strings.Index(s, "?"); i >= 0 {
		return s[:i]
	}
	return s
}
