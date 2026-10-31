package impl

import (
	"encoding/json"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	_ "image/png" // 注册 PNG 解码器：本文件用 image.Decode 复核工具画出去的那张图

	"github.com/mowen/mowen-go/src/internal/imgproc"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件是 image_draw / image_mask 两条出口的端到端判据：参数以 **JSON 文本**递进来
// （画布节点递出的就是 JSON 文本，不是 Go 结构体），产物以磁盘上的字节复核。
//
// 四条夹具口径，改动任何一条都要连判据一起改：
//   - 参数一律走 jsonx.ParseObject：直接 Put Go 值会绕过模型真实写法（数字全是 float64、
//     数组可能是 JSON 字符串），而工具层的取值宽容正是这一族会坏掉的地方；
//   - 判据只量「落位、条数、告警、货币换算」，不量 fx 的算式：那些逐位判据在
//     fx/testdata/*.tsv 的真值表那边，这里抄一遍就是把 fx 的某个错固化成期望；
//   - 颜色断言按 8 位整数读盘上的字节，容差只给量化那一步的 ±1；
//   - 每一条「静默失效」都要有对应判据：底色默认、不透明度、遮码、越界形状、
//     没被读到的旋钮、羽化不生效——这些全是不会报错、只会在画面上少东西的分支。

// drawArgs 把 JSON 文本落成工具入参。写错 JSON 立刻红，免得测试自己骗自己。
func drawArgs(t *testing.T, js string) jsonx.Object {
	t.Helper()
	o := jsonx.ParseObject(js)
	if o == nil {
		t.Fatalf("测试夹具的 JSON 解析不出来：%s", js)
	}
	return o
}

// decodePNG 读回工具写出的那张图（尺寸与像素都按盘上字节算）。
func decodePNG(t *testing.T, path string) image.Image {
	t.Helper()
	f, e := os.Open(path)
	if e != nil {
		t.Fatalf("打开产物失败：%v", e)
	}
	defer f.Close()
	img, _, e := image.Decode(f)
	if e != nil {
		t.Fatalf("解码产物失败：%v", e)
	}
	return img
}

// pxAt 取一个格子的 8 位值。统一过 NRGBAModel：解码器给的具体类型不止一种。
func pxAt(t *testing.T, img image.Image, x, y int) [4]uint8 {
	t.Helper()
	c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
	return [4]uint8{c.R, c.G, c.B, c.A}
}

// near 判一个通道值是否落在 [v-1, v+1]（量化 +0.5 截断的最坏偏差就是 1）。
func near(got, want uint8) bool {
	d := int(got) - int(want)
	if d < 0 {
		d = -d
	}
	return d <= 1
}

// warnList 取回执里的 warnings，并复核它恒为数组（工具约定：空也是空数组，不许 null）。
func warnList(t *testing.T, m map[string]any) []string {
	t.Helper()
	raw, ok := m["warnings"]
	if !ok {
		t.Fatalf("回执里没有 warnings 字段：%v", m)
	}
	list, ok := raw.([]any)
	if !ok {
		t.Fatalf("warnings 必须是数组，得 %T（null 会让调用方分两种写法）", raw)
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		out = append(out, v.(string))
	}
	return out
}

// mustText 断言业务拒绝回的是「一句人话 + nil error」，而不是 JSON 也不是 error。
// 这一族里越界尺寸、颜色取值域、缺 ops 都属参数不对——模型改了就能过，必须是文本。
func mustText(t *testing.T, tool services.Tool, js string, ctx *services.ToolContext, needles ...string) string {
	t.Helper()
	out, err := tool.Execute(drawArgs(t, js), ctx)
	if err != nil {
		t.Fatalf("%s 把参数问题返回成了 error（该回 text,nil）：%v", tool.Name(), err)
	}
	var m map[string]any
	if e := json.Unmarshal([]byte(out), &m); e == nil {
		t.Fatalf("%s 该拒绝却回了 JSON 回执：%s", tool.Name(), out)
	}
	for _, n := range needles {
		if !strings.Contains(out, n) {
			t.Errorf("%s 的拒绝文案没点名 %q：%s", tool.Name(), n, out)
		}
	}
	return out
}

func TestImageDrawNewCanvasPaintsRect(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"a/out.png","canvas_width":10,"canvas_height":10,
		"background":[255,0,0,255],
		"ops":[{"kind":"rect","x":2,"y":2,"width":4,"height":4,
		        "fill":{"kind":"solid","color":[0,0,255,255]}}]}`), ctx)
	if int(out["width"].(float64)) != 10 || int(out["height"].(float64)) != 10 {
		t.Errorf("回执尺寸 %+v，应为 10x10", out)
	}
	if int(out["ops_applied"].(float64)) != 1 || len(asList(t, out["skipped"])) != 0 {
		t.Errorf("应一笔落地、无跳过：%+v", out)
	}
	img := decodePNG(t, filepath.Join(dir, "a", "out.png"))
	if got := pxAt(t, img, 4, 4); got != [4]uint8{0, 0, 255, 255} {
		t.Errorf("矩形中心应是纯蓝（0..255 直接换算成 fx 的 0..1，再量化回来必须逐位相同），得 %v", got)
	}
	if got := pxAt(t, img, 0, 0); got != [4]uint8{255, 0, 0, 255} {
		t.Errorf("矩形外应是底色纯红，得 %v", got)
	}
	if got := pxAt(t, img, 6, 6); got != [4]uint8{255, 0, 0, 255} {
		t.Errorf("矩形是 (2,2) 起 4x4，右下应止于 (5,5)；(6,6) 已被画到，得 %v", got)
	}
}

func TestImageDrawBackgroundDefaultAndExplicitTransparent(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	// 没写 background：默认不透明白。这一条必须量盘上字节——默认成透明时
	// 模型看到的是「画成功了但文件是空的」，那正是这一族最贵的静默。
	plain := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"d.png","canvas_width":4,"canvas_height":4,
		"ops":[{"kind":"rect","x":0,"y":0,"width":1,"height":1,"fill":{"kind":"solid","color":[0,0,0,255]}}]}`), ctx)
	if len(warnList(t, plain)) != 0 {
		t.Errorf("默认底色不该有告警：%v", plain["warnings"])
	}
	img := decodePNG(t, filepath.Join(dir, "d.png"))
	if got := pxAt(t, img, 2, 2); got != [4]uint8{255, 255, 255, 255} {
		t.Errorf("留空 background 应是不透明白，得 %v", got)
	}
	// 显式 [0,0,0,0] 仍是全透明：默认值不许吃掉用户明确写出的透明。
	runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"t.png","canvas_width":4,"canvas_height":4,"background":[0,0,0,0],
		"ops":[{"kind":"rect","x":0,"y":0,"width":1,"height":1,"fill":{"kind":"solid","color":[0,0,0,255]}}]}`), ctx)
	img = decodePNG(t, filepath.Join(dir, "t.png"))
	if got := pxAt(t, img, 3, 3); got[3] != 0 {
		t.Errorf("显式 [0,0,0,0] 要保留透明，(3,3) 的 alpha 得 %v", got)
	}
}

func TestImageDrawOnExistingImageKeepsSize(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	writePNG(t, filepath.Join(dir, "in.png"), 12, 8)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"on.png","input_path":"in.png",
		"ops":[{"kind":"ellipse","x":4,"y":2,"width":4,"height":4,"fill":{"kind":"solid","color":[0,255,0,255]}}]}`), ctx)
	if out["input"] != "in.png" {
		t.Errorf("在已有图上画时回执要交代来源，得 %v", out["input"])
	}
	if w, h := int(out["width"].(float64)), int(out["height"].(float64)); w != 12 || h != 8 {
		t.Errorf("尺寸应随输入图，得 %dx%d", w, h)
	}
	img := decodePNG(t, filepath.Join(dir, "on.png"))
	if got := pxAt(t, img, 6, 4); !near(got[1], 255) || got[0] > 8 {
		t.Errorf("椭圆中心应是绿的，得 %v", got)
	}
	if got := pxAt(t, img, 0, 0); got != [4]uint8{200, 40, 40, 255} {
		t.Errorf("椭圆外应保留原图像素，得 %v", got)
	}
}

