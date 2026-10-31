package impl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件是 YOLO 目标检测与训练族的判据：几何换算、划分算法、标注/数据集的磁盘形状，
// 以及训练输出解析。真模型推理由 engine/onnx 那侧的真机判据负责（需要 cgo + 盘上模型），
// 这里只钉「不需要模型也必须成立」的那一半。

// TestYoloLabelLineFormat 标注行的形状：class_id 在前，四个归一化数六位小数。
func TestYoloLabelLineFormat(t *testing.T) {
	got := yoloLabelLine(2, 0.5, 0.25, 0.125, 0.0625)
	want := "2 0.500000 0.250000 0.125000 0.062500"
	if got != want {
		t.Fatalf("标注行 = %q，应为 %q（训练器按空格切五个字段）", got, want)
	}
}

// TestYoloNormalizeBoxClampsToFrame 越界框夹回画面，零面积框被拒。
//
// 夹这件事不报错也不掉框：不夹时训练器会在加载阶段丢掉整张图的标注，
// 而工具回执里看着一切正常。
func TestYoloNormalizeBoxClampsToFrame(t *testing.T) {
	cx, cy, w, h, ok := yoloNormalizeBox(90, 40, 40, 40, 100, 50)
	if !ok {
		t.Fatalf("跨越右边与下边的框应被夹住而不是判死")
	}
	if w != 0.1+1e-6 && w > 0.1 {
		t.Errorf("夹后宽 = %v，应被夹到 0.1（右边界 100）", w)
	}
	if h > 0.2 {
		t.Errorf("夹后高 = %v，应被夹到 0.2（下边界 50）", h)
	}
	if cx > 0.95 {
		t.Errorf("夹后 cx = %v，应 ≤ 0.95", cx)
	}
	if cy > 0.901 {
		t.Errorf("夹后 cy = %v，应 ≤ 0.9（下边界 50）", cy)
	}
	if _, _, _, _, ok := yoloNormalizeBox(100, 10, 10, 10, 100, 50); ok {
		t.Fatalf("完全在画面外的框应返回 ok=false")
	}
	if _, _, _, _, ok := yoloNormalizeBox(0, 0, -5, 10, 100, 50); ok {
		t.Fatalf("负宽应返回 ok=false")
	}
}

// TestYoloSplitByHashIsStableAndKeepsTrain 划分对同一批名字稳定，且永远留得下训练集。
func TestYoloSplitByHashIsStableAndKeepsTrain(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	tr1, va1 := yoloSplitByHash(names, 0.2)
	tr2, va2 := yoloSplitByHash(names, 0.2)
	if strings.Join(tr1, ",") != strings.Join(tr2, ",") || strings.Join(va1, ",") != strings.Join(va2, ",") {
		t.Fatalf("同一批名字两次划分不一致：%v/%v vs %v/%v", tr1, va1, tr2, va2)
	}
	if len(tr1)+len(va1) != len(names) {
		t.Fatalf("划分前后数量不等：%d+%d != %d", len(tr1), len(va1), len(names))
	}
	if len(tr1) == 0 {
		t.Fatalf("训练集为空：训练器会直接退出")
	}
	if len(va1) == 0 {
		t.Fatalf("验证集为空：默认 0.2 至少该给一张")
	}

	// 加一张新图不该把已有的图换边（哈希按名字给结论）。
	more := append(append([]string{}, names...), "k")
	tr3, va3 := yoloSplitByHash(more, 0.2)
	if !yoloContainsAll(tr3, tr1) {
		t.Errorf("加图后训练集成员变了：原 %v，现 %v", tr1, tr3)
	}
	if !yoloContainsAll(va3, va1) {
		t.Errorf("加图后验证集成员变了：原 %v，现 %v", va1, va3)
	}
}

// TestYoloSplitByHashSingleImage 一张图：全给 train，val 留空（调用方据此给告警）。
func TestYoloSplitByHashSingleImage(t *testing.T) {
	tr, va := yoloSplitByHash([]string{"only-one"}, 0.2)
	if len(tr) != 1 || len(va) != 0 {
		t.Fatalf("单图划分 = %v/%v，应全进训练集", tr, va)
	}
}

