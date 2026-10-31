package web

// 角色预设「默认工具 + 建议画布」这条链的同源围栏。
//
// 一个工具名从内置种子声明 → 落 role_presets.default_tools 列 → 以 defaultTools 下发 →
// 在维护弹窗的工具面板里被勾出来 → 套用到员工弹窗的勾选。链上有 5 处各写各的字符串，
// 拼错哪一处都不会报错：种子写了注册表里没有的名字，界面上那颗勾永远不出现，下次保存还被
// 静默丢掉；前端把「不限制」写成空数组，套用该预设的员工就凭空得到一个零工具的角色。
// 本文件钉住能被注册表与源码静态核对的四条。
//
// loop_type 是同一条链的第六环（.sql → ensureColumn → 实体 → JSON → 前端下拉 → 新建员工的
// payload → WorkersDao 的种子入参），判法一样，见 TestRolePresetLoopTypeChainWired。

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/config"
	daoimpl "github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/tool"
)

// 三颗「有 DAO 才注册」的工具依赖：注册路径只读 DAO 的接口值、不调方法，
// 所以内嵌接口留零值即可 —— 少了它们，create_worker / create_role_preset 不进注册表，
// 「智能体管理」种子里那两个名字就会被本围栏误判成假工具。
type presetFenceWorkers struct{ daosvc.IWorkersDao }
type presetFenceModelCfgs struct{ daosvc.IModelConfigDao }
type presetFencePresets struct{ daosvc.IRolePresetDao }

// panelToolNames 复刻「维护弹窗实际能看见的工具集」：/api/tools 下发注册表全量，
// 前端再按 group 剔掉 skill / mcp 两类（它们各有自己的面板，见 14-model-table-config.js 的 EXCLUDE_GROUPS）。
func panelToolNames(t *testing.T) map[string]bool {
	t.Helper()
	reg := tool.Create(config.NewAiManagementConfig(t.TempDir()),
		&presetFenceWorkers{}, &presetFenceModelCfgs{}, &presetFencePresets{})
	out := map[string]bool{}
	for _, tl := range reg.List() {
		if g := tl.Group(); g == "skill" || g == "mcp" {
			continue
		}
		out[tl.Name()] = true
	}
	// 注册表读空时本条会退化成「全都判假工具」——先钉住前提，别把装配坏了报成文案坏了。
	if len(out) < 20 {
		t.Fatalf("注册表可见工具只有 %d 个，围栏前提已不成立（工具包改名/拆分需同步本测试）", len(out))
	}
	return out
}

// TestRolePresetSeedToolsAreSelectable 内置种子的默认工具必须都在面板可见集里。
func TestRolePresetSeedToolsAreSelectable(t *testing.T) {
	visible := panelToolNames(t)
	var names []string
	for n := range visible {
		names = append(names, n)
	}
	sort.Strings(names)

	for _, p := range daoimpl.BuiltInRolePresets() {
		if len(p.DefaultTools) == 0 {
			t.Fatalf("内置预设 %q 没声明默认工具：新库播种后它是「不限制」，维护界面上一个预勾都没有", p.Name)
		}
		seen := map[string]bool{}
		for _, name := range p.DefaultTools {
			if name == "" {
				t.Fatalf("内置预设 %q 的默认工具里有一个空名", p.Name)
			}
			if seen[name] {
				t.Fatalf("内置预设 %q 的默认工具 %q 重复声明", p.Name, name)
			}
			seen[name] = true
			if !visible[name] {
				t.Fatalf("内置预设 %q 的默认工具 %q 不在能力面板可见集里（现有 %d 个：%v）。\n"+
					"后果：界面上勾不出这一项，用户下次点保存还会把它静默丢掉", p.Name, name, len(names), names)
			}
		}
	}
}

