package buildmessage

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// 本文件实现「意图感知召回」——多轮对话防失忆的另一半。
//
// 背景（为什么光有压缩不够）：
//   压缩器负责回答「上下文装不下怎么办」，答案是「丢掉一部分」。
//   召回负责回答「用户现在问的东西没了怎么办」，答案是「按他现在问的话去副仓取回来」。
//   前者做的事和后者正好相反——只做前者，做得再精致也只是「丢得更优雅」。
//
// 设计要点（对应 docs/anti-amnesia-recall-design.md）：
//   C1 无损：副仓（context_archives）存的是 **clip 之前**的原文，本文件只负责检索它；
//   C2 硬召回：用户提问里出现任何**已知实体** ⇒ 该文档必召回，不参与打分竞争；
//   C3 软召回：其余按 BM25 式词权 + 新鲜度衰减 + 同工具多样性约束补位。

// ------------------------------------------------------------ 文档模型

// ArchiveDoc 一条待检索的历史原文（由 context_archives 行映射而来，与持久化结构解耦，
// 便于单测直接构造、不必起数据库）。
type ArchiveDoc struct {
	Seq       int
	ToolName  string
	ArgsBrief string
	Content   string
	Entities  []string
	IsError   bool
	Size      int
	CreatedAt int64
}

// IndexedDoc 预分词后的文档。
//
// 为什么要预分词：召回在**每轮**都跑，而工具输出原文动辄几万字符；
// 若每次都对全部候选重新分词，一个 12 轮、200 条存档的会话每轮要做几 MB 的字符串扫描。
// 预分词一次（随副仓加载），之后每轮只需对「用户的提问」分词（几十字符）。
type IndexedDoc struct {
	Doc    *ArchiveDoc
	Terms  map[string]int // term → 词频
	Lower  string         // 归一化的正文（供片段定位）
	NToken int            // 估算 token 数（用于长度归一化）
}

// IndexArchive 预分词一批文档（幂等、纯函数、无 I/O）。
func IndexArchive(docs []ArchiveDoc) []*IndexedDoc {
	out := make([]*IndexedDoc, 0, len(docs))
	for i := range docs {
		d := &docs[i]
		terms := map[string]int{}
		for _, t := range Tokenize(d.Content) {
			terms[t]++
		}
		// 工具参数里也藏着强信号（"command":"npm test"），并入同一份词表
		for _, t := range Tokenize(d.ArgsBrief) {
			terms[t]++
		}
		out = append(out, &IndexedDoc{
			Doc:    d,
			Terms:  terms,
			Lower:  strings.ToLower(d.Content),
			NToken: EstimateTokens(d.Content),
		})
	}
	return out
}

// ------------------------------------------------------------ 分词

// stopWords 高频无信息词。刻意保持**很小**：宁可多召回一点，也不要因为停用词过激
// 把「不要」「必须」这类承载着否定语义的词滤掉。
var stopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "have": true, "has": true, "are": true, "was": true, "were": true,
	"you": true, "your": true, "can": true, "will": true, "shall": true, "should": true,
	"not": false, // 不滤：承载否定语义
	"的":   true, "了": true, "是": true, "在": true, "和": true, "与": true, "或": true,
	"我": true, "你": true, "他": true, "它": true, "们": true, "这": true, "那": true,
	"有": true, "就": true, "也": true, "还": true, "都": true, "吧": true, "呢": true,
	"吗": true, "把": true, "被": true, "给": true, "个": true, "一下": true, "什么": true,
	"怎么": true, "如何": true, "为什么": true, "请": true, "帮": true, "帮我": true,
	"谢谢": true, "可以": true, "现在": true, "然后": true, "以及": true, "以及其": true,
}

