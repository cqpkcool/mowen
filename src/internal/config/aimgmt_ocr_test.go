package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ocrProps / ocrNames 是「图像与 OCR」那三格的两套身份：properties 键与前端 getter 名。
//
// 三格分别是：引擎档位（local/windows/model/off）、远程档要用的 model_configs 行 id、
// 远程档的任务提示词。刻意没有 baseUrl / apiKey 两格——见 TestOcrValuesCarryNoSecret。
var (
	ocrProps = []string{"ai.ocr.engine", "ai.ocr.modelConfigId", "ai.ocr.taskPrompt"}
	ocrNames = []string{"ocrEngine", "ocrModelConfigId", "ocrTaskPrompt"}
)

// schemaRow 从 AllConfig 的 schema 数组里按 getter 名取那一格元信息；找不到返回 nil。
func schemaRow(t *testing.T, all jsonx.Object, name string) jsonx.Object {
	t.Helper()
	for _, it := range all.Arr("schema").Objects() {
		if it.Str("name") == name {
			return it
		}
	}
	return nil
}

// TestVerifyOcrConfigurable 护栏：OCR 三格必须 ① 进 fields（schema/values 看得见）
// ② 登记 userFileKeys（改了会落盘）③ 能经 UpdateConfig 回环并重启读回。
// 与 TestVerifyDevEnvConfigurable 同一把尺：历史上多次「加了字段忘了登记」导致改了不生效。
func TestVerifyOcrConfigurable(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())

	all := c.AllConfig()
	vals := all.Obj("values")
	for _, n := range ocrNames {
		if schemaRow(t, all, n) == nil {
			t.Fatalf("前端 schema 缺失字段 %s（fields 表漏登记）", n)
		}
		if !vals.Has(n) {
			t.Fatalf("前端 values 缺失字段 %s", n)
		}
	}
	for _, k := range ocrProps {
		found := false
		for _, uk := range userFileKeys {
			if uk == k {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("userFileKeys 缺失 %s（修改不会被持久化）", k)
		}
	}

	patch := jsonx.NewObject()
	patch.Put("ocrEngine", "model")
	patch.Put("ocrModelConfigId", "mc-ovis-8bit")
	patch.Put("ocrTaskPrompt", "识别这张图的所有文字，回 JSON 数组并带 rect")
	c.UpdateConfig(patch)

	if c.OcrEngineKind() != "model" {
		t.Fatalf("OcrEngineKind 回环失败，got %q", c.OcrEngineKind())
	}
	if c.OcrModelConfigId() != "mc-ovis-8bit" {
		t.Fatalf("OcrModelConfigId 回环失败，got %q", c.OcrModelConfigId())
	}
	if c.OcrTaskPrompt() != "识别这张图的所有文字，回 JSON 数组并带 rect" {
		t.Fatalf("OcrTaskPrompt 回环失败，got %q", c.OcrTaskPrompt())
	}

	// 落盘 + 重启读回：三格都得活过进程（只落两格的症状是「今天生效、明天回到默认」）。
	raw, err := os.ReadFile(filepath.Join(c.RootDir(), userFileName))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, k := range ocrProps {
		if !strings.Contains(body, k+"=") {
			t.Fatalf("落盘缺失键 %s", k)
		}
	}
	reload := NewAiManagementConfig(c.RootDir())
	if reload.OcrEngineKind() != "model" || reload.OcrModelConfigId() != "mc-ovis-8bit" {
		t.Fatalf("重启读回失败：engine=%q id=%q", reload.OcrEngineKind(), reload.OcrModelConfigId())
	}
}

// TestOcrDefaultsAreLocalAndRectPrompt 出厂缺省必须是「本地」，且远程提示词要求回带 rect。
//
// 两条都有真实后果：缺省若是 model，非 macOS / 没配远程的机器上三处 OCR 出口当场变成报错；
// 提示词若没写 rect，desktop_perceive 拿到的元素全在 (0,0)，点击会戳到屏幕左上角。
func TestOcrDefaultsAreLocalAndRectPrompt(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	if got := c.OcrEngineKind(); got != "local" {
		t.Fatalf("缺省 OCR 引擎应为 local（现状链路），got %q", got)
	}
	if got := c.OcrModelConfigId(); got != "" {
		t.Fatalf("缺省不该预选任何模型配置行，got %q", got)
	}
	p := c.OcrTaskPrompt()
	// 钉的是 parseOcrReply 真去取的**那几个 JSON 键名**，不是「提没提到 rect」：
	// 提示词里换个说法（比如把坐标键改成 box）照样含 "rect" 二字，远程档却当场掉坐标。
	for _, frag := range []string{`"kind":"text"`, `"text":`, `"rect":{`, `"x":`, `"y":`, `"w":`, `"h":`} {
		if !strings.Contains(p, frag) {
			t.Fatalf("缺省远程 OCR 提示词必须逐字给出元素形状（解析器只认 kind=text + rect 四值），缺 %s，got %q", frag, p)
		}
	}
}

