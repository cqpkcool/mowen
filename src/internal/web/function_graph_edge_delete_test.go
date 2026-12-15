package web

// Function Graph · 连线中段 × 删边命中围栏（2026-11-10）。
//
// 曾出现「× 删边点不动、是/否 标签也切不了」：SVG 连线层在下面，上面压着一层铺满画布的
// 透明 div.fg-nodes；它自己吃 pointer 事件，把 SVG 里 .fg-edge-del / .fg-edge-label 的命中
// 全抢走了（elementsFromPoint 第一层就是 div#fgNodes）。修法是节点层放空、只把节点本身
// 压回来——事件仍从 .fg-node 冒泡到 #fgNodes 的 pointerdown 委托，拖节点 / 拖叶子落点不受影响。
//
// 静态围栏只钉命中规则；真机点击删边 / 切分支由临时烟测 tmp/verify_fgraph_deledge.js 覆盖。

import (
	"regexp"
	"strings"
	"testing"
)

func TestFGraphEdgeDeleteHitTestingIsServed(t *testing.T) {
	css := readStatic(t, "style.css")
	for _, tc := range []struct {
		sel  string
		want string
	}{
		{`\.fg-nodes`, "pointer-events: none"},
		{`\.fg-node`, "pointer-events: auto"},
		{`\.fg-edge-del`, "pointer-events: all"},
		{`\.fg-edge-label`, "pointer-events: all"},
	} {
		re := regexp.MustCompile(`(?m)^[ \t]*` + tc.sel + `[ \t]*\{[^}]*\}`)
		m := re.FindString(css)
		if m == "" {
			t.Errorf("style.css 找不到选择器 %s 的规则", tc.sel)
			continue
		}
		if !strings.Contains(m, tc.want) {
			t.Errorf("%s 少了 %q，连线层会被节点层截走：%s", tc.sel, tc.want, m)
		}
	}

	app := readStatic(t, "app.js")
	for _, want := range []string{
		"data-fg-deledge=",
		"de.getAttribute('data-fg-deledge')",
		"fgState.graph.edges.splice(+de.getAttribute('data-fg-deledge'), 1)",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了删边接线：%s", want)
		}
	}
}
