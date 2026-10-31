package web

// 能力自检「预览文字区域」这一族的静态围栏。
//
// 命题（用户 2026-10-28 截图口径逐字：「增加一个预览按钮，点击能框出图片文字区域」）：
// OCR 结果里的 blocks[].rect 要能在那张图上显形。2026-10-29 用户改了形状（「预览改成弹出式窗体，
// 标注位置错位估计图片被缩放了」），三条裁定里 ① 换形、②③ 一字未动：
// ① 弹出式：预览层挂在**宿主 #capabilityTestModal 内部**（绝对定位），不回 body 那一层；
// ② 入口按**形状**给（认 blocks[].rect，不硬编 image_ocr）；
// ③ 画不出来时按钮显形但禁用，理由写在 title 里。
//
// 为什么要有这条静态围栏：这一族坏的方式全是**静默**的，而且每一条都有过先例——
//   - 往 body 上多挂一层新遮罩：编译照过、页面照开，只是从此要回 static_dialog_ceiling_fence_test.go
//     那条全称判据里登记；不登记就出现「确认框画在预览底下」那种 2026-10-28 用户报的病。
//   - 退回结果格里就地画：那是 2026-10-29 被用户改掉的那一版，框会被结果格的内距与滚动裁掉。
//   - 按工具名登记入口：将来第二条产 rect 的工具进来时没有预览，且没人会红（上一轮 confirm 数漏两处同族）。
//   - 把 rect 当成归一值 / 显示像素：框会画在图上但位置全错，肉眼看着「差不多」，缩放一下才发现
//     （这一条正是 2026-10-29 用户报「错位」的根因，换算已下沉到 engine/ocr_reply_rect.go）。
//   - 取图换通道（uploads、知识库 media）：预览的图与测试的那张不是同一个文件，静默指到别处去。
// 这些都不是「跑一遍看看」能稳定发现的，所以逐条做成读盘判据。几何的**运行时**真值由 e2e 那本量
// （框的实际矩形 == rect × 显示系数），这里钉的是「不许有第二种算法、第二种出处」。
//
// 判据一律在**剥掉注释**的源码上跑：这一族的头注释里逐字写着 image_ocr、files/raw、uploads
// （那是说明，不是代码），不剥就是注释替代码说话——与 CSS 那边同一条理由。

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

const (
	// ocrJSFile 预览这一族的实现分片；ocrHostJSFile 是宿主，点击/键盘/开窗那几处钩子住在那边。
	ocrJSFile     = "static/split/app.js/13d-cap-ocr-preview.js"
	ocrHostJSFile = "static/split/app.js/13-capability-selftest.js"
	// ocrBindJSFile 宿主的关窗入口（closeCapabilityTestModal）：关宿主时要把预览窗同批收掉。
	ocrBindJSFile = "static/split/app.js/12-bind.js"
	// ocrCSSFile 预览的样式；就是天花板那一档所在的分片，所以「不新增层」这条能就地复用扫描器。
	ocrCSSFile = "static/split/style.css/23-capability-selftest.css"
	// ocrHostModalID 宿主那张全屏弹窗（.fullscreen-modal，9999 那一档）：预览层必须是它的后代。
	ocrHostModalID = "capabilityTestModal"
	// ocrResultCardID 结果格那张卡片的 id：预览层**不许**再回到它里面（2026-10-29 改判弹出式）。
	ocrResultCardID = "ctResult"
	ocrBtnID        = "ctOcrPreview"
	ocrStageID      = "ctOcrStage"
	ocrOverlayID    = "ctOcrOverlay"
	// ocrStageClassPrefix 预览那一族的选择器前缀：这一族里出现任何 z-index 都是新增了一层。
	ocrStageClassPrefix = ".ct-ocr"
)

// ocrDisabledReasons 画不出来那两种理由的文案，逐字与 title 对得上（用户裁定：显形但禁用 + title 说明）。
var ocrDisabledReasons = []string{
	"这次没传 path（走的是屏幕截图），工作目录里没有源图可指路",
	"当前是还没保存的 worker：取图通道按 worker 认工作目录",
}

