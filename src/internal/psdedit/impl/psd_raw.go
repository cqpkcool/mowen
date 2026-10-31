// 保真读写：读入一份已有的 PSD/PSB，在字节层保留全部原始内容，
// 只改本次编辑真正要动的那几个字段，其余原样写回。
//
// 为什么不在 imgproc 那边做：读侧的解析器（psd_parse.go）把块解成结构体，
// 未知块的原始字节没有出口；而「保真搬运」要的恰恰是那些字节原样穿过。
// 所以这里按同一套口径另写一份保真解析器——口径一致（读出来的东西一样），
// 但多带一件东西：每一段没被建模的字节都留着。
//
// 依赖方向：spi ← impl ← psdedit，本文件只允许标准库。
package impl

import (
	"encoding/binary"
	"image"

	imgspi "github.com/mowen/mowen-go/src/internal/imgproc/spi"
	"github.com/mowen/mowen-go/src/internal/psdedit/spi"
)

// rawDoc 一份按保真口径读入的 PSD。字段与 psdDocument 同构，另有几处
// 「原样带过」的段（颜色模式数据、图像资源段、合成图）。
type rawDoc struct {
	version   uint16
	channels  uint16
	width     uint32
	height    uint32
	depth     uint16
	colorMode uint16

	// colorModeData 原样带过（索引模式的调色板、32 位的 HDR toning 都在这）。
	colorModeData []byte
	// resourcesBytes 整段图像资源的原始字节（含每条资源自己的 Pascal 名与补齐）。
	resourcesBytes []byte

	mergedAlpha bool
	layers      []layerRecord
	// layersInGlobalBlock 图层信息住在 Lr16/Lr32/Layr 全局块里（16/32 位文件常见）。
	layersInGlobalBlock bool
	// layerBlockKey 承载图层信息的那个块的键。
	layerBlockKey string
	// globalLayerMask 全局图层蒙版信息，原样带过。
	globalLayerMask []byte
	// globalBlocks 除承载图层信息那个之外的全局块，原样带过。
	globalBlocks []block

	imageCompression uint16
	imageData        []byte
	// hasMergedResource 文件里是否带资源 1057（合成图真伪标志）。
	hasMergedResource bool
}

// rawReader 大端游标，越界即错。
type rawReader struct {
	b []byte
	p int
}

func (r *rawReader) rem() int { return len(r.b) - r.p }
func (r *rawReader) take(n int) ([]byte, error) {
	if n < 0 || r.rem() < n {
		return nil, corrupt("文件在第 %d 字节处被截断，还需要 %d 字节", r.p, n-r.rem())
	}
	v := r.b[r.p : r.p+n]
	r.p += n
	return v, nil
}
func (r *rawReader) skipN(n int) error { _, err := r.take(n); return err }
func (r *rawReader) u8() (uint8, error) {
	b, err := r.take(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}
func (r *rawReader) u16() (uint16, error) {
	b, err := r.take(2)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b), nil
}
func (r *rawReader) i16() (int16, error) { v, err := r.u16(); return int16(v), err }
func (r *rawReader) u32() (uint32, error) {
	b, err := r.take(4)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(b), nil
}
func (r *rawReader) i32() (int32, error) { v, err := r.u32(); return int32(v), err }
func (r *rawReader) u64() (uint64, error) {
	b, err := r.take(8)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(b), nil
}
func (r *rawReader) lenField(psb bool) (uint64, error) {
	if psb {
		return r.u64()
	}
	v, err := r.u32()
	return uint64(v), err
}
func (r *rawReader) rest() []byte {
	v := r.b[r.p:]
	r.p = len(r.b)
	return v
}

func corrupt(format string, args ...any) error {
	return imgspi.Corrupt(format, args...)
}

// pascal 读一枚 Pascal 串并跳过补齐（与读侧 pascalString 同口径）。
func (r *rawReader) pascal(align int) ([]byte, error) {
	n, err := r.u8()
	if err != nil {
		return nil, err
	}
	b, err := r.take(int(n))
	if err != nil {
		return nil, err
	}
	pad := (align - (1+int(n))%align) % align
	if err := r.skipN(pad); err != nil {
		return nil, err
	}
	return b, nil
}

