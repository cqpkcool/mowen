package handler

// 画布上「Word 样式加载」那格的面板上传口子（全仓唯一一条为模板开的写路由）。
//
// 2026-10-20 用户裁定改判：上传**不再落盘**。旧形状是「把 .docx 写进工作目录的 .tb-uploads/，
// 节点执行时每次现读文件」；新形状是「收下字节 → 当场读出样式表 → 把整张快照原样递回面板，
// 由前端写进节点的 workConfig.templateStyles，原始 .docx 一个字节都不留在盘上」。
// 节点执行时优先读这份内嵌快照（见 nodes/word_template.go 的内嵌分支），
// 不再每次去工作目录里翻文件——省掉每一次的扫描与解压，也免得「模板文件被挪走/删掉」静默改变行为。
//
// 这条路由的形状仍然刻意收窄（本仓所有产品接口都不带鉴权，每多一条可达路径就多一个面）：
//  1. 只有写、没有读：没有任何 GET 能取回样式快照之外的东西。快照本身是上传请求的回执，
//     不是一条常驻的读出口。
//  2. 只认 .docx：模板节点只读得动 .docx 的样式表。收下 .pdf/.doc 只会得到「明明传上来了、
//     保存了却还是老样子」，而那句话看起来像用户没传。
//  3. 不落盘：文件字节只进临时文件（读样式表必需一个路径），读完立刻删；工作目录自始至终不被触碰，
//     也就不存在「上传目录」这一格。文件名只作展示（快照里的 Source），同样过 kb.SafeUploadName
//     那三道闸（取 basename、超长名、Windows 保留名），保证节点产出里引用的来源名字是干净的。
//  4. 不碰知识库那条链：不切块、不嵌入、不建台账、不要求 Qdrant 就绪。模板要的只是「样式表」，
//     把两份需求挤一条路由的代价是「没装向量库就没法传模板」。

import (
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/kb"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// wtTemplateField 模板文件在 multipart 里的字段名。三处出处（面板 FormData.append 的那枚、
// 这里取的那枚、web 包围栏钉的那枚）必须拼出同一个字符串：拼错的那一头的形状是
// 「前端确实传了、后端收到零枚」，而零枚那句报错长得像「用户没选文件」，谁也不会去查接线。
const wtTemplateField = "files"

// wtTemplateBodyMax 一次请求的总量上限，只护住这个进程：没有它，一次「把整个模板库拖进来」
// 的提交会把全部字节同时读进内存。单份上限另有一枚（见 wtTemplateFileMax），撞在总量上得到的是
// 一句「请求体过大」而不是逐份点名的文案，所以两份都要判。
const wtTemplateBodyMax = 64 << 20

// wtTemplateFileMax 一份模板的大小上限。带图与字体的真 .docx 能到几十 MB，32MB 覆盖得住
// 常见的企业模板；超出的是「这份不该整个当模板」（多半是成品文档而不是模板），逐份点名比整批拒绝好。
const wtTemplateFileMax = 32 << 20

// wtTemplateExt 唯一认的扩展名（口径与模板节点同源：那一层只读得动 .docx 的 styles.xml）。
const wtTemplateExt = ".docx"

// uploadTemplates 收一批 .docx，逐份读出样式表，把快照整批递回面板。
//
// 回执里每份带四个字段：name（展示名，即快照里的 Source）、bytes（原文件大小）、
// styleCount（样式表里段落/字符族的条数，面板那句「已读取几条」用它）、styles（整张
// StyleTemplate 的 JSON——前端**原样**存进 workConfig.templateStyles，不解析、不重组，
// 节点执行时用同一段 JSON 解回同一份结构，中间不存在第二把转换尺）。
//
// 整批先验判据再读数：一份不合格整批退回（半批成功的账面形状是「回执说传了两份、
// 节点里只存了一份」）。读数失败同样整批退回并点名那一份——快照存了一半的坏模板，
// 比整批报错难查得多。
func (h *AgentLoopHandler) uploadTemplates(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	// 不再解析工作目录：这条路由已经不往盘上写任何东西，员工存在性是唯一要核对的账
	//（回执里的快照跟着这个请求走，跟目录无关）。

	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, wtTemplateBodyMax)
	defer func() {
		if c.R.MultipartForm != nil {
			c.R.MultipartForm.RemoveAll()
		}
	}()
	if err := c.R.ParseMultipartForm(wtTemplateBodyMax); err != nil {
		panic(common.ErrBadRequest("模板上传要用 multipart/form-data，且单次总量不超过 " +
			strBytes(wtTemplateBodyMax) + "：" + err.Error()))
	}
	hdrs := c.R.MultipartForm.File[wtTemplateField]
	if len(hdrs) == 0 {
		panic(common.ErrBadRequest("没有收到模板文件——请在面板里选择至少一份 .docx"))
	}
	// 先整批验判据再读数：扩展名/大小/名字三关都过了才碰第一个字节。
	names := make([]string, 0, len(hdrs))
	for _, fh := range hdrs {
		name, why := wtTemplateAccept(fh)
		if why != "" {
			panic(common.ErrBadRequest(why))
		}
		names = append(names, name)
	}
	templates := jsonx.NewArray()
	for i, fh := range hdrs {
		src, err := fh.Open()
		if err != nil {
			rethrow(err, "打开上传的模板失败: "+names[i])
		}
		data, err := io.ReadAll(src)
		_ = src.Close()
		if err != nil {
			rethrow(err, "读取上传的模板失败: "+names[i])
		}
		tpl, err := wtStylesSnapshot(data, names[i])
		if err != nil {
			// 读不动（不是 zip、缺 styles.xml）是「这份不合用」，用户能自己换一份再传：
			// 400 原话递出，包成 500 等于告诉人家「传不上去是服务器的错」。
			panic(common.ErrBadRequest("「" + names[i] + "」读不出样式表：" + err.Error() +
				"——整批退回，没有保存任何一份"))
		}
		// styles 是整张 StyleTemplate 的 JSON 文本：前端原样存、节点原样读，
		// 两头解回的是同一个结构，键名只有 encoding/json 这一处出处。
		snapshot, err := json.Marshal(tpl)
		if err != nil {
			rethrow(err, "样式表快照序列化失败: "+names[i])
		}
		templates.Add(jsonx.NewObject().
			Put("name", names[i]).
			Put("bytes", int64(len(data))).
			Put("styleCount", len(tpl.Styles)).
			Put("styles", string(snapshot)))
	}
	c.Ok(jsonx.NewObject().Put("templates", templates))
	return nil
}

