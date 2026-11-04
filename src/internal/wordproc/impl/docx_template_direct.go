package impl

// 模板快照的第四半：正文/标题段落的直接观感实测（按样式分组的众数）。
//
// 为什么它必须存在：中文老模板的观感大量写在 document.xml 每个段落的直接格式上，
// styles.xml 里的命名样式反而是空壳——本机实测颖网科技WOS多媒体系统对接协议.docx：
// Normal 只有「两端对齐 + 10.5pt」，heading 1 只有「Courier New 12pt」，连加粗都没有；
// 而纸面上是宋体小四、首行缩进 2 字符、加粗大标题。只交命名样式的快照对这种模板无能为力：
// 模型照单全发，交付件复刻的是那份空壳，不是纸面。
//
// 三条承重口径，改这一层前先读：
//  1. 交的是「段落实际显示成什么」（docDefaults → 样式链 → 直接格式叠完的稠密读数），
//     不是「段落的直接格式写了什么」。复刻要的是纸面：合成结果里不论哪一层给的，
//     只要过半段落长那样，并进样式后交付件就对得上纸面；反过来只认直接格式的话，
//     样式链给了行距的那种模板会把行距漏成「没写」。
//  2. 众数必须过半才算数（n*2 > m）。一半对一半的组没有多数答案，交出去就是拿一半冒充全体；
//     没过半众数的属性根本不进补丁——不替模板发明多数它没有的格式。
//  3. 每条属性带「n/m 段」的命中数（ParaNotes/CharNotes）。补丁只记值不记把握，
//     命中数是读者判断「这一条并得靠不靠谱」的唯一依据，丢了它这份实测就成了光秃秃的结论。
//
// 复用而不是另造：段落读数走同一个 measureParas（稠密取层与预览、页型同一条链，
// 各测一遍只是多一次上传时的解包成本，不会有两把尺子——函数与输入都是同一份）。

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// directMinParas 一组至少要有几段有文字才参与统计：一段形不成众数。
const directMinParas = 2

// directMaxGroups 最多交几组（正文一组之外，其余按段数取最大的几组）。
// 上限管的是快照体积与注入块的长度：一份模板的样式族就那么几条在正文里反复出现，
// 五组盖住了正文与常用标题层级，剩下的组段数少、并进去的收益也小。
const directMaxGroups = 5

// readDirectSamples 把正文段落按样式分组，逐组实测「过半段落同值」的属性。
//
// 读不出来不报错也不静默：样式表那一半已经读成功了，实测只是附加事实，
// 回 nil 并记一条说明——调用方看得见「这一趟没采样，因为正文读不出来」，
// 而不是拿到一份没有实测的快照以为「这份模板没有直接格式」。
func readDirectSamples(d *document, ss *styleSheet, t *spi.StyleTemplate) []spi.DirectSample {
	if len(d.paras) == 0 {
		return nil
	}
	lay := &spi.Layout{Format: "docx", Engine: "docx"}
	paraAt := make(map[int64]int, len(d.paras))
	for i, p := range d.paras {
		paraAt[p.Start] = i
	}
	objs := newObjectsReader(d)
	objs.buildImages(paraAt)
	paras, err := measureParas(d, ss, loadNumbering(d), lay, objs)
	if err != nil {
		t.Warn("正文直接格式没采样：正文段落读数失败（%s）。", err)
		return nil
	}
	for _, w := range lay.Warnings {
		warnOnce(t, w)
	}
	toc := tocFieldRanges(d)
	// 分组：pStyle 写了什么就归哪条（没写归默认段落样式）。目录域里的段落整段跳过——
	// 目录条目的缩进与字体是域自己排的，混进正文组会把正文众数拖歪。
	groups := map[string][]int{}
	var order []string
	for i := range paras {
		p := paras[i]
		if p.IsTable || strings.TrimSpace(p.Text) == "" {
			continue
		}
		if i < len(d.paras) && inFieldRange(toc, d.paras[i].Start) {
			continue
		}
		id := strings.TrimSpace(p.StyleID)
		if id == "" {
			id = ss.normalID
		}
		if _, seen := groups[id]; !seen {
			order = append(order, id)
		}
		groups[id] = append(groups[id], i)
	}
	// 组的次序：正文恒排第一（它是复刻的主体），其余按段数从多到少、同数按出现先后。
	// 顺序进快照：调用方与读者看到的组序稳定，同一份模板两次读出同一张表。
	body := ss.normalID
	ids := []string{body}
	for _, id := range order {
		if id != body {
			ids = append(ids, id)
		}
	}
	// 其余组按段数从多到少（同数保持出现先后：冒泡在相等时不换位）。
	for i := 1; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			if len(groups[ids[j]]) > len(groups[ids[i]]) {
				ids[i], ids[j] = ids[j], ids[i]
			}
		}
	}
	var out []spi.DirectSample
	for _, id := range ids {
		idxs := groups[id]
		if len(idxs) < directMinParas {
			continue
		}
		out = append(out, directSampleOf(ss, paras, idxs, id == body, id))
		if len(out) >= directMaxGroups {
			break
		}
	}
	return out
}