// Tokenize 中英混排分词（无外部依赖、无分词器）。
//
// 两条规则：
//  1. ASCII：按非字母数字切分，小写化，长度 ≥2 且非停用词；
//  2. CJK：取**连续汉字的 bigram**。
//     中文检索的老问题是没有空格分词，而 bigram 是工业界标准的无分词器做法：
//     「数据库连接超时」→ [数据 据库 库连 连接 接超 超时]，
//     与「数据库连接池超时」仍能共享 4 个 term，召回不至于颗粒不着。
//     单字 CJK 不单独成 term（噪音太大，几乎任意两句都会撞上一个字）。
func Tokenize(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	var buf []rune
	flush := func() {
		if len(buf) > 0 {
			if w := string(buf); len(w) >= 2 && !stopWords[w] {
				out = append(out, w)
			}
			buf = buf[:0]
		}
	}
	runes := []rune(s)
	i := 0
	for i < len(runes) {
		r := runes[i]
		if isCJKRune(r) {
			flush()
			// 收集连续 CJK 段
			j := i
			for j < len(runes) && isCJKRune(runes[j]) {
				j++
			}
			seg := runes[i:j]
			for k := 0; k+1 < len(seg); k++ {
				bg := strings.ToLower(string(seg[k : k+2]))
				if !stopWords[bg] {
					out = append(out, bg)
				}
			}
			i = j
			continue
		}
		if r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			buf = append(buf, unicode.ToLower(r))
			i++
			continue
		}
		flush()
		i++
	}
	flush()
	return out
}

func isCJKRune(r rune) bool { return isCJK(r) }

// dedup 去重保序。
func dedup(ss []string) []string {
	seen := map[string]bool{}
	out := ss[:0]
	for _, s := range ss {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// ------------------------------------------------------------ 检索

// RecallOption 召回参数。
type RecallOption struct {
	MaxItems           int // 最多召回多少条文档（默认 6）
	MaxTokens          int // 召回块总 token 预算（默认 4000）
	SnippetChars       int // 单个片段窗口字符数（默认 900）
	MaxSnippetsPerItem int // 单条文档最多取几个片段（默认 2）
	MaxPerTool         int // 同一工具的多次调用最多占几条（默认 2，多样性约束）
}

// withDefaults 填默认值。
func (o RecallOption) withDefaults() RecallOption {
	if o.MaxItems <= 0 {
		o.MaxItems = 6
	}
	if o.MaxTokens <= 0 {
		o.MaxTokens = 4000
	}
	if o.SnippetChars <= 0 {
		o.SnippetChars = 900
	}
	if o.MaxSnippetsPerItem <= 0 {
		o.MaxSnippetsPerItem = 2
	}
	if o.MaxPerTool <= 0 {
		o.MaxPerTool = 2
	}
	return o
}

// RecallHit 一条召回结果。
type RecallHit struct {
	Doc      *ArchiveDoc
	Score    float64
	Hard     bool     // true = 实体级硬召回（必召回），false = 词级软召回
	Matched  []string // 命中的实体（硬召回时非空）
	Snippets []string // 取回的原文片段（按相关度降序）
}

// Recall 按 query 检索已索引的文档。
//
// 参数：
//   - docs: 会话的全部存档（预分词后）
//   - query: 用户本轮提问（取最后一条 user 消息）
//   - visible: 当前上下文窗口里已经可见的全部文本（用于去重，避免把窗口里的内容再注入一遍）
//
// 流程：硬召回（实体）→ 软召回（词）→ 多样性过滤 → 预算裁剪 → 片段抽取。
// 任何环节异常都不会 panic：空输入返回空结果。
func Recall(docs []*IndexedDoc, query, visible string, opt RecallOption) []RecallHit {
	opt = opt.withDefaults()
	if len(docs) == 0 || strings.TrimSpace(query) == "" {
		return nil
	}
	qTerms := dedup(Tokenize(query))
	// 提问里出现的所有实体（跨全部文档的实体空间）
	qEntities := map[string]bool{}
	for _, d := range docs {
		for _, e := range MatchEntities(query, d.Doc.Entities) {
			qEntities[strings.ToLower(e)] = true
		}
	}
	if len(qTerms) == 0 && len(qEntities) == 0 {
		return nil
	}

	idf := computeIDF(docs, qTerms)
	newest := 0
	for _, d := range docs {
		if d.Doc.Seq > newest {
			newest = d.Doc.Seq
		}
	}

	type cand struct {
		doc   *IndexedDoc
		score float64
		hard  bool
	}
	var cands []cand
	for _, d := range docs {
		hard := false
		for _, e := range d.Doc.Entities {
			if qEntities[strings.ToLower(e)] {
				hard = true
				break
			}
		}
		s := scoreDoc(d, qTerms, idf, newest, query)
		if s <= 0 && !hard {
			continue
		}
		if hard && s <= 0 {
			s = 1e-6 // 硬召回保底占位：得分为 0 也要排进候选
		}
		cands = append(cands, cand{doc: d, score: s, hard: hard})
	}
	if len(cands) == 0 {
		return nil
	}
	// 排序：硬召回优先；同档位按得分降序，得分相同取更新的（Seq 大）。
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].hard != cands[j].hard {
			return cands[i].hard
		}
		if math.Abs(cands[i].score-cands[j].score) > 1e-9 {
			return cands[i].score > cands[j].score
		}
		return cands[i].doc.Doc.Seq > cands[j].doc.Doc.Seq
	})

	// 多样性：同一工具最多 MaxPerTool 条（防止一次轮询占满预算）
	perTool := map[string]int{}
	var hits []RecallHit
	budget := opt.MaxTokens
	for _, c := range cands {
		name := c.doc.Doc.ToolName
		if perTool[name] >= opt.MaxPerTool && !c.hard {
			continue
		}
		if len(hits) >= opt.MaxItems && !c.hard {
			break
		}
		snips := bestSnippets(c.doc.Doc.Content, c.doc.Lower, qTerms, opt.SnippetChars, opt.MaxSnippetsPerItem, visible)
		if len(snips) == 0 {
			continue
		}
		// 预算：逐个片段计入，装不下就停（保留已装入的部分）
		var kept []string
		used := 0
		for _, s := range snips {
			t := EstimateTokens(s)
			if used+t > budget {
				break
			}
			used += t
			kept = append(kept, s)
		}
		if len(kept) == 0 {
			continue
		}
		budget -= used
		perTool[name]++
		// 命中实体回填给上层（用于块里的标注）
		var matched []string
		for _, e := range c.doc.Doc.Entities {
			if qEntities[strings.ToLower(e)] {
				matched = append(matched, e)
			}
		}
		hits = append(hits, RecallHit{
			Doc:      c.doc.Doc,
			Score:    c.score,
			Hard:     c.hard,
			Matched:  matched,
			Snippets: kept,
		})
		if budget <= 0 {
			break
		}
	}
	return trimRecallToBudget(hits, opt.MaxTokens)
}

