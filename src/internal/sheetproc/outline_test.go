package sheetproc

// 行分组（分级显示）这一族的判据。
//
// 分成两层，缺一不可：
//   - 算法层与参考项目差分。testdata/outline_golden.txt 由参考盘上那份
//     calc_outline.rs::scan_group_rows 单独编译成 Rust 裁判（rustc -O）现跑出来，
//     841 格逐格比；这份夹具不是人手写的期望值，所以「我以为它怎么算」进不来。
//   - 接线层。区间算对了而纸面没落钮、或钮落在了不该落的行上，用户看到的都是同一件事：
//     分组没生效。所以真 xlsx 从磁盘进、HTML 与警告出这一条路必须单独钉。
//
// .xls 那一只（BIFF 的 ROW 记录里也有 outline level）本批没接，判据是**那句警告**而不是静默。

import (
	"archive/zip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// levelsRuler 把一张「0-based 行号 → outlineLevel」的表变成 scanGroupRows 要的那把尺子。
//
// 越界回 0 不是随手兜底：参考那边的 get_level 闭包拿不到数时同样回 0（源: main.rs:1941-1943），
// 两边同口径，差分比的是同一个函数而不是两套边界约定。
func levelsRuler(levels []int) func(int) int {
	return func(r int) int {
		if r < 0 || r >= len(levels) {
			return 0
		}
		return levels[r]
	}
}

// TestOutlineScanMatchesRustJudge 用 Rust 裁判产出的表逐格回放 scanGroupRows。
//
// 判据形状：start、end、ok 三样都要对上（裁判没命中时打的是 "0 0 0"，
// 所以命中位单独比，不靠 start==0 这种巧合）。
func TestOutlineScanMatchesRustJudge(t *testing.T) {
	raw, err := os.ReadFile("testdata/outline_golden.txt")
	if err != nil {
		t.Fatalf("读不到裁判产出的表：%v", err)
	}
	var cases, hits int
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "|")
		if len(f) != 5 {
			t.Fatalf("第 %d 行不是四段： %q", i+1, line)
		}
		var levels []int
		if f[0] != "" {
			for _, s := range strings.Split(f[0], ",") {
				lv, e := atoi(s)
				if e != nil {
					t.Fatalf("第 %d 行的层级表读不出：%q（%v）", i+1, s, e)
				}
				levels = append(levels, lv)
			}
		}
		sum, e1 := atoi(f[2])
		maxRow, e2 := atoi(f[3])
		if e1 != nil || e2 != nil {
			t.Fatalf("第 %d 行的行号读不出：%q", i+1, line)
		}
		want := strings.Fields(f[4])
		if len(want) != 3 {
			t.Fatalf("第 %d 行的判决不是一组三元： %q", i+1, f[4])
		}
		wantStart, _ := atoi(want[0])
		wantEnd, _ := atoi(want[1])
		wantHit := want[2] == "1"

		gotStart, gotEnd, gotHit := scanGroupRows(levelsRuler(levels), sum, f[1] == "1", maxRow)
		cases++
		if wantHit {
			hits++
		}
		if gotStart != wantStart || gotEnd != wantEnd || gotHit != wantHit {
			t.Errorf("第 %d 行对不上裁判：\n  夹具 %s\n  要 %v\n  得 [%d %d %v]",
				i+1, line, want, gotStart, gotEnd, gotHit)
			if cases > 8 {
				t.Fatalf("前 %d 格已错 9 格，整表停（多半是抄录或裁判换了口径）", cases)
			}
		}
	}
	// 退化守卫：表被截空时上面的循环一次不进，测试会「绿着什么都没比」。
	if cases < 800 {
		t.Fatalf("夹具只有 %d 格，要 ≥800（重新生成：python scratch/outlinejudge/make_golden.py）", cases)
	}
	if hits == 0 {
		t.Fatalf("夹具里 %d 格没有一格命中（裁判全打 0 0 0），这一族没被走到", cases)
	}
	t.Logf("差分回放：%d 格，其中命中 %d 格", cases, hits)
}