// directSampleOf 一组段落的实测：逐属性收值、取众数、过半才进补丁。
//
// ks 参数是这一组的出处样式 id（正文组是默认段落样式的 id）；isBody 只影响 Kind 那一格。
func directSampleOf(ss *styleSheet, paras []spi.ParaLayout, idxs []int, isBody bool, styleID string) spi.DirectSample {
	s := spi.DirectSample{
		Kind:    styleUseLabel(ss, styleID),
		StyleID: styleID,
		Paras:   len(idxs),
	}
	if isBody {
		s.Kind = spi.DirectKindBody
	}
	obs := newDirectObs()
	for _, i := range idxs {
		obs.collect(paras[i])
	}
	obs.fold(&s)
	return s
}

// ──── 逐属性收值与众数 ────

// directObs 一组段落的逐属性取值箱：外层键是属性名，内层键是值的规范字符串。
// 值的原始形状另存一份（vals），取完众数好折回补丁——只存字符串的话，行距的 rule/value
// 就得在折回那头再解析一遍，那是第二把尺子。
type directObs struct {
	counts map[string]map[string]int
	vals   map[string]map[string]any
}

func newDirectObs() *directObs {
	return &directObs{
		counts: map[string]map[string]int{},
		vals:   map[string]map[string]any{},
	}
}

// put 记一次取值：v 为零值时不算（0 / "" 是「这一段没这条」，不是「这条的值是 0」）。
func (o *directObs) put(prop, key string, v any) {
	if key == "" {
		return
	}
	if o.counts[prop] == nil {
		o.counts[prop] = map[string]int{}
		o.vals[prop] = map[string]any{}
	}
	o.counts[prop][key]++
	o.vals[prop][key] = v
}

// collect 一段：字符属性取段内第一个有文字的 run 作代表（与页眉读数同一条口径，
// 正文段通常整段一枚 run），段落属性取叠完链的稠密读数。
func (o *directObs) collect(p spi.ParaLayout) {
	var rep *spi.CharLayout
	for i := range p.Runs {
		if strings.TrimSpace(p.Runs[i].Text) != "" {
			rep = &p.Runs[i]
			break
		}
	}
	if rep == nil {
		// 全是空 run 的段（域、图）：字号还有段末标记可看，其余字符属性没有可代表的 run。
		if p.MarkSizePt > 0 {
			o.putFloat("size_pt", p.MarkSizePt)
		}
	} else {
		o.putStr("font", rep.Font)
		o.putStr("font_east_asia", rep.FontEastAsia)
		if rep.SizePt > 0 {
			o.putFloat("size_pt", rep.SizePt)
		}
		// 布尔只收「真」：稠密读数的 false 分不清「明写关掉」与「没人写」，
		// 收进去就会把「样式没写加粗」发成「明写不加粗」。
		if rep.Bold {
			o.put("bold", "true", true)
		}
		if rep.Italic {
			o.put("italic", "true", true)
		}
		if u := strings.TrimSpace(rep.Underline); u != "" && u != "none" {
			o.putStr("underline", u)
		}
		if c := strings.TrimSpace(rep.Color); c != "" && c != "auto" {
			o.putStr("color", c)
		}
	}
	o.putStr("align", p.Align)
	if p.Line != nil {
		o.put("line", lineKey(*p.Line), *p.Line)
	}
	// 缩进两套单位分开收，进补丁时只进一套（见 fold 里的优先级）：Word 认 *Chars，
	// 两套都收是读数的职责，两套都发是给交付文件埋隐形冲突。
	if v := p.IndentFirstChars; v != 0 {
		o.putFloat("indent_first_chars", v)
	} else if v := p.IndentFirstPt; v != 0 {
		o.putFloat("indent_first_pt", v)
	}
	if v := p.IndentLeftChars; v != 0 {
		o.putFloat("indent_left_chars", v)
	} else if v := p.IndentLeftPt; v != 0 {
		o.putFloat("indent_left_pt", v)
	}
	if v := p.SpaceBeforePt; v > 0 {
		o.putFloat("space_before_pt", v)
	}
	if v := p.SpaceAfterPt; v > 0 {
		o.putFloat("space_after_pt", v)
	}
}