func TestImageDrawSelectionConfinsWithCurrencyFromJSON(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"sel.png","canvas_width":10,"canvas_height":10,"background":[255,255,255,255],
		"selections":[{"kind":"rect","x":0,"y":0,"width":5,"height":10}],
		"ops":[{"kind":"rect","x":0,"y":0,"width":10,"height":10,"fill":{"kind":"solid","color":[0,0,0,255]}}]}`), ctx)
	if int(out["ops_applied"].(float64)) != 1 {
		t.Fatalf("选区内的形状应落地：%+v", out)
	}
	if got := int(out["selected_pixels"].(float64)); got != 50 {
		t.Errorf("左半 5x10 选区应是 50 格，得 %d", got)
	}
	b := asList(t, out["selection_bounds"])
	if int(b[0].(float64)) != 0 || int(b[2].(float64)) != 5 {
		t.Errorf("选区外接框应为 [0,0,5,10]，得 %v", b)
	}
	img := decodePNG(t, filepath.Join(dir, "sel.png"))
	if got := pxAt(t, img, 2, 5); got[0] > 8 {
		t.Errorf("选区内该被涂黑，得 %v", got)
	}
	if got := pxAt(t, img, 8, 5); got != [4]uint8{255, 255, 255, 255} {
		t.Errorf("选区外一格都不许动，得 %v", got)
	}
}

func TestImageDrawOpacityActuallyBlends(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	// 0.5 的红压在白底上：绿通道应是 127/128。不透明度没递进 fx 时这里会是纯红 0。
	runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"op.png","canvas_width":8,"canvas_height":8,"background":[255,255,255,255],
		"ops":[{"kind":"rect","x":0,"y":0,"width":8,"height":8,"opacity":0.5,
		        "fill":{"kind":"solid","color":[255,0,0,255]}}]}`), ctx)
	img := decodePNG(t, filepath.Join(dir, "op.png"))
	got := pxAt(t, img, 4, 4)
	if !near(got[0], 255) || !near(got[1], 128) || !near(got[2], 128) {
		t.Errorf("opacity 0.5 的红在白底上应约为 (255,128,128)，得 %v", got)
	}
}

func TestImageDrawBucketAndImageOpFromJSON(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	// 泛洪：白底上从 (1,1) 倒绿，整幅同色 → 全幅变绿。
	runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"bk.png","canvas_width":8,"canvas_height":8,"background":[255,255,255,255],
		"ops":[{"kind":"bucket","seed":{"x":1,"y":1},"tolerance":10,"contiguous":true,
		        "color":[0,255,0,255]}]}`), ctx)
	img := decodePNG(t, filepath.Join(dir, "bk.png"))
	if got := pxAt(t, img, 7, 7); !near(got[1], 255) || got[0] > 8 {
		t.Errorf("泛洪应铺满白底，(7,7) 得 %v", got)
	}
	// 叠图：另一张 4x4 的红图按偏移 (3,3) 压进 10x10 白底。
	writePNG(t, filepath.Join(dir, "layer.png"), 4, 4)
	runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"ly.png","canvas_width":10,"canvas_height":10,"background":[255,255,255,255],
		"ops":[{"kind":"image","source_image":"layer.png","offset":{"x":3,"y":3}}]}`), ctx)
	img = decodePNG(t, filepath.Join(dir, "ly.png"))
	if got := pxAt(t, img, 5, 5); got != [4]uint8{200, 40, 40, 255} {
		t.Errorf("叠图落位后 (5,5) 应是图层原色，得 %v", got)
	}
	if got := pxAt(t, img, 1, 1); got != [4]uint8{255, 255, 255, 255} {
		t.Errorf("偏移 (3,3) 之外不该有图层像素，得 %v", got)
	}
}

