// 扁平格式的头部元数据读取：DPI / ICC / XMP。
//
// 为什么不复用各库的 DecodeConfig：stdlib 与 x/image 的 DecodeConfig 只回尺寸与色彩模型，
// DPI 与剖面一概不看；而「导出的图丢了 DPI」正是 photocraft 那套 codecs 花最多力气保住的东西。
// 这里只挑两头便宜且判得准的：PNG 的块链、JPEG 的段链。
// 其余四档（gif/bmp/tiff/webp）在本机没有可靠的低成本读法，如实记一条告警而不是假装 0 DPI。
package impl

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"sort"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// ppmToDPI 每米 → 每英寸：一英寸＝25.4 毫米，所以每米点数乘 0.0254。
// 300 DPI 在 pHYs 里写作 11811 像素/米，11811×0.0254＝300.0——用倒数（÷39.37）会把这条量歪。
const ppmToDPI = 0.0254

// perCmToDPI 每厘米 → 每英寸（JPEG 的 JFIF 单位 2 存的是每厘米点数）。
const perCmToDPI = 2.54

// applyHeaderMeta 就地补 meta 的 DPI/ICC/XMP；读不到就留零值并记告警。
func applyHeaderMeta(f spi.Format, data []byte, meta *spi.Meta) {
	switch f {
	case spi.FormatPNG:
		readPNGMeta(data, meta)
	case spi.FormatJPEG:
		readJPEGMeta(data, meta)
	case spi.FormatGIF, spi.FormatBMP, spi.FormatTIFF, spi.FormatWebP:
		meta.AddWarning("%s 的 DPI/ICC 本实现不读：解出来按 0 DPI（等于「没记录」），不是 72 DPI", spi.DisplayName(f))
	}
}

// readPNGMeta 走块链：pHYs → DPI，iCCP → ICC，eXIf 里再找 XMP 是另一档代价，这里不做。
//
// 只走 IDAT 之前的块就够了吗——不够：pHYs/tEXt 允许出现在 IDAT 之后，所以走完整条链；
// 但遇到 IEND 一定停，否则尾部杂字节会被读成假块。
func readPNGMeta(data []byte, meta *spi.Meta) {
	const sigLen = 8
	if len(data) < sigLen || !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		meta.AddWarning("PNG 签名不在文件头：块链未读，DPI/ICC 一律为空")
		return
	}
	p := data[sigLen:]
	for len(p) >= 12 {
		size := int(binary.BigEndian.Uint32(p[:4]))
		kind := string(p[4:8])
		if size < 0 || 12+size > len(p) {
			break // 声明的长度盘上没有：块链到此为止，已读到的照旧算数
		}
		// 正文从 p[8] 起：4 字节长度 + 4 字节类型，CRC 才是 p[8+size : 12+size]。
		// （这里一度写成 p[12:]，于是每块都被整体跳过前 4 个字节、末尾还多吃一枚 CRC 字节——
		// pHYs 的「单位」读成了 CRC 的杂字节，iCCP 的剖面少了开头 4 字节。）
		body := p[8 : 8+size]
		switch kind {
		case "pHYs":
			// 三条「块在、话读不出」都要记账：DPI 留 0 与「这个文件根本没记 DPI」在上层是同一个值，
			// 但用户要调的是「为什么导出图变了尺寸」，这两种情况的答案完全不同。
			x, y, unit := uint32(0), uint32(0), uint8(0)
			truncated := len(body) < 9
			if !truncated {
				x, y, unit = binary.BigEndian.Uint32(body[0:4]), binary.BigEndian.Uint32(body[4:8]), body[8]
			}
			switch {
			case truncated:
				meta.AddWarning("PNG 的 pHYs 块只有 %d 字节（规范要 9）：DPI 留空", len(body))
			case unit != 1:
				meta.AddWarning("PNG 的 pHYs 记的单位是 %d（只有 1＝每米能换算）：那是像素纵横比，不是物理分辨率，DPI 留空", unit)
			case x == 0 || y == 0:
				meta.AddWarning("PNG 的 pHYs 有一维是 0（%d×%d 每米）：等于没记，DPI 留空", x, y)
			default:
				meta.DPI = float64(x) * ppmToDPI
				if x != y {
					meta.AddWarning("PNG 的 pHYs 横纵 DPI 不同（%v / %v）：横向值记进 DPI，纵向被压平", float64(x)*ppmToDPI, float64(y)*ppmToDPI)
				}
			}
		case "iCCP":
			// 体＝名字(1..79 ASCII)+NUL+压缩方法(1)+zlib 剖面。名字里不许有 NUL，所以第一个 NUL 就是分界。
			nul := bytes.IndexByte(body, 0)
			switch {
			case nul < 0 || nul+2 > len(body):
				meta.AddWarning("PNG 的 iCCP 块里没有「名字+NUL+压缩方法」那处分界（%d 字节）：ICC 留空", len(body))
			case body[nul+1] != 0:
				meta.AddWarning("PNG 的 iCCP 用了压缩方法 %d（PNG 规范只允许 0＝zlib）：ICC 留空", body[nul+1])
			default:
				if prof, err := zlibInflate(body[nul+2:]); err == nil {
					meta.ICC = prof
				} else {
					meta.AddWarning("PNG 的 iCCP 块解压失败（%v）：ICC 留空", err)
				}
			}
		case "IEND":
			return
		}
		p = p[12+size:]
	}
}

