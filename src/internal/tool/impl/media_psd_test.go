package impl

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件两套判据：PSD 两条新出口（psd_read / psd_layer_export），
// 以及图像族 8 条工具「是否真由 imgproc 干活」那条接线形状。
//
// PSD 夹具是 internal/imgproc/impl 的写侧真吐出来的字节
// （重新生成：go test ./internal/imgproc/impl -run TestWriteToolPSDFixture -write），
// 本包不自己拼 PSD 字节——抄一份写侧就会和读侧一起漂，漂了还全绿。

// fixtureLayerNames 夹具里那五层的名字与顺序，写侧的 fullLayerSet() 是唯一的出处。
var fixtureLayerNames = []string{"背景", "edge", "empty", "hud", "masked"}

func placePSDFixture(t *testing.T, dir string) string {
	t.Helper()
	raw, e := os.ReadFile(filepath.Join("testdata", "sample_layers.psd"))
	if e != nil {
		t.Fatalf("读夹具失败：%v（跑 -run TestWriteToolPSDFixture -write 生成）", e)
	}
	dst := filepath.Join(dir, "doc.psd")
	if e := os.WriteFile(dst, raw, 0o644); e != nil {
		t.Fatal(e)
	}
	return dst
}

func runToolText(t *testing.T, tool services.Tool, args jsonx.Object, ctx *services.ToolContext) (string, error) {
	t.Helper()
	out, err := tool.Execute(args, ctx)
	if err != nil {
		t.Fatalf("%s 该把拒绝写成一句人话（返回 text, nil），却返回了 error：%v", tool.Name(), err)
	}
	return out, nil
}

func asList(t *testing.T, v any) []any {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("期望数组，得 %T", v)
	}
	return list
}

func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("期望对象，得 %T", v)
	}
	return m
}

func TestPsdReadReportsLayerTree(t *testing.T) {
	dir := t.TempDir()
	placePSDFixture(t, dir)
	ctx := services.Of(dir)

	got := runTool(t, NewPsdReadTool(), jsonx.NewObject().Put("path", "doc.psd"), ctx)
	if got["format"] != "psd" {
		t.Errorf("format 该是 psd，得 %v", got["format"])
	}
	if got["codec"] != "psd-native" {
		t.Errorf("codec 该点名实现，得 %v", got["codec"])
	}
	if int(got["width"].(float64)) != 2 || int(got["height"].(float64)) != 2 {
		t.Errorf("文档尺寸该是 2×2，得 %vx%v", got["width"], got["height"])
	}
	// SkipMerge 的承诺：这格只看结构，合成图一次都不该解。
	if got["has_merged"] == true {
		t.Error("psd_read 不该解合成图，has_merged 却为真")
	}
	if int(got["layer_count"].(float64)) != len(fixtureLayerNames) {
		t.Fatalf("图层数 %v，应为 %d", got["layer_count"], len(fixtureLayerNames))
	}
	layers := asList(t, got["layers"])
	names := make([]string, 0, len(layers))
	for i, item := range layers {
		names = append(names, asMap(t, item)["name"].(string))
		if int(asMap(t, item)["index"].(float64)) != i {
			t.Errorf("第 %d 条的 index 该等于它在列表里的位置，得 %v", i, asMap(t, item)["index"])
		}
	}
	if strings.Join(names, ",") != strings.Join(fixtureLayerNames, ",") {
		t.Errorf("图层顺序或名字变了：%v", names)
	}

	bg := asMap(t, layers[0])
	if bg["kind"] != "layer" || bg["visible"] != true || int(bg["opacity"].(float64)) != 255 {
		t.Errorf("背景层形状不对：%v", bg)
	}
	if got := asList(t, bg["channels"]); len(got) != 4 {
		t.Errorf("背景层通道该是 0/1/2/-1 四条，得 %v", got)
	}

	// 夹具的第二层：矩形偏移在文档外、混合模式 multiply、不透明度 200。
	edge := asMap(t, layers[1])
	if edge["blend_mode"] != "multiply" || int(edge["opacity"].(float64)) != 200 {
		t.Errorf("edge 层的混合模式/不透明度不对：%v", edge)
	}
	if int(edge["x"].(float64)) != 2 || int(edge["y"].(float64)) != 1 ||
		int(edge["width"].(float64)) != 2 || int(edge["height"].(float64)) != 2 {
		t.Errorf("edge 层边界框该是 (2,1)+2×2，得 %v %v %v %v", edge["x"], edge["y"], edge["width"], edge["height"])
	}

	group := asMap(t, layers[2])
	if group["kind"] != "group(open)" {
		t.Errorf("empty 层该认成开着的分组，得 %v", group["kind"])
	}
	hud := asMap(t, layers[3])
	if hud["visible"] != false {
		t.Errorf("hud 层在夹具里是隐藏的，visible 却报 %v", hud["visible"])
	}
	if hud["clipped"] != true {
		t.Errorf("hud 层该是剪贴层，得 %v", hud["clipped"])
	}
	masked := asMap(t, layers[4])
	if masked["has_mask"] != true {
		t.Error("masked 层的遮罩记录没被认出来")
	}
	// 遮罩不合成是本包的能力边界，必须以告警出现，不能静默。
	warns := strings.Join(asStringList(t, got["warnings"]), " | ")
	if !strings.Contains(warns, "遮罩") {
		t.Errorf("带遮罩的层必须有「遮罩没应用」这类告警，得 %q", warns)
	}
}