// ocrForbiddenChannels 取图的禁道：只有 files/raw 与工具的 resolveInputFile 共用同一个 ctx.Resolve，
// 别的通道按别的根解析，预览会和被测图指到两个文件上。
var ocrForbiddenChannels = []string{"uploads", "/media/", "knowledge", "fetch("}

// ───────────────────────── 读盘工具 ─────────────────────────

// ocrJSCode 剥掉 JS 的 // 行注释与 /* */ 块注释，保留行数与字符串里的内容。
//
// 为什么不复用 jsStripLineComments：它只切「整行 // 注释」，本族头部那段 /** … */ 说明里
// 逐字写着 files/raw 与 uploads，留着我就会把「通道唯一」判成违规——注释替代码说话。
// 状态机认字符串：URL 拼串里的 '/' 不是注释起点。
func ocrJSCode(src string) string {
	var b strings.Builder
	bs := []byte(src)
	i := 0
	for i < len(bs) {
		c := bs[i]
		switch c {
		case '/', '"', '\'':
			if c == '/' && i+1 < len(bs) && bs[i+1] == '/' {
				for i < len(bs) && bs[i] != '\n' {
					i++
				}
				continue
			}
			if c == '/' && i+1 < len(bs) && bs[i+1] == '*' {
				i += 2
				for i < len(bs) {
					if bs[i] == '*' && i+1 < len(bs) && bs[i+1] == '/' {
						i += 2
						break
					}
					if bs[i] == '\n' {
						b.WriteByte('\n')
					} else {
						b.WriteByte(' ')
					}
					i++
				}
				continue
			}
			// 字符串：整段原样抄出去，内部不认注释。
			quote := c
			b.WriteByte(c)
			i++
			for i < len(bs) {
				if bs[i] == '\\' && i+1 < len(bs) {
					b.WriteByte(bs[i])
					b.WriteByte(bs[i+1])
					i += 2
					continue
				}
				ch := bs[i]
				b.WriteByte(ch)
				i++
				if ch == quote {
					break
				}
			}
			continue
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// ocrFuncBody 从 `function 名(` 起，按花括号配对取整段函数体（含结尾的 `}`）。
//
// 为什么不用现成的 jsFuncBody：它靠「下一个四空格缩进的 function」找右边界，而 13d 是分片顶层、
// 函数一律零缩进——边界找不到就会一路吞到文件末尾，逐函数判会退化成整文件判（那样「只在
// capOcrScale 里除一次自然宽」这种判据根本判不出来）。找不到函数头直接 Fatalf：改名不许静默失明。
func ocrFuncBody(t *testing.T, src, header string) string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("未定位到 %q（改名或换签名需同步本围栏）", header)
	}
	depth := 0
	opened := false
	inStr := byte(0)
	for j := i; j < len(src); j++ {
		c := src[j]
		if inStr != 0 {
			if c == '\\' {
				j++
				continue
			}
			if c == inStr {
				inStr = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			inStr = c
		case '{':
			depth++
			opened = true
		case '}':
			depth--
			if opened && depth == 0 {
				return src[i : j+1]
			}
		}
	}
	t.Fatalf("%q 的花括号没配上（读到文件尾）——这份分片坏了或本扫描器不认它的写法", header)
	return ""
}

// ocrCSSRuleBody 取 style.css 里某个扁平规则的正文。规则找不到就 Fatalf，
// 判据不许在空集上通过（「没有 z-index」和「那条规则被人删了」长得一模一样）。
func ocrCSSRuleBody(t *testing.T, src, selector string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(selector) + `\s*\{([^}]*)\}`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("%s 里找不到 %s 这条规则：判据无法定位，拒绝在空集上通过", ocrCSSFile, selector)
	}
	return m[1]
}

// ocrHTMLAncestries 扫 index.html，返回「带 id 的元素 → 它的祖先 id 链（由近及远）」。
// 先抹掉 <!-- --> 与 <script>/<style> 正文：内联脚本里的 `<` 会被当成标签，把栈推歪。
func ocrHTMLAncestries(t *testing.T, html string) map[string][]string {
	t.Helper()
	code := regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAllString(html, " ")
	// RE2 没有反向引用，</\1> 那种写法在编译期就炸：两种块各来一条。
	for _, block := range []string{`(?is)<script\b[^>]*>.*?</script>`, `(?is)<style\b[^>]*>.*?</style>`} {
		code = regexp.MustCompile(block).ReplaceAllString(code, "")
	}
	var (
		stack []ocrHTMLNode
		out   = map[string][]string{}
	)
	for _, m := range regexp.MustCompile(`(?s)<(/?)([a-zA-Z][a-zA-Z0-9-]*)([^>]*)>`).FindAllStringSubmatch(code, -1) {
		closing, name, attrs := m[1] != "", strings.ToLower(m[2]), m[3]
		if closing {
			for k := len(stack) - 1; k >= 0; k-- {
				if stack[k].name == name {
					stack = stack[:k]
					break
				}
			}
			continue
		}
		id := ""
		if im := regexp.MustCompile(`(?i)\bid\s*=\s*"([^"]*)"`).FindStringSubmatch(attrs); im != nil {
			id = im[1]
		}
		if id != "" {
			out[id] = ancestorIDs(stack)
		}
		if isVoidHTML(name) || strings.HasSuffix(strings.TrimSpace(attrs), "/") {
			continue
		}
		stack = append(stack, ocrHTMLNode{name: name, id: id})
	}
	return out
}

// ancestorIDs 栈 → 由近及远的祖先 id 链（无名节点跳过，它们不点名也点不到）。
// ocrHTMLNode 扫 HTML 用的栈节点：name 用来配 </div> 这类闭合，id 只把非空的收进祖先链。
type ocrHTMLNode struct{ name, id string }

func ancestorIDs(stack []ocrHTMLNode) []string {
	var ids []string
	for k := len(stack) - 1; k >= 0; k-- {
		if stack[k].id != "" {
			ids = append(ids, stack[k].id)
		}
	}
	return ids
}

// isVoidHTML 自闭合元素清单：它们不进栈，否则栈再也弹不回来（后面的祖先链全歪）。
func isVoidHTML(name string) bool {
	switch name {
	case "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
		return true
	}
	return false
}

// ocrHasAncestor 祖链里有没有某个 id。
func ocrHasAncestor(chain []string, id string) bool {
	for _, a := range chain {
		if a == id {
			return true
		}
	}
	return false
}

// ───────────────────────── 判据 ─────────────────────────

// TestOCRPreviewScannersBiteItself 先自证三把尺子会咬，再谈判决（本仓每一把新尺子的出厂规矩）。
// 四件事各打一枪：注释剥干净、函数体按花括号单独切出来、id 的祖先链含父与祖父、void 元素不歪栈。
func TestOCRPreviewScannersBiteItself(t *testing.T) {
	js := ocrJSCode(`
var a = 1; // 这条说明写着 uploads 与 image_ocr
/* 块注释里的 files/raw 也不算代码 */
function f(x) { return { q: "a//b", v: x + 7 }; }
function g() { f("}"); return 2; }
`)
	for _, forbidden := range []string{"uploads", "image_ocr", "files/raw"} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("自检：剥注释后仍留着 %q（注释替代码说话）：%q", forbidden, js)
		}
	}
	if !strings.Contains(js, `"a//b"`) {
		t.Fatalf("自检：字符串里的 // 被当成注释吃掉了 ⇒ 通道判会误报：%q", js)
	}
	if body := ocrFuncBody(t, js, "function f(x) {"); !strings.Contains(body, "x + 7") || strings.Contains(body, "function g") {
		t.Fatalf("自检：函数体越界（含 g 就是零缩进边界坏了）或丢了正文：%q", body)
	}
	// 字符串里的 } 不许把函数体提前关掉。
	if body := ocrFuncBody(t, js, "function g() {"); !strings.Contains(body, "return 2") {
		t.Fatalf("自检：g 的函数体没读到 return（被 f 里的字符串括号提前收尾）：%q", body)
	}

	html := ocrHTMLAncestries(t, `
<div id="host"><div class="h"><div id="card"><img id="voidKid" src="x"><span id="deep"></span>
<script>if (a < b) { c("</div>"); }</script><b id="after"></b></div></div></div>`)
	if got := html["deep"]; len(got) != 2 || got[0] != "card" || got[1] != "host" {
		t.Fatalf("自检：deep 的祖先链应为 [card host]（由近及远），实际 %v（整个 map：%v）", got, html)
	}
	// 无 id 的那层 <div class="h"> 不进链（它点不了名）；img 不入栈，所以它后面的 deep 仍看见同一个父。
	if got := html["voidKid"]; len(got) != 2 || got[0] != "card" || got[1] != "host" {
		t.Fatalf("自检：void 元素 img 不入栈，它的祖先链应是 [card host]，实际 %v", got)
	}
	// script 正文里那句 c("</div>") 若被当成标签，card 会提前弹栈，after 的祖先链就少一层。
	if got := html["after"]; len(got) != 2 || got[0] != "card" || got[1] != "host" {
		t.Fatalf("自检：<script> 正文没抹干净（after 的祖先链应为 [card host]，实际 %v，map：%v）", got, html)
	}
	// 祖先判自己也要咬：不许把「挂在 host 里」判成「挂在 card 里」。
	if ocrHasAncestor(html["deep"], "host") != true || ocrHasAncestor(html["deep"], "nonexistent") != false {
		t.Fatalf("自检：ocrHasAncestor 判反了（deep 的链 %v）", html["deep"])
	}
}

