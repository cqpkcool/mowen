// PSD/PSB 的字节发射器：大端写、四种通道压缩、以及按规范排布的各段。
//
// 口径全部对着 scratch/psedit/notes/psd-writer.md（从 photocraft crates/psd 逐字节提取，
// file:line 都在笔记里）。这里只写笔记 §13 点名的「最小可移植写入子集」，
// 每条跳过的都在 §12 SKIP LIST 里列着原因，本文件在对应位置留了注释。
//
// 全局字节序是大端；长度字段的口径散落在多处，写之前先记住这几条最容易踩的：
//   - header 里 height 写在 width 之前（构造时却是 width 在前）。
//   - 图层计数是符号翻转不是 ±1：合成图带 alpha 时写负数。
//   - 颜色模式段长度恒为 4 字节，PSB 也是。
//   - 图层记录的 extra-data / mask / blending-range 三个长度字段恒为 4 字节，PSB 也是。
//   - PSB 只把 PSB_LONG_KEYS 那 21 个键的长度改成 8 字节。
//   - 合成图数据没有长度字段：u16 压缩码之后一路到文件尾。
package impl

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// 规范常量。
const (
	psdSignature = "8BPS"

	versionPSD uint16 = 1
	versionPSB uint16 = 2

	colorModeBitmap  uint16 = 0
	colorModeGray    uint16 = 1
	colorModeIndexed uint16 = 2
	colorModeRGB     uint16 = 3
	colorModeCMYK    uint16 = 4

	// 规范允许的最大边长。PSD 另有 30000 的上限（见 pickVersion）。
	maxDimensionPSB = 300000
	maxDimensionPSD = 30000

	// maxLayers 图层记录条数上限：计数字段是 i16。
	maxLayers = 32767

	// 通道 id。-1 透明、-2 用户遮罩、-3 真实用户遮罩。
	chTransparency = -1
	chUserMask     = -2
	chRealUserMask = -3
)

// 通道压缩码。
const (
	compRaw           uint16 = 0
	compRLE           uint16 = 1
	compZip           uint16 = 2
	compZipPrediction uint16 = 3
)

// 图像资源 id。
const (
	resResolutionInfo uint16 = 1005
	resICCProfile     uint16 = 1039
	resVersionInfo    uint16 = 1057
)

// psbLongKeys 这些键在 PSB 里用 8 字节长度字段（规范 13 枚 + 现实观察到的 8 枚）。
var psbLongKeys = map[string]bool{
	"LMsk": true, "Lr16": true, "Lr32": true, "Layr": true, "Mt16": true, "Mt32": true,
	"Mtrn": true, "Alph": true, "FMsk": true, "lnk2": true, "FEid": true, "FXid": true,
	"PxSD": true, "lnk3": true, "lnkE": true, "pths": true, "extd": true, "extn": true,
	"FELS": true, "cinf": true, "artd": true,
}

// writer 大端字节累加器，带「先占位后回填」的长度字段。
type writer struct {
	buf bytes.Buffer
}

// putLen 写一个长度字段：long 为真时 8 字节，否则 4 字节。
// 32 位长度溢出是硬错（规范在这一格没有别的出路，只有换 PSB）。
func (w *writer) putLen(v uint64, long bool) error {
	if long {
		binary.Write(&w.buf, binary.BigEndian, v)
		return nil
	}
	if v > 0xFFFFFFFF {
		return spi.TooLarge("某一段长 %d 字节，超出 32 位长度字段的上限，请改用 PSB", v)
	}
	binary.Write(&w.buf, binary.BigEndian, uint32(v))
	return nil
}

// beginLen 占住一个长度字段的位置，返回它的偏移；endLen 回填。
//
// 口径：长度字段只覆盖它自己之后的载荷，不含自身宽度——
// 也就是「先写 4/8 字节零，记住位置，稍后按 (当前长度 - 位置 - 字段宽度) 回填」。
func (w *writer) beginLen(long bool) int {
	at := w.buf.Len()
	n := 4
	if long {
		n = 8
	}
	w.buf.Write(make([]byte, n))
	return at
}

