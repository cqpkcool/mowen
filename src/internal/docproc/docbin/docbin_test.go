package docbin

import (
	"strings"
	"testing"
)

// 合成夹具那一批判据：wordcraft crates/docbin/src/tests.rs 里同名的几条，逐条对着它的期望值写。
//
// 为什么必须有这一批：本包此前唯一的测试要 MOWEN_REAL_DOC 指一份真机文件，没设就整包 skip——
// `go test ./internal/docproc/docbin/` 报 ok，实际一条判据都没跑。格式那一路的每条规则
// （piece 的压缩位、FKP 的 crun、STD 的位域）都得有一个真的会跑的输入才谈得上回归。

// TestFixtureContainerOpens 自建容器能被本包的容器读侧读回来。
//
// 这一条是夹具自己的地基闸：cfbFile 摊歪了的话，下面每一条测试红的是我而不是解析器。
func TestFixtureContainerOpens(t *testing.T) {
	data := textDoc([]fixturePiece{{text: "hi\r"}}, nil, 0)
	doc, err := Parse(data)
	if err != nil {
		t.Fatalf("合成 .doc 连容器都没读过来（夹具自己的问题，不是解析器的）：%v", err)
	}
	if got := doc.Paras[0].Text(); got != "hi" {
		t.Errorf("正文=%q，应为 \"hi\"", got)
	}
}

// TestParseRejectsNotACompoundFile 不是 OLE2 的字节：容器那一层就给一句能懂的话。
func TestParseRejectsNotACompoundFile(t *testing.T) {
	if _, err := Parse([]byte("这不是复合文件")); err == nil {
		t.Fatal("纯文本该被容器拒掉")
	} else if !strings.Contains(err.Error(), "复合文件") {
		t.Errorf("错误要点名复合文件，实得 %v", err)
	}
}

// TestParseRejectsNoWordStream 复合文件在、WordDocument 流不在：不是 Word 文档。
func TestParseRejectsNoWordStream(t *testing.T) {
	if _, err := Parse(cfbFile([]cfbStream{{"0Table", []byte{0, 1, 2, 3}}})); err == nil {
		t.Fatal("没有 WordDocument 流该报错")
	} else if !strings.Contains(err.Error(), "WordDocument") {
		t.Errorf("错误要点名缺的那条流，实得 %v", err)
	}
}

// TestParseRejectsWord695 Word 6.0/95 的 magic 是另一枚（0xA5DC）：那边的 FIB 形状完全不同，
// 硬读会读出一堆错位的位置表（tests.rs:165 wrong_magic / word_6_95_rejected）。
func TestParseRejectsWord695(t *testing.T) {
	spec := defaultFibSpec()
	spec.nfib = 0x00B5
	word := make([]byte, 0x100)
	fib := fibBytes(spec)
	copy(fib, []byte{0xDC, 0xA5}) // wIdent = Word 6/95
	copy(word, fib)
	if _, err := Parse(cfbFile([]cfbStream{{"WordDocument", word}, {"0Table", make([]byte, 16)}})); err == nil {
		t.Fatal("Word 6/95 该被拒绝")
	} else if !strings.Contains(err.Error(), "6.0/95") {
		t.Errorf("错误要说明是 6.0/95，实得 %v", err)
	}
}

// TestParseRejectsBadMagic 两枚 magic 都不是：报「不是 Word 97-2003」而不是往下猜。
func TestParseRejectsBadMagic(t *testing.T) {
	word := make([]byte, 0x400)
	copy(word, fibBytes(defaultFibSpec()))
	putU16(word, 0, 0x1234)
	if _, err := Parse(cfbFile([]cfbStream{{"WordDocument", word}, {"0Table", make([]byte, 16)}})); err == nil {
		t.Fatal("magic 不对该报错")
	} else if strings.Contains(err.Error(), "6.0/95") {
		t.Errorf("0x1234 不是 Word 6/95，别把两条错误混为一谈：%v", err)
	}
}

// TestParseRejectsWrongCsw csw 不是 0x0E：不是 Word 97 形状（tests.rs:181）。
func TestParseRejectsWrongCsw(t *testing.T) {
	word := make([]byte, 0x400)
	copy(word, fibBytes(defaultFibSpec()))
	putU16(word, 0x20, 0x000D)
	_, err := Parse(cfbFile([]cfbStream{{"WordDocument", word}, {"0Table", make([]byte, 16)}}))
	if err == nil || !strings.Contains(err.Error(), "csw") {
		t.Errorf("csw 不对要点名 csw，实得 %v", err)
	}
}