// TestOCRPreviewPopupLivesInsideHost 判据①：预览是宿主的**内部**弹层，不许新增层、不许退回结果格。
//
// 三个出处一起钉：HTML 里预览层必须是 #capabilityTestModal 的后代且不在 #ctResult 里；
// JS 不许往 body 上 append；CSS 里 .ct-ocr* 那几条规则一条 z-index 都不许写。少任何一条，将来都会出现
// 「预览压过确认框」或「确认框画在预览底下」——后者就是用户 2026-10-28 报的那个病。
func TestOCRPreviewPopupLivesInsideHost(t *testing.T) {
	anc := ocrHTMLAncestries(t, readStatic(t, "index.html"))
	for _, id := range []string{ocrOverlayID, ocrStageID} {
		chain := anc[id]
		if !ocrHasAncestor(chain, ocrHostModalID) {
			t.Errorf("%s 不在宿主 #%s 内部（祖先链 %v）：它升到了 body 那一层，"+
				"必须去 static_dialog_ceiling_fence_test.go 的全称判据里登记层序", id, ocrHostModalID, chain)
		}
		if ocrHasAncestor(chain, ocrResultCardID) {
			t.Errorf("%s 又回到了结果格 #%s 里（祖先链 %v）：2026-10-29 用户把预览改成了弹出式，"+
				"就地画会被结果格的内距与滚动裁掉", id, ocrResultCardID, chain)
		}
	}
	// 预览那枚钮还留在结果格的表头（入口没搬家，只搬了画框的地方）。
	if !ocrHasAncestor(anc[ocrBtnID], ocrResultCardID) {
		t.Errorf("%s 不在结果格 #%s 里了（祖先链 %v）：入口挪走之后用户找不到预览", ocrBtnID, ocrResultCardID, anc[ocrBtnID])
	}

	code := ocrJSCode(readRepoFile(t, ocrJSFile))
	if strings.Contains(code, "document.body.appendChild") {
		t.Error("13d 出现了 document.body.appendChild：预览改成了往 body 挂层，与「弹层挂在宿主内部」相反，且要登记层序")
	}

	css := cssCommentsBlank(lf(readRepoFile(t, ocrCSSFile)))
	rules, withZ := 0, []string{}
	for _, d := range scanCSSZIndex(css, ocrCSSFile) {
		if strings.Contains(d.selector, ocrStageClassPrefix) {
			withZ = append(withZ, d.selector)
		}
	}
	rules = len(regexp.MustCompile(`(?m)^(\.ct-ocr[^{]*)\{`).FindAllStringSubmatch(css, -1))
	if rules < 3 {
		t.Fatalf("%s 里只扫到 %d 条 .ct-ocr* 规则（<3 说明选择器改名或整块被删）：判据失明，不许报绿", ocrCSSFile, rules)
	}
	if len(withZ) > 0 {
		t.Errorf("预览那几条规则写了 z-index（%v）：叠层靠「排在 .modal-body 之后的绝对定位层」就地叠，"+
			"一旦带上 z 就进了全仓层序，要回天花板那条全称判据登记", withZ)
	}
	// 宿主内部那一层是 position:absolute 才压得住测试窗体；写 static/relative 就退回文档流。
	if body := ocrCSSRuleBody(t, css, ".ct-ocr-overlay"); !strings.Contains(body, "position: absolute") {
		t.Errorf(".ct-ocr-overlay 不再是 position: absolute（正文 %q）：它要压在整个测试窗体之上", strings.TrimSpace(body))
	}
}

