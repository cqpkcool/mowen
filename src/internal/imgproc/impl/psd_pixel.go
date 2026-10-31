// 样点 → 8 位 RGBA：合成图与单层像素两条出口，画法与 photocraft 的 pixels.rs 一致。
//
// 这里刻意不做色彩管理：16 位按四舍五入缩到 8 位、32 位浮点直接夹到 0..1（不套色调映射、不变 gamma）、
// CMYK 用朴素公式（存进去的是取反值）。要 ICC 精确还原得在上层接 cms，本包只保证「像素对得上文件里存的数」。
package impl

import (
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// PSD 颜色模式编号。
const (
	modeBitmap       uint16 = 0
	modeGrayscale    uint16 = 1
	modeIndexed      uint16 = 2
	modeRGB          uint16 = 3
	modeCMYK         uint16 = 4
	modeMultichannel uint16 = 7
	modeDuotone      uint16 = 8
	modeLab          uint16 = 9
)

// modeName 模式编号 → 人看的名字，错误文案与图层清单共用。
func modeName(mode uint16) string {
	switch mode {
	case modeBitmap:
		return "bitmap"
	case modeGrayscale:
		return "grayscale"
	case modeIndexed:
		return "indexed"
	case modeRGB:
		return "rgb"
	case modeCMYK:
		return "cmyk"
	case modeMultichannel:
		return "multichannel"
	case modeDuotone:
		return "duotone"
	case modeLab:
		return "lab"
	}
	return fmt.Sprintf("unknown(%d)", mode)
}

// colorChannels 模式的颜色通道数（不含 alpha）。取不到就是本包的像素层不支持这个模式。
func colorChannels(mode uint16) (int, error) {
	switch mode {
	case modeRGB:
		return 3, nil
	case modeCMYK:
		return 4, nil
	case modeGrayscale, modeIndexed, modeBitmap, modeDuotone:
		return 1, nil
	}
	return 0, spi.Corrupt("位图取色不支持 %s 模式（本包不解 Lab/multichannel）", modeName(mode))
}

// unpackBits 把 1 位平面展成一像素一字节（MSB 在前，行按字节对齐）。
// mapBit 决定 0/1 各落成什么值——bitmap 模式里 Photoshop 存的是「1=黑」。
func unpackBits(bytes []byte, width, height int, mapBit func(bit uint8) uint8) ([]byte, error) {
	n, err := checkedSize(width, height)
	if err != nil {
		return nil, err
	}
	rb := rowBytes(width, 1)
	out := make([]byte, n)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			at := y*rb + x/8
			var b uint8
			if at < len(bytes) {
				b = bytes[at]
			}
			out[y*width+x] = mapBit((b >> (7 - uint(x%8))) & 1)
		}
	}
	return out, nil
}

func checkedSize(width, height int) (int, error) {
	if width < 0 || height < 0 {
		return 0, spi.Corrupt("尺寸是负数 %dx%d", width, height)
	}
	if width > 0 && height > 0 && int64(width) > maxDecodedBytes/int64(height) {
		return 0, spi.TooLarge("像素数溢出：%dx%d", width, height)
	}
	n := width * height
	if int64(n)*4 > maxDecodedBytes {
		return 0, spi.TooLarge("RGBA 产出 %d 字节超过预算 %d", n*4, maxDecodedBytes)
	}
	return n, nil
}

// planeToU8 一个平面的样点降到 8 位。
//
// 16 位用 (v*255+32767)/65535（四舍五入，不是直接右移——右移会让 0xFFFF 变 255 而 0xFFFE 也变 255，
// 中间一半的值挤到同一个数上）；32 位浮点 NaN 记 0、其余夹到 0..1 后取整；1 位按 bitmap 约定 1→黑。
func planeToU8(bytes []byte, depth, width, height int) ([]byte, error) {
	switch depth {
	case 1:
		return unpackBits(bytes, width, height, func(bit uint8) uint8 {
			if bit == 1 {
				return 0
			}
			return 255
		})
	case 8:
		out := make([]byte, len(bytes))
		copy(out, bytes)
		return out, nil
	case 16:
		count := len(bytes) / 2
		out := make([]byte, count)
		for i := 0; i < count; i++ {
			v := uint64(binary.BigEndian.Uint16(bytes[2*i : 2*i+2]))
			out[i] = uint8((v*255 + 32767) / 65535)
		}
		return out, nil
	case 32:
		count := len(bytes) / 4
		out := make([]byte, count)
		for i := 0; i < count; i++ {
			v := math.Float32frombits(binary.BigEndian.Uint32(bytes[4*i : 4*i+4]))
			if math.IsNaN(float64(v)) {
				continue
			}
			if v < 0 {
				v = 0
			}
			if v > 1 {
				v = 1
			}
			out[i] = uint8(math.Round(float64(v) * 255))
		}
		return out, nil
	}
	return nil, spi.Corrupt("不支持的位深 %d", depth)
}

