package nodes

// 「Word 样式加载」节点的夹具与用例。
//
// 模板的样式表是**测试自己装配的真 .docx**（zip + 三份 OOXML part），不是替身：本节点唯一的产出就是
// 「那份文件里到底写了什么」，替身只能证「函数被叫过」，证不了注入块里有没有 16pt。
// 样式表的内容取自 impl 那套夹具的同一族形状（docDefaults + 段落/字符/表样式各若干），
// 但断言只看本节点该负责的事：注没注入、报死有没有三处留因、白名单与上限有没有真生效。
//
// 2026-10-20 用户裁定：取数只有一条路——节点内嵌的样式快照（workConfig.templateStyles）。
// 原先「快照没有就扫工作目录、留空还自动发现」那条老路连同 wtWorkDir / wtLocate / 自动发现
// 一整套一并撤掉，所以本文件里的用例全部走「先装配一份快照、再执行」，不再造工作目录里的文件；
// 「没有快照」那一条分支（跳过或报死）单独有自己的用例。

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

const (
	wtXMLHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	wtNS      = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
)

// wtStylesXML 一份模板的样式表：文档默认 Arial/宋体/10.5pt，四条段/字符族样式，一条表样式（不参与搬运）。
//
// 刻意把「标题 2」基于「标题 1」、而「标题 1」基于 Normal，是为了让白名单那几条用例有东西可断：
// 只收「标题 2」时父不在同一批里，引用必须被清掉并点名——不清的话写侧会整条跳过它，而跳过只在回执里。
const wtStylesXML = `<w:docDefaults><w:rPrDefault><w:rPr>` +
	`<w:rFonts w:ascii="Arial" w:eastAsia="宋体"/><w:sz w:val="21"/>` +
	`</w:rPr></w:rPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:styleId="a" w:default="1"><w:name w:val="Normal"/>` +
	`<w:pPr><w:spacing w:after="120" w:line="360" w:lineRule="auto"/></w:pPr>` +
	`<w:rPr><w:sz w:val="21"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="1"><w:name w:val="标题 1"/><w:basedOn w:val="a"/><w:next w:val="a"/>` +
	`<w:pPr><w:keepNext/><w:spacing w:before="240" w:line="300" w:lineRule="auto"/><w:outlineLvl w:val="0"/>` +
	`<w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="auto"/></w:pBdr></w:pPr>` +
	`<w:rPr><w:b/><w:sz w:val="32"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="2"><w:name w:val="标题 2"/><w:basedOn w:val="1"/>` +
	`<w:pPr><w:spacing w:before="120"/></w:pPr><w:rPr><w:sz w:val="28"/></w:rPr></w:style>` +
	`<w:style w:type="character" w:styleId="a6"><w:name w:val="Hyperlink"/>` +
	`<w:rPr><w:color w:val="0563C1"/><w:u w:val="single"/></w:rPr></w:style>` +
	`<w:style w:type="table" w:styleId="a1"><w:name w:val="Table Grid"/>` +
	`<w:tblPr><w:tblBorders><w:top w:val="single" w:sz="4"/></w:tblBorders></w:tblPr></w:style>`

// wtBodyXML 正文：一段套「标题 1」、一段正文。样式表读数不看正文，这里只求文档打得开。
const wtBodyXML = `<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:t>第一章</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t>正文一</w:t></w:r></w:p>`

// wtWriteDocx 往 dir 里装配一份名为 name 的 .docx（含或不含 styles.xml）。
func wtWriteDocx(t *testing.T, dir, name string, withStyles bool) string {
	t.Helper()
	if !withStyles {
		return wtWriteDocxRaw(t, dir, name, "")
	}
	return wtWriteDocxRaw(t, dir, name, wtStylesXML)
}

