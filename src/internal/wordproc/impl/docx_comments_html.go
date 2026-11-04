package impl

// 批注的出口那一路：把 comments.xml 的讨论串画成纸面右侧的一枚气泡，
// 并把被它盖住的 run 描上底色。
//
// 为什么几何写在 Go、而最终 y 由前端定：参考项目也是这一分工——它的内核给行顶/行底
// （crates/doc-core/src/session.rs:3274 take_comment_hits_json 那份 line_top_pt/line_bottom_pt），
// 壳拿去排气泡与避让（crates/slint-shell/src/main.rs:2582-2693）。我们没有内核，
// 「行在哪」这件事只有浏览器量得出（与行网格、翻页、制表位同一族既有裁定），
// 所以 Go 只把不依赖字体的那份事实发出去：左右位置、宽度、内容、配色、锚点归属。

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// 画面上这几枚数是参考侧写死的，逐个点名抄：
//
//	· 气泡离纸面右缘 8pt —— main.rs:2642 `rx: (doc_w + 8.0)`
//	· 气泡宽 260pt       —— main.rs:2647 `rw: 260.0`（v159 加宽的那一枚）
//	· 气泡之间的最小间距 8pt —— main.rs:2684 `BUBBLE_GAP_PT`（这条归前端避让用，Go 侧不发）
//
// 高度**不抄**参考侧那个 110pt：它是 Slint 量不了内容时才用的写死值（那边注释自己承认
// 「估算高度，不追求与 Slint 端一致」，main.rs:2658-2663），而我们的气泡长高由页面里的
// 文字自己撑——写死就会把长批注截断，那是看得见的丢内容。
const (
	cmtGapRightPt = 8.0
	cmtWidthPt    = 260.0
)

// cmtColor 一档批注配色：Line 是气泡左边线与头像底色（要够深才压得住白字），
// Tint 是被批注文字的底色（要够淡才不抢正文）。
type cmtColor struct {
	Line string // RRGGBB，不带 #
	Tint string
}

// cmtPalette 八档色板，档位由**文件里的出现次序**决定（见 commentStore.colorOf）。
//
// 参考侧那一枚 color_idx 出自盘外内核，且明令壳侧不许重算 hash
// （main.rs:2603-2605：「color_idx 来自 roe 内核…直接复用，不在 Slint 端重新计算 hash，
// 保证与 roe 侧高亮色一一对应」）。我们能钉住的是它的**语义**：一个出处、按串序、
// 高亮与气泡同色。具体色值取 Word 批注默认色板的同族色，不是从它那里抄的数——这条如实记在实现文档里。
var cmtPalette = []cmtColor{
	{Line: "8E44AD", Tint: "F3E8FA"},
	{Line: "2471A3", Tint: "E8F1F8"},
	{Line: "1E8449", Tint: "E9F7EF"},
	{Line: "B9770E", Tint: "FCF3E3"},
	{Line: "A93226", Tint: "FBEEE9"},
	{Line: "2E86C1", Tint: "EAF2F8"},
	{Line: "6C3483", Tint: "F4ECF7"},
	{Line: "117A65", Tint: "E8F6F3"},
}

// colorOf 一枚批注（root id）的配色档：顶层次序取模。
//
// 为什么不用作者名 hash：同一作者的两串相邻批注会被 hash 撞成同一档（分不开），
// 而文件序是现成的、稳定的、且与画气泡那份 order 同一出处。回复不另起一档（沿用父串）。
func (st *commentStore) colorOf(id string) cmtColor {
	i := 0
	if st != nil {
		i = st.pos[id]
	}
	return cmtPalette[i%len(cmtPalette)]
}

// indexRoots 给顶层清单上的每一串按出现次序编号（配色与画序共用这一份下标）。
//
// 必须在 linkThreads 把回复从顶层摘掉之后再编：那里数一次、这里数一次，
// 两处都数「第几串」就是两把尺子，而配色与气泡次序会分叉。
func (st *commentStore) indexRoots() {
	st.pos = map[string]int{}
	for i, th := range st.order {
		st.pos[th.ID] = i
	}
}