// TestPsdReadJSONStaysParsableForEmptyLayer 空图层与界桩那档：通道列表是 nil。
//
// 工具结果是要被模型读的 JSON，一条 []int16(nil) 序列化成 null 之后，
// 消费方在 null 与列表之间要分两种写法——所以出结果前必须过一遍 jsonResult。
func TestPsdReadJSONStaysParsableForEmptyLayer(t *testing.T) {
	dir := t.TempDir()
	placePSDFixture(t, dir)
	ctx := services.Of(dir)

	out, err := NewPsdReadTool().Execute(jsonx.NewObject().Put("path", "doc.psd"), ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "\"channels\": null") {
		t.Errorf("通道列表不许以 null 出现，模型得为此分两种写法：%s", out)
	}
	var round map[string]any
	if e := json.Unmarshal([]byte(out), &round); e != nil {
		t.Fatalf("psd_read 的结果不是合法 JSON：%v", e)
	}
	if _, ok := round["layers"]; !ok {
		t.Error("结果里没有 layers 这一格")
	}
}

func asStringList(t *testing.T, v any) []string {
	t.Helper()
	var out []string
	for _, item := range asList(t, v) {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("warnings 里出现了非字符串：%T", item)
		}
		out = append(out, s)
	}
	return out
}

func TestPsdReadRefusesNonPSDWithoutTouchingPixels(t *testing.T) {
	dir := t.TempDir()
	writePNG(t, filepath.Join(dir, "flat.png"), 4, 3)
	ctx := services.Of(dir)

	out, _ := runToolText(t, NewPsdReadTool(), jsonx.NewObject().Put("path", "flat.png"), ctx)
	if strings.Contains(out, "{") {
		t.Errorf("非 PSD 该回一句拒绝，却回了结果 JSON：%s", out)
	}
	if !strings.Contains(out, "8BPS") {
		t.Errorf("拒绝里要点名「文件头不是 8BPS」，得 %q", out)
	}
}

