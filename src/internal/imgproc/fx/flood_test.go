// 泛洪填充与桶填落地的真值判据：期望值全部来自 Rust oracle，不许由我复述规范。
//
// 真值怎么来的（唯一出处）：
//
//	scratch/psedit/oracle/extract_flood_oracle.py   # 把 photocraft 的 selection.rs / color/blend.rs 按行区间逐字节切片
//	rustc --edition 2021 -O flood_oracle.rs -o flood_oracle.exe
//	./flood_oracle.exe > flood_values.tsv           # 388 行真值，sha1 b6789a8aa3dd7041494bdaedd00d4552ac978e87
//
// 切片进来的就是被移植的那份实现本身（Region::at / wand_region / rgba8_image 用到的量化、
// blend::composite 与其下的 channel 全表），生成物逐字节拷进 fx/testdata/flood_values.tsv，
// 本文件只读那张表。表里的输入（六张夹具图 + 一张选区表）也是 oracle 打出来的 hex，
// 不是我抄的像素——「夹具跟着代码一起错」这条路在这里断掉。
//
// 两族用例的坐标约定不同，这是刻意的，别「统一」掉：
//
//	REGION/NONE  把 area 直接套在整幅缓冲上（含 BK 之外的 B1 带负偏移），因为 wand_region
//	             只看 area 相对下标，画布在哪它不管；这样能白捡一个负坐标的 bbox 标注判据。
//	BUCKET       area 是画布上的一块真窗口（BK5：37×29 画布上的 (3,2)-(25,20)），
//	             oracle 先把窗口切出来（越界格填 [0,0,0,0]，与本包 Rgba8Image 同口径）。
//	             只有这样才能在文档坐标上跑通「泛洪→按 bbox 写回图层」整条链：
//	             Surface 只有原点一个约定，负偏移窗口在 Go 侧根本铺不出来。
//
// 表的形状（首字段分类）：
//
//	IMG     夹具图：名字、宽、高、逐格 RGBA8 的 hex
//	REGION  wand_region 的结果：区域、种子、容差、两个开关 + bbox + 掩码长度
//	NONE    同一批用例里「种子在区域外」那一条（必须没有结果）
//	RMASK   该结果的掩码 hex（bbox 行主序）
//	RCOV    该结果铺满整个 area 的覆盖率 hex（bbox 之外必须为 0）
//	BUCKET  桶填用例：夹具 + 泛洪参数 + 颜料 + 不透明度 + 锁透明 + 选区有无 + bbox
//	SEL     该用例的选区字节表（铺满整个 area）
//	BPIX    桶填后 bbox 内每一格：坐标、覆盖率 k、落地后的四通道浮点
//
// 比较一律逐位（sameF32 / 字节全等），不是容差：oracle 打的是「能原样读回的最短十进制」，
// 位相等才是唯一的尺子；k 那一列单独比，是为了钉住「先乘不透明度、再乘选区」这个结合顺序
// （源:paint.rs:199），只比最终像点的话换序在多数格子上看不出来。
package fx

import (
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// floodOraclePath 泛洪真值表相对测试工作目录的位置。
const floodOraclePath = "testdata/flood_values.tsv"

// floodTable 一次读完整张表，按首字段分组。
//
// 表读不到、或者某一类一行都没有，都直接 Fatal：静默空跑的 oracle 比红更糟
// ——它会让我以为这一族有判据。
func floodTable(t *testing.T) map[string][][]string {
	t.Helper()
	data, err := os.ReadFile(floodOraclePath)
	if err != nil {
		t.Fatalf("读 oracle %s: %v", floodOraclePath, err)
	}
	out := map[string][][]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		out[cols[0]] = append(out[cols[0]], cols)
	}
	for _, kind := range []string{"IMG", "REGION", "NONE", "RMASK", "RCOV", "BUCKET", "SEL", "BPIX"} {
		if len(out[kind]) == 0 {
			t.Fatalf("oracle 里没有 %s 行（表被换过？判据已失效）", kind)
		}
	}
	return out
}

