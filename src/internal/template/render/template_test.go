package render

// template_test.go：这一族新增的两件出口的判据——
//   · 「这份 HTML 引用了哪些契约字段」（TemplateRoots / TemplateRefs / LooksLikeTemplate）；
//   · 「只判语法、不判执行」（ParseTemplate）；
//   · 一份用户模板的「配套数据」（userdata.go：存/取/有没有/随模板一起删）。
//
// 为什么这几条值得单独量：它们是上传分档的唯一尺子。判错一档的后果都是静默的——
// 把成品文档误判成模板，落盘的就是那份根本没有 {{.字段}} 的原文（用户下次用它生成简历，
// 出来的还是文档里那个人的名字）；把「有配套数据」判错，预览会拿上一份的简历渲这一份的版式。

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// tplRoots 契约里全部模板侧根名（反射自 ResumeRenderData，与 TemplateRoots 同一只手）。
func tplRoots() []string {
	t := reflect.TypeOf(ResumeRenderData{})
	out := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		out = append(out, t.Field(i).Name)
	}
	sort.Strings(out)
	return out
}

// TestTemplateRootsAreGoNames 根名清单：大写的 Go 字段名，与 JSON 侧的小写键成对出现。
//
// 这一条钉的是「模板里写 {{.Basic}} 而不是 {{.basic}}」这件事有唯一出处：
// 两边各抄一份名单，改一栏就会只改一边，而模板引用是 missingkey=zero——
// 写错边不报错，只是那一栏永远是空的。
func TestTemplateRootsAreGoNames(t *testing.T) {
	got := TemplateRoots()
	want := tplRoots()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("根名清单应与 ResumeRenderData 的 Go 字段名逐一对应：\n got=%v\nwant=%v", got, want)
	}
	for _, r := range got {
		if r == "" || r[0] < 'A' || r[0] > 'Z' {
			t.Errorf("根名 %q 不是大写的 Go 字段名（小写键是数据侧的名单，另一只手）", r)
		}
	}
	if len(got) < 8 {
		t.Fatalf("根名清单短得不像契约（%d 项）：%v", len(got), got)
	}
}

// TestTemplateRefs 模板里引用到的契约根名：去重、排序，且只认 {{…}} 里的那些。
func TestTemplateRefs(t *testing.T) {
	cases := []struct {
		name string
		html string
		want []string
	}{
		{"单处引用", `<h1>{{.Basic.Name}}</h1>`, []string{"Basic"}},
		{"重复引用只记一次", `<h1>{{.Basic.Name}}</h1><p>{{.Basic.Title}}</p>`, []string{"Basic"}},
		{"列表与自定义栏目", `<h1>{{.Basic.Name}}</h1>{{range .Experience}}<p>{{.Company}}</p>{{end}` +
			`{{range $title, $items := .CustomData}}{{end}}`, []string{"Basic", "CustomData", "Experience"}},
		{"没有引用 ⇒ 空", `<h1>张三</h1><p>后端工程师</p>`, nil},
		{"正文里出现字段名不算", `<div class="basic-info">Experience</div>`, nil},
		{"契约外的根名不算", `{{ .NotAContractField }}`, nil},
		{"前缀撞车不算（.BasicExtra 不是 .Basic）", `<h1>{{.BasicExtra.Name}}</h1>`, nil},
	}
	for _, c := range cases {
		got := TemplateRefs(c.html)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s：应得 %v，实际 %v", c.name, c.want, got)
		}
	}
}

// TestLooksLikeTemplate 分档用的那把尺：有没有引用到契约字段。
func TestLooksLikeTemplate(t *testing.T) {
	if !LooksLikeTemplate(`<h1>{{if .Basic.Title}}x{{end}}</h1>`) {
		t.Error("{{if .Basic.Title}} 应当被认成模板引用")
	}
	if LooksLikeTemplate(`<div class="basic-info">张三</div>`) {
		t.Error("CSS 类名里的 basic 不该被认成模板（认了就会把成品文档当模板原样落盘）")
	}
	if LooksLikeTemplate("") {
		t.Error("空文档不该被认成模板")
	}
}

// TestParseTemplateIsSyntaxOnly ParseTemplate 只判语法：引用契约外字段照样解析得过。
//
// 这条是「为什么不直接走 RenderBytes 判」的证据：执行成功与否取决于造的那份假数据，
// 而上传那一刻要的只是「这份是不是合法模板」。
func TestParseTemplateIsSyntaxOnly(t *testing.T) {
	if _, err := ParseTemplate([]byte(`<p>{{.NotAField}}</p>`), "x"); err != nil {
		t.Fatalf("引用契约外字段不该被 ParseTemplate 判死：%v", err)
	}
	_, err := ParseTemplate([]byte(`<h1>{{if .Basic.Title}}x</h1>`), "我的模板")
	if err == nil {
		t.Fatal("少了 {{end}} 应当解析失败")
	}
	// 报错必须点名是哪一份模板（上传那份与内置那 9 套走同一个出口，不点名就没法定位）。
	if !strings.Contains(err.Error(), "我的模板") || !strings.Contains(err.Error(), "模板语法错误") {
		t.Fatalf("报错应点名模板名：%v", err)
	}
}