// interleave 把逐平面的 8 位样点织成一像素一组的 RGBA。
//
// palette 只在 indexed 模式用（资源外的调色板住在颜色模式数据段，768 字节 = 3 通道 × 256 项）。
func interleave(mode uint16, color [][]byte, alpha []byte, palette []byte, n int) ([]byte, error) {
	cc, err := colorChannels(mode)
	if err != nil {
		return nil, err
	}
	if len(color) != cc {
		return nil, spi.Corrupt("%s 模式要 %d 个颜色平面，实际给了 %d", modeName(mode), cc, len(color))
	}
	for i, plane := range color {
		if len(plane) != n {
			return nil, spi.Corrupt("第 %d 个颜色平面长 %d，应为 %d", i, len(plane), n)
		}
	}
	if alpha != nil && len(alpha) != n {
		return nil, spi.Corrupt("alpha 平面长 %d，应为 %d", len(alpha), n)
	}
	out := make([]byte, n*4)
	for i := range out {
		out[i] = 255 // 先铺不透明底色，缺什么通道就是「不遮挡」而不是黑
	}
	for i := 0; i < n; i++ {
		var r, g, b uint8
		switch mode {
		case modeRGB:
			r, g, b = color[0][i], color[1][i], color[2][i]
		case modeGrayscale, modeBitmap, modeDuotone:
			r, g, b = color[0][i], color[0][i], color[0][i]
		case modeIndexed:
			idx := int(color[0][i])
			at := func(k int) uint8 {
				pos := k*256 + idx
				if pos < len(palette) {
					return palette[pos]
				}
				return 0
			}
			r, g, b = at(0), at(1), at(2)
		case modeCMYK:
			// 文件里存的是取反值（255＝无墨），所以乘 k 而不是减 k。
			k := uint32(color[3][i])
			f := func(c uint8) uint8 { return uint8((uint32(c)*k + 127) / 255) }
			r, g, b = f(color[0][i]), f(color[1][i]), f(color[2][i])
		default:
			return nil, spi.Corrupt("位图取色不支持 %s 模式", modeName(mode))
		}
		out[i*4] = r
		out[i*4+1] = g
		out[i*4+2] = b
		if alpha != nil {
			out[i*4+3] = alpha[i]
		} else {
			out[i*4+3] = 255
		}
	}
	return out, nil
}

// unmatteToU8 去掉白底蒙版：Photoshop 存带 alpha 的 RGB 时颜色是「与 alpha 预乘过」的，
// 直接缩到 8 位会让半透明边缘发灰。16/32 位走浮点公式，8 位另有整数版（见 compositeMerged）。
func unmatteToU8(color, alpha []byte, depth int) ([]byte, error) {
	convert := func(c, a float64) uint8 {
		straight := c
		if a > 0 {
			straight = (c + a - 1) / a
		}
		if straight < 0 {
			straight = 0
		}
		if straight > 1 {
			straight = 1
		}
		return uint8(math.Round(straight * 255))
	}
	switch depth {
	case 16:
		count := len(color) / 2
		out := make([]byte, count)
		for i := 0; i < count; i++ {
			c := float64(binary.BigEndian.Uint16(color[2*i:2*i+2])) / 65535
			a := float64(binary.BigEndian.Uint16(alpha[2*i:2*i+2])) / 65535
			out[i] = convert(c, a)
		}
		return out, nil
	case 32:
		count := len(color) / 4
		out := make([]byte, count)
		for i := 0; i < count; i++ {
			c := float64(math.Float32frombits(binary.BigEndian.Uint32(color[4*i : 4*i+4])))
			a := float64(math.Float32frombits(binary.BigEndian.Uint32(alpha[4*i : 4*i+4])))
			out[i] = convert(c, a)
		}
		return out, nil
	}
	return nil, spi.Corrupt("RGB 去蒙版不支持位深 %d", depth)
}

