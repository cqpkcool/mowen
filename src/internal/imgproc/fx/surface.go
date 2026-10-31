// Package fx 是 imgproc 的像素数学层：混合模式、调色、重采样与滤镜。
//
// 为什么单独成一个包而不是塞进 impl：impl 的每一条实现都对着「某个格式的字节」，
// 而这里算的是「颜色本身」——同一组混合公式既服务 PSD 图层合成，也服务扁平图的
// 调色与锐化。混在一起写的话，改一条公式要跑两族的用例。
//
// 依赖方向恒为 fx ← impl ← imgproc，本包只允许 stdlib。
//
// 数值底座：直通（非预乘）alpha 的 float32，通道值名义上在 0..1，
// 算法中间态可以越界（Linear Light 会到 2、Divide 会爆到正无穷），
// 所以「夹回 0..1」是一次明确的收尾而不是每个算子各自顺手做——
// 谁先夹了，后面那条依赖越界值的分支就走不到（photocraft 的 Divide 就死在这一条上）。
package fx

import (
	"image"
	"image/color"
	"math"
)

// ChanNum 每像素通道数（RGBA）。
const ChanNum = 4

// Surface 一张直通 alpha 的浮点位图。Pix 长必须等于 Width*Height*ChanNum。
type Surface struct {
	Width  int
	Height int
	Pix    []float32
}

// New 建一张全透明的位图（四通道全 0）。
func New(w, h int) *Surface {
	return &Surface{Width: w, Height: h, Pix: make([]float32, w*h*ChanNum)}
}

// FromNRGBA 把 8 位直通 alpha 位图升成浮点：v/255，无损还原（255 的像点除完正好落在 1）。
//
// 按 Bounds 与 Stride 走而不是假设缓冲紧凑：解码器给的常是紧凑的，但子图（image.SubImage）
// 的 Pix 是整张大图，直接按下标取会取到相邻行的像素。
func FromNRGBA(img *image.NRGBA) *Surface {
	r := img.Bounds()
	w, h := r.Dx(), r.Dy()
	s := New(w, h)
	for y := 0; y < h; y++ {
		row := (y + r.Min.Y) * img.Stride
		for x := 0; x < w; x++ {
			src := row + (x+r.Min.X)*ChanNum
			dst := (y*w + x) * ChanNum
			for c := 0; c < ChanNum; c++ {
				s.Pix[dst+c] = float32(img.Pix[src+c]) / 255.0
			}
		}
	}
	return s
}

// FromImage 把任意 image.Image 升成浮点。
//
// 走 NRGBA64 而不是 RGBA64：后者是预乘的，取完还得除回 alpha。
// 非 0 起点的图像（子图、带偏移的解码结果）按左上角对齐取，输出的宽高是子图的宽高。
func FromImage(img image.Image) *Surface {
	if n, ok := img.(*image.NRGBA); ok && n.Bounds().Min.X == 0 && n.Bounds().Min.Y == 0 {
		return FromNRGBA(n)
	}
	r := img.Bounds()
	s := New(r.Dx(), r.Dy())
	i := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := color.NRGBA64Model.Convert(img.At(x, y)).(color.NRGBA64)
			p := i * ChanNum
			s.Pix[p] = float32(c.R) / 65535.0
			s.Pix[p+1] = float32(c.G) / 65535.0
			s.Pix[p+2] = float32(c.B) / 65535.0
			s.Pix[p+3] = float32(c.A) / 65535.0
			i++
		}
	}
	return s
}

// ToNRGBA 降到 8 位直通 alpha。
//
// 量化写法照 photocraft 的 color/src/lib.rs:127/130：先夹到 0..1，再乘 255 加 0.5 截断，
// 也就是「四舍五入」。用 math.Round 会得到同一结果，但 0.5 这个加数是逐字抄来的，
// 换成别的（比如直接截断）会让 0.5 处那一半的像点各降一档——台账里对应一格会红。
func (s *Surface) ToNRGBA() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, s.Width, s.Height))
	for i := 0; i < s.Width*s.Height; i++ {
		p := i * ChanNum
		for c := 0; c < ChanNum; c++ {
			img.Pix[p+c] = quantizeU8(s.Pix[p+c])
		}
	}
	return img
}

// quantizeU8 一个浮点样点降到 8 位：夹到 0..1，×255，+0.5，截断。
func quantizeU8(v float32) uint8 {
	return uint8(clamp01(v)*255.0 + 0.5)
}

// clamp01 夹到 0..1。NaN 夹成 0：NaN 从解码或 Divide 那条路来，落成黑比落成语义不明的 255 好解释。
func clamp01(v float32) float32 {
	if !(v > 0) { // 同时吃掉负数与 NaN
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// Clamp 把所有通道原地夹回 0..1（含 alpha）。收尾步骤，合成链与调色链各调一次。
func (s *Surface) Clamp() {
	for i, v := range s.Pix {
		s.Pix[i] = clamp01(v)
	}
}

// Clone 深拷贝一份。合成栈里「先留底片再改」用的就是它（photocraft 的 backdrop.clone）。
func (s *Surface) Clone() *Surface {
	out := New(s.Width, s.Height)
	copy(out.Pix, s.Pix)
	return out
}

// Quantize 把整张表面量化到 levels 档：floor(v*levels + 0.5)/levels。
//
// 这是 photocraft 的 quantize(backdrop, q)——调色图层落地后要把结果打回位深刻度
// （8 位 255 档、16 位 32768 档），alpha 也一起打，不是只打颜色（源:crates/compose/src/lib.rs:616-622 对四个通道都循环）。
// levels<=0 表示「不量化」，原样返回。
//
// 写法逐字照源：乘完加 0.5 再 floor，不是 round。两者只在 v*levels 落在负半轴时不同
// ——floor(x+0.5) 把 -0.5 送上 0，round 把它压向 -1。中间态确实会为负（Linear Light 到 -1、
// Subtract 夹过 0 之前也是负），所以这不是理论差别。
func (s *Surface) Quantize(levels float32) {
	if levels <= 0 {
		return
	}
	for i, v := range s.Pix {
		s.Pix[i] = floorF32(v*levels+0.5) / levels
	}
}

// floorF32 向下取整，结果仍是 float32。
//
// 先升 float64 再降回来是无损的：float32 的每个值都能被 float64 精确表示，
// 而取整结果是整数，落回 float32 也一样精确——所以这一步不引入任何额外舍入，
// 与源里 f32 的 floor 逐位相同。
func floorF32(v float32) float32 {
	return float32(math.Floor(float64(v)))
}

// Index 把 (x,y) 换算成 Pix 下标；越界返回 -1，调用方据此跳过而不是 panic。
func (s *Surface) Index(x, y int) int {
	if x < 0 || y < 0 || x >= s.Width || y >= s.Height {
		return -1
	}
	return (y*s.Width + x) * ChanNum
}
