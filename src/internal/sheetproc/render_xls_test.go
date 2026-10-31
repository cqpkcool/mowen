package sheetproc

// .xls 接进产品路径以后的判据（Render 那一条路）。
//
// 这一族与 biff_model_test.go 的分界是「量哪一段」：那边量的是读数→模型的换算，
// 直接问 biffModels 要对象；这里量的是**用户点开后看到什么**——文件从磁盘进、HTML 与警告出。
// 少了这一族，读者可以整族绿着而产品上一次都没被走到（本族的老账：测的是一条路、跑的是另一条）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// xlsPath 把工作簿流装进 OLE 容器、按名字落到这条测试自己的临时目录，返回绝对路径。
//
// 与 synth 的差别是故意的：那一只在内存里直接开回 biffBook（读层判据要的正是那个对象），
// 这一只必须让 Render 从文件读一遍——接线那一段（os.ReadFile → openBiffBook → 逐表渲染）
// 只有从路径进来才算被走到。
func xlsPath(t *testing.T, name string, workbook []byte) string {
	t.Helper()
	file := cfbFile([]cfbStream{{name: "Workbook", data: workbook}})
	path := filepath.Join(t.TempDir(), name+".xls")
	if err := os.WriteFile(path, file, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestRenderXlsDrawsGrid .xls 走通了页面：网格、文字、格数与工作表名单都从真文件里出来。
//
// 这一条是「xls 提示不支持」那个用户可见毛病的正面判据：只钉 Owns 或 Family 的返回值，
// 把 renderBiff 那条分岔改坏（或让它返回 nil HTML）测试照旧绿，而页面点开是一片空白。
func TestRenderXlsDrawsGrid(t *testing.T) {
	path := xlsPath(t, "grid", single(1252, [][]byte{xusHigh("甲")},
		rLabelSST(0, 0, 0, 0), rNumber(1, 1, 0, 2.5)))
	v := render(t, path, Options{})
	mustContain(t, v.HTML, `<table class="ws-tbl"`)
	cells := tdCells(v.HTML)
	if cells["A1"] != "甲" {
		t.Errorf("A1 画成 %q，期望共享串里那个「甲」", cells["A1"])
	}
	// 数值格落在 B2：折出来的必须是那个数本身（档 B 的口径，见 biff_numfmt.go 顶部）。
	if cells["B2"] != "2.5" {
		t.Errorf("B2 画成 %q，期望 2.5", cells["B2"])
	}
	if v.Cells != 2 {
		t.Errorf("Cells=%d，期望 2（两格都画出来了）", v.Cells)
	}
	if len(v.Sheets) != 1 || v.Sheets[0].Name != "第一表" {
		t.Fatalf("工作表名单没接进产出：%+v", v.Sheets)
	}
	if v.Sheets[0].Rows != 2 || v.Sheets[0].Cols != 2 {
		t.Errorf("概况读数=%+v，期望 2 行 2 列（行与列都得从真文件撑出来）", v.Sheets[0])
	}
	// 常规衣服的两格不该惊动那两句损失话（见 TestRenderXlsWarnsRawFormats）。
	for _, s := range v.Warnings {
		if strings.Contains(s, "序列号") || strings.Contains(s, "那个数本身") {
			t.Errorf("全是常规衣服的夹具却说出了损失话：%q", s)
		}
	}
}

// TestRenderXlsUppercaseExt 大写 .XLS 必须照样画：扩展名的大小写不是内容属性。
//
// 分岔用的是小写化后的比对（Render 里那两行），这一条钉的是「别只测缺省那枚」。
func TestRenderXlsUppercaseExt(t *testing.T) {
	workbook := single(1252, [][]byte{xusHigh("大写")}, rLabelSST(0, 0, 0, 0))
	file := cfbFile([]cfbStream{{name: "Workbook", data: workbook}})
	path := filepath.Join(t.TempDir(), "UPPER.XLS")
	if err := os.WriteFile(path, file, 0o644); err != nil {
		t.Fatal(err)
	}
	v, err := Render(path, Options{})
	if err != nil {
		t.Fatalf("大写扩展名该被接受：%v", err)
	}
	mustContain(t, v.HTML, "大写")
}

// TestRenderXlsWarnsRawFormats 带格式码的那几格必须在出口点名：画的是数本身，不是折出来的字。
//
// 量的是页面拿得到的那两份产出（Warnings 里的句子与格子里的字），不是账本字段：
// 账本改了名、句子还在说，用户看不出任何差别；句子没了而账还在动，用户就会把「预览没折」读成「文件本来如此」。
func TestRenderXlsWarnsRawFormats(t *testing.T) {
	v := render(t, xlsPath(t, "formats", numfmtStream()), Options{})
	cells := tdCells(v.HTML)
	// 四格同一个 1234.5：穿着日期衣服的那格也不许被折成日期串（那一步本层没有）。
	for _, ref := range []string{"A1", "B1", "C1", "D1"} {
		if cells[ref] != "1234.5" {
			t.Errorf("%s 画成 %q，期望 1234.5（衣服不同不改变页面上那个数）", ref, cells[ref])
		}
	}
	var saidNumber, saidDate bool
	for _, s := range v.Warnings {
		if strings.Contains(s, "那个数本身") {
			saidNumber = true
			if !strings.HasPrefix(s, "2 格") {
				t.Errorf("数式那一族的话术开头是 %q，期望以「2 格」起头（按格计，不是按衣服计）", s)
			}
		}
		if strings.Contains(s, "序列号") {
			saidDate = true
			if !strings.HasPrefix(s, "1 格") {
				t.Errorf("日期那一族的话术开头是 %q，期望以「1 格」起头", s)
			}
		}
	}
	if !saidNumber {
		t.Error("两格写着数式格式却没说：用户会把 1234.5 读成「这个文件里就是 1234.5」")
	}
	if !saidDate {
		t.Error("一格写着日期格式却没说：那一格画的其实是序列号，不说就是让用户去猜")
	}
}

// TestRenderXlsSheetFilter 只画被点名的那张表，且报不出来时把现有表名都列出来。
//
// 话术必须与 .xlsx 那一路逐字同形（两边共用的是同一句用户听得懂的话）；
// 不同形的症状是前端按扩展名分了两套错误处理，其中一套从没被走到。
// 两张表的名字取成「一条含另一条」：选路写成前缀/包含匹配的话在这里就会多画一张，
// 而名字互不相同时那种坏法是测不出来的。
func TestRenderXlsSheetFilter(t *testing.T) {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords())
	path := xlsPath(t, "two-sheets", bookStream(global,
		sheetSpec{name: "表一", visible: true, body: sheetStream(rNumber(0, 0, 0, 1))},
		sheetSpec{name: "表一备", visible: true, body: sheetStream(rNumber(0, 0, 0, 2), rNumber(0, 1, 0, 3))}))

	v := render(t, path, Options{Sheet: "表一"})
	if len(v.Sheets) != 1 || v.Sheets[0].Name != "表一" {
		t.Fatalf("点名一张却画出 %d 张：%+v（选路必须是整名相等，不是包含）", len(v.Sheets), v.Sheets)
	}
	cells := tdCells(v.HTML)
	// 「表一备」那一格的读数（A1=2、B1=3）不许出现在这里：它是被包含匹配那一刀唯一能带进来的那张。
	if len(cells) != 1 || cells["A1"] != "1" {
		t.Errorf("只画那一张时格子读数是 %+v，期望只有 A1=1", cells)
	}
	// 序号重排：挑剩的那张在页面上是第 0 张，否则前端按序号选中时会点到隔壁那张。
	mustContain(t, v.HTML, `data-sheet-index="0"`)
	if v.Sheets[0].Rows != 1 || v.Sheets[0].Cols != 1 {
		t.Errorf("挑剩那张的概况=%+v，期望 1 行 2 列（序号还要从 0 重排，前端按序号点的那张才是它）", v.Sheets[0])
	}

	_, err := Render(path, Options{Sheet: "不存在"})
	if err == nil {
		t.Fatal("点名一张不存在的工作表却没拒绝")
	}
	xlsxWord := "工作簿里没有名为 不存在 的工作表（现有：表一 / 表一备）"
	if err.Error() != xlsxWord {
		t.Errorf("拒绝话术是 %q，期望与 .xlsx 那一路逐字相同：%q", err.Error(), xlsxWord)
	}

	// 再点第二张：它在全局登记里本就是第 1 张，页面上必须重排成第 0 张。
	// 只点第一张的话这一支永远量不到——那张的序号原样也是 0，删掉重排那一段照样绿。
	second := render(t, path, Options{Sheet: "表一备"})
	mustContain(t, second.HTML, `data-sheet-index="0"`)
	c2 := tdCells(second.HTML)
	if c2["A1"] != "2" || c2["B1"] != "3" {
		t.Errorf("点第二张时格子读数是 %+v，期望 A1=2、B1=3", c2)
	}
}

// TestRenderXlsCarriesReaderNotes 读者层那些「文件里有、这一层没画出来」的说明必须出口可见。
//
// 两句各走一条来路：全局区那一句（有几张登记的不是工作表）来自 book.notes，
// 单张表那一句（有格子指着 SST 外头）来自 sh.notes 并由渲染那一趟冠上表名。
// 少任何一句，用户都会把「画成空的那一格」读成「文件里那格本来就空」。
func TestRenderXlsCarriesReaderNotes(t *testing.T) {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords(),
		sstRec([][]byte{xusHigh("只有这一条")}))
	path := xlsPath(t, "reader-notes", bookStream(global,
		sheetSpec{name: "越界表", visible: true, body: sheetStream(rLabelSST(0, 0, 0, 9))},
		sheetSpec{name: "图表页", visible: true, kind: 2, body: sheetStream()}))
	v := render(t, path, Options{})
	if got := tdCells(v.HTML)["A1"]; got != "" {
		t.Errorf("SST 越界那一格画成了 %q，期望留空（画空是对的，下面那句说明才是这一条要量的）", got)
	}
	var sawBook, sawSheet bool
	for _, s := range v.Warnings {
		if strings.Contains(s, "1 张登记在簿的不是工作表") {
			sawBook = true
		}
		if strings.Contains(s, "工作表 越界表：") && strings.Contains(s, "共享字符串表外头") {
			sawSheet = true
		}
	}
	if !sawBook {
		t.Errorf("全局区那句说明没出口：%q", v.Warnings)
	}
	if !sawSheet {
		t.Errorf("单张表那句说明没出口、或没冠上表名：%q", v.Warnings)
	}
}

