package sheetproc

// .xls 记录与值层的判据：字节怎么排、读出来该是什么，逐条点名。
//
// 每条夹具都会同时落进 MOWEN_BIFF_SYNTH 那个目录（见 biff_fixture_test.go 的 synth），
// 由仓库外的 scratch/xlsoracle 拿 xlrd 再读一遍：这里断言「本层该读出什么」，
// 那趟比对断言「这段字节真被第二个读者认成一个 .xls」。
//
// 那趟扫掠把每条夹具落进三档之一，条数由它自己报（compare.py 末尾那行 TOTAL，别把数字抄到这里）：
//   ① 逐字段一致；② 两边都打不开＝同一档，算一致（版本闸、图表页、被改坏的计数那几条）；
//   ③ 登记在册的刻意分歧＝逐条写明谁的说法、为什么（在 compare.py 的 EXPECTED 里）。
// 第三档不是白名单：没登记的差异判红，登记过而这一轮没复现出来也判红——
// 账面落后于代码的那种绿比红更坏。属于③的两类各有各的理由：
// 「本层比参考实现耐读」（畸形字节来了也先把能读的格子画完，xlrd 直接放弃整份文件），
// 以及 codepage 那一格两边量的本来不是同一样东西（本层回字面值，xlrd 回它替文件假定的 1200）。

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

// single 一条 CODEPAGE（可省）+ 一条 SST（可省）+ 一张表：值层判据最常用的形状。
//
// codepage 传 0＝不写 CODEPAGE 记录：BIFF8 的 8 位段与那条记录无关（理由见 runeOfEachByte），
// 所以这一支既不改变读法，也不留说明。
func single(codepage uint16, sst [][]byte, records ...[]byte) []byte {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)))
	if codepage != 0 {
		global = cat(global, codepageRec(codepage))
	}
	global = cat(global, styleRecords()) // 衣服号要有表可查，见 styleRecords
	if len(sst) > 0 {
		global = cat(global, sstRec(sst))
	}
	return bookStream(global, sheetSpec{name: "第一表", visible: true, body: sheetStream(records...)})
}

// cachedWide 公式格缓存那 8 字节的普通一支：一个 double（末两字节不是全 FF）。
func cachedWide(v float64) []byte { return ff(v) }

// cachedSpecial 缓存那 8 字节的特殊一支：末两字节全 FF，首字节说结果是哪一类，第 3 字节带值。
func cachedSpecial(first, third byte) []byte {
	return []byte{first, 0, third, 0, 0, 0, 0xFF, 0xFF}
}

// nameOf 代码页/版本号进夹具文件名用十进制：与警告语里报的号同一个写法，比对时才认得出是哪一条。
func nameOf(v uint16) string { return strconv.FormatUint(uint64(v), 10) }

func TestBiffOpensWorkbookAndBookStreamNames(t *testing.T) {
	// 97-2003 写 "Workbook"，更早那代写 "Book"：两条都得开开，少认一个就是少一类能开的文件。
	workbook := single(1252, [][]byte{xusHigh("甲")}, rLabelSST(0, 0, 0, 0))
	for _, name := range []string{"Workbook", "Book"} {
		file := cfbFile([]cfbStream{{name: name, data: workbook}})
		b, err := openBiffBook(file)
		if err != nil {
			t.Fatalf("%s 流开不开：%v", name, err)
		}
		if got := cellAt(oneSheet(t, b), 0, 0).text; got != "甲" {
			t.Fatalf("%s 流读出的文字＝%q，要 甲", name, got)
		}
	}
}

func TestBiffRefusesContainerWithoutSheetStream(t *testing.T) {
	file := cfbFile([]cfbStream{{name: "WordDocument", data: []byte("不是工作簿")}})
	if err := fileErr(t, file); !strings.Contains(err.Error(), "没有 Workbook / Book 流") {
		t.Fatalf("拒绝语没点名缺的是哪条流：%v", err)
	}
}

func TestBiffEncryptedContainerSaysEncryptedNotCorrupt(t *testing.T) {
	// 只有加密流、没有正文流：话说清「是加密」，用户才不会拿一个加密文件去查读取器的错。
	file := cfbFile([]cfbStream{{name: "EncryptedDocument", data: []byte("密文")},
		{name: "EncryptedDocumentStream", data: []byte("密文")}})
	if err := fileErr(t, file); !strings.Contains(err.Error(), "加密") {
		t.Fatalf("拒绝语该说的是加密：%v", err)
	}
}