// parseRaw 按保真口径解析一份 PSD/PSB。
func parseRaw(data []byte) (*rawDoc, error) {
	r := &rawReader{b: data}
	d := &rawDoc{}
	sig, err := r.take(4)
	if err != nil {
		return nil, err
	}
	if string(sig) != psdSignature {
		return nil, corrupt("不是 PSD/PSB 文件：签名是 %q，应为 %q", string(sig), psdSignature)
	}
	if d.version, err = r.u16(); err != nil {
		return nil, err
	}
	if d.version != versionPSD && d.version != versionPSB {
		return nil, corrupt("不支持的文档版本 %d（只认 1=PSD、2=PSB）", d.version)
	}
	if err = r.skipN(6); err != nil { // reserved
		return nil, err
	}
	if d.channels, err = r.u16(); err != nil {
		return nil, err
	}
	if d.height, err = r.u32(); err != nil {
		return nil, err
	}
	if d.width, err = r.u32(); err != nil {
		return nil, err
	}
	if d.depth, err = r.u16(); err != nil {
		return nil, err
	}
	if d.colorMode, err = r.u16(); err != nil {
		return nil, err
	}
	psb := d.version == versionPSB

	cmdLen, err := r.u32() // 颜色模式段长度恒为 4 字节
	if err != nil {
		return nil, err
	}
	if d.colorModeData, err = r.take(int(cmdLen)); err != nil {
		return nil, err
	}

	resLen, err := r.u32() // 资源段长度恒为 4 字节
	if err != nil {
		return nil, err
	}
	if d.resourcesBytes, err = r.take(int(resLen)); err != nil {
		return nil, err
	}
	d.hasMergedResource = resourcesHave(d.resourcesBytes, resVersionInfo)

	lmLen, err := r.lenField(psb) // 图层与遮罩段：PSD 4 字节 / PSB 8 字节
	if err != nil {
		return nil, err
	}
	section, err := r.take(int(lmLen))
	if err != nil {
		return nil, err
	}
	if err := d.parseLayerAndMask(section); err != nil {
		return nil, err
	}

	if d.imageCompression, err = r.u16(); err != nil {
		return nil, err
	}
	d.imageData = r.rest()
	return d, nil
}

// parseLayerAndMask 图层与遮罩段。段内顺序：layer-info → 全局蒙版 → 全局标注块。
func (d *rawDoc) parseLayerAndMask(section []byte) error {
	if len(section) == 0 {
		return nil
	}
	psb := d.version == versionPSB
	s := &rawReader{b: section}
	liLen, err := s.lenField(psb)
	if err != nil {
		return err
	}
	if liLen > 0 {
		body, err := s.take(int(liLen))
		if err != nil {
			return err
		}
		if err := d.parseLayerInfo(body); err != nil {
			return err
		}
	}
	if s.rem() < 4 {
		return nil
	}
	maskLen, err := s.u32() // 全局蒙版长度恒为 4 字节
	if err != nil {
		return err
	}
	if d.globalLayerMask, err = s.take(int(maskLen)); err != nil {
		return err
	}
	blocks, err := parseRawBlocks(s, psb, 4)
	if err != nil {
		return err
	}
	for _, b := range blocks {
		if b.key == "Lr16" || b.key == "Lr32" || b.key == "Layr" {
			d.layersInGlobalBlock = true
			d.layerBlockKey = b.key
			// 图层信息住在全局块里：那一块要替换成改后的内容，其余原样带过。
			if err := d.parseLayerInfo(b.data); err != nil {
				return err
			}
			continue
		}
		d.globalBlocks = append(d.globalBlocks, b)
	}
	return nil
}

