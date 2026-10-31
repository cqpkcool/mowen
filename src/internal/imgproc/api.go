// 函数式 API：文件级的读 PSD / 看结构 / 转格式，全部走 Default() 那台注册表。
//
// 为什么在注册表之外还要这一层：注册表的入参是 (字节, 格式)，调用方每次都要自己抄
// 「取后缀→查表→失败再读文件头→建注册表」这四步，而抄错的形状是「后缀 .jpg 的 JPEG
// 被当成不支持」——错误报在用户文件上，实际是我们漏了兜底。这层把顺序钉死一次。
package imgproc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// headBytes 判魔数要看的前缀长度。取 34 够覆盖最靠后的那个签名（BMP 的文件大小字段在 2..5、
// TIFF 的 II*\0 在 0、WebP 的 WEBP 在 8..11、PSD 的 8BPS 在 0），留到 34 是给头部里往后的尺寸字段。
const headBytes = 34

// SupportedFormats 本模块认识的格式全集，顺序即面板展示顺序。
func SupportedFormats() []spi.Format { return spi.AllFormats }

// readHeadAndBody 一次打开、先读头部再读全量：
// 分两次 os.Open 会让「两次之间文件被换掉」变成可能，而那种现场查不动。
func readHeadAndBody(path string) (head, body []byte, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("读取图片失败：%s：%w", path, err)
	}
	if len(data) > headBytes {
		head = data[:headBytes]
	} else {
		head = data
	}
	return head, data, nil
}

// resolve 定出格式并说明依据；后缀优先、魔数兜底，两头都不认才报错。
func resolve(path string, head []byte) (spi.Format, string, error) {
	format, via := Default().ResolveFormat(path, head)
	if format == "" {
		return "", "", fmt.Errorf("%w：%s（本模块认 %s）",
			spi.ErrUnsupportedFormat, filepath.Base(path), joinExtList(SupportedFormats()))
	}
	return format, via, nil
}

// InspectFile 只读结构信息（尺寸、位深、DPI、ICC、图层清单），一个像素都不解。
func InspectFile(path string) (*spi.Meta, error) {
	head, body, err := readHeadAndBody(path)
	if err != nil {
		return nil, err
	}
	format, via, err := resolve(path, head)
	if err != nil {
		return nil, err
	}
	meta, err := Default().Inspect(body, format)
	if err != nil {
		return nil, err
	}
	addMagicWarning(meta, via, path)
	return meta, nil
}

// DecodeFile 读一张图并解出像素。PSD/PSB 取的是文件里存好的合成图。
func DecodeFile(path string, o spi.DecodeOptions) (*spi.Bitmap, error) {
	head, body, err := readHeadAndBody(path)
	if err != nil {
		return nil, err
	}
	format, via, err := resolve(path, head)
	if err != nil {
		return nil, err
	}
	b, err := Default().Decode(body, format, o)
	if err != nil {
		return nil, err
	}
	addMagicWarning(&b.Meta, via, path)
	return b, nil
}

// EncodeFile 把位图写成目标文件，目标格式由 dst 的后缀决定（后缀不认时按已有格式兜底）。
func EncodeFile(b *spi.Bitmap, dst string, o spi.EncodeOptions) error {
	format := spi.FormatOfExt(spi.ExtOf(dst))
	if format == "" {
		if b != nil {
			format = b.Meta.Format
		}
		if format == "" {
			return fmt.Errorf("%w：%s（写文件必须靠后缀定格式，源格式只作兜底）",
				spi.ErrUnsupportedFormat, filepath.Base(dst))
		}
	}
	data, err := Default().Encode(b, format, o)
	if err != nil {
		return err
	}
	return writeImageFile(dst, data)
}

// writeImageFile 两个「往盘上写」的入口共用一条：先确保目录在，再落文件。
//
// 导出到 out/2x/xxx.png 这类子目录是真实用法； ConvertFile 一度不建目录，
// 于是同一次导出走 EncodeFile 能成、走 ConvertFile 报「系统找不到指定的路径」。
func writeImageFile(dst string, data []byte) error {
	if dir := filepath.Dir(dst); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("建输出目录失败：%s：%w", dir, err)
		}
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("写出图片失败：%s：%w", dst, err)
	}
	return nil
}

