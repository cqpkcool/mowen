// Package sheetproc 把一份 .xlsx 画成带版式的 HTML 网格：列宽、行高、合并、填充、字体与冻结分界。
//
// 为什么单开一包而不并进 wordproc：wordproc 的一台 Engine 要同时交出 Edit / Format / Type /
// Measure / RenderHTML 五档（见 wordproc/registry.go 那五条循环），而 xlsx 在这一族里只有
// 「画出来」这一档有真读数。并进去就得给另外四档各挂一台永远回「不支持」的机器——那正是
// wordproc 包文档开头明令反对的那个形状（它当初就是为躲这件事才从 docproc 分出来的）。
//
// 与 docproc 的分工照旧成两条：docproc 管「这格里写着什么字」（Markdown 网格、按坐标定点改写），
// 这一包管「这格穿什么衣服、占多宽、和谁合并」。两边的单元格记法必须同源，否则预览上的坐标
// 抄去改写就打偏——这条对照钉在 html_test.go 的 TestRenderedRefsMatchDocprocAnchors。
//
// 单位口径（一件事一把尺子，别处不许再换算第二遍）：
//   - 列宽：xlsx 存的是「数字 0 的个数」。CSS 写成 calc(Nch + 5px)：ch 恰好就是当前字体里数字 0
//     的前进宽度，也就是 Excel 那条 px = round(N×mdw + 5) 公式里的 mdw。于是换算发生在浏览器里、
//     用真的那枚字体度量，而不是我们在 Go 里替 Excel 猜一个 7 像素。
//     前提随之而来：网格自身的 font-size 必须是工作簿缺省字号（缺省样式的字体），否则 ch 就不是
//     Excel 说的那个 0 宽。见 html.go 里 table 那一条 inline 样式的出处。
//   - 行高与字号：磅（pt），xlsx 原生单位，直接落 CSS。
//   - 缺省值不自己编：GetColWidth / GetRowHeight 在没写自定义值时回的是这份工作簿自己的缺省
//     （本机实测 9.140625 字符 / 15 磅），照抄它，不写常量。
//   - 冻结窗格的两条偏移：列方向是若干条 calc(Nch + 5px) 之和，仍可加；行方向全是磅，仍可加。
//     所以 sticky 的 left/top 用的是同一把尺子的累加，不是第二次换算。
//
// 画不出来的东西一律点名，不静默：斜线边框、点划线族（CSS 里没有这一型）、超过上限的行与列、
// 被隐藏的行与列、合并区里那些被接管的格写过的字。理由与 docx 那一族同一条——
// 「预览里没有」与「文件里本来就没有」在界面上长得一样，而只有警告能把它俩分开。
package sheetproc

import (
	"fmt"
	"os"
	"strings"

	"github.com/xuri/excelize/v2"
)

// 一次画全的闸（用户拍的那一档：不做虚拟滚动，超限就在页面上点名）。
// 上限切的是**画出来的行/列数**，与 filesDocLayout 那道 8MB 体积闸是两件事：
// 体积闸挡的是整包读不读，这两条挡的是「一次同步响应里塞得下多少格」。
const (
	DefaultMaxRows = 3000
	DefaultMaxCols = 80
)

// Options 一次渲染的旋钮。零值＝用上面两条缺省、画全部可见的工作表。
type Options struct {
	MaxRows int
	MaxCols int
	// Sheet 非空时只画这一张表（按名字，与 docproc 的 Sheet1!B3 锚点同一套记法）。
	Sheet string
}

func (o Options) maxRows() int {
	if o.MaxRows > 0 {
		return o.MaxRows
	}
	return DefaultMaxRows
}

func (o Options) maxCols() int {
	if o.MaxCols > 0 {
		return o.MaxCols
	}
	return DefaultMaxCols
}

// SheetBrief 一张表的概况：前端左边那一列的工作表名单就照着它画。
type SheetBrief struct {
	Name   string
	Rows   int  // 画出来的行数（空的行也画，Excel 里它们照样占一道）
	Cols   int  // 画出来的列数（隐藏列在 Excel 里不占地面，所以不计）
	Hidden bool // 工作表本身被隐藏（Excel 的 sheetState=hidden）
	Frozen bool
	// FrozenAnchor 冻结分界左上角那一格（如 C3）；没冻就是空串。
	FrozenAnchor string
	Truncated    bool // 行或列撞上闸
	TruncRow     int  // 自第几行起没画（0＝行没截）
	TruncCol     int  // 自第几列起没画（0＝列没截）
}

