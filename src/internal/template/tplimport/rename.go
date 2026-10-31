// rename.go：机器名的改名层——把 fam1 / list2 / f7 换成模型（或人）起的名字。
//
// 为什么改名要单独一只手，而不是让模型直接写模板：合成那趟（templatize.go）产出的模板里，
// 版式字节是本地算出来的，只有 `{{…}}` 那几处是占位符。模型只需要交「机器路径 → 字段名」这张表
// （实测一份 430KB 的协议文档：候选 46 条、那张表不到 2KB；老形状要它整份重写 430KB）。
// 模板字节因此**一个都不经过模型的手**，被否掉的「模型抄坏版式」那一类错就此消失。
//
// 三条承重口径：
//  1. **只改这张表上点到的路径**，路径不认识直接报死：绝不"顺手新增一栏"——
//     多一栏就是模板里多一处永远填不上值的空洞（与 Slotize 那一路同一口径）。
//  2. **没点名的位置保持机器名**。改名的失败形状只有「名字不好听」一种，不能是「字段丢了」。
//  3. **模板与数据同时改**。只改模板的话，配套数据（往返判据与预览都读它）的键就与模板
//     对不上，`{{.文档标题}}` 会渲染成空。
//
// 机器名的唯一性是「按 token 逐字面替换」成立的前提：newVar/newList 的计数是**文档级**的
// （templatizer.next 一路递增，不随层级归零），于是 {{.f7}} 在全篇只可能指一处，替换不会串台；
// {{range .fam1}} 里的 fam1 同理。

package tplimport

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// machinePrefixes 合成那趟发出去的四种机器名前缀（fam＝族循环、list＝内层循环、seg＝可选段、f＝字段）。
var machinePrefixes = []string{"fam", "list", "seg", "f"}

// rename 一条成立的改名：机器路径的最后一段（token）与新名字。
type rename struct {
	// segs 路径拆出来的机器名段，最后一段就是要改的 token；前面几段是在数据里走的路。
	segs []string
	// machine 模板上被替换的 token（segs 的最后一段）。
	machine string
	// to 新名字。
	to string
}

// Rename 把候选路径上的机器名换成新名字，就地改 Plan 的 Template 与 Data。
//
// mapping 的键＝Candidate.Path 或循环位路径（"fam1"、"fam1.list2"），值＝新名字。
// 报错一次把全部不成立的条目点完而不是一条一停：模型那一趟要一次看到所有问题才改得完，
// 一轮一个问题等于把重问次数烧在格式上。
func (pl *Plan) Rename(mapping map[string]string) error {
	if pl == nil || !pl.Applied {
		return nil
	}
	tpl, bad := renameWith(pl.Template, pl.Data, mapping)
	if len(bad) > 0 {
		return fmt.Errorf("改名有 %d 处不成立：%s", len(bad), strings.Join(bad, "；"))
	}
	pl.Template = tpl
	return nil
}

// renameWith 在给定模板与数据上执行改名，回新模板字节；不成立的清单非空时**一个字都不改**。
//
// 原子性是为模型那一趟服务的：交回一张表上有三条不认识的路径时，
// 若先把认得的那四条改掉，重问一次它换了说法再报另一条，那份模板就被改花了。
// 就地改的是传进来的 data（调用方给的是 clone 时，原件不受影响——见 RenameProbe）。
func renameWith(tpl string, data map[string]any, mapping map[string]string) (string, []string) {
	names, bad := planRenames(tpl, data, mapping)
	if len(bad) > 0 {
		return tpl, bad
	}
	// 应用序＝**先深后浅**：fam1.f3 必须在 fam1 之前改。
	// 反过来会静默丢字段——父键已经叫「章节」了，再按 ["fam1"] 去走那条路自然走不通，
	// 于是模板上的 {{.f3}} 被换成了 {{.标题}}，数据里那条却还叫 f3（实测往返少 187 字）。
	sort.SliceStable(names, func(i, j int) bool { return len(names[i].segs) > len(names[j].segs) })
	out := tpl
	for _, r := range names {
		out = replaceRefs(out, r.machine, r.to)
		renameData(data, r.segs, r.to)
	}
	return out, nil
}

// RenameProbe 拿这份 Plan 的数据 clone 试改一遍，只回「不成立的清单」，原件一个字节不动。
//
// 为什么要有这一只手：模型那趟必须能在**不落脏改动**的前提下收到判据并重问。
// clone 走 JSON 一圈：Plan.Data 只由 map/数组/字符串三种形状构成（templatize.go 的 put 与
// anySlice 是唯一的写入者），过 JSON 是无损的。
func (pl *Plan) RenameProbe(mapping map[string]string) []string {
	if pl == nil || !pl.Applied {
		return []string{"这份文档没有合成出模板，没有可改名的位置"}
	}
	cp := map[string]any{}
	b, err := json.Marshal(pl.Data)
	if err != nil {
		return []string{"复制这份数据失败：" + err.Error()}
	}
	if err := json.Unmarshal(b, &cp); err != nil {
		return []string{"复制这份数据之后读不回来：" + err.Error()}
	}
	_, bad := renameWith(pl.Template, cp, mapping)
	return bad
}