// cmtHighlightHTML 一枚 run 的批注底色层。
//
// 一枚 run 可以同时被几串盖住（重叠批注在 Word 里是真有的）：底色只描**第一枚**的色，
// 因为 CSS 的 background-color 只有一层，画两层就是替文件编一个它没写的合成色。
// 「哪几串盖住了这里」在 data-cid 上全写着，前端与读数拿得到完整清单。
func cmtHighlightHTML(ids []string, body string, c cmtColor) string {
	if body == "" || len(ids) == 0 {
		return body
	}
	return `<span class="wp-cmt" data-cid="` + wml.EscapeAttr(strings.Join(ids, " ")) +
		`" style="background-color:#` + c.Tint + `">` + body + `</span>`
}

// cmtBubbleHTML 一枚气泡（含它名下每一条回复）。anchor 是这一段自己的锚点串（p:N），
// 递给前端避让那一趟：它要按「哪一段的哪条线」算 y。
//
// 里面只用 span：宿主是 <p>，HTML5 解析器一见 <div>/<p> 就把 <p> 关掉，
// 那样气泡掉到段落外面、翻页时就不再跟着正文走——而错位在纸面上只是「气泡偏了一点」，
// 没有一条报错会来拦。
func cmtBubbleHTML(th *commentThread, c cmtColor, anchor string) string {
	if th == nil {
		return ""
	}
	var b strings.Builder
	// 定位：left:100% 对的是纸面（.wp-sec 有 position:relative，实测 20-doc-layout.css:35）的
	// 右缘，再让出 8pt——与参考侧 rx=doc_w+8 同一枚数。top 由前端避让那趟写。
	fmt.Fprintf(&b, `<span class="wp-cmt-box" data-cid="%s" data-anchor="%s" style="position:absolute;`+
		`left:100%%;margin-left:%s;top:0;width:%s;display:block;text-align:left;`+
		`border-left:3pt solid #%s;background:#FFFFFF;border-radius:2pt;`+
		`padding:8pt;font-size:9pt;line-height:1.35;color:#2C2C2C;`+
		`box-shadow:0 1pt 3pt rgba(0,0,0,.16);z-index:3">`,
		wml.EscapeAttr(th.ID), wml.EscapeAttr(anchor), ptText(cmtGapRightPt), ptText(cmtWidthPt), c.Line)
	// 头部那一行：头像（缩写＋该档底色）、作者、「已解决」、日期。
	fmt.Fprintf(&b, `<span class="wp-cmt-head" style="display:block;white-space:nowrap;overflow:hidden">`+
		`<span class="wp-cmt-avatar" style="display:inline-block;width:16pt;height:16pt;line-height:16pt;`+
		`text-align:center;border-radius:8pt;background:#%s;color:#FFFFFF;font-weight:bold;`+
		`vertical-align:middle;margin-right:4pt">%s</span>`,
		c.Line, wml.EscapeAttr(avatarInitials(th.Author)))
	fmt.Fprintf(&b, `<span class="wp-cmt-author" style="font-weight:bold;vertical-align:middle">%s</span>`,
		wml.EscapeAttr(th.Author))
	if th.Done {
		b.WriteString(`<span class="wp-cmt-done" style="margin-left:4pt;color:#7A7A7A">已解决</span>`)
	}
	fmt.Fprintf(&b, `<span class="wp-cmt-date" style="margin-left:4pt;color:#7A7A7A">%s</span></span>`,
		wml.EscapeAttr(cmtDateText(th.Date)))
	// 正文：一段一行，空段也占一行（那是作者在批注里敲的回车）。
	for _, p := range cmtParasFor(th) {
		fmt.Fprintf(&b, `<span class="wp-cmt-body" style="display:block;margin-top:4pt">%s</span>`,
			cmtTextHTML(p))
	}
	// 回复：参考侧的形状是「一条回复一块，作者+日期+正文」（main.rs:2612-2619 那圈 CommentReply）。
	for i := range th.Replies {
		r := &th.Replies[i]
		fmt.Fprintf(&b, `<span class="wp-cmt-reply" data-cid="%s" style="display:block;margin-top:4pt;`+
			`border-top:1px solid #EAEAEA;padding-top:4pt">`+
			`<span class="wp-cmt-author" style="font-weight:bold">%s</span>`+
			`<span class="wp-cmt-date" style="margin-left:4pt;color:#7A7A7A">%s</span>`,
			wml.EscapeAttr(r.ID), wml.EscapeAttr(r.Author), wml.EscapeAttr(cmtDateText(r.Date)))
		for _, rp := range cmtParasFor(r) {
			fmt.Fprintf(&b, `<span style="display:block">%s</span>`, cmtTextHTML(rp))
		}
		b.WriteString(`</span>`)
	}
	b.WriteString(`</span>`)
	return b.String()
}

