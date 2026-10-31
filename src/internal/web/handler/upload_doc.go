package handler

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 附件正文提取：PDF / Word / Excel / PPT 这四种「字节不是正文」的格式，上传时就交给
// 工具层 doc_read 那同一把注册表（docproc.Default()）读成 Markdown，写进附件的 content。
//
// 为什么必须在**上传时**取，而不是等模型要用的时候再读：
// 附件落到模型侧只有一个 /uploads/up_xxx.pdf 这样的地址，工作区里没有这份文件；
// doc_read 那族工具是按工作区路径取的，模型手上根本没有一条能读到它的路。
// 于是它唯一说得出的话是「我无法读取这份 PDF」——而这份 PDF 其实 4ms 就读得出来
// （有文本层、两页、1279 字）。阅读能力一直是有的，缺的是「谁来读」这一个环节。
//
// 产出与文本类附件走同一条去向：content → 折叠进用户正文
// （见 agent/impl.appendAttachments），在那里才真正到达模型。

const (
	// uploadDocMaxBlocks 单次提取的块数上限（pdf 按页、docx 按段、xlsx 按行、pptx 按段）。
	// 与预览那档（docPreviewMaxBlocks）同口径：一份千页文档不该把整篇 Markdown 塞进一条消息。
	uploadDocMaxBlocks = 3000
	// uploadDocFallbackCap 配置缺席（AttachTextCap() 回 0 或负数）时的正文字符上限。
	// 与 ai.agent.attachTextCap 的出厂值一致——只在「读不到配置」这条兜底里出现，
	// 不是第二把尺子：正常路径的上限永远来自配置。
	uploadDocFallbackCap = 50000
)

// uploadDocExts 走正文提取的扩展名（小写、无点）。
//
// 文本类不在此表：它们的字节本身就是正文，那条路在 upload 里就地走 tryUTF8。
// 旧版 .ppt/.xls 也不在此表：docproc 没有它们的读者，硬塞进来只会换来一次必然失败的解析，
// 用户看到的却是「上传失败」——而它明明上传成功了，只是没人会读。
var uploadDocExts = map[string]bool{"pdf": true, "doc": true, "docx": true, "pptx": true, "xlsx": true}

// docExtOf 文件名命中提取表时回扩展名（小写、无点），否则回空串。
func docExtOf(name string) string {
	i := strings.LastIndex(name, ".")
	if i < 0 || i == len(name)-1 {
		return ""
	}
	ext := strings.ToLower(name[i+1:])
	if uploadDocExts[ext] {
		return ext
	}
	return ""
}

// hydrateAttachmentContent 给「只有地址、没有正文」的文档附件就地补上正文。
//
// 为什么提交这一侧还要兜一道：上传那一跳取不取正文，取的是**当时那份二进制**的行为，
// 而随消息交上来的附件对象可能来自别的出处——老版本上传的那一份（那时 PDF 还不取正文）、
// 「重新生成/重新运行画布」时从库里还原的那一份、或从右侧文件面板直接挂上来的那一份。
// 它们的共同形状是：url 指向 /uploads/up_xxx.pdf，而 content 那一格是空的
// （2026-10-23 那份简历就是这样：整库 134 条消息里唯一带附件的那行，attachments_json
// 只有 116 字节——一个 id 为空、size 为 0、没有 content 的壳）。
// 提交侧照单全收的后果是模型手上只有一行文件名，于是它如实说「本轮消息未带可读正文」
// ——而文件就在盘上，4ms 就读得出来。
//
// 只补**空的**那一格：上传时已经取好的正文原样保留，不重读、不覆盖。
// 文件不在盘上也只按普通文件放过：那句「有这么一份文件」比一句编出来的正文诚实。
func hydrateAttachmentContent(item jsonx.Object, uploadsDir string, maxRunes int) {
	if item == nil || uploadsDir == "" {
		return
	}
	if item.Str("content") != "" || item.Str("kind") == "image" {
		return
	}
	name := uploadsNameOf(item.Str("url"))
	if name == "" || docExtOf(name) == "" {
		return
	}
	abs := filepath.Join(uploadsDir, name)
	if _, err := os.Stat(abs); err != nil {
		return
	}
	content, err := readDocAttachment(abs, maxRunes)
	switch {
	case err != nil:
		// 读不动就把结论写进正文：模型才说得出「这份文档打不开」，而不是「我读不了」
		// ——后者是谎话，它连一个字都没拿到，却把责任推给了自己的能力。
		item.Put("content", "[附件《"+firstNonBlank(item.Str("name"), name)+"》解析失败："+err.Error()+
			"。请让用户在本地确认该文件是否损坏或加密，不要猜测它的内容]")
	case content != "":
		item.Put("content", content)
	}
}