// TestRenderBytesUsesParseTemplate RenderBytes 的语法错误文案与 ParseTemplate 同一只手（别各写一套）。
func TestRenderBytesUsesParseTemplate(t *testing.T) {
	_, err := RenderBytes([]byte(`<h1>{{if .Basic.Title}}x</h1>`), "t", []byte(`{"basic":{"name":"张三"}}`))
	if err == nil || !strings.Contains(err.Error(), "模板语法错误") {
		t.Fatalf("RenderBytes 应转报同一条语法错误：%v", err)
	}
}

// ───────────────────────────────────────────────────────── 配套数据（userdata.go）

// userDataJSON 一份配套数据的字节内容（只验存取，不验形状）。
const userDataJSON = `{"basic":{"name":"张三"},"skillContent":"Go"}`

// TestUserDataSaveReadRoundTrip 存进去的字节与读出来的逐字相同（本包不再解析一遍）。
func TestUserDataSaveReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if HasUserData(dir, "我的模板") {
		t.Fatal("还没存东西就判成有配套数据")
	}
	if err := SaveUserData(dir, "我的模板", []byte(userDataJSON)); err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	// 落在 <数据根>/template/<id>.json：与 .html 同目录同主干，所以列表那一行仍只按 .html 数。
	p := filepath.Join(libraryDir(dir), "我的模板.json")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("配套数据没落在模板目录：%v", err)
	}
	b, err := UserDataBytes(dir, "我的模板")
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if string(b) != userDataJSON {
		t.Fatalf("字节被改写了：got=%q want=%q", b, userDataJSON)
	}
	if !HasUserData(dir, "我的模板") {
		t.Fatal("存过之后应判成有配套数据")
	}
	// 覆盖式：同 id 再存一次是替换而不是追加（残留半份旧数据会渲出上一份的内容）。
	if err := SaveUserData(dir, "我的模板", []byte(`{"basic":{"name":"李四"}}`)); err != nil {
		t.Fatalf("覆盖失败：%v", err)
	}
	if b, _ := UserDataBytes(dir, "我的模板"); !strings.Contains(string(b), "李四") ||
		strings.Contains(string(b), "张三") {
		t.Fatalf("覆盖没生效：%s", b)
	}
}

// TestUserDataRejectsTraversal 穿越与绝对路径的 id 一律拒（与 .html 同一只手，两把尺必有一把忘校验）。
//
// 2026-10-24 模板库改成树之后，id 允许是 `a/b/x` 这种**库内相对路径**，所以这一条不再判
// 「带分隔符就拒」（那是旧口径），改判「逃出库外的才拒」——判据显式写在 validTplID，
// 不再靠「中间目录不存在 ⇒ 写入失败」那道意外防线（树要建中间目录，那道防线已经没了）。
func TestUserDataRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"../../evil", "..\\evil", "/abs/evil", "a/../../evil", "a//b"} {
		if err := SaveUserData(dir, id, []byte(userDataJSON)); err == nil {
			t.Errorf("SaveUserData(%q) 不该放行", id)
		}
		if HasUserData(dir, id) {
			t.Errorf("HasUserData(%q) 不该为真", id)
		}
		if _, err := UserDataBytes(dir, id); err == nil {
			t.Errorf("UserDataBytes(%q) 不该放行", id)
		}
	}
	// 逃逸那一条不许在目录外留下任何东西。
	if _, err := os.Stat(filepath.Join(dir, "evil.json")); !os.IsNotExist(err) {
		t.Fatal("穿越写入落到了模板目录之外")
	}
}

// TestUserDataGuardsBlankArgs 空 baseDir / 空 id：读写都报死，判「没有」，不碰盘。
func TestUserDataGuardsBlankArgs(t *testing.T) {
	if err := SaveUserData("", "x", []byte("{}")); err == nil {
		t.Error("空 baseDir 应报死")
	}
	if err := SaveUserData(t.TempDir(), "  ", []byte("{}")); err == nil {
		t.Error("空 id 应报死")
	}
	dir := t.TempDir()
	if _, err := UserDataBytes(dir, ""); err == nil {
		t.Error("空 id 读取应报死")
	}
	if HasUserData(dir, "") || HasUserData("", "x") {
		t.Error("空参不该判成有配套数据")
	}
}