// floodHex 解 oracle 的 hex 串。非法字符或奇数长度直接 Fatal：
// 让一半的字节静默丢掉，等于把掩码短判，「bbox 比源小一格」这种错就抓不到了。
func floodHex(t *testing.T, s, what string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		t.Fatalf("%s: hex 读不出字节: %v", what, err)
	}
	return b
}

// floodImage 一张夹具图。
type floodImage struct {
	W, H int
	Pix  [][4]uint8
}

// floodImages 取 IMG 行的全部夹具图。
func floodImages(t *testing.T) map[string]floodImage {
	t.Helper()
	out := map[string]floodImage{}
	for _, cols := range floodTable(t)["IMG"] {
		w, h := int(i32Of(t, cols[2], "IMG 宽")), int(i32Of(t, cols[3], "IMG 高"))
		b := floodHex(t, cols[4], "IMG "+cols[1])
		if len(b) != w*h*ChanNum {
			t.Fatalf("夹具 %s: hex 给了 %d 字节，宽×高×4 应为 %d", cols[1], len(b), w*h*ChanNum)
		}
		px := make([][4]uint8, w*h)
		for i := range px {
			px[i] = [4]uint8{b[i*ChanNum], b[i*ChanNum+1], b[i*ChanNum+2], b[i*ChanNum+3]}
		}
		out[cols[1]] = floodImage{W: w, H: h, Pix: px}
	}
	return out
}

// floodCase 一条 REGION/NONE 用例的输入。
type floodCase struct {
	Label     string
	ImageName string
	Area      Rect
	Seed      [2]int32
	Tol       float32
	Contig    bool
	AA        bool
}

// floodCaseOf 把 REGION/NONE 行的输入列切出来（两类行共用同一段前缀列）。
func floodCaseOf(t *testing.T, cols []string) floodCase {
	t.Helper()
	if len(cols) < 12 {
		t.Fatalf("%s 行字段不足 12： %+v", cols[0], cols)
	}
	return floodCase{
		Label:     cols[1],
		ImageName: cols[2],
		Area:      NewRect(i32Of(t, cols[3], "area.x0"), i32Of(t, cols[4], "area.y0"), i32Of(t, cols[5], "area.x1"), i32Of(t, cols[6], "area.y1")),
		Seed:      [2]int32{i32Of(t, cols[7], "seed.x"), i32Of(t, cols[8], "seed.y")},
		Tol:       f32Of(t, cols[9], "容差"),
		Contig:    cols[10] == "1",
		AA:        cols[11] == "1",
	}
}

