package kb

import (
	"strings"
	"unicode/utf8"
)

// Chunk 一块待嵌入的文本。
type Chunk struct {
	Text string
	Idx  int
}

// ChunkText 把一篇文档切成若干块。
//
// 口径：以「空行分出的段落」为最小单位贪心装箱，装到 maxChars 就断块；单段本身就超长时
// 先按句子边界拆，仍超长再按 rune 硬切。块间重叠 overlapChars 个字，让跨块的那句话在两块里
// 都完整可见——切块不留重叠是召回漏的主要来源之一。
//
// maxChars 是硬上限：产出的每一块（含重叠前缀与段落连接串）都不超过它。宁可少带几个字的
// 重叠，也不产出超限块——超限不会被报错，只会被嵌入侧按 MaxTokens 静默截掉尾巴。
//
// 为什么按段落而不是按固定字数滑窗：一份 Markdown 的标题/表格/代码块被腰斩后，
// 向量里剩下的是一半语义，检索时既召不回原意也说不清它从哪来。段落边界是文档自带的结构信息，
// 不用白不用（docproc 产出的就是带结构的 Markdown）。
func ChunkText(text string, maxChars, overlapChars int) []Chunk {
	def := DefaultConfig()
	if maxChars <= 0 {
		maxChars = def.ChunkChars
	}
	if overlapChars < 0 {
		overlapChars = 0
	}
	if overlapChars >= maxChars {
		// 重叠不少于一整块长度时，相邻块内容近乎重复：向量翻倍、召回全是同一段。
		// 收到块长的一半是「仍然有重叠、但绝不会两块一样」的保守档位。
		overlapChars = maxChars / 2
	}

	// 装料上限留出重叠的位置：unit 按 maxChars-overlap 切，装箱才有余地把上一块的尾巴带进来。
	// 直接按 maxChars 切会让每个 unit 恰好占满一块，重叠位置恒为 0 —— 那颗旋钮就变成
	// 「面板上能填、填了不生效」的假旋钮（本仓对假旋钮的口径：显示了就必须真生效）。
	unitMax := maxChars - overlapChars
	if unitMax < 1 {
		unitMax = 1
	}
	units := splitUnits(text, unitMax)
	if len(units) == 0 {
		return nil
	}

	var out []Chunk
	var carry string
	idx := 0
	cur := carry
	for _, u := range units {
		// cur 为空时也要允许直接装入：否则首块会带上一段空重叠前缀，白占字数。
		// 容量算的是「拼起来之后」的长度：连接要插 \n\n，漏算那两个 rune 就会产出超限块——
		// 而超限的症状不是报错，是嵌入侧按 MaxTokens 静默截掉那块字的尾巴。
		if cur != "" && runeLen(cur)+runeLen(chunkJoin)+runeLen(u) > maxChars {
			out = append(out, Chunk{Text: strings.TrimSpace(cur), Idx: idx})
			idx++
			// 重叠段对齐到句子边界：宁可少带一句，也不让下一块以半句话开头。半句话挂在块首
			// 会污染那一块的向量，而它本来就已经随上一块灌进向量库了，重复且残缺。
			carry = snapToSentenceStart(tailRunes(cur, overlapChars))
			// 到这里 carry ≤ overlapChars、u ≤ maxChars-overlapChars（见上面 unitMax 那步），
			// 两者相加必然不超上限，所以这里不需要再削一次重叠。
			cur = carry + u
			continue
		}
		if cur == "" {
			cur = u
		} else {
			cur = cur + chunkJoin + u
		}
	}
	if last := strings.TrimSpace(cur); last != "" {
		out = append(out, Chunk{Text: last, Idx: idx})
	}
	return out
}

// chunkJoin 是把两个 unit 拼回一段文本用的连接串。
const chunkJoin = "\n\n"

// splitUnits 先把文本按空行切成段落，再把超长段落降到句子级、必要时降到定长级。
// 返回的每一段长度都 <= maxChars，装箱层因此只需考虑「整段放进还是另起一块」。
func splitUnits(text string, maxChars int) []string {
	var units []string
	for _, para := range splitParagraphs(text) {
		for _, piece := range splitLong(para, maxChars) {
			if strings.TrimSpace(piece) != "" {
				units = append(units, piece)
			}
		}
	}
	return units
}

// splitParagraphs 按空行与标题行切段。
//
// 标题单独开一段是为了让「这段属于哪个标题」留在段首：标题行连着正文切进同一块时，
// 块里就自带定位信息；反之块首是正文中段，用户看见引用也认不出出处。
func splitParagraphs(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var out []string
	var buf []string
	flush := func() {
		if len(buf) == 0 {
			return
		}
		p := strings.TrimSpace(strings.Join(buf, "\n"))
		if p != "" {
			out = append(out, p)
		}
		buf = buf[:0]
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			flush()
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			flush()
			out = append(out, trimmed)
			continue
		}
		buf = append(buf, line)
	}
	flush()
	return out
}

// sentenceEnds 中英文句子终止符；中文文档没有空格，只按空白拆会拆出整整一段。
var sentenceEnds = []string{"。", "！", "？", "；", "\n", ". ", "! ", "? ", "; "}

// splitLong 把超长段落按句子边界切成若干 <= maxChars 的片段；单句仍超长时按 rune 定长硬切。
func splitLong(para string, maxChars int) []string {
	if para == "" {
		return nil
	}
	if runeLen(para) <= maxChars {
		return []string{para}
	}
	var out []string
	start := 0
	for start < runeLen(para) {
		rest := tailRunes(para, runeLen(para)-start)
		if runeLen(rest) <= maxChars {
			out = append(out, rest)
			break
		}
		// 在 maxChars 之内找最后一个句子终止符，落在它之后断开。
		window := []rune(rest)[:maxChars]
		cut := -1
		for _, sep := range sentenceEnds {
			if ix := lastIndexRune(window, sep); ix > cut {
				cut = ix + utf8.RuneCountInString(sep)
			}
		}
		if cut <= 0 || cut >= maxChars {
			cut = maxChars // 一句到底没有终止符（代码块、长 URL）：定长硬切
		}
		out = append(out, string(window[:cut]))
		start += cut
	}
	return out
}

func lastIndexRune(r []rune, sep string) int {
	sr := []rune(sep)
	if len(sr) == 0 || len(sr) > len(r) {
		return -1
	}
	for i := len(r) - len(sr); i >= 0; i-- {
		if string(r[i:i+len(sr)]) == sep {
			return i
		}
	}
	return -1
}

// snapToSentenceStart 丢掉重叠前缀里那半句话：从第一个句子终止符之后开始。
//
// 找不到终止符（整段都是一句到底的长串，比如被硬切的代码块）时原样返回——
// 那种情况下整块本来就没有句子边界可言，返回空串只会让相邻两块彻底断开。
func snapToSentenceStart(s string) string {
	r := []rune(s)
	best := -1
	for _, sep := range sentenceEnds {
		sr := []rune(sep)
		for i := 0; i+len(sr) <= len(r); i++ {
			if string(r[i:i+len(sr)]) == sep {
				if best < 0 || i+len(sr) < best {
					best = i + len(sr)
				}
				break // 只关心这一种终止符的最早一次
			}
		}
	}
	if best <= 0 || best >= len(r) {
		return s
	}
	return string(r[best:])
}

// tailRunes 取末尾 n 个 rune；n<=0 返回空串。按 rune 而不是按字节切，
// 中文文档上按字节切会把一个汉字劈成两半（产出替换字符，向量也跟着变味）。
func tailRunes(s string, n int) string {
	if n <= 0 || s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }
