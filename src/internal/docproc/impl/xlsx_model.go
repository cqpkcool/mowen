// xlsx 的包内定位：工作表名 ↔ part 路径、单元格坐标与跨工作表锚点。
//
// 这一层存在的理由是同一个错法：按「第 N 张表就是 sheetN.xml」猜路径。
// 写手删过表、或者表序与文件名不同序时（Excel 自己就会产出这种情况），猜出来的路径
// 指向另一张表——读出来是对的，改写却打到隔壁表上，那是静默的错数据。
// 所以名字→路径必须由 workbook.xml + 它的关系表来说，读取与改写共用同一条解析。
package impl

import (
	"archive/zip"
	"fmt"
	"io"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

const (
	xlsxPartWorkbook = "xl/workbook.xml"
	xlsxPartRels     = "xl/_rels/workbook.xml.rels"
	// relTypeWorksheet 关系类型尾巴；chartsheet / externalLink 都不是网格数据。
	relTypeWorksheet = "/worksheet"
)

// xlsxSheetParts 从 workbook.xml 与其关系表解析出「按文件顺序的工作表名」和名→part 路径。
//
// 关系 id 在 XML 里写作 r:id，而 Node 的属性表按 local 名索引（也就是 id）；
// 只有同一元素上真的撞了裸 id 属性时才会留下带前缀的 r:id，所以两种写法都要认。
func xlsxSheetParts(wbRaw, relsRaw []byte) ([]string, map[string]string, error) {
	root, err := ooxml.ParseTree(wbRaw)
	if err != nil {
		return nil, nil, fmt.Errorf("解析工作簿失败：%w", err)
	}
	targets := map[string]string{} // rId → part 路径（只收工作表）
	// 表结构与折叠都走 ooxml 那一份（ParseRels / RelPart）：这一族现在有四个读者
	// （docx 的链接、docx 的图片、pptx 的放映序、xlsx 的工作表），各写一遍必分叉。
	for rid, r := range ooxml.ParseRels(relsRaw) {
		if !strings.HasSuffix(r.Type, relTypeWorksheet) {
			continue
		}
		targets[rid] = ooxml.RelPart("xl", r.Target)
	}
	sheets := root.FirstChild("sheets")
	if sheets == nil {
		return nil, nil, fmt.Errorf("工作簿里没有 <sheets>（不是有效的 Excel 包）")
	}
	var order []string
	byName := map[string]string{}
	for _, s := range sheets.All("sheet") {
		name := s.Attr("name")
		// 按 local 取 r:id：写 Attr("r:id") 取不到（Go 的 Space 是 URI 而不是前缀）。
		rid := s.Attr("id")
		if name == "" || rid == "" {
			continue
		}
		part, ok := targets[rid]
		if !ok {
			continue // 关系缺失的表：宁可不认，也不猜一个路径去改写
		}
		if _, dup := byName[name]; dup {
			continue // 同名表（非法包）只认第一枚，避免两条路径都能被同一个锚点名命中
		}
		order = append(order, name)
		byName[name] = part
	}
	if len(order) == 0 {
		return nil, nil, fmt.Errorf("工作簿里没有可寻址的工作表")
	}
	return order, byName, nil
}

// xlsxSheetPathsOf 只读工作簿与其关系表，解析出表名→part 路径。
func xlsxSheetPathsOf(file string) ([]string, map[string]string, error) {
	raw, err := xlsxReadParts(file, []string{xlsxPartWorkbook, xlsxPartRels})
	if err != nil {
		return nil, nil, err
	}
	return xlsxSheetParts(raw[xlsxPartWorkbook], raw[xlsxPartRels])
}

// xlsxSheetPathsOfArchive 同一套解析，作用于已经打开的包（改写侧本来就要开整包）。
//
// 两条路必须产出同一张表：读取给出的坐标与改写落点分叉时，用户看到的是一句成功的报告
// 和一格没动的表格。
func xlsxSheetPathsOfArchive(a *ooxml.Archive) ([]string, map[string]string, error) {
	wb, ok := a.Data(xlsxPartWorkbook)
	if !ok {
		return nil, nil, fmt.Errorf("包里缺少 %s（不是有效的 Excel 包）", xlsxPartWorkbook)
	}
	rl, _ := a.Data(xlsxPartRels) // 关系表缺席时下面会报「没有可寻址的工作表」
	return xlsxSheetParts(wb, rl)
}

// xlsxReadParts 只把点名的 part 解出来。
//
// 读取路径上不用 ooxml.Open：那个把整包（含图片）都读进内存，而这里只要工作表 XML。
// 上传转换是热路径，几百兆带图的表不该为此把内存吃满。
func xlsxReadParts(file string, want []string) (map[string][]byte, error) {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("打开 Excel 包失败（不是有效的 Excel 包 .xlsx/.xlsm/.xlt/.xltm/.xlam，或它是 .xls 旧二进制格式）：%w", err)
	}
	defer zr.Close()
	need := make(map[string]bool, len(want))
	for _, w := range want {
		need[w] = true
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		if !need[f.Name] || strings.HasSuffix(f.Name, "/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("读取 %s 失败：%w", f.Name, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, xlsxPartLimit))
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("读取 %s 失败：%w", f.Name, err)
		}
		out[f.Name] = data
	}
	return out, nil
}

