package sheetproc

import (
	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"
)

// mergeMaxCells 一次合并能盖住多少格的上限。
//
// 这道闸不是为了拦用户：合并之前必须逐格问一句「这一格是不是空的」（判据见 mergeFilledCovered），
// 而锚点给成 A1:XFD1048576 时那趟扫描就是 16384×1048576 次 getter。
const mergeMaxCells = 4096

// mergeNameLimit 拒绝错文里最多点名几格。
//
// 整片区被填满时把 4096 枚坐标全塞进一句错，页面上就只剩这一句错——看不见还有别的改动没落。
const mergeNameLimit = 8

// MergeEdit 一次「合并」或「拆合」的请求。
//
// 只有三枚字段：Sheet 空串时落第一张表（与 resolveStyleAnchor 同一条缺省口径），
// Anchor 是区域（"A1:B2"；反着给、带 $ 或带表名前缀都收），Unmerge 决定这一条是拆合还是合并。
// 为什么不收「左上角 + 跨度」那种形状：读侧本来就把合并区的四条边现量出来了（mergeBounds），
// 递整片区域能让锚点解错当场暴露成一条拒绝，而不是静默合并到别的位置上。
type MergeEdit struct {
	// Sheet 工作表名；空串＝第一张表。
	Sheet string
	// Anchor 区域锚点：A1:B2 那一族形状，含表名前缀与 $ 都归一。
	Anchor string
	// Unmerge true＝拆合，false＝合并。
	Unmerge bool
}

// MergeReport 落盘之后的回执。
//
// Applied 里是「表名!区域」的现量形状（不是用户递来的原文），页面拿它回显跨度只用这一份。
type MergeReport struct {
	// Applied 已经并进文件的那几条，顺序与请求一致。
	Applied []string
	// Warnings 落盘成功但纸面另有话的条目（这一族目前没有出口：两条判据都走拒绝，不走警告）。
	Warnings []string
}

// mergePlan 一条已经定位成功的合并/拆合：坐标已归正（c1<=c2、r1<=r2）。
type mergePlan struct {
	sheet   string
	ref     string
	bounds  mergeBounds
	unmerge bool
	// targets 仅拆合用：计划里被这片区盖到、将要拆掉的旧合并区。
	// 记下来是为了之后能现量问一句「它们真的没了」，而不是只信 API 返回码。
	targets []mergeBounds
}

// CanStructure 这一份文件能不能走结构写侧（合并／拆合，以及后续那族插删行列）。
//
// 判据只有 CanStyle 一处：那道扩展名闸说的是「旧版 .xls 的格子住在 BIFF8 记录里，这一层没有写回
// 那一族的机器」，这句话对样式成立、对结构同样成立。再抄一份清单的那天就是页面与引擎分叉的那天，
// 而分叉不报错——钮照画，点下去引擎回一句「这一格画得了但改不了」。
// 折成 ErrStyleRejected 是刻意的：handler 那一侧认这枚哨兵折 400，错文原样带回给用户。
func CanStructure(path string) error {
	if err := CanStyle(path); err != nil {
		return rejectf("%s", err.Error())
	}
	return nil
}

