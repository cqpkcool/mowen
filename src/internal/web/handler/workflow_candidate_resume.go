// workflow_candidate_resume.go：简历的三条出口——版式清单 / 渲染预览 / 导出下载。
//
// 这一族补的是「简历录入」那一段缺的后半：表单填完只是存了一张 JSON，用户要看得见它长什么样
// （预览）、要能把它带走（下载 docx / pdf），否则「录入」这件事永远停在半成品。
//
// 三条出口全部复用仓库里现成的那台简历引擎，不另起一套：
//   - 版式与字节：render.TemplateBytes（模板库 <数据根>/work/template/ 唯一读口，出厂 9 套 ∪ 用户上传）
//   - 渲染：render.RenderBytes（配套数据 → HTML，与画布「模板渲染」节点、render_resume 工具同一只手）
//   - 导出：export.Convert（pdf 走页面打印、docx 走原生写手 + 从那份 HTML 的内联 CSS 读版式），
//     调用形状照抄 loop/nodes/template_render.go:171 那一枚节点，判据同源（render.ValidateDocData）
//   - 落盘与取文件：<数据根>/work/uploads/ ∪ 既有的 GET /uploads/:file，下载不需要新出口
//
// 为什么预览不复用模板库那条 POST /template-library/preview：那一枚按用户 2026-10-26 的裁定
// **不执行数据**（交回的是模板原有样式）。简历要的是「我填的这些东西渲出来是什么样」，
// 是另一件事，所以这里新开一条按数据执行的出口，而不是把那一枚改回去（那会推翻那条裁定）。
//
// 口径与本模块其余出口一致（用户 2026-11-02 裁定②）：走不通就说清是哪一种走不通——
// 「版式读不到」「数据不合结构（点名哪一栏）」「模板执行报错」「Chrome 没装所以 pdf 没出」各回各的话。
package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/template/export"
	"github.com/mowen/mowen-go/src/internal/template/render"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// resumeBodyMax 预览/导出请求体上限（2MB）。装的是几段经历与几条技能，正常几十 KB 都用不到；
// 不设闸的话一个坏客户端能让服务端把整块体读进内存再解一遍 JSON。
const resumeBodyMax = 2 << 20

// defaultResumeTheme 简历没选过版式时的缺省。与画布那条读口同一枚（读不到模板时的回落主题），
// 于是「面板上预览的是经典」「画布跑出来也是经典」不会分家。
const defaultResumeTheme = "classic"

// resumeStemMaxRunes 下载文件名主干的字数上限：真实姓名三五个字，留足余量到 40，
// 再长就是客户端把整段简介塞进了这一格，落盘名会难看得没法用。
const resumeStemMaxRunes = 40

// resumeStemBadRe 文件名主干里不许出现的字符（Windows 非法字符 + 控制字符）。
// 分隔符一并拦在这里而不是先切段：主干只有一个段，没有任何一段该带目录。
var resumeStemBadRe = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)

// resumeRequest 预览与导出共用的请求体形状。
//
// 两条都收**整份数据**而不是「先保存再预览」：表单上刚改的那几格必须当场能看见，
// 而那份还没落盘的 JSON 是这一族唯一的真身——让预览去读盘上那一份，界面就会显示旧内容。
type resumeRequest struct {
	// Theme 版式 id（出厂裸名 classic，或库内相对路径）；留空回落「盘上档案选的那一枚 → classic」。
	Theme string `json:"theme"`
	// Data 简历的结构化正文，形状＝applypilot.Candidate.ResumeData（配套数据 JSON）。
	Data json.RawMessage `json:"data"`
	// Formats 导出勾选的格式（docx / pdf）；留空＝两条都出（export 那侧的口径）。
	Formats []string `json:"formats"`
	// Stem 下载文件名主干；留空由 basic.name 推，再空回落「简历」。
	Stem string `json:"stem"`
}

