package handler

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// UploadHandler 通用文件上传 / 回看。对应 Java com.mowen.chatroom.web.handler.UploadHandler。
type UploadHandler struct {
	config cfg.ConfigService
}

const uploadMaxSize = 50 << 20 // 50MB

func NewUploadHandler(config cfg.ConfigService) *UploadHandler {
	return &UploadHandler{config: config}
}

func (h *UploadHandler) Register(r *services.Router) {
	r.Post("/api/ai/uploads", h.upload)
	r.Get("/uploads/:file", h.serve)
}

func (h *UploadHandler) upload(c *services.Ctx) error {
	// 限制请求体总大小，防止客户端上传无上限导致内存/磁盘耗尽（DoS 向量）。
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, uploadMaxSize)
	// 无论成功或 panic，都清理 ParseMultipartForm 落盘的临时文件（超过内存阈值的 part 会写临时文件且不自动删除）。
	defer func() {
		if c.R.MultipartForm != nil {
			c.R.MultipartForm.RemoveAll()
		}
	}()
	if err := c.R.ParseMultipartForm(uploadMaxSize); err != nil {
		panic(common.ErrBadRequest("仅支持 multipart/form-data 上传: " + err.Error()))
	}
	files := c.R.MultipartForm.File["file"]
	if len(files) == 0 {
		panic(common.ErrBadRequest("未接收到文件"))
	}
	dir := h.config.UploadsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		rethrow(err, "创建 uploads 目录失败")
	}
	arr := jsonx.NewArray()
	for _, fh := range files {
		if fh.Size > uploadMaxSize {
			panic(common.ErrBadRequest("文件过大（上限 50MB）: " + fh.Filename))
		}
		src, oerr := fh.Open()
		if oerr != nil {
			rethrow(oerr, "打开上传文件失败")
		}
		data := make([]byte, fh.Size)
		if _, rerr := src.Read(data); rerr != nil && rerr.Error() != "EOF" {
			src.Close()
			rethrow(rerr, "读取上传文件失败")
		}
		src.Close()
		id := "up_" + common.IDOf("f")[3:] + extOf(fh.Filename, fh.Header.Get("Content-Type"))
		if strings.Contains(id, "/") || strings.Contains(id, "\\") {
			panic(common.ErrBadRequest("非法文件名"))
		}
		dst := filepath.Join(dir, id)
		if !strings.HasPrefix(dst, filepath.Clean(dir)+string(os.PathSeparator)) && dst != filepath.Clean(dir) {
			panic(common.ErrBadRequest("非法文件名"))
		}
		if werr := os.WriteFile(dst, data, 0o644); werr != nil {
			rethrow(werr, "写入上传文件失败")
		}
		o := jsonx.NewObject()
		o.Put("id", id)
		o.Put("url", "/uploads/"+id)
		o.Put("name", fh.Filename)
		o.Put("mime", fh.Header.Get("Content-Type"))
		o.Put("size", len(data))
		// 文本类附件：返回 content 供 injectAttachments 注入到 prompt（参照 grok-build <file_contents> 模式）
		if isTextMime(fh.Header.Get("Content-Type")) || isTextExt(fh.Filename) != "" {
			if utf8Content := tryUTF8(data); utf8Content != "" {
				o.Put("content", utf8Content)
				o.Put("kind", "file")
			}
		} else if docExtOf(fh.Filename) != "" {
			// 非文本但「有正文」的文档（doc/docx/pptx/xlsx）：上传时就取成 Markdown。
			// 必须在此时取的理由见 upload_doc.go —— 模型手上只有 /uploads/ 地址，没有能读到它的工具路径。
			// （PDF 不走这条路：它的结构化转换改由 pdf_to_markdown 工具按需完成。）
			content, derr := readDocAttachment(dst, h.config.AttachTextCap())
			o.Put("kind", "file")
			switch {
			case derr != nil:
				// 有读者却读不动：把结论写进正文，模型才说得出「这份文档打不开」而不是「我读不了」。
				// 后者是谎话——它连这份文件一个字都没拿到，却把责任推给了自己的能力。
				o.Put("content", "[附件《"+fh.Filename+"》解析失败："+derr.Error()+
					"。请让用户在本地确认该文件是否损坏或加密，不要猜测它的内容]")
				log.Warn("附件正文提取失败 " + fh.Filename + ": " + derr.Error())
			case content != "":
				o.Put("content", content)
				log.Info("附件正文提取成功 " + fh.Filename + " (" + itoa(len([]rune(content))) + " 字)")
			default:
				// 没有正文读者（例如旧版 .ppt/.xls 落到了这张表之外）：仍是普通文件附件，
				// 模型只知道「有这么一份文件」，不会假装读过。
				log.Info("附件无正文读者，按普通文件处理 " + fh.Filename)
			}
		}
		arr.Add(o)
		log.Info("上传文件 " + id + " (" + fh.Header.Get("Content-Type") + ", " + itoa(len(data)) + "B)")
	}
	data := jsonx.NewObject()
	data.Put("items", arr)
	c.Ok(data)
	return nil
}

