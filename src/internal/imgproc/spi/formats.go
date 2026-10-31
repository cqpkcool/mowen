// 格式表：扩展名 / MIME / 尺寸硬上限 / 魔数识别的唯一出处。
//
// 表在 spi 而不是各实现里，理由与 docproc 把锚点语法放 spi 一样：
// 注册表选路、工厂遍历、错误文案、上层面板四处都要读同一张表，
// 抄第二遍就多一次「面板说有这条实现、取出来却是 ErrUnsupportedCap」的机会。
package spi

import (
	"strconv"
	"strings"
)

// FormatInfo 一档格式的非行为事实。
type FormatInfo struct {
	Format Format
	// Display 人看的名字。
	Display string
	// Exts 认得的扩展名（小写、不含点）；首个是写文件时的首选。
	Exts []string
	MIME string
	// MaxWidth/MaxHeight 格式本身的硬上限，0＝本表不约束（超限由各实现的编码器判）。
	MaxWidth  int
	MaxHeight int
	// HasAlpha 容器存得下透明通道。转换前的保真告警读它：
	// 把透明像素压进没有 alpha 的目标是「图看着对了、半透明边缘凭空一圈白边」的根源。
	HasAlpha bool
	// Lossy 编码器会丢信息（量化或有损压缩）。
	Lossy bool
	// MaxBitDepth 容器原生存得下的每通道位深；超出的取样点在编码前被降到 8 位。
	MaxBitDepth int
}

// formatInfos 每个 AllFormats 里的格式必须有且仅有一条，由 TestFormatInfosCoversAllFormats 钉住。
// 少一格的后果不是 panic 而是静默：PreferredExt 回吐裸格式名、MIME 退成 octet-stream、
// 保真告警当「这格式没登记过」跳过。
var formatInfos = map[Format]FormatInfo{
	FormatPSD:  {Format: FormatPSD, Display: "Photoshop 文档", Exts: []string{"psd"}, MIME: "image/vnd.adobe.photoshop", HasAlpha: true, MaxBitDepth: 32},
	FormatPSB:  {Format: FormatPSB, Display: "Photoshop 大文档", Exts: []string{"psb"}, MIME: "image/vnd.adobe.photoshop", HasAlpha: true, MaxBitDepth: 32},
	FormatPNG:  {Format: FormatPNG, Display: "PNG", Exts: []string{"png", "apng"}, MIME: "image/png", HasAlpha: true, MaxBitDepth: 16},
	FormatJPEG: {Format: FormatJPEG, Display: "JPEG", Exts: []string{"jpg", "jpeg", "jpe", "jfif"}, MIME: "image/jpeg", MaxWidth: 65535, MaxHeight: 65535, Lossy: true, MaxBitDepth: 8},
	FormatGIF:  {Format: FormatGIF, Display: "GIF", Exts: []string{"gif"}, MIME: "image/gif", MaxWidth: 65535, MaxHeight: 65535, HasAlpha: true, Lossy: true, MaxBitDepth: 8},
	// FormatBMP 的 HasAlpha 记的是**本实现写得出的那种 BMP**：容器理论上放得下 alpha
	// （BITMAPV3+ 的四通道掩码），但 x/image/bmp 的编码器一律写 40 字节的 BITMAPINFOHEADER，
	// 而它自己的读取器对那种头「一律把 alpha 当 0xFF」（reader.go 里明写的行为）。
	// 填 true 等于让 Fidelity 报「透明保住了」、让编码器跳过压底色，最后一张半透 PNG
	// 转 BMP 出来是透明像素带着自己的 RGB 落在一个没人读的 alpha 字节上——看图的人看到的是黑边。
	FormatBMP:  {Format: FormatBMP, Display: "BMP", Exts: []string{"bmp", "dib"}, MIME: "image/bmp", MaxBitDepth: 8},
	FormatTIFF: {Format: FormatTIFF, Display: "TIFF", Exts: []string{"tif", "tiff"}, MIME: "image/tiff", HasAlpha: true, MaxBitDepth: 8},
	FormatWebP: {Format: FormatWebP, Display: "WebP", Exts: []string{"webp"}, MIME: "image/webp", MaxWidth: 16384, MaxHeight: 16384, HasAlpha: true, Lossy: true, MaxBitDepth: 8},
}

