package tool

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestToolFactorySmoke 对齐 Java ToolFactory.main：在临时目录里跑一遍全部文件类工具，并验证越权路径被拒。
func TestToolFactorySmoke(t *testing.T) {
	tmp, err := os.MkdirTemp("", "mowen-tool-smoke")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)

	reg := CreateDefault()
	ctx := services.Of(tmp)

	n := len(reg.List())
	if n == 0 {
		t.Fatalf("未注册任何工具")
	}
	fmt.Printf("[smoke] 工作目录 = %s\n", tmp)
	fmt.Printf("[smoke] 已注册工具 = %d 个\n", n)
	fmt.Printf("[smoke] specs 条数 = %d\n", reg.Specs(false).Size())
	fmt.Printf("[smoke] 只读工具 = %d 个\n", reg.Specs(true).Size())

	run := func(name string, args jsonx.Object) services.ToolResult {
		r := reg.Invoke(name, args, ctx)
		fmt.Printf("[smoke] %s ok=%v (%dms) -> %s\n", name, r.Ok, r.DurationMs, oneLine(r.Output))
		return r
	}

	run("write_file", jsonx.NewObject().Put("file_path", "a/b/hello.txt").Put("content", "第一行\n第二行\n"))
	run("read_file", jsonx.NewObject().Put("target_file", "a/b/hello.txt"))
	run("list_dir", jsonx.NewObject().Put("target_directory", ".").Put("depth", 2))
	run("grep", jsonx.NewObject().Put("pattern", "第二行"))
	run("search_replace", jsonx.NewObject().Put("file_path", "a/b/hello.txt").Put("old_string", "第二行").Put("new_string", "改过的第二行"))
	run("read_file", jsonx.NewObject().Put("target_file", "a/b/hello.txt"))
	run("run_terminal_cmd", jsonx.NewObject().Put("command", "echo smoke-ok").Put("timeout", 15))

	// 越权访问必须被拒
	esc := reg.Invoke("read_file", jsonx.NewObject().Put("target_file", "../../etc/passwd"), ctx)
	fmt.Printf("[smoke] 越权读取 ok=%v -> %s\n", esc.Ok, oneLine(esc.Output))
	if esc.Ok {
		t.Errorf("严重：越权路径未被拦截！")
	}

	// 无会话时 todo_write 应优雅降级而非抛异常
	todo := reg.Invoke("todo_write",
		jsonx.NewObject().Put("todos", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("title", "示例").Put("status", "pending"),
		})), ctx)
	fmt.Printf("[smoke] todo_write(no session) ok=%v -> %s\n", todo.Ok, oneLine(todo.Output))
	// 无会话是真实的「无法执行」失败：应标记为 Ok=false（前端正确标红），且仍返回友好提示而非崩溃（优雅降级）。
	if todo.Ok {
		t.Errorf("todo_write 无会话应标记为失败（Ok=false），但得到 ok=true: %s", todo.Output)
	}
	if todo.Output == "" {
		t.Errorf("todo_write 无会话应返回友好提示而非崩溃")
	}

	fmt.Println("[smoke] OK")
}

// TestPsdToolsReachTheFrontend 两条 PSD 出口必须从这条工厂真的走到工具页。
//
// 只读那一格决定它进不进 PolicyReadOnly 的清单——前端「只看不动」的角色拿到的就是这份，
// 挂错边的后果不是报错而是看不见：psd_read 看不见等于结构能力整个没出口。
func TestPsdToolsReachTheFrontend(t *testing.T) {
	reg := CreateDefault()
	byName := map[string]services.Tool{}
	for _, tool := range reg.List() {
		byName[tool.Name()] = tool
	}
	read, ok := byName["psd_read"]
	if !ok {
		t.Fatal("psd_read 没进工厂：前端工具页看不到它")
	}
	if !read.ReadOnly() {
		t.Error("psd_read 该在只读清单里（它不改盘）")
	}
	export, ok := byName["psd_layer_export"]
	if !ok {
		t.Fatal("psd_layer_export 没进工厂")
	}
	if export.ReadOnly() {
		t.Error("psd_layer_export 写文件，不该出现在只读清单里")
	}
	if read.Group() != "ps" || export.Group() != "ps" {
		t.Errorf("两条都得住 ps 那一格（PS 一族独立成组，前端按分组列族），得 %q / %q", read.Group(), export.Group())
	}
}

