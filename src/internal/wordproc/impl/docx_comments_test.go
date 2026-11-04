package impl

// 批注读侧与出口的判据：comments.xml 的讨论串、正文里三枚锚点配出的区间、
// 以及画在纸面右侧的那枚气泡。
//
// 夹具的部件名单全部按 Word 的真实形状写（word/comments.xml 与 word/commentsExtended.xml，
// 关联键是 w14:paraId 而不是 w:id——这条是从 pandoc 那份 comments.docx 上现量来的，
// 见 docx_comments.go 里 ParaID 那段）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// w14NS/w15NS 批注那两族的命名空间声明。paraId 与 done/paraIdParent 都带前缀，
// 我们的属性表按 local 名取（wml.AttrsOf 丢前缀），所以前缀只影响「这份文件像不像 Word 打的」。
const (
	w14NS = `xmlns:w14="http://schemas.microsoft.com/office/word/2010/wordml"`
	w15NS = `xmlns:w15="http://schemas.microsoft.com/office/word/2012/wordml"`
	// 两条关系类型的全名。尾巴各自精确到名字段：ext 那条若写成 /comments
	// 就会先抓走 word/comments.xml，扩展部件反而永远找不到（done 与回复全部静默消失）。
	relTypeComments    = relsNS + `/comments`
	relTypeCommentsExt = `http://schemas.microsoft.com/office/2011/relationships/commentsExtended`
)

// cmtThreadXML 一枚 w:comment。paras 每个字符串一段（空串就是作者敲出来的那个空段）。
//
// w14:paraId 只挂在**首段**上：Word 就是这么写的，而 commentsExtended 认的正是首段那枚。
func cmtThreadXML(id, author, initials, date, paraID string, paras ...string) string {
	var b strings.Builder
	b.WriteString(`<w:comment w:id="` + id + `" w:author="` + author + `" w:initials="` + initials +
		`" w:date="` + date + `">`)
	for i, p := range paras {
		attr := ""
		if i == 0 && paraID != "" {
			attr = ` w14:paraId="` + paraID + `"`
		}
		b.WriteString(`<w:p` + attr + `><w:r><w:t>` + p + `</w:t></w:r></w:p>`)
	}
	b.WriteString(`</w:comment>`)
	return b.String()
}

// cmtExXML 一条 w15:commentEx。parent 为空＝不是回复；done 传 "0"/"1"（照 Word 的字面）。
func cmtExXML(paraID, parent, done string) string {
	b := `<w15:commentEx w15:paraId="` + paraID + `"`
	if parent != "" {
		b += ` w15:paraIdParent="` + parent + `"`
	}
	if done != "" {
		b += ` w15:done="` + done + `"`
	}
	return b + `/>`
}

// cmtRun 正文里一枚 run。
func cmtRun(text string) string { return `<w:r><w:t>` + text + `</w:t></w:r>` }

// cmtPara 一段正文：runs 依次排开，id 非空时在首尾各插一枚锚点、在段尾插引用符。
//
// 锚点的落位照 Word：commentRangeStart/End 是 w:p 的直接孩子（不住在 w:r 里），
// commentReference 住在它自己的 run 里。这三枚的先后就是「哪几枚 run 被盖住」的全部依据。
func cmtPara(id string, open, close bool, runs ...string) string {
	var b strings.Builder
	b.WriteString(`<w:p>`)
	if id != "" && open {
		b.WriteString(`<w:commentRangeStart w:id="` + id + `"/>`)
	}
	for _, r := range runs {
		b.WriteString(cmtRun(r))
	}
	if id != "" && close {
		b.WriteString(`<w:commentRangeEnd w:id="` + id + `"/>` +
			`<w:r><w:commentReference w:id="` + id + `"/></w:r>`)
	}
	b.WriteString(`</w:p>`)
	return b.String()
}

// cmtFixture 装配一份带批注部件的 docx。rels 的两条形制都写全（关系表 + Content_Types Override），
// 让「按关系找到部件」这条主路真的被走到；找不到关系时的缺省路径另有单独一格。
//
// extXML 为空就不写扩展部件（Word 2016 以前的文件与一部分 WPS 产物就是这个形状）。
func cmtFixture(t *testing.T, body, cmtXML, exXML string) string {
	t.Helper()
	return cmtFixtureAt(t, body, cmtXML, exXML, commentsPartWord, commentsExPartWord)
}

// cmtFixtureAt 同上，但要控两枚部件各自放在包内哪个路径。
//
// 为什么摊开：partNameByRelTail 有「按关系找」与「按缺省文件名找」两条取路，
// 挤在一个固定形状里就只测得到一条。
func cmtFixtureAt(t *testing.T, body, cmtXML, exXML, cmtName, exName string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "cmt.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"}
	types := `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/word/document.xml" ContentType=` +
		`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>`
	rels := ``
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			types + `</Types>`),
		"_rels/.rels": []byte(xmlHead + `<Relationships xmlns="` + relsNS + `">` +
			`<Relationship Id="rId1" Type="` + relsNS + `/officeDocument" Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(xmlHead + `<w:document ` + wNS + ` ` + w14NS + ` ` + w15NS +
			`><w:body>` + body + `</w:body></w:document>`),
	}
	if cmtXML != "" {
		rels += `<Relationship Id="rIdC" Type="` + relTypeComments + `" Target="` +
			strings.TrimPrefix(cmtName, "word/") + `"/>`
		parts[cmtName] = []byte(xmlHead + `<w:comments ` + wNS + ` ` + w14NS + `>` + cmtXML + `</w:comments>`)
		order = append(order, cmtName)
	}
	if exXML != "" {
		rels += `<Relationship Id="rIdX" Type="` + relTypeCommentsExt + `" Target="` +
			strings.TrimPrefix(exName, "word/") + `"/>`
		parts[exName] = []byte(xmlHead + `<w15:commentsEx ` + wNS + ` ` + w15NS + `>` + exXML + `</w15:commentsEx>`)
		order = append(order, exName)
	}
	if rels != "" {
		parts["word/_rels/document.xml.rels"] = []byte(xmlHead +
			`<Relationships xmlns="` + relsNS + `">` + rels + `</Relationships>`)
		order = append(order, "word/_rels/document.xml.rels")
	}
	if err := ooxml.Build(file, order, parts); err != nil {
		t.Fatalf("装配批注夹具失败：%v", err)
	}
	return file
}