// readResumeRequest 读并解请求体；回第二值非空时调用方直接点名失败。
//
// 不走 c.Body()：那条路在请求体不是合法 JSON 时兜底成**空对象**（services/ctx.go），
// 拿它去渲染就变成「一份空白简历 + 一句成功」，与 saveCandidate 避开它是同一个理由。
func readResumeRequest(c *services.Ctx) (*resumeRequest, string) {
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, resumeBodyMax)
	raw, err := io.ReadAll(c.R.Body)
	if err != nil {
		return nil, "读请求体失败（上限 2MB）：" + err.Error()
	}
	if strings.TrimSpace(string(raw)) == "" {
		return nil, "请求体是空的：这一趟没有简历数据，渲染不出任何东西"
	}
	var req resumeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, "请求体读不成 JSON：" + err.Error()
	}
	if len(req.Data) == 0 || strings.TrimSpace(string(req.Data)) == "" {
		return nil, "请求体里没有 data 那一栏（简历的结构化正文）：这一趟没有可渲染的内容"
	}
	return &req, ""
}

// resumeLibraryBase 模板库的基目录（数据根那一侧，规则只有 render.ResumeLibraryBase 一只手）。
// 面板与执行链路必须解出同一处，否则就是「这里选得出、节点里读不到」那条静默失败的起手式。
func (h *WorkflowHandler) resumeLibraryBase() string {
	if h.candCfg == nil {
		return ""
	}
	return render.ResumeLibraryBase(h.candCfg.RootDir())
}

// resumeThemeOf 这一趟用哪一套版式：请求给的 > 盘上档案选的那一枚 > 出厂缺省。
//
// 回落链必须有最后一环：档案还没建、或建了但没选过版式（盘上那一格是空串）时，
// 空 id 传进 TemplateBytes 只会得到一句「读取模板 失败」，看不出是「没选」还是「选了个已删的」。
func (h *WorkflowHandler) resumeThemeOf(given string) string {
	if t := strings.TrimSpace(given); t != "" {
		return t
	}
	if h.candidateReady() {
		if cand, _ := h.cand.Load(); cand != nil {
			if t := strings.TrimSpace(cand.ResumeTheme); t != "" {
				return t
			}
		}
	}
	return defaultResumeTheme
}

// resumeRendered 一次「数据 + 版式 → HTML」的产出，预览与导出共用（同一次渲染只走一遍）。
type resumeRendered struct {
	// Theme 实际用的版式 id（可能是回落出来的那一枚，回执要照实说）。
	Theme string
	// Bytes 渲染出的完整 HTML。
	Bytes []byte
	// JSON 扶正之后的数据字节（render.ValidateDocData 的产物：数字与布尔收成文本、坏值整条摘掉）。
	// 导出吃的必须是这一份而不是客户端那一版——两份不同就会「网页全对、Word 歪」，
	// 而画布那枚节点交出去的正是同一份（见 nodes/template_render.go 里 rep 的用法）。
	JSON []byte
	// Roots 这一份版式**第一次引用各栏目的先后**（export 的正文栏目次序）。
	// 随渲染一起带出来，是为了让导出不再二次读盘：版式与渲染结果必须来自同一份字节，
	// 中间那一次重写会让「网页按 A 版式排、Word 按 B 版式的栏目序排」这种串台成为可能。
	Roots []string
	// Cause 失败原因（空 = 成功）。三条病因分开：版式读不到 / 数据不合结构 / 模板执行报错。
	Cause string
}

