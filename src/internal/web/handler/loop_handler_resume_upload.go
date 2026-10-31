package handler

// loop_handler_resume_upload.go：把**一份文档**变成**一对模板文件**的那一条路（POST …/template-library/uploads）
// 与它自己的私有辅助（准入判据、multipart 那几格的取法、账面回执那一行、耗时的人话）。
//
// CRUD（列/树/预览/读源/存源/按提示词改/移动/删）仍住在 loop_handler_resume_template.go；
// 这一本只管「上传那一刻」：收文件 → 转 HTML（tplimport.ToHTML）→ 本地结构合成或旧那条模型重写 →
// 模型只起名 → 落盘一对（<名>.html + <名>.schema.json）→ 回执。
//
// 四条承重口径（原文在 uploadResumeTemplates 的函数注释里，这里只点名不重述）：
//  1. 一次只收一份；2. 模型不可用一律报死、盘上什么都不写；
//  3. 两步落盘是一个整体，第二步失败就把第一步那份删掉；
//  4. 「像不像模板」的判据不在这一层——这一层再判一次就是第二把尺。
//
// ⚠ 三处跨语言围栏（static_resume_node_config_contract_test.go / static_resume_tpl_spec_fence_test.go /
//    static_resume_tpl_upload_target_fence_test.go）按字面读这一族的文件，
//    它们问的是「这一族里有没有这句」⇒ 已改成读**两本拼起来**的那一份；
//    再往这一本里挪东西之前，先想清楚那句话该由哪一本被读到。

