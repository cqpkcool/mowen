package web

import (
	"regexp"
	"strings"
	"testing"
)

// 这一族钉的是同一句话：**铺满整屏的那一层，上沿必须在顶部那条栏以下**。
//
// 为什么这条有后果、而不是「看着挤了一点」：无边框桌面壳里那条栏是**唯一**的拖动区，
// 也是三枚窗口钮的宿主（见 14-desktop-chrome.css 与 app.js 的 12d 分片）。弹窗一层盖上来，
// 用户手里就没有把手了 —— 拖不动、关不掉，而且没有一条报错。2026-09-28 的真机读数（探针在仓库外
// scratch/t80/，1400x800 视口、带壳标记那一页）：
//
//	基线：拖动区 -> .topbar，三枚钮各自命中自己        （栏内）
//	普通弹窗开着：四个点全部 -> #modalBasicInfo          （栏外，透明容器吃的）
//	满屏文件弹窗开着：按窗口角上那枚 ✕ 命中的是 #fmClose  （关的是文件，不是这张窗）
//	分类详情遮罩 / 目录选择遮罩 / 画布 box / 满屏调试 box：四个点同样全部落到它们身上
//
// 三条判据各挡一种失效，缺一不可：
//   - TestTopbarHeightIsOneNumber   ：让开的那一截与栏本身是两个数 ⇒ 各层「让开了」但让错量
//   - TestEachFullScreenLayerStartsBelowTheBar：点名的这几层各自退回整屏（回归）
//   - TestNoUnlistedLayerCoversTheTopbar：以后**新加**的整屏层没让开（清单漏一格的形状）
//
// 判据读的是注释剥掉之后的样式文本（与 #44 同一口径）：说明文字里写着 `inset: 0`、`100vh`
// 是这一族注释的常态（每一条都在讲「原来是什么样」），不剥就是「注释替代码作证」。

// cssLayer 是一条 CSS 规则的选择器 + 声明块（已剥注释）。
type cssLayer struct {
	sel  string
	decl string
}

// cssWithoutComments 只按**整行**判注释：CSS 里没有字符串内出现 `/*` 的写法（本仓库全部
// content: "" 都是空串），所以不处理行内注释 —— 处理了反而会把 `background: #fff; /* x */`
// 这种行的声明一起带走。
func cssWithoutComments(t *testing.T) string {
	t.Helper()
	var out []string
	inBlock := false
	for _, line := range strings.Split(readStatic(t, "style.css"), "\n") {
		t0 := strings.TrimSpace(line)
		switch {
		case inBlock:
			if strings.Contains(t0, "*/") {
				inBlock = false
			}
			continue
		case strings.HasPrefix(t0, "/*"):
			if !strings.Contains(t0, "*/") {
				inBlock = true
			}
			continue
		}
		out = append(out, line)
	}
	if len(out) < 400 {
		t.Fatalf("剥注释后只剩 %d 行样式：读法已经不对，本文件的判据全部会静默恒真", len(out))
	}
	return strings.Join(out, "\n")
}

