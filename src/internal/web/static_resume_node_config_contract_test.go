package web

// 简历成稿三枚节点（模型调用约束 / 模板渲染 / 文档转换）的跨语言围栏（2026-10-21）。
//
// 为什么单独成文（与 static_word_template_config_contract_test.go 同一分层逻辑）：这条链上没有
// 任何编译期信号。后端把 mcThemeKey 的值从 "theme" 改成 "resumeTheme"，前端照旧写 o.theme ——
// go build 过、JS 不报错、面板那一格填了照样存进 work_config_json，只是执行器一个字都不读。
// 于是「简历模板主题」退化成假旋钮，而它的表现形态是「选了瑞士出来的还是经典」，
// 下一个人会去怀疑主题表而不是键名。
//
// 四段判据各管一段：
//   - 键名集合：Go 的三枚 xxxConfigKeys ⇔ 读回链写进 o 的键 ⇔「配置」Tab 标签括号里点名的键（三向）。
//   - 取值域同源：栏目、纸张、格式三张勾选/下拉表都直接拿后端函数的现值比，不手抄第二份清单
//     （手抄的清单在对方加一项时会静默少一项，而面板上少的那一项正是用户想要的那个）。
//     主题那一格是例外，也是反例教材：2026-10-21 起它不再是下拉，选项整份来自 GET /template-library
//     （内置 ∪ 该员工上传的），所以判据从「两份清单逐字相等」换成「第二份清单根本不存在」，
//     见 TestResumeThemeHasNoSecondHandwrittenList 与 TestResumeTemplatePanelRegisteredAndRewired
//     （后者连同「面板自己的形状」那一族四条用例，2026-10-25 因体量围栏拆到同包
//     static_resume_tpl_panel_contract_test.go，判据一条没减）。
//   - 登记穷尽：三枚类型在调色板 / 中文名 / 分类 / 短说明 / 说明书 / 帮助 / 图标 / 配置页名单 /
//     CSS 配色行 / 轨迹标签 / 时间线标签与功耗档位里各出现一次，少一处就是「画布上有它、别处没有它」。
//   - 压缩族归属：只有真调模型的那一枚进 AL_COMPACT_TYPES / AL_COMPACT_ENTRY_TYPES，
//     另两枚进去就是给压根不调模型的节点挂一个压缩入口（同一份判据在 Go 侧按调用点核）。
//
// Go 侧的键清单走文本解析而不是 AST：这一族要抓的是「值没改、标识符改名」这类漂移，
// 而 const 块与 var 表都在同一个文件里，按 `xxxKey = "..."` 反查一次就够；
// 真出现「把常量搬到别的文件」时解析会拿不到值并判红，不会静默少认一项。

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/htmlprint"
	"github.com/mowen/mowen-go/src/internal/template/export"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// resumeNodeTypes 本族两枚类型键（遍历用；值与后端常量一致由下面的登记穷尽用例负责）。
// doc-convert 于 2026-10-21 合并进 template-render（「渲染并导出」），已从本表摘掉。
var resumeNodeTypes = []string{"model-constraint", "template-render"}

// resumeNodeFiles 类型键 → 执行器与配置层文件名（配置层是键清单的唯一出处）。
var resumeNodeFiles = map[string]string{
	"model-constraint": "../loop/nodes/model_constraint_config.go",
	"template-render":  "../loop/nodes/template_render_config.go",
}

// resumeNodeConfigVars 类型键 → Go 侧那份白名单变量名。
var resumeNodeConfigVars = map[string]string{
	"model-constraint": "modelConstraintConfigKeys",
	"template-render":  "templateRenderConfigKeys",
}

// goConfigKeyWhitelist 从某枚节点的配置层文件里读出 xxxConfigKeys 的**解析后取值**。
// 返回顺序即表顺序（前端渲染顺序），标识符解不出值时判红而不是跳过。
func goConfigKeyWhitelist(t *testing.T, file, varName string) []string {
	t.Helper()
	src := readGo(t, file)
	consts := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\t(\w+Key) += +"([^"]+)"`).FindAllStringSubmatch(src, -1) {
		consts[m[1]] = m[2]
	}
	block := regexp.MustCompile(`(?s)var ` + regexp.QuoteMeta(varName) + ` = \[\]string\{(.*?)\}`).FindStringSubmatch(src)
	if block == nil {
		t.Fatalf("%s 里没定位到 var %s = []string{…}（换成函数或 append 需同步本围栏）", file, varName)
	}
	var out []string
	for _, raw := range strings.Split(block[1], ",") {
		id := strings.TrimSpace(strings.Split(raw, "//")[0])
		if id == "" {
			continue
		}
		v, ok := consts[id]
		if !ok {
			t.Fatalf("%s 的 %s 里有一项 %q 不是本文件里形如 xxxKey = \"…\" 的常量：取值解不出，围栏不能比一半", varName, id, id)
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		t.Fatalf("%s 是空的（那一族的旋钮声明整条没了）", varName)
	}
	return out
}