func TestImageDrawImageOpHonoursMask(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	// 4x4 图层 + 左半全黑(0)的灰度遮码：左半的红必须进不来（红通道当覆盖率）。
	writePNG(t, filepath.Join(dir, "layer.png"), 4, 4)
	// 先钉住「负半径当场拒」：contract 走的是 fx.Contract＝反相再 Expand（distance.go:221-232），
	// 放过去等于把选区反成整幅，遮码会反过来挡住该露的那一半。
	mustText(t, NewImageMaskTool(), `{
		"input_path":"layer.png","output_path":"m.png",
		"selections":[{"kind":"rect","x":2,"y":0,"width":2,"height":4}],"modify":{"contract":-1e9}}`, ctx, "为负")
	// 真正造遮码的是下面这条。
	out := runTool(t, NewImageMaskTool(), drawArgs(t, `{
		"input_path":"layer.png","output_path":"m.png",
		"selections":[{"kind":"rect","x":2,"y":0,"width":2,"height":4}]}`), ctx)
	if int(out["selected_pixels"].(float64)) != 8 {
		t.Fatalf("遮码应选出右半 8 格：%+v", out)
	}
	runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"masked.png","canvas_width":4,"canvas_height":4,"background":[0,0,0,255],
		"ops":[{"kind":"image","source_image":"layer.png","offset":{"x":0,"y":0},"mask_path":"m.png"}]}`), ctx)
	img := decodePNG(t, filepath.Join(dir, "masked.png"))
	if got := pxAt(t, img, 0, 0); got != [4]uint8{0, 0, 0, 255} {
		t.Errorf("遮码左半（覆盖率 0）应还是黑底，得 %v", got)
	}
	if got := pxAt(t, img, 3, 3); got != [4]uint8{200, 40, 40, 255} {
		t.Errorf("遮码右半（覆盖率 1）应露出图层，得 %v", got)
	}
}

func TestImageDrawNamesUnreadKnobs(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"k.png","canvas_width":6,"canvas_height":6,"background":[255,255,255,255],
		"selections":[{"kind":"rect","x":0,"y":0,"width":2,"height":2,"fuzziness":30}],
		"ops":[{"kind":"rect","x":0,"y":0,"width":6,"height":6,
		        "fill":{"kind":"solid","color":[0,0,0,255]},
		        "tolerance":5,"strokeWidth":3}]}`), ctx)
	ws := strings.Join(warnList(t, out), "\n")
	// 每条都要「键名 + 归因」同时命中：只查键名的话，把「认不出」写成「别的种类里生效」也照样过，
	// 而那正是模型最需要分清的一件事——拼错的旋钮要改拼写，放错种类的旋钮要挪对象，改法完全不同。
	// 嵌套对象没有 additionalProperties:false 那道闸，这一条是它唯一的出口。
	for _, pair := range [][2]string{{"fuzziness", "只在别的种类里生效"},
		{"tolerance", "只在别的种类里生效"}, {"strokeWidth", "认不出，没有任何东西读它"}} {
		if !strings.Contains(ws, pair[0]) || !strings.Contains(ws, pair[1]) {
			t.Errorf("告警没同时点名 %q 及其归因 %q：%s", pair[0], pair[1], ws)
		}
	}
	if int(out["ops_applied"].(float64)) != 1 {
		t.Errorf("多给一个键不该让整条失败：%+v", out)
	}
}