// trimRecallToBudget 从尾部把装不下的那部分吐回去，直到**交付块**落进预算。
//
// 预算扣的必须是它交付的那份东西：上面那条循环只按片段正文计价，块头两行说明、块尾那段
// 「别重跑原命令」的指引、每条命中的标注行与参数预览、片段两侧的分隔符都不花钱，
// 于是面板上「召回块 token 预算」量的一直是「块里的正文」（实测默认档外框 ~356 token 白送）。
// 同族口径见 `userMemoryBlock` 给尾部标记预留 `userMemoryMarkerTokens` 那处。
//
// 计价以 BuildRecallBlock 为唯一出处：外框由拼块的那一段代码算，估外框的清单和拼块的清单
// 就不会漂开。吐的粒度是片段（最后一条命中的最后一段），一条命中的片段吐光就连同这条一起删；
// 连最小一块都装不下时回 nil —— 宁可不注入，也不注入一块标着 500 实付 746 的东西。
func trimRecallToBudget(hits []RecallHit, budget int) []RecallHit {
	for len(hits) > 0 {
		_, tokens := BuildRecallBlock(hits)
		if tokens <= budget {
			return hits
		}
		last := &hits[len(hits)-1]
		if len(last.Snippets) > 1 {
			last.Snippets = last.Snippets[:len(last.Snippets)-1]
		} else {
			hits = hits[:len(hits)-1]
		}
	}
	return nil
}

// computeIDF 在候选集上算逆文档频率。
// 会话级语料很小（通常几十条），这个开销可以忽略，但能显著压制「每条文档都有的词」。
func computeIDF(docs []*IndexedDoc, qTerms []string) map[string]float64 {
	n := len(docs)
	out := make(map[string]float64, len(qTerms))
	for _, t := range qTerms {
		df := 0
		for _, d := range docs {
			if d.Terms[t] > 0 {
				df++
			}
		}
		if df == 0 {
			out[t] = 0
			continue
		}
		out[t] = math.Log(1 + float64(n)/float64(df))
	}
	return out
}

