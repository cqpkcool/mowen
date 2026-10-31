package web

// 「工具三级树改成 dock 文件树那种扁行」这一族的围栏（2026-10-30 用户裁定：
// 「把这个工具树形列表类似的列表都改成，图2 dock-acc-header 这种树形，只是图标不一样」）。
//
// 覆盖四处三级树：#ctList（能力自检）/ #toolsList（配置里的可用工具）/ #rpToolsList（角色预设）/
// #gToolsList（全局默认配置）。前两者是不同的渲染器（13 与 14c 各一套），所以叶子行那一半
// 必须两边分别点名；头部（大类/分组）与图标来源则是同一份。
//
// 为什么这些坏法是静默的（所以读盘钉，不靠 e2e 抽一屏看运气）：
//   - 叶子少补「三角空位」：图标比上面两级各左移一格，看着只是「有点不齐」，没有任何红灯；
//   - 缩放步长换成写字面数：三处各抄一份，改一处另一处就漂（正是旧盒子族那批补丁的成因）；
//   - 图标 key 少一个：该类整族落到兜底图标，页面照开；
//   - `.cap-leaf` 只写裸选择器：`.modal-body label`（0,1,1）会把 gap:6px 盖成 4px ——
//     2026-10-30 实测量出 4px，图标列一步差 4px，肉眼只当「没对齐」；
//   - 叶子复选框不收回浏览器默认外边距（4/3px）：同样把三级图标顶出竖线；
//   - 盒子那族底色/描边长回来：行又变回「紫底圆角块」，与 dock 树不是一种东西。
//
// 判据一律在剥掉行注释的源码上跑（文件头与行内说明里逐字写着 gap:6px / 16px 这些词，
// 不剥就是注释替代码说话，与 static_ocr_preview_fence_test.go 同一条理由）。

import (
	"regexp"
	"strings"
	"testing"
)

const (
	// toolTreeIconShard 图标单源：分类字形、色调类名、叶子那枚通用图标都在这里。
	toolTreeIconShard = "static/split/app.js/01c-ui-file-icons.js"
	// toolTreeConfigShard 配置侧三级树（#toolsList / #rpToolsList / #gToolsList）。
	toolTreeConfigShard = "static/split/app.js/14c-cap-tool-tree.js"
	// toolTreeSelftestShard 能力自检侧三级树（#ctList）。
	toolTreeSelftestShard = "static/split/app.js/13-capability-selftest.js"
	// toolTreeLeafShard 叶子行（buildCapItem 的 treeLeaf 分支）。
	toolTreeLeafShard = "static/split/app.js/14-model-table-config.js"
	// toolTreeBaseCSS 扁行样式（行高/缩进/图标尺寸/列距）。
	toolTreeBaseCSS = "static/split/style.css/01-base-theme-forms.css"
	// toolTreeModalCSS 能力自检列表那半（叶子行 grid 与描述缩进）。
	toolTreeModalCSS = "static/split/style.css/23-capability-selftest.css"
)

// toolTreeCode 读一份 JS 并剥掉行注释：注释里出现判据词不算「代码还在」。
func toolTreeCode(t *testing.T, rel string) string {
	t.Helper()
	return jsStripLineComments(readRepoFile(t, rel))
}

// TestToolTreeCategoryIconsCoverEveryBucket 九个大类各有一枚字形 + 一条色调，未知 key 回落 other。
// 少一条的后果是该类整族画成兜底图标（页面照开、不报错），只能靠读盘发现。
func TestToolTreeCategoryIconsCoverEveryBucket(t *testing.T) {
	src := toolTreeCode(t, toolTreeIconShard)
	keys := []string{"doc", "design", "av", "browser", "desktop", "perceive", "ops", "wechat", "other"}
	for _, k := range keys {
		if !strings.Contains(src, "\n    "+k+": '<") && !strings.Contains(src, k+": '<") {
			t.Errorf("MOWEN_TOOL_CAT_BODIES 缺分类 %q 的字形：该类会整族落成兜底图标", k)
		}
	}
	if n := strings.Count(src, "ic-tint-"); n < len(keys) {
		t.Errorf("分类色调只有 %d 处 ic-tint-*（应 ≥%d：每个大类一条，另加叶子那枚 ic-tint-plain）", n, len(keys))
	}
	// 未知 key 必须回落：新长大类时宁可画兜底图标，也不要 undefined 拼进 class（整行图标消失）。
	if !strings.Contains(src, "MOWEN_TOOL_CAT_BODIES[catKey] || MOWEN_TOOL_CAT_BODIES.other") ||
		!strings.Contains(src, "MOWEN_TOOL_CAT_TINTS[catKey] || MOWEN_TOOL_CAT_TINTS.other") {
		t.Error("mowenToolCatIcon 没有对未知分类回落 other：新分类的图标会静默消失（或色调变 undefined）")
	}
	// 颜色只住 CSS（.ic-tint-*），字形这边不许出现十六进制色号。
	body := ocrFuncBody(t, src, "function mowenToolCatIcon(") + ocrFuncBody(t, src, "function mowenToolLeafIcon(")
	if regexp.MustCompile(`#[0-9a-fA-F]{3,6}`).MatchString(body) {
		t.Error("图标构造器里出现十六进制色号：色调的唯一出处是 style.css/03 的 .ic-tint-*")
	}
}

