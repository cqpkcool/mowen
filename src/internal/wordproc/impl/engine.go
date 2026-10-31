package impl

import (
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// docxEngine 是 wordproc 的 docx 实现：五个方法分居五个文件，
// 编辑（docx_edit.go）、格式（docx_format.go）、排版（docx_page.go）、
// 读数（docx_measure.go）、渲染（docx_html.go）。
//
// 无状态：每次调用自己装载、自己 Splice、自己落盘。留一份常驻树会让两次调用
// 看到不同的世界（第一次调用已经改过盘），而调用方完全看不出来。
type docxEngine struct{}

// NewDocxEngine 挂上 wordproc 的六档能力（第六档是模板样式读侧，见 docx_template.go）。
func NewDocxEngine() *docxEngine { return &docxEngine{} }

func (e *docxEngine) Name() string { return "wordproc-native-docx" }

// Ext 只有 .docx：.doc 是二进制复合文档，没有可寻址的 pPr/sectPr，
// 「排版」那种操作在它上面根本没有对应物。
func (e *docxEngine) Ext() dpi.Ext { return dpi.ExtDocx }

// Available 纯 Go 实现恒真。留这一道是给将来那条外部兜底实现（命令行转换器），
// 注册表按它决定回退顺序，没有这枚方法的实现就无法参与回退。
func (e *docxEngine) Available() bool { return true }