func (w *writer) endLen(at int, long bool) error {
	hdr := 4
	if long {
		hdr = 8
	}
	n := uint64(w.buf.Len() - at - hdr)
	if long {
		binary.BigEndian.PutUint64(w.buf.Bytes()[at:at+8], n)
		return nil
	}
	if n > 0xFFFFFFFF {
		return spi.TooLarge("某一段长 %d 字节，超出 32 位长度字段的上限，请改用 PSB", n)
	}
	binary.BigEndian.PutUint32(w.buf.Bytes()[at:at+4], uint32(n))
	return nil
}

func (w *writer) u8(v uint8)   { w.buf.WriteByte(v) }
func (w *writer) u16(v uint16) { binary.Write(&w.buf, binary.BigEndian, v) }
func (w *writer) i16(v int16)  { w.u16(uint16(v)) }
func (w *writer) u32(v uint32) { binary.Write(&w.buf, binary.BigEndian, v) }
func (w *writer) i32(v int32)  { w.u32(uint32(v)) }
func (w *writer) put(b []byte) { w.buf.Write(b) }

func (w *writer) len() int { return w.buf.Len() }

// writePascal 写 Pascal 串（首字节长度）并补齐到 align 的倍数，总长 ceil((1+n)/align)*align。
// 超过 255 字节截断——规范那一格就是 u8。
//
// 补齐按「串自身的 1+n」算，不是按缓冲区的当前位置算：后者在前一段留下奇数偏移时会多补，
// 多出来的零会把下一段（标注块）的签名顶走，于是读侧一块都认不出，整层退回 Pascal 旧名。
func writePascal(w *writer, name []byte, align int) {
	n := len(name)
	if n > 255 {
		n = 255
	}
	w.u8(uint8(n))
	w.put(name[:n])
	if align <= 1 {
		return
	}
	total := 1 + n
	for i := 0; i < (align-total%align)%align; i++ {
		w.u8(0)
	}
}

// legacyName 图层名进 Pascal 旧名时的转写：非 ASCII 与控制字符一律落成 ?。
// Photoshop 自己就是这么写的（旧名那格是 MacRoman 的残余），中文名靠 luni 块活着。
func legacyName(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r < 128 && r >= 0x20 {
			out = append(out, byte(r))
		} else {
			out = append(out, '?')
		}
		if len(out) == 255 {
			break
		}
	}
	return out
}

// ─────────────────────────────────────────────────── 通道压缩

// planeLayout 一段平面数据的形状。
type planeLayout struct {
	planes int
	width  int
	height int
	depth  int
	psb    bool
}

func (l planeLayout) rowBytes() int {
	if l.depth == 1 {
		return (l.width + 7) / 8
	}
	return l.width * (l.depth / 8)
}

func (l planeLayout) rows() int { return l.planes * l.height }

func (l planeLayout) countSize() int {
	if l.psb {
		return 4
	}
	return 2
}

func (l planeLayout) totalBytes() (int64, error) {
	if l.planes < 0 || l.width < 0 || l.height < 0 || l.depth < 0 {
		return 0, spi.Corrupt("平面形状是负数：%d×%dx%d", l.planes, l.width, l.height)
	}
	rows := int64(l.planes) * int64(l.height)
	if l.planes > 0 && rows/int64(l.planes) != int64(l.height) {
		return 0, spi.TooLarge("行数溢出：%d×%d", l.planes, l.height)
	}
	rb := int64(l.rowBytes())
	if rb > 0 && rows > maxDecodedBytes/int64(rb) {
		return 0, spi.TooLarge("解码后的字节数溢出：%d 行 × %d 字节", rows, rb)
	}
	total := rows * rb
	if total > maxDecodedBytes {
		return 0, spi.TooLarge("解码后的通道数据 %d 字节超过 %d 字节的预算", total, maxDecodedBytes)
	}
	return total, nil
}

