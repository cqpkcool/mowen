// 泛洪填充（油漆桶）与它依赖的 8 位选区别。
//
// 桶填不是「按颜色范围一次性填」的那种近似：源里先把图层降成 8 位直通 RGBA 副本
// （rgba8_image），在这份副本上做扫描线泛洪（wand_region）得到逐格 8 位覆盖率，
// 再按覆盖率把颜料一格一格合成回图层（composite_area）。三条都在本文件，顺序与源一致。
//
// 源:crates/algo/src/selection.rs:213-370（rgba8_image / Region / wand_region）
// 与 crates/algo/src/paint.rs:59-107（composite_area）、:153-201（bucket_fill / _src / _region_src）。
//
// 两条与本包其它档一致的口径：
//   - 逐格算术在浮点上做。源里的图层表面是 RGBA8，composite_area 每格都要「读出→混合→量化写回」
//     （paint.rs:82-98），本端口的表面是浮点，只在收尾 ToNRGBA 时量化一次；
//   - 图案填充未移植。源里 bucket_fill_src 的 src 回调就是为图案准备的（按画布位置取样），
//     Go 侧只有实色一条路，适配层遇到图案填充必须点名告警「图案填充未移植」，不许静默画成透明。
package fx

import "math"

// Selection 一张选区：Area 上的行主序浮点覆盖率（名义 0..1），Area 之外一律 0。
//
// 源里选区是一张 GRAY8 的 Surface，桶填按 sample_channel(x,y,0) 取那一格（paint.rs:199）。
// 本包的 Surface 只有四通道浮点，为「灰度」再养一份表面类型不值当，所以选区单独是这个类型。
type Selection struct {
	Area Rect
	// Cov 长度必须等于 Area 的宽×高（行主序）。取值域 0..1，但本类型不夹：
	// 上游（选区族的羽化、色彩范围）自己决定要不要夹，这里夹了就看不出谁没夹。
	Cov []float32
}

// At 取文档坐标 (x,y) 的选区覆盖率。
//
// nil 接收者回 1.0，逐字对应源里的 `selection.map_or(1.0, …)`（paint.rs:199）——
// 「没有选区」等于「整幅都能填」，不是等于「哪儿都不许填」。
// 落在 Area 之外回 0：源里那一步读的是缺失瓦片的默认像素（GRAY8 默认即 0），口径相同。
func (s *Selection) At(x, y int32) float32 {
	if s == nil {
		return 1.0
	}
	if !s.Area.Contains(x, y) {
		return 0.0
	}
	w := int(s.Area.Width())
	return s.Cov[int(y-s.Area.Y0)*w+int(x-s.Area.X0)]
}

// Region 一个填过的区域：BBox 上的 8 位覆盖率（行主序），BBox 是「被碰到的像素」
// （含抗锯齿那一圈 fringe）的外接框。源:crates/algo/src/selection.rs:236-241。
type Region struct {
	BBox Rect
	// Mask 长度等于 BBox 的宽×高；每格 0..255，255 即全选。源里同一字段是 Vec<u8>。
	Mask []uint8
}

// At 取文档坐标 (x,y) 的覆盖率：掩码值除 255，BBox 之外回 0。
// 源:crates/algo/src/selection.rs:244-249。
//
// 除法在 f32 上做（`mask[i] as f32 / 255.0`），写成 float64 再降回来末位会变——
// 这个值是桶填覆盖率闭包的第一个乘数，oracle 表里 BPIX 的 k 列就是它乘出来的。
func (r *Region) At(x, y int32) float32 {
	if !r.BBox.Contains(x, y) {
		return 0.0
	}
	w := int(r.BBox.Width())
	return float32(r.Mask[int(y-r.BBox.Y0)*w+int(x-r.BBox.X0)]) / 255.0
}