// TestResumeNodePanelKeysMatchGoWhitelists 三枚节点的「面板写进 workConfig 的键」⇔
// Go 侧白名单 ⇔「配置」Tab 标签括号里点名的键，三向逐字对齐。
func TestResumeNodePanelKeysMatchGoWhitelists(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	readFn := jsFnRange(t, al, "alReadNodeConfig")
	tabFn := jsFnRange(t, al, "alNodeConfigTab")
	for _, typ := range resumeNodeTypes {
		want := goConfigKeyWhitelist(t, resumeNodeFiles[typ], resumeNodeConfigVars[typ])

		// 读回链：o.<键> = 与 delete o.<键> 都算「这一族碰过这个键」。
		body := jsBranchBody(t, readFn, typ)
		written := map[string]bool{}
		for _, m := range regexp.MustCompile(`o\.(\w+)`).FindAllStringSubmatch(body, -1) {
			written[m[1]] = true
		}
		var got []string
		for k := range written {
			got = append(got, k)
		}
		eqSet(t, typ+" 读回链写的键 ↔ Go 白名单", got, want)

		// 面板标签括号里点名的键：只认「紧跟在汉字后面」的那一处 —— `function (k)` 那种
		// JS 形参也是括号，按 \w+ 一律收就会把形参当成旋钮名（本项目标签的写法恒为「中文名(key)」）。
		tab := jsBranchBody(t, tabFn, typ)
		// 2026-10-22 用户裁定「把多选框放到模板 tab 页」⇒ requireSections 的标签搬进了「模板」栏
		// （渲染函数 alResumeSectionsField），配置栏分支里读不到它，得按类型把那枚渲染函数一起算进窗口。
		// 2026-10-23 改判：formats **搬回**「配置」栏，但标签仍不在分支体里——分支只写一句
		// `alTrFormatsField(cfg) +`，那句「导出的格式(formats)」住在函数体内（第一遍误按"分支自带"
		// 把这一支删掉，本判据立刻报「填不到的暗参数」，故两枚渲染函数都得补进窗口）。
		// 判据没放宽：这三向对齐的本意是「Go 认的每个键，面板上都有一个写着它名字的标签」。
		if typ == "model-constraint" {
			tab += jsFnRange(t, al, "alResumeSectionsField")
		}
		if typ == "template-render" {
			tab += jsFnRange(t, al, "alTrFormatsField")
		}
		var named []string
		for _, m := range regexp.MustCompile(`\p{Han}\((\w+)\)`).FindAllStringSubmatch(tab, -1) {
			named = append(named, m[1])
		}
		for _, k := range want {
			if !stringIn(k, named) {
				t.Errorf("%s：Go 侧有旋钮 %q，但「配置」Tab 的标签里没有一处写着 (%s)——填不到的暗参数", typ, k, k)
			}
		}
		for _, n := range named {
			// compressMode 由共用的压缩段带来（只有约束节点那一支拼了 compact），不属于本族白名单。
			if n == "compressMode" {
				continue
			}
			if !stringIn(n, want) {
				t.Errorf("%s：面板标签点名了 %q，Go 白名单里没有这一枚——填了没人读的假旋钮", typ, n)
			}
		}
	}
}

// TestResumeConfigTabListMatchesBranchSets 「配置」Tab 名单 ⇔ 面板渲染分支 ⇔ 读回分支，三向同集。
//
// 为什么单开一条：AL_CONFIG_TAB_TYPES 决定「图标能不能点开、保存时读不读 workConfig」，
// 而真正干活的是两条 if 链。名单里加一类而链里没分支 = 点开是空的；
// 链里有分支而名单里没它 = 那一格的配置永远不会被保存（本族第一遍台账就是这么漏掉 W5 那格的）。
func TestResumeConfigTabListMatchesBranchSets(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	list := jsArrayStrings(t, al, "AL_CONFIG_TAB_TYPES")
	branches := func(fn string) []string {
		seen := map[string]bool{}
		var out []string
		for _, m := range regexp.MustCompile(`t === '([a-z0-9-]+)'`).FindAllStringSubmatch(jsFnRange(t, al, fn), -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				out = append(out, m[1])
			}
		}
		if len(out) == 0 {
			t.Fatalf("%s 里一条类型分支都没认出来（写法变了要同步本围栏，否则它退化成单向比对）", fn)
		}
		return out
	}
	eqSet(t, "AL_CONFIG_TAB_TYPES ⇔ alNodeConfigTab 分支", list, branches("alNodeConfigTab"))
	eqSet(t, "AL_CONFIG_TAB_TYPES ⇔ alReadNodeConfig 分支", list, branches("alReadNodeConfig"))
	// 三枚新节点必须在名单里（少一枚 = 那一格的配置保存下来什么也没有）。
	for _, typ := range resumeNodeTypes {
		if !stringIn(typ, list) {
			t.Errorf("%s 不在 AL_CONFIG_TAB_TYPES 里", typ)
		}
	}
}

// TestResumeNodePanelInputIdsAreLive 面板里那些元素 id 必须真的被读回链按同一个名字取值：
// 只改一边就是「输入框在、保存下来什么也没有」。
func TestResumeNodePanelInputIdsAreLive(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	readFn := jsFnRange(t, al, "alReadNodeConfig")
	pairs := []struct{ typ, id string }{
		{"model-constraint", "alCfgMcJsonName"}, {"model-constraint", "alCfgMcTplName"}, {"model-constraint", "alCfgMcMaxRepair"},
		{"template-render", "alCfgTrHtmlName"},
		{"template-render", "alCfgDcTitle"}, {"template-render", "alCfgDcBg"},
	}
	for _, p := range pairs {
		body := jsBranchBody(t, readFn, p.typ)
		if !strings.Contains(body, "'"+p.id+"'") && !strings.Contains(body, "#"+p.id) {
			t.Errorf("%s 的读回链没有取 %s 的值（面板改了 id 而读回还用旧名 = 填了不落库）", p.typ, p.id)
		}
	}
	// 两枚主题格现在各是一枚隐藏 input（编辑器搬到「模板」那一栏），三侧必须同名：
	// 渲染（id="…"）+ 读回（val(m, '…')）+ 面板接线（querySelector('#…')）。
	// 计数按裸名字来（不带引号）：三种写法各带一种引号形状，按 '名字' 数会把渲染侧漏掉，
	// 而「面板接错格子」恰恰就是这一族最贵的一次漂移（选了没生效，且没有任何报错）。
	for _, hook := range []string{"alCfgMcTheme", "alCfgTrTheme"} {
		if n := strings.Count(al, hook); n < 3 {
			t.Errorf("%s 只出现 %d 次（渲染 1 + 读回 1 + 面板接线 1），少一次就是其中一侧接错名字", hook, n)
		}
		// 两侧都必须真的按 id 取值/写值，而不是只在那段注释里提了一嘴。
		if !strings.Contains(al, `id="`+hook+`"`) {
			t.Errorf("面板没有渲染 #%s 那一格：theme 没有真身，读回链取的是空气", hook)
		}
		typ := "model-constraint"
		if hook == "alCfgTrTheme" {
			typ = "template-render"
		}
		if !strings.Contains(jsBranchBody(t, readFn, typ), "'"+hook+"'") {
			t.Errorf("%s 的读回链没有取 %s 的值：面板写进去了，保存下来什么也没有", typ, hook)
		}
	}
	// 两枚下拉与两处勾选组按 data 钩子/选择器取值，钩子名两侧必须同一个。
	for _, hook := range []string{"alCfgTrMode", "alCfgDcPaper"} {
		if n := strings.Count(al, "'"+hook+"'"); n < 2 {
			t.Errorf("%s 只出现 %d 次（渲染 1 次 + 读回 1 次），少一次就是其中一侧接错名字", hook, n)
		}
	}
	for _, sel := range []string{"[data-mc-sec]:checked", "[data-dc-format]:checked"} {
		if !strings.Contains(al, sel) {
			t.Errorf("读回链少了勾选组取数 %s：那一组勾了也不落库", sel)
		}
		if !strings.Contains(al, `data-mc-sec=`) && !strings.Contains(al, `data-dc-format=`) {
			t.Errorf("面板没有写出 %s 那一族钩子（渲染侧改名而读回侧照旧 = 静默丢配置）", sel)
		}
	}
}