// TestOcrSchemaTypesAndShowIf 钉「不同选项露出不同配置内容」那一条链的后端半边：
// 三格的 typ 与两格的 showIf 依赖。前端 applyCfgVisibility 只认 schema 里的 showIf，
// 这张表漏一行，远程那两格就会在 local 档下也摆在面板上（假旋钮）。
func TestOcrSchemaTypesAndShowIf(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	all := c.AllConfig()

	wantType := map[string]string{
		"ocrEngine":        "enum",
		"ocrModelConfigId": "modelConfig",
		"ocrTaskPrompt":    "text",
	}
	for name, typ := range wantType {
		row := schemaRow(t, all, name)
		if row == nil {
			t.Fatalf("schema 缺 %s", name)
		}
		if row.Str("type") != typ {
			t.Fatalf("%s 的 type 应为 %s（前端按它选控件），got %q", name, typ, row.Str("type"))
		}
		if row.Str("group") != "图像与 OCR" {
			t.Fatalf("%s 必须归到「图像与 OCR」那一组（面板按组渲染），got %q", name, row.Str("group"))
		}
	}

	// 控制字段自己不该带 showIf（带了就是自我依赖）。
	if schemaRow(t, all, "ocrEngine").Has("showIf") {
		t.Fatal("ocrEngine 是控制字段，不该有 showIf")
	}
	for _, name := range []string{"ocrModelConfigId", "ocrTaskPrompt"} {
		vw := schemaRow(t, all, name).Obj("showIf")
		if vw == nil {
			t.Fatalf("%s 缺 showIf：切到 local 时这两格还摆在面板上", name)
		}
		if vw.Str("field") != "ocrEngine" {
			t.Fatalf("%s 的 showIf.field 应为 ocrEngine，got %q", name, vw.Str("field"))
		}
		if strings.Join(vw.StrList("equals"), ",") != "model" {
			t.Fatalf("%s 的 showIf.equals 应只在 model 档可见，got %v", name, vw.StrList("equals"))
		}
	}
	// 表与 schema 必须逐格对上：加了 fields 却忘登记显隐表（或反之）都在这条红。
	if len(fieldVisibility) != 2 {
		t.Fatalf("fieldVisibility 现有 %d 条，与 OCR 那两格不同源（新增依赖格要同批登记）", len(fieldVisibility))
	}
}

// TestOcrEngineRejectsUnknownValue enum 那格的越界取值必须整条忽略、保住现值。
//
// UpdateConfig 对 enum 只认 opts 名单；名单外的值如果落盘，运行期会走到 NewOcrEngineFor
// 的 default 分支（等价 local），面板上却显示着一个选项里没有的档位——读写两边各说一套。
func TestOcrEngineRejectsUnknownValue(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	patch := jsonx.NewObject()
	patch.Put("ocrEngine", "mlx-whatever")
	c.UpdateConfig(patch)
	if got := c.OcrEngineKind(); got != "local" {
		t.Fatalf("非法档位不该被写入，应保住缺省 local，got %q", got)
	}
}

// TestOcrValuesCarryNoSecret 钉安全红线：全局配置的 values 里不许出现 OCR 的密钥或地址。
//
// 远程档只存 model_configs 那一行的 id；baseUrl / apiKey 由 engine 侧按 id 回查，
// 因此 GET /api/ai/config 的响应里既没有 key 也没有 url。加一格明文 apiKey 就等于
// 把 model_configs 那套掩码纪律（MaskModelConfigJSON / IsMaskedKey）绕开了。
func TestOcrValuesCarryNoSecret(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	patch := jsonx.NewObject()
	patch.Put("ocrEngine", "model")
	patch.Put("ocrModelConfigId", "mc-1")
	c.UpdateConfig(patch)
	vals := c.AllConfig().Obj("values")
	for _, k := range vals.Keys() {
		low := strings.ToLower(k)
		if !strings.Contains(low, "ocr") {
			continue
		}
		if strings.Contains(low, "key") || strings.Contains(low, "url") ||
			strings.Contains(low, "baseurl") || strings.Contains(low, "token") {
			t.Fatalf("values 里出现了带密钥/地址字样的 OCR 键 %s（远程档只许存 model_configs 的 id）", k)
		}
	}
	for _, k := range []string{"ocrEngine", "ocrModelConfigId", "ocrTaskPrompt"} {
		if !vals.Has(k) {
			t.Fatalf("values 缺 OCR 键 %s", k)
		}
	}
}

// TestMergedConfigOcrFallsBackToBase OCR 三格是机器级选择，不开 worker 局部覆盖口。
//
// 这台机器有没有本地 ONNX、连的是哪台推理服务，跟「哪个员工」无关；
// 覆盖层里塞了值也必须被忽略（mergedConfig 那三台委托直接回落 base）。
func TestMergedConfigOcrFallsBackToBase(t *testing.T) {
	base := NewAiManagementConfig(t.TempDir())
	override := jsonx.NewObject()
	override.Put("ocrEngine", "model")
	override.Put("ocrModelConfigId", "mc-worker-private")
	override.Put("ocrTaskPrompt", "员工自己写的提示词")
	m := NewMergedConfig(base, override)
	if m.OcrEngineKind() != base.OcrEngineKind() {
		t.Fatalf("OCR 档位不该被 worker 覆盖：base=%q merged=%q", base.OcrEngineKind(), m.OcrEngineKind())
	}
	if m.OcrModelConfigId() != base.OcrModelConfigId() {
		t.Fatalf("OCR 模型配置 id 不该被 worker 覆盖，got %q", m.OcrModelConfigId())
	}
	if m.OcrTaskPrompt() != base.OcrTaskPrompt() {
		t.Fatalf("OCR 提示词不该被 worker 覆盖，got %q", m.OcrTaskPrompt())
	}
}
