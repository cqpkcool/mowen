package sheetproc

// 真机 .xls 的对照探针：把这一层的读数摊成 JSON，交给仓库外的 xlrd 逐格比。
//
// 为什么不只在本仓里自证：夹具是我们自己写的记录，读者也是我们自己写的，两边对上只证明
// 「我理解的那份字节 == 我写出的那份字节」。BIFF8 的真账在 xlrd 与 Excel 那边，所以这一条
// 需要一个外部裁判。跑法（不设环境变量就跳过，它不进回归）：
//   MOWEN_REAL_XLS=…/org224.xls MOWEN_BIFF_DUMP=…/go.json go test ./internal/sheetproc/ -run TestBiffRealFileDump
// 与之对照的 xlrd 读数见 scratch/xlsoracle/oracle.py。

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// dumpCell 一格的可比形状。值按 kinds 分开存，避免「文字 0」与「数 0」在 JSON 里合成一个。
type dumpCell struct {
	Ref  string  `json:"ref"`
	Kind string  `json:"kind"`
	Text string  `json:"text,omitempty"`
	Num  float64 `json:"num,omitempty"`
	Bool bool    `json:"bool,omitempty"`
	XF   int     `json:"xf"`
}

type dumpRow struct {
	Num    int  `json:"num"`
	Twips  int  `json:"twips"` // 原样整数（缇），不经过磅的换算，两边才对得上
	HasHgt bool `json:"has_height"`
	Hidden bool `json:"hidden"`
	XF     int  `json:"xf"`
	XFSet  bool `json:"xf_set"`
}

type dumpCol struct {
	Idx      int  `json:"idx"`
	Width256 int  `json:"width_256ths"`
	Hid      bool `json:"hidden"`
	XF       int  `json:"xf"`
}

type dumpSheet struct {
	Name       string     `json:"name"`
	Visible    bool       `json:"visible"`
	Cells      []dumpCell `json:"cells"`
	Rows       []dumpRow  `json:"rows"`
	Cols       []dumpCol  `json:"cols"`
	Merges     [][]int    `json:"merges"`
	Frozen     bool       `json:"frozen"`
	FrozenRows int        `json:"frozen_rows"`
	FrozenCols int        `json:"frozen_cols"`
	FrozenAnch string     `json:"frozen_anchor"`
	MaxRow     int        `json:"max_row"`
	MaxCol     int        `json:"max_col"`
	Notes      []string   `json:"notes"`
	Grid       bool       `json:"grid_lines"`
	Err        string     `json:"err,omitempty"`
}

type dumpBook struct {
	Codepage int          `json:"codepage"`
	Date1904 bool         `json:"date1904"`
	Notes    []string     `json:"notes,omitempty"`
	Err      string       `json:"err,omitempty"`
	Styles   *dumpStyles  `json:"styles,omitempty"`
	Sheets   []*dumpSheet `json:"sheets"`
}

// dumpStyles 全局那四张衣服表，摊成与 oracle 同形的四张清单。
//
// 为什么摊表而不是只比「解出来的那件衣服」：衣服是本层自己算的，比对它等于自证。
// 这四张表里每一项都是文件里原样的一个号，xlrd 从同一批字节独立解出同一个号才算差分
// ——字体那六个字段在 MS-XLS 与 xlrd 之间本来就不一致（取证 probe_font_layout.py），
// 只比衣服的话这一类分歧永远看不见。
// 我们**读到但不画**的那几位（背景色号、斜线线型与色号）也照原样摊出去：
// 不然「没读」与「读错」在账面上一模一样。至于 rotation 与 type_par 那两族，读侧压根不入表
// （见 biff_style.go 的 readXF 上面那段），没有可摊的东西，也就不在比对里出现。
type dumpStyles struct {
	Fonts   []dumpFont    `json:"fonts"`
	XFs     []dumpXF      `json:"xfs"`
	Formats []dumpFormat  `json:"formats"`
	Palette []dumpPalette `json:"palette"`
}

type dumpFont struct {
	I         int    `json:"i"`
	Name      string `json:"name"`
	Height    int    `json:"height"` // 缇，原样整数：换算只该在画的那一处发生
	Bold      bool   `json:"bold"`
	Italic    bool   `json:"italic"`
	Underline bool   `json:"underline"` // flags 位 2 那一枚，与种类各自一说是两回事
	ULType    int    `json:"ul_type"`
	Strike    bool   `json:"strike"`
	Escap     int    `json:"escap"`
	Colour    int    `json:"colour"`
	Weight    int    `json:"weight"`
	Family    int    `json:"family"`
	Charset   int    `json:"charset"`
}

