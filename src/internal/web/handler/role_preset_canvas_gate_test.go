package handler

// 画布一致性闸 + 工具域分组的判据。
//
// 这两件事的共同点是「错了不报错」：闸没动手 → 存下一个交集为空、一个工具都调不动的角色；
// 域没登记 → 那颗工具只是落进「未分类」节，prompt 照发、生成照成功。
// 所以两边都得有自己点名的判据，不能指望上层察觉。

import (
	"sort"
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/tool"
)

// TestAlignPresetToolsToCanvas_WhitelistFillsGap 白名单型画布：模型漏给的那几枚必须补上。
//
// 这一格是整条链路上唯一会造成「静默废角色」的：ps-designer 的节点只放行那 15 枚图片/PSD 工具，
// 预设若只给 read_file/write_file，运行期取交集是空集。
func TestAlignPresetToolsToCanvas_WhitelistFillsGap(t *testing.T) {
	catalog := []presetToolEntry{{Name: "read_file"}, {Name: "write_file"}, {Name: "psd_edit"}, {Name: "image_draw"}}
	gave := []string{"read_file", "psd_edit"}
	got := alignPresetToolsToCanvas(loopdao.LoopTypePSDesigner, gave, true, catalog)

	// 期望值从契约表现推，不手抄工具名：手抄的名单一旦与画布模板分叉，这条对账就只会红在
	// 无关的改动上，反而证不了闸本身。
	inCatalog := map[string]bool{}
	for _, e := range catalog {
		inCatalog[e.Name] = true
	}
	var wantAdded, wantUnmet []string
	for _, want := range loopdao.CanvasToolContractOf(loopdao.LoopTypePSDesigner).Required {
		if !inCatalog[want] {
			wantUnmet = append(wantUnmet, want)
			continue
		}
		if !containsStr(gave, want) {
			wantAdded = append(wantAdded, want)
		}
	}
	if len(wantAdded) == 0 || len(wantUnmet) == 0 {
		t.Fatalf("夹具退化：catalog ∩ 画布白名单没留下缺口（wantAdded=%v wantUnmet=%v），这条判据抓不到任何东西", wantAdded, wantUnmet)
	}

	wantTools := append(append([]string{}, gave...), wantAdded...)
	sort.Strings(wantTools)
	if strings.Join(got.Tools, ",") != strings.Join(wantTools, ",") {
		t.Errorf("补齐后应是「模型给的 ∪ 画布要的且注册表有的」，实际=%v，期望=%v", got.Tools, wantTools)
	}
	// Added/Unmet 按契约表自己的次序回传（闸是顺序遍历 Required 填的），所以这里不排序：
	// 一旦排了，就分不清「漏了一枚」和「只是换了个次序」。
	if strings.Join(got.Added, ",") != strings.Join(wantAdded, ",") {
		t.Errorf("Added 只该含「画布要而模型没给」的那几枚，实际=%v，期望=%v", got.Added, wantAdded)
	}
	if strings.Join(got.Unmet, ",") != strings.Join(wantUnmet, ",") {
		t.Errorf("注册表里没有的那些该逐枚报进 Unmet（不是丢掉），实际=%v，期望=%v", got.Unmet, wantUnmet)
	}
}

// containsStr 判名字是否在切片里（这份文件里三处要按名字求交，不值得为它引一个包）。
func containsStr(list []string, name string) bool {
	for _, n := range list {
		if n == name {
			return true
		}
	}
	return false
}

