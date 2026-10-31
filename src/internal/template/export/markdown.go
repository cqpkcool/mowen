// markdown.go：由**通用**配套数据现搭 Markdown，docx / pptx 两条出口的中间形状。
//
// 为什么中间站是 Markdown 而不是直接构造 OOXML：docx 的写手（docproc 的 native 引擎）
// 与 pptx 的构造器（pptxgen）各自只认一种输入——前者吃 Markdown，后者吃 []Slide，
// 而 []Slide 又是从 Markdown 解析出来的。所以这一层只要把那份数据摊成 Markdown，
// 两条出口就都是「已经在别的用例里验过的写手」，不必再新写第三份文件构造代码。
//
// 2026-10-25 批次 4 泛化（用户裁定：「现在是泛化成模板 schema，不是死的」）。这一层换掉的正是
// 「死的」那一半：旧形状 switch 在 `render.ResumeRenderData` 那几枚字段上，栏目名写死成
// 「工作经历 / 项目经历 / 证书 / 论文与著作 / 专业技能 / 自我评价」。上传一份接口文档整理出来的
// 模板，它的栏目叫「床带数据推入」——旧这一层**一个字都不会导出**（结构体里根本没有那个字段），
// 于是「网页全对、Word 空白」这条静默缺口就是这么来的。
//
// 三条现在的口径，改这一层前先读：
//  1. **栏目名与次序从数据与模板来，不在这里点名任何栏目**。次序吃 `DocData.Keys`
//     ——那一条是节点用 `(*render.DocSchema).OrderedRoots` 从**模板第一次引用到它们的先后**现取的，
//     与用户在页面上从上往下读到的栏目顺序同一条。表外没被模板引用的键**照样导出**（追在末尾，字典序）：
//     「JSON 里有、导出的 Word 里没有」是静默丢数据，比次序不好看严重得多。
//  2. **形状只认三种**：文本 / 对象 / 数组。这是 render 那把通用尺（docNormalize）的产物形状——
//     数字与布尔在它那里已收成文本，所以这一层不再判 float64/bool，也不写第二套容错。
//  3. **不猜语义**。哪一栏是「姓名」哪一栏是「经历」在这里无从知道，也不许知道：
//     标题那一行交给调用方（`Request.Title`），正文只按数据的形状摊。

package export

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
)

// DocData 一次导出的数据视图：**扶正后的**配套数据字节 + 顶层栏目的次序。
//
// 为什么带 Keys 而不是就地遍历 map：Go 的 map 无序，导出件必须「同输入必同字节」
// （否则「Word 里字体不对」这类问题根本复现不了）。次序的唯一出处是调用方
// （节点用 `(*render.DocSchema).OrderedRoots` 按模板第一次引用到它们的先后给），
// 这一层不再自己排一次——两处各排一次就是两份形状账。
type DocData struct {
	// JSON render.DocReport.JSON 那一串（docNormalize 的产物：值只会是文本/对象/数组）。
	JSON []byte
	// Keys 顶层栏目次序。允许与数据里的键不完全一致：多的键被忽略没有意义，所以
	// root()/orderedKeys 会把**没列进来的键**按字典序补在末尾；少了不影响。
	Keys []string
}

// maxHeadingLevel 小标题最深到第几级。
//
// 为什么封顶：这一层吃的是任意深度的数据（render 那边允许到 12 层）。`#####` 之后
// docproc 与 pptxgen 都不认，写进 Markdown 只会变成一串井号文本；封顶在最深处补一段普通文本，
// 内容一个字不丢，只是不再多一档字号。
const maxHeadingLevel = 4

// itemHeadingRunes 列表项里「短字段」的长度上限（按 rune 数）：短的都收进那行小标题，长的单独成段。
//
// 24 枚 rune 是给「公司名 · 职位 · 年份」这种留的——一条整段描述塞进小标题会在 Word 里换行、
// 在 PPT 里占满一张片，那既不是标题也不是正文。这个数只影响**版式**，不影响内容在不在。
const itemHeadingRunes = 24

// root 解出顶层对象；解不出来返回 nil（这时两条 Markdown 都是空的）。
//
// 这里不报错也不兜底：闸门在 render 那一层（数据不合通用结构时画布节点根本走不到导出这一步），
// 这一层再判一次就是第二把尺。
func (d DocData) root() map[string]any {
	if len(bytes.TrimSpace(d.JSON)) == 0 {
		return nil
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(d.JSON))
	dec.UseNumber() // 与 render 那把尺同一口径：万一有数字漏到这儿，不许被 float64 截掉末几位
	if err := dec.Decode(&generic); err != nil {
		return nil
	}
	m, _ := generic.(map[string]any)
	return m
}