// measureCmt 度量一份批注夹具，回整份读数。
func measureCmt(t *testing.T, body, cmtXML, exXML string) *spi.Layout {
	t.Helper()
	lay, err := NewDocxEngine().Measure(cmtFixture(t, body, cmtXML, exXML))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	return lay
}

// renderCmt 渲染一份批注夹具，回产出。
func renderCmt(t *testing.T, body, cmtXML, exXML string) *spi.Rendered {
	t.Helper()
	r, err := NewDocxEngine().RenderHTML(cmtFixture(t, body, cmtXML, exXML), spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	return r
}

// cmtBodyTwoThreads 两份夹具正文共用的那组串：id=1（未解决）与 id=3（已解决，名下挂一条回复 id=4）。
//
// 关联键刻意用 paraId 而不是 w:id：实测 pandoc 那份 comments.docx 的回复写的是
// paraIdParent="2596C45C"，那正是父串首段的 w14:paraId——照 w:id 去找就把回复认丢了。
const cmtBodyTwoThreads = `<w:comment w:id="1" w:author="John Ronald Reuel Tolkien" w:initials="jkr" ` +
	`w:date="2016-05-09T16:13:00Z"><w:p w14:paraId="AAAAAAAA"><w:r><w:t>第一段话</w:t></w:r></w:p></w:comment>` +
	`<w:comment w:id="3" w:author="王小明" w:initials="wxm" ` +
	`w:date="2017-01-02T08:00:00Z"><w:p w14:paraId="BBBBBBBB"><w:r><w:t>这条解决了</w:t></w:r></w:p></w:comment>` +
	`<w:comment w:id="4" w:author="Reply Person" w:initials="rp" ` +
	`w:date="2017-02-03T09:10:00Z"><w:p w14:paraId="CCCCCCCC"><w:r><w:t>这是回复</w:t></w:r></w:p></w:comment>`

const cmtExTwoThreads = `<w15:commentEx w15:paraId="AAAAAAAA" w15:done="0"/>` +
	`<w15:commentEx w15:paraId="BBBBBBBB" w15:done="1"/>` +
	`<w15:commentEx w15:paraId="CCCCCCCC" w15:paraIdParent="BBBBBBBB" w15:done="0"/>`

// ──── 读数：哪几枚 run 被盖住、气泡挂在哪一段 ────

// TestCommentsCoverRuns 被批注的 run 带 root id，没被批注的不带。
//
// 这一格钉的是区间口径：start 在段首、end 在两段 run 之后——盖住的正是那两枚 run。
func TestCommentsCoverRuns(t *testing.T) {
	body := cmtPara("1", true, true, "甲", "乙") + plainPara("丙")
	p := measureCmt(t, body, cmtThreadXML("1", "作者", "az", "2016-05-09T16:13:00Z", "AAAAAAAA", "内容"), "").Paras
	if len(p) != 2 {
		t.Fatalf("段落数应该是 2，实得 %d", len(p))
	}
	if len(p[0].Runs) != 2 {
		t.Fatalf("第一段应该有 2 枚 run，实得 %d", len(p[0].Runs))
	}
	if strings.Join(p[0].Runs[0].Cmt, ",") != "1" || strings.Join(p[0].Runs[1].Cmt, ",") != "1" {
		t.Errorf("被批注的两枚 run 该带 id=1，实得 %v / %v", p[0].Runs[0].Cmt, p[0].Runs[1].Cmt)
	}
	if len(p[1].Runs[0].Cmt) != 0 {
		t.Errorf("没被批注的那段不该带批注，实得 %v", p[1].Runs[0].Cmt)
	}
}

// TestCommentsReplyCoverMapsToRoot 回复自己的锚点（若文件真给了）归到它的根串。
//
// 参考侧那一步是明确的（main.rs:2583-2597「命中里会出现回复 id；映射回根 id 并按根去重」）：
// 不归根就会画两枚气泡，而 Word 只画父串那枚。夹具里 id=4 的父串是 id=3（不是 1），
// 所以这里期望的是 3——把期望写成 1 就是照抄注释里的例子而没看关联键。
func TestCommentsReplyCoverMapsToRoot(t *testing.T) {
	// 同一段里两枚区间：id=1 与 id=4（4 是 3 的回复）。
	body := `<w:p>` +
		`<w:commentRangeStart w:id="1"/><w:r><w:t>甲</w:t></w:r><w:commentRangeEnd w:id="1"/>` +
		`<w:commentRangeStart w:id="4"/><w:r><w:t>乙</w:t></w:r><w:commentRangeEnd w:id="4"/>` +
		`<w:r><w:commentReference w:id="1"/><w:commentReference w:id="4"/></w:r></w:p>`
	p := measureCmt(t, body, cmtBodyTwoThreads, cmtExTwoThreads).Paras
	first, second := p[0].Runs[0].Cmt, p[0].Runs[1].Cmt
	if len(first) != 1 || first[0] != "1" {
		t.Errorf("甲那枚 run 该只归到根串 1，实得 %v", first)
	}
	if len(second) != 1 || second[0] != "3" {
		t.Errorf("乙那枚 run 该由回复 id=4 归回它的根串 3，实得 %v", second)
	}
}

// TestCommentsCoverDedupesByRoot 三枚区间叠在同一处、其中两枚同根时，id 清单按根去重。
//
// 这一格钉的是「相邻去重不够」：区间按起点排，根串 1 夹着根串 2 时次序是 1、2、1，
// 只比前一枚就会留下面包屑式的重复 id，而前端拿 data-cid 做映射会数出两枚同串。
func TestCommentsCoverDedupesByRoot(t *testing.T) {
	cmt := cmtThreadXML("1", "甲作者", "j1", "2016-05-09T16:13:00Z", "AAAAAAAA", "一") +
		cmtThreadXML("2", "乙作者", "j2", "2016-05-09T16:13:00Z", "BBBBBBBB", "二") +
		cmtThreadXML("5", "丙作者", "j3", "2016-05-09T16:13:00Z", "EEEEEEEE", "五")
	ex := cmtExXML("AAAAAAAA", "", "0") + cmtExXML("BBBBBBBB", "", "0") +
		cmtExXML("EEEEEEEE", "AAAAAAAA", "0") // 5 是 1 的回复
	body := `<w:p>` +
		`<w:commentRangeStart w:id="1"/><w:commentRangeStart w:id="2"/><w:commentRangeStart w:id="5"/>` +
		`<w:r><w:t>甲</w:t></w:r>` +
		`<w:commentRangeEnd w:id="5"/><w:commentRangeEnd w:id="2"/><w:commentRangeEnd w:id="1"/>` +
		`<w:r><w:commentReference w:id="1"/></w:r></w:p>`
	p := measureCmt(t, body, cmt, ex).Paras
	if got := strings.Join(p[0].Runs[0].Cmt, ","); got != "1,2" {
		t.Errorf("三枚区间的根去重后该是 1,2（5 归回 1），实得 %q", got)
	}
}

// TestCommentsBubbleOnOpeningPara 气泡挂在**开了区间**的那一段，跨段区间只在首段挂一次。
//
// 判据形状取自参考侧的 line_top（main.rs:2602 那条 v162 修正：锚在高亮行的下沿）；
// 我们这层的最小单位是段，所以「开在哪一段」就是唯一能发出去的位置。
func TestCommentsBubbleOnOpeningPara(t *testing.T) {
	body := cmtPara("1", true, false, "甲") +
		`<w:p><w:r><w:t>乙</w:t></w:r><w:commentRangeEnd w:id="1"/>` +
		`<w:r><w:commentReference w:id="1"/></w:r></w:p>`
	p := measureCmt(t, body, cmtThreadXML("1", "作者", "az", "2016-05-09T16:13:00Z", "AAAAAAAA", "内容"), "").Paras
	if strings.Join(p[0].CmtOpens, ",") != "1" {
		t.Errorf("开锚点所在段该挂这一串，实得 %v", p[0].CmtOpens)
	}
	if len(p[1].CmtOpens) != 0 {
		t.Errorf("跨段的第二段不该再挂一枚气泡（同一条批注出现两遍），实得 %v", p[1].CmtOpens)
	}
	if len(p[1].Runs[0].Cmt) == 0 {
		t.Errorf("跨段区间盖到的第二段仍要带底色（id 清单），实得空")
	}
}

// TestCommentsNoPartIsQuiet 没有批注部件的文档：读数字段全空，且警告里不许出现批注那几句话。
//
// 这一格是「无批注的普通文档一分钱成本都不付、也一个字都不多」的那条承诺。
func TestCommentsNoPartIsQuiet(t *testing.T) {
	lay := measureCmt(t, plainPara("只有一段"), "", "")
	for i, p := range lay.Paras {
		for m, r := range p.Runs {
			if len(r.Cmt) != 0 {
				t.Errorf("p%d.r%d 不该带批注，实得 %v", i, m, r.Cmt)
			}
		}
		if len(p.CmtOpens) != 0 {
			t.Errorf("p%d 不该挂气泡，实得 %v", i, p.CmtOpens)
		}
	}
	if hasNeedle(lay.Warnings, "批注") {
		t.Errorf("没有批注的文档不该说批注：%+v", lay.Warnings)
	}
}

// ──── 线程：作者／分段／已解决／回复 ────

// TestCommentsThreadDoneAndReply 已解决标记与回复各归其位，且回复不进顶层清单。
func TestCommentsThreadDoneAndReply(t *testing.T) {
	body := cmtPara("1", true, true, "甲") + cmtPara("3", true, true, "乙")
	r := renderCmt(t, body, cmtBodyTwoThreads, cmtExTwoThreads)
	if !strings.Contains(r.HTML, `<span class="wp-cmt-done"`) {
		t.Errorf("已解决那一条该画出「已解决」：%s", r.HTML)
	}
	if strings.Count(r.HTML, `class="wp-cmt-done"`) != 1 {
		t.Errorf("未解决那条不该跟着画（应该只 1 枚），实得 %d：%s",
			strings.Count(r.HTML, `class="wp-cmt-done"`), r.HTML)
	}
	if !strings.Contains(r.HTML, `这是回复`) || !strings.Contains(r.HTML, `wp-cmt-reply`) {
		t.Errorf("回复没挂进父串名下：%s", r.HTML)
	}
	// 顶层只画一次：回复既在父串名下、又自己长一枚气泡，就是同一条批注出现两遍。
	if strings.Count(r.HTML, `class="wp-cmt-box"`) != 2 {
		t.Errorf("两串该画两枚气泡（回复不另起），实得 %d：%s",
			strings.Count(r.HTML, `class="wp-cmt-box"`), r.HTML)
	}
}

// TestCommentsWithoutExtPart 没有 commentsExtended 时一切照旧：气泡有、但没有「已解决」。
//
// Word 2016 以前的文件与一部分 WPS 产物就是这个形状——那不是我丢了什么。
func TestCommentsWithoutExtPart(t *testing.T) {
	body := cmtPara("1", true, true, "甲") + cmtPara("3", true, true, "乙")
	r := renderCmt(t, body, cmtBodyTwoThreads, "")
	if strings.Count(r.HTML, `class="wp-cmt-box"`) != 2 {
		t.Errorf("两条批注都该画出气泡，实得 %d：%s",
			strings.Count(r.HTML, `class="wp-cmt-box"`), r.HTML)
	}
	if strings.Contains(r.HTML, `wp-cmt-done`) {
		t.Errorf("扩展部件缺席时不该有已解决：%s", r.HTML)
	}
	// 没有 paraIdParent 就没有父子关系：回复 id=4 这时是一条独立批注，但它没有锚点，
	// 所以既不画气泡也不该把正文引到它——顶层画数是 3 条串、2 枚气泡。
	if strings.Contains(r.HTML, `data-cid="4"`) {
		t.Errorf("没有锚点的独立回复不该画出气泡：%s", r.HTML)
	}
}

// TestCommentsMultiParagraphKeepsParagraphs 批注正文一段一行，空段也占一行。
//
// 实测 pandoc 那份文件里 w:id="2" 就是三段（含一枚空段）：并成一串就把作者的分段抹了。
func TestCommentsMultiParagraphKeepsParagraphs(t *testing.T) {
	body := cmtPara("2", true, true, "甲")
	cmt := cmtThreadXML("2", "作者", "az", "2016-05-09T16:13:00Z", "AAAAAAAA",
		"第一段", "", "第三段")
	r := renderCmt(t, body, cmt, "")
	if strings.Count(r.HTML, `class="wp-cmt-body"`) != 3 {
		t.Errorf("三段落该画三行，实得 %d：%s", strings.Count(r.HTML, `class="wp-cmt-body"`), r.HTML)
	}
	// 空段那行必须是占位符而不是空 span：纯空白行会被浏览器折成零高，作者那次回车就消失了。
	if !strings.Contains(r.HTML, `<span class="wp-cmt-body" style="display:block;margin-top:4pt">&#160;</span>`) {
		t.Errorf("空段没补占位空格：%s", r.HTML)
	}
	if strings.Contains(r.HTML, `&amp;#160;`) {
		t.Errorf("占位符被转义成了字面文本：%s", r.HTML)
	}
}

// TestCommentsNoParagraphStillBubbles 批注一条 w:p 都没有时气泡仍然出现（引到了就该看得见）。
func TestCommentsNoParagraphStillBubbles(t *testing.T) {
	body := cmtPara("1", true, true, "甲")
	r := renderCmt(t, body, `<w:comment w:id="1" w:author="作者" w:date="2016-05-09T16:13:00Z"/>`, "")
	if strings.Count(r.HTML, `class="wp-cmt-box"`) != 1 {
		t.Errorf("没有正文的批注也该画气泡：%s", r.HTML)
	}
}

// TestCommentsDuplicateIDFirstWins 同一枚 id 定义两遍按先出现那条算（与样式表、numbering 同口径）。
func TestCommentsDuplicateIDFirstWins(t *testing.T) {
	body := cmtPara("1", true, true, "甲")
	cmt := cmtThreadXML("1", "先来的", "xl", "2016-05-09T16:13:00Z", "AAAAAAAA", "一") +
		cmtThreadXML("1", "后来的", "hl", "2016-05-09T16:13:00Z", "BBBBBBBB", "二")
	r := renderCmt(t, body, cmt, "")
	if !strings.Contains(r.HTML, `先来的`) || strings.Contains(r.HTML, `后来的`) {
		t.Errorf("重复 id 没按先出现算：%s", r.HTML)
	}
	if strings.Count(r.HTML, `class="wp-cmt-box"`) != 1 {
		t.Errorf("重复 id 不该画出两枚气泡：%s", r.HTML)
	}
}

// ──── 出口：形状、配色、缩写、日期、转义 ────

// TestCommentsHTMLShape 高亮层与气泡层的形状：底色描 run，气泡挂在纸面右缘外 8pt、宽 260pt。
//
// 那两枚数逐字抄参考侧（main.rs:2642 的 rx=doc_w+8、:2647 的 rw=260.0），
// 高度不抄它的 110pt——那是 Slint 量不了内容时的写死值，我们由文字自己撑。
func TestCommentsHTMLShape(t *testing.T) {
	body := cmtPara("1", true, true, "甲")
	r := renderCmt(t, body, cmtThreadXML("1", "John Ronald Reuel Tolkien", "jkr",
		"2016-05-09T16:13:00Z", "AAAAAAAA", "第一段话"), "")
	if !strings.Contains(r.HTML, `<span class="wp-cmt" data-cid="1" style="background-color:#`) {
		t.Errorf("被批注的 run 没描底色：%s", r.HTML)
	}
	box := `<span class="wp-cmt-box" data-cid="1" data-anchor="p:0"`
	if !strings.Contains(r.HTML, box) {
		t.Errorf("气泡没带上锚点归属（前端避让靠它）：%s", r.HTML)
	}
	for _, needle := range []string{"margin-left:8pt", "width:260pt", "left:100%"} {
		if !strings.Contains(r.HTML, needle) {
			t.Errorf("气泡定位少一条腿 %s：%s", needle, r.HTML)
		}
	}
	// 作者名旁边画的是参考侧规则算出的缩写（JR），不是文件里手工缩写的 jkr——
	// 两处各画一套就是「预览与参考不一致而没人报错」。
	if !strings.Contains(r.HTML, `<span class="wp-cmt-avatar"`) || strings.Contains(r.HTML, `>jkr<`) {
		t.Errorf("头像缩写没按参考侧规则画：%s", r.HTML)
	}
	if !strings.Contains(r.HTML, `2016-05-09 16:13 UTC`) {
		t.Errorf("日期没整理成画面形状：%s", r.HTML)
	}
}

// TestCommentsColorByFileOrder 配色档按文件里顶层串的出现次序取模，且高亮与气泡同一档。
//
// 参考侧的 color_idx 出自盘外内核，且明令壳侧不许重算 hash（main.rs:2603-2605）；
// 这里钉得住的是它的语义：一个出处、按串序、高亮与气泡同色。
func TestCommentsColorByFileOrder(t *testing.T) {
	var cmt strings.Builder
	var body strings.Builder
	for i := 0; i < 9; i++ {
		id := string(rune('a' + i)) // a..i，九枚 id
		cmt.WriteString(cmtThreadXML(id, "作者"+id, "zz", "2016-05-09T16:13:00Z",
			"PARA"+id, "内容"+id))
		body.WriteString(cmtPara(id, true, true, "字"+id))
	}
	r := renderCmt(t, body.String(), cmt.String(), "")
	// 前八档各不相同（第九档回到第一档：色板长 8）。
	for i, c := range cmtPalette {
		if !strings.Contains(r.HTML, `background-color:#`+c.Tint) {
			t.Errorf("第 %d 档底色没出现（配色次序被改成了别的尺子？）：%s", i, cmtSnippet(r.HTML))
		}
	}
	if !strings.Contains(r.HTML, `data-cid="i" data-anchor="p:8" style="position:absolute;left:100%;margin-left:8pt;top:0;width:260pt;display:block;text-align:left;border-left:3pt solid #`+
		cmtPalette[0].Line) {
		t.Errorf("第九串没回到第 0 档（取模没生效）：%s", cmtSnippet(r.HTML))
	}
	// 气泡左边线与该串底色必须同档：两处各数一遍就会有一串两色。
	for i, c := range cmtPalette {
		if !strings.Contains(r.HTML, `border-left:3pt solid #`+c.Line) {
			t.Errorf("第 %d 档的线色没出现（高亮与气泡分色了）：%s", i, cmtSnippet(r.HTML))
		}
	}
}

// TestAvatarInitialsReferenceRule 头像缩写的规则逐字对齐参考侧（main.rs:2624-2637）。
func TestAvatarInitialsReferenceRule(t *testing.T) {
	cases := []struct{ in, want string }{
		{"John Ronald Reuel Tolkien", "JR"}, // 分词取首字母、大写、最多两枚
		{"王小明", "王"},                        // 首字符不是 ASCII 字母→就取那一个字符
		{"   ", ""},                         // 空作者→空串
		{"42 号", "4"},                       // 数字打头走「取该字符本身」那一条
		{"ann lee", "AL"},                   // 小写照样抬大写
	}
	for _, c := range cases {
		if got := avatarInitials(c.in); got != c.want {
			t.Errorf("avatarInitials(%q)＝%q，应为 %q", c.in, got, c.want)
		}
	}
}

// TestCmtDateTextNoInventedOffset 日期只做最小整理：换算时区就是替文件编一个它没写的偏移。
func TestCmtDateTextNoInventedOffset(t *testing.T) {
	if got := cmtDateText("2016-05-09T16:13:00Z"); got != "2016-05-09 16:13 UTC" {
		t.Errorf("带 Z 的那条：%q", got)
	}
	if got := cmtDateText("2016-05-09T16:13:00"); got != "2016-05-09 16:13" {
		t.Errorf("不带 Z 的那条不该凭空加 UTC：%q", got)
	}
	for _, s := range []string{"", "junk", "2016-05-09"} {
		if got := cmtDateText(s); got != s {
			t.Errorf("形状不对的日期该原样回：%q → %q", s, got)
		}
	}
}

// TestCommentsEscapesContent 批注里的作者名与正文按属性/文本口径转义，注入串不许裸奔。
func TestCommentsEscapesContent(t *testing.T) {
	body := cmtPara("1", true, true, "甲")
	r := renderCmt(t, body, cmtThreadXML("1", `"><script>x</script>`, "zz",
		"2016-05-09T16:13:00Z", "AAAAAAAA", `尖括号 <b> 与 & 符号`), "")
	if strings.Contains(r.HTML, `<script>`) {
		t.Errorf("作者名里的标签裸奔进了产出：%s", cmtSnippet(r.HTML))
	}
	if !strings.Contains(r.HTML, `尖括号 &lt;b&gt; 与 &amp; 符号`) {
		t.Errorf("正文里的尖括号与 & 没转义：%s", cmtSnippet(r.HTML))
	}
}

// ──── 缺口：三句话各自点名 ────

// TestCommentsMissingThreadWarns 正文引了、部件里没那条：不画气泡，但必须在读数里点名。
//
// 「画一枚空气泡比不画更骗人」是这一格的裁定；句子本身要能被模型看到。
func TestCommentsMissingThreadWarns(t *testing.T) {
	body := cmtPara("7", true, true, "甲")
	lay := measureCmt(t, body, cmtThreadXML("1", "作者", "az", "2016-05-09T16:13:00Z", "AAAAAAAA", "一"), "")
	if !hasNeedle(lay.Warnings, "正文引了批注 7") {
		t.Errorf("缺口那条警告缺席：%+v", lay.Warnings)
	}
	r := renderCmt(t, body, cmtThreadXML("1", "作者", "az", "2016-05-09T16:13:00Z", "AAAAAAAA", "一"), "")
	if strings.Contains(r.HTML, `class="wp-cmt-box"`) {
		t.Errorf("没有内容的那条不该画气泡：%s", cmtSnippet(r.HTML))
	}
	if !strings.Contains(r.HTML, `class="wp-cmt"`) {
		t.Errorf("引到了却没那条时，底色仍该画出（锚点是文件里真写了的）：%s", cmtSnippet(r.HTML))
	}
}

// TestCommentsOpenWithoutEndWarns 只写开锚点：底色描到引用符为止，并说明与 Word 的差别。
func TestCommentsOpenWithoutEndWarns(t *testing.T) {
	body := `<w:p>` +
		`<w:commentRangeStart w:id="1"/><w:r><w:t>甲</w:t></w:r>` +
		`<w:r><w:commentReference w:id="1"/></w:r><w:r><w:t>乙</w:t></w:r></w:p>`
	lay := measureCmt(t, body, cmtThreadXML("1", "作者", "az", "2016-05-09T16:13:00Z", "AAAAAAAA", "一"), "")
	if !hasNeedle(lay.Warnings, "却没写 w:commentRangeEnd") {
		t.Errorf("省略收尾那条缺口没报：%+v", lay.Warnings)
	}
	p := lay.Paras
	if len(p[0].Runs[0].Cmt) == 0 {
		t.Errorf("开锚点之后、引用符之前的 run 仍要有底色")
	}
	if len(p[0].Runs[1].Cmt) != 0 {
		t.Errorf("引用符之后的 run 不该被描上底色（区间退到引用符为止），实得 %v", p[0].Runs[1].Cmt)
	}
}

// TestCommentsUnreadablePartWarns 部件在包里但结构读不出：报部件名，且只报一次。
//
// 这一格钉的是「坏了要说话，但不许把整份预览拖崩」：正文的底色仍来自锚点，与串无关。
func TestCommentsUnreadablePartWarns(t *testing.T) {
	lay, err := NewDocxEngine().Measure(cmtFixtureBroken(t))
	if err != nil {
		t.Fatalf("坏部件不该让整份读侧崩：%v", err)
	}
	if !hasNeedle(lay.Warnings, "结构读不出") {
		t.Errorf("部件坏了那条警告缺席：%+v", lay.Warnings)
	}
	if strings.Count(strings.Join(lay.Warnings, "\n"), "结构读不出") != 1 {
		t.Errorf("同一句缺口话不许报多遍（measureParas 走五趟的那条理由）：%+v", lay.Warnings)
	}
}

// cmtFixtureBroken 一份「批注部件存在但解不出结构」的 docx。
//
// 为什么要另起一处：ooxml.Build 的入参是 map，改一份已落盘的文件做不到，
// 而「部件缺失」与「部件是坏串」走的是两个分支（前者静默、后者必须点名）。
// 那枚 `<>>` 是刻意挑的坏法：Scan 在偏移处解不出元素名就报错，而不是宽容地跳过。
func cmtFixtureBroken(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "broken.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", commentsPartWord}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead + `<Relationships xmlns="` + relsNS + `">` +
			`<Relationship Id="rId1" Type="` + relsNS + `/officeDocument" Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(xmlHead + "<w:document " + wNS + "><w:body>" +
			cmtPara("1", true, true, "甲") + `</w:body></w:document>`),
		commentsPartWord: []byte(xmlHead + `<w:comments ` + wNS + `><>>`),
	}
	if err := ooxml.Build(file, order, parts); err != nil {
		t.Fatalf("装配坏部件夹具失败：%v", err)
	}
	return file
}

// cmtSnippet 失败信息里只留前 1200 字节：一份带九枚气泡的 HTML 全长会把日志埋掉。
func cmtSnippet(html string) string {
	if len(html) <= 1200 {
		return html
	}
	return html[:1200] + "…"
}

// ──── 取路：关系表与缺省文件名 ────

// TestCommentsPartByRelationshipNonStandardPath 部件放在非标准文件名上时，必须靠关系表找到它。
//
// 这一格同时钉住「找批注的那一趟不许抓走扩展那枚部件」：夹具里把两条关系按
// 扩展在前、批注在后的次序写，尾巴只要有一处不精确，threads 就从 commentsExtended.xml 里取，
// 于是解出零条串——画面只是「一条批注都没有」，看不出错的那种坏法。
func TestCommentsPartByRelationshipNonStandardPath(t *testing.T) {
	body := cmtPara("1", true, true, "甲") + cmtPara("3", true, true, "乙")
	file := cmtFixtureAt(t, body, cmtBodyTwoThreads, cmtExTwoThreads,
		"word/myComments.xml", "word/myCommentsExtended.xml")
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if strings.Count(r.HTML, `class="wp-cmt-box"`) != 2 {
		t.Errorf("按关系找到的部件该解出两串（找错部件就是零串），实得 %d：%s",
			strings.Count(r.HTML, `class="wp-cmt-box"`), cmtSnippet(r.HTML))
	}
	if !strings.Contains(r.HTML, `wp-cmt-done`) {
		t.Errorf("扩展部件没被找到（已解决标记全丢）：%s", cmtSnippet(r.HTML))
	}
	if !strings.Contains(r.HTML, `这是回复`) {
		t.Errorf("扩展部件找错，回复关系就断了：%s", cmtSnippet(r.HTML))
	}
}

// TestCommentsPartFallbackWithoutRels 关系表里没写这两条时按 Word 的缺省文件名找
// （手改过的包常没有关系条目，而部件照旧在包里）。
func TestCommentsPartFallbackWithoutRels(t *testing.T) {
	file := filepath.Join(t.TempDir(), "norels.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml",
		commentsPartWord, commentsExPartWord}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead + `<Relationships xmlns="` + relsNS + `">` +
			`<Relationship Id="rId1" Type="` + relsNS + `/officeDocument" Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(xmlHead + `<w:document ` + wNS + ` ` + w14NS + ` ` + w15NS +
			`><w:body>` + cmtPara("1", true, true, "甲") + `</w:body></w:document>`),
		commentsPartWord: []byte(xmlHead + `<w:comments ` + wNS + ` ` + w14NS + `>` +
			cmtThreadXML("1", "作者", "az", "2016-05-09T16:13:00Z", "AAAAAAAA", "内容") + `</w:comments>`),
		commentsExPartWord: []byte(xmlHead + `<w15:commentsEx ` + wNS + ` ` + w15NS + `>` +
			cmtExXML("AAAAAAAA", "", "1") + `</w15:commentsEx>`),
	}
	if err := ooxml.Build(file, order, parts); err != nil {
		t.Fatalf("装配无关系表夹具失败：%v", err)
	}
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if strings.Count(r.HTML, `class="wp-cmt-box"`) != 1 {
		t.Errorf("缺省文件名那条回退没走到：%s", cmtSnippet(r.HTML))
	}
	if !strings.Contains(r.HTML, `wp-cmt-done`) {
		t.Errorf("扩展部件的缺省文件名没走到（已解决丢了）：%s", cmtSnippet(r.HTML))
	}
}

