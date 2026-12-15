package handler

// 上传「各种形状的模板文件」这一整批的语料判据（2026-10-25，通用文档模板助手）。
//
// 这一本盯的不是「上传能不能跑通」——那一半由 loop_handler_resume_template_test.go 的 24 条用例量着
// （整理落盘的是模板不是原文、失败什么都不留、配套数据同生共死）。这一本量的是**形状的多样性**：
// range 列表、with/if 条件、define 子模板、双变量 map 绑定、中文嵌套键、**中文顶层栏目名**、BOM/CRLF、
// 文件名里带路径与 Windows 保留名、以及「模板引用了数据里没写的那一栏」——
// 每一枚都要过四关才算数：
//   1. 盘上落的那一份字节对不对（template 档必须是上传原文，convert/repair 档必须是整理出来的那一份）；
//   2. schema 读口报的 roots/skeleton 是不是这份模板**自己声明**的那个形状（不是出厂那 10 枚栏目）；
//   3. 拿落盘那对（模板 + 配套数据）渲一次，页面里要看得见数据里的内容，且不许出现「map[]」这类容器字面量；
//   4. 同一份数据走 Word/PPT 那条链路，正文里看得见什么、丢了什么（见 rtDocGateT）。
//
// 第 3 关走的是 render.RenderBytes——它与面板预览、渲染并导出那一枚节点吃的是同一只手，
// 所以这里红了就是「选中那份模板打开是白纸/乱码」，不是测试自己造的假形状。
//
// 第 4 关（rtDocGateT）量的是 Word/PPT 那一半。2026-10-25 批次 4 换尺之前，八枚里只有 1 枚今天真能出文档，
// 其余 7 枚连文档正文都拿不到（旧尺把数据判死、Markdown 又只认简历字段）；那一档账面就是这一批的验收清单。
// 换尺之后两条链路吃同一把通用尺、同一份扶正后的字节，**八枚全部点名「页面看得见的内容必须进文档正文」**——
// 这一格本身就是那条缺口的守门人，往后谁把它改回「先放过」，缺口就静默回来。
//
// 为什么在 handler 这一层跑而不直接在 tplimport 跑：落盘 id 的净化、表单 name 那一格、
// 以及 schema 读口那三格回执都只有真路由才量得到；把语料搬到包内测试就少了这一层。

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/docproc/pptxgen"
	"github.com/mowen/mowen-go/src/internal/template/export"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// rtCorpusEntry 一枚语料条目：上传什么、假模型答什么、盘上该落什么、schema 该报什么、页面该印出什么。
type rtCorpusEntry struct {
	// desc 这一枚在证哪一条形状（子测试名，也是失败时唯一的人话线索）。
	desc string
	// file 上传用的文件名（走 multipart 的 filename，不写就等于用默认那枚）。
	file string
	// uploaded 上传的字节。template 档下这一份就是盘上该落的那一份；
	// convert 档要一份**没有任何 {{}} 引用**的成品文档；repair 档要一份有引用但语法不过的。
	uploaded string
	// answerTpl 假模型交出去的模板。convert/repair 档下盘上落的这一份；
	// template 档下它是**诱饵**——口径 2 要求产品整枚丢弃，所以每条 template 档都给它一枚不同的标记串。
	answerTpl string
	// data 假模型交出去的配套数据（ValidateDocData 收下之后原样落盘，键序可能被扶正）。
	data map[string]any
	// wantMode 回执里该有的档位：template / convert / repair。
	wantMode string
	// wantID 落盘 id（空串＝按文件名推导，由 IIDSanitizing 那一本单独量）。
	wantID string
	// wantRoots schema 该报的顶层栏目键（字典序，逐枚点名）。
	wantRoots []string
	// wantSkeleton schema 该报的那份骨架（逐字比；json.Marshal 的键序是字典序）。
	wantSkeleton string
	// pageMust 渲染出的页面里必须逐字出现的片段（数据里的内容）。
	pageMust []string
	// pageBan 渲染出的页面里**不许**出现的片段（容器字面量这类乱码）。
	pageBan []string
	// docMust 同一份数据走**文档**那条链路（Word 与 PPT 两份正文）里必须出现的片段。
	//
	// 第四关量的是「页面看得见的那些内容，Word/PPT 里看不看得见」。2026-10-25 批次 4 换尺之前
	// 这一格是两档（docMust 一枚、docFatal 七枚），因为文档出口当时吃的是简历那把反射尺
	// （export.Request.Data 是 render.ResumeRenderData，Markdown 那一层的栏目名写死成「工作经历/项目经历」），
	// 于是「页面全对、文档空白」是当时的真实形状。现在两条链路吃同一把通用尺、同一份扶正后的字节，
	// 这一格逐枚点名「数据里写了的必须进文档」——旧那七枚缺口档就此翻成 must，
	// 少一枚都当场红（这一条判据本身是缺口的守门人，别把它改回「先放过」）。
	docMust []string
}

