// Package docbin Word 97-2003 二进制格式（.doc，[MS-DOC]）的只读解析器。
//
// 它是 wordcraft crates/docbin 的移植件，口径逐条对齐那边：结构判据抄自规范、
// 数值来自那一份真实实现，畸形输入给出降级或错误而绝不 panic。与那边的差异是刻意的：
// 这边只交出一份**扁平的段落序列**（含表格成员关系与合并区间），
// 排版形状、Markdown 出口与样式名判据都留在 impl 那一边——两族（OOXML 与这份）
// 在那儿收敛成同一个 mdSink，块形状不会分叉。
//
// 覆盖范围（诚实边界，越界的每一族都出一条 warning 点名数量，不静默）：
//   - 读：主文档正文、内联格式、段落样式名与大纲级别、表格与横向合并、HYPERLINK 域；
//   - 不读：加密件（直接拒绝）、页眉页脚与脚注尾注正文（在别的子文档里）、
//     Data 流里的图片、浮动图形、列表编号的**画法**（只给层级与列表号）。
package docbin

import (
	"fmt"
	"os"
)

// Run 一段同样式的文字。
//
// 这是 .doc 这一侧的「run」：老格式没有 run 对象，它是遍历 CP 时按格式边界切出来的，
// 所以切得比 docx 的 <w:r> 更碎（每变一次格式才断一次，与 wordcraft 的 ParaBuild 同规则）。
type Run struct {
	Text        string
	Bold        bool
	Italic      bool
	Underline   bool
	Strike      bool
	Superscript bool
	Font        string
	// Link 非空表示这一段来自 HYPERLINK 域的结果文字，值是目标（内部跳转是 "#书签名"）。
	Link string
}

// Merge 横向合并覆盖的格号区间 [First, Lim)。
type Merge struct {
	First, Lim uint8
}

// Para 一个段落，含它在表格里处于什么位置。
//
// 表格不在这里拼成行列：一个段落标记说「我在表格里 / 我是格末 / 我是行末」，
// 拼形状归 impl（与 docx 的 w:tbl 走同一个表格出口）。两处各拼一份就会各错一种。
type Para struct {
	Runs      []Run
	StyleName string

	// HasOutline/OutlineLvl：段落标记上直接写了大纲级别（sprmPOutLvl）。
	// 它压过样式链上的级别；0 起算，8 是正文级（不是标题），判形状的那一步在 impl.styles。
	HasOutline bool
	OutlineLvl int

	InTable    bool // sprmPInTable
	RowEnd     bool // sprmPTtp：本段的标记同时是行末标记
	CellMark   bool // 标记本身是 0x07（单元格结束）
	SectionEnd bool // 标记本身是 0x0C（这一节到此结束）
	Depth      int  // sprmPItap：表格嵌套深度；>1 时上层降级成普通段落
	Merges     []Merge
	ListID     int // sprmPIlfo 折出的列表号；0 = 不在列表里
	ListLevel  int // sprmPIlvl
}

// Text 整段文字（不含格式）。
func (p Para) Text() string {
	var total int
	for _, r := range p.Runs {
		total += len(r.Text)
	}
	var b []byte
	b = make([]byte, 0, total)
	for _, r := range p.Runs {
		b = append(b, r.Text...)
	}
	return string(b)
}

// StyleEntry 一条样式：判「这是标题几、是引用还是代码」的原料。
//
// 刻意不给 Markdown 结论：那三条判据（大纲优先于样式名、中文名与罗马数字、basedOn 一跳）
// 全仓只有一个出处，在 impl.docx_model 里。这里只交出厂。
type StyleEntry struct {
	Name       string // 样式原名，也是本模块的键
	BasedOn    string // 父样式原名，空表示没有
	Type       string // paragraph / character / table / numbering
	HasOutline bool
	OutlineLvl int
}

// Doc 一份读出来的 .doc。
type Doc struct {
	Paras    []Para
	Styles   []StyleEntry
	Warnings []string
	// kinds 是「丢掉的其它控制字符」按码点的分布。
	// 刻意不导出也不写进 warning：用户能行动的是「有几张图不见了」，不是 0x0E 的个数；
	// 但排查一份读歪了的文档时，这个分布是唯一能说明「那 150 个占位符是什么」的东西，
	// 所以它必须留在结果里，由本包的测试读（同包才读得到，外面读不到也就不会被当成接口）。
	kinds map[rune]int
}

// drops 被有意丢弃的东西的计数：降级必须报得出数量，否则「这文档本来就没什么图」
// 与「图被我们吞了」在用户那边是同一个结论。
type drops struct {
	pictures int
	notes    int
	drawn    int
	other    int
	fields   int
}

// reader 一次读取的全部旁证。
type reader struct {
	word   []byte
	pieces *pieceTable
	chpxB  *bins
	papxB  *bins
	fonts  []string
	styles sheet
	drops  drops
	// otherKinds 与 drops.other 同一批字符，只是按码点记账，供 kinds 用。
	otherKinds map[rune]int
}

