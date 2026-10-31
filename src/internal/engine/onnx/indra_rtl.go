//go:build cgo

// Indra 的 RTL 视觉序：把「识别器从左到右读出来的字符」翻回逻辑序（存储序）。
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/rtl.py:34-128
// （is_rtl / _is_ltr / has_rtl / rtl_base / clusters / _kind / _runs / _mirror / flip）。
//
// 这一族在整页流水入口里只有一个调用点：pipeline.py:589-600 的 `_decode` 那条**字符 token** 支路
// ——分组识别器（rec_cjk / rec_rtl / rec_world）交回来的是一枚枚字符而不是主识别器的码位，
// 于是「NFC 之后 has_rtl 就 flip」。盘上那四本 rec 全在、script.onnx 会把希伯来/阿拉伯行分给
// rec_rtl，所以这一支不是死码；而 flip 是它自己的逆，翻错一次不报错，只会把一行希伯来文**倒着**
// 交给消费者（坐标仍是对的，所以从结果上看像「模型读反了」）。
//
// 刻意不搬的那一支：rtl.py:55-65 的 `normalize`（表现形式的 NFKC、去 tatweel、丢没有基字的开头结合码位）。
// 它在源里只服务 visual_label / label_from_visual 那一条 **PDF 文字层** 链（textlayer.py），
// 而文字层那一路按移植裁定整删，图片输入走不到；本仓的账里也没有它的任何一笔，所以不写。
//
// 判据是 scratch/indra/goldens/rtl_boundary.jsonl 那 54 笔（rtlgolden.py 现记）：
// 四张码位表的完整闭区间清单、真 flip 的 35 笔（连 clusters/kinds/两支 _runs 的中间量一起记）、
// 真 _runs 的 11 笔、_MIRROR 的十对与「镜像只作用于 cluster 第一枚」那三笔。
// flip 那 35 笔里有三笔专挑「镜像落在哪一枚 cluster 上」：RTL 基向里夹在两段 RTL 之间的 L 段
// **不查表**、LTR 基向里夹在两枚 RTL 基字之间的中性括号**要查表**、
// 强制 RTL 基向而整行无 RTL 字母时 has_rtl 那道早返回**是判据不是加速**（源:104-105）。

package onnx

// indraRtlMirrorPairs 是 rtl.py:27 那枚 _MIRROR 字典（括号在 RTL 层要换成镜像字形）。
// 源里的写法是 dict(zip(成对的两串))，成对清单与镜像结果两半都由账里的 mirror:pairs 那一笔钉。
var indraRtlMirrorPairs = map[rune]rune{
	'(': ')', ')': '(',
	'[': ']', ']': '[',
	'{': '}', '}': '{',
	'<': '>', '>': '<',
	0x00AB: 0x00BB, 0x00BB: 0x00AB, // « »
	0x2039: 0x203A, 0x203A: 0x2039, // ‹ ›
}

// indraRtlIsRtl 判一枚码位是不是「从右读」的字母（源:34-35 的 bidirectional in ("R","AL")）。
// 取值域由生成的 indraRtlBidiRunes 给出，别换回 Go 标准库（unicode 包没有导出的 Bidi_Class）。
func indraRtlIsRtl(r rune) bool {
	return indraRuneInRanges(indraRtlBidiRunes, r)
}

// indraRtlIsLtr 判一枚码位在 flip 里算不算「整体不翻的那一段」（源:38-40）。
//
// 它比「强 L」宽：含 EN（欧洲数字）与 AN（阿拉伯-印度数字）两类，理由写在源注释里——
// 数字在 RTL 文里仍从左读右。少这一枚区分，"12" 就会被拆成两枚单独翻转的 cluster。
func indraRtlIsLtr(r rune) bool {
	return indraRuneInRanges(indraLtrBidiRunes, r)
}

