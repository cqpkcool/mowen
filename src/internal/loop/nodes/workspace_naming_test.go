package nodes

// workspace_naming_test.go：落盘名里那枚 `{点分路径}` 的几手段（找占位、取值收段、回落链、替换、账面次序）。
//
// 2026-10-25 批次 3 泛化：命名占位符从「只有姓名那一条」换成「数据里的任意点分路径」；
// 同日用户裁定**旧的单段别名 `{name}` 整枚摘掉**——只有逐字写出的路径生效。
// 2026-10-26 用户裁定：取不到**不再判死**，改为沿五级回落链取名（模型起的 `__fileStem__` 打头），
// 出厂那三格就此换成 `{__fileStem__}`。
// 这一族判据钉的是五件事，改命名那一手前先读：
//   1. 取不到不许静默落成字面量，也不许落空段名（空名会让两份交付互相覆盖）——必须出声并回落。
//   2. 逐枚出错而不是第一枚就收工：一次只报一栏等于把三轮烧成三轮。
//   3. 账面次序必须确定：map 遍历随机，同一轮两次跑出不同字序的账等于没记。
//   4. 补扩展名时占位符里的点不算后缀（见 withExtension）——逐字路径天生带点。
//   5. 保留键 `__fileStem__` 只服务命名：落盘与递下游前必须整键摘掉（交付数据里不许夹带元数据）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// TestArtifactNamePathsEnumeratesPlaceholders 占位路径的收集：按出现次序、去重、逐字解路径（无别名）。
func TestArtifactNamePathsEnumeratesPlaceholders(t *testing.T) {
	got := artifactNamePaths("{title}/{year}-{title}.json", "{title}-tpl.html")
	if strings.Join(got, ",") != "title,year" {
		t.Errorf("占位路径没按出现次序去重：%q", strings.Join(got, ","))
	}
	// 逐字路径就是数据里的键路径，收集那侧不许替人改名。
	if got := artifactNamePaths("{basic.name}/{basic.name}.json"); strings.Join(got, ",") != "basic.name" {
		t.Errorf("{basic.name} 没被逐字收进来：%q", strings.Join(got, ","))
	}
	// 2026-10-25 用户裁定：`{name}` **不再是** basic.name 的别名，它按字面读作「顶层有个键 name」。
	// 这一条钉的是别名真的摘掉了：只要收集那侧还特判 name，存量画布就会静默继续按姓名分目录，
	// 而面板上写的字面量与节点实际取的那条路径对不上——那正是泛化要消灭的「看起来是配置」。
	if got := artifactNamePaths("{name}/{name}.json"); strings.Join(got, ",") != "name" {
		t.Errorf("{name} 仍被当成 basic.name 的别名（解成了 %q）：单段别名已整枚摘掉，它只许读作顶层键 name", strings.Join(got, ","))
	}
	// 没有占位符时返回空——通用文档模板压根不需要从数据里取任何值，这是泛化后的常态而不是异常。
	if got := artifactNamePaths("resume.json", "resume-template.html"); len(got) != 0 {
		t.Errorf("没有占位符却要求取名字段：%q", strings.Join(got, ","))
	}
	// 非 ASCII、数字开头、空括号都不认：这一格填的键名要与数据闸门那侧（docdata.go 的 docKeyRe）同一把尺，
	// 一边认一边不认就会长出「面板填了、节点取不到、还不报错」的静默。
	for _, bad := range []string{"{我的栏目}", "{9x}.json", "{}", "{a.b.}", "{a.1b}", "{ basic.name }"} {
		if got := artifactNamePaths(bad); len(got) != 0 {
			t.Errorf("%q 不该被认成占位路径，实际收进 %q", bad, strings.Join(got, ","))
		}
	}
}