func (o *directObs) putStr(prop, v string) {
	v = strings.TrimSpace(v)
	if v == "" {
		return
	}
	o.put(prop, v, v)
}

func (o *directObs) putFloat(prop string, v float64) {
	o.put(prop, strconv.FormatFloat(v, 'f', -1, 64), v)
}

// lineKey 行距的规范键：rule 与 value 合一个（auto 的 1.5 与 exact 的 1.5 磅是两回事）。
func lineKey(l spi.LineSpacing) string {
	return l.Rule + "/" + strconv.FormatFloat(l.Value, 'f', -1, 64)
}

// mode 一条属性的众数：票数最多的值；平票取值字符串最小的那一个
// （map 遍历无序，「先到」不是确定的东西，值字典序才是——同一份模板两次实测同一个答案）。
// 第三个返回值是众数的票数——过半与否由调用方判。
func (o *directObs) mode(prop string) (string, any, int) {
	best := ""
	var bestVal any
	bestN := 0
	for k, n := range o.counts[prop] {
		if n > bestN || (n == bestN && (best == "" || k < best)) {
			best, bestVal, bestN = k, o.vals[prop][k], n
		}
	}
	return best, bestVal, bestN
}

// majority 这条属性有没有过半众数：n*2 > m。m 是全组段数——
// 判的是「过半的段落长这样」，不是「写过这一条的段落里过半长这样」：
// 后者会让只出现在三成段落里的缩进混进补丁。
func (o *directObs) majority(prop string, total int) (string, any, int, bool) {
	k, v, n := o.mode(prop)
	return k, v, n, n*2 > total
}