// TestOCRPreviewEntryIsShapeNotToolName 判据②：入口按形状给，不许按工具名登记（用户的裁定）。
// 代码里出现 image_ocr 就等于把这一族关死在一个工具上——第二条产 rect 的工具进来时没有预览，且不红。
func TestOCRPreviewEntryIsShapeNotToolName(t *testing.T) {
	code := ocrJSCode(readRepoFile(t, ocrJSFile))
	if strings.Contains(code, "image_ocr") {
		t.Error("13d 的代码里出现了 image_ocr：入口改成了按工具名判，与 2026-10-28 的裁定（凡结果带 blocks[].rect 都显形）相反")
	}
	body := ocrFuncBody(t, code, "function readCapOcrShape(resultText) {")
	for _, need := range []string{"d.blocks", "Array.isArray", "isFinite"} {
		if !strings.Contains(body, need) {
			t.Errorf("readCapOcrShape 不再认 %s：形状判据被换掉了（它必须只看结果 JSON 的结构）", need)
		}
	}
	for _, noName := range []string{"toolId", "data-name", "getAttribute"} {
		if strings.Contains(body, noName) {
			t.Errorf("readCapOcrShape 里出现了 %s：形状判据混进了身份判据，会长回「按工具名登记」那一条", noName)
		}
	}
}