// maxDecodedBytes 单次编解码的字节预算，与读侧同一枚（8 GiB）。
const maxDecodedBytes int64 = 8 << 30

// encodePlanes 把一段平面数据编成通道载荷（不含 2 字节压缩码，那一字节在记录里声明）。
func encodePlanes(compression uint16, decoded []byte, l planeLayout) ([]byte, error) {
	total, err := l.totalBytes()
	if err != nil {
		return nil, err
	}
	if int64(len(decoded)) != total {
		return nil, spi.Corrupt("通道缓冲 %d 字节，按形状需要 %d 字节", len(decoded), total)
	}
	switch compression {
	case compRaw:
		out := make([]byte, len(decoded))
		copy(out, decoded)
		return out, nil
	case compRLE:
		return encodeRLE(decoded, l)
	case compZip:
		return zipCompress(decoded)
	case compZipPrediction:
		v := make([]byte, len(decoded))
		copy(v, decoded)
		if err := predict(v, l); err != nil {
			return nil, err
		}
		return zipCompress(v)
	default:
		return nil, spi.Corrupt("不支持的压缩方式 %d", compression)
	}
}

// encodeRLE 逐行 PackBits。前面先放一张「每行编码后字节数」表，PSD 每格 2 字节、PSB 4 字节。
//
// 这是真正的两遍结构：表在数据之前，而表里每格的值要等那一行编完才知道。
// 所以先把所有行编出来，再拼表与数据。
func encodeRLE(decoded []byte, l planeLayout) ([]byte, error) {
	rows := l.rows()
	rb := l.rowBytes()
	cs := l.countSize()
	enc := make([]byte, 0, len(decoded))
	counts := make([]int, rows)
	for row := 0; row < rows; row++ {
		start := len(enc)
		packBitsEncode(decoded[row*rb:(row+1)*rb], &enc)
		counts[row] = len(enc) - start
	}
	out := make([]byte, 0, rows*cs+len(enc))
	var cell [4]byte
	for _, n := range counts {
		if cs == 2 {
			if n > 0xFFFF {
				return nil, spi.TooLarge("RLE 某行编码后 %d 字节，超出单行计数上限，请改用 PSB", n)
			}
			binary.BigEndian.PutUint16(cell[:2], uint16(n))
		} else {
			binary.BigEndian.PutUint32(cell[:4], uint32(n))
		}
		out = append(out, cell[:cs]...)
	}
	out = append(out, enc...)
	return out, nil
}

// packBitsEncode 一行 PackBits 编码。头字节：游程是 1-run（当 i8 看），字面量是 len-1。
// 不发 -128（no-op）：那东西只是浪费一字节，没有读者靠它表达信息。
func packBitsEncode(src []byte, out *[]byte) {
	n := len(src)
	i := 0
	for i < n {
		// 从 i 开始的同值游程长度。
		run := 1
		for i+run < n && run < 128 && src[i+run] == src[i] {
			run++
		}
		if run >= 2 {
			*out = append(*out, byte(1-run), src[i])
			i += run
			continue
		}
		// 字面量：一直扩到「出现长度 >= 3 的游程」或满 128 字节为止。
		start := i
		length := 0
		for i < n && length < 128 {
			if i+2 < n && src[i] == src[i+1] && src[i] == src[i+2] {
				break
			}
			i++
			length++
		}
		*out = append(*out, byte(length-1))
		*out = append(*out, src[start:start+length]...)
	}
}

// zipCompress zlib（不是 gzip / raw deflate）压一段平面数据。
func zipCompress(data []byte) ([]byte, error) {
	var b bytes.Buffer
	zw := zlib.NewWriter(&b)
	if _, err := zw.Write(data); err != nil {
		return nil, spi.Corrupt("zlib 压缩失败：%v", err)
	}
	if err := zw.Close(); err != nil {
		return nil, spi.Corrupt("zlib 收尾失败：%v", err)
	}
	return b.Bytes(), nil
}