// TestParseRejectsEncrypted 加密位打上：直接拒绝，不读也不猜（tests.rs:174）。
func TestParseRejectsEncrypted(t *testing.T) {
	spec := defaultFibSpec()
	spec.flags = 0x1000 | 0x0100
	word := make([]byte, fixtureTextFC)
	copy(word, fibBytes(spec))
	_, err := Parse(cfbFile([]cfbStream{{"WordDocument", word}, {"0Table", make([]byte, 64)}}))
	if err == nil || !strings.Contains(err.Error(), "密码") {
		t.Errorf("加密件该点名密码，实得 %v", err)
	}
}

// TestParseRejectsMissingClx FIB 里 piece 表那格是空的：一个字符都定位不了（tests.rs:190）。
func TestParseRejectsMissingClx(t *testing.T) {
	word := make([]byte, 0x400)
	copy(word, fibBytes(defaultFibSpec()))
	_, err := Parse(cfbFile([]cfbStream{{"WordDocument", word}, {"0Table", make([]byte, 16)}}))
	if err == nil || !strings.Contains(err.Error(), "piece") {
		t.Errorf("缺 piece 表要说明定位不了正文，实得 %v", err)
	}
}

// TestParseRejectsClxOutsideTable Clx 落在表流之外：这是损坏，不是「没有格式」（tests.rs:267）。
func TestParseRejectsClxOutsideTable(t *testing.T) {
	spec := defaultFibSpec()
	spec.pairs = [][3]uint32{{33, 4096, 12}}
	word := make([]byte, fixtureTextFC)
	copy(word, fibBytes(spec))
	_, err := Parse(cfbFile([]cfbStream{{"WordDocument", word}, {"0Table", make([]byte, 64)}}))
	if err == nil || !strings.Contains(err.Error(), "超出表流") {
		t.Errorf("越界的 Clx 要报越界，实得 %v", err)
	}
}

// TestParseRejectsGarbagePlcpcd Clx 形状对、PlcPcd 的字节数不是 piece 表的形状（tests.rs:274）。
func TestParseRejectsGarbagePlcpcd(t *testing.T) {
	clx := append([]byte{0x02}, u32Bytes(11)...) // 11 字节：(11-4)%12 != 0
	clx = append(clx, make([]byte, 11)...)
	table := make([]byte, fixtureClxAt)
	table = append(table, clx...)
	spec := defaultFibSpec()
	spec.pairs = [][3]uint32{{33, fixtureClxAt, uint32(len(clx))}}
	word := make([]byte, fixtureTextFC)
	copy(word, fibBytes(spec))
	if _, err := Parse(cfbFile([]cfbStream{{"WordDocument", word}, {"0Table", table}})); err == nil {
		t.Fatal("畸形的 PlcPcd 该报错，而不是产出一份空文档")
	}
}

