// 测试夹具用的最小 PSD/PSB 写侧。
//
// 它不是产品能力：本包对外只读（psdCodec.Encode 一律 ErrUnsupportedCap）。
// 这份写侧只活在 _test.go 里，用来造出「Photoshop 真会写成这样」的字节，
// 而不是让读侧对着自己随手编的形状自证。
package impl

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"math"
	"testing"
	"unicode/utf16"
)

type fxBlock struct {
	key  string
	data []byte
}

// fxChannel 一条通道数据。plane 是未压缩的平面字节，w/h 为 0 时按图层矩形算。
type fxChannel struct {
	id          int16
	compression uint16
	plane       []byte
	w, h        int
	// absent 写长度 0：这一层没有这段数据（空图层的常见形状）。
	absent bool
}

type fxLayer struct {
	top, left, bottom, right int32
	channels                 []fxChannel
	blend                    string
	opacity                  uint8
	clipping                 uint8
	flags                    uint8
	mask                     []byte
	name                     string
	// noLuni 只写 Pascal 旧名：读侧该退到 legacy 名（老文件的形状）。
	noLuni bool
	blocks []fxBlock
}

func (l fxLayer) size() (int, int) {
	return int(l.right - l.left), int(l.bottom - l.top)
}

type fxResource struct {
	id   uint16
	name string
	data []byte
}

type fxDoc struct {
	version       uint16
	mode          uint16
	depth         uint16
	channels      uint16
	width, height uint32

	colorModeData []byte
	resources     []fxResource

	// layers 与 layerInfoPresent 合起来决定图层段写什么：
	// present=false 时 layer info 长度写 0（＝文件里没有图层信息块）。
	layers           []fxLayer
	layerInfoPresent bool
	// mergedAlpha 图层计数写成负数：合成图多出来的那一格是 alpha。
	mergedAlpha bool
	// layerInfoBroken 计数说 3 条却只写 1 条记录：图层块坏了，文件仍应可用。
	layerInfoBroken bool
	// layerInfoInGlobal 图层信息不住在本段，住在尾部的 Layr/Lr16/Lr32 全局块里。
	layerInfoInGlobal bool

	mergedCompression uint16
	mergedPlanes      [][]byte
}

func (d fxDoc) psb() bool { return d.version == psdVersionPSB }

func (d fxDoc) bytes(tb testing.TB) []byte {
	tb.Helper()
	out := new(bytes.Buffer)
	out.WriteString(psdSignature)
	write16(out, d.version)
	out.Write(make([]byte, 6))
	write16(out, d.channels)
	write32(out, d.height)
	write32(out, d.width)
	write16(out, d.depth)
	write16(out, d.mode)

	write32(out, uint32(len(d.colorModeData)))
	out.Write(d.colorModeData)

	res := new(bytes.Buffer)
	for _, r := range d.resources {
		res.WriteString("8BIM")
		write16(res, r.id)
		writePascal(res, []byte(r.name), 2)
		write32(res, uint32(len(r.data)))
		res.Write(r.data)
		if len(r.data)%2 == 1 {
			res.WriteByte(0)
		}
	}
	write32(out, uint32(res.Len()))
	out.Write(res.Bytes())

	section := new(bytes.Buffer)
	li := d.layerInfoBytes()
	if d.layerInfoPresent && !d.layerInfoInGlobal {
		writeLen(section, d.psb(), uint64(len(li)))
		section.Write(li)
	} else {
		writeLen(section, d.psb(), 0)
	}
	write32(section, 0) // 全局遮罩：夹具不用
	writeBlocks(section, d.globalBlocks(), 4, d.psb())
	writeLen(out, d.psb(), uint64(section.Len()))
	out.Write(section.Bytes())

	write16(out, d.mergedCompression)
	out.Write(encodePlanes(d.mergedPlanes, d.mergedCompression, int(d.width), int(d.height), int(d.depth), d.psb()))
	return out.Bytes()
}

// globalBlocks 图层信息住在全局块时的那一枚 Layr/Lr16/Lr32。
func (d fxDoc) globalBlocks() []fxBlock {
	if !d.layerInfoInGlobal {
		return nil
	}
	key := "Layr"
	switch d.depth {
	case 16:
		key = "Lr16"
	case 32:
		key = "Lr32"
	}
	return []fxBlock{{key: key, data: d.layerInfoBytes()}}
}