func TestImageDrawSkipsWithHonestReasons(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"s.png","canvas_width":10,"canvas_height":10,"background":[255,255,255,255],
		"ops":[{"kind":"rect","x":50,"y":50,"width":4,"height":4,"fill":{"kind":"solid","color":[0,0,0,255]}},
		      {"kind":"rect","x":2,"y":2,"width":0,"height":5,"fill":{"kind":"solid","color":[0,0,0,255]}},
		      {"kind":"rect","x":1,"y":1,"width":2,"height":2,"fill":{"kind":"none"}}]}`), ctx)
	if int(out["ops_applied"].(float64)) != 0 {
		t.Errorf("三条都画不出来，applied 应为 0：%+v", out)
	}
	items := asList(t, out["skipped"])
	if len(items) != 3 {
		t.Fatalf("skipped 应逐条点名 3 条，得 %d", len(items))
	}
	reasons := []string{}
	for _, it := range items {
		m := asMap(t, it)
		if int(m["index"].(float64)) != len(reasons)+1 {
			t.Errorf("skipped 的序号要能对上原数组：%v", m)
		}
		reasons = append(reasons, m["reason"].(string))
	}
	if !strings.Contains(reasons[0], "不相交") || !strings.Contains(reasons[0], "(50,50)") {
		t.Errorf("第 1 条该报「与画布不相交」并点名真实位置，得 %q", reasons[0])
	}
	if !strings.Contains(reasons[1], "宽或高为 0") {
		t.Errorf("第 2 条该报退化原因而不是「不相交」，得 %q", reasons[1])
	}
	if !strings.Contains(reasons[2], "颜料") {
		t.Errorf("第 3 条该报「填充与描边都没可画的颜料」，得 %q", reasons[2])
	}
}

func TestImageDrawRejectsBadParametersAsText(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	tool := NewImageDrawTool()
	// 颜色越界：0..255 是这一档的货币，越界要当场报错而不是夹一下照画。
	mustText(t, tool, `{"output_path":"e1.png","canvas_width":4,"canvas_height":4,
		"ops":[{"kind":"rect","x":0,"y":0,"width":2,"height":2,"fill":{"kind":"solid","color":[300,0,0]}}]}`, ctx, "0..255")
	// 实色没给颜色：默认成黑色透明会得到「回执成功、图上没东西」。
	mustText(t, tool, `{"output_path":"e2.png","canvas_width":4,"canvas_height":4,
		"ops":[{"kind":"rect","x":0,"y":0,"width":2,"height":2,"fill":{"kind":"solid"}}]}`, ctx, "没给 color")
	// 不透明度写 0：门面把 <=0 当「没填」，照办就等于画成不透明——只能拒。
	mustText(t, tool, `{"output_path":"e3.png","canvas_width":4,"canvas_height":4,
		"ops":[{"kind":"rect","x":0,"y":0,"width":2,"height":2,"opacity":0,"fill":{"kind":"solid","color":[0,0,0,255]}}]}`, ctx, "没填")
	// 画布尺寸：新建时缺宽高。
	mustText(t, tool, `{"output_path":"e4.png","ops":[]}`, ctx, "canvas_width")
	// 体积闸：浮点面按每格 32 字节起算，这张闸是拿 JSON 数字换内存的唯一屏障。
	mustText(t, tool, `{"output_path":"e5.png","canvas_width":30000,"canvas_height":30000,
		"ops":[{"kind":"rect","x":0,"y":0,"width":1,"height":1,"fill":{"kind":"solid","color":[0,0,0,255]}}]}`, ctx, "上限")
	// 渐变没色标：门面的错误文案要原样递出去，模型才知道改哪。
	mustText(t, tool, `{"output_path":"e6.png","canvas_width":4,"canvas_height":4,
		"ops":[{"kind":"rect","x":0,"y":0,"width":2,"height":2,"fill":{"kind":"linear"}}]}`, ctx, "色标")
	// 认不出的 kind 由门面报错，文案里带着权威清单。
	mustText(t, tool, `{"output_path":"e7.png","canvas_width":4,"canvas_height":4,
		"ops":[{"kind":"brush","x":0,"y":0}]}`, ctx, "认不出的指令种类")
}

func TestImageDrawHardErrorsAreSandboxAndExt(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	// 输出后缀不在可写清单里、以及越出工作目录，都是硬错：改参数也没用，必须回 error。
	if _, e := NewImageDrawTool().Execute(drawArgs(t,
		`{"output_path":"out.txt","canvas_width":4,"canvas_height":4,"ops":[{"kind":"rect"}]}`), ctx); e == nil {
		t.Error("输出后缀不合法该回硬错（沙箱/格式类），却成功了")
	}
	if _, e := NewImageDrawTool().Execute(drawArgs(t,
		`{"output_path":"../out.png","canvas_width":4,"canvas_height":4,"ops":[{"kind":"rect"}]}`), ctx); e == nil {
		t.Error("越出工作目录该回硬错，却被吞成了回执")
	}
	if _, e := NewImageMaskTool().Execute(drawArgs(t,
		`{"input_path":"../in.png","output_path":"m.png"}`), ctx); e == nil {
		t.Error("掩码的输入越界也该回硬错")
	}
}

func TestImageMaskWritesGrayscaleAndStats(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	writePNG(t, filepath.Join(dir, "in.png"), 10, 10)
	out := runTool(t, NewImageMaskTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"m.png",
		"selections":[{"kind":"rect","x":2,"y":2,"width":4,"height":4}]}`), ctx)
	if int(out["width"].(float64)) != 10 || int(out["height"].(float64)) != 10 {
		t.Errorf("掩码必须与来源同尺寸：%+v", out)
	}
	if int(out["selected_pixels"].(float64)) != 16 {
		t.Errorf("应选到 16 格：%+v", out)
	}
	if out["empty"] != false {
		t.Errorf("非空选区不该报 empty：%+v", out)
	}
	b := asList(t, out["bounds"])
	if int(b[0].(float64)) != 2 || int(b[2].(float64)) != 6 || int(b[3].(float64)) != 6 {
		t.Errorf("外接框应为 [2,2,6,6]，得 %v", b)
	}
	img := decodePNG(t, filepath.Join(dir, "m.png"))
	if got := pxAt(t, img, 4, 4); got[0] != 255 || got[1] != 255 || got[2] != 255 || got[3] != 255 {
		t.Errorf("掩码内应是不透明白（r=g=b=覆盖率 1），得 %v", got)
	}
	if got := pxAt(t, img, 0, 0); got[0] != 0 || got[3] != 255 {
		t.Errorf("掩码外应是纯黑且不透明（灰度遮码的 alpha 不许当覆盖率），得 %v", got)
	}
}

