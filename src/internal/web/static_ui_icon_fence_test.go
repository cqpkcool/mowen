package web

// 「emoji 当界面标签」整族退役的围栏（2026-09-26 用户裁定）。
//
// 起因：任务行右侧四枚按钮当时是彩色 emoji（📊📁🐛×），与 dock 节头 / 左缘那一族线性描边图标
// 不是一套。第一轮只修了任务行，本轮把**整族**换掉（📋 复制 / 🤖 自动生成 / 📜 历史评审记录 /
// 💬 我发的消息 / 🛠 worker 产出 / 🌐 url / 🔍 输出 / 🔍 正在审查 / 📁 文件 / ⚠️ 两处），
// 替代品是 app.js 里的 ICO_*_SVG + style.css 的 .ui-ico 尺寸规则。
//
// 三条判据各自挡什么：
//   ① 四件套语料里**零彩色 emoji**（含注释）—— 正向：新界面不许再拿 emoji 当图标；
//      注释也算，因为「文档说这里有个 📜」而界面上是线性图标时，注释就成了假线索。
//   ② ICO_*_SVG 必须是线性规格且带 class="ui-ico" —— 挡「换个实心彩色图标进来」这种假替换。
//   ③ .ui-ico 必须有 width 规则 —— 挡最贵的一种回归：SVG 无尺寸时浏览器退回 300×150，
//      图标会把整行撑破，而这在单测里看不出来、只在页面上炸。
//
// 范围口径（**故意不管**的那一族）：→ ⇒ ✓ ✕ ✗ ⚠ ⚙ ⏹ ○ ▶ ↩ ↳ ↔ ↑ ↻ ⌘ 这类码位 U+2000–U+2BFF
// 且**不带 U+FE0F** 的排印符号，浏览器按文字呈现画成单色、跟随 currentColor，与线性图标同族观感，
// 属于「文字符号」而不是「emoji 图标」。带 U+FE0F 的强制表情呈现序列（⚠️）在禁止范围内。

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// uiIconCorpus 判据①要扫的四个前端交付目标（走 readStatic = 浏览器实际拿到的拼接结果）。
// 「什么算彩色 emoji」复用 static_task_row_icon_fence_test.go 里的 reColorEmoji —— 一个包里只留一处定义，
// 否则两把尺子会分叉（上一轮那把只量按钮参数，这一把量整份语料）。
var uiIconCorpus = []string{"app.js", "agentloop.js", "index.html", "style.css"}

// TestStaticNoColorEmojiAnywhere 判据①：整族 emoji 不得出现在前端任何一处。
func TestStaticNoColorEmojiAnywhere(t *testing.T) {
	var hits []string
	for _, name := range uiIconCorpus {
		src := readStatic(t, name)
		for i, line := range strings.Split(src, "\n") {
			for _, m := range reColorEmoji.FindAllString(line, -1) {
				hits = append(hits, fmt.Sprintf("%s:%d 「%s」U+%X", name, i+1, m, []rune(m)[0]))
			}
		}
	}
	// 正对照：扫描器自己得认得出两类形态，否则「零命中」可能只是字符类写坏了（空集真）。
	// 注意字面量写法：Go 的字符串转义里没有 \x{…}（那是 regexp 的语法），这里用 \U / \u。
	for _, probe := range []string{"探针 \U0001F4CB", "探针 ⚠\uFE0F"} {
		if len(reColorEmoji.FindAllString(probe, -1)) != 1 {
			t.Fatalf("reColorEmoji 字符类失灵：对已知 emoji %q 命中 %d 次（应为 1）",
				probe, len(reColorEmoji.FindAllString(probe, -1)))
		}
	}
	if len(hits) > 0 {
		t.Fatalf("前端仍有 %d 处彩色 emoji（2026-09-26 裁定整族退役，改用 ICO_*_SVG 线性图标）：\n  %s",
			len(hits), strings.Join(hits, "\n  "))
	}
}

// reUITopConst 抓 app.js 里 `var ICO_XXX_SVG = '<svg ...>';` 这一族常量声明。
var reUITopConst = regexp.MustCompile(`(?m)^\s*(var ICO_[A-Z0-9_]+_SVG) = '(<svg[^']*>)';`)

// TestStaticUIIconFamilyIsLinear 判据②：这一族每条都是线性规格，且都带 .ui-ico。
func TestStaticUIIconFamilyIsLinear(t *testing.T) {
	app := readStatic(t, "app.js")
	ms := reUITopConst.FindAllStringSubmatch(app, -1)
	// 正对照：常量族确实被扫到了（少一条＝声明形状变了，判据会静默空转）。
	if len(ms) < 8 {
		t.Fatalf("app.js 里只认出 %d 条 ICO_*_SVG 常量（应 ≥8）：常量声明形状变了，本围栏判据失效", len(ms))
	}
	var bad []string
	for _, m := range ms {
		name, tag := m[1], m[2]
		for _, want := range []string{`class="ui-ico"`, `fill="none"`, `stroke="currentColor"`} {
			if !strings.Contains(tag, want) {
				bad = append(bad, name+" 缺 "+want)
			}
		}
		if strings.Contains(tag, `fill="currentColor"`) || strings.Contains(tag, `stroke="none"`) {
			bad = append(bad, name+" 是实心/无描边形状，不属于线性族")
		}
	}
	if len(bad) > 0 {
		t.Fatalf("ICO_*_SVG 不再是 dock 那一族线性图标：\n  %s", strings.Join(bad, "\n  "))
	}
}

// TestStaticUIIconHasSizeRule 判据③：.ui-ico 的尺寸规则必须在，否则图标按 300×150 画。
func TestStaticUIIconHasSizeRule(t *testing.T) {
	css := reCSSBlock.ReplaceAllString(readStatic(t, "style.css"), " ")
	block := regexp.MustCompile(`(?s)\.ui-ico\s*\{([^}]*)\}`).FindStringSubmatch(css)
	if block == nil {
		t.Fatalf(`style.css 里没有 .ui-ico 规则：ICO_*_SVG 不带 width/height，` +
			`浏览器会退回 300×150 默认盒，图标会撑破所在那一行`)
	}
	if !strings.Contains(block[1], "width:") || !strings.Contains(block[1], "height:") {
		t.Fatalf(".ui-ico 规则里缺 width/height（got=%s）", strings.TrimSpace(block[1]))
	}
}