// TestOCRPreviewScaleIsTheOnlyGeometrySource 判据③④：rect 是原图像素，缩放只有一处算法。
//
// 这是这一族最容易静默坏的一条：engine.TextBlock 的 X/Y/W/H 是**原图像素**（top-left 原点 + 宽高为
// 延伸量），CSS 把图缩到视口上限，框必须跟着同一个系数走。写成归一值/显示像素，或第二处自己乘一个数，
// 框照样画得出来——只是位置随窗口大小漂。归一值那一侧由 engine/ocr_reply_rect.go 一次性换成像素，
// 这里只认「原图像素」这一种货币（2026-10-29 错位就是这个货币混了）。
func TestOCRPreviewScaleIsTheOnlyGeometrySource(t *testing.T) {
	code := ocrJSCode(readRepoFile(t, ocrJSFile))

	shape := ocrFuncBody(t, code, "function readCapOcrShape(resultText) {")
	for _, k := range []string{"r.x", "r.y", "r.w", "r.h"} {
		if !strings.Contains(shape, k) {
			t.Errorf("readCapOcrShape 不再校验 %s：四把 key 少一把，缺那一把的结果会被当成可画（画出一条 0 宽的框）", k)
		}
	}
	for _, wrong := range []string{"rect.left", "rect.top", ".x1", ".y2"} {
		if strings.Contains(code, wrong) {
			t.Errorf("代码里出现了 %s：rect 的形状是 top-left 原点 + 宽高为延伸量，没有 left/top/角点这套 key", wrong)
		}
	}

	scale := ocrFuncBody(t, code, "function capOcrScale(img) {")
	if got := strings.Count(code, "naturalWidth"); got != 1 {
		t.Errorf("naturalWidth 在 13d 出现 %d 次（应为 1，且只在 capOcrScale 里）：缩放系数有了第二个出处", got)
	}
	if !strings.Contains(scale, "clientWidth") || !strings.Contains(scale, "nat") {
		t.Error("capOcrScale 不再是「显示宽 ÷ 自然宽」那唯一一条换算")
	}
	// clientWidth 作为「图出来了没」的守卫可以到处读（relayout 就要读它），**除法**只能有一处。
	if got := strings.Count(code, "clientWidth /"); got != 1 || !strings.Contains(scale, "clientWidth /") {
		t.Errorf("显示宽÷自然宽那条除法出现 %d 次且未落在 capOcrScale 内（应为 1 次且在函数体内）：缩放有了第二种算法", got)
	}

	box := ocrFuncBody(t, code, "function capOcrBoxStyle(r, scale) {")
	if got := strings.Count(code, "* scale"); got != 4 || strings.Count(box, "* scale") != 4 {
		t.Errorf("「× scale」共 %d 处（capOcrBoxStyle 内 %d 处，应各为 4）：少一处会漏缩放那条边，多一处就是有人在外头又乘了一遍",
			got, strings.Count(box, "* scale"))
	}
	paint := ocrFuncBody(t, code, "function paintCapOcrBoxes(frame, img, blocks) {")
	if got := strings.Count(code, "+ 'px'"); got != 4 || strings.Count(paint, "+ 'px'") != 4 {
		t.Errorf("写回四条边的 + 'px' 共 %d 处（paintCapOcrBoxes 内 %d 处，应各为 4）", got, strings.Count(paint, "+ 'px'"))
	}
	// 两个几何函数体内除 1 以外不许有数字字面量：写死一个像素常数（偏移、内边距、百分比）都在这里红。
	for _, pair := range [][2]string{{"capOcrBoxStyle", box}, {"paintCapOcrBoxes", paint}} {
		for _, n := range regexp.MustCompile(`\d+`).FindAllString(pair[1], -1) {
			if n != "1" {
				t.Errorf("%s 里出现数字字面量 %s：尺寸的唯一口径是 rect × capOcrScale，写死常数在别的窗口宽度下必然错位",
					pair[0], n)
			}
		}
	}
}

