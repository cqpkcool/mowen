package web

// 配置录入项统一两列对齐的接线围栏（2026-11-09）。
//
// 用户口径有三条，坏掉时都是「看着还在、其实不对齐」：① 左列宽按这一屏最宽标签的**内容**
// 现量，不写死像素、也不拿列宽当量到的结果；② 同一屏所有录入行共用同一列宽（变量挂在宿主上，
// 不是每行各算一次）；③ 只改几何，样式风格保持不变。这里把三条都钉住。

import (
	"regexp"
	"strings"
	"testing"
)

func TestStatic_FormAlignMeasuresWidestLabelOnHost(t *testing.T) {
	js := readSplitShard(t, "static/split/app.js/16z-form-align.js")
	for _, needle := range []string{
		"document.createRange()", // 量内容宽，不是量已经被撑开的列宽
		"range.selectNodeContents(lab)",
		"host.style.setProperty('--fa-label-w'", // 变量挂宿主 ⇒ 同屏所有行共用一列宽
		"new MutationObserver(schedule)",        // 弹窗开合 / 子面板切换 / 运行时重绘后重算
		"window.faAlignNow = align",
		".cap-list", // 借壳但不是录入项的容器一律跳过
		"MAX_LABEL_PX",
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("16z 少了 %s：左列宽度会退回「写死像素」或「每行各算一次」，输入框左缘重新变锯齿", needle)
		}
	}
	// 每格录入行自己算 grid-template-columns 会把变量锁在行上，同屏就不共享列宽了。
	if strings.Contains(js, "grid-template-columns") {
		t.Errorf("16z 不该自己写 grid-template-columns：两列几何只住 35 那一份 CSS")
	}
}

func TestStatic_FormAlignCSSIsGeometryOnly(t *testing.T) {
	css := readSplitShard(t, "static/split/style.css/35-form-align.css")
	for _, needle := range []string{
		"--fa-label-w: max-content", // JS 未跑到的回落，至少不裁标签
		"grid-template-columns: var(--fa-label-w) minmax(0, 1fr)",
		"text-align: right",
		"white-space: nowrap",
		"justify-self: start",                              // 按钮不许被第二列拉成整条
		"display: none !important",                         // hidden / cfg-hidden 反压回来
		"grid-template-columns: minmax(0, 1fr) !important", // 原 2~3 列容器改一行一格
		".fa-scope", ".fa-row", ".fa-no-label",
	} {
		if !strings.Contains(css, needle) {
			t.Errorf("35 少了 %s：对齐会失效或会改到控件皮", needle)
		}
	}
	// 「样式风格保持不变」的可执行口径：这一片不许自带任何配色 / 字号 / 描边声明。
	for _, banned := range []string{"color:", "font-size:", "background:", "border:", "border-radius:"} {
		if strings.Contains(css, banned) {
			t.Errorf("35 出现 %s：对齐层不许另造一套皮，字色字号边框一律沿用原基线", banned)
		}
	}
}

func TestStatic_FormAlignShardsAreServed(t *testing.T) {
	head := readSplitShard(t, "static/split/index.html/01-head-layout")
	tail := readSplitShard(t, "static/split/index.html/04-modal-config-tail")
	// 两处 ?v= 必须是同一个值：只改一处时浏览器会拿到一半新一半旧的缓存。
	// 刻意不钉死某个具体版本值——每次改分片都要 bump，钉死会让围栏自己变成误报源。
	verRe := regexp.MustCompile(`\?v=(\d{8}v\d+)`)
	hv, tv := verRe.FindStringSubmatch(head), verRe.FindStringSubmatch(tail)
	if len(hv) < 2 || len(tv) < 2 || hv[1] != tv[1] {
		t.Errorf("app.js / style.css 的 ?v= 不一致或缺失：浏览器会拿缓存里的旧分片，新改动不生效（head=%v tail=%v）", hv, tv)
	}
	doc := readRepoFile(t, "../../../docs/project-function-map.md")
	for _, needle := range []string{
		"app.js/16z-form-align.js",
		"style.css/35-form-align.css",
		"（82 片）", "（40 片）",
	} {
		if !strings.Contains(doc, needle) {
			t.Errorf("功能地图少了 %s：F-6 双向核对 / 片数会红", needle)
		}
	}
}