// mergedHasAlpha 合成图是否带透明通道。
//
// 判据两条都要：通道数多于颜色通道数，且（没有 layer info ／ 图层计数是负数）。
// 只看前者会把「多余通道属于图层数据」的文件误判成带 alpha，整张图蒙上半透明。
func mergedHasAlpha(f *psdFile) bool {
	cc, err := colorChannels(f.colorMode)
	if err != nil || int(f.channels) <= cc {
		return false
	}
	if f.layerInfoPresent {
		return f.mergedAlpha
	}
	return true
}

// mergedPlaneLayout 合成图的平面形状。
func mergedPlaneLayout(f *psdFile) planeLayout {
	return planeLayout{planes: int(f.channels), width: int(f.width), height: int(f.height), depth: int(f.depth), psb: f.isPSB()}
}

// compositeMerged 把文件里存好的合成图解成 8 位 RGBA 字节。
func compositeMerged(f *psdFile) ([]byte, int, int, error) {
	if err := validatePSDHeader(f); err != nil {
		return nil, 0, 0, err
	}
	w, h := int(f.width), int(f.height)
	n, err := checkedSize(w, h)
	if err != nil {
		return nil, 0, 0, err
	}
	cc, err := colorChannels(f.colorMode)
	if err != nil {
		return nil, 0, 0, err
	}
	if int(f.channels) < cc {
		return nil, 0, 0, spi.Corrupt("头里写着 %d 个通道，%s 模式至少要 %d 个", f.channels, modeName(f.colorMode), cc)
	}
	all, err := decodePlanes(f.imageCompression, f.imageData, mergedPlaneLayout(f))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("合成图：%w", err)
	}
	plane := rowBytes(w, int(f.depth)) * h
	alphaBytes := func() []byte {
		if !mergedHasAlpha(f) || (cc+1)*plane > len(all) {
			return nil
		}
		return all[cc*plane : (cc+1)*plane]
	}()
	get := func(i int) ([]byte, error) {
		if (i+1)*plane > len(all) {
			return nil, spi.Corrupt("第 %d 个平面超出解出来的数据", i)
		}
		bytes8, err := planeToU8(all[i*plane:(i+1)*plane], int(f.depth), w, h)
		if err != nil {
			return nil, err
		}
		if len(bytes8) != n {
			return nil, spi.Corrupt("第 %d 个平面降位后长 %d，应为 %d", i, len(bytes8), n)
		}
		return bytes8, nil
	}
	color := make([][]byte, 0, cc)
	for i := 0; i < cc; i++ {
		if f.colorMode == modeRGB && int(f.depth) != 8 && alphaBytes != nil {
			if (i+1)*plane > len(all) {
				return nil, 0, 0, spi.Corrupt("第 %d 个平面超出解出来的数据", i)
			}
			plane8, err := unmatteToU8(all[i*plane:(i+1)*plane], alphaBytes, int(f.depth))
			if err != nil {
				return nil, 0, 0, err
			}
			color = append(color, plane8)
			continue
		}
		plane8, err := get(i)
		if err != nil {
			return nil, 0, 0, err
		}
		color = append(color, plane8)
	}
	var alpha8 []byte
	if mergedHasAlpha(f) {
		var err error
		if alpha8, err = get(cc); err != nil {
			return nil, 0, 0, err
		}
	}
	data, err := interleave(f.colorMode, color, alpha8, f.colorModeData, n)
	if err != nil {
		return nil, 0, 0, err
	}
	if f.colorMode == modeRGB && int(f.depth) == 8 && alpha8 != nil {
		// 8 位预乘走整数版去蒙版：(c + a - 255)*255/a，四舍五入。a==0 时留着原色（除零没有定义）。
		for i := 0; i < n; i++ {
			a := uint32(data[i*4+3])
			if a == 0 {
				continue
			}
			for c := 0; c < 3; c++ {
				v := uint32(data[i*4+c])
				straight := int64(v) + int64(a) - 255
				if straight < 0 {
					straight = 0
				}
				data[i*4+c] = uint8((uint64(straight)*255 + uint64(a)/2) / uint64(a))
			}
		}
	}
	return data, w, h, nil
}

