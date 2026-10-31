package web

// 前端死码围栏契约测试。
//
// 为什么需要：2026-09-21 那轮清理查出 style.css 里 125 个 class、三个 JS 里 20 个顶层声明
// 已经完全没有生产者（表现是「改了样式没反应」「面板永远无样式」，例如 .task-stats-panel
// 的后代规则因包装层 class 被删而整体失效）。这类漂移没有任何编译期信号，只会单调累积，
// 所以把判死口径固化成测试：允许名单默认为空，新增死码即红。
//
// 判死口径（与清理时用的审计脚本一致，宁可漏报也不误报）：
//  1. 语料 = 三个 JS + index.html + e2e/** + internal/web/*.go（后端拼 HTML 的兜底通道）
//     + 版式三族各自的 HTML 出口（见下面 layoutHTMLProducers 那一条）；
//  2. 注释不剥（字符串里的 class 是真调用点，宁可放过）；
//  3. 拼接家族豁免：源码里出现形如 'rf-b-' + x 的前缀时，rf-b-* 全族视为活；
//     Go 产出侧那一种 `class="ws-sh ws-sh-%s"`（Fprintf 把类型名拼进类名）同一条口径；
//  4. 映射表豁免：形如 `key: 'compress'` 的字面量值，其所有前缀族视为活。

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	reIdent    = regexp.MustCompile(`[$A-Za-z_][\w$-]*`)
	reCSSClass = regexp.MustCompile(`\.([A-Za-z_][\w-]*)`)
	reLit      = regexp.MustCompile("'([^'\n]{0,200})'|\"([^\"\n]{0,200})\"|`([^`\n]{0,200})`")
	reMapVal   = regexp.MustCompile(`:\s*'([A-Za-z][\w-]*)'`)
	reJSFunc   = regexp.MustCompile(`(?m)^  (?:async )?function ([A-Za-z_$][\w$]*)\s*\(`)
	reJSVar    = regexp.MustCompile(`(?m)^  (?:var|let|const) ([A-Za-z_$][\w$]*)\s*=`)
	reCSSBlock = regexp.MustCompile(`(?s)/\*.*?\*/`)
	// Go 那三族产出 HTML 的文件里，class 名可以由 Fprintf 的 %s 现拼（slideproc 的
	// `class="ws-sh ws-sh-%s"`，形状类型落进类名）。静态扫只会切出 "ws-sh-" 这一段，
	// 于是 CSS 里那条 .ws-sh-hole 规则会被判成没有生产者——与 JS 的 'rf-b-' + x 同一个形状，
	// 所以同一条豁免口径也要覆盖它。见下面 feTokens 里 reClsFmt 那一段。
	reClsFmt   = regexp.MustCompile(`class="([^"]*)%[a-z]`)
	reTagSpan  = regexp.MustCompile(`(?s)<[A-Za-z/][^>]*>`)
	reAttrName = regexp.MustCompile(`([A-Za-z][A-Za-z0-9-]*)\s*=\s*["']`)
)

// attrNameStarts 语料里所有「HTML 属性名」的起始偏移。
//
// 为什么要单独剔掉：分词器把 <input placeholder="…"> 里的 placeholder 也当成一个标识符，
// 于是 style.css 里那条早已没有 DOM 宿主的 .placeholder 规则一直被判成「有生产者」。
// 同理会漏的是任何与 HTML 属性同名的 class（title / name / value / type / hidden…）。
// 只认「在某个标签区间内、且紧跟 = 引号」的位置 —— class="placeholder" 这种**属性值**里的
// 类名仍是真生产者，因为值的起点不等于属性名起点。
func attrNameStarts(corpus string) map[int]bool {
	out := map[int]bool{}
	for _, tag := range reTagSpan.FindAllStringIndex(corpus, -1) {
		seg := corpus[tag[0]:tag[1]]
		for _, m := range reAttrName.FindAllStringSubmatchIndex(seg, -1) {
			// m[2]:m[3] 才是捕获组一（属性名本体）；m[1] 是整个匹配的结尾，会把下一个 token 的起点吃掉。
			out[tag[0]+m[2]] = true
		}
	}
	return out
}

