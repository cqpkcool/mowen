// 工厂：把 impl 里的各引擎装进注册表，装配处不再抄一遍能力清单。
package docproc

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/docproc/impl"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// 装配遍历用的笛卡尔积。
//
// 顺序在这里不参与语义，参与语义的是 RegisterAll 里引擎挂载的先后——
// 那张表的顺序就是回退顺序，别按字母序「整理」它。
var (
	factoryCaps = []spi.Capability{spi.CapRead, spi.CapPatch, spi.CapWrite}
	// Excel 五形同批登记：少一行，注册表就在那四格上回「格式不支持」，而引擎其实读得动。
	factoryExts = []spi.Ext{spi.ExtDocx, spi.ExtPptx,
		spi.ExtXlsx, spi.ExtXlsm, spi.ExtXlt, spi.ExtXltm, spi.ExtXlam,
		spi.ExtPdf, spi.ExtDoc}
)

// Engines 本模块的引擎清单，按回退优先级排列。
//
// 现在每格只有一条原生实现，这张表仍是唯一的出处：加一条外部引擎（例如 pandoc 兜底）
// 只改这里，装配与测试都跟着走，不需要在调用方补 if。
func Engines() []spi.Engine {
	return []spi.Engine{
		impl.NewDocxEngine(),
		impl.NewDocEngine(),
		impl.NewXlsxEngine(),
		impl.NewPptxEngine(),
		impl.NewPDFEngine(),
	}
}

// NewDefault 装配一台注册表：每个引擎自报它覆盖的 (能力, 扩展名)，工厂照单挂上。
//
// 能力组合由引擎自己的 Supports 说清楚——装配处抄一遍清单就多一次抄错的机会，
// 而抄错的后果是「某格看起来有引擎，取出来却是 ErrUnsupportedCap」。
func NewDefault() *Registry {
	r := NewRegistry()
	for _, e := range Engines() {
		r.RegisterAll(e, factoryCaps, factoryExts)
	}
	return r
}

var (
	defaultOnce   sync.Once
	defaultEngine *Registry
)

// Default 进程级注册表。
//
// 用一次性的构造而不是每次 NewDefault：注册表本身无状态，但反复装配会让
// 「同一文件两次转换走了不同引擎」这类问题多一个无从排除的变量。
func Default() *Registry {
	defaultOnce.Do(func() { defaultEngine = NewDefault() })
	return defaultEngine
}
