// Package impl agent 主循环实现。
//
// 一次 Run 覆盖「模型回复 → 工具执行 → 把工具结果回喂模型」的完整多轮过程，
// 直到模型不再请求工具、用户取消、判定打转，或达到最大轮数。
//
// 三条硬约束：
//  1. 绝不抛异常——任何失败都收敛成 success=false 的 *ChatResult，并派发 ERROR 事件；
//     SSE 通道必须始终收到 DONE 收尾，否则前端会一直转圈。
//  2. 先落库再调模型——用户消息在调用模型之前入库，模型挂掉也不会丢用户输入。
//  3. 截断不等于结束——finish_reason=length 时自动续写，参数被截断的工具调用直接丢弃并提示模型重来。
package impl

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// buildChatRequest 按当前请求、上下文与工具清单构造一次模型调用参数。
func (a *DefaultAgent) buildChatRequest(req *agentsvc.AgentRequest, systemPrompt string, messages []model.ChatMessage, toolSpecs jsonx.Array) (*model.ChatRequest, error) {
	// 视觉模型：把用户消息里的图片引用读成 base64 data URL（无论模型能否访问本机地址都能识别）
	a.fillVisionDataUrls(messages, req.Model.ImageURLEnabled)
	// PDF 走与图片同一条路：把原文件读成 base64 挂成 file 块，让模型自己读。
	a.fillFileBlocks(messages)
	// 统计消息中的图片数量（用于诊断）
	imgCount := 0
	for _, m := range messages {
		imgCount += len(m.Images)
	}
	if imgCount > 0 {
		log.Info("模型请求包含 " + strconv.Itoa(imgCount) + " 张图片, imageUrlEnabled=" + strconv.FormatBool(req.Model.ImageURLEnabled) +
			", model=" + req.Model.Model)
		for _, m := range messages {
			for _, im := range m.Images {
				if im.DataURL != "" {
					log.Info("  图片 dataUrl 前80字=" + firstN(im.DataURL, 80) + "... 总长度=" + strconv.Itoa(len(im.DataURL)))
				} else {
					log.Info("  图片无dataUrl! url=" + im.URL + " mime=" + im.MIME)
				}
			}
		}
	}
	// 最优 buildmessage 算法：轻量归一化（孤儿工具对修复 / 合并 user / 多模态降级）+ 系统提示缓存注入 + 组装。
	// systemPrompt 由调用方确定（worker 默认提示词，或画布节点逐节点覆盖后的提示词）。
	cr, err := a.builder.BuildRequest(messages, buildmessage.Request{
		SystemPrompt: systemPrompt,
		Model:        modelSpecOf(req.Model, req.Stream),
		ToolSpecs:    toolSpecs,
	})
	if err != nil || cr == nil {
		return cr, err
	}
	// 带工具的调用一律声明串行：执行侧（handleToolCalls）就是逐条跑、每条跑完才回喂，
	// 而协议的缺省是「允许模型一次交多枚调用」。这一位只在这里置，理由与后果写在
	// model.ChatRequest.SerialToolExecution 的注释上（漏一处＝请求与执行各说一遍话）。
	if len(cr.Tools) > 0 {
		cr.SerialToolExecution = true
	}
	// 通用文件附件折叠进用户正文（<file_contents>）。
	// 与下面的 injectAntiAmnesia 同一条纪律：只改本次请求，**不写回 messages**。
	a.appendAttachments(cr)
	// 防失忆 C2/C3/C4：注入 [召回记忆] + [长期记忆] 两块。
	//
	// 这里是**唯一注入点**（buildChatRequest 是所有模型调用的共同漏斗：
	// Agent.Run 主循环与 loopSessionState.ModelStep 都走这里），且只改本次请求、
	// **不写回 messages**——写回会导致：①同一轮的第 2、3…次模型调用各自再注一次，逐轮膨胀；
	// ②随 messages 落进 chat_events，污染历史展示；③在下一次压缩里被二次摘要。
	a.injectAntiAmnesia(req, cr, messages)
	return cr, nil
}

