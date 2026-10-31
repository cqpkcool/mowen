// PSD 文档模型与文件装配：把一份内存文档排成规范要求的字节流。
//
// 口径对着 scratch/psedit/notes/psd-writer.md 的 §0（顶层写入顺序）与 §4/§5（段与图层记录）。
// 装配顺序固定为：header → 颜色模式段 → 图像资源段 → 图层与遮罩段 → 合成图数据。
package impl

import (
	"encoding/binary"
	"image"
	"sort"
	"strconv"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// channelData 一条通道数据：id + 压缩码 + 载荷（载荷不含那 2 字节压缩码）。
type channelData struct {
	id          int16
	compression uint16
	data        []byte
	// present 为假时长度字段写 0，数据区不占字节（空图层走这条）。
	present bool
}

// storedLen 记录里声明的字节数：含那 2 字节压缩码。
func (c channelData) storedLen() int {
	if !c.present {
		return 0
	}
	return 2 + len(c.data)
}

// layerRecord 一条图层记录。
type layerRecord struct {
	top, left, bottom, right int32
	channels                 []channelData
	// blendSignature 混合签名，规范写 8BIM、保真搬运时也可能读到 8B64。
	blendSignature string
	blendKey       string
	opacity        uint8
	clipping       uint8
	flags          uint8
	maskData       []byte
	blendingRanges []byte
	legacyNameStr  string
	blocks         []block
	// pascalName 为 nil 时用 legacyNameStr 的 ASCII 化结果（保真搬运时按原样回写）。
	pascalName []byte
}

// rect 图层矩形的宽高；负矩形按空处理，不猜绝对值。
func (l *layerRecord) size() (int, int) {
	w := int64(l.right) - int64(l.left)
	h := int64(l.bottom) - int64(l.top)
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	return int(w), int(h)
}

// blendSignatureOrDefault 混合签名：保真搬运时原样回写，新建时用规范的 8BIM。
func (l *layerRecord) blendSignatureOrDefault() string {
	if l.blendSignature == "" {
		return "8BIM"
	}
	return l.blendSignature
}

// resource 一段图像资源。
type resource struct {
	signature string
	id        uint16
	name      []byte
	data      []byte
}

// psdDocument 一份待写的 PSD。
type psdDocument struct {
	version   uint16
	channels  uint16
	width     uint32
	height    uint32
	depth     uint16
	colorMode uint16

	colorModeData []byte
	resources     []resource

	mergedAlpha bool
	layers      []layerRecord
	// globalLayerMask 全局图层蒙版信息（builder 恒为空，写 4 个零字节）。
	globalLayerMask []byte
	// globalBlocks 全局标注块（16/32 位文件把图层信息塞在这类块里）。
	globalBlocks []block
	// layerInfoAbsent 整个图层段写成「只有长度字段的零」。
	layerInfoAbsent bool

	imageCompression uint16
	imageData        []byte
}

func (d *psdDocument) isPSB() bool { return d.version == versionPSB }

// pickVersion 按尺寸与显式指定选版本：任一边超过 PSD 的 30000 上限就只能上 PSB。
func pickVersion(force int, width, height int) (uint16, error) {
	switch uint16(force) {
	case versionPSD:
		if width > maxDimensionPSD || height > maxDimensionPSD {
			return 0, spi.TooLarge("%dx%d 超出 PSD 的 30000 像素边长上限，请改用 PSB", width, height)
		}
		return versionPSD, nil
	case versionPSB:
		return versionPSB, nil
	}
	if width > maxDimensionPSD || height > maxDimensionPSD {
		return versionPSB, nil
	}
	return versionPSD, nil
}

// toBytes 排成完整字节流。返回的错误都带 spi's 哨兵。
func (d *psdDocument) toBytes() ([]byte, error) {
	w := &writer{}
	if err := d.writeHeader(w); err != nil {
		return nil, err
	}
	// 颜色模式段：长度恒为 4 字节（PSB 也是），本档恒为空载荷。
	if err := w.putLen(uint64(len(d.colorModeData)), false); err != nil {
		return nil, err
	}
	w.put(d.colorModeData)
	if err := d.writeResources(w); err != nil {
		return nil, err
	}
	if err := d.writeLayerAndMask(w); err != nil {
		return nil, err
	}
	// 合成图：u16 压缩码 + 数据，一路到文件尾，没有长度字段。
	w.u16(d.imageCompression)
	w.put(d.imageData)
	return w.buf.Bytes(), nil
}

// writeLayerInfo 图层信息体：先全部记录，再全部通道数据（两遍），末尾补到偶数。
//
// 图层计数是符号翻转不是 ±1：合成图带 alpha 时写负数，含义是
// 「合成结果第一个多余通道是它的透明度」。
func writeLayerInfo(layers []layerRecord, version uint16, mergedAlpha bool, w *writer) error {
	psb := version == versionPSB
	if len(layers) > maxLayers {
		return spi.TooLarge("图层 %d 条，超过 i16 计数字段的上限 %d", len(layers), maxLayers)
	}
	n := len(layers)
	if mergedAlpha {
		w.i16(int16(-n))
	} else {
		w.i16(int16(n))
	}
	for i := range layers {
		if err := layers[i].write(w, psb); err != nil {
			return err
		}
	}
	for i := range layers {
		for _, c := range layers[i].channels {
			if !c.present {
				continue
			}
			w.u16(c.compression)
			w.put(c.data)
		}
	}
	if w.len()%2 == 1 {
		w.u8(0)
	}
	return nil
}

// writeHeader 26 字节文件头。注意 height 写在 width 之前，而构造时参数顺序是 width 在前。
func (d *psdDocument) writeHeader(w *writer) error {
	if d.channels == 0 || d.channels > 56 {
		return spi.Corrupt("通道数 %d 不在 1..=56 之内", d.channels)
	}
	if d.width == 0 || d.height == 0 {
		return spi.Corrupt("图像尺寸 %dx%d 至少要是 1x1", d.width, d.height)
	}
	maxDim := uint32(maxDimensionPSB)
	if !d.isPSB() {
		maxDim = maxDimensionPSD
	}
	if d.width > maxDim || d.height > maxDim {
		return spi.TooLarge("%dx%d 超出边长上限 %d", d.width, d.height, maxDim)
	}
	w.put([]byte(psdSignature))
	w.u16(d.version)
	w.put(make([]byte, 6)) // reserved
	w.u16(d.channels)
	w.u32(d.height)
	w.u32(d.width)
	w.u16(d.depth)
	w.u16(d.colorMode)
	return nil
}

// writeResources 图像资源段：4 字节总长（回填），随后逐条资源。
func (d *psdDocument) writeResources(w *writer) error {
	at := w.beginLen(false)
	for _, r := range d.resources {
		sig := r.signature
		if sig == "" {
			sig = "8BIM"
		}
		w.put([]byte(sig))
		w.u16(r.id)
		writePascal(w, r.name, 2)
		if err := w.putLen(uint64(len(r.data)), false); err != nil {
			return err
		}
		w.put(r.data)
		// 奇数长度后面补一个零字节。
		if len(r.data)%2 == 1 {
			w.u8(0)
		}
	}
	return w.endLen(at, false)
}

// writeLayerAndMask 图层与遮罩段。总长与 layer-info 长在 PSB 里是 8 字节，
// 全局蒙版长度恒为 4 字节。
func (d *psdDocument) writeLayerAndMask(w *writer) error {
	psb := d.isPSB()
	at := w.beginLen(psb)
	if !d.layerInfoAbsent && len(d.layers) > 0 {
		liAt := w.beginLen(psb)
		body := &writer{}
		if err := writeLayerInfo(d.layers, d.version, d.mergedAlpha, body); err != nil {
			return err
		}
		w.put(body.buf.Bytes())
		if err := w.endLen(liAt, psb); err != nil {
			return err
		}
	} else if !d.layerInfoAbsent {
		// layer info 在场但没有图层：正文是 2 字节零。
		w.u16(0)
	}
	// 全局图层蒙版信息：有图层时写长度（恒 4 字节）+ 载荷，没有就不写这一格。
	if len(d.layers) > 0 || len(d.globalBlocks) > 0 || len(d.globalLayerMask) > 0 {
		if err := w.putLen(uint64(len(d.globalLayerMask)), false); err != nil {
			return err
		}
		w.put(d.globalLayerMask)
	}
	if err := writeBlocks(w, d.globalBlocks, psb, 4); err != nil {
		return err
	}
	return w.endLen(at, psb)
}

// write 一条图层记录。extra-data / mask / blending-range 三个长度字段恒为 4 字节。
func (l *layerRecord) write(w *writer, psb bool) error {
	w.i32(l.top)
	w.i32(l.left)
	w.i32(l.bottom)
	w.i32(l.right)
	w.u16(uint16(len(l.channels)))
	for _, c := range l.channels {
		w.i16(c.id)
		// 声明的长度含 2 字节压缩码，而载荷写在两遍之后的第二遍里——
		// 所以模型必须全部编码完才能进记录区。
		if err := w.putLen(uint64(c.storedLen()), psb); err != nil {
			return err
		}
	}
	w.put([]byte(l.blendSignatureOrDefault()))
	w.put([]byte(l.blendKey))
	w.u8(l.opacity)
	w.u8(l.clipping)
	w.u8(l.flags)
	w.u8(0) // filler
	extraAt := w.beginLen(false)
	maskAt := w.beginLen(false)
	w.put(l.maskData)
	if err := w.endLen(maskAt, false); err != nil {
		return err
	}
	if err := w.putLen(uint64(len(l.blendingRanges)), false); err != nil {
		return err
	}
	w.put(l.blendingRanges)
	name := l.pascalName
	if name == nil {
		name = legacyName(l.legacyNameStr)
	}
	writePascal(w, name, 4)
	if err := writeBlocks(w, l.blocks, psb, 2); err != nil {
		return err
	}
	return w.endLen(extraAt, false)
}

// ─────────────────────────────────────────────────── 资源与图层记录的构造

// versionInfoResource 资源 1057。hasRealMergedData=false 是在说「合成图是旧的，
// Photoshop 打开后会自己重算」——合成图算不出来时必须如实这么写。
func versionInfoResource(hasRealMerged bool) resource {
	d := make([]byte, 0, 87)
	var c4 [4]byte
	binary.BigEndian.PutUint32(c4[:], 1) // version
	d = append(d, c4[:]...)
	if hasRealMerged {
		d = append(d, 1)
	} else {
		d = append(d, 0)
	}
	d = appendUnicodeString(d, "Adobe Photoshop")
	d = appendUnicodeString(d, "Adobe Photoshop 2026")
	binary.BigEndian.PutUint32(c4[:], 1) // file version
	d = append(d, c4[:]...)
	return resource{id: resVersionInfo, data: d}
}

// resolutionResource 资源 1005：16.16 定点分辨率，单位统一取 1（每英寸像素）。
func resolutionResource(dpi float64) resource {
	fixed := uint32(dpi * 65536.0)
	if dpi <= 0 {
		fixed = 0
	}
	d := make([]byte, 16)
	binary.BigEndian.PutUint32(d[0:4], fixed)
	binary.BigEndian.PutUint16(d[4:6], 1)
	binary.BigEndian.PutUint16(d[6:8], 1)
	binary.BigEndian.PutUint32(d[8:12], fixed)
	binary.BigEndian.PutUint16(d[12:14], 1)
	binary.BigEndian.PutUint16(d[14:16], 1)
	return resource{id: resResolutionInfo, data: d}
}

func appendUnicodeString(dst []byte, s string) []byte {
	units := utf16Units(s)
	var c4 [4]byte
	binary.BigEndian.PutUint32(c4[:], uint32(len(units)))
	dst = append(dst, c4[:]...)
	for _, u := range units {
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], u)
		dst = append(dst, b[:]...)
	}
	return dst
}

