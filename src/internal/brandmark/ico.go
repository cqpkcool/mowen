package brandmark

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
)

// ICO 编码与解码。为什么自己写：围栏要**逐字节**重算 .ico 来证明「资产就是这份代码画的」，
// 引一个第三方编码器就等于把判据交给它的版本演进 —— 升级一次，要么围栏假红，
// 要么资产和重算结果悄悄分叉。这里用到的格式片段很小，且两端（写/读）都在本包，能自证。

// ICOSizes 是 exe 文件图标带的那几档尺寸。
//
// 16/32/48 是 Windows 图标目录里的老三档（资源管理器小/中/大图标、快捷方式、任务栏）；
// 20/24 给 125%/150% 缩放，64/128 给平铺视图与高分屏，256 是「超大图标」那一档。
// 少一档不会报错，只会在对应缩放下由 shell 拿别的档**硬缩放** —— 于是 150% 的机器上
// 那枚 M 是糊的。托盘那一条路线也吃这张表（见 internal/tray/icon.go 顶上那段）：
// 它过去按 DPI 现画就是为了躲这个坑，现在档位表在这里，躲的办法换成「多档一起编」。
var ICOSizes = []int{16, 20, 24, 32, 48, 64, 128, 256}

// 256 这一档必须用 PNG 内嵌：ICO 目录里的宽高各只有 1 字节，256 要写成 0，
// 而且老 shell 对 256×256 的 BMP 条目支持不一致（Vista 起 PNG-in-ICO 才是标准做法）。
const icoPngFromSize = 128

// EncodeICO 把记号按 ICOSizes 逐档画好、编成一个 .ico 文件的完整字节。
func EncodeICO() []byte {
	return encodeICO(ICOSizes, false)
}

// EncodeICOAlert 是同一枚记号**带告警角标**的那一份，档位与 EncodeICO 逐字一致。
//
// 为什么加在 brandmark 而不是让托盘自己拼：托盘那侧只需要「换一张图」，而换图最容易出的错是
// 两份实现各自挑档、各自画 —— 于是常态来自 brandmark、告警态是另一套像素，同一个应用在同一台
// 机器上有两枚长得不像的图标。告警态共用 ICOSizes 这一份档位表，两枚图标的差别就只剩角标。
//
// 为什么按多档而不是单档编：systray 那侧最终走 LoadImage(..., LR_DEFAULTSIZE)，它取的是
// SM_CXICON（32/40/48，随 DPI 变）那一档，然后 shell 再把这张句柄缩到托盘槽位。
// 单档的话两次缩放里至少有一次是从**小于目标**的图放大；多档能让 LoadImage 一次命中原生尺寸。
func EncodeICOAlert() []byte {
	return encodeICO(ICOSizes, true)
}

func encodeICO(sizes []int, alert bool) []byte {
	images := make([][]byte, len(sizes))
	for i, size := range sizes {
		if size >= icoPngFromSize {
			images[i] = EncodePNG(Render(size, alert))
		} else {
			images[i] = encodeDIB(Render(size, alert))
		}
	}
	dirLen := 6 + 16*len(sizes) // 头 6 字节 + 每条 16 字节
	total := dirLen
	for _, im := range images {
		total += len(im)
	}
	var b bytes.Buffer
	b.Grow(total)
	// ICONDIR：保留 0、类型 1（图标）、条目数。
	_ = binary.Write(&b, binary.LittleEndian, struct {
		Reserved, Type, Count uint16
	}{0, 1, uint16(len(sizes))})
	// 数据区从**整张目录**之后开始（每条 16 字节），不是从固定头长之后 —— 少算这一项
	// 会让每条 offset 全部前移，Windows 读到的是一堆错位的数据，而文件看起来完全合法。
	off := uint32(dirLen)
	for i, size := range sizes {
		// ICONDIRENTRY：宽高各 1 字节，256 折成 0（这是格式规定，不是我们的口径）。
		var wb, hb byte = byte(size), byte(size)
		if size >= 256 {
			wb, hb = 0, 0
		}
		_ = binary.Write(&b, binary.LittleEndian, struct {
			W, H, ColorCount, Reserved uint8
			Planes, BitCount           uint16
			Len, Offset                uint32
		}{wb, hb, 0, 0, 1, 32, uint32(len(images[i])), off})
		off += uint32(len(images[i]))
	}
	for _, im := range images {
		b.Write(im)
	}
	return b.Bytes()
}

