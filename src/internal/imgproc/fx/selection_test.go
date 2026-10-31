// 选区一族的真值判据：期望值全部来自 Rust oracle，不许由我复述规范。
//
// 真值怎么来的（唯一出处）：
//
//	scratch/psedit/oracle/extract_sel_oracle.py    # 把 photocraft 的 selection.rs / distance.rs /
//	                                               # marquee.rs / convert.rs / ui-egui canvas.rs 按行区间逐字节切片
//	rustc --edition 2024 -O sel_oracle.rs -o sel_oracle.exe
//	./sel_oracle.exe > sel_values.tsv              # 2338 行 / 211092 字节
//	                                               # sha1 235f84c57bf8f091ece053be7b692ae7ad82b912
//
// 切片进来的就是被移植的那份实现本身（combine / close / magic_wand / antialias / polygon /
// Ellipse / single_line_px / color_range(_samples,_lab) / LabRange 那一整圈 / hue_range /
// tone_range / expand / contract / border / edt / row_distance / encode8 / decode8 / srgb_to_lab），
// 只有七处文本改动，逐条写在生成器的文件头。生成物逐字节拷进 fx/testdata/sel_values.tsv，
// 本文件只读那张表，且表里每一行都自带输入（夹具与参数同表打出），所以抄错列名会当场红。
//
// 判据边界（唯一口径，写在 selrange.go 文件头，这里只重申一遍）：
//   - 除 SrgbToLab 之外全部逐位比（sameF32 / 位模式），NaN 与 NaN 算相等；
//   - SLRGB 那一族走「有限的绝对差 + 8 位格零翻转」：cbrt 在 Go 与 Rust 之间实测差 1 ulp
//     （两边都不是正确舍入，见 scratch/psedit/oracle/cbrt_probe.*），而 a、b 通道是 500×(f_x−f_y)
//     那种差值、中性色上还是两个近零数相减，所以按 ulp 数会数出上百万格、量的仍是同一个 6e-5；
//     判据因此落在绝对值上（labAbsTol=1e-4），并把最大 ulp、最大绝对差与 8 位格翻转次数打进日志。
//     这条放宽不外溢：Lab 之后的每一步算术仍旧逐位。
//
// 坐标约定（照抄源，别「统一」）：SWAND 的 area 允许带负偏移（W5/W6 两行拿的是
// Rect::new(5,-3,29,13) 套在整幅 S1 上），因为 magic_wand 只用 area 相对下标；
// 套索的 area 同理（P7 是 (-4,-2)-(10,8)）。
package fx

import (
	"encoding/hex"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

// selOraclePath 选区真值表相对测试工作目录的位置。
const selOraclePath = "testdata/sel_values.tsv"

// selCensus 每一类行的应有条数。
//
// 这张清单是「表自己」的形状：删掉一族夹具、或者某一族的循环少跑一圈，数字就对不上，
// 而按前缀逐类取行的测试会静默少判一整段。所以它和 selTable 的「一类都不能缺」是两道闸，
// 缺行与多行都算红。
var selCensus = map[string]int{
	"SIMG": 2, "SFLT": 1, "SLAB": 1,
	"SWAND": 20, "SWANDM": 20,
	"SAAS":  7,
	"SPOLY": 11, "SPOLP": 11, "SPOLM": 11,
	"SENC": 1, "SELL": 10, "SELLM": 10,
	"SLINE": 9,
	"SCMB":  64, "SCMN": 64, "SCMP": 48, "SCMO": 64,
	"SCRS": 10, "SCRSO": 10,
	"SSMP": 6, "SSMO": 6,
	"SHUE": 20, "SHUEO": 20,
	"STONE": 16, "STONEO": 16,
	"SLRGB": 46, "SLQ8": 9, "SLABC": 1504, "SLBSUB": 11, "SLSPAN": 4, "SLGROW": 1,
	"SLCL": 8, "SLCO": 8,
	"SEDT": 7,
	"SMIN": 6, "SEXP": 48, "SEXPO": 48, "SCON": 48, "SCONO": 48, "SBOR": 42, "SBORO": 42,
}

// selTable 一次读完整张表，按首字段分组，并过两道闸：每一类都必须有行、条数必须等于清单。
func selTable(t *testing.T) map[string][][]string {
	t.Helper()
	data, err := os.ReadFile(selOraclePath)
	if err != nil {
		t.Fatalf("读 oracle %s: %v", selOraclePath, err)
	}
	out := map[string][][]string{}
	total := 0
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		out[cols[0]] = append(out[cols[0]], cols)
		total++
	}
	if total != 2338 {
		t.Fatalf("oracle 共 %d 行，清单是 2338 行（表被换过？）", total)
	}
	for kind, want := range selCensus {
		if len(out[kind]) != want {
			t.Fatalf("oracle 的 %s 有 %d 行，清单是 %d 行", kind, len(out[kind]), want)
		}
	}
	// 清单外的类同样要报：新增一族却忘了给它写测试，等于那一族没判据。
	for kind := range out {
		if _, ok := selCensus[kind]; !ok {
			t.Fatalf("oracle 里有清单外的 %s 行——要么表被换过，要么这一族还没写判据", kind)
		}
	}
	return out
}

// selFloats 把一个空格分隔的浮点字段切成 []float32；空串切成空表（源里的空掩码就是这个形状）。
func selFloats(t *testing.T, s, what string) []float32 {
	t.Helper()
	fs := strings.Fields(s)
	out := make([]float32, len(fs))
	for i, f := range fs {
		out[i] = f32Of(t, f, what)
	}
	return out
}

// selHex 解 oracle 的 hex 串（SIMG 的像点字节与 SEDT 的种子位）。
func selHex(t *testing.T, s, what string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		t.Fatalf("%s: hex 读不出字节: %v", what, err)
	}
	return b
}

// selU32 读一个无符号列（画布尺寸；single_line_px 的入参就是 u32）。
func selU32(t *testing.T, s, what string) uint32 {
	t.Helper()
	v, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		t.Fatalf("%s: oracle 值 %q 读不进 uint32: %v", what, s, err)
	}
	return uint32(v)
}