// TestExpandArtifactPaths 替换：逐枚换、其余字节不动、没取到的那枚原样留着。
func TestExpandArtifactPaths(t *testing.T) {
	segs := map[string]string{"title": "季度纪要", "basic.name": "张三"}
	if got := expandArtifactPaths("{title}/{title}-2026.json", segs); got != "季度纪要/季度纪要-2026.json" {
		t.Errorf("同一枚占位符两次出现没都换上：%q", got)
	}
	// 替换这一手同样没有别名：段名表里只有 basic.name 时，`{name}.json` 必须原样留着（不许换成张三）。
	if got := expandArtifactPaths("{name}.json", segs); got != "{name}.json" {
		t.Errorf("{name} 被当成 basic.name 的别名换掉了：%q", got)
	}
	if got := expandArtifactPaths("{basic.name}.json", segs); got != "张三.json" {
		t.Errorf("{basic.name} 没换上：%q", got)
	}
	// 占位符之外的字形一个字节都不动（大小写、后缀都不替人改）。
	if got := expandArtifactPaths("My-{title}.JSON", segs); got != "My-季度纪要.JSON" {
		t.Errorf("替换动了别的东西：%q", got)
	}
	// 未匹配的那枚**原样留着**：走到落盘这一步说明取值那手已全绿，这里静默换空串只会
	// 得到一个谁也没报死的怪名字；留原样反倒让人一眼看出配置与数据对不上。
	if got := expandArtifactPaths("{missing}/{title}.json", segs); got != "{missing}/季度纪要.json" {
		t.Errorf("未匹配的占位符没原样留着：%q", got)
	}
	// 段名表为空（这一轮压根不取名）时名字必须逐字不变。
	if got := expandArtifactPaths("resume.json", nil); got != "resume.json" {
		t.Errorf("没有段名表时名字被改了：%q", got)
	}
}

// TestArtifactNameSegsReportsEveryPath 逐枚取值：取不到的每一枚都要出一条说明（进 note，不进 fatals），
// 且回落值是**一次算定、所有取不到的路径共用**的那一段。
//
// 2026-10-26 用户裁定：命名取不到不再判死，改为沿回落链取名。这一条就此钉三件事：
// ① 取到的那枚照旧按逐字路径收进段名表（不许被回落值盖掉）；
// ② 取不到的每一枚各出一条说明、点名自己那条路径（一次只报一栏等于把三轮烧成三轮）；
// ③ 回落链的第一级是模型起的 `__fileStem__`，它同时填进所有取不到的路径
//
//	（`{a}/{a}.json` 那两枚占位符必须解成同一个名字，否则目录段与文件主干会分家）。
func TestArtifactNameSegsReportsEveryPath(t *testing.T) {
	rep := render.ValidateDocData([]byte(`{"__fileStem__":"季度纪要","title":"","company":"某司","basic":{"name":"待填写"}}`))
	paths := artifactNamePaths("{title}/{company}.json", "{basic.name}-tpl.html")
	segs, issues, level := artifactNameSegs(paths, artifactStemSources{
		AIStem: artifactStemOf(rep), DataAt: rep.StringAt, FirstLeaf: rep.FirstStringLeaf,
	})
	if segs["company"] != "某司" {
		t.Errorf("取到的那枚被回落值盖掉了：%q（全表 %+v）", segs["company"], segs)
	}
	if len(issues) != 2 {
		t.Fatalf("空 title 与占位 basic.name 该各出一条说明，实际 %d 条：%+v", len(issues), issues)
	}
	if level != nameSourceAI {
		t.Errorf("生效的那一级该是模型主干，实际 %q", level)
	}
	for _, p := range []string{"title", "basic.name"} {
		if segs[p] != "季度纪要" {
			t.Errorf("取不到的 %s 没回落到模型起的主干：%q", p, segs[p])
		}
	}
	// 没有占位路径时三段都空：调用方据此跳过整手取名，而不是拿一份空表去替换。
	if s, i, l := artifactNameSegs(nil, artifactStemSources{DataAt: rep.StringAt}); s != nil || i != nil || l != nameSourceNone {
		t.Errorf("paths 为空时该返回空表、空说明与 none，实际 %v / %v / %q", s, i, l)
	}
}