// TestOCRPreviewDisabledReasonsAreVisible 判据⑤⑦：画不出来要「看得见为什么」（用户的第三条裁定）。
//
// 两条理由文案逐字钉住（title 是用户唯一读得到的东西）；禁用与解除的顺序钉住（少了 disabled=false，
// 换一次能画的结果后按钮还是灰的）；CSS 的 :disabled:hover 不许亮（变色会被读成「能点」）。
func TestOCRPreviewDisabledReasonsAreVisible(t *testing.T) {
	code := ocrJSCode(readRepoFile(t, ocrJSFile))
	body := ocrFuncBody(t, code, "function syncCapOcrPreview(ok, resultText) {")
	for _, why := range ocrDisabledReasons {
		if !strings.Contains(body, why) {
			t.Errorf("禁用理由 %q 不在了：按钮变灰却读不出为什么，等于「按钮坏了」", why)
		}
	}
	_, afterReset := cutAt(t, body, "btn.disabled = false;", "解除禁用")
	_, afterGrey := cutAt(t, afterReset, "btn.disabled = true;", "置禁用")
	if !strings.Contains(afterGrey, "btn.title = why") {
		t.Error("btn.title = why 不在 btn.disabled = true 之后：置灰了却没把理由挂上去")
	}
	if strings.Contains(body, "btn.hidden = true") {
		t.Error("画不出来时把按钮藏了（btn.hidden = true）：与 2026-10-28 的裁定「显形但禁用 + title 说明」相反")
	}
	// 每次出结果都要先把上一扇预览收掉：不然换一次结果还挂着上一次那张图与那批框。
	if !strings.Contains(body, "foldCapOcrPreview();") {
		t.Error("syncCapOcrPreview 不再先收上一扇预览：换结果后弹出的还是上一张图")
	}

	css := cssCommentsBlank(lf(readRepoFile(t, ocrCSSFile)))
	dis := ocrCSSRuleBody(t, css, ".ct-copy-btn:disabled")
	if !strings.Contains(dis, "cursor: not-allowed") {
		t.Error(".ct-copy-btn:disabled 不再是不允许指针：灰钮看着还能点")
	}
	hov := ocrCSSRuleBody(t, css, ".ct-copy-btn:disabled:hover")
	if !strings.Contains(hov, "color: var(--text-dim") {
		t.Errorf(".ct-copy-btn:disabled:hover 的正文 %q 没有把 color 钉回 --text-dim：hover 变亮会被读成「能点」", strings.TrimSpace(hov))
	}
}

