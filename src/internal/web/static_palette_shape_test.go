package web

// 画布调色板的「形状」契约（2026-09-25 裁定：两列 + 分类 + 每格 2 字标签）。
// 与 static_contract_test.go 同族：那条管「名单对不对」（AL_PALETTE ↔ 后端类型），
// 这条管「面板长什么样」——三种失效都不报错：
//   - 新类型进了 AL_PALETTE 却没进面板 → 节点拖不出来；
//   - 某格漏了标签 → 面板退回纯图标，用户只能靠形状猜；
//   - 标签写成 3 字以上 → 撑破窄栏，或被 min-width:0 静默截断。

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStaticPaletteTwoColumnGroupedLabels(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	types := jsArrayStrings(t, al, "AL_PALETTE")

	// ① 每一类在面板 HTML 里恰好出现一次（palItem 的实参顺序即渲染顺序）。
	for _, typ := range types {
		if n := strings.Count(al, "palItem('"+typ+"', "); n != 1 {
			t.Fatalf("调色板里 %s 的 palItem 调用有 %d 处（应恰好 1 处：漏 = 拖不出来，重 = 一屏两个同名入口）", typ, n)
		}
	}
	// 反向：面板不得挂出 AL_PALETTE 之外的类型（判据表见 TestStaticPaletteMatchesBackendNodeTypes）。
	for _, m := range regexp.MustCompile(`palItem\('([a-z0-9]+)',`).FindAllStringSubmatch(al, -1) {
		if !stringIn(m[1], types) {
			t.Fatalf("调色板挂出名单外的类型 %s（drop 守卫会静默拒绝，这一格是死按钮）", m[1])
		}
	}

	// ② 每格标签恰好 2 个汉字：PAL_SHORT 的精简名优先，否则用 alNodeLabel 全名。
	short := map[string]string{}
	for _, m := range regexp.MustCompile(`\bPAL_SHORT\s*=\s*\{([^}]*)\}`).FindStringSubmatch(al) {
		for _, kv := range regexp.MustCompile(`(\w+)\s*:\s*'([^']*)'`).FindAllStringSubmatch(m, -1) {
			short[kv[1]] = kv[2]
		}
	}
	full := map[string]string{}
	for _, m := range regexp.MustCompile(`t === '([a-z0-9]+)' \? '([^']*)'`).FindAllStringSubmatch(al, -1) {
		full[m[1]] = m[2]
	}
	for _, typ := range types {
		lbl := short[typ]
		if lbl == "" {
			lbl = full[typ]
		}
		if n := utf8.RuneCountInString(lbl); n != 2 {
			t.Fatalf("调色板 %s 的标签 %q 是 %d 个字（面板口径：一律 2 字，超长会撑破窄栏或被截断）", typ, lbl, n)
		}
	}

	// ③ 分组标题与两列 CSS 是这次裁定的形状本身，退回竖排纯图标即红。
	if !strings.Contains(al, "function palGroup(title) {") {
		t.Fatal("palGroup 分组标题函数没了：调色板退回一列无名按钮")
	}
	if n := strings.Count(al, "palGroup('"); n < 2 {
		t.Fatalf("调色板分组标题只剩 %d 处：分类口径没了（每类节点必须挂在某个分组下）", n)
	}
	for _, want := range []string{`class="rf-cv-pal-group"`, `class="rf-pal-txt"`} {
		if !strings.Contains(al, want) {
			t.Fatalf("调色板渲染缺少 %s：分组/标签结构被改掉了", want)
		}
	}
	css := readStatic(t, "style.css")
	if !regexp.MustCompile(`\.rf-cv-palette\s*\{[^}]*grid-template-columns:\s*repeat\(2,`).MatchString(css) {
		t.Fatal("调色板不再是两列网格（.rf-cv-palette 的 grid-template-columns 没了或不再是 repeat(2, …)）")
	}
	if !regexp.MustCompile(`\.rf-cv-pal-item\s+\.rf-pal-txt\s*\{`).MatchString(css) {
		t.Fatal("CSS 里没有 .rf-pal-txt 的样式：JS 挂出的标签格会退回默认字体挤成一团")
	}
}
