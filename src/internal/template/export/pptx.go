// pptx.go：Markdown → PowerPoint（pptxgen 的 OOXML 构造）。
package export

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/docproc/pptxgen"
)

// toPptx 由配套数据现搭分片 Markdown，交给 pptxgen 拼一份能开的 .pptx。
//
// 幻灯片张数＝1（片头）+ 非空栏目数，这条等式是画布验收节点把交付件读回来核对的依据，
// 所以解析出 0 张必须判死：写出一份 0 张的 pptx，在「文件存在吗」这种判据眼里就是成功。
// 切分规则与 LLM 侧的 ppt_write 工具共用 pptxgen.ParseMarkdown——两处各写一遍就会张数不一致。
//
// 先判 `Data.HasContent()` 再解析：片头那一张吃的是 title（永远非空），空数据照样解析出 1 张，
// 「解析出 0 张才判死」就会把一份只有标题页的 PPT 记成成功。
func toPptx(req Request, dst string) Result {
	if !req.Data.HasContent() {
		return Result{Format: FormatPptx, Err: "配套数据里一项内容都没写，PPT 里不会有任何一页正文"}
	}
	slides := pptxgen.ParseMarkdown(SlideMarkdown(req.Data, title(req)))
	if len(slides) == 0 {
		return Result{Format: FormatPptx, Engine: EnginePptx, Err: "没有解析出任何幻灯片（配套数据的形状写手吃不下）"}
	}
	if err := pptxgen.Build(dst, slides, title(req), pptThemeOf(themeSpec(req))); err != nil {
		return Result{Format: FormatPptx, Engine: EnginePptx, Err: fmt.Sprintf("生成 PPT 失败：%s", err)}
	}
	return statOK(FormatPptx, EnginePptx, dst)
}
