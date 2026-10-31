//go:build cgo

// Indra 识别层「行带准备」这一族的差分判据：分位数、深浅判定、单行裁切、批分派、补白成张量。
//
// 基准全部来自真实现：golden.py 给 rec_preproc / pipeline 的那几个函数套壳，把每次调用的
// 入参与返回值原样落成 scratch/indra/goldens/<页>/arr/*.npy 与 runs/*.npz。
// 本文件不重算任何规范，只做「拿账对货」：位形逐字节比，形状与枚数先比，比不上一处就红并点名。
//
// pad_batch 那一本为什么去比对 npz 的 in:x：它的返回值就是喂给会话的那枚张量，
// 基准里已经存在 runs/*.npz 里（同一块字节），所以判据读 npz 成员而不是再落一份 arr。

package onnx

import (
	"archive/zip"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"path/filepath"
	"strings"
	"testing"
)

// indraOutShape 取返回值（必须是数组引用）的形状。
func indraOutShape(t *testing.T, r indraStage) []int {
	t.Helper()
	var ref indraRef
	if err := json.Unmarshal(r.Out, &ref); err != nil || ref.Array == nil {
		t.Fatalf("%s：返回值不是数组引用：%s", r.Tag, r.Out)
	}
	return ref.Array
}

// indraPageLines 从这页的 det.decode 账里现算「有几枚行框」，作为下面各笔数的期望。
// 不用「hit>0」这种弱判据：blank 那页天生 0 枚框，弱判据会把它误判成账没记（真红），
// 而按框数点名要求笔数，少一笔裁切或多一笔裁切都当场红。
func indraPageLines(t *testing.T, stages []indraStage, page string) int {
	t.Helper()
	for _, r := range stages {
		if r.Tag != "det.decode" {
			continue
		}
		shp := indraOutShape(t, r)
		if len(shp) != 2 || shp[1] != 5 {
			t.Fatalf("%s：det.decode 的返回值该是 [N,5]，golden 记的是 %v", page, shp)
		}
		return shp[0]
	}
	t.Fatalf("%s：账里没有 det.decode 这一笔，框数无从算起", page)
	return 0
}

// TestIndraPercentilesGolden 逐位对「按直方图取三个分位」（源:rec_preproc.py:26-42）。
//
// 为什么单独钉这一层：is_dark_line 把三枚分位收成了一枚布尔。实测拿那枚布尔当尺子时，
// 「分位位置 q*(n-1) 改 q*n」「下界桶 floor 改 ceil」「searchsorted 的 side 由 right 改 left」
// 三种改法在 14 页 291 笔判定上一根毛都碰不到（0 笔改判）——取整与插值整段就没判据了。
// 所以 golden.py 也给 _percentiles 套了壳，这里直接比它算出的三枚 float64 的位形。
func TestIndraPercentilesGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	qs := [3]string{"2%", "50%", "98%"}
	n := 0
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
			dark := 0
			for _, r := range stages {
				if r.Tag == "rec.is_dark_line" {
					dark++
				}
			}
			hit := 0
			for _, r := range stages {
				if r.Tag != "rec.percentiles" {
					continue
				}
				hit++
				n++
				shape, b := indraNpyU8(t, filepath.Join(root, page, indraStageFile(t, r, "a0")))
				if len(shape) != 2 {
					t.Fatalf("%s：分位入参该是一段二维行框，golden 记的是 %v", page, shape)
				}
				if len(b) != shape[0]*shape[1] {
					t.Fatalf("%s：分位入参 %dx%d 与字节数 %d 对不上", page, shape[0], shape[1], len(b))
				}
				var want []float64
				if err := json.Unmarshal(r.Out, &want); err != nil {
					t.Fatalf("%s：返回值不是三枚数：%s（%v）", page, r.Out, err)
				}
				if len(want) != 3 {
					t.Fatalf("%s：返回值该是 [lo,med,hi] 三枚，golden 记了 %d 枚", page, len(want))
				}
				lo, med, hi := indraPercentiles256(b)
				got := [3]float64{lo, med, hi}
				for k := range got {
					if math.Float64bits(got[k]) != math.Float64bits(want[k]) {
						t.Fatalf("%s：第 %d 笔 %dx%d 的 %s 分位 Go %.17g，golden %.17g（位形 %016x vs %016x）",
							page, hit, shape[0], shape[1], qs[k], got[k], want[k],
							math.Float64bits(got[k]), math.Float64bits(want[k]))
					}
				}
			}
			// 每枚行框判一次深浅、取一次分位：笔数不等就是账缺了一层。
			// blank 那页天生 0 枚框，所以这里按 dark 的实数比，不写「hit 必须 >0」。
			if hit != dark {
				t.Fatalf("%s：rec.percentiles 记了 %d 笔，rec.is_dark_line 有 %d 笔（一枚框该取一次分位）", page, hit, dark)
			}
		})
	}
	if n == 0 {
		t.Fatal("一笔 percentiles 都没对上：golden.py 里那条套壳没落账？")
	}
	t.Logf("rec.percentiles 逐位对齐：%d 笔", n)
}

