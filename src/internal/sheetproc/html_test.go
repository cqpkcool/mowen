package sheetproc

// 落字节那一层的纯判据：单位换算、轨道求和、冻结归属，以及三类「不许替文件编一个值」的清洗。
//
// 这一本全部直接调函数、不经过渲染管线，为的是把「算错了会怎样」说清楚：
// 这些判据在整页产物里各只占一小截字节，页面上看不出痕迹的错（漏乘一个 5px、
// 把隐藏列算进偏移、字体名里那枚引号）只有直接喂进去才量得到。

import (
	"math"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// modelOf 走一遍真实的读数侧，只用来复核夹具的前提（比如「尾部空格被迭代器丢掉」这条）。
func modelOf(t *testing.T, path string) *sheetModel {
	t.Helper()
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	m, err := loadSheet(f, "Sheet1", 0, DefaultMaxRows, DefaultMaxCols)
	if err != nil {
		t.Fatalf("读数失败：%v", err)
	}
	return m
}

// trimNum 的两端都要钉住：定死位数会替文件改它自己写的那个数（9.140625 → 9.14062），
// 而「去尾零」无脑往下削会把整数 100 削成 1。
func TestTrimNumKeepsEveryDigitItShould(t *testing.T) {
	for _, c := range []struct {
		v    float64
		want string
	}{{100, "100"}, {15.00, "15"}, {9.140625, "9.140625"}, {0.5, "0.5"}, {0, "0"},
		{1e6, "1000000"}, {-0.0000001, "-0.0000001"}, {2.5e-7, "0.00000025"}} {
		if got := trimNum(c.v); got != c.want {
			t.Errorf("trimNum(%v) = %q，期望 %q", c.v, got, c.want)
		}
	}
	// 整数一路不削：100 的尾巴那两枚 0 是位数本身
	if got := trimNum(100); got != "100" {
		t.Errorf("trimNum(100) = %q", got)
	}
}

// 非有限磅值不落笔：NaN 进了 style 会让整条声明作废，而那格看上去就像「文件里没写」。
func TestCssPtRefusesNonFinite(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e7, -1e7} {
		if got := cssPt(v); got != "" {
			t.Errorf("cssPt(%v) = %q，这种值不该写进 CSS", v, got)
		}
	}
	if got := cssPt(30); got != "30pt" {
		t.Errorf("cssPt(30) = %q", got)
	}
	if got := cssPt(0); got != "0pt" {
		t.Errorf("cssPt(0) = %q，0 是合法的磅值（零高的行本来就该写出来）", got)
	}
}

// 列宽的两条出口必须同一种货币：单列写 calc(Nch + 5px)，偏移写 calc(ΣNch + 道数×5px)。
// 加数按道数乘满是承重的——只算一次的话冻结列会压进左边那一列。
func TestWidthCSSAndOffsetAreTheSameCurrency(t *testing.T) {
	if got, want := widthCSS(20), "calc(20ch + 5px)"; got != want {
		t.Errorf("widthCSS(20) = %q，期望 %q", got, want)
	}
	if got, want := widthCSS(9.140625), "calc(9.140625ch + 5px)"; got != want {
		t.Errorf("缺省列宽被改了位数：%q", got)
	}
	for _, v := range []float64{-1, math.NaN(), 1e9} {
		if got := widthCSS(v); got != "" {
			t.Errorf("widthCSS(%v) = %q：读不到宽度就不该摆 <col> 的宽度", v, got)
		}
	}
	if got, want := (widthOffset{chars: 14, tracks: 2}).css(), "calc(14ch + 10px)"; got != want {
		t.Errorf("两条轨道的偏移 = %q，期望 %q（每道各带 5px）", got, want)
	}
}