// rtCorpus 那批形状各异的成功语料。
func rtCorpus() []rtCorpusEntry {
	return []rtCorpusEntry{
		{
			desc: "单栏加两枚顶层文本（template 档）",
			file: "单栏简历.html",
			// 上传的这份本身就是模板：落盘的必须是它，模型交的那一份整枚丢弃。
			uploaded:     `<h1>{{.Basic.Name}}</h1><p>{{.SkillContent}}</p>`,
			answerTpl:    `<h1>{{.Basic.Name}}</h1><!--DECOY-MUST-NOT-LAND-->`,
			data:         map[string]any{"basic": map[string]any{"name": "林晚晴"}, "skillContent": "Go、PostgreSQL"},
			wantMode:     "template",
			wantID:       "单栏简历",
			wantRoots:    []string{"basic", "skillContent"},
			wantSkeleton: `{"basic":{"name":""},"skillContent":""}`,
			pageMust:     []string{"林晚晴", "Go、PostgreSQL"},
			pageBan:      []string{"DECOY-MUST-NOT-LAND", "map[]"},
			// 片段取的是「Word 与 PPT 两份正文都必须印出来」的内容本身；标题层级那一处差异
			// （文档里栏目是 ##、片里是 #）由 export 包自己的
			// TestDocMarkdownFollowsTemplateOrder / TestSlideMarkdownSliceCount 管。
			docMust: []string{"林晚晴", "Go、PostgreSQL"},
		},
		{
			desc: "range 列表条目（convert 档：成品文档被整理成模板）",
			file: "季度纪要成品.html",
			uploaded: `<!doctype html><h1>2026 Q3 季度纪要</h1><ul><li>上线两次（2026/07、2026/09）</li></ul>` +
				`<p>由平台自动汇总</p>`,
			answerTpl: `<h1>{{.Title}}</h1><ul>{{range .Items}}<li>{{.Name}}（{{.Date}}）</li>{{end}}</ul>` +
				`<p>{{.Footer}}</p>`,
			data: map[string]any{
				"title":  "2026 Q3 季度纪要",
				"items":  []any{map[string]any{"name": "上线两次", "date": "2026/07、2026/09"}},
				"footer": "由平台自动汇总",
			},
			wantMode:     "convert",
			wantID:       "季度纪要成品",
			wantRoots:    []string{"footer", "items", "title"},
			wantSkeleton: `{"footer":"","items":[{"date":"","name":""}],"title":""}`,
			pageMust:     []string{"2026 Q3 季度纪要", "上线两次", "由平台自动汇总"},
			pageBan:      []string{"map[]"},
			docMust:      []string{"2026 Q3 季度纪要", "上线两次", "由平台自动汇总"},
		},
		{
			desc: "if 条件栏与 with 绑定（形状要跟着走进体里）",
			file: "条件栏.html",
			uploaded: `<h1>{{.Title}}</h1>{{if .Highlight}}<b>{{.Highlight}}</b>{{end}}` +
				`{{with .Meta}}<span>{{.Author}}</span>{{end}}`,
			answerTpl:    `<h1>{{.Title}}</h1><!--DECOY-->`,
			data:         map[string]any{"title": "运维周报", "highlight": "零故障", "meta": map[string]any{"author": "值班组"}},
			wantMode:     "template",
			wantID:       "条件栏",
			wantRoots:    []string{"highlight", "meta", "title"},
			wantSkeleton: `{"highlight":"","meta":{"author":""},"title":""}`,
			pageMust:     []string{"运维周报", "零故障", "值班组"},
			pageBan:      []string{"DECOY", "map[]"},
			docMust:      []string{"运维周报", "零故障", "值班组"},
		},
		{
			desc: "define 子模板 + range 传参（条目字段不许被当成顶层栏目）",
			file: "表格条目.html",
			uploaded: `{{define "row"}}<tr><td>{{.Cell}}</td></tr>{{end}}` +
				`<table>{{range .Rows}}{{template "row" .}}{{end}}</table><caption>{{.Caption}}</caption>`,
			answerTpl:    `<h1>{{.Caption}}</h1><!--DECOY-->`,
			data:         map[string]any{"caption": "预算执行表", "rows": []any{map[string]any{"cell": "研发 120 万"}}},
			wantMode:     "template",
			wantID:       "表格条目",
			wantRoots:    []string{"caption", "rows"},
			wantSkeleton: `{"caption":"","rows":[{"cell":""}]}`,
			pageMust:     []string{"预算执行表", "研发 120 万"},
			pageBan:      []string{"DECOY", "map[]"},
			docMust:      []string{"预算执行表", "研发 120 万"},
		},
		{
			desc: "双变量 range 遍历 map（自定义栏目那一族的形状）",
			file: "自定义栏目.html",
			uploaded: `{{range $k, $v := .CustomData}}<h3>{{$k}}</h3><p>{{$v}}</p>{{end}}` +
				`<h1>{{.Basic.Name}}</h1>`,
			answerTpl:    `<h1>{{.Basic.Name}}</h1><!--DECOY-->`,
			data:         map[string]any{"basic": map[string]any{"name": "周知远"}, "customData": map[string]any{"荣誉奖项": "年度技术奖"}},
			wantMode:     "template",
			wantID:       "自定义栏目",
			wantRoots:    []string{"basic", "customData"},
			wantSkeleton: `{"basic":{"name":""},"customData":{"栏目名":""}}`,
			pageMust:     []string{"周知远", "荣誉奖项", "年度技术奖"},
			pageBan:      []string{"DECOY", "map[]"},
			// 这一枚是八枚里最会骗人的那一个旧形状：抬头那枚姓名**确实**进了 Word（旧尺认得 basic.name），
			// 栏目内容却整段丢掉——「文档出来了、只是少了点东西」比整份空白更难被发现。
			//（旧尺判死它的理由是 customData 的形状：结构体那里是条目数组，这里给的是「栏目名→一段文本」。）
			// 换尺之后那一栏照样进文档，而且**栏目名本身也在**（「荣誉奖项：年度技术奖」一整行）：
			// 只点名内容不点名栏目名的话，把 recordBody 那行改成「只写值」也不会红。
			docMust: []string{"周知远", "荣誉奖项", "年度技术奖"},
		},
		{
			desc: "BOM + CRLF + 中文嵌套键（字节要原样落盘）",
			file: "带BOM的模板.html",
			uploaded: "\xEF\xBB\xBF<html>\r\n<head><style>b{color:#333}</style></head>\r\n" +
				"<body><h1>{{.Basic.姓名}}</h1><p>{{.Basic.联系方式}}</p></body>\r\n</html>\r\n",
			answerTpl:    "<html>\r\n<body>{{.Basic.姓名}}</body>\r\n</html>\r\n",
			data:         map[string]any{"basic": map[string]any{"姓名": "沈明月", "联系方式": "138-0000-0000"}},
			wantMode:     "template",
			wantID:       "带BOM的模板",
			wantRoots:    []string{"basic"},
			wantSkeleton: `{"basic":{"姓名":"","联系方式":""}}`,
			pageMust:     []string{"沈明月", "138-0000-0000", "color:#333"},
			pageBan:      []string{"map[]"},
			// 中文嵌套键在模板侧、schema 侧、页面侧全都通（上面三关都绿）。旧尺在这里断的是文档那一关：
			// 结构体里 basic 只有 ASCII 字段，`姓名` 那一条它读不到，于是文档里连姓名都没有。
			// 换尺之后那两枚中文键的值照旧进正文（这一格量的就是「键的名字不再是白名单」这件事落到了导出层）。
			docMust: []string{"沈明月", "138-0000-0000"},
		},
		{
			desc: "中文顶层栏目名（一份接口文档抽出来的形状）",
			// 这一枚证的是 2026-10-25 那次换尺：栏目名不再从出厂那 10 枚里挑，而是照文档自己的章节抽，
			// 于是「床带数据推入」这种键会真出现在模板引用与配套数据里。旧尺（docKeyRe）把它当不合格键拒掉，
			// 换尺那一条待裁项就此落地——**上一版本批曾在 rejects 里钉住它被拒**，现在钉它被收下。
			file:      "床带接口.html",
			uploaded:  `<h1>{{.文档标题}}</h1><ul>{{range .床带数据推入}}<li>{{.接口地址}}</li>{{end}}</ul>`,
			answerTpl: `<h1>{{.文档标题}}</h1><!--DECOY-CN-TOPKEY-MUST-NOT-LAND-->`,
			data: map[string]any{
				"文档标题":   "智能看护系统开放接口",
				"床带数据推入": []any{map[string]any{"接口地址": "/api/v1/bed/put"}},
			},
			wantMode:     "template",
			wantID:       "床带接口",
			wantRoots:    []string{"床带数据推入", "文档标题"},
			wantSkeleton: `{"床带数据推入":[{"接口地址":""}],"文档标题":""}`,
			pageMust:     []string{"智能看护系统开放接口", "/api/v1/bed/put"},
			pageBan:      []string{"DECOY-CN-TOPKEY-MUST-NOT-LAND", "map[]", "<no value>"},
			docMust:      []string{"智能看护系统开放接口", "/api/v1/bed/put"},
		},
		{
			desc: "整份带内联样式与 emoji 的多栏文档",
			file: "多栏带样式.html",
			uploaded: `<style>.t{font-weight:700}</style><h1 class="t">{{.Title}} 🎯</h1>` +
				`{{range .Sections}}<h2>{{.Heading}}</h2><p>{{.Body}}</p>{{end}}`,
			answerTpl:    `<h1>{{.Title}}</h1><!--DECOY-->`,
			data:         map[string]any{"title": "产品发布说明", "sections": []any{map[string]any{"heading": "新增", "body": "支持九套主题导出"}}},
			wantMode:     "template",
			wantID:       "多栏带样式",
			wantRoots:    []string{"sections", "title"},
			wantSkeleton: `{"sections":[{"body":"","heading":""}],"title":""}`,
			pageMust:     []string{"产品发布说明", "新增", "支持九套主题导出", "font-weight:700"},
			pageBan:      []string{"DECOY", "map[]"},
			docMust:      []string{"产品发布说明", "新增", "支持九套主题导出"},
		},
	}
}

