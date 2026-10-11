package web

// 任务行图标的「风格一致」围栏。
//
// 起因（2026-09-26 用户截图裁定）：dock「任务列表」每行右侧四枚按钮原本是 📊  🐛 × ——
// 前三枚是彩色 emoji，和 dock 节头 / 左缘导航那一套 16 网格线性 SVG（stroke=currentColor、圆头）
// 完全不是一种东西，在一整片单色图标里像三张贴纸。这类漂移没有任何编译期信号：
// 换成 emoji 页面照样跑、点照样弹窗，只有眼睛能看出来，所以钉成测试。
//
// 判据口径：
//  1. 四枚按钮都要「构造 + 紧接着一行 innerHTML 赋值」成对出现 —— 只钉常量在场，
//     删掉接线那半行照样绿（同族坑见 docs/frontend-e2e-analysis.md）；
//  2. 图标本体必须是线性描边那一族（16 网格 + fill:none + stroke:currentColor），
//     否则哪天有人塞个实心彩色 SVG 进来，围栏抓不到；
//  3. 整类反向：全 app.js 里**标签只有图标**的按钮不得用彩色 emoji。
//     「emoji + 文字」的按钮（📋 复制、🔍 输出…）不在本条口径内 —— 那类是否收口另行裁定，
//     所以只认 emoji 呈现选择符（U+FE0F）和 1F000 段，放过 ✕ / ✓ 这类单色排版字符。

import (
	"regexp"
	"strings"
	"testing"
)

// reColorEmoji 只抓「一定会画成彩色」的形态：1F000 段图形，或带 U+FE0F 表情呈现选择符的符号。
var reColorEmoji = regexp.MustCompile(`[\x{1F000}-\x{1FAFF}]|[\x{2600}-\x{27BF}]\x{FE0F}`)

func TestStaticTaskRowIconsAreLineSvgNotEmoji(t *testing.T) {
	app := readStatic(t, "app.js")
	// 判在场/判缺席都要先剥 CSS 注释：本条围栏的语料里注释会提到被禁的选择器本身，
	// 不剥的话「解释我为什么删了它」那段注释自己就能把围栏喂绿。
	css := reCSSBlock.ReplaceAllString(readStatic(t, "style.css"), " ")

	// ① 构造与接线成对：el('button','pdel-btn X','') 之后紧跟一行 X.innerHTML = 常量;
	for _, p := range []struct{ class, konst string }{
		{"trace-btn", "TK_TRACE_SVG"},
		{"artifacts-btn", "TK_ART_SVG"},
		{"debug-btn", "TK_DEBUG_SVG"},
		{"tdel-btn", "TK_DEL_SVG"},
	} {
		// 构造那行允许带行尾注释（四枚按钮各有一句说明），但 innerHTML 必须紧接下一行。
		pair := regexp.MustCompile(`el\('button', 'pdel-btn ` + p.class + `', ''\);(?: //[^\n]*)?\n\s*\w+\.innerHTML = ` + p.konst + `;`)
		if n := len(pair.FindAllStringIndex(app, -1)); n != 1 {
			t.Fatalf("任务行按钮 .%s 的「构造 + 接上 SVG」成对出现 %d 次（应为 1）：0 = 图标没接线，>1 = 一处渲染两个入口", p.class, n)
		}
	}

	// ② 常量本体属于线性描边那一族。
	for _, name := range []string{"TK_TRACE_SVG", "TK_ART_SVG", "TK_DEBUG_SVG", "TK_DEL_SVG"} {
		m := regexp.MustCompile(`\b` + name + `\s*=\s*'([^']*)'`).FindStringSubmatch(app)
		if m == nil {
			t.Fatalf("图标常量 %s 不在了", name)
		}
		for _, want := range []string{`viewBox="0 0 16 16"`, `fill="none"`, `stroke="currentColor"`} {
			if !strings.Contains(m[1], want) {
				t.Errorf("%s 不再是 dock 那一族线性图标：缺 %s（got=%s）", name, want, m[1])
			}
		}
	}

	// ③ SVG 得由 CSS 给尺寸：不带 width/height 属性的 SVG 会按 300×150 默认值撑破整行。
	if n := len(regexp.MustCompile(`\.pdel-btn svg\s*\{[^}]*width:\s*14px`).FindAllStringIndex(css, -1)); n < 1 {
		t.Fatal("`.pdel-btn svg` 的尺寸规则没了：任务行按钮里的 SVG 会退回 300×150 默认宽高，把行撑开")
	}

	// ④ 整类反向：全 app.js 不得再有「标签只有彩色 emoji」的按钮。
	for _, m := range regexp.MustCompile(`el\('button',\s*'[^']*',\s*'([^']*)'\)`).FindAllStringSubmatch(app, -1) {
		label := strings.TrimSpace(m[1])
		if label != "" && reColorEmoji.MatchString(label) {
			t.Errorf("又出现 emoji 当图标的按钮（label=%q）：dock 里的图标按钮一律用线性 SVG 常量", label)
		}
	}

	// ⑤ 反向：03 分片里那块 `.msg-item .trace-btn` 不许回来 —— 它没被 `.task-row .pdel-btn`
	//    覆盖到的 color / margin-left / padding 会漏进任务行，把明细图标染成蓝色。
	if strings.Contains(css, ".msg-item .trace-btn") {
		t.Error("`.msg-item .trace-btn` 又回来了：它的 color/margin-left/padding 会漏进任务行的图标按钮")
	}
}

// TestStaticTaskRowStatusRailCoversEveryStatus 状态竖条要覆盖 statusCls 的整类。
// 新增一个状态却忘了配竖条颜色时，那一行的左条会退回默认的近乎透明灰 —— 不报错，只是「看不出在跑」。
func TestStaticTaskRowStatusRailCoversEveryStatus(t *testing.T) {
	app := readStatic(t, "app.js")
	css := reCSSBlock.ReplaceAllString(readStatic(t, "style.css"), " ")

	// 行上的类名是拼出来的（'st-' + scls），所以先把 statusCls 的值域取出来当名单。
	if !strings.Contains(app, "el('li', 'msg-item task-row st-' + scls)") {
		t.Fatal("任务行不再把状态类拼到 li 上：左侧状态竖条没有着色依据")
	}
	m := regexp.MustCompile(`var statusCls = \{([^}]*)\}`).FindStringSubmatch(app)
	if m == nil {
		t.Fatal("找不到 statusCls 映射表，没法核对竖条覆盖")
	}
	var vals []string
	for _, kv := range regexp.MustCompile(`(\w+)\s*:\s*'([a-z]+)'`).FindAllStringSubmatch(m[1], -1) {
		vals = append(vals, kv[2])
	}
	if len(vals) == 0 {
		t.Fatal("statusCls 映射表解析出 0 个值：判据空集会恒真，这里按失败处理")
	}
	for _, v := range vals {
		if !regexp.MustCompile(`\.task-row\.st-`+v+`\s*\{`).MatchString(css) {
			t.Errorf("状态 %q 没有对应的 .st-%s 竖条配色规则（这一行的左条会退回近透明灰）", v, v)
		}
	}
}
