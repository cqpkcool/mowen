// xlsx 的定点改写：只换目标 <c> 那一枚元素的字节，其余 part 一字不动。
//
// 为什么不用 excelize 的 SetCellValue 写完再存：那条路会把整张工作表 decode→encode 一遍，
// 列宽、条件格式、图表、审计留下的保护属性都按 excelize 的认识重新产出，
// 而用户的表格是 Excel 生成的——两边认识不一致的部分就地丢掉，看起来是「只改了一格，表变样了」。
// 所以这里沿用 docx 那一套：字节定位 + splice，样式号原样搬。
package impl

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/xuri/excelize/v2"
)

// Patch 逐条落地改写；一条都没落地时不落盘。
func (e *xlsxEngine) Patch(fileAbs string, edits []spi.Edit) (*spi.PatchReport, error) {
	if len(edits) == 0 {
		return nil, fmt.Errorf("没有任何改写项")
	}
	a, err := ooxml.Open(fileAbs)
	if err != nil {
		return nil, err
	}
	order, byName, err := xlsxSheetPathsOfArchive(a)
	if err != nil {
		return nil, err
	}
	report := &spi.PatchReport{}
	byPart := map[string][]ooxml.Replacement{}
	seen := map[string]bool{}

	// 校验 OldText 要比的是「显示值」：网格里给用户看的就是它（日期、百分比都在格式后面）。
	// 直接拿 XML 里的序列号比，会把一条完全正确的改写判成 stale。
	var xl *excelize.File
	defer func() {
		if xl != nil {
			xl.Close()
		}
	}()

	for _, ed := range edits {
		ref, err := parseXlsxRef(ed.Anchor)
		if err != nil {
			report.AddSkipped(ed.Anchor, err.Error())
			continue
		}
		sheet, err := xlsxSheetArg(ref, order, byName)
		if err != nil {
			report.AddSkipped(ed.Anchor, err.Error())
			continue
		}
		key := sheet + "!" + ref.Cell
		if seen[key] {
			report.AddSkipped(ed.Anchor, "同一单元格在本次调用里出现了多次；两条改写会互相覆盖，一条也没落地")
			continue
		}
		part := byName[sheet]
		raw, ok := a.Data(part)
		if !ok {
			report.AddSkipped(ed.Anchor, "工作表 "+sheet+" 的 XML 不在这份包里")
			continue
		}
		elems, _, err := ooxml.Scan(raw, nil)
		if err != nil {
			report.AddSkipped(ed.Anchor, "解析工作表 "+sheet+" 失败："+err.Error())
			continue
		}
		cell, ok := xlsxFindCell(raw, elems, ref.Cell)
		if !ok {
			// 不新增一格：那要往 <row> 里插元素，还要同步 dimension 与列定义，
			// 报「这格没有」比悄悄造出一格更容易解释。
			report.AddSkipped(ed.Anchor, "单元格 "+key+" 在工作表里从未写入过，定点改写只认已有单元格")
			continue
		}
		if xlsxCellHasFormula(elems, cell) {
			report.AddSkipped(ed.Anchor, "单元格 "+key+" 是公式格：改值会让公式失效，需要用户自己在 Excel 里改公式")
			continue
		}
		if ed.OldText != "" {
			if xl == nil {
				xl, err = excelize.OpenFile(fileAbs)
				if err != nil {
					return nil, fmt.Errorf("读取单元格当前内容以做校验失败：%w", err)
				}
			}
			cur, err := xl.GetCellValue(sheet, ref.Cell)
			if err != nil {
				return nil, fmt.Errorf("读取 %s 当前内容失败：%w", key, err)
			}
			if xlsxCellText(cur) != xlsxCellText(ed.OldText) {
				return nil, fmt.Errorf("%w: %s 当前内容是 %q，与 OldText 不一致，未做任何修改",
					spi.ErrAnchorStale, key, cur)
			}
		}
		body, err := xlsxCellBody(raw, cell, ed.NewText)
		if err != nil {
			report.AddSkipped(ed.Anchor, err.Error())
			continue
		}
		byPart[part] = append(byPart[part], ooxml.Replacement{
			Start: cell.Start, End: cell.End, Text: []byte(body),
		})
		seen[key] = true
		report.AddApplied(ed.Anchor)
	}

	if len(report.Applied) == 0 {
		return report, nil // 一条都没落地就不碰原件
	}
	// excelize 可能握着该文件的句柄，而 Save 是「写临时文件再改名覆盖」：
	// Windows 上改名撞上被占用的目标会直接失败，原件反而留在原地——必须先关。
	if xl != nil {
		if err := xl.Close(); err != nil {
			return nil, fmt.Errorf("关闭读取句柄失败：%w", err)
		}
		xl = nil
	}
	for part, reps := range byPart {
		raw, _ := a.Data(part)
		a.Put(part, ooxml.Splice(raw, reps))
	}
	if err := a.Save(); err != nil {
		return nil, err
	}
	return report, nil
}