// InfoOf 一档格式的登记表；没登记返回 false。
func InfoOf(f Format) (FormatInfo, bool) {
	info, ok := formatInfos[f]
	return info, ok
}

// DisplayName 人看的格式名，没登记时原样回吐标识。
func DisplayName(f Format) string {
	if info, ok := formatInfos[f]; ok {
		return info.Display
	}
	return string(f)
}

// MIMEOf 内容类型；未知格式回 application/octet-stream 而不是空串——
// 空串会被 HTTP 层写成无类型响应，那是「图片在浏览器里不显示」这类查不动的现场。
func MIMEOf(f Format) string {
	if info, ok := formatInfos[f]; ok {
		return info.MIME
	}
	return "application/octet-stream"
}

// PreferredExt 写文件时该用的扩展名（不含点）。
func PreferredExt(f Format) string {
	if info, ok := formatInfos[f]; ok && len(info.Exts) > 0 {
		return info.Exts[0]
	}
	return string(f)
}

// MaxDimensions 格式的硬上限；0,0 表示本表不约束。
func MaxDimensions(f Format) (int, int) {
	info, ok := formatInfos[f]
	if !ok {
		return 0, 0
	}
	return info.MaxWidth, info.MaxHeight
}

// FormatOfExt 扩展名 → 格式。ext 可以带点、可以大写。
func FormatOfExt(ext Ext) Format {
	e := strings.ToLower(strings.TrimPrefix(string(ext), "."))
	for _, f := range AllFormats {
		for _, candidate := range formatInfos[f].Exts {
			if candidate == e {
				return f
			}
		}
	}
	return ""
}

