package web

// Mermaid 深色主题围栏。
//
// 为什么需要：深色文档预览里的 mermaid 图靠「JS 给 SVG 打类名 + CSS 在
// .fullscreen-modal .md-preview 作用域内整色」实现（SVG 的 fill/stroke 是表现属性，
// CSS 优先级高于它）。这条链路两头都是隐式约定：JS 新增一种图形/配色元素却漏写 CSS
// 覆盖，图就会以米黄纸面 + 墨色文字出现在深色卡片上（表现为「图看不清」），编译期
// 毫无信号。这里把两端锁成集合相等。

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	reMmJsClass   = regexp.MustCompile(`class="(mm-[\w-]+)"`)
	reMmCssClass  = regexp.MustCompile(`\.fullscreen-modal \.md-preview \.md-mermaid \.(mm-[\w-]+)`)
	reMmDarkScope = regexp.MustCompile(`(?s)\.fullscreen-modal \.md-preview \.md-mermaid \{[^}]*\}`)
)

// TestMermaidDarkThemeCoversEverySvgClass JS 侧打出的每个 mm-* 类都必须有深色覆盖，
// 反之 CSS 里也不得留已经没有生产者的类（改 JS 时顺手删的类要一起收）。
func TestMermaidDarkThemeCoversEverySvgClass(t *testing.T) {
	js := readStatic(t, "app.js")
	css := readStatic(t, "style.css")

	jsSet := map[string]bool{}
	for _, m := range reMmJsClass.FindAllStringSubmatch(js, -1) {
		jsSet[m[1]] = true
	}
	cssSet := map[string]bool{}
	for _, m := range reMmCssClass.FindAllStringSubmatch(css, -1) {
		cssSet[m[1]] = true
	}
	if len(jsSet) == 0 {
		t.Fatalf("app.js 里没有任何 mm-* 类，mermaid 渲染器已不再打类名（深色主题会整体失效）")
	}
	var missing, orphan []string
	for c := range jsSet {
		if !cssSet[c] {
			missing = append(missing, c)
		}
	}
	for c := range cssSet {
		if !jsSet[c] {
			orphan = append(orphan, c)
		}
	}
	sort.Strings(missing)
	sort.Strings(orphan)
	if len(missing) > 0 {
		t.Fatalf("mermaid SVG 类 %s 缺少 .md-preview 深色覆盖，会以纸面米黄落在深色卡片上", strings.Join(missing, ", "))
	}
	if len(orphan) > 0 {
		t.Fatalf("style.css 里的 mermaid 深色规则 %s 已无生产者（JS 不再打这个类）", strings.Join(orphan, ", "))
	}
}

// TestMermaidDarkCardIsNotWhite 深色图卡底色不得是白（这条规则一旦被删，
// 全局 .md-mermaid 的 #ffffff 会直接透出来，就是「md 预览里一整块白卡片」的原始毛病）。
func TestMermaidDarkCardIsNotWhite(t *testing.T) {
	css := readStatic(t, "style.css")
	scope := reMmDarkScope.FindString(css)
	if scope == "" {
		t.Fatalf("style.css 缺少 .fullscreen-modal .md-preview .md-mermaid 规则（白底会盖过深色文档风）")
	}
	tail := darkCardBackground(t, scope)
	if tail == "#ffffff" || tail == "#fff" || tail == "white" {
		t.Fatalf("深色图卡底色被改回白：%s", scope)
	}
}

func darkCardBackground(t *testing.T, scope string) string {
	t.Helper()
	i := strings.Index(scope, "background:")
	if i < 0 {
		t.Fatalf("深色图卡规则没有声明 background：%s", scope)
	}
	rest := strings.ToLower(scope[i+len("background:"):])
	if end := strings.IndexAny(rest, ";}"); end >= 0 {
		rest = rest[:end]
	}
	return strings.TrimSpace(rest)
}

// ---- vendor/mermaid（真 dagre 布局）一侧的契约 ----