// TestOutlineTriggerFollowsSummaryDirection 钉住「哪一行算汇总行」那两支判据。
//
// 上面那一支逐字来自参考（main.rs:1905 的 cur < next，那边方向写死 false）；
// 下面那一支是我们按文件里的 summaryBelow 补的对称形状——不补，Excel 缺省画法
// （汇总行在明细下方）的真稿子会一枚钮都画不出来。
func TestOutlineTriggerFollowsSummaryDirection(t *testing.T) {
	for _, c := range []struct {
		name  string
		level []int // 1-based Excel 行号 → 层级
		row   int   // 问的是第几行（1-based）
		below bool
		want  bool
	}{
		{"汇总在上：本级跳深就是开头", []int{0, 1, 1}, 1, false, true},
		{"汇总在上：同级不算第二枚钮", []int{0, 1, 1}, 2, false, false},
		{"汇总在上：层级回落那行归上一组管", []int{0, 1, 1}, 3, false, false},
		{"汇总在上：汇总行在表底就没有下一行", []int{0, 1, 1}, 4, false, false},
		{"汇总在下：从上一行的深度落进来", []int{1, 1, 0}, 3, true, true},
		{"汇总在下：同级不算", []int{1, 1, 0}, 2, true, false},
		{"汇总在下：表顶上面没有明细", []int{0, 1, 1}, 1, true, false},
		{"严格小于：两级都不给钮", []int{1, 1}, 1, false, false},
	} {
		get := levelsRuler(c.level) // 尺子按 0-based 问，越界一律 0（与真实调用处同一口径）
		if got := groupTrigger(get, c.row-1, c.below); got != c.want {
			t.Errorf("%s：level=%v 第 %d 行 below=%v 得 %v，要 %v", c.name, c.level, c.row, c.below, got, c.want)
		}
	}
}

// modelLevels 手工铺一张模型的行层级（不经过文件），只给区间算法那一段用。
//
// 计数三样（outlineRows/lastRowNum/summaryBelow）在真路子里由 loadSheet 填，
// 这里得自己填齐——少填一枚就是拿另一条路当判据（collapsePlan 看 outlineRows 决定扫不扫）。
func modelLevels(levels []int, below bool) *sheetModel {
	m := &sheetModel{summaryBelow: below, levelsRead: true}
	for i, lv := range levels {
		m.setLevel(i+1, lv)
		if lv > 0 {
			m.outlineRows++
		}
	}
	m.lastRowNum = len(levels)
	return m
}

// TestCollapsePlanGroupsBothWays 钉区间：汇总在上与在下各一组，再加嵌套那一形。
func TestCollapsePlanGroupsBothWays(t *testing.T) {
	for _, c := range []struct {
		name  string
		level []int
		below bool
		want  []collapseGroup
	}{
		{
			name:  "汇总在上：钮落在汇总行，区间是它下面那两段",
			level: []int{0, 1, 1, 0},
			below: false,
			want:  []collapseGroup{{SumRow: 1, Start: 2, End: 3}},
		},
		{
			name:  "汇总在下：钮落在汇总行，区间是它上面那两段",
			level: []int{0, 1, 1, 0},
			below: true,
			want:  []collapseGroup{{SumRow: 4, Start: 2, End: 3}},
		},
		{
			name:  "两层嵌套：内层与外层各一枚，外层把内层的汇总行也收进区间",
			level: []int{1, 2, 2, 1, 0},
			below: true,
			want: []collapseGroup{
				{SumRow: 4, Start: 2, End: 3},
				{SumRow: 5, Start: 1, End: 4},
			},
		},
		{
			name:  "汇总在上却全程不跳深：一枚钮都不给",
			level: []int{1, 1, 0},
			below: false,
			want:  nil,
		},
	} {
		got := modelLevels(c.level, c.below).collapsePlan()
		if len(got) != len(c.want) {
			t.Errorf("%s：钮清单 %v，要 %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s：第 %d 枚钮 = %+v，要 %+v", c.name, i+1, got[i], c.want[i])
			}
		}
	}
}

// TestCollapsePlanMarksGroupHiddenInFile 分清「这组本来就折着」与「这组展开着、用户可以折」。
//
// 这一枚事实承重的是**画不画钮**：明细行没读进预览（隐藏行不画是既有口径），
// 那枚钮点开变不出任何东西＝假旋钮。所以整组藏＝不画，露出一行＝可以画。
func TestCollapsePlanMarksGroupHiddenInFile(t *testing.T) {
	for _, c := range []struct {
		name    string
		hidden  map[int]bool
		wantCol bool
	}{
		{"一行没藏：可以折，给钮", map[int]bool{}, false},
		{"明细整组藏着：点不开，不给钮", map[int]bool{2: true, 3: true}, true},
		{"只藏了一行：另一行还在纸上，给钮", map[int]bool{2: true}, false},
		{"藏的是区间外的行：与本组无关", map[int]bool{1: true}, false},
	} {
		m := modelLevels([]int{0, 1, 1}, false)
		m.hiddenRowNums = c.hidden
		got := m.collapsePlan()
		if len(got) != 1 {
			t.Fatalf("%s：钮清单 %v，要恰好一枚（区间是第 2–3 行）", c.name, got)
		}
		if got[0].CollapsedInFile != c.wantCol {
			t.Errorf("%s：CollapsedInFile=%v，要 %v", c.name, got[0].CollapsedInFile, c.wantCol)
		}
	}
}

