// 通道数据的四种编码：Raw、RLE(PackBits)、Zip、Zip+水平预测。
//
// 解码出来的永远是「大端、逐平面」的原始样点字节：planes × height × rowBytes，
// 位深 1 时每行按字节向上取整、高位在前。转成 8 位是 psd_pixel.go 的事，
// 两件事分开是因为 16 位文件的每一层都要先还原成原生样点才能算——合并做会丢精度。
package impl

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"math"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// planeLayout 一段平面数据的形状。
type planeLayout struct {
	planes int
	width  int
	height int
	depth  int
	psb    bool
}

// rowBytes 一行一字节的宽度。depth==1 时 8 个像素挤一枚字节。
func rowBytes(width, depth int) int {
	if depth == 1 {
		return (width + 7) / 8
	}
	per := depth / 8
	if per < 1 {
		per = 1
	}
	return width * per
}

func (l planeLayout) rowBytes() int { return rowBytes(l.width, l.depth) }

// totalBytes 解码后的总字节数，只防溢出、不受预算限制。
// Inspect 走这一条：声明得比预算大的 Zip 合成图压根不该解（见 plausibilityCheck），
// 但也不能因此就把整份文件判死——带图层的文件还得能打开。
func (l planeLayout) totalBytes() (int64, error) {
	if l.planes < 0 || l.height < 0 || l.width < 0 {
		return 0, spi.Corrupt("平面形状是负数：%d×%dx%d", l.planes, l.height, l.width)
	}
	rows := int64(l.planes) * int64(l.height)
	if l.planes > 0 && rows/int64(l.planes) != int64(l.height) {
		return 0, spi.TooLarge("行数溢出：%d×%d", l.planes, l.height)
	}
	rb := int64(l.rowBytes())
	if rb > 0 && rows > math.MaxInt64/rb {
		return 0, spi.TooLarge("解码后的字节数溢出：%d 行 × %d 字节", rows, rb)
	}
	return rows * rb, nil
}

// decodedLen 解码后的总字节数，带上 maxDecodedBytes 的闸。
func (l planeLayout) decodedLen() (int, error) {
	total, err := l.totalBytes()
	if err != nil {
		return 0, err
	}
	if total > maxDecodedBytes {
		return 0, spi.TooLarge("解码后的通道数据 %d 字节超过 %d 字节的预算", total, maxDecodedBytes)
	}
	return int(total), nil
}

// decodePlanes 解一段平面数据。compression 是文件里那枚 u16。
func decodePlanes(compression uint16, data []byte, l planeLayout) ([]byte, error) {
	total, err := l.decodedLen()
	if err != nil {
		return nil, err
	}
	switch compression {
	case compressionRaw:
		if len(data) < total {
			return nil, spi.Corrupt("Raw 通道只有 %d 字节，需要 %d", len(data), total)
		}
		out := make([]byte, total)
		copy(out, data[:total])
		return out, nil
	case compressionRLE:
		return decodeRLE(data, l, total)
	case compressionZip:
		return zipDecompress(data, total)
	case compressionZipPrediction:
		v, err := zipDecompress(data, total)
		if err != nil {
			return nil, err
		}
		if err := unpredict(v, l); err != nil {
			return nil, err
		}
		return v, nil
	default:
		return nil, spi.Corrupt("不支持的压缩方式 %d（只认 0=Raw、1=RLE、2=Zip、3=Zip+预测）", compression)
	}
}