func TestImageMaskEmptyCasesWarnInsteadOfFailing(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	writePNG(t, filepath.Join(dir, "in.png"), 10, 10)
	// 一条选区都没给：全黑那张 + 点名。这是合法请求（「当前没有选区」），不是错误。
	out := runTool(t, NewImageMaskTool(), drawArgs(t, `{"input_path":"in.png","output_path":"n.png"}`), ctx)
	if out["empty"] != true {
		t.Errorf("没给选区就该是全黑：%+v", out)
	}
	if ws := strings.Join(warnList(t, out), "\n"); !strings.Contains(ws, "一条选区都没给") {
		t.Errorf("全黑这件事必须说出来：%s", ws)
	}
	// 交选不相交：合并后为空，按源是「没有选区」，不是失败。
	out = runTool(t, NewImageMaskTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"x.png",
		"selections":[{"kind":"rect","x":0,"y":0,"width":2,"height":2},
		              {"kind":"rect","x":8,"y":8,"width":2,"height":2,"mode":"intersect"}]}`), ctx)
	if out["empty"] != true {
		t.Errorf("两枚不相交框的交选应为空：%+v", out)
	}
	if ws := strings.Join(warnList(t, out), "\n"); !strings.Contains(ws, "合并之后是空的") {
		t.Errorf("空的原因要写清楚，不许只报 empty：%s", ws)
	}
	// 收缩吃光：另一条原因，另一句话。
	out = runTool(t, NewImageMaskTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"c.png",
		"selections":[{"kind":"rect","x":1,"y":1,"width":2,"height":2}],"modify":{"contract":9}}`), ctx)
	if ws := strings.Join(warnList(t, out), "\n"); !strings.Contains(ws, "形变之后掩码空了") {
		t.Errorf("被收缩吃光要单独点名：%s", ws)
	}
}

func TestImageMaskFeatherIsNamedAndChangesNothing(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	writePNG(t, filepath.Join(dir, "in.png"), 10, 10)
	base := runTool(t, NewImageMaskTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"f0.png",
		"selections":[{"kind":"rect","x":2,"y":2,"width":6,"height":6}]}`), ctx)
	if len(warnList(t, base)) != 0 {
		t.Errorf("没设羽化时不许出现「未生效」那种噪声：%v", base["warnings"])
	}
	out := runTool(t, NewImageMaskTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"f1.png",
		"selections":[{"kind":"rect","x":2,"y":2,"width":6,"height":6}],"modify":{"feather":3}}`), ctx)
	ws := strings.Join(warnList(t, out), "\n")
	if !strings.Contains(ws, "羽化") || !strings.Contains(ws, "未生效") {
		t.Errorf("羽化没移植必须说出来：%s", ws)
	}
	a, _ := os.ReadFile(filepath.Join(dir, "f0.png"))
	b, _ := os.ReadFile(filepath.Join(dir, "f1.png"))
	if string(a) != string(b) {
		t.Error("羽化未生效时字节必须与不设时相同：说了不生效却还改了图，比静默更糟")
	}
}

func TestImageMaskJpegSaysSoftEdgesLoss(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	writePNG(t, filepath.Join(dir, "in.png"), 10, 10)
	out := runTool(t, NewImageMaskTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"m.jpg",
		"selections":[{"kind":"ellipse","x":2,"y":2,"width":6,"height":6,"anti_alias":true}]}`), ctx)
	if ws := strings.Join(warnList(t, out), "\n"); !strings.Contains(ws, "JPEG") {
		t.Errorf("灰度掩码写成 JPEG 要提示块噪：%s", ws)
	}
}

func TestSelectionsAcceptJSONStringAndWandSeed(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	writePNG(t, filepath.Join(dir, "in.png"), 10, 10)
	// 模型把数组写成 JSON 文本是本族真实形态（mediaCollectPaths 同一条宽容），掩码这条也要吃得下。
	out := runTool(t, NewImageMaskTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"w.png",
		"selections":"[{\"kind\":\"wand\",\"seed\":[3,3],\"tolerance\":5,\"contiguous\":true}]"}`), ctx)
	// 整幅纯色，容差 5 也连成一片：100 格全选。
	if got := int(out["selected_pixels"].(float64)); got != 100 {
		t.Errorf("纯色图上魔棒应全选，得 %d（回执 %+v）", got, out)
	}
	// 种子在画布外：不许报错，也不许「顺手」选一片。
	out = runTool(t, NewImageMaskTool(), drawArgs(t, `{
		"input_path":"in.png","output_path":"w2.png",
		"selections":[{"kind":"wand","seed":{"x":99,"y":99},"tolerance":5,"contiguous":true}]}`), ctx)
	if out["empty"] != true {
		t.Errorf("越界种子应回全黑：%+v", out)
	}
}

func TestDrawColorCurrencyIsConvertedExactlyOnce(t *testing.T) {
	// 货币闸：工具层收 0..255，门面收 0..1，乘 255 只许发生在 u8To1 一处。
	// 这里量「128 这个中灰进去之后盘上还是 128」——两次换算（先 /255 再 ×255）
	// 一旦在中间多夹一次，249 这类值就会漂。
	dir := t.TempDir()
	ctx := services.Of(dir)
	for _, v := range []int{0, 1, 128, 200, 249, 255} {
		name := "c" + jsonNum(v) + ".png"
		runTool(t, NewImageDrawTool(), drawArgs(t, `{
			"output_path":"`+name+`","canvas_width":3,"canvas_height":3,"background":[0,0,0,255],
			"ops":[{"kind":"rect","x":0,"y":0,"width":3,"height":3,
			        "fill":{"kind":"solid","color":[`+jsonNum(v)+`,0,0,255]}}]}`), ctx)
		img := decodePNG(t, filepath.Join(dir, name))
		if got := pxAt(t, img, 1, 1); int(got[0]) != v {
			t.Errorf("红通道 %d 进 %d 出：换算必须只做一次，得 %d", v, v, got[0])
		}
	}
}