// ConvertFile 转格式：源与目标都走盘上文件，返回「这次丢了什么」。
//
// 目标后缀定不了格式时直接报错而不是沿用源格式：把 photo.psd 转成 photo.dat 却静默
// 产出一张 PSD，用户下次打开会发现「转了个寂寞」。
func ConvertFile(src, dst string, dec spi.DecodeOptions, enc spi.EncodeOptions) (*Conversion, error) {
	head, body, err := readHeadAndBody(src)
	if err != nil {
		return nil, err
	}
	from, via, err := resolve(src, head)
	if err != nil {
		return nil, err
	}
	to := spi.FormatOfExt(spi.ExtOf(dst))
	if to == "" {
		return nil, fmt.Errorf("%w：目标 %s 的后缀定不出格式（改成 %s 之类再试）",
			spi.ErrUnsupportedFormat, filepath.Base(dst), strings.Join(writableExts(), " / "))
	}
	conv, err := Default().Convert(body, from, to, dec, enc)
	if err != nil {
		return nil, err
	}
	conv.Warnings = append(conv.Warnings, magicWarning(via, src)...)
	if err := writeImageFile(dst, conv.Data); err != nil {
		return nil, err
	}
	return conv, nil
}

// ConvertBytes 转格式，两头都在内存里（HTTP 层与工具层用这条，不落盘）。
func ConvertBytes(src []byte, from, to spi.Format, dec spi.DecodeOptions, enc spi.EncodeOptions) (*Conversion, error) {
	return Default().Convert(src, from, to, dec, enc)
}

// ReadPSD 打开一份分层文档：结构 + 合成图 + 图层清单，逐层像素用 doc.LayerImage 另取。
//
// 只有 PSD/PSB 走这条：非 PSD 文件传进来报的是 ErrUnsupportedFormat，
// 而不是「解出来但 Layers 是空的」——后者会让调用方以为这份文件真的没有图层。
func ReadPSD(path string, o spi.DecodeOptions) (*spi.Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 PSD 失败：%s：%w", path, err)
	}
	return ReadPSDBytes(data, o)
}

// ReadPSDBytes 同 ReadPSD，入参是内存里的文件字节。
func ReadPSDBytes(data []byte, o spi.DecodeOptions) (*spi.Document, error) {
	head := data
	if len(head) > headBytes {
		head = head[:headBytes]
	}
	format := spi.Detect(head)
	if format != spi.FormatPSD && format != spi.FormatPSB {
		return nil, fmt.Errorf("%w：文件头不是 8BPS（PSD/PSB 专用入口，其余格式请走 DecodeFile）",
			spi.ErrUnsupportedFormat)
	}
	layered, ok := Default().Layered(format)
	if !ok {
		return nil, fmt.Errorf("%w: %s 没有分层读取器", spi.ErrCodecUnavailable, format)
	}
	doc, err := layered.ReadDocument(data, o)
	if err != nil {
		return nil, err
	}
	return doc, nil
}

// addMagicWarning 把「格式是按魔数而不是按后缀定的」记进告警。
func addMagicWarning(m *spi.Meta, via, path string) {
	if w := magicWarning(via, path); len(w) > 0 {
		m.Warnings = append(m.Warnings, w...)
	}
}

func magicWarning(via, path string) []string {
	if via != "magic" {
		return nil
	}
	return []string{fmt.Sprintf("%s 的后缀认不出来，格式是按文件头判的——选中的实现可能与后缀原本想指的格式不同", filepath.Base(path))}
}

// writableExts 「能写成哪些后缀」，供目标后缀判不出时的提示文案用。
//
// 它不能取自格式全集：psd/psb 按设计不回写、webp 在本机没有编码器，
// 把这三档列进提示等于让用户照着报错再撞一次 ErrUnsupportedCap。
// 出处只能是注册表的编码格——那一格有没有可用实现，就是「写得出」的定义。
func writableExts() []string {
	var out []string
	for _, f := range spi.AllFormats {
		if _, err := Default().Pick(spi.CapEncode, f); err != nil {
			continue
		}
		out = append(out, spi.PreferredExt(f))
	}
	return out
}

func joinExtList(fs []spi.Format) string {
	parts := make([]string, 0, len(fs))
	for _, f := range fs {
		parts = append(parts, "."+spi.PreferredExt(f))
	}
	return strings.Join(parts, " / ")
}