// TestToolTreeRowsWearIconsAtTheirLevel 大类/分组/叶子三级各自带上对应的图标，且分组那级用小一号。
// 少一处就是「某一层没有图标」，两层看着一样高、只是空了一格。
func TestToolTreeRowsWearIconsAtTheirLevel(t *testing.T) {
	cfg := toolTreeCode(t, toolTreeConfigShard)
	if !strings.Contains(cfg, "toolTreeCatIconBox(parent.key, false)") {
		t.Error("配置侧大类头没挂分类图标（toolTreeCatIconBox(parent.key, false)）")
	}
	if !strings.Contains(cfg, "toolTreeCatIconBox(toolTreeParentOf(g).key, true)") {
		t.Error("配置侧分组头没挂小一号的分类图标：分组行会空一格，与大类行对不上")
	}
	self := toolTreeCode(t, toolTreeSelftestShard)
	if !strings.Contains(self, "toolTreeCatIconBox(parent.key, false)") ||
		!strings.Contains(self, "toolTreeCatIconBox(toolTreeParentOf(g).key, true)") {
		t.Error("能力自检树的两级头没挂分类图标（大类 16px / 分组 13px）")
	}
	// 小一号只能是一枚修饰类，字形不另抄：抄一份字形 = 两级图标改一处漂一处。
	if !strings.Contains(toolTreeCode(t, toolTreeIconShard), "small ? ' cap-ico-sm'") {
		t.Error("mowenToolCatIcon 没有用 cap-ico-sm 表达「小一号」：分组图标会另抄一份字形")
	}
}

// TestToolTreeLeafRowsKeepTheTwistySlotAndToolIcon 叶子行 = 三角空位 + 通用工具图标，两边渲染器都要。
// 空位是「图标落在同一条竖线上」的唯一保证；14 侧的「三角形」还必须是 hidden 的占位（不是真三角）。
func TestToolTreeLeafRowsKeepTheTwistySlotAndToolIcon(t *testing.T) {
	self := toolTreeCode(t, toolTreeSelftestShard)
	if !strings.Contains(self, "mowenTreeTwisty(false, false) + mowenToolLeafIcon()") {
		t.Error("能力自检叶子行没有「三角空位 + 通用工具图标」：第三级图标比上面两级左移一格")
	}
	leaf := toolTreeCode(t, toolTreeLeafShard)
	if !strings.Contains(leaf, "el('span', 'ftw ftw-leaf')") {
		t.Error("配置侧叶子行没补三角空位（span.ftw.ftw-leaf）：图标不落在同一条竖线上")
	}
	if !strings.Contains(leaf, "if (treeLeaf) html += mowenToolLeafIcon();") {
		t.Error("配置侧叶子行没挂通用工具图标（只对 treeLeaf 分支生效，技能/MCP 平铺列表不受影响）")
	}
	// 空位本身必须还是「藏起来的占位」：真三角会被读成「这一行还能展开」。
	if !strings.Contains(readRepoFile(t, "static/split/style.css/03-dock-files-lists.css"), ".ftw-leaf { visibility: hidden; }") {
		t.Error(".ftw-leaf 不再是隐藏占位：叶子行会画出一枚假三角")
	}
}

