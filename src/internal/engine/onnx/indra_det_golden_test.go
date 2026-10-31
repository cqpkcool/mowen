//go:build cgo

// Indra 移植第一、二层的差分判据：拿 scratch/indra/goldens/ 里**真 Indra 自己算出来的**数组，
// 逐字节对本包的 Go 实现。
//
// 基准只有一条来路：golden.py 给 indra_ocr 的每个函数套壳，把入参与返回值原样落成 .npy
// （内容相同只存一份），本文件不重算任何规范、不加自己的判断。
// 那些 .npy 有 167MB，不入库，所以目录不在盘上时 Skip；目录在但某一页没有该笔账，一律红。

package onnx

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// indraGoldenRel 是 golden 目录相对仓库根的位置（本文件住在 src/internal/engine/onnx/）。
const indraGoldenRel = "../../../../scratch/indra/goldens"

// indraGoldenRoot 给出 golden 目录的绝对路径；不在盘上就 Skip 并说清怎么重新生成。
func indraGoldenRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(indraGoldenRel)
	if err != nil {
		t.Fatalf("golden 目录路径算不出来: %v", err)
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		t.Skipf("golden 基准不在盘上（%s）：先跑 scratch/indra/golden.py 生成（那 167MB .npy 故意不入库）", root)
	}
	return root
}

// indraGoldenPages 列出有账可查的页名；一页都没有就红（空目录不算通过）。
func indraGoldenPages(t *testing.T, root string) []string {
	t.Helper()
	dirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("读 golden 根目录: %v", err)
	}
	var pages []string
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, d.Name(), "stages.jsonl")); err == nil {
			pages = append(pages, d.Name())
		}
	}
	if len(pages) == 0 {
		t.Fatalf("%s 下一页 stages.jsonl 都没有：golden 是空跑出来的还是被清了？", root)
	}
	return pages
}

// indraStage 是 stages.jsonl 里的一条记录。args/out 既可能是数组引用也可能是标量，
// 所以留 RawMessage 自己判；files 是「参数名 → .npy 相对路径」。
type indraStage struct {
	Tag    string            `json:"tag"`
	Args   json.RawMessage   `json:"args"`
	Out    json.RawMessage   `json:"out"`
	Files  map[string]string `json:"files"`
	Kwargs map[string]any    `json:"kwargs"`
	// File 与 Shapes 只在 run:* 那类记录里有：一次 ORT 会话调用的 npz 相对路径与各枚张量的形状。
	File   string                     `json:"file"`
	Shapes map[string]json.RawMessage `json:"shapes"`
}

// indraStages 按调用先后读出一页的全部记录。
func indraStages(t *testing.T, path string) []indraStage {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s: %v", path, err)
	}
	var out []indraStage
	for i, line := range indraSplitLines(b) {
		if len(line) == 0 {
			continue
		}
		var r indraStage
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("%s 第 %d 行解析不了: %v", path, i+1, err)
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		t.Fatalf("%s 是空的", path)
	}
	return out
}

// indraSplitLines 按 \n 切：stages.jsonl 是 newline="\n" 写的，Windows 上也别按 \r\n 切出空行。
func indraSplitLines(b []byte) [][]byte {
	var lines [][]byte
	start := 0
	for i := 0; i < len(b); i++ {
		if b[i] == '\n' {
			lines = append(lines, b[start:i])
			start = i + 1
		}
	}
	return append(lines, b[start:])
}

// indraRef 是记录里的一枚「数组引用」（{"__array__": [形状], "dtype": "..."}）。
type indraRef struct {
	Array []int  `json:"__array__"`
	Dtype string `json:"dtype"`
}

// indraArgs 把 args 解成「数组引用或标量」的原文列表。
func indraArgs(t *testing.T, r indraStage) []json.RawMessage {
	t.Helper()
	var a []json.RawMessage
	if err := json.Unmarshal(r.Args, &a); err != nil {
		t.Fatalf("%s 的 args 读不了: %v", r.Tag, err)
	}
	return a
}

// indraArgShape 取第 i 枚参数（必须是数组引用）的形状；不是引用就红，判据不许静默降级。
func indraArgShape(t *testing.T, r indraStage, i int) []int {
	t.Helper()
	a := indraArgs(t, r)
	if i >= len(a) {
		t.Fatalf("%s：第 %d 枚参数缺席（args 只有 %d 枚）", r.Tag, i, len(a))
	}
	var ref indraRef
	if err := json.Unmarshal(a[i], &ref); err != nil || ref.Array == nil {
		t.Fatalf("%s：第 %d 枚参数不是数组引用：%s", r.Tag, i, a[i])
	}
	return ref.Array
}