// xlsxFindCell 按 r 属性找那一格。坐标已统一成大写，比较时把原件里的写法也大写化。
//
// 属性走 xlsxSplitOpenTag 而不是子串查找：`r="` 这两个字符在别的属性值里也可能出现，
// 命中了就是把改写打到隔壁格——而那正是这套锚点唯一防得住的错。
func xlsxFindCell(raw []byte, elems []ooxml.Element, ref string) (ooxml.Element, bool) {
	for _, e := range elems {
		if e.Local != "c" {
			continue
		}
		_, attrs := xlsxSplitOpenTag(raw[e.Start:e.Open])
		for _, kv := range attrs {
			if kv[0] == "r" && strings.EqualFold(kv[1], ref) {
				return e, true
			}
		}
	}
	return ooxml.Element{}, false
}

func xlsxCellHasFormula(elems []ooxml.Element, cell ooxml.Element) bool {
	for _, e := range ooxml.InSpan(elems, cell.Start, cell.End) {
		if e.Local == "f" {
			return true
		}
	}
	return false
}

// xlsxCellBody 重写这一格的字节：样式号等其余属性照搬，只换类型与值。
//
// 数字进 <v>、文字进 <is><t>；跟着原格的类型走而不是看新值像不像数字——
// 把一格从数字改成文字时，Excel 里那个「右对齐的数字」会变左对齐，
// 这类外观漂移由用户决定，不由改写侧自作主张。
func xlsxCellBody(raw []byte, cell ooxml.Element, newVal string) (string, error) {
	open := raw[cell.Start:cell.Open]
	head, attrs := xlsxSplitOpenTag(open)
	if head == "" || len(head) < 2 {
		return "", fmt.Errorf("单元格起始标签形状不对，拒绝改写")
	}
	closeTag := "</" + head[1:] + ">"
	ref := ""
	style := ""
	for _, kv := range attrs {
		switch kv[0] {
		case "r":
			ref = kv[1]
		case "s":
			style = kv[1]
		}
	}
	if ref == "" {
		return "", fmt.Errorf("单元格元素缺少 r 属性，无法定位改写")
	}
	tag := "<" + head[1:] + ` r="` + ooxml.EscapeXMLText(ref) + `"`
	if style != "" {
		tag += ` s="` + style + `"`
	}
	for _, kv := range attrs {
		switch kv[0] {
		case "r", "s", "t":
			continue
		}
		// cm/vm 这类属性照搬（转义后重出，否则解过实体的值会写出裸 &，整个包判损坏）：
		// 丢了它们会拆掉批注与元数据的挂钩。
		tag += " " + kv[0] + `="` + ooxml.EscapeXMLText(kv[1]) + `"`
	}
	if v, ok := xlsxNumberLiteral(newVal); ok && xlsxCellWasNumeric(attrs) {
		return tag + ">" + "<v>" + v + "</v>" + closeTag, nil
	}
	tag += ` t="inlineStr">`
	return tag + "<is>" + `<t xml:space="preserve">` + ooxml.EscapeXMLText(newVal) + "</t></is>" + closeTag, nil
}