func TestLeftOfSumsOnlyDrawnTracks(t *testing.T) {
	// B 列（下标 1）藏着，宽度 99 不该进和式，也不该占一道地面。
	m := &sheetModel{colWidthChars: []float64{10, 99, 20}, tracks: []int{0, 2}}
	for _, c := range []struct {
		p    int
		want string
	}{
		{0, "calc(4ch + 5px)"},   // 只有行号列那一道
		{1, "calc(14ch + 10px)"}, // 行号列 + A
		{2, "calc(34ch + 15px)"}, // 行号列 + A + C（B 被跳过）
		{3, "calc(34ch + 15px)"}, // 轨道只有两根，超出的下标不额外加钱
	} {
		if got := leftOf(m, c.p).css(); got != c.want {
			t.Errorf("leftOf(p=%d) = %q，期望 %q", c.p, got, c.want)
		}
	}

	// 读不到宽度（-1）的那一列不进 chars，但仍然占一道（5px 照乘）：
	// 那一列交给浏览器的 auto 布局，偏移在这种文件上算不准，但别把它当 0 宽。
	wide := &sheetModel{colWidthChars: []float64{-1, 8}, tracks: []int{0, 1}}
	if got := leftOf(wide, 2).css(); got != "calc(12ch + 15px)" {
		t.Errorf("读不到宽度的列被处理成 %q，期望宽度不计、道数照计", got)
	}
}

// 冻结区按**文件里的行列序**判：YSplit=1 说的是「上面那一行」，
// 按页面轨道数就会在中间藏着行时把 sticky 挂到别的格子上。
func TestFrozenBandsJudgeByExcelNumbers(t *testing.T) {
	m := &sheetModel{frozenCols: 2, frozenRows: 1}
	if !frozenCol(m, 1) || !frozenCol(m, 2) || frozenCol(m, 3) {
		t.Errorf("冻结两列时 A/B/C = %v %v %v，期望 true true false",
			frozenCol(m, 1), frozenCol(m, 2), frozenCol(m, 3))
	}
	if !frozenRow(m, 1) || frozenRow(m, 2) || frozenRow(m, 3) {
		t.Errorf("冻结一行时第 1/2/3 行 = %v %v %v，期望 true false false",
			frozenRow(m, 1), frozenRow(m, 2), frozenRow(m, 3))
	}
	none := &sheetModel{}
	if frozenCol(none, 1) || frozenRow(none, 1) {
		t.Error("没冻结时任何行列都不该被判成冻结区")
	}
}

// 合并区的跨度只数画得出来的那道地面：中间藏列、区撞闸、区间读歪，三种都要收在 1..画得出 之间。
func TestDrawnSpansClampToWhatIsDrawn(t *testing.T) {
	tracks := []int{0, 1, 3} // C 列藏着：A1:D1 那格在页面上只占三道
	for _, c := range []struct {
		from, to int
		want     int
		why      string
	}{
		{1, 4, 3, "藏一列时区只占三道地面"},
		{2, 2, 1, "单格"},
		{3, 3, 1, "起点落在藏掉的列上：回 1，别把跨度安到猜的位置"},
		{4, 9, 1, "区伸到闸外：只按画得出的那一截收"},
		{1, 0, 1, "不是任何区的起点"},
	} {
		if got := drawnColsIn(tracks, c.from, c.to); got != c.want {
			t.Errorf("drawnColsIn(%d,%d) = %d，期望 %d（%s）", c.from, c.to, got, c.want, c.why)
		}
	}
	if got := drawnColsIn(nil, 1, 3); got != 1 {
		t.Errorf("整张表没画列时 colspan = %d，期望 1", got)
	}

	nums := []int{1, 2, 4} // 第 3 行被跳过（空行或隐藏行）
	for _, c := range []struct {
		from, to int
		want     int
	}{
		{1, 4, 3},
		{3, 3, 1},
		{4, 6, 1}, // 区伸到闸外
		{2, 0, 1},
	} {
		if got := drawnRowsIn(nums, c.from, c.to); got != c.want {
			t.Errorf("drawnRowsIn(%d,%d) = %d，期望 %d", c.from, c.to, got, c.want)
		}
	}
	if got := drawnRowsIn(nil, 1, 2); got != 1 {
		t.Errorf("行轨道为空时 rowspan = %d，期望 1", got)
	}
}