// wtStylesSnapshot 从内存里的一段 .docx 字节读出样式表。
//
// wordproc 的读侧只吃路径（zip 打开按文件定位），所以字节先落一枚暂存文件、读完立刻删：
// 临时文件住 common 的暂存中枢（<数据根>/temp，2026-10-27）、用完即走，工作目录与
// .tb-uploads 那一格从头到尾不被创建。
// Source 一格必须改写成展示名——读侧按路径取的是临时文件名，原样带进快照的话，
// 节点产出里「模板：mowen-wt-123456.docx」谁也认不出是哪一份。
func wtStylesSnapshot(data []byte, display string) (*spi.StyleTemplate, error) {
	tmp, err := common.MkdirTemp("mowen-wt")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(tmp, "src.docx")
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	tpl, err := wordproc.Default().ReadStyles(path)
	if err != nil {
		return nil, err
	}
	tpl.Source = display
	return tpl, nil
}

// wtTemplateAccept 一份上传文件的准入判据，返回 (展示名, 拒绝理由)。
//
// 三条判据各管一种静默：扩展名管「这一份节点读不读得动」，大小管「一份成品文档被当成模板整个读进内存」，
// SafeUploadName 管「展示名干净」（取 basename、拒 Windows 保留名——名字如今只进快照的 Source
// 与节点产出，不落盘，但节点产出里引用一个带 ../ 的来源名同样让人查不到北）。
// 判据只看原始文件名的扩展名，不在净化之后再判一次：SafeUploadName 只取 basename、不动扩展名，
// 原始名带分隔符时 filepath.Ext 会从末端往前扫到分隔符就停，两处判据永远同值——多判一次是死分支，
// 而多一个分支就多一处「改了也没人发现」的格子。
func wtTemplateAccept(fh *multipart.FileHeader) (string, string) {
	if ext := strings.ToLower(filepath.Ext(fh.Filename)); ext != wtTemplateExt {
		return "", "只接受 .docx 模板（收到的是「" + fh.Filename + "」，扩展名是 " + wtExtName(ext) +
			"）。模板节点只读得动 .docx 里的样式表，传别的格式只会得到一份永远用不上的文件"
	}
	if fh.Size > wtTemplateFileMax {
		return "", "这份模板有 " + strBytes(fh.Size) + "，超过单份上限 " + strBytes(wtTemplateFileMax) +
			"（「" + fh.Filename + "」）——这一格要的是模板，不是整本成品文档"
	}
	name, err := kb.SafeUploadName(fh.Filename)
	if err != nil {
		return "", "模板文件名不合法：" + err.Error()
	}
	return name, ""
}

// wtExtName 把 filepath.Ext 的结果念给人看：空串那一份说「没有扩展名」，
// 因为报错里出现「扩展名 」（中间一个空格）比缺这一段更难读。
func wtExtName(ext string) string {
	if ext == "" {
		return "没有扩展名"
	}
	return ext
}
