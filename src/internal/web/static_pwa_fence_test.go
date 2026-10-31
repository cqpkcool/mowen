package web

// 桌面壳（PWA 可安装性）的围栏：能力留在盘上，产品内那一枚入口已经摘了。
//
// 为什么必须单独一格：这套交付形态的全部判定都发生在浏览器侧，Go 侧看不到失败。
// manifest 少一个字段、图标 src 写错一个字母、sw.js 里被人加回 respondWith ——
// 前端一句错都不报，只是可安装判定过不去（浏览器连提示都不给），或者装上后是个坏壳。
// 下面钉的都是这类静默失败，每条都能被一次真实回归打红。
//
// 端口那格看着越界，其实是这套形态的承重：安装身份绑在 origin 上（127.0.0.1:端口），
// 默认端口一旦改成 0（由系统分配），用户桌面上那个图标第二天就打不开了。

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/png" // 只需注册 PNG 解码器
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/web/webstatic"
)

// pwaManifest 只声明围栏要读的那几个键；多余键不参与判定。
type pwaManifest struct {
	Name       string    `json:"name"`
	ShortName  string    `json:"short_name"`
	ID         string    `json:"id"`
	StartURL   string    `json:"start_url"`
	Scope      string    `json:"scope"`
	Display    string    `json:"display"`
	Background string    `json:"background_color"`
	ThemeColor string    `json:"theme_color"`
	Icons      []pwaIcon `json:"icons"`
}

type pwaIcon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose"`
}

func loadPwaManifest(t *testing.T) pwaManifest {
	t.Helper()
	raw := readStatic(t, "manifest.webmanifest")
	var m pwaManifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("manifest.webmanifest 不是合法 JSON（浏览器会直接放弃解析，安装项永不出现）：%v", err)
	}
	return m
}

func TestPwaManifestMeetsInstallabilityCriteria(t *testing.T) {
	m := loadPwaManifest(t)

	if strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.ShortName) == "" {
		t.Fatalf("name/short_name 不能空（任务栏与开始菜单显示用）：%q / %q", m.Name, m.ShortName)
	}
	// start_url 与 scope 必须是根路径：前端全部走同源相对路径，收窄 scope 会让子路径落在壳外。
	if m.StartURL != "/" || m.Scope != "/" {
		t.Fatalf("start_url/scope 必须是 \"/\"，实得 %q / %q", m.StartURL, m.Scope)
	}
	if m.ID != "/" {
		t.Fatalf("缺 id 或 id 不是 \"/\"（%q）：没有 id 时安装身份随 start_url 漂移", m.ID)
	}
	if m.Display != "standalone" {
		t.Fatalf("display 必须是 standalone（%q）：否则装完还是带地址栏的浏览器标签", m.Display)
	}
	for _, tc := range []struct {
		key, got string
	}{
		{"theme_color", m.ThemeColor},
		{"background_color", m.Background},
	} {
		if !strings.HasPrefix(tc.got, "#") {
			t.Fatalf("%s 必须是十六进制色（%q）：启动底色取不到会闪白", tc.key, tc.got)
		}
	}
	// 判定要求至少一枚 192 与一枚 512；purpose 为 any 或缺省的都算。
	var has192, has512, hasMaskable bool
	for _, ic := range m.Icons {
		if ic.Purpose == "maskable" {
			hasMaskable = true
			continue
		}
		switch ic.Sizes {
		case "192x192":
			has192 = true
		case "512x512":
			has512 = true
		}
	}
	if !has192 || !has512 {
		t.Fatalf("icons 需同时含 192x192 与 512x512（any）：192=%v 512=%v", has192, has512)
	}
	if !hasMaskable {
		t.Fatal("缺 purpose=maskable 图标：Android/自适应形状下会被裁掉边缘")
	}
}

// 图标 src 写错时浏览器只报一句 fetch 失败，界面毫无痕迹 —— 所以逐个回查嵌入 FS。
func TestPwaManifestIconsResolveInEmbedFS(t *testing.T) {
	m := loadPwaManifest(t)
	for _, ic := range m.Icons {
		rel := strings.TrimPrefix(strings.TrimPrefix(ic.Src, "/"), "./")
		b, err := webstatic.Read(staticFS, "static/"+rel)
		if err != nil {
			t.Fatalf("manifest 引了不存在的图标 static/%s：%v", rel, err)
		}
		if !bytes.HasPrefix(b, []byte("\x89PNG")) {
			t.Fatalf("static/%s 不是 PNG（%d 字节，头 %q）", rel, len(b), b[:min(8, len(b))])
		}
		cfg, _, err := image.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("static/%s 解不开：%v", rel, err)
		}
		want := strings.ToLower(ic.Sizes)
		got := itoa(cfg.Bounds().Dx()) + "x" + itoa(cfg.Bounds().Dy())
		if got != want {
			t.Fatalf("static/%s 实际 %s，manifest 声明 %s：尺寸对不上会被判定为无效图标", rel, got, want)
		}
	}
}