// planRenames 把 mapping 过一遍判据，分成「能改的」（按路径排序，改的动作因此可复现）
// 与「不成立的」（逐条人话原因）。
//
// 判据分两段是有原因的：前四条只看名字与路径的形状，后两条要读这份 Plan 的现在状态
// （模板上有没有占位符、数据里走不走得通）——把后两条也放进模型那一轮的校验里，
// 才能出现「它起了个合法但这里没有的名字」这种必须报死的输入。
func planRenames(tpl string, data map[string]any, mapping map[string]string) ([]rename, []string) {
	paths := make([]string, 0, len(mapping))
	for path := range mapping {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	var out []rename
	var bad []string
	for _, path := range paths {
		segs := splitPath(path)
		newName := strings.TrimSpace(mapping[path])
		if len(segs) == 0 {
			bad = append(bad, "路径 "+path+" 拆不出任何一段（全是点或空白）")
			continue
		}
		if newName == "" {
			bad = append(bad, "路径 "+path+" 的新名字是空的：不想改这一位就把它整条去掉")
			continue
		}
		if why := badKeyName(newName); why != "" {
			bad = append(bad, "路径 "+path+" 的新名字 "+newName+" 不能用作键名（"+why+"）")
			continue
		}
		if isMachineName(newName) {
			// 撞上机器名形状 ⇒ 这一位改完就没法再改（下一趟会把它当保留名），
			// 而且它可能与同一批里的另一个 token 串台。
			bad = append(bad, "路径 "+path+" 的新名字 "+newName+" 撞上了机器名的形状（famN、listN、segN、fN 是保留的）——请换一个有意义的名字")
			continue
		}
		tail := segs[len(segs)-1]
		if !isMachineName(tail) {
			bad = append(bad, "路径 "+path+" 的最后一段 "+tail+" 不是这份模板上的机器名（机器名只有 famN / listN / segN / fN 四种，逐条列在候选清单里）")
			continue
		}
		if len(walkMaps(data, segs[:len(segs)-1])) == 0 {
			bad = append(bad, "路径 "+path+" 在这份数据上走不通——候选清单里没有这一条")
			continue
		}
		if refsOf(tpl, tail) == 0 {
			// 数据里有、模板上没有：这一位被差分判成了字面量（各实例在这处给的值全等），原样留着，改它没有落点。
			bad = append(bad, "路径 "+path+" 在模板上没有占位符（那一位是固定文案，没有做成数据）")
			continue
		}
		out = append(out, rename{segs: segs, machine: tail, to: newName})
	}
	return out, bad
}

// isMachineName 这一段是不是合成那趟发出去的机器名（famN / listN / segN / fN，尾巴必须全是数字）。
//
// 混写一律不认（"famx"、"f7x"）：用户自己写过的模板里可能恰有一栏叫别的名字，
// 这里认松一点就会改错别人的东西。
func isMachineName(seg string) bool {
	for _, pre := range machinePrefixes {
		if !strings.HasPrefix(seg, pre) || len(seg) == len(pre) {
			continue
		}
		digits := seg[len(pre):]
		for _, r := range digits {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	return false
}

// refsOf 这个机器名在模板上被引用了几次。
//
// 三种形状都要数：一位内容的 {{.f7}}、一段循环的 {{range .fam1}}、一枚可选段的 {{with .seg2}}。
// 数出 0 次说明这一位在模板上是字面量，改名没有落点。
func refsOf(tpl, machine string) int {
	return strings.Count(tpl, "{{."+machine+"}}") +
		strings.Count(tpl, "{{range ."+machine+"}}") +
		strings.Count(tpl, "{{with ."+machine+"}}")
}

// replaceRefs 把这个机器名的所有引用换成新名字（三形一起换：一位内容、一段循环、一枚可选段）。
func replaceRefs(tpl, machine, to string) string {
	tpl = strings.ReplaceAll(tpl, "{{range ."+machine+"}}", "{{range ."+to+"}}")
	tpl = strings.ReplaceAll(tpl, "{{with ."+machine+"}}", "{{with ."+to+"}}")
	return strings.ReplaceAll(tpl, "{{."+machine+"}}", "{{."+to+"}}")
}

// walkMaps 按 segs 走到最里层，返回沿途收集到的所有容器（map）。
//
// 回空切片＝这条路走不通。segs 为空时回根那一份（顶层字段的路径只有那一种形状）。
// 数组要穿到**每一个**元素：循环位的数据是一个数组，改名必须整批条目一起改，
// 只改第一条的话 {{range}} 从第二条起全是空值。
func walkMaps(root map[string]any, segs []string) []map[string]any {
	if root == nil {
		return nil
	}
	cur := []map[string]any{root}
	for _, seg := range segs {
		var next []map[string]any
		for _, m := range cur {
			v, ok := m[seg]
			if !ok {
				continue
			}
			next = append(next, containersOf(v)...)
		}
		if len(next) == 0 {
			return nil
		}
		cur = next
	}
	return cur
}

// containersOf 一个值里所有能装键的容器：数组的每个对象元素，或它自己（若它就是对象）。
func containersOf(v any) []map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return []map[string]any{t}
	case []any:
		var out []map[string]any
		for _, e := range t {
			if m, ok := e.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

// renameData 把最里层那一段键改名（到达它的容器全改，于是循环的每个条目一起改）。
func renameData(root map[string]any, segs []string, to string) {
	if len(segs) == 0 {
		return
	}
	tail := segs[len(segs)-1]
	if tail == to {
		return
	}
	for _, m := range walkMaps(root, segs[:len(segs)-1]) {
		v, ok := m[tail]
		if !ok {
			continue
		}
		delete(m, tail)
		m[to] = v
	}
}

// firstSample 这一族第一条里第一枚**非空字符串**取值（截到 40 字），给模型当起名依据。
//
// 按键名排序取，于是同一份数据每次跑给模型看的那句话一样——候选清单要能复跑对照，
// 不能这一轮给「第一章的标题」、下一轮给「第一章的第一段」。
func firstSample(item map[string]any) string {
	for _, k := range sortedKeys(item) {
		if s, ok := item[k].(string); ok && strings.TrimSpace(s) != "" {
			return clipRunes(s, 40)
		}
	}
	return ""
}

// LoopCands 结构位清单：数据里每一处「对象数组」是一个循环位，每一处「机器名命名的对象」是一枚可选段，
// 路径逐条列给模型起名。
//
// 为什么循环位也要进候选集：字段名起了好名字而循环还叫 list3，面板上就是
// 「一个文档标题、一个 list3（3 条）」那种半吊子形状。可选段同理——它是「只有部分章节有的那一处」，
// 模板上挂着 {{with .seg2}}，不改名面板上就是 seg2。
//
// 为什么按**所有条目的键并集**走而不是只看第一条：可选段天生只在部分条目上存在（对齐成族那一路的
// 定义就是这样），只看第一条会漏报「第二章才有的那一处」——漏报的代价是模板与数据一起留着 segN，
// 往返照旧绿、判据看不见，只有面板上那栏名字难看。各条目形状一致时（严格族就是如此）并集＝第一条的键，
// 这一改动对老形状一个候选都不多。
// Text 取这一族条目里的第一枚非空字段取值——模型据它判断这一族是什么（一章、一行、一条要点）。
func (pl *Plan) LoopCands() []Candidate {
	if pl == nil || !pl.Applied {
		return nil
	}
	var out []Candidate
	var walk func(m map[string]any, prefix string)
	walk = func(m map[string]any, prefix string) {
		for _, k := range sortedKeys(m) {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			if sub, isObj := m[k].(map[string]any); isObj {
				if !isMachineName(k) {
					continue // 人已经起过名的对象：它里面的字段由 Cands 那条路点名，这里只借道往里走
				}
				out = append(out, Candidate{
					Path: path, Kind: "segment", Text: firstSample(sub),
					Instances: 1, Why: "这是一处可选段（只有部分章节有这一处），模板上是 {{with ." + k + "}}",
				})
				walk(sub, path)
				continue
			}
			items, ok := m[k].([]any)
			if !ok || len(items) == 0 {
				continue
			}
			union := unionObjects(items)
			if union == nil {
				continue
			}
			out = append(out, Candidate{
				Path:      path,
				Kind:      "loop",
				Text:      firstSample(union),
				Instances: len(items),
				Why:       "这是一处循环位，数据里有 " + strconv.Itoa(len(items)) + " 条",
			})
			walk(union, path)
		}
	}
	walk(pl.Data, "")
	return out
}

// unionObjects 把这些条目对象的键并成一份代表：每个键取第一次出现的那一份取值。
//
// 只用于「清单要列全」这一件事（候选路径与身份），不动数据本身。
func unionObjects(items []any) map[string]any {
	var union map[string]any
	for _, e := range items {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if union == nil {
			union = map[string]any{}
		}
		for k, v := range m {
			if _, seen := union[k]; !seen {
				union[k] = v
			}
		}
	}
	return union
}
