package nuphus

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/engine"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 夹具全用「底色 + 纯色补丁」的灰度图：模板匹配与颜色扫描吃的都是逐通道差值，
// 用灰度能让「差多少」这一个数字直接对上「容差设成几」，不留解释空间
// （color.Gray 转 RGBA 时 R=G=B=该灰度值，alpha 恒 255）。

// patchBox 是宿主图里那块补丁的位置（宿主图固定 40x30）。
var patchBox = struct{ x, y, w, h int }{12, 8, 6, 4}

// hostPaint 造 40x30：底色 0，patchBox 处 200。
func hostPaint(x, y int) uint8 {
	if x >= patchBox.x && x < patchBox.x+patchBox.w && y >= patchBox.y && y < patchBox.y+patchBox.h {
		return 200
	}
	return 0
}

// shiftedPaint 与 hostPaint 同尺寸，但补丁在左上角 (0,0)。
// 注意：它**不能**当「未命中」的夹具 —— windowDiff 是均值，40x30 里只有一块 6x4 对不上时
// 均值只有 2.7，远小于阈值 30，照样判命中。未命中要用整体偏色的模板。
func shiftedPaint(x, y int) uint8 {
	if x < patchBox.w && y < patchBox.h {
		return 200
	}
	return 0
}

// grayPaint 在 (px,py) 放一块 pw x ph 的 patch 色，其余底色 base。
func grayPaint(base, patch uint8, px, py, pw, ph int) func(int, int) uint8 {
	return func(x, y int) uint8 {
		if x >= px && x < px+pw && y >= py && y < py+ph {
			return patch
		}
		return base
	}
}

// solidPaint 整张一个值。
func solidPaint(v uint8) func(int, int) uint8 {
	return func(int, int) uint8 { return v }
}

var _ = shiftedPaint

// rgbaPaint 给需要「三通道不均匀」的夹具用：灰度图做不到只在某个通道上放宽，
// 而 delta 那三段容差要验的正是这件事。
func rgbaPaint(base, patch color.RGBA, px, py, pw, ph int) func(int, int) color.Color {
	return func(x, y int) color.Color {
		if x >= px && x < px+pw && y >= py && y < py+ph {
			return patch
		}
		return base
	}
}

func writeGrayPNG(t *testing.T, dir, name string, w, h int, paint func(x, y int) uint8) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.Gray{Y: paint(x, y)})
		}
	}
	return writeImg(t, dir, name, img)
}

func writeColorPNG(t *testing.T, dir, name string, w, h int, paint func(x, y int) color.Color) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, paint(x, y))
		}
	}
	return writeImg(t, dir, name, img)
}

func writeImg(t *testing.T, dir, name string, img image.Image) string {
	t.Helper()
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("建图失败: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("编码 PNG 失败: %v", err)
	}
	return p
}

// cropPNG 从宿主图裁出 (x,y,w,h) 另存一张。裁出来的模板与宿主天然同尺寸同 DPI，
// 这正是「一定命中」那一格该用的形状。
func cropPNG(t *testing.T, hostPath string, x, y, w, h int) string {
	t.Helper()
	f, err := os.Open(hostPath)
	if err != nil {
		t.Fatalf("打开宿主图: %v", err)
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		t.Fatalf("解码宿主图: %v", err)
	}
	crop := image.NewRGBA(image.Rect(0, 0, w, h))
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			crop.Set(i, j, src.At(x+i, y+j))
		}
	}
	p := filepath.Join(filepath.Dir(hostPath), "crop.png")
	out, err := os.Create(p)
	if err != nil {
		t.Fatalf("建裁剪图: %v", err)
	}
	defer out.Close()
	if err := png.Encode(out, crop); err != nil {
		t.Fatalf("编码裁剪图: %v", err)
	}
	return p
}

func mustFind(t *testing.T, args jsonx.Object, ctx *services.ToolContext) jsonx.Object {
	t.Helper()
	out, err := desktopFind(args, ctx)
	if err != nil {
		t.Fatalf("desktop_find 报错: %v", err)
	}
	obj := jsonx.ParseObject(out)
	if obj == nil {
		t.Fatalf("desktop_find 返回非 JSON: %q", out)
	}
	return obj
}