// rtUploadFullT 装配一次上传：一份文件 + 可选的 name 字段 + 可选提示词。
//
// 与 rtUpload 的差别只有 name 那一格（表单里那一格填了就用它当落盘名，是 2026-10-24 加的形状），
// 语料里那几枚「文件名与落盘名不同」的条目必须能填它。
func rtUploadFullT(t *testing.T, env *rtEnv, file [2]string, nameField, prompt string) (int, map[string]any, string) {
	t.Helper()
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	part, err := mw.CreateFormFile(resumeTplField, file[0])
	if err != nil {
		t.Fatalf("装配 multipart 失败: %v", err)
	}
	if _, err := part.Write([]byte(file[1])); err != nil {
		t.Fatalf("写入部件失败: %v", err)
	}
	if nameField != "" {
		if err := mw.WriteField(resumeTplNameField, nameField); err != nil {
			t.Fatalf("写入 name 字段失败: %v", err)
		}
	}
	if prompt != "" {
		if err := mw.WriteField(resumeTplPromptField, prompt); err != nil {
			t.Fatalf("写入提示词字段失败: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/uploads"), body, mw.FormDataContentType())
}

// rtSchemaOf 走真路由读一次这份模板自己声明的形状（面板那一格吃的就是这个读口）。
func rtSchemaOf(t *testing.T, env *rtEnv, id string) (hasShape bool, roots []string, skeleton string) {
	t.Helper()
	code, data, msg := rtReq(t, env, http.MethodGet,
		rtPath(rtWorkerID, "/schema")+"?template="+id, nil, "")
	if code != 200 {
		t.Fatalf("schema code=%d message=%q", code, msg)
	}
	if v, ok := data["hasShape"].(bool); ok {
		hasShape = v
	}
	if arr, ok := data["roots"].([]any); ok {
		for _, it := range arr {
			if s, _ := it.(string); s != "" {
				roots = append(roots, s)
			}
		}
	}
	skeleton, _ = data["skeleton"].(string)
	return hasShape, roots, skeleton
}

// rtLandedPair 读回盘上那一对（模板字节 + 配套数据字节）；任一份读不到都直接判死。
// rtLandedPair 上传落盘的那**两份**文件（2026-10-26 起是这一对）：
// 模板 <id>.html + 数据规则 <id>.schema.json。
// ⚠ 以前第二份是配套数据 <id>.json：那一族随「预览示例不需要，砍掉」整族撤掉，
//    这里跟着改读规则文件——留着旧读法，这条用例就永远在盘上找一份不会再出现的文件。
func rtLandedPair(t *testing.T, env *rtEnv, id string) (tpl []byte, schema []byte) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(rtUserDir(env), id+".html"))
	if err != nil {
		t.Fatalf("盘上没有那份模板（template/%s.html）：%v", id, err)
	}
	d, err := os.ReadFile(filepath.Join(rtUserDir(env), id+".schema.json"))
	if err != nil {
		t.Fatalf("盘上没有那份数据规则（template/%s.schema.json）：%v", id, err)
	}
	// 反向一条：那一族撤掉之后盘上不该再有 <id>.json。
	if _, err := os.Stat(filepath.Join(rtUserDir(env), id+".json")); !os.IsNotExist(err) {
		t.Fatalf("还在落配套数据 template/%s.json：示例数据已整族撤掉", id)
	}
	return b, d
}

