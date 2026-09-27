//go:build windows

package tray

import (
	"errors"
	"image"
	"unsafe"

	"golang.org/x/sys/windows"
)

// newHIcon 把纯函数画好的像素转成一个 Win32 图标句柄。
//
// 形状照 Windows 的 32 位图标惯例走：一张 32bpp 的 DIB（预乘 BGRA）+ 一张全 0 的 1bpp AND 掩码。
// 掩码全 0 是刻意的 ——  Vista 之后 shell 对 32bpp 图标按 alpha 通道合成，
// 而 AND 掩码一旦画成「不透明」的黑白块，圆角那四个角就会被填成实色方块，
// 在深色任务栏上表现为图标外面套了一个不透明的方框。
func newHIcon(img *image.NRGBA) (windows.Handle, error) {
	size := img.Rect.Dx()
	if size <= 0 || img.Rect.Dy() != size {
		return 0, errors.New("托盘图标必须是正方形")
	}
	dc := getDC(0)
	if dc == 0 {
		return 0, errors.New("GetDC 失败：拿不到设备上下文，图标画不出来")
	}
	defer releaseDC(0, dc)

	bmi := bitmapInfo{}
	bmi.Header.Size = uint32(unsafe.Sizeof(bmi.Header))
	bmi.Header.Width = int32(size)
	bmi.Header.Height = -int32(size) // 负值 = 自上而下的行序，与 image 的内存顺序一致
	bmi.Header.Planes = 1
	bmi.Header.BitCount = 32
	bmi.Header.Compression = biRGB

	color, bits, ok := createDIBSection(dc, &bmi)
	if !ok {
		return 0, errors.New("CreateDIBSection 失败")
	}
	defer deleteObject(color)

	rowBytes := size * 4
	buf := unsafe.Slice((*byte)(bits), rowBytes*size)
	writePremultipliedBGRA(img, buf)

	// AND 掩码：1bpp，每行按 4 字节对齐补零。
	maskBytes := ((size + 31) / 32) * 4 * size
	maskBits := make([]byte, maskBytes)
	mask, ok := createBitmap(int32(size), int32(size), 1, 1, maskBits)
	if !ok {
		return 0, errors.New("CreateBitmap 失败")
	}
	defer deleteObject(mask)

	ii := iconInfo{FIcon: 1, HbmColor: color, HbmMask: mask}
	hIcon, ok := createIconIndirect(&ii)
	if !ok {
		return 0, errors.New("CreateIconIndirect 失败")
	}
	return hIcon, nil
}

// writePremultipliedBGRA 把非预乘的 NRGBA 逐像素写进 DIB 的位缓冲（自上下行序，行距 4×size）。
//
// 两个坑各自单列在这里，是因为它们的表现都是「图标颜色不对」而不是报错：
//   - DIB 的字节序是 **B,G,R,A**，按 R,G,B,A 写会得到一枚橙红色的 M（蓝通道和红通道换了位置）；
//   - NRGBA 是非预乘的，而 shell 合成 32bpp 图标要预乘 —— 不乘的话半透明的羽化边会「透出过量」，
//     边缘发白，16px 下整枚图标像蒙了一层雾。
func writePremultipliedBGRA(img *image.NRGBA, buf []byte) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	rowBytes := w * 4 // DIB 的行距按宽度算，与图像是不是正方形无关
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			i := y*rowBytes + x*4
			a := uint32(c.A)
			buf[i+0] = byte(uint32(c.B) * a / 255)
			buf[i+1] = byte(uint32(c.G) * a / 255)
			buf[i+2] = byte(uint32(c.R) * a / 255)
			buf[i+3] = c.A
		}
	}
}

// trayIconSize 问 shell 要它准备给托盘的那一档尺寸。
//
// 不自己定 16：125%/150%/200% 缩放的任务栏给的尺寸是 20/24/32，
// 硬画 16 再让 shell 放大就得到一枚糊的图标 —— 而糊掉的 M 在 150% 下几乎认不出。
func trayIconSize() int {
	if n := getSystemMetrics(smCxSmIcon); n > 0 {
		return int(n)
	}
	return 16
}