func TestBiffRefusesPreBiff8Versions(t *testing.T) {
	// vers 是流首那条 BOF 的前两字节。5/95 与 4 更早两支的拒绝语各说各的：
	// 给用户的下一步不一样（另存一次 vs 这一族压根不收）。
	for _, tc := range []struct {
		vers uint16
		want string
	}{
		{0x0500, "Excel 5/95"},
		{0x0400, "Excel 4 或更早"},
		{0x0300, "Excel 4 或更早"},
		{0x0060, "BIFF 版本 0x0060"}, // 曾把 0x0600 手抄成这一支，症状是所有真文件一律被判「版本读不了」
	} {
		body := cat(w16(tc.vers), w16(bofTypeWorkbook), w16(1956), w16(1997), make([]byte, 12))
		stream := bookStream(rec(opBOF, body), sheetSpec{name: "S", body: sheetStream()})
		err := synthErr(t, "vers_"+nameOf(tc.vers), stream)
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("vers=0x%04X 的拒绝语＝%q，要含 %q", tc.vers, err.Error(), tc.want)
		}
	}
}

func TestBiffRefusesGlobalsThatAreNotAWorkbook(t *testing.T) {
	// 流首那条 BOF 的 dt 不是 0x0005：可能是图表编辑器或工作区，不是工作簿的全局区。
	stream := bookStream(rec(opBOF, cat(w16(biffVersion8), w16(0x0020), w16(1), w16(1))),
		sheetSpec{name: "S", body: sheetStream()})
	if err := synthErr(t, "dt_chart", stream); !strings.Contains(err.Error(), "不是工作簿的全局区") {
		t.Fatalf("dt=0x0020 该按「不是全局区」拒：%v", err)
	}
	// 流首根本不是 BOF。
	file := cfbFile([]cfbStream{{name: "Workbook", data: rec(opEOF, nil)}})
	if err := fileErr(t, file); !strings.Contains(err.Error(), "不是以 BOF 开头") {
		t.Fatalf("首条不是 BOF 时拒绝语没到位：%v", err)
	}
}

func TestBiffSheetBOFMustBeAWorksheet(t *testing.T) {
	// BOUNDSHEET 的偏移指向一条 dt=0x0020 的 BOF：那张表点名作废，其余的照读。
	notSheet := cat(rec(opBOF, cat(w16(biffVersion8), w16(0x0020), w16(1), w16(1))), rec(opEOF, nil))
	stream := bookStream(cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords()),
		sheetSpec{name: "说是表", kind: 0, body: notSheet},
		sheetSpec{name: "真是表", kind: 0, body: sheetStream(rNumber(0, 0, 0, 7))})
	b := synth(t, "sheet_bof_wrong_dt", stream)
	if _, err := b.readSheet(b.sheets[0]); err == nil || !strings.Contains(err.Error(), "不是一张工作表") {
		t.Fatalf("子流首条不是工作表时没点名：%v", err)
	}
	sh, err := b.readSheet(b.sheets[1])
	if err != nil {
		t.Fatal(err)
	}
	if cellAt(sh, 0, 0).num != 7 {
		t.Fatal("同一份文件里另一张表也读不出了")
	}
}

func TestBiffRefusesFilepass(t *testing.T) {
	// 旧版加密在 BOF 之后立刻给一条 FILEPASS：正文在那之后，本族不解密码。
	stream := bookStream(cat(rec(opBOF, bofBody(bofTypeWorkbook)), rec(opFilepass, w16(1))),
		sheetSpec{name: "S", body: sheetStream()})
	if err := synthErr(t, "filepass", stream); !strings.Contains(err.Error(), "不解密码") {
		t.Fatalf("FILEPASS 的拒绝语该说的是加密：%v", err)
	}
}

func TestBiffRefusesOversizedRecordBody(t *testing.T) {
	// 单条体超过 8224＝不是 BIFF8 的形状，多半是被改坏的长度；读下去会得到一堆错位记录。
	head := []byte{0x09, 0x08, 0x13, 0x23} // op=0x0809，长度声明 0x2313＝8979
	stream := cat(head, make([]byte, 8979), rec(opBOF, bofBody(bofTypeWorkbook)))
	file := cfbFile([]cfbStream{{name: "Workbook", data: stream}})
	if err := fileErr(t, file); !strings.Contains(err.Error(), "超过单条上界") {
		t.Fatalf("超长记录没被点名：%v", err)
	}
}

func TestBiffRefusesTruncatedRecord(t *testing.T) {
	// 声明了长度而流尾不够：截断的 Workbook 会读出一堆位置错乱的记录，宁可整份拒读。
	// 流得铺过 4096——那是容器读侧认「真实长度」的下限（见 cfbFile：短于它的流只能连扇区留白一起声明，
	// 尾部多出来的零会被当成正文读下去，症状是「截断的文件也开得动」）。
	filler := rec(0x087C, make([]byte, 4070)) // 一条本层不认的长记录：全局区按未知跳过
	stream := cat(rec(opBOF, bofBody(bofTypeWorkbook)), filler, w16(opNumber), w16(20), make([]byte, 6))
	file := cfbFile([]cfbStream{{name: "Workbook", data: stream}})
	if err := fileErr(t, file); !strings.Contains(err.Error(), "流里只剩") {
		t.Fatalf("截断的记录没被点名：%v", err)
	}
}