// TestPdfToMarkdownToolReachesTheModel pdf_to_markdown 必须真的注册进工厂：
// PDF 附件现在只带引用（不上传时转写），模型唯一的内容入口就是这个工具——
// 漏注册的症状不是报错，而是模型对着一份引用干讲「我读不到 PDF」。
func TestPdfToMarkdownToolReachesTheModel(t *testing.T) {
	reg := CreateDefault()
	var found services.Tool
	for _, tool := range reg.List() {
		if tool.Name() == "pdf_to_markdown" {
			found = tool
			break
		}
	}
	if found == nil {
		t.Fatal("pdf_to_markdown 没进工厂：PDF 附件的 function calling 出口不存在")
	}
	if !found.ReadOnly() {
		t.Error("pdf_to_markdown 不改盘（只读转写），该在只读清单里")
	}
	if found.Group() != "media_doc" {
		t.Errorf("该住 media_doc 组（前端工具树把它归到「PDF 工具」），得 %q", found.Group())
	}
	// 参数Schema 必须钉住 attachment_id：模型按名字传参，键名错了工具收到空 id。
	specs := reg.Specs(false)
	hit := false
	for i := 0; i < specs.Size(); i++ {
		fn := specs.Obj(i).Obj("function")
		if fn == nil || fn.Str("name") != "pdf_to_markdown" {
			continue
		}
		hit = true
		params := fn.Obj("parameters")
		if params == nil || params.Obj("properties").Obj("attachment_id") == nil {
			t.Fatalf("pdf_to_markdown 的参数 Schema 缺 attachment_id：%s", fn.String())
		}
	}
	if !hit {
		t.Fatal("pdf_to_markdown 没出现在下发给模型的 specs 里")
	}
}

// TestDrawToolsReachTheCanvas 程序化绘制那两条要从工厂一路走到画布上的工具节点。
//
// image_draw / image_mask 是 imgproc 门面（Draw / BuildSelection）唯一的出口，
// 而画布节点只经由这张注册表拿到工具：这里少一格，门面写得更完整也没人调得到。
// 三段判据各钉一种「不报错但看不见」：
//   - 没注册 / 挂错只读那一格 / 挂错分组——只读那一格决定「只看不动」的角色能不能看到它，
//     挂错边的后果从来不是报错，而是那一格能力整个消失；
//   - required 少一项：模型递进来的参数就缺一条没有默认值的必填项，画到一半才发现；
//   - 嵌套项的字段没递出去：形状与选区的种类清单就只住在门面的报错文案里，
//     模型和前端工具页都读不到，只能靠猜。
//
// 嵌套的写法跟随本仓既有形状（psd_edit 的 layers 同款）：数组项的字段直接铺在 items 上，
// 而不是再套一层 {type:object, properties:...}。判据按真实形状走，不按理想形状写。
func TestDrawToolsReachTheCanvas(t *testing.T) {
	reg := CreateDefault()
	byName := map[string]services.Tool{}
	for _, tool := range reg.List() {
		byName[tool.Name()] = tool
	}
	// 必填项逐字点名（而不是数个数）：数个数会被「多一个不相干的键」放过。
	wantRequired := map[string]string{
		"image_draw": "output_path,ops",
		"image_mask": "input_path,output_path",
	}
	// 每一处嵌套字段都要在 schema 里看得见：路径第一段是属性名，第二段是它下面的键。
	wantNested := map[string][][2]string{
		"image_draw": {{"selections", "kind"}, {"selections", "mode"}, {"ops", "kind"}, {"ops", "fill"}, {"ops", "stroke"}, {"modify", "expand"}},
		"image_mask": {{"selections", "kind"}, {"selections", "mode"}, {"modify", "contract"}},
	}
	for _, name := range []string{"image_draw", "image_mask"} {
		tool, ok := byName[name]
		if !ok {
			t.Fatalf("%s 没进工厂：工具节点调不到它，前端工具页也看不到", name)
		}
		if tool.ReadOnly() {
			t.Errorf("%s 会写文件，不该出现在只读清单里", name)
		}
		if tool.Group() != "ps" {
			t.Errorf("%s 得住 ps 那一格（PS 一族独立成组，前端按分组列族），得 %q", name, tool.Group())
		}
		params := tool.Parameters()
		if got := strings.Join(params.StrList("required"), ","); got != wantRequired[name] {
			t.Errorf("%s 的必填项应逐字为 %q，得 %q", name, wantRequired[name], got)
		}
		props := params.Obj("properties")
		for _, pair := range wantNested[name] {
			node := props.Obj(pair[0])
			if node.Str("type") == "array" {
				node = node.Obj("items")
			}
			if !node.Has(pair[1]) {
				t.Errorf("%s 的 %s 里没有 %s：这一栏递不到调用方，等于只能靠猜着写", name, pair[0], pair[1])
			}
		}
	}
}

