package docxview

// Page 纸张与版心的像素尺寸（1pt = 4/3 px，twips/20 = pt）。
// 前端按这四条边距把正文块排进一张张 A4 纸，后端不算页数——页数是字体度量的函数，只在浏览器里量得准。
type Page struct {
	W, H, MT, MR, MB, ML float64
}

// Result 一次读取的产物。
// HTML 是一整棵 <div class="dv-doc">…</div>；纸面尺寸与缩放由前端 CSS 负责。
// Warnings 原样递到页面提示条；Words 是正文可见字符数（状态栏「字数」那一格）。
// Font/Size 是文档默认字体与字号，回显到 ribbon 的字体名/字号两枚下拉。
type Result struct {
	HTML     string
	Page     Page
	Words    int
	Font     string
	Size     float64
	Warnings []string
}