// TestToolTreeIndentComesFromOneStep 三处缩进都从 MOWEN_TREE_ROW_PAD / MOWEN_TREE_INDENT 派生，
// 且 13 的叶子减掉那 3px 透明左边框（不减就是第三级整体右移 3px，三级图标落不到一条线）。
func TestToolTreeIndentComesFromOneStep(t *testing.T) {
	cfg := toolTreeCode(t, toolTreeConfigShard)
	if !strings.Contains(cfg, "MOWEN_TREE_ROW_PAD + 'px'") {
		t.Error("配置侧大类头没按 MOWEN_TREE_ROW_PAD 缩进：缩进步长有了第二个出处")
	}
	if !strings.Contains(cfg, "(MOWEN_TREE_ROW_PAD + MOWEN_TREE_INDENT) + 'px'") {
		t.Error("配置侧分组头没按「一枚步长」缩进：分组的层级位置改一处漂一处")
	}
	self := toolTreeCode(t, toolTreeSelftestShard)
	if !strings.Contains(self, "(MOWEN_TREE_ROW_PAD + MOWEN_TREE_INDENT * 2 - 3) + 'px'") {
		t.Error("能力自检叶子行没减掉 .ct-list-item 那 3px 透明左边框：第三级整体右移 3px")
	}
	leaf := toolTreeCode(t, toolTreeLeafShard)
	if !strings.Contains(leaf, "(MOWEN_TREE_ROW_PAD + MOWEN_TREE_INDENT * 2) + 'px'") {
		t.Error("配置侧叶子行没按「两枚步长」缩进：第三级与组头挤在同一列")
	}
}

// TestToolTreeFlatRowsHaveNoBoxChrome 扁行的底座不许带底色/描边/圆角（圆角只留给 hover 那层）。
// 盒子那族一旦长回来，行又变成「紫底块」——那正是这次要撤掉的形状。
func TestToolTreeFlatRowsHaveNoBoxChrome(t *testing.T) {
	css := lf(readRepoFile(t, toolTreeBaseCSS))
	i := strings.Index(css, ".cap-parent-head, .cap-group-head {")
	if i < 0 {
		t.Fatal("找不到 .cap-parent-head, .cap-group-head 的基线规则（扁行的尺寸与列距都在这一条里）")
	}
	block := css[i:]
	if end := strings.Index(block, "}"); end > 0 {
		block = block[:end]
	}
	// 只禁「铺色/描边/投影」三种声明：圆角（border-radius: 6px）是 hover 那一层要用的形状，
	// 按子串禁 border 会把它一起判红。
	for _, banned := range []string{"background", "box-shadow", "border:"} {
		if strings.Contains(block, banned) {
			t.Errorf("扁行基线里写了 %s：行又变成盒子（底色只留给 hover 那一层）", banned)
		}
	}
	if regexp.MustCompile(`border-(top|right|bottom|left|color|style|width)\s*:`).MatchString(block) {
		t.Errorf("扁行基线里写了边框声明：行又变成盒子：{%s}", block)
	}
	if !strings.Contains(block, "gap: 6px") || !strings.Contains(block, "padding: 4px 9px") {
		t.Errorf("扁行基线的列距/内距不是 4px 9px + gap 6px：三级的 [三角][框][图标] 列会走样：{%s}", block)
	}
}

// TestToolTreeLeafGapBeatsModalBodyLabel 叶子行那条 gap 必须带 .cap-list 前缀。
// 裸 .cap-leaf（0,1,0）会被 .modal-body label（0,1,1）的 gap:4px 盖掉 —— 2026-10-30 真机量到 4px。
func TestToolTreeLeafGapBeatsModalBodyLabel(t *testing.T) {
	css := lf(readRepoFile(t, toolTreeBaseCSS))
	if !strings.Contains(css, ".cap-list label.cap-leaf { padding: 4px 9px; gap: 6px; }") {
		t.Error("叶子行的 gap 规则不是 .cap-list label.cap-leaf（0,2,1）：会被 .modal-body label 的 gap:4px 盖掉")
	}
	if !strings.Contains(css, ".cap-list label.cap-leaf > input[type=checkbox] {") ||
		!strings.Contains(css, "margin: 2px 0 0") {
		t.Error("叶子复选框没收掉浏览器默认外边距（4/3px）：三级图标会被顶出竖线")
	}
	// 两枚图标尺寸只有一处出处：16px 大类 / 13px 分组。
	for _, want := range []string{".cap-ico { width: 16px; height: 16px;", ".cap-ico-sm { width: 13px; height: 13px;"} {
		if n := strings.Count(css, want); n != 1 {
			t.Errorf("图标尺寸规则 %q 出现 %d 次（应为 1）：尺寸有了第二个出处", want, n)
		}
	}
}

