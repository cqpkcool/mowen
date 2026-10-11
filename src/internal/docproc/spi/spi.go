// Package spi 文档处理层的契约：能力枚举、Engine 接口、锚点语法与哨兵错误。
//
// 依赖方向恒为 spi ← ooxml ← impl ← docproc，本包只允许 stdlib，
// 这样任何引擎都能被单独引用与单独测试，不会被注册表反向拖进装配图。
package spi

import (
	"errors"
	"fmt"
	"strings"
)

// Capability 引擎能做的一类操作。按能力而不是按格式建注册表，
// 是因为同一格式在三种能力上的可行性彼此独立（xlsx 能读能改但版式重写会掉公式）。
type Capability string

const (
	// CapRead 文档 → Markdown（结构化，不是扁平纯文本）。
	CapRead Capability = "read"
	// CapWrite Markdown → 新建文档。
	CapWrite Capability = "write"
	// CapPatch 原地定点改写：只替换锚点命中的文本节点，其余 part 字节不动（保版式）。
	CapPatch Capability = "patch"
)

// Ext 文档扩展名（小写、不含点）。
type Ext string

const (
	ExtDocx Ext = "docx"
	ExtXlsx Ext = "xlsx"
	ExtPptx Ext = "pptx"
	ExtPdf  Ext = "pdf"
)

// 哨兵错误。工具层必须把它们翻成人话回给模型，
// 而不是吐空串——空串会让模型以为「这份文档没有内容」并继续往下编。
var (
	// ErrUnsupportedExt 该扩展名整族不支持（例如 .doc/.ppt/.xls 这些二进制旧格式）。
	ErrUnsupportedExt = errors.New("docproc: 不支持的文档格式")
	// ErrUnsupportedCap 该格式支持，但这一档能力不支持（例如 pdf 读、xlsx 由 Markdown 整表重写）。
	ErrUnsupportedCap = errors.New("docproc: 该格式不支持此操作")
	// ErrEngineUnavailable 引擎存在但本机跑不起来（缺外部程序、模型未就绪）。
	ErrEngineUnavailable = errors.New("docproc: 转换引擎当前不可用")
	// ErrAnchorNotFound 锚点在文档里不存在（文档被换过或索引算错）。
	ErrAnchorNotFound = errors.New("docproc: 定位不到该锚点")
	// ErrAnchorStale 锚点在，但当前文本与 Edit.OldText 不一致——文档已被并发改过。
	// 拒改而不是照改：定点改写没有结构可校验，文本不符就是唯一的安全边界。
	ErrAnchorStale = errors.New("docproc: 锚点当前内容与预期不一致，未做任何修改")
)

// 锚点语法（CapPatch 的定位键，也出现在 Read 出来的 Markdown 里）。
//
//	段落：  p:12              文档正文第 12 个块（标题/段落/列表项/表格单元格各算一块）
//	跨 run： p:12.r:3          该段第 3 个文本 run —— 段内加粗只存在于 run 级，
//	                          段级替换会合并 run 并沿用首 run 格式，两者必须都给出来
//	幻灯片： s:2 / s:2.p:1 / s:2.p:1.r:0
//	单元格： B3                xlsx 的 A1 记法
const (
	SepBlock = ":"
	SepRun   = ".r:"
	SepSlide = ".p:"
)

// Edit 一次定点改写。
type Edit struct {
	Anchor  string
	OldText string // 空串＝不校验；非空则当前文本必须逐字相等，否则 ErrAnchorStale
	NewText string
}

// DocMeta 转换过程的事实记录，前端芯片与排查都读它。
type DocMeta struct {
	Format    string
	Blocks    int
	Pages     int
	Slides    int
	Sheets    []string
	Warnings  []string // 「样式无法识别，按普通段落处理」这类，必须可见
	MediaRefs []string // 抽出的媒体相对路径
}

// ReadResult 一次读取的完整产出。
type ReadResult struct {
	Markdown string
	Engine   string // 最终采用的引擎名：回退链必须记账，否则「同一个文件两次结果不同」无从解释
	Meta     DocMeta
}

// WriteOptions 新建文档的可选项。
type WriteOptions struct {
	Title string
}

// PatchReport 定点改写的逐条结果。
type PatchReport struct {
	Applied []string
	Skipped []SkippedEdit
}

// SkippedEdit 一条没落地的改写及其原因。
type SkippedEdit struct {
	Anchor string
	Reason string
}

// AddApplied 记录一条成功落地。
func (r *PatchReport) AddApplied(anchor string) {
	r.Applied = append(r.Applied, anchor)
}

// AddSkipped 记录一条跳过，原因用人话（模型会读）。
func (r *PatchReport) AddSkipped(anchor, reason string) {
	r.Skipped = append(r.Skipped, SkippedEdit{Anchor: anchor, Reason: reason})
}