// Rgba8Image 把 area 那块表面降成 8 位直通 RGBA 副本。源:crates/algo/src/selection.rs:213-231。
//
// 逐格量化用 quantizeU8（夹 0..1、×255、+0.5、截断），与源里 read_rgba8_into 的
// `q = (v.clamp(0,1)*255+0.5) as u8`（crates/raster/src/lib.rs:452）逐字同式。
//
// 一处口径差别（如实写下）：源里落在表面之外的格子读的是「该表面存的默认像素」
// （raster/lib.rs:454 的 `None => dst.fill(dp8)`），本包的 Surface 没有默认像素这个概念，
// 画布外一律读成 [0,0,0,0]。接线走到的路径里 area 恒等于图层表面自身大小，取不到这个差别；
// 真要允许图层包盒伸出画布，就得先给 Surface 加默认像素。
func Rgba8Image(s *Surface, area Rect) [][4]uint8 {
	w, h := int(area.Width()), int(area.Height())
	img := make([][4]uint8, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := s.Index(int(area.X0)+x, int(area.Y0)+y)
			if i < 0 {
				continue // 画布外：留 [0,0,0,0]
			}
			img[y*w+x] = [4]uint8{quantizeU8(s.Pix[i]), quantizeU8(s.Pix[i+1]), quantizeU8(s.Pix[i+2]), quantizeU8(s.Pix[i+3])}
		}
	}
	return img
}

// wandTolerance 把「8 位级」的容差折成整数比较阈值：floor(tolerance + 1e-3) 再夹到非负，
// 最后饱和地转成 int32。源:crates/algo/src/selection.rs:259。
//
// 三个细节都有判据，不能「顺手化简」：
//   - +1e-3 后才 floor：容差 10.0 得 10、10.9 也得 10、9.9 得 9（oracle 的 B4f_* 那六行就在量这个）；
//   - max(0.0)：负容差与 NaN 都折回 0，即「只填完全相同的像素」。
//     去掉这一步，负容差会变成「谁都不同」，那一格连种子都不填，返回的就不再是种子那一格；
//   - Rust 的 `f32 as i32` 是饱和转换且 NaN 折 0（实测 1e30→i32::MAX、NaN→0），satI32 同式。
func wandTolerance(tolerance float32) int32 {
	return satI32(float64(maxF32(floorF32(tolerance+1e-3), 0)))
}

// maxF32 照 Rust 的 f32::max：任一方是 NaN 就取另一方。
//
// 实测（scratch/psedit/oracle/maxprobe.rs）：NaN.max(0)=0、1.max(NaN)=1。
// 这与 raster.go 的 minF32 那种「比大小取小」不同——那条走到的输入域里没有 NaN，
// 而这里必须按 IEEE 的 maxNum 语义，否则 NaN 容差会一路带成一个无意义的阈值。
func maxF32(a, b float32) float32 {
	if a < b || math.IsNaN(float64(a)) {
		return b
	}
	return a
}

// roundF32 四舍五入（half 远离 0），结果仍是 float32。
//
// 与 floorF32 同理：float32 的值经 float64 精确表示，取整结果是整数、降回 float32 也精确，
// 所以这一步不引入额外舍入，与源里 f32 的 round() 逐位相同。源用的位置:selection.rs:357。
func roundF32(v float32) float32 {
	return float32(math.Round(float64(v)))
}