import (
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/kb"
	"github.com/mowen/mowen-go/src/internal/template/render"
	"github.com/mowen/mowen-go/src/internal/template/tplimport"
	"github.com/mowen/mowen-go/src/internal/template/tplsession"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// uploadResumeTemplates POST /template-library/uploads：**一份 HTML 文档 → 后台 agent 整理成模板**。
//
// 这条路由在 2026-10-23 改了语义（用户裁定：同一颗钮、同一条路，只换语义，不加第二条写路由）。
// 旧形状是「收一份 .html 原样落盘」，而原样落盘的多半是某个人的成品简历文档——面板列得出它、
// 节点用不了它（一处 {{.字段}} 都没有），用户选中之后下一轮跑出来还是缺省那套：
// 一条没有任何回执的静默失败。现在上传那一刻就把文档交给 tplimport 那条**不走画布**的 agent 循环
// （画布那条必须有 worker+task+run 三行库记录，而用户只是在编辑一颗节点），
// 整理成「模板语法 + 配套数据」两份一起落盘。
//
// 四条承重口径：
//  1. **只收一份**：整理一次是分钟级的同步等待，一批十份就是十次；而回执里那句「这份被当成什么
//     处理了」（档位说明）每份都不同，多份会写成一句假话。
//  2. **模型不可用一律报死，盘上什么都不写**：存一份没整理的原文只是把失败推迟到下一轮画布运行，
//     而那一刻用户看到的是一颗绿勾 + 一份渲不出内容的模板。
//  3. 两步落盘（模板 → 配套数据）是一个整体：第二步失败就把第一步那份删掉。只存模板不存数据，
//     面板那一行仍会标「有配套数据」却读不到（HasUserData 只看文件在不在）。
//  4. 整理与判据都不在这一层：档位怎么分、合格不合格由 tplimport 与 render 说了算，本 handler
//     只做「收文件 → 拿客户端 → 落盘 → 回执」。在这一层再判一次「像不像模板」就是第二把尺。
func (h *AgentLoopHandler) uploadResumeTemplates(c *services.Ctx) error {
	wid := c.Param("workerId")
	w := h.owner.WorkerByID(wid)
	if w == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	baseDir := h.resumeTplBaseDir()
	if baseDir == "" {
		panic(common.ErrBadRequest("没有可用的数据根目录，无法保存模板——请先在设置里配置工作目录"))
	}

	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, resumeTplBodyMax)
	defer func() {
		if c.R.MultipartForm != nil {
			c.R.MultipartForm.RemoveAll()
		}
	}()
	if err := c.R.ParseMultipartForm(resumeTplBodyMax); err != nil {
		panic(common.ErrBadRequest("模板上传要用 multipart/form-data，且单次总量不超过 " +
			strBytes(resumeTplBodyMax) + "：" + err.Error()))
	}
	hdrs := c.R.MultipartForm.File[resumeTplField]
	if len(hdrs) == 0 {
		panic(common.ErrBadRequest("没有收到文档——请在面板里选择一份 HTML / PDF / Word / PPT 文档"))
	}
	if len(hdrs) > 1 {
		panic(common.ErrBadRequest("一次只能整理一份文档（收到 " + strconv.Itoa(len(hdrs)) +
			" 份）——请逐份上传"))
	}
	fh := hdrs[0]
	name, why := resumeTplAccept(fh)
	if why != "" {
		panic(common.ErrBadRequest(why))
	}
	src, err := fh.Open()
	if err != nil {
		rethrow(err, "打开上传的文档失败: "+name)
	}
	raw, err := io.ReadAll(src)
	_ = src.Close()
	if err != nil {
		rethrow(err, "读取上传的文档失败: "+name)
	}

	// 模型客户端按**该员工**的生效配置构造（与画布运行同一只手：解析失败的原因由那一层点名）。
	cli, mc, err := workerModelClient(w, h.owner)
	if err != nil {
		rethrow(err, "构造模型客户端失败："+name)
	}
	prompt := resumeTplPromptOf(c.R.MultipartForm)
	// 说明书那一格（弹窗里默认显示、用户可整份改写的那一份）。空＝由 tplimport 回落缺省说明书。
	spec := resumeTplSpecOf(c.R.MultipartForm)
	// 体量闸在**转 HTML 之前**：这一格整份进系统提示词，太长的话后面那趟只会以
	// 「参数不是合法 JSON」收场，而那句报错把根因（用户自己填的那一格）藏得看不见。
	if len(spec) > resumeTplSpecMax {
		panic(common.ErrBadRequest("那份「怎么写」的说明有 " + strBytes(int64(len(spec))) +
			"，超过上限 " + strBytes(resumeTplSpecMax) + "——请精简那一格后重新提交（没有保存任何文件）"))
	}

	// 会话档案（2026-10-27 用户裁定）：这一趟**不走画布**，也就没有 worker/task/run 那三行库记录、
	// 不进 round_traces、不进 agentloop_node_runs——失败时用户手里只有下面 bail 出去的那一行文案。
	// 档案补的正是「问了模型几次、每一轮交了什么、哪一处不合格」，落在
	// `<数据根>/work/tempagentloop/<名>-<id>/`：成功即删，失败留着（回执里念出那棵目录，否则「保留」等于不存在）。
	//
	// 建不起来**不许**让一次上传白报死：文档照样整理完，只是这一趟没有现场。
	// sess 为 nil 时，tplsession 那侧每个方法自己吞掉，工具那一维也同批不开（没有会话目录＝没有第一圈）。
	wantName := resumeTplNameOf(c.R.MultipartForm, name)
	sess, serr := tplsession.Open(wantName, mc.Model, spec)
	if serr != nil {
		log.Warn("整理模板的会话档案建不起来（" + wantName + "）：" + serr.Error() +
			"——这一趟的过程不会留在盘上")
	}
	defer func() {
		if cerr := sess.Close(); cerr != nil {
			log.Warn("收尾整理模板的会话档案失败：" + cerr.Error())
		}
	}()
	// 工具的工作目录＝会话目录：模型真去 read_file 读到的是这一趟自己的现场
	// （draft.html / cands.txt / pages/*.png 都由 tplsession 落在那棵目录里）。
	effCfg := h.owner.EffectiveConfig(wid)
	tools := newResumeTplTools(h.tools, effCfg, sess.Dir(), resumeTplToolsOf(c.R.MultipartForm))
	sink := tplsession.Sink(sess)
	maxTool := 0
	if tools != nil {
		maxTool = tplimport.DefaultMaxToolRounds
	}
	// 两枚旋钮**当时真生效**的那一组才进档案：面板上勾了 read_file 而这一趟没接上，
	// 档案里却写着它，比没有档案更坏。
	sess.SetTools(toolSetNames(tools))
	sess.SetLimits(tplimport.DefaultMaxRepair, maxTool)
	// bail 是这一句之后每一处报死的共同出口：先把同一份原因记进档案，再把那棵目录附给人看。
	bail := func(why string) {
		sess.NoteFailure(why)
		panic(common.ErrBadRequest(why + sess.ScratchHint()))
	}

	// 第一步：这份文档 → HTML（2026-10-23 用户裁定「pdf / docx / ppt 各走各的路，都先转 HTML」）。
	// 四条路与它们各自的理由见 tplimport/source.go 的文件头；本层只做「转 → 回执里点名走了哪条」。
	// ⚠ 转不动一律报死、盘上什么都不写：把一份转不动的原文交给下面那趟整理，
	//    得到的是「模型照着一堆乱码整理出来的模板」——那比一句报错糟得多。
	convStart := time.Now()
	conv, err := tplimport.ToHTML(cli, tplimport.ToHTMLRequest{
		Name:           name,
		Raw:            raw,
		Prompt:         prompt,
		Model:          mc.Model,
		Temperature:    mc.Temperature,
		MaxTokens:      mc.MaxTokens,
		SupportsImages: mc.ImageURLEnabled,
		Sink:           sink,
	})
	if err != nil {
		bail("把这份文档转成 HTML 失败：" + err.Error() + "——模板与数据规则都没有落盘")
	}
	log.Info("整理模板第一步：「" + name + "」→ HTML 用了 " + sinceMs(convStart) +
		"（" + strconv.Itoa(len(conv.HTML)) + " 字节，" + conv.Route + "）")
	// 第二步：那份 HTML → 模板语法（两条路，2026-10-26 用户裁定「不要全量模板化；
	// 第 1 章与第 2 章段落样式字号都一致的，就用循环模板来实现」）。
	//
	// A 结构合成路（能认出结构时走这条）：tplimport.Templatize 在本地把同构章节折成 {{range}}、
	// 按差分证据挖字段（各实例在这处给了不同的值才挖，全等就留成固定文案），
	// 模型那一趟只交「机器路径 → 字段名」一张表（实测一份 430KB 的协议文档：候选 46 条、表不到 2KB）。
	// 模板字节全程不经过模型的手，被否掉的「模型抄坏版式」与「几百个栏目零循环」那两类错就此消失。
	//
	// B 老路（认不出结构时走）：模型看着原文写整份模板（2026-10-23 那一条，一字未改）。
	// 一份没有 data-outline 的正文样式文档本来就没有「同级章节」这件事，硬造结构会切错正文；
	// 那种文档确实需要模型看着原文写模板，所以这条路留着。
	pl, terr := tplimport.Templatize(conv.HTML)
	if terr != nil {
		log.Info("整理模板第二步：「" + name + "」读不出结构（" + terr.Error() + "），改走骨架化+模型整理那一条老路")
		pl = nil
	}
	var res tplimport.Result
	runStart := time.Now()
	switch {
	case pl != nil && pl.Applied:
		nv, err := tplimport.NameVars(cli, tplimport.NameVarsRequest{
			Fields:        pl.Cands,
			Loops:         pl.LoopCands(),
			Prompt:        prompt,
			Spec:          spec,
			Model:         mc.Model,
			Temperature:   mc.Temperature,
			MaxTokens:     mc.MaxTokens,
			Probe:         pl.RenameProbe,
			Sink:          sink,
			Tools:         tools,
			MaxToolRounds: maxTool,
		})
		if err != nil {
			bail("给模板字段起名失败：" + err.Error() + "——模板与数据规则都没有落盘")
		}
		if err := pl.Rename(nv.Mapping); err != nil {
			// 起名那趟已经过了同一只判据（Probe），走到这里说明两轮之间那份 Plan 变了——
			// 不改名也不落盘：落一份「一半机器名」的模板，面板上就是一堆看不懂的空栏目。
			bail("应用字段名失败：" + err.Error() + "——模板与数据规则都没有落盘")
		}
		if _, err := render.ParseTemplate([]byte(pl.Template), name); err != nil {
			// 合成出来的模板解析不过：这是本地的错，不该让用户重传。报死并把差异原样念出来，
			// 修的是这一层（结构层有真机语料的往返判据兜着，见 structure_quality_test.go）。
			bail("本地合成的模板语法解析不过：" + err.Error() + "——模板与数据规则都没有落盘")
		}
		res = tplimport.Result{
			Mode:       tplimport.ModeConvert,
			ModeDesc:   "按文档自己的结构整理：同版式的章节合成一处循环，只有差分证明会变的位置做成数据",
			Template:   pl.Template,
			Attempts:   nv.Attempts,
			Refs:       render.DocRoots(pl.Template),
			Structural: true,
		}
		log.Info("整理模板第二步：「" + name + "」本地合成用了 " + sinceMs(runStart) + "，" +
			structureLine(pl) + "，字段名起了 " +
			strconv.Itoa(len(nv.Mapping)) + " 处（模型 " + strconv.Itoa(nv.Attempts) + " 轮，漏起 " +
			strconv.Itoa(nv.Unnamed) + " 处保持机器名）")
	default:
		var err error
		res, err = tplimport.Run(cli, tplimport.Request{
			ID:            name,
			HTML:          conv.HTML,
			Prompt:        prompt,
			Spec:          spec,
			Model:         mc.Model,
			Temperature:   mc.Temperature,
			MaxTokens:     mc.MaxTokens,
			Sink:          sink,
			Tools:         tools,
			MaxToolRounds: maxTool,
		})
		if err != nil {
			bail("整理模板失败：" + err.Error() + "——模板与数据规则都没有落盘")
		}
		log.Info("整理模板第二步：「" + name + "」→ 模板 + 数据用了 " + sinceMs(runStart) +
			"（模型 " + strconv.Itoa(res.Attempts) + " 轮）")
	}

	// 落盘用的名字 wantName 在上面建会话档案之前就已经取过（wantName := resumeTplNameOf(...)）：
	// 档案那一棵目录叫的是什么，必须与盘上这一对文件叫的是同一个名字，
	// 两处各算一次就会分叉（失败回执里念的目录名对不上模板名，没人知道那一趟是哪一趟）。
	//
	// 这一趟落**两份文件**（2026-10-26 用户裁定「新建模板是生成 html 模板以及 json schema」）：
	//  · `<名>.html`        —— 上面那一趟整理出来的模板；
	//  · `<名>.schema.json` —— 这份模板的数据规则，按刚落盘那一份模板字节现推后立即写盘。
	//    写盘而不是「打开面板时再推」：它是一份契约文件，落了盘就可以在面板上改、
	//    且改过的那一版不会被下一次推导冲掉（判据与理由见 userschema.go 文件头）。
	// ⚠ 不再写 `<名>.json` 那份配套数据（2026-10-26 用户裁定「预览示例不需要，砍掉」）：
	//    它只是把模板撑起来给人看一眼的示例，从没有人拿它当交付件；留着它还多一处
	//    「模板改了、示例数据还是上一版」的分叉。
	id, err := render.SaveUserTemplate(baseDir, wantName, res.Template)
	if err != nil {
		bail("保存模板「" + wantName + "」失败：" + err.Error())
	}
	tplBytes, err := render.TemplateBytes(baseDir, id)
	if err != nil {
		_ = render.DeleteUserTemplate(baseDir, id)
		bail("读回刚保存的模板失败：" + err.Error() + "——模板与数据规则都没有落盘")
	}
	schemaTitle := id
	if bn := render.BuiltinName(id); bn != "" {
		schemaTitle = bn
	}
	if err := render.SaveUserSchema(baseDir, id, []byte(render.DocSchemaOf(tplBytes).JSONSchema(schemaTitle))); err != nil {
		// 回滚刚存的那份模板：留着就是面板上一行「标着有数据规则、点进去却读不到」的假记录。
		_ = render.DeleteUserTemplate(baseDir, id)
		bail("保存模板的数据规则失败：" + err.Error() + "——模板与数据规则都没有落盘")
	}

	// 成功即删：模板已经落到 work/template，档案没有留的价值（裁定的另一半「失败保留」
	// 由上面每一处 bail 兑现——它们都先把同一句原因记进档案，再把目录路径附给用户）。
	sess.MarkDone()

	item := jsonx.NewObject().Put("id", id).Put("name", id).Put("builtin", false).
		Put("hasData", false).Put("hasSchema", true)
	arr := jsonx.NewArray()
	arr.Add(item)
	c.Ok(jsonx.NewObject().
		Put("templates", arr).
		// kind / kindDesc：这一趟**先**干了什么（哪一类文档、走了哪条转 HTML 的路）。
		// 与 mode/modeDesc 是两件事（那是「整理」那一档），回执里两句都要念——
		// 用户传的是 PDF 却只看到「整理成模板语法」，他会以为自己那份被当成 HTML 读了。
		Put("kind", conv.Kind.String()).
		Put("kindDesc", conv.Route).
		Put("pages", conv.Pages).
		Put("mode", res.Mode.String()).
		Put("modeDesc", res.ModeDesc).
		// structural / structure：这一份模板的版式**有没有经过模型的手**，以及合成那趟的账面。
		// 两句都要：前者告诉用户该拿哪一把尺验收（合成的那份有真机往返判据兜着，模型写的那份没有），
		// 后者是他判断「第 2 章去哪了」的唯一依据——那一章没丢，它和同版式的兄弟一起成了循环。
		Put("structural", res.Structural).
		Put("structure", structureLine(pl)).
		Put("attempts", res.Attempts).
		Put("refs", jsonx.StrArray(res.Refs)).
		Put("notes", jsonx.StrArray(res.Notes)).
		Put("data", string(res.Data)).
		Put("model", mc.Model))
	return nil
}