// TestArtifactNameSegsFallbackLadder 回落链那五级的次序逐枚点名（2026-10-26 用户裁定的形状本体）：
// 模型主干 → 占位路径的值 → 上传文档名 → 数据里第一个非空文本 → 时间戳，
// 每一级都要过一遍空值与占位字那把尺（不合格就继续往下走，不许落「待填写」这种目录）。
func TestArtifactNameSegsFallbackLadder(t *testing.T) {
	paths := artifactNamePaths("{basic.name}/{basic.name}.json")
	run := func(src artifactStemSources) (string, string) {
		segs, issues, level := artifactNameSegs(paths, src)
		if len(issues) == 0 {
			return segs["basic.name"], nameSourcePath
		}
		return segs["basic.name"], level
	}
	// ① 路径本身取到 ⇒ 逐字用它，模型起的名不许抢（这一格填了就是要那一栏）。
	segs, level := run(artifactStemSources{
		AIStem: "模型的主干", DataAt: render.ValidateDocData([]byte(`{"basic":{"name":"张三"}}`)).StringAt,
	})
	if level != nameSourcePath || segs != "张三" {
		t.Errorf("路径取到时该用路径的值，实际 %q / %q", segs, level)
	}
	// ①b 出厂那一格填的是保留键本身：数据里那一条路径取到了值，账面却必须记「模型取名」——
	// 记成「path」会让人以为数据里有一条真栏目叫这个名字，而它只服务命名、落盘前整键被摘。
	stemPaths := artifactNamePaths("{__fileStem__}/{__fileStem__}.json")
	if s2, i2, l2 := artifactNameSegs(stemPaths, artifactStemSources{
		AIStem: "季度纪要", DataAt: render.ValidateDocData([]byte(`{"__fileStem__":"季度纪要"}`)).StringAt,
	}); len(i2) != 0 || l2 != nameSourceAI || s2["__fileStem__"] != "季度纪要" {
		t.Errorf("保留键命中时该记模型取名，实际 level=%q seg=%q issues=%d", l2, s2["__fileStem__"], len(i2))
	}
	// ② 路径取不到、有模型主干 ⇒ 用主干。
	segs, level = run(artifactStemSources{AIStem: "宋哈娜", DataAt: render.ValidateDocData([]byte(`{}`)).StringAt})
	if level != nameSourceAI || segs != "宋哈娜" {
		t.Errorf("第二级该落到模型主干，实际 %q / %q", segs, level)
	}
	// ③ 没有主干 ⇒ 扫任务原文里那个上传文档名（去扩展名）。
	segs, level = run(artifactStemSources{
		Texts:  []string{"请按 床带数据推入-终稿.docx 整理"},
		DataAt: render.ValidateDocData([]byte(`{}`)).StringAt,
	})
	if level != nameSourceUpload || segs != "床带数据推入-终稿" {
		t.Errorf("第三级该用上传文档名，实际 %q / %q", segs, level)
	}
	// ④ 也没有文件名 ⇒ 数据里第一个非空文本（中文键也算，这一手不吃占位符那把 ASCII 尺）。
	segs, level = run(artifactStemSources{
		DataAt: render.ValidateDocData([]byte(`{"姓名":"李四"}`)).StringAt, FirstLeaf: func() string { return "李四" },
	})
	if level != nameSourceLeaf || segs != "李四" {
		t.Errorf("第四级该用第一个非空文本，实际 %q / %q", segs, level)
	}
	// ⑤ 全空 ⇒ 时间戳兜底，且**永远不返回空段名**（空段名会让两份交付叠在同一文件名上）。
	segs, level = run(artifactStemSources{DataAt: render.ValidateDocData([]byte(`{}`)).StringAt})
	if level != nameSourceStamp || segs == "" {
		t.Errorf("最后一级该是时间戳兜底，实际 %q / %q", segs, level)
	}
	// 占位字不许当名字：模型主干写成「待填写」时必须继续往下回落（2026-10-22 那条裁定在链上每一级都成立）。
	segs, level = run(artifactStemSources{
		AIStem: "待填写", Texts: []string{"旧简历.docx 为准"},
		DataAt: render.ValidateDocData([]byte(`{}`)).StringAt,
	})
	if level != nameSourceUpload || segs != "旧简历" {
		t.Errorf("占位主干没被跳过：实际 %q / %q", segs, level)
	}
}

