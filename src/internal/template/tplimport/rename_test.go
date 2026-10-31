// rename_test.go：改名层与起名那一趟的判据。
//
// 七把尺各盯一件会静默坏掉的事：
//  1. 改完名还能不能渲染出**同一份文字**（往返判据）——承重的那一条：只改模板不改数据、
//     或替换串了台，渲染结果会缺一栏，而模板打开看着是好的。
//  2. 清单上没点名的位置必须**原样留着**（漏改只得到难看的名字，得不到空栏目）。
//  3. 不合法的输入逐条点名，且报死时**一个字节都不改**（原子性）。
//  4. 循环位改名要把模板上的 {{range .famN}} 与数据里那个数组键一起换，条目一起换。
//  5. 起名那一趟只认工具参数：编造路径重问、漏改不判死、一直编造就报死且不落字节。
//  6. 探针（RenameProbe）只回清单不动原件——重问那一趟不能把那份 Plan 改花。
//  7. 候选清单有字节上限，且「因过长没列出去几条」必须如实报数。

package tplimport

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// machineTokens Plan 上出现过的所有机器名（候选路径的最后一段 + 循环位路径本身）。
//
// ⚠ 必须在**改名之前**取：LoopCands 是从数据现推的，改完名再取就成了「栏fam1」那种新名字，
// 判据会一边报「还留着机器名」一边其实什么都没漏。
func machineTokens(pl *Plan) []string {
	var out []string
	seen := map[string]struct{}{}
	add := func(path string) {
		tail := path[strings.LastIndexByte(path, '.')+1:]
		// 只数机器名：改名之后再取一遍这份清单，取到的是新名字，判据会假报「还留着机器名」。
		if !isMachineName(tail) {
			return
		}
		if _, ok := seen[tail]; ok {
			return
		}
		seen[tail] = struct{}{}
		out = append(out, tail)
	}
	for _, c := range pl.Cands {
		add(c.Path)
	}
	for _, c := range pl.LoopCands() {
		add(c.Path)
	}
	return out
}

// allNamesOf 把候选全表照原样拼成「每条都改」的映射：名字由路径唯一决定，可复跑对照。
func allNamesOf(pl *Plan) map[string]string {
	out := map[string]string{}
	for _, c := range append(append([]Candidate{}, pl.LoopCands()...), pl.Cands...) {
		out[c.Path] = "栏" + strings.ReplaceAll(c.Path, ".", "_")
	}
	return out
}

// TestRenameKeepsRoundTripFidelity 全部改名之后，渲染出来的文字必须与原文逐字相同。
func TestRenameKeepsRoundTripFidelity(t *testing.T) {
	doc := qualityDoc()
	before := plainText(t, doc)
	pl, err := Templatize(doc)
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	mapping := allNamesOf(pl)
	if len(mapping) == 0 {
		t.Fatal("夹具没有产出候选，这条判据是空转")
	}
	if bad := pl.RenameProbe(mapping); len(bad) > 0 {
		t.Fatalf("候选清单上的路径本该全部能改，RenameProbe 却报：%s", strings.Join(bad, "；"))
	}
	if err := pl.Rename(mapping); err != nil {
		t.Fatalf("Rename 失败：%v", err)
	}
	for _, tail := range machineTokens(pl) {
		if refsOf(pl.Template, tail) > 0 {
			t.Errorf("模板上还留着机器名 %s：清单说全改了，替换却没做到", tail)
		}
	}
	dataJSON, err := json.Marshal(pl.Data)
	if err != nil {
		t.Fatalf("序列化改名后的数据失败：%v", err)
	}
	out, err := render.RenderBytes([]byte(pl.Template), "renamed", dataJSON)
	if err != nil {
		t.Fatalf("改名后的模板渲染不过：%v", err)
	}
	if got := plainText(t, string(out)); got != before {
		t.Errorf("改名后往返不符：原文 %d 字、渲染 %d 字（改名把数据键与模板对断了）", len(before), len(got))
	}
}