// jsonNum 一个整数写成 JSON 字面量（夹具里拼字符串用，避开 fmt 的宽度补零）。
func jsonNum(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// TestImageDrawSideGateRejectsThinHugeCanvas 体积闸的单边那一条要能单独拦住细长画布。
//
// 1×20001 的总格数远没碰到 2,500 万那档，只有「单边」这条判据能拒它。两条闸随便摘一条
// 都会静默放行，而 fx 的核半径与外接框都是按单边算的。
func TestImageDrawSideGateRejectsThinHugeCanvas(t *testing.T) {
	mustText(t, NewImageDrawTool(), `
		{"output_path":"side.png","canvas_width":1,"canvas_height":20001,
		 "ops":[{"kind":"rect","x":0,"y":0,"width":1,"height":1,"fill":{"kind":"solid","color":[0,0,0,255]}}]}`,
		services.Of(t.TempDir()), "单边")
}

// TestImageDrawReceiptFieldContract 两条工具的回执键名是画布与前端取产物的唯一口子。
//
// 键名漂了不会报错：节点只会当「这一格没有产出」，前端那张产物卡变空。所以按逐字清单钉，
// 并真的从 output 键去读盘（而不是拿测试自己拼的路径）。
func TestImageDrawReceiptFieldContract(t *testing.T) {
	for _, tc := range []struct {
		name string
		tool services.Tool
		js   string
		out  string
		keys []string
	}{
		{"image_draw", NewImageDrawTool(), `
			{"output_path":"d.png","canvas_width":4,"canvas_height":4,"background":[0,0,0,0],
			 "ops":[{"kind":"rect","x":0,"y":0,"width":2,"height":2,"fill":{"kind":"solid","color":[255,0,0,255]}}]}`,
			"d.png",
			[]string{"output", "width", "height", "ops_total", "ops_applied", "skipped",
				"selected_pixels", "selection_bounds", "size_after", "warnings"}},
		{"image_mask", NewImageMaskTool(), `
			{"input_path":"seed.png","output_path":"m.png",
			 "selections":[{"kind":"rect","x":0,"y":0,"width":2,"height":2}]}`,
			"m.png",
			[]string{"input", "output", "width", "height", "empty", "selected_pixels",
				"coverage_sum", "bounds", "full_pixels", "size_after", "warnings"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.name == "image_mask" {
				// image_mask 只读不画：先经 imgproc 的出口写一张种子图，产物路径由入参给出。
				runTool(t, NewImageDrawTool(), drawArgs(t, `
					{"output_path":"seed.png","canvas_width":4,"canvas_height":4,"background":[0,0,0,0],
					 "ops":[{"kind":"rect","x":0,"y":0,"width":4,"height":4,"fill":{"kind":"solid","color":[0,255,0,255]}}]}`),
					services.Of(dir))
			}
			m := runTool(t, tc.tool, drawArgs(t, tc.js), services.Of(dir))
			for _, k := range tc.keys {
				if _, ok := m[k]; !ok {
					t.Errorf("%s 的回执缺键 %q：%+v", tc.name, k, m)
				}
			}
			if got := m["output"]; got != tc.out {
				t.Errorf("%s 的 output 要回相对路径 %q，实际 %v", tc.name, tc.out, got)
			}
			// 真的按回执里那把键去读盘：路径拼接由工具负责，测试不许自己再拼一遍。
			mustExist(t, filepath.Join(dir, tc.out))
		})
	}
}

// TestDrawColorArrayLengthAndDefaultAlpha 颜色数组的长度闸与「三位＝不透明」那条缺省。
//
// 两个都得量：长度上限没了就是第 5 个数被静默丢掉（模型以为写了个遮罩色）；
// 缺省 alpha 写错就是整张图透明，而回执照旧报成功。
func TestDrawColorArrayLengthAndDefaultAlpha(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	runTool(t, NewImageDrawTool(), drawArgs(t, `
		{"output_path":"rgb.png","canvas_width":3,"canvas_height":3,"background":[0,0,0,0],
		 "ops":[{"kind":"rect","x":0,"y":0,"width":3,"height":3,"fill":{"kind":"solid","color":[255,0,0]}}]}`), ctx)
	if p := pxAt(t, decodePNG(t, filepath.Join(dir, "rgb.png")), 1, 1); p != [4]uint8{255, 0, 0, 255} {
		t.Errorf("[r,g,b] 三枚要按不透明办，拿到 %v", p)
	}
	mustText(t, NewImageDrawTool(), `
		{"output_path":"five.png","canvas_width":3,"canvas_height":3,
		 "ops":[{"kind":"rect","x":0,"y":0,"width":1,"height":1,"fill":{"kind":"solid","color":[0,0,0,255,255]}}]}`,
		ctx, "3 或 4")
}

// ───────────────────────── 扁平颜料与逐条跳过（真机失效 run lr-mvdaqtp42jf99930 的复现）

// TestImageDrawFlatStrokePaintsRing 模型真写出来的那枚描边：颜料平铺在 stroke 上
// （SVG/CSS 的写法，也是 Photoshop 面板的写法）。工具当时整条拒收，一个像素都没落，
// 交付验收连判三轮「未提供任何实际设计」，工作目录到最后是空的。
// 现在必须真画出描边，并把「按扁平取的」说进 warnings，让模型知道规范写法在哪。
func TestImageDrawFlatStrokePaintsRing(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"flat_stroke.png","canvas_width":12,"canvas_height":12,"background":[255,255,255,255],
		"ops":[{"kind":"rect","x":2,"y":2,"width":8,"height":8,
		        "stroke":{"color":[0,0,255,255],"width":2,"cap":"round","join":"round"}}]}`), ctx)
	if int(out["ops_applied"].(float64)) != 1 || len(asList(t, out["skipped"])) != 0 {
		t.Fatalf("扁平 stroke 要一笔落地：%+v", out)
	}
	img := decodePNG(t, filepath.Join(dir, "flat_stroke.png"))
	// 宽 2 的居中描边盖住轮廓线 x=2 那一列；中心没有 fill，必须仍是白底。
	if p := pxAt(t, img, 2, 6); p[2] < 200 || p[0] > 60 {
		t.Errorf("描边该落在轮廓上（蓝），(2,6) 拿到 %v", p)
	}
	if p := pxAt(t, img, 6, 6); p != [4]uint8{255, 255, 255, 255} {
		t.Errorf("没给 fill 就不该有填充，中心拿到 %v", p)
	}
	if w := strings.Join(warnList(t, out), "\n"); !strings.Contains(w, "扁平") || !strings.Contains(w, "stroke.paint") {
		t.Errorf("warnings 要点名扁平取用并给出规范写法：%s", w)
	}
}

// TestImageDrawFlatColorFillsShape 形状没给 fill 时 op 级 color 当实色填充：
// 同一条指令里模型只写了 color，那是它对「这一笔什么颜色」的唯一表述。
func TestImageDrawFlatColorFillsShape(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"flat_fill.png","canvas_width":9,"canvas_height":9,"background":[0,0,0,0],
		"ops":[{"kind":"ellipse","x":0,"y":0,"width":9,"height":9,"color":[0,255,0,255]}]}`), ctx)
	if int(out["ops_applied"].(float64)) != 1 {
		t.Fatalf("扁平 color 要当成实色填充：%+v", out)
	}
	if p := pxAt(t, decodePNG(t, filepath.Join(dir, "flat_fill.png")), 4, 4); p != [4]uint8{0, 255, 0, 255} {
		t.Errorf("椭圆中心应是纯绿，拿到 %v", p)
	}
	if w := strings.Join(warnList(t, out), "\n"); !strings.Contains(w, "扁平") || !strings.Contains(w, "fill") {
		t.Errorf("warnings 要点名扁平取用并给出 fill 这一规范写法：%s", w)
	}
}

