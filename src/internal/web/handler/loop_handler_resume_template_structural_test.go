package handler

// loop_handler_resume_template_structural_test.go：走「本地结构合成」那一支的**端到端**围栏——
// 本仓写出侧现造的真 .docx → 真上传路由 → 盘上那两份文件。
//
// 为什么单开一本（2026-10-26）：结构层那几本判据全在 tplimport 包内跑（吃的是 HTML 字节），
// 而路由这一头此前**没有任何一条**用例走到 `case pl != nil && pl.Applied` 那一支——
// 语料那八枚喂的是 HTML；真文档那一枚喂的是一份只有一章的 Word，合不出族、走的还是老路。
// 于是「用户传上一份多章 Word，面板上到底拿没拿到带 {{range}} 的模板」这件事没人量过，
// 而那一支正是唯一把回执写成 structural=true 的地方。
//
// 四格各挡一种失败形状：
//  1. 没开视觉输入的 Word 照样传得动（2026-10-26 改判：回落排版引擎直出，回执如实点名没走视觉）；
//  2. 落盘那份模板里真有一枚 range，schema 里对应那一栏是 array；
//  3. 字段枚数不随章节数长：三章与六章各传一次，模板引用的栏目数与循环数**逐字相同**
//     ——这一格才是用户那句「不要全量模板化」在路由上的形状（被否掉的旧形状是几百枚槽位、零个循环）；
//  4. 模板字节没过模型的手：那一趟只交一张 {路径: 名字} 的表（这里交空表＝全保持机器名，
//     照样出一份能用的模板），交回的字节远小于盘上那份模板。

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// rtNamesWith 按「起名那一趟」的形状答一条工具调用：只交 names 那一格。
//
// 刻意照请求里下发的工具名答（与 rtAnswerWith 同一条口径）：工具名漂了这条用例当场红，
// 而不是拿着「交整份模板」那颗工具的清单答了一份映射、把两趟混成一趟。
func rtNamesWith(t *testing.T, req *clientmodel.ChatRequest, names map[string]string) *clientmodel.ChatResponse {
	t.Helper()
	args, err := json.Marshal(map[string]any{"names": names})
	if err != nil {
		t.Fatal(err)
	}
	return &clientmodel.ChatResponse{
		FinishReason: "stop",
		ToolCalls: []clientmodel.ToolCall{{
			ID: "call_names", Type: "function", Name: rtToolName(t, req), Arguments: string(args),
		}},
	}
}

// rtChapterDoc 造一份 n 章的同版式 Markdown（给 docxIn 写真 Word 用）。
//
// 每章的形状逐字相同：一枚同级标题 + 一句「各章不同」的正文 + 一句「各章全等」的固定说明 +
// 一张两行数据表。前两件是这条路上最小能证明「同版式章节折循环、固定文案留字面量」的形状：
// 少了那句全等的，差分证据没处显形；少了那张表，行级循环没人量。
func rtChapterDoc(n int) string {
	var b strings.Builder
	b.WriteString("# 设备技术说明\n\n本文档由平台自动汇总。\n\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "## 第%d章 小节\n\n第%d章的可变正文，内容与别章不同。\n\n"+
			"本章固定说明：所有尺寸单位均为毫米。\n\n"+
			"| 名称 | 类型 |\n| --- | --- |\n| 第%d项 | int |\n| 第%d乙 | string |\n\n",
			i, i, i, i)
	}
	return b.String()
}

// rtRealDocx 用本仓自己的写出侧现造一份真 .docx 并交出字节（与语料那一本同一只手）。
func rtRealDocx(t *testing.T, md string) []byte {
	t.Helper()
	p := docxIn(t, t.TempDir(), "夹具.docx", md)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读回自己造的 docx 失败：%v", err)
	}
	return raw
}

// rtRefRe 模板里引用到的栏目名（{{.f3}} 与 {{range .fam1}} 两种写法）。
var rtRefRe = regexp.MustCompile(`\{\{(?:range |with )?\.([A-Za-z0-9_]+)\}\}`)

// rtTemplateRefs 模板引用到的栏目名集合（判「字段数随不随条目长」的那把尺）。
func rtTemplateRefs(tpl string) map[string]bool {
	seen := map[string]bool{}
	for _, m := range rtRefRe.FindAllStringSubmatch(tpl, -1) {
		seen[m[1]] = true
	}
	return seen
}

