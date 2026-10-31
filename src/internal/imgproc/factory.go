// 工厂：把 impl 里的各实现装进注册表，装配处不再抄一遍能力清单。
package imgproc

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/imgproc/impl"
	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// 装配遍历用的笛卡尔积。
//
// 顺序在这里不参与语义，参与语义的是 RegisterAll 里实现挂载的先后——
// 那张表的顺序就是回退顺序，别按字母序「整理」它。
var (
	factoryCaps    = []spi.Capability{spi.CapDecode, spi.CapEncode, spi.CapInspect}
	factoryFormats = spi.AllFormats
)

// Engines 本模块的实现清单，按回退优先级排列。
//
// PSD 排第一不是为了选路（每档只管自己的格式），是为了 Matrix 与错误文案里的展示顺序稳定：
// 分层文档是本模块存在的理由，它在面板上永远排第一格。
func Engines() []spi.Codec {
	out := []spi.Codec{impl.NewPSDEngine()}
	return append(out, impl.NewFlatEngines()...)
}

// NewDefault 装配一台注册表：每个实现自报它覆盖的 (能力, 格式)，工厂照单挂上。
//
// 能力组合由实现自己的 Supports 说清楚——装配处抄一遍清单就多一次抄错的机会，
// 而抄错的后果是「某格看起来有这条实现，取出来却是 ErrUnsupportedCap」。
func NewDefault() *Registry {
	r := NewRegistry()
	for _, c := range Engines() {
		r.RegisterAll(c, factoryCaps, factoryFormats)
	}
	return r
}

var (
	defaultOnce sync.Once
	defaultReg  *Registry
)

// Default 进程级共享注册表（惰性装配、只装一次）。
//
// 用它而不是每次 new 的理由：实现全是没有状态的纯函数包装，
// 而一次装配要建八张能力表——热路径上重复 new 只会把延迟摊进用户的第一次转换。
func Default() *Registry {
	defaultOnce.Do(func() { defaultReg = NewDefault() })
	return defaultReg
}