// sw.js 承重属性：它必须挂 fetch 监听（Chromium 按这个判可安装），
// 但一次都不能中介请求 —— 一旦有人在这里加缓存，对话的 SSE 流就多过一层管道。
func TestPwaServiceWorkerRegistersButNeverMediates(t *testing.T) {
	sw := readStatic(t, "sw.js")
	if !strings.Contains(sw, "addEventListener('fetch'") {
		t.Fatal("sw.js 没有 fetch 监听器：Chromium 的可安装判定过不去，安装项会静默不出现")
	}
	if strings.Contains(sw, "respondWith(") {
		t.Fatal("sw.js 里出现了 respondWith(：SW 开始中介同源请求，流式 token 有被攒块的风险")
	}
	if strings.Contains(sw, "caches.open(") || strings.Contains(sw, "cache.addAll(") {
		t.Fatal("sw.js 里出现了缓存写入：go build 换版本后用户会加载到旧 bundle")
	}
	for _, need := range []string{"skipWaiting()", "clients.claim()"} {
		if !strings.Contains(sw, need) {
			t.Fatalf("sw.js 缺 %s：新版本 SW 不会接管已打开的窗口", need)
		}
	}
}

// 可安装性还在，但产品内不许有安装入口（2026-10-12 用户裁定摘掉「更多」里那一行）。
// 两半都得钉：只钉「没有入口」，哪天有人顺手把 SW 注册一起删了，manifest 与三枚图标就
// 静默变成盘上没人读的资产；只钉「还能装」，那枚菜单项会被当成有用的东西加回来。
func TestPwaInstallableButWithNoInAppEntry(t *testing.T) {
	html := readStatic(t, "index.html")
	_, afterManifest := cutAt(t, html, `<link rel="manifest"`, "index.html 里的清单链接")
	if !strings.HasPrefix(afterManifest, ` href="manifest.webmanifest">`) {
		t.Fatalf("清单链接的 href 不再是 manifest.webmanifest（实得 %q）：路径改了 P4/P5 那两格量的是别的文件", first60(afterManifest))
	}
	if strings.Contains(html, `id="tsMenuPwaInstall"`) {
		t.Error(`index.html 里又出现了 id="tsMenuPwaInstall"：那枚菜单项已按用户裁定摘除，要恢复得先改判`)
	}

	app := readStatic(t, "app.js")
	for _, need := range []string{
		"navigator.serviceWorker.register('/sw.js')", // 没有 SW 注册，Chromium 的可安装判定过不去
		// 「拦下浏览器自己的气泡」必须紧跟在监听器开头：整包里 `e.preventDefault()` 有几十处，
		// 只查这条字符串的话，删掉安装监听器里那句围栏照绿（变异实测过，故改成相邻成对判定）。
		"beforeinstallprompt', function (e) {\n    e.preventDefault();",
	} {
		if !strings.Contains(app, need) {
			t.Fatalf("app.js 缺接线 %q：可安装性断在这一环，界面上看不出来", need)
		}
	}
	// 反向：入口那一整条链不许回来 —— 暂存事件、显隐菜单项、一次性提示、装完的回执。
	for _, banned := range []string{
		"tsMenuPwaInstall",
		".prompt();",
		"appinstalled",
		"mowen_pwa_hint_seen",
	} {
		if strings.Contains(app, banned) {
			t.Errorf("app.js 里又出现了 %q：产品内的安装入口已摘除，这一条是那道裁定的闸", banned)
		}
	}
}

// 安装身份 = origin，origin 含端口。默认端口一旦变 0，桌面图标第二天就打不开。
func TestPwaOriginKeepsFixedLoopbackPort(t *testing.T) {
	cfg := readRepoFile(t, "../config/resources/ai-default-specs.properties")
	host := propValue(cfg, "ai.server.host")
	port := propValue(cfg, "ai.server.port")
	if host != "127.0.0.1" {
		t.Fatalf("默认监听必须是 127.0.0.1（实得 %q）：装到桌面的壳不能暴露到局域网", host)
	}
	if port == "" || port == "0" {
		t.Fatalf("默认端口不能是空或 0（实得 %q）：端口一变，已安装应用的 origin 就对不上", port)
	}
}

// ───────────────────────── 本文件自用的小工具 ─────────────────────────

// 三枚图标是 go:embed 的交付资产，而仓库根 .gitignore 里有一条兜底的 `*.png`（截图类测试产物）。
// 两者叠在一起的表现极其隐蔽：本机一切正常（文件就在盘上，围栏全绿），换一台机器 clone 之后
// 图标根本不存在，装出来的桌面应用没有身份，manifest 的 icons 全 404。
// 所以这里问 git 自己「这三枚到底会不会被忽略」，而不是查 .gitignore 的文本。
// （判据本身在 static_icon_parity_test.go 的 assertNotGitIgnored —— 四条图标路线共用它。）
func TestPwaIconsEscapeTheGlobalPngIgnore(t *testing.T) {
	for _, name := range []string{"mowen-192.png", "mowen-512.png", "mowen-maskable-512.png"} {
		assertNotGitIgnored(t, "src/internal/web/static/icons/"+name)
	}
}

func propValue(props, key string) string {
	for _, line := range strings.Split(props, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// cutAt 返回 marker 之后的正文；marker 找不到就 Fatal ——
// 返回空串会让下面的前缀判定在空集上成立，围栏就此失明。
func cutAt(t *testing.T, s, marker, what string) (string, string) {
	t.Helper()
	i := strings.Index(s, marker)
	if i < 0 {
		t.Fatalf("找不到 %s（marker=%q）：断言无法定位，拒绝在空集上通过", what, marker)
	}
	return s[:i], s[i+len(marker):]
}

func first60(s string) string {
	if len(s) > 60 {
		return s[:60]
	}
	return s
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