// indraArgInt 取第 i 枚参数的整数值（page_to_input 的 long_side 就是这种）。
func indraArgInt(t *testing.T, r indraStage, i int) int {
	t.Helper()
	a := indraArgs(t, r)
	if i >= len(a) {
		t.Fatalf("%s：第 %d 枚参数缺席", r.Tag, i)
	}
	var f float64
	if err := json.Unmarshal(a[i], &f); err != nil {
		t.Fatalf("%s：第 %d 枚参数不是数：%s", r.Tag, i, a[i])
	}
	if f != math.Trunc(f) {
		t.Fatalf("%s：第 %d 枚参数该是整数，实际 %v", r.Tag, i, f)
	}
	return int(f)
}

// indraOutElemFloat 取返回值列表里第 i 个的浮点值（page_to_input 返回 [张量, 缩放比]）。
func indraOutElemFloat(t *testing.T, r indraStage, i int) float64 {
	t.Helper()
	var l []json.RawMessage
	if err := json.Unmarshal(r.Out, &l); err != nil {
		t.Fatalf("%s：返回值不是列表：%s", r.Tag, r.Out)
	}
	if i >= len(l) {
		t.Fatalf("%s：返回值列表第 %d 项缺席", r.Tag, i)
	}
	var f float64
	if err := json.Unmarshal(l[i], &f); err != nil {
		t.Fatalf("%s：返回值第 %d 项不是数：%s", r.Tag, i, l[i])
	}
	return f
}

// indraStageFile 取某笔记录里那个参数落盘的相对路径；缺席就是账没记全。
func indraStageFile(t *testing.T, r indraStage, key string) string {
	t.Helper()
	p, ok := r.Files[key]
	if !ok {
		t.Fatalf("%s：账里没有 %q 这枚数组的落盘路径（files=%v）", r.Tag, key, r.Files)
	}
	return p
}

var (
	indraNpyDescrRe = regexp.MustCompile(`'descr':\s*'([^']+)'`)
	indraNpyOrderRe = regexp.MustCompile(`'fortran_order':\s*(True|False)`)
	indraNpyShapeRe = regexp.MustCompile(`'shape':\s*\(([^)]*)\)`)
)

// indraReadNpy 读磁盘上的一个 .npy，解析交给 indraParseNpy。
func indraReadNpy(t *testing.T, path string) (shape []int, descr string, raw []byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s: %v", path, err)
	}
	return indraParseNpy(t, b, path)
}

// indraParseNpy 解析一段 .npy 字节（v1/v2/v3 头，小端，C 序），返回形状、dtype 串与原始字节。
// 单独拆出来是因为 npz 成员也是同一份 .npy 格式：runs/*.npz 里的输入张量要走同一条解码路。
func indraParseNpy(t *testing.T, b []byte, path string) (shape []int, descr string, raw []byte) {
	t.Helper()
	if len(b) < 10 || string(b[:6]) != "\x93NUMPY" {
		t.Fatalf("%s 不是 .npy", path)
	}
	major := b[6]
	hdr, hlen := 10, int(binary.LittleEndian.Uint16(b[8:10]))
	switch major {
	case 1:
	case 2, 3:
		hdr = 12
		hlen = int(binary.LittleEndian.Uint32(b[8:12]))
	default:
		t.Fatalf("%s 的 npy 版本 %d 不认识", path, major)
	}
	head := string(b[hdr : hdr+hlen])
	dm := indraNpyDescrRe.FindStringSubmatch(head)
	if dm == nil {
		t.Fatalf("%s 的头里没有 descr：%s", path, head)
	}
	descr = dm[1]
	if om := indraNpyOrderRe.FindStringSubmatch(head); om == nil || om[1] != "False" {
		t.Fatalf("%s 是 Fortran 序，本判据没准备这种账", path)
	}
	sm := indraNpyShapeRe.FindStringSubmatch(head)
	if sm == nil {
		t.Fatalf("%s 的头里没有 shape：%s", path, head)
	}
	for _, s := range indraSplitCommas(sm[1]) {
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			t.Fatalf("%s 的形状 %q 读不了: %v", path, sm[1], err)
		}
		shape = append(shape, n)
	}
	raw = b[hdr+hlen:]
	item := indraDescrSize(t, descr, path)
	want := item
	for _, d := range shape {
		want *= d
	}
	if len(shape) > 0 && want != len(raw) {
		t.Fatalf("%s 形状 %v 与字节数 %d 不符", path, shape, len(raw))
	}
	return shape, descr, raw
}

