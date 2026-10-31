package impl

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件是 image_adjust 这一条出口的判据：参数以 **JSON 文本**递进来（画布节点递出的就是文本），
// 产物以磁盘上的字节复核。
//
// 三条夹具口径，与 media_draw_test.go 同一条分工：
//   - 一律走 drawArgs（jsonx.ParseObject）：直接 Put Go 值会绕过模型的真实写法（数字是 float64、
//     数组可能是 JSON 字符串），而这一族的取值宽容恰是最容易坏的地方；
//   - 只量「货币换了一次、出厂值补对了、旋钮读没读到、回执说了什么」，不量 fx 的算式——
//     逐位算术的判据在 fx 那本（adjust*_test.go 与 testdata 真值表），这里抄一遍就是把 fx 的某个错固化成期望；
//   - 唯一允许的数值断言是**定义式**的：阈值把分界两侧钉成黑与白、色阶出厂值必须逐位不改、
//     反相是 255−v。这几条不依赖 fx 的实现细节，却正好能抓住「多除了一次 255」这一族最贵的错。

// adjStripPath 写一张 4x1 的灰阶条（51/102/153/204），把「暗、中下、中上、亮」四档摆在一行里。
// 这四个数是为了让阈值那把刀落在 102 与 153 之间：分界两侧各有两格，判据不会只量到边界的一边。
func adjStripPath(t *testing.T, dir, name string) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 1))
	for x, v := range []uint8{51, 102, 153, 204} {
		img.Set(x, 0, color.NRGBA{R: v, G: v, B: v, A: 255})
	}
	p := filepath.Join(dir, name)
	f, e := os.Create(p)
	if e != nil {
		t.Fatalf("建夹具图失败：%v", e)
	}
	defer f.Close()
	if e := png.Encode(f, img); e != nil {
		t.Fatalf("写夹具图失败：%v", e)
	}
	return name
}

// adjVals 读回产物那一行的四个灰度值（四个通道同值，只取 R）。
func adjVals(t *testing.T, dir, rel string) [4]uint8 {
	t.Helper()
	img := decodePNG(t, filepath.Join(dir, filepath.FromSlash(rel)))
	if b := img.Bounds(); b.Dx() != 4 || b.Dy() != 1 {
		t.Fatalf("产物尺寸是 %dx%d，夹具是 4x1（尺寸该原样传过去）", b.Dx(), b.Dy())
	}
	var out [4]uint8
	for x := 0; x < 4; x++ {
		out[x] = pxAt(t, img, x, 0)[0]
	}
	return out
}