// selEqF32s 逐格位比对。先比长度：长度不齐时只比重叠部分会把「少算一格」读成「后面全错」。
func selEqF32s(t *testing.T, got, want []float32, what string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: 长度 got %d want %d", what, len(got), len(want))
		return
	}
	for i := range got {
		if !sameF32(got[i], want[i]) {
			t.Errorf("%s: 第 %d 格 got %v(%08x) want %v(%08x)", what, i,
				got[i], math.Float32bits(got[i]), want[i], math.Float32bits(want[i]))
			return
		}
	}
}

// selFixtures 表里的三幅像点夹具与一幅 Lab 夹具。
//
// S1/S2 按 SIMG 的字节读进来，再按源里 topx 的式子（b as f32/255.0）升到浮点——
// 用的是产品自己的 decode8，也就是切片进 oracle 的那一枚，不是另写一遍除法。
type selFixtures struct {
	px   map[string][][4]float32 // S1/S2/S3，文档坐标从 (0,0) 铺
	w    map[string]int          // 行幅：S1=24、S2=6、S3=7（oracle 的 img_w 同值）
	lab  [][4]float32            // SLAB 的 L1（l,a,b,alpha）
	labW int
}

// selLoadFixtures 组装夹具。名字读不到或字节数与宽高不符都直接 Fatal——那说明列序被改过。
func selLoadFixtures(t *testing.T) selFixtures {
	t.Helper()
	tab := selTable(t)
	f := selFixtures{px: map[string][][4]float32{}, w: map[string]int{}}
	for _, cols := range tab["SIMG"] {
		w, h := int(i32Of(t, cols[2], "SIMG 宽")), int(i32Of(t, cols[3], "SIMG 高"))
		b := selHex(t, cols[4], "SIMG "+cols[1])
		if len(b) != w*h*ChanNum {
			t.Fatalf("夹具 %s: hex 给了 %d 字节，宽×高×4 应为 %d", cols[1], len(b), w*h*ChanNum)
		}
		px := make([][4]float32, w*h)
		for i := range px {
			px[i] = [4]float32{decode8(b[i*ChanNum]), decode8(b[i*ChanNum+1]), decode8(b[i*ChanNum+2]), decode8(b[i*ChanNum+3])}
		}
		f.px[cols[1]] = px
		f.w[cols[1]] = w
	}
	for _, cols := range tab["SFLT"] {
		w, h := int(i32Of(t, cols[2], "SFLT 宽")), int(i32Of(t, cols[3], "SFLT 高"))
		fs := selFloats(t, cols[4], "SFLT "+cols[1])
		if len(fs) != w*h*ChanNum {
			t.Fatalf("SFLT %s: 给了 %d 个浮点，宽×高×4 应为 %d", cols[1], len(fs), w*h*ChanNum)
		}
		px := make([][4]float32, w*h)
		for i := range px {
			px[i] = [4]float32{fs[i*ChanNum], fs[i*ChanNum+1], fs[i*ChanNum+2], fs[i*ChanNum+3]}
		}
		f.px[cols[1]] = px
		f.w[cols[1]] = w
	}
	for _, cols := range tab["SLAB"] {
		w, h := int(i32Of(t, cols[2], "SLAB 宽")), int(i32Of(t, cols[3], "SLAB 高"))
		fs := selFloats(t, cols[4], "SLAB "+cols[1])
		if len(fs) != w*h*ChanNum {
			t.Fatalf("SLAB %s: 给了 %d 个浮点，宽×高×4 应为 %d", cols[1], len(fs), w*h*ChanNum)
		}
		f.labW = w
		for i := 0; i < w*h; i++ {
			f.lab = append(f.lab, [4]float32{fs[i*ChanNum], fs[i*ChanNum+1], fs[i*ChanNum+2], fs[i*ChanNum+3]})
		}
	}
	for _, n := range []string{"S1", "S2", "S3"} {
		if _, ok := f.px[n]; !ok {
			t.Fatalf("夹具 %s 没在表里", n)
		}
	}
	return f
}

// selRect 从四列读一个矩形（文档坐标 x0,y0,x1,y1）。
func selRect(t *testing.T, cols []string, at int, what string) Rect {
	t.Helper()
	return NewRect(i32Of(t, cols[at], what+".x0"), i32Of(t, cols[at+1], what+".y0"),
		i32Of(t, cols[at+2], what+".x1"), i32Of(t, cols[at+3], what+".y1"))
}

// TestSelectionEncTable 钉住椭圆选框那张「十六分位 → 8 位格」的表。
//
// 它必须先于 SELL 那族成立：SELLM 的每一格都取自这张表，表错了整族跟着错，
// 而那正好是「用一族的判据掩盖另一族的错」。
func TestSelectionEncTable(t *testing.T) {
	row := selTable(t)["SENC"][0]
	want := selFloats(t, row[2], "SENC "+row[1])
	if len(want) != 17 {
		t.Fatalf("SENC 给了 %d 项，源里是 [u8;17]", len(want))
	}
	for n := 0; n < 17; n++ {
		if !sameF32(ellipseEnc[n], want[n]) {
			t.Errorf("enc[%d]: got %v(%08x) want %v(%08x)", n,
				ellipseEnc[n], math.Float32bits(ellipseEnc[n]), want[n], math.Float32bits(want[n]))
		}
	}
	// 顺带钉住「这张表不是 n/16」：第 1 项必须是 16/255 而不是 0.0625。
	// 有人把 ellipseEnc 改成 n/16 时，上面那圈循环已经会红，这一条给的是同一件事的第二句证词。
	if sameF32(ellipseEnc[1], float32(1)/float32(16)) {
		t.Errorf("enc[1] 等于 1/16：说明它绕过了 coverage8/decode8 那一对")
	}
}

