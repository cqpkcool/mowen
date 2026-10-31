//go:build cgo

// Indra 的行级分派：script.onnx 的类概率到「这行交给哪一组识别器」，
// 以及由那份路由建出的读取批次（基识别器 + 各分组识别器各吃哪几枚行框）。
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/pipeline.py:539-561（line_groups）
// 与 :440-460（recognize 里建 groups 那一段）。
//
// 判据是 scratch/indra/goldens/<页>/stages.jsonl 里的两类记录：每一批 run:script
// （真实现喂给 script.onnx 的 in:widths 与拿到的 out:0:p，[B,4]）之后紧跟的
// ocr.line_groups 返回值（[[组名…],[确定旗…]]），以及随后 ocr.recognize 那一段的
// rec.width_batches / run:rec / run:rec_<组> 序列（批次成员与先后顺序）。

package onnx

import "fmt"

// indraScriptBatch 是一批行带过 script.onnx 的结果，也就是源:545-547 那一轮循环的一次迭代。
type indraScriptBatch struct {
	// Sel 是这批里每一行在整页行框序列中的下标，顺序就是进张量的顺序（源:546 的 idx）。
	Sel []int
	// P 是 script.onnx 的输出 p，行主序 [len(Sel), len(groupNames)]（源:547 的 p[k]）。
	// Binary=true 时它是 [len(Sel)]：那一版分类器只出一枚概率（源:552 那句 p.ndim == 1）。
	P []float32
	// Binary 是「这一版 script.onnx 只输出 cjk 一枚概率」，对应源:552-556 的 p.ndim == 1 那一支。
	// 出厂的 4 类模型是 false；换上一枚二分类模型（源里支持，GROUPS 缺省也是四档）就是 true。
	Binary bool
}

// indraLineGroups 把各批 script.onnx 的类概率收成「每枚行框交给哪一组识别器」与
// 「分类器对它有多确定」（源:539-561）。
//
// 四条口径按源里的样子钉住：
//   - 组名 = groupNames 里 argmax 那一档（groupNames 就是 meta.json 的 script_groups，源:330）；
//     平票取靠前的那一枚，跟 np.argmax 一致。二分类那一支不给类表，直接是
//     「概率 > 0.5 就 cjk，否则 base」（源:552-553），0.5 恰是 float32 精确可表示的数，
//     所以窄比与升宽再比同序，照源在 float32 上比即可。
//   - 那一档若盘上没有对应的 rec_<组>.onnx（hasGroup 里查不到），退回基识别器（源:559）。
//     注意 "base" 自己也不在 hasGroup 里（源:331 那个循环只收 vocab_<组>），
//     所以判到 base 的那行走的正是这同一条退回，结果不变。
//   - 确定旗 = 这一行的最高概率过 indraRouteSure（源:560）；没过线的行会被基识别器**再读一遍**，
//     两遍取置信度更高的那条读法（源:448-449 的注释、:509-512 的择路）。四类的最高值是
//     float(p[k].max())；二分类是 max(float(p), 1.0-float(p))，**两枚都在 double 上算**（源:557-558），
//     所以 1.0-v 那一步不许在 float32 上收口（v 略小于 0.05 时两态给出相反的旗，
//     边界账里由真实现记着那一条）。
//   - 四类的比较先把 float32 概率升到 float64 再跟 0.95 比，跟源里那道 float() 同形（源:558）。
//
// 每枚下标都必须被某一批覆盖到（width_batches 的分批就是全划分）：源:543-544 那两行初值
// （["base"]*n 与 [True]*n）因此永远看不见自己的真值，所以这里 names 初值取 base（它同时是
// 「一批都没有」时的形状），sure 的初值直接取零值 false——把源里那句 [True]*n 照抄成 true
// 是一枚等价变异，台账里当对照（见 scratch/indramut/ledger.md 的对照清单）。
// 下标越界与「同一枚进两批」由调用侧的宽度分批保证，golden 账里逐枚钉过它是全划分。
func indraLineGroups(n int, batches []indraScriptBatch, groupNames []string, hasGroup map[string]bool) ([]string, []bool, error) {
	names := make([]string, n)
	for i := range names {
		names[i] = indraGroupBase
	}
	sure := make([]bool, n)
	for bi, b := range batches {
		ncols := 1
		if !b.Binary {
			// 类表为空的四类批在源里是 script_groups[argmax] 那一句 IndexError（源:552），
			// 这里换成错，别让 Go  panic；二分类那支压根不读类表（源:553 只认 cjk/base）。
			if len(groupNames) == 0 {
				return nil, nil, fmt.Errorf("第 %d 批要类概率表，但 meta.json 的 script_groups 是空的", bi)
			}
			ncols = len(groupNames)
		}
		if len(b.P) != len(b.Sel)*ncols {
			return nil, nil, fmt.Errorf("第 %d 批 script 的输出是 %d 枚，按 %d 行×%d 类该是 %d 枚",
				bi, len(b.P), len(b.Sel), ncols, len(b.Sel)*ncols)
		}
		for k, j := range b.Sel {
			if j < 0 || j >= n {
				return nil, nil, fmt.Errorf("第 %d 批的第 %d 枚下标是 %d，超出 [0,%d)", bi, k, j, n)
			}
			var g string
			var pk float64
			if b.Binary {
				// 源:552-558 的 p.ndim == 1 那一支：类表整个不看，概率与它的补数取大的当确信度。
				v := b.P[k]
				g = indraGroupBase
				if v > 0.5 {
					g = indraGroupCJK
				}
				pk = max(float64(v), 1.0-float64(v))
			} else {
				row := b.P[k*ncols : (k+1)*ncols]
				best, hi := 0, row[0]
				for i, v := range row {
					if v > hi {
						hi, best = v, i
					}
				}
				g = groupNames[best]
				pk = float64(hi)
			}
			if !hasGroup[g] {
				g = indraGroupBase
			}
			names[j] = g
			sure[j] = pk > indraRouteSure
		}
	}
	return names, sure, nil
}