// ReadOptions 读取的可选项。
type ReadOptions struct {
	// MaxBlocks 超过则截断并在 Warnings 里说明；0＝不限。
	MaxBlocks int
	// Anchors 为真时每块前缀一枚 HTML 注释锚点（<!--p:12-->）。
	// agent 要定点改写就必须有它；给人看或回写文档时用 StripAnchors 去掉。
	Anchors bool
	// AssetDir 非空时把内嵌媒体抽到该目录，Markdown 用相对路径引用。
	AssetDir string
}

// anchorPrefix 锚点注释的起始形状，StripAnchors 与工具层校验共用。
var anchorPrefix = "<!--"

// StripAnchors 去掉 Markdown 里所有锚点注释。
// 导出给回写与预览用：注释留在正文里会被写进新生成的文档，用户看得见。
func StripAnchors(md string) string {
	var b strings.Builder
	for _, line := range strings.Split(md, "\n") {
		b.WriteString(stripAllAnchors(line))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// stripAllAnchors 删掉一行里所有形如 <!--p:12--> / <!--p:12.r:3--> / <!--s:2.p:1--> 的锚点注释。
// 只认「p:/s: 开头且内含 :」的注释，别的 HTML 注释原样留着——那是文档内容，不是我们的记号。
func stripAllAnchors(line string) string {
	for {
		i := strings.Index(line, anchorPrefix)
		if i < 0 {
			return line
		}
		rest := line[i+4:]
		j := strings.Index(rest, "-->")
		if j < 0 {
			return line
		}
		body := rest[:j]
		if !isAnchorBody(body) {
			return line
		}
		line = line[:i] + rest[j+3:]
	}
}

func isAnchorBody(s string) bool {
	if s == "" || (s[0] != 'p' && s[0] != 's') {
		return false
	}
	return strings.Contains(s, SepBlock)
}

// Engine 一档实现：格式族 + 能力子集 + 自检可用性。
//
// 三个方法都允许返回哨兵错误，调用方靠 errors.Is 分流；
// 不支持的组合一律返回 ErrUnsupportedCap/ErrUnsupportedExt，不得 panic、不得静默返回空。
type Engine interface {
	// Name 引擎标识（native / pandoc / …），进 ReadResult.Engine。
	Name() string
	// Available 本机现在能不能用（外部程序在不在、模型就绪与否）。
	Available() bool
	// Supports 该引擎是否覆盖 (cap, ext) 这一格。
	Supports(cap Capability, ext Ext) bool
	// Read 读取 inAbs 指向的文档，产出 Markdown。
	Read(inAbs string, o ReadOptions) (*ReadResult, error)
	// Write 由 md 新建一份文档落到 dstAbs。
	Write(md string, dstAbs string, o WriteOptions) error
	// Patch 对 fileAbs 做定点改写，其余 part 不动。
	Patch(fileAbs string, edits []Edit) (*PatchReport, error)
}

// BaseEngine 供各实现嵌入：给出本引擎覆盖的能力与扩展名，并默认「不可用＝恒可用」。
type BaseEngine struct {
	name string
	exts []Ext
	caps []Capability
	// availability 为 nil 时 Available 恒真（纯 Go 引擎没有外部前置条件）。
	availability func() bool
}

// NewBaseEngine 构造引擎底座。
func NewBaseEngine(name string, exts []Ext, caps []Capability, avail func() bool) *BaseEngine {
	return &BaseEngine{name: name, exts: exts, caps: caps, availability: avail}
}

func (b *BaseEngine) Name() string { return b.name }

func (b *BaseEngine) Available() bool {
	if b.availability == nil {
		return true
	}
	return b.availability()
}

func (b *BaseEngine) Supports(cap Capability, ext Ext) bool {
	okCap := false
	for _, c := range b.caps {
		if c == cap {
			okCap = true
			break
		}
	}
	if !okCap {
		return false
	}
	for _, e := range b.exts {
		if e == ext {
			return true
		}
	}
	return false
}

// ExtOf 从路径取归一化扩展名（小写、去点）。
// 空结果让调用方直接落进 ErrUnsupportedExt，而不是拿一个空 Ext 去查表。
func ExtOf(path string) Ext {
	i := strings.LastIndex(path, ".")
	if i < 0 || i == len(path)-1 {
		return ""
	}
	return Ext(strings.ToLower(path[i+1:]))
}

// UnsupportedExt 统一的「格式不支持」错误文案，带上实际扩展名。
func UnsupportedExt(ext Ext) error {
	return fmt.Errorf("%w: .%s（支持 docx / pptx / xlsx / pdf；旧二进制格式 .doc/.ppt/.xls 不支持）",
		ErrUnsupportedExt, ext)
}

// UnsupportedCap 统一的「这一档操作不支持」错误文案。
func UnsupportedCap(cap Capability, ext Ext) error {
	return fmt.Errorf("%w: %s 不支持对 .%s 做此操作", ErrUnsupportedCap, cap, ext)
}