// TestResumeTemplateUploadStructuralDocx 真多章 Word → 上传路由 → 盘上一对文件。
//
// 一次跑三章与六章两版夹具，就是为了把「条目在长栏目」那种旧病钉死：
// 同一份文档多三章，模板上引用的栏目数与循环数必须纹丝不动。
func TestResumeTemplateUploadStructuralDocx(t *testing.T) {
	fixed := "本章固定说明：所有尺寸单位均为毫米。"

	upload := func(t *testing.T, chapters int) (*rtEnv, map[string]any, []byte, []byte, int, string) {
		t.Helper()
		env := rtSetup(t)
		var argsBytes int
		stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
			resp := rtNamesWith(t, req, map[string]string{})
			argsBytes += len(resp.ToolCalls[0].Arguments)
			return resp
		}}
		rtUseLLM(t, env, stub, nil)
		code, data, msg := rtUploadFullT(t, env, [2]string{"多章说明.docx", string(rtRealDocx(t, rtChapterDoc(chapters)))}, "", "")
		if code != 200 {
			t.Fatalf("真 Word 上传 code=%d message=%q（这一趟根本不需要视觉模型）", code, msg)
		}
		list, _ := data["templates"].([]any)
		if len(list) != 1 {
			t.Fatalf("落盘回执里的模板数是 %d，该是一枚", len(list))
		}
		m, _ := list[0].(map[string]any)
		id, _ := m["id"].(string)
		tpl, schema := rtLandedPair(t, env, id)
		// 起名那一趟只被叫一次（三章/六章都一样：模型只交一张表，与条目数无关）。
		if n := len(stub.reqs); n != 1 {
			t.Errorf("模型被叫了 %d 次，结构合成这一支该是 1 次（起名那一趟）", n)
		}
		return env, data, tpl, schema, argsBytes, id
	}

	env3, data3, tpl3, schema3, args3, id3 := upload(t, 3)

	// ① 没开视觉输入的 Word 传得动，且回执点名「没走视觉」。
	if got, _ := data3["kind"].(string); got != "docx" {
		t.Errorf("kind=%q，这份真 Word 没被认成它自己的格式", got)
	}
	if got, _ := data3["structural"].(bool); !got {
		t.Errorf("structural=false：三章同版式的 Word 没走本地合成那一支（回执 modeDesc=%v）", data3["modeDesc"])
	}
	if desc, _ := data3["kindDesc"].(string); !strings.Contains(desc, "未开视觉输入") {
		t.Errorf("kindDesc 没点名这一趟没走视觉：%q", desc)
	}
	if got, _ := data3["mode"].(string); got != "convert" {
		t.Errorf("档位=%q，原文里没有 {{}} 引用，该是 convert", got)
	}

	// ② 盘上那份模板真有一枚章节循环，range 与 end 成对；schema 里那一栏是 array。
	if !strings.Contains(string(tpl3), "{{range .fam1}}") {
		t.Errorf("模板里没有章节级循环（三章同版式没折成 range）：\n%s", head(string(tpl3), 600))
	}
	if n := strings.Count(string(tpl3), "{{range "); n != strings.Count(string(tpl3), "{{end}}") {
		t.Errorf("range=%d 与 end=%d 不成对：落盘的模板语法坏了", n, strings.Count(string(tpl3), "{{end}}"))
	}
	if !strings.Contains(string(schema3), `"type":"array"`) && !strings.Contains(string(schema3), `"type": "array"`) {
		t.Errorf("数据规则里没有 array 那一栏（循环在 schema 上没形状）：\n%s", head(string(schema3), 400))
	}

	// ③ 固定文案留成字面量、只出现一次；各章不同的正文不许留在模板里（那是字段）。
	if n := strings.Count(string(tpl3), fixed); n != 1 {
		t.Errorf("那句全等的固定说明在模板里出现 %d 次（该留一枚字面量，多次＝没折循环、0 次＝被挖成数据）", n)
	}
	if strings.Contains(string(tpl3), "第1章的可变正文") {
		t.Error("第一章的可变正文留在了模板字面量里：差分证据没把它挖成字段")
	}

	// ④ 栏目与循环的枚数不随章节数长：再加三章，两处计数必须逐字相同。
	_, data6, tpl6, _, args6, _ := upload(t, 6)
	refs3, refs6 := rtTemplateRefs(string(tpl3)), rtTemplateRefs(string(tpl6))
	if len(refs3) == 0 {
		t.Fatalf("夹具退化：三章那份模板没引用任何栏目，比较枚数就成了空转")
	}
	if len(refs6) != len(refs3) {
		t.Errorf("多三章后栏目枚数从 %d 涨到 %d：条目还在长栏目，循环没起作用（%v vs %v）",
			len(refs3), len(refs6), sortedKeys(refs3), sortedKeys(refs6))
	}
	if n3, n6 := strings.Count(string(tpl3), "{{range "), strings.Count(string(tpl6), "{{range "); n3 != n6 {
		t.Errorf("循环枚数从 %d 涨到 %d：章节数在长循环，同一族没并成一枚 range", n3, n6)
	}
	if list, _ := data6["refs"].([]any); len(list) == 0 {
		t.Error("六章那趟的回执里 refs 是空的：面板拿不到这份模板自己的栏目清单")
	}

	// ⑤ 模板字节没过模型的手：模型只交了一张 names 表（这里交的是空表），字节数远小于盘上那份模板。
	if args3 > len(tpl3)/4 || args6 > len(tpl6)/4 {
		t.Errorf("模型交回的字节（%d/%d）与盘上模板（%d/%d 字节）不成比例：模板像是模型抄出来的",
			args3, args6, len(tpl3), len(tpl6))
	}
	// 空映射也算成功：全保持机器名，模板照样能用（面板上难看一点，但一份都不缺）。
	for _, name := range []string{"fam1"} {
		if !strings.Contains(string(tpl3), "{{."+name+"}}") && !strings.Contains(string(tpl3), "{{range ."+name+"}}") {
			t.Errorf("落盘模板里没有机器名 %q 的落点：那份空映射被吞了？", name)
		}
	}
	// 读口按同一个 id 读得回来（存了读不到＝面板上一行死记录），且报的是这份模板自己的栏目。
	hasShape, roots, _ := rtSchemaOf(t, env3, id3)
	if !hasShape || len(roots) == 0 {
		t.Errorf("schema 读口按同一个 id 读不出形状：hasShape=%v roots=%v", hasShape, roots)
	}
	// 读口报的顶层栏目必须是这份模板**自己**引用到的那些（多一枚少一枚都是两处不同源）。
	for _, r := range roots {
		if !refs3[r] {
			t.Errorf("schema 报了 %q，模板里却没有这一栏的引用", r)
		}
	}
	// 落盘那份模板必须能被渲染那一趟解析（面板预览吃的就是它）：语法坏了这里当场红。
	if _, err := render.ParseTemplate(tpl3, id3); err != nil {
		t.Errorf("落盘的模板解析不过：%v", err)
	}
}

// sortedKeys 集合的键按字典序摊开（只在报错里用，为了两次失败能逐字比对）。
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