// TestDesktopFindImageHitMiss 钉住 mode=image 的两条出口：命中给出框与中心点，
// 未命中给 found=false + 那句带阈值数字的说明（模型只能凭这句决定下一步，note 不能空）。
//
// 未命中那格刻意不用「同尺寸、补丁错位」的模板：windowDiff 是**均值**，一张 40x30 的图里
// 只有一块 6x4 对不上时均值只有 2.7，照样算命中。要真不命中，整张模板就得整体偏离。
func TestDesktopFindImageHitMiss(t *testing.T) {
	dir := t.TempDir()
	host := writeGrayPNG(t, dir, "host.png", 40, 30, hostPaint)
	ctx := services.New(dir, "", "", nil, nil, nil)

	// 整张 6x4 的 60：落在底色处差 60、落在补丁处差 140，两边都不小于阈值 30 → 必然未命中。
	miss := mustFind(t, jsonx.NewObject().Put("mode", "image").Put("image", host).
		Put("template", writeGrayPNG(t, dir, "tpl-off.png", patchBox.w, patchBox.h,
			grayPaint(60, 60, 0, 0, 1, 1))), ctx)
	if miss.Bool("found") {
		t.Fatalf("整体偏色 60 的模板不该命中: %v", miss.JSON())
	}
	if note := miss.Str("note"); note == "" || !strings.Contains(note, "30") {
		t.Fatalf("未命中的 note 要报出阈值 30，得到 %q", note)
	}
	if miss.Int("x") != 0 || miss.Int("confidence") != 0 {
		t.Fatalf("未命中时坐标与置信度必须归零: %v", miss.JSON())
	}

	crop := cropPNG(t, host, patchBox.x, patchBox.y, patchBox.w, patchBox.h)
	hit := mustFind(t, jsonx.NewObject().Put("mode", "image").Put("image", host).Put("template", crop), ctx)
	if !hit.Bool("found") {
		t.Fatalf("从宿主裁出的模板必须命中: %v", hit.JSON())
	}
	if hit.Int("x") != patchBox.x || hit.Int("y") != patchBox.y ||
		hit.Int("w") != patchBox.w || hit.Int("h") != patchBox.h {
		t.Fatalf("命中框应为 %v: %v", patchBox, hit.JSON())
	}
	center := hit.Obj("center")
	if center.Int("x") != patchBox.x+patchBox.w/2 || center.Int("y") != patchBox.y+patchBox.h/2 {
		t.Fatalf("中心点应为 (%d,%d): %v", patchBox.x+3, patchBox.y+2, hit.JSON())
	}
	if hit.Str("method") != string(engine.LocateImageMatch) {
		t.Fatalf("method 应为 image_match，实际 %q", hit.Str("method"))
	}
	// 从宿主裁出来的模板差值为 0，置信度必须停在公式上界 1.0（不是「接近 1」）。
	if hit.Float("confidence") < 0.999 {
		t.Fatalf("完全一致的模板 confidence 应为 1.0，实际 %v", hit.Float("confidence"))
	}
}