// hydrateAttachmentContents 一批附件逐个补齐（nil 与空切片都直接放过）。
func hydrateAttachmentContents(items []jsonx.Object, uploadsDir string, maxRunes int) {
	for _, it := range items {
		hydrateAttachmentContent(it, uploadsDir, maxRunes)
	}
}

// uploadsNameOf 从 /uploads/up_xxx.pdf 取出文件名。
//
// 非 uploads 路径、空名、带目录分隔符或 .. 的一律拒绝：这一格会被拼进磁盘路径，
// 而它来自请求体——放过一个 ../ 就是一次任意文件读取。
func uploadsNameOf(url string) string {
	const prefix = "/uploads/"
	if !strings.HasPrefix(url, prefix) {
		return ""
	}
	name := url[len(prefix):]
	if name == "" || strings.ContainsAny(name, `/\:`) || strings.Contains(name, "..") {
		return ""
	}
	i := strings.IndexAny(name, "?#")
	if i >= 0 {
		name = name[:i]
	}
	return name
}

// readDocAttachment 读一份文档附件的正文（PDF / Word / Excel / PPT 的本地文本层）。
//
// 两种「没正文」必须分开，否则用户与模型都会拿到一个没有归因的空：
//   - 返回 ("", nil)   ⇒ 这份文件没有读者（旧版二进制、或扩展名不归 docproc 管），按普通文件处理；
//   - 返回 ("", err)   ⇒ 有读者却读不动（文件损坏、加密、不是真 PDF），**必须说出去**。
//     静默给空正文，模型会把它读成「这份文档里没有字」并接着往下编。
//
// warnings 拼在正文尾部而不是丢掉：扫描件那一句「没有文本层，需要 OCR」就在 warnings 里，
// 收起来等于让模型替用户猜为什么里面没字。
//
// PDF 与 doc/docx/pptx/xlsx 一样，上传时就交给 docproc 读成 Markdown 并写进 content：
// 模型提交时这份正文会被折叠进用户消息（<file_contents>），模型直接读到 PDF 内容，
// 无需再调工具——与 omlx「附加文档」把文档转成 Markdown 内联进提示词的做法一致。
// 仍保留 pdf_to_markdown 工具，用于读取工作区路径下的 PDF（附件 PDF 已自动内联，不必再调）。
func readDocAttachment(abs string, maxRunes int) (string, error) {
	if maxRunes <= 0 {
		maxRunes = uploadDocFallbackCap
	}
	// 支不支持交给注册表判：与 doc_read、files/doc 用的是同一个 Pick。
	// 在这里再抄一份扩展名清单，就多一次「工具能读而上传说不行」的分叉机会。
	if _, err := docproc.Default().Pick(dpi.CapRead, dpi.ExtOf(abs)); err != nil {
		return "", nil
	}
	res, rerr := docproc.Default().Read(abs, dpi.ReadOptions{MaxBlocks: uploadDocMaxBlocks})
	if rerr != nil {
		return "", rerr
	}
	md := strings.TrimSpace(res.Markdown)
	if len(res.Meta.Warnings) > 0 {
		var b strings.Builder
		b.WriteString(md)
		b.WriteString("\n\n---\n\n**解析提示**")
		for _, w := range res.Meta.Warnings {
			b.WriteString("\n- ")
			b.WriteString(w)
		}
		md = b.String()
	}
	if md == "" {
		// 有读者、不报错、也没有一个字：这是「这份文档是空的」这个事实本身，
		// 不能回空串（上游会把空串当成「没有正文可取」再退回普通文件那条路）。
		md = "[该文档没有可提取的正文]"
	}
	return clipDocText(md, maxRunes), nil
}

// clipDocText 按**字符**截断，并把「截断了」这件事写进正文尾部。
//
// 尾部那句不是装饰：模型读到半截合同，会把剩下的部分当成不存在（少掉的往往正是违约责任那一节）。
// 上限里已经留出这句话的位置——否则「上限 N 字符」的产出会超过 N，下游注入那一层
// （ai.agent.attachTextCap）会再截一次，正好把提示语切在中间。
func clipDocText(s string, maxRunes int) string {
	rc := []rune(s)
	if len(rc) <= maxRunes {
		return s
	}
	note := "\n\n…（附件正文过长，已截断，上限 " + itoa(maxRunes) + " 字符）"
	keep := maxRunes - len([]rune(note))
	if keep < 0 {
		keep = 0
	}
	return string(rc[:keep]) + note
}