// rtPageContains 拿落盘那对渲一次（与预览/渲染并导出同一只手），返回页面文本。
func rtPageContains(t *testing.T, tpl, data []byte, id string) string {
	t.Helper()
	out, err := render.RenderBytes(tpl, id, data)
	if err != nil {
		t.Fatalf("拿落盘那对渲染失败：%v", err)
	}
	return string(out)
}

// rtDocGateT 第四关：同一份落盘数据走**文档**那一条链路（通用尺 → 两条出口的 Markdown）。
//
// 为什么单开一关而不是只看网页：docx/pptx 不吃 HTML，吃的是那份扶正后的配套数据摊成的 Markdown，
// 而画布上的渲染并导出节点挂的也是这同一只手。旧账面在这里分成两档（一枚 docMust、七枚 docFatal），
// 量的正是「页面全对、文档没有内容」那条静默缺口；2026-10-25 批次 4 换尺之后两半同源，
// 这一关就只剩一件事：**数据里写了的、页面上看得见的，Word 与 PPT 两份正文里都必须看得见**。
//
// 这里刻意不另配一把尺：判据用的 `render.ValidateDocData` + `render.DocSchemaOf(...).OrderedRoots`
// 与 template_render.go 那一枚节点逐字同一条（同一只手错在这儿就等于错在节点上），
// 而 export 包自己的那批用例（TestDocMarkdownFollowsTemplateOrder 等）量的是版式与次序，两者不重叠。
func rtDocGateT(t *testing.T, e rtCorpusEntry, landedTpl, landedData []byte) {
	t.Helper()
	rep := render.ValidateDocData(landedData)
	if !rep.OK() {
		t.Errorf("通用尺把该出文档的那一枚判死了，Word/PPT 出不来：%s", rep.FatalsText())
		return
	}
	dd := export.DocData{JSON: rep.JSON, Keys: render.DocSchemaOf(landedTpl).OrderedRoots()}
	if !dd.HasContent() {
		t.Errorf("这一枚的数据里有内容，HasContent 却判成空（两条出口会直接回失败回执）：%s", e.desc)
	}
	doc := export.DocMarkdown(dd, "")
	slide := export.SlideMarkdown(dd, "")
	for _, want := range e.docMust {
		if !strings.Contains(doc, want) {
			t.Errorf("Word 那份正文里没有 %q：%q", want, head(doc, 200))
		}
		if !strings.Contains(slide, want) {
			t.Errorf("PPT 那份正文里没有 %q：%q", want, head(slide, 200))
		}
	}
}