// TestImageDrawOneBadOpDoesNotKillTheBatch 三条里第 2 条颜色越界：前后两条都要照画。
// 修前是「9 条里坏 1 条 → 前 8 条一起没画」，那条路径把整条设计链推回了口头方案。
func TestImageDrawOneBadOpDoesNotKillTheBatch(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"partial.png","canvas_width":10,"canvas_height":10,"background":[255,255,255,255],
		"ops":[{"kind":"rect","x":0,"y":0,"width":3,"height":3,"fill":{"kind":"solid","color":[0,0,255,255]}},
		      {"kind":"rect","x":3,"y":3,"width":3,"height":3,"fill":{"kind":"solid","color":[300,0,0]}},
		      {"kind":"rect","x":6,"y":6,"width":3,"height":3,"fill":{"kind":"solid","color":[255,0,0,255]}}]}`), ctx)
	if int(out["ops_total"].(float64)) != 3 || int(out["ops_applied"].(float64)) != 2 {
		t.Fatalf("账面要按模型写的那份数组算：total=3 applied=2，拿到 %+v", out)
	}
	items := asList(t, out["skipped"])
	if len(items) != 1 {
		t.Fatalf("只该跳过第 2 条，得 %d：%+v", len(items), out)
	}
	m := asMap(t, items[0])
	if int(m["index"].(float64)) != 2 || !strings.Contains(m["reason"].(string), "0..255") {
		t.Errorf("跳过要按原数组序号点名并给出改法：%v", m)
	}
	img := decodePNG(t, filepath.Join(dir, "partial.png"))
	if p := pxAt(t, img, 1, 1); p != [4]uint8{0, 0, 255, 255} {
		t.Errorf("第 1 条不该被连坐，(1,1) 拿到 %v", p)
	}
	if p := pxAt(t, img, 7, 7); p != [4]uint8{255, 0, 0, 255} {
		t.Errorf("第 3 条不该被连坐，(7,7) 拿到 %v", p)
	}
}

// TestImageDrawSkipIndicesFollowOriginalArray 两份「没落地」的序号口径：
// 解析层跳过的不占位，门面只看得到保留下来的那几条，它报的「第 2 条」其实是原数组第 3 条。
// 不换算就是 2 —— 模型会去改那条已经画对了的指令，下一轮原样再犯。
func TestImageDrawSkipIndicesFollowOriginalArray(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"idx.png","canvas_width":10,"canvas_height":10,"background":[255,255,255,255],
		"ops":[{"kind":"brush","x":0,"y":0},
		      {"kind":"rect","x":0,"y":0,"width":3,"height":3,"fill":{"kind":"solid","color":[0,0,255,255]}},
		      {"kind":"rect","x":4,"y":4,"width":0,"height":5,"fill":{"kind":"solid","color":[0,0,0,255]}}]}`), ctx)
	if int(out["ops_applied"].(float64)) != 1 {
		t.Fatalf("第 2 条要画出来：%+v", out)
	}
	got := []int{}
	for _, it := range asList(t, out["skipped"]) {
		got = append(got, int(asMap(t, it)["index"].(float64)))
	}
	if len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("跳过清单的序号必须是原数组的 1 与 3（门面那条不换算就会报成 2），得 %v", got)
	}
}