// TestCollapsePlanStaysEmptyWithoutLevels 整张表没写过层级时一枚钮都不该有，也不该去扫。
//
// 这条看着平凡，其实是「越界当 0」那口径的守门人：如果 level() 把读不到的行当成深层级，
// 每一行都会自认是汇总行，整张表就长满了钮。
func TestCollapsePlanStaysEmptyWithoutLevels(t *testing.T) {
	m := &sheetModel{levelsRead: true, lastRowNum: 3}
	if got := m.collapsePlan(); got != nil {
		t.Errorf("没写层级的表给了钮清单 %v，要 nil", got)
	}
	// 越界问层级一律 0：表外一行也不能凭空长出深度。
	if lv := m.level(9); lv != 0 {
		t.Errorf("表外的层级 = %d，要 0（与参考的 unwrap_or(0) 同口径）", lv)
	}
}

// groupedXlsx 造一份真 xlsx：逐行写 outlineLevel、按需藏行、按需写 outlinePr@summaryBelow。
//
// 三样都必须从文件里出来——这一族的读数若只能从内存模型铺，接线那一段（excelize 的
// RowOpts.OutlineLevel 与 SheetProps.OutlineSummaryBelow）就没被走到过。
func groupedXlsx(t *testing.T, levels []int, hidden map[int]bool, below *bool) string {
	t.Helper()
	return writeXlsx(t, func(f *excelize.File) {
		for i, lv := range levels {
			rn := i + 1
			set(t, f, "Sheet1", "A"+itoa(rn), itoa(rn))
			// 层级 0 不去写：excelize 的 SetRowOutlineLevel 只收 1~7（rows.go:597-602 的
			// ErrOutlineLevel），而「没写 outlineLevel 属性」本身就是 0——正是我们要的形状。
			if lv > 0 {
				if err := f.SetRowOutlineLevel("Sheet1", rn, uint8(lv)); err != nil {
					t.Fatalf("给第 %d 行写 outlineLevel=%d 失败：%v", rn, lv, err)
				}
			}
			if hidden[rn] {
				if err := f.SetRowVisible("Sheet1", rn, false); err != nil {
					t.Fatalf("藏第 %d 行失败：%v", rn, err)
				}
			}
		}
		if below != nil {
			if err := f.SetSheetProps("Sheet1", &excelize.SheetPropsOptions{OutlineSummaryBelow: below}); err != nil {
				t.Fatalf("写 outlinePr@summaryBelow 失败：%v", err)
			}
		}
	})
}

// TestLoadSheetReadsLevelsOfHiddenRowsToo 行层级要按**文件里的行号**存，藏着的那几行也不例外。
//
// 参考那边问层级是问内核按行号问（源: main.rs:1939-1946），不问「这行画没画」；
// 如果只在画出来的行上记层级，一组里只要藏了一行，区间就会从那儿断掉。
func TestLoadSheetReadsLevelsOfHiddenRowsToo(t *testing.T) {
	path := groupedXlsx(t, []int{0, 1, 1, 0}, map[int]bool{3: true}, nil)
	m := modelOf(t, path)
	if !m.levelsRead {
		t.Errorf("levelsRead=false，xlsx 这一趟明明读了行层级")
	}
	if got := m.rowLevels; len(got) != 4 || got[0] != 0 || got[1] != 1 || got[2] != 1 || got[3] != 0 {
		t.Errorf("rowLevels=%v，要 [0 1 1 0]（第 3 行藏着也要有它的层级）", got)
	}
	if m.outlineRows != 2 {
		t.Errorf("outlineRows=%d，要 2（写了 outlineLevel>0 的行数，含藏着的第 3 行）", m.outlineRows)
	}
	if m.lastRowNum != 4 {
		t.Errorf("lastRowNum=%d，要 4（含隐藏行的最后一个行号）", m.lastRowNum)
	}
	if m.hiddenRowNums[3] != true {
		t.Errorf("hiddenRowNums=%v，要记下第 3 行", m.hiddenRowNums)
	}
	// 属性没写就走 Excel 的缺省：汇总行在明细下方。
	if !m.summaryBelow {
		t.Errorf("summaryBelow=false，文件里没写 outlinePr@summaryBelow 时要按 Excel 缺省走 true")
	}
}