// indraDescrSize 是 dtype 串对应的字节数（只备本路真用到的那几种）。
func indraDescrSize(t *testing.T, descr, path string) int {
	t.Helper()
	switch descr {
	case "<u1", "|u1", "<i1", "|b1":
		return 1
	case "<i2", "<u2":
		return 2
	case "<f4", "<i4", "<u4":
		return 4
	case "<f8", "<i8", "<u8":
		return 8
	}
	t.Fatalf("%s 的 dtype %q 本判据没准备", path, descr)
	return 0
}

// indraNpyU8 要求是小端 uint8 数组，返回原始字节。
func indraNpyU8(t *testing.T, path string) (shape []int, v []byte) {
	t.Helper()
	shape, descr, raw := indraReadNpy(t, path)
	if descr != "<u1" && descr != "|u1" {
		t.Fatalf("%s 是 %s，不是 uint8", path, descr)
	}
	return shape, raw
}

// indraNpyF32 要求是小端 float32 数组；位形原样搬，不做任何换算。
func indraNpyF32(t *testing.T, path string) (shape []int, v []float32) {
	t.Helper()
	shape, descr, raw := indraReadNpy(t, path)
	if descr != "<f4" {
		t.Fatalf("%s 是 %s，不是 float32", path, descr)
	}
	v = make([]float32, len(raw)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return shape, v
}

// indraDiff32 找两列 float32 第一处位形不同的下标；没有就返回 -1。长度不等时返回公共长度之后那一枚。
func indraDiff32(got, want []float32) int {
	n := min(len(got), len(want))
	for i := 0; i < n; i++ {
		if math.Float32bits(got[i]) != math.Float32bits(want[i]) {
			return i
		}
	}
	if len(got) != len(want) {
		return n
	}
	return -1
}

// indraSplitCommas 按逗号切并去空白（shape 那一段用）。
func indraSplitCommas(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ',' {
			out = append(out, trimSpaces(s[start:i]))
			start = i + 1
		}
	}
	return append(out, trimSpaces(s[start:]))
}

func trimSpaces(s string) string {
	i, j := 0, len(s)
	for i < j && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	for j > i && (s[j-1] == ' ' || s[j-1] == '\t') {
		j--
	}
	return s[i:j]
}

// TestIndraPageToInputGolden 逐字节对 det 的输入张量与缩放比。
// 覆盖 cv2 的两条重采样分支：缩小走面积法（多数页），放大走线性法（micro/tiny 两页）。
func TestIndraPageToInputGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	n := 0
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			hit := 0
			for _, r := range indraStages(t, filepath.Join(root, page, "stages.jsonl")) {
				if r.Tag != "det.page_to_input" {
					continue
				}
				hit++
				n++
				gh, gw := indraArgShape(t, r, 0)[0], indraArgShape(t, r, 0)[1]
				grayShape, gray := indraNpyU8(t, filepath.Join(root, page, indraStageFile(t, r, "a0")))
				if len(grayShape) != 2 || grayShape[0] != gh || grayShape[1] != gw {
					t.Fatalf("%s：golden 灰度落盘形状 %v 与记录里的 [%d,%d] 不符", page, grayShape, gh, gw)
				}
				longSide := indraArgInt(t, r, 1)
				got, ph, pw, scale := indraPageToInput(gray, gw, gh, longSide)

				wantShape, want := indraNpyF32(t, filepath.Join(root, page, indraStageFile(t, r, "out0")))
				if len(wantShape) != 2 || wantShape[0] != ph || wantShape[1] != pw {
					t.Fatalf("%s：输入张量形状 Go 是 [%d,%d]，golden 是 %v（long_side=%d）", page, ph, pw, wantShape, longSide)
				}
				if i := indraDiff32(got, want); i >= 0 {
					t.Fatalf("%s：%dx%d 的输入张量在第 %d 枚像素不同（Go %.9g，golden %.9g；行 %d 列 %d，long_side=%d）",
						page, ph, pw, i, got[i], want[i], i/pw, i%pw, longSide)
				}
				if ws := indraOutElemFloat(t, r, 1); scale != ws {
					t.Fatalf("%s：缩放比 Go %.17g != golden %.17g", page, scale, ws)
				}
			}
			if hit == 0 {
				t.Fatalf("%s：账里没有 det.page_to_input 这一笔", page)
			}
		})
	}
	if n == 0 {
		t.Fatal("一页 det.page_to_input 都没对上：golden 目录改名了？")
	}
	t.Logf("det.page_to_input 逐字节对齐：%d 页", n)
}