// EncodePNG 把一张图编成 PNG 字节（资产文件与 ICO 里的 PNG 条目共用这一份实现）。
func EncodePNG(img image.Image) []byte {
	var b bytes.Buffer
	// 压缩级别写死：DefaultCompression 会随 Go 版本调档，那样围栏就没法逐字节比对了。
	e := png.Encoder{CompressionLevel: png.BestCompression}
	if err := e.Encode(&b, img); err != nil {
		panic("brandmark: PNG 编码失败 " + err.Error())
	}
	return b.Bytes()
}

// encodeDIB 编一个 BMP 型图标条目：BITMAPINFOHEADER + 自下而上的 32bpp BGRA + 1bpp AND 掩码。
//
// 两个坑都只在「图标看起来不对」这一层表现，不会报错：
//   - 字节序是 B,G,R,A。按 R,G,B,A 写的结果是一枚橙红色的 M（红蓝通道换了位置）。
//   - biHeight 必须是**两倍**边长：格式规定这一段高度同时覆盖颜色位与 AND 掩码位，
//     写成一倍的话 shell 会把掩码当成图像的一部分，图标下半截变成条纹。
//
// 与 Win32 运行时那条路（tray 的 CreateDIBSection）刻意不同：那条要预乘，因为 shell
// 合成 32bpp 图标按预乘读；而 .ico 里的 BMP 条目按惯例存非预乘值 + 掩码，
// 掩码已经足够说明哪些像素是透明的。
func encodeDIB(img *image.NRGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	maskRow := ((w + 31) / 32) * 4
	pixLen := w * h * 4
	maskLen := maskRow * h

	var b bytes.Buffer
	b.Grow(40 + pixLen + maskLen)
	_ = binary.Write(&b, binary.LittleEndian, struct {
		Size                       uint32
		W, H                       int32
		Planes, BitCount           uint16
		Compression                uint32
		ImageSize                  uint32
		XPPM, YPPM, ClrUsed, ImpOr uint32
	}{
		40, int32(w), int32(2 * h), 1, 32, 0, uint32(pixLen + maskLen), 0, 0, 0, 0,
	})

	// 颜色位：自下而上（DIB 的行序约定）。
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			b.WriteByte(c.B)
			b.WriteByte(c.G)
			b.WriteByte(c.R)
			b.WriteByte(c.A)
		}
	}
	// AND 掩码：1 = 该像素透明。行内按 4 字节对齐，行序同样自下而上。
	for y := h - 1; y >= 0; y-- {
		for byteIdx := 0; byteIdx < maskRow; byteIdx++ {
			var v byte
			if byteIdx < (w+7)/8 {
				for bit := 0; bit < 8; bit++ {
					x := byteIdx*8 + bit
					if x >= w {
						break
					}
					if img.NRGBAAt(x, y).A < 128 {
						v |= 1 << uint(7-bit)
					}
				}
			}
			b.WriteByte(v)
		}
	}
	return b.Bytes()
}

// ICOEntry 是解码后的一个图标条目（围栏用它把盘上的 .ico 与现算结果对齐）。
type ICOEntry struct {
	Size int // 边长（像素）；目录里 256 记作 0，这里已还原
	PNG  bool
	Data []byte
}

// DecodeICO 拆出目录与每条目数据。任何一处不合格式都返回 error ——
// 围栏宁可拿不到结果直接失败，也不要在「条目数为 0」的空集上判通过。
func DecodeICO(data []byte) ([]ICOEntry, error) {
	if len(data) < 6 {
		return nil, errShort("文件不足 ICONDIR 长度")
	}
	if r := binary.LittleEndian.Uint16(data[0:2]); r != 0 {
		return nil, errBad("保留字段不是 0，实际 " + itoa(int(r)))
	}
	if t := binary.LittleEndian.Uint16(data[2:4]); t != 1 {
		return nil, errBad("资源类型不是 1（图标），实际 " + itoa(int(t)) + "：这是一张位图不是图标集")
	}
	n := int(binary.LittleEndian.Uint16(data[4:6]))
	if n == 0 {
		return nil, errBad("目录条目数为 0")
	}
	if len(data) < 6+16*n {
		return nil, errShort("目录声明 " + itoa(n) + " 条，但文件长度不够")
	}
	out := make([]ICOEntry, 0, n)
	for i := 0; i < n; i++ {
		p := 6 + 16*i
		w := int(data[p])
		if w == 0 {
			w = 256
		}
		h := int(data[p+1])
		if h == 0 {
			h = 256
		}
		if w != h {
			return nil, errBad("第 " + itoa(i) + " 条不是正方形：" + itoa(w) + "×" + itoa(h))
		}
		length := int(binary.LittleEndian.Uint32(data[p+8 : p+12]))
		offset := int(binary.LittleEndian.Uint32(data[p+12 : p+16]))
		if offset < 6+16*n || offset+length > len(data) || length <= 0 {
			return nil, errShort("第 " + itoa(i) + " 条的数据越界")
		}
		raw := data[offset : offset+length]
		isPNG := bytes.HasPrefix(raw, []byte("\x89PNG"))
		if !isPNG && length != 40+w*h*4+((w+31)/32)*4*h {
			return nil, errBad("第 " + itoa(i) + " 条既不是 PNG 也不是预期的 BMP 长度：" + itoa(length))
		}
		out = append(out, ICOEntry{Size: w, PNG: isPNG, Data: raw})
	}
	return out, nil
}