// scoreDoc 单文档打分：Σ idf·(1+ln tf) ÷ 长度归一化 × 新鲜度衰减 × 类型权重。
func scoreDoc(d *IndexedDoc, qTerms []string, idf map[string]float64, newest int, query string) float64 {
	var raw float64
	for _, t := range qTerms {
		tf, ok := d.Terms[t]
		if !ok {
			continue
		}
		raw += idf[t] * (1 + math.Log(float64(tf)))
	}
	if raw <= 0 {
		return 0
	}
	// 长度归一化（BM25 思想）：长文不该因为「词多」就碾压短文，
	// 但也不能惩罚太狠——工具输出天然就是长文本，惩罚过头会让长日志永远召不回来。
	norm := 1.0 + 0.35*math.Log(1+float64(d.NToken)/800.0)
	score := raw / norm

	// 新鲜度衰减：按「第几次工具调用」的跨度，而非绝对时间。
	// 下限 0.55——旧内容最多降到 55%，不因年长而彻底沉底（早期的初始配置往往是后面排查的关键）。
	age := newest - d.Doc.Seq
	decay := 1.0 / (1.0 + 0.03*float64(age))
	if decay < 0.55 {
		decay = 0.55
	}
	score *= decay

	// 错误信号加权：用户追问的多半是「刚才为什么失败」。
	if d.Doc.IsError {
		score *= 1.15
	}
	// 工具名被直接提到（「刚才那个 grep」）
	if d.Doc.ToolName != "" && strings.Contains(strings.ToLower(query), strings.ToLower(d.Doc.ToolName)) {
		score *= 1.1
	}
	return score
}

// ------------------------------------------------------------ 片段定位