// injectAntiAmnesia 把记忆块插入模型请求（紧跟系统提示之后）。
//
// 位置选择：有系统提示时插在索引 1，本轮没有系统提示时插在索引 0 —— 两档都说的是「历史之前」。
//   - 不挤掉 conv[0]：ensureSystemPrefix 依赖 conv[0] 可能是 [历史摘要] 的语义；
//   - 紧跟系统提示：使「长期事实」处在模型阅读路径的最前段，不会被长历史淹没。
//
// 为什么第二档不能沿用「索引 1」：worker 没填 systemPrompt 时，SystemPromptCache.Get("") 返回零值
// 消息、EnsureSystemPrefix 直接原样返回，于是 cr.Messages[0] 就是本轮的用户消息。写死 1 会把
// 常驻约定插到提问**之后**——模型先读到问题、再读到「必须遵守的设定」，与本函数的注释正好相反。
// 这个形状是 e2e 套件 user_memory 实测出来的（当时请求是 [user, 用户记忆, 长期记忆]），不是推想。
//
// 失败语义：任何情况下都不改变原有请求（nil 守卫 + 无块则直接返回）。
func (a *DefaultAgent) injectAntiAmnesia(req *agentsvc.AgentRequest, cr *model.ChatRequest, messages []model.ChatMessage) {
	if a == nil || cr == nil || req == nil || req.Session == nil {
		return
	}
	c := resolveContextConfig(a.config, req.Worker)
	blocks := a.buildMemoryMessages(req.Session.ID, messages, c, req.Worker)
	if len(blocks) == 0 {
		return
	}
	at := 0
	if len(cr.Messages) > 0 && cr.Messages[0].Role == model.RoleSystem {
		at = 1
	}
	out := make([]model.ChatMessage, 0, len(cr.Messages)+len(blocks))
	out = append(out, cr.Messages[:at]...)
	out = append(out, blocks...)
	out = append(out, cr.Messages[at:]...)
	cr.Messages = out
}

// fillVisionDataUrls 视觉模型：把用户消息里的图片引用读成 base64 data URL，供模型直接识别。
func (a *DefaultAgent) fillVisionDataUrls(messages []model.ChatMessage, vision bool) {
	if !vision {
		for _, m := range messages {
			if m.Role == model.RoleUser && len(m.Images) > 0 {
				log.Warn("消息含 " + strconv.Itoa(len(m.Images)) + " 张图片但 imageUrlEnabled=false，图片将以 URL 形式发送（模型可能无法识别）")
				break
			}
		}
		return
	}
	uploads := a.config.UploadsDir()
	filled, skipped, failed := 0, 0, 0
	for i := range messages {
		m := &messages[i]
		if m.Role != model.RoleUser || len(m.Images) == 0 {
			continue
		}
		for j := range m.Images {
			im := &m.Images[j]
			if im.DataURL != "" {
				skipped++
				continue
			}
			du := readImageDataUrl(uploads, *im)
			if du != "" {
				im.DataURL = du
				filled++
			} else {
				failed++
			}
		}
	}
	if filled > 0 || failed > 0 {
		log.Info("视觉图片处理: 成功转base64=" + strconv.Itoa(filled) + " 跳过(已有)=" + strconv.Itoa(skipped) + " 读取失败=" + strconv.Itoa(failed))
	}
}