// TestRolePresetDefaultToolsKeySharedAcrossLayers 跨语言键名同源：defaultTools 一处拼错，
// 另一处就永远读不到 —— Go 侧写 default_tools 列、下发 defaultTools，前端只认后者。
// 按次数核对而不是「文件里有这个字面量」：建/改两条路由各自都要读，读漏一条
// 的表现是「新建有默认工具、编辑保存后工具全丢」，presence 检查照不出来。
func TestRolePresetDefaultToolsKeySharedAcrossLayers(t *testing.T) {
	for _, tc := range []struct{ file, anchor string; want int }{
		{"../dao/services/role_preset.go", `json:"defaultTools"`, 1},
		{"../dao/services/role_preset.go", `o.Put("defaultTools", tools)`, 1},
		{"../web/handler/role_preset_handler.go", `Has("defaultTools")`, 2},
		{"../web/handler/role_preset_handler.go", `StrList("defaultTools")`, 2},
		{"../tool/impl/role_preset_tool.go", `Has("defaultTools")`, 1},
		{"../tool/impl/role_preset_tool.go", `StrList("defaultTools")`, 1},
	} {
		src := strings.ReplaceAll(readGo(t, tc.file), "\r\n", "\n")
		if n := strings.Count(src, tc.anchor); n != tc.want {
			t.Errorf("%s 里 %s 出现 %d 次，期望 %d 次（键名或读点被改需同步本围栏）", tc.file, tc.anchor, n, tc.want)
		}
	}
	// 列名一侧：声明 + 补列迁移两处都得有，缺一处就是新库/老库形状不一致。
	sqlSrc := readGo(t, "../dao/embed/schema-unified.sql")
	dsSrc := readGo(t, "../dao/impl/datasource.go")
	if regexp.MustCompile(`(?m)^\s*default_tools\s+TEXT NOT NULL DEFAULT ''`).FindString(sqlSrc) == "" {
		t.Error(`schema-unified.sql 未声明 default_tools TEXT NOT NULL DEFAULT ''`)
	}
	if !strings.Contains(dsSrc, `ensureColumn("role_presets", "default_tools"`) {
		t.Error(`datasource.go 未给老库补 default_tools 列`)
	}

	// 前端两处消费：保存体 + 套用预设时的 Array.isArray 判据。
	js := readStatic(t, "app.js")
	for _, want := range []string{"defaultTools: tools", "Array.isArray(p.defaultTools)"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 里缺少 %q：默认工具这条线断在前端", want)
		}
	}
}

// TestRolePresetUnlimitedIsNotZeroTools 前端把「不限制」和「限制但零工具」当成两种状态
// （applyRolePreset 用 Array.isArray 判），所以 Go 侧下发的必须是两种 JSON 形状。
func TestRolePresetUnlimitedIsNotZeroTools(t *testing.T) {
	unlimited := (&daosvc.RolePreset{ID: "x", Name: "不限制"}).ToJSON().JSON()
	if !strings.Contains(unlimited, `"defaultTools":null`) {
		t.Fatalf("DefaultTools=nil 没有下发成 null，got %q", unlimited)
	}
	empty := (&daosvc.RolePreset{ID: "y", Name: "零工具", DefaultTools: []string{}}).ToJSON().JSON()
	if !strings.Contains(empty, `"defaultTools":[]`) {
		t.Fatalf("DefaultTools=[] 没有下发成空数组，got %q：前端会当成「不限制」，零工具的角色变成全工具", empty)
	}
}