// renderResume 按这份数据与版式渲出 HTML，不写盘。
//
// 三道闸的顺序是刻意的：先验数据（render.ValidateDocData，与画布约束节点同一把尺）再读版式，
// 于是「数据缺栏目」不会被「版式没选对」盖住——用户先修得动自己填的那一格。
func (h *WorkflowHandler) renderResume(req *resumeRequest) resumeRendered {
	theme := h.resumeThemeOf(req.Theme)
	rep := render.ValidateDocData(req.Data)
	if !rep.OK() {
		return resumeRendered{Theme: theme, Cause: "这份简历数据不合模板格式，渲出来会是缺栏目的页面：" +
			rep.FatalsText()}
	}
	b, err := render.TemplateBytes(h.resumeLibraryBase(), theme)
	if err != nil {
		return resumeRendered{Theme: theme, Cause: "读不到版式「" + theme + "」：" + err.Error() +
			"（它在模板库里多半已被删除，请在版式那一栏重新选一套）"}
	}
	html, err := render.RenderBytes(b, theme, rep.JSON)
	if err != nil {
		return resumeRendered{Theme: theme, Cause: err.Error()}
	}
	return resumeRendered{Theme: theme, Bytes: html, JSON: rep.JSON,
		Roots: render.DocSchemaOf(b).OrderedRoots()}
}

// listResumeThemes GET /api/ai/workflows/candidate/themes
//
// 摊平整棵模板库、只交模板行（目录行的 id 恒为空串，由这一条判据滤掉——判据出自 render.TplNode
// 自己的注释，不是我们猜的形状）。前端因此不必再抄一份出厂主题清单：
// 后端加一套主题，下拉就多一行，漏加会既选不到也不报错（模板面板那条裁定 ④ 同一条理由）。
func (h *WorkflowHandler) listResumeThemes(c *services.Ctx) error {
	if !h.candidateReady() {
		c.Fail(503, "CANDIDATE_NOT_READY", "档案模块未装配")
		return nil
	}
	if h.candCfg == nil {
		c.Fail(503, "CANDIDATE_NOT_READY", "配置服务未装配，读不到模板库")
		return nil
	}
	base := h.resumeLibraryBase()
	arr := jsonx.NewArray()
	// 现读盘上那一份选中的版式：档案「读不出来」时不能把这一格洗成 classic——那会让界面显示
	// 「当前：经典」，而实际是我们没读到（Load 的三态口径，与本模块其余出口一致）。
	current, loadCause := h.cand.Load()
	theme := ""
	if current != nil {
		theme = strings.TrimSpace(current.ResumeTheme)
	}
	if theme == "" {
		theme = defaultResumeTheme
	}
	for _, n := range flattenTemplateNodes(render.ListTemplateTree(base)) {
		name := render.BuiltinName(n.ID)
		if name == "" {
			name = filepath.Base(filepath.FromSlash(n.Path))
		}
		arr.Add(jsonx.NewObject().Put("id", n.ID).Put("name", name).Put("builtin", n.Builtin))
	}
	out := jsonx.NewObject().Put("themes", arr).Put("current", theme)
	if current == nil && loadCause != "" {
		out.Put("themeReadError", loadCause)
	}
	c.Ok(out)
	return nil
}

// previewCandidateResume POST /api/ai/workflows/candidate/preview
//
// 按数据执行那一版渲染（与模板库那条「只交模板原有样式」的出口是两件事，见文件头）。
// 只读不写盘：预览一次落一份 HTML，用户改十个字段就在 uploads 里堆二十份垃圾。
func (h *WorkflowHandler) previewCandidateResume(c *services.Ctx) error {
	if !h.candidateReady() {
		c.Fail(503, "CANDIDATE_NOT_READY", "档案模块未装配")
		return nil
	}
	req, bad := readResumeRequest(c)
	if bad != "" {
		c.Fail(400, "RESUME_BAD_BODY", bad)
		return nil
	}
	got := h.renderResume(req)
	if got.Cause != "" {
		c.Fail(400, "RESUME_PREVIEW_FAILED", got.Cause)
		return nil
	}
	c.Ok(jsonx.NewObject().Put("theme", got.Theme).Put("html", string(got.Bytes)))
	return nil
}