// Viewed 一次渲染的产出。字段口径与 wordproc 的 Rendered 对齐（HTML + Warnings + 计数），
// 这样版式那一格的前端只认一份形状，docx 与 xlsx 换个渲染器不必换读法。
type Viewed struct {
	HTML     string
	Sheets   []SheetBrief
	Cells    int
	Warnings []string
}

// Warn 记一条渲染层面的说明。与 wordproc 同一个理由：前端只拿得到这一份产出，
// 警告没处去就等于没说。
func (v *Viewed) Warn(f string, args ...any) {
	v.Warnings = append(v.Warnings, fmt.Sprintf(f, args...))
}

// xlsxFamily 新版 Excel 的五形：走 excelize 那一路读者的清单。
//
// 五形共用一台读者是因为它们是同一套 OOXML 包（部件名、样式表、共享字符串表一字不差），
// excelize 读哪一形走的都是同一条路。清单住在这里而不是散在调用方：调用方抄一份就多一次
// 抄错的机会，而抄错的形状是「页面上有版式页签，点开却说这一格没有读者」。
//
// 这一份**不含 .xls**（那是下面那一条），而且它也不该含：调用方里 doc_extract_text 那道闸
// 拿它当「正文读得动的格式」用（判据在 media_doc_test.go），而旧版二进制的正文这一层读不出来。
var xlsxFamily = []string{"xlsx", "xlsm", "xlt", "xltm", "xlam"}

// legacyFamily 旧版 Excel 97-2003 那一形：读者是本包自己写的那一路 BIFF8（biff_*.go），
// 不吃 excelize。单独成一条而不并进上面那份，是因为它只到「版式画得出」为止——
// docproc 那条正文取字对它仍然回不支持，两边混在一份清单里就会有一句假话。
var legacyFamily = []string{"xls"}

// Family 上面那份 OOXML 清单的对外读法（小写、不含点），供拒绝语列清单用——别处不再抄一遍。
func Family() []string { return append([]string{}, xlsxFamily...) }

// LegacyFamily 旧版二进制那一形的读法。与 Family() 一样是小写、不含点。
// 两处都要拿到才能列全「这一格画得了哪些扩展名」，因为两边吃的根本不是同一台读者。
func LegacyFamily() []string { return append([]string{}, legacyFamily...) }

// Owns 这份文件归不归本包画（两路读者任一都算）。给调用方做路由用——Render 里那条拒绝语是给
// 「用户递进来一个本包谁都不要的扩展名」这种场景解释用的，不该被当成查询接口拿错误当布尔用。
func Owns(path string) bool {
	ext := strings.ToLower(strings.TrimPrefix(lastExt(path), "."))
	return containsExt(xlsxFamily, ext) || containsExt(legacyFamily, ext)
}

// OwnsOOXML 这一份文件是不是 OOXML 那一族（不含旧版二进制的 .xls）。
// 与 Owns 的唯一区别在 .xls：办公窗的版式（layout）路由只认 OOXML 五形——旧版二进制在那枚
// 路由上没有读者（见 doc_preview.go 的 layoutReaders 注释）；它本机有没有 BIFF8 读者是另一回事。
func OwnsOOXML(path string) bool {
	ext := strings.ToLower(strings.TrimPrefix(lastExt(path), "."))
	return containsExt(xlsxFamily, ext)
}

// containsExt 扩展名（不含点、小写）在那份清单里。两份清单都问这一枚函数，
// 免得「.xls 走哪一条」这种判据在 Owns 里长出一个专门的分支。
func containsExt(list []string, ext string) bool {
	for _, e := range list {
		if e == ext {
			return true
		}
	}
	return false
}