// TestRenderXlsCarriesLedgerToWarnings 衣服层那笔账（色号解不出）要从 Render 的出口说出口。
//
// 这一条与 biff_style_test.go 的 TestBiffColourIndexOutsideTheMapIsAccounted 分界清楚：
// 那边量的是账本字段动没动，这里量的是动了的账在页面上有没有那句话。
// 只钉账本的话，warnUnpaintable 里那一句被删掉或门槛抬高（>0 改成 >1）都照旧绿。
func TestRenderXlsCarriesLedgerToWarnings(t *testing.T) {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252),
		fontRec(fontSpec{name: "宋体", heightTw: 200, colour: 64}), xfRec(xfSpec{font: 0}))
	path := xlsPath(t, "colour-64", bookStream(global,
		sheetSpec{name: "系统色", visible: true, body: sheetStream(rNumber(0, 0, 0, 1))}))
	v := render(t, path, Options{})
	var saw bool
	for _, s := range v.Warnings {
		if strings.HasPrefix(s, "1 处颜色解不出色值") {
			saw = true
		}
	}
	if !saw {
		t.Errorf("64 号系统色那一笔账没在出口说出口：%q", v.Warnings)
	}
}

// sheetSection 从整页 HTML 里切出某一张表那一段。
//
// 两张表有同名的一格（都写着 A1）时按整页读会读到隔壁那一段：tdAttr 取的是第一个命中。
func sheetSection(t *testing.T, html, name string) string {
	t.Helper()
	const marker = `<section class="ws-sheet" data-sheet="`
	i := strings.Index(html, marker+name+`"`)
	if i < 0 {
		t.Fatalf("产物里没有那张 %s\n%s", name, html)
	}
	if j := strings.Index(html[i+len(marker):], marker); j >= 0 {
		return html[i : i+len(marker)+j]
	}
	return html[i:]
}