// TestDesktopFindColorToleranceSides 钉住容差是**闭区间**：底色与目标差 10，
// tolerance=10 时最左上角那个底色像素就该算命中（改成严格小于则一路扫到补丁上，
// 表现是「明明整片同色却点在中间那块」），tolerance=9 时必须只剩精确匹配的补丁。
func TestDesktopFindColorToleranceSides(t *testing.T) {
	dir := t.TempDir()
	// 底色 10、(20,10) 处一块 4x4 的 0：与 #000000 的差分别是 10 与 0。
	host := writeGrayPNG(t, dir, "host.png", 40, 30, grayPaint(10, 0, 20, 10, 4, 4))
	ctx := services.New(dir, "", "", nil, nil, nil)

	wide := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", host).
		Put("color", "#000000").Put("tolerance", 10), ctx)
	if !wide.Bool("found") {
		t.Fatalf("容差 10 应含住差值 10: %v", wide.JSON())
	}
	if wide.Int("x") != 0 || wide.Int("y") != 0 {
		t.Fatalf("闭区间下左上角的底色像素（差 10）就该命中，实际 %v", wide.JSON())
	}
	if wide.Str("method") != string(engine.LocateColorScan) {
		t.Fatalf("method 应为 color_scan，实际 %v", wide.JSON())
	}

	narrow := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", host).
		Put("color", "#000000").Put("tolerance", 9), ctx)
	if !narrow.Bool("found") {
		t.Fatalf("补丁是精确匹配，容差 9 也该命中: %v", narrow.JSON())
	}
	if narrow.Int("x") != 20 || narrow.Int("y") != 10 {
		t.Fatalf("容差 9 只能落在 (20,10) 那块补丁上，实际 %v", narrow.JSON())
	}
	if narrow.Int("w") != 1 || narrow.Int("h") != 1 {
		t.Fatalf("颜色命中必须是 1x1（宽高各 1），否则中心点会偏: %v", narrow.JSON())
	}

	// 整片都超出容差时才是「未命中」，且 note 必须带上当前三个容差数：调用方靠它决定放宽多少。
	plain := mustFind(t, jsonx.NewObject().Put("mode", "color").
		Put("image", writeGrayPNG(t, dir, "plain.png", 20, 20, solidPaint(10))).
		Put("color", "#000000").Put("tolerance", 9), ctx)
	if plain.Bool("found") {
		t.Fatalf("底色差 10、容差 9，整片都不该命中: %v", plain.JSON())
	}
	note := plain.Str("note")
	if !strings.Contains(note, "dr=9") || !strings.Contains(note, "db=9") {
		t.Fatalf("未命中的 note 要报出逐通道容差，得到 %q", note)
	}
}

// TestDesktopFindDeltaIsPerChannel 钉住「逐通道」这四个字与两份容差的取舍。
//
// 夹具的偏差只在 G 通道上：补丁 (210,230,210) 对目标 #c8c8c8=(200,200,200) 的逐通道差是
// 10/30/10，底色 (0,0,0) 对同一目标的差是 200/200/200（谁都够不着）。
// 于是「只在 G 上放宽」这一个自由度是可以单独验的：
// 把三段折算成 max 的实现会第 4 格红，折算成 min 的会第 1 格红，
// 只看标量 tolerance 的实现会第 3 格红。
func TestDesktopFindDeltaIsPerChannel(t *testing.T) {
	dir := t.TempDir()
	host := writeColorPNG(t, dir, "host.png", 40, 30,
		rgbaPaint(color.RGBA{0, 0, 0, 255}, color.RGBA{210, 230, 210, 255}, 5, 5, 3, 3))
	ctx := services.New(dir, "", "", nil, nil, nil)
	const target = "#c8c8c8"

	// 1) 三段刚好包住 10/30/10 → 命中补丁（每通道各自取闭区间）。
	perCh := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", host).
		Put("color", target).Put("delta", "0a1e0a"), ctx)
	if !perCh.Bool("found") || perCh.Int("x") != 5 || perCh.Int("y") != 5 {
		t.Fatalf("delta 0a1e0a 应命中 (5,5): %v", perCh.JSON())
	}

	// 2) 只把 G 那段收到 0：同一块补丁的 G 差 30 就不答应了。
	tightG := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", host).
		Put("color", target).Put("delta", "0a000a"), ctx)
	if tightG.Bool("found") {
		t.Fatalf("dg=0 时 G 差 30 不该命中（说明三段不是取 max）: %v", tightG.JSON())
	}

	// 3) delta 与 tolerance 同给：更具体的那份赢。这里 tolerance=0 若生效就必然不命中。
	both := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", host).
		Put("color", target).Put("delta", "0a1e0a").Put("tolerance", 0), ctx)
	if !both.Bool("found") {
		t.Fatalf("delta 应顶掉同批的 tolerance=0: %v", both.JSON())
	}

	// 4) 标量 20 三通道同宽，G 差 30 过不去 → 未命中，且 note 报的是 20 而不是 10/30/10。
	scalar := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", host).
		Put("color", target).Put("tolerance", 20), ctx)
	if scalar.Bool("found") {
		t.Fatalf("标量容差 20 不含 G 差 30: %v", scalar.JSON())
	}
	if note := scalar.Str("note"); !strings.Contains(note, "dr=20") {
		t.Fatalf("note 要报出标量容差摊出来的三段，得到 %q", note)
	}
}

