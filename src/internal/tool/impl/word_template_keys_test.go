package impl

// 模板样式读侧递出去的键名，必须由 word_typeset 自己认得。
//
// 两本判据各守一半，合起来才是「复刻模板」这件事：
//   - wordproc/spi 那边的覆盖率管「读侧有没有把写得动的字段都递出来」；
//   - 这一本管「递出来的键工具收不收、收进了哪一格」。
// 少这一本的症状是模型照抄那份 JSON、工具整条跳过并回一句「样式不存在或字段有误」，
// 而跳过只写在回执里——画布跑完、样式一条没落地，看起来还是一次成功的交付。
//
// 取的是工具**自己声明的 schema**，不是第二份键名清单：schema 与 wordParaFields 本来就
// 由同一张表生成（wordProps），所以这里对账的是「读侧的记法」对上「工具的记法」。

import (
	"reflect"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// schemaKeys 走到 word_typeset 参数树的某一层，返回那一层的键名集合。
func schemaKeys(t *testing.T, path ...string) map[string]bool {
	t.Helper()
	obj := NewWordTypesetTool().Parameters()
	for _, k := range path {
		obj = obj.Obj(k)
		if obj.IsEmpty() {
			t.Fatalf("schema 里走不到 %v（%q 那一格是空的）", path, k)
		}
	}
	out := map[string]bool{}
	for _, k := range obj.Keys() {
		out[k] = true
	}
	if len(out) == 0 {
		t.Fatalf("schema 的 %v 一层没有键", path)
	}
	return out
}

// assertKeysAccepted 递出去的每一个键都必须出现在工具的 schema 里。
func assertKeysAccepted(t *testing.T, what string, keys []string, schema map[string]bool) {
	t.Helper()
	var unknown []string
	for _, k := range keys {
		if !schema[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		t.Fatalf("%s 递出 %d 个工具不认的键：%v（工具表改名了，还是读侧自己造了记法？）",
			what, len(unknown), unknown)
	}
}

func TestTemplateWireKeysExistInTypesetSchema(t *testing.T) {
	top := schemaKeys(t, "properties")
	// items 直接用 services.Obj(...) 造，那一层本身就是 properties（没有再包一层 Schema）。
	item := schemaKeys(t, "properties", "styles", "items")
	assertKeysAccepted(t, "样式项顶层", spi.StyleWireKeys(), item)
	assertKeysAccepted(t, "段落补丁", spi.ParaPatchWireKeys(), schemaKeys(t, "properties", "styles", "items", "para"))
	assertKeysAccepted(t, "字符补丁", spi.CharPatchWireKeys(), schemaKeys(t, "properties", "styles", "items", "char"))
	// 文档默认值那两格与样式两族共用同一张字段表，所以同一条判据也要走在顶层参数上。
	for _, k := range []string{"default_para", "default_char", "styles", "path", "section", "page"} {
		if !top[k] {
			t.Errorf("word_typeset 的顶层参数里没有 %q，模板那份 JSON 就发不进去", k)
		}
	}
	assertKeysAccepted(t, "default_para", spi.ParaPatchWireKeys(), schemaKeys(t, "properties", "default_para"))
	assertKeysAccepted(t, "default_char", spi.CharPatchWireKeys(), schemaKeys(t, "properties", "default_char"))
	if !item["id"] {
		t.Errorf("样式项没有 id：那一枚是唯一必填键，没有它整条被跳过")
	}
}

// fullKeyStyleJSON 一枚把两族键全填上的样式，用来问工具「每一个键你都收到字段里了吗」。
const fullKeyStyleJSON = `{"path":"a.docx","styles":[{"id":"t1","name":"模板样式","type":"paragraph",` +
	`"based_on":"a","next":"a",` +
	`"para":{"align":"both","line_rule":"auto","line_value":1.5,"space_before_pt":6,"space_after_pt":6,` +
	`"indent_left_pt":12,"indent_right_pt":3,"indent_first_pt":2,"indent_left_chars":2,` +
	`"indent_right_chars":1,"indent_first_chars":-2,"keep_next":true,"keep_lines":true,` +
	`"widow_control":false,"page_break_before":false,"outline_level":1,"kinsoku":true,` +
	`"word_wrap":true,"snap_to_grid":false,"contextual_spacing":true},` +
	`"char":{"font":"Times New Roman","font_east_asia":"宋体","size_pt":10.5,"bold":true,` +
	`"italic":true,"strike":false,"underline":"single","color":"FF0000","highlight":"yellow",` +
	`"vert_align":"superscript","caps":true,"small_caps":false,"hidden":false,` +
	`"spacing_pt":1,"scale_pct":150,"kern_pt":12}}]}`

// TestTypesetParsesEveryTemplateKey 工具必须把递出来的每个键都落成补丁里的一格。
//
// 计数而不是逐字段抄：非 nil 的字段数应当等于「该族的字段数 − 有意不递的那几格」。
// 少一格就是有一个键名对上了却没接到字段上（setter 漏了那种，schema 看着齐全而补丁是空的）。
func TestTypesetParsesEveryTemplateKey(t *testing.T) {
	req, bad := wordTypesetRequest(jsonx.ParseObject(fullKeyStyleJSON))
	if len(bad) > 0 {
		t.Fatalf("那份由模板读侧形状发出的调用被工具拒了：%v", bad)
	}
	if len(req.Styles) != 1 {
		t.Fatalf("只交了一条样式，实得 %d", len(req.Styles))
	}
	st := req.Styles[0]
	if st.ID != "t1" || st.Name != "模板样式" || st.BasedOn != "a" || st.Next != "a" || !st.IsPara {
		t.Fatalf("样式项的顶层键没接上：%+v", st)
	}
	// para：24 个字段里 style_id 与四条边框不递，其余 19 格必须全被填上。
	if n, total := patchFilled(st.Para), reflect.TypeOf(spi.ParaPatch{}).NumField(); n != total-5 {
		t.Fatalf("段落补丁只填上 %d/%d 格（应 %d：扣掉 style_id 与四条边框），有键名对上却没接手的字段",
			n, total, total-5)
	}
	// char：16 个字段全递。
	if n, total := patchFilled(st.Char), reflect.TypeOf(spi.CharPatch{}).NumField(); n != total {
		t.Fatalf("字符补丁只填上 %d/%d 格", n, total)
	}
	if st.Para.Line == nil || st.Para.Line.Rule != "auto" || st.Para.Line.Value != 1.5 {
		t.Fatalf("行距那两格没并成一条 Line：%+v", st.Para.Line)
	}
}

// patchFilled 补丁里非 nil 的字段数（指针字段才是「写了」，零值不是）。
func patchFilled(p any) int {
	v := reflect.ValueOf(p)
	n := 0
	for i := 0; i < v.NumField(); i++ {
		if f := v.Field(i); f.Kind() == reflect.Ptr && !f.IsNil() {
			n++
		}
	}
	return n
}