// TestSegsInPathOrderIsDeterministic 账面那串 `路径=段名` 按占位路径出现次序，取不到的不出现。
func TestSegsInPathOrderIsDeterministic(t *testing.T) {
	paths := []string{"title", "year", "basic.name"}
	segs := map[string]string{"basic.name": "张三", "year": "2026", "title": "纪要"}
	if got := strings.Join(segsInPathOrder(paths, segs), "、"); got != "{title}=纪要、{year}=2026、{basic.name}=张三" {
		t.Errorf("次序没定死：%q", got)
	}
	// 缺的那枚不许留成空的（账面写 `{x}=` 会被读成「取到的是空串」）。
	if got := strings.Join(segsInPathOrder([]string{"nope", "year"}, segs), "、"); got != "{year}=2026" {
		t.Errorf("段名表里没有的路径不该出现：%q", got)
	}
}

// TestWithExtensionIgnoresDotsInsidePlaceholders 补后缀那把尺只看**花括号之外**的点。
//
// `{basic.name}` 与 `{__fileStem__}` 这类字面里自带点或不带后缀：判「有没有扩展名」时
// 不先把占位符整截摘掉，出厂那一型就永远补不上后缀，
// 于是盘上躺着一份没有 .html/.json 的交付件而回执每一步都是绿的。
// 摘掉的是**任意**一对花括号（连内容不合法的那对也算），因为占位符里的点从来不是后缀分隔符。
func TestWithExtensionIgnoresDotsInsidePlaceholders(t *testing.T) {
	cases := []struct{ name, want string }{
		{"{basic.name}", "{basic.name}.json"},
		{"{basic.name}/{basic.name}", "{basic.name}/{basic.name}.json"},
		{"{basic.name}/纪要", "{basic.name}/纪要.json"},
		{"{basic.name}/a.json", "{basic.name}/a.json"},
		{"{basic.name}.json", "{basic.name}.json"},
		{"{__fileStem__}/{__fileStem__}", "{__fileStem__}/{__fileStem__}.json"},
		{"resume", "resume.json"},
		{"resume.txt", "resume.txt"},
		{"{my.栏目 名}", "{my.栏目 名}.json"},
	}
	for _, c := range cases {
		if got := withExtension(c.name, ".json"); got != c.want {
			t.Errorf("withExtension(%q) = %q，期望 %q", c.name, got, c.want)
		}
	}
}

// TestArtifactFileStemKeyIsAPlaceholder 保留键那一枚占位符必须真的被认成占位路径。
//
// 出厂那三格整个押在 `{__fileStem__}` 上：双下划线开头落在 `[A-Za-z_]` 这一支里，
// 但这一条从没被量过——把正则收紧成「首字符只许字母」会让出厂形状静默退化成
// 一份叫 `{__fileStem__}.json` 的字面文件（配置填了、没人读，正是泛化要消灭的那个东西）。
func TestArtifactFileStemKeyIsAPlaceholder(t *testing.T) {
	if got := artifactNamePaths("{" + artifactFileStemKey + "}/{" + artifactFileStemKey + "}.json"); len(got) != 1 || got[0] != artifactFileStemKey {
		t.Fatalf("保留键没被逐字认成占位路径：%q", strings.Join(got, ","))
	}
	rep := render.ValidateDocData([]byte(`{"` + artifactFileStemKey + `":"宋哈娜","title":"纪要"}`))
	if got := artifactStemOf(rep); got != "宋哈娜" {
		t.Errorf("artifactStemOf 取到 %q，期望 宋哈娜", got)
	}
	// 没写这一枚时答空串（空串＝这一级不生效，链条继续往下走），而不是报错。
	if got := artifactStemOf(render.ValidateDocData([]byte(`{"title":"纪要"}`))); got != "" {
		t.Errorf("数据里没有保留键时该答空串，实际 %q", got)
	}
}