// layerPixels 一层的 8 位 RGBA（画布＝文档尺寸，像素落在该层矩形上）。
// 用户遮罩不应用——那是合成器的事，本包不做合成。
func layerPixels(f *psdFile, index int, o spi.DecodeOptions) (image.Image, error) {
	if index < 0 || index >= len(f.layers) {
		return nil, spi.Corrupt("没有第 %d 层（本文件共 %d 层）", index, len(f.layers))
	}
	l := &f.layers[index]
	w, h := l.size()
	if w == 0 || h == 0 {
		return image.NewNRGBA(image.Rectangle{}), nil
	}
	if err := o.Limits.Check(w, h); err != nil {
		return nil, err
	}
	n, err := checkedSize(w, h)
	if err != nil {
		return nil, err
	}
	cc, err := colorChannels(f.colorMode)
	if err != nil {
		return nil, err
	}
	color := make([][]byte, 0, cc)
	for id := 0; id < cc; id++ {
		plane, err := layerChannelBytes(f, l, int16(id), w, h)
		if err != nil {
			return nil, err
		}
		if plane == nil { // 这一层压根没有这个通道：CMYK 的空白是满墨的反面，按 255 补
			fill := byte(0)
			if f.colorMode == modeCMYK {
				fill = 255
			}
			plane = make([]byte, n)
			for i := range plane {
				plane[i] = fill
			}
		}
		color = append(color, plane)
	}
	var alpha []byte
	if ch, ok := l.channel(channelTransparency); ok && ch.present {
		var err error
		if alpha, err = layerChannelBytes(f, l, channelTransparency, w, h); err != nil {
			return nil, err
		}
	}
	rgba, err := interleave(f.colorMode, color, alpha, f.colorModeData, n)
	if err != nil {
		return nil, err
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	copy(img.Pix, rgba)
	return &layerImage{Image: img, bounds: l.rect()}, nil
}

// layerChannelBytes 解一层的某个通道并降到 8 位；通道缺席时返回 nil 让调用方决定补什么。
func layerChannelBytes(f *psdFile, l *psdLayer, id int16, w, h int) ([]byte, error) {
	ch, ok := l.channel(id)
	if !ok || !ch.present {
		return nil, nil
	}
	rect := l.channelRect(id)
	cw, chh := rect.Dx(), rect.Dy()
	if cw <= 0 || chh <= 0 {
		return nil, spi.Corrupt("通道 %d 的矩形是空的 %dx%d", id, cw, chh)
	}
	if id != channelUserMask && id != channelRealUserMask {
		cw, chh = w, h // 颜色与透明通道永远按图层矩形；遮罩按遮罩自己那张
	}
	layout := planeLayout{planes: 1, width: cw, height: chh, depth: int(f.depth), psb: f.isPSB()}
	raw, err := decodePlanes(ch.compression, ch.data, layout)
	if err != nil {
		return nil, fmt.Errorf("通道 %d：%w", id, err)
	}
	if int(f.depth) == 8 {
		if len(raw) != cw*chh {
			return nil, spi.Corrupt("通道 %d 解出 %d 字节，应为 %d", id, len(raw), cw*chh)
		}
		return raw, nil
	}
	out, err := planeToU8(raw, int(f.depth), cw, chh)
	if err != nil {
		return nil, fmt.Errorf("通道 %d：%w", id, err)
	}
	if len(out) != cw*chh {
		return nil, spi.Corrupt("通道 %d 降位后长 %d，应为 %d", id, len(out), cw*chh)
	}
	return out, nil
}

// layerImage 把「图层局部像素」放进「文档坐标」的一层画布。
//
// 不复制像素：Bounds 报文档坐标、At() 换算回本层缓冲，所以一张 4000×3000 的图层
// 只有一份内存，而调用方拿到的 image.Image 可以直接和整张文档合成图对齐比较。
type layerImage struct {
	Image  *image.NRGBA
	bounds image.Rectangle // 文档坐标
}

func (li *layerImage) Bounds() image.Rectangle { return li.bounds }

func (li *layerImage) ColorModel() color.Model { return color.NRGBAModel }

// At 文档坐标取样；落在本层矩形之外是透明，不是黑。
func (li *layerImage) At(x, y int) color.Color {
	if x < li.bounds.Min.X || y < li.bounds.Min.Y || x >= li.bounds.Max.X || y >= li.bounds.Max.Y {
		return color.NRGBA{}
	}
	return li.Image.At(x-li.bounds.Min.X, y-li.bounds.Min.Y)
}

// toNRGBA 把交织好的 RGBA 字节装进一张非预乘位图。
//
// 用 NRGBA 而不是 RGBA 是有理由的：PSD 存的就是直接 alpha，
// 装进预乘的 image.RGBA 会让任何一次 At() 读取都乘回 alpha，半透明边缘凭空发暗。
func toNRGBA(rgba []byte, w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	copy(img.Pix, rgba)
	return img
}