// realCmtFile 上溯到参考项目自带的那批测试文件（不在就明跳，不静默）。
//
// 这份 comments.docx 不是我造的夹具：它的 commentEx 里还挂着一枚 paraId=475FE386 的条目，
// 那在对错的批注名下——真文件才会有这种悬空键，夹具里没有。
func realCmtFile(t *testing.T) (string, bool) {
	t.Helper()
	file := filepath.Join("..", "..", "..", "..", "..",
		"agent", "doc", "pandoc", "test", "docx", "comments.docx")
	if _, err := os.Stat(file); err != nil {
		t.Logf("跳过真机差分（%s 不在盘上：%v）", file, err)
		return "", false
	}
	return file, true
}

// TestCommentsRealCorpus 真机文件上的批注形状必须与独立解出的那份同判。
//
// 期望值出自 python 直接解 XML（ElementTree 走 w:comment / w15:commentEx / 三枚锚点），
// 不是从本仓的 Go 读数里抄的——同一份实现自己给自己出题就永远全绿。
// 逐格对照的形状：
//
//	p0「some text to have a comment 」→ 根串 0
//	p1「a new paragraph.」→ 根串 1（这一串的区间跨到 p2）
//	p2「And so」→ 根串 1（气泡不重挂：开在 p1）
//	p3「more」→ 根串 2；「comment in a comment」→ 根串 3（4 是 3 的回复，归回 3 且去重）
func TestCommentsRealCorpus(t *testing.T) {
	file, ok := realCmtFile(t)
	if !ok {
		return
	}
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("度量真机文件失败：%v", err)
	}
	want := map[string]string{ // 正文里那一枚 run 的文本 → 它该带的 root id
		"some text to have a comment ": "0",
		"a new paragraph.":             "1",
		"And so":                       "1",
		"more":                         "2",
		"comment in a comment":         "3",
	}
	got := map[string]string{}
	opened := map[string]bool{}
	for _, p := range lay.Paras {
		for _, r := range p.Runs {
			if len(r.Cmt) > 0 {
				got[r.Text] = strings.Join(r.Cmt, ",")
			}
		}
		for _, id := range p.CmtOpens {
			opened[id] = true
		}
	}
	for text, id := range want {
		if got[text] != id {
			t.Errorf("run %q 的批注归属应为 %q，实得 %q", text, id, got[text])
		}
	}
	// 夹具退化守卫：want 是按文本索引的，两份文本相同的被批注 run 会在 got 里并成一格，
	// 于是上面那圈循环看着全绿。数目不对就说明这把尺子本身短了。
	if len(got) != len(want) {
		t.Errorf("被批注的 run 数与独立解出的不一致（期望 %d 种文本，实得 %d 种）：%v", len(want), len(got), got)
	}
	// 不该有任何一枚 run 带着回复的原 id（4 必须归回 3）。
	for text, ids := range got {
		if strings.Contains(","+ids+",", ",4,") {
			t.Errorf("run %q 带着回复 id 4 而没归回根串：%q", text, ids)
		}
	}
	for _, id := range []string{"0", "1", "2", "3"} {
		if !opened[id] {
			t.Errorf("根串 %s 该有一段挂气泡，实得清单 %v", id, opened)
		}
	}
	if len(opened) != 4 {
		t.Errorf("只有四枚顶层串该各挂一处气泡，实得 %v", opened)
	}
	// 出口那一侧：五串里只有顶层四枚画气泡；回复挂在父串名下；全文件 done=0 所以没有「已解决」。
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if n := strings.Count(r.HTML, `class="wp-cmt-box"`); n != 4 {
		t.Errorf("真机文件该画 4 枚气泡（回复不另起），实得 %d：%s", n, cmtSnippet(r.HTML))
	}
	if n := strings.Count(r.HTML, `class="wp-cmt-reply"`); n != 1 {
		t.Errorf("真机文件只有一条回复（id=4 挂在 id=3 名下），实得 %d", n)
	}
	if !strings.Contains(r.HTML, "Do something else.") {
		t.Errorf("回复正文没画出来：%s", cmtSnippet(r.HTML))
	}
	if strings.Contains(r.HTML, `class="wp-cmt-done"`) {
		t.Errorf("五条 commentEx 全写 done=0，不该出现「已解决」")
	}
	// 作者 Jesse Rosenthal：参考侧规则画 JR，而不是文件里手工缩写的 jkr。
	if !strings.Contains(r.HTML, `margin-right:4pt">JR</span>`) {
		t.Errorf("头像缩写没按参考侧规则画：%s", cmtSnippet(r.HTML))
	}
	// 多段批注（id=2 的三段）逐段出行，空段占位。
	if n := strings.Count(r.HTML, `<span class="wp-cmt-body"`); n != 6 {
		t.Errorf("四枚顶层串的段落行数应为 1+1+3+1＝6，实得 %d", n)
	}
}