// predict 逐行水平差分：8 位按字节差、16 位按大端 u16 差。
// 与读侧 unpredict 严格互逆；32 位那支（字节平面重排）不在本档。
func predict(buf []byte, l planeLayout) error {
	rb := l.rowBytes()
	if rb == 0 {
		return nil
	}
	w := l.width
	for row := 0; row+rb <= len(buf); row += rb {
		r := buf[row : row+rb]
		switch l.depth {
		case 1, 8:
			for i := len(r) - 1; i >= 1; i-- {
				r[i] -= r[i-1]
			}
		case 16:
			for i := w - 1; i >= 1; i-- {
				cur := binary.BigEndian.Uint16(r[2*i : 2*i+2])
				prev := binary.BigEndian.Uint16(r[2*i-2 : 2*i-1])
				binary.BigEndian.PutUint16(r[2*i:2*i+2], cur-prev)
			}
		default:
			return spi.Corrupt("位深 %d 没有对应的预测编码（32 位需要字节平面重排，不在本档）", l.depth)
		}
	}
	return nil
}

// ─────────────────────────────────────────────────── 标注块

// block 一段标注块（8BIM/8B64 + 4 字节键 + 长度 + 数据）。
// data 里已经含好该块自己的内部补齐。
type block struct {
	signature string
	key       string
	data      []byte
	// padLen 显式补齐长度。-1 表示按 data 长度与对齐算默认值。
	padLen int
}

func newBlock(key string, data []byte) block {
	return block{signature: "8BIM", key: key, data: data, padLen: -1}
}

func (b block) usesLong(psb bool) bool { return psb && psbLongKeys[b.key] }

// encodedLen 这块在盘上占多少字节（长度字段 + 数据 + 补齐）。
func (b block) encodedLen(psb bool, align int) int {
	l := 4
	if b.usesLong(psb) {
		l = 8
	}
	return 8 + l + len(b.data) + b.padding(align)
}

func (b block) padding(align int) int {
	if b.padLen >= 0 {
		return b.padLen
	}
	if align <= 1 {
		return 0
	}
	return (align - len(b.data)%align) % align
}
func (b block) write(w *writer, psb bool, align int) error {
	w.put([]byte(b.signature))
	w.put([]byte(b.key))
	if err := w.putLen(uint64(len(b.data)), b.usesLong(psb)); err != nil {
		return err
	}
	w.put(b.data)
	for i := 0; i < b.padding(align); i++ {
		w.u8(0)
	}
	return nil
}

func writeBlocks(w *writer, blocks []block, psb bool, align int) error {
	for _, b := range blocks {
		if err := b.write(w, psb, align); err != nil {
			return err
		}
	}
	return nil
}

// unicodeNameBlock luni 块：u32 码元数 + UTF-16BE 码元（无 NUL 终止符），
// 数据末尾补零到 4 的倍数（补在长度字段之内）。
func unicodeNameBlock(name string) block {
	units := utf16Units(name)
	d := make([]byte, 0, 4+len(units)*2)
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], uint32(len(units)))
	d = append(d, c[:]...)
	for _, u := range units {
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], u)
		d = append(d, b[:]...)
	}
	for len(d)%4 != 0 {
		d = append(d, 0)
	}
	return newBlock("luni", d)
}

// layerIDBlock lyid 块：4 字节图层 id。
func layerIDBlock(id uint32) block {
	d := make([]byte, 4)
	binary.BigEndian.PutUint32(d, id)
	return newBlock("lyid", d)
}

// sectionDividerBlock lsct 块。blendKey 非空时补 8BIM + 混合键（分组记录才带）。
func sectionDividerBlock(kind uint32, blendKey string) block {
	d := make([]byte, 0, 12)
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], kind)
	d = append(d, c[:]...)
	if blendKey != "" {
		d = append(d, []byte("8BIM")...)
		d = append(d, []byte(blendKey)...)
	}
	return newBlock("lsct", d)
}

// 分组类型（lsct 的四字节载荷）。
const (
	sectOther           uint32 = 0
	sectOpenFolder      uint32 = 1
	sectClosedFolder    uint32 = 2
	sectBoundingDivider uint32 = 3
)

