package nuphus

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	cdp "github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/emulation"
	cdpinput "github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件用纯 Go（chromedp / cdproto，均已在本仓库 go.mod）补齐 agent-browser 的
// 第三方二进制才提供的浏览器能力，使 mowen 不再依赖 agent-browser：
//   - browser_print_pdf        PDF 导出（page.PrintToPDF）
//   - browser_download         触发下载并落盘（Browser.setDownloadBehavior）
//   - browser_set_viewport     视口尺寸（Emulation.setDeviceMetricsOverride）
//   - browser_set_geolocation  地理位置覆盖（Emulation.setGeolocationOverride）
//   - browser_grant_permissions 权限授予（Browser.grantPermissions，cdproto 未封装，走原始 CDP）
//   - browser_drag             鼠标拖拽（Input.dispatchMouseEvent，best-effort 兼容自定义 JS 拖拽）
//
// 另含 elementCenter，取元素视口中心坐标供 browser_drag 使用（只认 CSS 选择器）。

// elementCenter 用页面内 JS 取某元素视口中心坐标。
func elementCenter(sel string) (float64, float64, error) {
	tab, err := bm.currentTab()
	if err != nil {
		return 0, 0, err
	}
	js := fmt.Sprintf(`(function(){var e=document.querySelector(%q);if(!e)return null;var r=e.getBoundingClientRect();return{x:r.left+r.width/2,y:r.top+r.height/2};})()`, sel)
	var res map[string]float64
	if err := chromedp.Run(tab, chromedp.Evaluate(js, &res)); err != nil {
		return 0, 0, err
	}
	if res == nil {
		return 0, 0, fmt.Errorf("未找到元素: %s", sel)
	}
	return res["x"], res["y"], nil
}

// browserPrintPDF 把当前页面打印成 PDF 并落盘。
func browserPrintPDF(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	raw := args.Str("path")
	if raw == "" {
		return "", fmt.Errorf("path 必填（父目录需已存在）")
	}
	path, err := ctx.ResolveForWrite(raw)
	if err != nil {
		return "", err
	}
	if strings.EqualFold(filepath.Ext(path), "") {
		path += ".pdf"
	}
	landscape := args.Bool("landscape")
	printBg := args.Bool("print_background")
	width, height := 8.5, 11.0
	if args.Has("width") {
		width = args.Float("width")
	}
	if args.Has("height") {
		height = args.Float("height")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	var buf []byte
	act := chromedp.ActionFunc(func(c context.Context) error {
		var e error
		buf, _, e = page.PrintToPDF().
			WithLandscape(landscape).
			WithPrintBackground(printBg).
			WithPaperWidth(width).
			WithPaperHeight(height).
			Do(c)
		return e
	})
	if err := runBrowser(tab, ctx, 0, act); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("path", path).Put("bytes", len(buf)).JSON(), nil
}

// browserDownload 设定下载行为后导航到 url 触发下载，并把完成文件落到 dir。
// 若传 path，则把下载得到的文件重命名为该路径。
func browserDownload(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	url := args.Str("url")
	if url == "" {
		return "", fmt.Errorf("url 必填（导航到该地址以触发下载）")
	}
	target := args.Str("path") // 期望的最终文件名（可选）
	var dir string
	if target != "" {
		tp, err := ctx.ResolveForWrite(target)
		if err != nil {
			return "", err
		}
		dir = filepath.Dir(tp)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("创建下载目录失败: %w", err)
		}
	} else {
		dir = downloadsDir()
	}
	timeoutMs := args.IntOr("timeout_ms", 30000)
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	// 设定下载行为：落点 dir，文件名沿用服务端建议名（allowAndName）。
	if err := runBrowser(tab, ctx, 0, chromedp.ActionFunc(func(c context.Context) error {
		return browser.SetDownloadBehavior(browser.SetDownloadBehaviorBehaviorAllowAndName).
			WithDownloadPath(dir).Do(c)
	})); err != nil {
		return "", fmt.Errorf("设置下载行为失败: %w", err)
	}
	// 触发下载。
	if err := runBrowser(tab, ctx, 0, chromedp.Navigate(url)); err != nil {
		return "", fmt.Errorf("导航触发下载失败: %w", err)
	}
	// 轮询目录直到出现完成文件（排除 .crdownload 临时态）。
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	since := time.Now().Add(-time.Duration(timeoutMs) * time.Millisecond)
	var found string
	for time.Now().Before(deadline) {
		if f := newestCompleteDownload(dir, since); f != "" {
			found = f
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if found == "" {
		return "", fmt.Errorf("在 %dms 内未观察到下载完成文件（目录：%s）", timeoutMs, dir)
	}
	if target != "" {
		tp, _ := ctx.ResolveForWrite(target)
		if err := os.Rename(found, tp); err != nil {
			return "", fmt.Errorf("重命名下载文件失败: %w（源：%s）", err, found)
		}
		found = tp
	}
	return jsonx.NewObject().Put("path", found).Put("ok", true).JSON(), nil
}

// newestCompleteDownload 在 dir 中找「修改时间不早于 since、且不是 .crdownload/.tmp 临时文件」
// 的最新文件；找不到返回空串。
func newestCompleteDownload(dir string, since time.Time) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var best string
	var bestMod time.Time
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".crdownload") || strings.HasSuffix(name, ".tmp") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		mt := info.ModTime()
		if mt.Before(since) {
			continue
		}
		if best == "" || mt.After(bestMod) {
			best = filepath.Join(dir, name)
			bestMod = mt
		}
	}
	return best
}