// TestStaticToolPanelsWiredForSearchAndState 每一条「可用工具」面板的两条接线：
// 容器紧邻前一兄弟元素必须是 .cap-tools-bar（bindToolsBar 只认 previousElementSibling），
// 且 _resolveStateForToolsList 认得这个 id（否则搜索框一打字就把编辑态解析成 null 而静默失灵）。
// 按类核对而非逐条钉死：再加第四面面板时不接线就会红。
func TestStaticToolPanelsWiredForSearchAndState(t *testing.T) {
	html := strings.ReplaceAll(readStatic(t, "index.html"), "\r\n", "\n")

	containers := regexp.MustCompile(`<div id="([A-Za-z0-9_]+)" class="cap-list" data-tools-list="1"`).
		FindAllStringSubmatchIndex(html, -1)
	if len(containers) < 3 {
		t.Fatalf("静态页里的工具面板容器只剩 %d 处，围栏前提已不成立", len(containers))
	}

	resolve := regexp.MustCompile(`(?s)function _resolveStateForToolsList\(.*?\n  \}\n`).FindString(readStatic(t, "app.js"))
	if resolve == "" {
		t.Fatal("app.js 里定位不到 _resolveStateForToolsList（改名/拆分需同步本围栏）")
	}
	states := map[string]bool{}
	for _, m := range regexp.MustCompile(`id === '([A-Za-z0-9_]+)'`).FindAllStringSubmatch(resolve, -1) {
		states[m[1]] = true
	}

	for _, m := range containers {
		name := html[m[2]:m[3]]
		barOpen, ok := prevSiblingOpenTag(html, m[0])
		if !ok || !strings.Contains(barOpen, `class="cap-tools-bar"`) {
			t.Errorf("#%s 的紧邻前一兄弟元素不是 .cap-tools-bar：搜索框与「全部展开」按钮绑不上（拿到 %q）", name, barOpen)
		}
		if !states[name] {
			t.Errorf("_resolveStateForToolsList 不认得 #%s：搜索框一打字就返回 null，列表不再重绘", name)
		}
	}
}

// prevSiblingOpenTag 从 at 处元素的起点往回走，返回它紧邻前一兄弟元素的开标签。
// 先要求容器前只剩空白，再按 </div> 配平往回退到那一层元素的起点 —— 中间多插任何元素都会在这里红。
func prevSiblingOpenTag(html string, at int) (string, bool) {
	head := strings.TrimRight(html[:at], " \t\n")
	if !strings.HasSuffix(head, "</div>") {
		return "", false
	}
	rest := head[:len(head)-len("</div>")]
	for depth := 1; depth > 0; {
		nextOpen := strings.LastIndex(rest, "<div")
		if nextOpen < 0 {
			return "", false
		}
		if nextClose := strings.LastIndex(rest, "</div>"); nextClose > nextOpen {
			depth++
			rest = rest[:nextClose]
			continue
		}
		depth--
		if depth == 0 {
			end := strings.Index(head[nextOpen:], ">")
			if end < 0 {
				return "", false
			}
			return head[nextOpen : nextOpen+end+1], true
		}
		rest = rest[:nextOpen]
	}
	return "", false
}

// modalNode 取出某一张弹窗节点自己的正文：从它的开标签起，到「下一张弹窗的开标签」为止。
// 按 id 点名切，不复用 static_maint_region_fence_test.go 里的 regionNode —— 那套边界只认
// 「下一张覆盖区或 Qdrant 面板」，而两张录入窗体现在正夹在 #modalRolePresets 与 #modalModelTable
// 之间，用它切会把那两张的 .modal-foot 一起算进列表那张的正文，「本体不再有底部操作条」就此失明。
// 2026-10-29 起三张维护窗变成工作区标签页，开标签多了 tabbed 这一档（.modal.region.tabbed），
// 所以起止两边的候选表都要认它 —— 少认一边就会把后面的兄弟节点整段算进这张的正文。
func modalNode(t *testing.T, html, id string) string {
	t.Helper()
	var start, mark string
	for _, m := range []string{
		`<div class="modal region tabbed" id="` + id + `" hidden>`,
		`<div class="modal region" id="` + id + `" hidden>`,
		`<div class="modal" id="` + id + `" hidden>`,
	} {
		if i := strings.Index(html, m); i >= 0 {
			start, mark = html[i+len(m):], m
			break
		}
	}
	if mark == "" {
		t.Fatalf("index.html 里找不到弹窗节点 #%s（开标签的形状变了需同步本围栏）", id)
	}
	end := -1
	for _, next := range []string{
		`<div class="modal region tabbed" `, `<div class="modal region" `, `<div class="modal" `,
	} {
		if i := strings.Index(start, next); i >= 0 && (end < 0 || i < end) {
			end = i
		}
	}
	if end < 0 {
		end = len(start)
	}
	return start[:end]
}