func TestBiffBoundsheetOffsetsFindTheRightSheet(t *testing.T) {
	// 两张表各有一格，其中一张是隐藏的。偏移算错的症状不是报错，而是第二张表读出隔壁的内容。
	full := bookStream(cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords(),
		sstRec([][]byte{xusHigh("第一")})),
		sheetSpec{name: "表一", visible: true, body: sheetStream(rLabelSST(3, 4, 0, 0))},
		sheetSpec{name: "表二", visible: false, body: sheetStream(rNumber(9, 1, 0, 2.5))})
	b := synth(t, "two_sheets", full)
	if len(b.sheets) != 2 {
		t.Fatalf("登记了 %d 张表，要 2", len(b.sheets))
	}
	if b.sheets[1].visible {
		t.Fatal("第二张表的隐藏位没读到")
	}
	sh0, err := b.readSheet(b.sheets[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := cellAt(sh0, 3, 4).text; got != "第一" {
		t.Fatalf("表一那格＝%q，要 第一（偏移或 SST 错位）", got)
	}
	if sh0.name != "表一" {
		t.Fatalf("表名＝%q，要 表一", sh0.name)
	}
	sh1, err := b.readSheet(b.sheets[1])
	if err != nil {
		t.Fatal(err)
	}
	if got := cellAt(sh1, 9, 1).num; got != 2.5 {
		t.Fatalf("表二那格＝%v，要 2.5（第二张表的偏移落错了）", got)
	}
}

func TestBiffSkipsChartAndMacroSheets(t *testing.T) {
	// BOUNDSHEET 的种类字节还会登图表页（2）与宏表（6）：没有格子网可画，筛掉要说得出筛了几张。
	notSheet := func(dt uint16) []byte {
		return cat(rec(opBOF, cat(w16(biffVersion8), w16(dt), w16(1), w16(1))), rec(opEOF, nil))
	}
	stream := bookStream(cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords()),
		sheetSpec{name: "能画的", visible: true, body: sheetStream(rNumber(0, 0, 0, 1))},
		sheetSpec{name: "图表页", visible: true, kind: 2, body: notSheet(0x0020)},
		sheetSpec{name: "宏表", visible: true, kind: 6, body: notSheet(0x0100)})
	b := synth(t, "chart_sheets", stream)
	refs := b.worksheets()
	if len(refs) != 1 || refs[0].name != "能画的" {
		t.Fatalf("该只留一张工作表，得到 %d 张", len(refs))
	}
	if !strings.Contains(strings.Join(b.notes, "|"), "2 张登记在簿的不是工作表") {
		t.Fatalf("筛掉的张数没进说明：%v", b.notes)
	}
}

func TestBiffSSTVariants(t *testing.T) {
	// 四种串形各来一条，后面再跟一条正常的：尾巴跳不干净的话，最后那条会读出前一串的残字节。
	sst := [][]byte{
		xusHigh("产险江西"),          // 两字节字符（中文那一支）
		xusComp([]byte("ok123")), // 压缩那一支，全 ASCII
		xusRT("富文本", 2),          // 字符之后跟 2 枚富文本跑
		xusPho("注音", 6),          // 字符之后跟 6 字节注音
		xusHigh("最后一串"),
	}
	cells := make([][]byte, 5)
	for i := range cells {
		cells[i] = rLabelSST(0, i, 0, i)
	}
	b := synth(t, "sst_variants", single(936, sst, cells...))
	sh := oneSheet(t, b)
	want := []string{"产险江西", "ok123", "富文本", "注音", "最后一串"}
	for col, w := range want {
		if got := cellAt(sh, 0, col).text; got != w {
			t.Fatalf("第 %d 格＝%q，要 %q（富文本/注音的尾巴没跳干净就会整片错位）", col, got, w)
		}
	}
	if len(b.sst) != 5 {
		t.Fatalf("共享串表读出 %d 条，要 5", len(b.sst))
	}
}

func TestBiffStringSpansContinue(t *testing.T) {
	// 一条串的字符横跨 SST 与 CONTINUE：续段的第一字节重说一遍压缩与否，读位置从第 1 字节起。
	// 头 8 字节 + 这条串的 cch(2)/标志(1) + 前三字之后落刀，正是 Excel 的切法。
	cut := 8 + 3 + 6
	stream := bookStream(cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(936), styleRecords(),
		sstRecSplit([][]byte{xusHigh("一二三四五六")}, cut, 0x01)),
		sheetSpec{name: "第一表", visible: true, body: sheetStream(rLabelSST(0, 0, 0, 0))})
	b := synth(t, "span_continue", stream)
	if got := cellAt(oneSheet(t, b), 0, 0).text; got != "一二三四五六" {
		t.Fatalf("跨段串＝%q，要「一二三四五六」（切点或续段标志读错）", got)
	}
}

