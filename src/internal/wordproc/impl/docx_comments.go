package impl

// 批注（comment）读侧：word/comments.xml 里的讨论串，与正文里那三枚锚点元素。
//
// 这一族在参考项目里是**具名读函数**（不是照抄界面、更不是我自己发挥的）：
// crates/doc-core/src/session.rs:3260 get_comment_threads_json、:3274 take_comment_hits_json，
// 两者的形状写在同文件 :3249-3254 的模块注释里——threads 给「全文档所有批注讨论串
// （root+replies）」的 author/date/text/done，hits 给「最近一次 render_writer_viewport 里可见」的
// 锚点坐标，**两边用 comment_id 关联，由界面侧自己拼装**（拼的那一段在
// crates/slint-shell/src/main.rs:2533-2657）。
//
// 这里就按那个分法做两层：串的正文与作者住在这里，「哪几枚 range 盖住了这一枚 run」
// 也在这里现算；界面侧（docx_html.go 的气泡）只拿 id 来问这一份，不在前端重数一遍——
// 前端一旦自己数，同一份文件在预览里和在读数里就不是同一个批注了。

import (
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

const (
	// 关系类型的尾巴，比对是 HasSuffix(类型的 URI, 这一枚)，所以那个前导斜杠把边界钉在
	// **最后一段路径**上。两趟查找各认自己的段名：标准那枚是 comments
	//（http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments）、
	// 微软扩展那枚是 commentsExtended
	//（http://schemas.microsoft.com/office/2011/relationships/commentsExtended，域名与年份都不同），
	// 于是 "/comments" 只命中前者、"/commentsExtended" 只命中后者。
	// 真正会坏的是把扩展那一枚常量写成 "/comments"：找扩展的那一趟就会拿回 comments.xml，
	// 里面没有 w15:commentEx，done 与层级全丢，而页面上只是「每条批注都显示成未处理」——
	// 看不出错的那种坏法。这两个常量的封闭性由 docx_comments_fence_test.go 逐枚点名。
	relTailComments    = "/comments"
	relTailCommentsExt = "/commentsExtended"
	// 关系表缺席时的缺省路径（Word 自己写死的那两个名字）。
	commentsPartWord   = "word/comments.xml"
	commentsExPartWord = "word/commentsExtended.xml"
)

// commentThread 一枚批注（root 与 reply 同一种形状；reply 另挂进父串的 Replies）。
//
// 字段与参考侧 threads JSON 逐一对得上（main.rs:2542-2554 取的就是
// id/author/date/text/done 加 replies[].author/date/text）。多带一枚 Initials 是因为
// 文件里确实写着 w:initials；画气泡用的不是它（见 avatarInitials 那一条理由）。
type commentThread struct {
	ID       string
	Author   string
	Initials string
	Date     string
	Done     bool
	// Paras 批注正文的每一段（该枚 w:comment 名下每个 w:p 一段）。
	// 为什么不并成一整串：实测 pandoc 的 comments.docx 里 w:id="2" 就是三段
	// （「This one has multiple paragraphs.」/空段/「See?」），并起来就把作者的分段抹了；
	// 参考侧的 JSON 只有一个 text 字段——那是内核并的，界面无从还原分段。
	Paras []string
	// ParaID 该批注**第一个** w:p 的 w14:paraId。commentsExtended 拿它当关联键，
	// 不是拿 w:id（实测：回复那条 w:id="4" 写的是 paraIdParent="2596C45C"，
	// 而 2596C45C 正是 w:id="3" 首个 w:p 的 paraId）。
	ParaID  string
	Replies []commentThread
}

// commentRange 一枚批注在正文里占的那段字节区间（由锚点元素配对而成）。
type commentRange struct {
	ID   string
	From int64 // w:commentRangeStart 的起点
	To   int64 // 区间的右端（开区间口径）：收尾在、取它的 End；收尾缺失退成引用符那枚偏移
	Open int64 // 开锚点的起点：气泡挂在这一枚偏移所在的段之后
	// HasEnd 文件里写了 w:commentRangeEnd。没有它时 Word 画的仍是「从这里到段尾」，
	// 我们不能把区间收成零宽（那样高亮就整段消失），所以这条要单独记一笔进缺口。
	HasEnd bool
}

// commentStore 一个 part 的批注读数：串、区间、以及这一趟没解开的三处缺口。
//
// 缺口的话只在 measureWithDoc 打印一次（见那三枚字段）：measureParas 被五条路各调一次
// （正文、页眉页脚两趟、模板页型两趟），在那里报就会同一句话报五遍。
type commentStore struct {
	byID  map[string]*commentThread
	order []*commentThread // 文件出现次序，且只含 root（回复只出现在父串名下，画一次）
	// root 把任意 id 归到它的 root id（root 自己是恒等）。参考侧那一步就叫这个名字
	// （main.rs:2583-2597：「回复与父批注同锚点，命中里会出现回复 id；映射回根 id 并按根去重」）。
	root   map[string]string
	ranges []commentRange // 按 From 升序
	// pos 顶层（root）串的下标：配色档位与画序共用这一份，两处各数一遍就会有一串两色。
	pos map[string]int

	// MissingRefs 正文引到了、部件里没有那条批注的 id（「引到了但没内容」的那一类）。
	MissingRefs []string
	// Unreadable 批注部件在包里但结构读不出（空＝没有这一回事）。
	Unreadable string
	// OpenWithoutEnd 写了开锚点却没写收尾的 id：区间退成「到引用符为止」，
	// Word 在这种情况下画的宽度与我们不同，得让人看得见这是近似。
	OpenWithoutEnd []string
}

// partNameByRelTail 按关系类型的**整段尾巴**找部件名，找不到再认 Word 的缺省路径。
//
// 这一条与 numberingPartName 同形而不共用：那一条是批次 43 台账里钉住的共用出口，
// 把尾巴改成参数就得重跑那本 23 格；而两处各自 15 行的代价，是「后缀判据是不是精确」
// 这一条只在这里成立。真出现第三家时再合，那时合的判据要一起带过来。
func partNameByRelTail(a *ooxml.Archive, docPart, tail, fallback string) (string, bool) {
	if relRaw, ok := a.Data(ooxml.RelPartPath(docPart)); ok {
		want := ooxml.PartDir(docPart)
		for _, r := range ooxml.ParseRels(relRaw) {
			if !strings.HasSuffix(r.Type, tail) || r.Mode == "External" {
				continue
			}
			if p := ooxml.RelPart(want, r.Target); a.Has(p) {
				return p, true
			}
		}
	}
	if a.Has(fallback) {
		return fallback, true
	}
	return "", false
}

// comments 惰性取本 part 的批注读数：一次预览里正文与页眉页脚各读一趟，同一枚部件只解一遍。
func (d *document) comments() *commentStore {
	if d.cmtOnce {
		return d.cmt
	}
	d.cmtOnce = true
	d.cmt = readComments(d)
	return d.cmt
}

// readComments 解析批注部件与扩展部件，再扫本 part 的锚点。
//
// 「没有批注」的三种形状都返回可用对象（nil 永远不该出现）：包里没部件、
// 有部件但一条 comment 都没有、有 comment 但正文一枚锚点都不指——三者画面相同、
// 缺口话不同，调用方只问方法不问对象是不是空。
func readComments(d *document) *commentStore {
	st := &commentStore{byID: map[string]*commentThread{}, root: map[string]string{}}
	if name, ok := commentsPartName(d); ok {
		if nd, err := loadPart(d.a, name); err == nil && nd != nil {
			st.loadThreads(nd)
		} else {
			st.Unreadable = name
		}
	}
	st.linkThreads(d)
	st.scanAnchors(d)
	st.indexRoots()
	return st
}

// commentsPartName 找批注部件（word/comments.xml）。
func commentsPartName(d *document) (string, bool) {
	return partNameByRelTail(d.a, d.part, relTailComments, commentsPartWord)
}

// loadThreads 解析 comments.xml：每枚 w:comment 一条串，正文按段取。
//
// 「谁是回复」不在这里判——关联键是 paraId，住在另一枚部件里（见 linkThreads）。
func (st *commentStore) loadThreads(nd *document) {
	root := wml.RootOf(nd.elems, nd.index, "comments")
	if root == nil {
		return
	}
	for _, c := range root.Children {
		if c.Local != "comment" {
			continue
		}
		a := wml.AttrsOf(nd.raw, c.Element)
		id := a.Get("id")
		if id == "" {
			continue // 没有 id 的那条谁也引用不到它，等同于文件里没这条批注
		}
		if _, dup := st.byID[id]; dup {
			continue // 同一枚 id 定义两遍：按先出现的那条算，与样式表、numbering 同一口径
		}
		th := &commentThread{
			ID:       id,
			Author:   a.Get("author"),
			Initials: a.Get("initials"),
			Date:     a.Get("date"),
		}
		for _, pc := range c.Children {
			if pc.Local != "p" {
				continue
			}
			var b strings.Builder
			// 文字取该 part 自己的 run 序列，与正文同一把尺子（ooxml.RunsInSpan）：
			// 批注里可以有删改、域、超链接，这里的口径就是「段区间里每个 w:t 的文本」。
			for _, tr := range ooxml.RunsInSpan(nd.runs, pc.Element.Start, pc.Element.End) {
				b.WriteString(tr.Text)
			}
			th.Paras = append(th.Paras, b.String())
			if th.ParaID == "" {
				// 只认第一个 w:p 的 paraId：Word 的 commentEx 就是这么挂的（实测见 ParaID 那条注释）。
				th.ParaID = wml.AttrsOf(nd.raw, pc.Element).Get("paraId")
			}
		}
		st.byID[id] = th
		st.order = append(st.order, th)
		st.root[id] = id
	}
}

// linkThreads 用 commentsExtended.xml 叠上「已解决」并把回复挂到父串名下。
//
// 部件缺席就不叠：Word 2016 以前的文件没有这枚部件，WPS 的一部分产物也没有。
// 那不是我丢了什么——「已解决」与父子关系这两个事实本来不在文件里。
func (st *commentStore) linkThreads(d *document) {
	name, ok := partNameByRelTail(d.a, d.part, relTailCommentsExt, commentsExPartWord)
	if !ok {
		return
	}
	nd, err := loadPart(d.a, name)
	if err != nil || nd == nil {
		return
	}
	root := wml.RootOf(nd.elems, nd.index, "commentsEx")
	if root == nil {
		return
	}
	byPara := map[string]*commentThread{}
	for _, th := range st.order {
		if th.ParaID != "" {
			byPara[th.ParaID] = th
		}
	}
	// 两轮：先落 done（每条各自认自己），再挂回复（要父串已经认全）。
	type edge struct{ child, parent *commentThread }
	var edges []edge
	for _, c := range root.Children {
		if c.Local != "commentEx" {
			continue
		}
		a := wml.AttrsOf(nd.raw, c.Element)
		th := byPara[a.Get("paraId")]
		if th == nil {
			continue // paraId 对不上任何批注（或那条批注的首段没有 w14:paraId）：这一条无所附
		}
		th.Done = truthy15(a.Get("done"))
		if p := a.Get("paraIdParent"); p != "" {
			if par := byPara[p]; par != nil && par != th {
				edges = append(edges, edge{th, par})
			}
		}
	}
	for _, e := range edges {
		// 链要走到最顶：Word 允许「回复的回复」，而参考侧的 JSON 只有一层 root+replies
		// （main.rs:2547 起的 replies 里不再套 replies）。所以多层在这里拍平到根，
		// 次序按文件出现序——与参考侧那一份「一层、按出现序」的形状对齐。
		par := e.parent
		for {
			up := st.root[par.ID]
			if up == "" || up == par.ID {
				break
			}
			par = st.byID[up]
			if par == nil {
				break
			}
		}
		par.Replies = append(par.Replies, *e.child)
		st.root[e.child.ID] = par.ID
	}
	// 顶层清单只留 root：回复只在父串名下画一次（两处都画就是同一条批注出现两遍）。
	roots := st.order[:0]
	for _, th := range st.order {
		if st.root[th.ID] == th.ID {
			roots = append(roots, th)
		}
	}
	st.order = roots
}

// truthy15 认 w15:done 那一族取值。"1"/"true"＝已解决；"0"/"false"/没写＝未解决
// （实测 pandoc 那份 comments.docx 五条全写 done="0"，Word 解决后把它改成 "1"）。
func truthy15(v string) bool {
	return v == "1" || v == "true"
}

// scanAnchors 扫本 part 的三枚锚点，配成区间并按起点排序。
//
// 三枚元素的分工（ECMA-376 §17.13.5）：w:commentRangeStart 与 w:commentRangeEnd 夹出
// 「哪几枚 run 被批注」，w:commentReference 是那枚小标记（住在它自己的 run 里）。
// 前两枚直接住在 w:p 名下（不是 w:r 里），可以出现在一段的最前或最后，
// 所以区间按**字节偏移**比、不按「第几个 run」比——与 tabMarksIn 同一口径。
func (st *commentStore) scanAnchors(d *document) {
	type pen struct {
		from int64
		to   int64
		end  bool
	}
	pens := map[string]*pen{}
	refs := map[string]int64{}
	for _, e := range d.elems {
		a := wml.AttrsOf(d.raw, e)
		id := a.Get("id")
		if id == "" {
			continue
		}
		switch e.Local {
		case "commentRangeStart":
			if _, dup := pens[id]; !dup {
				pens[id] = &pen{from: e.Start} // 同一枚 id 开两次按第一次算（与 byID 的去重同口径）
			}
		case "commentRangeEnd":
			if p := pens[id]; p != nil && !p.end {
				p.to = e.End
				p.end = true
			}
		case "commentReference":
			if _, dup := refs[id]; !dup {
				refs[id] = e.Start
			}
		}
	}
	for id, p := range pens {
		r := commentRange{ID: id, From: p.from, Open: p.from, HasEnd: p.end}
		switch {
		case p.end:
			r.To = p.to
		case refs[id] > p.from:
			r.To = refs[id] // 没写收尾：退到那枚引用符为止（Word 的省略写法仍是有效批注）
			st.OpenWithoutEnd = append(st.OpenWithoutEnd, id)
		default:
			r.To = p.from // 连引用符都没有或在它之后：区间收成零宽，只画锚点、不画高亮
			st.OpenWithoutEnd = append(st.OpenWithoutEnd, id)
		}
		st.ranges = append(st.ranges, r)
	}
	sort.SliceStable(st.ranges, func(i, j int) bool { return st.ranges[i].From < st.ranges[j].From })
	sort.Strings(st.OpenWithoutEnd)
	seen := map[string]bool{}
	for _, r := range st.ranges {
		if st.byID[r.ID] == nil && !seen[r.ID] {
			seen[r.ID] = true
			st.MissingRefs = append(st.MissingRefs, r.ID)
		}
	}
	sort.Strings(st.MissingRefs)
}

// covering 某枚 run 的起点被哪几枚批注盖住，回**root id**（按区间起点次序，去重）。
//
// 逐枚比是 O(区间数)：真实文档的批注是几十枚这个量级；「没有批注」时 len(ranges)==0，
// 一次比较都不做——这条链不给普通文档加成本。
func (st *commentStore) covering(at int64) []string {
	if st == nil || len(st.ranges) == 0 {
		return nil
	}
	var out []string
	// 按根去重（参考侧同一条：main.rs:2583-2597「映射回根 id 并按根去重」）。
	// 只去相邻重复不够：区间按起点排，root 1 / root 2 / root 1 三枚叠在同一处时
	// 相邻判据放过最后一枚，data-cid 上就写着「1 2 1」——前端拿它做映射会数出两枚同串。
	seen := map[string]bool{}
	for _, r := range st.ranges {
		if r.From > at {
			break // 区间按 From 升序，后面更不可能盖住这里
		}
		if at < r.To {
			rid := st.root[r.ID]
			if rid == "" {
				rid = r.ID
			}
			if !seen[rid] {
				seen[rid] = true
				out = append(out, rid)
			}
		}
	}
	return out
}

// opensIn 该段区间里开头的批注，回 root id 清单（气泡挂在这一段之后）。
//
// 锚点定在「这一段的开头那条线」——参考侧定在高亮行的**下沿**
// （main.rs:2602 记的 v162 修正：连接线起点要对齐行底而非行顶，那是它纵向错位的根因之一）。
// 我们这层的最小单位是段，行位置由前端在纸面上现量，所以这里只报「这一段开了哪几串」。
func (st *commentStore) opensIn(from, to int64) []string {
	if st == nil || len(st.ranges) == 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range st.ranges {
		if r.Open >= from && r.Open < to {
			rid := st.root[r.ID]
			if rid == "" {
				rid = r.ID
			}
			if !seen[rid] {
				seen[rid] = true
				out = append(out, rid)
			}
		}
	}
	return out
}

// thread 按 root id 取串（取不到回 nil：界面据此决定这一枚是「引到了但没内容」）。
func (st *commentStore) thread(id string) *commentThread {
	if st == nil {
		return nil
	}
	return st.byID[id]
}

// avatarInitials 头像里那枚缩写。**规则逐字抄参考侧**（main.rs:2624-2637，
// 那边注明自己是抄 roe-writer/src/tile.rs 的 reply_avatar_label，那份在盘外）：
// 首字符是 ASCII 字母→按空白分词取每词首字母、大写、最多两枚；
// 首字符不是 ASCII 字母（中文姓名就是这一条的目标）→ 就取那一个字符；空作者→空串。
//
// 为什么不用文件里的 w:initials：参考侧画的不是它。实测同一份 comments.docx，
// Word 写的是「jkr」（作者手工缩写的），按参考侧规则画出来是「JR」。
// 两处各写一套就是「预览与参考不一致而没人报错」，所以这一族只许有一把尺子。
func avatarInitials(author string) string {
	r := []rune(strings.TrimSpace(author))
	if len(r) == 0 {
		return ""
	}
	if !isASCIILetter(r[0]) {
		return string(r[0])
	}
	var b strings.Builder
	for _, w := range strings.Fields(author) {
		for _, c := range w {
			b.WriteRune(upperASCII(c))
			break
		}
		if b.Len() >= 2 {
			break
		}
	}
	return b.String()
}

// isASCIILetter 首字符是不是 ASCII 拉丁字母（参考侧用的正是 is_ascii_alphabetic，
// 不是 is_ascii_alphanumeric——数字打头的姓名走的是「取该字符本身」那一条）。
func isASCIILetter(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// upperASCII 只把 ASCII 小写字母抬大写；别的字符原样回（参考侧的 to_ascii_uppercase 同语义）。
func upperASCII(c rune) rune {
	if c >= 'a' && c <= 'z' {
		return c - 32
	}
	return c
}
