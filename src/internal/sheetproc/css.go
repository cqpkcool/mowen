// 一枚内联样式表：攒声明、去空值、拼成 style 属性的那串字节。
//
// 这一小段与 wordproc/impl 里那一份同形状而各留一份，是有意的而不是抄漏：那边的 type style
// 是 docx 那族的包私有件，把它抽成公共包会让「预览的 CSS 拼装」多出一个跨格式的共同依赖，
// 而这两族唯一可能同时改坏的地方（add 对空值的处理）已经各由自己那本测试钉住。
package sheetproc

import (
	"strings"
)

type style struct{ parts []string }

// add 只在有值时落笔：空串表示「文件里没说」，写出去就成了替文件编一个声明。
func (s *style) add(prop, val string) {
	if val == "" {
		return
	}
	s.parts = append(s.parts, prop+":"+val)
}

// force 明知值可能是 0 也必须写出来（sticky 的 left:0、z-index 那几枚）。
func (s *style) force(prop, val string) { s.parts = append(s.parts, prop+":"+val) }

func (s *style) Empty() bool { return len(s.parts) == 0 }

func (s *style) String() string { return strings.Join(s.parts, ";") }
