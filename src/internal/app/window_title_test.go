package app

// 产品名的三处露面：原生窗口标题、PWA 安装名、页面 <title>。
//
// 与 window_cli_test.go 分开放，是因为这一族的判据吃的是**前端资产**而不是那几句接线 ——
// 同文件里其余的格子读的是 impl.go 与 window_cli.go，改窗口接线时不必连带读一遍分片目录。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestWindowTitleIsTheInstalledAppName 三处产品名必须同一句话：原生窗口标题、PWA 安装名、
// 浏览器标签页上的那个 <title>。
//
// 装成应用的那次、开原生窗口的那次、以及在浏览器里打开的那一次会在任务栏与标签页上各留一枚，
// 名字分叉没有任何功能后果，只有「这是同一个东西吗」的困惑 —— 所以它恰恰是最容易各改一处的地方。
// 第三处曾经真的分叉过（页面写的是「 AI 工作台」，连前导空格一起漏掉了产品名），而这一格当时
// 只比对前两处，所以三处里最容易改错的那一处没人看着。
func TestWindowTitleIsTheInstalledAppName(t *testing.T) {
	raw, err := os.ReadFile("../web/static/manifest.webmanifest")
	if err != nil {
		t.Fatalf("读 manifest 失败：%v", err)
	}
	var m struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("manifest 解析失败：%v", err)
	}
	if m.Name == "" {
		t.Fatal("manifest 里没有 name 这一项")
	}
	if windowTitle != m.Name {
		t.Errorf("窗口标题与安装名分叉了：窗口=%q 安装=%q", windowTitle, m.Name)
	}
	// 页面那一处扫全部分片而不点名某一片：点名会在分片改名或标题被挪走时静默失效，
	// 而「恰好一个」这条同时挡住了两个 <title>（浏览器只认第一个，第二个是改了也没用的死字）。
	titles := pageTitles(t)
	if len(titles) != 1 {
		t.Fatalf("整页分片里该恰好有一个 <title>，实际 %d 个：%q", len(titles), titles)
	}
	if titles[0] != windowTitle {
		t.Errorf("页面标题与窗口标题分叉了：页面=%q 窗口=%q（标签页与任务栏上各显示一句）", titles[0], windowTitle)
	}
}

// pageTitles 把整页分片里每个 <title> 的内文原样收出来 —— 两处讲究：
//   - 先剥 HTML 注释：判据读的是页面真的会用的那一个标题，注释里抄一份旧名不算
//     （浏览器压根不看它，而文档注释里引用旧标题是常见写法）。口径与本仓 Go 侧围栏同一句话。
//   - 内文不 Trim：前导空格本身就是这一格要抓的缺陷形状（它会让标签页上的名字看起来少了一截）。
func pageTitles(t *testing.T) []string {
	t.Helper()
	dir := filepath.Join("..", "web", "static", "split", "index.html")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", dir, err)
	}
	if len(entries) == 0 {
		t.Fatalf("%s 是空的：整页分片不见了（拼接结果为空，比标题分叉严重得多）", dir)
	}
	comment := regexp.MustCompile(`(?s)<!--.*?-->`)
	re := regexp.MustCompile(`(?s)<title[^>]*>(.*?)</title>`)
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue // webstatic.Read 也跳过子目录
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("读分片 %s 失败：%v", e.Name(), err)
		}
		page := comment.ReplaceAllString(string(raw), "")
		for _, g := range re.FindAllStringSubmatch(page, -1) {
			out = append(out, g[1])
		}
	}
	return out
}
