// 锚点语法：把 "p:12" / "p:12.r:3" 解析成 (块号, run 号)。
//
// 这份解析只允许有一个出处。doc_read 用它编号、doc_patch 用它定位，
// 现在 wordproc 的编辑与排版也用同一枚锚点——只要有一条链自己另数一遍段落
// 或自己另拆一次字符串，两侧就会各自「成功」，而落到文件上的是隔壁那段。
package spi

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseBlockAnchor 解析 docx 的块锚点，返回 (块号, run 号或 -1)。
//
// 解析失败必须报错而不是当 0 号处理：把 "p:3" 与 "p3" 混为一谈会改错段落，
// 而改写是落盘的，用户不会收到第二次机会。
// 允许传入带 <!--…--> 包裹的形状，因为那是 Read 输出里的原样样子。
func ParseBlockAnchor(a string) (int, int, error) {
	a = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a), "<!--"))
	a = strings.TrimSuffix(a, "-->")
	if !strings.HasPrefix(a, "p"+SepBlock) {
		return 0, -1, fmt.Errorf("锚点 %q 形状不对，期望 p:N 或 p:N.r:M", a)
	}
	head, runPart, hasRun := strings.Cut(a[len("p"+SepBlock):], SepRun)
	pi, err := strconv.Atoi(strings.TrimSpace(head))
	if err != nil {
		return 0, -1, fmt.Errorf("锚点 %q 的段落号不是整数：%w", a, err)
	}
	if pi < 0 {
		return 0, -1, fmt.Errorf("锚点 %q 的段落号不能为负", a)
	}
	if !hasRun {
		return pi, -1, nil
	}
	ri, err := strconv.Atoi(strings.TrimSpace(runPart))
	if err != nil {
		return 0, -1, fmt.Errorf("锚点 %q 的 run 号不是整数：%w", a, err)
	}
	if ri < 0 {
		return 0, -1, fmt.Errorf("锚点 %q 的 run 号不能为负", a)
	}
	return pi, ri, nil
}

// FormatBlockAnchor 造一枚块锚点（run<0 时不带 .r:），与 Read 输出的注释内层同形。
// 写侧回给调用方的定位键必须由这里生成：各处自己拼 "p:%d" 的话，
// 记法一改就有好几处会产出对不上的字符串，而拼错的那处照样能解析成功。
func FormatBlockAnchor(block, run int) string {
	if run < 0 {
		return fmt.Sprintf("p%s%d", SepBlock, block)
	}
	return fmt.Sprintf("p%s%d%s%d", SepBlock, block, SepRun, run)
}