// ApplyMerges 逐条把合并/拆合并进去，一次重存。
//
// 三条契约与样式那一路逐字同形：
//   - 任一条定位失败或撞上判据就整批不落盘（先全量校验再动文件）。半途而废的样子是
//     「前三格合并了、后两格没合并」，而页面上只有一句错，没人看得出哪几格已经动了。
//   - 并完之后用本包自己的读侧（mergeBoundsOf）现量问一遍跨度，而不是只信 excelize 的返回码：
//     这一族的 API 在「区里已经有内容」时照样回 nil，而落盘形状会把那些内容吃掉。
//   - 落盘前的备份由调用方管（handler 那一侧的快照就在调用点）。
func ApplyMerges(fileAbs string, edits []MergeEdit) (*MergeReport, error) {
	if err := CanStructure(fileAbs); err != nil {
		return nil, err
	}
	if len(edits) == 0 {
		return nil, rejectf("一条合并改动都没给")
	}
	f, err := excelize.OpenFile(fileAbs)
	if err != nil {
		return nil, fmt.Errorf("打开 Excel 失败（不是有效的 Excel 包）：%w", err)
	}
	defer f.Close()

	plan := make([]mergePlan, 0, len(edits))
	for _, e := range edits {
		p, perr := planOneMerge(f, e)
		if perr != nil {
			return nil, perr
		}
		// 同批内两条合并区不许叠：第二条会撞上「这里已经合并过了」，而那句话说的是第一条的功劳，
		// 用户读到的是自相矛盾的拒绝。整批拒、点名两条。
		for _, q := range plan {
			if q.sheet == p.sheet && !q.unmerge && !p.unmerge && mergeOverlap(q.bounds, p.bounds) {
				return nil, rejectf("这一批里 %s 与 %s 两片区叠在一起，一次只合并互不重叠的区", q.ref, p.ref)
			}
		}
		plan = append(plan, p)
	}

	rep := &MergeReport{}
	for _, p := range plan {
		if aerr := applyOneMerge(f, p); aerr != nil {
			return nil, aerr
		}
		if verr := verifyMerge(f, p); verr != nil {
			return nil, verr
		}
		rep.Applied = append(rep.Applied, p.sheet+"!"+p.ref)
	}
	if serr := f.Save(); serr != nil {
		return nil, fmt.Errorf("合并已并进内存但落盘失败（原件未改动）：%w", serr)
	}
	return rep, nil
}

// planOneMerge 把一条请求折成 mergePlan；一切拒绝都发生在这趟（一个字节都没动）。
func planOneMerge(f *excelize.File, e MergeEdit) (mergePlan, error) {
	sheet, ref, err := splitMergeRange(e.Sheet, e.Anchor)
	if err != nil {
		return mergePlan{}, err
	}
	if sheet == "" {
		list := f.GetSheetList()
		if len(list) == 0 {
			return mergePlan{}, rejectf("这本簿子里一张表都没有")
		}
		sheet = list[0]
	} else if idx, ierr := f.GetSheetIndex(sheet); ierr != nil || idx < 0 {
		return mergePlan{}, rejectf("这本簿子里没有名为 %s 的表", sheet)
	}

	c1, r1, err1 := excelizeCoords(refParts(ref, true))
	c2, r2, err2 := excelizeCoords(refParts(ref, false))
	if err1 != nil || err2 != nil {
		return mergePlan{}, rejectf("锚点 %s 解不出坐标", e.Anchor)
	}
	if c1 > c2 {
		c1, c2 = c2, c1
	}
	if r1 > r2 {
		r1, r2 = r2, r1
	}
	b := mergeBounds{c1: c1, r1: r1, c2: c2, r2: r2}
	// 区域串按归正后的四条边重算：反着给的锚点（B2:A1）落进回执必须是 A1:B2，否则回执与读侧 mergeBoundsOf 不同币种。
	ref = mergeRefOf(b)
	area := (b.c2 - b.c1 + 1) * (b.r2 - b.r1 + 1)
	if area > mergeMaxCells {
		return mergePlan{}, rejectf("%s 这一片有 %d 格，一次最多 %d 格", ref, area, mergeMaxCells)
	}
	if !e.Unmerge && area < 2 {
		return mergePlan{}, rejectf("%s 只有一格——合并至少要盖住两格（拆合可以只点区里任意一格）", ref)
	}
	existing := mergeBoundsOf(f, sheet)
	if e.Unmerge {
		// 拆合的判据是「这片区盖到的旧区」，不要求锚点与旧区逐边相等：
		// 页面上用户点的就是合并区里随便一格，硬要求整片区会让「点了不动」变成常态。
		var targets []mergeBounds
		for _, mb := range existing {
			if mergeOverlap(mb, b) {
				targets = append(targets, mb)
			}
		}
		if len(targets) == 0 {
			return mergePlan{}, rejectf("%s 这一带本来就没有合并区（该表现有的合并区：%s）",
				ref, mergeJoinOr(existing, "无"))
		}
		return mergePlan{sheet: sheet, ref: ref, bounds: b, unmerge: true, targets: targets}, nil
	}

	// 合并的两条前置：不与现有区叠、区里除左上角外必须是空的。
	for _, mb := range existing {
		if mergeOverlap(mb, b) {
			return mergePlan{}, rejectf("%s 与现有的 %s 叠上了，一次只合并互不重叠的区", ref, mergeRefOf(mb))
		}
	}
	filled := mergeFilledCovered(f, sheet, b)
	if len(filled) > 0 {
		return mergePlan{}, rejectf("%s 这一片里除左上角还有内容：%s——合并会把它们真的丢掉、拆回来也看不见"+
			"（Excel 同形，但它会先弹确认框，这个窗口没有那枚框，所以这里直接拒发）",
			ref, strings.Join(mergeClip(filled, mergeNameLimit), "、"))
	}
	return mergePlan{sheet: sheet, ref: ref, bounds: b}, nil
}