// ICOSizeList 返回目录里出现的尺寸（升序），供围栏比对「少没少一档」。
func ICOSizeList(data []byte) ([]int, error) {
	es, err := DecodeICO(data)
	if err != nil {
		return nil, err
	}
	sizes := make([]int, 0, len(es))
	for _, e := range es {
		sizes = append(sizes, e.Size)
	}
	for i := range sizes { // 条目顺序按惯例是「小到大」，但判据不该依赖它
		for j := i + 1; j < len(sizes); j++ {
			if sizes[j] < sizes[i] {
				sizes[i], sizes[j] = sizes[j], sizes[i]
			}
		}
	}
	return sizes, nil
}

// Image 把一个条目解回像素。
//
// 围栏刻意拿**像素**而不是字节去比现算结果：PNG 的编码字节会随 Go 版本的编码器实现变，
// 拿字节比会让一次无关的工具链升级变成一片假红；而「这一档画的就是记号这一枚」
// 才是真正的不变量。至于「.ico 与 .syso 是不是同一批」，那一格比的是字节（两边都是原样搬运）。
func (e ICOEntry) Image() (*image.NRGBA, error) {
	if e.PNG {
		im, err := png.Decode(bytes.NewReader(e.Data))
		if err != nil {
			return nil, errBad("PNG 条目解不开：" + err.Error())
		}
		return asNRGBA(im)
	}
	return decodeDIB(e.Data, e.Size)
}

// decodeDIB 读回 encodeDIB 写出的 BMP 条目（自下而上的 BGRA + 1bpp AND 掩码）。
func decodeDIB(raw []byte, size int) (*image.NRGBA, error) {
	if len(raw) < 40 {
		return nil, errShort("BMP 条目不足 BITMAPINFOHEADER 长度")
	}
	// 头里的字段偏移是写死的格式：biSize 0、biWidth 4、biHeight 8、biPlanes 12、biBitCount 14。
	if h := int(binary.LittleEndian.Uint32(raw[8:12])); h != 2*size {
		return nil, errBad("BMP 条目声明的高度是 " + itoa(h) + "，应为边长的两倍（颜色位 + 掩码位）")
	}
	if bc := binary.LittleEndian.Uint16(raw[14:16]); bc != 32 {
		return nil, errBad("BMP 条目不是 32bpp，实际 " + itoa(int(bc)))
	}
	pixLen := size * size * 4
	if len(raw) < 40+pixLen {
		return nil, errShort("BMP 条目的数据长度不够放下 " + itoa(size) + "×" + itoa(size) + " 像素")
	}
	pix := raw[40 : 40+pixLen]
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		row := pix[(size-1-y)*size*4:] // DIB 是自下而上的行序
		for x := 0; x < size; x++ {
			i := x * 4
			img.SetNRGBA(x, y, color.NRGBA{R: row[i+2], G: row[i+1], B: row[i+0], A: row[i+3]})
		}
	}
	return img, nil
}

func asNRGBA(im image.Image) (*image.NRGBA, error) {
	if n, ok := im.(*image.NRGBA); ok {
		return n, nil
	}
	b := im.Bounds()
	if b.Dx() != b.Dy() {
		return nil, errBad("图标条目不是正方形")
	}
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, a := im.At(b.Min.X+x, b.Min.Y+y).RGBA()
			out.SetNRGBA(x, y, color.NRGBA{R: byte(r >> 8), G: byte(g >> 8), B: byte(bl >> 8), A: byte(a >> 8)})
		}
	}
	return out, nil
}

// 下面两个 helper 让错误信息里能出现数字而不用引 fmt（本包其余部分保持零依赖格式化的样子）。

type icoError string

func (e icoError) Error() string { return "brandmark/ico: " + string(e) }

func errShort(s string) error { return icoError(s + "（文件被截断？）") }
func errBad(s string) error   { return icoError(s) }

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