// TestIndraIsDarkLineGolden 对 is_dark_line 的那一枚布尔（源:rec_preproc.py:45-61）。
// 每页每一次调用都要走到：账里有 rec.is_dark_line 而 Go 判反了，就直接红。
func TestIndraIsDarkLineGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	n := 0
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
			wantN := indraPageLines(t, stages, page)
			hit := 0
			for _, r := range stages {
				if r.Tag != "rec.is_dark_line" {
					continue
				}
				hit++
				n++
				grayShape, gray := indraNpyU8(t, filepath.Join(root, page, indraStageFile(t, r, "a0")))
				boxShape, box := indraNpyF32(t, filepath.Join(root, page, indraStageFile(t, r, "a1")))
				if len(boxShape) != 1 || boxShape[0] != 4 {
					t.Fatalf("%s：is_dark_line 的行框该是 [4]，golden 记的是 %v", page, boxShape)
				}
				var wantDark bool
				if err := json.Unmarshal(r.Out, &wantDark); err != nil {
					t.Fatalf("%s：返回值不是布尔：%s", page, r.Out)
				}
				got := indraIsDarkLine(gray, grayShape[1], grayShape[0], [4]float32{box[0], box[1], box[2], box[3]})
				if got != wantDark {
					t.Fatalf("%s：第 %d 笔行框 %v 的深浅判定 Go=%v golden=%v", page, hit, box, got, wantDark)
				}
			}
			if hit != wantN {
				t.Fatalf("%s：rec.is_dark_line 记了 %d 笔，det.decode 的框有 %d 枚（每枚框该判一次）", page, hit, wantN)
			}
		})
	}
	if n == 0 {
		t.Fatal("一笔 is_dark_line 都没对上：golden 目录改名了？")
	}
	t.Logf("rec.is_dark_line 对齐：%d 笔", n)
}