// TestAdjustToolReachesTheCanvas 调色那条出口要从工厂一路走到画布上的工具节点。
//
// image_adjust 是 imgproc.Adjust 门面的唯一出口，与上面两条同一条分工，
// 所以判据也同一条形状：注册、只读那一格、分组、必填项逐字、嵌套字段看得见。
// 这里多钉一条「必填项与 draw 相反」：draw 可以新建画布所以 input_path 不必填，
// 调色没有一张图就无事可做——把两条的必填项抄成一样，画布上就会有一条工具节点
// 递得出参数而回执永远是一句人话（那不是报错，是「模型以为自己调了色」）。
func TestAdjustToolReachesTheCanvas(t *testing.T) {
	reg := CreateDefault()
	byName := map[string]services.Tool{}
	for _, tool := range reg.List() {
		byName[tool.Name()] = tool
	}
	tool, ok := byName["image_adjust"]
	if !ok {
		t.Fatal("image_adjust 没进工厂：工具节点调不到它，前端工具页也看不到")
	}
	if tool.ReadOnly() {
		t.Error("image_adjust 会写文件，不该出现在只读清单里")
	}
	if tool.Group() != "ps" {
		t.Errorf("image_adjust 得住 ps 那一格（PS 一族独立成组，前端按分组列族），得 %q", tool.Group())
	}
	params := tool.Parameters()
	const wantRequired = "input_path,output_path,ops"
	if got := strings.Join(params.StrList("required"), ","); got != wantRequired {
		t.Errorf("必填项应逐字为 %q，得 %q", wantRequired, got)
	}
	props := params.Obj("properties")
	// 每一项调色指令真正会读的键都必须从 schema 递得出去：这几种写法是几种不同的刻度
	// （0..255 的色阶、0..255 两轴的曲线、±100 的色彩平衡、0..1 位置配 0..255 色的渐变），
	// 任何一栏藏在 schema 外面，模型就只能猜那一栏的键名，而猜错的键名会在 warnings 里
	// 被点名「给了却没读到」——那是参数写错了，不是能力没有。
	for _, pair := range [][2]string{
		{"ops", "kind"}, {"ops", "level"}, {"ops", "master_levels"}, {"ops", "channel_levels"},
		{"ops", "master_curve"}, {"ops", "balance_tones"}, {"ops", "gradient_stops"},
		{"ops", "hue_saturation"}, {"ops", "exposure"}, {"ops", "bw_weights"},
		{"selections", "kind"}, {"modify", "expand"},
	} {
		node := props.Obj(pair[0])
		if node.Str("type") == "array" {
			node = node.Obj("items")
		}
		if !node.Has(pair[1]) {
			t.Errorf("image_adjust 的 %s 里没有 %s：这一栏递不到调用方，等于只能靠猜着写", pair[0], pair[1])
		}
	}
	// 两格深的两处：色标里的 at/color、色彩平衡里的三组名，都是「少一格就整体写不出来」的形状。
	stop := props.Obj("ops").Obj("items").Obj("gradient_stops")
	if stop.Str("type") != "array" {
		t.Fatalf("gradient_stops 该是数组，得 %q", stop.Str("type"))
	}
	for _, k := range []string{"at", "color"} {
		if !stop.Obj("items").Has(k) {
			t.Errorf("渐变色标里看不见 %s：色标就只能靠猜着写", k)
		}
	}
	for _, g := range []string{"shadows", "midtones", "highlights"} {
		if !props.Obj("ops").Obj("items").Obj("balance_tones").Has(g) {
			t.Errorf("色彩平衡里看不见 %s：三组滑块少一组名，写成位置数组就会与 fx 的下标对调", g)
		}
	}
}