// readJPEGMeta 走段链：APP0(JFIF) → DPI，APP2(ICC_PROFILE) → ICC，APP1(XMP) → XMP。
//
// 段长字段含自身两字节，所以正文从 marker+2 起、长度为 len-2；判界一律先比长度再切，
// 这一条与 PSD 那边的 psdReader 同形——截断的 JPEG 在现实里非常常见。
func readJPEGMeta(data []byte, meta *spi.Meta) {
	if len(data) < 2 || data[0] != 0xFF || data[1] != 0xD8 {
		meta.AddWarning("JPEG SOI 不在文件头：段链未读，DPI/ICC 一律为空")
		return
	}
	p := data[2:]
	var parts []iccPart
	for len(p) >= 4 && p[0] == 0xFF {
		if p[1] == 0xD9 { // EOI：后面都是尾部垃圾，不再读
			return
		}
		segLen := int(binary.BigEndian.Uint16(p[2:4]))
		if segLen < 2 || 2+segLen > len(p) {
			break
		}
		body := p[4 : 2+segLen]
		switch p[1] {
		case 0xE0:
			// JFIF 正文＝"JFIF\0"(5) + 版本(2) + 密度单位(1) + 横密度(2) + 纵密度(2) + 缩略图(2)：
			// 单位在偏移 7、横向密度在 8..10。这两个偏移与 photocraft 的 jpeg.rs 逐字对齐过。
			if bytes.HasPrefix(body, []byte("JFIF\x00")) && len(body) >= 12 {
				unit := body[7]
				densityX := float64(binary.BigEndian.Uint16(body[8:10]))
				densityY := float64(binary.BigEndian.Uint16(body[10:12]))
				switch {
				case densityX == 0 || densityY == 0:
					meta.AddWarning("JPEG 的 JFIF 密度有一维是 0（%v×%v）：等于没记，DPI 留空", densityX, densityY)
				case unit == 1: // 每英寸，原样
					meta.DPI = densityX
				case unit == 2: // 每厘米 → 每英寸
					meta.DPI = densityX * perCmToDPI
				case unit == 0:
					meta.AddWarning("JPEG 的 JFIF 只记了像素纵横比（%v / %v），没有物理分辨率", densityX, densityY)
				default:
					meta.AddWarning("JPEG 的 JFIF 记的密度单位是 %d（规范只定义 0/1/2）：DPI 留空", unit)
				}
			}
		case 0xE1:
			const xmpMark = "http://ns.adobe.com/xap/1.0/"
			// 标记之后必须紧跟一枚 NUL，正文从它后面开始；少了那枚 NUL 就不是 XMP 段。
			if len(body) > len(xmpMark) && bytes.HasPrefix(body, []byte(xmpMark)) && body[len(xmpMark)] == 0 {
				meta.XMP = bytes.Clone(body[len(xmpMark)+1:]) // +1 跳过标记后那枚 NUL
			}
		case 0xE2:
			// 体＝"ICC_PROFILE"+NUL(共 12) + 序号(1) + 总数(1) + 剖面；偏移同样对齐 photocraft。
			if bytes.HasPrefix(body, []byte("ICC_PROFILE\x00")) && len(body) >= 14 {
				parts = append(parts, iccPart{seq: body[12], total: body[13], data: body[14:]})
			}
		}
		p = p[2+segLen:]
	}
	if len(parts) > 0 {
		// 分段排不齐就整份丢掉：半份剖面交给颜色管理比没有剖面更坏——它会被当成完整的一份来解释。
		if icc, ok := joinICCParts(parts); ok {
			meta.ICC = icc
		} else {
			meta.AddWarning("JPEG 的 ICC 分段序号排不齐（实有 %d 段，声明 %d 段）：ICC 留空", len(parts), parts[0].total)
		}
	}
}

// iccPart 一枚 APP2 ICC_PROFILE 段。
type iccPart struct {
	seq, total byte
	data       []byte
}

// joinICCParts 按序号把分段接起来，形状照 photocraft 的判法：
// 只有一段时照收（写侧单段可能把总数记成别的值），多段则必须凑齐 1..total 且各段的总数一致。
func joinICCParts(parts []iccPart) ([]byte, bool) {
	if len(parts) == 1 {
		return bytes.Clone(parts[0].data), true
	}
	total := int(parts[0].total)
	if total != len(parts) {
		return nil, false
	}
	sorted := make([]iccPart, len(parts))
	copy(sorted, parts)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].seq < sorted[j].seq })
	out := make([]byte, 0, len(parts)*64)
	for i, pt := range sorted {
		if int(pt.seq) != i+1 || int(pt.total) != total {
			return nil, false
		}
		out = append(out, pt.data...)
	}
	return out, true
}

// zlibInflate 解一段 zlib 数据；上限按剖面实际可能的最大体量给，防止块声明 4GB 就建 4GB。
func zlibInflate(b []byte) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	// ICC 剖面实测最大也才几 MB；16MB 的闸足够宽，又不至于让一个坏块把内存吃满。
	// 多读一字节是为了把「正好被截断」和「真的读完」分开：ReadAll 在限流reader上不报错。
	out, err := io.ReadAll(io.LimitReader(r, maxICCBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(out)) > maxICCBytes {
		return nil, spi.TooLarge("ICC 剖面解压后超过 %d 字节", maxICCBytes)
	}
	return out, nil
}

// maxICCBytes ICC 剖面解压后的体积闸（16MB）。
const maxICCBytes = 16 << 20