// ──── 补的两格：配色下标与 data-cid 那枚属性（台账 C02/C12/H09 由这两格抓） ────

// TestCommentsColorOrderIgnoresReplies 顶层清单摘掉回复之后才编下标，回复不许占一档。
//
// 为什么另起一格（而不是改 TestCommentsColorByFileOrder）：那一格传的扩展部件是空串，
// 回复在它的世界里根本不存在，于是「顶层清单有没有摘掉回复」与「root 的恒等映射在不在」
// 两件事都量不出来——变异台账里那两格（C02 删 st.root[id]=id、C12 顶层不摘回复）全绿跑过。
// st.order 唯一的消费者就是配色下标，所以这一格只量下标：文件序是 1（根）、2（1 的回复）、
// 3（根），正确形状下第三串该落第 1 档；回复占了档就落第 2 档，顶层清单被清空就全落第 0 档。
func TestCommentsColorOrderIgnoresReplies(t *testing.T) {
	body := cmtPara("1", true, true, "甲") + cmtPara("3", true, true, "乙")
	cmt := cmtThreadXML("1", "作者一", "a1", "2016-05-09T16:13:00Z", "AAAAAAAA", "一") +
		cmtThreadXML("2", "作者二", "a2", "2016-05-09T16:13:00Z", "BBBBBBBB", "二") +
		cmtThreadXML("3", "作者三", "a3", "2016-05-09T16:13:00Z", "CCCCCCCC", "三")
	ex := cmtExXML("AAAAAAAA", "", "0") + cmtExXML("BBBBBBBB", "AAAAAAAA", "0") +
		cmtExXML("CCCCCCCC", "", "0")
	r := renderCmt(t, body, cmt, ex)
	// 两枚气泡（1 与 3；回复 2 只在 1 名下画一次）各占一档：数线色比数整串稳。
	got := map[string]int{}
	for _, c := range cmtPalette {
		got[c.Line] = strings.Count(r.HTML, "border-left:3pt solid #"+c.Line)
	}
	if got[cmtPalette[0].Line] != 1 || got[cmtPalette[1].Line] != 1 {
		t.Errorf("两串该各占第 0 与第 1 档（回复不占档），实得第 0 档 %d 枚、第 1 档 %d 枚：%s",
			got[cmtPalette[0].Line], got[cmtPalette[1].Line], cmtSnippet(r.HTML))
	}
}