// TestSelectionMagicWandMatchesOracle 浮点域魔棒：20 条用例逐格位比。
//
// 这批用例把四条分叉都走遍了：容差 0/负/NaN/1e30（wand 的「谁都不像」与「谁都像」两路）、
// 连通与非连通、抗锯齿开与关、种子在框外（W13）、区域带负偏移（W5/W6）、
// 以及 S2 那幅「两边 alpha 都是 0」的夹具（W14/W15 走的就是 close 的第一条短路）。
func TestSelectionMagicWandMatchesOracle(t *testing.T) {
	tab := selTable(t)
	f := selLoadFixtures(t)
	want := map[string][]float32{}
	for _, cols := range tab["SWANDM"] {
		want[cols[1]] = selFloats(t, cols[2], "SWANDM "+cols[1])
	}
	for _, cols := range tab["SWAND"] {
		label, imgName := cols[1], cols[2]
		area := selRect(t, cols, 3, label+" area")
		seed := [2]int32{i32Of(t, cols[7], label+" seed.x"), i32Of(t, cols[8], label+" seed.y")}
		got := MagicWand(f.px[imgName], area, seed,
			f32Of(t, cols[9], label+" 容差"), cols[10] == "1", cols[11] == "1")
		selEqF32s(t, got, want[label], "魔棒 "+label)
	}
}

// TestSelectionAntialiasMatchesOracle 3×3 软化：七张掩码就地打表，判据只属 antialias 自己。
//
// 七张的取值域各管一条：A2 有恰好 0.5（`src[i] > 0.5` 的分叉点）、A4 有 NaN
// （`v != src[i]` 对 NaN 恒真，边缘判定会把整张都算成边缘）、A5/A6 是全 0 与全 1
// （没有边缘，任何改动都不该动它们）、A7 是棋盘（每格都是边缘）。
func TestSelectionAntialiasMatchesOracle(t *testing.T) {
	tab := selTable(t)
	for _, cols := range tab["SAAS"] {
		label := cols[1]
		w, h := int(i32Of(t, cols[2], label+" 宽")), int(i32Of(t, cols[3], label+" 高"))
		got := selFloats(t, cols[4], label+" 输入")
		want := selFloats(t, cols[5], label+" 输出")
		if len(got) != w*h {
			t.Fatalf("%s: 输入 %d 格，宽×高 = %d", label, len(got), w*h)
		}
		Antialias(got, w, h)
		selEqF32s(t, got, want, "抗锯齿 "+label)
	}
}

// TestSelectionPolygonMatchesOracle 套索：奇偶配对 + 亚像素采样，含面积带负偏移与 NaN 顶点。
func TestSelectionPolygonMatchesOracle(t *testing.T) {
	tab := selTable(t)
	areaOf := map[string]Rect{}
	aaOf := map[string]bool{}
	npts := map[string]int{}
	for _, cols := range tab["SPOLY"] {
		label := cols[1]
		areaOf[label] = selRect(t, cols, 2, label+" area")
		aaOf[label] = cols[6] == "1"
		npts[label] = int(i32Of(t, cols[7], label+" 顶点数"))
	}
	want := map[string][]float32{}
	for _, cols := range tab["SPOLM"] {
		want[cols[1]] = selFloats(t, cols[2], "SPOLM "+cols[1])
	}
	for _, cols := range tab["SPOLP"] {
		label := cols[1]
		fs := selFloats(t, cols[2], "SPOLP "+label)
		if len(fs) != 2*npts[label] {
			t.Fatalf("%s: 顶点给了 %d 个数，顶点数 %d 应为 %d 个", label, len(fs), npts[label], 2*npts[label])
		}
		pts := make([][2]float32, npts[label])
		for i := range pts {
			pts[i] = [2]float32{fs[2*i], fs[2*i+1]}
		}
		got := PolygonMask(pts, areaOf[label], aaOf[label])
		selEqF32s(t, got, want[label], "套索 "+label)
	}
	// 少于三枚顶点的两支（P5 一枚、P6 三枚同点）各自有出口：P5 走 points.len()<3 的早退，
	// P6 走完扫描线但每对交点都零宽。这两条在上面的循环里已经比过，这里只补一句名字，
	// 免得以后有人把「三枚同点」当成退化输入删掉。
	if _, ok := want["P5"]; !ok {
		t.Fatal("表里没有 P5（单顶点）行")
	}
	if _, ok := want["P6"]; !ok {
		t.Fatal("表里没有 P6（三枚同点）行")
	}
}

// TestSelectionEllipseMatchesOracle 椭圆选框：十组外接框/裁剪框组合逐格位比。
//
// 掩码的长度同时钉住了裁剪结果：SELL 给的是 r 与 clip 的四个角，
// 裁剪框错一格 → 掩码行列数错 → 与 SELLM 的长度对不上；
// 裁剪框对但起点错 → 每一格取的 coverage 都换了一格，值对不上。
func TestSelectionEllipseMatchesOracle(t *testing.T) {
	tab := selTable(t)
	want := map[string]string{}
	for _, cols := range tab["SELLM"] {
		want[cols[1]] = cols[2]
	}
	for _, cols := range tab["SELL"] {
		label := cols[1]
		r := RectFromXYWH(i32Of(t, cols[2], label+" r.x"), i32Of(t, cols[3], label+" r.y"),
			selU32(t, cols[4], label+" r.w"), selU32(t, cols[5], label+" r.h"))
		clip := selRect(t, cols, 6, label+" clip")
		aa := cols[10] == "1"
		cut, got := EllipseMask(r, clip, aa)
		wf := want[label]
		if wf == "EMPTY" {
			if !cut.IsEmpty() || len(got) != 0 {
				t.Errorf("%s: 期望不相交，回的是 %v 与 %d 格", label, cut, len(got))
			}
			continue
		}
		exp := selFloats(t, wf, "SELLM "+label)
		if n := int(cut.Width()) * int(cut.Height()); n != len(exp) {
			t.Errorf("%s: 裁剪框 %v 铺出 %d 格，表里是 %d 格", label, cut, n, len(exp))
			continue
		}
		selEqF32s(t, got, exp, "椭圆 "+label)
	}
}