// TestRenderXlsSheetStyleIndexIsSwapped 换表时「格名 → 衣服号」那一份索引必须整份换掉。
//
// 两张表同名的一格 A1 都写着长文字：第一张的右邻 B1 是空的却刷了底色，文字必须被它挡住（裁掉）；
// 第二张压根没写 B1，同样的 A1 就该溢得出去。留着上一张那份索引的症状是第二张也被
// 「隔壁表那一格的底色」挡住——页面上多出一截裁字，而文件里那一张没有那一格。
// 反向的坏法（改成往里加而不整份换）由同一对判据抓：两张表会画成同一种溢出形状。
//
// 列闸收到 1 是这一条判据的承重墙，不是凑数：spillsRight 只有走到**行尾以外**才回头问文件
// （见 html.go 的 xfAt 那一支），而行里已经排着 B1 时它读的是行内那一格自己的衣服。
// 不裁这一列，两份形状量的都不是 useSheet 换掉的那份索引——把它整行删掉，这一条照旧绿
// （第 11 轮台账里 W09 那一格活下来就是这个原因，现在把它钉回有后果的那一支）。
func TestRenderXlsSheetStyleIndexIsSwapped(t *testing.T) {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252),
		fontRec(fontSpec{name: "宋体", heightTw: 200}), sstRec([][]byte{xusHigh("这一串文字很长")}),
		xfRec(xfSpec{}), xfRec(xfSpec{pattern: 1, fgCol: 5}))
	path := xlsPath(t, "spill-two-sheets", bookStream(global,
		sheetSpec{name: "挡溢表", visible: true,
			body: sheetStream(rLabelSST(0, 0, 0, 0), rBlank(0, 1, 1))},
		sheetSpec{name: "无挡表", visible: true, body: sheetStream(rLabelSST(0, 0, 0, 0))}))
	v := render(t, path, Options{MaxCols: 1})

	first := tdAttr(t, sheetSection(t, v.HTML, "挡溢表"), "A1")
	if !strings.Contains(first, "overflow:hidden") {
		t.Errorf("右邻刷了底色的那一张没把溢出裁掉：%s", first)
	}
	second := tdAttr(t, sheetSection(t, v.HTML, "无挡表"), "A1")
	if strings.Contains(second, "overflow:hidden") || !strings.Contains(second, "position:relative") {
		t.Errorf("没写右邻的那一张被隔壁表的底色挡住了：%s（期望溢得出去）", second)
	}
}