// looksNumeric 是形状判据而不是解析：版本号那类串会被认成数（于是靠右），
// 代价只有一个对齐；反过来把普通数字判成文本会整列画到左边。
func TestLooksNumericShapes(t *testing.T) {
	for _, c := range []struct {
		s    string
		want bool
	}{
		{"1,234", true}, {"3.5", true}, {"-7", true}, {"+7", true}, {" 42 ", true},
		{"¥10", true}, {"$1.20", true}, {"€3", true}, {"£4", true},
		{"25.00%", true}, {"12‰", true}, {"(1,234)", true}, // 会计格式的负数
		{"", false}, {"   ", false}, {"-", false}, {"%", false}, {"￥", false},
		{"A1", false}, {"3rd", false}, {"1e5", false}, {"文字", false}, {"合计", false},
	} {
		if got := looksNumeric(c.s); got != c.want {
			t.Errorf("looksNumeric(%q) = %v，期望 %v", c.s, got, c.want)
		}
	}
}

// general 对齐下的靠右判据：先问数字格式号，再问显示值形状；空白格两条都不许把它判成数。
func TestAlignsRightGeneralReadsFormatThenText(t *testing.T) {
	num := &cellStyle{numfmtIsNumeric: true}
	plain := &cellStyle{}
	for _, c := range []struct {
		text string
		st   *cellStyle
		want bool
	}{
		{"", num, false},    // 空格不靠右：那里根本没有字
		{"  ", num, false},  // 只有空白同样
		{"文字", num, true},   // 格式说了算：穿着数字格式的衣服就是数
		{"12", plain, true}, // 没有格式时退回显示值形状
		{"文字", plain, false},
	} {
		if got := alignsRightGeneral(c.text, c.st); got != c.want {
			t.Errorf("alignsRightGeneral(%q, %+v) = %v，期望 %v", c.text, c.st, got, c.want)
		}
	}
}

// 字体名要直接落进 style 属性，所以「文件里一个字体名替整张表改写样式」这条路必须堵死。
func TestSafeFontFamilyStripsStyleBreakers(t *testing.T) {
	for _, name := range []string{"微软雅黑", "Segoe UI", "Courier-New", "Song_SC", "等线"} {
		if got := safeFontFamily(name); got != name {
			t.Errorf("合法字体名被改动：%q → %q", name, got)
		}
	}
	for _, hostile := range []string{
		`Calibri";color:red`, "Arial{position:absolute}", "X(Y)", "A:B", "P,C",
		"F:\a", "T*U", "V@W", "A&B", "<s>", `#fff`, "a/b",
	} {
		got := safeFontFamily(hostile)
		if strings.ContainsAny(got, `";:{}()\<>&/#*,`) {
			t.Errorf("清洗后仍能改写样式：%q → %q", hostile, got)
		}
		if got != strings.TrimSpace(got) {
			t.Errorf("首尾空白没清：%q", got)
		}
	}
	// 全是被禁字符时当没这个名字（沿用语网字体），而不是写出一条空的 font-family。
	if got := safeFontFamily("\"\";:"); got != "" {
		t.Errorf("无可留字符时得到 %q，期望空串", got)
	}
}

// 属性位要转义双引号，正文位不该多转那一层：两处各按自己所在语境转。
func TestEscapeSplitsOnQuotesAndEscapesAmpFirst(t *testing.T) {
	src := `a"b<c>&d`
	if got, want := escapeHTMLAttr(src), `a&quot;b&lt;c&gt;&amp;d`; got != want {
		t.Errorf("escapeHTMLAttr = %q，期望 %q", got, want)
	}
	if got, want := escapeHTMLText(src), `a"b&lt;c&gt;&amp;d`; got != want {
		t.Errorf("escapeHTMLText = %q，期望 %q", got, want)
	}
	// & 必须先转：否则转义串里的 & 会被第二轮替换二次编码成 &amp;lt;。
	if got, want := escapeHTMLText("<"), "&lt;"; got != want {
		t.Errorf("先转 < 会得到 %q，期望 %q", got, want)
	}
	if got := escapeHTMLText("&lt;"); got != "&amp;lt;" {
		t.Errorf("文件里本来就写着 &lt; 时被改写成 %q，期望逐字保留它的原样", got)
	}
}