// TestSelectionSingleLineMatchesOracle 单行/单列选框的那一条像素线：取整与夹取的顺序在这里钉住。
//
// N3/N9 是两条 NONE（NaN 与 +Inf），N7 是零尺寸画布，N6 是 24.5 那枚「先夹再取整就会错」的值。
func TestSelectionSingleLineMatchesOracle(t *testing.T) {
	tab := selTable(t)
	for _, cols := range tab["SLINE"] {
		label := cols[1]
		kind := LineSingleColumn
		if cols[2] == "1" {
			kind = LineSingleRow
		}
		size := [2]uint32{selU32(t, cols[3], label+" 宽"), selU32(t, cols[4], label+" 高")}
		p := [2]float64{f64Of(t, cols[5], label+" x"), f64Of(t, cols[6], label+" y")}
		got, ok := SingleLinePx(kind, size, p)
		if cols[7] == "NONE" {
			if ok {
				t.Errorf("%s: 期望没有线，回的是 %v", label, got)
			}
			continue
		}
		if !ok {
			t.Errorf("%s: 期望有线 %v，回了 false", label, cols[7:])
			continue
		}
		for i := 0; i < 4; i++ {
			w := f64Of(t, cols[7+i], label+" 线")
			if math.Float64bits(got[i]) != math.Float64bits(w) {
				t.Errorf("%s: 第 %d 项 got %v want %v", label, i, got[i], w)
			}
		}
	}
}

// TestSelectionCombineMatchesOracle 四种合并模式：新掩码先过 8 位格、合并后再过一次。
//
// previdx 三档（0=没有旧选区、1=铺满 area、2=只有 area 的前半）就是源里
// 「无 prev / 有这格 / 越界按 0」那三支；SCMP 行只在 previdx≠0 时出现，所以这里按标签取。
// 面积为空的那档（变体 3）在源里直接回 None，Go 同样回 nil 选区。
func TestSelectionCombineMatchesOracle(t *testing.T) {
	tab := selTable(t)
	news := map[string][]float32{}
	for _, cols := range tab["SCMN"] {
		news[cols[1]] = selFloats(t, cols[2], "SCMN "+cols[1])
	}
	pres := map[string][]float32{}
	for _, cols := range tab["SCMP"] {
		pres[cols[1]] = selFloats(t, cols[2], "SCMP "+cols[1])
	}
	outs := map[string]string{}
	for _, cols := range tab["SCMO"] {
		outs[cols[1]] = cols[2]
	}
	for _, cols := range tab["SCMB"] {
		label := cols[1]
		area := selRect(t, cols, 2, label+" area")
		mode := SelectionMode(i32Of(t, cols[6], label+" mode"))
		prevIdx := i32Of(t, cols[7], label+" prev 档")
		nv := news[label]
		if int(i32Of(t, cols[9], label+" 新掩码长度")) != len(nv) {
			t.Fatalf("%s: 表里报的新掩码长度 %s 与 SCMN 行的 %d 不符", label, cols[9], len(nv))
		}
		var old *Selection
		if prevIdx != 0 {
			// prev 铺在同一个 area 上（源里 combine 拿到的就是这块的平掩码），
			// 短于 area 的那一档由 maskFromSelection 的越界读 0 兜住。
			old = &Selection{Area: area, Cov: pres[label]}
			if _, ok := pres[label]; !ok {
				t.Fatalf("%s: previdx=%d 却没有 SCMP 行", label, prevIdx)
			}
		}
		got := CombineSelection(old, nv, area, mode)
		wf := outs[label]
		if wf == "NONE" {
			if got != nil {
				t.Errorf("%s: 期望没有选区，回的是 %d 格（模式 %d）", label, len(got.Cov), mode)
			}
			continue
		}
		if got == nil {
			t.Errorf("%s: 期望 %d 格结果，回了 nil", label, len(strings.Fields(wf)))
			continue
		}
		if got.Area != area {
			t.Errorf("%s: 结果的 Area got %v want %v", label, got.Area, area)
		}
		selEqF32s(t, got.Cov, selFloats(t, wf, "SCMO "+label), "合并 "+label)
	}
}

// TestSelectionColorRangeMatchesOracle 色彩范围 RGB 一支：逐通道最大差 + 线性衰减。
//
// R7（负模糊度）与 R8（NaN 模糊度）钉的是 `fuzziness.max(0.0)+1.0` 那两步的顺序；
// R9 的颜色在 0..1 之外，那一支不夹输入，靠 S3 那幅浮点夹具才量得出来。
func TestSelectionColorRangeMatchesOracle(t *testing.T) {
	tab := selTable(t)
	f := selLoadFixtures(t)
	want := map[string][]float32{}
	for _, cols := range tab["SCRSO"] {
		want[cols[1]] = selFloats(t, cols[2], "SCRSO "+cols[1])
	}
	for _, cols := range tab["SCRS"] {
		label, imgName := cols[1], cols[2]
		color := [3]float32{f32Of(t, cols[3], label+" 色"), f32Of(t, cols[4], label+" 色"), f32Of(t, cols[5], label+" 色")}
		got := ColorRange(f.px[imgName], color, f32Of(t, cols[6], label+" 模糊度"))
		selEqF32s(t, got, want[label], "色彩范围 "+label)
	}
}

// TestSelectionColorRangeSamplesMatchesOracle 多样本 + 局部化圆。
//
// 取样点的 at 用 -1 表示「没有位置」（源里 Option::None 的表式），那一枚仍参与颜色判定、
// 不参与局部化。MS4 的半径是 NaN、MS3 是 0，两行合起来才钉住 `radius.max(1.0)`：
// 写成 clamp 会把 NaN 洗成 1 以外的东西，写成不减就分不开 0 与 NaN。
func TestSelectionColorRangeSamplesMatchesOracle(t *testing.T) {
	tab := selTable(t)
	f := selLoadFixtures(t)
	want := map[string][]float32{}
	for _, cols := range tab["SSMO"] {
		want[cols[1]] = selFloats(t, cols[2], "SSMO "+cols[1])
	}
	for _, cols := range tab["SSMP"] {
		label, imgName := cols[1], cols[2]
		fz := f32Of(t, cols[3], label+" 模糊度")
		var localized *float32
		if cols[4] == "1" {
			v := f32Of(t, cols[5], label+" 半径")
			localized = &v
		}
		n := int(i32Of(t, cols[6], label+" 取样数"))
		fs := selFloats(t, cols[7], "SSMP "+label)
		if len(fs) != 5*n {
			t.Fatalf("%s: 取样点给了 %d 个数，%d 枚应为 5×%d", label, len(fs), n, n)
		}
		samples := make([]RangeSample, n)
		for i := 0; i < n; i++ {
			s := RangeSample{Color: [3]float32{fs[5*i], fs[5*i+1], fs[5*i+2]}}
			if fs[5*i+3] != -1.0 || fs[5*i+4] != -1.0 {
				at := [2]float32{fs[5*i+3], fs[5*i+4]}
				s.At = &at
			}
			samples[i] = s
		}
		got := ColorRangeSamples(f.px[imgName], f.w[imgName], samples, fz, localized)
		selEqF32s(t, got, want[label], "多样本色彩范围 "+label)
	}
}