// parseLayerInfo 图层信息体：计数 → 全部记录 → 全部通道数据。
func (d *rawDoc) parseLayerInfo(body []byte) error {
	r := &rawReader{b: body}
	count, err := r.i16()
	if err != nil {
		return err
	}
	d.mergedAlpha = count < 0
	n := int(count)
	if n < 0 {
		n = -n
	}
	if n > maxLayers {
		return corrupt("图层 %d 条，超过 i16 计数字段的上限 %d", n, maxLayers)
	}
	psb := d.version == versionPSB
	layers := make([]layerRecord, 0, n)
	lens := make([][]int, 0, n)
	for i := 0; i < n; i++ {
		rec, l, err := d.parseLayerRecord(r, psb)
		if err != nil {
			return err
		}
		layers = append(layers, rec)
		lens = append(lens, l)
	}
	// 通道数据在所有记录之后，顺序是图层优先、通道其次。
	for i := range layers {
		for j := range layers[i].channels {
			declared := lens[i][j]
			ch := &layers[i].channels[j]
			if declared == 0 {
				ch.present = false
				continue
			}
			if declared < 2 {
				return corrupt("通道数据长度为 1，压缩字段都不够")
			}
			code, err := r.u16()
			if err != nil {
				return err
			}
			payload, err := r.take(declared - 2)
			if err != nil {
				return err
			}
			ch.present = true
			ch.compression = code
			ch.data = append([]byte(nil), payload...)
		}
	}
	d.layers = layers
	return nil
}

// parseLayerRecord 一条图层记录。块与遮罩原始字节都留着。
func (d *rawDoc) parseLayerRecord(r *rawReader, psb bool) (layerRecord, []int, error) {
	var l layerRecord
	var err error
	if l.top, err = r.i32(); err != nil {
		return l, nil, err
	}
	if l.left, err = r.i32(); err != nil {
		return l, nil, err
	}
	if l.bottom, err = r.i32(); err != nil {
		return l, nil, err
	}
	if l.right, err = r.i32(); err != nil {
		return l, nil, err
	}
	nch, err := r.u16()
	if err != nil {
		return l, nil, err
	}
	lens := make([]int, nch)
	l.channels = make([]channelData, 0, nch)
	for i := 0; i < int(nch); i++ {
		id, err := r.i16()
		if err != nil {
			return l, nil, err
		}
		declared, err := r.lenField(psb)
		if err != nil {
			return l, nil, err
		}
		l.channels = append(l.channels, channelData{id: id})
		lens[i] = int(declared)
	}
	sig, err := r.take(4)
	if err != nil {
		return l, nil, err
	}
	key, err := r.take(4)
	if err != nil {
		return l, nil, err
	}
	// 混合签名允许 8BIM 与 8B64 两种，都原样带过。
	l.blendSignature = string(sig)
	l.blendKey = string(key)
	if l.opacity, err = r.u8(); err != nil {
		return l, nil, err
	}
	if l.clipping, err = r.u8(); err != nil {
		return l, nil, err
	}
	if l.flags, err = r.u8(); err != nil {
		return l, nil, err
	}
	if _, err = r.u8(); err != nil { // filler
		return l, nil, err
	}
	extraLen, err := r.u32() // extra-data 长度恒为 4 字节
	if err != nil {
		return l, nil, err
	}
	x, err := r.take(int(extraLen))
	if err != nil {
		return l, nil, err
	}
	e := &rawReader{b: x}
	maskLen, err := e.u32() // mask 长度恒为 4 字节
	if err != nil {
		return l, nil, err
	}
	if l.maskData, err = e.take(int(maskLen)); err != nil {
		return l, nil, err
	}
	brLen, err := e.u32() // blending-range 长度恒为 4 字节
	if err != nil {
		return l, nil, err
	}
	if l.blendingRanges, err = e.take(int(brLen)); err != nil {
		return l, nil, err
	}
	name, err := e.pascal(4)
	if err != nil {
		return l, nil, err
	}
	l.pascalName = append([]byte(nil), name...)
	blocks, err := parseRawBlocks(e, psb, 2)
	if err != nil {
		return l, nil, err
	}
	l.blocks = blocks
	return l, lens, nil
}

