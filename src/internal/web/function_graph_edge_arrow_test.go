package web

// Function Graph 连线「数据流入箭头」围栏（2026-11-11 第二轮 / 2026-11-12 第三轮）。
//
// 这一格连着出过两次「用户说没箭头」：
//   ① refX=8.5 / 7 单位：三角尖端贴着路径终点，而终点正是入端口圆心 —— .fg-port 是
//      z-index:3 的 9px 圆点、压在 SVG 之上，把整个箭头吞得干干净净。
//   ② refX=17 / 12 单位：箭头看得见了，但尖端离终点还有约 10px，线从三角里继续穿出去，
//      观感是「线上一个疙瘩」而不是末端箭头，缩略图里依旧会被当成「没箭头」。
//
// 第三轮的定案是两处一起改：路径终点提前 8px 让出圆点 + refX=9 让三角尖端正好落在
// 新终点、尺寸放大到 14 单位；再给 path 加行内 marker-end 做双保险（某些 WebView 对
// CSS 里的 url(#id) 解析不稳）。这里钉住「几何 + 终点留白 + 两条挂载」四件事，
// 防止整理时又改回贴终点或悬在线中间的小箭头。改数值必须重新做浏览器截图复核。

import (
	"strings"
	"testing"
)

func TestFGraphEdgeArrowIsVisible(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, want := range []string{
		`id="fgArrow"`,
		`refX="9"`,
		`markerWidth="14" markerHeight="14"`,
		`markerUnits="userSpaceOnUse"`,
		`orient="auto"`,
		`fill="#9bd5c9"`,
		`<path class="fg-edge-line" marker-end="url(#fgArrow)"`, // 不依赖 CSS 的那条挂载
		`var endX = p2.x - 8;`,                                 // 终点让出入端口圆点
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了箭头几何/终点留白/挂载 %q：改回去就会变成被端口吞掉或悬在线中间的小箭头", want)
		}
	}
	// 不许退回前两轮的事故原值。只看 fgArrow 往后那一小段 —— 别的模块（mermaid 等）
	// 也有自己的 marker，别误伤；新注释里写的是不带引号的「refX=17」，不会命中这里。
	at := strings.Index(app, `id="fgArrow"`)
	if at < 0 {
		t.Fatal("app.js 里找不到 fgArrow 标记")
	}
	end := at + 400
	if end > len(app) {
		end = len(app)
	}
	defs := app[at:end]
	for _, bad := range []string{
		`refX="8.5"`, `markerWidth="7" markerHeight="7"`,
		`refX="17"`, `markerWidth="12" markerHeight="12"`,
	} {
		if strings.Contains(defs, bad) {
			t.Errorf("fgArrow 又用了 %q：那是被端口圆点吞掉 / 悬在线中间的旧几何", bad)
		}
	}
	css := readStatic(t, "style.css")
	if !strings.Contains(css, `.fg-edge-line { fill: none; stroke: var(--sk-mint-dim); stroke-width: 2.2; stroke-linecap: round; opacity: .92; marker-end: url(#fgArrow); }`) {
		t.Error("style.css 的 .fg-edge-line 没把 #fgArrow 挂到落定的边上，箭头不会出现")
	}
}
