// docx.go：Markdown → Word（docproc 的 native 写手）。
package export

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// toDocx 由配套数据现搭连续文档 Markdown，交给 docproc 落成 .docx。
//
// 走注册表而不是直接 new 引擎：回退链与「实际用了哪个引擎」的记账本来就在注册表那一层，
// 抄近路就会让回执上的引擎名变成猜的。
//
// 判「这份有没有正文」吃的是 `Data.HasContent()` 而不是 Markdown 是不是空串：
// 一级标题来自 title（永远非空，见 export.title），空数据照样摊出一行标题——
// 拿「字符串为空」当判据就会让 Word 静默产出一份只有标题的文件。
func toDocx(req Request, dst string) Result {
	if !req.Data.HasContent() {
		return Result{Format: FormatDocx, Err: "配套数据里一项内容都没写，Word 里不会有任何正文"}
	}
	md := DocMarkdown(req.Data, title(req))
	if err := docproc.Default().Write(md, dst, dpi.WriteOptions{
		Title: title(req),
		// 版式从上游那份 HTML 的 CSS 里读：九套内置模板各有各的强调色、字族与页边距，
		// 而 Word 此前一个都没吃进去——这正是「PDF 忠实、Word 走形」的根因。
		Theme: docThemeOf(themeSpec(req)),
	}); err != nil {
		return Result{Format: FormatDocx, Engine: EngineDocx, Err: fmt.Sprintf("生成 Word 失败：%s", err)}
	}
	return statOK(FormatDocx, EngineDocx, dst)
}