// TestAdjustToolThresholdCurrencyIsConvertedExactlyOnce 阈值那一格的刻度只换一次。
//
// 这是本层最贵的一条判据：门面要的是 0..1 的分界，面板给的是 0..255。
// 少除一次 ⇒ 128 当成 128.0 比，整行全落在「低于分界」那一侧，产物是一片黑；
// 多除一次 ⇒ 分界塌到 0.00196，产物是一片白。
// 两种都不会报错，回执都会如实说「调了 1 条」——只有盘上的字节能证伪它。
func TestAdjustToolThresholdCurrencyIsConvertedExactlyOnce(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	adjStripPath(t, dir, "in.png")
	out := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"a/out.png",
		"ops":[{"kind":"threshold","level":128}]}`), ctx)
	if int(out["ops_applied"].(float64)) != 1 {
		t.Errorf("ops_applied=%v want 1", out["ops_applied"])
	}
	got := adjVals(t, dir, out["output"].(string))
	// 定义式：亮度低于分界的钉成 0，不低的钉成 255（灰阶夹具里亮度就是那个数）。
	if got[0] != 0 || got[1] != 0 || got[2] != 255 || got[3] != 255 {
		t.Errorf("阈值 128 把 51/102/153/204 调成了 %v（前两格该是 0、后两格该是 255）", got)
	}
	if int(out["size_after"].(float64)) <= 0 {
		t.Errorf("size_after=%v，产物没落盘", out["size_after"])
	}
}

// TestAdjustToolDefaultLevelsIsByteExact 出厂色阶（五格都不给）必须逐位不改。
//
// 这一条钉住三处：工具层「缺省填 DefaultLevelsSpec」真的填了（填零值会被 1e-6 的跨度塌方刷黑，
// 而刷黑在这张四格夹具上就是四个 0，与阈值的「全黑」分不开）、
// 0..255→0..1→fx→0..1→8 位这一趟往返没有引入任何漂移、以及每条之后的那次量化没把 8 位档打歪。
func TestAdjustToolDefaultLevelsIsByteExact(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	adjStripPath(t, dir, "in.png")
	// 只写 kind 之外的 master_levels 与全默认键：给了值也必须与出厂值等价，才算「缺省＝出厂」这条口径成立。
	out := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"a/out.png",
		"ops":[{"kind":"levels","master_levels":{"in_black":0,"in_white":255,"gamma":1,"out_black":0,"out_white":255}}]}`), ctx)
	got := adjVals(t, dir, out["output"].(string))
	if got != [4]uint8{51, 102, 153, 204} {
		t.Errorf("出厂色阶把图改了：%v（该与夹具逐位相同）", got)
	}

	// 同一条判据走「一格都不给」那支：master_levels 缺席时由 DefaultLevelsSpec 补齐。
	out2 := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"b/out.png",
		"ops":[{"kind":"levels","channel_levels":[{"in_black":0,"in_white":255,"gamma":1,"out_black":0,"out_white":255}]}]}`), ctx)
	if v := adjVals(t, dir, out2["output"].(string)); v != [4]uint8{51, 102, 153, 204} {
		t.Errorf("只给一条恒等通道色阶，其余两条按出厂值补——补错就会改图：%v", v)
	}
}

// TestAdjustToolInvertOnPathAndSelection 反相是整条链上唯一可逐位验算的调色：255−v。
//
// 不带选区时四格全反相；带一条只盖住前两格的矩形选区时，后两格必须一字未动。
// 选区那一条同时钉住回执的 selected_pixels 与 selection_bounds——那是前端画「选区虚线框」唯一取得到的数。
func TestAdjustToolInvertOnPathAndSelection(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	adjStripPath(t, dir, "in.png")

	out := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"a/out.png","ops":[{"kind":"invert"}]}`), ctx)
	if got, want := adjVals(t, dir, out["output"].(string)), [4]uint8{204, 153, 102, 51}; got != want {
		t.Errorf("整幅反相得 %v want %v", got, want)
	}
	if pxAt(t, decodePNG(t, filepath.Join(dir, "a", "out.png")), 0, 0)[3] != 255 {
		t.Error("alpha 被动了：调色不该改不透明度")
	}
	if n := int(out["selected_pixels"].(float64)); n != 4 {
		t.Errorf("不给选区时 selected_pixels=%d want 4（整幅）", n)
	}

	sel := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"b/out.png",
		"ops":[{"kind":"invert"}],
		"selections":[{"kind":"rect","x":0,"y":0,"width":2,"height":1}]}`), ctx)
	// 前两格在选区内（255−v），后两格在选区外（与夹具逐位相同）。
	if got := adjVals(t, dir, sel["output"].(string)); got != [4]uint8{204, 153, 153, 204} {
		t.Errorf("选区只该盖住前两格，得 %v（want [204 153 | 153 204]，竖线后是选区外该原样保留的两格）", got)
	}
	if n := int(sel["selected_pixels"].(float64)); n != 2 {
		t.Errorf("selected_pixels=%d want 2（2x1 的矩形）", n)
	}
	if b, ok := sel["selection_bounds"].([]any); !ok || len(b) != 4 {
		t.Errorf("selection_bounds 该是 [x0,y0,x1,y1] 四个数，得 %T %v", sel["selection_bounds"], sel["selection_bounds"])
	}
}

// TestAdjustToolOpsRunInArrayOrder 两条指令按数组顺序落地：只有顺序落地才会得到第二个结果。
//
// 夹具取「色阶白场夹到 128」再「反相」：第一条把亮的两格推到 255，第二条把它们压回 0。
// 反过来写（先反相再色阶）得到的是中间档，两格都不会是端点——
// 所以「两条只落地了一条」与「顺序被排掉了」这两种错，都能在这一条上分开看见。
func TestAdjustToolOpsRunInArrayOrder(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	adjStripPath(t, dir, "in.png")

	a := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"a/out.png",
		"ops":[{"kind":"levels","master_levels":{"in_black":0,"in_white":128,"gamma":1,"out_black":0,"out_white":255}},
		     {"kind":"invert"}]}`), ctx)
	gotA := adjVals(t, dir, a["output"].(string))
	if gotA[3] != 0 {
		t.Errorf("先色阶（204→255）再反相，第四格该是 0，得 %v", gotA)
	}
	b := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"b/out.png",
		"ops":[{"kind":"invert"},
		     {"kind":"levels","master_levels":{"in_black":0,"in_white":128,"gamma":1,"out_black":0,"out_white":255}}]}`), ctx)
	gotB := adjVals(t, dir, b["output"].(string))
	if gotB[3] == 0 || gotB[3] == 255 {
		t.Errorf("反相之后再走同一条色阶，第四格不该落在端点（落在 0 说明色阶没执行，落在 255 说明反相没执行）：%v", gotB)
	}
	if int(a["ops_applied"].(float64)) != 2 || int(b["ops_applied"].(float64)) != 2 {
		t.Errorf("两条都落地时账面该是 2 与 2，得 %v / %v", a["ops_applied"], b["ops_applied"])
	}
}

// TestAdjustToolNamesUnreadKnobs 给了却没被这一种 kind 读到的旋钮，必须逐条点名。
// 拼错的键名也要点名——静默收下就是一句「我调了色」而图上没有任何东西对应它。
func TestAdjustToolNamesUnreadKnobs(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	adjStripPath(t, dir, "in.png")
	out := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"a/out.png",
		"ops":[
			{"kind":"invert","vibrance":50},
			{"kind":"levels","master_levels":{"in_block":5}},
			{"kind":"threshold","level":100,"tolerance":32}
		],
		"modify":{"exapnd":3}}`), ctx)
	joined := strings.Join(warnList(t, out), " | ")
	for _, want := range []string{
		`"vibrance"`,  // invert 不读 vibrance：给了它等于没给
		`"in_block"`,  // 色阶里没有这个名字：拼错的键，只有真去解析那一条色阶才看得见
		`"tolerance"`, // 容差是选区那一族的旋钮，threshold 不读
		`"exapnd"`,    // modify 里的拼写错误
		"第 1 条调色",     // 告警要带「第几条」，否则一批里改错了哪一条没人说得清
		"第 3 条调色",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("告警里没点名 %q：%s", want, joined)
		}
	}

	// 只给了 kind 的那一条：会原样跑完而不改任何像点，回执却说「调了 1 条」。
	// 这一条单独跑，因为它要求 ops 里只有 kind 这一个键（上面那条给了读不到的键，走的是另一支）。
	kindOnly := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"b/out.png","ops":[{"kind":"curves"}]}`), ctx)
	w := strings.Join(warnList(t, kindOnly), " | ")
	if !strings.Contains(w, "没给任何旋钮") {
		t.Errorf("空操作那条要落一条告警（否则「调了 1 条」里有一条是空的）：%s", w)
	}
	if got := adjVals(t, dir, kindOnly["output"].(string)); got != [4]uint8{51, 102, 153, 204} {
		t.Errorf("空操作却改了图：%v", got)
	}
}

// TestAdjustToolKindWithoutRequiredKnobIsText 必填项缺失要回「一句人话 + nil error」，不是拿默认值调色。
//
// 三种必填各一条：阈值的分界、色调分离的档数、渐变映射的色标。
// 拿默认值走完的后果是盘上出现一张「调过了」的图，而模型收到的回执说它调了 1 条——
// 报错让人改参数，静默默认值让人以为参数生效了。
func TestAdjustToolKindWithoutRequiredKnobIsText(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	adjStripPath(t, dir, "in.png")
	tool := NewImageAdjustTool()

	for _, tc := range []struct{ js, needle string }{
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"threshold"}]}`, "level"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"posterize"}]}`, "levels_count"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"gradient_map"}]}`, "gradient_stops"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"gradient_map","gradient_stops":[{"color":[0,0,0]}]}]}`, "缺 at"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"curves","channel_curves":[[],[],[],[]]}]}`, "最多三条"},
	} {
		mustText(t, tool, tc.js, ctx, tc.needle)
	}
}

