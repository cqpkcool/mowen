// Package docproc 是文档处理模块的唯一出口：按「能力 × 扩展名」选择引擎的注册表与工厂。
//
// 为什么按能力建两级表而不是按扩展名建一张表：同一格式在三种能力上的可行性彼此独立。
// xlsx 能读、能改单元格、但不该由 Markdown 整表重写（会掉公式与条件格式）；
// pdf 能读、永远不能被回写；docx 三档都成立。
// 一张 ext→engine 的表表达不了这个形状，只能把不支持的组合塞成运行期 if。
package docproc

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// Cell 能力矩阵的一格，前端面板与排查都读它。
type Cell struct {
	Ext     spi.Ext
	Cap     spi.Capability
	Engines []string // 按回退顺序；空表示这一格没有可用引擎
}

// Registry 能力 × 扩展名 → 有序引擎列表。
//
// 注册顺序就是回退顺序，所以工厂里 Register 的先后是有语义的，
// 别按字母序「整理」它——把兜底实现排到第一位会让高保真那条永远轮不上。
type Registry struct {
	byCap map[spi.Capability]map[spi.Ext][]spi.Engine
}

// NewRegistry 空注册表。
func NewRegistry() *Registry {
	return &Registry{byCap: map[spi.Capability]map[spi.Ext][]spi.Engine{}}
}

// Register 把一个引擎挂到 (cap, ext) 这一格的队尾。
func (r *Registry) Register(cap spi.Capability, ext spi.Ext, e spi.Engine) {
	m, ok := r.byCap[cap]
	if !ok {
		m = map[spi.Ext][]spi.Engine{}
		r.byCap[cap] = m
	}
	for _, existing := range m[ext] {
		if existing.Name() == e.Name() {
			return // 同名引擎不重复挂，装配图被调用两次也不会让回退链变长
		}
	}
	m[ext] = append(m[ext], e)
}

// RegisterAll 按引擎自报的能力与扩展名挂载。
// 能力组合由引擎自己的 Supports 说清楚，装配处不再抄一遍清单（抄一次就多一次会抄错的机会）。
func (r *Registry) RegisterAll(e spi.Engine, caps []spi.Capability, exts []spi.Ext) {
	for _, c := range caps {
		for _, x := range exts {
			if e.Supports(c, x) {
				r.Register(c, x, e)
			}
		}
	}
}

// Pick 该格可用的引擎，按回退顺序。
//
// 扩展名整族不支持时返回 nil＋ErrUnsupportedExt，调用方据此直接回人话；
// 只是「引擎都不可用」则返回 ErrEngineUnavailable，两者不能混成一个错误，
// 因为前者的解法是换格式、后者的解法是补引擎，用户看到的话不一样。
func (r *Registry) Pick(cap spi.Capability, ext spi.Ext) ([]spi.Engine, error) {
	if !knownExt(ext) {
		return nil, spi.UnsupportedExt(ext)
	}
	m, ok := r.byCap[cap]
	if !ok {
		return nil, spi.UnsupportedCap(cap, ext)
	}
	cands := m[ext]
	if len(cands) == 0 {
		return nil, spi.UnsupportedCap(cap, ext)
	}
	var out []spi.Engine
	for _, e := range cands {
		if e.Available() {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s 处理 .%s 的引擎此刻都不可用（%s）",
			spi.ErrEngineUnavailable, cap, ext, joinNames(cands))
	}
	return out, nil
}

// Read 把文档转成 Markdown，按注册顺序回退，并把最终采用的引擎名记进结果。
//
// 记账是这条链存在的理由：同一个文件两次转换结果不同时，
// 唯一的解释线索就是「这次实际用了哪个引擎」——没有它，这类问题查不动。
func (r *Registry) Read(path string, o spi.ReadOptions) (*spi.ReadResult, error) {
	ext := spi.ExtOf(path)
	cands, err := r.Pick(spi.CapRead, ext)
	if err != nil {
		return nil, err
	}
	var lastErr error
	tried := make([]string, 0, len(cands))
	for _, e := range cands {
		res, err := e.Read(path, o)
		if err == nil {
			if res.Engine == "" {
				res.Engine = e.Name()
			}
			return res, nil
		}
		// 「这一档这格式不支持」属于结构性事实，换下一个引擎也不会变，直接短路
		if isUnsupported(err) {
			return nil, err
		}
		lastErr = err
		tried = append(tried, e.Name())
	}
	return nil, fmt.Errorf(".%s 读取失败（已依次尝试 %s）：%w", ext, strings.Join(tried, " → "), lastErr)
}

