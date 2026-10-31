//go:build cgo

package onnx

import (
	"os"
	"path/filepath"
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

// 本文件是「本包对 PP-OCR 那两枚 ONNX 导出的假设还成不成立」的尺子，形状照
// yolo_model_fence_test.go：判据从模型文件里**读**，不把名字与数字抄进测试。
//
// 为什么必须有它：换模型（PP-OCRv4 → v5/v6，或换导出来源）时，本包不会报错，
// 只会静默地把解码错位 —— consts.go 那两枚输出张量名是按 op index 编号的
// （softmax_11.tmp_0 里的 11 就是层数），骨干一换层数就变；buildCharList 又是按
// 「类别数 = len(dict)+2 / +1」两种对齐构造字符表的，字典长度一变第三种形状就落到兜底分支。
// 两种失效的症状都是「OCR 认得出字，但字是错的」，没有任何一处报错。

// testModelsDirOrSkip 取本机模型目录；没有模型时判据不适用（按仓库纪律显式 Skip，不许静默绿）。
func testModelsDirOrSkip(t *testing.T, file string) string {
	t.Helper()
	dir, err := resolveModelsDir()
	if err != nil {
		t.Skipf("本机没有模型目录（可设 NUPHUS_MODELS_DIR）—— 无 %s 可核对，本条不适用", file)
	}
	if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
		t.Skipf("模型目录 %s 里没有 %s —— 本条不适用", dir, file)
	}
	return dir
}

// TestOcrModelTensorNamesMatchConsts 从两枚模型文件读输入/输出张量名，要求与 consts.go 一致。
func TestOcrModelTensorNamesMatchConsts(t *testing.T) {
	dir := testModelsDirOrSkip(t, detModelFile)
	if err := setupOrt(); err != nil {
		t.Fatalf("初始化 onnxruntime 失败：%v", err)
	}
	for _, c := range []struct {
		file          string
		wantIn, wantO string
	}{
		{detModelFile, detInName, detOutName},
		{recModelFile, recInName, recOutName},
	} {
		ins, outs, err := ort.GetInputOutputInfo(filepath.Join(dir, c.file))
		if err != nil {
			t.Fatalf("读 %s 的张量信息失败：%v", c.file, err)
		}
		if len(ins) != 1 || len(outs) != 1 {
			t.Fatalf("%s 有 %d 个输入 / %d 个输出，本包只按单入单出接线", c.file, len(ins), len(outs))
		}
		if ins[0].Name != c.wantIn {
			t.Errorf("%s 输入张量名漂了：模型给 %q，本包按 %q 接线 —— 建会话会直接失败", c.file, ins[0].Name, c.wantIn)
		}
		if outs[0].Name != c.wantO {
			t.Errorf("%s 输出张量名漂了：模型给 %q，本包按 %q 读结果 —— 建会话会直接失败", c.file, outs[0].Name, c.wantO)
		}
		t.Logf("%s IN %s=%v OUT %s=%v", c.file, ins[0].Name, ins[0].Dimensions, outs[0].Name, outs[0].Dimensions)
	}
}

// TestOcrRecInputIsFeeded 钉「本包喂给识别模型的张量形状，与模型自己声明的输入形状同一条」。
//
// 现状是 preprocessRec 一律铺 1x3x48x320。若模型输入那两维是**静态**的，这个形状必须逐字对上；
// 若是**动态**的（-1 或 0），那 320 就是本包单方面挑的宽度，长于一行的裁图会被横向压扁。
// 这条判据把「哪一种是本机事实」记进日志，换 v5/v6 那种变宽输入时它会指出要改的是铺张量那段。
func TestOcrRecInputIsFeeded(t *testing.T) {
	dir := testModelsDirOrSkip(t, recModelFile)
	ins, _, err := ort.GetInputOutputInfo(filepath.Join(dir, recModelFile))
	if err != nil {
		t.Fatalf("读 %s 的输入信息失败：%v", recModelFile, err)
	}
	dims := ins[0].Dimensions
	if len(dims) != 4 {
		t.Fatalf("识别输入维度是 %v，本包按 NCHW 四维铺", dims)
	}
	if dims[2] > 0 && int(dims[2]) != recImgH {
		t.Errorf("识别模型的高是 %d，本包铺 %d —— 归一化与缩放都在 preprocessRec 里，对不上就是喂错尺寸", dims[2], recImgH)
	}
	if dims[3] > 0 && int(dims[3]) != recImgW {
		t.Errorf("识别模型的宽是 %d（静态），本包却铺 %d —— 建会话会形状不匹配", dims[3], recImgW)
	}
	if dims[3] <= 0 {
		t.Logf("识别模型的宽是动态的（%v）：那 %d 是本包挑的上限，宽过它的裁图会被横向压扁", dims[3], recImgW)
	}
}

