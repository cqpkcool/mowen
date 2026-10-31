// 一枚内联样式表：攒声明、去空值、拼成 style 属性的那串字节。
//
// 与 sheetproc/wordproc 各留一份是有意抄录（那边 css.go 顶部同样写了这条理由）：
// 把「预览的 CSS 拼装」抽成公共包，会让三族之间多出一个跨格式的共同依赖，
// 而这一小段唯一可能同时改坏的地方（add 对空值的处理）已各由自己那本测试钉住。
// 本族多一条硬要求：同一个属性名绝不出现第二遍——见 duplicatePropNames 那类判据。
package slideproc

import "strings"

type style struct{ parts []string }

// add 只在有值时落笔：空串表示「文件里没说」，写出去就成了替文件编一个声明。
func (s *style) add(prop, val string) {
	if val == "" {
		return
	}
	s.parts = append(s.parts, prop+":"+val)
}

// force 明知值可能是 0 也必须写出来（rotate(0deg)、z-index:0 那一类）。
func (s *style) force(prop, val string) { s.parts = append(s.parts, prop+":"+val) }

func (s *style) Empty() bool { return len(s.parts) == 0 }

func (s *style) String() string { return strings.Join(s.parts, ";") }