// fold 把过半众数折回样本：补丁只收过半的属性，注记逐条带 n/m。
func (o *directObs) fold(s *spi.DirectSample) {
	m := s.Paras
	// 字符族。顺序固定：同一份模板两次实测要产出同一串注记。
	if _, v, n, ok := o.majority("font", m); ok {
		val := v.(string)
		s.Char.Font = &val
		s.CharNotes = append(s.CharNotes, "西文 "+val+"（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, v, n, ok := o.majority("font_east_asia", m); ok {
		val := v.(string)
		s.Char.FontEastAsia = &val
		s.CharNotes = append(s.CharNotes, "中文 "+val+"（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, v, n, ok := o.majority("size_pt", m); ok {
		val := v.(float64)
		s.Char.SizePt = &val
		s.CharNotes = append(s.CharNotes, "字号 "+ptNum(val)+"（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, _, n, ok := o.majority("bold", m); ok {
		val := true
		s.Char.Bold = &val
		s.CharNotes = append(s.CharNotes, "加粗（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, _, n, ok := o.majority("italic", m); ok {
		val := true
		s.Char.Italic = &val
		s.CharNotes = append(s.CharNotes, "斜体（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, v, n, ok := o.majority("underline", m); ok {
		val := v.(string)
		s.Char.Underline = &val
		s.CharNotes = append(s.CharNotes, "下划线 "+val+"（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, v, n, ok := o.majority("color", m); ok {
		val := v.(string)
		s.Char.Color = &val
		s.CharNotes = append(s.CharNotes, "颜色 "+val+"（"+it(n)+"/"+it(m)+" 段）")
	}
	// 段落族。
	if _, v, n, ok := o.majority("align", m); ok {
		val := v.(string)
		s.Para.Align = &val
		s.ParaNotes = append(s.ParaNotes, alignLabel(val)+"（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, v, n, ok := o.majority("line", m); ok {
		val := v.(spi.LineSpacing)
		s.Para.Line = &val
		s.ParaNotes = append(s.ParaNotes, lineLabel(val)+"（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, v, n, ok := o.majority("indent_first_chars", m); ok {
		val := v.(float64)
		s.Para.IndentFirstChars = &val
		s.ParaNotes = append(s.ParaNotes, indentCharsLabel(val)+"（"+it(n)+"/"+it(m)+" 段）")
	} else if _, v, n, ok := o.majority("indent_first_pt", m); ok {
		val := v.(float64)
		s.Para.IndentFirstPt = &val
		s.ParaNotes = append(s.ParaNotes, indentPtLabel(val)+"（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, v, n, ok := o.majority("indent_left_chars", m); ok {
		val := v.(float64)
		s.Para.IndentLeftChars = &val
		s.ParaNotes = append(s.ParaNotes, leftCharsLabel(val)+"（"+it(n)+"/"+it(m)+" 段）")
	} else if _, v, n, ok := o.majority("indent_left_pt", m); ok {
		val := v.(float64)
		s.Para.IndentLeftPt = &val
		s.ParaNotes = append(s.ParaNotes, leftPtLabel(val)+"（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, v, n, ok := o.majority("space_before_pt", m); ok {
		val := v.(float64)
		s.Para.SpaceBeforePt = &val
		s.ParaNotes = append(s.ParaNotes, "段前 "+ptNum(val)+"（"+it(n)+"/"+it(m)+" 段）")
	}
	if _, v, n, ok := o.majority("space_after_pt", m); ok {
		val := v.(float64)
		s.Para.SpaceAfterPt = &val
		s.ParaNotes = append(s.ParaNotes, "段后 "+ptNum(val)+"（"+it(n)+"/"+it(m)+" 段）")
	}
}

func it(n int) string { return strconv.Itoa(n) }

// alignLabel 对齐记法给人看的那一行（与 spi.Align 的五枚同源）。
func alignLabel(a string) string {
	switch spi.Align(a) {
	case spi.AlignLeft:
		return "左对齐"
	case spi.AlignCenter:
		return "居中"
	case spi.AlignRight:
		return "右对齐"
	case spi.AlignJustify:
		return "两端对齐"
	case spi.AlignDistribute:
		return "分散对齐"
	}
	return "对齐 " + a
}

// lineLabel 行距给人看的那一行：auto 是倍数，atLeast/exact 是磅。
func lineLabel(l spi.LineSpacing) string {
	switch l.Rule {
	case spi.LineRuleAtLeast:
		return "行距 最小值 " + ptNum(l.Value)
	case spi.LineRuleExact:
		return "行距 固定值 " + ptNum(l.Value)
	}
	return "行距 " + strconv.FormatFloat(l.Value, 'f', -1, 64) + " 倍"
}

// indentCharsLabel / indentPtLabel / leftCharsLabel / leftPtLabel 缩进四条注记：
// 正值是缩进、负值是悬挂（读侧把 hanging 合成带符号值的口径见 wml/props.go）。
func indentCharsLabel(v float64) string {
	if v < 0 {
		return "悬挂缩进 " + strconv.FormatFloat(-v, 'f', -1, 64) + " 字符"
	}
	return "首行缩进 " + strconv.FormatFloat(v, 'f', -1, 64) + " 字符"
}

func indentPtLabel(v float64) string {
	if v < 0 {
		return "悬挂缩进 " + ptNum(-v)
	}
	return "首行缩进 " + ptNum(v)
}

func leftCharsLabel(v float64) string {
	if v < 0 {
		return "右缩进 " + strconv.FormatFloat(-v, 'f', -1, 64) + " 字符"
	}
	return "左缩进 " + strconv.FormatFloat(v, 'f', -1, 64) + " 字符"
}

func leftPtLabel(v float64) string {
	if v < 0 {
		return "右缩进 " + ptNum(-v)
	}
	return "左缩进 " + ptNum(v)
}