// TestWriteYoloLabelsEmptyFile 没有框时写空文件（负样本），有框时逐行写。
func TestWriteYoloLabelsEmptyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := writeYoloLabels(path, nil, 100, 100); err != nil {
		t.Fatalf("写空标注失败：%v", err)
	}
	raw, _ := os.ReadFile(path)
	if len(raw) != 0 {
		t.Fatalf("背景图标注应为空文件，实际 %q：训练器会把每行当目标", string(raw))
	}
	if err := writeYoloLabels(path, []yoloBox{{ClassID: 1, X: 0, Y: 0, W: 50, H: 100}}, 100, 100); err != nil {
		t.Fatalf("写标注失败：%v", err)
	}
	raw, _ = os.ReadFile(path)
	if !strings.HasPrefix(string(raw), "1 0.250000 0.500000 0.500000 1.000000") {
		t.Fatalf("标注内容 = %q", string(raw))
	}
}

// TestYoloWriteDataYAML 类名里的单引号要被转义，path 用绝对路径。
func TestYoloWriteDataYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.yaml")
	if err := yoloWriteDataYAML(path, `D:\data\set`, []string{"cat", "it's"}); err != nil {
		t.Fatalf("写 data.yaml 失败：%v", err)
	}
	raw, _ := os.ReadFile(path)
	text := string(raw)
	for _, want := range []string{
		"path: 'D:/data/set'",
		"train: images/train",
		"val: images/val",
		"  0: 'cat'",
		"  1: 'it''s'",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("data.yaml 缺少 %q，实际：\n%s", want, text)
		}
	}
}

// TestYoloAnnotateManualOnly 不给模型、只给手工框：写 txt + classes.txt + 预览 + 复制图片。
//
// 这条路径不碰推理，所以它在任何机器上都该成立 —— 也是「标注」这个动作最小可用形态。
func TestYoloAnnotateManualOnly(t *testing.T) {
	dir := t.TempDir()
	writePNG(t, filepath.Join(dir, "a.png"), 100, 50)
	args := jsonx.NewObject().
		Put("images", jsonx.StrArray([]string{"a.png"})).
		Put("output_dir", "ann").
		Put("manual_boxes", jsonx.ParseArray(`[
			{"image":"a.png","label":"cat","x":10,"y":5,"w":20,"h":10},
			{"image":"a.png","label":"dog","x":0,"y":0,"w":100,"h":50}
		]`))
	out, err := NewYoloAnnotateTool().Execute(args, services.Of(dir))
	if err != nil {
		t.Fatalf("标注失败：%v", err)
	}
	var res map[string]any
	if e := json.Unmarshal([]byte(out), &res); e != nil {
		t.Fatalf("结果不是 JSON：%v\n%s", e, out)
	}
	labels, _ := os.ReadFile(filepath.Join(dir, "ann", "labels", "a.txt"))
	want := "0 0.200000 0.200000 0.200000 0.200000\n1 0.500000 0.500000 1.000000 1.000000\n"
	if string(labels) != want {
		t.Fatalf("标注内容 = %q，应为 %q", string(labels), want)
	}
	classes, _ := os.ReadFile(filepath.Join(dir, "ann", "classes.txt"))
	if string(classes) != "cat\ndog\n" {
		t.Fatalf("classes.txt = %q", string(classes))
	}
	for _, p := range []string{
		filepath.Join(dir, "ann", "preview", "a.jpg"),
		filepath.Join(dir, "ann", "images", "a.png"),
	} {
		if _, e := os.Stat(p); e != nil {
			t.Errorf("产物缺失：%s", p)
		}
	}
}