// 构建器那两条出口：add 替文件省掉「没说」的声明，force 明知可能是 0 也照写。
func TestStyleBuilderSkipsEmptyAndForcesWhatIsKnown(t *testing.T) {
	s := &style{}
	if !s.Empty() {
		t.Error("新建的构建器不该已经带声明")
	}
	s.add("color", "")
	if !s.Empty() {
		t.Errorf("空值被写成了声明：%q", s.String())
	}
	s.add("color", "#ff0000")
	s.force("z-index", "0")
	s.add("white-space", "nowrap")
	if got, want := s.String(), "color:#ff0000;z-index:0;white-space:nowrap"; got != want {
		t.Errorf("拼接顺序或分号不合：%q", got)
	}
	if s.Empty() {
		t.Error("有声明时 Empty 还报真")
	}
	// force 是无条件的：sticky 那一支要的就是「哪怕值是 0 也要落笔」。
	f := &style{}
	f.force("position", "")
	if got := f.String(); got != "position:" {
		t.Errorf("force 被加了判空的腿：%q", got)
	}
}

// 溢出的判据来自右边那格：空的且没底色才挡不住。被合并接管的格子没有自己的底色，往后找。
func TestSpillsRightAsksTheNeighborInRow(t *testing.T) {
	d := &styleDecoder{byID: map[int]*cellStyle{}}
	blank := &cellStyle{}
	row := []gridCell{{col: 1, text: "溢出的字"}, {col: 2}, {col: 3, text: "甲"}, {col: 4, covered: true}, {col: 5}}
	sts := []*cellStyle{blank, blank, blank, blank, blank}
	for _, c := range []struct {
		t    int
		want bool
		why  string
	}{
		{0, true, "右邻是空格且没底色"},
		{1, false, "右邻有字，溢过去会叠在字上"},
		{2, true, "右邻被合并接管：跳到下一个真存在的格子"},
		{5, true, "下标越过行宽：Excel 里最后一列右侧是空白"},
	} {
		if got := spillsRight(d, 1, row, sts, c.t); got != c.want {
			t.Errorf("t=%d（%s）判成 %v，期望 %v", c.t, c.why, got, c.want)
		}
	}
	// 衣服整排没解出来（sts 比行短）时按「没底色」处理：宁可多溢一截，也不把字裁掉。
	if !spillsRight(d, 1, row, sts[:1], 0) {
		t.Error("解不出右邻衣服时被当成了有底色")
	}
	// 空格刷了底色 → 挡住溢出
	shield := []*cellStyle{{}, {fill: "ff0000"}}
	if spillsRight(d, 1, row[:2], shield, 0) {
		t.Error("右邻刷了底色却仍判可溢：预览会多出一截溢出的字")
	}
}

// 行尾那一支必须回头问文件：excelize 的行迭代把**尾部**没写字的格子丢掉（本机实测：
// A1 写字、B1 只刷底色，迭代出来的行只有一枚格子），而那格是可以有色衣服的。
// 不回去问，底色挡不住溢出，预览上就会多出一截溢出的字。
func TestSpillsRightAsksTheFileAtRowEnd(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		shielded := styleOf(t, f, &excelize.Style{Fill: excelize.Fill{
			Type: "pattern", Pattern: 1, Color: []string{"00FF00"}}})
		set(t, f, "Sheet1", "A1", "甲")
		dress(t, f, "Sheet1", "B1", "B1", shielded) // B1 没写字，只有底色
		set(t, f, "Sheet1", "A2", "乙")              // 右邻 B2 在文件里不存在
	})
	m := modelOf(t, path)
	// 夹具的前提本身要看得见：两行都只迭代出一枚格子，否则「行尾」这一支根本没被走到
	if len(m.rows[0].cells) != 1 || len(m.rows[1].cells) != 1 {
		t.Fatalf("迭代形状不合前提（尾部空格被丢掉这一条不成立）：%+v / %+v",
			m.rows[0].cells, m.rows[1].cells)
	}
	_, d := openDec(t, path)
	blank := &cellStyle{}
	// 第 1 行：右邻 B1 在文件里穿着有色衣服 → 挡住溢出
	if spillsRight(d, 1, m.rows[0].cells, []*cellStyle{blank}, 0) {
		t.Error("文件里右邻有底色，却还是判成可溢")
	}
	// 第 2 行：右邻 B2 在文件里根本不存在 → 可溢
	if !spillsRight(d, 2, m.rows[1].cells, []*cellStyle{blank}, 0) {
		t.Error("右邻既没字也没衣服时应判可溢")
	}
}

