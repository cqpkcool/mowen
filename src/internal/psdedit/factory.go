// Package psdedit 是 PSD/PSB 编辑档的唯一出口：构建注册表并对外分派。
//
// 装配处不再抄一遍能力清单：Engines() 列出实现，NewDefault() 装进注册表，
// Default() 给一份惰性单例——与 docproc / wordproc / imgproc 同一形状。
package psdedit

import (
	"errors"
	"sync"

	"github.com/mowen/mowen-go/src/internal/psdedit/impl"
	"github.com/mowen/mowen-go/src/internal/psdedit/spi"
)

// Engines 当前可用的编辑档实现。
func Engines() []spi.Engine { return []spi.Engine{impl.NewEngine()} }

// NewDefault 把 Engines 装进一份新注册表。
func NewDefault() *Registry {
	r := NewRegistry()
	for _, e := range Engines() {
		r.Register(e)
	}
	return r
}

var (
	defaultOnce sync.Once
	def         *Registry
)

// Default 默认注册表（惰性单例）。
func Default() *Registry {
	defaultOnce.Do(func() { def = NewDefault() })
	return def
}

// Registry 按 (动作类别 × 容器格式) 分派编辑能力。
type Registry struct {
	creators []engineFmt
	editors  []engineFmt
}

// engineFmt 一条实现 + 它负责的格式。
type engineFmt struct {
	e   spi.Engine
	fmt spi.Format
}

// NewRegistry 空注册表。
func NewRegistry() *Registry { return &Registry{} }

// Register 把一个实现挂到它负责的全部格式上（PSD 与 PSB 同一套字节逻辑）。
func (r *Registry) Register(e spi.Engine) {
	if e == nil || !e.Available() {
		return
	}
	for _, f := range []spi.Format{spi.FormatPSD, spi.FormatPSB} {
		r.creators = append(r.creators, engineFmt{e: e, fmt: f})
		r.editors = append(r.editors, engineFmt{e: e, fmt: f})
	}
}

// Engines 已注册的实现名，按去重后的顺序（供诊断与测试用）。
func (r *Registry) Engines() []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range r.editors {
		if !seen[c.e.Name()] {
			seen[c.e.Name()] = true
			out = append(out, c.e.Name())
		}
	}
	return out
}

// pick 新建档：按格式挑实现。回退判据只有一条——
// 实现自己说「做不了」才试下一个（结构性事实短路）。
func (r *Registry) pick(list []engineFmt, f spi.Format) (spi.Engine, error) {
	for _, c := range list {
		if c.fmt == f {
			return c.e, nil
		}
	}
	return nil, errors.New("psdedit: 没有能写 " + string(f) + " 的实现")
}

// Create 新建一份 PSD/PSB，返回落盘字节与报告。
func (r *Registry) Create(f spi.Format, req *spi.CreateRequest) ([]byte, *spi.Report, error) {
	e, err := r.pick(r.creators, f)
	if err != nil {
		return nil, nil, err
	}
	return e.Create(req)
}

// Edit 在一份已有 PSD 上施加动作后另存。
func (r *Registry) Edit(f spi.Format, inAbs string, req *spi.EditRequest, dstAbs string, o spi.SaveOptions) (*spi.Report, error) {
	e, err := r.pick(r.editors, f)
	if err != nil {
		return nil, err
	}
	return e.Edit(inAbs, req, dstAbs, o)
}

// Supported 目标路径的扩展名是否在这一档能写的范围里。
func (r *Registry) Supported(path string) error {
	f := spi.FormatOfPath(path)
	if f == "" {
		return errors.New("psdedit: 输出路径必须以 .psd 或 .psb 结尾")
	}
	if _, err := r.pick(r.editors, f); err != nil {
		return err
	}
	return nil
}