// TestResumeThemeHasNoSecondHandwrittenList 前端不许再抄一份内置主题清单（2026-10-21 的裁定）。
//
// 旧形状：04 里那枚 AL_RESUME_THEME_OPTIONS 下拉与 render 包的 builtinNames 逐条同值，靠本围栏钉。
// 新形状：theme 由「模板」那一栏编辑，选项整份来自 GET /template-library（后端拿 render.ListTemplates 现列），
// 于是「后端加一套主题、前端下拉没加」这一类失效在结构上不可能发生——没有第二份可漏抄。
// 这条判据因此从「两份逐字相等」换成「第二份根本不存在」：JS 里除了缺省值 classic，
// 不许出现任何一枚内置主题的 id（出现就说明有人又手抄了一张表，而那张表已经开始漂）。
// rtpDefaultThemeID 两枚节点留空时用的那一枚缺省主题（= nodes 包的 mcDefaultTheme/trDefaultTheme）。
// 本围栏唯一允许写死的一枚主题 id：它是「留空落到哪」的账面口径，不是清单的一行——
// 清单里其余九套一旦在 JS 里出现，就说明有人又手抄了一份表（那条判据见下一条用例）。
const rtpDefaultThemeID = "classic"

func TestResumeThemeHasNoSecondHandwrittenList(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	if strings.Contains(al, "AL_RESUME_THEME_OPTIONS") {
		t.Fatal("前端又长出第二份内置主题清单（AL_RESUME_THEME_OPTIONS）：主题取值域的唯一起手应是 GET /template-library")
	}
	for _, id := range render.BuiltinIDs() {
		if id == rtpDefaultThemeID {
			continue
		}
		if strings.Contains(al, "'"+id+"'") {
			t.Errorf("JS 里出现内置主题 id %q 的字面量：那就是第二份清单的一行", id)
		}
	}
	// 两枚节点的 theme 都必须由「模板」那一栏编辑：面板里既要有取格子的话，也要有写值的动作。
	if !strings.Contains(al, "function alRtpThemeField(m)") || !strings.Contains(al, "function alRtpPushTheme(m)") {
		t.Error("面板没有「取 theme 那一格 + 把选中项推回去」这两手：那一栏与 workConfig 就是两条不相干的路")
	}
	// 四条路由都得真的走到（缺一条就是那一半功能在前端没有出口：列不出来 / 渲不出预览 / 传不上 / 删不掉）。
	for _, call := range []string{
		"api('GET', alResumeTemplateUrl('/tree')",
		"api('POST', alResumeTemplateUrl('/preview')",
		"fetch(alResumeTemplateUrl('/uploads')",
		"api('DELETE', alResumeTemplateUrl('/templates')",
	} {
		if !strings.Contains(al, call) {
			t.Errorf("面板里没有这一句调用 %q：那一条路由在前端没有发射器", call)
		}
	}
	// 两枚隐藏 input 必须在「配置」栏的渲染分支里，否则读回链取不到、面板也没有落点。
	tab := jsFnRange(t, al, "alNodeConfigTab")
	for _, p := range []struct{ typ, id string }{{"model-constraint", "alCfgMcTheme"}, {"template-render", "alCfgTrTheme"}} {
		body := jsBranchBody(t, tab, p.typ)
		if !strings.Contains(body, `id="`+p.id+`"`) {
			t.Errorf("%s 的「配置」栏没有 #%s 那一格：模板栏选了没处写", p.typ, p.id)
		}
		if strings.Contains(body, "alSelectField('"+p.id+"'") {
			t.Errorf("%s 的「配置」栏还留着主题下拉：与「图1选模板的功能不要了」相反", p.typ)
		}
		// 键名必须在标签里点名（本文件第一条用例靠 \p{Han}\((\w+)\) 取标签，这里先自查形状）。
		if !regexp.MustCompile(`\p{Han}\(theme\)`).MatchString(body) {
			t.Errorf("%s 的「配置」栏没有一处「汉字(theme)」的标签：theme 这一格在面板上说不出自己叫什么", p.typ)
		}
	}
}