func TestBiffCompressedRunTurnsWideMidString(t *testing.T) {
	// Excel 的写法：前半截 ASCII 走压缩，跨过去之后续段标志改成 0x01，余下的字走两字节。
	// cch 记 4＝「Q1」两枚 + 「预算」两枚（记的是码元数，与 xusHigh 同一口径）。
	item := cat(w16(4), []byte{0x00}, []byte("Q1"), xusHigh("预算")[3:])
	stream := bookStream(cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords(),
		sstRecSplit([][]byte{item}, 8+3+2, 0x01)),
		sheetSpec{name: "第一表", visible: true, body: sheetStream(rLabelSST(0, 0, 0, 0))})
	b := synth(t, "comp_then_wide", stream)
	if got := cellAt(oneSheet(t, b), 0, 0).text; got != "Q1预算" {
		t.Fatalf("压缩段接两字节段＝%q，要 Q1预算", got)
	}
}

func TestBiffSurrogatePairSplitAcrossSegments(t *testing.T) {
	// 一个 emoji 占两枚码元、cch 记 4（A + 两枚代理 + B）：切在两枚代理中间时，
	// 前段落单的高位代理要和后段配成同一个字符。
	stream := bookStream(cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1200), styleRecords(),
		sstRecSplit([][]byte{xusHigh("A\U0001F600B")}, 8+3+4, 0x01)),
		sheetSpec{name: "第一表", visible: true, body: sheetStream(rLabelSST(0, 0, 0, 0))})
	got := cellAt(oneSheet(t, synth(t, "split_surrogate", stream)), 0, 0).text
	if got != "A\U0001F600B" {
		t.Fatalf("跨段代理对＝%q，要 A😀B（切点落进了代理中间）", got)
	}
	if strings.ContainsRune(got, 0xFFFD) {
		t.Fatal("两枚代理被各读成了一个字符（页面上是 U+FFFD）")
	}

	// 反面：文件里真落了一枚没人配对的高位代理（尾巴上没有低位代理跟着）时，那一枚要显形，
	// 而不是被悄悄丢掉——用户看见 U+FFFD 知道数据坏了，看见少一个字只会以为文件里本来就少。
	// 这里不走 xusHigh：Go 的文字里放不下孤立代理，只能按码元摊。
	loneStr := cat(w16(2), []byte{0x01}, w16('A'), w16(0xD83D)) // cch=2＝一枚 'A' + 一枚孤立高位代理
	lone := single(1252, [][]byte{loneStr}, rLabelSST(0, 0, 0, 0))
	if got := cellAt(oneSheet(t, synth(t, "lone_high_surrogate", lone)), 0, 0).text; !strings.ContainsRune(got, 0xFFFD) {
		t.Fatalf("孤立的高位代理没显形：%q", got)
	}
}

// 压缩段那 8 位字节一律按字节值落，CODEPAGE 写的是几号都不改读法。这一条不是照表推的，是量出来的：
// scratch/xlsoracle/probe_highbyte_excel.py 让本机 Excel 亲手写 aU+0093b，落盘就是压缩段里的一个 0x93，
// 而同一份文件里的 U+201C 只能走两字节那一支；probe_codepage_excel.py 再把那份文件的 CODEPAGE
// 就地改成 1252 与 936（长度不变，容器照旧），Excel 读回来仍是 U+0093。
// 被移植的那份实现走同一条路：xlrd/biffh.py:296 压缩段一律 latin_1，还当场写明
// 「本地码页是 cp1252 时看着对，别的码页就露馅」。
// 于是按代码页查表把 0x93 还原成“，等于替文件编出一个 Excel 上没有的字符。
func TestBiffCompressedHighByteIsByteValueWhateverCodepage(t *testing.T) {
	for _, cp := range []uint16{1252, 936, 1200, 65001} {
		stream := single(cp, [][]byte{xusComp([]byte{0x93})}, rLabelSST(0, 0, 0, 0))
		b := synth(t, "cp_"+nameOf(cp), stream)
		if got := cellAt(oneSheet(t, b), 0, 0).text; got != "" {
			t.Fatalf("代码页 %d 的压缩字节 0x93＝%q，要 U+0093（按字节值，不查表）", cp, got)
		}
		if joined := strings.Join(b.notes, "|"); strings.Contains(joined, "代码页") || strings.Contains(joined, "高位字节") {
			t.Fatalf("代码页不该改变任何一格的读法，却留下了说明：%v", b.notes)
		}
	}
}

// 没写 CODEPAGE 也是同一读法，而且这件事不该惊动用户：本族没有任何一格靠它决定怎么还原。
func TestBiffMissingCodepageChangesNothing(t *testing.T) {
	stream := single(0, [][]byte{xusComp([]byte{'c', 'a', 'f', 0xE9})}, rLabelSST(0, 0, 0, 0))
	b := synth(t, "no_codepage", stream)
	if got := cellAt(oneSheet(t, b), 0, 0).text; got != "café" {
		t.Fatalf("无 CODEPAGE 时读出的文字＝%q，要 café", got)
	}
	if len(b.notes) != 0 {
		t.Fatalf("缺 CODEPAGE 不该留下任何说明：%v", b.notes)
	}
}