// TestYoloAnnotateRejectsManualBoxOfUnknownImage 手工框指向清单外的图必须报错。
//
// 静默忽略的后果是：用户以为刚交的标注生效了，实际拿到的是模型结果。
func TestYoloAnnotateRejectsManualBoxOfUnknownImage(t *testing.T) {
	dir := t.TempDir()
	writePNG(t, filepath.Join(dir, "a.png"), 20, 20)
	writePNG(t, filepath.Join(dir, "b.png"), 20, 20)
	args := jsonx.NewObject().
		Put("images", jsonx.StrArray([]string{"a.png"})).
		Put("output_dir", "ann").
		Put("manual_boxes", jsonx.ParseArray(`[{"image":"b.png","label":"cat","x":1,"y":1,"w":5,"h":5}]`))
	_, err := NewYoloAnnotateTool().Execute(args, services.Of(dir))
	if err == nil || !strings.Contains(err.Error(), "不在本次待标注的图片里") {
		t.Fatalf("应报「不在待标注清单」错误，实际 err=%v", err)
	}
}

// TestYoloAnnotateRejectsLabelOutsideFixedClasses classes 一旦给了就是唯一类目表，
// 手工框写表外的名字必须报错（否则类目 id 会随调用顺序漂）。
func TestYoloAnnotateRejectsLabelOutsideFixedClasses(t *testing.T) {
	dir := t.TempDir()
	writePNG(t, filepath.Join(dir, "a.png"), 20, 20)
	args := jsonx.NewObject().
		Put("images", jsonx.StrArray([]string{"a.png"})).
		Put("output_dir", "ann").
		Put("classes", jsonx.StrArray([]string{"cat"})).
		Put("manual_boxes", jsonx.ParseArray(`[{"image":"a.png","label":"dog","x":1,"y":1,"w":5,"h":5}]`))
	_, err := NewYoloAnnotateTool().Execute(args, services.Of(dir))
	if err == nil || !strings.Contains(err.Error(), "不在 classes 里") {
		t.Fatalf("应报类名不在 classes 的错误，实际 err=%v", err)
	}
}

// TestYoloDatasetEndToEnd 目录版端到端：配对、划分、复制、data.yaml。
func TestYoloDatasetEndToEnd(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	imgDir := filepath.Join(src, "images")
	lblDir := filepath.Join(src, "labels")
	if e := os.MkdirAll(imgDir, 0o755); e != nil {
		t.Fatal(e)
	}
	if e := os.MkdirAll(lblDir, 0o755); e != nil {
		t.Fatal(e)
	}
	for _, n := range []string{"a", "b", "c"} {
		writePNG(t, filepath.Join(imgDir, n+".png"), 40, 40)
	}
	for _, n := range []string{"a", "b"} {
		if e := os.WriteFile(filepath.Join(lblDir, n+".txt"),
			[]byte("0 0.500000 0.500000 0.250000 0.250000\n"), 0o644); e != nil {
			t.Fatal(e)
		}
	}
	// c.png 没有标注：应当被跳过并点名。
	if e := os.WriteFile(filepath.Join(lblDir, "classes.txt"), []byte("cat\n"), 0o644); e != nil {
		t.Fatal(e)
	}

	args := jsonx.NewObject().
		Put("images_dir", "src/images").
		Put("output_dir", "ds")
	out, err := NewYoloDatasetTool().Execute(args, services.Of(dir))
	if err != nil {
		t.Fatalf("数据集整理失败：%v", err)
	}
	var res struct {
		Train    int      `json:"train"`
		Val      int      `json:"val"`
		Classes  []string `json:"classes"`
		Skipped  []string `json:"skipped"`
		DataYAML string   `json:"data_yaml"`
	}
	if e := json.Unmarshal([]byte(out), &res); e != nil {
		t.Fatalf("结果不是 JSON：%v\n%s", e, out)
	}
	if res.Train+res.Val != 2 {
		t.Errorf("进入数据集的样本应为 2（c 缺标注被跳过），实际 train=%d val=%d", res.Train, res.Val)
	}
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], "c.png") {
		t.Errorf("缺标注的那张应被逐条点名，实际 %v", res.Skipped)
	}
	if strings.Join(res.Classes, ",") != "cat" {
		t.Errorf("类目表应来自 labels/classes.txt，实际 %v", res.Classes)
	}
	if _, e := os.Stat(filepath.Join(dir, "ds", "data.yaml")); e != nil {
		t.Fatalf("data.yaml 没写出来：%v", e)
	}
	if _, e := os.Stat(filepath.Join(dir, "ds", "images", "train")); e != nil {
		t.Fatalf("images/train 目录不存在：%v", e)
	}
}