// TestPsFamilyIsItsOwnGroup PS 那六条自成一组 ps，通用图片那八条留在 media_image。
//
// 分组不进门禁、只在人看得见的地方起作用：画布节点的工具面板与前端工具页都按分组列族，
// 一条挂错格从来不会报错，只会让那一格少一件工具、另一格多一件不相干的——
// 看图的人据此以为「PS 这套能力只有这些」，而模型在面板里点不点得到全看它住在哪一格。
// 所以这里钉的是**整族名单**而不是逐条：新加一条 psd_ 开头的能力（笔刷、psd_paint、psd_flatten 都在路上）
// 若忘了改分组，正是靠这条红来提醒；把 image_resize 之类的通用工具顺手挪进 ps，也一样会红。
func TestPsFamilyIsItsOwnGroup(t *testing.T) {
	reg := CreateDefault()
	// 两族名单逐字点名（不数个数）：数个数会被「多一条不相干的」放过，也会被「少一条又补一条」放过。
	wantPs := []string{"image_adjust", "image_draw", "image_mask", "psd_edit", "psd_layer_export", "psd_read"}
	wantImage := []string{"image_compress", "image_compress_batch", "image_convert", "image_convert_batch",
		"image_info", "image_resize", "image_resize_batch", "image_stitch"}

	byGroup := map[string][]string{}
	for _, tool := range reg.List() {
		byGroup[tool.Group()] = append(byGroup[tool.Group()], tool.Name())
	}
	// 排序再比：注册顺序不是这两族的契约，比对按名单本身，红的时候才只说明名单不符。
	joined := func(xs []string) string {
		cp := append([]string(nil), xs...)
		sort.Strings(cp)
		return strings.Join(cp, ",")
	}
	if got := joined(byGroup["ps"]); got != joined(wantPs) {
		t.Errorf("ps 那一格应恰好是这六条 %q，实际 %q", joined(wantPs), got)
	}
	if got := joined(byGroup["media_image"]); got != joined(wantImage) {
		t.Errorf("media_image 那一格应恰好是通用八条 %q，实际 %q", joined(wantImage), got)
	}
	// 前缀那条是写给未来的：psd_ 这个名字就是它的族徽，出现即归 ps，不靠人记得改第四个参数。
	for _, tool := range reg.List() {
		if strings.HasPrefix(tool.Name(), "psd_") && tool.Group() != "ps" {
			t.Errorf("%s 是 PSD 文档工具却住在 %q：psd_ 前缀一律归 ps", tool.Name(), tool.Group())
		}
	}
}

func oneLine(s string) string {
	out := ""
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			out += " "
		} else {
			out += string(r)
		}
	}
	if len(out) > 160 {
		return out[:160] + "…"
	}
	return out
}