func (h *UploadHandler) serve(c *services.Ctx) error {
	name := c.Param("file")
	if isBlank(name) || strings.Contains(name, "..") || strings.Contains(name, "/") || strings.Contains(name, "\\") {
		c.Write(404, "text/plain; charset=utf-8", []byte("Not Found"))
		return nil
	}
	dir := h.config.UploadsDir()
	file := filepath.Join(dir, name)
	if !strings.HasPrefix(file, filepath.Clean(dir)+string(os.PathSeparator)) && file != filepath.Clean(dir) {
		c.Write(404, "text/plain; charset=utf-8", []byte("Not Found"))
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		c.Write(404, "text/plain; charset=utf-8", []byte("Not Found"))
		return nil
	}
	c.Write(200, uploadMime(name), data)
	return nil
}

func extOf(filename, mime string) string {
	m := strings.ToLower(mime)
	switch {
	case strings.Contains(m, "png"):
		return ".png"
	case strings.Contains(m, "jpeg"), strings.Contains(m, "jpg"):
		return ".jpg"
	case strings.Contains(m, "gif"):
		return ".gif"
	case strings.Contains(m, "webp"):
		return ".webp"
	case strings.Contains(m, "bmp"):
		return ".bmp"
	case strings.Contains(m, "svg"):
		return ".svg"
	}
	if filename != "" {
		if dot := strings.LastIndex(filename, "."); dot >= 0 {
			e := strings.ToLower(filename[dot+1:])
			if e != "" && !strings.Contains(e, "/") {
				return "." + e
			}
		}
	}
	return ".bin"
}

func uploadMime(name string) string {
	return mimeOf(name)
}

// isTextMime 判断 MIME 类型是否为文本类（可安全注入 prompt）。
func isTextMime(mime string) bool {
	m := strings.ToLower(mime)
	prefixes := []string{"text/", "application/json", "application/xml", "application/javascript",
		"application/x-javascript", "application/typescript", "application/x-typescript",
		"application/xhtml", "application/ld+json", "application/yaml", "application/x-yaml"}
	for _, p := range prefixes {
		if strings.HasPrefix(m, p) {
			return true
		}
	}
	return false
}

// isTextExt 通过文件扩展名判断是否为文本类（兜底：当 MIME 不可靠时使用）。
func isTextExt(filename string) string {
	textExts := map[string]bool{
		"html": true, "htm": true, "css": true, "js": true, "mjs": true, "cjs": true,
		"ts": true, "tsx": true, "jsx": true, "vue": true, "svelte": true,
		"xml": true, "svg": true, "md": true, "markdown": true, "txt": true,
		"csv": true, "tsv": true, "ini": true, "cfg": true, "conf": true,
		"yaml": true, "yml": true, "toml": true, "json": true, "json5": true,
		"sql": true, "sh": true, "bash": true, "zsh": true, "fish": true,
		"bat": true, "cmd": true, "ps1": true, "py": true, "rb": true, "java": true,
		"go": true, "rs": true, "c": true, "cpp": true, "h": true, "hpp": true,
		"cs": true, "php": true, "swift": true, "kt": true, "kts": true,
		"scala": true, "r": true, "lua": true, "pl": true, "pm": true,
		"log": true, "env": true, "dockerfile": true, "makefile": true,
		"gitignore": true, "editorconfig": true, "prettierrc": true,
		"eslintrc": true, "babelrc": true, "gradle": true, "properties": true,
	}
	if dot := strings.LastIndex(filename, "."); dot >= 0 {
		ext := strings.ToLower(filename[dot+1:])
		if textExts[ext] {
			return ext
		}
	}
	return ""
}

// tryUTF8 尝试将字节切片解码为 UTF-8 文本。非 UTF-8 或含大量控制字符时返回空串。
func tryUTF8(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	// 快速检查：如果前几个字节就是非法 UTF-8，直接跳过
	if !utf8.Valid(data) {
		return ""
	}
	s := string(data)
	// 控制字符比例过高 → 可能是二进制伪装
	ctrlCount := 0
	for _, r := range s {
		if r < 32 && r != '\t' && r != '\n' && r != '\r' {
			ctrlCount++
		}
	}
	if len(s) > 0 && ctrlCount*100/len(s) > 10 {
		return ""
	}
	return s
}