// TestRemoveArtifactStemKey 落盘前整键摘掉：交付数据里不许夹带命名用的元数据。
//
// 三种「不该动」的形状逐枚钉：键本来不在（原样返回，别把一次正常落盘判死）、
// 顶层不是对象（那是闸门的事，这里不改写）、不是合法 JSON（同上）。
// 摘键这一手必须留着其余字节：那份数据同时是 docx/pptx 的正文来源，削错一栏就是少一段。
func TestRemoveArtifactStemKey(t *testing.T) {
	got := string(removeArtifactStemKey([]byte(`{"__fileStem__":"宋哈娜","title":"纪要","items":[{"name":"上线两次"}]}`)))
	if strings.Contains(got, artifactFileStemKey) {
		t.Errorf("保留键没被摘掉：%s", got)
	}
	for _, want := range []string{"纪要", "上线两次"} {
		if !strings.Contains(got, want) {
			t.Errorf("摘键时把别的内容削掉了（缺 %q）：%s", want, got)
		}
	}
	for _, keep := range []string{`{"title":"纪要"}`, `[1,2]`, `not json`, ``} {
		if out := string(removeArtifactStemKey([]byte(keep))); out != keep {
			t.Errorf("不该动的形状被动了：%q → %q", keep, out)
		}
	}
}

// TestNameSidecarRoundTrip 命名边车：约束节点落的那一枚 .name.txt 要能被下游逐字读回。
//
// 这是两枚节点之间唯一的共享实物（数据里那枚保留键已在落盘前摘掉），
// 读不回＝下游自己走回落链＝四种交付与上游那份数据分家到两个目录里。
// 「取最后一条」也要钉：回炉重跑时上一轮的旧边车还在清单里，按第一枚读就会串名。
func TestNameSidecarRoundTrip(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeModelConstraint, `{}`)
	dataAbs, err := writeWorkspaceFileRel(dir, "宋哈娜/宋哈娜.json", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeNameSidecar(ctx, dataAbs, "宋哈娜"); err != nil {
		t.Fatalf("边车没落下去：%v", err)
	}
	if got := lastNameSidecarStem(ctx.ArtifactsVal()); got != "宋哈娜" {
		t.Errorf("读回 %q，期望 宋哈娜", got)
	}
	// 边车与数据同目录（下游拿它当「这一轮落在哪一层」的抓手）。
	if want := filepath.Join(dir, "宋哈娜", "宋哈娜.name.txt"); !strings.HasSuffix(lastNameSidecarPathOf(ctx), want) {
		t.Errorf("边车没落在数据旁边：%q", lastNameSidecarPathOf(ctx))
	}
	// 后落的赢：清单里同时有上一轮与这一轮的两枚边车时，读最后那一条。
	older := filepath.Join(dir, "上一轮.name.txt")
	if err := os.WriteFile(older, []byte("上一轮"), 0o644); err != nil {
		t.Fatal(err)
	}
	paths := append([]string{"上一轮.name.txt"}, ctx.ArtifactsVal()...)
	if got := lastNameSidecarStem(paths); got != "宋哈娜" {
		t.Errorf("没取最后一条边车：%q", got)
	}
	// 读不到/空文件一律答空串（下游自然往回落链下一级走），不许 panic。
	for _, p := range [][]string{nil, {"不存在的.name.txt"}, {}} {
		if got := lastNameSidecarStem(p); got != "" {
			t.Errorf("该答空串，实际 %q", got)
		}
	}
}

// lastNameSidecarPathOf 本轮落下的那枚边车绝对路径（清单里唯一以 .name.txt 结尾的一条）。
func lastNameSidecarPathOf(ctx *NodeContext) string {
	for _, p := range ctx.ArtifactsVal() {
		if strings.HasSuffix(p, nameSidecarSuffix) {
			return p
		}
	}
	return ""
}