// TestCommentsHighlightCarriesBothRoots 一枚 run 被两串同时盖住时，data-cid 上是空格分隔的两枚。
//
// 台账 H09 那格把发射点的 Join(" ") 改成 Join(",")，切片侧的用例全绿——因为测试自己
// strings.Join(读数, ",") 比的是**切片**，属性那份没人问过。而 data-cid 是发给页面与模型的
// 那份事实（「哪几串盖住了这里」全写在它上面），分隔符是跨语言契约，只能按发射的形状量。
func TestCommentsHighlightCarriesBothRoots(t *testing.T) {
	cmt := cmtThreadXML("1", "甲作者", "j1", "2016-05-09T16:13:00Z", "AAAAAAAA", "一") +
		cmtThreadXML("2", "乙作者", "j2", "2016-05-09T16:13:00Z", "BBBBBBBB", "二") +
		cmtThreadXML("5", "丙作者", "j3", "2016-05-09T16:13:00Z", "EEEEEEEE", "五")
	ex := cmtExXML("AAAAAAAA", "", "0") + cmtExXML("BBBBBBBB", "", "0") +
		cmtExXML("EEEEEEEE", "AAAAAAAA", "0") // 5 是 1 的回复
	body := `<w:p>` +
		`<w:commentRangeStart w:id="1"/><w:commentRangeStart w:id="2"/><w:commentRangeStart w:id="5"/>` +
		`<w:r><w:t>甲</w:t></w:r>` +
		`<w:commentRangeEnd w:id="5"/><w:commentRangeEnd w:id="2"/><w:commentRangeEnd w:id="1"/>` +
		`<w:r><w:commentReference w:id="1"/></w:r></w:p>`
	r := renderCmt(t, body, cmt, ex)
	if !strings.Contains(r.HTML, `<span class="wp-cmt" data-cid="1 2" style="background-color:#`) {
		t.Errorf("两串同处的 data-cid 没写成空格分隔的「1 2」（5 已归回 1）：%s", cmtSnippet(r.HTML))
	}
}

