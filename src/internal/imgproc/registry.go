// Package imgproc 是图像处理模块的唯一出口：按「能力 × 格式」选路的注册表、工厂与函数式 API。
//
// 为什么按能力建两级表而不是按格式建一张表：同一格式在两档能力上彼此独立——
// PSD 能读、永远不该由本模块回写（回写要保住整棵图层树与混合区间，是另一张风险表）；
// WebP 在本机能解不能编（x/image 没有编码器）。
// 一张 format→codec 的表表达不了这个形状，只能把不支持的组合塞成运行期 if。
//
// 移植来源：photocraft 的 photocraft-psd（PSD/PSB 读侧）与 photocraft-codecs（扁平格式转换）。
// 那边是 Rust + 静态 Format 枚举分派，这边换成 Go 的实现类 + 注册表，
// 判据逐条对齐：负数图层计数＝合成图带 alpha、图层信息可住在 Lr16/Lr32/Layr 全局块、
// PackBits 行溢出必须报错而不是截断、zlib 产出长度必须与声明两侧都相等。
package imgproc

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// Cell 能力矩阵的一格，前端面板与排查都读它。
type Cell struct {
	Format  spi.Format
	Cap     spi.Capability
	Engines []string // 按回退顺序；空表示这一格没有可用实现
}

// Registry 能力 × 格式 → 有序实现列表。
//
// 注册顺序就是回退顺序，所以工厂里 Register 的先后有语义，
// 别按字母序「整理」它——把兜底实现排到第一位会让高保真那条永远轮不上。
type Registry struct {
	byCap map[spi.Capability]map[spi.Format][]spi.Codec
}

// NewRegistry 空注册表。
func NewRegistry() *Registry {
	return &Registry{byCap: map[spi.Capability]map[spi.Format][]spi.Codec{}}
}

// Register 把一个实现挂到 (cap, format) 这一格的队尾。
func (r *Registry) Register(cap spi.Capability, format spi.Format, c spi.Codec) {
	m, ok := r.byCap[cap]
	if !ok {
		m = map[spi.Format][]spi.Codec{}
		r.byCap[cap] = m
	}
	for _, existing := range m[format] {
		if existing.Name() == c.Name() {
			return // 同名实现不重复挂，装配图被调用两次也不会让回退链变长
		}
	}
	m[format] = append(m[format], c)
}

// RegisterAll 按实现自报的能力与格式挂载。
// 能力组合由实现自己的 Supports 说清楚，装配处不再抄一遍清单（抄一次就多一次会抄错的机会）。
func (r *Registry) RegisterAll(c spi.Codec, caps []spi.Capability, formats []spi.Format) {
	for _, cp := range caps {
		for _, f := range formats {
			if c.Supports(cp, f) {
				r.Register(cp, f, c)
			}
		}
	}
}

// Pick 该格可用的实现，按回退顺序。
//
// 格式整族不支持时返回 ErrUnsupportedFormat、只是「实现此刻不可用」返回 ErrCodecUnavailable，
// 两者不能混成一个错误：前者的解法是换格式、后者是补引擎，给用户看的话不一样。
func (r *Registry) Pick(cap spi.Capability, format spi.Format) ([]spi.Codec, error) {
	if !knownFormat(format) {
		return nil, spi.UnsupportedFormat(format)
	}
	m, ok := r.byCap[cap]
	if !ok {
		return nil, spi.UnsupportedCap(cap, format)
	}
	cands := m[format]
	if len(cands) == 0 {
		return nil, spi.UnsupportedCap(cap, format)
	}
	var out []spi.Codec
	for _, c := range cands {
		if c.Available() {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s 处理 .%s 的实现此刻都不可用（%s）",
			spi.ErrCodecUnavailable, cap, format, joinNames(cands))
	}
	return out, nil
}