// readImageDataUrl 读图片文件转 base64 data URL。
func readImageDataUrl(uploads string, im model.ImageRef) string {
	file := resolveUploadFile(uploads, im.URL)
	if file == "" {
		log.Warn("图片文件不存在: url=" + im.URL + " uploadsDir=" + uploads)
		return ""
	}
	data, err := os.ReadFile(file)
	if err != nil {
		log.Warn("图片文件读取失败: path=" + file + " error=" + err.Error())
		return ""
	}
	mime := im.MIME
	if mime == "" {
		mime = probeMime(file)
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// maxFileBlockBytes 单份附件走文件块的大小上限。
//
// 超过这个数就退回「正文内联 / 只报一个文件名」：base64 会把体积放大三成，
// 几十 MB 的 PDF 塞进请求体只会换来模型侧的 413，而那时我们还有正文这条路可走。
const maxFileBlockBytes = 20 << 20

// fillFileBlocks PDF 走与图片同一条路：每次发请求时现读盘转 base64，挂成 file 块让模型自己读。
//
// 为什么不继续把正文折进 Content（旧路）：折进正文的那一段属于**消息文本**，会随历史一起被
// 压缩器摘要掉。画布跑到第 8、10 轮时模型手上已经没有素材，只能凭记忆重写——
// 于是「中间那份完整简历」在最后一轮被覆盖成只留几栏的残缺版。文件块是每次请求现挂上去的，
// 不占历史文本，压不掉：素材在整个 run 里一直都在。
//
// 与图片同一条纪律：base64 只活在这一次请求里，不落库（ToJSON 会剔掉）。
func (a *DefaultAgent) fillFileBlocks(messages []model.ChatMessage) {
	if a == nil || a.config == nil {
		return
	}
	uploads := a.config.UploadsDir()
	filled, failed := 0, 0
	// 同一份文件只挂一次：画布里 model 节点会被反复进入，每次都是新建的会话、都从库里重读历史，
	// 于是同一份 PDF 会跟着每一轮各挂一块——跑到第 3、4 轮时请求体里躺着三四份同样的 base64。
	// 那份字节对模型没有新信息，只会把上下文顶到阈值上逼它去压缩（压掉的反而是真内容）。
	seen := make(map[string]bool)
	for i := range messages {
		m := &messages[i]
		if m.Role != model.RoleUser || len(m.Attachments) == 0 {
			continue
		}
		for j := range m.Attachments {
			at := m.Attachments[j]
			if at == nil || !isPDFAttachment(at) {
				continue
			}
			key := at.Str("url")
			if key == "" {
				key = at.Str("name")
			}
			if seen[key] {
				continue
			}
			if at.Str(model.FileDataKey) != "" {
				seen[key] = true
				continue
			}
			du := readFileBlock(uploads, at)
			if du == "" {
				failed++
				continue
			}
			at.Put(model.FileDataKey, du)
			seen[key] = true
			filled++
		}
	}
	if filled > 0 || failed > 0 {
		log.Info("PDF 文件块: 挂上=" + strconv.Itoa(filled) + " 读取失败(退回正文内联)=" + strconv.Itoa(failed))
	}
}

// isPDFAttachment 这份附件是不是 PDF：mime 与扩展名各判一次。
//
// 前端不一定给 mime（从文件面板挂上来的只有 url），所以扩展名这把尺不能省。
func isPDFAttachment(at jsonx.Object) bool {
	if strings.EqualFold(at.Str("mime"), "application/pdf") ||
		strings.EqualFold(at.Str("mime"), "application/x-pdf") {
		return true
	}
	for _, k := range []string{"name", "url"} {
		if strings.HasSuffix(strings.ToLower(at.Str(k)), ".pdf") {
			return true
		}
	}
	return false
}

// readFileBlock 读 PDF 原文件转 base64 data URL；读不到返回 ""（调用方退回正文内联）。
func readFileBlock(uploads string, at jsonx.Object) string {
	file := resolveUploadFile(uploads, at.Str("url"))
	if file == "" {
		log.Warn("PDF 附件不在 uploads 下，退回正文内联: url=" + at.Str("url"))
		return ""
	}
	st, err := os.Stat(file)
	if err != nil {
		log.Warn("PDF 附件读不到: path=" + file + " error=" + err.Error())
		return ""
	}
	if !st.Mode().IsRegular() {
		log.Warn("PDF 附件不是常规文件: path=" + file)
		return ""
	}
	if st.Size() > maxFileBlockBytes {
		log.Warn("PDF 附件超过文件块上限(" + strconv.FormatInt(maxFileBlockBytes>>20, 10) + "MB)，退回正文内联: " +
			file + " 大小=" + strconv.FormatInt(st.Size(), 10))
		return ""
	}
	data, err := os.ReadFile(file)
	if err != nil {
		log.Warn("PDF 附件读取失败: path=" + file + " error=" + err.Error())
		return ""
	}
	if len(data) == 0 {
		log.Warn("PDF 附件是空的: path=" + file)
		return ""
	}
	return "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(data)
}


func resolveUploadFile(uploads, url string) string {
	if url == "" {
		return ""
	}
	var name string
	if idx := strings.Index(url, "/uploads/"); idx >= 0 {
		name = url[idx+len("/uploads/"):]
	} else if strings.HasPrefix(url, "/") {
		name = url[1:]
	} else {
		name = url
	}
	if q := strings.Index(name, "?"); q >= 0 {
		name = name[:q]
	}
	p := filepath.Clean(filepath.Join(uploads, name))
	if !common.IsWithin(uploads, p) || !isRegularFile(p) {
		return ""
	}
	return p
}

// probeMime 按扩展名探测 MIME。
func probeMime(file string) string {
	n := strings.ToLower(filepath.Base(file))
	switch {
	case strings.HasSuffix(n, ".png"):
		return "image/png"
	case strings.HasSuffix(n, ".jpg"), strings.HasSuffix(n, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(n, ".gif"):
		return "image/gif"
	case strings.HasSuffix(n, ".webp"):
		return "image/webp"
	case strings.HasSuffix(n, ".bmp"):
		return "image/bmp"
	default:
		return "application/octet-stream"
	}
}

// appendAttachments 把附件正文折叠进对应用户消息（参照 grok-build <file_contents> 模式）。
//
// 这是 injectAttachments 的**唯一调用点**。在它之前那条路一直是零调用点，于是
// docs/agentloop-context-storage-and-dataflow.md 记的「附件折叠进用户正文」只写在文档里：
// PDF、文本、代码这些附件到了模型侧只剩一个文件名加一个 /uploads/ 地址。
// 用户上传 PDF 后模型答「我无法读取这份 PDF」，就是这条链接不上的直接后果
// ——不是解析能力的问题（docproc 4ms 就读得出来），是没有任何一处把正文交给它。
//
// 为什么折在**请求**上而不是写回 messages（与 injectAntiAmnesia 同一条纪律）：
//  1. 同一轮的第 2、3… 次模型调用会各自再折一遍，逐轮膨胀；
//  2. 折过的正文会随 messages 落进 chat_events 与消息表，用户自己的气泡里就多出一大段
//     <file_contents> 与行号前缀——那是给模型看的形状，不是给人看的。
//
// 代价说清楚：压缩器量的是 messages 的字符数，看不到这一段（折在这之后）。
// 附件又长又贴近预算时，请求会比压缩预算大出这一段。这是有意的取舍——气泡不许被污染，
// 而 attachTextCap（默认 50000 字符）已经在下面这层把单份附件的贡献钉住了。
func (a *DefaultAgent) appendAttachments(cr *model.ChatRequest) {
	if a == nil || cr == nil {
		return
	}
	// 配置读不到（0/负数）＝不截断：这一层是护栏，不是尺子。
	// 把它当成「上限 0」会把每一份附件都折成一句截断提示——比不折更糟，因为它看起来折过了。
	cap := 1 << 30
	if a.config != nil {
		if v := a.config.AttachTextCap(); v > 0 {
			cap = v
		}
	}
	for i := range cr.Messages {
		m := &cr.Messages[i]
		// 只有 user 消息带附件（图片走视觉通道，由 injectAttachments 内部跳过）。
		if m.Role != model.RoleUser || len(m.Attachments) == 0 {
			continue
		}
		// injectAttachments 的约定是「什么都没折时回空串」，不能拿它直接赋值——
		// 那会把原本的正文抹成空（例如一条只带图片的消息）。
		if folded := a.injectAttachments(m.Content, m.Attachments, cap); folded != "" {
			m.Content = folded
		}
	}
}

// injectAttachments 把通用文件附件折叠进用户正文（参照 grok-build <file_contents> 模式）。
//
// 调用点在 buildChatRequest（appendAttachments）——所有模型调用的共同漏斗。
func (a *DefaultAgent) injectAttachments(text string, atts []jsonx.Object, attachTextCap int) string {
	if len(atts) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(text)
	touched := false
	for _, at := range atts {
		if at == nil {
			continue
		}
		kind := at.Str("kind")
		if kind == "image" {
			continue // 图片由视觉通道单独处理
		}
		// 已经挂成 file 块交给模型的，别再把全文折一遍：同一份素材在请求里出现两遍，
		// 除了撑大请求体，还会让模型以为这是两份不同的文件。
		if at.Str(model.FileDataKey) != "" {
			continue
		}
		name := at.Str("name")
		url := at.Str("url")
		content := at.Str("content")
		if content != "" {
			rc := []rune(content)
			body := content
			if len(rc) > attachTextCap {
				body = string(rc[:attachTextCap]) + "\n…（附件内容已截断，最大 " + strconv.Itoa(attachTextCap) + " 字符）"
			}
			// 按 grok-build 格式：逐行加行号前缀，包裹在 <file_contents> 标签中
			sb.WriteString("\n\n<file_contents id=\"")
			sb.WriteString(at.Str("id"))
			sb.WriteString("\" name=\"")
			sb.WriteString(name)
			if url != "" {
				sb.WriteString("\" url=\"")
				sb.WriteString(url)
			}
			sb.WriteString("\">\n")
			lines := strings.Split(body, "\n")
			for i, line := range lines {
				if i > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(strconv.Itoa(i + 1))
				sb.WriteString("→")
				sb.WriteString(line)
			}
			sb.WriteString("\n</file_contents>")
			touched = true
		} else if url != "" {
			sb.WriteString("\n[附件文件 ")
			sb.WriteString(name)
			sb.WriteString("](")
			sb.WriteString(url)
			sb.WriteString(")")
			touched = true
		}
	}
	if !touched {
		return ""
	}
	return sb.String()
}