// Write 由 Markdown 新建文档，目标扩展名决定选路。
func (r *Registry) Write(md string, dstAbs string, o spi.WriteOptions) error {
	ext := spi.ExtOf(dstAbs)
	cands, err := r.Pick(spi.CapWrite, ext)
	if err != nil {
		return err
	}
	var lastErr error
	tried := make([]string, 0, len(cands))
	for _, e := range cands {
		if err := e.Write(md, dstAbs, o); err != nil {
			if isUnsupported(err) {
				return err
			}
			lastErr, tried = err, append(tried, e.Name())
			continue
		}
		return nil
	}
	return fmt.Errorf(".%s 生成失败（已依次尝试 %s）：%w", ext, strings.Join(tried, " → "), lastErr)
}

// Patch 对文档做定点改写。
func (r *Registry) Patch(fileAbs string, edits []spi.Edit) (*spi.PatchReport, error) {
	ext := spi.ExtOf(fileAbs)
	cands, err := r.Pick(spi.CapPatch, ext)
	if err != nil {
		return nil, err
	}
	var lastErr error
	tried := make([]string, 0, len(cands))
	for _, e := range cands {
		rep, err := e.Patch(fileAbs, edits)
		if err == nil {
			return rep, nil
		}
		if isUnsupported(err) {
			return nil, err
		}
		lastErr, tried = err, append(tried, e.Name())
	}
	return nil, fmt.Errorf(".%s 定点改写失败（已依次尝试 %s）：%w", ext, strings.Join(tried, " → "), lastErr)
}

// Matrix 全部 (ext, cap) 格的可用引擎名单，按扩展名与能力排序，供面板稳定渲染。
func (r *Registry) Matrix() []Cell {
	exts := map[spi.Ext]bool{}
	for _, m := range r.byCap {
		for x := range m {
			exts[x] = true
		}
	}
	caps := []spi.Capability{spi.CapRead, spi.CapPatch, spi.CapWrite}
	var out []Cell
	for _, x := range sortedExtKeys(exts) {
		for _, c := range caps {
			list := r.byCap[c][x]
			if len(list) == 0 {
				continue
			}
			cell := Cell{Ext: x, Cap: c}
			for _, e := range list {
				if !e.Available() {
					continue
				}
				cell.Engines = append(cell.Engines, e.Name())
			}
			out = append(out, cell)
		}
	}
	return out
}

// knownExt 本模块认得的扩展名集合。新增一档要同时改这里与工厂，
// 只改引擎不改这里的话，注册表会在 Pick 处直接判「格式不支持」，而那条错误看着像用户传错了文件。
// .doc 在列：它由 docbin 只读，Write/Patch 那两格由引擎自己回 ErrUnsupportedCap。
// Excel 五形（xlsx/xlsm/xlt/xltm/xlam）整族在列：它们是同一套包，见 spi 那四条常量的注释。
func knownExt(ext spi.Ext) bool {
	switch ext {
	case spi.ExtDocx, spi.ExtXlsx, spi.ExtXlsm, spi.ExtXlt, spi.ExtXltm, spi.ExtXlam,
		spi.ExtPptx, spi.ExtPdf, spi.ExtDoc:
		return true
	}
	return false
}

func sortedExtKeys(m map[spi.Ext]bool) []spi.Ext {
	out := make([]spi.Ext, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// isUnsupported 结构性事实（这档操作这个格式压根不支持）而非本次尝试的失败。
// 只有前者值得让回退链短路——换下一个引擎不会改变格式本身支不支持。
func isUnsupported(err error) bool {
	return errors.Is(err, spi.ErrUnsupportedExt) || errors.Is(err, spi.ErrUnsupportedCap)
}

func joinNames(es []spi.Engine) string {
	names := make([]string, 0, len(es))
	for _, e := range es {
		names = append(names, e.Name())
	}
	return strings.Join(names, " / ")
}