// parseRawBlocks 读标注块。每块记住自己后面的补齐长度，写回时原样补上——
// 写侧若按默认对齐重算，某些文件的块会被顶偏。
func parseRawBlocks(r *rawReader, psb bool, align int) ([]block, error) {
	var out []block
	for {
		rest := r.b[r.p:]
		if len(rest) < 12 || !knownBlockSig(rest[:4]) {
			return out, nil
		}
		sig, err := r.take(4)
		if err != nil {
			return out, err
		}
		key, err := r.take(4)
		if err != nil {
			return out, err
		}
		b := block{signature: string(sig), key: string(key)}
		long := psb && psbLongKeys[string(key)]
		size, err := r.lenField(long)
		if err != nil {
			return out, err
		}
		payload, err := r.take(int(size))
		if err != nil {
			return out, err
		}
		b.data = append([]byte(nil), payload...)
		// 补齐：先按默认对齐算，再看后面是不是紧跟一个已知签名（那是判据）。
		def := 0
		if align > 1 {
			def = (align - int(size)%align) % align
		}
		consumed := 0
		for consumed <= def && consumed <= r.rem() {
			cand := r.b[r.p+consumed:]
			if len(cand) >= 4 && knownBlockSig(cand[:4]) {
				break
			}
			consumed++
		}
		if consumed > r.rem() {
			consumed = r.rem()
		}
		// 整段都是零才认作补齐；非零说明那是下一段的开头。
		allZero := true
		for _, c := range r.b[r.p : r.p+consumed] {
			if c != 0 {
				allZero = false
				break
			}
		}
		if !allZero {
			consumed = 0
		}
		if consumed > def {
			consumed = def
		}
		if err := r.skipN(consumed); err != nil {
			return out, err
		}
		b.padLen = consumed
		out = append(out, b)
	}
}

func knownBlockSig(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	return string(b[:4]) == "8BIM" || string(b[:4]) == "8B64"
}

// resourcesHave 图像资源段里有没有某枚 id（用于问 1057 在不在）。
func resourcesHave(res []byte, id uint16) bool {
	r := &rawReader{b: res}
	for r.rem() >= 12 {
		sig, err := r.take(4)
		if err != nil {
			return false
		}
		if !knownResourceSig(string(sig)) {
			return false
		}
		got, err := r.u16()
		if err != nil {
			return false
		}
		if _, err := r.pascal(2); err != nil {
			return false
		}
		size, err := r.u32()
		if err != nil {
			return false
		}
		if got == id {
			return true
		}
		if err := r.skipN(int(size)); err != nil {
			return false
		}
		if size%2 == 1 {
			if err := r.skipN(1); err != nil {
				return false
			}
		}
	}
	return false
}

// mergedFlagTrue 资源 1057 的 has-real-merged-data 位。
func mergedFlagTrue(res []byte) bool {
	r := &rawReader{b: res}
	for r.rem() >= 12 {
		sig, err := r.take(4)
		if err != nil {
			return false
		}
		if !knownResourceSig(string(sig)) {
			return false
		}
		id, err := r.u16()
		if err != nil {
			return false
		}
		if _, err := r.pascal(2); err != nil {
			return false
		}
		size, err := r.u32()
		if err != nil {
			return false
		}
		payload, err := r.take(int(size))
		if err != nil {
			return false
		}
		if id == resVersionInfo && len(payload) >= 5 {
			return payload[4] != 0
		}
		if size%2 == 1 {
			_ = r.skipN(1)
		}
	}
	return false
}

func knownResourceSig(sig string) bool {
	switch sig {
	case "8BIM", "MeSa", "AgHg", "PHUT", "DCSR", "Manb", "Alfc", "8B64":
		return true
	}
	return false
}

// replaceVersionInfo 改写资源 1057 的 has-real-merged-data 标志。
//
// 这是「合成图是旧的」在文件里的正式声明：Photoshop 打开后会自己重算。
// 合成图算不出来时必须把它写成 0，否则用户看到的图与屏幕不一致却查不出原因
// （imgproc 的 hasRealMergedData 注释里点名过这个根因）。
func replaceVersionInfo(res []byte, hasReal bool) []byte {
	out := append([]byte(nil), res...)
	r := &rawReader{b: out}
	for r.rem() >= 12 {
		start := r.p
		sig, err := r.take(4)
		if err != nil {
			return out
		}
		if !knownResourceSig(string(sig)) {
			return out
		}
		idPos := r.p
		id, err := r.u16()
		if err != nil {
			return out
		}
		if _, err := r.pascal(2); err != nil {
			return out
		}
		size, err := r.u32()
		if err != nil {
			return out
		}
		payloadAt := r.p
		if id == resVersionInfo && size >= 5 {
			if hasReal {
				out[payloadAt+4] = 1
			} else {
				out[payloadAt+4] = 0
			}
			_ = idPos
			_ = start
			return out
		}
		if err := r.skipN(int(size)); err != nil {
			return out
		}
		if size%2 == 1 {
			if err := r.skipN(1); err != nil {
				return out
			}
		}
	}
	return out
}