// TestOCRPreviewImageChannelIsFilesRawOnly 判据⑥：取图只走那条与工具同源的通道。
//
// files/raw 与工具层的 resolveInputFile 共用同一个 ctx.Resolve，这是「预览的图 == 被测的那张」的唯一保证。
// 换 uploads / 知识库 media 会按另一个根解析，图照样出来，只是不是那张。
func TestOCRPreviewImageChannelIsFilesRawOnly(t *testing.T) {
	code := ocrJSCode(readRepoFile(t, ocrJSFile))
	// 数的是 URL 那一段的形状，不是裸 token：取不到图时那句给用户看的提示里也写着 files/raw。
	if got := strings.Count(code, "/files/raw?path="); got != 1 {
		t.Fatalf("取图 URL（/files/raw?path=）在 13d 出现 %d 次（应为 1）：通道有了第二处出处或整条没了", got)
	}
	for _, bad := range ocrForbiddenChannels {
		if strings.Contains(code, bad) {
			t.Errorf("13d 出现了 %q：这不是与 resolveInputFile 同源的取图通道", bad)
		}
	}
	tog := ocrFuncBody(t, code, "function toggleCapOcrPreview() {")
	if !strings.Contains(tog, "img.src = API") || !strings.Contains(tog, "encodeURIComponent") {
		t.Error("img.src 不再由 API + encodeURIComponent 拼出：path 里有中文或空格就会指到错文件（或炸开）")
	}
	if !strings.Contains(tog, "/files/raw?path=") {
		t.Error("取图 URL 的查询键不再是 path：后端那条通道只认 path")
	}
	// 图是异步到的：load/error 可能晚于用户关窗，两个回调都必须先看这扇窗还开着没。
	if got := strings.Count(tog, "if (overlay.hidden) return;"); got != 2 {
		t.Errorf("toggleCapOcrPreview 里「已收起就早退」出现 %d 处（应为 2：load 与 error 各一处）——"+
			"缺一处就是关掉后又被异步回调弹回来/画进已摘掉的框", got)
	}
}