func TestBiffSSTCountBeyondSegments(t *testing.T) {
	// 声明的串数比段里能放的还多＝被改坏的计数，硬读会得到一串错位文字。
	body := cat(w32(9999), w32(9999), xusHigh("只有一条"))
	full := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1200), styleRecords(), rec(opSST, body), rec(opEOF, nil))
	file := cfbFile([]cfbStream{{name: "Workbook", data: full}})
	dumpSynth(t, "sst_count_blown", file)
	if _, err := openBiffBook(file); err == nil || !strings.Contains(err.Error(), "声明 9999 条串") {
		t.Fatalf("串数上界没拦住：%v", err)
	}
}

func TestBiffRKValues(t *testing.T) {
	// RK 的四支：整数/小数 × 是否再除一百。负数走算术右移，症状曾是把 -3 读成 1073741821。
	// 第 4 格是「小数再除百」：小数那一支只塞得下 double 的高 30 位，天生是个近似值
	// （源: decodeRK 的 dw&0xFFFFFFFC<<32），所以按相对误差校；整数那一支精确到不用校。
	intForm := func(v int32) uint32 { return uint32(v<<2) | 0x02 }
	stream := single(1252, nil,
		rRK(0, 0, 0, intForm(-3)),
		rRK(0, 1, 0, rkFloat(1.5)),
		rRK(0, 2, 0, intForm(1234)|0x01),
		rRK(0, 3, 0, rkFloat(12.34)|0x01))
	b := synth(t, "rk_variants", stream)
	sh := oneSheet(t, b)
	for col, want := range []float64{-3, 1.5, 12.34, 0.1234} {
		c := cellAt(sh, 0, col)
		if c.kind != cellNumber || math.Abs(c.num-want) > math.Abs(want)*1e-6 {
			t.Fatalf("RK 第 %d 格＝%v(%v)，要 %v", col, c.num, c.kind, want)
		}
	}
}

func TestBiffMulRKRun(t *testing.T) {
	// 一段连续列上的数：每项六字节（衣服 2 + RK 4），末列在记录的最后两字节。
	dw := func(v int32) uint32 { return uint32(v<<2) | 0x02 }
	items := []rkItem{{xf: 5, dw: dw(7)}, {xf: 6, dw: dw(8)}, {xf: 7, dw: dw(9)}}
	sh := oneSheet(t, synth(t, "mulrk", single(1252, nil, rMulRK(1, 2, items, 4))))
	for k, want := range []float64{7, 8, 9} {
		c := cellAt(sh, 1, 2+k)
		if c.num != want || c.xf != 5+k {
			t.Fatalf("MULRK 第 %d 项＝%v/xf%d，要 %v/xf%d", k, c.num, c.xf, want, 5+k)
		}
	}
}

func TestBiffMulRKMissingItemsKeepsWhatFits(t *testing.T) {
	// 声明的跨度到第 4 列（该有五项），体里却只写了第一项：Excel 从不这样，畸形文件才会。
	// 本层把放得下的那格落进去、剩下的按没写过处理；被移植的那份实现走到这儿是 IndexError（整份作废）。
	dw := func(v int32) uint32 { return uint32(v<<2) | 0x02 }
	items := []rkItem{{xf: 5, dw: dw(7)}, {xf: 6, dw: dw(8)}}
	stream := single(1252, nil, rMulRK(2, 0, items[:1], 4), rNumber(3, 0, 0, 5))
	sh := oneSheet(t, synth(t, "mulrk_trunc", stream))
	if cellAt(sh, 2, 0).num != 7 {
		t.Fatalf("截短的 MULRK 里放得下的那格也丢了：%v", cellAt(sh, 2, 0))
	}
	if _, ok := sh.cells[biffPos{2, 1}]; ok {
		t.Fatal("被截掉的那一项读了出来")
	}
	if cellAt(sh, 3, 0).num != 5 {
		t.Fatal("截短的记录把后面那条也吃了")
	}
}

func TestBiffBlankAndMulBlankCarryDress(t *testing.T) {
	// 空格不是「没写过」：它穿自己的衣服，也把矩形撑大。
	stream := single(1252, nil, rBlank(0, 0, 9), rMulBlank(0, 1, []uint16{11, 12}, 2))
	b := synth(t, "blanks", stream)
	sh := oneSheet(t, b)
	for col, xf := range map[int]int{0: 9, 1: 11, 2: 12} {
		c := cellAt(sh, 0, col)
		if c.kind != cellBlank || c.xf != xf {
			t.Fatalf("第 %d 格＝%v/xf%d，要空格与各自衣服", col, c.kind, c.xf)
		}
	}
	if sh.maxRow != 0 || sh.maxCol != 2 {
		t.Fatalf("矩形＝%d×%d，空格也该把它撑到 0×2", sh.maxRow, sh.maxCol)
	}
}

