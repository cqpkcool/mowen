package web

// 「表单里的勾选框被画成文本框」这一族的围栏（2026-10-26 截图：约束节点「必须写出内容的栏目」
// 那 8 枚勾选项，每枚是一个 78×36 的白方块，文字被挤到方块下面竖排成两行）。
//
// 为什么要静态围栏（几何本身是浏览器量的，见下）：这个坏法由两条基线规则合谋——
//   · .form-group input 给了文本控件的皮肤（width:100% + height:36px + 内距 + 边框）；
//   · .form-group label 的 display:block（特指度 0,1,1）压过 03 片那条裸 .switch（0,1,0）。
// 两条各自都「像是对的」：单独看第一条，它服务了整站的输入框；单独看第二条，它是标签的默认排版。
// 合起来才把复选框撑成白条。仓库里此前已有四处局部补丁（.worker-check / .cap-item /
// .cfg-check-row / 22 的 scheduled-tasks）各修自己那一族，基线一直没排掉 checkbox ——
// 于是第五族（.switch，7 处）中招。这一本钉的是**基线**，不是第七处补丁。
//
// 判据分两层：
//   ① 静态（本文件）：选择器齐不齐、尺寸只有一个出处 —— 防「改回原样」和「再抄一份」；
//   ② 计算值（真机量过，账面写进本文件末尾那条注释）：框 15×15、标签一行、文本框照旧 100%×36。
// 静态层不声称能证明布局，它只证明「这四半条规则都还在，且只有一处」。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	// formSkinCSSName 两条基线规则与本次新增那两条的所在分片（01 是全站表单皮肤的唯一出处）。
	formSkinCSSName = "static/split/style.css/01-base-theme-forms.css"
	// switchBaseCSSName 裸 .switch 那条（display/字号/颜色）的所在分片：它只管外观，不许管尺寸。
	switchBaseCSSName = "static/split/style.css/03-dock-files-lists.css"
	// switchLabelSelector 本次新增：勾选项当标签用时，宽度回到内容宽。
	switchLabelSelector    = ".form-group label.switch {"
	switchLabelRadioSuffix = ".form-group label.switch input[type=radio] {"
)

// declBlockOf 取出某个选择器后面的声明块（到第一个 '}' 为止）。
// 选择器找不到时 Fatal 而不是返回空串：空串会让下面所有 Contains 判据在空块上恒真，围栏静默失明。
func declBlockOf(t *testing.T, css, selector, what string) string {
	t.Helper()
	i := strings.Index(css, selector)
	if i < 0 {
		t.Fatalf("%s 里找不到 %s（%s）：这一族的判据没有了出处", what, selector, what)
	}
	rest := css[i:]
	end := strings.Index(rest, "}")
	if end < 0 {
		t.Fatalf("%s 的选择器 %s 后面没有收尾花括号", what, selector)
	}
	return rest[:end]
}

// declSet 把声明块拆成「一条声明 = 一个字符串」的集合（去掉分号、压掉多余空白）。
//
// 为什么不能用 strings.Contains 查声明：`min-width: 15px;` 里含 `width: 15px;` 这个子串，
// 用包含判据时「把 width 从 15px 改成 100%」这一格变异体活了下来（本台账 M6，2026-10-26 实测）。
// 逐条比对之后，属性名相同才算命中，前缀别名一律判缺。
func declSet(t *testing.T, block, what string) map[string]bool {
	t.Helper()
	i := strings.LastIndex(block, "{")
	if i < 0 {
		t.Fatalf("%s 的声明块里没有 '{{'：锚点切错了地方", what)
	}
	set := map[string]bool{}
	for _, d := range strings.Split(block[i+1:], ";") {
		if d = strings.Join(strings.Fields(d), " "); d != "" {
			set[d] = true
		}
	}
	return set
}