// layerInfoBytes 图层信息体：计数 + 逐条记录（记录之间没有长度前缀，一条接一条排开）+
// 随后按记录顺序排开的通道数据，整段补齐到偶数字节。
func (d fxDoc) layerInfoBytes() []byte {
	if !d.layerInfoPresent {
		return nil
	}
	body := new(bytes.Buffer)
	if d.layerInfoBroken {
		// 计数说有 1 层，记录里却写着超出上限的通道数：整块读不动，但文件仍要按「只有合成图」打开。
		// 挑这个形状是因为它失败得确定——半条记录可能被后面的通道字节凑成合法记录，那就测不到退化。
		write16(body, 1)
		body.Write(make([]byte, 16)) // 矩形
		write16(body, psdMaxLayerChannels+1)
		return padTo(body.Bytes(), 2)
	}
	count := len(d.layers)
	if d.mergedAlpha {
		count = -count
	}
	write16(body, uint16(int16(count)))
	var blobs [][]byte
	for _, l := range d.layers {
		body.Write(d.layerRecord(l))
		blobs = append(blobs, d.channelData(l))
	}
	for _, b := range blobs {
		body.Write(b)
	}
	return padTo(body.Bytes(), 2)
}

func (d fxDoc) layerRecord(l fxLayer) []byte {
	rec := new(bytes.Buffer)
	write32(rec, uint32(l.top))
	write32(rec, uint32(l.left))
	write32(rec, uint32(l.bottom))
	write32(rec, uint32(l.right))
	write16(rec, uint16(len(l.channels)))
	for _, ch := range l.channels {
		write16(rec, uint16(ch.id))
		if ch.absent {
			writeLen(rec, d.psb(), 0)
			continue
		}
		writeLen(rec, d.psb(), uint64(2+len(d.encodeChannel(l, ch))))
	}
	rec.WriteString("8BIM")
	blend := l.blend
	if blend == "" {
		blend = "norm"
	}
	rec.WriteString(blend)
	rec.WriteByte(l.opacity)
	rec.WriteByte(l.clipping)
	rec.WriteByte(l.flags)
	rec.WriteByte(0) // filler

	extra := new(bytes.Buffer)
	write32(extra, uint32(len(l.mask)))
	extra.Write(l.mask)
	write32(extra, 8) // Blend If：全区间
	write32(extra, 0)
	write32(extra, 0)
	writePascal(extra, []byte(l.name), 4)
	var blocks []fxBlock
	if l.name != "" && !l.noLuni {
		blocks = append(blocks, fxBlock{key: "luni", data: unicodeNameBytes(l.name)})
	}
	blocks = append(blocks, l.blocks...)
	writeBlocks(extra, blocks, 4, d.psb())

	write32(rec, uint32(extra.Len()))
	rec.Write(extra.Bytes())
	return rec.Bytes()
}

// channelData 第二段里排开的通道数据，每段前带 2 字节压缩字段。
func (d fxDoc) channelData(l fxLayer) []byte {
	out := new(bytes.Buffer)
	for _, ch := range l.channels {
		if ch.absent {
			continue
		}
		write16(out, ch.compression)
		out.Write(d.encodeChannel(l, ch))
	}
	return out.Bytes()
}

// encodeChannel 遮罩通道按遮罩自己那张矩形编码，其余按图层矩形（读侧的判据相同）。
func (d fxDoc) encodeChannel(l fxLayer, ch fxChannel) []byte {
	w, h := l.size()
	if ch.w > 0 && ch.h > 0 {
		w, h = ch.w, ch.h
	}
	layout := planeLayout{planes: 1, width: w, height: h, depth: int(d.depth), psb: d.psb()}
	return encodePlane(ch.plane, ch.compression, layout)
}

func unicodeNameBytes(name string) []byte {
	units := utf16.Encode([]rune(name))
	out := make([]byte, 4+len(units)*2)
	binary.BigEndian.PutUint32(out[0:4], uint32(len(units)))
	for i, u := range units {
		binary.BigEndian.PutUint16(out[4+i*2:6+i*2], u)
	}
	return out
}

// f32Bytes 大端 f32 序列：像素层与去蒙版用例的输入。
func f32Bytes(vals ...float32) []byte {
	out := make([]byte, 4*len(vals))
	for i, v := range vals {
		binary.BigEndian.PutUint32(out[4*i:4*i+4], math.Float32bits(v))
	}
	return out
}