// TestOCRPreviewWiringInHostShard 判据⑧：五处钩子必须还接在宿主上。
//
// 分片之间靠同一个 IIFE 作用域互相调用，改名或漏挂是编译期抓不到的（宿主里没有声明、13d 里没有调用点），
// 症状是「点了没反应」或「关了宿主还能看见预览」——与本轮开头用户报的那条同形。
func TestOCRPreviewWiringInHostShard(t *testing.T) {
	host := ocrJSCode(readRepoFile(t, ocrHostJSFile))
	bind := ocrJSCode(readRepoFile(t, ocrBindJSFile))
	code := ocrJSCode(readRepoFile(t, ocrJSFile))
	hooks := []struct{ file, anchor, why string }{
		{ocrHostJSFile, "if (e.target.id === 'ctOcrPreview') toggleCapOcrPreview();", "点击委派（钮在 13d 实现，宿主只过一道点击）"},
		{ocrHostJSFile, "capLastRun = { args: args, workerId: workerId };", "执行入参落账（预览要知道 path 与 workerId）"},
		{ocrHostJSFile, "syncCapOcrPreview(ok, ok ? result : '');", "每次出结果都同步那枚钮"},
		{ocrHostJSFile, "if (e.target.closest('#ctOcrClose') || e.target.id === 'ctOcrOverlay') foldCapOcrPreview();", "✕ 与点遮罩的收口（svg 子节点要靠 closest）"},
		{ocrHostJSFile, "if (foldCapOcrPreview()) return;", "Esc 两层：先收预览、再收宿主"},
		{ocrBindJSFile, "foldCapOcrPreview();", "关宿主时同批收掉预览（旧预览不许活到下一次开窗）"},
	}
	for _, h := range hooks {
		src := host
		if h.file == ocrBindJSFile {
			src = bind
		}
		if !strings.Contains(src, h.anchor) {
			t.Errorf("%s 里少了钩子 %s（%s）：这一族会静默失灵", h.file, h.anchor, h.why)
		}
	}
	// Esc 的顺序是承重墙：先收预览、再收宿主（同一键一下全关，用户想只关预览就做不到了）。
	_, afterFold := cutAt(t, host, "if (foldCapOcrPreview()) return;", "Esc 先收预览")
	if !strings.Contains(afterFold, "closeCapabilityTestModal();") {
		t.Error("Esc 分支里 foldCapOcrPreview 之后没有 closeCapabilityTestModal：预览吞掉了 Esc，宿主窗体关不掉")
	}
	for _, fn := range []string{"toggleCapOcrPreview", "syncCapOcrPreview", "readCapOcrShape", "capOcrScale", "paintCapOcrBoxes", "foldCapOcrPreview"} {
		if !strings.Contains(code, "function "+fn+"(") {
			t.Errorf("13d 不再定义 %s：宿主那边的调用点会变成 ReferenceError", fn)
		}
	}
	if _, err := os.Stat(ocrJSFile); err != nil {
		t.Fatalf("%s 不在了：%v", ocrJSFile, err)
	}
}

// TestOCRPreviewNodesStartHidden 判据⑨：预览那两处缺省必须带 hidden，且 [hidden] 真能收起来。
//
// 宿主那层是 display:flex 的遮罩：只带 hidden 不写 [hidden]{display:none} 的话，弹层一进页面就
// 蒙住整个测试窗体（flex 会盖掉 UA 的 hidden）。stage 不必自己带 hidden —— 它是遮罩的后代。
func TestOCRPreviewNodesStartHidden(t *testing.T) {
	html := readStatic(t, "index.html")
	for _, id := range []string{ocrBtnID, ocrOverlayID} {
		m := regexp.MustCompile(`(?is)<[a-zA-Z]+[^>]*\bid\s*=\s*"` + regexp.QuoteMeta(id) + `"[^>]*>`).FindString(html)
		if m == "" {
			t.Fatalf("index.html 里找不到 id=%s 的那个开标签：判据无法定位", id)
		}
		if !strings.Contains(strings.ToLower(m), "hidden") {
			t.Errorf("%s 的开标签缺省没带 hidden：%q——未展开时会占一块位置（遮罩那层会直接蒙住窗体）", id, strings.TrimSpace(m))
		}
	}
	css := cssCommentsBlank(lf(readRepoFile(t, ocrCSSFile)))
	if body := ocrCSSRuleBody(t, css, ".ct-ocr-overlay[hidden]"); !strings.Contains(body, "display: none") {
		t.Errorf(".ct-ocr-overlay[hidden] 的正文 %q 不是 display:none：上面那条 display:flex 会盖掉 UA 的 hidden 默认值",
			strings.TrimSpace(body))
	}
}