// TestFloodWandRegionMatchesOracle 逐条钉住泛洪的结果：有没有、bbox、掩码字节、以及铺满整块的覆盖率。
//
// RCOV 是把覆盖率按 (at*255) 截断成整数打的，所以它同时钉两件事：
// bbox 内每一格的 8 位掩码值（含抗锯齿算出来的那些中间值），
// 以及 bbox 之外 at() 必须回 0——少了后一条，「框外当成全选」这种错在掩码字节里看不出来。
func TestFloodWandRegionMatchesOracle(t *testing.T) {
	tab := floodTable(t)
	images := floodImages(t)
	maskOf := map[string]string{}
	for _, cols := range tab["RMASK"] {
		maskOf[cols[1]] = cols[2]
	}
	covOf := map[string]string{}
	for _, cols := range tab["RCOV"] {
		covOf[cols[1]] = cols[2]
	}
	regions := tab["REGION"]
	nones := tab["NONE"]
	if len(regions) != 64 || len(nones) != 1 {
		t.Fatalf("oracle 用例数变了：REGION=%d（应 64）NONE=%d（应 1）", len(regions), len(nones))
	}
	rows := make([][]string, 0, len(regions)+len(nones))
	rows = append(rows, regions...)
	rows = append(rows, nones...)
	for _, cols := range rows {
		c := floodCaseOf(t, cols)
		img, ok := images[c.ImageName]
		if !ok {
			t.Fatalf("%s: 表里没有夹具图 %s", c.Label, c.ImageName)
		}
		wantNone := cols[0] == "NONE"
		got := WandRegion(img.Pix, c.Area, c.Seed, c.Tol, c.Contig, c.AA)
		if wantNone {
			if got != nil {
				t.Errorf("%s: 源里这条回 None，Go 侧给出了 bbox %v", c.Label, got.BBox)
			}
			continue
		}
		if got == nil {
			t.Fatalf("%s: 源里给出区域，Go 侧回了 nil", c.Label)
		}
		wantBBox := NewRect(i32Of(t, cols[12], "bbox.x0"), i32Of(t, cols[13], "bbox.y0"), i32Of(t, cols[14], "bbox.x1"), i32Of(t, cols[15], "bbox.y1"))
		if got.BBox != wantBBox {
			t.Errorf("%s: bbox 不符 got %v want %v", c.Label, got.BBox, wantBBox)
			continue
		}
		if wantLen := int(i32Of(t, cols[16], "掩码长度")); len(got.Mask) != wantLen {
			t.Fatalf("%s: 掩码长度 got %d want %d", c.Label, len(got.Mask), wantLen)
		}
		wantMask := floodHex(t, maskOf[c.Label], "RMASK "+c.Label)
		if !equalBytes(got.Mask, wantMask) {
			t.Errorf("%s: 掩码逐字节不符（首个差异见下）\n got %x\nwant %x", c.Label, got.Mask, wantMask)
		}
		// 铺满整块 area 的覆盖率：bbox 之外的格子也在这一串里，读法与 oracle 同式
		// （(at*255) 截断成整数），所以这里比的是「同一把尺子」而不是近似值。
		wantCov := floodHex(t, covOf[c.Label], "RCOV "+c.Label)
		gotCov := make([]byte, 0, len(wantCov))
		for y := c.Area.Y0; y < c.Area.Y1; y++ {
			for x := c.Area.X0; x < c.Area.X1; x++ {
				gotCov = append(gotCov, byte(got.At(x, y)*255.0))
			}
		}
		if len(gotCov) != len(wantCov) {
			t.Fatalf("%s: 覆盖率长度 got %d want %d（area %v 与源不一致？）", c.Label, len(gotCov), len(wantCov), c.Area)
		}
		if !equalBytes(gotCov, wantCov) {
			for i := range gotCov {
				if gotCov[i] != wantCov[i] {
					t.Errorf("%s: 覆盖率第 %d 格 got %d want %d", c.Label, i, gotCov[i], wantCov[i])
					break
				}
			}
		}
	}
}

// TestFloodRgba8RoundTripIsExact 钉住桶填夹具的两条前提：
//
// 一、来回闭合。oracle 的图层像点取「夹具字节 /255」，而源里桶填先把表面降成 RGBA8（rgba8_image）
// 再逐格升回浮点；这两个来回必须逐字节还原，否则 BPIX 那 175 行的底色就不是同一张图，判据全部失效。
//
// 二、进位方向。quantizeU8 是「夹 0..1、×255、+0.5、截断」即四舍五入，与源里 read_rgba8_into 的 q
// 同式（crates/raster/src/lib.rs:452）。第一条把取值域限制在了「恰好 v/255」上，那个域里
// 「+0.5 再截断」与「直接截断」恒等，所以少了这第二条，把 +0.5 删掉的变异体在夹具上没人抓得到。
// 这里给的是每个 8 位档的中点偏上（k+0.75 档）：进位方向一反，整档就错，且离两侧边界都有 0.25 的余量，
// float32 的乘除误差不可能把它推到对面那档去。
func TestFloodRgba8RoundTripIsExact(t *testing.T) {
	for v := 0; v <= 255; v++ {
		back := quantizeU8(float32(v) / 255.0)
		if int(back) != v {
			t.Fatalf("量化来回不闭合: %d/255 → %d", v, back)
		}
	}
	for k := 0; k < 255; k++ {
		got := quantizeU8((float32(k) + 0.75) / 255.0)
		if int(got) != k+1 {
			t.Fatalf("量化不是四舍五入: (%d+0.75)/255 → %d（应 %d）", k, got, k+1)
		}
	}
	if got := quantizeU8(2.0); got != 255 {
		t.Fatalf("越上界没夹住: 2.0 → %d", got)
	}
	if got := quantizeU8(-0.5); got != 0 {
		t.Fatalf("越下界没夹住: -0.5 → %d", got)
	}
}