// indraRtlStrongL 判一枚码位是不是 bidirectional 恰为 "L"（源:51 那枚 lt 用的就是它，不含 EN/AN）。
//
// 它与 indraRtlIsLtr 只差 231 枚码位（枚数由生成器现量打到 stderr），
// 而这一枚差别决定「一行希伯来文里夹一枚拉丁数字」的基向判定算不算数。
func indraRtlStrongL(r rune) bool {
	return indraRuneInRanges(indraStrongLRunes, r)
}

// indraRtlCombining 判一枚码位是不是 category 的 Mn 或 Me（源:71，clusters 靠它把音符并到前一枚基字上）。
func indraRtlCombining(r rune) bool {
	return indraRuneInRanges(indraCombiningRunes, r)
}

// indraRtlHasRtl 判整条文案里有没有一枚 RTL 字母（源:43-44）。flip 的第一句就靠它早返回。
func indraRtlHasRtl(s string) bool {
	for _, r := range s {
		if indraRtlIsRtl(r) {
			return true
		}
	}
	return false
}

// indraRtlBase 判这一行是否「从右读」：RTL 字母枚数严格多于强 L 枚数（源:47-52）。
//
// 平局（r == lt）算 LTR 基向（源里是 `r > lt`，不是 >=）；数字不参与计数（见 indraRtlStrongL）。
// 源注释还有一条要紧的性质：计数与次序无关，所以逻辑序与视觉序的入参给出同一个判定——
// flip 是它自己的逆，靠的就是这一条。
func indraRtlBase(s string) bool {
	r, lt := 0, 0
	for _, c := range s {
		if indraRtlIsRtl(c) {
			r++
		}
		if indraRtlStrongL(c) {
			lt++
		}
	}
	return r > lt
}

// indraRtlClusters 把文案切成「基字 + 它后面的结合码位」（源:68-75）。
//
// 第一枚就是结合码位时它自成一枚 cluster（源里 out 为空就走 else 那一支）——
// 丢「没有基字的开头结合码位」是 normalize 的事，那一条不在本仓的链上（文件头说了为什么）。
func indraRtlClusters(s string) [][]rune {
	var out [][]rune
	for _, c := range s {
		if len(out) > 0 && indraRtlCombining(c) {
			out[len(out)-1] = append(out[len(out)-1], c)
			continue
		}
		out = append(out, []rune{c})
	}
	return out
}

// indraRtlKind 给一枚 cluster 定基向类（源:78-80：看 cluster 的**第一枚**码位，三值 R/L/N）。
func indraRtlKind(cl []rune) byte {
	c := cl[0]
	switch {
	case indraRtlIsRtl(c):
		return 'R'
	case indraRtlIsLtr(c):
		return 'L'
	default:
		return 'N'
	}
}

// indraRtlRuns 数出「从一枚 strong 到 stop 类之前的最后一枚 strong」的跨度 [start,end)（源:83-96）。
//
// kinds 是把每枚 cluster 的类拼成的一串字节（'L'/'R'/'N'），stop 是同样形状的字符集（源里是 set）。
// 两处容易写错的形状都照源保留：
//   - 遍历的是 kinds 再补一枚 '#' 哨兵，所以**结尾的 strong 段也会关掉**（没有哨兵就会整段丢）；
//   - 只有 k 落在 stop 里或就是哨兵才关闭，所以 N（中性）夹在两段 L 之间**不切断**这一支；
//   - start 为空时遇到 stop 什么都不追加（源里 start is not None 那一条）。
func indraRtlRuns(kinds string, strong byte, stop string) [][2]int {
	var spans [][2]int
	start, last := -1, -1
	for i := 0; i <= len(kinds); i++ {
		k := byte('#')
		if i < len(kinds) {
			k = kinds[i]
		}
		if k == strong {
			if start < 0 {
				start = i
			}
			last = i
		} else if indraRtlKindIn(stop, k) || k == '#' {
			if start >= 0 {
				spans = append(spans, [2]int{start, last + 1})
			}
			start, last = -1, -1
		}
	}
	return spans
}