// 继承来的值只声明一次：缺省字体、字号、文字色住在网格那一层，格子重复写等于把响应体拿去复述。
//
// 这里给 wrap＝true 是为了不走「问右邻」那一支（它要一份真文件），
// 本条判据只关于继承，与溢出无关。
func TestCellHTMLDeclaresInheritedValuesOnce(t *testing.T) {
	m := &sheetModel{defFamily: "Calibri", defSizePt: 11, defColor: "112233"}
	d := &styleDecoder{byID: map[int]*cellStyle{}}
	c := &gridCell{ref: "A1", col: 1, text: "字"}

	inherited := &cellStyle{family: "Calibri", sizePt: 11, color: "112233", wrap: true}
	got := cellHTML(m, d, c, inherited, []gridCell{*c}, []*cellStyle{inherited}, 0, cellPos{rowNum: 1})
	for _, want := range []string{"font-family", "font-size", "color:"} {
		if strings.Contains(got, want) {
			t.Errorf("与网格层同值的衣服被重复声明（缺 %s）：%s", want, got)
		}
	}
	if !strings.Contains(got, `data-ref="A1"`) || !strings.Contains(got, "字</td>") {
		t.Errorf("格子本身没画出来：%s", got)
	}

	own := &cellStyle{family: "宋体", sizePt: 14, color: "ff0000", bold: true, wrap: true}
	got = cellHTML(m, d, c, own, []gridCell{*c}, []*cellStyle{own}, 0, cellPos{rowNum: 1})
	for _, want := range []string{"font-size:14pt", "font-family:'宋体'", "color:#ff0000", "font-weight:bold"} {
		if !strings.Contains(got, want) {
			t.Errorf("少了 %s：%s", want, got)
		}
	}
	if bad := duplicatePropNames(t, got); len(bad) > 0 {
		t.Errorf("同一条 style 里属性名重复：%v", bad)
	}
}

// 表的总宽必须正好是它自己那些列的和——这一条不是装饰：浏览器只在 <table> 的 width 不是 auto
// 时才真走 table-layout:fixed，所以「发一个和」与「发对了和」是两件事，后者错了列宽照样会被内容顶开。
func TestTotalWidthIsWhatTheColumnsAddUpTo(t *testing.T) {
	for _, c := range []struct {
		name   string
		m      *sheetModel
		want   string
		wantOK bool
	}{
		// 行号槽算第一道：4ch + 5px，然后每画一道列各加自己的宽度与那 5px。
		{"三道全有宽度", &sheetModel{colWidthChars: []float64{10, 99, 20}, tracks: []int{0, 2}},
			"calc(34ch + 15px)", true},
		// Excel 的缺省列宽 9.140625 一位都不能少（见 trimNum 那条），和式也跟着带小数。
		{"缺省列宽不进位", &sheetModel{colWidthChars: []float64{9.140625}, tracks: []int{0}},
			"calc(13.140625ch + 10px)", true},
		{"只有行号槽", &sheetModel{colWidthChars: []float64{}, tracks: []int{}},
			"calc(4ch + 5px)", true},
		// 读不到宽度的那一列没有 <col> 宽度可加：把「其余那些道的和」当总宽会把它压成 0 宽，
		// 于是宁可整条不发，让这一张表退回浏览器的 auto 布局（与 leftOf 的注释同一口径）。
		{"有一道读不到宽度", &sheetModel{colWidthChars: []float64{-1, 8}, tracks: []int{0, 1}},
			"", false},
	} {
		got, ok := totalWidthCSS(c.m)
		if got != c.want || ok != c.wantOK {
			t.Errorf("%s：totalWidthCSS = %q,%v，期望 %q,%v", c.name, got, ok, c.want, c.wantOK)
		}
	}
}
