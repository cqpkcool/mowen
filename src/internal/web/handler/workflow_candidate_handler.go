// workflow_candidate_handler.go：AI 求职员工档案的三条 HTTP 出口（读 / 上传+AI 生成 / 保存）。
//
// 补的是这个模块从头到尾缺的那一环：candidate.json 只有读者没有写者，界面上那句
// 「请在 <数据根>/applypilot/candidate.json 配置 AI 求职员工档案」等于是让用户手写 JSON。
// 现在的链路是：上传一份简历（pdf/docx/doc/pptx/xlsx/html/txt/md）→ 取正文 → 一次模型调用出草稿
// → 用户在页面上看过、改过 → 保存落盘 → 下一轮自动投递现读它（见 workflow.CandidateSource）。
//
// 三条出口共同的口径（用户 2026-11-02 裁定②）：走不通就说清是哪一种走不通。
// 「文件不在」与「文件在但读不出来」不并成一句；「模型没配」与「模型回了自然语言」不并成一句；
// 「档案还缺姓名/邮箱」在草稿阶段就点名，而不是等它投递失败。

package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// candidateUploadMax 简历原件上限（16MB 足够装一份图文混排的 PDF 简历，同时堵住 DoS 向量）。
const candidateUploadMax = 16 << 20

// candidateProfileMax 保存那一份档案的请求体上限（1MB）。它装的是姓名 / 邮箱 / 技能清单，
// 正常形状几十 KB 都用不到；不设闸的话一个坏客户端就能让服务端把整块体读进内存再落盘。
const candidateProfileMax = 1 << 20

// CandidateService 档案的读写与 AI 提取。由 web 包实现（那边才有模型客户端与 docx 写手的装配），
// 这一层只认接口——nil 时三条出口统一降级 503，不阻断别的装配（与 store/scheduler 同一形状）。
type CandidateService interface {
	// Load 现读盘上档案；第二个返回值是「在却不能用」的病因（空 = 真的没配）。
	Load() (*applypilot.Candidate, string)
	// Save 原子落盘；id 为空等坏档案必须回 error，不许静默收下。
	Save(*applypilot.Candidate) error
	// Extract 一份简历正文换一张草稿；resumePath 是原件已存到 uploads 的路径（可为空）。
	Extract(ctx context.Context, resumeText, resumePath string) (*applypilot.CandidateDraft, error)
}

// withCandidate 注入档案服务与配置（取 UploadsDir / 正文上限）。链式返回是为了不动既有构造点。
func (h *WorkflowHandler) withCandidate(cs CandidateService, config cfg.ConfigService) *WorkflowHandler {
	h.cand = cs
	h.candCfg = config
	return h
}

// candidateReady 未装配时三条出口一起降级，绝不回一句「已保存」而盘上什么都没变。
func (h *WorkflowHandler) candidateReady() bool { return h.cand != nil }

// candidateJSON 把档案摊成回包对象（Missing 由域侧现算，界面上「还缺哪几项」就是这一句）。
func candidateJSON(c *applypilot.Candidate) jsonx.Object {
	if c == nil {
		return nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		// Candidate 全是可序列化的标量与切片，走到这里说明装配体被改坏了：
		// 宁可回一个空对象并点名，也不让整条请求 panic。
		return jsonx.NewObject().Put("marshalError", err.Error())
	}
	return jsonx.ParseObject(string(b))
}

// getCandidate GET /api/ai/workflows/candidate
//
// 三种形状分开走：真的没配 ⇒ 200 + configured:false（这是正常空态，页面该显示「还没建档案」）；
// 文件在却读不出来 ⇒ 500 + 病因（与 toggle 那条同口径：库/文件在坏时不许说成「不存在」）；
// 读得出来 ⇒ 200 + 档案 + 还缺哪几项。
func (h *WorkflowHandler) getCandidate(c *services.Ctx) error {
	if !h.candidateReady() {
		c.Fail(503, "CANDIDATE_NOT_READY", "档案模块未装配")
		return nil
	}
	cand, cause := h.cand.Load()
	if cand == nil {
		if cause != "" {
			c.Fail(500, "CANDIDATE_LOAD_FAILED", cause)
			return nil
		}
		c.Ok(jsonx.NewObject().Put("configured", false))
		return nil
	}
	c.Ok(jsonx.NewObject().Put("configured", true).Put("candidate", candidateJSON(cand)).
		Put("missing", strList(cand.MissingSubmitFields())))
	return nil
}

