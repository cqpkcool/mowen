// 读数：一张工作表的版面事实，全部来自 excelize 的读侧 API。
package sheetproc

import (
	"sort"
	"strings"

	"github.com/xuri/excelize/v2"
)

// sheetModel 一张表画得出来的全部依据。
//
// 行与列都按**画出来的顺序**存（下标 0 就是页面上第 0 根轨道），
// 但每个 gridRow 自带 Excel 行号、每个 gridCell 自带 A1 坐标：
// 被跳过的空行与被隐藏的行不占轨道，却必须让页面上仍数得出「这是第 12 行」。
type sheetModel struct {
	name    string
	index   int
	visible bool

	rows     []gridRow
	colCount int
	// colWidthChars 按轨道下标存，单位是 xlsx 自己的「字符数」——不在这里换成像素。
	colWidthChars []float64
	colHidden     []bool
	// tracks 画得出来的列轨道（0-based 列下标，按 Excel 列序），隐藏列不在里面。
	// 页面上 `<col>` 与 `<td>` 必须数同一份轨道，否则一列隐藏就把后面所有格子的列宽错位；
	// 合并区的 colspan/rowspan 也只能按这份数出来算（Excel 里隐藏列不占地面）。
	tracks []int
	// rowNums 画得出来的 Excel 行号（升序）：算 rowspan 用它，隐藏行与闸外的行都不在。
	rowNums []int

	frozenRows int
	frozenCols int
	// frozenAnchor 冻结分界左上角那个格（如 C3）：随 SheetBrief 递给前端，
	// 页面上要说清「冻在第几格」，否则用户只看到两道粗线、不知道文件里写的是什么。
	frozenAnchor string

	// rowLevels 每行的 outlineLevel（下标＝Excel 行号-1，越界读 0）。
	// 存整张表而不是只存**画得出来**的那些行：隐藏行与撞闸之外的行在文件里同样带着层级，
	// 参考那边问层级是按行号问内核、不问「这行画没画」（源: main.rs:1939-1946 那个 get_level 闭包）。
	rowLevels []int
	// summaryBelow＝outlinePr@summaryBelow。属性没写按 Excel 的缺省 true（汇总行在明细下方）。
	// 参考的内核没解析这一枚、把方向写死成 false（源: main.rs:1949-1952 那条 TODO，
	// 它举的样本是 summaryBelow="0" 的那份稿子）；我们读得到这个属性（excelize 的
	// SheetPropsOptions.OutlineSummaryBelow），就按文件里写的走，不跟着写死。
	summaryBelow bool
	// levelsRead＝这一趟读没读行层级：xlsx 读，.xls 这一族还没接（警告在 sheetHTML 那一头）。
	levelsRead bool
	// outlineRows＝文件里写了 outlineLevel>0 的行数；collapseBtns＝其中真该画折叠钮的汇总行数。
	// 两枚都要落纸点名：只画钮不报数的话，用户看见 0 枚钮时分不清「表里没分组」还是「我们没读」。
	outlineRows  int
	collapseBtns int
	// collapsedGroups＝明细在文件里就整组藏着、因此**不画钮**的组数。
	// 单独计数的理由与上面同一条：那一组的行预览压根没读进来（隐藏行不画是既有口径），
	// 钮点开变不出内容＝假旋钮，所以不画；但沉默会让用户以为「表里没这一组」。
	collapsedGroups int
	lastRowNum      int // 扫到的最后一个 Excel 行号（含隐藏行）：scanGroupRows 的 maxRow 上界
	// hiddenRowNums 文件里带 hidden="1" 的行号。隐藏行整行不画（既有口径），但折叠钮要分清
	// 「这一组本来就藏着」与「这一组展开着、用户可以折起来」——不然那枚钮就是假的。
	hiddenRowNums map[int]bool
	// collapse 这张表的折叠钮清单（按汇总行号升序）：loadSheet 里算一次，画的时候只查表。
	collapse []collapseGroup

	// 缺省字体与缺省文字色：整张表的 ch 单位、字号与继承色由它定（见包注释那条「前提随之而来」）。
	// 这一件衣服由 sheetHTML 从解码器取（0 号样式），不在这里另解一遍。
	defFamily string
	defSizePt float64
	defColor  string

	cellsDrawn  int
	hiddenRows  int
	hiddenCols  int
	indentCells int // 写着缩进级数的格数：CSS 侧没有可信的一级等于几字宽，见 sheetHTML 那条警告

	rowCut int // 撞闸的行号（0＝没撞）
	colCut int // 撞闸的列序（1-based 列字母序号，0＝没撞）
	// 撞闸那句警告要报出**这一趟生效**的闸值。报缺省常量是错的：调用方把 max_rows 调到 2
	// 时，页面上会说「超过 3000 行的闸」，而用户数得出来的只有 2 行。
	maxRows int
	maxCols int
}