// cmtTextHTML 一段批注正文：空白段补一枚不换行空格占位（与正文空段同一条理由——
// 纯空白会被浏览器折成零高的行，作者敲的那次回车就在画面上消失），
// 其余按文本转义。**不**转义那个占位：转义会把 &#160; 变成字面文本。
func cmtTextHTML(s string) string {
	if strings.TrimSpace(s) == "" {
		return "&#160;"
	}
	return wml.EscapeAttr(s)
}

// cmtParasFor 一串的段落清单：有段就逐段；一条段都没有（批注里没有 w:p）时给一个空串，
// 让气泡仍然出现——引到了就该看得见「这里有一条批注，只是没有内容」。
func cmtParasFor(th *commentThread) []string {
	if th == nil {
		return nil
	}
	if len(th.Paras) == 0 {
		return []string{""}
	}
	return th.Paras
}

// cmtDateText 批注日期在画面上的样子。文件里写的是 w:date（ECMA-376 的 dateTime，
// 实测形如 2016-05-09T16:13:00Z）；参考侧原样把那个串显示出去（main.rs:2652 那枚 date
// 没有再格式化）。这里只做最小整理：把 T 换成空格、截到分、Z 明写成 UTC——
// 把 Z 换算成本地时区就是替文件编一个它没写的偏移。
func cmtDateText(s string) string {
	if len(s) < 16 || s[10] != 'T' {
		return s
	}
	out := s[:10] + " " + s[11:16]
	if strings.HasSuffix(s, "Z") {
		out += " UTC"
	}
	return out
}

// cmtWarnTexts 批注这一族的三句话（由 measureWithDoc 打印，一处出处，读数与预览同拿）。
//
// 为什么不在 measureParas 里报：那条路被正文、页眉、页脚、模板页型各走一遍，
// 同一句话会在一份文档的警告里出现四遍，而警告是要进模型上下文的。
func (st *commentStore) cmtWarnTexts() []string {
	if st == nil {
		return nil
	}
	var out []string
	if st.Unreadable != "" {
		out = append(out, fmt.Sprintf("%s 在包里但结构读不出：这一份的批注文字全部画不出来，"+
			"纸面上只留被批注的底色，不留气泡。", st.Unreadable))
	}
	if len(st.MissingRefs) > 0 {
		out = append(out, fmt.Sprintf("正文引了批注 %s，但批注部件里没有那几条（部件缺失、或 id 对不上）："+
			"这些位置不画气泡——画一枚空气泡比不画更骗人。", strings.Join(st.MissingRefs, "、")))
	}
	if len(st.OpenWithoutEnd) > 0 {
		out = append(out, fmt.Sprintf("批注 %s 写了 w:commentRangeStart 却没写 w:commentRangeEnd："+
			"底色描到那枚引用符为止。Word 在这种情况下描的是「从这里到段尾」，两处宽度会差一点。",
			strings.Join(st.OpenWithoutEnd, "、")))
	}
	return out
}