// TestRenameKeepsUnnamedPositions 只点一条名：其余位置照旧渲染得出来。
func TestRenameKeepsUnnamedPositions(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	if len(pl.Cands) < 2 {
		t.Fatalf("夹具只给了 %d 条候选，这条判据量不出「漏改」", len(pl.Cands))
	}
	keep := pl.Cands[1].Path[strings.LastIndexByte(pl.Cands[1].Path, '.')+1:]
	if err := pl.Rename(map[string]string{pl.Cands[0].Path: "标题"}); err != nil {
		t.Fatalf("改名失败：%v", err)
	}
	if refsOf(pl.Template, keep) == 0 {
		t.Errorf("没点名的 %s 上的占位符不见了：改名动到了别人的位置", keep)
	}
	b, err := json.Marshal(pl.Data)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	if _, err := render.RenderBytes([]byte(pl.Template), "unnamed", b); err != nil {
		t.Errorf("漏改之后渲染不过：%v", err)
	}
}

// TestRenameRejectsBadPaths 四种不合法输入逐条点名，且报死时字节没动。
func TestRenameRejectsBadPaths(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	tpl0, data0 := pl.Template, mustJSON(t, pl.Data)
	first := pl.Cands[0].Path
	cases := []struct {
		name, path, to, want string
	}{
		{"编造的路径", "fam9.f9", "标题", "走不通"},
		{"撞机器名的新名字", first, "f7", "保留"},
		{"含空格的字段名", first, "参数 名称", "不能含"},
		{"空的字段名", first, "   ", "空的"},
	}
	for _, tc := range cases {
		bad := pl.RenameProbe(map[string]string{tc.path: tc.to})
		if len(bad) == 0 {
			t.Errorf("%s：本该报死却全过了", tc.name)
			continue
		}
		if !strings.Contains(strings.Join(bad, "；"), tc.want) {
			t.Errorf("%s：报错没有点名「%s」，实际=%s", tc.name, tc.want, strings.Join(bad, "；"))
		}
		if err := pl.Rename(map[string]string{tc.path: tc.to}); err == nil {
			t.Errorf("%s：Rename 没有返回错误", tc.name)
		}
		if pl.Template != tpl0 || mustJSON(t, pl.Data) != data0 {
			t.Errorf("%s：报死了却已经改过字节（原子性破）", tc.name)
		}
	}
}

// TestRenameLoopKeys 循环位改名：模板上的 range 与数据里那个数组键一起换，每个条目一起换。
func TestRenameLoopKeys(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	loops := pl.LoopCands()
	if len(loops) == 0 {
		t.Fatal("夹具里没有循环位可改，这条判据是空转")
	}
	l0 := loops[0]
	tail := l0.Path[strings.LastIndexByte(l0.Path, '.')+1:]
	if err := pl.Rename(map[string]string{l0.Path: "章节"}); err != nil {
		t.Fatalf("循环位改名失败：%v", err)
	}
	if refsOf(pl.Template, tail) > 0 {
		t.Errorf("模板上还有 {{range .%s}}：循环位改名没落到字节上", tail)
	}
	items, ok := pl.Data["章节"].([]any)
	if !ok || len(items) != l0.Instances {
		t.Fatalf("数据里 章节 不是 %d 条数组：%T", l0.Instances, pl.Data["章节"])
	}
	if _, ok := pl.Data[tail]; ok {
		t.Errorf("数据里还留着 %s：模板与数据改到两份上了", tail)
	}
	// 数组换名之后，条目里的字段仍按「没点名就保持机器名」那条口径留着（改名不是改结构）。
	// 这一格钉的是「父键改了、子键被整批带走」：如果 renameData 只换了顶层键而把条目另存在旧键上，
	// 这里就取不到那几条。
	fieldTails := map[string]struct{}{}
	for _, c := range pl.Cands {
		// 只取**直接子键**（fam1.f3 那种一段路径）：f3/f4 在夹具里住在嵌套的表行数组里，
		// 不是这一条记录的直接键，拿它们要求条目顶层有键是判据写错，不是实现的错。
		if strings.Count(c.Path, ".") == 1 && strings.HasPrefix(c.Path, tail+".") {
			fieldTails[c.Path[strings.LastIndexByte(c.Path, '.')+1:]] = struct{}{}
		}
	}
	if len(fieldTails) == 0 {
		t.Skip("这份夹具的这一族里没有字段候选")
	}
	for i, it := range items {
		m, isMap := it.(map[string]any)
		if !isMap {
			t.Fatalf("第 %d 条不是对象：%T", i, it)
		}
		for f := range fieldTails {
			if _, ok := m[f]; !ok {
				t.Errorf("第 %d 条里取不到 %s：换了循环名之后条目没跟着走", i, f)
			}
		}
	}
}