// TestAlignPresetToolsToCanvas_NonActions 闸「不该动手」的四种情形，逐条钉住。
//
// 少一条，闸就会在不该表态的时候替用户表态：
//  1. follow 型画布（standard）：节点没写名单，模型给什么就是什么，补任何东西都是无中生有；
//  2. 不限制的预设（kept=nil）：写名单等于把「不限制」悄悄改成「限制」；
//  3. 关工具型画布（simple）：把勾选抹成零工具会让用户换回 standard 时发现角色被削废了，
//     这里只报 DisabledNote；
//  4. 第 2 条的补强：catalog 真的覆盖画布那份名单时的「不限制」——第 2 条原来的夹具里
//     Required 整串先被 Unmet 分支拦掉，压根走不到 present 那一判。
func TestAlignPresetToolsToCanvas_NonActions(t *testing.T) {
	catalog := []presetToolEntry{{Name: "read_file"}, {Name: "write_file"}}

	got := alignPresetToolsToCanvas(loopdao.LoopTypeStandard, []string{"read_file"}, true, catalog)
	if len(got.Tools) != 1 || got.Tools[0] != "read_file" || len(got.Added) != 0 {
		t.Errorf("follow 型画布不该动名单，实际 Tools=%v Added=%v", got.Tools, got.Added)
	}
	if got.DisabledNote != 0 {
		t.Errorf("follow 型画布不该报 DisabledNote，实际=%d", got.DisabledNote)
	}

	got = alignPresetToolsToCanvas(loopdao.LoopTypePSDesigner, nil, false, catalog)
	if got.Tools != nil || len(got.Added) != 0 {
		t.Errorf("不限制的预设必须保持不限制（nil），实际 Tools=%v Added=%v", got.Tools, got.Added)
	}

	got = alignPresetToolsToCanvas(loopdao.LoopTypeSimple, []string{"read_file", "write_file"}, true, catalog)
	if len(got.Tools) != 2 {
		t.Errorf("关工具型画布只提示不改写，Tools 应原样保留，实际=%v", got.Tools)
	}
	if got.DisabledNote != 2 {
		t.Errorf("DisabledNote 应报出「有 2 枚勾选在这张画布下不会生效」，实际=%d", got.DisabledNote)
	}

	// 第四条：白名单型画布 + 不限制的预设，但这次 catalog **确实含**画布要的那几枚。
	// 上面那条「不限制的预设」用的 catalog 只有 read_file/write_file，画布要的name一枚都不在注册表里，
	// 于是Required 整串在进 present 判断之前就被 Unmet 分支 continue 掉了——
	// 那条对「不看 present 就补名单」的变异是空转的（台账 C/G3 那格就是这么活下来的）。
	unmetFree := make([]presetToolEntry, 0, len(loopdao.CanvasToolContractOf(loopdao.LoopTypePSDesigner).Required))
	for _, n := range loopdao.CanvasToolContractOf(loopdao.LoopTypePSDesigner).Required {
		unmetFree = append(unmetFree, presetToolEntry{Name: n})
	}
	if len(unmetFree) == 0 {
		t.Fatal("夹具退化：ps-designer 的契约名单为空，这一格量不到 present")
	}
	got = alignPresetToolsToCanvas(loopdao.LoopTypePSDesigner, nil, false, unmetFree)
	if got.Tools != nil {
		t.Errorf("不限制的预设必须保持 nil（那是「交回员工自己勾」），实际=%v", got.Tools)
	}
	if len(got.Added) != 0 {
		t.Errorf("present=false 时一枚都不该补，实际补了 %v", got.Added)
	}
	if len(got.Unmet) != 0 {
		t.Errorf("这一格 catalog 覆盖了整份名单，Unmet 应为空，实际=%v", got.Unmet)
	}
}

// TestAlignPresetToolsToCanvas_EmptyBecomesCanvasSet 模型明确回了空数组（零工具）却选了白名单型画布：
// 交集为空同样是废角色，所以这一格要按画布名单铺满，而不是尊重那个空数组。
func TestAlignPresetToolsToCanvas_EmptyBecomesCanvasSet(t *testing.T) {
	var want []string
	for _, n := range loopdao.CanvasToolContractOf(loopdao.LoopTypeWordDoc).Required {
		want = append(want, n)
	}
	catalog := make([]presetToolEntry, 0, len(want))
	for _, n := range want {
		catalog = append(catalog, presetToolEntry{Name: n})
	}
	got := alignPresetToolsToCanvas(loopdao.LoopTypeWordDoc, []string{}, true, catalog)
	if got.Tools == nil {
		t.Fatal("零工具 + 白名单型画布必须被补齐，不能存成 nil（那是「不限制」，另一回事）")
	}
	if len(got.Tools) != len(want) {
		t.Fatalf("补齐后应恰好是画布那份名单 %d 枚，实际 %d 枚：%v", len(want), len(got.Tools), got.Tools)
	}
	if len(got.Added) != len(want) {
		t.Errorf("一枚都没给过时，Added 应等于整份画布名单，实际=%v", got.Added)
	}
}

// TestPresetToolDomainCoversRegistry 域表必须盖住注册表里每一颗可见工具。
//
// 这条是那张域表的承重墙：运行时未登记的工具会静默落进「未分类」节照样进 prompt，
// 生成不会失败，只是那一条工具永远拿不到「什么角色用得上」这句归属说明——
// 而分组的全部理由就是那句话。所以只能由这条测试来兜。
func TestPresetToolDomainCoversRegistry(t *testing.T) {
	reg := tool.Create(nil, nil, nil, nil)
	catalog := visiblePresetTools(reg)
	if len(catalog) < 90 {
		t.Fatalf("可见工具只有 %d 颗，与静态全集（96 上下）差得太远，先确认注册表装配", len(catalog))
	}
	var unclassified []string
	for _, e := range catalog {
		if e.Domain == presetToolDomainUncategorized {
			unclassified = append(unclassified, e.Name)
		}
	}
	if len(unclassified) > 0 {
		t.Errorf("这些工具在 role_preset_tool_catalog.go 的域表里没登记，会静默落进「未分类」：%v", unclassified)
	}
}