// TestLoadSheetReadsSummaryBelowFromTheFile 方向这一枚要吃的确实是文件里的属性。
//
// 参考的内核没解析它、把方向写死成 false（源: main.rs:1949-1952 的 TODO）。
// 我们读得到（excelize 的 SheetPropsOptions.OutlineSummaryBelow），所以要两态都验：
// 写 0 读出 false，写 1 读出 true——只验其中一态的话，写死任何一头的实现都能过。
func TestLoadSheetReadsSummaryBelowFromTheFile(t *testing.T) {
	f := false
	if got := modelOf(t, groupedXlsx(t, []int{0, 1, 1}, nil, &f)).summaryBelow; got {
		t.Errorf("文件写了 summaryBelow=\"0\"，读出 true")
	}
	tr := true
	if got := modelOf(t, groupedXlsx(t, []int{0, 1, 1}, nil, &tr)).summaryBelow; !got {
		t.Errorf("文件写了 summaryBelow=\"1\"，读出 false")
	}
}

// rowHeadCellRe 认整只行号格：style、data-ol-level、行号，末尾**可能**多一枚折叠钮。
//
// 钮要写成可选段，是因为「明细此刻看得见的那一组才有钮」正是本族的一条判据；
// 写成必选段的话，不给钮那一支改坏了也测不出来。
var rowHeadCellRe = regexp.MustCompile(
	`<th class="ws-row-head" style="[^"]*" data-ol-level="([0-9]+)">([0-9]+)((?:<span class="ws-ol-btn"[^>]*>[^<]*</span>)?)</th>`)

// rowHeadCell 取出第 rowNum 行那只行号格的整段 HTML（含钮），找不到就让测试停下。
func rowHeadCell(t *testing.T, html string, rowNum int) string {
	t.Helper()
	for _, g := range rowHeadCellRe.FindAllStringSubmatch(html, -1) {
		if g[2] == itoa(rowNum) {
			return g[0]
		}
	}
	t.Fatalf("产物里没有第 %d 行的行号格（或形状不是本族认的那只）\n%s", rowNum, html)
	return ""
}

// TestRenderRowHeadCarriesLevelAndButton 纸面上的两件事：每行报得出层级，汇总行落一枚钮。
//
// 位置照参考的画法：钮画在最左可见列（我们的行号格就是那一道）、贴右边界、垂直居中——
// 那三条是 CSS 分片的事，这里钉的是**落在哪一行**与**区间是什么**。
func TestRenderRowHeadCarriesLevelAndButton(t *testing.T) {
	f := false
	path := groupedXlsx(t, []int{0, 1, 1, 0}, nil, &f)
	v := render(t, path, Options{})
	if v.Sheets[0].Rows != 4 {
		t.Fatalf("夹具画了 %d 行，要 4 行（少了行整条判据就是空的）", v.Sheets[0].Rows)
	}
	// 层级逐行对上：第 2、3 行是明细（1），第 1、4 行不在组里（0）。
	for rn, want := range map[int]string{1: "0", 2: "1", 3: "1", 4: "0"} {
		cell := rowHeadCell(t, v.HTML, rn)
		if !strings.Contains(cell, `data-ol-level="`+want+`"`) {
			t.Errorf("第 %d 行的行号格 = %s，层级要 %s", rn, cell, want)
		}
	}
	mustCount(t, v.HTML, `<span class="ws-ol-btn"`, 1)
	// 钮在汇总行（第 1 行），不在明细行上。
	if !strings.Contains(rowHeadCell(t, v.HTML, 1), `<span class="ws-ol-btn"`) {
		t.Errorf("汇总行那一只没带钮：%s", rowHeadCell(t, v.HTML, 1))
	}
	for _, rn := range []int{2, 3, 4} {
		if strings.Contains(rowHeadCell(t, v.HTML, rn), `<span class="ws-ol-btn"`) {
			t.Errorf("第 %d 行不该有钮：%s", rn, rowHeadCell(t, v.HTML, rn))
		}
	}
	// 区间递给前端的那三个数就是本族算出来的区间：第 2 到第 3 行。
	mustContain(t, v.HTML, `data-ol-sum="1" data-ol-start="2" data-ol-end="3"`)

	w := joined(v.Warnings)
	if !strings.Contains(w, "2 行写着分组层级") {
		t.Errorf("分组行数没记账：%v", v.Warnings)
	}
	if !strings.Contains(w, "1 枚折叠钮") {
		t.Errorf("钮的枚数没记账：%v", v.Warnings)
	}
	// 方向要说得出吃的是哪个属性——用户核对「为什么钮在上/在下」就靠这一句。
	if !strings.Contains(w, "summaryBelow=false") {
		t.Errorf("没报出文件里的折叠方向：%v", v.Warnings)
	}
	if strings.Contains(w, "只在 xlsx 上接了") {
		t.Errorf("xlsx 上说起了 .xls 的欠账：%v", v.Warnings)
	}
}