// ExtOf 从路径取归一化扩展名（小写、不含点）。
// 空结果让调用方直接落进 ErrUnsupportedFormat，而不是拿一个空 Ext 去查表。
func ExtOf(path string) Ext {
	i := strings.LastIndex(path, ".")
	if i < 0 || i == len(path)-1 {
		return ""
	}
	ext := strings.ToLower(path[i+1:])
	// 路径里没有目录分隔符才算扩展名：a.b/c.png 的 ".b" 不是。
	if j := strings.LastIndexAny(ext, `/\`); j >= 0 {
		return ""
	}
	return Ext(ext)
}

// Detect 用起始字节（魔数）判格式；判不出返回空串。
//
// 为什么还要这一路而不是只认扩展名：现实里导出的 PSD 常被改名成 .dat、
// 而相机/截图工具的 JPEG 常顶着 .jpg 之外的名。扩展名判不出时调用方拿文件头兜一次底，
// 判出来就要在 Warnings 里记账——「按魔数而不是按后缀选的格式」必须可见。
//
// 只看前 34 字节足够：PSD 的 8BPS 在 0，TIFF 的 II*\0 在 0，WebP 的 RIFF/WEBP 跨到 12，
// BMP 的文件头大小在 0..14。
func Detect(head []byte) Format {
	switch {
	case hasPrefix(head, "8BPS"):
		// 版本在偏移 4：1=PSD、2=PSB；其余值交给具体解码器判成损坏。
		if len(head) >= 6 && head[4] == 0 && head[5] == 2 {
			return FormatPSB
		}
		return FormatPSD
	case hasPrefix(head, "\x89PNG\r\n\x1a\n"):
		return FormatPNG
	case len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF:
		return FormatJPEG
	case hasPrefix(head, "II*\x00"), hasPrefix(head, "MM\x00*"), hasPrefix(head, "II+\x00"), hasPrefix(head, "MM\x00+"):
		return FormatTIFF
	case len(head) >= 12 && hasPrefix(head, "RIFF") && string(head[8:12]) == "WEBP":
		return FormatWebP
	case hasPrefix(head, "GIF87a"), hasPrefix(head, "GIF89a"):
		return FormatGIF
	case len(head) >= 2 && head[0] == 'B' && head[1] == 'M':
		return FormatBMP
	}
	return ""
}

func hasPrefix(head []byte, s string) bool {
	return len(head) >= len(s) && string(head[:len(s)]) == s
}

// Fidelity 转换会丢什么，逐条成人话；调用方在写文件之前把这串交给用户或模型。
//
// 为什么要单独一个函数而不是让每条编码器自己决定：同一份「会丢什么」的知识散在
// 六条实现里就必然漂移，而漂移的失效方式是静默的——JPEG 那条忘了说 alpha，
// 用户拿到的文件没坏，只是半透明边缘全变白。
//
// 元数据那三条（ICC/XMP/DPI）判的是**本实现的写侧**，不是容器理论上存不存得下：
// photocraft 那边用 png/jpeg 的第三方编码器把剖面与 pHYs 写了回去，这边是 stdlib，
// 一个字节都不写。照抄「PNG/JPEG 有 alpha 就不警告」等于对着必然丢的东西报「没丢」，
// 而这条静默的现场是「转完格式印刷厂说颜色不对」。
func Fidelity(from, to Format, src *Meta) []string {
	info, ok := formatInfos[to]
	if !ok {
		return []string{DisplayName(to) + " 没有登记保真事实，转换结果按未审计处理"}
	}
	var out []string
	if src == nil {
		return out
	}
	if src.HasAlpha && !info.HasAlpha {
		out = append(out, DisplayName(from)+" 的透明通道在 "+DisplayName(to)+" 里存不下，将压到不透明背景上")
	}
	if src.HasAlpha && to == FormatGIF {
		out = append(out, DisplayName(to)+" 的透明只有全透与不透两档，半透明边缘会被二值化")
	}
	if to == FormatGIF {
		out = append(out, DisplayName(to)+" 会把颜色量化到 256 色调色板，渐变与照片色会出带状")
	}
	if src.BitDepth > info.MaxBitDepth && info.MaxBitDepth > 0 {
		out = append(out, DisplayName(to)+" 按 "+strconv.Itoa(info.MaxBitDepth)+" 位每通道保存，"+strconv.Itoa(src.BitDepth)+" 位取样点会被降位")
	}
	if info.Lossy {
		out = append(out, DisplayName(to)+" 是有损编码，重画细节不保证可复原")
	}
	if w, h := info.MaxWidth, info.MaxHeight; w > 0 && (src.Width > w || src.Height > h) {
		out = append(out, DisplayName(to)+" 的边长上限是 "+strconv.Itoa(w)+"×"+strconv.Itoa(h)+"，这张 "+
			strconv.Itoa(src.Width)+"×"+strconv.Itoa(src.Height)+" 会被编码器拒掉")
	}
	if src.LayerCount > 0 && to != FormatPSD && to != FormatPSB {
		out = append(out, DisplayName(to)+" 存不下图层树，"+strconv.Itoa(src.LayerCount)+" 层的信息只剩合成图一份")
	}
	if len(src.ICC) > 0 {
		out = append(out, "嵌入的 ICC 剖面（"+strconv.Itoa(len(src.ICC))+" 字节）本实现的 "+DisplayName(to)+" 写侧不带，颜色按 sRGB 解释")
	}
	if len(src.XMP) > 0 {
		out = append(out, "嵌入的 XMP（"+strconv.Itoa(len(src.XMP))+" 字节）本实现的 "+DisplayName(to)+" 写侧不带")
	}
	if src.DPI != 0 {
		out = append(out, DisplayName(to)+" 的写侧不记分辨率，"+strconv.FormatFloat(src.DPI, 'f', -1, 64)+" DPI 会丢")
	}
	return out
}