// setResource 新增或替换一枚图像资源（保住其余资源的原始字节）。
func setResource(res []byte, r2 resource) []byte {
	idb := make([]byte, 2)
	binary.BigEndian.PutUint16(idb, r2.id)
	// 先看段里有没有同 id 的：有就原地换掉，没有就追加。
	scan := &rawReader{b: res}
	var spans [][2]int
	for scan.rem() >= 12 {
		sig, err := scan.take(4)
		if err != nil {
			break
		}
		if !knownResourceSig(string(sig)) {
			break
		}
		id, err := scan.u16()
		if err != nil {
			break
		}
		if _, err := scan.pascal(2); err != nil {
			break
		}
		size, err := scan.u32()
		if err != nil {
			break
		}
		payloadAt := scan.p
		if err := scan.skipN(int(size)); err != nil {
			break
		}
		end := scan.p
		if size%2 == 1 {
			if err := scan.skipN(1); err != nil {
				break
			}
			end = scan.p
		}
		if id == r2.id {
			// 换掉这条（含它自己的补齐字节）。
			next := append([]byte(nil), res[:payloadAt-8]...)
			next = append(next, encodeResource(r2)...)
			next = append(next, res[end:]...)
			return next
		}
		spans = append(spans, [2]int{payloadAt - 8, end})
	}
	_ = spans
	out := append([]byte(nil), res...)
	return append(out, encodeResource(r2)...)
}

func encodeResource(r2 resource) []byte {
	w := &writer{}
	sig := r2.signature
	if sig == "" {
		sig = "8BIM"
	}
	w.put([]byte(sig))
	w.u16(r2.id)
	writePascal(w, r2.name, 2)
	w.u32(uint32(len(r2.data)))
	w.put(r2.data)
	if len(r2.data)%2 == 1 {
		w.u8(0)
	}
	return w.buf.Bytes()
}

// layerKind 该记录在文件里的角色（读 lsct/lsdk，没有就是普通图层）。
func layerKind(l *layerRecord) spi.Kind {
	for _, b := range l.blocks {
		if b.key != "lsct" && b.key != "lsdk" {
			continue
		}
		if len(b.data) < 4 {
			return spi.KindLayer
		}
		switch binary.BigEndian.Uint32(b.data[0:4]) {
		case sectOpenFolder:
			return spi.KindGroupOpen
		case sectClosedFolder:
			return spi.KindGroupClosed
		case sectBoundingDivider:
			return spi.KindDivider
		}
		return spi.KindLayer
	}
	return spi.KindLayer
}

// layerName 该记录的名字：优先 luni 的 Unicode 名，退到 Pascal 旧名。
func layerName(l *layerRecord) string {
	for _, b := range l.blocks {
		if b.key != "luni" || len(b.data) < 4 {
			continue
		}
		n := int(binary.BigEndian.Uint32(b.data[0:4]))
		if n < 0 || 4+n*2 > len(b.data) {
			continue
		}
		units := make([]uint16, 0, n)
		for i := 0; i < n; i++ {
			units = append(units, binary.BigEndian.Uint16(b.data[4+i*2:6+i*2]))
		}
		for len(units) > 0 && units[len(units)-1] == 0 {
			units = units[:len(units)-1]
		}
		return string(utf16Decode(units))
	}
	return decodeLegacy(l.pascalName)
}

// setLayerName 改记录的名字：重写 luni 块（有就换、没有就插在块区最前），
// Pascal 旧名同步转写（非 ASCII 落成 ?，那是那一格的规矩）。
func setLayerName(l *layerRecord, name string) {
	nb := unicodeNameBlock(name)
	replaced := false
	for i := range l.blocks {
		if l.blocks[i].key == "luni" {
			l.blocks[i] = nb
			replaced = true
			break
		}
	}
	if !replaced {
		l.blocks = append([]block{nb}, l.blocks...)
	}
	l.pascalName = legacyName(name)
	l.legacyNameStr = name
}

// visible 该记录是否可见（标志位 1）。
func visible(l *layerRecord) bool { return l.flags&0x02 == 0 }

// rectOf 记录的矩形。
func rectOf(l *layerRecord) image.Rectangle {
	return image.Rect(int(l.left), int(l.top), int(l.right), int(l.bottom))
}
