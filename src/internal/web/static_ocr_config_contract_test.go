package web

// 「全局配置 → 图像与 OCR」那三格的跨语言围栏（2026-10-27）。
//
// 这一族的失效长相全都是「安静」的：Go 侧把 typ 改成前端没有的写法，go build 过、JS 不报错，
// 那一格落到 number 输入分支 ⇒ 提示词被 Number(...) 折成 NaN 落库；
// 前端删掉 data-cfg-field，schema 驱动的面板照旧渲染，只是 showIf 永远找不到行 ⇒ 远程两格常驻可见；
// Object.assign 少并一份 bodyO，面板能填能显示，按「保存」就是那三格一个字都不写盘。
// 三条都没有编译期信号，所以判据两侧都从盘上取，不在本文件里手抄清单。
//
// 分层：Go 侧「字段登记 / 落盘 / 缺省值」的自证在 config 包（aimgmt_ocr_test.go），
// 引擎选型与三处消费者在 engine、tool/nuphus 两包；本文件只管**跨语言的那几道缝**。

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// ocrGoFields 从 aimgmt_fields.go 的 fields 表里切出「图像与 OCR」那几行。
//
// 行形状是位置化字面量（九个值）：
// {"ai.ocr.engine", "ocrEngine", "enum", 0, 0, "图像与 OCR", "OCR 引擎", "", []string{"local","model","off"}},
// 表改成别的写法（加列、换成构造函数）时本函数会红，而不是安静地少认一格——
// 少认一格会让下面的双向比对退化成单向。
func ocrGoFields(t *testing.T) []ocrField {
	t.Helper()
	src := readGo(t, "../config/aimgmt_fields.go")
	region := regexp.MustCompile(`(?s)var fields = \[\]field\{(.*?)\n\}`).FindStringSubmatch(src)
	if region == nil {
		t.Fatal("未定位到 fields 表（改名或换写法需同步本围栏）")
	}
	var out []ocrField
	for _, line := range strings.Split(region[1], "\n") {
		cells := regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`).FindAllStringSubmatch(line, -1)
		// 裸字符串依次是 prop / name / typ / group / label / unit（min/max 是数字，options 是切片）
		if len(cells) < 6 || cells[3][1] != "图像与 OCR" {
			continue
		}
		f := ocrField{name: cells[1][1], typ: cells[2][1], prop: cells[0][1]}
		if m := regexp.MustCompile(`\[\]string\{([^}]*)\}`).FindStringSubmatch(line); m != nil {
			for _, o := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
				f.options = append(f.options, o[1])
			}
		}
		out = append(out, f)
	}
	if len(out) < 3 {
		t.Fatalf("只从 fields 表认出 %d 格「图像与 OCR」，扫描已脱节：%v", len(out), out)
	}
	return out
}

// ocrField fields 表里一格的读数（只取本围栏要用的四样）。
type ocrField struct {
	// name 前端 getter 键；typ 类型；prop properties 键。
	name, typ, prop string
	// options enum 类型的取值清单（非 enum 为 nil）。
	options []string
}

// ocrGoVisibility 从 aimgmt_fields.go 读出 fieldVisibility 表：依赖字段 → {控制字段, 允许取值}。
func ocrGoVisibility(t *testing.T) map[string][2]string {
	t.Helper()
	src := readGo(t, "../config/aimgmt_fields.go")
	region := regexp.MustCompile(`(?s)var fieldVisibility = map\[string\]visibleWhen\{(.*?)\n\}`).FindStringSubmatch(src)
	if region == nil {
		t.Fatal("未定位到 fieldVisibility 表（改名需同步本围栏）")
	}
	out := map[string][2]string{}
	for _, m := range regexp.MustCompile(`"(\w+)":\s*\{\s*"(\w+)",\s*\[\]string\{([^}]*)\}`).FindAllStringSubmatch(region[1], -1) {
		var equals []string
		for _, e := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[3], -1) {
			equals = append(equals, e[1])
		}
		out[m[1]] = [2]string{m[2], strings.Join(equals, ",")}
	}
	if len(out) == 0 {
		t.Fatal("fieldVisibility 表里一格都没有：那两格远程字段就永远没有隐藏规则（面板常驻）")
	}
	return out
}

// TestStaticOcrPanelWiredEndToEnd 钉面板这一整条接线：侧栏条目 → 面板容器 → 渲染调用 → 保存收集 → 并入 PUT body。
//
// 每一环都只判「下一环的抓手还在」，因为断一环的表现都是「面板上看着正常」。
func TestStaticOcrPanelWiredEndToEnd(t *testing.T) {
	html := readStatic(t, "index.html")
	if !strings.Contains(html, `data-cat="ocr"`) || !strings.Contains(html, `data-panel="ocr"`) {
		t.Fatal(`侧栏缺 data-cat="ocr" / data-panel="ocr" 条目：那一屏切不过去，配置项等于不存在`)
	}
	pane := regexp.MustCompile(`(?s)<div class="wm-pane" data-panel="ocr">(.*?)</div>\s*</div>`).FindString(html)
	if pane == "" || !strings.Contains(pane, `id="cfgFieldsOcr"`) {
		t.Fatalf("缺 data-panel=\"ocr\" 面板里的 #cfgFieldsOcr 容器（renderConfigFields 会拿到 null 容器，整屏静默空白）：面板片段=%q", pane)
	}

	js := readStatic(t, "app.js")
	render := jsFnRange(t, js, "openGlobalConfigModal")
	if !reHas(render, `renderConfigFields\(\$\('#cfgFieldsOcr'`) {
		t.Fatal("openGlobalConfigModal 里没有对 #cfgFieldsOcr 的渲染调用：容器永远空的，三格填不了")
	}
	if !strings.Contains(render, "filterGroup: '图像与 OCR'") {
		t.Fatal("渲染那格没按「图像与 OCR」分组：schema 里那一组的字段不会进这个面板")
	}
	save := jsFnRange(t, js, "saveGlobalConfig")
	if n := strings.Count(save, `collectConfigFields($('#cfgFieldsOcr')`); n != 1 {
		t.Fatalf("保存路径里对 #cfgFieldsOcr 的收集现有 %d 处（出厂 1 处）：0 处是那三格根本不写盘", n)
	}
	if !reHas(save, `Object\.assign\([^;]*bodyO[^;]*\)`) {
		t.Fatal("收集到的 bodyO 没被 Object.assign 并进 PUT body：面板能填能显示，按保存就是一个字都不落盘")
	}
}

// TestStaticOcrFieldTypesHaveJsBranches 后端 OCR 三格用到的每一个 typ，
// 前端渲染与收集两条链上都要有对应分支。
//
// 少一条的失效长相各不相同，所以两条都钉：
//   - renderConfigFields 没有该分支 ⇒ 落到最后的 number 兜底（长提示词变成数字框）；
//   - collectConfigFields 没有该分支 ⇒ 走 else 的 Number(inp.value)，
//     提示词/下拉 id 被折成 NaN，序列化后落库成空值（「填了等于没填」）。
func TestStaticOcrFieldTypesHaveJsBranches(t *testing.T) {
	js := readStatic(t, "app.js")
	render := jsFnRange(t, js, "renderConfigFields")
	collect := jsFnRange(t, js, "collectConfigFields")

	for _, f := range ocrGoFields(t) {
		// int/long/float/bool/string/enum 是这一族既有的写法，兜底分支本就为它们设计；
		// 本轮新增的 typ 必须各自有名有姓的分支，不许悄悄复用兜底。
		if !strings.Contains(render, "f.type === '"+f.typ+"'") {
			t.Fatalf("renderConfigFields 没有 f.type === '%s' 分支（字段 %s 会落到 number 输入兜底）", f.typ, f.name)
		}
		if !strings.Contains(collect, "f.type === '"+f.typ+"'") {
			t.Fatalf("collectConfigFields 没有 f.type === '%s' 分支（字段 %s 会被 Number() 折成 NaN 落库）", f.typ, f.name)
		}
	}
}

// TestStaticOcrShowIfMatchesJsReader 后端 fieldVisibility 那张表与前端的读取方式同源，
// 且每条 equals 取值都真的在控制字段的 options 里。
//
// 后一半是本文件里最要紧的一条：equals 写了一个 options 里不存在的取值时，
// 面板照样渲染、监听照样挂，只是那两格永远处于隐藏态（indexOf 永不命中）——
// 「远程档的旋钮不存在」在界面上的表现和「还没选远程」一模一样。
func TestStaticOcrShowIfMatchesJsReader(t *testing.T) {
	js := readStatic(t, "app.js")
	vis := jsFnRange(t, js, "applyCfgVisibility")
	for _, want := range []string{"f.showIf.field", "f.showIf.equals", "cfg-hidden"} {
		if !strings.Contains(vis, want) {
			t.Fatalf("applyCfgVisibility 不再读 %s：后端 schema 里的 showIf 没人消费（依赖显隐静默失效）", want)
		}
	}

	goVis := ocrGoVisibility(t)
	byName := map[string]ocrField{}
	for _, f := range ocrGoFields(t) {
		byName[f.name] = f
	}
	for dep, rule := range goVis {
		if _, ok := byName[dep]; !ok {
			t.Fatalf("fieldVisibility 登记了 %s，但 fields 表的「图像与 OCR」分组里没有这一格：规则指向不存在的字段", dep)
		}
		ctrl := byName[rule[0]]
		if len(ctrl.options) == 0 {
			t.Fatalf("控制字段 %s 没有 enum options（规则 %s→%s 无从判定当前值）", rule[0], dep, rule[1])
		}
		for _, v := range strings.Split(rule[1], ",") {
			if !containsStr(ctrl.options, v) {
				t.Fatalf("字段 %s 的显隐条件是 %s=%s，而 %s 的取值清单里没有这一项（%v）：那一格永远隐藏",
					dep, rule[0], v, rule[0], ctrl.options)
			}
		}
	}
	// 反向：控制字段必须也在同一分组里——全局配置各面板分开渲染，跨组的控件根本不在同一片容器里，
	// applyCfgVisibility 只会「找不到控件 ⇒ 保守全显」，那等于规则写了却没生效。
	for dep, rule := range goVis {
		if _, ok := byName[rule[0]]; !ok {
			t.Fatalf("字段 %s 的显隐由 %s 控制，而它不在「图像与 OCR」这一组：两块面板分开渲染，控制字段可能压根没和它同片", dep, rule[0])
		}
	}
}

// TestStaticOcrVisibilityHidesButNeverDeletes 依赖显隐只许切 class，不许删节点，
// 且切出去的那个 class 在 CSS 里真的有 display:none。
//
// 「藏」被写成「删」是这一族最顺手也最坏的一种改法：collectConfigFields 按 getElementById 取值，
// 节点没了就跳过该字段，用户切回 local 再保存时，远程那两格被抹成空值落进 config.properties，
// 再切回 model 时提示词已经没了。
func TestStaticOcrVisibilityHidesButNeverDeletes(t *testing.T) {
	js := readStatic(t, "app.js")
	vis := jsFnRange(t, js, "applyCfgVisibility")
	for _, banned := range []string{".remove()", "innerHTML", "parentNode"} {
		if strings.Contains(vis, banned) {
			t.Fatalf("applyCfgVisibility 出现了 %q：显隐只许切 class，删节点会让被藏的两格在保存时被抹掉", banned)
		}
	}
	render := jsFnRange(t, js, "renderConfigFields")
	if !strings.Contains(render, "fg.setAttribute('data-cfg-field', f.name)") {
		t.Fatal("renderConfigFields 不再给整行打 data-cfg-field：显隐找不到行，远程两格会一直挂在面板上")
	}
	// 调用点也要钉：只定义不调用，上面那些判据全绿而面板照旧不收。
	// 锚点带换行与缩进，因此「注释掉那一行」同样算断链（前缀 // 会让模式匹配不上）。
	if !reHas(render, "\n    applyCfgVisibility\\(container, filtered\\);") {
		t.Fatal("renderConfigFields 渲染完没有调 applyCfgVisibility(container, filtered)：showIf 从此没人执行，三格永远全显")
	}
	if !strings.Contains(vis, `[data-cfg-field="' + f.name + '"]`) {
		t.Fatal("applyCfgVisibility 不按 data-cfg-field 取行：与渲染侧的句柄断了同源")
	}
	css := readStatic(t, "style.css")
	if !reHas(css, `\.cfg-fields\s+\.cfg-hidden\s*\{[^}]*display:\s*none`) {
		t.Fatal("CSS 缺 .cfg-fields .cfg-hidden{display:none}：class 切了却没有任何视觉效果")
	}
	if !reHas(css, `\.cfg-fields\s+\.cfg-wide\s*\{[^}]*grid-column:\s*1\s*/\s*-1`) {
		t.Fatal("CSS 缺 .cfg-fields .cfg-wide 的跨列规则：长提示词那一格只占半栏，读都读不完")
	}
	if !reHas(css, `\.cfg-fields\s+textarea`) {
		t.Fatal("CSS 没有 .cfg-fields textarea 的样式：提示词那格会退回浏览器默认的白底等宽框，与整屏深色表单分叉")
	}
}

// TestStaticOcrModelDropdownSourceIsThePresetRows 远程档那一格的下拉必须来自 model_configs 预设行，
// 且这条链的三个环节各自钉住。
//
// 这一条是用户裁定的落地形状（凭证不新增出口）：全局配置里只存那一行的 id，
// baseUrl / apiKey 一概不进 ai.config 的 values。所以：
//   - 数据源路由必须是既有的那条模型预设路由（routes.go 里本来就有，不新开口子）；
//   - 下拉取值只许用 id/name/label/provider/model 这几列——出现 apiKey 就等于把密钥搬进配置页；
//   - Promise.all 的下标与 models: res[N] 必须对得上（重排那三项会让下拉数据源变成别处的返回值，
//     而 res[2] || [] 的兜底会把它变成空数组：表现是「下拉里永远只有（未选择）」）。
func TestStaticOcrModelDropdownSourceIsThePresetRows(t *testing.T) {
	js := readStatic(t, "app.js")
	load := jsFnRange(t, js, "loadOcrModelRows")
	const route = "/api/ai/config/models"
	if !strings.Contains(load, "'GET', '"+route+"'") {
		t.Fatalf("loadOcrModelRows 没有 GET %s：远程档的下拉没有数据源", route)
	}
	routes := readGo(t, "routes.go")
	if !strings.Contains(routes, `{"GET", "`+route+`", "config"}`) {
		t.Fatalf("routes.go 里没有注册 GET %s：前端打的是不存在的接口（下拉永远空）", route)
	}

	branch := jsFnRange(t, js, "renderConfigFields")
	i := strings.Index(branch, "f.type === 'modelConfig'")
	if i < 0 {
		t.Fatal("renderConfigFields 里没有 modelConfig 分支")
	}
	// 只截那一支（到下一个 else if 之前），免得别的分支里的同名字段串替它过关。
	seg := branch[i:]
	if j := strings.Index(seg[1:], "} else if"); j > 0 {
		seg = seg[:j+1]
	}
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`\br\.(\w+)`).FindAllStringSubmatch(seg, -1) {
		used[m[1]] = true
	}
	for _, k := range []string{"id", "name", "provider", "model"} {
		if !used[k] {
			t.Fatalf("下拉那支没用到预设行的 %s 列（值=id、标签=名称 · provider/model）：%v", k, keysOf(used))		}
	}
	for _, banned := range []string{"apiKey", "baseUrl"} {
		if used[banned] {
			t.Fatalf("下拉标签里引入了 %s：凭证与端点只住 model_configs，不许被搬进全局配置页", banned)
		}
	}

	open := jsFnRange(t, js, "openGlobalConfigModal")
	all := regexp.MustCompile(`Promise\.all\(\[(.*?)\]\)\.then`).FindStringSubmatch(open)
	if all == nil {
		t.Fatal("openGlobalConfigModal 里定位不到 Promise.all（本围栏靠它核对下拉数据源的下标）")
	}
	calls := regexp.MustCompile(`(\w+)\(\)`).FindAllStringSubmatch(all[1], -1)
	idx := -1
	for k, c := range calls {
		if c[1] == "loadOcrModelRows" {
			idx = k
		}
	}
	if idx < 0 {
		t.Fatal("Promise.all 里没有 loadOcrModelRows：远程档的下拉数据压根没被加载")
	}
	wantRef := "models: res[" + strconv.Itoa(idx) + "]"
	if !strings.Contains(open, wantRef) {
		t.Fatalf("渲染调用取的不是第 %d 项（应为 %s）：Promise.all 重排后数据源会指向别处的返回值，而下拉的 || [] 兜底会让它静默变空", idx, wantRef)
	}
}