// identPositions 每个标识符在语料里的全部命中区间（与 reIdent 同口径，避免另写 \b 造成判定分叉）。
func identPositions(corpus string) map[string][][2]int {
	out := map[string][][2]int{}
	for _, m := range reIdent.FindAllStringIndex(corpus, -1) {
		w := corpus[m[0]:m[1]]
		out[w] = append(out[w], [2]int{m[0], m[1]})
	}
	return out
}

// hasClassProducer c 是否至少有一处命中不是 HTML 属性名。
func hasClassProducer(c string, pos map[string][][2]int, attr map[int]bool) bool {
	for _, r := range pos[c] {
		if !attr[r[0]] {
			return true
		}
	}
	return false
}

// TestAttributeNameIsNotAClassProducer 阳性对照：属性名不算生产者，属性值/JS 字符串算。
// 这条不依赖 style.css 的现状，钉的是「那个分词洞真的堵上了」——只改判据不配反例，
// 下次谁把它改回去也不会有人知道。
func TestAttributeNameIsNotAClassProducer(t *testing.T) {
	cases := []struct {
		name   string
		corpus string
		want   bool
	}{
		{"属性名占位", `<input placeholder="说点什么">`, false},
		{"属性值里的同名 class", `<div class="placeholder"></div>`, true},
		{"JS 里写出同名 class", `el('span','placeholder')`, true},
		{"既有属性名也有真命中", "<input placeholder=\"x\">\n<div class=\"placeholder\"></div>", true},
		{"完全没有命中", `<div>hi</div>`, false},
	}
	for _, tc := range cases {
		if got := hasClassProducer("placeholder", identPositions(tc.corpus), attrNameStarts(tc.corpus)); got != tc.want {
			t.Errorf("%s：生产者判定 got=%v want=%v", tc.name, got, tc.want)
		}
	}
}

// TestFormatStringClassFamilyIsRecognised 阳性对照：Go 的 Fprintf 拼出来的 class 族算生产者，
// 而「整段类名都来自变量」那一种不算——它要是也放行，正向围栏就从此判不出死码。
// 钉的是 feTokens 里 reClsFmt 那一段的边界：只改判据不配反例，下次谁放宽或收紧都不会有人知道。
func TestFormatStringClassFamilyIsRecognised(t *testing.T) {
	cases := []struct {
		name   string
		corpus string
		class  string
		want   bool
	}{
		{"拼出来的族", `<div class="ws-sh ws-sh-%s">`, "ws-sh-hole", true},
		{"同族另一枚", `<div class="ws-sh ws-sh-%s">`, "ws-sh-table", true},
		{"基类自己不算族", `<div class="ws-sh ws-sh-%s">`, "ws-sh", false},
		{"整段来自变量不开族", `<div class="wp-hf %s">`, "wp-hf-header", false},
		{"没有拼接", `<div class="ws-sh">`, "ws-sh-hole", false},
	}
	for _, tc := range cases {
		_, frags := feTokens(tc.corpus)
		if got := dynFamily(tc.class, frags, map[string]bool{}); got != tc.want {
			t.Errorf("%s：%s 判定 got=%v want=%v（前缀族=%v）", tc.name, tc.class, got, tc.want, frags)
		}
	}
}