// TestRenderSummaryBelowFlipsTheButtonRow 同一份层级表，方向不同则汇总行不同。
//
// 这一条钉的是「补的那半支触发判据真接到了纸上」：只有区间算法换了方向、
// 而纸面上钮跟着挪到第 4 行，summaryBelow 这一枚才算真被读到并用到。
func TestRenderSummaryBelowFlipsTheButtonRow(t *testing.T) {
	tr := true
	path := groupedXlsx(t, []int{0, 1, 1, 0}, nil, &tr)
	v := render(t, path, Options{})
	mustCount(t, v.HTML, `<span class="ws-ol-btn"`, 1)
	mustContain(t, v.HTML, `data-ol-sum="4" data-ol-start="2" data-ol-end="3"`)
	if strings.Contains(rowHeadCell(t, v.HTML, 1), `<span class="ws-ol-btn"`) {
		t.Errorf("汇总在下时第 1 行不该有钮：%s", rowHeadCell(t, v.HTML, 1))
	}
	if !strings.Contains(joined(v.Warnings), "summaryBelow=true") {
		t.Errorf("没报出 summaryBelow=true：%v", v.Warnings)
	}
}

// TestRenderNoButtonWhenGroupCollapsedInFile 明细整组藏着时不画钮，但要把这一组点名。
//
// 「没画」与「没读」是两件事：前者要有可见的说法（那一句警告），后者才是我们的欠账。
func TestRenderNoButtonWhenGroupCollapsedInFile(t *testing.T) {
	fl := false // 这一只需要真有一组可折：汇总在上（false）才把第 2–3 行算成一组
	path := groupedXlsx(t, []int{0, 1, 1}, map[int]bool{2: true, 3: true}, &fl)
	v := render(t, path, Options{})
	mustCount(t, v.HTML, `<span class="ws-ol-btn"`, 0)
	mustAbsent(t, v.HTML, `data-row="2"`) // 隐藏行不画：既有口径，本批没动
	w := joined(v.Warnings)
	if !strings.Contains(w, "另有 1 组在文件里就是折叠状态") {
		t.Errorf("折叠在文件里的那一组没记账：%v", v.Warnings)
	}
	if !strings.Contains(w, "0 枚折叠钮") {
		t.Errorf("钮的枚数没对上（整组藏着时要报 0 枚）：%v", v.Warnings)
	}
}

// TestRenderXlsSaysTheOutlineGapIsOurs .xls 这一族没接行分组，页面上要说出来。
//
// 判据是那句警告而不是静默：BIFF 的 ROW 记录里也有 outline level，读侧这一批只做了 xlsx，
// 沉默会让用户以为「这份文件里没有分组」，而真实原因是我们还没读它。
func TestRenderXlsSaysTheOutlineGapIsOurs(t *testing.T) {
	v := render(t, xlsPath(t, "ol", single(1252, nil, rNumber(0, 0, 0, 1))), Options{})
	if n := strings.Count(joined(v.Warnings), "只在 xlsx 上接了"); n != 1 {
		t.Errorf("那句欠账的警告出现 %d 次，要恰好 1 次：%v", n, v.Warnings)
	}
	mustCount(t, v.HTML, `<span class="ws-ol-btn"`, 0)
}

// TestRenderEmptyXlsxSaysNothingAboutXls 空的 xlsx 不许被当成「这一族没接」。
//
// 这一条是改判据时踩出来的：第一版拿 rowLevels==nil 当「没读」，而空表同样是 nil，
// 于是那句 .xls 的欠账会对着 xlsx 说。现在改吃 levelsRead，这条就是它的守门人。
func TestRenderEmptyXlsxSaysNothingAboutXls(t *testing.T) {
	empty := writeXlsx(t, func(f *excelize.File) {})
	v := render(t, empty, Options{})
	if w := joined(v.Warnings); strings.Contains(w, "只在 xlsx 上接了") {
		t.Errorf("空 xlsx 上说起了 .xls 的欠账：%v", v.Warnings)
	}
	if w := joined(v.Warnings); strings.Contains(w, "写着分组层级") {
		t.Errorf("空 xlsx 报了分组读数：%v", v.Warnings)
	}
}

