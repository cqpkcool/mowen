package handler

// 候选工具清单的「按域分组」：AI 新建角色预设时，进 prompt 的那份清单不再是 96 行扁平列表，
// 而是一域一节、每节带一句「什么角色用得上」。
//
// 为什么要分组（不是排版好看）：扁平清单把两件事藏起来了——
//   1. 同名前缀的一族（browser_* 23 枚、desktop_* 17 枚）在扁平列表里彼此相邻，模型会
//      「顺手多给两枚同族的」，纯文案角色因此拿到一整套浏览器控制；
//   2. 模型看不到「这一族是给谁的」，只能从名字猜。给一句归属说明，选错域的概率比给 96 行描述低。
//
// 域表是这张文件里唯一的一份事实。同包的 role_preset_domain_fence_test.go 逐颗问一遍注册表：
// 任何一颗可见工具落不进已知域就红。所以「新增一颗工具忘了登记」不会静默变成「未分类」
// 混进 prompt——运行时确实会归进未分类兜底（不登记也得让模型看得见它），但那条测试会立刻点名。

import "strings"

// presetToolDomain 一个工具域：标识 + 进 prompt 的标题 + 一句归属说明。
type presetToolDomain struct {
	// Key 域标识，只被 presetToolDomainOf 与围栏测试使用，不进 prompt 正文。
	Key string
	// Title 进 prompt 的小节标题（中文，模型看得见）。
	Title string
	// Fit 一句「什么角色用得上」：模型据此判断该不该把这个域的工具给当前角色。
	Fit string
}

// presetToolDomains 有序域表。顺序就是进 prompt 的节序：先每个角色几乎都要的通用域，
// 再按「越窄的用途越靠后」排，让模型先看到大概率相关的那几节。
var presetToolDomains = []presetToolDomain{
	{"files", "工作区文件读写", "要产出或修改磁盘上的文件：几乎所有会交付成品的角色都要。"},
	{"terminal", "命令与后台任务", "要跑命令、构建、起服务、看测试输出。给开发/测试类角色，不给纯写作角色。"},
	{"planning", "任务清单与上下文回忆", "要多步推进或回看历史结论。给需要自己拆步骤的角色。"},
	{"browser", "浏览器操作", "要打开网页、点页面、取 DOM、跑前端 E2E。给前端与网页验证类角色。"},
	{"desktop", "本机桌面自动化", "要截屏、操作窗口、移动鼠标、敲键盘、读写剪贴板。给桌面自动化类角色。"},
	{"uia", "Windows 控件树", "要按控件精确读窗口结构并点击。给桌面自动化类角色的补充手段。"},
	{"doc", "文档正文读写", "要读或写 .doc/.docx 的正文与补丁。给文档处理类角色。"},
	{"word", "Word 排版", "要按命名样式排版、设置版式。给 Word 排版交付类角色。"},
	{"pdf", "PDF 处理", "要合并、拆分、压缩 PDF 或抽取其中文字。"},
	{"image", "位图处理", "要改尺寸、转格式、压缩、拼图（含批量）。给需要出图或整理图片的角色。"},
	{"ps", "PS 出图与 PSD", "要绘制/遮罩/调色，或读写 PSD 图层。给平面设计类角色。"},
	{"media", "音视频处理", "要转码、抽帧、剪辑、提取音轨。"},
	{"yolo", "YOLO 目标检测与训练", "要检测图片上的目标、生成 YOLO 标注、整理训练数据集或真跑一次微调。给视觉/模型训练类角色。"},
	{"localai", "本地 AI 引擎", "要识别图片上的文字，或做语义检索。"},
	{"agents", "系统自身维护", "要新建员工或新建角色预设。只给「智能体管理」这一类角色。"},
}

// presetToolDomainUncategorized 兜底域名：注册表里出现、但本文件没登记的工具进这一节。
// 运行时归进兜底而不是丢掉（不登记也得让模型看得见），但围栏测试会因它红——两头都要成立。
const presetToolDomainUncategorized = "uncategorized"

