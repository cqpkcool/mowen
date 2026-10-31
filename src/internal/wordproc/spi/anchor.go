// 锚点在排版侧的形状：块号 + 可选的 run 号。
package spi

import (
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// Target 一次操作的落点。Run<0＝块级（整段），带 Run＝该段内第几个文本 run。
//
// 为什么块级要单独存在：段内加粗只住在 run 级，块级替换会把整段文字合并进第一个 run，
// 局部格式当场没了。这是段级的定义而不是 bug，所以两种落点都必须给出来，
// 让调用方自己选（要保格式就给 run 级）。
type Target struct {
	Block int
	Run   int
}

// ParseAnchor 解析锚点串。规则来自 docproc/spi，本函数只是把 (块, run) 收成结构体。
func ParseAnchor(a string) (Target, error) {
	block, run, err := dpi.ParseBlockAnchor(a)
	if err != nil {
		return Target{}, err
	}
	return Target{Block: block, Run: run}, nil
}

// BlockOnly 块级锚点。
func BlockOnly(block int) Target { return Target{Block: block, Run: -1} }

func (t Target) String() string { return dpi.FormatBlockAnchor(t.Block, t.Run) }