// xlsxPartLimit 单个 part 的读取上限（256 MiB）。
// 上限存在的理由：一张畸形表能把内存吃到机器扛不住，而那份内容本来也渲染不完。
const xlsxPartLimit = 256 << 20

// xlsxFormulaSheets 标记哪些工作表里出现过公式单元格。
//
// 只给「有没有」不给坐标：逐格定位要把整张 sheet XML 建成树，
// 而这条信息的全部用途就是提醒「公式格的显示值是缓存结果，改写会被拒绝」——
// 真去改那一格时，改写侧本来就会逐格判定，不必在这里预支成本。
func xlsxFormulaSheets(file string, order []string, byName map[string]string) map[string]bool {
	out := make(map[string]bool, len(order))
	parts := make([]string, 0, len(order))
	for _, n := range order {
		parts = append(parts, byName[n])
	}
	raw, err := xlsxReadParts(file, parts)
	if err != nil {
		return out
	}
	for _, n := range order {
		body := raw[byName[n]]
		if len(body) == 0 {
			continue
		}
		out[n] = xlsxHasFormulaTag(body)
	}
	return out
}

// xlsxHasFormulaTag 在 XML 字节里找 <f> 元素起始标签。
//
// 不能直接找 "<f"：worksheet 里 <filter>、<filters> 也以它开头，
// 命中那些会凭空报出「本表含公式」。判据是紧跟的那一个字符必须是空格、> 或 /。
func xlsxHasFormulaTag(raw []byte) bool {
	for i := 0; i+1 < len(raw); i++ {
		if raw[i] != '<' || raw[i+1] != 'f' {
			continue
		}
		switch next := i + 2; {
		case next < len(raw) && (raw[next] == ' ' || raw[next] == '>' || raw[next] == '/'):
			return true
		}
	}
	return false
}

// xlsxRef 一个单元格坐标：可选的工作表名 + 去掉 $ 的 A1 记法。
type xlsxRef struct {
	Sheet string // 空串＝锚点没带表名
	Cell  string
}

