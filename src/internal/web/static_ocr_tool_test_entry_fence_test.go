package web

// 「全局默认配置 → 图像与 OCR」页那枚「工具测试…」入口的围栏（2026-10-29 用户裁定：
// 入口贴在「OCR 引擎」标签那一行，与 worker 弹窗「工具」页签里那枚开的是同一张窗）。
//
// 这一族的失效全是安静的：渲染早于注入 ⇒ 挂点上还没有那一行，钮永远不出现；
// 行锚点改成按位置取 ⇒ schema 换个顺序就挂到别格去；点击绑错函数 ⇒ 钮有、点了没反应；
// 少了标签行的 flex 规则 ⇒ 钮掉到下一行或被列宽压成 0 高。四条在页面上都不报错，
// 只是「那一页少了一枚钮」，所以判据钉的是四段链，而不是「文件里出现过这几个字」。
//
// 运行时那一半（真点到、真开窗、关掉回原页）在 e2e/verify_maint_tables.js 的 T12 那一组；
// 两边共用 #ocrToolTestBtn 这个抓手，本文件顺带钉住 e2e 里也写着它——改名只改一边会红。

import (
	"regexp"
	"strings"
	"testing"
)

// testOcrToolTestBtnID 入口按钮的 id：前端注入处与 e2e 选择器共用的唯一抓手。
const testOcrToolTestBtnID = "ocrToolTestBtn"

// TestStaticOcrToolTestEntryInjectedAfterRender 注入必须发生在 #cfgFieldsOcr 渲染之后，
// 且全局只有这一处调用。
//
// 「之后」是硬约束：那一行是 renderConfigFields 造出来的，先注入就找不到挂点，
// 钮静默消失；「只有一处」是范围约束：这枚钮只属于全局配置的 OCR 页，
// 多出来的调用点会把它长到 worker 弹窗或别的面板上。
func TestStaticOcrToolTestEntryInjectedAfterRender(t *testing.T) {
	js := readStatic(t, "app.js")
	open := jsFnRange(t, js, "openGlobalConfigModal")
	iRender := strings.Index(open, "renderConfigFields($('#cfgFieldsOcr'")
	if iRender < 0 {
		t.Fatal("openGlobalConfigModal 里没有对 #cfgFieldsOcr 的渲染调用：OCR 三格都不在了，这枚入口无从谈起")
	}
	iInject := strings.Index(open, "injectOcrToolTestEntry()")
	if iInject < 0 {
		t.Fatal("openGlobalConfigModal 没有调用 injectOcrToolTestEntry()：那一页上不会长出「工具测试…」")
	}
	if iInject < iRender {
		t.Fatal("注入发生在 #cfgFieldsOcr 渲染之前：那一行还不存在，钮永远挂不上（页面上静默少一枚）")
	}
	// 调用点按「带分号的那一句」数：函数定义行也是 `injectOcrToolTestEntry()` 的形状，不能混进来。
	if n := strings.Count(js, "injectOcrToolTestEntry();"); n != 1 {
		t.Fatalf("injectOcrToolTestEntry() 的调用点现有 %d 处（出厂 1 处）：多出来的调用点会把入口长到别的面板上", n)
	}
}

