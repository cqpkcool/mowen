package pptxview

// Canvas 一张幻灯片的像素尺寸（p:sldSz 的 EMU 换算，1px = 9525 EMU）。
// 前端把它写成 --pv-w/--pv-h 两个变量，纸面与左侧缩略图共用同一副刻度。
type Canvas struct {
	W, H float64
}

// Result 一次读取的产物。
// HTML 是一整叠 <div class="pv-deck"> 里的 N 枚 <section class="pv-slide">，
// 每枚里是绝对定位的形状；跳过放映的那一枚带 data-pv-hidden="1"。
// Canvas 是画布尺寸，Slides 是张数（含放映里跳过的），Words 是全部 a:t 的可见字符数。
// Warnings 原样递到页面提示条：版面框读不到、图片字节取不出、图表或 SmartArt 缓存取不出都在这里点名。
type Result struct {
	HTML     string
	Canvas   Canvas
	Slides   int
	Words    int
	Warnings []string
}
