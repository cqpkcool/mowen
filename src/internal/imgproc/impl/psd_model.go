// PSD/PSB 的内存模型：文件结构、混合模式键表、资源 id 与图层语义读取。
//
// 形状对着 photocraft 的 photocraft-psd crate 读侧移植（同一套字段、同一套判据），
// 差别只有一处：那边还带写侧（to_bytes 逐字节还原），这边只读——用户要的是「读取 psd」。
package impl

import (
	"encoding/binary"
	"fmt"
	"image"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// PSD 规范里的常量。名字带语义前缀，别和 Go 标准库的 image.* 撞车。
const (
	psdSignature = "8BPS"

	psdVersionPSD uint16 = 1
	psdVersionPSB uint16 = 2

	// psbMaxDimension 规范允许的最大边长（PSD 另有 30000 的上限，见 validateHeader）。
	psbMaxDimension = 300000
	psdMaxDimension = 30000
	psdMaxChannels  = 56
	// psdMaxLayerChannels 单层通道数上限（规范写 56 加隐藏通道，现实里按 64 拦）。
	psdMaxLayerChannels = 64

	// 通道 id：0.. 颜色，-1 透明，-2 用户遮罩，-3 真实用户遮罩。
	channelTransparency = -1
	channelUserMask     = -2
	channelRealUserMask = -3

	// 压缩方式（通道数据与合成图共用）。
	compressionRaw           uint16 = 0
	compressionRLE           uint16 = 1
	compressionZip           uint16 = 2
	compressionZipPrediction uint16 = 3

	// maxDecodedBytes 单次解码的字节预算，8 GiB：
	// 一张 30000² 的 RGB 合成图就是 2.7GB，2GB 的闸会把真实的 PSB 判成空图层。
	maxDecodedBytes int64 = 8 << 30
)

// 常用图像资源 id（Adobe 附录 A）。
const (
	resourceResolutionInfo uint16 = 1005
	resourceThumbnailPS4   uint16 = 1033
	resourceThumbnail      uint16 = 1036
	resourceICCProfile     uint16 = 1039
	resourceVersionInfo    uint16 = 1057
	resourceEXIF           uint16 = 1058
	resourceXMP            uint16 = 1060
)

// psdFile 一份解析完好的 PSD/PSB。字段读法见 psd_parse.go。
type psdFile struct {
	version       uint16 // 1 PSD / 2 PSB
	channels      uint16
	height        uint32
	width         uint32
	depth         uint16 // 1/8/16/32
	colorMode     uint16
	colorModeData []byte // 索引模式的 768 字节调色板在这里

	resources []psdResource

	// 图层
	mergedAlpha bool // 图层计数为负：合成图第一个多余通道是合成结果的透明度
	layers      []psdLayer
	// layersFromGlobalBlock 图层信息住在 Lr16/Lr32/Layr 全局块里（16/32 位文件常见）。
	layersFromGlobalBlock bool
	// layerInfoPresent layer info 段真的在场（哪怕图层数为 0）。
	// 合成图有没有 alpha 就看它：没有 layer info 的文件，多余通道就是合成图的 alpha；
	// 有的话由那个负数的图层计数说了算。少了这一格，「0 图层的 PSD」会被判成带 alpha。
	layerInfoPresent bool
	// layerInfoBroken layer info 在场但读不动：文件按「只有合成图」继续可用，调用方必须能问出来。
	layerInfoBroken bool
	globalLayerMask []byte
	globalBlocks    []psdBlock

	imageCompression uint16
	imageData        []byte // 合成图的编码字节，到文件尾
}

func (f *psdFile) isPSB() bool { return f.version == psdVersionPSB }

// psdResource 一段图像资源，data 不含尾部补齐。
type psdResource struct {
	signature string
	id        uint16
	name      string
	data      []byte
}

func (f *psdFile) resource(id uint16) (psdResource, bool) {
	for _, r := range f.resources {
		if r.id == id {
			return r, true
		}
	}
	return psdResource{}, false
}

// iccProfile 资源 1039 的原始 ICC 字节。
func (f *psdFile) iccProfile() []byte {
	if r, ok := f.resource(resourceICCProfile); ok {
		return r.data
	}
	return nil
}

func (f *psdFile) xmp() []byte {
	if r, ok := f.resource(resourceXMP); ok {
		return r.data
	}
	return nil
}

// dpi 资源 1005 的 16.16 定点水平分辨率；没有资源就回 0（＝未知，不是 72）。
func (f *psdFile) dpi() float64 {
	r, ok := f.resource(resourceResolutionInfo)
	if !ok || len(r.data) < 8 {
		return 0
	}
	fixed := binary.BigEndian.Uint32(r.data[0:4])
	if binary.BigEndian.Uint16(r.data[4:6]) != 1 {
		// 单位 2＝每厘米：换算成 DPI，调用方只有一枚 DPI 字段可用。
		return float64(fixed) / 65536.0 * 2.54
	}
	return float64(fixed) / 65536.0
}

// hasRealMergedData 资源 1057 的那个标志：假时合成图是旧缓存，
// Photoshop 自己也会重算——这是「导出的 PNG 看着和屏幕上不一样」的根因，必须能问出来。
func (f *psdFile) hasRealMergedData() *bool {
	r, ok := f.resource(resourceVersionInfo)
	if !ok || len(r.data) < 4 {
		return nil
	}
	// 版本 u32，随后是 has-real-merged-data 的 u32（1=有）。
	v := binary.BigEndian.Uint32(r.data[4:8])
	got := v != 0
	return &got
}

// psdBlock 一段标注块（8BIM/8B64 + 4 字节键 + 长度 + 数据）。
type psdBlock struct {
	signature string
	key       string
	data      []byte
}

func findBlock(blocks []psdBlock, key string) (psdBlock, bool) {
	for _, b := range blocks {
		if b.key == key {
			return b, true
		}
	}
	return psdBlock{}, false
}

// psdLayer 一条图层记录。遮罩记录只留原始字节：
// 长记录（含遮罩参数/真实遮罩字段）的两种字段顺序在规范与 Photoshop 之间就不一致，
// 这边只按 20 字节的简单形式读矩形与默认色，多出来的部分原样带着并在 Meta 里说明。
type psdLayer struct {
	top        int32
	left       int32
	bottom     int32
	right      int32
	channels   []psdChannel
	blendKey   string
	opacity    uint8
	clipping   uint8
	flags      uint8
	maskData   []byte
	blocks     []psdBlock
	legacyName string
}

func (l *psdLayer) rect() image.Rectangle {
	return image.Rect(int(l.left), int(l.top), int(l.right), int(l.bottom))
}

// size 图层矩形的宽高；负矩形（右小于左）按空处理，不猜绝对值。
func (l *psdLayer) size() (int, int) {
	w := int64(l.right) - int64(l.left)
	h := int64(l.bottom) - int64(l.top)
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	return int(w), int(h)
}

func (l *psdLayer) channel(id int16) (psdChannel, bool) {
	for _, c := range l.channels {
		if c.id == id {
			return c, true
		}
	}
	return psdChannel{}, false
}

// hidden 标志位 1：图层被隐藏。
func (l *psdLayer) hidden() bool { return l.flags&0x02 != 0 }

// name 图层名：优先 luni 的 Unicode 名，退到 Pascal 旧名。
func (l *psdLayer) name() string {
	if b, ok := findBlock(l.blocks, "luni"); ok {
		if s, ok := psdUnicodeString(b.data); ok {
			return s
		}
	}
	return l.legacyName
}

// sectionType lsct/lsdk 的分组类型；没有块时是普通图层。
func (l *psdLayer) sectionType() spi.LayerKind {
	b, ok := findBlock(l.blocks, "lsct")
	if !ok {
		b, ok = findBlock(l.blocks, "lsdk")
		if !ok {
			return spi.LayerPlain
		}
	}
	if len(b.data) < 4 {
		return spi.LayerPlain
	}
	switch binary.BigEndian.Uint32(b.data[0:4]) {
	case 1:
		return spi.LayerOpenFolder
	case 2:
		return spi.LayerClosedFolder
	case 3:
		return spi.LayerBoundingDivider
	}
	return spi.LayerPlain
}

func (l *psdLayer) hasMask() bool {
	_, user := l.channel(channelUserMask)
	_, real := l.channel(channelRealUserMask)
	return user || real || len(l.maskData) >= 20
}

// maskDefaultColor 遮罩矩形外的默认值（0 或 255）。
func (l *psdLayer) maskDefaultColor() uint8 {
	if len(l.maskData) < 20 {
		return 0
	}
	return l.maskData[18]
}

// maskDisabled 遮罩标志位 1。
func (l *psdLayer) maskDisabled() bool {
	return len(l.maskData) >= 20 && l.maskData[19]&0x02 != 0
}

// channelRect 某通道实际覆盖的矩形：颜色与透明用图层矩形，-2/-3 用遮罩矩形。
func (l *psdLayer) channelRect(id int16) image.Rectangle {
	if id == channelUserMask || id == channelRealUserMask {
		if len(l.maskData) >= 16 {
			top := int32(binary.BigEndian.Uint32(l.maskData[0:4]))
			left := int32(binary.BigEndian.Uint32(l.maskData[4:8]))
			bottom := int32(binary.BigEndian.Uint32(l.maskData[8:12]))
			right := int32(binary.BigEndian.Uint32(l.maskData[12:16]))
			return image.Rect(int(left), int(top), int(right), int(bottom))
		}
	}
	return l.rect()
}

// psdChannel 一条通道数据，data 是压缩后的原始字节。
type psdChannel struct {
	id          int16
	compression uint16
	present     bool // 长度字段为 0＝这一层没有这段数据
	data        []byte
}

// blendModeNames 4 字节混合模式键 → 可读名。表是唯一的出处：
// 读侧（PSD 图层清单）与任何写侧都从这里取，抄第二遍就会出现「面板里的名字和文件里的键对不上」。
var blendModeNames = map[string]string{
	"pass": "pass-through",
	"norm": "normal",
	"diss": "dissolve",
	"dark": "darken",
	"mul ": "multiply",
	"idiv": "color burn",
	"lbrn": "linear burn",
	"dkCl": "darker color",
	"lite": "lighten",
	"scrn": "screen",
	"div ": "color dodge",
	"lddg": "linear dodge",
	"lgCl": "lighter color",
	"over": "overlay",
	"sLit": "soft light",
	"hLit": "hard light",
	"vLit": "vivid light",
	"lLit": "linear light",
	"pLit": "pin light",
	"hMix": "hard mix",
	"diff": "difference",
	"smud": "exclusion",
	"fsub": "subtract",
	"fdiv": "divide",
	"hue ": "hue",
	"sat ": "saturation",
	"colr": "color",
	"lum ": "luminosity",
}

// blendModeName 键 → 可读名；未知键原样回吐（带引号），因为「未知」本身就是要给人看的事实。
func blendModeName(key string) string {
	if name, ok := blendModeNames[key]; ok {
		return name
	}
	return fmt.Sprintf("unknown(%q)", key)
}

// psdUnicodeString 读 Photoshop 的 Unicode 串：u32 码元数 + UTF-16BE 码元。
func psdUnicodeString(b []byte) (string, bool) {
	if len(b) < 4 {
		return "", false
	}
	n := int(binary.BigEndian.Uint32(b[0:4]))
	if n < 0 || 4+n*2 > len(b) {
		return "", false
	}
	units := make([]uint16, 0, n)
	for i := 0; i < n; i++ {
		units = append(units, binary.BigEndian.Uint16(b[4+i*2:6+i*2]))
	}
	// 尾部可能带 NUL 终止符，Photoshop 两种写法都见过。
	for len(units) > 0 && units[len(units)-1] == 0 {
		units = units[:len(units)-1]
	}
	return strings.TrimRight(string(utf16.Decode(units)), "\x00"), true
}

// decodeLegacyName Pascal 旧名：合法 UTF-8 时直接用，否则按 Latin-1 逐字节展开
// （老文件里的 é 存成 0xE9，整串当 UTF-8 解会得到替换字符）。
func decodeLegacyName(b []byte) string {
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