// Read 从磁盘路径读一份 .doc。
func Read(path string) (*Doc, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读不了这个 .doc 文件：%v", err)
	}
	return Parse(data)
}

// Parse 从字节读一份 .doc。
//
// 顺序抄自 wordcraft crates/docbin/src/lib.rs:73-120：容器 → FIB → 表流 → piece 表 →
// 字体/样式/两张 bin 表 → 遍历。前面任何一步给出的是错误就到此为止，
// 后面每一步给不出东西都只是降级（少一类信息，正文照旧）。
func Parse(data []byte) (*Doc, error) {
	sm, err := openStreams(data)
	if err != nil {
		return nil, err
	}
	f, err := parseFib(sm.word)
	if err != nil {
		return nil, err
	}
	if f.encrypted {
		// 加密件在这里必须拒绝：继续往下读出来的不是乱码就是半个结构，
		// 而一份看起来正常的 Markdown 会让人以为这份文档本来就没几张表。
		return nil, fmt.Errorf("这份 .doc 带密码保护（加密或混淆），不读也不猜")
	}
	table := sm.tableStream(f.whichTblStm)

	// piece 表是唯一没有退路的结构：没有它一个字符都定位不了。
	fcClx, lcbClx, ok := f.pair(pairClx)
	if !ok || lcbClx == 0 {
		return nil, fmt.Errorf("这份 .doc 的 FIB 里没有 piece 表（Clx），正文一个字符都定位不了")
	}
	pieces, err := parsePieceTable(table, fcClx, lcbClx)
	if err != nil {
		return nil, err
	}

	// 其余四件都是「缺了只是少一类信息」。
	fonts := []string{}
	if fc, lcb, ok := f.pair(pairSttbfFfn); ok {
		fonts = parseFonts(table, fc, lcb)
	}
	var raw []rawStyle
	if fc, lcb, ok := f.pair(pairStshf); ok {
		if raw, err = parseStsh(table, fc, lcb); err != nil {
			return nil, err
		}
	}
	r := &reader{
		word:       sm.word,
		pieces:     pieces,
		chpxB:      &bins{},
		papxB:      &bins{},
		fonts:      fonts,
		otherKinds: map[rune]int{},
	}
	if fc, lcb, ok := f.pair(pairPlcfBteChpx); ok {
		if r.chpxB, err = parseBins(table, fc, lcb); err != nil {
			return nil, err
		}
	}
	if fc, lcb, ok := f.pair(pairPlcfBtePapx); ok {
		if r.papxB, err = parseBins(table, fc, lcb); err != nil {
			return nil, err
		}
	}
	r.styles = buildSheet(raw)

	doc := &Doc{Styles: r.styles.entries, kinds: r.otherKinds}
	// 只走主文档那一段 CP：脚注、页眉页脚、批注、尾注、文本框各在自己的子文档里，
	// 与正文共用同一张 piece 表，起始位置就是主文档之后的累加（lib.rs:128-131）。
	doc.Paras = r.walk(0, f.ccp.text)
	doc.Warnings = append(doc.Warnings, r.boundaryWarnings(f)...)
	if len(doc.Paras) == 0 {
		doc.Warnings = append(doc.Warnings, "主文档正文为空：可能是空白文档，也可能这份文件的正文 piece 指向的内容读不出来")
	}
	return doc, nil
}

// boundaryWarnings 把「这一族没做」的每一头按数量说出来。
func (r *reader) boundaryWarnings(f *fib) []string {
	var out []string
	if n := r.drops.pictures; n > 0 {
		out = append(out, fmt.Sprintf("正文里有 %d 处内联图片：.doc 的图存进 Data 流，本次转换未解出，Markdown 里没有它们的引用", n))
	}
	if n := r.drops.notes; n > 0 {
		out = append(out, fmt.Sprintf("正文里有 %d 处脚注/尾注引用：注的正文另存一处，本次未并入，引用位置的文字已丢弃", n))
	}
	if n := r.drops.drawn; n > 0 {
		out = append(out, fmt.Sprintf("正文里有 %d 处浮动对象锚点（文本框、浮动图片）：本次未并入", n))
	}
	if n := r.drops.fields; n > 0 {
		out = append(out, fmt.Sprintf("有 %d 处域（目录、页码、交叉引用）：只并入了域结果文字，域代码未并入", n))
	}
	if n := r.drops.other; n > 0 {
		out = append(out, fmt.Sprintf("有 %d 个 Word 内部占位控制字符被丢弃", n))
	}
	if n := f.ccp.others(); n > 0 {
		out = append(out, fmt.Sprintf("页眉页脚、脚注、批注、文本框这些子文档共 %d 个字符未并入（只读了主文档正文）", n))
	}
	if len(r.fonts) == 0 {
		out = append(out, "缺字体表：等宽字体那类判据（代码字体）在段落上看不见")
	}
	return out
}
