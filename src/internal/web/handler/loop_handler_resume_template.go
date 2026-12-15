package handler

// 节点弹窗「模板」那一栏（原画布工具栏上的「简历模板」面板，2026-10-21 搬进节点里）的后端出口：
// 列模板、按数据预览渲染、上传文档（交后台 agent 整理成模板）、改源码、删模板、移动模板。
//
// 全仓唯一一组为简历模板开的读写路由（与 Word 样式上传同源思路：产品接口都不带鉴权，
// 每多一条可达路径就多一个面，所以这一组刻意收窄）：
//  1. 列表只读、预览只读：list / preview 不发任何写，不碰磁盘。
//  2. 上传只收一份**文档**（2026-10-23 起是 .html/.htm/.pdf/.docx/.pptx 四种，.ppt 另给一句点名
//     解法的拒绝语）：收下的不是原样落盘的文件，而是 <数据根>/template/ 里一对同主干的
//     `<id>.html`（模板语法）+ `<id>.schema.json`（数据规则）。先由 tplimport.ToHTML 把这份文档转成 HTML
//     （PDF 逐页转图交给视觉模型还原，Word / PPT 走本地排版引擎，HTML 原样采用），
//     再由 tplimport 那条不走画布的 agent 循环整理成模板（见 uploadResumeTemplates 顶部）；
//     规则由后端按落盘那一份模板字节现推后立刻写盘（2026-10-26 用户裁定：新建模板＝模板 + 规则两份）。
//     ⚠ 不再写 `<id>.json` 那份配套数据（同日裁定「预览示例不需要，砍掉」）：盘上存量那几份
//     只在删模板时顺带清掉，界面上不再读它。
//  3. 出厂那 9 套不可删：它们现在也住在这棵树里（启动时从 go:embed 释放成 内置/ 那一层的真文件，
//     只补缺失、从不覆盖），删掉只会得到「下次启动又长回来一份」——界面上读起来就是「删了没删」。
//     删的时候那一对一起删——留下孤儿 `.json`，下次同名模板传进来就会带上上一份的数据。
//  4. 落盘位置固定在**数据根**下的 template/（2026-10-24 改址：原来是每个员工一份工作目录下的
//     resume-templates/，换一个员工就看不到自己刚传的那份）：这一处目录是画布执行链路的一部分——
//     节点弹窗「模板」那一栏选中的 id 就由 loop/nodes 的 resolveResumeTemplate 从这里读。
//     所以解目录必须与节点侧同一只手（render.ResumeLibraryBase）：换成另一套货币，面板列得出的模板
//     节点读不到，「选了没生效」就成了一条没有回执的静默失败。
//     画布上那颗 render_resume 工具另有一条路（模型临时传的 .html 路径），两边不共享一份账。

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/template/htmlfmt"
	"github.com/mowen/mowen-go/src/internal/template/render"
	"github.com/mowen/mowen-go/src/internal/template/tplimport"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// resumeTplField 上传文件在 multipart 里的字段名（与面板 FormData.append 的那一枚同源）。
const resumeTplField = "files"

// resumeTplNameField 同一份 multipart 里那句「模板名称」的字段名（2026-10-24 新增，可空）。
// 它决定落盘那一对（<名>.html + <名>.json）叫什么，也就是面板列表上那一行的名字；
// 留空时回落成上传文档的文件名（去扩展名）——见 resumeTplNameOf。
const resumeTplNameField = "name"

// resumeTplPromptField 同一份 multipart 里那句用户提示词的字段名（可空）。
// 它进 tplimport 的用户消息：同一份文档，「保留双栏」与「联系方式放右上角」整理出来的模板不同。
const resumeTplPromptField = "prompt"

// resumeTplSpecField 同一份 multipart 里那一份「怎么写」说明书的字段名（可空，2026-10-25 新增）。
//
// 它与 prompt 是两格、不能合成一格：prompt 说的是「这一份文档要整理成什么样」（每次上传都不同），
// spec 说的是「模板与配套数据该按什么规矩写」（一份说明书，弹窗里默认显示、可整份改写）。
// 留空＝按 tplimport.DefaultSpec() 执行——空白是误操作，不是「不要规矩」（理由见 prompt.go 的 specText）。
const resumeTplSpecField = "spec"