type dumpXF struct {
	I       int  `json:"i"`
	Font    int  `json:"font"`
	Format  int  `json:"format"`
	Hor     int  `json:"hor"`
	Vert    int  `json:"vert"`
	Wrap    bool `json:"wrap"`
	Indent  int  `json:"indent"`
	LS      int  `json:"left_style"`
	RS      int  `json:"right_style"`
	TS      int  `json:"top_style"`
	BS      int  `json:"bottom_style"`
	LC      int  `json:"left_colour"`
	RC      int  `json:"right_colour"`
	TC      int  `json:"top_colour"`
	BC      int  `json:"bottom_colour"`
	DiagU   bool `json:"diag_up"`
	DiagD   bool `json:"diag_down"`
	DiagS   int  `json:"diag_style"` // 本层不读：线型号在那张 21..24 位上
	DiagC   int  `json:"diag_colour"`
	Pattern int  `json:"pattern"`
	Fg      int  `json:"fg"`
	Bg      int  `json:"bg"` // 本层不读：两种格式都只取前景那一枚
}

type dumpFormat struct {
	Key  int    `json:"key"`
	Code string `json:"code"`
}

type dumpPalette struct {
	Idx int    `json:"idx"`
	RGB string `json:"rgb"`
}

// dumpStylesOf 把 biffStyles 摊成可比形状。表里的顺序与号就是文件里的号，所以按下标出。
func dumpStylesOf(st *biffStyles) *dumpStyles {
	out := &dumpStyles{}
	for i, f := range st.fonts {
		out.Fonts = append(out.Fonts, dumpFont{I: i, Name: f.name, Height: f.heightTw,
			Bold: f.bold(), Italic: f.italic(), Underline: f.flags&0x04 != 0, ULType: int(f.underline),
			Strike: f.strike(), Escap: int(f.escap), Colour: f.colour, Weight: f.weight,
			Family: int(f.family), Charset: int(f.charset)})
	}
	for i := range st.xfs {
		xf := &st.xfs[i]
		out.XFs = append(out.XFs, dumpXF{I: i, Font: xf.font, Format: xf.formatKey,
			Hor: int(xf.halign()), Vert: int(xf.valign()), Wrap: xf.wrapped(), Indent: xf.indent,
			LS: xf.leftStyle(), RS: xf.rightStyle(), TS: xf.topStyle(), BS: xf.bottomStyle(),
			LC: xf.leftColour(), RC: xf.rightColour(), TC: xf.topColour(), BC: xf.bottomColour(),
			DiagU: xf.diagUp(), DiagD: xf.diagDown(),
			DiagS: int((xf.brdbkg2 >> 21) & 0x0F), DiagC: int((xf.brdbkg2 >> 14) & 0x7F),
			Pattern: xf.pattern(), Fg: xf.fgColour(), Bg: int((xf.brdbkg3 >> 7) & 0x7F)})
	}
	for _, k := range sortedKeys(st.formats) {
		out.Formats = append(out.Formats, dumpFormat{Key: k, Code: st.formats[k]})
	}
	for _, k := range sortedKeys(st.palette) {
		out.Palette = append(out.Palette, dumpPalette{Idx: k, RGB: st.palette[k]})
	}
	return out
}