// TestResumeTemplateUploadCorpusShapes 语料逐枚过四关：落盘字节、schema 形状、渲染出的页面、文档那份正文。
func TestResumeTemplateUploadCorpusShapes(t *testing.T) {
	for _, e := range rtCorpus() {
		e := e
		t.Run(e.desc, func(t *testing.T) {
			env := rtSetup(t)
			stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
				return rtAnswerWith(t, req, e.answerTpl, e.data)
			}}
			rtUseLLM(t, env, stub, nil)

			code, data, msg := rtUploadFullT(t, env, [2]string{e.file, e.uploaded}, "", "")
			if code != 200 {
				t.Fatalf("upload code=%d message=%q", code, msg)
			}
			if got, _ := data["mode"].(string); got != e.wantMode {
				t.Errorf("档位=%q，期望 %q（这份上传的形状定错了档）", got, e.wantMode)
			}
			list, _ := data["templates"].([]any)
			if len(list) != 1 {
				t.Fatalf("回执里该有一条模板：%v", data["templates"])
			}
			id := ""
			if m, _ := list[0].(map[string]any); m != nil {
				id, _ = m["id"].(string)
			}
			if e.wantID != "" && id != e.wantID {
				t.Errorf("落盘 id=%q，期望 %q", id, e.wantID)
			}

			// ── 关 1：盘上那一份字节。template 档必须是上传原文，convert/repair 档必须是整理出来的那一份。
			tpl, _ := rtLandedPair(t, env, id)
			wantBytes := e.answerTpl
			if e.wantMode == "template" {
				wantBytes = e.uploaded
			}
			if string(tpl) != wantBytes {
				t.Errorf("盘上落的模板与期望不是同一份（%q…）\n 实际前 120：%q\n 期望前 120：%q",
					e.desc, head(string(tpl), 120), head(wantBytes, 120))
			}

			// ── 关 2：schema 读口报的是这份模板自己声明的形状。
			hasShape, roots, skeleton := rtSchemaOf(t, env, id)
			if !hasShape {
				t.Errorf("这份模板明明有引用，hasShape 却是 false（面板会把它读成渲不出东西的那一份）")
			}
			if got := strings.Join(roots, ","); got != strings.Join(e.wantRoots, ",") {
				t.Errorf("roots=%q，期望 %q", got, strings.Join(e.wantRoots, ","))
			}
			if skeleton != e.wantSkeleton {
				t.Errorf("skeleton=%s，期望 %s", skeleton, e.wantSkeleton)
			}

			// ── 关 3：拿落盘那对真渲一次，数据内容要印得出来，容器字面量不许印出来。
			// 页面用**回包里**那一份数据渲（模型整理出来的那一版）：盘上不再落配套数据，
			// 而「文档里的内容有没有被搬进页面」这件事仍要量——它是这一族唯一的端到端判据。
			rtData, _ := data["data"].(string)
			page := rtPageContains(t, tpl, []byte(rtData), id)
			for _, want := range e.pageMust {
				if !strings.Contains(page, want) {
					t.Errorf("页面里没有 %q（数据落盘了却没印到页面上）：%s", want, head(page, 220))
				}
			}
			for _, ban := range e.pageBan {
				if strings.Contains(page, ban) {
					t.Errorf("页面里出现了 %q：%s", ban, head(page, 220))
				}
			}

			// ── 关 4：Word / PPT 那一半——页面看得见的内容必须照样进文档正文（八枚逐枚点名）。
			rtDocGateT(t, e, tpl, []byte(rtData))
		})
	}
}

// TestResumeTemplateUploadCorpusLandsInsideLibrary 落盘位置不许跟着名字跑：
// 名字里带 ../、名字是 Windows 保留名、名字带非法字符，都必须留在 <数据根>/template/ 那一层里，
// 且**存进去的那一枚还能按同一个 id 读回来**（净化的结果是「读不到」等于面板上一行死记录）。
//
// 两枚「带路径」的用例故意分成一对，因为净化发生在**两处不同的手**上：
//   - 文件名那一枚由 mime/multipart 先取 basename（Go 1.17 起的硬口径，产品代码一个字都不用写）；
//   - name 字段是普通表单字段，没人剥它，`../../` 会一路走到 render.safeUserTemplateID——
//     那一段才是本域真正的防线（逐段洗：`..` 段整枚丢掉，于是名字从「逃逸」变成「库内子目录」）。
//
// 只测其中一枚就会漏掉另一枚：合起来才证明「无论名字从哪个口进来，落点都在库里」。
func TestResumeTemplateUploadCorpusLandsInsideLibrary(t *testing.T) {
	cases := []struct {
		desc      string
		file      string
		nameField string // 面板上那一格「模板名称」（空＝不填，回落到文件名）
		want      string // 落盘 id 必须逐字等于它
		// wantDir 落盘 id 里必须带着这一层目录（净化把逃逸变成了库内子目录）。
		// 库根那一层（<数据根>）不许出现同名目录——由下面那一条盘上检查单独判。
		wantPrefix string
	}{
		{desc: "name 字段里带路径逃逸", file: "我的简历.html", nameField: "../../逃逸/我的简历", want: "逃逸/我的简历"},
		{desc: "文件名里带路径（multipart 先取 basename）", file: "../../逃逸/我的简历.html", want: "我的简历"},
		{desc: "文件名带管道符", file: "a|b.html", want: "ab"},
		{desc: "name 字段是 Windows 保留名", file: "语料.html", nameField: "con", wantPrefix: "tpl-"},
		// 两层扩展名只剥最外面那一层：中间那点属于名字，不是扩展名。
		// 这一条只钉得住**文件名**那一双手（handler 的 resumeTplIDOf 先用 filepath.Ext 剥掉末段，
		// `简历.backup` 送到 render.trimTplExt 手上时已经没有 .html，改它一个字也不会红——实测等价）。
		{desc: "文件名两层扩展名", file: "简历.backup.html", want: "简历.backup"},
		// 下面这一条才钉住**净化**那一双手：name 字段是原样交给 safeUserTemplateID 的，
		// 末段以外的点一律算名字。把 trimTplExt 改成「剥到第一个点」，《简历.html初稿》会落成《简历》，
		// 于是面板上两份不同的改动撞成同一枚 id、后一份静默盖掉前一份（没有回执的那种丢）。
		{desc: "name 字段里 .html 在中间（不是末段扩展名）", file: "语料.html", nameField: "简历.html初稿", want: "简历.html初稿"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.desc, func(t *testing.T) {
			env := rtSetup(t)
			// 这一枚上传的是一份成品文档（无引用）⇒ convert 档，盘上落假模型整理出来的那份。
			stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
				return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
			}}
			rtUseLLM(t, env, stub, nil)
			code, data, msg := rtUploadFullT(t, env, [2]string{c.file, rtPlainDoc}, c.nameField, "")
			if code != 200 {
				t.Fatalf("upload code=%d message=%q", code, msg)
			}
			id := ""
			if list, _ := data["templates"].([]any); len(list) == 1 {
				if m, _ := list[0].(map[string]any); m != nil {
					id, _ = m["id"].(string)
				}
			}
			if c.want != "" && id != c.want {
				t.Errorf("落盘 id=%q，期望逐字 %q", id, c.want)
			}
			if c.wantPrefix != "" && !strings.HasPrefix(id, c.wantPrefix) {
				t.Errorf("落盘 id=%q，期望以 %q 开头", id, c.wantPrefix)
			}
			// 两份都在库里，且库里没有第二处（逃逸成功就是库里多了一份 + 库外多了一份）。
			rtLandedPair(t, env, id)
			if _, err := os.Stat(filepath.Join(env.rootDir, id+".html")); err == nil {
				t.Error("数据根本层落出了一份模板：净化后的路径没被钉在库里")
			}
			// 逃逸的那一层必须被洗成**库内子目录**，而不是库根外面那层同名目录：
			// 库文件在 <数据根>/template/x.html，`../../` 留着的话落点正好抬到 <数据根>——
			// 那才是这条用例的真判据（只看 id 变没变会放过「id 对了、落点却跟着跑」的写法）。
			if _, err := os.Stat(filepath.Join(render.ResumeLibraryBase(env.rootDir), "逃逸")); err == nil {
				t.Error("库根外面多了一层「逃逸」目录：净化后的 id 仍走出了模板库")
			}
			// 读口按同一个 id 读得回来（存了读不到＝面板上一行死记录）。
			if has, _, _ := rtSchemaOf(t, env, id); !has {
				t.Errorf("按落盘 id %q 读不到形状", id)
			}
		})
	}
}