// indraScoreUlp 是第 5 列（核心概率均值）允许差多少枚 float32 末位。
// 前四列逐字节比，只有这一列放行，原因量过：numpy 对 float32 的 exp 走 SIMD 多项式，
// 不是「算 double 再收口」——实测同一枚 logit 上有 26%（49267/188416）的像素差 1 末位，
// 于是均值也跟着差 1 末位（6e-8 量级）。这一列在这条流水线里没有任何读者：
// pipeline.py 里取框的 17 处全按 boxes[:, :4] 切片（194/399/430/432/435/479/535/536/623/644/646/656/823/858/866/879/907 行），
// 一个字节都到不了 MIN_CONF 那类判据。放行只放末位，真错（少框、错列、错坐标）照红。
const indraScoreUlp = 2

// TestIndraDetDecodeGolden 逐字节对 decode 的行框 [N,5]：先比框数，再比第一处不同的那枚那列。
// 坐标在 float64 上算完才收成 float32（源:det_post.py:143-155），这一步的判据就是那个收完的位形。
func TestIndraDetDecodeGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	n := 0
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			hit := 0
			for _, r := range indraStages(t, filepath.Join(root, page, "stages.jsonl")) {
				if r.Tag != "det.decode" {
					continue
				}
				hit++
				n++
				shp := indraArgShape(t, r, 0)
				if len(shp) != 3 || shp[0] != 3 {
					t.Fatalf("%s：det 输出该是 [3,h,w]，golden 记的是 %v", page, shp)
				}
				_, logit := indraNpyF32(t, filepath.Join(root, page, indraStageFile(t, r, "a0")))
				got := indraDecodeDet(logit, shp[1], shp[2], indraDetThresh, indraDetMinArea, 0, 0)
				ws, want := indraNpyF32(t, filepath.Join(root, page, indraStageFile(t, r, "out")))
				if len(ws) != 2 || ws[1] != 5 {
					t.Fatalf("%s：golden 的框数组该是 [N,5]，实际 %v", page, ws)
				}
				if len(got) != ws[0] {
					t.Fatalf("%s：%dx%d 的 logit 图 Go 解出 %d 枚框，golden 是 %d 枚", page, shp[1], shp[2], len(got), ws[0])
				}
				flat := make([]float32, 0, len(got)*5)
				for _, b := range got {
					for _, v := range b {
						flat = append(flat, float32(v))
					}
				}
				// 前四列逐字节；第 5 列按 indraScoreUlp 放行（理由在那枚常量的注释里）。
				for i := range flat {
					if i%5 == 4 {
						d := int(math.Float32bits(flat[i])) - int(math.Float32bits(want[i]))
						if d < 0 {
							d = -d
						}
						if d > indraScoreUlp {
							t.Fatalf("%s：第 %d 枚框的概率均值差 %d 末位（Go %.9g，golden %.9g），超过 %d 末位的放行线",
								page, i/5+1, d, flat[i], want[i], indraScoreUlp)
						}
						continue
					}
					if math.Float32bits(flat[i]) != math.Float32bits(want[i]) {
						t.Fatalf("%s：第 %d/%d 枚框的第 %d 列与 golden 不同（Go %.9g，golden %.9g）",
							page, i/5+1, len(got), i%5, flat[i], want[i])
					}
				}
			}
			if hit == 0 {
				t.Fatalf("%s：账里没有 det.decode 这一笔", page)
			}
		})
	}
	if n == 0 {
		t.Fatal("一页 det.decode 都没对上：golden 目录改名了？")
	}
	t.Logf("det.decode 逐字节对齐：%d 页", n)
}