// TestYoloDatasetRejectsClassIdBeyondTable 标注里的 class_id 超出类目表必须拦下。
func TestYoloDatasetRejectsClassIdBeyondTable(t *testing.T) {
	dir := t.TempDir()
	imgDir := filepath.Join(dir, "images")
	lblDir := filepath.Join(dir, "labels")
	_ = os.MkdirAll(imgDir, 0o755)
	_ = os.MkdirAll(lblDir, 0o755)
	writePNG(t, filepath.Join(imgDir, "a.png"), 10, 10)
	_ = os.WriteFile(filepath.Join(lblDir, "a.txt"), []byte("3 0.500000 0.500000 0.500000 0.500000\n"), 0o644)
	_ = os.WriteFile(filepath.Join(lblDir, "classes.txt"), []byte("cat\ndog\n"), 0o644)
	out, err := NewYoloDatasetTool().Execute(jsonx.NewObject().
		Put("images_dir", "images").Put("output_dir", "ds"), services.Of(dir))
	if err != nil {
		t.Fatalf("不应是内部错误：%v", err)
	}
	if !strings.Contains(out, "class_id=3") {
		t.Fatalf("应点名越界的 class_id，实际：%s", out)
	}
}

// TestYoloDatasetRefusesNonEmptyOutput 非空输出目录必须拒绝：混入旧样本会让训练悄悄多吃数据。
func TestYoloDatasetRefusesNonEmptyOutput(t *testing.T) {
	dir := t.TempDir()
	imgDir := filepath.Join(dir, "images")
	lblDir := filepath.Join(dir, "labels")
	_ = os.MkdirAll(imgDir, 0o755)
	_ = os.MkdirAll(lblDir, 0o755)
	writePNG(t, filepath.Join(imgDir, "a.png"), 10, 10)
	_ = os.WriteFile(filepath.Join(lblDir, "a.txt"), []byte(""), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "ds"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "ds", "leftover.txt"), []byte("x"), 0o644)
	out, err := NewYoloDatasetTool().Execute(jsonx.NewObject().
		Put("images_dir", "images").Put("output_dir", "ds"), services.Of(dir))
	if err != nil {
		t.Fatalf("不应是内部错误：%v", err)
	}
	if !strings.Contains(out, "非空") {
		t.Fatalf("应拒绝非空输出目录，实际：%s", out)
	}
}

// TestYoloCountLabelsRejectsUnnormalized 未归一化的标注要在数据集阶段就点名（训练时只会静默丢）。
func TestYoloCountLabelsRejectsUnnormalized(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	_ = os.WriteFile(path, []byte("0 320 240 100 80\n"), 0o644)
	if _, _, err := yoloCountLabels(path); err == nil || !strings.Contains(err.Error(), "归一化") {
		t.Fatalf("像素坐标应被指出来，实际 err=%v", err)
	}
	_ = os.WriteFile(path, []byte("0 0.5 0.5 0.2\n"), 0o644)
	if _, _, err := yoloCountLabels(path); err == nil || !strings.Contains(err.Error(), "字段") {
		t.Fatalf("缺字段应被指出来，实际 err=%v", err)
	}
}