func TestBiffBoolAndErrorCells(t *testing.T) {
	stream := single(1252, nil,
		rBoolErr(0, 0, 0, 1, false), // 布尔真
		rBoolErr(0, 1, 0, 0, false), // 布尔假
		rBoolErr(0, 2, 0, 0x07, true),
		rBoolErr(0, 3, 0, 0x2A, true),
		rBoolErr(0, 4, 0, 0x55, true)) // 码表外的错误码：报数字，不编一个像模像样的文字
	b := synth(t, "boolerr", stream)
	sh := oneSheet(t, b)
	if c := cellAt(sh, 0, 0); c.kind != cellBool || !c.b {
		t.Fatalf("布尔真读成 %v/%v", c.kind, c.b)
	}
	if c := cellAt(sh, 0, 1); c.kind != cellBool || c.b {
		t.Fatalf("布尔假读成 %v/%v", c.kind, c.b)
	}
	for col, want := range map[int]string{2: "#DIV/0!", 3: "#N/A", 4: "#ERR(0x55)"} {
		if got := cellAt(sh, 0, col).text; got != want {
			t.Fatalf("第 %d 格的文字＝%q，要 %q", col, got, want)
		}
	}
}

func TestBiffInlineLabel(t *testing.T) {
	// LABEL 是整条 inline 文字（旧文件与某些写入器还用，SST 缺席时也得读得出）。
	stream := single(936, nil, rLabel(0, 0, 3, xusHigh("inline 中文")),
		rLabel(0, 1, 0, xusComp([]byte("ascii"))))
	b := synth(t, "inline_label", stream)
	sh := oneSheet(t, b)
	if got := cellAt(sh, 0, 0).text; got != "inline 中文" || cellAt(sh, 0, 0).xf != 3 {
		t.Fatalf("inline 中文＝%q/xf%d", got, cellAt(sh, 0, 0).xf)
	}
	if got := cellAt(sh, 0, 1).text; got != "ascii" {
		t.Fatalf("压缩的 inline＝%q", got)
	}
}

func TestBiffLabelSSTPointingBeyondTable(t *testing.T) {
	// 下标指到表外：那一格照画（穿着自己的衣服）并把话说出口，静默跳过会让用户以为那格本来是空的。
	stream := single(1252, [][]byte{xusHigh("只有一条")}, rLabelSST(2, 3, 7, 42))
	b := synth(t, "sst_out_of_range", stream)
	sh := oneSheet(t, b)
	c := cellAt(sh, 2, 3)
	if c.kind != cellText || c.text != "" || c.xf != 7 {
		t.Fatalf("越界那格＝%v/%q/xf%d，要「穿 7 号衣服的空文字」", c.kind, c.text, c.xf)
	}
	if !strings.Contains(strings.Join(sh.notes, "|"), "指着共享字符串表外头") {
		t.Fatalf("越界没说出口：%v", sh.notes)
	}
	if sh.maxRow != 2 || sh.maxCol != 3 {
		t.Fatalf("矩形＝%d×%d，越界那格也该撑进去", sh.maxRow, sh.maxCol)
	}
}

func TestBiffFormulaCachedNumber(t *testing.T) {
	// 缓存那 8 字节的末两枚不是全 FF 时就是一个 double：预览取上一次保存的值，绝不算公式。
	stream := single(1252, nil, rFormula(0, 1, 4, cachedWide(3.25)))
	c := cellAt(oneSheet(t, synth(t, "formula_number", stream)), 0, 1)
	if c.kind != cellNumber || c.num != 3.25 || c.xf != 4 {
		t.Fatalf("公式缓存的数＝%v/%v/xf%d", c.kind, c.num, c.xf)
	}
}

func TestBiffFormulaSpecialResults(t *testing.T) {
	// 末两枚全 FF 时首字节说结果是哪一类：1 布尔、2 错误、3 空文字（不是空格）、0 文字在后面的 STRING 里。
	stream := single(1252, nil,
		rFormula(0, 0, 0, cachedSpecial(1, 1)),
		rFormula(0, 1, 0, cachedSpecial(2, 0x07)),
		rFormula(0, 2, 5, cachedSpecial(3, 0)))
	sh := oneSheet(t, synth(t, "formula_special", stream))
	if c := cellAt(sh, 0, 0); c.kind != cellBool || !c.b {
		t.Fatalf("布尔结果＝%v/%v", c.kind, c.b)
	}
	if c := cellAt(sh, 0, 1); c.kind != cellError || c.text != "#DIV/0!" {
		t.Fatalf("错误结果＝%v/%q", c.kind, c.text)
	}
	if c := cellAt(sh, 0, 2); c.kind != cellText || c.text != "" || c.xf != 5 {
		t.Fatalf("空文字结果＝%v/%q/xf%d，要「穿了 5 号衣服的空文字」", c.kind, c.text, c.xf)
	}
}