// xlsxCellWasNumeric 原格没有 t 属性或 t="n" 才算数字格。
// 其余类型（s 共享串、inlineStr、b、d、e 错误码）改完仍按文字落地。
func xlsxCellWasNumeric(attrs [][2]string) bool {
	for _, kv := range attrs {
		if kv[0] == "t" {
			return kv[1] == "n"
		}
	}
	return true
}

// xlsxNumberLiteral 认「字面量数字」：只允许可选负号 + 整数/小数/科学计数。
// 不用 strconv.ParseFloat 的判据当结论：它把 "1e999" 收进 Inf、把 "+1" 与 " 1 " 也收进来，
// 而 <v> 里出现 Inf 或带空格的数，Excel 判这个包损坏。
func xlsxNumberLiteral(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if t == "" || strings.HasPrefix(s, "+") || s != t {
		return "", false
	}
	i := 0
	if t[i] == '-' {
		i++
	}
	digits := 0
	for ; i < len(t) && t[i] >= '0' && t[i] <= '9'; i++ {
		digits++
	}
	if i < len(t) && t[i] == '.' {
		i++
		for ; i < len(t) && t[i] >= '0' && t[i] <= '9'; i++ {
			digits++
		}
	}
	if digits == 0 {
		return "", false
	}
	if i < len(t) && (t[i] == 'e' || t[i] == 'E') {
		i++
		if i < len(t) && (t[i] == '+' || t[i] == '-') {
			i++
		}
		exp := 0
		for ; i < len(t) && t[i] >= '0' && t[i] <= '9'; i++ {
			exp++
		}
		if exp == 0 {
			return "", false
		}
	}
	if i != len(t) {
		return "", false
	}
	// 科学计数交给 Excel 自己认；这里只保证它是合法字面量，不重排它的写法
	if _, err := strconv.ParseFloat(t, 64); err != nil {
		return "", false
	}
	return t, true
}

// xlsxSplitOpenTag 把起始标签拆成 `<名字` 与属性清单。
//
// 逐属性搬运而不是正则替换：t="s" 要摘掉、其余都要原样留下，
// 而属性值里可能出现 >（例如自定义格式），只按 '>' 找标签尾会把标签切短。
func xlsxSplitOpenTag(open []byte) (string, [][2]string) {
	s := string(open)
	if len(s) == 0 || s[0] != '<' {
		return "", nil
	}
	nameEnd := len(s)
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n', '>', '/':
			nameEnd = i
			i = len(s)
		}
	}
	head := s[:nameEnd]
	var attrs [][2]string
	rest := s[nameEnd:]
	for {
		rest = strings.TrimLeft(rest, " \t\r\n")
		if rest == "" || rest[0] == '>' || rest[0] == '/' {
			break
		}
		eq := strings.IndexByte(rest, '=')
		if eq < 0 {
			break
		}
		name := strings.TrimSpace(rest[:eq])
		rest = strings.TrimLeft(rest[eq+1:], " \t\r\n")
		if rest == "" || (rest[0] != '"' && rest[0] != '\'') {
			break
		}
		q := rest[0]
		end := strings.IndexByte(rest[1:], q)
		if end < 0 {
			break
		}
		attrs = append(attrs, [2]string{name, unescapeXMLAttr(rest[1 : 1+end])})
		rest = rest[1+end+1:]
	}
	return head, attrs
}

// unescapeXMLAttr 属性值里的实体还原，再重新转义输出，避免 &amp;amp; 这种二次转义。
func unescapeXMLAttr(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">").Replace(s)
}