// orderedKeys 这一层真正要逐枚导出的栏目清单：先按调用方给的次序，再把数据里**没被列进来**的键
// 按字典序补在末尾。补那一步是承重的：模板没引用的栏目照样在数据里，不补就是静默丢内容。
func (d DocData) orderedKeys(obj map[string]any) []string {
	seen := make(map[string]bool, len(obj))
	var out []string
	push := func(k string) {
		if seen[k] {
			return
		}
		if _, has := obj[k]; !has {
			return // 次序表里有、数据里没有：这一栏本轮没有内容，不写空标题
		}
		seen[k] = true
		out = append(out, k)
	}
	for _, k := range d.Keys {
		push(k)
	}
	var rest []string
	for k := range obj {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		push(k)
	}
	return out
}

// HasContent 那份数据里有没有内容可导（空对象、全是空串/空数组时两条出口只会给出空正文）。
//
// 判据与 render 的 docHasContent 同源（只看非空文本/非空容器）：调用方拿它决定「这一份该不该出声」，
// 而不是在这里再判一次数据合不合规——那是闸门的事。
func (d DocData) HasContent() bool {
	obj := d.root()
	for _, v := range obj {
		if !isEmptyValue(v) {
			return true
		}
	}
	return false
}

// DocMarkdown 配套数据 → 一篇连续文档的 Markdown。
//
// 契约：只写有内容的栏目（空栏不写标题，也不留空节）；title 非空时它是一级标题，
// 留空就不硬造一个（数据里没有「姓名」这种被认得的字段）。
func DocMarkdown(d DocData, title string) string {
	obj := d.root()
	var b strings.Builder
	if h := heading(1, title); h != "" {
		b.WriteString(h)
	}
	for _, k := range d.orderedKeys(obj) {
		v := obj[k]
		body := strings.TrimRight(sectionBody(v, 3), "\n")
		if body == "" {
			continue
		}
		b.WriteString(heading(2, k))
		b.WriteString(body + "\n\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// SlideMarkdown 配套数据 → 幻灯片切分的 Markdown（一枚栏目一张片）。
//
// 张数可预期：给了 title 就是 1 + 非空栏目数，没给就是非空栏目数。这条等式是简历答辩那套用法
// 留下来的唯一形状承诺，栏目名本身完全跟着数据走。
// 栏目正文里的 `###` 降为 `##`：pptxgen 在 `---` 分支里把 `##` 认成片内小标题，两档字号反而乱。
func SlideMarkdown(d DocData, title string) string {
	obj := d.root()
	var chunks []string
	if t := strings.TrimSpace(title); t != "" {
		chunks = append(chunks, "# "+t+"\n")
	}
	for _, k := range d.orderedKeys(obj) {
		v := obj[k]
		body := strings.TrimRight(sectionBody(v, 3), "\n")
		if body == "" {
			continue
		}
		chunks = append(chunks, "# "+k+"\n\n"+strings.ReplaceAll(body, "### ", "## "))
	}
	if len(chunks) == 0 {
		return ""
	}
	return strings.Join(chunks, "\n---\n")
}

// ─────────────────────────────────────────────────────────── 按形状摊正文

// sectionBody 一个值摊成 Markdown 正文（level＝这一层小标题该用的层级，3＝栏目内第一档；2 留给栏目名自己）。
//
// 三条分支就是那把尺的全部取值域（文本 / 对象 / 数组），没有第四条：
// 数字与布尔在 render 那一步已收成文本，容器里的 nil 与空串也被它删掉了。
// 空值一律摊成空串——调用方据此「这一栏不写」，不留光秃秃的标题。
func sectionBody(v any, level int) string {
	switch t := normalizedValue(v).(type) {
	case string:
		return textBody(t)
	case map[string]any:
		return recordBody(t, level)
	case []any:
		return listBody(t, level)
	}
	return ""
}

// normalizedValue 把 json.Number 折成文本（UseNumber 解出来的那一枚），其余形状原样返回。
//
// 为什么这一层还要折：render 那把尺确实已经折过，但 DocData.JSON 是公开入口
// （节点、测试、语料都直接喂字节），这里不折就会让一个数字掉进 default 分支变成**整栏丢失**。
func normalizedValue(v any) any {
	if n, ok := v.(json.Number); ok {
		return n.String()
	}
	return v
}

// textBody 一段文本：单行成一个段落，多行摊成项目符号（一条要点一行）。
func textBody(s string) string {
	lines := splitLines(s)
	if len(lines) == 0 {
		return ""
	}
	if len(lines) == 1 {
		return lines[0] + "\n\n"
	}
	return bullets(lines)
}

// recordBody 一份对象（一条记录）：
//   - 字段全是文本 ⇒ 收成一行读数（`字段1：值1 | 字段2：值2`）——「基本信息」这种扁平记录就该是页眉那一行；
//     **字段名必须留着**：这一层认不出哪个值是姓名、哪个是邮箱，而去掉名字之后
//     「荣誉奖项：年度技术奖」就只剩「年度技术奖」，页面上看得见的栏目名在 Word 里静默没了，
//     那正是本层要消灭的那类缺口（一行了字比一列要点便宜得多）。
//   - 带嵌套字段 ⇒ 文本字段各一条 `- **字段名**：值` 要点，嵌套字段先起一档小标题再递归。
//     （走到这一支说明这一栏不能被收成一行，标签是读者唯一能认出「哪个值是哪一项」的记号。）
func recordBody(m map[string]any, level int) string {
	var texts, nested []string
	for _, k := range sortedKeys(m) {
		if s, ok := normalizedValue(m[k]).(string); ok {
			if strings.TrimSpace(s) != "" {
				texts = append(texts, k)
			}
			continue // 空串：这一项没内容，不占位
		}
		if !isEmptyValue(m[k]) {
			nested = append(nested, k)
		}
	}
	if len(nested) == 0 {
		var parts []string
		for _, k := range texts {
			parts = append(parts, k+"："+strings.TrimSpace(normalizedValue(m[k]).(string)))
		}
		return joinLines(parts, " | ")
	}
	var b strings.Builder
	for _, k := range texts {
		b.WriteString("- **" + k + "**：" + strings.TrimSpace(normalizedValue(m[k]).(string)) + "\n")
	}
	for _, k := range nested {
		b.WriteString(heading(level, k))
		b.WriteString(sectionBody(m[k], level+1))
	}
	return strings.TrimRight(b.String(), "\n") + "\n\n"
}

// listBody 一份数组（同一栏里反复出现的那几块）：每项一块。
//   - 项是文本 ⇒ 一条要点；
//   - 项是扁平记录 ⇒ 小标题一行收它的短字段（公司 · 职位 · 年份这种），长字段各自成段；
//   - 项带嵌套 ⇒ 同上，只是嵌套部分再起一档小标题递归。
//   - 项本身是数组 ⇒ 摊成一条要点里连起来的几个值（不递归出第三层列表，Word 里读不出层级）。
func listBody(items []any, level int) string {
	var b strings.Builder
	for _, it := range items {
		switch t := normalizedValue(it).(type) {
		case string:
			if s := strings.TrimSpace(t); s != "" {
				b.WriteString("- " + s + "\n")
			}
		case map[string]any:
			b.WriteString(itemBlock(t, level))
		case []any:
			var parts []string
			for _, e := range t {
				if s, ok := normalizedValue(e).(string); ok && strings.TrimSpace(s) != "" {
					parts = append(parts, strings.TrimSpace(s))
				}
			}
			if len(parts) > 0 {
				b.WriteString("- " + strings.Join(parts, " · ") + "\n")
			}
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n\n"
}

// itemBlock 数组里的一项记录：短字段连成一行小标题，其余内容按形状摊在下面。
func itemBlock(m map[string]any, level int) string {
	var shorts []string
	var b strings.Builder
	for _, k := range sortedKeys(m) {
		v := normalizedValue(m[k])
		s, isText := v.(string)
		s = strings.TrimSpace(s)
		if isText && s == "" {
			continue
		}
		if isText && len([]rune(s)) <= itemHeadingRunes && !strings.Contains(s, "\n") {
			shorts = append(shorts, s)
			continue
		}
		if isText {
			b.WriteString(textBody(s))
			continue
		}
		if isEmptyValue(v) {
			continue
		}
		b.WriteString(sectionBody(v, level+1))
	}
	head := heading(level, joinLine(shorts))
	return head + strings.TrimRight(b.String(), "\n") + "\n\n"
}

// joinLine 一行小标题的文本：短字段以 ` · ` 相连（旧简历那一层的「公司 · 职位」就是这个形状）。
func joinLine(parts []string) string {
	var out []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, " · ")
}

// isEmptyValue 这一格里有没有内容（与 render 的 docHasContent 同一条判据：只认非空文本/非空容器）。
func isEmptyValue(v any) bool {
	switch t := normalizedValue(v).(type) {
	case string:
		return strings.TrimSpace(t) == ""
	case map[string]any:
		for _, c := range t {
			if !isEmptyValue(c) {
				return false
			}
		}
		return true
	case []any:
		for _, c := range t {
			if !isEmptyValue(c) {
				return false
			}
		}
		return true
	}
	return true
}

// ─────────────────────────────────────────────────────────── 拼串小件

// heading 一枚 Markdown 标题；文本为空时返回空串（标题不许是光秃秃的 ##），层级封顶见 maxHeadingLevel。
func heading(level int, text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if level > maxHeadingLevel {
		level = maxHeadingLevel
	}
	return strings.Repeat("#", level) + " " + text + "\n\n"
}

// bullets 若干行 → 项目符号列表（一行一条）。
func bullets(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("- " + l + "\n")
	}
	return b.String()
}

// splitLines 摊成若干非空行（数据里的多行文本按换行分隔，与 render 的容错折叠同源）。
func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// joinLines 若干片段用 sep 连成一段文本 + 一个空行（全空返回空串，栏目据此判「这一栏不写」）。
func joinLines(parts []string, sep string) string {
	var out []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, sep) + "\n\n"
}

// sortedKeys 键按字典序（输出次序定死，同输入必同字节）。
func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