// TestPresetToolDomainKeepsSamePrefixApart 同前缀不同域的那几枚必须真被分开。
//
// 域表里前缀规则（browser_/desktop_/uia_/video_/pdf_）与精确表并存，
// 一旦有人为了省事把 image_ 也加成前缀规则，image_ocr（本地引擎）与 image_draw（PS）就会同域，
// 而这两者该不该给同一个角色是完全相反的判断。
func TestPresetToolDomainKeepsSamePrefixApart(t *testing.T) {
	pairs := [][2]string{
		{"image_ocr", "image_draw"},
		{"image_ocr", "image_resize"},
		{"image_draw", "image_resize"},
		{"doc_read", "word_edit"},
		{"psd_edit", "pdf_merge"},
	}
	for _, p := range pairs {
		a, b := presetToolDomainOf(p[0]), presetToolDomainOf(p[1])
		if a == b {
			t.Errorf("%s 与 %s 落进了同一个域 %q（它们该分属不同用途）", p[0], p[1], a)
		}
		if a == presetToolDomainUncategorized || b == presetToolDomainUncategorized {
			t.Errorf("%s/%s 有一个没登记（域=%q/%q）", p[0], p[1], a, b)
		}
	}
}

// TestPresetGroupedToolLinesShape 分组渲染的三条形状判据：每域一节且带归属说明、
// 每颗工具都在且只出现一次、节里没有空域。
func TestPresetGroupedToolLinesShape(t *testing.T) {
	catalog := []presetToolEntry{
		{Name: "read_file", Desc: "读文件", Domain: presetToolDomainOf("read_file")},
		{Name: "browser_click", Desc: "点页面", Domain: presetToolDomainOf("browser_click")},
		{Name: "brand_new_tool", Desc: "没登记的", Domain: presetToolDomainOf("brand_new_tool")},
	}
	out := presetGroupedToolLines(catalog)
	for _, e := range catalog {
		if strings.Count(out, e.Name) != 1 {
			t.Errorf("%s 在分组清单里出现 %d 次（应为 1 次）", e.Name, strings.Count(out, e.Name))
		}
	}
	if !strings.Contains(out, presetDomainTitle("files")) || !strings.Contains(out, presetDomainTitle("browser")) {
		t.Errorf("分组标题没渲染出来：\n%s", out)
	}
	if !strings.Contains(out, "未分类") {
		t.Error("未登记的工具没有落进「未分类」节（会被模型看不见）")
	}
	if strings.Count(out, "### ") != 3 {
		t.Errorf("应有 3 节（files/browser/未分类），实际 %d 节：\n%s", strings.Count(out, "### "), out)
	}
}

// TestPresetLoopTypeCatalogLinesListsEveryType 13 类画布要逐枚进 prompt，且带字面值。
//
// 模型只能按字面值填 loopType，所以「type：」这个形状本身就是契约；
// 而漏一类 = 那一类对 AI 路径永久不可选，且不会有任何报错。
func TestPresetLoopTypeCatalogLinesListsEveryType(t *testing.T) {
	out := presetLoopTypeCatalogLines()
	for _, m := range loopdao.LoopTemplateTypes() {
		if !strings.Contains(out, "- "+m.Type+"：") {
			t.Errorf("画布类型 %s 没有以「- %s：label」的形状进 prompt", m.Type, m.Type)
		}
	}
	if n := strings.Count(out, "\n"); n < len(loopdao.LoopTemplateTypes()) {
		t.Errorf("清单只有 %d 行，少于 %d 类模板", n, len(loopdao.LoopTemplateTypes()))
	}
}

// TestFirstSentenceBounds 首句切分与长度上界：既不能把整段描述灌进 prompt，也不能切出半句空话。
func TestFirstSentenceBounds(t *testing.T) {
	if got := firstSentence("第一句。第二句不该进来"); got != "第一句" {
		t.Errorf("应按句号切首句，实际=%q", got)
	}
	long := strings.Repeat("字", presetLoopDescRunes+40)
	if got := firstSentence(long); len([]rune(got)) > presetLoopDescRunes+1 {
		t.Errorf("超长描述没被截到 %d 字上界（+1 给省略号），实际 %d 字", presetLoopDescRunes, len([]rune(got)))
	}
	if got := firstSentence("   "); got != "" {
		t.Errorf("空白描述应切成空串，实际=%q", got)
	}
}