// cssLayers 切出全部**最内层**规则块。@media / @keyframes 的嵌套因此只看到里面的步骤块
// （选择器形如 from / 50%），那些块没有 position，分类时自然出局。
func cssLayers(t *testing.T, css string) []cssLayer {
	t.Helper()
	var out []cssLayer
	for _, m := range regexp.MustCompile(`(?s)([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		sel := m[1]
		if i := strings.LastIndexByte(sel, '}'); i >= 0 {
			sel = sel[i+1:]
		}
		sel = strings.Join(strings.Fields(sel), " ")
		if sel == "" {
			continue
		}
		out = append(out, cssLayer{sel: sel, decl: m[2]})
	}
	if len(out) < 600 {
		t.Fatalf("只解析出 %d 条 CSS 规则块：切法已经不对，下面的判据是在空集上说话", len(out))
	}
	return out
}

// valueAt 取声明块里某个属性的值（去空白）。同一属性写两次时返回**后一次**，与层叠一致。
func valueAt(decl, prop string) string {
	re := regexp.MustCompile(`(?s)(?:^|[;{\s])` + regexp.QuoteMeta(prop) + `:\s*([^;}]*)`)
	var last string
	for _, m := range re.FindAllStringSubmatch(decl, -1) {
		last = strings.Join(strings.Fields(m[1]), " ")
	}
	return last
}

// startsAtViewportTop 判「这一层的上沿就在视口顶上」：inset 的第一位或 top 是 0 / 0px。
func startsAtViewportTop(decl string) bool {
	for _, p := range []string{"inset", "top"} {
		v := valueAt(decl, p)
		if v == "" {
			continue
		}
		if isZeroLength(strings.Fields(v)[0]) {
			return true
		}
	}
	return false
}

// isZeroLength 认「0」与「0px」两种写法：它们是同一个长度，判据若只认其中一种，
// 下一次有人写成另一种就会红得莫名其妙（TB13 那格量的就是这件事）。
func isZeroLength(v string) bool { return v == "0" || v == "0px" }

// topEdge 取一条规则「上沿」那一个值：有 inset 就取它的第一位（inset 已把 top 定死了），
// 否则取 top。
//
// 为什么要这一层而不是直接钉某个属性名：这一族要拦的是**上沿落在视口顶上**，而写它的方式有
// 两种（`inset: X 0 0` 与 `top: X`），两者完全等价。点名的清单若按属性名查，把 `.fullscreen-modal`
// 从 top 换成 inset 就会红 —— 那是在钉写法，不是在钉口径，下一次有人整理这一族时会先学会
// 「别动那几行」，围栏就废了。
func topEdge(decl string) string {
	if v := valueAt(decl, "inset"); v != "" {
		return strings.Fields(v)[0]
	}
	return valueAt(decl, "top")
}

// TestTopbarHeightIsOneNumber 那条栏的高度只准有一份：变量 --topbar-h，且 .topbar 自己读它。
//
// 写第二份的地方一旦与它分叉（例如各层改成 calc(100vh - 44px)），界面上是「弹窗压住半条栏」，
// 而两边单看都自洽 —— 这类分叉最难从截图里看出来。
func TestTopbarHeightIsOneNumber(t *testing.T) {
	css := cssWithoutComments(t)
	defs := regexp.MustCompile(`--topbar-h\s*:`).FindAllString(css, -1)
	if len(defs) != 1 {
		t.Fatalf("--topbar-h 定义了 %d 次，应为 1 次：一份量写两处就是第二套货币", len(defs))
	}
	root := regexp.MustCompile(`(?s):root\s*\{([^{}]*)\}`).FindStringSubmatch(css)
	if root == nil {
		t.Fatal("找不到 :root 块：--topbar-h 已经没有落点了")
	}
	if v := valueAt(root[1], "--topbar-h"); !strings.HasSuffix(v, "px") || v == "" {
		t.Fatalf("--topbar-h 的值是 %q：必须是带单位的长度，否则各层 calc 整条失效", v)
	}
	bar := layerBySelector(t, css, ".topbar")
	for _, prop := range []string{"height", "flex"} {
		v := valueAt(bar, prop)
		if !strings.Contains(v, "var(--topbar-h)") {
			t.Errorf(".topbar 的 %s 是 %q，没读 --topbar-h：栏自己的高度与「让开的那一截」就成了两个数", prop, v)
		}
		if regexp.MustCompile(`\b\d+px`).MatchString(v) {
			t.Errorf(".topbar 的 %s 里还剩字面像素值（%q）：改档位时要改两处才会对", prop, v)
		}
	}
}

func layerBySelector(t *testing.T, css, sel string) string {
	t.Helper()
	for _, l := range cssLayers(t, css) {
		if l.sel == sel {
			return l.decl
		}
	}
	t.Fatalf("样式里找不到规则 %q（改名或换写法需同步本围栏）", sel)
	return ""
}

// 点名的这几层：容器层与遮罩层的**上沿**必须写变量，盒子层必须按父容器取 100%。
//
// 为什么两套写法都算对：盒子活在 .modal 里面，而 .modal 已经让开了 —— 盒子再写一次 --topbar-h
// 就是把同一件事在第二处再算一遍（父容器一改，它就跟着错）。
//
// 为什么前五条查的是 topEdge 而不是某个属性名：见 topEdge 那段 —— `inset: X 0 0` 与 `top: X`
// 是同一件事的两种写法，清单只认口径。
func TestEachFullScreenLayerStartsBelowTheBar(t *testing.T) {
	css := cssWithoutComments(t)
	cases := []struct {
		sel  string
		edge bool
		want string
		why  string
	}{
		{".modal", true, "var(--topbar-h)", "所有弹窗的容器：它吃点击，所以只挪盒子不解决问题"},
		{".wp-mask", true, "var(--topbar-h)", "目录选择遮罩"},
		{".worker-config-modal", true, "var(--topbar-h)", "worker 配置窗体（inset+margin:auto 居中，让开的是居中区）"},
		{".fullscreen-modal", true, "var(--topbar-h)", "满屏文件编辑弹窗：不透明、自带工具条，旧形状下窗口角上的 ✕ 按到的是它"},
		{".ctx-popup-overlay", true, "var(--topbar-h)", "分类详情遮罩"},
		{".rf-canvas-modal .modal-box", false, "100%", "画布满屏 box：父容器已让开，再写 100vh 就溢回去"},
		{".n8n-debug-modal.rf-canvas-modal .n8n-debug-box", false, "100%", "任务调试满屏 box：同上"},
	}
	for _, c := range cases {
		got := topEdge(layerBySelector(t, css, c.sel))
		prop := "上沿"
		if !c.edge {
			got = valueAt(layerBySelector(t, css, c.sel), "height")
			prop = "height"
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%s 的 %s 是 %q，不含 %s（%s）", c.sel, prop, got, c.want, c.why)
		}
	}
}

// TestNoFullScreenBoxStillUsesRawViewportHeight 任何一层的尺寸都不许再恰好等于整屏高。
//
// 判「恰好」而不是「出现 100vh」：calc(100vh - var(--topbar-h)) 是这一族的正确写法，
// 拿子串比会把五条对的判成红的（也与「100% 才是盒子该用的单位」这条口径配套）。
func TestNoFullScreenBoxStillUsesRawViewportHeight(t *testing.T) {
	css := cssWithoutComments(t)
	re := regexp.MustCompile(`(?m)[;{]?\s*(?:max-)?height:\s*100vh\s*[;}]`)
	if bad := re.FindAllString(css, -1); len(bad) > 0 {
		t.Errorf("样式里还有恰好一整屏高的声明 %v：那一截会盖住顶部那条栏", bad)
	}
}

// TestNoUnlistedLayerCoversTheTopbar 是这一族的**清单外**那一半：以后谁再加一层整屏的，
// 上沿没让开就红在这里。只点名单独构不成判据 —— 漏的那一条永远不出现在名单里。
//
// 例外只有一个：.sb-edges（八条缩放带 + 那条 1px 发丝框）。它**必须**铺满整张窗，
// 因为无边框形状没有原生边框，那八条带子是唯一的缩放把手（见 14-desktop-chrome.css），
// 而且整块 pointer-events:none，一点击都不吃。例外清单里的人得真在场上，
// 否则清单会随着文件老化成一条永久为真的判据。
func TestNoUnlistedLayerCoversTheTopbar(t *testing.T) {
	css := cssWithoutComments(t)
	allow := map[string]bool{".sb-edges": true}
	var offenders, listed []string
	seen := map[string]bool{}
	for _, l := range cssLayers(t, css) {
		if !strings.Contains(l.decl, "position:") {
			continue
		}
		if !strings.Contains(valueAt(l.decl, "position"), "fixed") || !startsAtViewportTop(l.decl) {
			continue
		}
		if allow[l.sel] {
			listed = append(listed, l.sel)
			seen[l.sel] = true
			continue
		}
		offenders = append(offenders, l.sel)
	}
	if len(offenders) > 0 {
		t.Errorf("这些整屏层的上沿还贴在视口顶上：%v —— 无边框壳里它们会把拖动区与三枚窗口钮整个拿走", offenders)
	}
	for s := range allow {
		if !seen[s] {
			t.Errorf("例外清单里的 %s 在样式里已经不是一条贴顶的 fixed 层：清单老化了，摘掉它或把该层改回来", s)
		}
	}
}

// TestSbEdgesStillSpanTheWholeWindow 是上面那条例外的正向半：这一族**不许**被顺手也让开。
// 带子让开顶部 40px，就没有「从顶边往上缩」这件事了（C8b 那格量的正是顶边归 n-resize）。
func TestSbEdgesStillSpanTheWholeWindow(t *testing.T) {
	css := cssWithoutComments(t)
	edges := layerBySelector(t, css, ".sb-edges")
	if v := topEdge(edges); !isZeroLength(v) {
		t.Errorf(".sb-edges 的上沿是 %q，必须是 0：那八条带子与那条发丝框要铺满整张窗", v)
	}
	if !startsAtViewportTop(edges) {
		t.Error(".sb-edges 不再贴视口顶沿：顶边那条缩放带没了")
	}
}