// TestResumeSectionOptionsComeFromSchemaRoute 「必须写出内容的栏目」那一格不许再有第二份手抄清单。
//
// 旧形状（2026-10-25 之前）：04 里那枚 `AL_RESUME_SECTIONS` 与 `render.BuiltinSections()` 十枚栏目名
// 逐条同值，本围栏按「两份逐字相等」钉。那条判据本身就写死了：后端加一栏、或用户上传一份
// 接口文档（栏目叫「床带数据推入」），面板都列不出它——这张画布于是只能出简历。
// 新形状：取值域整份来自 GET /template-library/schema 的 roots（后端用 render.DocSchemaOf 从
// **选中那一份模板的文本**反推，与画布上约束节点吃的同一只手），所以判据与主题那一族一样，
// 从「两份相等」换成「第二份根本不存在」＋「这一格真去读那一口」。
func TestResumeSectionOptionsComeFromSchemaRoute(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	// 钉的是**那张表又长回来了**这个形状（一枚声明），而不是字符串本身：本片文件头与 04 里
	// 那段历史注释也写着这个名字，按「出现过就红」判会把说明自己钉死（说明留着是为了下一个人知道改哪儿）。
	// 改名重抄一份清单这一手由下面 ① 那条兜：那一格必须真的按 st.roots 画。
	if strings.Contains(al, "var AL_RESUME_SECTIONS") {
		t.Fatal("前端又长出第二份手抄栏目清单（var AL_RESUME_SECTIONS）：那一格的取值域只能来自 GET /template-library/schema")
	}
	// ① 画那一格的手必须读 schema 回的那串 roots，而且仍然画成勾选框（不是自由文本——
	// 手打错一个字母就是一条静默失效的要求，那半裁定没撤）。
	sec := jsFnRange(t, al, "alResumeSectionsField")
	if !strings.Contains(sec, "st.roots") || !strings.Contains(sec, "data-mc-sec") {
		t.Error("alResumeSectionsField 没按选中模板的 roots 画勾选框：那一格要么退回手抄清单，要么退回自由文本")
	}
	// ② 模板里没有、配置里已勾着的那几栏必须照样列出来（不列就是「一保存就抹掉用户原来勾的」，
	// 且没有任何回执）。
	if !strings.Contains(sec, "这份模板里没有这一栏") {
		t.Error("表外已勾栏目没有被点名列出：读回链按 :checked 取值，不列出来就是静默丢配置")
	}
	// ③ 谁画这一格、谁去读形状、谁在换模板时重读——三处调用点都得在，少一处就是那一格永远停在空态。
	//    ⚠ 2026-10-26 起「读形状」那一枚叫 alRtpLoadSchema：它一次回包喂两个读者
	//      （这一组勾选框的 roots 与「数据规则」页的 schema），不再只为勾选框服务。
	moved := jsFnRange(t, al, "alRtpMovedRender")
	if !strings.Contains(moved, "alResumeSectionsField(") || !strings.Contains(moved, "alRtpLoadSchema(") {
		t.Error("模板栏那个槽没画那一格或没去读形状：勾选框搬过去之后没有任何一处把它填上（面板上直接不见了）")
	}
	load := jsFnRange(t, al, "alRtpLoadSchema")
	if !strings.Contains(load, "'/schema'") || !strings.Contains(load, "alResumeTemplateUrl(") {
		t.Error("alRtpLoadSchema 没走 template-library 那个口的 /schema：栏目清单又变成前端自己编的那一份")
	}
	if !strings.Contains(jsFnRange(t, al, "alResumeTemplateSelect"), "alRtpLoadSchema(") {
		t.Error("换一份模板没重读形状：那一串栏目与数据规则还是上一份模板的，勾上去就是表外要求")
	}
	// ④ 读回来要原地重画那一格，且重画前保住人已勾着的（否则异步回执会把他刚点的那一格取消掉）。
	repaint := jsFnRange(t, al, "alRtpMovedRepaint")
	if !strings.Contains(repaint, "[data-mc-sec]:checked") || !strings.Contains(repaint, "alRtpMovedRender(") {
		t.Error("原地重画没并回当前勾选就直接重画：schema 的回执会把用户刚勾的那一栏无声取消")
	}
	// ⑤ 后端那一口的出处必须是模板自己声明的形状，不是简历结构体的反射。
	handler := readGo(t, "handler/loop_handler_resume_template.go")
	if !strings.Contains(handler, "render.DocSchemaOf(") || !strings.Contains(handler, ".Roots()") {
		t.Error("schema 读口没从模板文本反推 roots：前端读回来的还是那份反射出来的简历清单")
	}
	// 2026-10-23 改判：formats **搬回**「配置」栏（渲染节点编辑不需要模板预览，导出格式作配置项更顺手），
	// 由 `04` 里 template-render 分支直接调 alTrFormatsField。三条各挡一手，缺一都会静默：
	// ①配置栏那一支得真把它画出来——函数写好没人调＝面板上整枚旋钮不见了，而「一个都不勾＝三种全出」
	// 会让用户以为勾生效了；②模板栏那个槽不许再画任何 formats——两栏各一枚同名 `data-dc-format` 勾选框，
	// 读回链那句 `querySelectorAll('[data-dc-format]:checked')` 是跨栏收集的，改一边另一边照旧生效；
	// ③上一代住在模板栏的那枚渲染函数不许长回来（死重量留着，下次改判时没人知道该改哪一枚）。
	tr := jsBranchBody(t, jsFnRange(t, al, "alNodeConfigTab"), "template-render")
	if !strings.Contains(tr, "alTrFormatsField(") {
		t.Error("「配置」栏的 template-render 分支没调 alTrFormatsField：这枚旋钮整栏都不画了，缺省三格式全出")
	}
	if strings.Contains(moved, "FormatsField(") {
		t.Error("模板栏那个槽又在画 formats：两栏各一枚 data-dc-format 勾选框，读回跨栏收集，勾一边另一边照旧生效")
	}
	if strings.Contains(al, "function alDocFormatsField(") {
		t.Error("alDocFormatsField 长回来了：formats 已改由「配置」栏的 alTrFormatsField 画，两份渲染就是一处死重量")
	}
}

// TestResumePaperAndFormatOptionsMatchEngines 纸张与格式两张下拉 ⇔ 被调用方的取值域。
func TestResumePaperAndFormatOptionsMatchEngines(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	papers := regexp.MustCompile(`(?s)var AL_PDF_PAPER_OPTIONS = \[(.*?)(\n  \]|\n\n)`).FindStringSubmatch(al)
	if papers == nil {
		t.Fatal("没定位到 AL_PDF_PAPER_OPTIONS")
	}
	var gotPapers []string
	for _, m := range regexp.MustCompile(`value: '([^']+)'`).FindAllStringSubmatch(papers[1], -1) {
		gotPapers = append(gotPapers, m[1])
	}
	eqSet(t, "纸张下拉 ⇔ htmlprint.Papers()", gotPapers, htmlprint.Papers())

	fmts := regexp.MustCompile(`(?s)var AL_DOC_FORMAT_OPTIONS = \[(.*?)(\n  \]|\n\n)`).FindStringSubmatch(al)
	if fmts == nil {
		t.Fatal("没定位到 AL_DOC_FORMAT_OPTIONS")
	}
	var gotFmt []string
	for _, m := range regexp.MustCompile(`value: '([^']+)'`).FindAllStringSubmatch(fmts[1], -1) {
		gotFmt = append(gotFmt, m[1])
	}
	eqSet(t, "格式勾选 ⇔ export.Formats()", gotFmt, export.Formats())

	// 出厂缺省必须在文案里说得和后端一致：classic / a4 / 三种全出。
	tab := jsBranchBody(t, jsFnRange(t, al, "alNodeConfigTab"), "template-render")
	if !strings.Contains(tab, "三种全出") {
		t.Error("转换节点的面板没说「一个都没勾＝三种全出」：留空的语义只能靠读代码才知道")
	}
}

