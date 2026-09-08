package nuphus

import (
	"context"
	"fmt"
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

// ───────────────────────── 23 个浏览器工具（chromedp 实现） ─────────────────────────

func browserNavigate(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	url := args.Str("url")
	if url == "" {
		return "", fmt.Errorf("url 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := chromedp.Run(tab, chromedp.Navigate(url)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("navigated", url).Put("ok", true).JSON(), nil
}

// snapshotJS 在页面内构建类似 nuphus 的「@N [role] name」无障碍快照。
const snapshotJS = `(function(){
  var els = document.querySelectorAll('a,button,input,select,textarea,img,h1,h2,h3,h4,li,[role]');
  var lines = [];
  var n = 0;
  for (var i=0;i<els.length;i++){
    var e = els[i];
    var r = e.getAttribute('role') || e.tagName.toLowerCase();
    var t = (e.value || e.innerText || e.alt || e.title || '').trim().split('\n')[0].slice(0,60);
    if (!t && r!=='img') continue;
    lines.push('@'+n+' ['+r+'] "'+t.replace(/"/g,'')+'"');
    n++;
  }
  return lines.join('\n');
})()`

func browserSnapshot(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	var snap string
	a := chromedp.Evaluate(snapshotJS, &snap)
	if err := chromedp.Run(tab, a); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("snapshot", snap).JSON(), nil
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
	if err := chromedp.Run(tab, chromedp.Evaluate(script, &res)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("result", res).JSON(), nil
}

func browserClick(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	sel := args.Str("selector")
	if sel == "" {
		sel = args.Str("ref")
	}
	if sel == "" {
		return "", fmt.Errorf("selector 或 ref 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	opts := []chromedp.Action{}
	click := chromedp.Click(sel, chromedp.ByQuery)
	if args.Bool("trusted") {
		// chromedp 默认即为可信 CDP 事件
	}
	opts = append(opts, click)
	if args.BoolOr("snapshot", sel != "" && isLeft(args)) {
		var snap string
		opts = append(opts, chromedp.Evaluate(snapshotJS, &snap))
	}
	if err := chromedp.Run(tab, opts...); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("clicked", sel).Put("ok", true).JSON(), nil
}

func isLeft(args jsonx.Object) bool { return args.StrOr("button", "left") == "left" }

func browserType(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	sel := args.Str("selector")
	if sel == "" {
		sel = args.Str("ref")
	}
	text := args.Str("text")
	if sel == "" || text == "" {
		return "", fmt.Errorf("selector/ref 与 text 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := chromedp.Run(tab, chromedp.SendKeys(sel, text, chromedp.ByQuery)); err != nil {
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
	if err := chromedp.Run(tab, act); err != nil {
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
	if err := chromedp.Run(tab, chromedp.Evaluate(js, nil)); err != nil {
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
	if err := chromedp.Run(tab, chromedp.Evaluate("document.body.innerText", &text)); err != nil {
		return "", err
	}
	if len(text) > maxChars {
		text = text[:maxChars]
	}
	return jsonx.NewObject().Put("text", text).Put("chars", len(text)).JSON(), nil
}

func browserScreenshot(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	path := args.Str("path")
	if path == "" {
		return "", fmt.Errorf("path 必填（父目录需已存在）")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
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
	if err := chromedp.Run(tab, chromedp.CaptureScreenshot(&buf)); err != nil {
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
	if err := chromedp.Run(tab, chromedp.Evaluate(script, &res)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("result", res).JSON(), nil
}

func browserBack(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := chromedp.Run(tab, chromedp.NavigateBack()); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("back", true).JSON(), nil
}

func browserForward(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := chromedp.Run(tab, chromedp.NavigateForward()); err != nil {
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
	ctx2, cancel := context.WithTimeout(tab, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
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
	if err := chromedp.Run(ctx2, a); err != nil {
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
	file := args.Str("file_path")
	if sel == "" || file == "" {
		return "", fmt.Errorf("selector 与 file_path 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := chromedp.Run(tab, chromedp.SetUploadFiles(sel, []string{file}, chromedp.ByQuery)); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("uploaded", file).Put("ok", true).JSON(), nil
}

func browserDragFiles(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	sel := args.Str("selector")
	if sel == "" {
		sel = args.Str("ref")
	}
	files := args.StrList("file_paths")
	if sel == "" || len(files) == 0 {
		return "", fmt.Errorf("selector/ref 与 file_paths 必填")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	// 纯 chromedp 退化为对文件输入设置文件（Drag&Drop 需原生事件，尽力以 SetUploadFiles 兜底）。
	if err := chromedp.Run(tab, chromedp.SetUploadFiles(sel, files, chromedp.ByQuery)); err != nil {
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