// blendingRangesFull 完整的 Blend If 区间：合成图 + 每个颜色通道各一段 0..255。
// 通道数传的是颜色通道数，所以 RGB 得 4 段共 32 字节。
func blendingRangesFull(colorChannels int) []byte {
	d := make([]byte, 0, (colorChannels+1)*8)
	for i := 0; i <= colorChannels; i++ {
		d = append(d, 0, 0, 255, 255, 0, 0, 255, 255)
	}
	return d
}

// maskRecord20 简单遮罩记录，恰好 20 字节：矩形 16 + 默认色 1 + 标志 1 + 尾部 2。
// 「有密度/羽化」的 36 字节长形式在 SKIP LIST 里，本档不写。
func maskRecord20(rect image.Rectangle, defaultColor, flags uint8) []byte {
	d := make([]byte, 0, 20)
	var c4 [4]byte
	binary.BigEndian.PutUint32(c4[:], uint32(int32(rect.Min.Y)))
	d = append(d, c4[:]...)
	binary.BigEndian.PutUint32(c4[:], uint32(int32(rect.Min.X)))
	d = append(d, c4[:]...)
	binary.BigEndian.PutUint32(c4[:], uint32(int32(rect.Max.Y)))
	d = append(d, c4[:]...)
	binary.BigEndian.PutUint32(c4[:], uint32(int32(rect.Max.X)))
	d = append(d, c4[:]...)
	d = append(d, defaultColor, flags, 0, 0)
	return d
}

// layerFlags 隐藏位的组装。位 1 是「隐藏」，位 0 是透明保护（本档不设）。
func layerFlags(visible bool) uint8 {
	if visible {
		return 0
	}
	return 0x02
}

// sortChannelsLocked 把通道按规范顺序排：-1 透明最先，0..颜色通道随后，负 id 的遮罩最后。
// 只在负 id 里再按 id 升序，保证同一份输入每次都产出同一串字节。
func sortChannelsLocked(ch []channelData) {
	rank := func(c channelData) int {
		switch {
		case c.id == chTransparency:
			return 0
		case c.id >= 0:
			return 1
		case c.id == chUserMask:
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(ch, func(i, j int) bool {
		ri, rj := rank(ch[i]), rank(ch[j])
		if ri != rj {
			return ri < rj
		}
		return ch[i].id < ch[j].id
	})
}

// itoa 十进制，报告里报尺寸用。
func itoa(v int) string { return strconv.Itoa(v) }