// floodBucketCase 一条桶填用例的输入（BUCKET 行）。
type floodBucketCase struct {
	Label     string
	ImageName string
	Area      Rect
	Seed      [2]int32
	Tol       float32
	Contig    bool
	AA        bool
	Lock      bool
	Opacity   float32
	Color     [4]float32
	HasSel    bool
	BBox      Rect
}

// floodBucketOf 切 BUCKET 行。
func floodBucketOf(t *testing.T, cols []string) floodBucketCase {
	t.Helper()
	if len(cols) < 24 {
		t.Fatalf("BUCKET 行字段不足 24： %+v", cols)
	}
	return floodBucketCase{
		Label:     cols[1],
		ImageName: cols[2],
		Area:      NewRect(i32Of(t, cols[4], "area.x0"), i32Of(t, cols[5], "area.y0"), i32Of(t, cols[6], "area.x1"), i32Of(t, cols[7], "area.y1")),
		Seed:      [2]int32{i32Of(t, cols[8], "seed.x"), i32Of(t, cols[9], "seed.y")},
		Tol:       f32Of(t, cols[10], "容差"),
		Contig:    cols[11] == "1",
		AA:        cols[12] == "1",
		Lock:      cols[13] == "1",
		Opacity:   f32Of(t, cols[14], "不透明度"),
		Color:     [4]float32{f32Of(t, cols[15], "颜料.r"), f32Of(t, cols[16], "颜料.g"), f32Of(t, cols[17], "颜料.b"), f32Of(t, cols[18], "颜料.a")},
		HasSel:    cols[19] == "1",
		BBox:      NewRect(i32Of(t, cols[20], "bbox.x0"), i32Of(t, cols[21], "bbox.y0"), i32Of(t, cols[22], "bbox.x1"), i32Of(t, cols[23], "bbox.y1")),
	}
}

// floodLayer 把夹具图铺成浮点表面：逐格 v/255，也就是「一张内容等于夹具的 RGBA8 图层」。
func floodLayer(img floodImage) *Surface {
	s := New(img.W, img.H)
	for i, p := range img.Pix {
		for c := 0; c < ChanNum; c++ {
			s.Pix[i*ChanNum+c] = float32(p[c]) / 255.0
		}
	}
	return s
}

// floodBucketWant 一条用例的两份逐格期望：合成前的覆盖率 k 与合成后的像点。
//
// k 单独存一份是为了钉住结合顺序（源:paint.rs:199 的 region.at(x,y)*opacity*selection_coverage(x,y)）；
// 只比最终像点时，「先乘选区再乘不透明度」在多数格子上看不出来。
type floodBucketWant struct {
	K   map[[2]int32]float32
	Pix map[[2]int32][4]float32
}