// TestRenderXlsOneSheetBrokenKeepsOthers 一张表读失败只让它自己进警告，其余表照画。
//
// 夹具的坏法是「BOUNDSHEET 登记成工作表，子流开头那条 BOF 却说自己是图表页」——
// 真机上这种漂移来自被截断或被改写过偏移的文件（源: [MS-XLS] 2.3.2 子流偏移 / 2.4.16 BOF）。
// 判据要的是「好的那张仍在 HTML 里 + 坏的名字与原因在警告里 + 名单里给它留一行」，
// 少任何一样都会让用户看到一张平空消失的表。
func TestRenderXlsOneSheetBrokenKeepsOthers(t *testing.T) {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords())
	bad := cat(rec(opBOF, bofBody(0x0020)), rec(opEOF, nil)) // dt=0x0020 图表页，不是工作表
	path := xlsPath(t, "half-broken", bookStream(global,
		sheetSpec{name: "好的", visible: true, body: sheetStream(rNumber(0, 0, 0, 7))},
		sheetSpec{name: "坏的", visible: true, body: bad}))

	v := render(t, path, Options{})
	if got := tdCells(v.HTML)["A1"]; got != "7" {
		t.Errorf("隔壁那张坏表把这一张也带走了：A1=%q，期望 7", got)
	}
	var named bool
	for _, s := range v.Warnings {
		if strings.Contains(s, "坏的") && strings.Contains(s, "版式读取失败") {
			named = true
		}
	}
	if !named {
		t.Errorf("读失败的那张表没在警告里点名（名字与原因都得说）：%q", v.Warnings)
	}
	if len(v.Sheets) != 2 || v.Sheets[1].Name != "坏的" || v.Sheets[1].Rows != 0 {
		t.Errorf("名单没给坏表留那一行：%+v", v.Sheets)
	}
}

// TestRenderXlsNoDrawableSheet 整份工作簿只有图表页时按失败返回，而不是画一张空网格。
//
// 这一条与 .xlsx 那一路「没有工作表」同一支：宁可让用户看到一句原因，也不给一个能点开、
// 却一格都没有的预览。
func TestRenderXlsNoDrawableSheet(t *testing.T) {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords())
	path := xlsPath(t, "charts-only", bookStream(global,
		sheetSpec{name: "图表页", visible: true, kind: 2, body: sheetStream()}))
	if _, err := Render(path, Options{}); err == nil {
		t.Fatal("全是图表页的工作簿被画成了成功")
	} else if !strings.Contains(err.Error(), "图表页") {
		t.Errorf("拒绝话术没说到登记的那些张是什么：%q", err.Error())
	}
}