// indraRtlKindIn 判一枚类字符在不在 stop 那个集合里（源里的 `k in stop`，stop 是 set[str]）。
func indraRtlKindIn(stop string, k byte) bool {
	for i := 0; i < len(stop); i++ {
		if stop[i] == k {
			return true
		}
	}
	return false
}

// indraRtlMirrorHead 把一枚 cluster 的首枚码位换成镜像字形，尾部的结合码位原样带着（源:99-100）。
//
// 「只换第一枚」是承重的：源里是 `dict.get(cl[0]) + cl[1:]`，写成整枚 cluster 逐个换就会把
// 音符也拿去查表（账里 mirror:cluster_head_only 那三笔各带一枚结合码位，正是为了量到这一条）。
func indraRtlMirrorHead(cl []rune) []rune {
	m, ok := indraRtlMirrorPairs[cl[0]]
	if !ok {
		return cl
	}
	out := make([]rune, len(cl))
	out[0] = m
	copy(out[1:], cl[1:])
	return out
}

// indraRtlJoin 把若干 cluster 串成文案（源里的 "".join(...)）。
func indraRtlJoin(groups [][]rune) string {
	var buf []rune
	for _, g := range groups {
		buf = append(buf, g...)
	}
	return string(buf)
}

// indraRtlFlip 把逻辑序翻成视觉序，同一枚调用也把它翻回来（源:103-128）。
//
// baseRtl 是三态：nil 由 indraRtlBase 现判；非 nil 就是「段落基向已知」那两枚取值。
// 源里 _decode 传的是 `self._page_rtl or None`，也就是**只会传 True 或不传**，
// 但这一支的 False 由账里的 flip:tie_forced_ltr 走到，所以三态都得留。
//
// 两支的形状（源:111-127）：
//   - RTL 基向：把「一整段 L（含夹在里面的 N）」当一枚单元、其余 cluster 各自一枚单元，
//     单元清单整体倒过来接上；倒序时 L 段**不做镜像**（它在自己的段里本来就该长那样）。
//   - LTR 基向：清单不倒，只把每一段 R 原地倒过来并逐枚镜像（这一段里 N 不切断，同 _runs）。
func indraRtlFlip(s string, mirror bool, baseRtl *bool) string {
	if !indraRtlHasRtl(s) {
		return s
	}
	cls := indraRtlClusters(s)
	kinds := make([]byte, len(cls))
	for i, c := range cls {
		kinds[i] = indraRtlKind(c)
	}
	base := indraRtlBase(s)
	if baseRtl != nil {
		base = *baseRtl
	}
	if base {
		var units [][]rune
		spans := indraRtlRuns(string(kinds), 'L', "R")
		i := 0
		for _, sp := range append(spans, [2]int{len(cls), len(cls)}) {
			a, b := sp[0], sp[1]
			for j := i; j < a; j++ {
				if mirror {
					units = append(units, indraRtlMirrorHead(cls[j]))
				} else {
					units = append(units, cls[j])
				}
			}
			if a < b {
				run := []rune{}
				for j := a; j < b; j++ {
					run = append(run, cls[j]...)
				}
				units = append(units, run)
			}
			i = b
		}
		for lo, hi := 0, len(units)-1; lo < hi; lo, hi = lo+1, hi-1 {
			units[lo], units[hi] = units[hi], units[lo]
		}
		return indraRtlJoin(units)
	}
	out := make([][]rune, len(cls))
	copy(out, cls)
	for _, sp := range indraRtlRuns(string(kinds), 'R', "L") {
		a, b := sp[0], sp[1]
		seg := make([][]rune, 0, b-a)
		for j := b - 1; j >= a; j-- {
			seg = append(seg, cls[j])
		}
		for k := 0; k < len(seg); k++ {
			if mirror {
				seg[k] = indraRtlMirrorHead(seg[k])
			}
			out[a+k] = seg[k]
		}
	}
	return indraRtlJoin(out)
}