// bestSnippets 在正文里找「query 词最密」的若干窗口。
//
// 为什么不能整篇回填：副仓存在的意义就是「原文可能几万字符」，整篇回填等于没裁剪，
// 反而会把刚压缩腾出来的空间重新吃回去。所以只取命中的那一段。
//
// visible 非空时，已经在上下文里出现过的窗口会被丢弃——同一段内容不必付两次 token。
func bestSnippets(content, folded string, qTerms []string, winChars, maxN int, visible string) []string {
	if content == "" || len(qTerms) == 0 {
		return nil
	}
	if folded == "" {
		folded = strings.ToLower(content)
	}
	r := []rune(content)
	if len(r) <= winChars {
		s := alignLines(content, true)
		if visible != "" && strings.Contains(visible, strings.TrimSpace(s)) {
			return nil
		}
		return []string{s}
	}
	// 命中位置（rune 下标）→ 命中数
	// 注意：在 folded 上检索（折叠后便于大小写无关匹配），但**片段始终切自原文**——
	// 标识符/错误码是大小写敏感的（KEYFACT-8848 ≠ keyfact-8848），若直接把折叠后的版本
	// 交给模型，模型会照着小写版本回答，等于召回了错误信息。
	//
	// termHits 同时留下**每个 term 的位置清单**：下面的窗口排序要用「这一窗覆盖了几种
	// 提问词」，只看总命中数会被样板文本淹没（见 wins 排序处的说明）。
	hits := make([]int, len(r)+1)
	termHits := make(map[string][]int, len(qTerms))
	for _, t := range qTerms {
		if len(t) < 2 {
			continue
		}
		from := 0
		for {
			idx := strings.Index(folded[from:], t)
			if idx < 0 {
				break
			}
			pos := from + idx
			// 字节下标 → rune 下标：folded 与 content 的 rune 序列一一对应，
			// 所以用 folded 自身的 rune 计数换算是精确的。
			if ri := len([]rune(folded[:pos])); ri < len(hits) {
				hits[ri]++
				termHits[t] = append(termHits[t], ri)
			}
			from = pos + len(t)
			if from >= len(folded) {
				break
			}
		}
	}
	// 前缀和
	ps := make([]int, len(r)+1)
	for i := 0; i < len(r); i++ {
		ps[i+1] = ps[i] + hits[i]
	}
	// 按半窗步长滑动，收集候选窗口。
	//
	// ⚠️ 必须额外补一个「尾对齐」窗口：等步长滑动只覆盖到最后一个整窗为止，
	// 文档末尾剩余不足一个窗口的那一截**永远进不了候选**——而工具输出的关键信息
	// （错误堆栈、断言失败汇总、exit code）恰恰几乎总在最尾部。
	// 这就是 clip() 「保头丢尾」的同款错误在召回侧的翻版，首次实跑正是因为这条
	// 导致「召回到了文档、但片段里没有那个报错」。
	stride := winChars / 2
	if stride < 1 {
		stride = 1
	}
	type win struct {
		start, end int
		score      int // 窗口内 term 命中总次数（同分时的次判据）
		cover      int // 窗口覆盖了几种不同的提问词（主判据）
	}
	// 候选起点：等步长序列 + 末尾对齐窗口（去重）
	starts := make([]int, 0, len(r)/stride+2)
	seenStart := map[int]bool{}
	addStart := func(s int) {
		if s < 0 || s >= len(r) || seenStart[s] {
			return
		}
		seenStart[s] = true
		starts = append(starts, s)
	}
	for s := 0; s+winChars <= len(r); s += stride {
		addStart(s)
	}
	addStart(max(0, len(r)-winChars))

	var wins []win
	// coverOf 这一窗覆盖了几种**不同的**提问词。
	//
	// 为什么主判据用它而不是命中总次数（实测出来的）：真实终端输出里样板文本会成排复读，
	// 而其中恰恰带着提问词——40 行 `[stack] at RedisClient.connect(...)` 每行都子串含 "redis"，
	// 按总次数排就是 40 > 1，于是窗口全部落在堆栈上，把同一篇里那行
	// `[error] 目标地址 127.0.0.1:6379，端口 6379`（同时命中 报错/地址/端口/redis 四种）挤出去。
	// 结果文档召回到位、片段里却没有用户问的那个值——「召回了个寂寞」的精确形态。
	// 种数对复读免疫：同一种词出现一百次仍只算一种。
	coverOf := func(s, e int) int {
		n := 0
		for _, t := range qTerms {
			ps := termHits[t]
			if len(ps) == 0 {
				continue
			}
			// 每个 term 的位置清单天然升序：二分找首个 >= s 的，看它是否落在窗内。
			k := sort.Search(len(ps), func(i int) bool { return ps[i] >= s })
			if k < len(ps) && ps[k] < e {
				n++
			}
		}
		return n
	}
	for _, s := range starts {
		e := s + winChars
		if e > len(r) {
			e = len(r)
		}
		if cnt := ps[e] - ps[s]; cnt > 0 {
			wins = append(wins, win{s, e, cnt, coverOf(s, e)})
		}
	}
	if len(wins) == 0 {
		// 没有任何词命中（一般是纯数值查询）：给头部窗口做兜底预览
		return []string{alignLines(string(r[:winChars]), false)}
	}
	// 先按覆盖词种数、再按命中次数。两条都同分时保留 SliceStable 的原文顺序（靠前的窗先入），
	// 让「同样好的两个窗口」每次跑选同一个，别让召回块逐轮抖动。
	sort.SliceStable(wins, func(i, j int) bool {
		if wins[i].cover != wins[j].cover {
			return wins[i].cover > wins[j].cover
		}
		return wins[i].score > wins[j].score
	})
	var picked []win
	for _, w := range wins {
		if len(picked) >= maxN {
			break
		}
		// 与已选窗口重叠超过 1/4 即跳过：半窗步长滑动下相邻窗口天然重叠 50%，
		// 若只排除半窗以上重叠，会把同一段内容 splice 出两个高度相似的版本。
		dup := false
		for _, sel := range picked {
			if overlapLen(w.start, w.end, sel.start, sel.end)*4 > w.end-w.start {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		picked = append(picked, w)
	}
	if len(picked) == 0 {
		return nil
	}
	// 按原文顺序输出（而不是按得分），避免模型读到时序颠倒的片段
	sort.Slice(picked, func(i, j int) bool { return picked[i].start < picked[j].start })
	var out []string
	for _, w := range picked {
		s := alignLines(string(r[w.start:w.end]), false)
		if strings.TrimSpace(s) == "" {
			continue
		}
		if visible != "" && strings.Contains(visible, strings.TrimSpace(s)) {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// overlapLen 两个 rune 区间的重叠长度。
func overlapLen(s1, e1, s2, e2 int) int {
	lo := max(s1, s2)
	hi := min(e1, e2)
	if hi <= lo {
		return 0
	}
	return hi - lo
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// alignLines 把片段对齐到整行边界（同 P0-1 中段截断的处理，**头尾都不切半行**）。
//
// 两端都要对齐的原因：窗口起点落在行中间时，片段会以半行开头，把该行的关键信息（
// 错误码、文件路径）砍成无意义的残片——这正是首次实跑时「召回到了文档，但下游模型
// 答不出完整事实」的直接原因：片段里只剩 ":6379，端口 6379"，丢了 "127.0.0.1"。
//
// isWhole=true 表示这就是整段内容，无需对齐（避免凭空丢掉首行）。
func alignLines(s string, isWhole bool) string {
	if s == "" {
		return s
	}
	if isWhole {
		return s
	}
	r := []rune(s)
	// 头部：丢弃第一条不完整的行（限 200 runes，避免超长单行被整段吞掉）
	if i := indexRunes(r, '\n'); i >= 0 && i < 200 {
		r = r[i+1:]
	}
	// 尾部：丢弃最后一条不完整的行
	for i := len(r) - 1; i >= 0 && i > len(r)-200; i-- {
		if r[i] == '\n' {
			r = r[:i]
			return string(r) + "\n"
		}
	}
	return string(r)
}

// indexRunes 返回 rune 首次出现的下标（无则 -1）。
func indexRunes(rs []rune, target rune) int {
	for i, r := range rs {
		if r == target {
			return i
		}
	}
	return -1
}

// ------------------------------------------------------------ 块组装

// BuildRecallBlock 把召回结果组装成注入块，返回块文本与估算 token 数。
//
// 标注原则：必须让模型一眼看出「这是历史原文，不是本轮刚产生的结果」。
// 否则模型会把第 3 轮的工具输出当成刚刚执行完的内容，做出重复执行或错误时序判断。
func BuildRecallBlock(hits []RecallHit) (string, int) {
	if len(hits) == 0 {
		return "", 0
	}
	var b strings.Builder
	b.WriteString(BlockRecall + " · 本会话较早轮次的原文片段]\n")
	b.WriteString("以下内容已从历史上下文中裁剪/压缩，**因与你当前的提问相关**而被重新取回。\n")
	b.WriteString("它们是**历史原文片段**，不是本轮新产生的结果；引用时请注意其所属轮次。\n")
	for i, h := range hits {
		b.WriteString("\n## ")
		b.WriteString(intToStr(i + 1))
		b.WriteString(". ")
		b.WriteString("第 ")
		b.WriteString(intToStr(h.Doc.Seq))
		b.WriteString(" 次工具调用 · ")
		b.WriteString(h.Doc.ToolName)
		if h.Doc.Size > 0 {
			b.WriteString("（原文 ")
			b.WriteString(intToStr(h.Doc.Size))
			b.WriteString(" 字符，以下为第 ")
			b.WriteString(intToStr(len(h.Snippets)))
			b.WriteString(" 段命中片段）")
		}
		if h.Hard {
			b.WriteString("\n命中实体：")
			b.WriteString(strings.Join(h.Matched, "、"))
		}
		if h.Doc.ArgsBrief != "" {
			b.WriteString("\n参数预览：")
			b.WriteString(h.Doc.ArgsBrief)
		}
		for _, s := range h.Snippets {
			b.WriteString("\n--- 片段 ---\n")
			b.WriteString(s)
			b.WriteString("\n--- 片段结束 ---")
		}
		b.WriteString("\n")
	}
	b.WriteString("\n若片段不够完整，**别重跑原命令**：许多调用不幂等（测试/构建/写文件），重跑要么改动状态，要么复现不出同样的输出。\n")
	b.WriteString("改用 recall_context 工具按上面的「第 N 次工具调用」精确取回那一条的存档原文，例如 seq=3；")
	b.WriteString("原文很长时配合 offset_line / max_lines 分段读。\n")
	b.WriteString("（若本会话未提供 recall_context 工具，才退回到用相同参数重新调用原工具。）\n")
	return b.String(), EstimateTokens(b.String())
}

func intToStr(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return strconv.Itoa(n)
}