// TestDesktopFindDirectionMovesTheHit 钉住 direction 真的改变落点：同一张图、同一份容差，
// left_top 给最左那块、right_top 给最右那块。少这一格，direction 参数可以整条被吞掉而全部测试照绿。
func TestDesktopFindDirectionMovesTheHit(t *testing.T) {
	dir := t.TempDir()
	// 底色 200，x=3 与 x=30 处各一条竖着的 0 色带（都只有 1 像素宽）。
	host := writeGrayPNG(t, dir, "two-bars.png", 40, 10, func(x, y int) uint8 {
		if x == 3 || x == 30 {
			return 0
		}
		return 200
	})
	ctx := services.New(dir, "", "", nil, nil, nil)

	left := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", host).
		Put("color", "#000000").Put("direction", "left_top"), ctx)
	right := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", host).
		Put("color", "#000000").Put("direction", "right_top"), ctx)
	if !left.Bool("found") || !right.Bool("found") {
		t.Fatalf("两向都该命中: %v / %v", left.JSON(), right.JSON())
	}
	if left.Int("x") != 3 || left.Int("y") != 0 {
		t.Fatalf("left_top 从 (0,0) 扫起，第一个应落在 (3,0): %v", left.JSON())
	}
	if right.Int("x") != 30 {
		t.Fatalf("right_top 从最右扫起，第一个应落在 (30,0): %v", right.JSON())
	}

	// 纵向那两档：同一列上两条带，bottom 系列必须先扫到下面那条。
	twoRows := writeColorPNG(t, dir, "two-rows.png", 10, 20, func(x, y int) color.Color {
		if x == 4 && (y == 2 || y == 15) {
			return color.RGBA{0, 0, 0, 255}
		}
		return color.RGBA{200, 200, 200, 255}
	})
	top := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", twoRows).
		Put("color", "#000000").Put("direction", "left_top"), ctx)
	bottom := mustFind(t, jsonx.NewObject().Put("mode", "color").Put("image", twoRows).
		Put("color", "#000000").Put("direction", "left_bottom"), ctx)
	if top.Int("y") != 2 || bottom.Int("y") != 15 {
		t.Fatalf("left_top 应给 y=2、left_bottom 应给 y=15，实际 %v / %v", top.JSON(), bottom.JSON())
	}
}