// extractCandidate POST /api/ai/workflows/candidate/extract（multipart，字段名 file）
//
// 只做「读正文 + 问模型出草稿」，不落盘：草稿要人在场看过才配当档案（它会真被填进招聘站点的表单）。
func (h *WorkflowHandler) extractCandidate(c *services.Ctx) error {
	if !h.candidateReady() {
		c.Fail(503, "CANDIDATE_NOT_READY", "档案模块未装配")
		return nil
	}
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, candidateUploadMax)
	defer func() {
		if c.R.MultipartForm != nil {
			c.R.MultipartForm.RemoveAll()
		}
	}()
	if err := c.R.ParseMultipartForm(candidateUploadMax); err != nil {
		c.Fail(400, "CANDIDATE_BAD_FORM", "仅支持 multipart/form-data 上传: "+err.Error())
		return nil
	}
	files := c.R.MultipartForm.File["file"]
	if len(files) == 0 {
		c.Fail(400, "CANDIDATE_NO_FILE", "没收到简历文件")
		return nil
	}
	if h.candCfg == nil {
		c.Fail(503, "CANDIDATE_NOT_READY", "配置服务未装配，档案无处存原件")
		return nil
	}
	fh := files[0]
	name := fh.Filename
	if isBlank(name) || strings.ContainsAny(name, `/\`) || name == "." || strings.Contains(name, "..") {
		c.Fail(400, "CANDIDATE_BAD_NAME", "非法文件名: "+name)
		return nil
	}
	docOK := docExtOf(name) != ""
	textExt := isTextExt(name) != ""
	if !docOK && !textExt {
		c.Fail(400, "CANDIDATE_UNSUPPORTED_EXT", "不支持的简历格式："+filepath.Ext(name)+
			"（能读正文的是 pdf / docx / doc / pptx / xlsx / html / htm / txt / md；旧版 .xls/.ppt 没有正文读者）")
		return nil
	}
	src, oerr := fh.Open()
	if oerr != nil {
		c.Fail(500, "CANDIDATE_OPEN_FAILED", "打开上传文件失败："+oerr.Error())
		return nil
	}
	defer src.Close()
	data, rerr := io.ReadAll(src)
	if rerr != nil {
		c.Fail(400, "CANDIDATE_TOO_LARGE", "读取上传文件失败（上限 16MB）："+rerr.Error())
		return nil
	}

	// 原件先落 uploads：档案要存的是这条路径，之后「定制简历」与「审核通过真投递」才发得出那份文件。
	// 只把正文读出来不留原件，等于我们承认读得到、却发不出去。
	dir := h.candCfg.UploadsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		c.Fail(500, "CANDIDATE_STORE_FAILED", "建 uploads 目录失败："+err.Error())
		return nil
	}
	id := "up_" + common.IDOf("f")[3:] + extOf(name, fh.Header.Get("Content-Type"))
	if strings.ContainsAny(id, `/\`) {
		c.Fail(400, "CANDIDATE_BAD_NAME", "非法文件名")
		return nil
	}
	abs := filepath.Join(dir, id)
	if werr := os.WriteFile(abs, data, 0o600); werr != nil {
		c.Fail(500, "CANDIDATE_STORE_FAILED", "写入简历原件失败："+werr.Error())
		return nil
	}

	var text string
	if textExt {
		// 文本类（含 html）：字节本身就是正文，注册表没有它们的读者（这条硬事实记在 docproc/registry.go 的 knownExt）。
		text = plainResumeText(data)
		if strings.TrimSpace(text) == "" {
			c.Fail(400, "CANDIDATE_EMPTY_TEXT", "这份文本简历读出来是空的（不是有效 UTF-8，或整份只有图片）："+name)
			return nil
		}
	} else {
		got, derr := readDocAttachment(abs, h.attachTextCap())
		if derr != nil {
			c.Fail(500, "CANDIDATE_READ_FAILED", "简历正文读不出来（"+name+"）："+derr.Error())
			return nil
		}
		text = got
	}
	draft, err := h.cand.Extract(c.R.Context(), text, abs)
	if err != nil {
		c.Fail(500, "CANDIDATE_EXTRACT_FAILED", err.Error())
		return nil
	}
	c.Ok(jsonx.NewObject().
		Put("model", draft.Model).
		Put("fileName", name).
		Put("resumePath", abs).
		Put("chars", len([]rune(text))).
		Put("candidate", candidateJSON(draft.Candidate)).
		Put("missing", strList(draft.Missing)))
	return nil
}

// saveCandidate PUT /api/ai/workflows/candidate
//
// 落盘的是界面上那一份（用户可能改过姓名/偏好）。两条不许丢：
//   - id：模型不给、前端也可能不带——沿用盘上那一份的 id，没有再生成。换了 id 等于另建一个人，
//     而库里那些投递记录还挂在旧 id 上（去重与每家上限都会当成新候选人从头再来）；
//   - created_at：只推进 updated_at，别把「这份档案什么时候建的」抹掉。
func (h *WorkflowHandler) saveCandidate(c *services.Ctx) error {
	if !h.candidateReady() {
		c.Fail(503, "CANDIDATE_NOT_READY", "档案模块未装配")
		return nil
	}
	// 不走 c.Body()：那条路在请求体不是合法 JSON 时回一个**空对象**（services/ctx.go 里
	// ParseObject 失败就兜底成空）。拿它去拼档案，这一支就变成「写出一份没有姓名与邮箱的档案」
	// 而界面照旧说已保存——把坏请求洗成一次成功的破坏，是这一族最差的一种失败。
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, candidateProfileMax)
	raw, rerr := io.ReadAll(c.R.Body)
	if rerr != nil {
		c.Fail(400, "CANDIDATE_BAD_BODY", "读请求体失败（上限 1MB）："+rerr.Error())
		return nil
	}
	if strings.TrimSpace(string(raw)) == "" {
		c.Fail(400, "CANDIDATE_BAD_BODY", "请求体是空的：这次不保存（存下去就是一份没有姓名与邮箱的档案）")
		return nil
	}
	var cand applypilot.Candidate
	if err := json.Unmarshal(raw, &cand); err != nil {
		c.Fail(400, "CANDIDATE_BAD_BODY", "档案 JSON 读不出来："+err.Error())
		return nil
	}
	prev, cause := h.cand.Load()
	if prev == nil && cause != "" {
		// 盘上那份读不出来：覆盖了它就没法再修（原文是唯一线索）。要用户先处理那份坏文件，别代他盖掉。
		c.Fail(500, "CANDIDATE_LOAD_FAILED", cause+"：为避免盖掉那份还能救的原文，这次不保存")
		return nil
	}
	if cand.ID == "" && prev != nil {
		cand.ID = prev.ID
	}
	if cand.ID == "" {
		cand.ID = common.IDOf("cand")
	}
	// 正文与原件路径：表单上压根没有那格正文，空着不等于「那份原件没了」。留空沿用盘上那一份——
	// 否则一次「保存」就把 resume_path 抹成空，而定制简历与审核通过真投递发得出那份文件的
	// 唯一依据正是这一格（抹掉之后界面上什么都看不出，下一轮才在投递记录里炸）。
	if prev != nil {
		if strings.TrimSpace(cand.ResumeText) == "" {
			cand.ResumeText = prev.ResumeText
		}
		if strings.TrimSpace(cand.ResumePath) == "" {
			cand.ResumePath = prev.ResumePath
		}
	}
	// 这次请求带没带结构化简历，决定的是「姓名这几格归谁表态」：
	//   - 带了、且里面真有 basic 那一栏 ⇒ 表单是写手，basic 留空就是清空（deriveCandidateFlatFields 照实推）；
	//   - 其余情况 ⇒ 这一页压根没有那一格（例如只存「投递设置」，或带了一份只有经历的半成品），
	//     空着不等于「这个人没名字了」，于是逐格沿用盘上那一份。少这一支，一次只改阈值的保存就会
	//     把整份简历与姓名一起抹成空，而界面上什么都看不出，下一轮预览才说「简历是空的」。
	cameResume := !blankResumeData(cand.ResumeData)
	if prev != nil {
		if !cameResume && len(cand.ResumeData) == 0 {
			cand.ResumeData = prev.ResumeData
		}
		if strings.TrimSpace(cand.ResumeTheme) == "" {
			cand.ResumeTheme = prev.ResumeTheme
		}
		for _, p := range []struct{ to, from *string }{
			{&cand.Name, &prev.Name}, {&cand.Email, &prev.Email}, {&cand.Phone, &prev.Phone},
			{&cand.Location, &prev.Location}, {&cand.Title, &prev.Title},
		} {
			if strings.TrimSpace(*p.to) == "" {
				*p.to = *p.from
			}
		}
		// 技能标签按 nil 判「这一页没发」：[]（发了、但清空了）与 nil（压根没这一格）必须分得开，
		// 否则一清空技能就永远存不下去。
		if cand.Skills == nil {
			cand.Skills = prev.Skills
		}
		// 投递偏好是值类型，没有 nil 可判，「这一页有没有发它」只能看请求体里那枚键在不在。
		// 拆成两格以后这一条是承重的：「简历」那一格的 PUT 压根不带 preferences，按零值落盘就等于
		// 每次保存简历都把「找什么样的工作」与那三道闸门抹掉（MinScore 归 0 退回装配默认，
		// TargetRoles 归空则下一轮的检索条件没了）。口径与上面 Skills 那格一致：没发 ≠ 清空。
		// 第二次解同一个 raw 不会再坏（上面已经解成 Candidate 成功过一次）；真坏了就当没发，
		// 宁可沿用盘上那一份，也不凭一次读不懂的请求体清空用户的东西。
		var sentKeys map[string]json.RawMessage
		_ = json.Unmarshal(raw, &sentKeys)
		if _, sent := sentKeys["preferences"]; !sent {
			cand.Preferences = prev.Preferences
		}
		if cand.YearsExp == 0 {
			cand.YearsExp = prev.YearsExp
		}
	}
	if cameResume {
		deriveCandidateFlatFields(&cand)
	}
	if cand.CreatedAt == 0 && prev != nil && prev.CreatedAt != 0 {
		cand.CreatedAt = prev.CreatedAt
	}
	if cand.CreatedAt == 0 {
		cand.CreatedAt = time.Now().UnixMilli()
	}
	if strings.TrimSpace(cand.Status) == "" && prev != nil {
		// 表单里没有「状态」这一格：盘上是 paused 的档案不能被一次保存改回 active——
		// active 是「允许自动投」的闸门，改了就是替用户放行真投递。
		cand.Status = prev.Status
	}
	if strings.TrimSpace(cand.Status) == "" {
		cand.Status = "active"
	}
	cand.UpdatedAt = time.Now().UnixMilli()
	if err := h.cand.Save(&cand); err != nil {
		c.Fail(500, "CANDIDATE_SAVE_FAILED", err.Error())
		return nil
	}
	c.Ok(jsonx.NewObject().Put("candidate", candidateJSON(&cand)).
		Put("missing", strList(cand.MissingSubmitFields())))
	return nil
}

// attachTextCap 正文上限：优先配置，取不到用附件那条同一把尺的缺省。
func (h *WorkflowHandler) attachTextCap() int {
	if h.candCfg != nil {
		if n := h.candCfg.AttachTextCap(); n > 0 {
			return n
		}
	}
	return uploadDocFallbackCap
}

// registerCandidateRoutes 由 WorkflowHandler.register 调用（字面段必须排在 /:id 通配之前）。
func (h *WorkflowHandler) registerCandidateRoutes(r *services.Router) {
	r.Get("/api/ai/workflows/candidate", h.getCandidate)
	r.Put("/api/ai/workflows/candidate", h.saveCandidate)
	r.Post("/api/ai/workflows/candidate/extract", h.extractCandidate)
	// 简历那三条（版式清单 / 按数据渲染的预览 / 导出下载）见 workflow_candidate_resume.go。
	r.Get("/api/ai/workflows/candidate/themes", h.listResumeThemes)
	r.Post("/api/ai/workflows/candidate/preview", h.previewCandidateResume)
	r.Post("/api/ai/workflows/candidate/export", h.exportCandidateResume)
}

// plainResumeText 把文本类简历的字节换成正文。
//
// 不是有效 UTF-8 的（GBK / UTF-16 存盘）如实回空串，由调用方点名「读出来是空的」——
// 在这里悄悄猜一个编码，把乱码当正文交给模型，模型就会拿乱码编出一张「像档案」的 JSON。
// html/htm 剥标签：简历页导出的 HTML 十有八九是标签套文字，不剥的话模型读到的是满屏 <td class=...>。
func plainResumeText(data []byte) string {
	s := tryUTF8(data)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if strings.Contains(low, "<html") || strings.Contains(low, "<body") {
		s = stripHTMLTags(s)
	}
	return s
}

// htmlDropRe 匹配成对标签块（script/style 整块不要）与任意单个标签。
// RE2 没有负向前瞻，所以「整块删」只能各写一条：这两条覆盖简历页面导出的绝大多数噪声。
var (
	htmlScriptRe = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	htmlTagRe    = regexp.MustCompile(`(?s)<[^>]*>`)
	htmlBlankRe  = regexp.MustCompile(`[ \t]*\n[ \t]*\n[ \t]*\n+`)
)

func stripHTMLTags(s string) string {
	s = htmlScriptRe.ReplaceAllString(s, " ")
	s = htmlTagRe.ReplaceAllString(s, "\n")
	// 实体只还原简历里真会出现的那五个：其余原样留着，让模型看得见「这里有个没认出的实体」，
	// 而不是我们替它猜。
	r := strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`)
	s = r.Replace(s)
	return strings.TrimSpace(htmlBlankRe.ReplaceAllString(s, "\n\n"))
}

// strList 给回包一个「空数组也要是 []」的列表（nil 会被 marshal 成 null，页面就得特判）。
func strList(in []string) jsonx.Array {
	arr := jsonx.NewArray()
	for _, s := range in {
		arr.Add(s)
	}
	return arr
}