// TestResumeNodeTypesFullyRegistered 三枚类型在每个按类型枚举的表里各登记一次。
// 少哪一处的后果都写在各自主句里：这一族一直在拆的就是「画布上有它，别处当它不存在」。
func TestResumeNodeTypesFullyRegistered(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	app := readStatic(t, "app.js")
	trace := readStatic(t, "trace.js")
	css := readStatic(t, "style.css")
	for _, typ := range resumeNodeTypes {
		quoted := "'" + typ + "'"
		checks := []struct {
			what, src, want string
		}{
			{"中文名 alNodeLabel", al, `t === ` + quoted + ` ? '`},
			{"说明书 NODE_DESCRIPTIONS", al, quoted + ": '"},
			{"帮助 NODE_HELP", al, quoted + ": {"},
			{"分类 AL_NODE_CAT", al, quoted + ": '"},
			{"短说明 AL_NODE_BRIEF", al, quoted + ": '"},
			{"图标 alNodeIcon", al, "case " + quoted + ":"},
			{"配置页名单 AL_CONFIG_TAB_TYPES", al, quoted},
			{"卡片读数分支", al, "n.type === " + quoted},
			{"时间线标签", app, quoted + ": '"},
			{"时间线功耗档位", app, "case " + quoted + ":"},
			{"轨迹标签 NODE_TYPE_LABEL", trace, quoted + ": '"},
			{"卡片配色 --nc", css, ".rf-cnode.rf-" + typ},
			{"信息栏徽标配色", css, ".rf-badge.rf-b-" + typ},
		}
		for _, c := range checks {
			if !strings.Contains(c.src, c.want) {
				t.Errorf("%s 里没有 %s（后果：这一处对 %s 一无所知）", c.what, c.want, typ)
			}
		}
	}
}

// TestResumeCompactFamilyMembership 只有真调模型的约束节点进压缩族，两枚文件节点不进。
// 「名单 ⇔ 后端接了 newNodeCompactionTrace」那一条由既有的 TestStaticCompactNodeTypeListsAgree
// 负责（它调 goCompactTraceTypes 现扫执行器），这里只点名本族三枚的归属，不重抄一遍算法。
func TestResumeCompactFamilyMembership(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	app := readStatic(t, "app.js")
	comp := jsArrayStrings(t, al, "AL_COMPACT_TYPES")
	entry := jsArrayStrings(t, app, "AL_COMPACT_ENTRY_TYPES")
	eqSet(t, "AL_COMPACT_TYPES ⇔ AL_COMPACT_ENTRY_TYPES", comp, entry)
	if !stringIn("model-constraint", comp) {
		t.Error("model-constraint 不在压缩族名单里：它每轮至少烧一次调用，图标点开却没有压缩段")
	}
	for _, bad := range []string{"template-render"} {
		if stringIn(bad, comp) {
			t.Errorf("%s 进了压缩族名单：那一类压根不调模型，挂上去就是给没压缩段的节点挂假入口", bad)
		}
	}
	// 约束节点走的是**一次性评估会话**（constraint-{runId}-{nodeId}），没有累积历史：
	// 挂在 AL_COMPACT_HISTORY_TYPES 上就是在撒谎（面板与明细会写「本轮压历史」）。
	if stringIn("model-constraint", jsArrayStrings(t, al, "AL_COMPACT_HISTORY_TYPES")) {
		t.Error("model-constraint 被列进「有会话历史通道」那格：它跑的是独立评估会话")
	}
	if !strings.Contains(readGo(t, "../loop/nodes/model_constraint.go"), "newNodeCompactionTrace(ctx)") {
		t.Error("model_constraint.go 没接压缩入口，却留在前端压缩族名单里（四处名单与代码各说一半）")
	}
	for _, f := range []string{"../loop/nodes/template_render.go"} {
		if strings.Contains(readGo(t, f), "newNodeCompactionTrace") {
			t.Errorf("%s 接了压缩入口：它不调模型", f)
		}
	}
}