// TestToolTreeDescAlignsUnderTheName 能力自检叶子那行描述要压在名字首字下面（42 = 14+6+16+6）。
// 跟着三角左缘（20）会让第二行比名字更靠左，一眼看过去像两列错位。
func TestToolTreeDescAlignsUnderTheName(t *testing.T) {
	css := lf(readRepoFile(t, toolTreeModalCSS))
	if !strings.Contains(css, ".ct-li-desc { grid-area: desc; padding-left: 42px;") {
		t.Error(".ct-li-desc 没有按「三角 14 + 间距 6 + 图标 16 + 间距 6 = 42px」缩进：描述比名字更靠左")
	}
}

// TestToolTreeStartsFullyCollapsed 首帧两级全收起（2026-10-30 用户裁定「所有目录结构刚打开
// 页面时，默认树形为收缩状态」，附的是 worker 弹窗能力页那八条只剩大类名的截图）。
//
// 两套渲染器各有自己的播种点，所以坏法也各是一种，且都不会报错：
//   - 13 那边是「首帧把本 tab 的每个细分组塞进 collapsedSet」那一支少写了一半（只塞分组、
//     不塞大类）⇒ 打开就是「八个大类撑开、下面二十个分组头挤成一屏」，正是用户截图里的反形状；
//   - 14c 那边是首帧播种 `_expandedParents`（旧口径「首帧只展开大类」）⇒ 三张配置面板
//     （#toolsList / #rpToolsList / #gToolsList）一打开就是撑开的，而折叠记忆按 DOM 元素存，
//     播种过一次就再也回不到收起态。
//
// 搜索仍要强制展开（那一支不写记忆）：两个方向都钉住，免得「一律收起」被理解成搜索也不展开。
func TestToolTreeStartsFullyCollapsed(t *testing.T) {
	self := toolTreeCode(t, toolTreeSelftestShard)
	seedAt := strings.Index(self, "if (!capCollapsedGroupsInited[tab]) {")
	if seedAt < 0 {
		t.Fatal("能力自检树找不到首帧播种那一支（if (!capCollapsedGroupsInited[tab])）：首帧折叠态没有唯一出处")
	}
	doneAt := strings.Index(self[seedAt:], "capCollapsedGroupsInited[tab] = true;")
	block := ""
	if doneAt > 0 {
		block = self[seedAt : seedAt+doneAt]
	}
	for _, want := range []string{
		"order.forEach(function (g) { collapsedSet.add(g); });",
		"buckets.forEach(function (b) { if (b.groups.length) collapsedParents.add(b.parent.key); });",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("能力自检首帧没把这一级塞进折叠记忆：%s —— 打开页面那一级仍会撑开", want)
		}
	}
	if !strings.Contains(self, "var expanded = searching || !collapsedParents.has(parent.key);") ||
		!strings.Contains(self, "var expanded = searching || !collapsedSet.has(g);") {
		t.Error("能力自检树的展开判定丢了 searching 这一支：搜索命中的工具会被收起的大类/分组藏住")
	}

	cfg := toolTreeCode(t, toolTreeConfigShard)
	if strings.Contains(cfg, "_treeSeeded") {
		t.Error("配置侧三级树又在首帧播种展开态（_treeSeeded）：面板一打开就是撑开的，且记忆按元素存、回不去")
	}
	if !strings.Contains(cfg, "if (!c._expandedParents) c._expandedParents = new Set();") ||
		!strings.Contains(cfg, "if (!c._expandedGroups) c._expandedGroups = new Set();") {
		t.Error("配置侧三级树的两个折叠记忆集合不是「空集合起步」：首帧不会是收起态")
	}
	// 这两层只能被两处写：点大类头收起自己、点「全部展开」扫一遍。多出第三处就是首帧播种回来了。
	if n := strings.Count(cfg, "c._expandedParents.add("); n != 2 {
		t.Errorf("配置侧 _expandedParents 有 %d 处写入（应为 2：点大类头 + 全部展开）：多出来的那处会撑开首帧", n)
	}
	if n := strings.Count(cfg, "c._expandedGroups.add("); n != 2 {
		t.Errorf("配置侧 _expandedGroups 有 %d 处写入（应为 2：点分组头 + 全部展开）：多出来的那处会撑开首帧", n)
	}
	if !strings.Contains(cfg, "var expanded = searching || c._expandedParents.has(parent.key);") ||
		!strings.Contains(cfg, "var expanded = searching || c._expandedGroups.has(g);") {
		t.Error("配置侧三级树的展开判定丢了 searching 这一支：搜索命中的工具会被收起的大类/分组藏住")
	}
}
