package impl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestPsdEditCreateProducesReadableFile 工具层这一格的核心承诺：
// 造出来的 PSD 必须能被本项目的 psd_read 读回来，且图层名对得上。
func TestPsdEditCreateProducesReadableFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "layer.png")
	writePNG(t, src, 4, 4)

	out := filepath.Join(dir, "new.psd")
	tool := NewPsdEditTool()
	m := runTool(t, tool, jsonx.NewObject().
		Put("mode", "create").
		Put("output_path", "new.psd").
		Put("canvas_width", 8).
		Put("canvas_height", 8).
		Put("layers", []any{
			map[string]any{"name": "底层", "source_image": "layer.png"},
			map[string]any{"name": "顶层", "source_image": "layer.png", "x": 2, "y": 2, "opacity": 128},
		}), services.Of(dir))

	if m["mode"] != "create" {
		t.Fatalf("回执里 mode 应是 create，实际 %v", m["mode"])
	}
	if got := num(m["layer_count"]); got != 2 {
		t.Errorf("应有 2 层，实际 %v", got)
	}
	mustExist(t, out)

	// 交给同族的 psd_read 读回来：两格工具的契约必须对得上。
	rd := runTool(t, NewPsdReadTool(), jsonx.NewObject().Put("path", "new.psd"), services.Of(dir))
	layers := asList(t, rd["layers"])
	if len(layers) != 2 {
		t.Fatalf("psd_read 读回 %d 层，应为 2", len(layers))
	}
	names := []string{}
	for _, l := range layers {
		names = append(names, asMap(t, l)["name"].(string))
	}
	if names[0] != "底层" || names[1] != "顶层" {
		t.Errorf("图层名对不上：%v", names)
	}
	// warnings 必须有内容：这一档的合成图确实有跳过项。
	warns := asStringList(t, m["warnings"])
	if len(warns) == 0 {
		t.Error("合成侧跳过了一堆行为，回执里却没有 warnings")
	}
}

// TestPsdEditEditModeRenamesLayer 编辑档：改名后另存，原文件不受影响。
func TestPsdEditEditModeRenamesLayer(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "layer.png")
	writePNG(t, src, 4, 4)
	ctx := services.Of(dir)

	runTool(t, NewPsdEditTool(), jsonx.NewObject().
		Put("mode", "create").
		Put("output_path", "a.psd").
		Put("canvas_width", 4).
		Put("canvas_height", 4).
		Put("layers", []any{map[string]any{"name": "原名", "source_image": "layer.png"}}), ctx)
	before, err := os.ReadFile(filepath.Join(dir, "a.psd"))
	if err != nil {
		t.Fatal(err)
	}

	m := runTool(t, NewPsdEditTool(), jsonx.NewObject().
		Put("mode", "edit").
		Put("input_path", "a.psd").
		Put("output_path", "b.psd").
		Put("ops", []any{map[string]any{
			"action": "set_name", "layer_index": 0, "name": "新名",
		}}), ctx)

	applied := asStringList(t, m["applied"])
	if len(applied) != 1 {
		t.Errorf("应有 1 条已落地，实际 %v", applied)
	}
	mustExist(t, filepath.Join(dir, "b.psd"))

	// 原文件必须逐字节不变：这一格只写 output_path。
	after, err := os.ReadFile(filepath.Join(dir, "a.psd"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("编辑档动了源文件——它只该写 output_path")
	}

	rd := runTool(t, NewPsdReadTool(), jsonx.NewObject().Put("path", "b.psd"), ctx)
	layers := asList(t, rd["layers"])
	if len(layers) != 1 {
		t.Fatalf("应有 1 层，实际 %d", len(layers))
	}
	if got := asMap(t, layers[0])["name"]; got != "新名" {
		t.Errorf("改名没落地，层名仍是 %v", got)
	}
}

// TestPsdEditRejectsWrongExtension 输出后缀不是 psd/psb 要写成一句人话，不能是 error。
func TestPsdEditRejectsWrongExtension(t *testing.T) {
	dir := t.TempDir()
	out, _ := runToolText(t, NewPsdEditTool(), jsonx.NewObject().
		Put("mode", "create").
		Put("output_path", "out.png").
		Put("canvas_width", 4).
		Put("canvas_height", 4).
		Put("layers", []any{map[string]any{"source_image": "x.png"}}), services.Of(dir))
	if out == "" {
		t.Fatal("拒绝时该给一句人话")
	}
	if _, err := os.Stat(filepath.Join(dir, "out.png")); err == nil {
		t.Error("后缀不对时不该落盘出文件")
	}
}

// TestPsdEditRejectsEmptyOps ops 为空要说清该给什么。
func TestPsdEditRejectsEmptyOps(t *testing.T) {
	dir := t.TempDir()
	out, _ := runToolText(t, NewPsdEditTool(), jsonx.NewObject().
		Put("mode", "edit").
		Put("input_path", "a.psd").
		Put("output_path", "b.psd"), services.Of(dir))
	if out == "" {
		t.Fatal("ops 为空时该给一句人话")
	}
}

// TestPsdEditReportsSkippedAction 动作做不了时要进 skipped，不能静默消失。
func TestPsdEditReportsSkippedAction(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "layer.png")
	writePNG(t, src, 4, 4)
	ctx := services.Of(dir)
	runTool(t, NewPsdEditTool(), jsonx.NewObject().
		Put("mode", "create").
		Put("output_path", "a.psd").
		Put("canvas_width", 4).
		Put("canvas_height", 4).
		Put("layers", []any{map[string]any{"name": "层", "source_image": "layer.png"}}), ctx)

	// 序号越界：模型数图层时常差一，这条必须看得见。
	m := runTool(t, NewPsdEditTool(), jsonx.NewObject().
		Put("mode", "edit").
		Put("input_path", "a.psd").
		Put("output_path", "b.psd").
		Put("ops", []any{map[string]any{
			"action": "set_name", "layer_index": 99, "name": "越界",
		}}), ctx)
	skipped := asList(t, m["skipped"])
	if len(skipped) == 0 {
		t.Fatal("越界动作被静默吞了：skipped 里应有它")
	}
	reason, _ := asMap(t, skipped[0])["reason"].(string)
	if reason == "" {
		t.Error("skipped 条目该有 reason 说明为什么")
	}
}

// TestPsdEditRefusesToOverwrite 默认不覆盖：输出已存在时要拒，除非显式说 overwrite。
func TestPsdEditRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "layer.png")
	writePNG(t, src, 4, 4)
	ctx := services.Of(dir)
	runTool(t, NewPsdEditTool(), jsonx.NewObject().
		Put("mode", "create").
		Put("output_path", "a.psd").
		Put("canvas_width", 4).
		Put("canvas_height", 4).
		Put("layers", []any{map[string]any{"name": "层", "source_image": "layer.png"}}), ctx)

	// 先给 b.psd 放点内容，确认没被冲掉。
	keep := filepath.Join(dir, "b.psd")
	if err := os.WriteFile(keep, []byte("原有内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	runToolText(t, NewPsdEditTool(), jsonx.NewObject().
		Put("mode", "edit").
		Put("input_path", "a.psd").
		Put("output_path", "b.psd").
		Put("ops", []any{map[string]any{"action": "set_name", "layer_index": 0, "name": "x"}}), ctx)

	got, err := os.ReadFile(keep)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "原有内容" {
		t.Errorf("默认不该覆盖已存在的输出，实际内容 %q", string(got))
	}
}