// ① 文本皮肤必须**只**给文本控件：:not 两枚齐，且皮肤本身没被连锅端掉。
// 少一枚 :not 就是 radio 或 checkbox 又开始吃 36px 白条；整条没了则全站输入框退回浏览器默认样子。
func TestFormFieldSkinDoesNotReachCheckboxes(t *testing.T) {
	css := readRepoFile(t, formSkinCSSName)
	// 锚点只取到 `.form-group input` 为止：两枚 :not 的先后次序不参与判定（那是等价改写，
	// 按整条选择器字面钉会把它判红），判定看「这一条规则排掉了谁」与「它还留着什么声明」。
	block := declBlockOf(t, css, ".form-group input", formSkinCSSName)
	set := declSet(t, block, formSkinCSSName)
	for _, need := range []string{"width: 100%", "height: 36px", "padding: 0 12px"} {
		if !set[need] {
			t.Errorf("文本皮肤那条规则缺 %s：输入框的形状有了第二个出处（或整条被删）", need)
		}
	}
	// 两枚 :not 各查一次，不带 `input` 前缀：它们是串在同一个元素上的伪类链
	// （`:not([type=checkbox]):not([type=radio])`），带前缀去查第二枚会永远查不到。
	if !strings.Contains(block, ":not([type=checkbox])") || !strings.Contains(block, ":not([type=radio])") {
		t.Errorf("文本皮肤的选择器没有同时排掉 checkbox 与 radio：%s", strings.Split(block, "{")[0])
	}
	// 反证：这条规则不能再有一个「不带 :not 的 .form-group input」兄弟在别处兜底。
	for _, bare := range []string{".form-group input,", ".form-group input {"} {
		if strings.Contains(css, bare) {
			t.Errorf("%s 里还有裸选择器 %s：checkbox 会从这一条重新吃回 width:100%%/height:36px，"+
				"上面那条 :not 就成了摆设", formSkinCSSName, bare)
		}
	}
}

// ② 标签那一半：display 必须显式收回 inline-flex、margin-bottom 归零、文字不许折行。
// 这四条是一件事的四半 —— 少 display 就还是块级（03 片那条裸 .switch 特指度不够），
// 少 white-space 就还是「专业/技能」竖排两行，少 margin-bottom:0 就在换行容器里上下错位。
func TestSwitchLabelInFormGroupsIsContentWidth(t *testing.T) {
	css := readRepoFile(t, formSkinCSSName)
	block := declBlockOf(t, css, switchLabelSelector, formSkinCSSName)
	set := declSet(t, block, switchLabelSelector)
	for _, need := range []string{"display: inline-flex", "align-items: center", "margin-bottom: 0", "white-space: nowrap"} {
		if !set[need] {
			t.Errorf("%s 缺 %s：那一组勾选项就不再是「一枚框 + 一行字」的内容宽", switchLabelSelector, need)
		}
	}
}

// ③ 框本身那一半：显式 15px + 不许被 flex 拉伸，与 .worker-check input / .cap-item input 同口径。
// 只钉 checkbox 那一行不够——radio 走同一条规则，漏掉就是下一张截图。
func TestSwitchBoxIsFifteenPixelsAndNotStretchable(t *testing.T) {
	css := readRepoFile(t, formSkinCSSName)
	// 锚点停在 `input` 为止（不含 `[type=checkbox]` 那一段）：这样「radio 那一半被摘掉」会红在
	// 下面那条 radio 判据上，而不是红在「找不到锚点」上——后者证的是钉子在不在，不是覆盖全不全。
	block := declBlockOf(t, css, ".form-group label.switch input", formSkinCSSName)
	set := declSet(t, block, ".form-group label.switch input")
	for _, need := range []string{"width: 15px", "height: 15px", "min-width: 15px", "flex: 0 0 auto"} {
		if !set[need] {
			t.Errorf(".switch 里那枚框缺 %s：框宽会重新跟着容器走（内容宽这条承诺就没了）", need)
		}
	}
	hasAccent := false
	for d := range set {
		if strings.HasPrefix(d, "accent-color") {
			hasAccent = true
		}
	}
	if !hasAccent {
		t.Error(".switch 里那枚框缺 accent-color：深色底上它会画成系统默认色，与 .worker-check/.cap-item 不同口径")
	}
	if !strings.Contains(block, switchLabelRadioSuffix) {
		t.Errorf("框那条规则的选择器没同时覆盖 radio（缺 %s）：单选钮仍会吃文本皮肤", switchLabelRadioSuffix)
	}
}