// realCmtPath 上溯到参考语料里的一份真机文件（不在就明跳，与 realCmtFile 同一口径）。
func realCmtPath(t *testing.T, name string) (string, bool) {
	t.Helper()
	file := filepath.Join("..", "..", "..", "..", "..",
		"agent", "doc", "pandoc", "test", "docx", name)
	if _, err := os.Stat(file); err != nil {
		t.Logf("跳过真机形状（%s 不在盘上：%v）", file, err)
		return "", false
	}
	return file, true
}

// TestCommentsRealCorpusShapes 盘上五份带批注的真机文件＋一份空部件，逐份点名气泡枚数与警告条数。
//
// 期望值出自独立解出的那本账（`python scratch/cmtdoc/probe_corpus.py`，ElementTree 走
// w:comment / w15:commentEx / 三枚锚点，与本仓 Go 一行代码不共用），不是从 Go 读数里抄的。
// 为什么这一格值得单独存在：上面那条 TestCommentsRealCorpus 只钉了 comments.docx 一份，
// 而盘上的真机形状一共五种，其中三种是**我们那三句缺口话之外的形状**——
// ①扩展部件整个缺席（golden/comments.docx：回复关系没有落处，id 4 就自成一串、自成一枚气泡）；
// ②w:id 不从 0 起且 w:date 为空串（track_changes_scrubbed_metadata.docx：那一枚只写着 id="3"，
//
//	日期字段一个字都没有——空串必须原样画成「没有日期」，不许补一个今天的）；
//
// ③comments.xml 在包里但一条批注都没有（本机 43 份 pandoc golden 文件是这一形，取一份当代表）：
//
//	这一形必须**静默**，画一枚气泡或报一句警告都是替文件编内容。
func TestCommentsRealCorpusShapes(t *testing.T) {
	cases := []struct {
		name    string
		bubbles int  // 纸面上的气泡枚数＝顶层串里真被锚点指到的那些
		warn    bool // 批注族的那三句话有没有出现
		done    bool // 「已解决」那一位有没有显形
		why     string
	}{
		{"comments.docx", 4, false, false, "五枚 w:comment、id 4 是 id 3 的回复：顶层只剩四串，四枚气泡"},
		{"comments_warning.docx", 1, false, false, "一串两段正文，扩展部件在但没写 done"},
		{"golden/comments.docx", 5, false, false, "没有 commentsExtended：回复关系无处可认，id 4 自成一串"},
		{"golden/track_changes_scrubbed_metadata.docx", 1, false, false, "id 从 3 起、date 与 initials 都是空串"},
		{"track_changes_scrubbed_metadata.docx", 1, false, false, "同一份的带 initials 版本"},
		{"golden/notes.docx", 0, false, false, "comments.xml 在包里但是空的：一句警告都不许报"},
	}
	for _, c := range cases {
		file, ok := realCmtPath(t, c.name)
		if !ok {
			continue
		}
		r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
		if err != nil {
			t.Fatalf("%s 渲染失败：%v", c.name, err)
		}
		lay, err := NewDocxEngine().Measure(file)
		if err != nil {
			t.Fatalf("%s 度量失败：%v", c.name, err)
		}
		if n := strings.Count(r.HTML, `class="wp-cmt-box"`); n != c.bubbles {
			t.Errorf("%s 的气泡 %d 枚，期望 %d（%s）", c.name, n, c.bubbles, c.why)
		}
		got := ""
		for _, w := range lay.Warnings {
			if strings.Contains(w, "批注") || strings.Contains(w, "commentRange") {
				got += w + "\n"
			}
		}
		if (got != "") != c.warn {
			t.Errorf("%s 的批注族警告不该出现（%s），实得：%s", c.name, c.why, got)
		}
		if strings.Contains(r.HTML, `wp-cmt-done`) != c.done {
			t.Errorf("%s 的「已解决」显形与独立解出的那份不一致（期望 %v）", c.name, c.done)
		}
	}
}