// absI32 整数绝对值。这里的输入是 0..255 两个通道值之差，取不到 int32 下界，不特判 MIN。
// 源:i32::abs（selection.rs:262）。
func absI32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// WandRegion 在 8 位像素上做魔棒式泛洪：连通时是扫描线填充（一段一段涂，再看上下行找新种子），
// 非连通时整幅按行匹配；随后只被碰到的外接框内做边缘抗锯齿。种子落在 area 之外回 nil。
//
// 源:crates/algo/src/selection.rs:255-370。逐段对应：
//   - 阈值与「相似」判定:259-262
//   - 连通分支（栈式扫描线）:265-300
//   - 全局分支（逐行扫描）:301-321
//   - 外接框外扩一圈 fringe:325-331
//   - 抗锯齿边缘:334-361
//
// 相似判定的两条硬口径都在 oracle 里钉着：
//   - 逐通道比较、四个通道都比（含 alpha），不是比亮度；
//   - 两格 alpha 都为 0 时无条件算相似，隐藏 RGB 不参与——复制过选区的图层上
//     全是这种「透明但留着颜色」的格子，否则一条透明带会被切成几块（源:260-262 那段注释）。
func WandRegion(img [][4]uint8, area Rect, seed [2]int32, tolerance float32, contiguous, antiAlias bool) *Region {
	if !area.Contains(seed[0], seed[1]) {
		return nil
	}
	w, h := int(area.Width()), int(area.Height())
	target := img[int(seed[1]-area.Y0)*w+int(seed[0]-area.X0)]
	tol := wandTolerance(tolerance)
	similar := func(p [4]uint8) bool {
		if target[3] == 0 && p[3] == 0 {
			return true
		}
		for c := 0; c < ChanNum; c++ {
			if absI32(int32(p[c])-int32(target[c])) > tol {
				return false
			}
		}
		return true
	}
	marks := make([]uint8, w*h)
	// 被碰到的外接框，用 area 内的局部坐标。sentinel 是「还没碰过任何一格」，
	// 源里用 usize::MAX 当哨兵（selection.rs:263），Go 这边取 int 的上界，读法相同。
	const sentinel = int(^uint(0) >> 1)
	bx0, by0, bx1, by1 := sentinel, sentinel, 0, 0
	if contiguous {
		stack := [][2]int{{int(seed[0] - area.X0), int(seed[1] - area.Y0)}}
		for len(stack) > 0 {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := top[0], top[1]
			row := y * w
			if marks[row+x] != 0 {
				continue
			}
			l, r := x, x
			for l > 0 && marks[row+l-1] == 0 && similar(img[row+l-1]) {
				l--
			}
			for r+1 < w && marks[row+r+1] == 0 && similar(img[row+r+1]) {
				r++
			}
			for i := l; i <= r; i++ {
				marks[row+i] = 255
			}
			bx0, bx1, by0, by1 = minInt(bx0, l), maxInt(bx1, r), minInt(by0, y), maxInt(by1, y)
			// 上下两行各扫一遍这一段，只在「一段的开始」压一个种子（源里的 in_run 闸）。
			// 源:294-299。少了这道闸不会算错，只是每格都压一次栈，栈深能吃掉面积倍的空间。
			for _, ny := range [2]int{y - 1, y + 1} {
				if ny < 0 || ny >= h {
					continue
				}
				nrow := ny * w
				inRun := false
				for nx := l; nx <= r; nx++ {
					ok := marks[nrow+nx] == 0 && similar(img[nrow+nx])
					if ok && !inRun {
						stack = append(stack, [2]int{nx, ny})
					}
					inRun = ok
				}
			}
		}
	} else {
		// 全局匹配逐行独立，所以源里的并行分块与这里的顺序跑逐格相同。源:301-321。
		for y := 0; y < h; y++ {
			row := y * w
			a, b := -1, -1
			for x := 0; x < w; x++ {
				if similar(img[row+x]) {
					marks[row+x] = 255
					if a < 0 {
						a = x
					}
					b = x
				}
			}
			if a >= 0 {
				bx0, bx1, by0, by1 = minInt(bx0, a), maxInt(bx1, b), minInt(by0, y), maxInt(by1, y)
			}
		}
	}
	if bx0 == sentinel {
		return nil
	}
	// 抗锯齿时外接框四边各外扩一格，夹在 area 内（外扩用的是 saturating_sub，
	// 贴着 area 上沿/左沿时不会绕成回环）。源:323-327。
	pad := 0
	if antiAlias {
		pad = 1
	}
	x0, y0 := maxInt(bx0-pad, 0), maxInt(by0-pad, 0)
	x1, y1 := minInt(bx1+1+pad, w), minInt(by1+1+pad, h)
	bw := x1 - x0
	mask := make([]uint8, bw*(y1-y0))
	// at 读整幅 marks，fill_row 只写裁出来的 mask——源里两个闭包同名不同物，这里分开写。
	at := func(x, y int) uint8 { return marks[y*w+x] }
	for yy := 0; yy < y1-y0; yy++ {
		y := y0 + yy
		for xx := 0; xx < bw; xx++ {
			x := x0 + xx
			v := at(x, y)
			o := v
			if antiAlias {
				// 与 antialias()（selection.rs:416 那族）同一套边缘规则：3×3 邻域取均值，
				// 只有邻域不齐（edge）的那格改值；area 之外的邻居按「本像素自己」计，
				// 于是贴着区域边的实色格不会被算成一半覆盖。源:336-360。
				var sum uint32
				edge := false
				for dy := int32(-1); dy <= 1; dy++ {
					for dx := int32(-1); dx <= 1; dx++ {
						nx, ny := x+int(dx), y+int(dy)
						n := v
						if nx >= 0 && ny >= 0 && nx < w && ny < h {
							n = at(nx, ny)
						}
						if n != v {
							edge = true
						}
						sum += uint32(n)
					}
				}
				if edge {
					avg := float32(sum) / (9.0 * 255.0)
					f := 0.5 * avg
					if v > 127 {
						f = 0.5 + 0.5*avg
					}
					o = uint8(roundF32(f * 255.0))
				}
			}
			mask[yy*bw+xx] = o
		}
	}
	bbox := NewRect(area.X0+int32(x0), area.Y0+int32(y0), area.X0+int32(x1), area.Y0+int32(y1))
	return &Region{BBox: bbox, Mask: mask}
}