// exportCandidateResume POST /api/ai/workflows/candidate/export
//
// 落 uploads 后由既有的 GET /uploads/:file 取文件（下载不需要新出口）。
// 导出的三条回执逐条独立（export.Convert 的契约：不把失败压成一个 error），所以「pdf 没出、
// docx 出了」这种情况界面上看得见是哪一条、为什么——pdf 那一条最常见的病因是找不到 Chrome。
func (h *WorkflowHandler) exportCandidateResume(c *services.Ctx) error {
	if !h.candidateReady() {
		c.Fail(503, "CANDIDATE_NOT_READY", "档案模块未装配")
		return nil
	}
	if h.candCfg == nil {
		c.Fail(503, "CANDIDATE_NOT_READY", "配置服务未装配，导出的文件无处落盘")
		return nil
	}
	req, bad := readResumeRequest(c)
	if bad != "" {
		c.Fail(400, "RESUME_BAD_BODY", bad)
		return nil
	}
	got := h.renderResume(req)
	if got.Cause != "" {
		c.Fail(400, "RESUME_EXPORT_FAILED", got.Cause)
		return nil
	}
	// 导出侧只认 docx / pdf：pptx 不是简历的一种，但勾选是客户端给的，
	// 不认识的那一枚由 export.Convert 原样还一条失败回执，不在这里替它挡掉（挡掉＝悄悄少了那一条）。
	dir := h.candCfg.UploadsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		c.Fail(500, "RESUME_EXPORT_DIR_FAILED", "创建 uploads 目录失败："+err.Error())
		return nil
	}
	stem := h.resumeStem(req)
	htmlPath := filepath.Join(dir, stem+".html")
	// 落点必须在 uploads 圈内（与 upload_handler.serve 同一道闸）：净化已经拦掉了分隔符与
	// 打头的点，这一条是第二道——万一净化那侧以后改了规则，穿出沙箱这件事不会静默发生。
	if !strings.HasPrefix(filepath.Clean(htmlPath), filepath.Clean(dir)+string(os.PathSeparator)) {
		c.Fail(400, "RESUME_EXPORT_BAD_NAME", "文件名主干净化后落到了 uploads 外面，这次不导出")
		return nil
	}
	if err := os.WriteFile(htmlPath, got.Bytes, 0o600); err != nil {
		c.Fail(500, "RESUME_EXPORT_WRITE_FAILED", "写入预览页失败："+err.Error())
		return nil
	}
	res := export.Convert(export.Request{
		// JSON 是渲染那一刻扶正过的同一份字节，Keys 是**这一份版式第一次引用各栏目的先后**
		// （与画布那枚节点同一只手）。数据里没被版式引用的栏目 export 会补在末尾，
		// 于是「网页全对、Word 少一栏」这条静默缺口在结构上就不成立。
		Data:     export.DocData{JSON: got.JSON, Keys: got.Roots},
		HTMLPath: htmlPath,
		OutDir:   dir,
		Base:     stem,
		// 版式的分栏底色要跟着走：简历那 9 套靠 CSS 背景画分栏，不打印背景就是一份黑白骨架。
		Background: true,
		Formats:    req.Formats,
		Title:      stem,
	})
	if len(res) == 0 {
		c.Fail(400, "RESUME_EXPORT_NO_FORMAT", "没勾任何能导出的格式（可选 docx / pdf）")
		return nil
	}
	arr := jsonx.NewArray()
	var produced int
	for _, r := range res {
		row := jsonx.NewObject().Put("format", string(r.Format)).Put("engine", r.Engine).
			Put("bytes", r.Bytes)
		if r.OK() {
			produced++
			// url 只取文件名那一末段：export 给的是绝对路径，直接交给界面就暴露了数据根，
			// 而 /uploads/:file 那条闸本来就只认末段（带 / 或 \ 一律 404）。
			base := filepath.Base(r.Path)
			row.Put("name", base).Put("url", "/uploads/"+base)
		} else {
			row.Put("err", r.Err)
		}
		arr.Add(row)
	}
	c.Ok(jsonx.NewObject().Put("theme", got.Theme).Put("stem", stem).
		Put("produced", produced).Put("files", arr))
	return nil
}