type gridRow struct {
	num      int // Excel 行号，1-based
	heightPt float64
	outline  int // 这一行的 outlineLevel（0＝没分组）：折叠钮与层级缩进按它走
	cells    []gridCell
}

type gridCell struct {
	ref  string // A1 记法，与 docproc 的改写锚点同源
	col  int    // 1-based 列序（只在算 colspan 与字母时用）
	text string
	xfID int
	// mergeEndCol/mergeEndRow：这一格是某个合并区的起点时，记下区右下角的 Excel 坐标（0＝不是起点）。
	// 存坐标而不是存跨度，是因为跨度要到画的时候才数得出：中间藏着列、或区撞了闸时，
	// Excel 占的地面比坐标格子少，把 xlsx 的格数直接写进 colspan 会让整行往右错位。
	mergeEndCol, mergeEndRow int
	// covered 为真＝这一格被左上方某格的合并接管，自己不画（Excel 里它根本没有自己的边框）。
	covered bool
}

// loadSheet 读一张表。
//
// 顺序是有意的：先拿内容定列数，再按列数去问列宽与可见性——反过来就得猜一个上界，
// 而猜出来的那一截会真的画到页面上。
func loadSheet(f *excelize.File, name string, idx, maxRows, maxCols int) (*sheetModel, error) {
	m := &sheetModel{name: name, index: idx, maxRows: maxRows, maxCols: maxCols}
	// 「读过了」与「读到了非零层级」是两回事，必须分开记：
	// 一张空的 xlsx 里 rowLevels 也是 nil，拿它当「没接这一族」的判据就会对着 xlsx 说假话。
	m.levelsRead = true
	if vis, err := f.GetSheetVisible(name); err == nil {
		m.visible = vis
	} else {
		m.visible = true // 问不出来按可见处理：宁可多画一张，也不静默少画
	}
	// 分组方向：outlinePr@summaryBelow。属性没写时 Excel 的缺省是「汇总行在明细下方」＝true，
	// 问不到表性也按 true 走（与 Excel 一致），不跟着参考那边写死 false（那边是内核没解析，
	// 见本文件 summaryBelow 那条注释与 main.rs:1949-1952 的 TODO）。
	m.summaryBelow = true
	if pr, perr := f.GetSheetProps(name); perr == nil && pr.OutlineSummaryBelow != nil {
		m.summaryBelow = *pr.OutlineSummaryBelow
	}

	it, err := f.Rows(name)
	if err != nil {
		return nil, err
	}
	defer it.Close()

	// 内容行先按 Excel 行号存起来，等合并区读完之后再一起排序落轨道。
	//
	// 行号取的是迭代趟数，不是数组下标：excelize 的 Rows 每前进一步对应一个行号，
	// 中间没有 <row> 元素的那些行也会各占一步（Columns 回空），所以 rn 就是 Excel 行号。
	// 这一条错了，预览上的 A3 就会变成第 2 道，抄去改写打到隔壁而两边都报成功。
	content := map[int]gridRow{}
	maxSeen := 0 // 见过的最宽那一行；隐藏行也计入：藏一行不该让整张表少一列
	mergePad := map[int]int{}
	rn := 0
	for it.Next() {
		rn++
		cols, cerr := it.Columns()
		if cerr != nil {
			return nil, cerr
		}
		if len(cols) > maxCols {
			// 闸切在列上：从第 maxCols+1 列起不画，页面上那一列的字母也要一起消失——
			// 留着空轨道反而像「文件里有这列而预览没画出来」。
			if m.colCut == 0 {
				m.colCut = maxCols + 1
			}
			cols = cols[:maxCols]
		}
		if len(cols) > maxSeen {
			maxSeen = len(cols)
		}
		// 行层级要在「隐藏行 continue」**之前**取：文件里把一组明细折起来时，
		// 表达就是 outlineLevel>0 加 hidden="1" 这一对，先 continue 就永远读不到被折住的那些级，
		// 于是页面上既画不出折叠钮、也说不清「这里有 N 行是被分组藏住的、不是没有数据」。
		// 层级不吃迭代器那份 RowOpts：excelize v2.11 的 extractRowOpts（rows.go:206-217）
		// 只往里填样式号、hidden 与高度，OutlineLevel 一枚都没赋过——照着它读，
		// 整张表永远「没分组」而且不报错（批次 49 点名的那类「被中间层挡住」，这一枚是现场证据）。
		// 改成按 Excel 行号现问文件：稀疏表上实测对得上（只有 <row r="5" outlineLevel="1"> 时
		// 第 5 行回 1、其余回 0），判据在 TestLoadSheetReadsSparseOutline。
		lvlRaw, lerr := f.GetRowOutlineLevel(name, rn)
		if lerr != nil {
			lvlRaw = 0 // 问不到就当没分组：与参考那边拿不到数回 0 同口径（源: main.rs:1941-1943）
		}
		lvl := int(lvlRaw)
		m.setLevel(rn, lvl)
		if lvl > 0 {
			m.outlineRows++
		}
		if rn > m.lastRowNum {
			m.lastRowNum = rn
		}
		// 隐藏与否取迭代器自己从 `<row>` 元素上读到的属性，不用 GetRowVisible：
		// 后者在「这一行根本没有 <row> 元素」时回 (false, nil)（本机实测），
		// 而 XML 里没有 row 元素是稀疏表的常态——照它判就会把每一截空档都报成隐藏行。
		// 残留的一处不精确要说明白：区间上的那一行没有元素时，迭代器递回的是下一枚
		// <row> 的属性，所以「空档紧跟在一枚被隐藏的行之前」这一种形状会多跳一行。
		// 它要求被隐藏的那行整行没写字，而 Excel 里那种行本来就只剩一条细线。
		if it.GetRowOpts().Hidden {
			m.hiddenRows++
			if m.hiddenRowNums == nil {
				m.hiddenRowNums = map[int]bool{}
			}
			m.hiddenRowNums[rn] = true // 折叠钮要认得「这组明细本来就没画」，见 hiddenRowNums 那条
			continue
		}
		height, herr := f.GetRowHeight(name, rn)
		if herr != nil {
			height = 0 // 问不到就交给 CSS 自己按内容排，不编一个磅值
		}
		row := gridRow{num: rn, heightPt: height, outline: lvl, cells: make([]gridCell, 0, len(cols))}
		for c, txt := range cols {
			ref, refErr := excelizeCellName(c+1, rn)
			if refErr != nil {
				continue // 坐标算不出来＝这一格连锚点都没有，画了也没法定点改写
			}
			if strings.TrimSpace(txt) == "" {
				// 空格仍然要一格（它带着自己的衣服：底色与边框就在这儿），只是不进 cellsDrawn 那笔账。
				row.cells = append(row.cells, gridCell{ref: ref, col: c + 1, xfID: xfOf(f, name, ref)})
				continue
			}
			row.cells = append(row.cells, gridCell{ref: ref, col: c + 1, text: txt, xfID: xfOf(f, name, ref)})
			m.cellsDrawn++
		}
		content[rn] = row
		if len(content) >= maxRows {
			if it.Next() {
				m.rowCut = rn + 1
			}
			break
		}
	}
	if err := it.Error(); err != nil {
		return nil, err
	}

	regions := mergeBoundsOf(f, name)
	for _, rg := range regions {
		if rg.c2 > m.colCut && m.colCut > 0 {
			continue // 区整个在闸外：它的头都画不出，跨度自然也不算
		}
		for r := rg.r1; r <= rg.r2; r++ {
			if rg.c2 > mergePad[r] {
				mergePad[r] = minInt(rg.c2, maxCols)
			}
		}
	}

	// 列轨道数取「内容里最宽的那一行」与「合并区伸到的那一列」里更大的一个：
	// 一个 A1:H2 的区即使整片没写字，Excel 也照样给出 H 列那截地面。
	colCount := maxSeen
	for _, c := range mergePad {
		if c > colCount {
			colCount = c
		}
	}
	if colCount > maxCols {
		if m.colCut == 0 {
			m.colCut = maxCols + 1
		}
		colCount = maxCols
	}
	m.colCount = colCount
	m.colWidthChars = make([]float64, colCount)
	m.colHidden = make([]bool, colCount)
	for i := 0; i < colCount; i++ {
		col, err := excelizeColName(i + 1)
		if err != nil {
			m.colWidthChars[i] = -1
			continue
		}
		w, werr := f.GetColWidth(name, col)
		if werr != nil {
			w = -1 // 问不到＝交给浏览器的 auto 布局，见 html.go 里那条 width 判空
		}
		m.colWidthChars[i] = w
		if vis, verr := f.GetColVisible(name, col); verr == nil && !vis {
			m.colHidden[i] = true
			m.hiddenCols++
		}
	}
	// 轨道表只算一次：colgroup、thead、每一行的 td、冻结列的 left、合并区的 colspan 都从它读，
	// 少一处用这份数就会出现「列宽对不上格子」的错位，而那种错在页面上像数据错了。
	m.tracks = make([]int, 0, colCount)
	for i := 0; i < colCount; i++ {
		if !m.colHidden[i] {
			m.tracks = append(m.tracks, i)
		}
	}

	// 落轨道：内容行按行号升序，再补上合并区伸出来、而 XML 里没有 <row> 的那些行。
	nums := make([]int, 0, len(content)+len(mergePad))
	for n := range content {
		nums = append(nums, n)
	}
	for n := range mergePad {
		if _, has := content[n]; !has {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	if len(nums) > maxRows {
		if m.rowCut == 0 || nums[maxRows] < m.rowCut {
			m.rowCut = nums[maxRows]
		}
		nums = nums[:maxRows]
	}
	m.rows = make([]gridRow, 0, len(nums))
	m.rowNums = make([]int, 0, len(nums))
	for _, n := range nums {
		if r, has := content[n]; has {
			m.rows = append(m.rows, r)
			m.rowNums = append(m.rowNums, n)
			continue
		}
		// 合并区伸出来的这些行在 XML 里没有 <row> 元素，而 Excel 照样给它们地面：按可见画。
		// 这里不问 GetRowVisible——它对没有元素的行回 false（本机实测），照它判会把每行都当成藏着。
		height, herr := f.GetRowHeight(name, n)
		if herr != nil {
			height = 0
		}
		row := gridRow{num: n, heightPt: height, outline: m.level(n), cells: make([]gridCell, 0, mergePad[n])}
		for i := 0; i < mergePad[n]; i++ {
			ref, err := excelizeCellName(i+1, n)
			if err != nil {
				break
			}
			// 这些格一律是空格：它们的存在只是为了让被接管的格有位可标，以及让区的头尾对得上轨道。
			row.cells = append(row.cells, gridCell{ref: ref, col: i + 1, xfID: xfOf(f, name, ref)})
		}
		m.rows = append(m.rows, row)
		m.rowNums = append(m.rowNums, n)
	}

	applyMerges(m, regions)

	// 折叠钮清单在这里算一次（不在画的时候算）：那一趟要按整张表的行层级与 summaryBelow 走，
	// 而画的时候手里只有当前这一行，逐行现算会把每一组重复数一遍。
	m.collapse = m.collapsePlan()
	for _, g := range m.collapse {
		if g.CollapsedInFile {
			m.collapsedGroups++ // 文件里已折叠：只计数，不给钮（见 collapsedGroups 那条）
			continue
		}
		m.collapseBtns++
	}

	if p, perr := f.GetPanes(name); perr == nil && p.Freeze {
		m.frozenRows, m.frozenCols = p.YSplit, p.XSplit
		m.frozenAnchor = p.TopLeftCell
	}
	return m, nil
}

// mergeBounds 一个合并区的四条边（Excel 1-based 坐标）。
type mergeBounds struct{ c1, r1, c2, r2 int }

// mergeBoundsOf 读出合并区的边界。
//
// 读成坐标而不是直接落成跨度，是因为「这一格占几道地面」要到画的时候才数得出：
// 中间藏着列、或区撞了闸时，Excel 给的地面比坐标格子少。
func mergeBoundsOf(f *excelize.File, sheet string) []mergeBounds {
	regions, err := f.GetMergeCells(sheet, true)
	if err != nil || len(regions) == 0 {
		return nil
	}
	out := make([]mergeBounds, 0, len(regions))
	for _, rg := range regions {
		axis := strings.SplitN(rg.GetStartAxis()+":"+rg.GetEndAxis(), ":", 2)
		if len(axis) != 2 {
			continue
		}
		c1, r1, e1 := excelizeCoords(axis[0])
		c2, r2, e2 := excelizeCoords(axis[1])
		if e1 != nil || e2 != nil || c2 < c1 || r2 < r1 {
			continue // 读不出坐标的区跳过：宁可少一次合并，也不把跨度安到猜的位置上
		}
		out = append(out, mergeBounds{c1: c1, r1: r1, c2: c2, r2: r2})
	}
	return out
}

// xfOf 一格穿的那件衣服的编号。取不到当 0 号（缺省样式）——这是 xlsx 自己的缺省语义，
// 文件里没写 s 属性的格子本来就用 0 号。
func xfOf(f *excelize.File, sheet, ref string) int {
	id, err := f.GetCellStyle(sheet, ref)
	if err != nil {
		return 0
	}
	return id
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// applyMerges 把合并区落成「起点格记住区右下角 + 其余格被接管」。
//
// 被接管的标记与起点在不在画出来的网格里无关：起点那行被隐藏时，区里其余的格照样
// 不该自己占一道（Excel 会整块消失，但那一块的格内容本来也是空的）。
func applyMerges(m *sheetModel, regions []mergeBounds) {
	if len(m.rows) == 0 {
		return
	}
	rowAt := map[int]int{} // Excel 行号 → m.rows 下标
	for i, r := range m.rows {
		rowAt[r.num] = i
	}
	for _, rg := range regions {
		if i, ok := rowAt[rg.r1]; ok && rg.c1-1 < len(m.rows[i].cells) {
			c := &m.rows[i].cells[rg.c1-1]
			c.mergeEndCol, c.mergeEndRow = rg.c2, rg.r2
		}
		for rr := rg.r1; rr <= rg.r2; rr++ {
			j, has := rowAt[rr]
			if !has {
				continue // 中间的行可能整行是空的（没画进轨道），被接管的格自然也不存在
			}
			for cc := rg.c1; cc <= rg.c2; cc++ {
				if rr == rg.r1 && cc == rg.c1 {
					continue
				}
				if cc-1 >= len(m.rows[j].cells) {
					continue
				}
				m.rows[j].cells[cc-1].covered = true
			}
		}
	}
}

// excelizeCellName / excelizeColName / excelizeCoords 是对 excelize 那三个坐标函数的薄封装。
//
// 为什么不自己拼字母：docproc 的改写锚点吃的是同一套 A1 记法，两边各数一遍迟早分叉，
// 而分叉的症状是「预览上抄来的坐标被说不存在」——看着像前端的错。
func excelizeCellName(col, row int) (string, error) { return excelize.CoordinatesToCellName(col, row) }

func excelizeColName(col int) (string, error) {
	ref, err := excelize.CoordinatesToCellName(col, 1)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(ref, "0123456789"), nil
}

func excelizeCoords(ref string) (int, int, error) { return excelize.CellNameToCoordinates(ref) }