// ④ 尺寸只有一个出处：裸 .switch 不许带 width/height，且 label.switch 那两条只住在 01 一片里。
// 这一条防的是「再抄一份」——第七处补丁式局部覆盖一旦长出来，改一处另一处就漂（这正是本缺陷的成因）。
func TestSwitchGeometryHasExactlyOneDefinitionSite(t *testing.T) {
	base := readRepoFile(t, switchBaseCSSName)
	block := declBlockOf(t, base, ".switch {", switchBaseCSSName)
	for _, banned := range []string{"width:", "height:"} {
		if strings.Contains(block, banned) {
			t.Errorf("%s 的裸 .switch 里写了 %s：框与标签的尺寸就有了第二个出处", switchBaseCSSName, banned)
		}
	}
	shards, err := os.ReadDir(filepath.Join("static", "split", "style.css"))
	if err != nil {
		t.Fatalf("列 style.css 分片失败：%v", err)
	}
	var owners []string
	for _, e := range shards {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join("static", "split", "style.css", e.Name()))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", e.Name(), err)
		}
		if strings.Contains(lf(string(b)), ".form-group label.switch") {
			owners = append(owners, e.Name())
		}
	}
	if len(owners) != 1 || owners[0] != filepath.Base(formSkinCSSName) {
		t.Errorf(".form-group label.switch 住在 %v（应为 [01-base-theme-forms.css]）：多一处就是第二套货币", owners)
	}
}

// ⑤ 整类覆盖：②③ 那两条只判得到「带 .switch 这个类」的标记。谁把类名摘掉，那一枚就静默
// 掉回 ① 之外（基线已排掉 checkbox，于是它变成「块级标签 + 原生 13px 框」，与本围栏判过的形状
// 不是同一个东西，而测试仍然全绿）。所以按 data 属性逐枚点名发射器还带着这个类。
func TestEveryCheckboxFamilyStillCarriesTheSwitchClass(t *testing.T) {
	// 每一行 = 一处发射器：文件 → 那段标记里必须同时出现的样子。
	family := []struct {
		rel  string
		want string
	}{
		{"static/split/agentloop.js/04a-resume-template-panel.js", `<label class="switch"><input type="checkbox" data-mc-sec=`},
		{"static/split/agentloop.js/04-node-config-rules.js", `<label class="switch"><input type="checkbox" data-dc-format=`},
		{"static/split/agentloop.js/04-node-config-rules.js", `<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgDcBg"`},
		{"static/split/agentloop.js/04-node-config-rules.js", `<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgWhole"`},
		{"static/split/agentloop.js/04-node-config-rules.js", `<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgNoTools"`},
		{"static/split/agentloop.js/04b-node-modal-form.js", `<div class="form-group"><label class="switch"><input type="checkbox" id="alEnableReflect"`},
	}
	for _, f := range family {
		src := readRepoFile(t, f.rel)
		if !strings.Contains(src, f.want) {
			t.Errorf("%s 里找不到 %s：这一枚勾选项脱离了 .switch 那一族，②③ 那两条判据就再也量不到它", f.rel, f.want)
		}
	}
	// 真机计算值账面（2026-10-26，同一份拼接后的 style.css、同一套标记，改前/改后各跑一遍）：
	//   改后 —— 框 15.0×15.0；标签 display 由 block 变 flex/inline-flex、高 20.8（一行）、
	//   宽 41.1~73.9（随栏目名长短，即内容宽）；八枚同处 y=69（同一行）；
	//   守卫项：#alCfgTrHtmlName 仍 1140×36、带边框、深色底（文本皮肤没被排掉）。
	//   改前 —— 框 78.0×36.0（单枚型那处 1140×36）；标签 block、高 64.6（两行）；行容器高 69.6。
}