// structureLine 合成那一趟的账面，一行的、能念出来的那种。
//
// 三种形状必须分开念：走了合成（账面）、没走合成（读不出结构）、走了但没合出族（Applied=false）。
// 用户看回执时问的是同一句话——「第 2 章怎么不见了」，答案只有这三种，含糊一句等于没答。
func structureLine(pl *tplimport.Plan) string {
	if pl == nil {
		return "这份文档读不出章节结构（没有 data-outline 的层级标记），模板由模型按原文整理"
	}
	line := strings.ReplaceAll(pl.Report.String(), "|", "、")
	if !pl.Applied {
		return line + "——没有合出任何同构章节族，产出＝原文形状、零循环（这是刻意口径：不硬造结构）"
	}
	return line
}

// resumeTplIDOf 上传文档的文件名 → 落盘用的模板 id（2026-10-23 起这一格收四种格式才需要它）。
//
// 为什么要在这一层先剥一次扩展名：render.safeUserTemplateID 只剥 .html/.htm（它原本只服务 HTML），
// 而这一格现在也收 .pdf / .docx / .pptx——留着那一枚扩展名，面板上就会出现一行名叫
// 「我的简历.pdf」的 HTML 模板：它渲染出来是网页，名字却说自己是 PDF。
// 更要紧的是这个 id 要进 workConfig.theme，多一个点就多一处对不上账的地方。
func resumeTplIDOf(name string) string {
	return strings.TrimSuffix(name, filepath.Ext(name))
}