// TestRolePresetFormIsTwoPopupsOverTheList 2026-10-12 改形：覆盖区 #modalRolePresets 只剩列表，
// AI 新建与编辑各是一张叠在其上的居中窗体（#modalRpCreate / #modalRpEdit），与值表那张
// #modalModelForm 同形。旧判据钉的是「三步互斥切换」，那一步整条作废 —— 留着它反而会放过新形状。
//
// 这一格真正要钉住的是「单一出口」和「读数问对了对象」两件事：
//   · 开合只住在 rpCreateOpen / rpEditOpen 两个函数里，各自只管一张窗。谁都能改 hidden 的话，
//     「收掉编辑顺手把新建也关了」这类错没有第二个读者能发现；
//   · #rpForm 现在常驻显形（它不再被单独切 hidden），所以底部那行「默认工具：已勾 N 个」必须改问
//     #modalRpEdit 的 hidden —— 问 #rpForm 就等于读数永远不清零，收掉窗体后列表上还挂着上一份的计数。
func TestRolePresetFormIsTwoPopupsOverTheList(t *testing.T) {
	js := readStatic(t, "app.js")

	// ① 两个开合出口，且各只碰自己那一张。
	for _, want := range []string{
		"function rpCreateOpen(on) {",
		"$('#modalRpCreate').hidden = !on;",
		"function rpEditOpen(on) {",
		"$('#modalRpEdit').hidden = !on;",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q：录入窗体的开合没有了单一出口（或一张窗管了两层显形）", want)
		}
	}
	for _, gone := range []string{"rpSetView", "#rpListView", "#rpCreateView", "#rpBack", "#rpCancel"} {
		if strings.Contains(js, gone) {
			t.Errorf("app.js 里还留着 %q：三步互斥那一套已经作废，两套显形机制同时存在时谁后跑谁说了算", gone)
		}
	}

	// ② 读数问的是窗体，不是那张常驻显形的表单。
	hint := regexp.MustCompile(`(?s)function rpUpdateFootHint\(.*?\n  \}\n`).FindString(js)
	if hint == "" {
		t.Fatal("app.js 里定位不到 rpUpdateFootHint（读数搬家后本围栏需同步）")
	}
	if !strings.Contains(hint, "$('#modalRpEdit').hidden") {
		t.Error("rpUpdateFootHint 没有按 #modalRpEdit 的 hidden 判「表单在不在眼前」：" +
			"#rpForm 现在常驻显形，收掉窗体后那行读数会一直挂在列表上")
	}

	// ③ 接线：两个入口 + 两枚取消 + 保存，绑错函数 = 按了没反应或点开一张空表单。
	for _, want := range []string{
		`$('#rpNew').addEventListener('click', openRolePresetCreate)`,
		`$('#rpCGo').addEventListener('click', rpAutoGenerate)`,
		`$('#rpSave').addEventListener('click', saveRolePreset)`,
		`$('#rpCreateCancel').addEventListener('click', function () { rpCreateOpen(false); })`,
		`$('#rpEditCancel').addEventListener('click', showRolePresetList)`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少接线 %q", want)
		}
	}
	// 手工新建那条路已经取消：它复活意味着「新建只要一个角色名」这条裁定被推翻。
	if strings.Contains(js, "function newRolePreset") {
		t.Error("newRolePreset 又出现了：新建步应走 AI 生成，不是打开一张空表单")
	}
	// 默认工具面板的总开关必须落在保存体旁边：没有它，「限制」与「不限制」在前端就没法区分。
	if !strings.Contains(js, "#rpFCapOn") {
		t.Error(`前端已不再读 #rpFCapOn（「限制默认工具」总开关）：defaultTools 的 null/[] 之分失去来源`)
	}

	// ④ 操作钮住在卡片自己的 foot 里：这是「弹式窗体」而不是「覆盖区里换正文」的那一半形状。
	//    #rpFootHint 也一起点名：它只有编辑表单一个读者，落在覆盖区里就是一句永远空着的说明。
	html := readStatic(t, "index.html")
	for _, want := range []struct {
		modal string
		foot  []string
	}{
		{"modalRpCreate", []string{"rpCGo", "rpCreateCancel"}},
		{"modalRpEdit", []string{"rpSave", "rpEditCancel", "rpFootHint"}},
	} {
		node := modalNode(t, html, want.modal)
		_, foot := cutAt(t, node, `class="modal-foot"`, "#"+want.modal+" 的底部操作条")
		for _, id := range want.foot {
			if !strings.Contains(foot, `id="`+id+`"`) {
				t.Errorf("#%s 没有落在 #%s 的 .modal-foot 里：这张窗体的操作钮/读数没有了归属", id, want.modal)
			}
		}
	}
	// 覆盖区本体不再带底部操作条，也不该留着那几个已经没了读者的节点。
	region := modalNode(t, html, "modalRolePresets")
	if strings.Contains(region, `class="modal-foot"`) {
		t.Error("#modalRolePresets 还留着 .modal-foot：列表这一层的出口只剩标题条那枚 ✕ 与 Esc")
	}
	for _, gone := range []string{`id="rpListView"`, `id="rpCreateView"`, `id="rpBack"`, `id="rpCancel"`} {
		if strings.Contains(html, gone) {
			t.Errorf("index.html 里还有 %s：换形后它是无人切的死节点", gone)
		}
	}

	// ⑤ 层叠序号必须高于覆盖区那一档：两张录入窗体是「叠在列表之上」的，卡片画到列表下面
	//    就成了点开一张空表。判语义（严格大于）不判字面 —— 123 改成 121 时两层同高，
	//    谁盖谁由 DOM 顺序说了算，按字面各钉一个常数恰好都放过。
	zOf := func(t *testing.T, css, sel string) int {
		t.Helper()
		m := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(sel) + `\s*\{[^}]*z-index:\s*(\d+)`).FindStringSubmatch(css)
		if m == nil {
			t.Fatalf("%s 里找不到 z-index：这一族谁盖谁没有判据了", sel)
		}
		v, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s 的 z-index 不是整数：%q", sel, m[1])
		}
		return v
	}
	zRegion := zOf(t, readRepoFile(t, regionCSSName), ".modal.region")
	if zCard := zOf(t, readRepoFile(t, baseModalCSS), "#modalRpCreate, #modalRpEdit"); zCard <= zRegion {
		t.Errorf("两张录入窗体的层叠序号 %d 没有高于覆盖区 %d：卡片被列表盖住，点开新建看着是一张空列表", zCard, zRegion)
	}

	// ⑥ 整张窗开场时两张录入窗体都要复位。少一句就是第二次进来先看到上一次那张表单，
	//    而 e2e 只在开场量过一次形状，量不到「重开」这条路。
	open := regexp.MustCompile(`(?s)function openRolePresetsModal\(.*?\n  \}\n`).FindString(js)
	if open == "" {
		t.Fatal("app.js 里定位不到 openRolePresetsModal：重开时窗体复不复位没有判据了")
	}
	for _, want := range []string{"rpCreateOpen(false)", "rpEditOpen(false)"} {
		if !strings.Contains(open, want) {
			t.Errorf("openRolePresetsModal 里没有 %s：窗体重开时有一张录入窗体带着上一次的开关状态回来", want)
		}
	}
}