// TestYoloParseSaveDir Marker 优先于 Ultralytics 的英文提示；都没有时退回 project/name。
func TestYoloParseSaveDir(t *testing.T) {
	dir := t.TempDir()
	stdout := "…\nResults saved to runs/detect/train2\nYOLO_SAVE_DIR=" + dir + "\n"
	if got := yoloParseSaveDir(stdout, "D:/proj", "train"); got != dir {
		t.Errorf("应认 YOLO_SAVE_DIR 标记，实际 %q", got)
	}
	if got := yoloParseSaveDir("Results saved to runs/detect/train3\n", "D:/proj", "train"); got != "runs/detect/train3" {
		t.Errorf("应退回英文提示里的路径，实际 %q", got)
	}
	if got := yoloParseSaveDir("nothing here", "D:/proj", "train"); got != filepath.Join("D:/proj", "train") {
		t.Errorf("兜底路径 = %q", got)
	}
}

// TestYoloReadMetrics 只取跨版本稳定的四列，且取最后一行。
func TestYoloReadMetrics(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "results.csv")
	body := "epoch,metrics/precision(B),metrics/recall(B),metrics/mAP50(B),metrics/mAP50-95(B)\n" +
		"1,0.1,0.2,0.3,0.05\n" +
		"2,0.8,0.7,0.9,0.6\n"
	if e := os.WriteFile(path, []byte(body), 0o644); e != nil {
		t.Fatal(e)
	}
	m := yoloReadMetrics(path)
	if m == nil {
		t.Fatalf("应读出指标")
	}
	if m["map50"] != 0.9 || m["precision"] != 0.8 || m["recall"] != 0.7 || m["map50_95"] != 0.6 {
		t.Fatalf("指标解析错了：%v", m)
	}
	if yoloReadMetrics(filepath.Join(dir, "nope.csv")) != nil {
		t.Fatalf("文件不存在时应返回 nil 而不是空指标")
	}
}

// TestYoloResolveDatasetRequiresOneArg 两个数据集参数都没给时把话说清楚。
func TestYoloResolveDatasetRequiresOneArg(t *testing.T) {
	if _, _, err := yoloResolveDataset(services.Of(t.TempDir()), jsonx.NewObject()); err == nil {
		t.Fatalf("应要求 dataset_dir 或 data_yaml")
	}
}

// TestYoloToolsAreRegisteredInOwnGroup 四枚工具的分组与只读声明。
//
// 分组是前端树与角色域表的锚点：四枚都住在 yolo 里，前端才有一格「目标检测与训练」；
// 检测那枚声明为非只读，因为它带 output_path 时会写文件（详见构造函数上的注释）。
func TestYoloToolsAreRegisteredInOwnGroup(t *testing.T) {
	for _, tl := range []services.Tool{
		NewYoloDetectTool(), NewYoloAnnotateTool(), NewYoloDatasetTool(), NewYoloTrainTool(),
	} {
		if tl.Group() != YoloToolGroup {
			t.Errorf("%s 的分组 = %q，应为 %q", tl.Name(), tl.Group(), YoloToolGroup)
		}
		if tl.ReadOnly() {
			t.Errorf("%s 会写盘却声明为只读", tl.Name())
		}
		if tl.Parameters() == nil {
			t.Errorf("%s 没有参数 schema", tl.Name())
		}
	}
	if YoloToolGroup == "" {
		t.Fatalf("分组名不能为空")
	}
}

// TestYoloDetectRejectsMissingModel 模型路径不存在时在推理之前报错。
func TestYoloDetectRejectsMissingModel(t *testing.T) {
	dir := t.TempDir()
	writePNG(t, filepath.Join(dir, "a.png"), 20, 20)
	_, err := NewYoloDetectTool().Execute(jsonx.NewObject().
		Put("image_path", "a.png").Put("model_path", "nope.onnx"), services.Of(dir))
	if err == nil {
		t.Fatalf("模型不存在时应报错，实际成功")
	}
}

// yoloContainsAll 判断 ss 是否包含 want 的每一项（划分稳定性断言用）。
func yoloContainsAll(ss, want []string) bool {
	set := make(map[string]bool, len(ss))
	for _, s := range ss {
		set[s] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}