// Decode 字节 → 位图，按注册顺序回退，并把最终采用的实现名记进 Meta.Codec。
//
// 记账是这条链存在的理由：同一个文件两次转换结果不同时，唯一的解释线索就是
// 「这次实际用了哪个实现」——没有它，这类问题查不动。
func (r *Registry) Decode(data []byte, format spi.Format, o spi.DecodeOptions) (*spi.Bitmap, error) {
	cands, err := r.Pick(spi.CapDecode, format)
	if err != nil {
		return nil, err
	}
	return r.decodeWith(cands, data, format, o)
}

func (r *Registry) decodeWith(cands []spi.Codec, data []byte, format spi.Format, o spi.DecodeOptions) (*spi.Bitmap, error) {
	var lastErr error
	tried := make([]string, 0, len(cands))
	for _, c := range cands {
		b, err := c.Decode(data, o)
		if err == nil {
			if b.Meta.Codec == "" {
				b.Meta.Codec = c.Name()
			}
			b.Meta.Format = format
			return b, nil
		}
		if isUnsupported(err) {
			return nil, err
		}
		lastErr, tried = err, append(tried, c.Name())
	}
	return nil, fmt.Errorf(".%s 解码失败（已依次尝试 %s）：%w", format, strings.Join(tried, " → "), lastErr)
}

// Encode 位图 → 字节。
func (r *Registry) Encode(b *spi.Bitmap, format spi.Format, o spi.EncodeOptions) ([]byte, error) {
	cands, err := r.Pick(spi.CapEncode, format)
	if err != nil {
		return nil, err
	}
	var lastErr error
	tried := make([]string, 0, len(cands))
	for _, c := range cands {
		out, err := c.Encode(b, o)
		if err == nil {
			return out, nil
		}
		if isUnsupported(err) {
			return nil, err
		}
		lastErr, tried = err, append(tried, c.Name())
	}
	return nil, fmt.Errorf(".%s 编码失败（已依次尝试 %s）：%w", format, strings.Join(tried, " → "), lastErr)
}

// Inspect 只读结构信息，不解像素。
func (r *Registry) Inspect(data []byte, format spi.Format) (*spi.Meta, error) {
	cands, err := r.Pick(spi.CapInspect, format)
	if err != nil {
		return nil, err
	}
	var lastErr error
	tried := make([]string, 0, len(cands))
	for _, c := range cands {
		m, err := c.Inspect(data)
		if err == nil {
			if m.Codec == "" {
				m.Codec = c.Name()
			}
			m.Format = format
			return m, nil
		}
		if isUnsupported(err) {
			return nil, err
		}
		lastErr, tried = err, append(tried, c.Name())
	}
	return nil, fmt.Errorf(".%s 结构查看失败（已依次尝试 %s）：%w", format, strings.Join(tried, " → "), lastErr)
}

// Conversion 一次格式转换的结果：产物字节 + 源与目标的结构事实 + 会丢什么。
//
// Warnings 不是可选装饰：转换本身几乎总是有损的（降到 8 位、压掉 alpha、图层树没了），
// 调用方要能把「这次丢了什么」原话回给用户，而不是让用户自己对着输出图找。
type Conversion struct {
	Data     []byte
	Format   spi.Format
	Source   *spi.Meta
	Warnings []string
}

// Convert 源字节 → 目标格式字节：解码走源格式的回退链，编码走目标的，两头各自记账。
//
// 保真告警在动手之前就拼好：让调用方先看到「这次要丢 alpha」再决定是否加 Background 重跑，
// 比写完文件再回头解释黑边从哪来便宜得多。
func (r *Registry) Convert(src []byte, from, to spi.Format, dec spi.DecodeOptions, enc spi.EncodeOptions) (*Conversion, error) {
	cands, err := r.Pick(spi.CapDecode, from)
	if err != nil {
		return nil, err
	}
	// 两头都定了才开始解像素：先解再拒的话，一张 2GB 的 PSD 会因为「目标是 webp」
	// 这种压根写不出的组合被整份解一遍，用户等到超时才看到一句不支持。
	if _, err := r.Pick(spi.CapEncode, to); err != nil {
		return nil, err
	}
	bitmap, err := r.decodeWith(cands, src, from, dec)
	if err != nil {
		return nil, err
	}
	out := &Conversion{Format: to, Source: &bitmap.Meta, Warnings: append([]string{}, bitmap.Meta.Warnings...)}
	out.Warnings = append(out.Warnings, spi.Fidelity(from, to, &bitmap.Meta)...)
	data, err := r.Encode(bitmap, to, enc)
	if err != nil {
		return nil, err
	}
	out.Data = data
	return out, nil
}