// resumeTplNameOf 落盘用的模板名（2026-10-24：面板上多了一格「模板名称」）。
//
// 表单里填了就用他填的；没填（或全是空白）才回落到「上传文档的文件名去扩展名」——
// 前端 alRtpFillNameFromFile 替用户把文件名填进那一格，两条路算出来必须是同一个名字，
// 否则面板上显示的名字与盘上落的名字分叉（跨语言围栏按字面钉着这两处算法）。
//
// ⚠ 与 prompt 一样，**空是合法的**：留空就用文件名，这一趟不该为此报死。
//
//	真正的安全净化（路径分隔符、Windows 保留名、超长）由 render.safeUserTemplateID 兜底，
//	净化后的实际名字随回包回去，面板回执念的就是它。
func resumeTplNameOf(form *multipart.Form, fileName string) string {
	if form != nil {
		if vs := form.Value[resumeTplNameField]; len(vs) > 0 {
			if s := strings.TrimSpace(vs[0]); s != "" {
				return s
			}
		}
	}
	return resumeTplIDOf(fileName)
}

// resumeTplPromptOf 取 multipart 里那句用户提示词；没有或全空白返回空串。
// 空是合法的：「按上传那份文档自己的版式与内容处理」正是缺省行为，不该为此报死。
func resumeTplPromptOf(form *multipart.Form) string {
	if form == nil {
		return ""
	}
	vs := form.Value[resumeTplPromptField]
	if len(vs) == 0 {
		return ""
	}
	return strings.TrimSpace(vs[0])
}