// TestSelectionHueRangeMatchesOracle 色相族：圆上最短弧 ×彩度。
func TestSelectionHueRangeMatchesOracle(t *testing.T) {
	tab := selTable(t)
	f := selLoadFixtures(t)
	want := map[string][]float32{}
	for _, cols := range tab["SHUEO"] {
		want[cols[1]] = selFloats(t, cols[2], "SHUEO "+cols[1])
	}
	for _, cols := range tab["SHUE"] {
		label, imgName := cols[1], cols[2]
		got := HueRange(f.px[imgName], f32Of(t, cols[3], label+" 中心角"))
		selEqF32s(t, got, want[label], "色相族 "+label)
	}
}

// TestSelectionToneRangeMatchesOracle 色调族：Rec.601 亮度进区间判定，外面按 ramp 衰减。
//
// T4 的负 falloff 与 T7 的 NaN 走的是同一枚 `max(1e-3)` 地板的两端；
// T5 是 lo>hi（区间为空，两侧都在外面）；T6 的 lo 是 NaN，两个比较都 false。
func TestSelectionToneRangeMatchesOracle(t *testing.T) {
	tab := selTable(t)
	f := selLoadFixtures(t)
	want := map[string][]float32{}
	for _, cols := range tab["STONEO"] {
		want[cols[1]] = selFloats(t, cols[2], "STONEO "+cols[1])
	}
	for _, cols := range tab["STONE"] {
		label, imgName := cols[1], cols[2]
		got := ToneRange(f.px[imgName], f32Of(t, cols[3], label+" lo"),
			f32Of(t, cols[4], label+" hi"), f32Of(t, cols[5], label+" falloff"))
		selEqF32s(t, got, want[label], "色调族 "+label)
	}
}

// ulps32 两个 float32 之间隔了几个 ulp（符号不同时按各自到 0 的距离相加，NaN 不在这里判）。
func ulps32(a, b float32) uint32 {
	ia, ib := int64(math.Float32bits(a)), int64(math.Float32bits(b))
	// 把 IEEE 序映成单调整数（与 totalCmpKey 同一招），再取差的绝对值。
	ka, kb := ia, ib
	if ia < 0 {
		ka = 0x80000000 - ia
	}
	if ib < 0 {
		kb = 0x80000000 - ib
	}
	d := ka - kb
	if d < 0 {
		d = -d
	}
	return uint32(d)
}

// labAbsTol RGB→Lab 那一段的放宽上限（绝对值，Lab 单位）。
//
// 这一支里唯一的超越函数是 cbrt：Go 的 math.Cbrt 与 Rust 的 f32::cbrt 实测在 2^20 网格上
// 约 28% 的输入差 1 ulp，两边都不是正确舍入的（没有哪一侧是「对的」）。1 ulp 在 cbrt 的输出
// （量级 1.0）上是 6e-8，而 a、b 是 500×(f_x−f_y) 那种差值，放大两个数量级 → 6e-5；
// 中性色的 a、b 数学上为 0，于是那 6e-5 变成「两个近零数相减」的消去残差。
// 所以这里不能按 ulp 判：8.9e-6 对 5.9e-6 差 3e-6，ulp 却数出 5e6 格，量的还是同一个 6e-5。
// 上限取 1e-4（对实测 6e-5 留 1.6 倍余量），而任何公式级错误——改一枚 D50 矩阵数字、改 4/29、
// 改 cbrt 截断的位型常数——都是 1e-2 量级，这条线照样把它拦住。
const labAbsTol float32 = 1e-4