// TestResumeTemplateUploadCorpusRejects 该拒的那几枚：拒得体面（400 + 点名原因），且盘上一个文件都不留。
//
// 这一本原来还钉着「中文顶层键被拒」那一条（证的是旧尺 docKeyRe 的现状，不是裁定）。
// 2026-10-25 换尺那天裁定落地、中文栏目名成为合法键，那一条就跟着移到语料侧
// （rtCorpus 里「中文顶层栏目名」那一枚）——拒的那一份清单只留**至今仍然该拒**的形状。
// 键名字符集的判据本身由 render 包钉着（docdata_test.go 的 TestDocReportTopLevelKeyCharset），
// 因为「点与空格会静默渲成 <no value>」那一半在模板引用不到的地方，只有尺子侧量得到。
func TestResumeTemplateUploadCorpusRejects(t *testing.T) {
	cases := []struct {
		desc     string
		file     string // 上传的文件名（空＝用语料.html，即正常名字）
		uploaded string
		// tpl/data 假模型交的那一份（data 为 nil 表示交的是「只带 template 的那一颗工具」的形状，本批用不上）。
		tpl  string
		data map[string]any
		// wantIn 400 消息里必须出现的片段。
		wantIn string
	}{
		{
			desc:     "整理出来的模板语法不过",
			uploaded: `<!doctype html><h1>纯文本文档</h1><p>一处引用都没有</p>`,
			tpl:      `<h1>{{.Title</h1>`,
			data:     map[string]any{"title": "季度纪要"},
			wantIn:   "整理模板失败",
		},
		{
			desc:     "文档大得超过整理上限",
			uploaded: `<h1>{{.Title}}</h1>` + strings.Repeat("x", 600<<10),
			tpl:      `<h1>{{.Title}}</h1>`,
			data:     map[string]any{"title": "季度纪要"},
			wantIn:   "超过能交给模型整理的上限",
		},
		{
			// Windows 保留设备名写进去不报错、内容却整份丢（送进空设备），所以在准入那一关就判死。
			// 这一条与上面三条不同口：它压根不发模型请求（resumeTplAccept 在 ToHTML 之前），
			// 落在这儿的用例量的就是「拒得早、拒得点名」，而不是「整理链路挑出来了」。
			desc:   "文件名是 Windows 保留设备名",
			file:   "con.html",
			wantIn: "Windows 保留设备名",
		},
	}
	for _, c := range cases {
		c := c
		t.Run(c.desc, func(t *testing.T) {
			env := rtSetup(t)
			stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
				return rtAnswerWith(t, req, c.tpl, c.data)
			}}
			rtUseLLM(t, env, stub, nil)
			file := c.file
			if file == "" {
				file = "语料.html"
			}
			code, _, msg := rtUploadFullT(t, env, [2]string{file, c.uploaded}, "", "")
			if code != http.StatusBadRequest {
				t.Fatalf("该拒的没拒：code=%d message=%q", code, msg)
			}
			if !strings.Contains(msg, c.wantIn) {
				t.Errorf("报错没点名原因（要找 %q）：%q", c.wantIn, msg)
			}
			// 盘上一个文件都不留：只该有内置那 9 份（.html）与内置目录，不该多出用户模板。
			// 目录整枚不存在同样是「不留」——库里那一层要等到第一次真保存才建，
			// 把它读成测试自己的错就会漏掉「失败的那一趟到底写没写」这一格。
			entries, err := os.ReadDir(rtUserDir(env))
			if err != nil {
				if !os.IsNotExist(err) {
					t.Fatalf("读模板库失败: %v", err)
				}
				return
			}
			for _, en := range entries {
				if en.IsDir() {
					continue
				}
				if strings.HasSuffix(en.Name(), ".html") && !rtBuiltinHTML(en.Name()) {
					t.Errorf("失败的那一趟在盘上留了用户模板：%s", en.Name())
				}
			}
		})
	}
}