// TestImageDrawNestedPaintWins 两种写法同时在场：嵌套的 fill/paint 说了算，
// 而让位的那一枚必须在 warnings 里点名——静默收下就等于模型以为自己那笔生效了。
func TestImageDrawNestedPaintWins(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"both.png","canvas_width":9,"canvas_height":9,"background":[0,0,0,0],
		"ops":[{"kind":"rect","x":0,"y":0,"width":9,"height":9,"color":[255,0,0,255],
		        "fill":{"kind":"solid","color":[0,0,255,255]}}]}`), ctx)
	if p := pxAt(t, decodePNG(t, filepath.Join(dir, "both.png")), 4, 4); p != [4]uint8{0, 0, 255, 255} {
		t.Errorf("fill 要在场时压过扁平 color，拿到 %v", p)
	}
	w := strings.Join(warnList(t, out), "\n")
	if !strings.Contains(w, "同时给了 color 与 fill") || !strings.Contains(w, "没用上") {
		t.Errorf("被让位的扁平 color 必须点名：%s", w)
	}
}

// TestImageDrawStrokeWithoutAnyPaintStillRejected 既没 paint 也没 color：仍然拒，
// 但文案要一次给全两种写法（真机那次模型拿着「没给 paint」重发了两轮同一个形状）。
func TestImageDrawStrokeWithoutAnyPaintStillRejected(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	mustText(t, NewImageDrawTool(), `
		{"output_path":"no.png","canvas_width":6,"canvas_height":6,
		 "ops":[{"kind":"rect","x":1,"y":1,"width":3,"height":3,"stroke":{"width":2}}]}`,
		ctx, "stroke 没有颜料", "stroke.paint", "color")
}

// TestImageDrawUnknownKindNamedWithAuthoritativeList 认不出的 kind 逐条跳过，
// 文案里带着权威清单（模型只有八种可写，不给清单就只能猜下一轮）。
func TestImageDrawUnknownKindNamedWithAuthoritativeList(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"kind.png","canvas_width":8,"canvas_height":8,"background":[255,255,255,255],
		"ops":[{"kind":"circle","x":0,"y":0,"width":3,"height":3},
		      {"kind":"rect","x":4,"y":4,"width":3,"height":3,"fill":{"kind":"solid","color":[0,0,255,255]}}]}`), ctx)
	if int(out["ops_applied"].(float64)) != 1 {
		t.Fatalf("第 2 条不该被连坐：%+v", out)
	}
	it := asMap(t, asList(t, out["skipped"])[0])
	rs := it["reason"].(string)
	if !strings.Contains(rs, "认不出的指令种类") || !strings.Contains(rs, "rounded_rect") {
		t.Errorf("原因要点名种类并给出权威清单：%s", rs)
	}
}

// TestDrawKindListIsOneSource 八种 kind 的清单只有一个出处：
// schema 文案与逐条跳过的错误文案都从 drawKindOrder 来；opReadBy 必须每条都有自己的分支
// （掉进 default 就等于「读哪些键」这张表漏了这一种，审计会把它的全部键都当成读得到）。
func TestDrawKindListIsOneSource(t *testing.T) {
	if len(drawKindOrder) != 8 {
		t.Fatalf("kind 清单该是 8 种（与 imgproc.applyOp 的分派同数量），得 %d", len(drawKindOrder))
	}
	all := strings.Join(keysSorted(opVocab), ",")
	for _, k := range drawKindOrder {
		if !drawKinds[k] {
			t.Errorf("drawKinds 漏了 %q", k)
		}
		if strings.Join(keysSorted(opReadBy(k)), ",") == all {
			t.Errorf("opReadBy(%q) 落进了 default 分支（回落到全量 opVocab＝这张表漏了这一种）", k)
		}
	}
	// image 的像素来自 source_image，bucket 的颜料走 op.Color：扁平 color 不许把它们带成填充。
	if drawPaintedKinds[imgproc.DrawImage] || drawPaintedKinds[imgproc.DrawBucket] {
		t.Error("扁平 color 的取用范围必须只有走路径的那六种")
	}
	// schema 里的 kind 取值串逐字来自那份清单（写两处就会分叉成两处）。
	if got := drawOpItemSchema().Obj("kind").Str("description"); got != drawKindsText() {
		t.Errorf("schema 的 kind 描述不是从清单来的：%q vs %q", got, drawKindsText())
	}
}

// keysSorted 布尔键集合的稳定形态，只给上面那条比较用。
func keysSorted(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
// TestImageDrawStrokeCollisionWarns stroke 里同时给扁平 color 与嵌套 paint 时取 paint，
// 而被让位的那一枚必须点名（静默收下就等于告诉模型「你写的红圈生效了」，实际画的是蓝的）。
// 像素判据按「整幅找不到纯红、找得到纯蓝」写：宽 2 的描边边缘会半覆盖，逐格钉颜色会把这条
// 判据绑死在落位细节上，那种红既不是回归也说不清是谁的错。
func TestImageDrawStrokeCollisionWarns(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)
	out := runTool(t, NewImageDrawTool(), drawArgs(t, `{
		"output_path":"sc.png","canvas_width":9,"canvas_height":9,"background":[0,0,0,0],
		"ops":[{"kind":"rect","x":0,"y":0,"width":9,"height":9,
		        "stroke":{"width":2,"align":"inside","color":[255,0,0,255],
		                 "paint":{"kind":"solid","color":[0,0,255,255]}}}]}`), ctx)
	img := decodePNG(t, filepath.Join(dir, "sc.png"))
	red, blue := 0, 0
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			switch pxAt(t, img, x, y) {
			case [4]uint8{255, 0, 0, 255}:
				red++
			case [4]uint8{0, 0, 255, 255}:
				blue++
			}
		}
	}
	if red != 0 {
		t.Errorf("扁平 color 让位时不该画出纯红，找到 %d 格", red)
	}
	if blue == 0 {
		t.Errorf("嵌套 paint 该真描出蓝圈，一格蓝都没有")
	}
	if w := strings.Join(warnList(t, out), "\n"); !strings.Contains(w, "stroke 同时给了 color 与 paint") || !strings.Contains(w, "没用上") {
		t.Errorf("warnings 要说出这一枚扁平 color 没用上：%s", w)
	}
}