// TestSelectionSrgbToLabMatchesOracle RGB→Lab：本族唯一带超越函数的一段，按绝对值判。
//
// 判据是两条叠加：逐通道不超过 labAbsTol，且落到 8 位 Lab 格后**零翻转**——
// 因为下游的 coverage 与取样盒全在 8 位格上比，那里翻一格就是可见的档位差。
// 每次跑都打日志（最大 ulp、最大绝对差、翻转计数），所以这条放宽是被量着用的，不是「大概差不多」。
func TestSelectionSrgbToLabMatchesOracle(t *testing.T) {
	tab := selTable(t)
	maxUlp := uint32(0)
	maxAbs := float32(0)
	flips := 0
	for _, cols := range tab["SLRGB"] {
		i := cols[1]
		rgb := [3]float32{f32Of(t, cols[2], "SLRGB rgb"), f32Of(t, cols[3], "SLRGB rgb"), f32Of(t, cols[4], "SLRGB rgb")}
		wantLab := [3]float32{f32Of(t, cols[5], "SLRGB lab"), f32Of(t, cols[6], "SLRGB lab"), f32Of(t, cols[7], "SLRGB lab")}
		wantQ := [3]float32{f32Of(t, cols[8], "SLRGB q"), f32Of(t, cols[9], "SLRGB q"), f32Of(t, cols[10], "SLRGB q")}
		gotLab := SrgbToLab(rgb)
		for c := 0; c < 3; c++ {
			if math.IsNaN(float64(wantLab[c])) || math.IsNaN(float64(gotLab[c])) {
				if !(math.IsNaN(float64(wantLab[c])) && math.IsNaN(float64(gotLab[c]))) {
					t.Errorf("SLRGB %s 通道 %d: got %v want %v（NaN 一支必须同侧）", i, c, gotLab[c], wantLab[c])
				}
				continue
			}
			if sameF32(gotLab[c], wantLab[c]) {
				continue
			}
			u := ulps32(gotLab[c], wantLab[c])
			if u > maxUlp {
				maxUlp = u
			}
			d := absF32(gotLab[c] - wantLab[c])
			if d > maxAbs {
				maxAbs = d
			}
			if d > labAbsTol {
				t.Errorf("SLRGB %s 通道 %d: got %v want %v 差 %g（超过 %g 就不是 cbrt 末位差）",
					i, c, gotLab[c], wantLab[c], d, labAbsTol)
			}
		}
		gotQ := QuantizeLab8(gotLab)
		for c := 0; c < 3; c++ {
			if math.IsNaN(float64(wantQ[c])) || math.IsNaN(float64(gotQ[c])) {
				if !(math.IsNaN(float64(wantQ[c])) && math.IsNaN(float64(gotQ[c]))) {
					t.Errorf("SLRGB %s 量化通道 %d: got %v want %v", i, c, gotQ[c], wantQ[c])
				}
				continue
			}
			if !sameF32(gotQ[c], wantQ[c]) {
				flips++
				t.Errorf("SLRGB %s 量化通道 %d: got %v(%08x) want %v(%08x)——8 位格翻了档",
					i, c, gotQ[c], math.Float32bits(gotQ[c]), wantQ[c], math.Float32bits(wantQ[c]))
			}
		}
	}
	t.Logf("RGB→Lab：最大 %d ulp，最大绝对差 %g，8 位格翻转 %d 处（判据 ≤%g 绝对差且 0 翻转）",
		maxUlp, maxAbs, flips, labAbsTol)
}

// TestSelectionQuantizeLab8MatchesOracle 8 位 Lab 格的取整：round 的平局方向逐轴钉住。
//
// 这一族不经 srgb_to_lab，输入逐位给定，所以它是逐位判的那半。
func TestSelectionQuantizeLab8MatchesOracle(t *testing.T) {
	for _, cols := range selTable(t)["SLQ8"] {
		i := cols[1]
		lab := [3]float32{f32Of(t, cols[2], "SLQ8 lab"), f32Of(t, cols[3], "SLQ8 lab"), f32Of(t, cols[4], "SLQ8 lab")}
		want := [3]float32{f32Of(t, cols[5], "SLQ8 q"), f32Of(t, cols[6], "SLQ8 q"), f32Of(t, cols[7], "SLQ8 q")}
		got := QuantizeLab8(lab)
		for c := 0; c < 3; c++ {
			if !sameF32(got[c], want[c]) {
				t.Errorf("SLQ8 %s 通道 %d: got %v(%08x) want %v(%08x)", i, c,
					got[c], math.Float32bits(got[c]), want[c], math.Float32bits(want[c]))
			}
		}
	}
}

// TestSelectionLabCoverageMatchesOracle 取样盒的覆盖度：两个出口（连续与 8 位格）逐格位比。
//
// 1504 行的取值域是「一次一因子 + 角点」，八档模糊度里含 0、1e-6、-3、NaN、+Inf：
// 前三档走硬判定，NaN 也走硬判定（那是 `is_nan() || <=0` 的两条腿），
// 而 +Inf 走衰减那一支（t=0 → v=1 → 落到格上）。
// 两列出口各比一次，8 位那列的「上沿多算半格、下沿少算半格」只有它自己能抓到。
func TestSelectionLabCoverageMatchesOracle(t *testing.T) {
	for _, cols := range selTable(t)["SLABC"] {
		id := cols[1]
		p := [3]float32{f32Of(t, cols[2], "SLABC p"), f32Of(t, cols[3], "SLABC p"), f32Of(t, cols[4], "SLABC p")}
		r := LabRange{
			Lo: [3]float32{f32Of(t, cols[5], "SLABC lo"), f32Of(t, cols[6], "SLABC lo"), f32Of(t, cols[7], "SLABC lo")},
			Hi: [3]float32{f32Of(t, cols[8], "SLABC hi"), f32Of(t, cols[9], "SLABC hi"), f32Of(t, cols[10], "SLABC hi")},
		}
		fz := f32Of(t, cols[11], "SLABC 模糊度")
		toks := strings.Fields(cols[12])
		if len(toks) != 2 {
			t.Fatalf("SLABC %s: 输出列给了 %d 项，应为「连续 8位」两项", id, len(toks))
		}
		wantCont := f32Of(t, toks[0], "SLABC 连续出口")
		want8 := f32Of(t, toks[1], "SLABC 8 位出口")
		if got := LabRangeCoverage(p, &r, fz); !sameF32(got, wantCont) {
			t.Errorf("SLABC %s 连续: got %v(%08x) want %v(%08x)", id,
				got, math.Float32bits(got), wantCont, math.Float32bits(wantCont))
		}
		if got := LabRangeCoverage8bit(p, &r, fz); !sameF32(got, want8) {
			t.Errorf("SLABC %s 8 位: got %v(%08x) want %v(%08x)", id,
				got, math.Float32bits(got), want8, math.Float32bits(want8))
		}
	}
}