// resumeTplToolsField 同一份 multipart 里「这一趟允许调用哪些工具」的那几格（可空，2026-10-27 新增）。
//
// 空＝那一维**不开**，而不是「开着一颗都不给」：旧客户端与 e2e 夹具从不发这一格，
// 那一刻下发清单与轮数形状必须与加这一维之前逐字节相同（判据在 tplimport.withTools）。
// 一次上传只发一份文档、也只发一组工具名，所以取的是 Value 里的那一串，不碰 File。
const resumeTplToolsField = "tools"

// resumeTplBodyMax 一次上传的总量上限，只护住这个进程：没有它，一次「把整个模板库拖进来」
// 的提交会把全部字节同时读进内存。
const resumeTplBodyMax = 32 << 20

// resumeTplFileMax 一份文档的大小上限（纯 HTML 远到不了这个值，超了多半是传错了文件）。
//
// 它与 tplimport.MaxHTMLBytes 是两道不同的闸：这一道护内存，那一道管「整份文档要原样进提示词」，
// 所以后者小得多。真传进一份带内联 base64 图片的文档，报死理由由那一侧给（点名把图片改成外链）。
const resumeTplFileMax = 8 << 20

// resumeTplExts 认的扩展名（2026-10-23 起不再只收 HTML）。
//
// .html 与 .htm 两枚一起收，是因为面板的文件框本来就两枚都让选：
// 只收 .html 会让一份内容完全一样的 .htm 莫名被拒，而用户看不出区别在哪。
//
// .pdf / .docx / .pptx 这三枚走的是「先转成 HTML 再整理」（见 tplimport.ToHTML）：
// 用户手上的简历多半不是 HTML，让这一格只收 HTML 等于把「先自己导一版网页」这件事
// 推给他，而导出那一版本来就带着导出工具的毛病（样式类名一坨、字体写死）。
// .ppt（旧二进制）也在列，为的是给它一句**点名解法**的拒绝语（另存为 .pptx）——
// 不收它，用户只会看到「这个文件选不了」，看不出差在哪一步。
var resumeTplExts = []string{".html", ".htm", ".pdf", ".docx", ".pptx", ".ppt"}

// resumeTplBaseDir 模板库的根目录：**数据根**（其下的 template/ 才是那一层）。
//
// 2026-10-24 起不再按员工分家（旧状是「该员工的工作目录」，换一个员工就看不到自己刚传的那份）。
// 出厂那 9 份对哪个员工都一视同仁，新增的也该一视同仁。
// 规则取自 render.ResumeLibraryBase（与执行链路 loop/nodes 的 resolveResumeTemplate 同一只手）：
// 面板列得出的模板节点读不到，就是「选了没生效」这条静默失败的起手式。
func (h *AgentLoopHandler) resumeTplBaseDir() string {
	if h.owner == nil || h.owner.config == nil {
		return ""
	}
	return render.ResumeLibraryBase(h.owner.config.RootDir())
}