// TestOcrDictClassCountAlignment 钉「字典长度 ↔ 识别模型输出类别数」这对对齐关系。
//
// 为什么它是真刀：ctcDecode 拿 bestIdx 直接索引 charList，而 charList 由 buildCharList 按
// 类别数与 len(dict) 的差（+2/+1/其它）决定空格落在哪一格。本机两份同名字典并不逐字相同
// （仓库根那本 6623 条，用户数据目录那本带尾换行、loadDict 会多出 1 条空项），
// 差一格的后果是每个识别结果错位一个字符或整行丢字，且不报任何错。
func TestOcrDictClassCountAlignment(t *testing.T) {
	dir := testModelsDirOrSkip(t, recModelFile)
	dict, err := loadDict(filepath.Join(dir, dictFile))
	if err != nil {
		t.Fatalf("读字典失败：%v", err)
	}
	classes, err := recOutputClasses(filepath.Join(dir, recModelFile))
	if err != nil {
		t.Fatalf("读识别模型输出类别数失败：%v", err)
	}
	cl := buildCharList(dict, classes)
	if len(cl) != classes {
		t.Fatalf("字符表长度 %d 与类别数 %d 不等 —— ctcDecode 里 bestIdx 直接索引它会越界或错字", len(cl), classes)
	}
	if cl[0] != "" {
		t.Errorf("index 0 应当是 blank（占位空串），实际 %q", cl[0])
	}
	// 尾部那格必须是 blank 之外的那一枚空格或字典末位；两者都不是说明落进了兜底分支。
	if classes != len(dict)+2 && classes != len(dict)+1 {
		t.Errorf("类别数 %d 既不等于 len(dict)+2=%d 也不等于 +1=%d —— buildCharList 走的是兜底分支，"+
			"解码对齐全靠运气（换一本字典长度就变，而这一格没有任何报错出口）", classes, len(dict)+2, len(dict)+1)
	}
	t.Logf("len(dict)=%d classes=%d 对齐=%s", len(dict), classes, alignName(classes, len(dict)))
}

// alignName 把「类别数 − 字典长度」那一档差翻译成判据日志里的人话，只为把 buildCharList
// 走的是哪一支留在测试输出里（换模型时这条日志就是「对齐漂了」的第一手证据）。
func alignName(classes, dictLen int) string {
	switch classes {
	case dictLen + 2:
		return "+2（末位空格）"
	case dictLen + 1:
		return "+1（无独立空格）"
	}
	return "兜底"
}

// TestLoadDictIgnoresTrailingNewline 钉「同一本字典，带不带结尾换行，解出同一条字符表」。
//
// 这是本机上真会碰到的两种字节：仓库根那本 6623 行且无尾换行、用户数据目录同一本多一个换行。
// 尾换行若被当成一条字符项，len(dict) 就从 6623 变 6624，buildCharList 由「+2（末位空格）」
// 掉进「+1」那一支 —— 空格那一格被挤成空串，ctcDecode 遇到空格类直接不写字。
// 症状是英文单词全黏在一起（「识别结果将写入…output文件夹」那种），且一句错都不报。
func TestLoadDictIgnoresTrailingNewline(t *testing.T) {
	dir := testModelsDirOrSkip(t, dictFile)
	src := filepath.Join(dir, dictFile)
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("读字典原文失败：%v", err)
	}
	base, err := loadDict(src)
	if err != nil {
		t.Fatalf("loadDict 原样读失败：%v", err)
	}
	if len(base) < 100 {
		t.Fatalf("字典只解出 %d 项 —— 夹具本身不对，下面的对比没有意义", len(base))
	}
	cases := []struct {
		name  string
		extra string
	}{
		{"尾换行", "\n"},
		{"尾两个换行", "\n\n"},
		{"尾 CRLF", "\r\n"},
	}
	tmp := t.TempDir()
	for _, c := range cases {
		p := filepath.Join(tmp, "dict_variant.txt")
		if err := os.WriteFile(p, append(append([]byte{}, raw...), c.extra...), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := loadDict(p)
		if err != nil {
			t.Fatalf("%s 那一份读失败：%v", c.name, err)
		}
		if len(got) != len(base) {
			t.Errorf("%s 让字典解出 %d 项而不是 %d 项 —— 多出来的那一格会把末位空格挤掉，"+
				"识别结果里的空格全丢（英文单词黏在一起）", c.name, len(got), len(base))
			continue
		}
		for i := range base {
			if got[i] != base[i] {
				t.Errorf("%s 那一份在第 %d 项就与原样不同（%q vs %q）—— 尾部收敛吃进了正文字符",
					c.name, i, got[i], base[i])
				break
			}
		}
	}
	// 空格那一格必须真在末位：上面两条的落点就在这里，单独钉它才杀得掉「只去空行但对齐仍错」的改动。
	classes, err := recOutputClasses(filepath.Join(dir, recModelFile))
	if err != nil {
		t.Fatalf("读识别模型输出类别数失败：%v", err)
	}
	cl := buildCharList(base, classes)
	if cl[len(cl)-1] != " " {
		t.Errorf("字符表末位不是空格而是 %q（classes=%d len(dict)=%d）—— 空格解不出来", cl[len(cl)-1], classes, len(base))
	}
}