// resumeTplSpecOf 取 multipart 里那一份「怎么写」说明书；没有或全空白返回空串（由 tplimport 回落缺省）。
// 与 prompt 同一口径：空是合法的，且**不许**在这一层替它补内容——缺省说明书只有一个出处（tplimport.DefaultSpec），
// 这一层再拼一份就成了第二份说明书，页面上显示的那一份与发出去的那一份就会分叉。
func resumeTplSpecOf(form *multipart.Form) string {
	if form == nil {
		return ""
	}
	vs := form.Value[resumeTplSpecField]
	if len(vs) == 0 {
		return ""
	}
	return strings.TrimSpace(vs[0])
}

// getResumeTemplateUploadSpec GET /template-library/upload-spec：交出上传弹窗里那格「怎么写」的**缺省说明书**。
//
// 2026-10-25 批次 4 新增（用户裁定：「把这个提示词默认显示到这个页面上。可手动修改」）。
// 页面不自己抄一份、也不写死一份：它 GET 这一条再填进文本框，改完随 multipart 的 spec 那格发回来。
// 这样「页面上显示的那一份」与「模型收到的那一份（用户没改时）」逐字节相同——
// 前端另存一份说明书必然漂，而漂了之后用户改的是他看到的、生效的是他没看到的那版。
//
// 出处只有 tplimport.DefaultSpec 一个：这一层不拼不补（连标题行都不加），加了就不是同一份。
func (h *AgentLoopHandler) getResumeTemplateUploadSpec(c *services.Ctx) error {
	wid := c.Param("workerId")
	if h.owner.WorkerByID(wid) == nil {
		panic(common.ErrNotFound("worker 不存在: " + wid))
	}
	c.Ok(jsonx.NewObject().Put("spec", tplimport.DefaultSpec()))
	return nil
}