// TestNameVarsRenamesAndKeepsStructure 起名那一趟：编造路径重问、漏改不判死、映射能直接改上。
func TestNameVarsRenamesAndKeepsStructure(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	fields, loops := pl.Cands, pl.LoopCands()
	if len(fields) == 0 {
		t.Fatal("夹具没有字段候选，这本判据就成了空转")
	}
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		rawToolResp(toolNameVars, `{"names":{"fam9.f9":"编的"}}`, "stop"),
		rawToolResp(toolNameVars, `{"names":{"`+fields[0].Path+`":"标题"}}`, "stop"),
	}}
	res, err := NameVars(cli, NameVarsRequest{
		Fields: fields, Loops: loops, Model: "stub", Probe: pl.RenameProbe,
	})
	if err != nil {
		t.Fatalf("起名失败：%v", err)
	}
	if res.Attempts != 2 {
		t.Errorf("烧了 %d 轮：编造路径那一轮没有被重问", res.Attempts)
	}
	if len(res.Mapping) != 1 || res.Mapping[fields[0].Path] != "标题" {
		t.Fatalf("映射不是那一条起好的名：%v", res.Mapping)
	}
	if want := len(fields) + len(loops) - 1; res.Unnamed != want {
		t.Errorf("Unnamed=%d，该是 %d（漏改要如实报数，不许装作全改了）", res.Unnamed, want)
	}
	if err := pl.Rename(res.Mapping); err != nil {
		t.Fatalf("过了判据的映射却改不动：%v", err)
	}
	if n := strings.Count(pl.Template, "{{range "); n != strings.Count(pl.Template, "{{end}}") {
		t.Errorf("改名把循环改坏了：range %d 对 end %d", n, strings.Count(pl.Template, "{{end}}"))
	}
}

// TestNameVarsRefusesBadNameViaProbe 本地判据必须接进起名那一趟：合规矩但改不上的名字当场重问。
//
// 盯的分叉：NameVars 里 req.Probe 那一步。parseNameMapping 只认两道（值是字符串、路径在清单上），
// 「这个名字改不改得上这份模板」住在 rename.go。不接探针时，一张带空格的名字会一路走到落盘那一步
// 才炸，用户看到的是一句没有出处的报错，而模型本来一次就能改对。
func TestNameVarsRefusesBadNameViaProbe(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	fields := pl.Cands
	if len(fields) == 0 {
		t.Fatal("夹具没有字段候选，这条判据是空转")
	}
	path := fields[0].Path
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		rawToolResp(toolNameVars, `{"names":{"`+path+`":"参数 名称"}}`, "stop"),
		rawToolResp(toolNameVars, `{"names":{"`+path+`":"参数名称"}}`, "stop"),
	}}
	res, err := NameVars(cli, NameVarsRequest{
		Fields: fields, Loops: pl.LoopCands(), Model: "stub", Probe: pl.RenameProbe,
	})
	if err != nil {
		t.Fatalf("起名失败：%v", err)
	}
	if res.Attempts != 2 {
		t.Errorf("只跑了 %d 轮：带空格的名字没有被本地判据驳回（探针没接上？）", res.Attempts)
	}
	if res.Mapping[path] != "参数名称" {
		t.Errorf("最终映射不是改好的那一份：%v", res.Mapping)
	}
}