// Render 把一份 Excel 画成版式 HTML。两路读者在这里分岔，分岔之后各走各的读法：
// OOXML 五形走 excelize，旧版 .xls 走本包自己那一路 BIFF8（renderBiff）。
//
// 读侧全部走 excelize：本机实测在闸顶的形状（3000 行 × 80 列）上，逐格取样式号是 41ms、
// 逐行取行高是 11ms、一趟取显示值是 417ms——都不需要自己再扫 worksheet XML。
// 少一把尺子的价值比省那几百毫秒大：样式号→衣服 的解码只有 GetStyle 一个出口，
// 自己解析 cellXfs 就得连 theme/indexed 颜色一并重做一遍。
//
// 两路共用的只有页面那一侧：同一份 sheetModel、同一个 sheetHTML、同一本 warnUnpaintable 的账，
// 所以「同一种损失在两种文件里说法不同」在这一层没有结构上的余地。
func Render(fileAbs string, o Options) (*Viewed, error) {
	if !Owns(fileAbs) {
		return nil, fmt.Errorf("sheetproc 只画 Excel 的版式（收到 %s，认得的是 %s）：%s", fileAbs,
			"."+strings.Join(append(append([]string{}, xlsxFamily...), legacyFamily...), " / ."),
			"旧版 .xls 以外的二进制 Excel（.xlsb 与 Works 那几形）这一层没有读者；要读内容就用 docproc 那条，它同样不认这些形")
	}
	if containsExt(legacyFamily, strings.ToLower(strings.TrimPrefix(lastExt(fileAbs), "."))) {
		return renderBiff(fileAbs, o)
	}
	f, err := excelize.OpenFile(fileAbs)
	if err != nil {
		return nil, fmt.Errorf("打开 Excel 失败（不是有效的 Excel 包 .xlsx/.xlsm/.xlt/.xltm/.xlam）：%w", err)
	}
	defer f.Close()

	order := f.GetSheetList()
	if len(order) == 0 {
		return nil, fmt.Errorf("这份工作簿里没有工作表")
	}
	if o.Sheet != "" {
		picked := []string{}
		for _, n := range order {
			if n == o.Sheet {
				picked = append(picked, n)
			}
		}
		if len(picked) == 0 {
			return nil, fmt.Errorf("工作簿里没有名为 %s 的工作表（现有：%s）", o.Sheet, strings.Join(order, " / "))
		}
		order = picked
	}

	dec := &styleDecoder{f: f, byID: map[int]*cellStyle{}}
	out := &Viewed{}
	var b strings.Builder
	b.WriteString(`<div class="ws-doc">`)
	for i, name := range order {
		m, lerr := loadSheet(f, name, i, o.maxRows(), o.maxCols())
		if lerr != nil {
			// 一张表读失败不该让整份预览空掉：其余表照样画，这张表的名字与原因进警告。
			out.Warn("工作表 %s 版式读取失败：%s", name, lerr)
			out.Sheets = append(out.Sheets, SheetBrief{Name: name})
			continue
		}
		dec.sheet = name
		b.WriteString(sheetHTML(m, dec, out))
		out.Cells += m.cellsDrawn
	}
	b.WriteString(`</div>`)
	warnUnpaintable(dec.ledger(), out)
	out.HTML = b.String()
	return out, nil
}

// renderBiff .xls 那一路：整个文件读进内存（BIFF8 住在 OLE 容器里，没有 zip 可以边解边读），
// 展开 Workbook 流，把每一张可画的工作表接进同一份 sheetModel，再走同一个 sheetHTML。
//
// 循环的骨架与上面 Render 里 .xlsx 那一路逐段对应（单张表读失败只让它自己进警告、
// 换衣服号索引、算 cellsDrawn、出口一次性说账），两处的差别只在「数据从哪来」：
// 那边每问一次都走 excelize，这边的读数早在 biffModels 那一步落进模型了。
func renderBiff(fileAbs string, o Options) (*Viewed, error) {
	data, err := os.ReadFile(fileAbs)
	if err != nil {
		return nil, fmt.Errorf("读取旧版 Excel 失败：%w", err)
	}
	book, err := openBiffBook(data)
	if err != nil {
		return nil, err
	}
	out := &Viewed{}
	d := newBiffStyler(book.styles)
	list, err := book.biffModels(d, o.maxRows(), o.maxCols())
	if err != nil {
		return nil, err
	}
	// 全局区那几句说明（衣服表读不全、有几张登记的不是工作表）必须排在 biffModels 之后才说：
	// 「筛掉了几张」那一句是 worksheets() 在展开模型那一刻才往 book.notes 里补的（见 biff_book.go），
	// 早一步说就等于永远不说它。
	for _, note := range book.notes {
		out.Warn("%s", note)
	}
	if o.Sheet != "" {
		var picked []biffSheetModel
		var names []string
		for _, r := range list {
			names = append(names, r.name)
			if r.name == o.Sheet {
				picked = append(picked, r)
			}
		}
		if len(picked) == 0 {
			return nil, fmt.Errorf("工作簿里没有名为 %s 的工作表（现有：%s）", o.Sheet, strings.Join(names, " / "))
		}
		// 页面上的序号按「这一趟画得出来的那几张」重排：.xlsx 那一路挑剩一张时循环下标也从 0 起，
		// 两边不同形的话，前端按序号选中的那张会是另一张。
		for i := range picked {
			if picked[i].m != nil {
				picked[i].m.index = i
			}
		}
		list = picked
	}
	var b strings.Builder
	b.WriteString(`<div class="ws-doc">`)
	for _, r := range list {
		if r.err != nil {
			// 一张表读失败不该让整份预览空掉：其余表照样画，这张表的名字与原因进警告。
			out.Warn("工作表 %s 版式读取失败：%s", r.name, r.err)
			out.Sheets = append(out.Sheets, SheetBrief{Name: r.name})
			continue
		}
		// 换回这一张表的「格名 → 衣服号」索引：sheetHTML 问的是邻格穿几号（见 spillsRight），
		// 而一份索引只装得下一张表——留着上一张那份就会拿隔壁表的底色来挡这一表的溢出。
		d.useSheet(r.sh)
		for _, note := range r.sh.notes {
			out.Warn("工作表 %s：%s", r.name, note)
		}
		b.WriteString(sheetHTML(r.m, d, out))
		out.Cells += r.m.cellsDrawn
	}
	b.WriteString(`</div>`)
	warnUnpaintable(d.ledger(), out)
	out.HTML = b.String()
	return out, nil
}