func TestBiffFormulaStringResult(t *testing.T) {
	// 缓存首字节是 0 时，文字在紧跟的那条 STRING 里，中间允许夹 ARRAY/SHRFMLA 这几条「公式的续」。
	// 串的起点：真机 Excel 写出的 STRING 体首就是 cch（`05 00 00 68 65 6c 6c 6f` 即 hello），
	// 被移植的那份实现也从 offset=lenlen 起读（xlrd/sheet.py:1510）——本层跟着这一对走，
	// 不跟规范标题里那六字节 rw/col/xf 前缀（取证: scratch/xlsoracle/probe_string_excel.py）。
	stream := single(1252, nil,
		rFormula(3, 1, 15, cachedSpecial(0, 0)),
		rec(opArray, make([]byte, 14)),
		rString(xusComp([]byte("hello"))))
	c := cellAt(oneSheet(t, synth(t, "formula_string", stream)), 3, 1)
	if c.kind != cellText || c.text != "hello" || c.xf != 15 {
		t.Fatalf("公式的文字结果＝%v/%q/xf%d，要 hello 穿 15 号衣服", c.kind, c.text, c.xf)
	}
}

func TestBiffFormulaWithoutStringResultIsDropped(t *testing.T) {
	// 声明是文字结果而后面没有 STRING：那一格按「读过但算不出文字」处理，不补一个空字。
	stream := single(1252, nil, rFormula(0, 0, 0, cachedSpecial(0, 0)), rNumber(1, 1, 0, 1))
	sh := oneSheet(t, synth(t, "formula_no_string", stream))
	if _, ok := sh.cells[biffPos{0, 0}]; ok {
		t.Fatal("没有 STRING 结果的公式格被画出来了")
	}
	if cellAt(sh, 1, 1).num != 1 {
		t.Fatal("跳过坏公式之后后面的格子也丢了（读位置没接上）")
	}
	if !strings.Contains(strings.Join(sh.notes, "|"), "缓存结果") {
		t.Fatalf("丢了一格却没留话：%v", sh.notes)
	}
}

func TestBiffRowGeometryAndPolarity(t *testing.T) {
	// 行高在缇、位 15 是「这高度不算数」、位 5 隐藏、位 7 有没有自己的衣服（极性以 xlrd 为准）。
	stream := single(1252, nil,
		rRow(0, 600, false, false, true, 3),
		rRow(1, 400, true, false, false, 0),
		rRow(2, 0, false, true, false, 0))
	b := synth(t, "rows", stream)
	sh := oneSheet(t, b)
	if r := sh.rows[0]; r.heightPt != 30 || !r.hasHeight || r.xf != 3 || !r.xfSet {
		t.Fatalf("第一行＝%+v", r)
	}
	if r := sh.rows[1]; r.hasHeight {
		t.Fatalf("fGhost 那一行的行高还当成了数：%+v", r)
	} else if r.xfSet || r.xf != -1 {
		t.Fatalf("没自己穿衣服的行该是 -1：%+v", r)
	}
	if r := sh.rows[2]; !r.hidden {
		t.Fatalf("隐藏行没读到：%+v", r)
	}
}

func TestBiffRowShorterThanSixteenBytesIsNotARow(t *testing.T) {
	// BIFF8 的 ROW 定长 16 字节（源: xlrd/sheet.py:881 那条 unpack 要 16 个字节，短了它直接抛）。
	// 本层不抛：那一行按「没写过」处理，后面的记录照旧走——畸形的一行不该吃掉整张表。
	stream := single(1252, nil, rRowShort(3), rNumber(0, 0, 0, 1))
	sh := oneSheet(t, synth(t, "row_short", stream))
	if _, ok := sh.rows[3]; ok {
		t.Fatal("短于 16 字节的 ROW 落成了行")
	}
	if cellAt(sh, 0, 0).num != 1 {
		t.Fatal("短 ROW 之后的记录读不到了")
	}
}

func TestBiffColInfoWidthHiddenAndClamp(t *testing.T) {
	// 宽度是 256 分之一字符（与 xlsx 那把尺子同单位）；Excel 自己会把末列写到 256，越界那半截丢掉。
	stream := single(1252, nil,
		rColInfo(0, 2, 8*256+128, 4, 0),
		rColInfo(3, 3, 256, 0, 0x01),
		rColInfo(255, 256, 512, 0, 0))
	b := synth(t, "cols", stream)
	sh := oneSheet(t, b)
	if c := sh.cols[1]; c.widthChars != 8.5 || c.xf != 4 || c.hidden {
		t.Fatalf("中间那列＝%+v", c)
	}
	if !sh.cols[3].hidden {
		t.Fatal("隐藏列没读到")
	}
	if _, ok := sh.cols[256]; ok {
		t.Fatal("第 257 列被画了进来（Excel 自己写到 256 那一列，越界要丢）")
	}
	if sh.cols[255].widthChars != 2 {
		t.Fatalf("255 列宽＝%v", sh.cols[255].widthChars)
	}
}