func TestPsdLayerExportWritesEveryRasterLayerAndNamesTheSkipped(t *testing.T) {
	dir := t.TempDir()
	placePSDFixture(t, dir)
	ctx := services.Of(dir)

	got := runTool(t, NewPsdLayerExportTool(),
		jsonx.NewObject().Put("input_path", "doc.psd").Put("output_dir", "out"), ctx)
	if got["output_dir"] != "out" {
		t.Errorf("output_dir 该回相对路径 out，得 %v", got["output_dir"])
	}
	results := asList(t, got["results"])
	if len(results) != len(fixtureLayerNames) {
		t.Fatalf("不填 layer_indexes 时该逐层给一条判决，得 %d 条", len(results))
	}
	var written []string
	for _, item := range results {
		r := asMap(t, item)
		if s, ok := r["skipped"]; ok {
			if s != "group(open)" {
				t.Errorf("第 %v 层跳过的理由该点名角色，得 %v", r["index"], s)
			}
			continue
		}
		if e, ok := r["error"]; ok {
			t.Fatalf("第 %v 层导出失败：%v", r["index"], e)
		}
		out, ok := r["output"].(string)
		if !ok {
			t.Fatalf("导出条目没有 output 字段：%v", r)
		}
		written = append(written, out)
		abs := filepath.Join(dir, filepath.FromSlash(out))
		mustExist(t, abs)
		// 层像素的画布尺寸＝文档尺寸（层外透明），不是层自己的矩形。
		if int(r["width"].(float64)) != 2 || int(r["height"].(float64)) != 2 {
			t.Errorf("%s 该落在 2×2 画布里，得 %vx%v", out, r["width"], r["height"])
		}
	}
	if len(written) != 4 {
		t.Errorf("五层里只有一层是分组，应导出 4 张，得 %d 张：%v", len(written), written)
	}
	// 序号前缀：分组那层占掉 002，后面两张的编号必须继续往后走而不是复用。
	if base := filepath.Base(written[0]); !strings.HasPrefix(base, "000-") {
		t.Errorf("第一张要以 000- 开头，得 %q", written[0])
	}
	if base := filepath.Base(written[3]); !strings.HasPrefix(base, "004-") {
		t.Errorf("最后一张要沿用全文档序号 004-，得 %q", written[3])
	}
	warns := strings.Join(asStringList(t, got["warnings"]), " | ")
	if !strings.Contains(warns, "已跳过") {
		t.Errorf("跳过分组必须在 warnings 里出声，得 %q", warns)
	}
}

func TestPsdLayerExportRefusesIndexOutsideLayerList(t *testing.T) {
	dir := t.TempDir()
	placePSDFixture(t, dir)
	ctx := services.Of(dir)

	// 5 层文档要第 7 层：模型数图层时常差一，静默跳过等于回它一个「成功」。
	out, _ := runToolText(t, NewPsdLayerExportTool(), jsonx.NewObject().
		Put("input_path", "doc.psd").Put("output_dir", "out").Put("layer_indexes", jsonx.Array{7}), ctx)
	if !strings.Contains(out, "0..4") || !strings.Contains(out, "5 层") {
		t.Errorf("拒绝里要报出合法区间与层数，得 %q", out)
	}
	// 区间右端是「最后一层的序号」，不是「层数」：5 这一档必须同样被拒。
	edge, _ := runToolText(t, NewPsdLayerExportTool(), jsonx.NewObject().
		Put("input_path", "doc.psd").Put("output_dir", "edge").Put("layer_indexes", jsonx.Array{5}), ctx)
	if !strings.Contains(edge, "0..4") {
		t.Errorf("index=5（＝层数）也该被拒，得 %q", edge)
	}
	if fi, e := os.Stat(filepath.Join(dir, "out")); e == nil && fi.IsDir() {
		t.Error("序号还没定成就该收手，不该建出输出目录")
	}

	// 第 0 层是合法序号，而且它真的导得出来（区间左端不含 0 的写法在这里红）。
	zero := runTool(t, NewPsdLayerExportTool(), jsonx.NewObject().
		Put("input_path", "doc.psd").Put("output_dir", "zero").Put("layer_indexes", jsonx.Array{0}), ctx)
	results := asList(t, zero["results"])
	if len(results) != 1 {
		t.Fatalf("只点名第 0 层时该只回一条，得 %d 条", len(results))
	}
	first := asMap(t, results[0])
	if got := filepath.Base(asMap(t, first)["output"].(string)); !strings.HasPrefix(got, "000-") {
		t.Errorf("第 0 层的文件名要以 000- 开头，得 %q", got)
	}
}

func TestPsdLayerExportRejectsFormatWithoutEncoder(t *testing.T) {
	dir := t.TempDir()
	placePSDFixture(t, dir)
	ctx := services.Of(dir)

	// webp 在本机只有解码器：这一档必须在校验阶段拦下，而不是转出半张文件。
	out, _ := runToolText(t, NewPsdLayerExportTool(), jsonx.NewObject().
		Put("input_path", "doc.psd").Put("output_dir", "out").Put("format", "webp"), ctx)
	if !strings.Contains(out, "输出后缀必须是") {
		t.Errorf("该回一句「输出后缀必须是 … 之一」，得 %q", out)
	}
	// 拒绝文案里不许把写不出的那档列成选项——用户照着撞第二次是白等一次全量解析。
	for _, bad := range []string{"webp", "psd", "psb"} {
		if strings.Contains(out, bad) {
			t.Errorf("拒绝文案把写不出的 %s 列进了清单：%s", bad, out)
		}
	}
	if _, e := os.Stat(filepath.Join(dir, "out")); e == nil {
		t.Error("格式没定成就该收手，不该建出输出目录")
	}
}