// TestResumeTemplateUploadCorpusRealOfficeDocuments 上传**真的 Word / 演示文稿**（不是改名成 .docx 的文本）。
//
// 这一格补的是账面上一处成型的空档：路由那一族（tplimport/source_test.go 文件头写明「刻意不碰真
// PDF / 真 docx」）只钉分流与错误映射，handler 那 24 条也只喂 HTML 字节——于是「一份真 .docx 传上来，
// 它的段落到底有没有被读进整理那一趟」这件事**没有任何一处量过**。
// 排版引擎读漏一段是静默的：整理照样出一份合法模板，只是那份模板里没有丢掉的段落，
// 用户看到的是「我传的 Word 里明明有，模板里怎么没有」。
//
// 夹具由**本仓自己的写出侧**现造（docproc 的 docx 写手、pptxgen 的 OOXML 构造），
// 不抄 OOXML 字节：手抄一份只会测到我抄的那一小截。
// 判据分两头：
//   - 读进来的那一头问**模型收到了什么**（假模型记账的那条 user 消息里要逐字见到文档的标题与正文段落），
//     这是「内容有没有走到整理」唯一不留回执的地方，只看回执就量不到；
//   - 落盘的那一头与语料同源：档位、回执 kind、盘上字节、schema 形状、页面内容。
func TestResumeTemplateUploadCorpusRealOfficeDocuments(t *testing.T) {
	cases := []struct {
		desc string
		file string
		// build 用**本仓自己的写出侧**现造一份真文档并交出字节：两条出口是两套实现，共用同一条判据。
		// md 是夹具的**唯一文字出处**（docx 直接吃它，pptx 先按它切两张片）。
		build func(t *testing.T, dir, md string) []byte
		md    string
		// wantKind 回执里该念出的来源档（docx / pptx）。
		wantKind string
		// mustSee 模型那一条 user 消息里必须逐字出现的文档内容（标题 + 正文各一枚）。
		mustSee []string
		// tpl/data 假模型整理出来的那一份（盘上落的就是它）。
		tpl  string
		data map[string]any
		// wantRoots/wantSkeleton 盘上那份模板自己声明的形状。
		wantRoots    []string
		wantSkeleton string
	}{
		{
			desc: "真 Word 文档",
			file: "真Word.docx",
			md:   "# 产品发布说明\n\n正文段落：九套主题导出。\n",
			build: func(t *testing.T, dir, md string) []byte {
				p := docxIn(t, dir, "夹具.docx", md)
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatalf("读回自己造的 docx 失败: %v", err)
				}
				return b
			},
			wantKind:     "docx",
			mustSee:      []string{"产品发布说明", "正文段落：九套主题导出。"},
			tpl:          `<h1>{{.Title}}</h1><p>{{.Body}}</p>`,
			data:         map[string]any{"title": "产品发布说明", "body": "正文段落：九套主题导出。"},
			wantRoots:    []string{"body", "title"},
			wantSkeleton: `{"body":"","title":""}`,
		},
		{
			desc: "真演示文稿",
			file: "真演示.pptx",
			md:   "# 封面\n\n一行说明\n\n---\n\n# 要点\n\n支持九套主题导出\n",
			build: func(t *testing.T, dir, md string) []byte {
				p := filepath.Join(dir, "夹具.pptx")
				slides := pptxgen.ParseMarkdown(md)
				if len(slides) != 2 {
					t.Fatalf("夹具就该是两张片，实际 %d（判据要跟着改）", len(slides))
				}
				if err := pptxgen.Build(p, slides, "语料夹具", pptxgen.Theme{}); err != nil {
					t.Fatalf("造 pptx 夹具失败: %v", err)
				}
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatalf("读回自己造的 pptx 失败: %v", err)
				}
				return b
			},
			wantKind:     "pptx",
			mustSee:      []string{"封面", "支持九套主题导出"},
			tpl:          `<h1>{{.Head}}</h1><p>{{.Point}}</p>`,
			data:         map[string]any{"head": "封面", "point": "支持九套主题导出"},
			wantRoots:    []string{"head", "point"},
			wantSkeleton: `{"head":"","point":""}`,
		},
	}
	for _, c := range cases {
		c := c
		t.Run(c.desc, func(t *testing.T) {
			// 夹具自证：要查的那几段文字必须真的在 md 里。否则「问模型收到了什么」会退化成
			// 「查一句夹具里根本没有的话」——读漏了也照样绿（与语料那一族同一条退化闸）。
			for _, want := range c.mustSee {
				if !strings.Contains(c.md, want) {
					t.Fatalf("夹具退化：mustSee 里的 %q 不在造的文档文字里", want)
				}
			}
			env := rtSetup(t)
			stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
				return rtAnswerWith(t, req, c.tpl, c.data)
			}}
			rtUseLLM(t, env, stub, nil)

			raw := c.build(t, t.TempDir(), c.md)
			code, data, msg := rtUploadFullT(t, env, [2]string{c.file, string(raw)}, "", "")
			if code != 200 {
				t.Fatalf("upload code=%d message=%q", code, msg)
			}
			if got, _ := data["kind"].(string); got != c.wantKind {
				t.Errorf("回执 kind=%q，期望 %q（这份文档没被认成它自己的格式）", got, c.wantKind)
			}
			if got, _ := data["mode"].(string); got != "convert" {
				t.Errorf("档位=%q，真文档里没有 {{}} 引用，该走 convert", got)
			}
			// 读进来的那一头：文档正文必须出现在模型收到的那条消息里。
			saw := rtModelSaw(stub.reqs)
			for _, want := range c.mustSee {
				if !strings.Contains(saw, want) {
					t.Errorf("模型没收到文档里的 %q（排版引擎读漏了，或整份读成了乱码）：%s", want, head(saw, 300))
				}
			}
			// 落盘的那一头与语料同源。
			list, _ := data["templates"].([]any)
			m, _ := list[0].(map[string]any)
			id, _ := m["id"].(string)
			tpl, _ := rtLandedPair(t, env, id)
			if string(tpl) != c.tpl {
				t.Errorf("盘上落的模板不是整理出来的那一份：%q", head(string(tpl), 120))
			}
			hasShape, roots, skeleton := rtSchemaOf(t, env, id)
			if !hasShape || strings.Join(roots, ",") != strings.Join(c.wantRoots, ",") || skeleton != c.wantSkeleton {
				t.Errorf("schema 报的形状不对：hasShape=%v roots=%v skeleton=%s（期望 %v / %s）",
					hasShape, roots, skeleton, c.wantRoots, c.wantSkeleton)
			}
			// 页面用**回包里**那一份数据渲（模型整理出来的那一版）：盘上不再落配套数据，
			// 而「文档里的内容有没有被搬进页面」这件事仍要量——它是这一族唯一的端到端判据。
			rtData, _ := data["data"].(string)
			page := rtPageContains(t, tpl, []byte(rtData), id)
			for _, want := range c.mustSee {
				if !strings.Contains(page, want) {
					t.Errorf("页面里没有文档带过来的 %q：%s", want, head(page, 200))
				}
			}
		})
	}
}