// flagBlock 一枚单字节标志块（iOpa 填充不透明度等）：1 字节值 + 3 枚显式零。
func flagBlock(key string, v byte) block {
	return newBlock(key, []byte{v, 0, 0, 0})
}

func utf16Units(s string) []uint16 {
	out := make([]uint16, 0, len(s))
	for _, r := range s {
		if r <= 0xFFFF {
			out = append(out, uint16(r))
			continue
		}
		r -= 0x10000
		out = append(out, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
	}
	return out
}

// utf16Decode utf16Units 的逆运算。非法代理对用替换符兜住——
// 文件里的坏码元不该让整次编辑崩掉，但也不该悄悄变成别的字。
func utf16Decode(units []uint16) []rune {
	return utf16.Decode(units)
}

// decodeLegacy Pascal 旧名的解码：合法 UTF-8 时直接用，否则按 Latin-1 逐字节展开
// （老文件里的 é 存成 0xE9，整串当 UTF-8 解会得到一串替换字符）。
func decodeLegacy(b []byte) string {
	s := string(b)
	if utf8.ValidString(s) {
		return strings.TrimRight(s, "\x00")
	}
	var sb strings.Builder
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	return strings.TrimRight(sb.String(), "\x00")
}

// ─────────────────────────────────────────────────── 混合模式键表

// blendModeKeys 可读名 → 4 字节存储键。表是写侧的唯一出处。
//
// 五个键带尾随空格（"mul " "div " "hue " "sat " "lum "），Exclusion 的键是 "smud" 而不是 "excl"——
// 这两处是规范里的历史遗留，写错 Photoshop 就认不出这个模式。
var blendModeKeys = map[string]string{
	"pass-through":  "pass",
	"normal":        "norm",
	"dissolve":      "diss",
	"darken":        "dark",
	"multiply":      "mul ",
	"color burn":    "idiv",
	"linear burn":   "lbrn",
	"darker color":  "dkCl",
	"lighten":       "lite",
	"screen":        "scrn",
	"color dodge":   "div ",
	"linear dodge":  "lddg",
	"lighter color": "lgCl",
	"overlay":       "over",
	"soft light":    "sLit",
	"hard light":    "hLit",
	"vivid light":   "vLit",
	"linear light":  "lLit",
	"pin light":     "pLit",
	"hard mix":      "hMix",
	"difference":    "diff",
	"exclusion":     "smud",
	"subtract":      "fsub",
	"divide":        "fdiv",
	"hue":           "hue ",
	"saturation":    "sat ",
	"color":         "colr",
	"luminosity":    "lum ",
}

// blendKeyFor 查存储键。不认识的模式不静默落到 normal——
// 那会把一整层的合成结果算错，而调用方看不出任何异常。返回 ok=false 让调用方决定怎么办。
func blendKeyFor(name string) (string, bool) {
	if name == "" {
		return "norm", true
	}
	if k, ok := blendModeKeys[name]; ok {
		return k, true
	}
	// 已经写成 4 字节存储键的原样放行（保真搬运时图层上就是这个形态）。
	if len(name) == 4 {
		return name, true
	}
	return "", false
}

// blendNameFor 存储键 → 可读名。与读侧 imgproc 的 blendModeNames 逐名对齐。
var blendKeyNames = func() map[string]string {
	m := make(map[string]string, len(blendModeKeys))
	for name, k := range blendModeKeys {
		m[k] = name
	}
	return m
}()

func blendNameFor(key string) string {
	if name, ok := blendKeyNames[key]; ok {
		return name
	}
	return key
}

func colorModeName(m uint16) string {
	switch m {
	case colorModeBitmap:
		return "bitmap"
	case colorModeGray:
		return "grayscale"
	case colorModeIndexed:
		return "indexed"
	case colorModeRGB:
		return "RGB"
	case colorModeCMYK:
		return "CMYK"
	}
	return fmt.Sprintf("mode(%d)", m)
}