// TestUnicodeTextExtracted 未压缩 piece：一字一码元，段落按 \r 切（tests.rs:197）。
func TestUnicodeTextExtracted(t *testing.T) {
	doc, err := Parse(textDoc([]fixturePiece{{text: "Hello\rworld\r\u00e9x\r"}}, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Hello", "world", "éx"}
	if len(doc.Paras) != len(want) {
		t.Fatalf("段落数=%d，应为 %d：%v", len(doc.Paras), len(want), paraTexts(doc))
	}
	for i, w := range want {
		if got := doc.Paras[i].Text(); got != w {
			t.Errorf("第 %d 段=%q，应为 %q", i, got, w)
		}
	}
}

// TestCompressedCp1252Text 压缩 piece：每字符一字节存 Windows-1252（tests.rs:204）。
func TestCompressedCp1252Text(t *testing.T) {
	doc, err := Parse(textDoc([]fixturePiece{{compressed: true, text: "abc\r"}}, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Paras) != 1 || doc.Paras[0].Text() != "abc" {
		t.Errorf("压缩 piece 读成 %q（1 段 \"abc\"才是对的）", paraTexts(doc))
	}
}

// TestMultiplePiecesAndEncodings 两枚 piece 混着两种编码，piece 表按 CP 断在中间（tests.rs:211）。
func TestMultiplePiecesAndEncodings(t *testing.T) {
	main := []fixturePiece{
		{text: "ab"},
		{compressed: true, text: "cd"},
		{text: "\r"},
	}
	doc, err := Parse(textDoc(main, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Paras) != 1 || doc.Paras[0].Text() != "abcd" {
		t.Errorf("跨 piece 的正文读成 %q，应为一段 \"abcd\"", paraTexts(doc))
	}
}

// TestSpecialCharactersMapped 0x80..0x9F 这 32 个位置的映射表是抄来的，逐条钉住最容易被改错的几枚
// （tests.rs:226 special_characters_mapped）。
func TestSpecialCharactersMapped(t *testing.T) {
	// 0x80=€, 0x81=未定义原样, 0x85=…, 0x91=' , 0x94=, 0x99=™, 0x9F=Ÿ
	cases := []struct {
		b    byte
		want rune
	}{{0x80, '\u20ac'}, {0x81, '\u0081'}, {0x85, '\u2026'}, {0x91, '\u2018'}, {0x99, '\u2122'}, {0x9f, '\u0178'}}
	for _, c := range cases {
		text := string(rune(c.b)) + "\r"
		doc, err := Parse(textDoc([]fixturePiece{{compressed: true, text: text}}, nil, 0))
		if err != nil {
			t.Fatalf("0x%02X：%v", c.b, err)
		}
		got := []rune(doc.Paras[0].Text())
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("0x%02X 读成 %q，应为 %q", c.b, doc.Paras[0].Text(), string(c.want))
		}
	}
}

// TestEmptyParagraphsKept 连续两枚段落标记中间没有字：空段必须留着，否则后面每一段都错位
// （tests.rs:242，锚点 p:N 与 Word 里的段号一一对应全靠它）。
func TestEmptyParagraphsKept(t *testing.T) {
	doc, err := Parse(textDoc([]fixturePiece{{text: "a\r\r\r"}}, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Paras) != 3 {
		t.Errorf("段落数=%d，应为 3（\"a\" + 两枚空段）：%v", len(doc.Paras), paraTexts(doc))
	}
}

// TestHeaderTextStaysOutOfBody 页眉子文档的文字紧跟正文存放，ccpText 一夹就该看不见
// （tests.rs:256）。读穿了会让页眉混进正文，而预览页上看着完全正常。
func TestHeaderTextStaysOutOfBody(t *testing.T) {
	doc, err := Parse(textDoc(
		[]fixturePiece{{text: "body\r"}},
		[]fixturePiece{{text: "HEADER"}},
		6))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range doc.Paras {
		if strings.Contains(p.Text(), "HEADER") {
			t.Errorf("页眉混进正文了：%v", paraTexts(doc))
		}
	}
	if len(doc.Paras) != 1 || doc.Paras[0].Text() != "body" {
		t.Errorf("正文读成 %v，应为一段 \"body\"", paraTexts(doc))
	}
	if !strings.Contains(strings.Join(doc.Warnings, "\n"), "子文档") {
		t.Errorf("页眉那 6 个字符不见了必须说一声，warnings=%q", doc.Warnings)
	}
}

// TestSoftControlCharsCounted 图片锚点、脚注引用、软连字符与制表位各自的去处（lib.rs 那一族的字符表）。
// 0x09 留下、0x1F 丢掉、0x01/0x02 降级并点名数量。
func TestSoftControlCharsCounted(t *testing.T) {
	doc, err := Parse(textDoc([]fixturePiece{{text: "a\tb\u001fc\r"}}, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := doc.Paras[0].Text(); got != "a\tbc" {
		t.Errorf("制表符要留下、软连字符要丢掉，实得 %q", got)
	}
	doc2, err := Parse(textDoc([]fixturePiece{{text: "x\u0001y\u0002z\r"}}, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := doc2.Paras[0].Text(); got != "xyz" {
		t.Errorf("图片与注引用锚点不产文字，实得 %q", got)
	}
	joined := strings.Join(doc2.Warnings, "\n")
	if !strings.Contains(joined, "1 处内联图片") || !strings.Contains(joined, "1 处脚注/尾注引用") {
		t.Errorf("两类降级各要点名数量，warnings=%q", doc2.Warnings)
	}
}

// TestHyperlinkFieldResultKept HYPERLINK 域：结果文字带上目标，域代码不进正文（lib.rs:512-525）。
func TestHyperlinkFieldResultKept(t *testing.T) {
	text := "\u0013HYPERLINK \"https://example.com/x\"\u0014点我\u0015\r"
	doc, err := Parse(textDoc([]fixturePiece{{text: text}}, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Paras) != 1 {
		t.Fatalf("段落数=%d：%v", len(doc.Paras), paraTexts(doc))
	}
	runs := doc.Paras[0].Runs
	if len(runs) != 1 {
		t.Fatalf("片段数=%d，应为 1（域结果一路）", len(runs))
	}
	if runs[0].Text != "点我" || runs[0].Link != "https://example.com/x" {
		t.Errorf("域结果读成 %q→%q，应为 \"点我\"→https://example.com/x", runs[0].Text, runs[0].Link)
	}
	if strings.Contains(doc.Paras[0].Text(), "HYPERLINK") {
		t.Error("域代码漏进正文了")
	}
}

// paraTexts 诊断用：把段落文字摊成一行，失败消息里一眼能看见读成了什么。
func paraTexts(doc *Doc) []string {
	out := make([]string, 0, len(doc.Paras))
	for _, p := range doc.Paras {
		out = append(out, p.Text())
	}
	return out
}