// TestStaticOcrToolTestEntryTargetsEngineRowAndOpensCapModal 四样本体接线：
// 容器 → 行锚点 → 点击行为 → id 抓手，缺一段都在页面上表现为「按钮不存在」或「点了没反应」。
func TestStaticOcrToolTestEntryTargetsEngineRowAndOpensCapModal(t *testing.T) {
	js := readStatic(t, "app.js")
	body := jsFnRange(t, js, "injectOcrToolTestEntry")

	// 行锚点：data-cfg-field 是 renderConfigFields 给每一行打的句柄（schema 下发的字段名），
	// 按位置（第几个 .form-group）取的话，schema 一重排就挂到别的格上去了。
	if !strings.Contains(body, `#cfgFieldsOcr [data-cfg-field="ocrEngine"]`) {
		t.Fatal("注入没有以 「#cfgFieldsOcr + data-cfg-field=ocrEngine」 定位那一行：挂点会漂到别处或不出现")
	}
	// 点击行为：开的就是 worker 弹窗那张能力自检窗。绑到别的函数上，按钮在、点了什么都不发生。
	if !strings.Contains(body, "openCapabilityTestModal") {
		t.Fatal("入口点击没有绑 openCapabilityTestModal：钮有了，点了不会开窗")
	}
	if !strings.Contains(body, "cfg-label-row") {
		t.Fatal("注入没有把标签包进 .cfg-label-row：标签行与 CSS 的 flex 规则断了同源，钮会掉到下一行")
	}
	if !strings.Contains(body, testOcrToolTestBtnID) {
		t.Fatalf("入口没有用 #%s 作抓手：e2e 与围栏都按这个 id 找它", testOcrToolTestBtnID)
	}
	// 不能把钮塞进 <label> 里：label 的 for= 会把点它的那一下转给下拉框。
	if regexp.MustCompile(`label\.appendChild\(\s*btn`).MatchString(body) {
		t.Fatal("按钮被塞进了 <label>：点它等于点标签，会顺带把焦点送给下面的下拉框")
	}

	// 文案与 worker 弹窗那枚同一句（两处各写一遍，改一边就红）。
	html := readStatic(t, "index.html")
	wm := regexp.MustCompile(`id="btnWorkerToolTest"[^>]*>([^<]*)</button>`).FindStringSubmatch(html)
	if wm == nil {
		t.Fatal("worker 弹窗那枚「工具测试…」不见了（id=btnWorkerToolTest）：本围栏靠它核对两处文案同源")
	}
	oc := regexp.MustCompile(`el\('button', 'btn tiny', '([^']*)'\)`).FindStringSubmatch(body)
	if oc == nil {
		t.Fatal("注入处没有 el('button', 'btn tiny', '…') 这种构造：文案取自哪儿无从核对")
	}
	if strings.TrimSpace(wm[1]) != strings.TrimSpace(oc[1]) {
		t.Fatalf("两处入口文案分叉了：worker 弹窗 %q / OCR 页 %q（同一张窗，用户看到的应该是同一句话）", wm[1], oc[1])
	}
}

// TestStaticOcrToolTestEntryLabelRowCss 标签行与标签样式两条 CSS 必须都在。
//
// 标签被包进 .cfg-label-row 之后不再是 .form-group 的直接子节点：只加 flex、
// 不把字体样式跟着搬过去，那一行会退回浏览器默认字号——页面上看着只是「字大了一点」，
// 与整屏深色表单分叉，且没有任何报错。
func TestStaticOcrToolTestEntryLabelRowCss(t *testing.T) {
	css := readStatic(t, "style.css")
	if !reHas(css, `\.cfg-fields\s+\.cfg-label-row\s*\{[^}]*display:\s*flex`) {
		t.Fatal("CSS 缺 .cfg-fields .cfg-label-row 的 flex 行：标签与钮会竖着摞起来（钮掉到输入框上方）")
	}
	if !reHas(css, `\.cfg-fields\s+\.cfg-label-row\s*>\s*label`) {
		t.Fatal("CSS 没有把标签样式接到 .cfg-label-row > label：包一层后字号/颜色会退回浏览器默认")
	}
	// .form-group label 那 5px 下边距会把标签的边距盒撑到与钮同高，align-items:center 于是
	// 「零余量可居中」——文字看着贴着钮上沿。这一行由钮定高，标签不能带下边距。
	if !reHas(css, `\.cfg-fields\s+\.cfg-label-row\s*>\s*label\s*\{[^}]*margin-bottom:\s*0`) {
		t.Fatal("CSS 没把 .cfg-label-row > label 的下边距清零：标签会贴到钮的上沿（同一行但没对齐）")
	}
	if got, want := strings.Count(css, "/*"), strings.Count(css, "*/"); got != want {
		t.Fatalf("style.css 注释不配平（/* 有 %d 个、*/ 有 %d 个）：本轮就是这么把一条规则整条注释掉的", got, want)
	}
}

// TestStaticOcrToolTestEntryIdSharedWithE2E 抓手 id 两侧同源：静态围栏与真浏览器那一套
// 各写一遍是必然的，但改了一边不改另一边时，e2e 会变成「找不到元素 ⇒ 假失败」或更糟：
// 找到别的元素继续跑。
func TestStaticOcrToolTestEntryIdSharedWithE2E(t *testing.T) {
	verify := readGo(t, "../../../e2e/verify_maint_tables.js")
	if !strings.Contains(verify, testOcrToolTestBtnID) {
		t.Fatalf("e2e/verify_maint_tables.js 里没有 #%s 这个抓手：那枚钮的运行时判据已脱节", testOcrToolTestBtnID)
	}
	// T12 那一组判的是「点开的是同一张能力自检窗」——窗的 id 也得在 e2e 里写着。
	if !strings.Contains(verify, "capabilityTestModal") {
		t.Fatal("e2e 没断言点开后激活的是 #capabilityTestModal：绑错函数时这条判据会漏")
	}
}