// decodeRLE 逐行 PackBits。前面是一张每行字节数表：PSD 里每格 2 字节、PSB 里 4 字节。
//
// 表必须先整张读完：行与行的编码流是紧挨着的，跳一格就把后面每一行都读成乱码，
// 而乱码在 RLE 里往往还能解出「合法」字节数——那种错一路绿到像素层才露头。
func decodeRLE(data []byte, l planeLayout, total int) ([]byte, error) {
	rows, err := l.rows()
	if err != nil {
		return nil, err
	}
	countSize := 2
	if l.psb {
		countSize = 4
	}
	if len(data) < rows*countSize {
		return nil, spi.Corrupt("RLE 的行字节数表只剩 %d 字节，需要 %d", len(data), rows*countSize)
	}
	counts := make([]int, rows)
	for i := 0; i < rows; i++ {
		at := data[i*countSize : (i+1)*countSize]
		if countSize == 2 {
			counts[i] = int(uint16(at[0])<<8 | uint16(at[1]))
		} else {
			counts[i] = int(uint32(at[0])<<24 | uint32(at[1])<<16 | uint32(at[2])<<8 | uint32(at[3]))
		}
	}
	body := data[rows*countSize:]
	rb := l.rowBytes()
	// PackBits 最多膨胀 64 倍（2 字节输入 → 128 字节输出）。声明比这个上界还大就是假尺寸，
	// 先拒掉：否则一个十几字节的文件能骗出 8 GiB 的预分配。
	if int64(total) > int64(len(body))*64 {
		return nil, spi.Corrupt("RLE 数据只有 %d 字节，撑不起声明的 %d 字节", len(body), total)
	}
	out := make([]byte, 0, total)
	for i := 0; i < rows; i++ {
		n := counts[i]
		if n > len(body) {
			return nil, spi.Corrupt("RLE 第 %d 行声明 %d 字节，只剩 %d", i, n, len(body))
		}
		decoded, err := packBitsDecode(body[:n], rb)
		if err != nil {
			return nil, fmt.Errorf("第 %d 行：%w", i, err)
		}
		out = append(out, decoded...)
		body = body[n:]
	}
	return out, nil
}

// rows 总行数＝平面数 × 高。
func (l planeLayout) rows() (int, error) {
	if l.planes < 0 || l.height < 0 {
		return 0, spi.Corrupt("平面形状是负数")
	}
	rows := l.planes * l.height
	if l.planes > 0 && rows/l.planes != l.height {
		return 0, spi.TooLarge("行数溢出：%d×%d", l.planes, l.height)
	}
	return rows, nil
}

// packBitsDecode 解一行 PackBits，expected 是该行的目标长度。
//
// 包头 n 为 0..128：后面 n+1 枚原样照抄；n 为 -1..-127：1-n 枚重复；n 为 -128：空操作。
// 越界（照抄或重复出来的字节比 expected 多）一律报错而不是截断——
// 截断会让「图层右下角偏了 3 个像素」这种现场无从归因。
func packBitsDecode(src []byte, expected int) ([]byte, error) {
	out := make([]byte, 0, expected)
	i := 0
	for len(out) < expected {
		if i >= len(src) {
			return nil, spi.Corrupt("PackBits 行提前结束")
		}
		header := int(int8(src[i]))
		i++
		switch {
		case header >= 0: // 字面量段
			n := header + 1
			if i+n > len(src) {
				return nil, spi.Corrupt("PackBits 字面量段被截断：需要 %d 字节", n)
			}
			if len(out)+n > expected {
				return nil, spi.Corrupt("PackBits 字面量段溢出该行：%d>%d", len(out)+n, expected)
			}
			out = append(out, src[i:i+n]...)
			i += n
		case header == -128: // 空操作
		default: // 游程序列
			n := 1 - header
			if i >= len(src) {
				return nil, spi.Corrupt("PackBits 游程序列缺数据字节")
			}
			if len(out)+n > expected {
				return nil, spi.Corrupt("PackBits 游程序列溢出该行：%d>%d", len(out)+n, expected)
			}
			v := src[i]
			i++
			for k := 0; k < n; k++ {
				out = append(out, v)
			}
		}
	}
	if len(out) != expected {
		return nil, spi.Corrupt("PackBits 解出 %d 字节，该行应为 %d", len(out), expected)
	}
	return out, nil
}

// zipPaddingAllowance 产出侧允许的多余字节数（photocraft 的同一个余量）。
const zipPaddingAllowance int64 = 1 << 20

// zipDecompress 解一段 zlib，取前 expected 字节。
//
// 少了是截断，必须报错；多出 expected+zipPaddingAllowance 是炸弹，也要报错。
// 中间那段「多出一点」是真实文件里的补齐尾部，照 photocraft 收下并丢掉——
// 按严格等长判会把这些合法文件判成损坏。
func zipDecompress(data []byte, expected int) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, spi.Corrupt("zlib 头就坏了：%v", err)
	}
	defer zr.Close()
	limit := int64(expected) + zipPaddingAllowance + 1
	// 读干净为止：zlib 流被截掉尾巴时 ReadAll 会带回错误，而「产出刚好够数」不能替它担保——
	// Adler 校验就住在那段尾部，photocraft 同样把这种流判坏。
	out, err := io.ReadAll(io.LimitReader(zr, limit))
	if err != nil {
		return nil, spi.Corrupt("zlib 解不开：%v", err)
	}
	if int64(len(out)) > int64(expected)+zipPaddingAllowance {
		return nil, spi.TooLarge("zlib 产出 %d 字节，超出声明 %d 字节加 %d 字节的补齐余量", len(out), expected, zipPaddingAllowance)
	}
	if len(out) < expected {
		return nil, spi.Corrupt("zlib 只产出 %d 字节，声明是 %d 字节", len(out), expected)
	}
	return out[:expected], nil
}

