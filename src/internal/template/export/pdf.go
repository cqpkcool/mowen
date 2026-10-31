// pdf.go：HTML → PDF（htmlprint 的无头浏览器打印）。
package export

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/htmlprint"
)

// toPdf 把上游渲染节点落盘的网页简历打印成 .pdf。
//
// 这一条是唯一吃 HTML 的出口（PDF 要的就是排版结果本身），也因此在三种格式里最依赖运行环境：
// 它要有一枚能跑起来的无头浏览器。正常流程用的是**交付包里那枚版本钉死的
// chrome-headless-shell**（三档次序见 htmlprint/discover.go），本机 Chrome 只是应急回退。
//
// 回执的 engine 字段因此**不是常量**：它写的是实际跑起来的那一枚（`bundled/<版本>` 或
// `system/<版本>`）。写常量就等于「捆绑件 156」与「本机 Chrome 144」打出的两份 PDF
// 在账面上长一个样——那正是用户说「Word/PDF 怎么又走形了」时唯一能起手的东西。
// 缺依赖时回执点名每一处试过的位置：「转换失败」和「这台机器没有可用浏览器」
// 对用户是两个完全不同的下一步。
func toPdf(req Request, dst string) Result {
	html := strings.TrimSpace(req.HTMLPath)
	if html == "" {
		return Result{Format: FormatPdf, Err: "没有拿到上游的 HTML（渲染节点没出文件，PDF 这一条无从打印）"}
	}
	ext := strings.ToLower(filepath.Ext(html))
	if ext != ".html" && ext != ".htm" {
		return Result{Format: FormatPdf, Err: fmt.Sprintf("打印输入必须是 .html（收到 %q）", filepath.Base(html))}
	}
	if _, err := os.Stat(html); err != nil {
		return Result{Format: FormatPdf, Err: fmt.Sprintf("打印输入读不到：%s", filepath.Base(html))}
	}
	pdf, engine, err := htmlprint.Print(html, htmlprint.Options{Paper: req.Paper, Background: req.Background})
	if err != nil {
		return Result{Format: FormatPdf, Engine: engine.Mark(), Err: fmt.Sprintf("打印 PDF 失败：%s", err)}
	}
	if err := os.WriteFile(dst, pdf, 0o644); err != nil {
		return Result{Format: FormatPdf, Engine: engine.Mark(), Err: fmt.Sprintf("PDF 落盘失败：%s", err)}
	}
	return statOK(FormatPdf, engine.Mark(), dst)
}