func TestBiffMergesBecomeOneBasisRectangles(t *testing.T) {
	// 文件里那四个数是 0-based 闭区间（真机 Excel 把 B4:C6 合并后写的是 3,5,1,2），
	// 四个数各加一就成了与 xlsx 那一侧同一种 1-based 闭区间。
	stream := single(1252, nil, rMerges([][4]int{{0, 3, 0, 2}, {5, 7, 4, 6}}))
	sh := oneSheet(t, synth(t, "merges", stream))
	want := []mergeBounds{{c1: 1, r1: 1, c2: 3, r2: 4}, {c1: 5, r1: 6, c2: 7, r2: 8}}
	if len(sh.merges) != 2 || sh.merges[0] != want[0] || sh.merges[1] != want[1] {
		t.Fatalf("合并矩形＝%v，要 %v", sh.merges, want)
	}
}

func TestBiffPaneOnlyMeansFrozenWhenWindow2SaysSo(t *testing.T) {
	// PANE 记录本身分不出窗格与普通分栏：WINDOW2 的位 3 才算冻结。没冻结时那三件读数一律留零。
	sh := oneSheet(t, synth(t, "pane_not_frozen", single(1252, nil, rWindow2(0x00), rPane(1, 2, 2, 1))))
	if sh.frozen || sh.frozenRows != 0 || sh.frozenCols != 0 || sh.frozenAnchor != "" {
		t.Fatalf("没置冻结位却读了窗格：%+v", sh)
	}
	if sh.gridLines {
		t.Fatal("网格线位为 0 却当成开着")
	}
	sh = oneSheet(t, synth(t, "pane_frozen", single(1252, nil, rWindow2(0x0a), rPane(1, 2, 2, 1))))
	if !sh.frozen || sh.frozenRows != 2 || sh.frozenCols != 1 || sh.frozenAnchor != "B3" {
		t.Fatalf("冻结窗格读数＝%d 行 / %d 列 / %q", sh.frozenRows, sh.frozenCols, sh.frozenAnchor)
	}
	if !sh.gridLines {
		t.Fatal("网格线位为 1 却当成关着")
	}
}

// 缺 WINDOW2 与显式关掉是两件事：前者按 Excel 建表时的样子（网格线开着），后者才关。
func TestBiffGridLinesDefaultsWithoutWindow2(t *testing.T) {
	sh := oneSheet(t, synth(t, "grid_default", single(1252, nil, rNumber(0, 0, 0, 1))))
	if !sh.gridLines {
		t.Fatal("没写 WINDOW2 却当成网格线关着")
	}
	sh = oneSheet(t, synth(t, "grid_off", single(1252, nil, rWindow2(0x00), rNumber(0, 0, 0, 1))))
	if sh.gridLines {
		t.Fatal("WINDOW2 明写关闭还按开着")
	}
}

func TestBiffEmptySheetHasNoTracks(t *testing.T) {
	// 一张格子都没读到时矩形是 -1：留 0 的话空表会被读成「有一行一列」，页面上多出一道空轨。
	sh := oneSheet(t, synth(t, "empty_sheet", single(1252, nil)))
	if sh.maxRow != -1 || sh.maxCol != -1 {
		t.Fatalf("空表矩形＝%d×%d，要 -1×-1", sh.maxRow, sh.maxCol)
	}
}

func TestBiffDimensionIsOnlyAHint(t *testing.T) {
	// DIMENSION 给的是「曾经用过的矩形」：写入器不重算，删过的格也算在内。
	// 被移植的那份实现（xlrd/sheet.py:621-631）只在自己数出的矩形与它不一致时打一行日志，
	// 轨道一律按真读到的格子数——本层照它，否则页面上会出现既没字也没衣服的轨道。
	stream := single(1252, nil, rDimension(1, 90, 1, 40), rNumber(2, 3, 0, 1))
	sh := oneSheet(t, synth(t, "dimension_hint", stream))
	if sh.maxRow != 2 || sh.maxCol != 3 {
		t.Fatalf("矩形＝%d×%d，被 DIMENSION 吹到了（要按真格子数）", sh.maxRow, sh.maxCol)
	}
}

func TestBiffMergesExtendTheDrawnTracks(t *testing.T) {
	// 合并区比最后一格更靠右/下时，矩形要盖住整个合并区（xlrd 的 tidy_dimensions 也这么补）。
	stream := single(1252, nil, rNumber(0, 0, 0, 1), rMerges([][4]int{{0, 4, 0, 3}}))
	sh := oneSheet(t, synth(t, "merges_extend", stream))
	if sh.maxRow != 4 || sh.maxCol != 3 {
		t.Fatalf("矩形＝%d×%d，要 4×3（合并区是 0-based 闭区间 0..4 行、0..3 列）", sh.maxRow, sh.maxCol)
	}
}

// fileErr 直接对一段容器字节走一遍开档，判「该被拒」的那几条。
func fileErr(t *testing.T, file []byte) error {
	t.Helper()
	_, err := openBiffBook(file)
	if err == nil {
		t.Fatal("本该被拒的文件开开了")
	}
	return err
}