// sortedKeys 两张 map 的号按升序出：JSON 里 map 的次序不进判据，摊成清单才比得出「少了几枚」。
func sortedKeys[V any](m map[int]V) []int {
	ks := make([]int, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Ints(ks)
	return ks
}

func kindText(k biffCellKind) string {
	switch k {
	case cellBlank:
		return "blank"
	case cellText:
		return "text"
	case cellNumber:
		return "number"
	case cellBool:
		return "bool"
	case cellError:
		return "error"
	}
	return "?"
}

// dumpSSTHex 把全局区里那条 SST 的原始字节与分段长度打出来（MOWEN_BIFF_HEX 一设就走）。
//
// 它只服务一件事：字符串错位的时候，光看解出来的那串字符分不出「头读错」还是「段跨错」，
// 而把段边界与头三字节并排打出来就能一眼对上 xlrd 的那份。
func dumpSSTHex(t *testing.T, b *biffBook) {
	t.Helper()
	r := &biffReader{buf: b.stream}
	if _, err := r.next(); err != nil { // 跳过全局区的 BOF
		t.Fatal(err)
	}
	for {
		rec, err := r.next()
		if err != nil {
			t.Fatalf("扫不到 SST：%v", err)
		}
		if rec.op == opEOF {
			t.Fatalf("全局区没有 SST 记录")
		}
		if rec.op != opSST {
			continue
		}
		conts := r.continueBodies()
		t.Logf("SST cstTot=%d cstUnique=%d 体=%d 字节 CONTINUE 段长=%s",
			le32(rec.body, 0), le32(rec.body, 4), len(rec.body), hexLens(conts))
		t.Logf("体首 48 字节：% X", rec.body[:minInt(48, len(rec.body))])
		for i, c := range conts {
			if i > 2 {
				break
			}
			t.Logf("CONTINUE[%d] 首 32 字节：% X", i, c[:minInt(32, len(c))])
		}
		strs, serr := sstStrings(rec.body, conts)
		if serr != nil {
			t.Logf("sstStrings 报错：%v", serr)
		}
		for i := 0; i < minInt(4, len(strs)); i++ {
			t.Logf("SST[%d]=%q", i, strs[i])
		}
		return
	}
}

func hexLens(b [][]byte) string {
	out := make([]string, len(b))
	for i, s := range b {
		out[i] = itoa(len(s))
	}
	return strings.Join(out, ",")
}

// dumpFile 读一份 .xls 出快照。读失败时把原因当数据交出去，而不是把整趟扫掠打断：
// 语料里既有 Excel 写的也有第三方写的，「我们打不开而 xlrd 能」本身就是要点名的差异。
func dumpFile(path string) (*dumpBook, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, err := openBiffBook(data)
	if err != nil {
		return nil, err
	}
	out := &dumpBook{Codepage: int(b.codepage), Date1904: b.date1904, Notes: b.notes,
		Styles: dumpStylesOf(b.styles)}
	for _, ref := range b.worksheets() {
		sh, serr := b.readSheet(ref)
		if serr != nil {
			out.Sheets = append(out.Sheets, &dumpSheet{Name: ref.name, Err: serr.Error()})
			continue
		}
		out.Sheets = append(out.Sheets, dumpSheetOf(sh))
	}
	return out, nil
}

func dumpSheetOf(sh *biffSheet) *dumpSheet {
	d := &dumpSheet{Name: sh.name, Visible: sh.visible, Frozen: sh.frozen,
		FrozenRows: sh.frozenRows, FrozenCols: sh.frozenCols, FrozenAnch: sh.frozenAnchor,
		MaxRow: sh.maxRow, MaxCol: sh.maxCol, Notes: sh.notes, Grid: sh.gridLines}
	positions := make([]biffPos, 0, len(sh.cells))
	for p := range sh.cells {
		positions = append(positions, p)
	}
	sort.Slice(positions, func(i, j int) bool {
		if positions[i].row != positions[j].row {
			return positions[i].row < positions[j].row
		}
		return positions[i].col < positions[j].col
	})
	for _, p := range positions {
		c := sh.cells[p]
		d.Cells = append(d.Cells, dumpCell{Ref: biffCellName(p.col, p.row), Kind: kindText(c.kind),
			Text: c.text, Num: c.num, Bool: c.b, XF: c.xf})
	}
	nums := make([]int, 0, len(sh.rows))
	for n := range sh.rows {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	for _, n := range nums {
		ri := sh.rows[n]
		d.Rows = append(d.Rows, dumpRow{Num: n, Twips: int(ri.heightPt * 20), HasHgt: ri.hasHeight,
			Hidden: ri.hidden, XF: ri.xf, XFSet: ri.xfSet})
	}
	idxs := make([]int, 0, len(sh.cols))
	for i := range sh.cols {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	for _, i := range idxs {
		ci := sh.cols[i]
		d.Cols = append(d.Cols, dumpCol{Idx: i, Width256: int(ci.widthChars * 256), Hid: ci.hidden, XF: ci.xf})
	}
	for _, m := range sh.merges {
		d.Merges = append(d.Merges, []int{m.c1, m.r1, m.c2, m.r2})
	}
	return d
}

// TestBiffRealFileDump 真机读数的出口：单份（MOWEN_REAL_XLS）或整目录（MOWEN_REAL_XLS_DIR）。
//
// 目录模式给语料扫掠用：一次进程跑几十份真机文件，每份落一个 <name>.go.json，
// 仓库外的 oracle.py 落同名的 <name>.xlrd.json，compare.py 逐格点名差异。
func TestBiffRealFileDump(t *testing.T) {
	single, dir := os.Getenv("MOWEN_REAL_XLS"), os.Getenv("MOWEN_REAL_XLS_DIR")
	if single == "" && dir == "" {
		t.Skip("MOWEN_REAL_XLS / MOWEN_REAL_XLS_DIR 都未设置：这一条需要真机 .xls")
	}
	hex := os.Getenv("MOWEN_BIFF_HEX") != ""
	if single != "" {
		if hex {
			data, err := os.ReadFile(single)
			if err != nil {
				t.Fatalf("读不到 %s：%v", single, err)
			}
			b, err := openBiffBook(data)
			if err != nil {
				t.Fatalf("openBiffBook 失败：%v", err)
			}
			dumpSSTHex(t, b)
		}
		out, err := dumpFile(single)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", single, err)
		}
		writeDump(t, out, os.Getenv("MOWEN_BIFF_DUMP"))
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".xls") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		out, derr := dumpFile(p)
		if derr != nil {
			out = &dumpBook{Err: derr.Error()}
		}
		writeDump(t, out, filepath.Join(dir, e.Name()+".go.json"))
		n++
	}
	t.Logf("swept=%d", n)
}

func writeDump(t *testing.T, out *dumpBook, dst string) {
	t.Helper()
	bb, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if dst == "" {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, bb, "", "  "); err != nil {
			t.Fatal(err)
		}
		t.Logf("读数快照：\n%s", pretty.String())
		return
	}
	if err := os.WriteFile(dst, bb, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s sheets=%d", dst, len(out.Sheets))
}