// resumeStem 下载文件名主干：请求给的 > 数据里的 basic.name > 「简历」。
//
// 净化只在这一处做：这一枚会直接进 filepath.Join，带一个 `/` 就能写到 uploads 外面去。
func (h *WorkflowHandler) resumeStem(req *resumeRequest) string {
	s := strings.TrimSpace(req.Stem)
	if s == "" {
		s = strings.TrimSpace(resumeBasicName(req.Data))
	}
	if s == "" {
		s = "简历"
	}
	s = resumeStemBadRe.ReplaceAllString(s, "")
	s = strings.TrimLeft(strings.TrimSpace(s), ".")
	if s == "" {
		s = "简历"
	}
	if r := []rune(s); len(r) > resumeStemMaxRunes {
		s = string(r[:resumeStemMaxRunes])
	}
	return s
}

// resumeBasicName 从那份数据里取姓名那一格（只读，解不出来就当没有，不报死）。
//
// 键名为什么在这里出现一次而不是反射结构体：这份数据是**自由形状**（render 那一侧的契约由模板
// 引用决定，见 docdata.go 文件头），而「哪一栏是姓名」只有简历业务知道。只有这一处认它，
// 拿不到时回落成通用主干，不会因此判这份简历不合格。
func resumeBasicName(data json.RawMessage) string {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return ""
	}
	var generic any
	if err := json.Unmarshal([]byte(trimmed), &generic); err != nil {
		return ""
	}
	return jsonx.ToObject(generic).Obj("basic").Str("name")
}

// deriveCandidateFlatFields 把简历数据 basic 那一栏摊进平铺字段（这次请求带了结构化简历时调）。
//
// 规则只有一条：**这一份简历是这几格唯一的写手**。表单上改了姓名，档案顶层的 name 必须跟着改，
// 否则评分、去重、站点表单填的还是旧名字，而界面上两处都「有值」——那是最难查的一串不一致。
// 反过来也成立：basic 里把邮箱留空就是用户真清了那一格，这里照实写空，不替他从盘上那一份找回来
// （「这一页压根没这几格」的那一档由 saveCandidate 的继承分支管，两条不重叠）。
//
// 整份数据里没有 basic 这一栏时一个字都不动：那时这次请求没有对姓名/邮箱表态，
// 我们也不该凭一份「只有经历」的简历猜他改了名字。
func deriveCandidateFlatFields(c *applypilot.Candidate) {
	if c == nil || len(c.ResumeData) == 0 {
		return
	}
	var generic any
	if err := json.Unmarshal(c.ResumeData, &generic); err != nil {
		return
	}
	basicRaw := jsonx.ToObject(generic).Get("basic")
	if basicRaw == nil {
		return
	}
	basic := jsonx.ToObject(basicRaw)
	for _, pair := range []struct {
		key    string
		target *string
	}{
		{"name", &c.Name}, {"email", &c.Email}, {"phone", &c.Phone},
		{"location", &c.Location}, {"title", &c.Title},
	} {
		*pair.target = strings.TrimSpace(basic.Str(pair.key))
	}
}

// blankResumeData 这一格结构化简历是不是「没有内容」：没给、给成 null、给成 {} 都算。
//
// {} 是最容易漏的一档：只看 len(raw)>0 会把它当成「这份简历有了」，于是继承分支不走，
// 盘上那份真简历被一枚空对象盖掉。
func blankResumeData(raw []byte) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null" || s == "{}"
}

// flattenTemplateNodes 把模板库那棵树摊成模板行的清单（目录行 id 为空串，滤掉）。
// 深度优先、目录在前——与面板看到的次序一致，版式下拉不必再自己走一遍树。
func flattenTemplateNodes(nodes []render.TplNode) []render.TplNode {
	var out []render.TplNode
	for _, n := range nodes {
		if n.ID != "" {
			out = append(out, n)
			continue
		}
		out = append(out, flattenTemplateNodes(n.Children)...)
	}
	return out
}