// applyOneMerge 把一条已经定位成功的计划并进内存（还没存盘）。
func applyOneMerge(f *excelize.File, p mergePlan) error {
	tl := mergeRefOf(p.bounds)
	br := mergeCellName(p.bounds.c2, p.bounds.r2)
	if p.unmerge {
		if err := f.UnmergeCell(p.sheet, tl, br); err != nil {
			return fmt.Errorf("拆合 %s 那一带：%w", p.ref, err)
		}
		return nil
	}
	if err := f.MergeCell(p.sheet, tl, br); err != nil {
		return fmt.Errorf("合并 %s 那一带：%w", p.ref, err)
	}
	return nil
}

// verifyMerge 用本包读侧现量问一句「这一条真并进内存了吗」。
//
// 这一趟存在的原因写在探针里：合并区内任何一格之后都会经 GetCellValue 合成出左上角的值，
// 而 excelize 的 MergeCell/UnmergeCell 在判据不成立时也回 nil。只看返回码就等于把「按了不动」
// 留成一条静默缺陷。
func verifyMerge(f *excelize.File, p mergePlan) error {
	now := mergeBoundsOf(f, p.sheet)
	if p.unmerge {
		// 拆合只承诺「盖到的旧区没了」——库那一侧会连与请求区重叠的其它区一起拆掉，
		// 那条口径在这里如实现量，不假装我们只动了一片。
		for _, want := range p.targets {
			for _, mb := range now {
				if mb == want {
					return fmt.Errorf("拆合 %s 之后读侧仍认得出 %s 那一带（这一条没生效）", p.ref, mergeRefOf(want))
				}
			}
		}
		return nil
	}
	for _, mb := range now {
		if mb == p.bounds {
			return nil
		}
	}
	return fmt.Errorf("合并 %s 之后读侧认不出这一带（这一条没生效）", p.ref)
}

