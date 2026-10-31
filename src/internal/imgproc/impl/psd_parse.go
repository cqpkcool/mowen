// PSD/PSB 的分段解析：头部 → 颜色模式数据 → 图像资源 → 图层与遮罩段 → 合成图像数据。
//
// 所有读取都走带边界的 psdReader：文件说「后面还有 4GB」时先问盘上有没有，
// 而不是先建缓冲再 panic。这一条是本包唯一的截断判据出处。
package impl

import (
	"encoding/binary"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// psdReader 大端、越界即错的字节游标。
type psdReader struct {
	data []byte
	pos  int
}

func newPSDReader(b []byte) *psdReader { return &psdReader{data: b} }

func (r *psdReader) remaining() int { return len(r.data) - r.pos }

func (r *psdReader) eof(at int, need int) error {
	return spi.Corrupt("PSD 在第 %d 字节处被截断，还需要 %d 字节", at, need)
}

func (r *psdReader) need(n int) error {
	if n < 0 {
		return spi.Corrupt("PSD 声明了负数长度 %d", n)
	}
	if r.remaining() < n {
		return r.eof(r.pos, n-r.remaining())
	}
	return nil
}

// take 原子地推进游标；越界回 ErrCorrupt 而不是 panic。
func (r *psdReader) take(n int) ([]byte, error) {
	if err := r.need(n); err != nil {
		return nil, err
	}
	b := r.data[r.pos : r.pos+n]
	r.pos += n
	return b, nil
}

func (r *psdReader) u8() (uint8, error) {
	b, err := r.take(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

func (r *psdReader) u16() (uint16, error) {
	b, err := r.take(2)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b), nil
}

func (r *psdReader) i16() (int16, error) {
	v, err := r.u16()
	return int16(v), err
}

func (r *psdReader) u32() (uint32, error) {
	b, err := r.take(4)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(b), nil
}

func (r *psdReader) i32() (int32, error) {
	v, err := r.u32()
	return int32(v), err
}

func (r *psdReader) u64() (uint64, error) {
	b, err := r.take(8)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(b), nil
}

// lenField 读一段长度字段：PSD 用 4 字节，PSB 的大段落用 8 字节。
func (r *psdReader) lenField(psb bool) (uint64, error) {
	if psb {
		return r.u64()
	}
	v, err := r.u32()
	return uint64(v), err
}

// takeN 按声明长度取一段；上限按盘上剩余量卡，声明得比剩下的多就是截断。
func (r *psdReader) takeN(n uint64) ([]byte, error) {
	if n > uint64(r.remaining()) {
		return nil, r.eof(r.pos, int(n-uint64(r.remaining())))
	}
	return r.take(int(n))
}

// sub 切出一个子游标（不复制）。
func (r *psdReader) sub(n uint64) (*psdReader, error) {
	b, err := r.takeN(n)
	if err != nil {
		return nil, err
	}
	return &psdReader{data: b}, nil
}

func (r *psdReader) rest() []byte {
	b := r.data[r.pos:]
	r.pos = len(r.data)
	return b
}

// checkCount 在进入 N 个条目的循环之前，先确认剩下的字节够每个条目至少 minItem 字节。
// 没有这一步，一个声明了 65535 条图层的 200 字节文件会在循环里第一遍就撞越界，
// 而报出来的错看着像「文件坏了」，其实是要素数在撒谎。
func (r *psdReader) checkCount(count uint64, minItem int) error {
	need := count * uint64(minItem)
	if count > 0 && need/count != uint64(minItem) {
		return spi.TooLarge("PSD 声明的条目数 %d 溢出", count)
	}
	if need > uint64(r.remaining()) {
		return r.eof(r.pos, int(need-uint64(r.remaining())))
	}
	return nil
}

// parsePSD 解析一份 PSD/PSB。返回的 psdFile 保留原始字节引用，不复制像素。
func parsePSD(data []byte) (*psdFile, error) {
	r := newPSDReader(data)
	f := &psdFile{}
	if err := readPSDHeader(r, f); err != nil {
		return nil, err
	}
	psb := f.isPSB()

	cmdLen, err := r.u32()
	if err != nil {
		return nil, err
	}
	f.colorModeData, err = r.takeN(uint64(cmdLen))
	if err != nil {
		return nil, err
	}

	if err := readPSDResources(r, f); err != nil {
		return nil, err
	}

	lmLen, err := r.lenField(psb)
	if err != nil {
		return nil, err
	}
	section, err := r.sub(lmLen)
	if err != nil {
		return nil, err
	}
	if err := readLayerAndMask(section, f); err != nil {
		return nil, err
	}

	compression, err := r.u16()
	if err != nil {
		return nil, err
	}
	f.imageCompression = compression
	f.imageData = r.rest()
	return f, nil
}

func readPSDHeader(r *psdReader, f *psdFile) error {
	sig, err := r.take(4)
	if err != nil {
		return err
	}
	if string(sig) != psdSignature {
		return spi.Corrupt("不是 PSD/PSB 文件：签名是 %q，应为 %q", string(sig), psdSignature)
	}
	if f.version, err = r.u16(); err != nil {
		return err
	}
	if f.version != psdVersionPSD && f.version != psdVersionPSB {
		return spi.Corrupt("不支持的文档版本 %d（只认 1=PSD、2=PSB）", f.version)
	}
	if _, err = r.take(6); err != nil { // reserved
		return err
	}
	if f.channels, err = r.u16(); err != nil {
		return err
	}
	h, err := r.u32()
	if err != nil {
		return err
	}
	f.height = h
	if f.width, err = r.u32(); err != nil {
		return err
	}
	if f.depth, err = r.u16(); err != nil {
		return err
	}
	if f.colorMode, err = r.u16(); err != nil {
		return err
	}
	return validatePSDHeader(f)
}

// validatePSDHeader 规范约束加安全闸，全在分配像素之前。
func validatePSDHeader(f *psdFile) error {
	if f.channels == 0 || f.channels > psdMaxChannels {
		return spi.Corrupt("通道数 %d 不在 1..=56 之内", f.channels)
	}
	if f.width == 0 || f.height == 0 {
		return spi.Corrupt("图像尺寸 %dx%d 至少要是 1x1", f.width, f.height)
	}
	maxDim := uint32(psbMaxDimension)
	if !f.isPSB() {
		maxDim = psdMaxDimension
	}
	if f.width > maxDim || f.height > maxDim {
		return spi.TooLarge("%dx%d 超出 %s 的边长上限 %d", f.width, f.height, formatName(f), maxDim)
	}
	switch f.depth {
	case 1, 8, 16, 32:
	default:
		return spi.Corrupt("不支持的位深 %d（只认 1/8/16/32）", f.depth)
	}
	return nil
}

func formatName(f *psdFile) string {
	if f.isPSB() {
		return "PSB"
	}
	return "PSD"
}

// readPSDResources 图像资源段：长度 u32，随后一串资源块。
func readPSDResources(r *psdReader, f *psdFile) error {
	total, err := r.u32()
	if err != nil {
		return err
	}
	s, err := r.sub(uint64(total))
	if err != nil {
		return err
	}
	for s.remaining() > 0 {
		// 尾部偶有多余补齐字节：认不出签名就整段当补齐停掉，而不是判文件坏了。
		if s.remaining() < 12 {
			break
		}
		sig, err := s.take(4)
		if err != nil {
			return err
		}
		if !isKnownResourceSig(string(sig)) {
			if _, err := s.take(s.remaining()); err != nil { //nolint:errcheck // 已经决定停止解析
				return err
			}
			break
		}
		id, err := s.u16()
		if err != nil {
			return err
		}
		name, err := s.pascalString(2)
		if err != nil {
			return err
		}
		size, err := s.u32()
		if err != nil {
			return err
		}
		payload, err := s.takeN(uint64(size))
		if err != nil {
			return err
		}
		if size%2 == 1 { // 奇数长度后面有一个补齐字节
			if _, err := s.take(1); err != nil {
				return err
			}
		}
		data := make([]byte, len(payload))
		copy(data, payload)
		f.resources = append(f.resources, psdResource{signature: string(sig), id: id, name: decodeLegacyName(name), data: data})
	}
	return nil
}

func isKnownResourceSig(sig string) bool {
	switch sig {
	case "8BIM", "MeSa", "AgHg", "PHUT", "DCSR", "Manb", "Alfc", "8B64":
		return true
	}
	return false
}

// pascalString 读一枚 Pascal 串（首字节是长度），并跳过补齐到 align 的零。
func (r *psdReader) pascalString(align int) ([]byte, error) {
	n, err := r.u8()
	if err != nil {
		return nil, err
	}
	b, err := r.take(int(n))
	if err != nil {
		return nil, err
	}
	pad := (align - (1+int(n))%align) % align
	if _, err := r.take(pad); err != nil {
		return nil, err
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out, nil
}

// readLayerAndMask 图层与遮罩段。图层信息可能住在本段的 layer info 里，
// 也可能住在尾部的 Lr16/Lr32/Layr 全局块里（16/32 位文件的常见写法）——两条都走。
func readLayerAndMask(s *psdReader, f *psdFile) error {
	if s.remaining() == 0 {
		return nil
	}
	psb := f.isPSB()
	liLen, err := s.lenField(psb)
	if err != nil {
		return err
	}
	if liLen > 0 {
		body, err := s.takeN(liLen)
		if err != nil {
			return err
		}
		if err := readLayerInfo(body, f); err != nil {
			// 图层块读不动≠文件坏了：Photoshop 自己会退化成「只有合成图」，
			// 这边同样把合成图留下，只在 layers 为空时记一条可见告警（由调用方补）。
			f.layers = nil
			f.layerInfoBroken = true
		}
	}
	if s.remaining() < 4 {
		return nil
	}
	maskLen, err := s.u32()
	if err != nil {
		return err
	}
	f.globalLayerMask, err = s.takeN(uint64(maskLen))
	if err != nil {
		return err
	}
	blocks, err := readPSDBlocks(s, f.isPSB(), 4)
	if err != nil {
		return err
	}
	f.globalBlocks = blocks
	if len(f.layers) == 0 && !f.layerInfoBroken {
		for _, b := range blocks {
			if b.key != "Lr16" && b.key != "Lr32" && b.key != "Layr" {
				continue
			}
			if err := readLayerInfo(b.data, f); err != nil {
				continue
			}
			f.layersFromGlobalBlock = true
			break
		}
	}
	return nil
}

// readLayerInfo 图层信息体：图层计数、逐条记录、随后按记录顺序排开的通道数据。
func readLayerInfo(body []byte, f *psdFile) error {
	r := newPSDReader(body)
	count, err := r.i16()
	if err != nil {
		return err
	}
	f.mergedAlpha = count < 0
	n := uint64(abs16(count))
	// 一条记录最少 34 字节：16 矩形 + 2 通道数 + 4 签名 + 4 模式键 + 4 透明/剪切/标志/填充 + 4 额外长度。
	if err := r.checkCount(n, 34); err != nil {
		return err
	}
	layers := make([]psdLayer, 0, n)
	lengths := make([][]uint64, 0, n)
	for i := uint64(0); i < n; i++ {
		layer, lens, err := readPSDLayerRecord(r, f.isPSB())
		if err != nil {
			return err
		}
		layers = append(layers, layer)
		lengths = append(lengths, lens)
	}
	for i := range layers {
		for j := range layers[i].channels {
			declared := lengths[i][j]
			ch := &layers[i].channels[j]
			switch declared {
			case 0: // 长度 0＝没有这段数据（空图层）
				ch.present = false
				continue
			case 1:
				return spi.Corrupt("通道数据长度为 1，压缩字段都不够")
			}
			c, err := r.u16()
			if err != nil {
				return err
			}
			payload, err := r.takeN(declared - 2)
			if err != nil {
				return err
			}
			ch.present = true
			ch.compression = c
			ch.data = payload
		}
	}
	f.layers = layers
	f.layerInfoPresent = true
	return nil
}

func abs16(v int16) int16 {
	if v < 0 {
		return -v
	}
	return v
}

// readPSDLayerRecord 一条图层记录。返回的 lens 是各通道声明的字节数，
// 通道数据体要到后面第二段才排开，所以这里只能把长度留着。
func readPSDLayerRecord(r *psdReader, psb bool) (psdLayer, []uint64, error) {
	var l psdLayer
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
	if int(nch) > psdMaxLayerChannels {
		return l, nil, spi.TooLarge("单层通道数 %d 超过 %d", nch, psdMaxLayerChannels)
	}
	lens := make([]uint64, nch)
	l.channels = make([]psdChannel, 0, nch)
	for i := uint16(0); i < nch; i++ {
		id, err := r.i16()
		if err != nil {
			return l, nil, err
		}
		declared, err := r.lenField(psb)
		if err != nil {
			return l, nil, err
		}
		l.channels = append(l.channels, psdChannel{id: id})
		lens[i] = declared
	}
	sig, err := r.take(4)
	if err != nil {
		return l, nil, err
	}
	if string(sig) != "8BIM" {
		return l, nil, spi.Corrupt("图层混合模式签名是 %q，应为 8BIM", string(sig))
	}
	key, err := r.take(4)
	if err != nil {
		return l, nil, err
	}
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
	extraLen, err := r.u32()
	if err != nil {
		return l, nil, err
	}
	x, err := r.sub(uint64(extraLen))
	if err != nil {
		return l, nil, err
	}
	maskLen, err := x.u32()
	if err != nil {
		return l, nil, err
	}
	mask, err := x.takeN(uint64(maskLen))
	if err != nil {
		return l, nil, err
	}
	l.maskData = mask
	brLen, err := x.u32()
	if err != nil {
		return l, nil, err
	}
	if _, err = x.takeN(uint64(brLen)); err != nil { // Blend If：本包不参与解码，原样跳过
		return l, nil, err
	}
	name, err := x.pascalString(4)
	if err != nil {
		return l, nil, err
	}
	l.legacyName = decodeLegacyName(name)
	blocks, err := readPSDBlocks(x, psb, 2)
	if err != nil {
		return l, nil, err
	}
	l.blocks = blocks
	return l, lens, nil
}

// psbLongKeys 这些键在 PSB 里用 8 字节长度字段（规范 21 枚 + 现实里观察到的）。
var psbLongKeys = map[string]bool{
	"LMsk": true, "Lr16": true, "Lr32": true, "Layr": true, "Mt16": true, "Mt32": true,
	"Mtrn": true, "Alph": true, "FMsk": true, "lnk2": true, "FEid": true, "FXid": true,
	"PxSD": true, "lnk3": true, "lnkE": true, "pths": true, "extd": true, "extn": true,
	"FELS": true, "cinf": true, "artd": true,
}

// readPSDBlocks 读到没有签名为止，剩下的字节当补齐/未知尾部丢掉。
//
// 长度字段本身按 align 对齐之外还有一段可选零补齐：这里按「下一个签名出现在哪」来定补齐，
// 定不出就退到默认对齐值——写侧的严格逐字节还原不在本包范围内，读侧只要求不越界、不误吞。
func readPSDBlocks(r *psdReader, psb bool, align int) ([]psdBlock, error) {
	var out []psdBlock
	for {
		rest := r.data[r.pos:]
		if len(rest) < 12 || !isKnownBlockSig(rest[:4]) {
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
		long := psb && psbLongKeys[string(key)]
		size, err := r.lenField(long)
		if err != nil {
			return out, err
		}
		payload, err := r.takeN(size)
		if err != nil {
			return out, err
		}
		data := make([]byte, len(payload))
		copy(data, payload)
		out = append(out, psdBlock{signature: string(sig), key: string(key), data: data})
		if err := skipBlockPadding(r, align, int(size)); err != nil {
			return out, err
		}
	}
}

// skipBlockPadding 跳过块后面的补齐字节：先按「最近的签名位置」判实际补齐，
// 判不出来才退回默认对齐值。两种都只跳零字节，非零就当作下一块的开头停下。
func skipBlockPadding(r *psdReader, align int, size int) error {
	rest := r.data[r.pos:]
	limit := 3
	if limit > len(rest) {
		limit = len(rest)
	}
	for k := 0; k <= limit; k++ {
		if k == len(rest) || isKnownBlockSig(rest[k:]) {
			if k == 0 {
				return nil
			}
			// 只有整段都是零才敢当补齐吞掉。
			for _, b := range rest[:k] {
				if b != 0 {
					return nil
				}
			}
			_, err := r.take(k)
			return err
		}
	}
	deficit := (align - size%align) % align
	if deficit > 0 && deficit <= r.remaining() {
		candidate := r.data[r.pos : r.pos+deficit]
		allZero := true
		for _, b := range candidate {
			if b != 0 {
				allZero = false
				break
			}
		}
		if allZero {
			_, err := r.take(deficit)
			return err
		}
	}
	return nil
}

func isKnownBlockSig(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	s := string(b[:4])
	return s == "8BIM" || s == "8B64"
}
