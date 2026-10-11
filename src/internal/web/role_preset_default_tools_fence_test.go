package web

// 角色预设「默认工具」这条链的同源围栏。
//
// 一个工具名从内置种子声明 → 落 role_presets.default_tools 列 → 以 defaultTools 下发 →
// 在维护弹窗的工具面板里被勾出来 → 套用到员工弹窗的勾选。链上有 5 处各写各的字符串，
// 拼错哪一处都不会报错：种子写了注册表里没有的名字，界面上那颗勾永远不出现，下次保存还被
// 静默丢掉；前端把「不限制」写成空数组，套用该预设的员工就凭空得到一个零工具的角色。
// 本文件钉住能被注册表与源码静态核对的四条。

import (
	"regexp"
	"sort"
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

// TestRolePresetFormIsThreeStep 列表 / AI 新建 / 编辑三步互斥切换：六个视图元素必须在同一函数里一起翻。
// 旧版点「编辑」只把 #rpForm 的 hidden 置 false，表单落在 320px 长列表以下，看着像没反应。
func TestRolePresetFormIsThreeStep(t *testing.T) {
	js := readStatic(t, "app.js")
	body := regexp.MustCompile(`(?s)function rpSetView\(.*?\n  \}\n`).FindString(js)
	if body == "" {
		t.Fatal("app.js 里定位不到 rpSetView（三步切换被改掉需同步本围栏）")
	}
	for _, id := range []string{"rpListView", "rpCreateView", "rpForm", "rpSave", "rpBack", "rpCancel"} {
		if !strings.Contains(body, `$('#`+id+`')`) {
			t.Errorf("rpSetView 没有同时切 #%s：会有两个视图同时显示或同时消失", id)
		}
	}
	// 三步各自只被一条 mode 点亮：漏掉 #rpCreateView 的话新建步会常驻在列表下方。
	for _, want := range []string{
		`$('#rpListView').hidden = mode !== 'list'`,
		`$('#rpCreateView').hidden = mode !== 'create'`,
		`$('#rpForm').hidden = mode !== 'edit'`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rpSetView 少了 %q：三步互斥不成立", want)
		}
	}
	// 默认工具面板的总开关必须落在保存体旁边：没有它，「限制」与「不限制」在前端就没法区分。
	if !strings.Contains(js, "#rpFCapOn") {
		t.Error(`前端已不再读 #rpFCapOn（「限制默认工具」总开关）：defaultTools 的 null/[] 之分失去来源`)
	}
	// 新建步的两个入口必须真绑上：绑错函数 = 点「+ AI 新建预设」没反应，或点开一张空表单。
	for _, want := range []string{
		`$('#rpNew').addEventListener('click', openRolePresetCreate)`,
		`$('#rpCGo').addEventListener('click', rpAutoGenerate)`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少接线 %q", want)
		}
	}
	// 手工新建那条路已经取消：它复活意味着「新建只要一个角色名」这条裁定被推翻。
	if strings.Contains(js, "function newRolePreset") {
		t.Error("newRolePreset 又出现了：新建步应走 AI 生成，不是打开一张空表单")
	}
}

// TestRolePresetAutoGenerateRouteWiredEndToEnd 「AI 新建」这条链的跨语言接线：
// 前端 POST 的路径、Go 侧注册的路径、RouteTable 里的声明，三处必须拼出同一个字符串。
// 任一处写错都是一片静默 404 —— 前端只说「生成失败」，看不出是没注册还是模型没配。
func TestRolePresetAutoGenerateRouteWiredEndToEnd(t *testing.T) {
	const route = "/api/ai/role-presets/auto-generate"
	html := readStatic(t, "index.html")
	for _, id := range []string{"rpCreateView", "rpCName", "rpCHint", "rpCGo", "rpCreateErr"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("index.html 里没有 #%s：AI 新建步的录入卡不完整", id)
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