// TestNameVarsFailsWhenNeverNaming 剧本一直编造路径 ⇒ 跑满轮数报死，且模板字节没动。
func TestNameVarsFailsWhenNeverNaming(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	tpl0 := pl.Template
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		rawToolResp(toolNameVars, `{"names":{"fam9.f9":"编的"}}`, "stop"),
		rawToolResp(toolNameVars, `{"names":{"fam8.f8":"还是编的"}}`, "stop"),
		rawToolResp(toolNameVars, `{"names":{"fam7.f7":"仍旧编的"}}`, "stop"),
	}}
	_, err = NameVars(cli, NameVarsRequest{Fields: pl.Cands, Loops: pl.LoopCands(), Model: "stub", Probe: pl.RenameProbe})
	if err == nil {
		t.Fatal("一直编造路径却没报错")
	}
	if !strings.Contains(err.Error(), "不是清单上的任何一位") {
		t.Errorf("报错没点名那条编造的路径：%v", err)
	}
	if pl.Template != tpl0 {
		t.Error("起名失败那一趟动过模板字节")
	}
}

// TestNameVarsNoToolKeepsLoop 模型只吐正文不调工具：重问到调工具为止，产出仍然只有那张表。
func TestNameVarsNoToolKeepsLoop(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	cli := &stubChat{replies: []clientmodel.ChatResponse{
		{Content: "我觉得这份模板应该重写一遍", FinishReason: "stop"},
		rawToolResp(toolNameVars, `{"names":{"`+pl.Cands[0].Path+`":"标题"}}`, "stop"),
	}}
	res, err := NameVars(cli, NameVarsRequest{Fields: pl.Cands, Loops: pl.LoopCands(), Model: "stub", Probe: pl.RenameProbe})
	if err != nil {
		t.Fatalf("起名失败：%v", err)
	}
	if res.Attempts != 2 {
		t.Errorf("烧了 %d 轮：那段正文不该算产出", res.Attempts)
	}
}

// mustJSON 把数据序列化成一个字符串，用来比对「报死时字节没动」。
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	return string(b)
}

// TestRenameProbeLeavesPlanAlone 探针只回清单、不动原件：探过一遍之后正式改名必须照样成立。
//
// 盯的分叉：RenameProbe 里那份 JSON clone。直接把 pl.Data 交给 renameWith 时，
// 「模型这一轮的表全合法」那一趟就会真的把数据键换掉，随后 handler 里正式那一次 Rename
// 会报「在这份数据上走不通」——整条上传链路白跑一趟，而探针自己一声不响。
func TestRenameProbeLeavesPlanAlone(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	tpl0, data0 := pl.Template, mustJSON(t, pl.Data)
	mapping := allNamesOf(pl)
	if bad := pl.RenameProbe(mapping); len(bad) > 0 {
		t.Fatalf("候选全表本该能改，探针却报：%s", strings.Join(bad, "；"))
	}
	if pl.Template != tpl0 || mustJSON(t, pl.Data) != data0 {
		t.Errorf("RenameProbe 已经把原件改花了（探针应当一个字节都不落）")
	}
	if err := pl.Rename(mapping); err != nil {
		t.Fatalf("探过一遍之后正式改名失败：%v", err)
	}
}

// TestCandidateListByteCeiling 候选清单进提示词有字节上限，且「没列出去几条」如实报。
//
// 盯的分叉：emitCandidate 那一闸。一份 142 字段的文档把整张表塞进提示词会胀到模型吃不下去
// （上限 24KB 是按实测取的）；砍了却不报数，用户会以为模型看过了全部，
// 而那些位置就永远留着机器名。
func TestCandidateListByteCeiling(t *testing.T) {
	const total = 600
	fields := make([]Candidate, 0, total)
	for i := 0; i < total; i++ {
		fields = append(fields, Candidate{
			Path: "fam1.f" + strconv.Itoa(i+1), Kind: "cell",
			Text: strings.Repeat("样", 40), Why: strings.Repeat("差分证据", 30),
		})
	}
	list, listed, omitted := candidateList(fields, nil)
	if listed == 0 {
		t.Fatal("一条都没列出去：字节闸把清单砍空了，起名那一趟只能拿到一张空表")
	}
	if len(list) > candsMaxBytes {
		t.Errorf("清单 %d 字节，超过上限 %d", len(list), candsMaxBytes)
	}
	if omitted != total-listed {
		t.Errorf("未列条数 %d 与列出的 %d 条对不上（共 %d 条）", omitted, listed, total)
	}
	if !strings.HasPrefix(list, "字段 fam1.f1｜cell｜") {
		t.Errorf("清单那一行的形状变了：%s", clipRunes(list, 120))
	}
}