// TestSelectionLabRangeOpsMatchesOracle 取样盒的三个动作：subtract / spanning / grow。
func TestSelectionLabRangeOpsMatchesOracle(t *testing.T) {
	tab := selTable(t)
	for _, cols := range tab["SLBSUB"] {
		i := cols[1]
		r := LabRange{
			Lo: [3]float32{f32Of(t, cols[2], "SLBSUB lo"), f32Of(t, cols[3], "SLBSUB lo"), f32Of(t, cols[4], "SLBSUB lo")},
			Hi: [3]float32{f32Of(t, cols[5], "SLBSUB hi"), f32Of(t, cols[6], "SLBSUB hi"), f32Of(t, cols[7], "SLBSUB hi")},
		}
		m := [3]float32{f32Of(t, cols[8], "SLBSUB m"), f32Of(t, cols[9], "SLBSUB m"), f32Of(t, cols[10], "SLBSUB m")}
		fz := f32Of(t, cols[11], "SLBSUB 模糊度")
		got := r.Subtract(m, fz)
		want := LabRange{
			Lo: [3]float32{f32Of(t, cols[12], "SLBSUB out lo"), f32Of(t, cols[13], "SLBSUB out lo"), f32Of(t, cols[14], "SLBSUB out lo")},
			Hi: [3]float32{f32Of(t, cols[15], "SLBSUB out hi"), f32Of(t, cols[16], "SLBSUB out hi"), f32Of(t, cols[17], "SLBSUB out hi")},
		}
		for c := 0; c < 3; c++ {
			if !sameF32(got.Lo[c], want.Lo[c]) || !sameF32(got.Hi[c], want.Hi[c]) {
				t.Errorf("SLBSUB %s 轴 %d: got lo %v hi %v want lo %v hi %v", i, c,
					got.Lo[c], got.Hi[c], want.Lo[c], want.Hi[c])
			}
		}
	}
	for _, cols := range tab["SLSPAN"] {
		i, n := cols[1], int(i32Of(t, cols[2], "SLSPAN 枚数"))
		fs := selFloats(t, cols[3], "SLSPAN 颜色")
		if len(fs) != 3*n {
			t.Fatalf("SLSPAN %s: 颜色给了 %d 个数，%d 枚应为 3×%d", i, len(fs), n, n)
		}
		colors := make([][3]float32, n)
		for k := range colors {
			colors[k] = [3]float32{fs[3*k], fs[3*k+1], fs[3*k+2]}
		}
		got, ok := LabSpanning(colors)
		if cols[4] == "NONE" {
			if ok {
				t.Errorf("SLSPAN %s: 期望没有盒，回的是 %v", i, got)
			}
			continue
		}
		if !ok {
			t.Errorf("SLSPAN %s: 期望盒 %v，回了 false", i, cols[4])
			continue
		}
		box := selFloats(t, cols[4], "SLSPAN 盒")
		for c := 0; c < 3; c++ {
			if !sameF32(got.Lo[c], box[c]) {
				t.Errorf("SLSPAN %s lo[%d]: got %v want %v", i, c, got.Lo[c], box[c])
			}
			if !sameF32(got.Hi[c], box[3+c]) {
				t.Errorf("SLSPAN %s hi[%d]: got %v want %v", i, c, got.Hi[c], box[3+c])
			}
		}
	}
	// grow 那一行：盒由 (10,20,30) 那点长到把 (15,-5,40) 收进来。
	// NaN 的取样点在第 3 条 spanning 里（[NaN,0,0] 与 [10,0,0]），那里 min/max 必须丢掉 NaN。
	cols := tab["SLGROW"][0]
	point := [3]float32{f32Of(t, cols[2], "SLGROW 点"), f32Of(t, cols[3], "SLGROW 点"), f32Of(t, cols[4], "SLGROW 点")}
	grow := [3]float32{f32Of(t, cols[5], "SLGROW 加"), f32Of(t, cols[6], "SLGROW 加"), f32Of(t, cols[7], "SLGROW 加")}
	got := LabPoint(point).Grow(grow)
	for c := 0; c < 3; c++ {
		if !sameF32(got.Lo[c], f32Of(t, cols[8+c], "SLGROW lo")) {
			t.Errorf("SLGROW lo[%d]: got %v want %v", c, got.Lo[c], cols[8+c])
		}
		if !sameF32(got.Hi[c], f32Of(t, cols[11+c], "SLGROW hi")) {
			t.Errorf("SLGROW hi[%d]: got %v want %v", c, got.Hi[c], cols[11+c])
		}
	}
}

// TestSelectionColorRangeLabMatchesOracle 色彩范围 Lab 一支：像点取 SLAB 夹具，盒与模糊度逐行列出。
//
// Q6 是「有局部化标记但取样列表为空」——源里 filter 掉，等价于没有局部化；
// Q8 的模糊度是 NaN 且半径 2.5，走的是硬判定那一支，所以半径乘不乘都得同一条结果。
func TestSelectionColorRangeLabMatchesOracle(t *testing.T) {
	tab := selTable(t)
	f := selLoadFixtures(t)
	want := map[string][]float32{}
	for _, cols := range tab["SLCO"] {
		want[cols[1]] = selFloats(t, cols[2], "SLCO "+cols[1])
	}
	for _, cols := range tab["SLCL"] {
		label := cols[1]
		r := LabRange{
			Lo: [3]float32{f32Of(t, cols[2], "SLCL lo"), f32Of(t, cols[3], "SLCL lo"), f32Of(t, cols[4], "SLCL lo")},
			Hi: [3]float32{f32Of(t, cols[5], "SLCL hi"), f32Of(t, cols[6], "SLCL hi"), f32Of(t, cols[7], "SLCL hi")},
		}
		fz := f32Of(t, cols[8], label+" 模糊度")
		g8 := cols[9] == "1"
		var loc *LocalizedRange
		if cols[10] == "1" {
			loc = &LocalizedRange{Radius: f32Of(t, cols[11], label+" 半径")}
			for _, at := range pairsOf(selFloats(t, cols[12], label+" 取样坐标")) {
				loc.At = append(loc.At, at)
			}
		}
		got := ColorRangeLab(f.lab, f.labW, &r, fz, g8, loc)
		selEqF32s(t, got, want[label], "Lab 色彩范围 "+label)
	}
}

// pairsOf 把 flat 的 x y 序列切成点对。
func pairsOf(fs []float32) [][2]float32 {
	out := make([][2]float32, 0, len(fs)/2)
	for i := 0; i+1 < len(fs); i += 2 {
		out = append(out, [2]float32{fs[i], fs[i+1]})
	}
	return out
}