// TestIndraCropLineGolden 逐字节对 crop_line 出的墨度图（源:rec_preproc.py:64-101）。
// 高/宽先比，再比每一枚 float32 的位形：这一层的取整、重采样分支与 1-ink 反相全压在这里。
// 夹具覆盖 window=1（32 高的单行）与 window=3（96 高的三行窗口），两条分支的 pad_y 式子不同。
func TestIndraCropLineGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	n := 0
	windows := map[int]int{}
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
			wantN := 2 * indraPageLines(t, stages, page) // 单行裁一次（给分组器）、三行窗口裁一次（给基识别器）
			perWin := map[int]int{}
			hit := 0
			for _, r := range stages {
				if r.Tag != "rec.crop_line" {
					continue
				}
				hit++
				n++
				grayShape, gray := indraNpyU8(t, filepath.Join(root, page, indraStageFile(t, r, "a0")))
				boxShape, box := indraNpyF32(t, filepath.Join(root, page, indraStageFile(t, r, "a1")))
				if len(boxShape) != 1 || boxShape[0] != 4 {
					t.Fatalf("%s：crop_line 的行框该是 [4]，golden 记的是 %v", page, boxShape)
				}
				height := indraArgInt(t, r, 2)
				win := 1
				if v, ok := r.Kwargs["window"]; ok {
					f, ok2 := v.(float64)
					if !ok2 {
						t.Fatalf("%s：kwargs 里的 window 不是数：%v", page, v)
					}
					win = int(f)
				}
				dark := false
				if v, ok := r.Kwargs["dark"]; ok && v != nil {
					b, ok2 := v.(bool)
					if !ok2 {
						t.Fatalf("%s：kwargs 里的 dark 不是布尔：%v（源允许 None，让实现自己判）", page, v)
					}
					dark = b
				}
				windows[win]++
				perWin[win]++
				wantShape, want := indraNpyF32(t, filepath.Join(root, page, indraStageFile(t, r, "out")))
				if len(wantShape) != 2 {
					t.Fatalf("%s：墨度图该是 [高,宽]，golden 记的是 %v", page, wantShape)
				}
				got, rows, cols := indraCropLine(gray, grayShape[1], grayShape[0],
					[4]float32{box[0], box[1], box[2], box[3]}, height, win, dark)
				if rows != wantShape[0] || cols != wantShape[1] {
					t.Fatalf("%s：第 %d 笔行带 Go 是 %dx%d，golden 是 %dx%d（行框 %v，height=%d window=%d dark=%v）",
						page, hit, rows, cols, wantShape[0], wantShape[1], box, height, win, dark)
				}
				if i := indraDiff32(got, want); i >= 0 {
					t.Fatalf("%s：第 %d 笔 %dx%d 的行带在第 %d 枚像素不同（Go %.9g，golden %.9g，行 %d 列 %d；框 %v window=%d dark=%v）",
						page, hit, rows, cols, i, got[i], want[i], i/cols, i%cols, box, win, dark)
				}
			}
			if hit != wantN {
				t.Fatalf("%s：rec.crop_line 记了 %d 笔，该有 %d 笔（%d 枚框 × 单行与三行窗口各一次）", page, hit, wantN, wantN/2)
			}
			if perWin[1]*2 != wantN || perWin[3]*2 != wantN {
				t.Fatalf("%s：这页的窗口分布是 %v，两档各该有 %d 笔", page, perWin, wantN/2)
			}
		})
	}
	if n == 0 {
		t.Fatal("一笔 crop_line 都没对上：golden 目录改名了？")
	}
	if windows[1] == 0 || windows[3] == 0 {
		t.Fatalf("窗口分支没铺齐：window 取值计数 %v（要同时有 1 与 3）", windows)
	}
	t.Logf("rec.crop_line 逐字节对齐：%d 笔，window 分布 %v", n, windows)
}

// TestIndraWidthBatchesGolden 对批分派的下标分组（源:rec_preproc.py:117-145）。
// 先比批数，再逐批比长度与每个下标：排序不稳、下界夹取或 max_area 那步换成「加之前」都会在这里红。
func TestIndraWidthBatchesGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	n := 0
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			hit := 0
			for _, r := range indraStages(t, filepath.Join(root, page, "stages.jsonl")) {
				if r.Tag != "rec.width_batches" {
					continue
				}
				hit++
				n++
				widths := indraArgInts(t, r, 0)
				maxBatch := indraArgInt(t, r, 1)
				want := indraOutBatches(t, r)
				got := indraWidthBatches(widths, maxBatch, indraMaxRatio, indraMinBucket, indraMaxArea)
				if len(got) != len(want) {
					t.Fatalf("%s：第 %d 笔 %d 枚宽度 Go 分出 %d 批，golden 是 %d 批（宽度 %v）",
						page, hit, len(widths), len(got), len(want), widths)
				}
				for k := range got {
					if len(got[k]) != len(want[k]) {
						t.Fatalf("%s：第 %d 笔第 %d 批 Go 有 %d 枚，golden 有 %d 枚", page, hit, k, len(got[k]), len(want[k]))
					}
					for j := range got[k] {
						if got[k][j] != want[k][j] {
							t.Fatalf("%s：第 %d 笔第 %d 批第 %d 枚 Go=%d golden=%d（宽度 %v）",
								page, hit, k, j, got[k][j], want[k][j], widths)
						}
					}
				}
			}
			if hit == 0 {
				t.Fatalf("%s：账里没有 rec.width_batches 这一笔", page)
			}
		})
	}
	if n == 0 {
		t.Fatal("一笔 width_batches 都没对上：golden 目录改名了？")
	}
	t.Logf("rec.width_batches 对齐：%d 笔", n)
}

