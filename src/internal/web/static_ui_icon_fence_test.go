package web

// 「emoji 当界面标签」整族退役的围栏（2026-09-26 用户裁定）。
//
// 起因：任务行右侧四枚按钮当时是彩色 emoji（📊📁🐛×），与 dock 节头 / 左缘那一族线性描边图标
// 不是一套。第一轮只修了任务行，本轮把**整族**换掉（📋 复制 / 🤖 自动生成 /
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
//
// 2026-10-24 又在这一份里加了④~⑦：目录浏览那一列的「行图标」收成一枚构造器（见
// TestStaticRowIconHasSingleSource）。同一条「一个界面族只许一个出处」的尺子，量的是另一族图标。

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
	// 2026-10-29：评审委员会面板整块退役后这一族只剩三枚（搜索 / 文件 / 地球），下限跟着真实清单降到这里；
	// 光数个数证明不了「扫的是同一批常量」，所以三枚逐名点到。
	if len(ms) < 3 {
		t.Fatalf("app.js 里只认出 %d 条 ICO_*_SVG 常量（应 ≥3）：常量声明形状变了，本围栏判据失效", len(ms))
	}
	for _, want := range []string{"ICO_SEARCH_SVG", "ICO_FILE_SVG", "ICO_GLOBE_SVG"} {
		if !strings.Contains(app, "var "+want+" = ") {
			t.Fatalf("app.js 里找不到 %s 的声明：这一族不是解析失败就是被整体删掉了", want)
		}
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

// ─────────────── 判据④~⑦：目录浏览那一列的「行图标」只许有一枚构造器（2026-10-24 第二轮） ───────────────
//
// 背景：dock「文件」面板（app.js/07）、产物文件列表（app.js/08）与模板库目录树（agentloop.js/04a）
// 原本是**三处各画一份**——两份 SVG 常量 + 一枚行内文字 `<>`，同一类行在两处形状不同色也不同。
// 现在收成 `app.js/01c-ui-file-icons.js` 里的 `mowenRowIcon`，形状/分类/颜色三个出处各一个。
// 静态围栏能兜住的是「第二个出处又长出来」和「跨 IIFE 那条腿断了」这两种；
// 「画的是不是文件夹」这种只能由 e2e 量 `getBBox()` 轮廓（见 `e2e/verify_flat_rows.js`）。
func TestStaticRowIconHasSingleSource(t *testing.T) {
	app := readStatic(t, "app.js")
	agent := readStatic(t, "agentloop.js")
	css := readStatic(t, "style.css")

	// ④ 旧的那两枚常量整族退场（它们一互换就正好是用户截图那次「目录看着像文件」）。
	//    正对照：探针证明这两个名字扫得出来，否则「零命中」是空集真。
	for _, dead := range []string{"SVG_FOLDER", "SVG_FILE"} {
		if len(regexp.MustCompile(dead).FindAllString("探针 "+dead, -1)) != 1 {
			t.Fatalf("探针失灵：%s 连字面量都认不出，下面那条禁句判据是装饰", dead)
		}
		if n := strings.Count(app, dead); n != 0 {
			t.Errorf("app.js 里还有 %d 处 %s：行图标的第二枚出处又长出来了（应统一走 mowenRowIcon）", n, dead)
		}
	}

	// ⑤ 定义一处、app.js 内两处读者、window 出口一处（17 分片那条腿）。
	if n := strings.Count(app, "function mowenRowIcon("); n != 1 {
		t.Errorf("app.js 里 mowenRowIcon 定义有 %d 处（应为 1）", n)
	}
	if n := strings.Count(app, "window.mowenRowIcon = mowenRowIcon;"); n != 1 {
		t.Errorf("window.mowenRowIcon 出口有 %d 处（应为 1）：0 处＝模板树那一面运行时 ReferenceError，>1 处＝两个出处", n)
	}
	if n := strings.Count(app, "= mowenRowIcon("); n < 2 {
		t.Errorf("app.js 里只认出 %d 处 mowenRowIcon 调用（07 的文件行与 08 的产物列表都要走它）", n)
	}

	// ⑥ agentloop.js 是另一份 IIFE，只能经 window 取；裸调用会静默变成 undefined。
	all := strings.Count(agent, "mowenRowIcon(")
	viaWindow := strings.Count(agent, "window.mowenRowIcon(")
	if all != viaWindow || viaWindow < 2 {
		t.Errorf("agentloop.js 里 mowenRowIcon 调用 %d 处、走 window 的 %d 处（应两数相等且 ≥2：目录行 + 模板叶子）", all, viaWindow)
	}

	// ⑦ 色号只有一个出处：三支采样色在 style.css 各恰好一条规则，在 app.js 里一枚都不许出现。
	//    这条管的是「注释里再抄一份」也算第二个出处——抄了就会漂移，而 JS 侧只该给类名。
	for _, hex := range []string{"#548AF7", "#F2C55C", "#57965C"} {
		if n := strings.Count(css, hex); n != 1 {
			t.Errorf("style.css 里 %s 出现 %d 次（应为 1）：染色规则少了就是图标没色，多了就是两把尺子", hex, n)
		}
		if n := strings.Count(app, hex); n != 0 {
			t.Errorf("app.js 里出现 %s（%d 次）：色值归 CSS，这片只许出类名", hex, n)
		}
	}
	for _, cls := range []string{"ic-tint-blue", "ic-tint-yellow", "ic-tint-green", "ic-tint-plain"} {
		if !strings.Contains(css, "."+cls+" {") {
			t.Errorf("style.css 里没有 .%s 规则，而 app.js 的染色表会发出这个类名（图标于是退回继承色）", cls)
		}
	}
}