// Layered 该格式有没有分层读取器（PSD/PSB 才有）。取不到是「这个格式没有图层」，不是一句错误。
func (r *Registry) Layered(format spi.Format) (spi.Layered, bool) {
	cands, err := r.Pick(spi.CapDecode, format)
	if err != nil {
		return nil, false
	}
	for _, c := range cands {
		if l, ok := c.(spi.Layered); ok {
			return l, true
		}
	}
	return nil, false
}

// ResolveFormat 定格式：先看后缀，后缀不认再用文件头兜底。
//
// 兜底命中必须让调用方知道（返回 via 说明来源）：按魔数选实现意味着
// 一个叫 data.bin 的文件可能被当成 PSD 打开，这条事实要进 Warnings，否则「格式哪来的」查不动。
func (r *Registry) ResolveFormat(path string, head []byte) (format spi.Format, via string) {
	if f := spi.FormatOfExt(spi.ExtOf(path)); f != "" {
		return f, "ext"
	}
	if f := r.detectByMagic(head); f != "" {
		return f, "magic"
	}
	return "", ""
}

// detectByMagic 让每条实现自己认签名，而不是只用包级魔数表：
// 同一档魔数（PSD/PSB）里怎么分两档只有实现自己说得准，表只能给粗判。
func (r *Registry) detectByMagic(head []byte) spi.Format {
	seen := map[spi.Format]bool{}
	var caps = []spi.Capability{spi.CapDecode, spi.CapInspect}
	for _, cap := range caps {
		for _, f := range spi.AllFormats {
			if seen[f] {
				continue
			}
			cands, err := r.Pick(cap, f)
			if err != nil {
				continue
			}
			seen[f] = true
			for _, c := range cands {
				if c.Detect(head) == f {
					return f
				}
			}
		}
	}
	return ""
}

// Matrix 全部 (format, cap) 格的可用实现名单，顺序跟 spi.AllFormats（面板与文案的展示顺序）。
//
// 不按格式名的字母序排：那张表是「Photoshop 文档排第一格」这一条承诺的唯一兑现处，
// 字母序会把 psd 挤到 png 之后，而面板照抄 Matrix 的顺序。
func (r *Registry) Matrix() []Cell {
	out := make([]Cell, 0, len(spi.AllFormats)*3)
	for _, f := range spi.AllFormats {
		for _, cap := range []spi.Capability{spi.CapDecode, spi.CapEncode, spi.CapInspect} {
			list := r.byCap[cap][f]
			if len(list) == 0 {
				continue
			}
			cell := Cell{Format: f, Cap: cap}
			for _, c := range list {
				if !c.Available() {
					continue
				}
				cell.Engines = append(cell.Engines, c.Name())
			}
			out = append(out, cell)
		}
	}
	return out
}

// knownFormat 本模块认得的格式集合，唯一出处是 spi.AllFormats。
// 新增一档只改引擎不改那张表的话，注册表会在 Pick 处直接判「格式不支持」，
// 而那条错误看着像用户传错了文件。
func knownFormat(format spi.Format) bool {
	for _, f := range spi.AllFormats {
		if f == format {
			return true
		}
	}
	return false
}

// isUnsupported 结构性事实（这档操作这个格式压根不支持）而非本次尝试的失败。
// 只有前者值得让回退链短路——换下一个实现不会改变格式本身支不支持。
func isUnsupported(err error) bool {
	return errors.Is(err, spi.ErrUnsupportedFormat) || errors.Is(err, spi.ErrUnsupportedCap)
}

func joinNames(cs []spi.Codec) string {
	names := make([]string, 0, len(cs))
	for _, c := range cs {
		names = append(names, c.Name())
	}
	return strings.Join(names, " / ")
}