// TestIndraPadBatchGolden 逐字节对 pad_batch 的张量与真实宽度。
//
// 比的对象是**那次会话真收到的输入**：每条 rec.pad_batch 记录后面紧跟的那笔 run:* 的 npz，
// 里面的 in:x / in:widths 就是 pad_batch 的返回值（golden.py 对 pad_batch 只记参数、不重复落盘）。
// 行带按记录里 a00/a01… 的顺序取，所以这一本连「批内顺序」一起钉住。
func TestIndraPadBatchGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	n := 0
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
			for i, r := range stages {
				if r.Tag != "rec.pad_batch" {
					continue
				}
				run := -1
				for j := i + 1; j < len(stages); j++ {
					if strings.HasPrefix(stages[j].Tag, "run:") {
						run = j
						break
					}
					if stages[j].Tag == "rec.pad_batch" {
						t.Fatalf("%s：第 %d 笔 pad_batch 后面没有紧跟会话调用", page, i+1)
					}
				}
				if run < 0 {
					t.Fatalf("%s：第 %d 笔 pad_batch 之后账里再没有会话调用", page, i+1)
				}
				n++
				npz := filepath.Join(root, page, stages[run].File)

				// 参数侧：a00..a0N 是这一批的行带，顺序就是记录里的顺序。
				lines := make([][]float32, 0, len(r.Files))
				rows := 0
				for k := 0; ; k++ {
					rel, ok := r.Files[batchKey(k)]
					if !ok {
						break
					}
					shp, v := indraNpyF32(t, filepath.Join(root, page, rel))
					if len(shp) != 2 {
						t.Fatalf("%s：第 %d 笔批里第 %d 枚行带该是 [高,宽]，golden 记的是 %v", page, i+1, k, shp)
					}
					if rows == 0 {
						rows = shp[0]
					} else if shp[0] != rows {
						t.Fatalf("%s：第 %d 笔批里行带不同高（第 %d 枚 %d，第一枚 %d）", page, i+1, k, shp[0], rows)
					}
					lines = append(lines, v)
				}
				if len(lines) == 0 {
					t.Fatalf("%s：第 %d 笔 pad_batch 的参数里没有行带：%v", page, i+1, r.Files)
				}

				got, b, wm, widths := indraPadBatch(lines, rows, indraWidthMul)
				wantShape, wantX := indraNpzF32(t, npz, "in:x")
				if len(wantShape) != 4 || wantShape[1] != 1 {
					t.Fatalf("%s：会话输入该是 [B,1,H,W]，npz 记的是 %v", page, wantShape)
				}
				if wantShape[0] != b || wantShape[2] != rows || wantShape[3] != wm {
					t.Fatalf("%s：补白张量的形状 Go [%d,1,%d,%d] != golden %v（%d 枚行带）",
						page, b, rows, wm, wantShape, len(lines))
				}
				if d := indraDiff32(got, wantX); d >= 0 {
					t.Fatalf("%s：第 %d 笔批的张量在第 %d 枚像素不同（Go %.9g，golden %.9g；形状 Go [%d,1,%d,%d]）",
						page, i+1, d, got[d], wantX[d], b, rows, wm)
				}
				wantW := indraNpzI64(t, npz, "in:widths")
				if len(wantW) != b {
					t.Fatalf("%s：真实宽度枚数 Go %d != golden %d", page, b, len(wantW))
				}
				for k := range wantW {
					if widths[k] != wantW[k] {
						t.Fatalf("%s：第 %d 枚行带的真实宽度 Go %d != golden %d", page, k+1, widths[k], wantW[k])
					}
				}
			}
		})
	}
	if n == 0 {
		t.Fatal("一笔 pad_batch 都没对上：golden.py 里那条套壳没落账？")
	}
	t.Logf("rec.pad_batch 与会话输入逐字节对齐：%d 批", n)
}