// TestAdjustToolOutOfRangeCurrencyIsText 越界刻度报错而不是夹住。
//
// 夹住会把「用了别的刻度」变成一次静默的极端值：300 的阈值分界夹成 255 就是一张白图，
// 而模型下一步会去调那张白图。四种刻度各钉一条，文案里要带着该档的范围。
func TestAdjustToolOutOfRangeCurrencyIsText(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	adjStripPath(t, dir, "in.png")
	tool := NewImageAdjustTool()
	for _, tc := range []struct{ js, needle string }{
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"threshold","level":300}]}`, "0..255"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"posterize","levels_count":1}]}`, "2..255"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"brightness_contrast","brightness":200}]}`, "-150..150"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"brightness_contrast","contrast":120}]}`, "-50..100"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"hue_saturation","hue_saturation":{"hue":200}}]}`, "-180..180"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"levels","master_levels":{"gamma":0}}]}`, "0.01..10"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"gradient_map","gradient_stops":[{"at":2,"color":[0,0,0]}]}]}`, "0..1"},
		{`{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"black_white","bw_weights":[40,60,40,60,20,300]}]}`, "100"},
	} {
		mustText(t, tool, tc.js, ctx, "不在", tc.needle)
	}
	// 旧版那把刻度与 modern 不同档：legacy 为真时 brightness 收到 ±255，不该被现代的 ±150 拦掉。
	runTool(t, tool, drawArgs(t, `{"input_path":"in.png","output_path":"l.png",
		"ops":[{"kind":"brightness_contrast","legacy":true,"brightness":200}]}`), ctx)
}

// TestAdjustToolMissingInputAndEmptyOpsAreText 两种「无事可做」都要回人话并指路。
//
// 缺 input_path 要指名「凭参数出图请用 image_draw」：这两条工具的分工就写在名字里，
// 模型递了空 input 又只拿到一句 error 时，下一步通常是重试同一条参数。
func TestAdjustToolMissingInputAndEmptyOpsAreText(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	adjStripPath(t, dir, "in.png")
	tool := NewImageAdjustTool()

	mustText(t, tool, `{"output_path":"a.png","ops":[{"kind":"invert"}]}`, ctx, "input_path", "image_draw")
	mustText(t, tool, `{"input_path":"in.png","output_path":"a.png","ops":[]}`, ctx, "invert", "gradient_map")
	// 认不出的种类：文案里要带权威清单（唯一出处是 fx 那张名字表），否则模型只会换个猜测的名字再来一次。
	mustText(t, tool, `{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"curveee"}]}`, ctx, "curveee", "hue_saturation")
	// 越权路径是硬错误（不是人话）：沙箱边界必须让调用方看到 error，与 image_draw 同一条口径。
	if _, e := tool.Execute(drawArgs(t, `{"input_path":"../in.png","output_path":"a.png","ops":[{"kind":"invert"}]}`), ctx); e == nil {
		t.Error("越出工作目录的 input_path 必须回 error")
	}
	// 输出越界同样是硬错：改参数也没用，吞成回执就等于把「写到了沙箱外」说成成功。
	if _, e := tool.Execute(drawArgs(t, `{"input_path":"in.png","output_path":"../a.png","ops":[{"kind":"invert"}]}`), ctx); e == nil {
		t.Error("越出工作目录的 output_path 必须回 error")
	}
	// 后缀不在可写清单里也是硬错（与 image_draw 共用 imageOutExts 那一张表）。
	if _, e := tool.Execute(drawArgs(t, `{"input_path":"in.png","output_path":"a.txt","ops":[{"kind":"invert"}]}`), ctx); e == nil {
		t.Error("输出后缀不合法必须回 error")
	}
}

// TestAdjustToolReceiptAndPlumbing 回执的每一个字段都必须是「说得出后果」的数，且 bits/grayscale 真的递进去。
func TestAdjustToolReceiptAndPlumbing(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	adjStripPath(t, dir, "in.png")
	tool := NewImageAdjustTool()

	base := runTool(t, tool, drawArgs(t, `{"input_path":"in.png","output_path":"a.png","ops":[{"kind":"exposure","exposure":1}]}`), ctx)
	for _, k := range []string{"output", "input", "width", "height", "ops_applied", "bits", "gray", "selected_pixels", "selection_bounds", "size_after", "warnings"} {
		if _, ok := base[k]; !ok {
			t.Errorf("回执缺 %q：那是前端与画布取这一格事实的唯一口子", k)
		}
	}
	if base["input"] != "in.png" || int(base["width"].(float64)) != 4 {
		t.Errorf("回执没回填输入与尺寸：%v", base)
	}
	if base["gray"] != false {
		t.Error("RGBA 夹具不该被判成灰度文档")
	}
	if int(base["bits"].(float64)) != 8 {
		t.Errorf("默认档是 8，得 %v", base["bits"])
	}
	if w := warnList(t, base); len(w) != 0 {
		t.Errorf("最简一条曝光不该有告警：%v", w)
	}

	f32 := runTool(t, tool, drawArgs(t, `{"input_path":"in.png","output_path":"b.png","bits":32,"ops":[{"kind":"exposure","exposure":1}]}`), ctx)
	if int(f32["bits"].(float64)) != 32 {
		t.Errorf("bits=32 没进账面：%v", f32["bits"])
	}
	for _, w := range warnList(t, f32) {
		if strings.Contains(w, "bits") {
			t.Errorf("32 是合法档位，不该有告警：%v", w)
		}
	}

	odd := runTool(t, tool, drawArgs(t, `{"input_path":"in.png","output_path":"c.png","bits":12,"ops":[{"kind":"invert"}]}`), ctx)
	if int(odd["bits"].(float64)) != 8 {
		t.Errorf("bits=12 该折成 8 档，得 %v", odd["bits"])
	}
	if w := strings.Join(warnList(t, odd), " | "); !strings.Contains(w, "按 8 位") {
		t.Errorf("折档必须留告警（静默改档位就是静默改口径）：%v", w)
	}

	gray := runTool(t, tool, drawArgs(t, `{"input_path":"in.png","output_path":"d.png","grayscale":true,"ops":[{"kind":"exposure","exposure":1}]}`), ctx)
	if gray["gray"] != true {
		t.Error("显式 grayscale=true 没递进色调条件")
	}
	gAuto := adjVals(t, dir, base["output"].(string))
	gGray := adjVals(t, dir, gray["output"].(string))
	if gAuto == gGray {
		t.Error("灰度与彩色两条色调曲线给出同一张图：grayscale 是装饰（点增益 1.732 没生效）")
	}
}

// TestAdjustToolFactoryVocabMatchesSchema 解析认识的键与 schema 递出去的键必须是同一份。
//
// 两处任一方向的缺口都是静默的：schema 少一栏 ⇒ 那一格能力只能靠猜着写；
// 解析少一栏 ⇒ 模型照 schema 写了，却被自己的审计报成「认不出」。
// 清单的权威住在 adjustVocab（与 adjustReadBy 同批维护），这里只比集合，不比文案。
func TestAdjustToolFactoryVocabMatchesSchema(t *testing.T) {
	items := NewImageAdjustTool().Parameters().Obj("properties").Obj("ops").Obj("items")
	for k := range adjustVocab {
		if !items.Has(k) {
			t.Errorf("解析读得到 %s，schema 却没这一栏：调用方看不见它，等于只能靠猜着写", k)
		}
	}
	for _, k := range items.Keys() {
		if !adjustVocab[k] {
			t.Errorf("schema 里有 %s 却没有解析：递进来只会被报「认不出，没有任何东西读它」", k)
		}
	}
	// kind 那一句是手抄的清单（schema 里没法引用表），所以按权威名单逐枚复核。
	desc := items.Obj("kind").Str("description")
	for _, name := range imgproc.AdjustKindNames() {
		if !strings.Contains(desc, name) {
			t.Errorf("kind 的说明里没有 %s：工具描述与 fx 的派发会分叉成两处", name)
		}
		// 每一种 kind 都必须有自己的读集：漏一整支分支会掉进 default（返回全量词表），
		// 后果不是报错而是这套审计对那一种 kind 整个失明——本轮的 invert 就是这样漏掉了「给反相配 vibrance」。
		if read := adjustReadBy(name); len(read) >= len(adjustVocab) {
			t.Errorf("adjustReadBy(%q) 等于全量词表：这一种 kind 的旋钮审计是失明的（少了一条 case）", name)
		}
	}
}

// TestAdjustToolBalanceGroupsNamedNotPositional 三组滑块按面板名字落到 fx 的下标。
//
// fx 的 BalanceTones[0] 是阴影，而 Photoshop 面板从上到下是高光在前：
// 位置数组会让两组对调，画面上只是「偏色方向反了」，抓不到任何报错，所以键名承重。
func TestAdjustToolBalanceGroupsNamedNotPositional(t *testing.T) {
	var warns []string
	got, e := parseBalanceTones(drawArgs(t, `{"highlights":[10,0,0],"shadows":[0,0,-20]}`), "夹具", &warns)
	if e != nil {
		t.Fatalf("解析报错：%v", e)
	}
	if got[2][0] != 10 {
		t.Errorf("highlights 该落在下标 2，得 %+v", got)
	}
	if got[0][2] != -20 {
		t.Errorf("shadows 该落在下标 0 的第三枚（黄−蓝），得 %+v", got)
	}
	if got[1] != [3]float32{} {
		t.Errorf("没给的中间调必须留在 0（不动），得 %+v", got[1])
	}
	if len(warns) != 0 {
		t.Errorf("三个组名都认识，不该有告警：%v", warns)
	}
	// 组名写错（midtone 少一个 s）不采纳任何值，但必须点名：静默收下就是一组「调了却没人读」的滑块。
	var w2 []string
	got2, e := parseBalanceTones(drawArgs(t, `{"midtone":[1,2,3]}`), "夹具", &w2)
	if e != nil {
		t.Fatalf("错组名该走告警而不是报错（多给一个键不该让整次调色失败）：%v", e)
	}
	if got2 != [3][3]float32{} {
		t.Errorf("错组名的三枚值被采纳了：%+v", got2)
	}
	if joined := strings.Join(w2, " | "); !strings.Contains(joined, `"midtone"`) {
		t.Errorf("没点名写错的组名：%s", joined)
	}
	// 每组必须是三枚：两枚会被当成「少给一枚＝不动」，而 fx 那三枚是同一条向量的三个分量。
	if _, e := parseBalanceTones(drawArgs(t, `{"shadows":[1,2]}`), "夹具", &w2); e == nil {
		t.Error("阴影组只给两枚该报错（第三枚会被静默当成 0）")
	}
}

// TestAdjustToolFactoryFillsDefaultsNotZeroValues 三处「零值不是出厂值」的地方必须由工具层补齐。
//
// 这三处写错的后果都不报错：色阶零值把跨度塌到 1e-6 再炸成 NaN（一张好图刷黑）、
// 六族范围零值是一条退化梯形（源的梯形那两支都给满权重，「只改红色族」变成六族全动）、
// 黑白权重零值把所有颜色压成 min 通道那一档灰。所以判据只比「等于出厂值」，不比任何算式。
func TestAdjustToolFactoryFillsDefaultsNotZeroValues(t *testing.T) {
	var warns []string

	lv, e := parseLevelsSpec(nil, "夹具", &warns)
	if e != nil {
		t.Fatalf("nil 色阶该按出厂值： %v", e)
	}
	if lv != imgproc.DefaultLevelsSpec() {
		t.Errorf("缺省色阶不是出厂值：%+v want %+v", lv, imgproc.DefaultLevelsSpec())
	}

	hs, e := parseHueSat(drawArgs(t, `{"ranges":[{"hue":30}]}`), "夹具", &warns)
	if e != nil {
		t.Fatalf("解析报错：%v", e)
	}
	if hs.Ranges[0].Hue != 30 {
		t.Errorf("第一族的色相没落进规格：%+v", hs.Ranges[0])
	}
	def := imgproc.DefaultHueRangesSpec()
	for i := 1; i < 6; i++ {
		if hs.Ranges[i].Bounds != def[i].Bounds {
			t.Errorf("第 %d 族没给编辑量，范围该拿出厂值兜住（零值是退化梯形＝六族全动）：%+v want %+v", i+1, hs.Ranges[i].Bounds, def[i].Bounds)
		}
	}
	if hs.Ranges[0].Bounds != def[0].Bounds {
		t.Errorf("给了 hue 但没给 bounds，范围仍该是出厂值：%+v", hs.Ranges[0].Bounds)
	}

	bw, e := parseBWWeights(jsonx.Object{}, "bw_weights", "夹具", &warns)
	if e != nil {
		t.Fatalf("解析报错：%v", e)
	}
	if bw != imgproc.DefaultBWWeightsSpec() {
		t.Errorf("缺省黑白权重不是出厂值：%+v want %+v", bw, imgproc.DefaultBWWeightsSpec())
	}
	if _, e := parseBWWeights(drawArgs(t, `{"bw_weights":[40,60,40]}`), "bw_weights", "夹具", &warns); e == nil {
		t.Error("权重只给三枚该报错（fx 按六族加权，缺的三族会被当成 0）")
	}
}

// TestAdjustToolReceiptGrayForGreyscaleSource 灰度 PNG 由解码类型自动判出，回执说得出生效的是哪条曲线。
func TestAdjustToolReceiptGrayForGreyscaleSource(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	g := image.NewGray(image.Rect(0, 0, 3, 1))
	for x, v := range []uint8{40, 120, 200} {
		g.SetGray(x, 0, color.Gray{Y: v})
	}
	f, e := os.Create(filepath.Join(dir, "gray.png"))
	if e != nil {
		t.Fatal(e)
	}
	if e := png.Encode(f, g); e != nil {
		t.Fatal(e)
	}
	f.Close()

	out := runTool(t, NewImageAdjustTool(), drawArgs(t, `{
		"input_path":"gray.png","output_path":"a.png","ops":[{"kind":"exposure","exposure":1}]}`), ctx)
	if out["gray"] != true {
		t.Error("灰度 PNG 没被判成灰度文档（应走点增益 1.732）")
	}
	// 判得出就到此为止：判不出那半（灰度 JPEG 解成 YCbCr）由门面的 gray 字段如实报出，
	// 在这一层重跑一遍只是把 imgproc 的判据抄第二次。
}
