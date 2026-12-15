package web

// Function Graph 第二轮优化围栏（2026-11-09）。
//
// 这一轮全部走 readStatic 读**拼合后**的产物，钉的是「浏览器真正拿到的那份」：
//  ① 离线模拟族要覆盖 22 张内置模板引用的每一枚工具，别让新模板跑出来又只回显路径；
//  ② 整图参数 JSON 预览坚持 jsonflow 最小生成集，不许把推理 / 统计塞回去；
//  ③ 汇总 / 复制 / 导出 / 筛选 / 自动布局五组接线与 [hidden] 反压都在产物里。
// 运行期行为（筛选后卡片数、OCR 结果形状、结果复制）由系统 Chrome 真机烟测覆盖。

import (
	"regexp"
	"strings"
	"testing"
)

var (
	fgSimFamiliesRe = regexp.MustCompile(`(?s)var FG_SIM_FAMILIES = \{(.*?)\n  \};`)
	fgSimQuotedRe   = regexp.MustCompile(`'([^']*)'`)
	fgPreviewFnRe   = regexp.MustCompile(`(?s)function fgPreviewGraphData\(\) \{.*?\n  \}`)
)

func fgSimToolNames(t *testing.T, app string) []string {
	t.Helper()
	m := fgSimFamiliesRe.FindStringSubmatch(app)
	if len(m) < 2 {
		t.Fatal("拼合后的 app.js 里找不到 FG_SIM_FAMILIES（结尾须是独立一行 `  };`）")
	}
	var out []string
	for _, hit := range fgSimQuotedRe.FindAllStringSubmatch(m[1], -1) {
		for _, n := range strings.Fields(hit[1]) {
			if n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// 22 张模板里的每一枚工具都得有显式模拟归类：漏一枚，那张图离线跑完就只剩回显首个参数，
// 用户没法从结果里判断 ${input.text} / ${upstream} 有没有解对。
func TestFGraphSimFamiliesCoverEveryPresetTool(t *testing.T) {
	app := readStatic(t, "app.js")
	names := fgSimToolNames(t, app)
	covered := map[string]bool{}
	for _, n := range names {
		covered[n] = true
	}
	used := map[string]bool{}
	for _, p := range fgReadPresets(t) {
		for _, n := range p.Nodes {
			if n.Kind == "tool" {
				used[n.Ref] = true
			}
		}
	}
	for name := range used {
		if !covered[name] {
			t.Errorf("工具 %s 出现在内置模板里，却没有离线模拟归类", name)
		}
	}
	for _, must := range []string{"image_ocr", "desktop_ocr", "pdf_page_count", "image_info", "video_info", "browser_extract"} {
		if !covered[must] {
			t.Errorf("关键工具 %s 没有离线模拟归类", must)
		}
	}
	t.Logf("模拟族覆盖 %d 枚工具，模板引用 %d 枚", len(covered), len(used))
}

// 整图预览是给用户看「调用序列」的，不是给模型看推理轨迹：与 16w 的最小集同一口径。
func TestFGraphWholeGraphPreviewKeepsMinimalSet(t *testing.T) {
	app := readStatic(t, "app.js")
	body := fgPreviewFnRe.FindString(app)
	if body == "" {
		t.Fatal("拼合后的 app.js 里找不到 fgPreviewGraphData 函数体")
	}
	for _, want := range []string{"version", "taskText", "steps", "seq", "kind", "tool", "args", "params", "origin", "fgTopo()"} {
		if !strings.Contains(body, want) {
			t.Errorf("整图预览少了最小集字段 / 拓扑来源：%s", want)
		}
	}
	for _, banned := range []string{"thoughts", "dropped", "finalAnswer", "stats", "reason", "hasModelData"} {
		if strings.Contains(body, banned) {
			t.Errorf("整图预览不该出现 jsonflow 已裁掉的字段：%s", banned)
		}
	}
}

// 卡片与分类 chip 不能共用同一个属性：document 委托里 closest() 会先命中卡片，
// 点「载入画布」被吃成「切分类」，模板永远载不进来（真机烟测抓到过）。
func TestFGraphPresetCardNeverUsesChipAttribute(t *testing.T) {
	app := readStatic(t, "app.js")
	re := regexp.MustCompile(`(?s)function fgPresetCardHtml\(.*?\n  \}`)
	body := re.FindString(app)
	if body == "" {
		t.Fatal("拼合后的 app.js 里找不到 fgPresetCardHtml 函数体")
	}
	if strings.Contains(body, `data-fg-preset-cat="`) {
		t.Error("模板卡片写了 chip 的 data-fg-preset-cat，点击委托会把载入误判成切分类")
	}
	if !strings.Contains(body, `data-fg-preset-group="`) {
		t.Error("模板卡片缺 data-fg-preset-group，分类筛选拿不到分组")
	}
}

func TestFGraphOptimizationWiringIsServed(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, want := range []string{
		"function fgOpenGraphPreview()", "function fgOpenNodePreview()",
		"function fgSimulateToolSmart(", "function fgRecordRun(", "function fgRunSummary(",
		"function fgCopyRunResults(", "function fgExportRunResults(",
		"function fgPresetFilter()", "function fgPresetCardHtml(", "function fgPresetTouch(",
		"function fgAutoLayout()", "FG_RECENT_KEY", "fgLastRun",
		"fgPresetTouch(p.id)", "fgRunSummary(true)", "fgSimulateToolSmart(name, args)",
		"fgPresetCardHtml(p, g.key)", "fgPresetToolsHtml()", "fgRecordRun(label, data, ok, args)",
		"data-fg-preset-card=", "data-fg-preset-group=", "data-fg-preset-cat=", "data-fg-preset-text=",
		".fg-preset-chip[data-fg-preset-cat]",
		"data-fg-runcopy=", "data-fg-runexport=",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了优化层接线：%s", want)
		}
	}
	html := readStatic(t, "index.html")
	for _, want := range []string{`id="fgLayout"`, `⤢ 整理布局`} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 少了画布整理入口：%s", want)
		}
	}
	css := readStatic(t, "style.css")
	for _, want := range []string{
		".fg-run-sum", ".fg-run-sum-txt", ".fg-res-args", ".fg-canvas-tools",
		".fg-preset-search", ".fg-preset-chip-on", ".fg-preset-recent-row", ".fg-preset-none",
		".fg-preset-card[hidden]", ".fg-preset-sec[hidden]",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 少了优化层样式（筛选卡片是 display:flex，缺 [hidden] 反压会全露出来）：%s", want)
		}
	}
}