// batchKey 是 pad_batch 记录里第 k 枚行带的落盘键名（golden.py 的 walk 把 args[0] 的第 k 项记成 a0k）。
func batchKey(k int) string {
	return "a0" + itoa(k)
}

// itoa 是小整数转十进制（避免为一处判据多引一个 strconv 之外还要解释为什么不用 fmt）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for n > 0 {
		d = append([]byte{byte('0' + n%10)}, d...)
		n /= 10
	}
	return string(d)
}

// indraArgInts 取第 i 枚参数（一组整数标量，比如宽度列表）。
func indraArgInts(t *testing.T, r indraStage, i int) []int {
	t.Helper()
	a := indraArgs(t, r)
	if i >= len(a) {
		t.Fatalf("%s：第 %d 枚参数缺席", r.Tag, i)
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(a[i], &raw); err != nil {
		t.Fatalf("%s：第 %d 枚参数不是列表：%s", r.Tag, i, a[i])
	}
	out := make([]int, 0, len(raw))
	for j, m := range raw {
		var f float64
		if err := json.Unmarshal(m, &f); err != nil {
			t.Fatalf("%s：第 %d 枚参数的第 %d 项不是数：%s", r.Tag, i, j, m)
		}
		if f != math.Trunc(f) {
			t.Fatalf("%s：第 %d 枚参数的第 %d 项不是整数：%v", r.Tag, i, j, f)
		}
		out = append(out, int(f))
	}
	return out
}

// indraOutBatches 取返回值（批 → 原下标列表）。
func indraOutBatches(t *testing.T, r indraStage) [][]int {
	t.Helper()
	var raw [][]json.RawMessage
	if err := json.Unmarshal(r.Out, &raw); err != nil {
		t.Fatalf("%s：返回值不是「列表的列表」：%s", r.Tag, r.Out)
	}
	out := make([][]int, 0, len(raw))
	for k, b := range raw {
		one := make([]int, 0, len(b))
		for j, m := range b {
			var f float64
			if err := json.Unmarshal(m, &f); err != nil {
				t.Fatalf("%s：第 %d 批第 %d 枚不是数：%s", r.Tag, k, j, m)
			}
			one = append(one, int(f))
		}
		out = append(out, one)
	}
	return out
}

// indraNpzArr 从 runs/*.npz 里取一枚成员。成员本身就是 .npy 字节（numpy 的 npz 就是 zip 包着 npy），
// 所以直接交给 indraParseNpy，别再写一套头解析。
func indraNpzArr(t *testing.T, npz, member string) ([]int, string, []byte) {
	t.Helper()
	z, err := zip.OpenReader(npz)
	if err != nil {
		t.Fatalf("开 %s: %v", npz, err)
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name != member+".npy" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("读 %s 里的 %s: %v", npz, member, err)
		}
		buf, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("读 %s 里的 %s: %v", npz, member, err)
		}
		return indraParseNpy(t, buf, npz+":"+member)
	}
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	t.Fatalf("%s 里没有成员 %s（有 %v）", npz, member, names)
	return nil, "", nil
}

// indraNpzF32 取一枚 float32 成员的形状与数值。
func indraNpzF32(t *testing.T, npz, member string) (shape []int, v []float32) {
	t.Helper()
	shape, descr, raw := indraNpzArr(t, npz, member)
	if descr != "<f4" {
		t.Fatalf("%s 的 %s 是 %s，不是 float32", npz, member, descr)
	}
	v = make([]float32, len(raw)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return shape, v
}

// indraNpzI64 取一枚 int64 成员（in:widths）的数值。
func indraNpzI64(t *testing.T, npz, member string) []int64 {
	t.Helper()
	_, descr, raw := indraNpzArr(t, npz, member)
	if descr != "<i8" {
		t.Fatalf("%s 的 %s 是 %s，不是 int64", npz, member, descr)
	}
	out := make([]int64, len(raw)/8)
	for i := range out {
		out[i] = int64(binary.LittleEndian.Uint64(raw[i*8:]))
	}
	return out
}