// warnUnpaintable 把「画不出来 / 读不到」那几笔账一次性说给用户。
//
// 账在解码器上一路累加，到出口才说：逐格说会把几千条同样的话塞进响应，
// 一条都不说就是让用户的眼睛去猜文件里到底有没有那件衣服。
// 这一段两种文件共用——同一种损失在 .xlsx 与 .xls 里必须是同一句话。
func warnUnpaintable(l *styleLedger, out *Viewed) {
	if l.diagonal > 0 {
		out.Warn("%d 条斜线边框（单元格对角线）这一层不画：CSS 的边框只有四边，没有对角这一型。", l.diagonal)
	}
	if l.dashDot > 0 {
		out.Warn("%d 条点划线族边框（dashDot / mediumDashDot 等）画成了虚线或点线：CSS 里没有点划这一个线型。", l.dashDot)
	}
	if l.gradient > 0 {
		out.Warn("%d 处渐变填充画成了纯色（取渐变的首色）：这一层不重造渐变。", l.gradient)
	}
	if l.patternFx > 0 {
		out.Warn("%d 处图案填充（斜纹、网格那一族）画成了那一个颜色：CSS 里没有 Excel 的这些图案型。", l.patternFx)
	}
	if l.fillNoColor > 0 {
		out.Warn("%d 处底色写了色值却读不到（.xlsx 最常见的原因是这份工作簿没带主题表 xl/theme/*.xml，Excel 读色要走它；"+
			".xls 最常见的是色号越界或写着系统色），预览里那些格没有底色：不是文件没设色，是这一层拿不到那个色。", l.fillNoColor)
	}
	if l.unresolvedColor > 0 {
		out.Warn("%d 处颜色解不出色值（.xlsx 是只写着遗留索引色而包里没有调色板，.xls 是写着 64/65 那两枚系统色号），"+
			"预览沿用网格缺省色，不替它猜一个。", l.unresolvedColor)
	}
	if l.superscript > 0 {
		out.Warn("%d 处上标或下标（字体那一族）这一层不画：一格 td 的一条 style 里没有这一型，"+
			"要画得把那几个字另起一层排；预览里它们与正文同高。", l.superscript)
	}
	// 下面两句只有 .xls 那一路会说出口：两笔账记在共用的账本上，而 .xlsx 那一路的显示串
	// 早在 excelize 取数那一步按格式码折好了，压根不走这里的折法（判据钉住「.xlsx 两笔恒为 0」）。
	if l.rawNumber > 0 {
		out.Warn("%d 格写着数字格式（千分位、货币、百分号、小数位、科学计数、文本 @ 那一族），预览画的是文件里存的"+
			"那个数本身，不是 Excel 折出来的那串字：旧版 .xls 这一路还没有按格式码折字的那一步，"+
			"而同样的格在 .xlsx 里是折过的——两种文件的这一处形状不同，不是文件写坏了。", l.rawNumber)
	}
	if l.rawDate > 0 {
		out.Warn("%d 格写着日期或时间格式，预览画的是那一枚序列号（从这份簿子自己的日期纪元起算的天数，"+
			"1900 年制还是 1904 年制写在 DATEMODE 记录里）而不是「2024-01-05」那种字："+
			"折出来的那一串是这一层替文件编的，页面上不写编的东西。", l.rawDate)
	}
}

// lastExt 取扩展名（带点）。用 strings 而不是 filepath.Ext：路径里的反斜杠在本机是合法的，
// 而这里只关心「最后一个点之后的那截」。
func lastExt(p string) string {
	if i := strings.LastIndexByte(p, '.'); i >= 0 {
		return p[i:]
	}
	return ""
}