// sinceMs 一段耗时的人话（进日志）。
//
// 这一趟是**同步等着的**（面板上那颗钮一直写着「正在生成…」），慢起来用户只看见一个转圈，
// 说不清卡在哪。分两步记耗时，是让「慢在哪一步」第一次有据可查：转 HTML 那一步不调模型，
// 它慢是排版引擎的事；整理那一步慢才是模型的事——两件事的修法完全不同，
// 混成一句「上传很慢」就永远查不下去。
func sinceMs(t0 time.Time) string {
	ms := time.Since(t0).Milliseconds()
	if ms < 1000 {
		return strconv.FormatInt(ms, 10) + "ms"
	}
	return strconv.FormatFloat(float64(ms)/1000, 'f', 1, 64) + "s"
}

// resumeTplSpecMax 说明书的体量上限。
//
// 它护的是提示词那一路：这一格整份进系统提示词，而 multipart 那道 32MB 的闸只管总请求体，
// 不管单格。一份几十万字节的说明书会把上传那份文档挤到上下文之外，形状是
// 「整理失败：参数不是合法 JSON」——用户看不出根因是自己填的那格太长。
// 16KB 是给足余量的天花板（缺省那份约 2KB），正常改写碰不到。
const resumeTplSpecMax = 16 << 10

// resumeTplAccept 一份上传文档的准入判据，返回 (展示名, 拒绝理由)。
// 三条判据各管一种静默：扩展名管「这一份读不读得动」，大小管「传错了文件」，
// SafeUploadName 管「展示名干净」（取 basename、拒 Windows 保留名）。
func resumeTplAccept(fh *multipart.FileHeader) (string, string) {
	ext := strings.ToLower(filepath.Ext(fh.Filename))
	accepted := false
	for _, e := range resumeTplExts {
		if ext == e {
			accepted = true
			break
		}
	}
	if !accepted {
		return "", "只接受 HTML / PDF / Word(.docx) / 演示文稿(.pptx) 文档（收到的是「" + fh.Filename +
			"」，扩展名是 " + resumeTplExtName(ext) +
			"）。这四种会被先转成 HTML、再整理成模板，传别的格式没有能读它的那条路"
	}
	if fh.Size > resumeTplFileMax {
		return "", "这份文档有 " + strBytes(fh.Size) + "，超过单份上限 " + strBytes(resumeTplFileMax) +
			"（「" + fh.Filename + "」）——它要整份送进模型整理，太大的多半是传错了文件"
	}
	name, err := kb.SafeUploadName(fh.Filename)
	if err != nil {
		return "", "模板文件名不合法：" + err.Error()
	}
	return name, ""
}

// resumeTplExtName 把 filepath.Ext 的结果念给人看：空串那一份说「没有扩展名」，
// 因为报错里出现「扩展名 」（中间一个空格）比缺这一段更难读。
func resumeTplExtName(ext string) string {
	if ext == "" {
		return "没有扩展名"
	}
	return ext
}