// rtModelSaw 把模型收到的所有消息拼成一串（问「这一趟整理到底看见了什么」的唯一入口）。
//
// 只看回执量不到「排版引擎读漏一段」：回执里那位 kind 照旧是 docx、mode 照旧是 convert，
// 而模型收到的是半份文档。这一段就是那条静默的显形处。
func rtModelSaw(reqs []*clientmodel.ChatRequest) string {
	var b strings.Builder
	for _, r := range reqs {
		for _, m := range r.Messages {
			b.WriteString(m.Content)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// rtBuiltinHTML 这一枚文件名是不是内置那 9 套之一（内置层与用户模板同在库里，判「有没有留脏文件」要先跳过它）。
func rtBuiltinHTML(name string) bool {
	id := strings.TrimSuffix(name, ".html")
	return render.IsBuiltin(id)
}

// head 截前 n 个字节用于报错回显（整份模板贴进账面会把日志淹没）。
func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// TestResumeTemplateUploadCorpusSchemaIsTemplateOwn 面板那格的取值域来自这份模板**自己**的键，
// 不是出厂那 10 枚栏目：一枚与出厂清单毫无交集的模板（title/items/footer）要能原样列出它自己的三个键。
//
// 这一条单独立着是因为它是泛化要消灭的那件事的形状：按出厂清单分流的实现会把用户模板的栏目名
// 整批读成「表外」，于是画布上那一格填了、看起来生效、实际没人执行。
func TestResumeTemplateUploadCorpusSchemaIsTemplateOwn(t *testing.T) {
	env := rtSetup(t)
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req,
			`<h1>{{.Title}}</h1>{{range .Items}}<p>{{.Name}}</p>{{end}}<p>{{.Footer}}</p>`,
			map[string]any{"title": "双周报", "items": []any{map[string]any{"name": "交付三单"}}, "footer": "自动汇总"})
	}}
	rtUseLLM(t, env, stub, nil)
	code, data, msg := rtUploadFullT(t, env, [2]string{"双周报.html", rtPlainDoc}, "", "")
	if code != 200 {
		t.Fatalf("upload code=%d message=%q", code, msg)
	}
	list, _ := data["templates"].([]any)
	m, _ := list[0].(map[string]any)
	id, _ := m["id"].(string)
	_, roots, _ := rtSchemaOf(t, env, id)
	// 前置自证：这三个键里至少一枚**不在**出厂清单里，否则这一格量不出两把尺的差别（夹具退化了要当场说）。
	inBuiltin := 0
	for _, r := range roots {
		for _, s := range render.BuiltinSections() {
			if s == r {
				inBuiltin++
			}
		}
	}
	if inBuiltin == len(roots) {
		t.Fatalf("夹具退化：这份模板的顶层键全在出厂清单里，这一格量不出差别（roots=%v）", roots)
	}
	if strings.Join(roots, ",") != "footer,items,title" {
		t.Errorf("roots=%v，期望这份模板自己的那三栏", roots)
	}
}

// TestResumeTemplateUploadCorpusDataIsNormalizedOnDisk 落盘的那份配套数据是**扶正后的字节**：
// 数字与布尔被收成文本要留原文（长身份证那一类不许被 float64 削尾），键序与嵌套不许把内容弄丢。
func TestResumeTemplateUploadCorpusDataIsNormalized(t *testing.T) {
	env := rtSetup(t)
	longID := "110101199501019876"
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, `<p>{{.Id}}</p><p>{{.Count}}</p>`,
			map[string]any{"id": longID, "count": 3})
	}}
	rtUseLLM(t, env, stub, nil)
	code, data, msg := rtUploadFullT(t, env, [2]string{"长数字.html", `<p>{{.Id}}</p><p>{{.Count}}</p>`}, "", "")
	if code != 200 {
		t.Fatalf("upload code=%d message=%q", code, msg)
	}
	landed, _ := data["data"].(string)
	var back map[string]any
	if err := json.Unmarshal([]byte(landed), &back); err != nil {
		t.Fatalf("整理出来的数据不是合法 JSON：%v（%s）", err, landed)
	}
	if got, _ := back["id"].(string); got != longID {
		t.Errorf("长数字被改写了：id=%v（期望逐字 %s）", back["id"], longID)
	}
	if got := rtCountField(back["count"]); got != "3" {
		t.Errorf("数字没被收成文本：%v", back["count"])
	}
}

// rtCountField 落盘数据里那一枚「数字被折叠成文本」的取值（string 才算，json.Number 也算没归一）。
func rtCountField(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