// TestRolePresetAutoGenerateRouteWiredEndToEnd 「AI 新建」这条链的跨语言接线：
// 前端 POST 的路径、Go 侧注册的路径、RouteTable 里的声明，三处必须拼出同一个字符串。
// 任一处写错都是一片静默 404 —— 前端只说「生成失败」，看不出是没注册还是模型没配。
func TestRolePresetAutoGenerateRouteWiredEndToEnd(t *testing.T) {
	const route = "/api/ai/role-presets/auto-generate"
	html := readStatic(t, "index.html")
	for _, id := range []string{"modalRpCreate", "rpCName", "rpCHint", "rpCGo", "rpCreateErr"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("index.html 里没有 #%s：AI 新建那张录入卡不完整", id)
		}
	}
	js := readStatic(t, "app.js")
	if !strings.Contains(js, `ROLE_PRESET_API + '/auto-generate'`) {
		t.Error("app.js 没有以 ROLE_PRESET_API 拼出 /auto-generate：路径改了没同步 Go 侧")
	}
	regSrc := readGo(t, "../web/handler/role_preset_handler.go")
	if !strings.Contains(regSrc, `r.Post(p+"/auto-generate", h.autoGenerate)`) {
		t.Error(`role_preset_handler.go 未注册 POST <前缀>/auto-generate`)
	}
	// 前缀常量还在，否则上面拼出来的路径已经不是这条 route 了。
	for _, want := range []string{`"/api/ai/role-presets"`, `PRESET_PREFIXES`} {
		if !strings.Contains(regSrc, want) {
			t.Errorf("role_preset_handler.go 里已找不到 %s：本围栏拼出的 %s 不再等于真实路径", want, route)
		}
	}
	tableSrc := readGo(t, "routes.go")
	if !strings.Contains(tableSrc, `{"POST", "`+route+`", "role_preset"}`) {
		t.Errorf("routes.go 的 RouteTable 没登记 %s（route_table_test 的表↔装配审计对它空转）", route)
	}
}