// indraRecognizerSet 是分派要分配的各路识别器，只记「盘上有没有」这件事：
// 基识别器是源里 need("rec.onnx") 硬要求的（pipeline.py:306-307），缺席就建不出识别器，
// 所以这里不为它留字段。
type indraRecognizerSet struct {
	// GroupNames 是分组名，**顺序就是 meta.json 里 vocab_<组> 这几个键出现的顺序**
	// （源:331 那句 for k in meta，也是源:459 遍历 self.groups 的顺序）。
	// 顺序有后果：同一枚行框被两组读到时会按这个先后比置信度，恰好相等时留下先读的那组。
	GroupNames []string
	// HasGroup 查某一组有没有对应的 rec_<组>.onnx（源:332 那道 exists 过滤）。
	HasGroup map[string]bool
	// Script 是「有没有 script.onnx」：源:339-342 要它和至少一组识别器同时在盘上才建会话，
	// 源:446 的那句 elif self.script is not None and crops 读的就是它。
	Script bool
}

// indraReadRoute 是一路读取：哪个识别器吃的批（Label 是会话名，去掉 .onnx 的那截）、
// 它拿到的行框下标、以及它的 token 交出去是字符还是词表下标。
type indraReadRoute struct {
	Label   string
	Sel     []int
	AsChars bool
}

// indraRouteGroups 由路由结果建出 recognize 的读取批次（源:440-460）。
//
// 三条分派与源一一对应：
//   - 竖排页且有 cjk 识别器：整页只交 cjk 一组，逐字符交出（源:441-445）。
//     这一支**不看 names/sure**，所以竖排页根本不跑 script.onnx。
//   - 没有 script.onnx（或 n==0，源:446 那句 and crops 把空页算在这一支）：整页交基识别器，
//     token 交词表下标（源:440 那一条初值）。
//   - 否则：基识别器吃「组名是 base 或分类器不确定」的行，其余每组吃同名的那几行，
//     组的批排在基之后（源:450-460）——同一枚行框被两组读到时的择路靠这个顺序。
//
// 空批照样进列表（源里 self.groups 每一组都会得到一个条目，哪怕没有行是那一组）：
// 账里那些 out=[] 的 rec.width_batches 就是它们，批数对不上就会在 golden 里红。
func indraRouteGroups(n int, vertical bool, r indraRecognizerSet, names []string, sure []bool) []indraReadRoute {
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	if vertical && r.HasGroup[indraGroupCJK] {
		return []indraReadRoute{{Label: "rec_" + indraGroupCJK, Sel: all, AsChars: true}}
	}
	if !r.Script || n == 0 {
		return []indraReadRoute{{Label: indraRecBaseLabel, Sel: all, AsChars: false}}
	}
	out := make([]indraReadRoute, 0, len(r.GroupNames)+1)
	var baseSel []int
	for j := 0; j < n; j++ {
		if names[j] == indraGroupBase || !sure[j] {
			baseSel = append(baseSel, j)
		}
	}
	out = append(out, indraReadRoute{Label: indraRecBaseLabel, Sel: baseSel, AsChars: false})
	for _, g := range r.GroupNames {
		var sel []int
		for j := 0; j < n; j++ {
			if names[j] == g {
				sel = append(sel, j)
			}
		}
		out = append(out, indraReadRoute{Label: "rec_" + g, Sel: sel, AsChars: true})
	}
	return out
}
