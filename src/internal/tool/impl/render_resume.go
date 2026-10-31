package impl

import (
	"fmt"
	"os"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/template/render"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// render_resume 是「简历模板助手」画布的核心出口：把 LLM 产出的 resume.json
// 用一份**纯 HTML + Go 模板语法**的模板渲染成单文件可打印的 resume.html。
//
// 它解决的是旧版 resume-doc 画布「模型手写 HTML 不可控」的短板：HTML 由工程侧
// 预先写好（9 套主题，样式内联、@page A4、零外链），模型只负责把结构化数据喂进来，
// 渲染结果必然是一份排版稳定、离线可打印的简历，而不是每次都重新拼一版可能白页的 HTML。
//
// 模板字段契约对齐参考项目 magic-resume 的 ResumeData：一个字母都不许改（见
// templates_resume.go 里 resumeTplDraftPrompt 的字段字典），否则下一格读出来的就是
// 另一个结构，且不报错。模板字节与渲染逻辑统一收在 internal/template/render 包，
// 本工具只负责「取模板 + 取数据 + 调渲染 + 落盘」，不再各自 embed 一份。

// ResumeTemplateIDs 已内置的简历模板 id 清单（供外部/测试核对，避免硬编码漂移）。
func ResumeTemplateIDs() []string { return render.BuiltinIDs() }

type renderResumeTool struct{ *services.BaseTool }

// NewRenderResumeTool 把 resume.json 渲染成一份主题化的纯 HTML 简历。
//
// 三参数：
//   - template：模板 id（见 ResumeTemplateIDs，默认 classic）或一份 .html 模板文件路径；
//   - data：resume.json 的文件路径，或直接贴进来的 resume.json 内联 JSON；
//   - out：输出 HTML 路径（省略时落在工作目录的 resume.html）。
func NewRenderResumeTool() *renderResumeTool {
	return &renderResumeTool{BaseTool: services.NewBaseTool("render_resume",
		"把 resume.json 渲染成一份主题化的、单文件可打印的纯 HTML 简历（.html）。"+
			"这一枚工具是「简历模板助手」画布的核心出口：HTML 由工程侧预先写好（9 套主题，样式内联、"+
			"@page A4、零外链，离线打开不会白页），模型只负责把结构化数据喂进来——"+
			"它**不手写 HTML**，于是每次渲染出来的排版都稳定、可控，而不是重新拼一版可能白页的页面。"+
			"template 选一套主题（默认 classic）："+strings.Join(render.BuiltinIDs(), " / ")+
			"，也可以传一份自己的 .html 模板文件路径（模板里用 Go 的 html/template 语法引用数据，"+
			"例如 {{.Basic.Name}} / {{range .Experience}}…{{end}}）。"+
			"data 是 resume.json 的路径，或整段贴进来的 resume.json 内联 JSON；"+
			"字段字典照 magic-resume 的 ResumeData（basic/experience/projects/customData/"+
			"skillContent/selfEvaluationContent 等），一个字母都不要改。out 是输出 HTML 路径（省略＝工作目录的 resume.html）。"+
			"渲染出来后，用 html_to_pdf 把这份 HTML 无头打印成 resume.pdf 即可获得同一份版式的 PDF。",
		false, "doc_proc",
		services.Schema(services.Obj(
			"template", services.Str("模板 id（"+strings.Join(render.BuiltinIDs(), " / ")+"）或一份 .html 模板文件路径；省略＝classic"),
			"data", services.Str("resume.json 的文件路径，或整段贴进来的 resume.json 内联 JSON"),
			"out", services.Str("输出 HTML 路径（省略＝工作目录的 resume.html）"),
		), "data"))}
}

func (t *renderResumeTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	tplID := strings.TrimSpace(args.Str("template"))
	if tplID == "" {
		tplID = "classic"
	}
	dataRaw := strings.TrimSpace(args.Str("data"))
	if dataRaw == "" {
		// 没给 data：默认读工作目录里那份 resume.json（这一格的本职就是照它渲染）。
		dataRaw = "resume.json"
	}
	outRaw := strings.TrimSpace(args.Str("out"))
	if outRaw == "" {
		outRaw = "resume.html"
	}

	tplBytes, tplName, err := t.loadTemplate(tplID, ctx)
	if err != nil {
		return fmt.Sprintf("渲染失败：%s", err), nil
	}

	payload, err := t.loadData(dataRaw, ctx)
	if err != nil {
		return fmt.Sprintf("渲染失败：%s", err), nil
	}

	html, err := render.RenderBytes(tplBytes, tplName, payload)
	if err != nil {
		return fmt.Sprintf("渲染失败：%s", err), nil
	}

	outAbs, outRel, err := mediaResolveOutput(ctx, outRaw, []string{"html"})
	if err != nil {
		return fmt.Sprintf("渲染失败：%s", err), nil
	}
	if err := os.WriteFile(outAbs, html, 0o644); err != nil {
		return fmt.Sprintf("渲染失败：写出 %s 失败：%s", outAbs, err), nil
	}

	return jsonResult(map[string]any{
		"path":     outRel,
		"format":   "html",
		"template": tplName,
		"bytes":    len(html),
		"written":  true,
	}), nil
}

// loadTemplate 取模板字节：出厂 id 命中就从模板库读那一份，否则把入参当一份 .html 模板文件路径。
func (t *renderResumeTool) loadTemplate(tplID string, ctx *services.ToolContext) (b []byte, name string, err error) {
	if render.IsBuiltin(tplID) {
		b, e := render.BuiltinBytes(resumeLibraryDataRoot(ctx), tplID)
		if e != nil {
			return nil, tplID, fmt.Errorf("读取内置模板 %s 失败：%w", tplID, e)
		}
		return b, tplID, nil
	}
	// 不是内置 id：当文件路径处理（绝对 / 相对工作目录）。
	abs, _, e := mediaResolveInput(ctx, tplID)
	if e != nil {
		return nil, tplID, fmt.Errorf("模板 %q 不是内置主题（%s），也不是可读的文件路径：%w",
			tplID, strings.Join(render.BuiltinIDs(), " / "), e)
	}
	b, e = os.ReadFile(abs)
	if e != nil {
		return nil, tplID, fmt.Errorf("读取模板文件 %s 失败：%w", abs, e)
	}
	name = fileBase(tplID)
	if name == "" {
		name = tplID
	}
	return b, name, nil
}

// loadData 取 resume.json 载荷：以 { 或 [ 开头视为内联 JSON，否则当文件路径。
func (t *renderResumeTool) loadData(dataRaw string, ctx *services.ToolContext) ([]byte, error) {
	first := strings.TrimSpace(dataRaw)
	if strings.HasPrefix(first, "{") || strings.HasPrefix(first, "[") {
		return []byte(dataRaw), nil
	}
	abs, _, err := mediaResolveInput(ctx, dataRaw)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败：%w", dataRaw, err)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败：%w", abs, err)
	}
	return b, nil
}

// fileBase 仅取文件名末尾的 basename（跨平台），不引入 path 依赖的重量。
func fileBase(p string) string {
	idx := strings.LastIndexAny(p, "/\\")
	if idx >= 0 {
		p = p[idx+1:]
	}
	return strings.TrimSuffix(p, ".html")
}

// resumeLibraryDataRoot 工具侧解模板库用的**数据根**（与面板、画布节点同一只手，见 render.ResumeLibraryBase）。
// 这一枚工具在读出厂模板时要落到 <数据根>/template/<id>.html，而 ctx.Config() 按本包口径可能是 nil，
// 所以逐层防御到位：拿不到数据根就让 render.TemplateBytes 报「没有可用的数据根目录」，
// 而不是按进程 cwd 猜一个库出来（那是 #64 消掉的第二套目录货币）。
func resumeLibraryDataRoot(ctx *services.ToolContext) string {
	if ctx == nil {
		return ""
	}
	cfg := ctx.Config()
	if cfg == nil {
		return ""
	}
	return cfg.RootDir()
}