// TestSelectionEdtMatchesOracle 精确欧氏距离变换：七张种子表逐格位比。
//
// D1 无种子（整表 1e10）、D2 全种子（整表 0）、D7 是「字节数与 w×h 不符」那条例外部出口
// （回空表），三条提前出口都在这一族里；D3~D6 是形状各异的真种子表。
func TestSelectionEdtMatchesOracle(t *testing.T) {
	for _, cols := range selTable(t)["SEDT"] {
		label := cols[1]
		w, h := int(i32Of(t, cols[2], label+" 宽")), int(i32Of(t, cols[3], label+" 高"))
		b := selHex(t, cols[4], "SEDT "+label)
		inside := make([]bool, len(b))
		for i, v := range b {
			inside[i] = v != 0
		}
		want := selFloats(t, cols[5], "SEDT "+label)
		selEqF32s(t, edt(inside, w, h), want, "EDT "+label)
	}
}

// selRadiusOf 从形变用例的标签尾巴取半径。
//
// oracle 把 expand/contract/border 那几圈的 r 打进标签（XP_E1_3.5、BD_E1_NaN），
// 列里没有单独给——列只给「用哪张掩码」。这里按最后一个下划线切，
// 掩码名本身不含下划线（E1…E6），所以切出来的必然就是那一步的 r。
func selRadiusOf(t *testing.T, label string) float32 {
	t.Helper()
	i := strings.LastIndex(label, "_")
	if i < 0 {
		t.Fatalf("形变用例标签 %q 没有下半径", label)
	}
	return f32Of(t, label[i+1:], label+" 半径")
}

// TestSelectionModifyMatchesOracle 扩展 / 收缩 / 边界三条形变，输入掩码都是真形状产出的那些。
//
// 掩码取自椭圆、套索与抗锯齿那几支的产物（SMIN 行就地打进表），所以半径那几步的判据
// 落在真边界形状上而不是人造棋盘上。每个半径各走一遍：0、0.5、1、2、3.5、-1、NaN（边界另有 4）。
func TestSelectionModifyMatchesOracle(t *testing.T) {
	tab := selTable(t)
	type maskEntry struct {
		w, h int
		m    []float32
	}
	masks := map[string]maskEntry{}
	for _, cols := range tab["SMIN"] {
		masks[cols[1]] = maskEntry{
			w: int(i32Of(t, cols[2], cols[1]+" 宽")),
			h: int(i32Of(t, cols[3], cols[1]+" 高")),
			m: selFloats(t, cols[4], "SMIN "+cols[1]),
		}
	}
	inOf := func(cols []string) string {
		// SEXP/SCON/SBOR 三行的第三列就是掩码名（SMIN 的第一列），不必从标签里切。
		name := cols[2]
		if _, ok := masks[name]; !ok {
			t.Fatalf("%s %s: 掩码 %q 不在 SMIN 行里", cols[0], cols[1], name)
		}
		return name
	}
	run := func(rows [][]string, out map[string]string, apply func(maskEntry, float32) []float32, what string) {
		for _, cols := range rows {
			label := cols[1]
			me := masks[inOf(cols)]
			wf, ok := out[label]
			if !ok {
				t.Fatalf("%s %s: 没有对应的结果行", what, label)
			}
			got := apply(me, selRadiusOf(t, label))
			selEqF32s(t, got, selFloats(t, wf, what+" "+label), what+" "+label)
		}
	}
	expOut := map[string]string{}
	for _, cols := range tab["SEXPO"] {
		expOut[cols[1]] = cols[2]
	}
	run(tab["SEXP"], expOut, func(me maskEntry, r float32) []float32 { return Expand(me.m, me.w, me.h, r) }, "扩展")
	conOut := map[string]string{}
	for _, cols := range tab["SCONO"] {
		conOut[cols[1]] = cols[2]
	}
	run(tab["SCON"], conOut, func(me maskEntry, r float32) []float32 { return Contract(me.m, me.w, me.h, r) }, "收缩")
	borOut := map[string]string{}
	for _, cols := range tab["SBORO"] {
		borOut[cols[1]] = cols[2]
	}
	run(tab["SBOR"], borOut, func(me maskEntry, r float32) []float32 { return Border(me.m, me.w, me.h, r) }, "边界")
}

// TestMaskFromSelectionReadsByDocumentCoord 旧选区按文档坐标读，不是照下标抄。
//
// 这不是 golden：没有数值期望，只问「同一块覆盖率放在不同的 Area 上，读进同一个 area 时
// 落在哪一格」。源里那一步走的是 Surface 的按坐标取样（selection.rs:39-76），
// 画布坐标错了就是整块选区平移，而真值表每一行的 prev 都正好铺在 area 上、量不到这条，
// 所以在这里单独钉。
func TestMaskFromSelectionReadsByDocumentCoord(t *testing.T) {
	area := NewRect(2, 0, 4, 2) // 2×2，文档坐标 (2,0)-(4,2)
	// 同一串覆盖率，两块不同的 Area：一块正好是 area，一块整体左移一格。
	shifted := &Selection{Area: NewRect(1, 0, 3, 2), Cov: []float32{0.1, 0.2, 0.3, 0.4, 0.5}}
	got := maskFromSelection(shifted, area)
	// shifted 铺在 x=1..3：与 area 的重叠只有 x=2 那一列，即原下标 1 与 3 那两格；
	// x=3 那一列在 shifted 之外 → 读 0。行主序输出 [x2y0, x3y0, x2y1, x3y1]。
	want := []float32{0.2, 0, 0.4, 0}
	selEqF32s(t, got, want, "平移后的旧选区")
	// 完全不相交：整片读 0（源里就是缺失瓦片的默认像素）。
	far := &Selection{Area: NewRect(10, 10, 12, 12), Cov: []float32{1, 1, 1, 1}}
	selEqF32s(t, maskFromSelection(far, area), []float32{0, 0, 0, 0}, "不相交的旧选区")
	// 铺在 area 上时与下标读法恒等——真值表依赖的正是这一条。
	same := &Selection{Area: area, Cov: []float32{0.1, 0.2, 0.3, 0.4}}
	selEqF32s(t, maskFromSelection(same, area), []float32{0.1, 0.2, 0.3, 0.4}, "同框的旧选区")
}