// floodRunBucket 施一次桶填并把整块 area 逐格对账。
//
// 两种走法都收在这里：useRegion=true 走「先泛洪、再往区域里填」那条公开出口
// （WandRegion + BucketFillRegion，能另外比对覆盖率 k），false 走一步到位的 BucketFill。
// 源里这两条是同一条链（bucket_fill → bucket_fill_src → bucket_fill_region_src），
// 所以判据也必须共用一份，否则「编排层那条没人验过」就会留在账面里。
func floodRunBucket(t *testing.T, c floodBucketCase, sel *Selection, img floodImage, want floodBucketWant, useRegion bool) {
	t.Helper()
	s := floodLayer(img)
	before := s.Clone()
	ok := false
	if useRegion {
		region := WandRegion(Rgba8Image(s, c.Area), c.Area, c.Seed, c.Tol, c.Contig, c.AA)
		if region == nil {
			t.Fatalf("%s: 夹具的种子该在区域内并泛出东西，Go 侧回了 nil", c.Label)
		}
		if region.BBox != c.BBox {
			t.Fatalf("%s: bbox got %v want %v", c.Label, region.BBox, c.BBox)
		}
		BucketFillRegion(s, region, c.Opacity, sel, c.Lock, c.Color)
		ok = true
		// 覆盖率 k：源:paint.rs:199 的闭包就是这个式子，逐项逐位对。
		for y := c.BBox.Y0; y < c.BBox.Y1; y++ {
			for x := c.BBox.X0; x < c.BBox.X1; x++ {
				key := [2]int32{x, y}
				wk, listed := want.K[key]
				if !listed {
					continue // BPIX 只打源走到的格子
				}
				got := region.At(x, y) * c.Opacity * sel.At(x, y)
				if !sameF32(got, wk) {
					t.Errorf("%s: (%d,%d) 覆盖率 got %v want %v", c.Label, x, y, got, wk)
				}
			}
		}
	} else {
		ok = BucketFill(s, c.Area, c.Seed, c.Tol, c.Contig, c.AA, c.Color, c.Opacity, sel, c.Lock)
	}
	if !ok {
		t.Fatalf("%s: 桶填回了 false（源里这条改了像素）", c.Label)
	}
	// 整块 area 逐格：bbox 内比 oracle 的落地值，bbox 外必须一字未动。
	// 后一半钉的是「只碰外接框」（源:paint.rs:197 把 composite_area 的范围收成 region.bbox），
	// 以及覆盖率为 0 的格子不被写坏。
	checked := 0
	for y := c.Area.Y0; y < c.Area.Y1; y++ {
		for x := c.Area.X0; x < c.Area.X1; x++ {
			i := s.Index(int(x), int(y))
			var got [4]float32
			for cch := 0; cch < ChanNum; cch++ {
				got[cch] = s.Pix[i+cch]
			}
			if !c.BBox.Contains(x, y) {
				for cch := 0; cch < ChanNum; cch++ {
					if !sameF32(got[cch], before.Pix[i+cch]) {
						t.Errorf("%s: bbox 外的 (%d,%d) 通道 %d 被改了 got %v want %v", c.Label, x, y, cch, got[cch], before.Pix[i+cch])
					}
				}
				continue
			}
			checked++
			wantPix, listed := want.Pix[[2]int32{x, y}]
			if !listed {
				t.Errorf("%s: (%d,%d) 在 bbox 内但 oracle 没打这一格", c.Label, x, y)
				continue
			}
			for cch := 0; cch < ChanNum; cch++ {
				if !sameF32(got[cch], wantPix[cch]) {
					t.Errorf("%s: (%d,%d) 通道 %d 落地值不符 got %v want %v", c.Label, x, y, cch, got[cch], wantPix[cch])
				}
			}
		}
	}
	if checked == 0 {
		t.Fatalf("%s: bbox %v 在 area %v 内一格都没对上，用例已经空转", c.Label, c.BBox, c.Area)
	}
}

// TestFloodBucketMatchesOracle 端到端钉住桶填：8 位副本 → 泛洪 → 逐格合成回图层。
func TestFloodBucketMatchesOracle(t *testing.T) {
	tab := floodTable(t)
	images := floodImages(t)
	selOf := map[string][]byte{}
	selArea := map[string]Rect{}
	for _, cols := range tab["SEL"] {
		selOf[cols[1]] = floodHex(t, cols[6], "SEL "+cols[1])
		selArea[cols[1]] = NewRect(i32Of(t, cols[2], "SEL area.x0"), i32Of(t, cols[3], "SEL area.y0"), i32Of(t, cols[4], "SEL area.x1"), i32Of(t, cols[5], "SEL area.y1"))
	}
	// BPIX 行按用例存下两份逐格期望（覆盖率 k、落地像点）。
	want := map[string]floodBucketWant{}
	for _, cols := range tab["BPIX"] {
		if len(cols) != 9 {
			t.Fatalf("BPIX 行字段数 %d（应 9）: %+v", len(cols), cols)
		}
		key := [2]int32{i32Of(t, cols[2], "BPIX x"), i32Of(t, cols[3], "BPIX y")}
		lab := cols[1]
		w, ok := want[lab]
		if !ok {
			w = floodBucketWant{K: map[[2]int32]float32{}, Pix: map[[2]int32][4]float32{}}
			want[lab] = w
		}
		w.K[key] = f32Of(t, cols[4], "BPIX k")
		w.Pix[key] = [4]float32{f32Of(t, cols[5], "BPIX r"), f32Of(t, cols[6], "BPIX g"), f32Of(t, cols[7], "BPIX b"), f32Of(t, cols[8], "BPIX a")}
	}
	rows := tab["BUCKET"]
	if len(rows) != 9 {
		t.Fatalf("oracle 的桶填用例数变了：%d（应 9）", len(rows))
	}
	for _, cols := range rows {
		c := floodBucketOf(t, cols)
		img, ok := images[c.ImageName]
		if !ok {
			t.Fatalf("%s: 表里没有夹具图 %s", c.Label, c.ImageName)
		}
		var sel *Selection
		if c.HasSel {
			b := selOf[c.Label]
			if selArea[c.Label] != c.Area {
				t.Fatalf("%s: SEL 的 area %v 与 BUCKET 的 area %v 不一致，选区表会错位", c.Label, selArea[c.Label], c.Area)
			}
			if len(b) != int(c.Area.Width()*c.Area.Height()) {
				t.Fatalf("%s: 选区表 %d 字节，area %v 应有 %d 格", c.Label, len(b), c.Area, c.Area.Width()*c.Area.Height())
			}
			cov := make([]float32, len(b))
			for i, v := range b {
				cov[i] = float32(v) / 255.0
			}
			sel = &Selection{Area: c.Area, Cov: cov}
		} else if _, has := selOf[c.Label]; has {
			t.Fatalf("%s: BUCKET 说没有选区，表里却有 SEL 行", c.Label)
		}
		floodRunBucket(t, c, sel, img, want[c.Label], true)
		floodRunBucket(t, c, sel, img, want[c.Label], false)
	}
}