// feCorpus 读出判死语料：前端四件套 + e2e 全部脚本 + web 包 Go 源码。
func feCorpus(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, f := range []string{"app.js", "agentloop.js", "trace.js", "index.html"} {
		b.WriteString(readStatic(t, f))
		b.WriteByte('\n')
	}
	// e2e 递归：脚本会用 querySelector 点 UI，也算生产者
	if dir, err := filepath.Abs("../../../e2e"); err == nil && isDir(dir) {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(p, ".js") && !strings.HasSuffix(p, ".sh") {
				return nil
			}
			if s, e := os.ReadFile(p); e == nil {
				b.WriteString(lf(string(s)))
				b.WriteByte('\n')
			}
			return nil
		})
	}
	// 第三方 vendor 包：mermaid 这类库会往 DOM 里写自己的 class（nodeLabel / labelBkg …），
	// 我们只为深色预览给它们上样式。这些 class 的「生产者」就是 vendor 文件本身，
	// 所以正向围栏（CSS 类必须有生产者）要把 vendor 算进语料。
	// 注意：反向围栏（JS 写出的 class 必须有 CSS）**不**读 vendor —— 否则 mermaid 内部
	// 上千个类名会全部要求我们写规则，等于把这条测试作废。
	if dir, err := filepath.Abs("static/vendor"); err == nil && isDir(dir) {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(p, ".js") {
				return nil
			}
			if s, e := os.ReadFile(p); e == nil {
				b.WriteString(lf(string(s)))
				b.WriteByte('\n')
			}
			return nil
		})
	}
	// 后端偶尔直接拼 HTML 片段
	if ents, err := os.ReadDir("."); err == nil {
		for _, e := range ents {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			if s, er := os.ReadFile(filepath.Join(".", e.Name())); er == nil {
				b.WriteString(lf(string(s)))
				b.WriteByte('\n')
			}
		}
	}
	// 版式 HTML 的产出侧：三个读者各直接发一棵 DOM 给版式那一格（docx 的 .wp-doc、
	// xlsx 的 .ws-doc、pptx 的 .ws-deck）。与 vendor 同一类情形——这些 class 的生产者就是产出它们的
	// Go 文件本身，它不在上面那几个语料里。
	// 只读这三枚画 HTML 的文件：它们是版式 DOM 的唯一出处，读整个包等于把无关的 Go 标识符
	// 全放进语料，那会让「class 没有生产者」从此判不出来。
	// 新增读者就往下加一条；加错一枚（比如把 reader 的入口文件放进来）会把整族的判据放宽，
	// 所以下面那条测试盯着枚数与文件名。
	for _, f := range layoutHTMLProducers {
		if s, er := os.ReadFile(filepath.Join("..", f)); er == nil {
			b.WriteString(lf(string(s)))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// layoutHTMLProducers 版式 DOM 的产出文件（相对 internal/web 的路径），语料只读这几枚。
var layoutHTMLProducers = []string{
	"wordproc/impl/docx_html.go",
	"sheetproc/html.go",
	"slideproc/html.go",
}

// TestLayoutHTMLProducerCorpusIsTheThreeReaders 语料里那三枚产出侧必须正好是三个读者的 HTML 出口。
// 这条钉的是判据本身：漏一枚，那一族 CSS 全被判死；多一枚（比如把读侧模型文件算进来），
// 「class 没有生产者」就再也判不出来——两种偏法都不会让别的测试响。
func TestLayoutHTMLProducerCorpusIsTheThreeReaders(t *testing.T) {
	if len(layoutHTMLProducers) != 3 {
		t.Fatalf("版式 HTML 产出侧语料有 %d 枚，期望 3 枚（docx/xlsx/pptx 各一）：%v",
			len(layoutHTMLProducers), layoutHTMLProducers)
	}
	pkgs := map[string]bool{}
	for _, f := range layoutHTMLProducers {
		if !strings.HasSuffix(f, ".go") {
			t.Errorf("产出侧语料 %s 不是 Go 文件：class 的生产者只能来自拼 HTML 的那一侧", f)
		}
		pkgs[strings.Split(f, "/")[0]] = true
	}
	for _, p := range []string{"wordproc", "sheetproc", "slideproc"} {
		if !pkgs[p] {
			t.Errorf("产出侧语料缺 %s 那一族——它的 CSS 分片会被判成死码：%v", p, layoutHTMLProducers)
		}
	}
	if len(pkgs) != 3 {
		t.Errorf("产出侧语料覆盖 %d 个包，期望 3 个（每族一枚，多一族就放宽判据）：%v", len(pkgs), layoutHTMLProducers)
	}
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// feTokens 语料里出现过的所有标识符/类名片段及其出现次数。
func feTokens(corpus string) (map[string]int, map[string]bool) {
	count := map[string]int{}
	for _, m := range reIdent.FindAllString(corpus, -1) {
		count[m]++
	}
	frags := map[string]bool{}
	for _, m := range reLit.FindAllStringSubmatchIndex(corpus, -1) {
		// 只关心「字面量后面紧跟 +」的拼接前缀
		end := m[1]
		i := end
		for i < len(corpus) && (corpus[i] == ' ' || corpus[i] == '\t') {
			i++
		}
		if i >= len(corpus) || corpus[i] != '+' {
			continue
		}
		var body string
		for _, g := range []int{2, 4, 6} {
			if m[g] >= 0 {
				body = corpus[m[g]:m[g+1]]
			}
		}
		addFamilyTail(frags, body)
	}
	// Go 那一侧的产出把类型名拼进 class（slideproc 的 `class="ws-sh ws-sh-%s"`）：
	// 静态扫只能切出 "ws-sh-" 这一段，于是 CSS 里那条 .ws-sh-hole 会被判成没有生产者。
	// 与上面 'rf-b-' + x 是同一种形状，所以同一条豁免口径也要盖住它。
	// 口径仍是「只认最后一个以 - 结尾的段」，所以 `class="wp-hf %s"`（整段类名都来自变量）
	// 不会误开一族——那一种要是也算活，正向围栏就废了。
	for _, m := range reClsFmt.FindAllStringSubmatch(corpus, -1) {
		addFamilyTail(frags, m[1])
	}
	return count, frags
}

// addFamilyTail 把 body 里最后一个以 - 结尾的段登记成拼接前缀族。
func addFamilyTail(frags map[string]bool, body string) {
	tail := strings.Fields(strings.TrimRight(body, " "))
	if len(tail) == 0 {
		return
	}
	if last := tail[len(tail)-1]; strings.HasSuffix(last, "-") {
		frags[last] = true
	}
}

// dynFamily 判定 class 是否属于某个拼接/映射表家族（前缀逐段比对：foo-bar-baz 试 foo- / foo-bar-）。
func dynFamily(class string, frags, mapVals map[string]bool) bool {
	for i := 0; i < len(class); i++ {
		if class[i] != '-' {
			continue
		}
		if head := class[:i+1]; frags[head] || mapVals[head] {
			return true
		}
	}
	return false
}

func mapValsOf(corpus string) map[string]bool {
	out := map[string]bool{}
	for _, m := range reMapVal.FindAllStringSubmatch(corpus, -1) {
		out[m[1]] = true
	}
	return out
}

// deadCSSClasses 返回 style.css 里没有任何生产者的 class（注释内提及不算生产者，因为注释不参与匹配）。
func deadCSSClasses(t *testing.T) []string {
	t.Helper()
	css := reCSSBlock.ReplaceAllString(readStatic(t, "style.css"), " ")
	corpus := feCorpus(t)
	_, frags := feTokens(corpus)
	mapVals := mapValsOf(corpus)
	pos := identPositions(corpus)
	attr := attrNameStarts(corpus)
	seen := map[string]bool{}
	var dead []string
	for _, m := range reCSSClass.FindAllStringSubmatch(css, -1) {
		c := m[1]
		if seen[c] {
			continue
		}
		seen[c] = true
		if hasClassProducer(c, pos, attr) || dynFamily(c, frags, mapVals) {
			continue
		}
		dead = append(dead, c)
	}
	sort.Strings(dead)
	return dead
}

// TestNoDeadCSSClasses 死 CSS 不得复活：样式表里每个 class 选择器都必须能在前端语料里找到生产者。
// 命中即说明要么该规则的 DOM 已不存在（删规则），要么新代码用了动态拼接前缀（把前缀补进语料可识别的写法）。
func TestNoDeadCSSClasses(t *testing.T) {
	dead := deadCSSClasses(t)
	if len(dead) > 0 {
		t.Fatalf("style.css 存在 %d 个无生产者的 class：%s", len(dead), strings.Join(dead, ", "))
	}
}

// deadJSDecls 返回三个 JS 里除自身声明外零引用的顶层函数/变量。
func deadJSDecls(t *testing.T) []string {
	t.Helper()
	corpus := feCorpus(t)
	tokens, _ := feTokens(corpus)
	var dead []string
	for _, f := range []string{"app.js", "agentloop.js", "trace.js"} {
		src := readStatic(t, f)
		own := map[string]int{}
		for _, re := range []*regexp.Regexp{reJSFunc, reJSVar} {
			for _, m := range re.FindAllStringSubmatch(src, -1) {
				own[m[1]]++
			}
		}
		for name, n := range own {
			// 出现次数 == 本文件里的声明次数 → 没有任何调用点/引用
			if tokens[name] <= n {
				dead = append(dead, f+":"+name)
			}
		}
	}
	sort.Strings(dead)
	return dead
}

// TestNoDeadJSDeclarations 死 JS 不得复活：IIFE 顶层的函数与变量声明必须至少被引用一次。
// 表现是「删了 UI 入口但渲染函数还挂在文件里」，只增不减地腐化。
func TestNoDeadJSDeclarations(t *testing.T) {
	dead := deadJSDecls(t)
	if len(dead) > 0 {
		t.Fatalf("前端存在 %d 个零引用的顶层声明：%s", len(dead), strings.Join(dead, ", "))
	}
}

// ----------------------------------------------------------------------------------
// 反向围栏：JS/HTML 写出的 class 必须在 style.css 里有规则。
//
// 上面的 TestNoDeadCSSClasses 管「有规则没生产者」，这一条管相反方向「有生产者没规则」，
// 即「样式类名写错/改名后漏改」。实测案例：app.js 的节点配置节用 el('div','rt-cfg-row')
// 而 CSS 里只有 .rt-cfg-kv/.rt-cfg-k/.rt-cfg-v —— 同一段 UI 在外层 flex 容器里退化成裸文本，
// 与其余 11 处的琥珀 chip 外观不一致，且没有任何信号。
//
// 只扫四种「确实是 class 赋值」的写法，避免把普通字符串当类名：
// el(tag, 'cls') 的第二参、class="…"、className = '…'、classList.add/remove/toggle('…')。
// 含 `+` 拼接的（'rf-b-' + type）整体跳过，与前缀族豁免口径一致。
// ----------------------------------------------------------------------------------

var (
	reElCls = regexp.MustCompile(`(?s)\bel\(\s*['"][A-Za-z][\w-]*['"]\s*,\s*'([^'\n]*)'`)
	// reElClsFull 吃 el() 第二参**整段**表达式（停在第一个右括号前）。
	// reElCls 只截到加号前的那一段，所以条件拼接（三元里那枚 `' file-parent'`）的第二段落在它外面；
	// 它只给下面 claimedClassTokens 用（反向判据），不进正向的 usedClassTokens。
	reElClsFull = regexp.MustCompile(`(?s)\bel\(\s*['"][A-Za-z][\w-]*['"]\s*,\s*([^)\n]*)`)
	reAttrCls   = regexp.MustCompile(`class="([^"\n]*)"`)
	reNameCls   = regexp.MustCompile(`className\s*=\s*'([^'\n]*)'`)
	reListCls   = regexp.MustCompile(`classList\.(?:add|remove|toggle)\(([^)\n]*)\)`)
)

// styleClsSet style.css 里定义过的 class 全集（含注释里的 —— 宁松不紧）。
func styleClsSet(css string) map[string]bool {
	out := map[string]bool{}
	for _, m := range reCSSClass.FindAllStringSubmatch(css, -1) {
		out[m[1]] = true
	}
	return out
}

// usedClassTokens 前端三件套 + index.html 写出的 class token（去重）。
func usedClassTokens(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	add := func(s string) {
		if strings.ContainsAny(s, "'\"`+${}") || strings.Contains(s, " + ") {
			return // 动态拼接 / 模板插值，交给前缀族豁免口径
		}
		for _, tk := range strings.Fields(s) {
			// 以 - 结尾的是拼接前缀字面量（'rt-src-' + k），同前缀族口径整体放过
			if tk != "" && !strings.HasSuffix(tk, "-") {
				out[tk] = true
			}
		}
	}
	for _, f := range []string{"app.js", "agentloop.js", "trace.js", "index.html"} {
		src := readStatic(t, f)
		for _, re := range []*regexp.Regexp{reElCls, reAttrCls, reNameCls} {
			for _, m := range re.FindAllStringSubmatch(src, -1) {
				add(m[1])
			}
		}
		for _, m := range reListCls.FindAllStringSubmatch(src, -1) {
			// 只取第一个实参：后面的 getAttribute('data-x') 之类是属性名不是 class
			lit := regexp.MustCompile(`'([^'\n]*)'`).FindStringSubmatch(m[1])
			if lit != nil {
				add(lit[1])
			}
		}
	}
	return out
}

// reAnyQuote 吃一段文本里所有单引号字面量（el 第二参被拆开用它）。
var reAnyQuote = regexp.MustCompile(`'([^'\n]*)'`)

// claimedClassTokens 豁免表**反向**判据的认领面：class 位置写出的 token，
// 再加上 el() 第二参里被条件拼接出去的那几段。
//
// 为什么不能直接复用 usedClassTokens：碰到 `+` 就整段放过，是正向判据要的精确
// （大半的 class 是拼出来的，逐段收进来会把正常代码全判成「缺样式」）。
// 但反向判据问的是另一件事——「这张表里还有没有人认领的条目」。
// dock 文件行那枚条件拼接（三元里那一段 `' file-parent'`）写的就是 class，
// 那是认领，没道理因为中间那个加号而被读成死条目
// （2026-10-24 实测：dock 文件行把 parent 那一段改成条件拼接之后，file-parent 就这么红了）。
// ⚠ 那一行（`..` 返回上级）已于 2026-10-25 随「改成图三那种树」整条撤掉，条目也跟着删了——
//    留着它，这张表就又多一枚「没人认领、却说不出口」的死条目（reElClsFull 那条注释里的实测案例
//    换成了别的拼接，这一条理由因此只作史记，不再有对应代码）。
// 只补 el() 第二参这一处，不放宽到「任意字符串」：反向判据从此判的是「还没人写在 class 位置上」，
// 而不是「前端源码里还剩没剩这串字」——后者会让 querySelector 里的钩子名替一张死表续命。
func claimedClassTokens(t *testing.T) map[string]bool {
	t.Helper()
	out := usedClassTokens(t)
	for _, f := range []string{"app.js", "agentloop.js", "trace.js", "index.html"} {
		for _, m := range reElClsFull.FindAllStringSubmatch(readStatic(t, f), -1) {
			for _, lit := range reAnyQuote.FindAllStringSubmatch(m[1], -1) {
				for _, tk := range strings.Fields(lit[1]) {
					if tk != "" && !strings.HasSuffix(tk, "-") {
						out[tk] = true
					}
				}
			}
		}
	}
	return out
}

// clsNoStyleExempt 刻意/已知无 CSS 规则的类名 → 理由。
//
// 三类理由，新增必须落进其一并在末尾标 site：
//
//	① 基类承担样式：class 属性里同时写了有规则的基类，这个 token 只是语义修饰；
//	② 纯行为钩子：JS 用它做点击代理/状态查询，从来不上样式；
//	③ 登记欠账：确实无样式、有排版影响，本轮不改，但必须可见（不许默默新增）。
var clsNoStyleExempt = map[string]string{
	// ① 基类承担样式
	"al-number-up":           "① 同元素有 .al-number-btn",
	"al-number-down":         "① 同元素有 .al-number-btn",
	"al-rule-type":           "① 同元素有 .input",
	"al-rule-to":             "① 同元素有 .input",
	"al-rule-count-verdict":  "① 同元素有 .input",
	"al-rule-del":            "① 同元素有 .btn.danger.tiny",
	"al-rule-extra-k":        "① 父元素 .al-rule-extra 上色",
	"al-test-result":         "① 容器，内容由 .al-test-path 等着色",
	"al-tool-checkbox-input": "① 父 .al-tool-items 内 input[type=checkbox] 命中",
	"al-tool-group-toggle":   "① 同元素有 .al-tool-group-title",
	"ctx-popup-close":        "① 同元素有 .x",
	"modal-btn-ghost":        "① 同元素有 .modal-btn（ghost = 默认外观）",
	"ctx-menu":               "① 同元素有 .tool-menu-popup",
	"cap-tooltest-row":       "① 同元素有 .form-group",
	"md-pre":                 "① 排版由 .md-preview 容器 + UA 默认 pre 承担",
	// ② 纯行为钩子
	"bgt-kill":            "② app.js 点击代理 classList.contains",
	"bgt-output":          "② app.js 点击代理 classList.contains",
	"tdel-btn":            "② app.js 删除按钮点击代理",
	"ct-btn-text":         "② querySelector 锚点（按钮文案切换）",
	"jv-open":             "② JSON 树展开态，由内联 display 控制",
	"n8n-debug-sec-child": "② 嵌套层级标记",
	"has":                 "② 徽章计数态标记",
	"worker-only-head":    "② 员工视图头部标记（样式走 .wx-avatar 基类）",
	// 卡片那一行配置读数的类型标记：同元素必带 .rf-cbranch/.rf-cjudge（配色与排版都由它承担），
	// 六分类配色只有一条出处（.rf-cnode 上的 --nc → 名字行），不再按类型各刷一遍色。
	"rf-cintent":    "① 同元素有 .rf-cbranch",
	"rf-cplan":      "① 同元素有 .rf-cbranch",
	"rf-csummarize": "① 同元素有 .rf-cbranch",
	"rf-ccompress":  "① 同元素有 .rf-cbranch",
	"rf-cknowledge": "① 同元素有 .rf-cbranch",
	"rf-crepl":      "① 同元素有 .rf-cbranch",
	// 简历成稿那两枚卡片的同一形状：只多一个类型标记，配色与排版仍由 .rf-cbranch 承担。
	"rf-cmconstraint": "① 同元素有 .rf-cbranch",
	"rf-ctrender":     "① 同元素有 .rf-cbranch",
	// ③ 登记欠账（有排版影响，本轮未改）
	"rt-error-box":   "③ 报错文本框无红底/红字，与 .rt-diff 不一致",
	"rt-error-group": "③ 包裹层，子元素 .rt-empty/.rt-err 各自成块",
	"rt-err":         "③ 空转警告无颜色（同文案在别处用 .rt-chip.loop 有配色）",
	"rt-tool-files":  "③ 包裹层，子元素 .rt-sub/.rt-file-link 已上色",
	"tl-round-body":  "③ 轨迹主体包裹层，靠子分组 .rt-tree-group 排版",
	"rf-warn":        "③ 画布空转警告条无配色",
	// st 窗壳标记：与 .modal-box 同元素，仅作定时任务窗体作用域钩子，无独有样式（无 JS 引用）。
	"st-box": "① 同元素有 .modal-box（st 窗壳标记，无独有样式）",
}

// TestNoUnstyledClassTokens 生产者写出的 class 必须在样式表里有规则（或登记豁免）。
// 同时反向检查豁免表：表里的类必须仍在被写出，避免留下无人认领的旧条目。
// 两面的「写出」不是同一把尺子，见上面 claimedClassTokens 那段。
func TestNoUnstyledClassTokens(t *testing.T) {
	defined := styleClsSet(readStatic(t, "style.css"))
	used := usedClassTokens(t)
	var miss []string
	for c := range used {
		if defined[c] || clsNoStyleExempt[c] != "" {
			continue
		}
		miss = append(miss, c)
	}
	sort.Strings(miss)
	if len(miss) > 0 {
		t.Fatalf("前端写出 %d 个 style.css 里没有规则的 class：%s", len(miss), strings.Join(miss, ", "))
	}
	var stale []string
	claimed := claimedClassTokens(t)
	for c := range clsNoStyleExempt {
		if !claimed[c] {
			stale = append(stale, c)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Fatalf("豁免表存在 %d 个已不再使用的条目（删掉）：%s", len(stale), strings.Join(stale, ", "))
	}
}