// splitMergeRange 把锚点折成（工作表名, 归一后的区域）。
//
// 收四种脏形状：带表名前缀（含单引号包起来的名字）、带 $、大小写混着写、反着给（B2:A1）。
// 归一到「大写、无 $」是因为读侧 mergeBoundsOf 从 excelize 拿到的 ref 就是那一族形状——
// 两边不同币种时，重叠判据会漏掉一片明明撞上了的区。
// 表名这里只负责剥出来，缺省落点（第一张表）由调用方判：要知道簿子里有哪些表得先打开它。
func splitMergeRange(sheetIn, anchor string) (string, string, error) {
	raw := strings.TrimSpace(anchor)
	if raw == "" {
		return "", "", rejectf("合并的锚点是空串")
	}
	sheet := strings.TrimSpace(sheetIn)
	if i := strings.LastIndex(raw, "!"); i >= 0 {
		head := strings.Trim(raw[:i], "'")
		if sheet == "" {
			sheet = head
		}
		raw = strings.TrimSpace(raw[i+1:])
	}
	if raw == "" {
		return "", "", rejectf("锚点里只有表名，没有格子")
	}
	raw = strings.ToUpper(strings.ReplaceAll(raw, "$", ""))
	if !strings.Contains(raw, ":") {
		raw = raw + ":" + raw
	}
	parts := strings.SplitN(raw, ":", 2)
	left, ok1 := mergeCoordOK(parts[0])
	right, ok2 := mergeCoordOK(parts[1])
	if !ok1 || !ok2 {
		return "", "", rejectf("锚点 %s 不是 A1:B2 那一族形状", anchor)
	}
	return sheet, left + ":" + right, nil
}

// refParts 取已归一区域的两端（first=true 取左上那段）。
func refParts(ref string, first bool) string {
	parts := strings.SplitN(ref, ":", 2)
	if first || len(parts) < 2 {
		return parts[0]
	}
	return parts[1]
}

// mergeCoordOK 这一串是不是一个能解出坐标的格子引用（A1 那一族）。
func mergeCoordOK(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	if _, _, err := excelizeCoords(s); err != nil {
		return "", false
	}
	return s, true
}

// mergeFilledCovered 区里除左上角之外还有内容的格子（按行优先点名）。
//
// 必须问在合并之前：一旦这片成了合并区，区内任何一格的 GetCellValue 都会合成出左上角的值，
// 那时「这一格有内容」就再也判不出来了。
// 空串与纯空白都算空——Excel 也不把只打了空格的格子当有内容。
func mergeFilledCovered(f *excelize.File, sheet string, b mergeBounds) []string {
	var filled []string
	for row := b.r1; row <= b.r2; row++ {
		for col := b.c1; col <= b.c2; col++ {
			if col == b.c1 && row == b.r1 {
				continue
			}
			ref := mergeCellName(col, row)
			v, err := f.GetCellValue(sheet, ref)
			if err != nil {
				continue
			}
			if strings.TrimSpace(v) != "" {
				filled = append(filled, ref)
			}
		}
	}
	return filled
}

// mergeOverlap 两片矩形是不是相交（边界共用也算——Excel 也不让两块合并区共用一个角）。
func mergeOverlap(a, b mergeBounds) bool {
	return a.c1 <= b.c2 && b.c1 <= a.c2 && a.r1 <= b.r2 && b.r1 <= a.r2
}

// mergeRefOf 一片矩形的大写区域串（A1:B2 那一族形状，与读侧同币种）。
func mergeRefOf(b mergeBounds) string {
	return mergeCellName(b.c1, b.r1) + ":" + mergeCellName(b.c2, b.r2)
}

// mergeCellName 坐标转引用；解不出时回 "?"——它只出现在错文里，不该为了它把整批改动作废。
func mergeCellName(col, row int) string {
	name, err := excelize.CoordinatesToCellName(col, row)
	if err != nil {
		return "?"
	}
	return name
}

// mergeClip 点名清单截断，超出时补一条总数。
func mergeClip(in []string, n int) []string {
	if len(in) <= n {
		return in
	}
	out := append([]string{}, in[:n]...)
	return append(out, fmt.Sprintf("……共 %d 格", len(in)))
}

// mergeJoinOr 现有合并区的清单串；一片都没有时回 fallback。
func mergeJoinOr(bs []mergeBounds, fallback string) string {
	if len(bs) == 0 {
		return fallback
	}
	out := make([]string, 0, len(bs))
	for _, mb := range bs {
		out = append(out, mergeRefOf(mb))
	}
	return strings.Join(mergeClip(out, mergeNameLimit), "、")
}