// resumeTplLegacyBases 旧口径下那几处模板库（每个员工工作目录下的 resume-templates/）。
// 只给搬迁用（见 migrateResumeTemplates）：改址之后旧位置没人再去读，但里面的文件是唯一一份原件。
// 数据根自己那一层 resume-templates/ 不在这里——调用方把 base 也追进旧址清单（库根改名那一条）。
func (h *AgentLoopHandler) resumeTplLegacyBases() []string {
	if h.owner == nil || h.owner.config == nil {
		return nil
	}
	ws := h.owner.config.Workspace()
	list, err := h.owner.WorkersDao().List()
	if err != nil || len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, w := range list {
		if w == nil {
			continue
		}
		if d := common.ResolveWorkerWorkingDir(w.WorkingDir, w.Name, ws); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// migrateResumeTemplates 一次进程只跑一趟的**出厂释放（含搬进 内置/）+ 旧库搬迁**（列模板库时懒触发）。
//
// 释放排在搬迁之前，这一条顺序的理由在下面的调用点；两边都只记日志不抛错：
// 出厂件没补齐时读那一份会惰性再补一次（render.TemplateBytes），旧址没搬完也只是列表少几行，
// 都不该把「列模板库」这一格打成 500。
//
// 为什么放在列库这一刻而不是进程启动：启动那一刻 DAO 与数据根未必都就位，搬失败就再也没人重试；
// 而面板打开必然先列一次库，这一刻该有的都有了，且搬完立刻能在列表里看见——
// 「搬了但界面上没有」与「没搬」对用户是同一件事。
func (h *AgentLoopHandler) migrateResumeTemplates() {
	h.tplMigrateOnce.Do(func() {
		base := h.resumeTplBaseDir()
		if base == "" {
			return
		}
		// **先释放（含把库根那 9 份搬进 内置/）、后搬旧址**，这一条顺序是承重的，而且已由
		// ReleaseBuiltinTemplates 自己在同一枚锁里按「先搬家、再补缺」做完（见该函数）——
		// 放在这里各写一遍，总有一天会有一路调用方忘记。
		// 为什么旧址要排在后面：旧库里可能躺着一份用户自己起的 classic.html，而搬迁那条规矩是
		// 「绝不覆盖、撞名就顺延」（migrate.go 口径 1），且出厂那 9 个裸名现在**永远算已占用**。
		// 先搬的话它会占住库根的出厂位：界面上挂着「经典」、享受「不可删不可移」，内容却是别人的一份文档。
		released, rerr := render.ReleaseBuiltinTemplates(base)
		if rerr != nil {
			// 只记不抛：出厂件没补齐不影响「这一刻列得出来什么」，真读那一份时 render 会再补一次。
			log.Warn("释放出厂模板没跑完：" + rerr.Error())
		} else if len(released) > 0 {
			log.Info("已把 " + strconv.Itoa(len(released)) + " 份出厂模板释放进模板库：" + strings.Join(released, "、"))
		}
		// 两条旧址共用一条搬路：各员工工作目录下的 resume-templates/，以及本数据根自己那一层
		// （2026-10-24 库根改名成 template/ 那天留下的旧位置）。
		moved, err := render.MigrateResumeTemplates(base, append(h.resumeTplLegacyBases(), base))
		if err != nil {
			// 只记不抛：搬迁没成不影响「这一刻列得出来什么」，下一趟会再试一次
			// （sync.Once 已经用掉了，所以下一次是进程重启后——错误至少不该把列表接口打成 500）。
			log.Warn("搬迁旧简历模板库没跑完：" + err.Error())
			return
		}
		if len(moved) > 0 {
			log.Info("已搬来 " + strconv.Itoa(len(moved)) + " 份模板进模板库：" + strings.Join(moved, "、"))
		}
	})
}

// listResumeTemplates GET /template-library：平表＝出厂 9 份（住在 内置/）+ 库根那一层的用户上传。
//
// hasData 是存量那一格（2026-10-26 起预览不再吃配套数据，它只用于「删模板时一并删」的账）；
// hasSchema 是面板「数据规则」那一页的分支判据：有落盘规则 ⇒ 显示（并可改）盘上那一版，
// 没有 ⇒ 显示按模板现推的那一版。少这一格，面板就分不清「这一页显示的是谁写的」。
func (h *AgentLoopHandler) listResumeTemplates(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	// 列库之前先把旧址（各员工工作目录）里那些模板搬进全局库：搬完立刻能在下面这一次列表里看见。
	// 不放在这里而放别处，用户看到的就是「搬了但界面上没有」——与没搬是同一件事。
	h.migrateResumeTemplates()
	list := render.ListTemplates(h.resumeTplBaseDir())
	arr := jsonx.NewArray()
	for _, t := range list {
		arr.Add(jsonx.NewObject().Put("id", t.ID).Put("name", t.Name).
			Put("builtin", t.Builtin).Put("hasData", t.HasData).Put("hasSchema", t.HasSchema))
	}
	c.Ok(jsonx.NewObject().Put("templates", arr))
	return nil
}

// listResumeTemplateTree GET /template-library/tree：列模板库成一棵**树**（目录 + 模板，可多层嵌套）。
//
// 与 listResumeTemplates（平表）的区别：平表只列根层、把目录整段跳过，模板库一变成树就再也列不出来
// 子目录里的模板。面板那一栏从 2026-10-24 起改成树形，所以这一格才是它真正的读口；平表那一路保留
// 只作向后兼容（不删，免得动到依赖它的旧测试与 e2e）。
func (h *AgentLoopHandler) listResumeTemplateTree(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	h.migrateResumeTemplates()
	tree := render.ListTemplateTree(h.resumeTplBaseDir())
	arr := jsonx.NewArray()
	for _, n := range tree {
		arr.Add(tplNodeToJSON(n))
	}
	c.Ok(jsonx.NewObject().Put("tree", arr))
	return nil
}

// tplNodeToJSON 把一棵 render.TplNode 翻成 JSON（与前端树渲染一一对应；children 递归同形）。
//
// 模板那一行发**两条坐标**（口径见 tree.go 文件头第 4 条那段 ⚠）：path 是盘上真实相对路径，
// id 是规范 id（出厂件＝裸名，其余与 path 相同）。前端拿 id 写 theme 与判选中、拿 path 算前缀，
// 少发任何一条都会出事：只发 path 让存量画布的 `classic` 判定成「已不在库里」，
// 只发 id 让删「内置」那一层的确认句数出 0 份、点下去却真删掉 9 份。
func tplNodeToJSON(n render.TplNode) jsonx.Object {
	o := jsonx.NewObject().
		Put("type", n.Type).
		Put("name", n.Name).
		Put("path", n.Path).
		Put("id", n.ID).
		Put("builtin", n.Builtin).
		Put("hasData", n.HasData).
		Put("hasSchema", n.HasSchema)
	if len(n.Children) > 0 {
		ch := jsonx.NewArray()
		for _, c := range n.Children {
			ch.Add(tplNodeToJSON(c))
		}
		o.Put("children", ch)
	}
	return o
}

// createTemplateDir POST /template-library/dirs：建一个目录（可一次建多级，形如 `a/b/c`）。
//
// 名字走 render.CreateTemplateDir 那套逐段净化（与存模板同一枚 id 空间）：建 `a/b` 与存 `a/b/x`
// 必须指到同一处，否则「目录里的一份模板」和「那个目录」会分叉成两条互不认得的记录。
func (h *AgentLoopHandler) createTemplateDir(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	baseDir := h.resumeTplBaseDir()
	if baseDir == "" {
		panic(common.ErrBadRequest("没有可用的数据根目录，无法创建模板目录——请先在设置里配置工作目录"))
	}
	path := strings.TrimSpace(c.Body().Str("path"))
	if path == "" {
		panic(common.ErrBadRequest("缺少目录路径"))
	}
	got, err := render.CreateTemplateDir(baseDir, path)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	c.Ok(jsonx.NewObject().Put("path", got))
	return nil
}

// deleteTemplateDir DELETE /template-library/dirs?path=<目录相对路径>：递归删一个目录（连模板与子目录一起删）。
//
// 走 query 而不是 :path 路径参数：路由器的 `:id` 只匹配**单段**，而目录路径是多段（`a/b/c`），
// 塞进路径参数要么被切成几段、要么整段被当成一段名——两种都是静默错。模板删除同一道理
// （见 deleteResumeTemplate 的 query 化）。删前那一句确认由前端弹（带模板数），这里只管落盘。
func (h *AgentLoopHandler) deleteTemplateDir(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	baseDir := h.resumeTplBaseDir()
	if baseDir == "" {
		panic(common.ErrBadRequest("没有可用的数据根目录，无法删除模板目录——请先在设置里配置工作目录"))
	}
	path := strings.TrimSpace(c.Q("path"))
	if path == "" {
		panic(common.ErrBadRequest("缺少目录路径"))
	}
	n, err := render.DeleteTemplateDir(baseDir, path)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	c.Ok(jsonx.NewObject().Put("deleted", path).Put("count", n))
	return nil
}

// moveTemplate POST /template-library/move：把一份模板（连同配套数据）搬到 toDir 那一层。
//
// 2026-10-24 顶替原来的 builtin-dir 归位那一路：那时出厂那 9 套住在二进制里、盘上无处安放，
// 只能记一份 .layout.json 台账说「它在树上挂哪一行」；现在整棵树就是盘，移动是一次真 rename，
// 台账与虚拟的「内置」组一起退场（判据与四条口径都在 render.MoveTemplate 上）。
func (h *AgentLoopHandler) moveTemplate(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	baseDir := h.resumeTplBaseDir()
	if baseDir == "" {
		panic(common.ErrBadRequest("没有可用的数据根目录，无法移动模板——请先在设置里配置工作目录"))
	}
	body := c.Body()
	id := strings.TrimSpace(body.Str("path"))
	toDir := strings.TrimSpace(body.Str("dir"))
	if id == "" {
		panic(common.ErrBadRequest("缺少模板 id（path）"))
	}
	newID, err := render.MoveTemplate(baseDir, id, toDir)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	c.Ok(jsonx.NewObject().Put("from", id).Put("template", newID).Put("dir", toDir))
	return nil
}

// openTemplateFolder POST /template-library/reveal：把树上右键的那一行在系统文件管理器里露出来。
//
// 2026-10-26 用户点名给模板库补这一条（右侧「文件」面板早就有了：同一个 act 名 explorer、
// 同一个 openInExplorer）。三条尺全在 render.TemplateRevealDir 里（穿越段报死、落点须仍在库内、
// 模板按列举那把尺找真名），这里只做三次翻译：路径 → 目录 → 起一次文件管理器。
// 目录还是文件都由那一层决定：模板行开的是**它所在的那一层**，与 filesOpen 同一条口径——
// 两处各写一套「要不要 /select 高亮」，以后必定有一处先漂。
func (h *AgentLoopHandler) openTemplateFolder(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	dir, err := render.TemplateRevealDir(h.resumeTplBaseDir(), c.Body().Str("path"))
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	if oerr := openInExplorer(dir); oerr != nil {
		panic(common.ErrInternal("无法打开资源管理器: "+oerr.Error(), oerr))
	}
	c.Ok(jsonx.NewObject().Put("dir", dir))
	return nil
}

// previewResumeTemplate POST /template-library/preview：交回模板**原有样式**（模板字节原样），
// 不拿任何数据执行它，回完整 HTML 供面板 iframe srcdoc 直接渲染。
//
// 2026-10-26 用户裁定（截图批注）「预览效果保证与这个一样。不进行空数据预览渲染。预览模板原有样式」：
// 此前这一枚按**空数据**执行——`{{if .专业技能}}` 那族条件段在假值下整段消失、
// `{{.姓名}}` 那族占位符被抹成空串，界面拿到的是「栏目在、内容空」的骨架，
// 而不是模板自己那张纸。改成不执行之后，iframe 里看到的就是这份 HTML 在浏览器里的长相
// （占位引用按字面显示），与文件弹窗点开同一枚 .html 逐字相同。
// 不删这一格：ParseTemplate 那一道仍要过——模板写坏了（{{ 没配对、range 括错）
// 在这一格当场报出来，不用等画布跑一轮。
func (h *AgentLoopHandler) previewResumeTemplate(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	tplID := strings.TrimSpace(c.Body().Str("template"))
	if tplID == "" {
		tplID = "classic"
	}

	// 出厂那 9 份与用户上传的走同一条读法：库里那棵 template/ 树就是唯一出处。
	b, err := render.TemplateBytes(h.resumeTplBaseDir(), tplID)
	if err != nil {
		panic(common.ErrBadRequest("读不到模板「" + tplID + "」：" + err.Error()))
	}
	// 只验语法、不执行：坏模板在这里当场 400，好模板按原有字节交回。
	if _, err := render.ParseTemplate(b, tplID); err != nil {
		panic(common.ErrBadRequest("渲染失败：" + err.Error()))
	}
	c.Ok(jsonx.NewObject().Put("template", tplID).Put("html", string(b)))
	return nil
}

// getResumeTemplateSource GET /template-library/source?template=<id>：取一份模板的源码。
//
// 「改模板」那一页的读口（2026-10-24 新增）。出厂那 9 套现在是 内置/ 那一层里的真文件，
// 读得到也改得动，所以 writable 恒为 true —— 留着这一格是让前端不必再分「内置/用户」两件事，
// 而不是因为还有第二种答案（真有改不动的那天，理由由 render 那一侧给）。
//
// 交出去的字节先过 htmlfmt.Format（2026-10-24 用户裁定「显示的 html 必须规范、格式化」）：
// 盘上那一份多半是模型一口气写出来的一整行，塞进代码格里既读不了也没法改。
// 格式化只在**读出口**做、不回写盘：它是「只动空白」的变换（htmlfmt 的承重口径），
// 所以渲染结果与这一格看到的字节等价，而存下去的还是用户自己那一版。
func (h *AgentLoopHandler) getResumeTemplateSource(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	id := strings.TrimSpace(c.Q("template"))
	if id == "" {
		panic(common.ErrBadRequest("缺少 template 参数"))
	}
	b, err := render.TemplateBytes(h.resumeTplBaseDir(), id)
	if err != nil {
		panic(common.ErrBadRequest("读不到模板「" + id + "」的源码：" + err.Error()))
	}
	c.Ok(jsonx.NewObject().Put("template", id).Put("name", render.BuiltinName(id)).
		Put("builtin", render.IsBuiltin(id)).Put("writable", true).Put("html", htmlfmt.Format(string(b))))
	return nil
}

// getResumeTemplateSchema GET /template-library/schema?template=<id>：交出一份模板**自己声明**的数据形状。
//
// 2026-10-25 批次 3 新增，补的是面板那一格的缺口：泛化之后「这份数据有哪些栏目」不属于节点、
// 属于此刻选中的那一份模板（见 nodes/model_constraint_config.go 里 mcRequireSectionsKey 那条注释）。
// 面板手里只有 id，拿不到模板字节，也就列不出「必须写出内容的栏目」的可选值——
// 继续写死那张出厂清单的结果是老样子：用户模板的栏目名一律被读成「表外」，那一格配置静默失效。
//
// 2026-10-26 起这一枚是面板「数据规则」那一页的**读口**，且口径由用户改判过一次：
// 每一个 HTML 模板对应**一份落盘的数据规则文件** `<id>.schema.json`（与模板同目录同主干），
// 盘上有就交盘上那一版（那是人改过的准的那一版），没有才按模板字节现推一份出来。
//
// ⚠ 顺序不能倒过来（先推再被文件盖 vs 先认文件）：每打开一次就用模板重推一遍盖掉文件，
//
//	会把人改过的规则静默冲掉，而「改了没生效、也没报错」正是这一栏最贵的那种错。
//
// 只读：不发任何写。现推那一支由 render.DocSchemaOf 按模板**字节**的 sha256 缓存
// （源编辑器改过版式立刻换一份），与执行链路约束节点吃的那一把是同一只手——
// 「面板列得出、节点读不到」这类没有回执的静默失败不在这里重演。
//
// 回包各格：schema 是那一页显示（且可改、可存）的正文；fromFile 说它是盘上那一枚还是现推的；
// file 是那枚文件的名字（界面顶部念它，让人知道改的是哪一份）；
// roots 是「必须写出内容的栏目」那一格的取值域——**跟着 schema 走**（文件里加了一栏就多一项）；
// skeleton 是「模型会被教成什么格式」的预览；hasShape=false 时节点在执行那一刻直接报死
// （模板里一个数据引用也没有、规则文件里也没声明任何栏目），面板要提前说同一句话。
func (h *AgentLoopHandler) getResumeTemplateSchema(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	baseDir := h.resumeTplBaseDir()
	id := strings.TrimSpace(c.Q("template"))
	if id == "" {
		panic(common.ErrBadRequest("缺少 template 参数"))
	}
	b, err := render.TemplateBytes(baseDir, id)
	if err != nil {
		panic(common.ErrBadRequest("读不到模板「" + id + "」的字节：" + err.Error()))
	}
	// 文档标题取显示名：出厂件是「经典」那一型（BuiltinName），用户模板没有显示名就用它自己的 id
	// ——那一格是给读这一页的人认「这是哪一份模板」用的，空着等于这一份 schema 没有名字。
	title := render.BuiltinName(id)
	if title == "" {
		title = id
	}
	text := ""
	fromFile := false
	var fileRoots []string
	if sc, serr := render.UserSchemaBytes(baseDir, id); serr == nil {
		text, fromFile, fileRoots = string(sc), true, render.SchemaRootsOf(sc)
	}
	derived := render.DocSchemaOf(b)
	if !fromFile {
		text = derived.JSONSchema(title)
	}
	rootsList := fileRoots
	if len(rootsList) == 0 {
		rootsList = derived.Roots()
	}
	roots := jsonx.NewArray()
	for _, root := range rootsList {
		roots.Add(root)
	}
	c.Ok(jsonx.NewObject().Put("template", id).
		Put("name", render.BuiltinName(id)).Put("builtin", render.IsBuiltin(id)).
		Put("hasShape", derived.HasShape() || len(rootsList) > 0).
		Put("fromFile", fromFile).Put("file", render.UserSchemaFile(id)).
		Put("writable", true).Put("roots", roots).
		Put("schema", text).Put("skeleton", derived.Skeleton()))
	return nil
}

// saveResumeTemplateSchema POST /template-library/schema：把「数据规则」那一页里那一版写回盘上
// 那一枚 `<id>.schema.json`（2026-10-26 用户裁定「数据规则可修改、每个模板对应一个文件」）。
//
// 与保存模板代码（POST /source）同一套形状：不另存、只覆盖当前这一份；出厂那 9 套同样可写
// ——它们是 内置/ 那一层里的真文件，改过的那一版重启还在（ReleaseBuiltinTemplates 只补缺失）。
//
// 判据只有一条：非空 + 是合法 JSON + 顶层是对象（render.CheckSchemaBytes）。
// 更深的对错（这一栏到底存不存在于模板里）**不在这里判**：人要写一条模板推不出来的约束，
// 正是这份文件存在的理由；对不上由渲染与校验那一刻给回执，不在保存这一刻拦。
func (h *AgentLoopHandler) saveResumeTemplateSchema(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	baseDir := h.resumeTplBaseDir()
	if baseDir == "" {
		panic(common.ErrBadRequest("没有可用的数据根目录，无法保存数据规则——请先在设置里配置工作目录"))
	}
	body := c.Body()
	id := strings.TrimSpace(body.Str("template"))
	if id == "" {
		panic(common.ErrBadRequest("缺少 template：不知道要改哪一份的数据规则"))
	}
	if err := render.SaveUserSchema(baseDir, id, []byte(body.Str("schema"))); err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	c.Ok(jsonx.NewObject().Put("template", id).Put("saved", true).
		Put("file", render.UserSchemaFile(id)).Put("builtin", render.IsBuiltin(id)))
	return nil
}

// saveResumeTemplateSource POST /template-library/source：把「改模板」页里那一版代码写回库里。
//
// 两条路，2026-10-24 存储改址后对出厂那 9 套同样成立：
//  1. 给了 as ⇒ **另存**成那个名字（想留一份改法的变体、又不动原那一份时走这条）；
//  2. 没给 as ⇒ 覆盖当前这一份。出厂件现在就是 内置/ 那一层的真文件，覆盖它没有「写进二进制」
//     那一说；`ReleaseBuiltinTemplates` 只补缺失、从不盖已存在，所以改过的那一版重启还在。
//
// ⚠ 这一层不做「像不像模板」的判据（那是 render / tplimport 的活）：手改代码是用户自己的地盘，
//
//	改出一版解析不过的模板也该让他存下去——保存那一刻不是渲染时刻，报错该由预览那一次给。
func (h *AgentLoopHandler) saveResumeTemplateSource(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	baseDir := h.resumeTplBaseDir()
	if baseDir == "" {
		panic(common.ErrBadRequest("没有可用的数据根目录，无法保存模板——请先在设置里配置工作目录"))
	}
	body := c.Body()
	id := strings.TrimSpace(body.Str("template"))
	if id == "" {
		panic(common.ErrBadRequest("缺少 template：不知道要改哪一份"))
	}
	html := body.Str("html")
	if strings.TrimSpace(html) == "" {
		panic(common.ErrBadRequest("模板代码是空的，没有保存——改坏了请用「放弃改动」读回原来那份"))
	}
	as := strings.TrimSpace(body.Str("as"))
	newID, err := h.resumeTplWrite(baseDir, id, as, html)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	c.Ok(jsonx.NewObject().Put("template", newID).Put("name", newID).
		Put("builtin", render.IsBuiltin(newID)).Put("saved", true).Put("renamed", newID != id))
	return nil
}

// resumeTplWrite 写一份模板字节的唯一出口（手改代码与按提示词改两趟共用）。
//
// 落点二选一，顺序按「用户点名的最优先」：as（另存成一份新的）> 覆盖当前这一份。
// 出厂那 9 套同样能覆盖——它们现在是 <数据根>/template/ 里的真文件，而 ReleaseBuiltinTemplates
// 只补 内置/ 那一层缺失的那一份、从不盖已存在的（用户裁定），所以改过的那一版重启还在。
func (h *AgentLoopHandler) resumeTplWrite(baseDir, curID, as, html string) (string, error) {
	if as != "" {
		return render.SaveUserTemplate(baseDir, as, html)
	}
	return render.SaveUserTemplate(baseDir, curID, html)
}

// reviseResumeTemplate POST /template-library/revise：**一句提示词 → 后台 agent 改当前这份模板**。
//
// 与 uploads 那一趟同源同形（强制单颗工具 + 多轮重问 + 判据在 render），差别只有两处：
//  1. 输入是库里（或面板代码格）现成的**模板**，不是一份上传的成品文档，所以不重新分档；
//  2. **不碰配套数据**：改配色不该把简历里的经历也换掉（tplimport/revise.go 文件头口径 1）。
//
// 落盘规则与手改代码那一趟共用 resumeTplWrite：给了 as 另存成新的，没给就原地覆盖（出厂件同样覆盖）。
// 改不动（模型没配 / 跑满轮数不合规）一律报死、盘上什么都不写——静默留着原模板，
// 用户看到的还是「点了没变化」，而这几次模型调用已经真烧掉了。
func (h *AgentLoopHandler) reviseResumeTemplate(c *services.Ctx) error {
	wid := c.Param("workerId")
	w := h.owner.WorkerByID(wid)
	if w == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	baseDir := h.resumeTplBaseDir()
	if baseDir == "" {
		panic(common.ErrBadRequest("没有可用的数据根目录，无法保存模板——请先在设置里配置工作目录"))
	}
	body := c.Body()
	id := strings.TrimSpace(body.Str("template"))
	if id == "" {
		panic(common.ErrBadRequest("缺少 template：不知道要改哪一份"))
	}
	prompt := strings.TrimSpace(body.Str("prompt"))
	if prompt == "" {
		panic(common.ErrBadRequest("没写提示词：不知道要改成什么样（想自己改就用下面那格代码）"))
	}
	// 改的是代码格里那一版（用户可能手改过还没保存），没给才回落到盘上那份。
	// 不回落成「一定是盘上那份」：用户在代码格改了一处、再写一句「把标题放大」，
	// 拿盘上那份去改就等于把他刚改的那一处悄悄丢掉——没有回执的丢稿。
	src := body.Str("html")
	if strings.TrimSpace(src) == "" {
		b, err := render.TemplateBytes(baseDir, id)
		if err != nil {
			panic(common.ErrBadRequest("读不到模板「" + id + "」的源码：" + err.Error()))
		}
		src = string(b)
	}
	// 验收时要拿这份模板现有的配套数据真渲一遍（render 那一道判据）：出厂那 9 套通常没有，读不到就当空。
	data := ""
	if ud, err := render.UserDataBytes(baseDir, id); err == nil {
		data = string(ud)
	}
	cli, mc, err := workerModelClient(w, h.owner)
	if err != nil {
		rethrow(err, "构造模型客户端失败："+id)
	}
	res, err := tplimport.Revise(cli, tplimport.ReviseRequest{
		ID:          id,
		HTML:        src,
		Prompt:      prompt,
		Data:        data,
		Model:       mc.Model,
		Temperature: mc.Temperature,
		MaxTokens:   mc.MaxTokens,
	})
	if err != nil {
		panic(common.ErrBadRequest("按提示词改模板失败：" + err.Error() + "——没有保存任何文件"))
	}
	as := strings.TrimSpace(body.Str("as"))
	newID, err := h.resumeTplWrite(baseDir, id, as, res.Template)
	if err != nil {
		panic(common.ErrBadRequest("保存改好的模板失败：" + err.Error()))
	}
	c.Ok(jsonx.NewObject().Put("template", newID).Put("name", newID).
		// 回执里的 html 与读源码那一趟同源：都是**格式化之后**的那一版，直接落进代码格。
		// 盘上那一份仍是 agent 原样输出的字节（格式化只在读出口做，见 getResumeTemplateSource）。
		Put("builtin", render.IsBuiltin(newID)).Put("html", htmlfmt.Format(res.Template)).
		Put("renamed", newID != id).Put("attempts", res.Attempts).
		Put("refs", jsonx.StrArray(res.Refs)).Put("model", mc.Model))
	return nil
}

// deleteResumeTemplate DELETE /template-library/templates?path=<模板 id（可含 / 的相对路径）>：
// 删除一份模板（出厂那 9 份照旧不可删，理由由 render.DeleteUserTemplate 那一句给——
// 现在它不是嵌在二进制里的字节，而是一份真文件，报死的理由是「下次启动会补回来」）。
//
// 走 query 的 path 而不是 :id 路径参数：路由器的 `:id` 只匹配**单段**，而模板库变成树之后
// 模板 id 就是一条相对路径（`a/b/我的模板`），塞进路径参数会被切错。deleteTemplateDir 同此道理。
func (h *AgentLoopHandler) deleteResumeTemplate(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	id := strings.TrimSpace(c.Q("path"))
	if id == "" {
		panic(common.ErrBadRequest("缺少模板 id（path）"))
	}
	if err := render.DeleteUserTemplate(h.resumeTplBaseDir(), id); err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	c.Ok(jsonx.NewObject().Put("deleted", id))
	return nil
}