// browserSetViewport 覆盖视口尺寸（与 devicePixelRatio、是否移动端）。
func browserSetViewport(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	w := args.Int("width")
	h := args.Int("height")
	if w <= 0 || h <= 0 {
		return "", fmt.Errorf("width 与 height 必填且大于 0")
	}
	dsf := 1.0
	if args.Has("device_scale_factor") {
		dsf = args.Float("device_scale_factor")
	}
	mobile := args.Bool("mobile")
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := runBrowser(tab, ctx, 0, chromedp.ActionFunc(func(c context.Context) error {
		return emulation.SetDeviceMetricsOverride(int64(w), int64(h), dsf, mobile).Do(c)
	})); err != nil {
		return "", err
	}
	return jsonx.NewObject().
		Put("width", w).Put("height", h).
		Put("device_scale_factor", dsf).Put("mobile", mobile).
		Put("ok", true).JSON(), nil
}

// browserSetGeolocation 覆盖地理位置（影响 navigator.geolocation）。
func browserSetGeolocation(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if !args.Has("latitude") || !args.Has("longitude") {
		return "", fmt.Errorf("latitude 与 longitude 必填")
	}
	lat := args.Float("latitude")
	lon := args.Float("longitude")
	acc := 1.0
	if args.Has("accuracy") {
		acc = args.Float("accuracy")
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	if err := runBrowser(tab, ctx, 0, chromedp.ActionFunc(func(c context.Context) error {
		return emulation.SetGeolocationOverride().
			WithLatitude(lat).WithLongitude(lon).WithAccuracy(acc).Do(c)
	})); err != nil {
		return "", err
	}
	return jsonx.NewObject().
		Put("latitude", lat).Put("longitude", lon).Put("accuracy", acc).
		Put("ok", true).JSON(), nil
}

// browserGrantPermissions 授予浏览器权限（cdproto 未封装 Browser.grantPermissions，
// 故走原始 CDP 命令 cdp.Execute）。permissions 传权限名数组，如 geolocation / notifications。
func browserGrantPermissions(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	perms := args.StrList("permissions")
	if len(perms) == 0 {
		return "", fmt.Errorf("permissions 必填（如 geolocation / notifications / camera / microphone / clipboardReadWrite）")
	}
	origin := args.Str("origin")
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	params := map[string]any{"permissions": perms}
	if origin != "" {
		params["origin"] = origin
	}
	if err := runBrowser(tab, ctx, 0, chromedp.ActionFunc(func(c context.Context) error {
		return cdp.Execute(c, "Browser.grantPermissions", params, nil)
	})); err != nil {
		return "", fmt.Errorf("授予权限失败: %w", err)
	}
	arr := jsonx.NewArray()
	for _, p := range perms {
		arr.Add(p)
	}
	return jsonx.NewObject().Put("granted", arr).Put("origin", origin).Put("ok", true).JSON(), nil
}

// browserDrag 鼠标拖拽：优先用 from/to 选择器取元素中心，也可用 from_x/y/to_x/y
// 直接给视口坐标。走 Input.dispatchMouseEvent（press → 分步 move → release），对多数自定义
// JS 拖拽生效；原生 HTML5 拖放依赖 dataTransfer，需 CDP drag 事件，此处 best-effort 退化。
func browserDrag(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	fromSel := args.Str("from")
	toSel := args.Str("to")
	var fromX, fromY, toX, toY float64
	var err error
	if fromSel != "" && toSel != "" {
		fromX, fromY, err = elementCenter(fromSel)
		if err != nil {
			return "", err
		}
		toX, toY, err = elementCenter(toSel)
		if err != nil {
			return "", err
		}
	} else {
		fromX = args.Float("from_x")
		fromY = args.Float("from_y")
		toX = args.Float("to_x")
		toY = args.Float("to_y")
		if fromX == 0 && fromY == 0 && toX == 0 && toY == 0 {
			return "", fmt.Errorf("需提供 from/to 选择器，或 from_x/from_y/to_x/to_y 坐标")
		}
	}
	tab, err := bm.currentTab()
	if err != nil {
		return "", err
	}
	steps := 12
	act := chromedp.ActionFunc(func(c context.Context) error {
		if e := cdpinput.DispatchMouseEvent(cdpinput.MousePressed, fromX, fromY).
			WithButton(cdpinput.Left).WithButtons(1).WithModifiers(0).Do(c); e != nil {
			return e
		}
		for i := 1; i <= steps; i++ {
			t := float64(i) / float64(steps)
			x := fromX + (toX-fromX)*t
			y := fromY + (toY-fromY)*t
			if e := cdpinput.DispatchMouseEvent(cdpinput.MouseMoved, x, y).Do(c); e != nil {
				return e
			}
		}
		return cdpinput.DispatchMouseEvent(cdpinput.MouseReleased, toX, toY).
			WithButton(cdpinput.Left).WithButtons(0).WithModifiers(0).Do(c)
	})
	if err := runBrowser(tab, ctx, 0, act); err != nil {
		return "", err
	}
	res := jsonx.NewObject()
	res.Put("from", jsonx.NewObject().Put("x", fromX).Put("y", fromY))
	res.Put("to", jsonx.NewObject().Put("x", toX).Put("y", toY))
	res.Put("ok", true)
	return res.JSON(), nil
}