// TestFloodBucketRespectsEmptyAreaAndOutsideSeed 桶填的两条「什么都没做」的出口：
// 种子在区域外必须回 false 且一个像素都不改；区域退化（宽或高为 0）同样不改。
// 源:paint.rs:172-173（先判种子）与 selection.rs:256-258（泛洪自己再判一次）。
func TestFloodBucketRespectsEmptyAreaAndOutsideSeed(t *testing.T) {
	s := floodLayer(floodImage{W: 4, H: 2, Pix: func() [][4]uint8 {
		px := make([][4]uint8, 8)
		for i := range px {
			px[i] = [4]uint8{10, 20, 30, 255}
		}
		return px
	}()})
	before := s.Clone()
	if BucketFill(s, NewRect(0, 0, 4, 2), [2]int32{5, 0}, 0.0, true, false, [4]float32{1, 0, 0, 1}, 1.0, nil, false) {
		t.Errorf("种子在区域外却回了 true")
	}
	if BucketFill(s, NewRect(0, 0, 0, 2), [2]int32{0, 0}, 0.0, true, false, [4]float32{1, 0, 0, 1}, 1.0, nil, false) {
		t.Errorf("退化区域却回了 true")
	}
	for i, v := range s.Pix {
		if !sameF32(v, before.Pix[i]) {
			t.Fatalf("两条拒绝路径还是改了像素，第 %d 格 got %v want %v", i, v, before.Pix[i])
		}
	}
}

// TestFloodSelectionNilIsFullCoverage 钉住「没有选区」的读法：nil 选区等于整幅可填，
// 而落在选区范围之外的一格等于 0。源:paint.rs:199 的 map_or(1.0, …)。
// 这条如果反过来（nil 当 0），桶填会一格都填不上——账面表现为 oracle 全红，
// 所以单独留一条最小的直接判据，指出坏的是这一条而不是整族。
func TestFloodSelectionNilIsFullCoverage(t *testing.T) {
	var none *Selection
	if got := none.At(0, 0); got != 1.0 {
		t.Errorf("nil 选区应回 1.0，got %v", got)
	}
	some := &Selection{Area: NewRect(1, 1, 2, 2), Cov: []float32{0.5}}
	if got := some.At(1, 1); got != 0.5 {
		t.Errorf("框内应取表里的值，got %v", got)
	}
	for _, p := range [][2]int32{{0, 1}, {2, 1}, {1, 0}, {1, 2}} {
		if got := some.At(p[0], p[1]); got != 0.0 {
			t.Errorf("(%d,%d) 在框外应回 0，got %v", p[0], p[1], got)
		}
	}
}

// equalBytes 字节切片逐位相同（长度也要相同）。
func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