// writeBlocks 标注块：PSB 里只有规范点名的那 21 枚键用 8 字节长度，其余仍是 4 字节。
// 写侧必须照着读侧的那张表来，否则读回来的第一个字节就是错的。
func writeBlocks(out *bytes.Buffer, blocks []fxBlock, align int, psb bool) {
	for _, b := range blocks {
		padded := padTo(b.data, align)
		out.WriteString("8BIM")
		out.WriteString(b.key)
		writeLen(out, psb && psbLongKeys[b.key], uint64(len(padded)))
		out.Write(padded)
	}
}

func padTo(b []byte, align int) []byte {
	n := (align - len(b)%align) % align
	if n == 0 {
		return b
	}
	out := make([]byte, len(b)+n)
	copy(out, b)
	return out
}

func writePascal(out *bytes.Buffer, s []byte, align int) {
	if len(s) > 255 {
		s = s[:255]
	}
	out.WriteByte(uint8(len(s)))
	out.Write(s)
	if pad := (align - (1+len(s))%align) % align; pad > 0 {
		out.Write(make([]byte, pad))
	}
}

func write16(out *bytes.Buffer, v uint16) {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	out.Write(b[:])
}

func write32(out *bytes.Buffer, v uint32) {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	out.Write(b[:])
}

func writeLen(out *bytes.Buffer, psb bool, v uint64) {
	if psb {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], v)
		out.Write(b[:])
		return
	}
	write32(out, uint32(v))
}

// encodePlane 把一段拼接好的平面字节按文件里那枚压缩方式编码。
func encodePlane(concat []byte, compression uint16, l planeLayout) []byte {
	switch compression {
	case compressionZip:
		return zlibBytes(concat)
	case compressionZipPrediction:
		return zlibBytes(predictPlane(concat, l))
	case compressionRLE:
		return rleEncode(concat, l)
	default:
		return concat
	}
}

func encodePlanes(planes [][]byte, compression uint16, width, height, depth int, psb bool) []byte {
	var concat []byte
	for _, p := range planes {
		concat = append(concat, p...)
	}
	l := planeLayout{planes: len(planes), width: width, height: height, depth: depth, psb: psb}
	return encodePlane(concat, compression, l)
}

func zlibBytes(b []byte) []byte {
	out := new(bytes.Buffer)
	w := zlib.NewWriter(out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

// rleEncode 逐行 PackBits，只用字面量包：合法编码，且让读侧的解包分支被真走到。
func rleEncode(buf []byte, l planeLayout) []byte {
	rb := l.rowBytes()
	rows := l.planes * l.height
	counts := make([]int, 0, rows)
	body := new(bytes.Buffer)
	for row := 0; row < rows; row++ {
		r := buf[row*rb : (row+1)*rb]
		head := new(bytes.Buffer)
		for i := 0; i < len(r); {
			n := len(r) - i
			if n > 128 {
				n = 128
			}
			head.WriteByte(byte(n - 1))
			head.Write(r[i : i+n])
			i += n
		}
		counts = append(counts, head.Len())
		body.Write(head.Bytes())
	}
	out := new(bytes.Buffer)
	for _, c := range counts {
		if l.psb {
			write32(out, uint32(c))
			continue
		}
		write16(out, uint16(c))
	}
	out.Write(body.Bytes())
	return out.Bytes()
}

// predictPlane 编码侧的水平差分，是 unpredict 的逆运算。
func predictPlane(buf []byte, l planeLayout) []byte {
	rb := l.rowBytes()
	out := make([]byte, len(buf))
	copy(out, buf)
	if rb == 0 { // 零宽平面没有行可差分，row 步进为 0 会把循环钉死
		return out
	}
	scratch := make([]byte, rb)
	for row := 0; row+rb <= len(out); row += rb {
		r := out[row : row+rb]
		switch l.depth {
		case 32:
			copy(scratch, r)
			for i := 0; i < l.width; i++ {
				for k := 0; k < 4; k++ {
					scratch[k*l.width+i] = r[4*i+k]
				}
			}
			copy(r, scratch)
			for i := len(r) - 1; i > 0; i-- {
				r[i] -= r[i-1]
			}
		case 16:
			for i := len(r)/2 - 1; i > 0; i-- {
				cur := uint16(r[2*i])<<8 | uint16(r[2*i+1])
				prev := uint16(r[2*i-2])<<8 | uint16(r[2*i-1])
				v := cur - prev
				r[2*i] = byte(v >> 8)
				r[2*i+1] = byte(v)
			}
		default:
			for i := len(r) - 1; i > 0; i-- {
				r[i] -= r[i-1]
			}
		}
	}
	return out
}
