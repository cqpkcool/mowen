package impl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// renderResumeCtx 一枚指向临时数据根的工具上下文。
//
// 模板库的落点由 ConfigService.RootDir() 解出来（与真进程同一个出处），而 2026-10-24 改址之后
// 出厂那 9 份就住在 <数据根>/template/ 里——没有数据根就没有库，
// 旧的 services.Of(dir)（config 为 nil）在这一路连一份模板都读不出来。
func renderResumeCtx(t *testing.T) (string, *services.ToolContext) {
	t.Helper()
	dir := t.TempDir()
	return dir, services.OfConfig(dir, cfg.CreateFromArgs([]string{"--rootDir", dir}))
}

// sampleResumeJSON 一份覆盖所有模板引用字段的简历数据（字段名照 magic-resume 的 ResumeData，全小写）。
//
// 用来证明：① 小写 JSON 键能被 struct 的 json tag 正确映射到大写模板引用（{{.Basic.Name}} 等）；
// ② 9 套模板每一套都能把这份数据渲染成不含 <no value> 的合法 HTML；③ CustomData 这种
// 「标题→条目数组」的 map 也能正确展开。
const sampleResumeJSON = `{
  "basic": {"name": "张三", "title": "后端工程师", "email": "zhangsan@example.com", "phone": "13800000000", "location": "上海", "githubUseName": "zhangsan"},
  "experience": [{"company": "某科技公司", "position": "高级工程师", "date": "2018/07 - 2023/12", "details": "负责核心交易链路"}],
  "projects": [{"name": "调度平台", "role": "负责人", "date": "2020/01 - 2021/06", "description": "自研任务调度", "link": "https://example.com"}],
  "skillContent": "Go / Kubernetes / 分布式系统",
  "selfEvaluationContent": "喜欢把复杂问题拆成小步落地。",
  "customData": {"荣誉奖项": [{"title": "最佳员工", "subtitle": "公司级", "dateRange": "2021", "description": "年度评选"}]}
}`

// TestRenderResumeAllTemplates 9 套内置模板逐一渲染样例数据，断言：
//  1. ResumeTemplateIDs 真的有 9 套（名单列得出来只是第一步）；
//  2. 每套都能 Execute 成功（模板语法错光看名单照样过、只有真 Execute 才暴露）；
//  3. 产物 HTML 含 @page A4、含姓名，且不含 Go 模板的 `<no value>`（缺字段的静默失败信号）。
func TestRenderResumeAllTemplates(t *testing.T) {
	ids := ResumeTemplateIDs()
	if len(ids) != 9 {
		t.Fatalf("内置模板应有 9 套，实际 %d：%v", len(ids), ids)
	}
	dir, ctx := renderResumeCtx(t)

	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			args := jsonx.NewObject().
				Put("template", id).
				Put("data", sampleResumeJSON).
				Put("out", "resume-"+id+".html")
			out, err := NewRenderResumeTool().Execute(args, ctx)
			if err != nil {
				t.Fatalf("模板 %s 执行报错：%v", id, err)
			}
			if strings.HasPrefix(out, "渲染失败") {
				t.Fatalf("模板 %s 渲染失败：%s", id, out)
			}
			var res map[string]any
			if e := json.Unmarshal([]byte(out), &res); e != nil {
				t.Fatalf("模板 %s 回执不是合法 JSON：%v（%s）", id, e, out)
			}
			if res["written"] != true || res["format"] != "html" {
				t.Fatalf("模板 %s 回执字段异常：%s", id, out)
			}
			htmlPath := filepath.Join(dir, "resume-"+id+".html")
			b, e := os.ReadFile(htmlPath)
			if e != nil {
				t.Fatalf("模板 %s 产出文件读不到：%v", id, e)
			}
			html := string(b)
			for _, want := range []string{"张三", "@page", "工作经历"} {
				if !strings.Contains(html, want) {
					t.Errorf("模板 %s 产物缺 %q（数据没有渲染进去？）", id, want)
				}
			}
			if strings.Contains(html, "<no value>") {
				t.Errorf("模板 %s 产物含 Go 模板的 <no value>：有字段没被渲染出来", id)
			}
			if !strings.Contains(html, "最佳员工") {
				t.Errorf("模板 %s 产物没有展开 customData（荣誉奖项）", id)
			}
		})
	}
}

// TestRenderResumeInlineVsFileData 同一份数据，既支持内联 JSON、也支持读 resume.json 文件，
// 两路产物一致；并验证默认模板（省略 template）也能渲染。
func TestRenderResumeInlineVsFileData(t *testing.T) {
	dir, ctx := renderResumeCtx(t)

	// 内联：省略 template（默认 classic）。
	inline := jsonx.NewObject().Put("data", sampleResumeJSON).Put("out", "inline.html")
	if out, err := NewRenderResumeTool().Execute(inline, ctx); err != nil || strings.HasPrefix(out, "渲染失败") {
		t.Fatalf("内联渲染失败：err=%v out=%s", err, out)
	}

	// 文件：先写 resume.json，再传路径。
	if e := os.WriteFile(filepath.Join(dir, "resume.json"), []byte(sampleResumeJSON), 0o644); e != nil {
		t.Fatal(e)
	}
	fileArgs := jsonx.NewObject().Put("template", "modern").Put("data", "resume.json").Put("out", "file.html")
	if out, err := NewRenderResumeTool().Execute(fileArgs, ctx); err != nil || strings.HasPrefix(out, "渲染失败") {
		t.Fatalf("文件渲染失败：err=%v out=%s", err, out)
	}

	inlineHTML, _ := os.ReadFile(filepath.Join(dir, "inline.html"))
	fileHTML, _ := os.ReadFile(filepath.Join(dir, "file.html"))
	// 同一份数据，只是模板不同（classic vs modern），都应含姓名，且都不含 <no value>。
	for name, b := range map[string][]byte{"inline": inlineHTML, "file": fileHTML} {
		s := string(b)
		if !strings.Contains(s, "张三") {
			t.Errorf("%s 产物没有姓名：模板没吃到数据？", name)
		}
		if strings.Contains(s, "<no value>") {
			t.Errorf("%s 产物含 <no value>", name)
		}
	}
}