func TestLayerFileStemKeepsLayerNamesInside(t *testing.T) {
	outDir := t.TempDir()
	// 两条长名各测一件事：纯汉字那档量「不许超过 48 个字符」，
	// 带一个 ASCII 前缀的那档量「切点必须落在 rune 边界上」——
	// 少了后者，按字节切 48 恰好是 16 个整汉字，非法变异会当成等价体活下来。
	longCJK := strings.Repeat("很长的图层名", 60)
	longMixed := "x" + longCJK
	for _, name := range []string{
		"../../evil", `..\\..\\evil`, "..", ".", "  ", "图层/子目录", "a\x00b", "normal",
		longCJK, longMixed,
	} {
		stem := layerFileStem(name)
		if stem == "" {
			t.Errorf("%q 退成了空串（空串拼出来的文件名会覆盖上一张）", name)
		}
		if strings.ContainsAny(stem, `/\`) || strings.HasPrefix(stem, ".") {
			t.Errorf("%q 的名字里还剩路径分隔符或前导点：%q", name, stem)
		}
		if r := []rune(stem); len(r) > 48 {
			t.Errorf("%q 折出来 %d 个字符，超过 48", name, len(r))
		}
		// 按字节切会把最后一个汉字切成半个 rune：非法 UTF-8 落到文件名里就是乱码文件。
		if !utf8.ValidString(stem) {
			t.Errorf("%q 折出了非法 UTF-8：%q", name, stem)
		}
		fname := "000-" + stem + ".png"
		target := filepath.Join(outDir, fname)
		rel, e := filepath.Rel(outDir, target)
		if e != nil || rel != filepath.Base(target) {
			t.Errorf("%q 拼出的路径跑到了输出目录之外：%q", name, rel)
		}
	}
}

// TestImageFamilyRunsThroughImgproc 钉住这次接线的形状：8 条读侧全部由 imgproc 干活。
//
// 它量的不是「能不能跑通」（冒烟已经跑通），而是这条链唯一的入口有没有被换回 stdlib：
// image_info 一旦退回 image.DecodeConfig，位深与透明就会重新变成猜的。
func TestImageFamilyRunsThroughImgproc(t *testing.T) {
	dir := t.TempDir()
	writePNG(t, filepath.Join(dir, "a.png"), 6, 4)
	writeTransparentPNG(t, filepath.Join(dir, "t.png"), 4, 4)
	ctx := services.Of(dir)

	info := runTool(t, NewImageInfoTool(), jsonx.NewObject().Put("path", "a.png"), ctx)
	if info["codec"] != "png-stdlib" {
		t.Errorf("image_info 必须由 imgproc 的实现回答它是谁，得 %v", info["codec"])
	}
	if int(info["bit_depth"].(float64)) != 8 {
		t.Errorf("位深该是解出来的 8，得 %v", info["bit_depth"])
	}
	// Inspect 的诚实告警：只看结构时位深与透明是按 8 位/不透明报的。
	if !strings.Contains(strings.Join(asStringList(t, info["warnings"]), " | "), "inspect") {
		t.Errorf("扁平图的 inspect 必须带那条不解像素的说明，得 %v", info["warnings"])
	}

	opaque := runTool(t, NewImageConvertTool(),
		jsonx.NewObject().Put("input_path", "a.png").Put("output_path", "b.jpg"), ctx)
	if opaque["src_format"] != "png" || opaque["format"] != "jpeg" {
		t.Errorf("转换该回格式全集里的规范名（png→jpeg），得 %v→%v", opaque["src_format"], opaque["format"])
	}
	// 假告警教用户不信任告警：整帧不透明的 PNG 转 JPEG 不该报「透明通道存不下」。
	if strings.Contains(strings.Join(asStringList(t, opaque["warnings"]), " | "), "透明通道") {
		t.Errorf("这张 PNG 一个透明像素都没有，却报了 alpha 降级：%v", opaque["warnings"])
	}

	alpha := runTool(t, NewImageConvertTool(),
		jsonx.NewObject().Put("input_path", "t.png").Put("output_path", "c.jpg"), ctx)
	if !strings.Contains(strings.Join(asStringList(t, alpha["warnings"]), " | "), "透明通道") {
		t.Errorf("带透明像素的 PNG 转 JPEG 必须告警「存不下 alpha」，得 %v", alpha["warnings"])
	}
}

// writeTransparentPNG 造一张真的带半透明/全透像素的 PNG：判「有没有 alpha」靠扫像素，
// 全 255 的 alpha 会被认成不透明（那是对的），所以夹具必须自己铺开透明值。
func writeTransparentPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(255)
			if (x+y)%2 == 0 {
				a = 90 // 半透明：JPEG 目标下会被压到白底，正是那条告警指的事
			}
			img.Set(x, y, color.NRGBA{R: 10, G: 200, B: 30, A: a})
		}
	}
	f, e := os.Create(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if e := png.Encode(f, img); e != nil {
		t.Fatal(e)
	}
}

func TestWritableExtListDerivesFromRegistry(t *testing.T) {
	// 描述文案与校验共用同一份清单，而那份清单只能来自注册表的编码格。
	text := writableListText()
	for _, bad := range []string{"webp", "psd", "psb"} {
		if containsStr(imageOutExts, bad) {
			t.Errorf("%s 在本机写不出来，却进了可写后缀清单", bad)
		}
	}
	for _, want := range []string{"png", "jpg", "jpeg", "gif", "bmp", "tiff"} {
		if !containsStr(imageOutExts, want) {
			t.Errorf("%s 写得出来却没进清单：用户点名它会被校验拒掉", want)
		}
	}
	for _, want := range []string{"png", "jpg", "gif", "bmp", "tiff"} {
		if !strings.Contains(text, want) {
			t.Errorf("文案里漏了 %s：%s", want, text)
		}
	}
}

func TestBatchOutExtRewritesUnwritableSourceFormat(t *testing.T) {
	// 批量那条替用户猜后缀：写不出的源格式退成 png 并留一句，写得出的原样保留且零告警。
	if ext, warn := batchOutExt("png"); ext != "png" || warn != "" {
		t.Errorf("png 该原样保留，得 %q %q", ext, warn)
	}
	if ext, warn := batchOutExt("psd"); ext != "png" || !strings.Contains(warn, "psd") {
		t.Errorf("psd 该改写成 png 并说明，得 %q %q", ext, warn)
	}
	if ext, warn := batchOutExt("webp"); ext != "png" || !strings.Contains(warn, "webp") {
		t.Errorf("webp 该改写成 png 并说明，得 %q %q", ext, warn)
	}
	if ext, warn := batchOutExt(""); ext != "" || warn != "" {
		t.Errorf("没有后缀时该原样交回（那是单文件那条路径的活），得 %q %q", ext, warn)
	}
}

func TestPsdToolsDeclareGroupAndReadOnly(t *testing.T) {
	// 分组与只读这两格是前端的选路依据：group 写错→工具页与画布面板把它列到别族去，
	// readOnly 写错→「只看不动」的角色点得到导出，或反过来看不见结构。
	// 这两条住在 ps 那一格（PS 一族独立成组，通用图片工具留 media_image），
	// 整族名单由 tool 包的 TestPsFamilyIsItsOwnGroup 钉着，这里只钉这两条自己。
	read := NewPsdReadTool()
	if read.Group() != "ps" {
		t.Errorf("psd_read 的分组必须是 ps（前端标签与画布面板都认这一格），得 %q", read.Group())
	}
	if !read.ReadOnly() {
		t.Error("psd_read 不改盘，必须只读")
	}
	export := NewPsdLayerExportTool()
	if export.Group() != "ps" {
		t.Errorf("psd_layer_export 的分组必须是 ps，得 %q", export.Group())
	}
	if export.ReadOnly() {
		t.Error("psd_layer_export 写文件，不该标只读")
	}
	// 两条互指：没有那句「逐层清单请走 psd_read」，模型只会反复点 image_info。
	if !strings.Contains(read.Description(), "psd_layer_export") {
		t.Errorf("psd_read 的描述要指路到逐层导出，得 %q", read.Description())
	}
	if !strings.Contains(read.Description(), "像素") {
		t.Errorf("psd_read 的描述要讲清它不解像素，得 %q", read.Description())
	}
	if !strings.Contains(export.Description(), "psd_read") {
		t.Errorf("psd_layer_export 的描述要指回序号出处，得 %q", export.Description())
	}
}