// TestHasUserDataIgnoresEmptyFile 0 字节的同名文件不算有配套数据。
//
// 写一半断掉的 `.json` 在盘上就是一条存在但没内容的记录：按「有」判，预览会拿一份空数据
// 去渲这一份模板（用户看到的是「我传的模板渲染出来一片空白」），而按「没有」判还能回落到样例。
func TestHasUserDataIgnoresEmptyFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "resume-templates")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "半份.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if HasUserData(dir, "半份") {
		t.Fatal("0 字节的配套数据不该判成有")
	}
}

// TestUserDataBytesMissingIsNotExist 读不到时返回的错误能被 os.IsNotExist 认出。
//
// 预览那一路靠它区分「这份模板没有配套数据」（回落到样例）与「读盘失败」（如实报死）。
func TestUserDataBytesMissingIsNotExist(t *testing.T) {
	dir := t.TempDir()
	_, err := UserDataBytes(dir, "没传过")
	if !os.IsNotExist(err) {
		t.Fatalf("缺文件应当是 IsNotExist，实际 %v", err)
	}
}

// TestDeleteUserTemplateRemovesCompanion 删模板必须把配套数据一起删（留孤儿＝下次同名串台）。
func TestDeleteUserTemplateRemovesCompanion(t *testing.T) {
	dir := t.TempDir()
	id, err := SaveUserTemplate(dir, "我的模板", `<h1>{{.Basic.Name}}</h1>`)
	if err != nil {
		t.Fatalf("存模板失败：%v", err)
	}
	if err := SaveUserData(dir, id, []byte(userDataJSON)); err != nil {
		t.Fatalf("存配套数据失败：%v", err)
	}
	if err := DeleteUserTemplate(dir, id); err != nil {
		t.Fatalf("删模板失败：%v", err)
	}
	base := filepath.Join(dir, "resume-templates")
	for _, name := range []string{id + ".html", id + ".json"} {
		if _, err := os.Stat(filepath.Join(base, name)); !os.IsNotExist(err) {
			t.Fatalf("删除后仍留着 %s：%v", name, err)
		}
	}
}

// TestDeleteUserTemplateWithoutCompanion 没有配套数据删模板照样成功（内置之外老模板也没有它）。
func TestDeleteUserTemplateWithoutCompanion(t *testing.T) {
	dir := t.TempDir()
	id, err := SaveUserTemplate(dir, "老模板", `<h1>{{.Basic.Name}}</h1>`)
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteUserTemplate(dir, id); err != nil {
		t.Fatalf("没有配套数据时删模板不该报死：%v", err)
	}
}

// TestListTemplatesFlagsCompanionData 列表里配套数据只决定那一行的 HasData，不占一行。
func TestListTemplatesFlagsCompanionData(t *testing.T) {
	dir := t.TempDir()
	// 出厂那 9 套现在是**库根盘上的真文件**（2026-10-24 改址），列盘的读口看不见 embed 里那一份，
	// 所以夹具必须先释放——「内置项数＝9」这一条量的其实是释放有没有落进 libraryDir。
	if _, err := ReleaseBuiltinTemplates(dir); err != nil {
		t.Fatalf("释放出厂模板失败：%v", err)
	}
	withData, err := SaveUserTemplate(dir, "带数据", `<h1>{{.Basic.Name}}</h1>`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveUserTemplate(dir, "没数据", `<h1>{{.Basic.Title}}</h1>`); err != nil {
		t.Fatal(err)
	}
	if err := SaveUserData(dir, withData, []byte(userDataJSON)); err != nil {
		t.Fatal(err)
	}
	list := ListTemplates(dir)
	builtins := 0
	byID := map[string]TemplateMeta{}
	for _, m := range list {
		if m.Builtin {
			builtins++
			// 内置那 9 套在这一趟是 false——因为它们只有 .html、没人给它们配过 .json。
			// 判据看的是盘上那一份在不在，不是「它是不是内置」（真有人给 classic 配一份数据，
			// 这一条就该跟着变红，届时要改的是用例而不是产品里的 if）。
			if m.HasData {
				t.Errorf("内置模板 %s 不该带 HasData", m.ID)
			}
			continue
		}
		byID[m.ID] = m
	}
	if builtins != len(BuiltinIDs()) {
		t.Fatalf("内置项数应为 %d，实际 %d", len(BuiltinIDs()), builtins)
	}
	if len(byID) != 2 {
		t.Fatalf("用户上传应只有 2 行（.json 不占一行），实际 %d：%v", len(byID), byID)
	}
	if !byID["带数据"].HasData {
		t.Error("有配套数据那一行应标 HasData")
	}
	if byID["没数据"].HasData {
		t.Error("没存过配套数据那一行不该标 HasData")
	}
}