// parseXlsxRef 解析锚点。
//
// 解析不动就报出来，不许当成「第 0 格」——那会把改写打到文档里第一个匹配的位置上。
// 表名取最后一个 !：Excel 的表名本身允许带 !（如 Sheet!1），只切第一个会把坐标拆错。
func parseXlsxRef(anchor string) (xlsxRef, error) {
	s := strings.TrimSpace(anchor)
	if s == "" {
		return xlsxRef{}, fmt.Errorf("锚点为空")
	}
	var sheet, cell string
	if i := strings.LastIndex(s, "!"); i >= 0 {
		sheet, cell = s[:i], s[i+1:]
		if q := strings.LastIndex(sheet, "'"); q >= 0 && strings.Contains(sheet, "'") {
			sheet = strings.Trim(sheet, "'") // Excel 的引号写法：'My Sheet'!B3
		}
	} else {
		cell = s
	}
	cell = strings.ToUpper(strings.ReplaceAll(cell, "$", ""))
	if cell == "" {
		return xlsxRef{}, fmt.Errorf("锚点 %q 里没有单元格坐标", anchor)
	}
	if !xlsxCellPattern(cell) {
		return xlsxRef{}, fmt.Errorf("锚点 %q 不是单元格坐标（应为 A1 记法，如 B3 或 Sheet1!B3）", anchor)
	}
	return xlsxRef{Sheet: sheet, Cell: cell}, nil
}

// xlsxCellPattern 一列字母 + 一行数字，除此之外都不认。
// 判到字母段的上限（列名最长 3 个字母，XFD 之内）而不是整串长度：
// `A1234567890` 那种超长行号会溢出坐标转换，报错比截断诚实。
func xlsxCellPattern(s string) bool {
	i := 0
	for i < len(s) && s[i] >= 'A' && s[i] <= 'Z' {
		i++
	}
	if i == 0 || i > 3 || i == len(s) {
		return false
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// xlsxCellText 把「网格里渲染出来的样子」还原回单元格的真实文本。
//
// 两侧都必须比这个：agent 的 OldText 是从网格抄回来的，而网格里换行写成 <br>、
// 竖线写成 \|（管道表放不下它们）。归一化只做渲染的逆操作，不做别的——
// 判 stale 的边界是「这一格现在到底写着什么」，口径一分叉就会把正确的改写拒掉，
// 或者反过来，把过期的锚点放行。
func xlsxCellText(s string) string {
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "\\|", "|")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// xlsxCellToMD 一个显示值 → 管道表里的一格。
func xlsxCellToMD(v string) string {
	v = strings.ReplaceAll(v, "\r\n", "\n")
	v = strings.ReplaceAll(v, "\r", "\n")
	v = strings.ReplaceAll(v, "|", "\\|")
	return strings.ReplaceAll(v, "\n", "<br>")
}

// xlsxSheetArg 把锚点里的表名落到具体某一张表上。
//
// 多表时不带表名的锚点一律拒：默认「第一张表」看着方便，
// 实际是把一次改写打到用户没指的那张表上，而报告里只显示 B3——没人看得出来。
func xlsxSheetArg(ref xlsxRef, order []string, byName map[string]string) (string, error) {
	if ref.Sheet != "" {
		if _, ok := byName[ref.Sheet]; !ok {
			// 再按大小写不敏感兜一次：Excel 的公式里表名不分大小写，agent 抄的是公式写法
			for n := range byName {
				if strings.EqualFold(n, ref.Sheet) {
					return n, nil
				}
			}
			return "", fmt.Errorf("工作簿里没有名为 %s 的工作表（现有：%s）", ref.Sheet, strings.Join(order, " / "))
		}
		return ref.Sheet, nil
	}
	if len(order) > 1 {
		return "", fmt.Errorf("这份工作簿有 %d 张表，锚点必须写明工作表（如 %s!%s），否则打不到你要的那张",
			len(order), order[0], ref.Cell)
	}
	return order[0], nil
}

// xlsxUnsupportedWrite 单独成一条：注册表按 Supports 建表，
// 而这一格的错误文案要带上「为什么不做」，否则用户只会看到一句干巴巴的不支持。
func xlsxUnsupportedWrite() error {
	return fmt.Errorf("%w: write 不支持对 .xlsx 做此操作（把 Markdown 整表重写回 xlsx 会掉公式、合并单元格与条件格式，"+
		"要改内容请用定点改写 doc_patch；要新建表请写出 .md 或 .csv）", spi.ErrUnsupportedCap)
}