// compositeArea 把实色颜料按逐格覆盖率合成进 area。源:crates/algo/src/paint.rs:59-107 的 composite_area。
//
// 三条承重的形状：
//   - 覆盖率为 0 的格子整格跳过（paint.rs:76-79），一格都不碰源表面；
//   - 混合走 blendComposite（源里就是 color::blend::composite，paint.rs:93），
//     不是图层合成那份 psblend——两份的 Normal 分支末位会分叉，见 blend.go 里那段的注释；
//   - lock_transparency 是「混合完再把 alpha 盖回底色 alpha」（paint.rs:94-96），
//     不是「把 alpha 乘掉」：颜色仍按颜料走，只是不让填色改变透明度。
func compositeArea(s *Surface, area Rect, coverage func(x, y int32) float32, color [4]float32, lockTransparency bool) {
	for y := area.Y0; y < area.Y1; y++ {
		for x := area.X0; x < area.X1; x++ {
			k := coverage(x, y)
			if k <= 0.0 {
				continue
			}
			i := s.Index(int(x), int(y))
			if i < 0 {
				continue // 区域伸出画布：源里那格属于另一张表面，这里没有可写的地方
			}
			d := [4]float32{s.Pix[i], s.Pix[i+1], s.Pix[i+2], s.Pix[i+3]}
			o := blendComposite(ModeNormal, d, color, k)
			if lockTransparency {
				o[3] = d[3]
			}
			s.Pix[i], s.Pix[i+1], s.Pix[i+2], s.Pix[i+3] = o[0], o[1], o[2], o[3]
		}
	}
}

// BucketFillRegion 把一块「事先泛洪好」的区域填进 s。
//
// 源:crates/algo/src/paint.rs:195-201 的 bucket_fill_region_src（图案取样的 src 回调未移植，
// 这里只收实色）。分开成两条出口是有用的：区域的边界可以来自可见合成（下面叠着什么），
// 而颜料只落进被编辑的那一层，选区覆盖率照样把它裁在外面。
// 只碰区域外接框内的格子（paint.rs:197 那句 `let b = region.bbox`）。
func BucketFillRegion(s *Surface, region *Region, opacity float32, sel *Selection, lockTransparency bool, color [4]float32) {
	b := region.BBox
	compositeArea(s, b, func(x, y int32) float32 {
		// 结合顺序逐字照源:199——先乘整条不透明度，再乘选区。换序在末位上会变。
		return region.At(x, y) * opacity * sel.At(x, y)
	}, color, lockTransparency)
}

// BucketFill 油漆桶：先在图层自己的像素上泛洪（所以是「所见即所填」，不是按颜料范围猜），
// 再把 color 填进这块区域。种子在 area 之外、或者区域退化，回 false（什么都没改）。
//
// 源:crates/algo/src/paint.rs:153-193（bucket_fill → bucket_fill_src）。
// 三步依次为：降 8 位副本 → wand_region → bucket_fill_region_src，与源同序。
// 区域是在写入之前算出来的，因此填色不会把「自己刚填过的格子」再吃进去一遍。
func BucketFill(s *Surface, area Rect, seed [2]int32, tolerance float32, contiguous, antiAlias bool, color [4]float32, opacity float32, sel *Selection, lockTransparency bool) bool {
	if !area.Contains(seed[0], seed[1]) {
		return false
	}
	img := Rgba8Image(s, area)
	region := WandRegion(img, area, seed, tolerance, contiguous, antiAlias)
	if region == nil {
		return false
	}
	BucketFillRegion(s, region, opacity, sel, lockTransparency, color)
	return true
}

// minInt / maxInt 整数取小取大。外接框与 fringe 的裁剪只用它们，
// 引 math.Min/Max 反而要把 int 抬成 float64 再降回来（多一次无谓舍入）。
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
