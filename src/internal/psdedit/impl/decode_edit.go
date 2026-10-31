// 编辑档用的解码与平面还原：把文件里压缩过的通道还原成位图，
// 供「重算合成图」用。
//
// 口径与 imgproc/impl/psd_compress.go 一致（Raw / RLE(PackBits) / Zip / Zip+预测），
// 这里单独一份而不是去调读侧：读侧的解码器是私有的，且它按「读一次整份文件」的
// 前提组织；编辑档要的是「就地解某一条记录的某枚通道」。
package impl

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"image"
	"io"
)

// decodePlanesForEdit 解一段平面数据（planes × height × rowBytes 的大端样点）。
func decodePlanesForEdit(compression uint16, data []byte, lay planeLayout) ([]byte, error) {
	total, err := lay.totalBytes()
	if err != nil {
		return nil, err
	}
	n := int(total)
	switch compression {
	case compRaw:
		if len(data) < n {
			return nil, errors.New("Raw 通道长度不够")
		}
		out := make([]byte, n)
		copy(out, data[:n])
		return out, nil
	case compRLE:
		return decodeRLEForEdit(data, lay, n)
	case compZip:
		return zipDecompressForEdit(data, n)
	case compZipPrediction:
		v, err := zipDecompressForEdit(data, n)
		if err != nil {
			return nil, err
		}
		if err := unpredictForEdit(v, lay); err != nil {
			return nil, err
		}
		return v, nil
	}
	return nil, errors.New("不支持的压缩方式")
}

// decodeRLEForEdit 逐行 PackBits。前面是每行编码后字节数表（PSD 2 字节、PSB 4 字节）。
func decodeRLEForEdit(data []byte, lay planeLayout, total int) ([]byte, error) {
	rows := lay.rows()
	cs := lay.countSize()
	if len(data) < rows*cs {
		return nil, errors.New("RLE 的行字节数表不完整")
	}
	counts := make([]int, rows)
	for i := 0; i < rows; i++ {
		at := data[i*cs : (i+1)*cs]
		if cs == 2 {
			counts[i] = int(binary.BigEndian.Uint16(at))
		} else {
			counts[i] = int(binary.BigEndian.Uint32(at))
		}
	}
	body := data[rows*cs:]
	rb := lay.rowBytes()
	out := make([]byte, 0, total)
	for i := 0; i < rows; i++ {
		n := counts[i]
		if n < 0 || n > len(body) {
			return nil, errors.New("RLE 行长度越界")
		}
		row, err := packBitsDecodeForEdit(body[:n], rb)
		if err != nil {
			return nil, err
		}
		out = append(out, row...)
		body = body[n:]
	}
	if len(out) != total {
		return nil, errors.New("RLE 解出的长度与声明不符")
	}
	return out, nil
}

// packBitsDecodeForEdit 解一行。越界报错而不是截断——
// 截断会让「图层右下角偏了几个像素」这种现场无从归因。
func packBitsDecodeForEdit(src []byte, expected int) ([]byte, error) {
	out := make([]byte, 0, expected)
	i := 0
	for len(out) < expected {
		if i >= len(src) {
			return nil, errors.New("PackBits 行提前结束")
		}
		h := int(int8(src[i]))
		i++
		switch {
		case h >= 0:
			n := h + 1
			if i+n > len(src) || len(out)+n > expected {
				return nil, errors.New("PackBits 字面量段越界")
			}
			out = append(out, src[i:i+n]...)
			i += n
		case h == -128:
			// 空操作
		default:
			n := 1 - h
			if i >= len(src) || len(out)+n > expected {
				return nil, errors.New("PackBits 游程序列越界")
			}
			v := src[i]
			i++
			for k := 0; k < n; k++ {
				out = append(out, v)
			}
		}
	}
	return out, nil
}

// zipDecompressForEdit 解一段 zlib，取前 expected 字节。
func zipDecompressForEdit(data []byte, expected int) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, int64(expected)+1))
	if err != nil {
		return nil, err
	}
	if len(out) < expected {
		return nil, errors.New("zlib 产出不足")
	}
	return out[:expected], nil
}

// unpredictForEdit 还原逐行水平差分（predict 的逆运算）。
func unpredictForEdit(buf []byte, lay planeLayout) error {
	rb := lay.rowBytes()
	if rb == 0 {
		return nil
	}
	w := lay.width
	for row := 0; row+rb <= len(buf); row += rb {
		r := buf[row : row+rb]
		switch lay.depth {
		case 1, 8:
			for i := 1; i < len(r); i++ {
				r[i] += r[i-1]
			}
		case 16:
			for i := 1; i < w; i++ {
				cur := binary.BigEndian.Uint16(r[2*i : 2*i+2])
				prev := binary.BigEndian.Uint16(r[2*i-2 : 2*i-1])
				binary.BigEndian.PutUint16(r[2*i:2*i+2], cur+prev)
			}
		default:
			return errors.New("该位深没有对应的预测还原")
		}
	}
	return nil
}

// planesToImage 把 planes 还原成位图。planes[0] 是透明度，之后依次是颜色通道。
func planesToImage(planes [][]byte, rect image.Rectangle, cc, depth int) image.Image {
	w, h := rect.Dx(), rect.Dy()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	per := depth / 8
	sample := func(p, px int) uint8 {
		if p >= len(planes) {
			return 0
		}
		pl := planes[p]
		off := px * per
		if off+per > len(pl) {
			return 0
		}
		if per == 1 {
			return pl[off]
		}
		return uint8(binary.BigEndian.Uint16(pl[off:off+2]) / 257)
	}
	for i := 0; i < w*h; i++ {
		a := uint8(255)
		if len(planes) > cc+1 {
			a = sample(0, i)
		}
		r, g, b := uint8(0), uint8(0), uint8(0)
		for c := 0; c < cc && c+1 < len(planes); c++ {
			v := sample(c+1, i)
			switch c {
			case 0:
				r = v
			case 1:
				g = v
			case 2:
				b = v
			}
		}
		img.Pix[i*4+0], img.Pix[i*4+1], img.Pix[i*4+2], img.Pix[i*4+3] = r, g, b, a
	}
	return img
}