// sparseOutlineXlsx 手写一份**稀疏**的 xlsx：文件里只有第 1 与第 5 两枚 <row> 元素，
// 第 5 行写着 outlineLevel="1" 与 hidden="1"，表头上另写 sheetPr/outlinePr@summaryBelow="0"
// （那一枚属性住在 <sheetPr> 里面，直接挂在 worksheet 上是不算数的——第一版就是这么写错的，
// 于是读回来的是缺省 true，而测试只看见了「层级对了、方向没对」）。
//
// 为什么非要手敲这五个 part：excelize 自己写出来的夹具永远是稠密的（SetRowOutlineLevel
// 要先有那一行），而真 Excel 存出来的稿子中间的空档根本不落 <row> 元素。
// 「层级按 Excel 行号问得到吗」这一条只有稀疏表能判。
func sparseOutlineXlsx(t *testing.T) string {
	t.Helper()
	const (
		ct = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
			`</Types>`
		rels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
			`</Relationships>`
		wb = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
			`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
			`<sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`
		wbr = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
			`</Relationships>`
		sh = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
			`<dimension ref="A1:A5"/>` +
			`<sheetPr><outlinePr summaryBelow="0" summaryRight="1"/></sheetPr><sheetData>` +
			`<row r="1"><c r="A1" t="inlineStr"><is><t>一</t></is></c></row>` +
			`<row r="5" outlineLevel="1" hidden="1"><c r="A5" t="inlineStr"><is><t>五</t></is></c></row>` +
			`</sheetData></worksheet>`
	)
	path := filepath.Join(t.TempDir(), "sparse.xlsx")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(file)
	for _, m := range []struct{ name, body string }{
		{"[Content_Types].xml", ct},
		{"_rels/.rels", rels},
		{"xl/workbook.xml", wb},
		{"xl/_rels/workbook.xml.rels", wbr},
		{"xl/worksheets/sheet1.xml", sh},
	} {
		w, err := zw.Create(m.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(m.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLoadSheetReadsSparseOutline 稀疏表上「按 Excel 行号问层级」要问得准，一路到纸面。
//
// 三个返回值各钉一件事：
//   - rowLevels[4]（第 5 行）＝1 而第 1 行＝0：问的是行号而不是数组下标；
//     如果照着迭代器那份 RowOpts 读（它压根没填 OutlineLevel），这里全是 0，测试当场红。
//   - summaryBelow＝false：这枚属性是从手写的 outlinePr 上读的，不是 excelize 自己回写的。
//   - 页面上：第 5 行藏着所以不画（既有口径），而那一组要能被点名成「折叠在文件里」。
func TestLoadSheetReadsSparseOutline(t *testing.T) {
	path := sparseOutlineXlsx(t)
	m := modelOf(t, path)
	if len(m.rowLevels) < 5 {
		t.Fatalf("只存到 %d 行的层级，这份夹具至少有第 5 行", len(m.rowLevels))
	}
	if m.rowLevels[4] != 1 {
		t.Errorf("第 5 行的层级 = %d，要 1（文件里写着 outlineLevel=\"1\"）", m.rowLevels[4])
	}
	if m.rowLevels[0] != 0 {
		t.Errorf("第 1 行的层级 = %d，要 0", m.rowLevels[0])
	}
	if m.outlineRows != 1 {
		t.Errorf("outlineRows=%d，要 1", m.outlineRows)
	}
	if m.summaryBelow {
		t.Errorf("summaryBelow=true，文件里明明写了 outlinePr@summaryBelow=\"0\"")
	}

	v := render(t, path, Options{})
	mustAbsent(t, v.HTML, `data-row="5"`) // 藏着的那一行不画：既有口径，这一批没动
	mustCount(t, v.HTML, `<span class="ws-ol-btn"`, 0)
	w := joined(v.Warnings)
	if !strings.Contains(w, "1 行写着分组层级") {
		t.Errorf("稀疏表的分组行数没记账：%v", v.Warnings)
	}
	if !strings.Contains(w, "另有 1 组在文件里就是折叠状态") {
		t.Errorf("稀疏表里那一组折叠的明细没记账：%v", v.Warnings)
	}
}