// unpredict 还原「逐行水平差分」。1/8 位按字节差、16 位按大端 u16 差、
// 32 位先把每行拆成 4 个字节平面（MSB 平面在前）再按字节差——Photoshop 就是这么写的。
func unpredict(buf []byte, l planeLayout) error {
	rb := l.rowBytes()
	if rb == 0 {
		return nil
	}
	if len(buf) < rb*(l.planes*l.height) {
		return spi.Corrupt("预测还原需要的字节不够")
	}
	w := l.width
	scratch := make([]byte, rb)
	for row := 0; row+rb <= len(buf); row += rb {
		r := buf[row : row+rb]
		switch l.depth {
		case 1, 8:
			for i := 1; i < len(r); i++ {
				r[i] += r[i-1]
			}
		case 16:
			for i := 1; i < w; i++ {
				cur := uint16(r[2*i])<<8 | uint16(r[2*i+1])
				prev := uint16(r[2*i-2])<<8 | uint16(r[2*i-1])
				v := cur + prev
				r[2*i] = byte(v >> 8)
				r[2*i+1] = byte(v)
			}
		case 32:
			for i := 1; i < rb; i++ {
				r[i] += r[i-1]
			}
			copy(scratch, r)
			for i := 0; i < w; i++ {
				for k := 0; k < 4; k++ {
					r[4*i+k] = scratch[k*w+i]
				}
			}
		default:
			return spi.Corrupt("位深 %d 没有对应的预测还原", l.depth)
		}
	}
	return nil
}

// plausibilityCheck 在 Inspect 阶段（不产出像素）就判一遍：编码声明与尺寸是否自洽。
//
// 对齐 photocraft 的 validate_planes：Raw 看长度、RLE 把行字节数表整张读完并求和。
// 超出预算的 Zip 一律放行——解码那条路本来就会拒它，在这里解只会白干活，
// 而「合成图大到装不下」的文件仍须能打开并列出图层（photocraft 的 #2926）。
func plausibilityCheck(compression uint16, data []byte, l planeLayout) error {
	total, err := l.totalBytes()
	if err != nil {
		return err
	}
	switch compression {
	case compressionRaw:
		if int64(len(data)) < total {
			return spi.Corrupt("合成图 Raw 数据只有 %d 字节，按头算需要 %d", len(data), total)
		}
	case compressionRLE:
		rows, err := l.rows()
		if err != nil {
			return err
		}
		countSize := 2
		if l.psb {
			countSize = 4
		}
		if len(data) < rows*countSize {
			return spi.Corrupt("合成图 RLE 的行字节数表只剩 %d 字节，需要 %d", len(data), rows*countSize)
		}
		var sum int64
		for i := 0; i < rows; i++ {
			at := data[i*countSize : (i+1)*countSize]
			if countSize == 2 {
				sum += int64(uint16(at[0])<<8 | uint16(at[1]))
			} else {
				sum += int64(uint32(at[0])<<24 | uint32(at[1])<<16 | uint32(at[2])<<8 | uint32(at[3]))
			}
		}
		if remaining := int64(len(data) - rows*countSize); sum > remaining {
			return spi.Corrupt("合成图 RLE 各行声明 %d 字节，表后只剩 %d", sum, remaining)
		}
	case compressionZip, compressionZipPrediction:
		if total > maxDecodedBytes {
			return nil
		}
		// 不真解压（Inspect 的契约是不付像素的代价），只确认 zlib 头站得住。
		zr, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return spi.Corrupt("合成图 zlib 头就坏了：%v", err)
		}
		zr.Close()
	default:
		return spi.Corrupt("不支持的压缩方式 %d", compression)
	}
	return nil
}