// TestDesktopFindRejectsBadArgs 钉住各类入参错误都报错而不是静默降级：
// 静默降级会让模型以为「找过了，画面里没有」。
func TestDesktopFindRejectsBadArgs(t *testing.T) {
	dir := t.TempDir()
	host := writeGrayPNG(t, dir, "host.png", 40, 30, hostPaint)
	tpl := cropPNG(t, host, patchBox.x, patchBox.y, patchBox.w, patchBox.h)
	ctx := services.New(dir, "", "", nil, nil, nil)

	cases := []struct {
		why  string
		args jsonx.Object
	}{
		{"mode 缺失", jsonx.NewObject().Put("image", host)},
		{"mode 不认识", jsonx.NewObject().Put("mode", "template").Put("image", host)},
		{"mode=image 缺 template", jsonx.NewObject().Put("mode", "image").Put("image", host)},
		{"mode=image 的 template 不存在", jsonx.NewObject().Put("mode", "image").Put("image", host).
			Put("template", filepath.Join(dir, "nope.png"))},
		{"image 不存在", jsonx.NewObject().Put("mode", "image").Put("image", filepath.Join(dir, "nope.png")).
			Put("template", tpl)},
		{"color 不是 6 位十六进制", jsonx.NewObject().Put("mode", "color").Put("image", host).Put("color", "red")},
		{"color 字符非法", jsonx.NewObject().Put("mode", "color").Put("image", host).Put("color", "#gg0000")},
		{"delta 长度不对", jsonx.NewObject().Put("mode", "color").Put("image", host).
			Put("color", "#000000").Put("delta", "20ff")},
		{"tolerance 越界", jsonx.NewObject().Put("mode", "color").Put("image", host).
			Put("color", "#000000").Put("tolerance", 300)},
		{"direction 不认识", jsonx.NewObject().Put("mode", "color").Put("image", host).
			Put("color", "#000000").Put("direction", "sideways")},
	}
	for _, tc := range cases {
		if _, err := desktopFind(tc.args, ctx); err == nil {
			t.Errorf("%s：应当报错而不是静默返回", tc.why)
		}
	}
}

// TestParseHexRGBSides 钉住颜色串的接受域：# 可带可不带、大小写都收、其余一律拒绝。
// 这一格必须有用例，否则「去掉长度校验」那种变异在工具层看不出来。
func TestParseHexRGBSides(t *testing.T) {
	ok := []struct {
		in   string
		want color.RGBA
	}{
		{"#ff0000", color.RGBA{R: 255, A: 255}},
		{"00FF00", color.RGBA{G: 255, A: 255}},
		{"  #0000ff  ", color.RGBA{B: 255, A: 255}},
		{"#123456", color.RGBA{R: 0x12, G: 0x34, B: 0x56, A: 255}},
	}
	for _, tc := range ok {
		got, valid := engine.ParseHexRGB(tc.in)
		if !valid {
			t.Errorf("ParseHexRGB(%q) 应当接受", tc.in)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseHexRGB(%q) = %+v，期望 %+v", tc.in, got, tc.want)
		}
	}
	for _, s := range []string{"", "#", "#fff", "#fffffff", "ff00zz", "#00-000", "000 00", "#00000g"} {
		if got, valid := engine.ParseHexRGB(s); valid {
			t.Errorf("ParseHexRGB(%q) 应当拒绝，得到 %+v", s, got)
		}
	}
	// A 恒为 255：这一路只比 RGB 三通道，alpha 不能被串里的内容带跑。
	if c, _ := engine.ParseHexRGB("#010203"); c.A != 255 {
		t.Errorf("alpha 应恒为 255，实际 %d", c.A)
	}
}

// TestDesktopFindSchemaAcceptsBothModes 钉住工具表里那一行的必填与枚举：
// mode 必填、image/template/color 的取舍写清后，调用方才不会拿一次空参数当作「找过了」。
func TestDesktopFindSchemaAcceptsBothModes(t *testing.T) {
	var d *ToolDef
	for i := range defs {
		if defs[i].Name == "desktop_find" {
			d = &defs[i]
		}
	}
	if d == nil {
		t.Fatalf("defs 里没有 desktop_find")
	}
	if !d.ReadOnly {
		t.Fatalf("desktop_find 不改任何东西，必须标 ReadOnly")
	}
	spec := d.Schema
	props := spec.Obj("properties")
	for _, need := range []string{"mode", "image", "template", "color", "delta", "tolerance", "direction"} {
		if props.Get(need) == nil {
			t.Errorf("desktop_find 的 schema 缺属性 %q（整份 schema: %s）", need, spec.JSON())
		}
	}
	// 必填只有 mode：其余都可缺，因为「mode=image 要 template、mode=color 要 color」
	// 是两条互斥分支，schema 里没法用一份 required 表达，只能由 Handler 各自报错。
	if got := spec.StrList("required"); len(got) != 1 || got[0] != "mode" {
		t.Errorf("desktop_find 的必填应只有 mode，实际 %v", got)
	}
}