// wtWriteDocxRaw 装配一份「样式表内容现给」的 .docx：stylesXML 为空＝这份文档压根不带 styles.xml。
//
// 两种形状各有用例：带样式表（主链）、不带 styles.xml（「模板存在但没定义命名样式」与
// 「没找到模板」是两件事，必须各判各的）。
func wtWriteDocxRaw(t *testing.T, dir, name, stylesXML string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(wtXMLHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/></Types>`),
		"_rels/.rels": []byte(wtXMLHead +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" ` +
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" ` +
			`Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(wtXMLHead + "<w:document " + wtNS + "><w:body>" + wtBodyXML +
			"</w:body></w:document>"),
	}
	if stylesXML != "" {
		parts["word/styles.xml"] = []byte(wtXMLHead + "<w:styles " + wtNS + ">" + stylesXML + "</w:styles>")
		order = append(order, "word/styles.xml")
	}
	if err := ooxml.Build(path, order, parts); err != nil {
		t.Fatalf("装配模板夹具失败：%v", err)
	}
	return path
}

// wtCtx 构造模板节点的执行上下文。
//
// 没有 workDir 参数不是省事：老路撤掉之后本节点执行时一个文件都不碰，
// 夹具里再摆一份工作目录就会暗示「那儿有东西可找」——留着它，将来有人把扫盘加回来时
// 这些用例还能照样绿，那正是这条裁定要消灭的假通过。
func wtCtx(cfgJSON string) *NodeContext {
	lastOut := ""
	var lastJudge *Judgment
	lastTC := []model.ToolCall{}
	inject := ""
	calls := 0
	return &NodeContext{
		Node: &loopdao.LoopNode{
			ID: "n_wt", Type: loopdao.LoopNodeWordTemplate, TaskDesc: "Word 样式加载",
			WorkConfigJSON: cfgJSON,
		},
		NodeRun:       &loopdao.LoopNodeRun{RunID: "run", NodeID: "n_wt"},
		Run:           &loopdao.LoopRun{ID: "run"},
		Host:          &daosvc.Worker{ID: "w1", Name: "worker-w1", WorkingDir: "/nowhere/w1"},
		Req:           &agentsvc.AgentRequest{},
		Task:          "按模板排一版",
		LastOutput:    &lastOut,
		LastJudge:     &lastJudge,
		LastToolCalls: &lastTC,
		PendingInject: &inject,
		Calls:         &calls,
	}
}

// wtExec 跑一次节点，返回 (输出, finish)。错误一律走 finish="error"，执行器不该往外抛。
func wtExec(t *testing.T, ctx *NodeContext) (string, string) {
	t.Helper()
	out, finish, err := (&WordTemplateExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("Execute 返回了 error（期望走 finish=error 而不是抛错）: %v", err)
	}
	return out, finish
}

// wtTrace 读三处留因里的第二处：response_json.wordTemplate 那一格（节点执行明细读它）。
func wtTrace(t *testing.T, ctx *NodeContext) jsonx.Object {
	t.Helper()
	resp := jsonx.ParseObject(ctx.NodeRun.ResponseJSON)
	if resp == nil {
		t.Fatalf("node_run.response_json 不是对象：%q", ctx.NodeRun.ResponseJSON)
	}
	cell := resp.Obj("wordTemplate")
	if cell == nil {
		t.Fatalf("节点执行明细里没有 wordTemplate 那一格：%s", resp.JSON())
	}
	return cell
}

// wtFatal 报死原因必须落在 response_json 里（另两处是 error_msg 与返回的 finish）。
func wtFatal(t *testing.T, ctx *NodeContext) string {
	t.Helper()
	f := strings.TrimSpace(wtTrace(t, ctx).Str("fatal"))
	if f == "" {
		t.Fatalf("wordTemplate.fatal 是空的（报死了却没留下原因）：%s", wtTrace(t, ctx).JSON())
	}
	return f
}

// wtStylesNameless 一份「有一条样式没写 w:name」的样式表，喂白名单那条用例。
const wtStylesNameless = `<w:docDefaults><w:rPrDefault><w:rPr>` +
	`<w:rFonts w:ascii="Times New Roman" w:eastAsia="黑体"/><w:sz w:val="24"/></w:rPr></w:rPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:styleId="a"><w:name w:val="Normal"/>` +
	`<w:pPr><w:jc w:val="center"/></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="z9"><w:pPr><w:spacing w:before="60"/></w:pPr></w:style>`

// wtInject 读注入格。本节点唯一的对外产出就在这里：只写 LastOutput 而没 Inject 的话，
// 下游模型一像素都收不到，而画布上每一步看起来都正常（承重口径 1）。
func wtInject(t *testing.T, ctx *NodeContext) string {
	t.Helper()
	if ctx.PendingInject == nil {
		t.Fatal("夹具没接 PendingInject")
	}
	return *ctx.PendingInject
}

// wtNeedle 断言这一句逐字出现（needle 全部取自探针跑出的真产出，不是我复述的规范）。
func wtNeedle(t *testing.T, label, hay, needle string) {
	t.Helper()
	if !strings.Contains(hay, needle) {
		t.Fatalf("%s 少了这一句：%q\n全文：\n%s", label, needle, hay)
	}
}

// wtAbsent 断言这一句没出现：这一族的「静默少搬」与「搬了不该搬的」同样要判死。
func wtAbsent(t *testing.T, label, hay, needle string) {
	t.Helper()
	if strings.Contains(hay, needle) {
		t.Fatalf("%s 不该出现这一句：%q\n全文：\n%s", label, needle, hay)
	}
}

// wtJSONAfter 取 hay 里 marker 之后第一份完整 JSON 文本（数组或对象都认）。
//
// 不按「切到结尾」取：注入块在 JSON 之后还有「搬不走的属性」那一段，整段取会把那段带进解析。
// 这里按括号配平找闭括号，字符串内的括号与转义都算过，因此不依赖 JSON 后面的内容。
func wtJSONAfter(t *testing.T, hay, marker string) string {
	t.Helper()
	i := strings.Index(hay, marker)
	if i < 0 {
		t.Fatalf("注入块里没有这段标记：%q\n全文：\n%s", marker, hay)
	}
	from := i + strings.IndexAny(hay[i:], "[{")
	depth, inStr, esc := 0, false, false
	for k := from; k < len(hay); k++ {
		c := hay[k]
		switch {
		case esc:
			esc = false
		case c == '\\':
			esc = inStr
		case c == '"':
			inStr = !inStr
		case inStr:
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
			if depth == 0 {
				return hay[from : k+1]
			}
		}
	}
	t.Fatalf("marker %q 之后的 JSON 括号没配平：%s", marker, hay[from:min(len(hay), from+200)])
	return ""
}

// wtStylesOf 取注入块里那份「可直接发给 word_typeset」的 styles 数组（保持原顺序）。
func wtStylesOf(t *testing.T, inject string) []jsonx.Object {
	t.Helper()
	mark := "styles 数组（"
	js := wtJSONAfter(t, inject, mark)
	arr := jsonx.ParseArray(js)
	if arr == nil {
		t.Fatalf("%s 那一份不是 JSON 数组：%s", mark, js)
	}
	out := make([]jsonx.Object, 0, len(arr))
	for _, v := range arr {
		o := jsonx.ToObject(v)
		if o == nil {
			t.Fatalf("styles 数组里有一项不是对象：%v", v)
		}
		out = append(out, o)
	}
	return out
}

// wtEmbeddedCfgOf 用真 .docx 读出一份快照（与上传路由同一条链：ReadStyles → json.Marshal），
// 装成带 templateStyles 的 workConfig JSON。extra 用来叠其余旋钮（如 maxStyles）。
func wtEmbeddedCfgOf(t *testing.T, stylesXML, extra string) string {
	t.Helper()
	path := wtWriteDocxRaw(t, t.TempDir(), "模板甲.docx", stylesXML)
	tpl, err := wordproc.Default().ReadStyles(path)
	if err != nil {
		t.Fatalf("读快照夹具失败：%v", err)
	}
	snap, err := json.Marshal(tpl)
	if err != nil {
		t.Fatalf("快照序列化失败：%v", err)
	}
	obj := map[string]any{"templateStyles": string(snap)}
	if extra != "" {
		var m map[string]any
		if err := json.Unmarshal([]byte(extra), &m); err != nil {
			t.Fatalf("extra 不是 JSON：%v", err)
		}
		for k, v := range m {
			obj[k] = v
		}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// wtEmbeddedCfg 主链那份快照（四条段/字符族样式 + 一条表样式）。
func wtEmbeddedCfg(t *testing.T, extra string) string {
	t.Helper()
	return wtEmbeddedCfgOf(t, wtStylesXML, extra)
}

// TestWordTemplateEmbeddedSnapshotInjectsAccount 主链：解内嵌快照 → 账面进 response_json、
// 抬头给人看、样式表投给下一次模型生成，三处必须同时成立。
func TestWordTemplateEmbeddedSnapshotInjectsAccount(t *testing.T) {
	ctx := wtCtx(wtEmbeddedCfg(t, ""))
	out, finish := wtExec(t, ctx)
	if finish != "passed" {
		t.Fatalf("finish=%s（期望 passed），原因：%s", finish, ctx.NodeRun.ErrorMsg)
	}
	if ctx.NodeRun.Status != loopdao.LoopStatusDone {
		t.Fatalf("node_run.status=%v，跑通必须是 done", ctx.NodeRun.Status)
	}

	tr := wtTrace(t, ctx)
	if got := tr.Str("engine"); got != "wordproc-native-docx" {
		t.Fatalf("engine=%q", got)
	}
	if got := tr.Str("template"); got != "模板甲.docx" {
		t.Fatalf("template=%q（应取快照里的 Source，即上传那一刻那份的展示名）", got)
	}
	if got := tr.Str("pickedBy"); got != "节点内嵌模板（上传时已读取，原文档不保留）" {
		t.Fatalf("pickedBy=%q", got)
	}
	if !tr.Bool("embedded") {
		t.Fatalf("账面缺 embedded=true：%s", tr.JSON())
	}
	if tr.Int("templateStyles") != 4 || tr.Int("injected") != 4 {
		t.Fatalf("templateStyles=%d injected=%d，快照里 4 条段/字符族，白名单留空应全收",
			tr.Int("templateStyles"), tr.Int("injected"))
	}
	if tr.Int("dropped") != 1 || tr.Int("warnings") != 1 {
		t.Fatalf("dropped=%d warnings=%d（表样式不参与搬运 + 那条提示都必须记账）",
			tr.Int("dropped"), tr.Int("warnings"))
	}
	if tr.Int("capped") != 0 || tr.Int("notes") != 0 {
		t.Fatalf("capped=%d notes=%d，这一轮上限留空、也没有旧白名单，账面必须全是 0",
			tr.Int("capped"), tr.Int("notes"))
	}
	if tr.Int("maxStyles") != wtDefaultMaxStyles {
		t.Fatalf("maxStyles=%d，留空必须回显缺省 %d（「留空」与「恰好填了缺省值」要让看的人分得清）",
			tr.Int("maxStyles"), wtDefaultMaxStyles)
	}

	for _, needle := range []string{
		"Word 样式加载\n",
		"样式：模板自己定义的段落/字符族 4 条，本轮交回 4 条",
		"- Normal（段落族，id=a，字号 10.5pt，行距 1.5（auto），段后 6pt）",
		"- 标题 1（段落族，id=1，基于 id=a，回车落到 id=a，字号 16pt，加粗，行距 1.25（auto），段前 12pt，与下段同页，大纲级别 0）",
		"- 标题 2（段落族，id=2，基于 id=1，字号 14pt，段前 6pt）",
		"- Hyperlink（字符族，id=a6，下划线 single，颜色 0563C1）",
	} {
		wtNeedle(t, "节点输出抬头", out, needle)
	}
	// 只有一条取数路之后，抬头里不该再出现任何「找文件」的说法：
	// 那些半句（自动发现 / 候选 .docx / 工作目录）会让人以为本轮扫了盘，而这一族扫盘已经退场。
	for _, dead := range []string{"自动发现", "候选 .docx", "工作目录", "还没有内嵌模板样式"} {
		wtAbsent(t, "节点输出抬头", out, dead)
	}
	// 抬头只报样式内容（2026-10-20 裁定）：模板名与「哪来的」那一串（内嵌模板 / 快照出处 / 引擎）
	// 一律不进这一屏——它们在节点配置格与明细那一屏（trace）里都有，铺在这里只会把样式清单挤下去。
	// 反面钉着这条:想再加回来会红，那说明有人又开始往人看的这一屏写出处了。
	for _, dead := range []string{"模板甲.docx", "节点内嵌模板", "原文档不保留", "wordproc-native-docx"} {
		wtAbsent(t, "节点输出抬头", out, dead)
	}

	inj := wtInject(t, ctx)
	if inj == "" {
		t.Fatal("注入格是空的：样式表只落 LastOutput 的话下游模型一个字都收不到")
	}
	// 样式的结构性说明（不参与搬运的族）只进投给模型的注入块，不进人看的那份输出。
	wtNeedle(t, "注入块", inj, "提示：该文档还有 1 条样式不参与搬运（族不是段落/字符）：Table Grid（table）。")
	for _, needle := range []string{
		"- Normal（段落族，id=a，字号 10.5pt，行距 1.5（auto），段后 6pt）",
		"- 标题 1（段落族，id=1，基于 id=a，回车落到 id=a，字号 16pt，加粗，行距 1.25（auto），段前 12pt，与下段同页，大纲级别 0）",
		"- 标题 2（段落族，id=2，基于 id=1，字号 14pt，段前 6pt）",
		"- Hyperlink（字符族，id=a6，下划线 single，颜色 0563C1）",
		"搬不走的属性（1 处）：",
		"- 标题 1：段落边框 1 条（这一层的写侧没有对应旋钮）",
		`"font_east_asia": "宋体"`,
	} {
		wtNeedle(t, "注入块", inj, needle)
	}
	// 属性级复刻的底线：清单里必须按属性点名，而不是只报「有这么几条样式」。
	wtNeedle(t, "注入块", inj, "字号 16pt")
	wtNeedle(t, "注入块", inj, "大纲级别 0")
	// 值为空的段整段不出（「西文 ，」会让模型以为模板真的写了空字体）。
	wtAbsent(t, "注入块", inj, "西文 ，")
	wtAbsent(t, "节点输出抬头", out, "西文 ，")

	// 人看的那份只列样式（不含文档默认值 / 四条硬口径 / 搬不走的属性），模型那一份才是完整料：
	// 两处故意分两份，故不再要求 out 以 inj 结尾，转而核对「可见输出是纯样式」这一条承重约束。
	for _, dead := range []string{"文档默认值：", "四条硬口径", "搬不走的属性"} {
		wtAbsent(t, "节点输出抬头", out, dead)
	}
	if !strings.Contains(inj, "四条硬口径") {
		t.Fatalf("注入块必须保留给模型的四条硬口径（模型靠它调 word_typeset）：%s", inj)
	}
}

// TestWordTemplateEmbeddedSnapshotNeverTouchesDisk 只有一条路之后，盘上发生什么都不该改变结果：
// 工作目录里躺着别的 .docx 不被当成模板，目录根本不存在也照样跑通。
// 旧形状下这两种都会静默换一份模板（挪走文件／多放一份文件＝换模板），正是被裁掉的那个分叉。
func TestWordTemplateEmbeddedSnapshotNeverTouchesDisk(t *testing.T) {
	cfg := wtEmbeddedCfg(t, "")

	// ① 盘上一份 .docx 都没有（工作目录指向一个不存在的路径，夹具里就故意这么摆的）。
	ctx := wtCtx(cfg)
	if _, finish := wtExec(t, ctx); finish != "passed" {
		t.Fatalf("finish=%s（%s）：内嵌快照不该去盘上找任何东西", finish, ctx.NodeRun.ErrorMsg)
	}
	if got := wtTrace(t, ctx).Str("template"); got != "模板甲.docx" {
		t.Fatalf("template=%q", got)
	}

	// ② 目录里另有别的 .docx 也不许被当成模板。
	ctx2 := wtCtx(cfg)
	_ = wtWriteDocx(t, t.TempDir(), "别的模板.docx", true)
	if _, finish := wtExec(t, ctx2); finish != "passed" {
		t.Fatalf("finish=%s（%s）", finish, ctx2.NodeRun.ErrorMsg)
	}
	if got := wtTrace(t, ctx2).Str("template"); got != "模板甲.docx" {
		t.Fatalf("template=%q，内嵌快照是唯一的模板来源", got)
	}
}

// TestWordTemplateInjectJSONIsParentFirst 交给模型的 styles 数组必须「被继承的在前」，
// 且顺序、键名与可读清单一致（承重口径 2：本节点不重排，只点名）。
func TestWordTemplateInjectJSONIsParentFirst(t *testing.T) {
	ctx := wtCtx(wtEmbeddedCfg(t, ""))
	if _, finish := wtExec(t, ctx); finish != "passed" {
		t.Fatalf("finish=%s", finish)
	}
	styles := wtStylesOf(t, wtInject(t, ctx))
	if len(styles) != 4 {
		t.Fatalf("styles 数组 %d 条，期望 4 条", len(styles))
	}
	var ids []string
	for _, s := range styles {
		ids = append(ids, s.Str("id"))
	}
	if got := strings.Join(ids, ","); got != "a,1,2,a6" {
		t.Fatalf("styles 顺序=%q，期望 a,1,2,a6（父在前；反向拓扑排序会让 based_on 判成悬空）", got)
	}
	seen := make(map[string]bool, len(styles))
	for _, s := range styles {
		for _, key := range []string{"based_on", "next"} {
			if ref := s.Str(key); ref != "" && !seen[ref] {
				t.Fatalf("%s=%q 指到批外/后头了（写侧 planStyle 认「已定义 ∪ 已排期」，指不到就整条跳过这条样式）：%v",
					key, ref, ids)
			}
		}
		seen[s.Str("id")] = true
	}
	// type 只标字符族：段落是工具的缺省，每条都写一遍是噪音。
	if got := styles[3].Str("type"); got != "character" {
		t.Fatalf("Hyperlink 的 type=%q", got)
	}
	for _, s := range styles[:3] {
		if s.Has("type") {
			t.Fatalf("段落族 %q 不该带 type：%s", s.Str("id"), s.JSON())
		}
	}
	// 可读清单点名的属性，JSON 里必须也在——两份同源，缺一半模型就发不出去。
	if p := styles[1].Obj("para"); !p.Has("outline_level") || p.Int("outline_level") != 0 {
		t.Fatalf("标题 1 的 para 缺 outline_level：%s", styles[1].JSON())
	}
	if c := styles[1].Obj("char"); !c.Bool("bold") || c.Float("size_pt") != 16 {
		t.Fatalf("标题 1 的 char 不是「加粗 16pt」：%s", styles[1].JSON())
	}
}

// TestWordTemplateRetiredStyleFilterIsNamed 白名单那一格已退场（2026-10-20 用户裁定）：
// 存量节点若还挂着旧 styleFilter，不再按它收窄，但必须在产出里点名「已退场、本轮按整张表收」——
// 不点名的话用户只看到条数变多、不知道为什么（静默改变存量行为）。注入的 styles 仍是全表 4 条。
func TestWordTemplateRetiredStyleFilterIsNamed(t *testing.T) {
	ctx := wtCtx(wtEmbeddedCfg(t, `{"styleFilter":"标题 2"}`))
	out, finish := wtExec(t, ctx)
	if finish != "passed" {
		t.Fatalf("finish=%s（%s）", finish, ctx.NodeRun.ErrorMsg)
	}
	tr := wtTrace(t, ctx)
	if tr.Int("templateStyles") != 4 || tr.Int("injected") != 4 || tr.Int("notes") != 1 {
		t.Fatalf("账面 templateStyles=%d injected=%d notes=%d，期望 4/4/1（旧白名单不再收窄，但要点名）",
			tr.Int("templateStyles"), tr.Int("injected"), tr.Int("notes"))
	}
	wtNeedle(t, "节点输出抬头", out, "样式：模板自己定义的段落/字符族 4 条，本轮交回 4 条")
	why := "注意：旧版的样式白名单「标题 2」已退场（这一格不再收窄），本轮按模板整张样式表收 4 条"
	inj := wtInject(t, ctx)
	wtNeedle(t, "注入块", inj, why)
	// 全表 4 条都发出去（白名单不再生效）。
	styles := wtStylesOf(t, inj)
	if len(styles) != 4 {
		t.Fatalf("styles 数组 %d 条，旧白名单不该再收窄：%s", len(styles), inj)
	}
}

// TestWordTemplateMaxStylesCapsTailAndNamesThem 上限只砍尾巴（重排就破坏「父在前」），
// 被砍的逐条点名，抬头与注入块两处都说。
func TestWordTemplateMaxStylesCapsTailAndNamesThem(t *testing.T) {
	ctx := wtCtx(wtEmbeddedCfg(t, `{"maxStyles":2}`))
	out, _ := wtExec(t, ctx)
	tr := wtTrace(t, ctx)
	if tr.Int("maxStyles") != 2 || tr.Int("injected") != 2 || tr.Int("capped") != 2 {
		t.Fatalf("maxStyles=%d injected=%d capped=%d，期望 2/2/2",
			tr.Int("maxStyles"), tr.Int("injected"), tr.Int("capped"))
	}
	wtNeedle(t, "节点输出抬头", out, "另有 2 条因 maxStyles=2 未列出：标题 2、Hyperlink")
	inj := wtInject(t, ctx)
	wtNeedle(t, "注入块", inj, "因条数上限没列出的：标题 2、Hyperlink")
	styles := wtStylesOf(t, inj)
	if len(styles) != 2 || styles[0].Str("id") != "a" || styles[1].Str("id") != "1" {
		t.Fatalf("截断必须保前两条（父在前）：%s", inj)
	}
	if strings.Contains(inj, "- 标题 2（") {
		t.Fatalf("清单里还列着被截掉的那条：%s", inj)
	}
}

// TestWordTemplateBadMaxStylesFallsBack 非法值与留空一样回落缺省：这几格都是手打的文本，
// 一个错字符把整轮任务判死的代价和收益不成比例（与 compressCfgOf / knowledgeCfgOf 同口径）。
func TestWordTemplateBadMaxStylesFallsBack(t *testing.T) {
	for _, extra := range []string{`{"maxStyles":"abc"}`, `{"maxStyles":0}`, `{"maxStyles":-5}`, `{"maxStyles":null}`} {
		ctx := wtCtx(wtEmbeddedCfg(t, extra))
		out, finish := wtExec(t, ctx)
		if finish != "passed" {
			t.Fatalf("%s → finish=%s（%s）", extra, finish, ctx.NodeRun.ErrorMsg)
		}
		tr := wtTrace(t, ctx)
		if tr.Int("maxStyles") != wtDefaultMaxStyles || tr.Int("injected") != 4 || tr.Int("capped") != 0 {
			t.Fatalf("%s → maxStyles=%d injected=%d capped=%d，非法值必须回落缺省 %d 且一条不截",
				extra, tr.Int("maxStyles"), tr.Int("injected"), tr.Int("capped"), wtDefaultMaxStyles)
		}
		wtAbsent(t, "节点输出抬头", out, "没进清单：")
	}
}

// TestWordTemplateEmptyTemplateNotice 模板里一条命名样式都没有时，空表也要投一句给模型——
// 否则它照着提示词「按模板排版」凭空编一套样式，比「这份模板确实没东西」更坏。
// 白名单那一格退场后，「一条都没收进来」只剩这一种来源（模板本身没定义命名样式）。
func TestWordTemplateEmptyTemplateNotice(t *testing.T) {
	ctx := wtCtx(wtEmbeddedCfgOf(t, "", ""))
	out, finish := wtExec(t, ctx)
	if finish != "passed" {
		t.Fatalf("没写样式表的文档必须 passed 而不是报死：finish=%s（%s）", finish, ctx.NodeRun.ErrorMsg)
	}
	tr := wtTrace(t, ctx)
	// warnings 是两条：① 没有 styles.xml；② 段落读数里字号是替 Word 补的 11pt。
	// 第②条随着「页面类型」那一半一起进来（判封面的字号倍数就建立在这个补值上），
	// 所以它必须留在账面里——补出来的数不点名，读者会以为模板真写着 11pt。
	if tr.Int("templateStyles") != 0 || tr.Int("injected") != 0 || tr.Int("warnings") != 2 {
		t.Fatalf("templateStyles=%d injected=%d warnings=%d，期望 0/0/2",
			tr.Int("templateStyles"), tr.Int("injected"), tr.Int("warnings"))
	}
	inj := wtInject(t, ctx)
	wtNeedle(t, "注入块", inj,
		"（本轮没有可复刻的 Word 样式：这份模板的 styles.xml 里没有段落/字符族的命名样式。")
	wtAbsent(t, "注入块", inj, "styles 数组（")
	wtNeedle(t, "注入块", wtInject(t, ctx),
		"该文档没有 word/styles.xml，整篇没有文档默认值可读；未写直接格式的段落按 Word 的内置缺省显示。")
	wtNeedle(t, "节点输出抬头", out, "本轮交回 0 条")
}

// TestWordTemplateNoTemplateFatalNamesTwoWaysOut 没有内嵌快照、且这一格配成 error：报死三处留因，
// 并且**不许去找文件**（老路撤掉之后，报死原因里再出现「工作目录」就会让人去补一个没人读的目录）。
// 旧版 templatePath 那一格还留着值时必须点名——存量节点升级后不会静默变成「模板丢了」。
func TestWordTemplateNoTemplateFatalNamesTwoWaysOut(t *testing.T) {
	ctx := wtCtx("")
	out, finish := wtExec(t, ctx)
	if finish != "error" || out != "" {
		t.Fatalf("finish=%s out=%q，期望 error 且无输出", finish, out)
	}
	fatal := wtFatal(t, ctx)
	wtNeedle(t, "报死原因", fatal,
		"这个节点还没有内嵌模板样式（workConfig.templateStyles 是空的），本节点执行时不做任何文件查找，所以这一轮没有模板可读。")
	// 三处留因一起看：error_msg / response_json.fatal / finish，少一处就是「报错了但看不见为什么」。
	if ctx.NodeRun.Status != loopdao.LoopStatusError {
		t.Fatalf("status=%v", ctx.NodeRun.Status)
	}
	if ctx.NodeRun.ErrorMsg != fatal {
		t.Fatalf("error_msg 与 fatal 不同一句：\n%q\n%q", ctx.NodeRun.ErrorMsg, fatal)
	}
	if wtInject(t, ctx) != "" {
		t.Fatal("报死那一轮不许往模型那边递任何东西")
	}
	wtAbsent(t, "报死原因", fatal, "工作目录")
	wtAbsent(t, "报死原因", fatal, ".docx 模板")

	// 存量节点：老键还在，那句报错必须点名它、并说明那条路撤了。
	legacy := wtCtx(`{"templatePath":"模板库/甲.docx"}`)
	if _, finish := wtExec(t, legacy); finish != "error" {
		t.Fatal("没有快照且配成 error 时必须报死，老键在场也不许放行")
	}
	lf := wtFatal(t, legacy)
	wtNeedle(t, "报死原因", lf, "它还留着旧版的 templatePath（模板库/甲.docx）")
	wtNeedle(t, "报死原因", lf, "按工作目录找 .docx 那条老路已经撤掉了，这一格现在没人读")
	wtNeedle(t, "报死原因", lf, "重新上传一份 .docx 并点「保存」，样式快照就会存进本节点")
}

// TestWordTemplateMissingTemplateSkip 没有内嵌快照时 skip 那一档：出厂画布上这颗节点排在最前面，
// 还没传过模板的员工必须能跑完一轮（引擎见 finish="error" 会把整轮判死并 break），
// 但跳过绝不等于静默——「本轮没有模板」与「下一步去哪儿做」都得递到模型那边，
// 否则下游那句「按模板样式排版」就让它凭空编一张样式表。
func TestWordTemplateMissingTemplateSkip(t *testing.T) {
	ctx := wtCtx(`{"missingTemplate":"skip"}`)
	out, finish := wtExec(t, ctx)
	if finish != "passed" {
		t.Fatalf("finish=%s（%s），skip 档必须放行", finish, ctx.NodeRun.ErrorMsg)
	}
	if ctx.NodeRun.Status != loopdao.LoopStatusDone {
		t.Fatalf("status=%v，跳过也要落 done", ctx.NodeRun.Status)
	}
	tr := wtTrace(t, ctx)
	if strings.TrimSpace(tr.Str("fatal")) != "" {
		t.Fatalf("跳过那一轮不许留 fatal：%q", tr.Str("fatal"))
	}
	if tr.Str("missingTemplate") != wtMissingTemplateSkip {
		t.Fatalf("missingTemplate=%q，账面必须说这一轮用的是哪一档", tr.Str("missingTemplate"))
	}
	if tr.Bool("embedded") {
		t.Fatalf("没有内嵌快照时 embedded 必须是 false：%s", tr.JSON())
	}
	why := tr.Str("skipped")
	if !strings.Contains(why, "还没有内嵌模板样式") {
		t.Fatalf("skipped=%q，跳过必须把原因留在账面", why)
	}
	// 注入的那句必须自己答得出三件事：没有模板、在哪儿补、补不上就别声称按模板排过版。
	inj := wtInject(t, ctx)
	wtNeedle(t, "注入块", inj, "（本轮没有可复刻的 Word 样式：这个节点还没有内嵌模板样式")
	wtNeedle(t, "注入块", inj, "别自行发明一套样式，也别声称已按模板排版")
	wtNeedle(t, "注入块", inj, "上传一份 .docx 并点「保存」")
	wtNeedle(t, "注入块", inj, "把本节点从画布上删掉")
	// 给人看的那一屏也要说清跳过了，而不是画布上一步绿、产出里什么都没有。
	wtNeedle(t, "节点输出抬头", out, "Word 样式加载：本轮没有可复刻的模板（已跳过）")
	if ctx.NodeRun.Output != out {
		t.Fatal("跳过的输出没落进 node_run.output，节点明细那一屏就是空的")
	}

	// skip 只管「没有模板」。快照在却解不开不看这一格：那是「这一份坏了」，
	// 吞成跳过的症状就是存过模板却显示「本轮没有模板」。
	broken := wtCtx(`{"missingTemplate":"skip","templateStyles":"{不是 JSON"}`)
	if _, finish := wtExec(t, broken); finish != "error" {
		t.Fatal("skip 档不许把「快照解不开」也放行")
	}
	bf := wtFatal(t, broken)
	wtNeedle(t, "报死原因", bf, "内嵌模板样式快照解析失败：")
	wtNeedle(t, "报死原因", bf, "重新在面板上传一次模板即可修复")

	// 取值域只有 skip 一个字面值：拼错的 "Skip" 与中文「跳过」都落 error。
	// 这一格决定整轮跑不跑得起来，把拼错读成 skip 就是让一颗本该报死的节点静默放行。
	for _, wrong := range []string{`{"missingTemplate":"Skip"}`, `{"missingTemplate":"跳过"}`, `{"missingTemplate":""}`} {
		bad := wtCtx(wrong)
		if _, finish := wtExec(t, bad); finish != "error" {
			t.Fatalf("%s → finish=%s，非 skip 字面值必须落 error 档", wrong, finish)
		}
	}
	// 带尾空白的 "skip " 由 TrimSpace 收进 skip 档（与其余几格「两端空白不算」同一口径），
	// 这里点验一次，免得将来有人把 TrimSpace 删了却没人发现。
	spaced := wtCtx(`{"missingTemplate":"  skip  "}`)
	if _, finish := wtExec(t, spaced); finish != "passed" {
		t.Fatalf("带首尾空白的 skip 必须认，finish=%s（%s）", finish, spaced.NodeRun.ErrorMsg)
	}
}

// TestWordTemplateSnapshotBrokenFatal 快照解不开必须报死并指路，绝不静默走「没有模板」那一档：
// 这一格是机器写入的，解不开只有一种可能（work_config_json 被改坏或版本错乱），
// 静默放行会让节点拿着「本轮没有模板」跑完，账面上看不出快照坏了。
func TestWordTemplateSnapshotBrokenFatal(t *testing.T) {
	ctx := wtCtx(`{"templateStyles":"{不是 JSON"}`)
	if _, finish := wtExec(t, ctx); finish != "error" {
		t.Fatal("快照解不开必须报死")
	}
	f := wtFatal(t, ctx)
	wtNeedle(t, "报死原因", f, "内嵌模板样式快照解析失败：")
	wtNeedle(t, "报死原因", f, "重新在面板上传一次模板即可修复")
	if wtInject(t, ctx) != "" {
		t.Fatal("报死那一轮不许往模型那边递任何东西")
	}
}

// TestWordTemplateCfgOfShapes 配置层：非法值回落缺省，旧键（templatePath / styleFilter）原样保留
// 但不再参与筛选——它们现在只用于产出里点名「已退场」，解析口径不变。
func TestWordTemplateCfgOfShapes(t *testing.T) {
	c := wordTemplateCfgOf(nil)
	if c.TemplatePath != "" || c.LegacyFilter != "" || c.MaxStyles != wtDefaultMaxStyles {
		t.Fatalf("nil 节点必须落到全缺省：%+v", c)
	}
	c = wordTemplateCfgOf(&loopdao.LoopNode{WorkConfigJSON: ""})
	if c.MaxStyles != wtDefaultMaxStyles {
		t.Fatalf("workConfig 空白时 maxStyles=%d", c.MaxStyles)
	}
	c = wordTemplateCfgOf(&loopdao.LoopNode{
		WorkConfigJSON: `{"templatePath":"  模板/甲.docx  ","styleFilter":" 标题 1，标题 1 ","maxStyles":7}`,
	})
	if c.TemplatePath != "模板/甲.docx" {
		t.Fatalf("TemplatePath=%q（只该去首尾空白；它现在只用于报错点名，但解析口径不变）", c.TemplatePath)
	}
	if c.LegacyFilter != "标题 1，标题 1" {
		t.Fatalf("LegacyFilter=%q（只该去首尾空白，原样保留用于点名：它已不参与筛选，不再切词去重）", c.LegacyFilter)
	}
	if c.MaxStyles != 7 {
		t.Fatalf("MaxStyles=%d", c.MaxStyles)
	}
	for _, bad := range []string{`{"maxStyles":0}`, `{"maxStyles":-3}`, `{"maxStyles":"七"}`, `{"maxStyles":null}`} {
		c := wordTemplateCfgOf(&loopdao.LoopNode{WorkConfigJSON: bad})
		if c.MaxStyles != wtDefaultMaxStyles {
			t.Fatalf("%s → MaxStyles=%d，非法值必须回落缺省而不是把整轮判死", bad, c.MaxStyles)
		}
	}
}

// TestWordTemplateEveryKnobChangesBehavior 反「假旋钮」：面板上渲染出来的每一格都必须真改变行为。
// 判据按 wordTemplateConfigKeys 自己展开，不抄条数——加一格而没人读它，这条用例就该红。
func TestWordTemplateEveryKnobChangesBehavior(t *testing.T) {
	base := wtCtx(wtEmbeddedCfg(t, ""))
	wtExec(t, base)
	if got := wtTrace(t, base).Str("template"); got != "模板甲.docx" {
		t.Fatalf("主链该读快照里那份，实际 %q", got)
	}
	// ① maxStyles：换截断条数，且被截的逐条点名。
	byCap := wtCtx(wtEmbeddedCfg(t, `{"maxStyles":1}`))
	outCap, _ := wtExec(t, byCap)
	tr := wtTrace(t, byCap)
	if tr.Int("injected") != 1 || tr.Int("capped") != 3 {
		t.Fatalf("maxStyles 没生效（injected=%d capped=%d）", tr.Int("injected"), tr.Int("capped"))
	}
	wtNeedle(t, "节点输出", outCap, "因 maxStyles=1 未列出：标题 1、标题 2、Hyperlink")
	// ② missingTemplate：没有快照时换整轮收尾（跳过 / 报死）。
	skip := wtCtx(`{"missingTemplate":"skip"}`)
	if _, finish := wtExec(t, skip); finish != "passed" {
		t.Fatalf("missingTemplate=skip 没放行：%s", skip.NodeRun.ErrorMsg)
	}
	noSkip := wtCtx(`{"missingTemplate":"error"}`)
	if _, finish := wtExec(t, noSkip); finish != "error" {
		t.Fatal("missingTemplate=error 没报死")
	}
	// ③ templateStyles：没有它就整轮没有模板（它是唯一的取数来源，不是「可选的加速器」）。
	if _, finish := wtExec(t, wtCtx("")); finish != "error" {
		t.Fatal("没有 templateStyles 必须报死：这一格是唯一的模板来源")
	}

	// 三格都必须在配置层被读到：判据按 wordTemplateConfigKeys 自己展开，不抄条数——
	// 加一格而没人读它（前端面板照样渲染、填了也照样被接受），这条用例就该红。
	if !reflect.DeepEqual(wordTemplateCfgOf(&loopdao.LoopNode{WorkConfigJSON: `{}`}),
		wordTemplateCfgOf(&loopdao.LoopNode{})) {
		t.Fatal("空 workConfig 与完全没这一格必须解析成同一份缺省")
	}
	// 每枚旋钮一份「必然与缺省不同」的探针值。maxStyles 用 "1"；missingTemplate 只认 "skip"
	// 这一个字面值（"1" 与留空同样落 error，用 "1" 会把一根接好线的旋钮判成假旋钮）；
	// templateStyles 是机器写入的键（整张 StyleTemplate 的 JSON 文本，值里带引号，
	// 所以探针值要按 JSON 字符串规则转义），给一份最小快照：非空即改变解析。
	// 探针表与键清单必须等长，加一格而忘了配探针，下面那道闸就红。
	probes := map[string]string{
		wtTemplateStylesKey:  "{\\\"Engine\\\":\\\"probe\\\",\\\"Source\\\":\\\"探针.docx\\\"}",
		wtMaxStylesKey:       "1",
		wtMissingTemplateKey: wtMissingTemplateSkip,
	}
	if len(probes) != len(wordTemplateConfigKeys) {
		t.Fatalf("探针表 %d 条与旋钮清单 %d 条不等长：新增一格要同时给它一份必然改变解析的探针值",
			len(probes), len(wordTemplateConfigKeys))
	}
	emptyCfg := wordTemplateCfgOf(&loopdao.LoopNode{WorkConfigJSON: `{}`})
	for _, key := range wordTemplateConfigKeys {
		v, ok := probes[key]
		if !ok {
			t.Fatalf("旋钮 %q 没有探针值，假旋钮判据对它形同虚设", key)
		}
		got := wordTemplateCfgOf(&loopdao.LoopNode{WorkConfigJSON: `{"` + key + `":"` + v + `"}`})
		if reflect.DeepEqual(got, emptyCfg) {
			t.Fatalf("旋钮 %q 没接到线：workConfig 里填了它，配置层却什么都没变", key)
		}
	}
}

// fp 局部浮点指针助手：spi 的 *float64 字段太多，内联 &v 会被外层变量捕获坑到。
func fp(v float64) *float64 { return &v }

// TestWordTemplateFoldDirect 正文直接格式实测并进样式表的三个承重分支：
//  1. 实测赢过样式自身定义：正文段落实测 12pt、首行缩进 2 字符，盖过 Normal 的 10.5pt。
//  2. 落点不在这一批里逐条点名：被条数上限截掉或样式表里没有的样式不静默少并。
//  3. 存量快照没有 Direct 那一半时原样回退：不并、不报、merged=0、返回原批与默认值。
//
// 为什么这三支都要有点名：静默少并一回，交付件就静默歪一次，而账面上看起来一切正常——
// 用户拿到的样式清单里既没有那条样式也没有一句提示，等于把复刻的缺口藏起来了。
func TestWordTemplateFoldDirect(t *testing.T) {
	kept := []spi.StyleDef{
		{ID: "a", Name: "Normal", IsPara: true, Char: spi.CharPatch{SizePt: fp(10.5)}},
		{ID: "1", Name: "标题 1", IsPara: true, Char: spi.CharPatch{SizePt: fp(16)}},
	}
	tpl := &spi.StyleTemplate{
		Direct: []spi.DirectSample{
			// ① 正文（默认样式 a）实测：三段 12pt、两段首行缩进 2 字符 → 并进 a。
			{
				Kind: spi.DirectKindBody, StyleID: "a", Paras: 3,
				Char:      spi.CharPatch{SizePt: fp(12)},
				Para:      spi.ParaPatch{IndentFirstChars: fp(2)},
				CharNotes: []string{"字号 12pt（3/3 段）"},
				ParaNotes: []string{"首行缩进 2 字符（2/3 段）"},
			},
			// ② 标题 3 实测，但 kept 里没有样式 3 → 不并、逐条点名。
			{
				Kind: "标题 3", StyleID: "3", Paras: 2,
				Char: spi.CharPatch{SizePt: fp(14)},
			},
		},
	}
	out, dflt, n, notes := wtFoldDirect(kept, tpl)

	// ① 实测赢过样式：a 的 SizePt 应是 12 而非样式原写的 10.5。
	if out[0].ID != "a" || out[0].Char.SizePt == nil || *out[0].Char.SizePt != 12 {
		t.Fatalf("正文实测应盖过 Normal 的 10.5pt：%+v", out[0].Char)
	}
	if out[0].Para.IndentFirstChars == nil || *out[0].Para.IndentFirstChars != 2 {
		t.Fatalf("正文首行缩进应并回 a：%+v", out[0].Para)
	}
	// 未被实测命中的样式应保持原值（标题 1 仍是 16pt）。
	if out[1].ID != "1" || out[1].Char.SizePt == nil || *out[1].Char.SizePt != 16 {
		t.Fatalf("未被实测命中的样式应保持原值：%+v", out[1].Char)
	}
	// merged 只数真正并进去的组：正文一组，被点名的标题 3 不算。
	if n != 1 {
		t.Fatalf("merged 应为 1（只有正文组并进了），实得 %d", n)
	}
	// ② 落点不在批内的组必须被点名，且点名里带着样式 id 与「不在这一批」。
	named := false
	for _, s := range notes {
		if strings.Contains(s, "3") && strings.Contains(s, "不在这一批") {
			named = true
		}
	}
	if !named {
		t.Fatalf("落点不在批内的组应被点名：%q", notes)
	}
	_ = dflt

	// ③ 存量快照没有 Direct：原样回退 kept 与 defaults，merged=0，notes=nil。
	old := &spi.StyleTemplate{
		Defaults: spi.DefaultsPatch{Para: spi.ParaPatch{Align: strPtr("left")}},
	}
	out2, dflt2, n2, notes2 := wtFoldDirect(kept, old)
	if n2 != 0 || notes2 != nil {
		t.Fatalf("无 Direct 应回退：merged=%d notes=%v", n2, notes2)
	}
	if len(out2) != len(kept) || out2[0].Char.SizePt == nil || *out2[0].Char.SizePt != 10.5 {
		t.Fatalf("无 Direct 时 kept 应原样返回：%+v", out2)
	}
	if dflt2.Para.Align == nil || *dflt2.Para.Align != "left" {
		t.Fatalf("无 Direct 时 defaults 应原样返回：%+v", dflt2)
	}
}
