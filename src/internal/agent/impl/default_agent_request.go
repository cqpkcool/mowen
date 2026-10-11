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
	uploads := filepath.Join(a.config.RootDir(), "uploads")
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

// resolveUploadFile 从 url 解析出 uploads 目录下的真实文件路径，越界或非常规文件返回 ""。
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

// injectAttachments 把通用文件附件折叠进用户正文（参照 grok-build <file_contents> 模式）。
//
// 当前零调用点但保留：docs/agentloop-context-storage-and-dataflow.md 把「附件折叠进用户正文」
// 记为现行数据流；调用点缺失是待查的行为缺口，不是死码 —— 别在死码清理里顺手删掉。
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
			sb.WriteString("\n\n<file_contents name=\"")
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