// TestResumeTemplateUploadIsAgentImport 那颗上传入口改语义之后的接线（2026-10-23）。
//
// 这一族从「原样落盘一份 .html」改成「交后台 agent 整理成模板 + 配套数据 JSON」，全程是字符串接线，
// 少任何一处都不报错，只把功能静默换成另一件事：
//   - multipart 字段名漂了 ⇒ 后端取到零枚文件，那句「没有收到文档」看起来像用户没选；
//   - 提示词那一枚 append 掉了 ⇒ 用户在那一格打的字静默丢弃，整理出来的是整份文档的原样摘要；
//   - 前端还留着 multiple ⇒ 一次选三份，后端整批退回，用户收到一句他做错了的提示；
//   - 整理成功后的回包（modeDesc/attempts/notes/data）不读 ⇒ 白等几十秒之后界面上什么交代都没有；
//   - 配套数据不灌进数据格 ⇒ 用户传的简历传完了还是看见「张三」，等于这功能没做。
func TestResumeTemplateUploadIsAgentImport(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	hs := readGoPkg(t, "handler")
	// ↑ 读整包而不是读单本：2026-10-27 把「上传那一刻」那一族拆进 loop_handler_resume_upload.go（同包搬家，一个字节的行为都没改），
	// 而这一格问的是「这一族里有没有这句」——按包读，符号在包内搬家就不会再打破 pin。
	shard := readRepoFile(t, "static/split/agentloop.js/04a-resume-template-panel.js")
	upload := jsFnRange(t, al, "alResumeTemplateUpload")

	// ① 两枚 multipart 字段名两头同源（文件 + 提示词），名字都从 Go 的常量现取，不在这儿抄第二份。
	filesField := goIndexOf(t, hs, "const", "resumeTplField")
	promptField := goIndexOf(t, hs, "const", "resumeTplPromptField")
	for _, want := range []string{"fd.append('" + filesField + "', box.files[0])", "fd.append('" + promptField + "'"} {
		if !strings.Contains(upload, want) {
			t.Errorf("上传那趟没有 %q：后端按 %q 与 %q 取，缺哪一枚那一格就整份静默丢弃", want, filesField, promptField)
		}
	}

	// ② 一次一份：文件格上不许再有 multiple（后端那条「一次只能整理一份」才有对应的入口形状）。
	for _, line := range strings.Split(shard, "\n") {
		if strings.Contains(line, `data-rtp="files"`) && strings.Contains(line, "multiple") {
			t.Error(`文件格还带 multiple：后端一次只整理一份，多选只会得到一句「请逐份上传」`)
		}
	}
	if !strings.Contains(hs, "一次只能整理一份") {
		t.Error("handler 没有那句「一次只能整理一份」：前端一次一份的形状失去后端对应")
	}

	// ③ 那颗入口改名的这件事本身：它现在传的是文档，由文档生成模板
	//    （2026-10-23 用户裁定那张表单讲的就是「根据上传文档生成 html 模板」这一件功能）。
	if !strings.Contains(shard, "根据上传文档生成 HTML 模板") {
		t.Error("那张表单没写「根据上传文档生成 HTML 模板」：功能名已改成「由上传的文档生成 HTML 模板」，文案还在说上传模板")
	}
	if strings.Contains(shard, "上传新模板") {
		t.Error("那颗钮还留着「上传新模板」的字样：用户会以为自己交上来的必须是一份写好的模板")
	}
	// 提示词那一格必须在 </label> **之后**：label 套着的任何控件都是那颗文件钮的替身，
	// 在里面打字会变成「一点就弹文件选择框」——形状判据只能按先后取。
	labelAt := strings.Index(shard, `<label class="rtp-upload-btn"`)
	labelEnd := -1
	promptAt := strings.Index(shard, `data-rtp="prompt"`)
	if labelAt >= 0 {
		if i := strings.Index(shard[labelAt:], "</label>"); i >= 0 {
			labelEnd = labelAt + i
		}
	}
	if labelAt < 0 || labelEnd < 0 || promptAt < 0 || promptAt < labelEnd {
		t.Errorf("提示词那一格不在那颗文件钮的 label 之后（label=%d labelEnd=%d prompt=%d）："+
			"它在 label 里，点进输入框会弹出文件选择框", labelAt, labelEnd, promptAt)
	}

	// ④ 同步等的那句提示真的挂上回执格（2026-10-23 用户裁定「同步等，面板显示正在整理」）。
	// 2026-10-24 起那一句带文件名（选的是 .pptx 却念 PDF 那一句，界面上无从分辨）。
	if !strings.Contains(upload, "st.busyText = '正在整理「' + fname + '」…'") {
		t.Error("上传那趟没有挂 busyText：几十秒的同步等待在界面上与「点了没反应」同一个样子")
	}
	paint := jsFnRange(t, al, "alResumeTemplatePaint")
	if !strings.Contains(paint, "st.busy ? st.busyText : st.receipt") {
		t.Error("paint 没有把 busyText/receipt 画进回执格：那句提示与整理结果都到不了用户眼前")
	}

	// ⑤ 整理成功的回包：四样读数两头都在（handler 少投影一样，这里就红）。
	// kindDesc 是 2026-10-23 加的那一格：它念的是「这份文档被怎么变成 HTML 的」——
	// 传 PDF 的用户若只看 modeDesc，会以为自己那份被当成 HTML 直接读了。
	//
	// ⚠ 2026-10-26 起 `data` 不在这一列：那一格演示数据以前会被灌进可编辑的「数据 JSON」格，
	//    那一格随「这里只有模板及模板约束」这一条裁定整格撤掉了，界面上不再有它的读者。
	//    后端照旧投影它（盘上那份 <id>.json 仍作预览演示数据用），但契约不再要求前端读它——
	//    强留这一条断言只会逼出一个没人看的字段。
	for _, k := range []string{"kindDesc", "modeDesc", "attempts", "notes"} {
		if !strings.Contains(upload, "d."+k) {
			t.Errorf("上传回执没读 d.%s：后端投影了这一格，界面上却没有读者", k)
		}
		if !strings.Contains(hs, `Put("`+k+`"`) {
			t.Errorf("handler 没有 Put(%q)：前端读的 d.%s 是一枚没投影出去的字段", k, k)
		}
	}
	// 新建模板要交代**两份产物**（2026-10-26 用户裁定「新建模板是生成 html 模板以及 json schema」）：
	// 回执里若只念「已整理成模板」，用户不知道数据规则那一份也跟着有了、更不知道去哪一页看。
	if !strings.Contains(upload, "数据规则（JSON Schema）已按这份模板生成") {
		t.Error("上传回执没点名数据规则：那份产物在界面上等于没交代（也不知道要去「数据规则」页看）")
	}

	// ⑥ 预览**不执行任何数据**（2026-10-26 两道裁定叠加：先「预览示例不需要，砍掉」，
	// 同日截图批注再「不进行空数据预览渲染。预览模板原有样式」）：
	// 前端不喂示例数据、后端连空数据执行都不做——回的就是模板字节原样。
	// 预览格顶上那一句说明由 .rtp-pane-note 念（见下面那条断言）。
	prev := jsFnRange(t, al, "alResumeTemplatePreview")
	if strings.Contains(prev, "_rtpSample") || strings.Contains(prev, "data: data") {
		t.Error("预览还在喂示例数据：那份数据在真正跑画布时没有读者（2026-10-26 裁定「预览示例不需要，砍掉」）")
	}
	// 内置演示样例本身也要真的不在了（留着就是「随时可能有人再把它接回去」的死重量）。
	if strings.Contains(al, "_rtpSample") {
		t.Error("前端还留着内置演示样例 _rtpSample：示例数据整族撤掉之后它是没有读者的死重量")
	}
	// 预览格顶上那一句必须有：不念它，页面上那些按字面显示的 {{.占位}} 会被读成预览坏了。
	build := jsFnRange(t, al, "alResumeTemplateBuild")
	if !strings.Contains(build, `rtp-pane-note`) || !strings.Contains(build, "模板原有样式") {
		t.Error("预览格没有那一句「预览的是模板原有样式」：不执行数据之后，字面占位引用会被读成预览坏了")
	}
	// handler 那一半（预览那一支）也不许再去读盘上那份配套数据、不许再执行模板字节。
	// ⚠ 只判 previewResumeTemplate 那一支：「按提示词改模板」那一趟拿存量数据做验收渲染是另一回事，
	//    整文件禁掉 UserDataBytes 会把那一支一起误伤（它不是预览，也没有第二份账）。
	pvAt := strings.Index(hs, "func (h *AgentLoopHandler) previewResumeTemplate(")
	pv := hs
	if pvAt >= 0 {
		if n := strings.Index(hs[pvAt:], "\nfunc "); n > 0 {
			pv = hs[pvAt : pvAt+n]
		} else {
			pv = hs[pvAt:]
		}
	} else {
		t.Fatal("handler 里找不到 previewResumeTemplate：改名需同步本测试")
	}
	if strings.Contains(pv, "UserDataBytes") {
		t.Error("预览还在读盘上那份配套数据：示例数据整族撤掉之后那一趟必须原样回模板字节")
	}
	// 空数据执行整条退场（2026-10-26 截图批注「不进行空数据预览渲染」）：这一支只许
	// ParseTemplate 验语法 + 原样回字节；RenderBytes 一回来，`{{if .栏目}}` 就又会被吃掉。
	if strings.Contains(pv, "RenderBytes") {
		t.Error("预览又在执行模板（RenderBytes）：空数据执行会把条件段整段吃掉、占位符抹成空串（用户裁定「预览模板原有样式」）")
	}
	// 那一格可编辑的演示数据必须真的不在了（不是藏起来）：留着它，
	// 用户在这一页改的东西与真正跑画布用的数据就是两笔账，而后者他看不见。
	if strings.Contains(build, `class="rtp-data"`) || strings.Contains(build, "st.dataDirty") {
		t.Error("面板还在造可编辑的「数据 JSON」格：这一栏只该有模板与模板约束（2026-10-26 裁定）")
	}

	// ⑦ 文件框 accept 与后端 resumeTplExts 必须是同一张表（2026-10-23 起这一格不再只收 HTML）。
	// 两张表分住两侧：前端放行了后端不收的扩展名 ⇒ 用户选得出却必被拒（且看不出差别在哪）；
	// 后端认的里有前端没列出的 ⇒ 那条路永远没人走得到。所以按字面逐枚比对，不比个数。
	accAt := strings.Index(shard, `accept="`)
	if accAt < 0 {
		t.Fatal("文件框没有 accept：可被选中的范围就只剩「所有文件」，而后端只收四种")
	}
	rest := shard[accAt+len(`accept="`):]
	if i := strings.IndexByte(rest, '"'); i < 0 {
		t.Fatal("accept 属性没闭合")
	} else {
		rest = rest[:i]
	}
	for _, e := range []string{".html", ".htm", ".pdf", ".docx", ".pptx", ".ppt"} {
		if !strings.Contains(rest, e) {
			t.Errorf("accept 缺 %s：这一枚在后端 resumeTplExts 里放行，界面上却选不出来", e)
		}
		if !strings.Contains(hs, `"`+e+`"`) {
			t.Errorf("handler 的 resumeTplExts 缺 %q：界面放行了它，后端却会拒", e)
		}
	}
	// 四种文档等待时念的那一句必须不一样（PDF 要等两趟）——少了 alRtpFileKind 那一支，
	// 传 PDF 的用户在最耗时的那一段上看到的是「正在整理」，以为卡在整理那一步。
	kindFn := jsFnRange(t, al, "alRtpFileKind")
	if !strings.Contains(kindFn, "'pdf'") || !strings.Contains(kindFn, "'docx'") {
		t.Error("alRtpFileKind 认不出 pdf/docx：四类文档等待时念的那一句就分不开")
	}

	// ⑧ 等待那一句必须**带文件名**（2026-10-24 用户截图：选的是一份 .pptx，底下念的却是 PDF 那一句）。
	// 这种「念的不是你选的那份」界面上无从分辨——名字进了句子，念错了用户一眼看得见。
	upFn := jsFnRange(t, al, "alResumeTemplateUpload")
	for _, want := range []string{
		`st.busyText = '正在整理「' + fname + '」…'`,
		`st.busyText = '正在把「' + fname + '」逐页转成图片、交给视觉模型还原成 HTML…'`,
		`st.busyText = '正在把「' + fname + '」转成 HTML…'`,
	} {
		if !strings.Contains(upFn, want) {
			t.Errorf("等待那一句少了带文件名的这一条 %s：念的与选的是不是同一份，界面上说不清", want)
		}
	}

	// ⑨ 已选那一行要能「去掉这份 / 中止这一趟」（2026-10-24 用户截图裁定）：
	// 选完不发之后，选错了没有退路就是「只能再选一次硬盖」；而请求在飞时清文件格没用，
	// 同一个把手得换成 abort。三样缺一样这一颗钮就是死的。
	pickFn := jsFnRange(t, al, "alRtpShowPicked")
	if !strings.Contains(pickFn, `x.setAttribute('data-rtp', 'upclear')`) {
		t.Error("已选那一行没有那枚「去掉这份」的钮：选错了没法退回，只能再选一份硬盖")
	}
	if !strings.Contains(pickFn, "中止") || !strings.Contains(jsFnRange(t, al, "alResumeTemplateClearPick"), "st.ctl.abort()") {
		t.Error("正在跑时那颗钮没有真的中断：请求在飞而界面上没有任何把手，与「点了没反应」同一种观感")
	}
	if !strings.Contains(upFn, "signal: ctl ? ctl.signal : undefined") {
		t.Error("上传那次 fetch 没带 signal：中止那一颗按下去了也停不掉已经发出去的请求")
	}
	// 中止之后不许再走那条收尾链——它会把文件格清掉、把「已中止」那句回执洗成空串。
	if !strings.Contains(upFn, "if (st.aborted) { st.aborted = false") {
		t.Error("中止后仍走上传收尾链：用户点中止换来的会是「什么都没说」，文件格还被清空")
	}

	// ⑩ 提交钮的转圈（2026-10-24 用户截图裁定「改成按钮正确旋转动画」）：
	// 按钮自己得有动静，且那枚转圈必须能被 hidden 关掉（它自带 display，全局没有 [hidden] 兜底）。
	paintFn := jsFnRange(t, al, "alResumeTemplatePaint")
	for _, want := range []string{
		`go.disabled = !!st.busy`,
		`spin.hidden = !st.busy`,
		`gotext.textContent = st.busy ? '正在生成…' : '生成 HTML 模板'`,
	} {
		if !strings.Contains(paintFn, want) {
			t.Errorf("重画少了 %s：跑起来时那颗钮没有动静（禁用 / 转圈 / 换文案三样是一套）", want)
		}
	}
	// 里面那两枚**不许**叫 data-rtp：这一片的委托是 closest('[data-rtp]')，而点按钮时
	// 点在的是文字（e.target 是里面那枚 span）——挂了 data-rtp 就会被它截住，
	// 按钮变成「点在文字上没反应、点在边上才动」这一族最难查的错（2026-10-24 真踩到过：
	// e2e 用真点击一发就红，而单测与 DOM click 都绿）。
	for _, bad := range []string{`data-rtp="spin"`, `data-rtp="gotext"`, `data-rtp="text"`} {
		if strings.Contains(shard, bad) {
			t.Errorf("提交钮里面那枚挂了 %s：点在按钮文字上的那一次会被 closest('[data-rtp]') 截住，"+
				"按钮一半能点一半不能点", bad)
		}
	}
	for _, want := range []string{`data-rtpgo="spin"`, `data-rtpgo="text"`} {
		if !strings.Contains(shard, want) {
			t.Errorf("提交钮少了 %s：转圈与文案各有自己的钩子才不会撞上委托那条 closest", want)
		}
	}

	// ⑪ 模板名那一格（2026-10-24 用户新增，同日第二次改判）：栏顶那行「导入到」读数连同它
	//   背后那枚隐式状态整撤，这一格从此**同时是落点**＝名字里那串 `目录/名字`。
	//   整族判据搬进 static_resume_tpl_upload_target_fence_test.go——本文件已顶在体量围栏的 1,000 行天花板上。
	css := readStatic(t, "style.css")
	if !strings.Contains(css, ".resume-tpl-panel .rtp-spin[hidden] { display: none; }") {
		t.Error("转圈那枚没有 [hidden] 兜底：它自带 display:inline-block，缺这条就一直转")
	}
	if !strings.Contains(css, "@keyframes rtp-spin") {
		t.Error("没有 rtp-spin 那一段动画：那颗钮上的圈根本不会转")
	}

	// ⑫ iframe 里的滚动条（2026-10-24 用户截图「滚动条风格与页面不一致」）：
	// 宿主页那套深色滚条是 CSS，而 CSS 跨不过 iframe 那道墙 ⇒ srcdoc 那份文档必须自己带上。
	// 少了它就是深底界面里横着一条白轨道的系统滚条，而这一族只有真浏览器量得出来
	// （Go 侧能钉的只是「这段文字在不在」，钉不住「滚条画成什么颜色」）。
	// 定义**只许有一处**：抄第二份，改配色时必漂一处，而两处看起来都「像是深色」。
	app := readStatic(t, "app.js")
	if strings.Count(app, "function mowenIframeScrollbarCss") != 1 {
		t.Errorf("mowenIframeScrollbarCss 定义了 %d 次：两处各抄一份，配色一改就漂",
			strings.Count(app, "function mowenIframeScrollbarCss"))
	}
	if !strings.Contains(app, "window.mowenIframeScrollbarCss = mowenIframeScrollbarCss") {
		t.Error("没有把那份滚条样式挂到 window：agentloop.js 是另一个 IIFE，取不到它，" +
			"简历预览那一格就只能自己再抄一份")
	}
	// 数值必须照抄宿主页那条全局规则，不然一致的只是「都是深色」，手感还是两套。
	if !strings.Contains(app, "rgba(255,255,255,.12)") || !strings.Contains(app, "scrollbar-width:thin") {
		t.Error("iframe 那份滚条不是宿主页那套数值：看着都深，但粗细与浓淡不是同一支")
	}
	// 两处 srcdoc 入口都要用上它（文件预览 / 简历预览）。
	if !strings.Contains(readStatic(t, "app.js"), "iframe.srcdoc = mowenWithIframeScrollbar(src)") {
		t.Error("文件预览那个 iframe 没带深色滚条：预览一份 HTML 文档时白滚条照样横在那儿")
	}
	if !strings.Contains(jsFnRange(t, al, "alRtpPreviewDoc"), "mowenIframeScrollbarCss()") {
		t.Error("简历预览的 srcdoc 没带深色滚条：预览区边上就是那条白轨道")
	}
	// ⚠ 不许用 color-scheme 那个 dark 声明来「顺手」解决：它把文档默认文字色一起翻白，
	//   而 iframe 里装的是白纸简历 / 白底文档 ⇒ 白纸白字，比滚条难看严重得多。
	//   只看函数体（注释里也要提这一句，整文件找会命中注释自己）。
	if strings.Contains(jsFnRange(t, app, "mowenIframeScrollbarCss"), "color-scheme") {
		t.Error("iframe 那份样式里带了 color-scheme：白纸简历会变成白纸白字")
	}
}