// TestPresetToolExclusionSharedAcrossLanguages 后端筛「AI 能选哪些工具」与前端筛「面板能勾哪些工具」
// 必须是同一组 group。两边各写一份、任何一边漏掉一类，就会出现「AI 选了一个界面上勾不出、
// 下次保存被静默丢掉」的工具名 —— 正是本文件开头那条链断在中间的形状。
func TestPresetToolExclusionSharedAcrossLanguages(t *testing.T) {
	goSrc := readGo(t, "../web/handler/role_preset_auto_generate.go")
	m := regexp.MustCompile(`var presetToolExcludedGroups = map\[string\]bool\{([^}]*)\}`).FindStringSubmatch(goSrc)
	if m == nil {
		t.Fatal("role_preset_auto_generate.go 里定位不到 presetToolExcludedGroups")
	}
	goGroups := map[string]bool{}
	for _, g := range regexp.MustCompile(`"([a-z_]+)"\s*:\s*true`).FindAllStringSubmatch(m[1], -1) {
		goGroups[g[1]] = true
	}
	if len(goGroups) == 0 {
		t.Fatal(`presetToolExcludedGroups 是空集：AI 会把 skill / mcp 桥接工具也当成可选工具`)
	}
	js := readStatic(t, "app.js")
	decl := regexp.MustCompile(`EXCLUDE_GROUPS\s*=\s*\{([^}]*)\}`).FindStringSubmatch(js)
	if decl == nil {
		t.Fatal("app.js 里定位不到 EXCLUDE_GROUPS（前端剔组规则改名需同步本围栏）")
	}
	jsGroups := map[string]bool{}
	for _, g := range regexp.MustCompile(`([a-z_]+)\s*:`).FindAllStringSubmatch(decl[1], -1) {
		jsGroups[g[1]] = true
	}
	if len(jsGroups) == 0 {
		t.Fatal("app.js 的 EXCLUDE_GROUPS 是空集：前端不再剔分组，本围栏只剩单向检查")
	}
	for g := range goGroups {
		if !jsGroups[g] {
			t.Errorf("Go 侧剔了分组 %q 而前端 EXCLUDE_GROUPS 没有：AI 能选到面板上勾不出的工具", g)
		}
	}
	for g := range jsGroups {
		if !goGroups[g] {
			t.Errorf("前端剔了分组 %q 而后端 presetToolExcludedGroups 没有：面板看不见的工具会被写进默认工具", g)
		}
	}
}