// presetToolDomainExact 按名字精确归域的工具。
//
// 为什么大部分要精确列而不是靠前缀：read_file 与 write_file 之间没有共同前缀，而
// image_ocr（本地 AI 引擎）与 image_resize（位图处理）共享同一个 image_ 前缀却不同域。
// 精确列表唯一的好处就是「新增一颗工具必须在这里登记一次」，那次登记就是围栏的落点。
var presetToolDomainExact = map[string]string{
	"read_file": "files", "write_file": "files", "create_files": "files", "create_dirs": "files",
	"list_dir": "files", "grep": "files", "search_replace": "files",

	"run_terminal_cmd": "terminal", "get_task_output": "terminal", "kill_task": "terminal", "list_tasks": "terminal",

	"todo_write": "planning", "recall_context": "planning",

	"doc_extract_text": "doc", "doc_read": "doc", "doc_patch": "doc", "doc_write": "doc",
	"word_edit": "word", "word_format": "word", "word_typeset": "word", "word_apply_template": "word",

	"image_compress": "image", "image_convert": "image", "image_resize": "image", "image_info": "image",
	"image_stitch": "image", "image_compress_batch": "image", "image_resize_batch": "image",
	"image_convert_batch": "image",

	"image_draw": "ps", "image_mask": "ps", "image_adjust": "ps",
	"psd_read": "ps", "psd_layer_export": "ps", "psd_edit": "ps",

	"audio_convert": "media",

	"image_ocr": "localai", "semantic_search": "localai",

	"create_worker": "agents", "create_role_preset": "agents",

	// 简历相关（doc_proc 一族）：render_resume 把 resume.json 喂进纯 HTML 模板渲染出
	// resume.html；html_to_pdf 把那份内联样式 HTML 无头打印成 PDF；ppt_write 把简历内容写成
	// 可放映的演示文稿。三者都产文档类交付物，归进「文档正文读写」域让文档处理类角色看得见。
	"render_resume": "doc", "html_to_pdf": "pdf", "ppt_write": "doc",
}

// presetToolDomainPrefixes 只有这几族适合按前缀归域：browser_ / desktop_ / uia_ / video_ / pdf_ / yolo_
// 这几族的名字全是「前缀 + 动作」，新增一枚同族工具天然属于这一域，不该逼着这里再登记一次。
var presetToolDomainPrefixes = []struct {
	prefix string
	domain string
}{
	{"browser_", "browser"},
	{"desktop_", "desktop"},
	{"uia_", "uia"},
	{"video_", "media"},
	{"pdf_", "pdf"},
	{"yolo_", "yolo"},
}

// presetToolDomainOf 一颗工具名属于哪个域；没登记过的返回 presetToolDomainUncategorized。
//
// 精确表优先于前缀表：image_ocr 与 image_draw 都以 image_ 开头，靠的正是精确表把它们分开。
func presetToolDomainOf(name string) string {
	if d, ok := presetToolDomainExact[name]; ok {
		return d
	}
	for _, p := range presetToolDomainPrefixes {
		if strings.HasPrefix(name, p.prefix) {
			return p.domain
		}
	}
	return presetToolDomainUncategorized
}

// presetDomainTitle 域标识 → 进 prompt 的标题；未知/未登记域统一走兜底标题。
func presetDomainTitle(key string) string {
	for _, d := range presetToolDomains {
		if d.Key == key {
			return d.Title
		}
	}
	return "未分类"
}

// presetDomainFit 域标识 → 那句归属说明；未登记域给一句如实的话，不编一条看起来像理由的理由。
func presetDomainFit(key string) string {
	for _, d := range presetToolDomains {
		if d.Key == key {
			return d.Fit
		}
	}
	return "（这一域没有归属说明，按名字自行判断它适合什么角色）"
}