// mermaid 渲染器实际写进 DOM 的类名，深色预览必须逐条覆盖到。
// 升级/替换 mermaid 时若类名改了，这里立刻红（表现是「图又变回浅色，还以为是缓存」）。
//
// 这份清单是在浏览器里真渲染一张 ReAct 图（9 节点 / 8 边，含圆柱、菱形、圆角、
// 带标签边）后从 SVG 的 class 全集里挑出「会被 paint 的那些」得到的，不是照文档抄的。
// 两条踩过的坑记在这里：
//   - flowchart-v2 的边是 `g.edgePaths > path.flowchart-link`，**没有** v1 的 `.edgePath`
//     包装层（选了它等于写死 CSS，实测 svg.querySelectorAll('.edgePath') 为 0）；
//   - htmlLabels 默认开启，边标签是
//     `g.edgeLabel > div.labelBkg > span.edgeLabel > p`，mermaid 的 rgba(244,221,255) 浅色底
//     按「#渲染id .edgeLabel p」画在最内层那个**没有 class** 的 p 上。类名为空 ⇒ 绕开一切
//     类选择器，所以只整外层 .edgeLabel / .labelBkg 两层不够，p 与 rect 都要单独列出
//     （表现就是「深色卡上边标签是浅紫底 + 亮字，文字看不见」）。
var mermaidDarkSelectors = []string{
	".md-mermaid .node rect",
	".md-mermaid .node polygon",
	".md-mermaid .node path",
	".md-mermaid .nodeLabel",
	".md-mermaid .edgePaths path",
	".md-mermaid .flowchart-link",
	".md-mermaid .edgeLabel",
	".md-mermaid .labelBkg",
	".md-mermaid .edgeLabel p",
	".md-mermaid .edgeLabel rect",
	".md-mermaid .cluster rect",
	".md-mermaid marker path",
	".md-mermaid marker circle",
	".md-mermaid marker polygon",
}

// mermaid 11 flowchart-v2 里已不存在的类：写进 CSS 就是死规则，靠前端死码围栏也拦不住
// （vendor 包里这些字符串仍然作为其他图型/旧渲染器的分支存在）。
var mermaidDeadSelectors = []string{".md-mermaid .edgePath"}

func TestVendoredMermaidIsShippedAndLazyLoaded(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("static", "vendor", "mermaid.min.js"))
	if err != nil {
		t.Fatalf("缺少 vendor/mermaid.min.js（md 预览的 dagre 布局靠它）：%v", err)
	}
	if len(b) < 1_000_000 {
		t.Fatalf("vendor/mermaid.min.js 只有 %d 字节，不像完整包", len(b))
	}
	// 该包是 IIFE + globalThis 赋值（不是 ESM），所以 app.js 用 <script src> 懒加载即可
	if !strings.Contains(string(b), `globalThis["mermaid"]`) {
		t.Fatalf("vendor 包不再导出 globalThis[\"mermaid\"]，app.js 的懒加载会静默失效")
	}
	js := readStatic(t, "app.js")
	if !strings.Contains(js, "vendor/mermaid.min.js") {
		t.Fatalf("app.js 不再引用 vendor/mermaid.min.js（dagre 布局没接上）")
	}
	if !strings.Contains(js, "startOnLoad: false") {
		t.Fatalf("mermaid.initialize 必须 startOnLoad:false —— 否则它会去找 .mermaid 源码节点，与我们的占位图机制打架")
	}
	if strings.Contains(js, "securityLevel: 'loose'") || strings.Contains(js, `securityLevel: "loose"`) {
		t.Fatalf("securityLevel 不得放宽：气泡里的 mermaid 源码来自模型输出，loose 会让 htmlLabels 走 innerHTML")
	}
}

func TestMermaidDarkScopeCoversRendererClasses(t *testing.T) {
	css := readStatic(t, "style.css")
	var missing []string
	for _, s := range mermaidDarkSelectors {
		if !hasCssSelector(css, s) {
			missing = append(missing, s)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("深色预览缺少 mermaid 渲染选择器 %s 的覆盖，图会以 mermaid 原生浅色出现在深色卡上", strings.Join(missing, ", "))
	}
	var dead []string
	for _, s := range mermaidDeadSelectors {
		if hasCssSelector(css, s) {
			dead = append(dead, s)
		}
	}
	if len(dead) > 0 {
		t.Fatalf("style.css 里的 %s 是死选择器：mermaid 11 的 flowchart-v2 不再产出 .edgePath 节点", strings.Join(dead, ", "))
	}
}

// hasCssSelector 判断 CSS 里是否存在「正好以该选择器结尾」的规则片段。
// 必须带类名字符边界：mermaid 的 .labelBkg 与 .labelBkgX 是不同元素，裸 strings.Contains
// 会因为前缀相同放过被改名的类，围栏就形同虚设（.edgePath 同理，它是 .edgePaths 的前缀）。
// RE2 不支持负向断言，所以逐个命中点后自行检查后继字符。
func hasCssSelector(css, sel string) bool {
	for i := 0; ; {
		j := strings.Index(css[i:], sel)
		if j < 0 {
			return false
		}
		end := i + j + len(sel)
		if end >= len(css) || !isCssIdentByte(css[end]) {
			return true
		}
		i = end
	}
}

func isCssIdentByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_'
}