// TestRolePresetLoopTypeChainWired 「建议画布」这一格从库到界面的同源围栏（与 defaultTools 同一条链、
// 同一种失效形状：每一环都是字符串，拼错哪一处都不报错）。
//
// 链上有 6 处各写各的名字：.sql 声明的 loop_type 列 → ensureColumn → 实体字段 → ToJSON 的 loopType
// → 前端下拉与列表那一格 → 新建员工时带上的 payload.loopType → WorkersDao 的种子入参。
// 最坏的三格都是静默的：
//   · 前端那一格没有对应的 th ⇒ 列表画出错位（画布名落在「内置」列里），没人报错；
//   · applyRolePreset 暂存了但 saveWorker 没发 ⇒ 预设上选的画布永远不生效，看起来像「这功能没做」；
//   · 更新分支也发这一格 ⇒ 已有员工套预设会被重铺画布，用户手绘的图没了。
func TestRolePresetLoopTypeChainWired(t *testing.T) {
	// ① 列的两侧：声明 + 老库补列，缺一处就是新库有、老库没有。
	sqlSrc := readGo(t, "../dao/embed/schema-unified.sql")
	dsSrc := readGo(t, "../dao/impl/datasource.go")
	if regexp.MustCompile(`(?m)^\s*loop_type\s+TEXT NOT NULL DEFAULT ''`).FindString(sqlSrc) == "" {
		t.Error(`schema-unified.sql 未声明 role_presets.loop_type TEXT NOT NULL DEFAULT ''`)
	}
	if !strings.Contains(dsSrc, `ensureColumn("role_presets", "loop_type"`) {
		t.Error(`datasource.go 未给老库补 role_presets.loop_type 列`)
	}

	// ② 键名读点按次数核对（presence 照不出「建认了、改没认」这一类漏读）。
	for _, tc := range []struct{ file, anchor string; want int }{
		{"../dao/services/role_preset.go", `json:"loopType"`, 1},
		{"../dao/services/role_preset.go", `Put("loopType"`, 1},
		{"../web/handler/role_preset_handler.go", `Has("loopType")`, 1},
		// 预设的 create/update 两条腿 + 新建员工一条腿，共三个读者。
		{"../web/handler/role_preset_handler.go", `presetLoopTypeArg(b)`, 2},
		{"../web/handler/worker_crud_handler.go", `presetLoopTypeArg(b)`, 1},
		{"../tool/impl/role_preset_tool.go", `Has("loopType")`, 1},
		{"../dao/impl/workers_dao.go", `SeedAgentLoopOfType(d.ds.DB(), w.ID, w.SeedLoopType, wc)`, 1},
	} {
		src := strings.ReplaceAll(readGo(t, tc.file), "\r\n", "\n")
		if n := strings.Count(src, tc.anchor); n != tc.want {
			t.Errorf("%s 里 %s 出现 %d 次，期望 %d 次（键名或读点被改需同步本围栏）", tc.file, tc.anchor, n, tc.want)
		}
	}
	// SeedLoopType 不落库：workers 表没有这一列，所以实体上必须带 json:"-"（否则它会以员工字段的面目
	// 出现在 HTTP 响应里，前端就会以为能从 PUT 回写画布类型）。
	// 这一枚锚点带反引号，只能拼接：Go 的原始字符串夹不住它自己那对反引号。
	tag := "SeedLoopType string " + "`json:\"-\"`"
	if n := strings.Count(strings.ReplaceAll(readGo(t, "../dao/services/worker.go"), "\r\n", "\n"), tag); n != 1 {
		t.Errorf("worker.go 里 SeedLoopType 的 json:\"-\" 声明有 %d 处，期望 1 处", n)
	}

	js := readStatic(t, "app.js")
	// ③ 前端清单只有一个出处：拿后端那份，不抄 13 类文案。
	for _, want := range []string{
		`ROLE_PRESET_API + '/loop-types'`,
		`function rpFillLoopTypeSelect(current) {`,
		`rpFillLoopTypeSelect(p.loopType || '')`,
		`rpLoopLabel(p.loopType)`,
		// 「值不认识时回原文」那一半也要钉住：回落成「不表态」会把库里的存量脏值显示成一句假话，
		// 而那正好是这条线唯一能被用户看见的地方。
		`return hit ? hit.label : type;`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 里缺少 %q：建议画布这条线在前端断了", want)
		}
	}
	regSrc := readGo(t, "../web/handler/role_preset_handler.go")
	if !strings.Contains(regSrc, `r.Get(p+"/loop-types", h.listLoopTypes)`) {
		t.Error(`role_preset_handler.go 未注册 GET <前缀>/loop-types（前端那份下拉清单没有出处）`)
	}
	tableSrc := readGo(t, "routes.go")
	if !strings.Contains(tableSrc, `{"GET", "/api/ai/role-presets/loop-types", "role_preset"}`) {
		t.Error(`routes.go 的 RouteTable 没登记 GET /api/ai/role-presets/loop-types（route_table_test 的表↔装配审计对它空转）`)
	}

	// ④ 保存体带这一格，且空串原样发出去（缺键 = 后端保留原值，用户清不掉「不表态」）。
	if !strings.Contains(js, "loopType: ($('#rpFLoopType') && $('#rpFLoopType').value) || ''") {
		t.Error(`app.js 的预设保存体没带 loopType（编辑里选了存不回去）`)
	}

	// ⑤ 「只在新建时铺」的两处接线：暂存点 + 只在新建分支发出去。
	//    计数钉 3：开表单清一次、套预设写一次、saveWorker 读一次。少一次就是脏值活过下一次新建，
	//    多一次（比如 PUT 也读）就是「已有员工会被重铺画布」。
	if n := strings.Count(js, "data-seed-loop"); n != 3 {
		t.Errorf(`app.js 里 data-seed-loop 出现 %d 次，期望 3 次（开表单清 / 套用写 / 保存读）`, n)
	}
	if !strings.Contains(js, "if (!id) {\n      var seedLoop") || !strings.Contains(js, "payload.loopType = seedLoop") {
		t.Error(`app.js 没把 loopType 关在「新建」那条分支里：已有员工套用预设会被重铺画布`)
	}

	// ⑥ 列表那一格必须和表头对齐：数 th 与数 td，不按名字点名（点名会放过「加了列忘了表头」这种错位）。
	html := readStatic(t, "index.html")
	region := modalNode(t, html, "modalRolePresets")
	thead := regexp.MustCompile(`(?s)<thead>(.*?)</thead>`).FindStringSubmatch(region)
	if thead == nil {
		t.Fatal("#modalRolePresets 里定位不到 <thead>：表头形状变了，本围栏需同步")
	}
	thCount := strings.Count(thead[1], "<th")
	render := regexp.MustCompile(`(?s)function renderRolePresetsTable\(.*?\n  \}\n`).FindString(js)
	if render == "" {
		t.Fatal("app.js 里定位不到 renderRolePresetsTable：列对齐没有判据了")
	}
	if tdCount := strings.Count(render, "</td>"); tdCount != thCount {
		t.Errorf("表头 %d 列、每行画 %d 个 td：列表会错位，画布名落在别的列下面", thCount, tdCount)
	}
	if !strings.Contains(html, `id="rpFLoopType"`) {
		t.Error(`index.html 里没有 #rpFLoopType：编辑窗体选不了建议画布`)
	}
}
