package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// 第 18 轮（Q-3/Q-4）：招聘源节点的「生成工作流」两条 HTTP 出口。
//
// 路由形状刻意挂在节点上（/workflows/:id/nodes/:nid/generate），因为「一个招聘源适配一份
// 已验证序列」的键就是这对 (工作流, 节点)——同站不同节点各配各的，界面上也是各右键各的。

// SiteFlowGeneratorService 生成链的出口。收成接口是为了让这一族判据不必起真 agentloop 引擎；
// 生产装配的是 *workflow.SiteFlowGenerator。
type SiteFlowGeneratorService interface {
	Generate(in workflow.GenerateInput) (*applypilot.SiteFlow, error)
}

// SiteFlowStoreService 站点序列的读侧 + 删工作流时的连带清理。
//
// 2026-11-07：DeleteSiteFlowsByWorkflow 在 applypilot.SQLiteRepo 里早就实现且有单测，
// 但这一侧的接口被窄成只读，生产调用点为零——删工作流后 ap_site_flows 留孤儿行，
// 表上 UNIQUE(workflow_id,node_id) 会让下次同名新建读到上一份序列。接口必须带这一枚。
type SiteFlowStoreService interface {
	SiteFlowForNode(workflowID, nodeID string) (*applypilot.SiteFlow, bool, error)
	ListSiteFlows(workflowID string) ([]*applypilot.SiteFlow, error)
	DeleteSiteFlowsByWorkflow(workflowID string) error
}

// withSiteFlow 注入生成链与读侧（链式返回，不动既有 NewWorkflowHandler 与 SetWorkflow 的签名）。
// cause 是「装配时建表失败」那句病因：非空时两条出口统一 503 并把它带回去，
// 不许让界面读成「这个招聘源还没生成过工作流」。
func (h *WorkflowHandler) withSiteFlow(gen SiteFlowGeneratorService, flows SiteFlowStoreService, cause string) *WorkflowHandler {
	h.siteGen = gen
	h.siteFlows = flows
	h.siteFlowCause = cause
	return h
}

// registerSiteFlowRoutes 挂那三条按 (工作流, 节点) 走的路由（由 register 调用，与档案/招聘源同一分组形状）。
//
// 站点预设那一条不在这里挂：它与 /api/ai/workflows/:id 同段数，必须排在通配之前，
// 见 workflow_handler.go 的 register。
func (h *WorkflowHandler) registerSiteFlowRoutes(r *services.Router) {
	r.Post("/api/ai/workflows/:id/nodes/:nid/generate", h.generateSiteFlow)
	r.Get("/api/ai/workflows/:id/site-flows", h.listSiteFlows)
	r.Get("/api/ai/workflows/:id/nodes/:nid/site-flow", h.siteFlowDetail)
}

// listSitePresets GET /api/ai/workflows/site-presets
//
// 交出后端那一份「国内常用招聘网站」清单（applypilot.SitePresets），界面上那枚下拉现读它。
// 这条是静态清单、不读盘也不读库，所以它没有「读不出来」这一态——清单里缺一家是代码没写，
// 不是运行时坏了，那种事由包内判据钉，不该由一句 503 骗用户在界面上等。
//
// 每行三格都带回：名字给下拉念，域名与首页网址分别落进「站点域名」「入口网址」那两格。
// 只交这两样值、不交一份「选中项」：当前节点填的是哪一家由前端拿自己的 config.site 比，
// 后端并不知道用户开的是哪一枚节点。
func (h *WorkflowHandler) listSitePresets(c *services.Ctx) error {
	arr := jsonx.NewArray()
	for _, p := range applypilot.SitePresets {
		arr.Add(jsonx.NewObject().Put("name", p.Name).Put("domain", p.Domain).Put("homeUrl", p.HomeURL))
	}
	c.Ok(jsonx.NewObject().Put("sites", arr))
	return nil
}

// siteFlowReady 两条出口的共用水闸：没装配存储、或装配时表就没建出来，一律不可用。
func (h *WorkflowHandler) siteFlowReady() bool {
	return h.siteFlows != nil && h.siteFlowCause == ""
}

// siteFlowUnavailable 把「为什么用不了」说清：装配漏接与建表失败是两种病因，文案要能分开。
func (h *WorkflowHandler) siteFlowUnavailable(c *services.Ctx) {
	if h.siteFlows != nil && h.siteFlowCause != "" {
		c.Fail(503, "SITE_FLOW_UNAVAILABLE", "站点工作流存储没建出来："+h.siteFlowCause+"（这一份是库的问题，不是还没生成）")
	}
	c.Fail(503, "SITE_FLOW_NOT_READY", "站点工作流模块未装配")
	return
}

// generateSiteFlow 右击「生成工作流」的落点：起一次异步生成，立刻回那一行（status=generating）。
//
// 输入不合法（网址空 / 没绑员工 / 节点不是招聘源）一律 400 带原话，绝不先落一行再报错——
// 那会让界面上出现一份谁都读不懂的 failed。
func (h *WorkflowHandler) generateSiteFlow(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", "工作流模块未装配")
		return nil
	}
	if !h.siteFlowReady() {
		h.siteFlowUnavailable(c)
		return nil
	}
	if h.siteGen == nil {
		c.Fail(503, "SITE_FLOW_NOT_READY", "生成执行体未装配（agentloop 引擎没接进工作流）")
		return nil
	}
	wf, err := h.store.Get(c.Param("id"))
	if err != nil {
		c.Fail(500, "WORKFLOW_GET_FAILED", err.Error())
		return nil
	}
	if wf == nil {
		c.Fail(404, "WORKFLOW_NOT_FOUND", "工作流不存在")
		return nil
	}
	node, ok := findGraphNode(wf, c.Param("nid"))
	if !ok {
		c.Fail(404, "NODE_NOT_FOUND", "画布上没有这个节点（id="+c.Param("nid")+"）")
		return nil
	}
	if node.Type != workflow.NodeSource {
		c.Fail(400, "NOT_A_SOURCE_NODE", "只有「招聘源」节点能生成工作流，这个节点是 "+node.Type)
		return nil
	}
	in, cause := workflow.FlowInputFromNode(wf, node)
	if cause != "" {
		c.Fail(400, "SITE_FLOW_INPUT_INVALID", cause)
		return nil
	}
	if in.ResumePath == "" {
		// 界面上的简历节点只存 candidateId（档案只有一个真相，画布里不复制第二份路径），
		// 而生成要的是「用 browser_upload 上传哪一份文件」。不在这里换回原件路径，提示词就永远走
		// 「这一轮没有简历文件」那一支，生成出来的序列里没有上传那一步，回放再准也发不出简历。
		path, why := h.resumePathForCanvas(wf)
		if why != "" {
			c.Fail(400, "SITE_FLOW_INPUT_INVALID", why)
			return nil
		}
		in.ResumePath = path
	}
	f, err := h.siteGen.Generate(in)
	if err != nil {
		// 派发/落库失败：行已被生成链写成 failed 的场合也在这一句里（错误文本就是那句病因）。
		c.Fail(500, "SITE_FLOW_GENERATE_FAILED", err.Error())
		return nil
	}
	c.Ok(siteFlowJSON(f, false, driftOfRow(wf, "", f)))
	return nil
}

// canvasForDrift 取这条工作流的画布，用来核对每行序列钉住的指向。
//
// 三个读不到的分支各回一句点名的「核对不了」，回给界面的那格必须非空——空串在角标上就是
// 「对得上、可以回放」，读不出来时把它留空等于替用户担保一份没核对过的序列。
// 第二个返回值是「核对不了」那句；空串 = 画布拿到了。
func (h *WorkflowHandler) canvasForDrift(id string) (*workflow.Workflow, string) {
	wf, err := h.store.Get(id)
	if err != nil {
		return nil, "画布现在读不出来（" + err.Error() + "），这几行序列的指向没法核对——这不是「没改过」"
	}
	if wf == nil {
		return nil, "画布上已经找不到这条工作流，那一行序列无从核对"
	}
	if wf.GraphUnreadable {
		return nil, "画布那份 graph_json 读不出来（" + wf.GraphErr + "），这一枚的指向没法核对——这不是「没改过」"
	}
	return wf, ""
}

// driftOfRow 一行序列与它那枚节点现在的指向核对。
//
// 判据本身住在 workflow.SiteFlowTargetDrift——执行体与界面共用一枚，两边各写一份就会漂出两种说法：
// 界面上说「对得上」而执行体拒跑（或反过来）都算这一族坏掉。
func driftOfRow(wf *workflow.Workflow, canvasCause string, f *applypilot.SiteFlow) string {
	if canvasCause != "" {
		return canvasCause
	}
	node, ok := findGraphNode(wf, f.NodeID)
	if !ok {
		return "画布上已经没有这枚节点（那行序列还留在库里），指向无从核对"
	}
	return workflow.SiteFlowTargetDrift(node, f)
}

// listSiteFlows 列出这条工作流上每个招聘源的适配结果（画布渲染时读一次，节点角标据此画状态）。
//
// 每一行都带一句 driftCause：那行序列钉住的指向与节点现在填的那一格核对结果（改过就点名，
// 执行体同一趟会拒跑——两边共用一枚谓词，不会出现「界面说能用、跑起来拒跑」）。
// 部分读数不能整表作废：库里某一行步骤坏了，其余节点照旧显示，病因另起一句带给界面
// （与审核队列那一族「交出能读的 + 点名读不出的」同一形状）。
func (h *WorkflowHandler) listSiteFlows(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", "工作流模块未装配")
		return nil
	}
	if !h.siteFlowReady() {
		h.siteFlowUnavailable(c)
		return nil
	}
	rows, err := h.siteFlows.ListSiteFlows(c.Param("id"))
	if err != nil && len(rows) == 0 {
		c.Fail(500, "SITE_FLOW_LIST_FAILED", err.Error())
		return nil
	}
	wf, canvasCause := h.canvasForDrift(c.Param("id"))
	arr := jsonx.NewArray()
	for _, f := range rows {
		arr.Add(siteFlowJSON(f, false, driftOfRow(wf, canvasCause, f)))
	}
	out := jsonx.NewObject().Put("siteFlows", arr)
	if err != nil {
		out.Put("cause", err.Error())
	}
	c.Ok(out)
	return nil
}

// siteFlowDetail 单个节点的适配结果（点开节点属性弹窗时读那一份，带完整步骤）。
func (h *WorkflowHandler) siteFlowDetail(c *services.Ctx) error {
	if !h.siteFlowReady() {
		h.siteFlowUnavailable(c)
		return nil
	}
	f, found, err := h.siteFlows.SiteFlowForNode(c.Param("id"), c.Param("nid"))
	if err != nil {
		c.Fail(500, "SITE_FLOW_GET_FAILED", err.Error())
		return nil
	}
	if !found {
		c.Ok(jsonx.NewObject().Put("found", false).
			Put("cause", "这个招聘源还没生成过工作流（右击节点上的输出接口选「生成工作流」）"))
		return nil
	}
	wf, canvasCause := h.canvasForDrift(c.Param("id"))
	c.Ok(siteFlowJSON(f, true, driftOfRow(wf, canvasCause, f)))
	return nil
}

// findGraphNode 按 id 在画布上找节点（画布读不出来时自然找不到，调用点已先过 store.Get 的错误闸）。
func findGraphNode(wf *workflow.Workflow, id string) (workflow.GraphNode, bool) {
	for _, n := range wf.Graph.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return workflow.GraphNode{}, false
}

// resumePathForCanvas 把画布上那枚简历节点的「档案引用」换成能上传的原件路径。
//
// 拿不到路径的形状分三档（口径②：「读不出来」必须和「没有」长得不一样）：
//   - 画布上没有简历节点 / 档案模块没装配 / 盘上真没档案（Load 的病因是空的）/ 档案里 resume_path 是空的
//     → 回 ("", "")：生成提示词自己那句「这一轮没有简历文件，附件那一步只做到定位到上传控件」
//     就是给这件事准备的，在这里再编一句只会和它分叉；
//   - 档案坏在路上（Load 给了病因：解析不了、目录读不了）→ 回病因并让调用点 400。这一档最坏：
//     照旧走「没有简历文件」那一支，等于把一次读取失败洗成一份「已验证」的不带附件序列，而第五道闸
//     正是靠钉住的那份路径才生效的，它会被整道跳过；
//   - 简历节点指的 id 与盘上那份对不上 → 同样 400：这不是「还没上传」，是引用已经飘到另一份档案上去了，
//     照原样生成出来的序列会上传一份用户没选的文件。
func (h *WorkflowHandler) resumePathForCanvas(wf *workflow.Workflow) (string, string) {
	var resume *workflow.GraphNode
	for i, n := range wf.Graph.Nodes {
		if n.Type == workflow.NodeResume {
			resume = &wf.Graph.Nodes[i]
			break
		}
	}
	if resume == nil || h.cand == nil {
		return "", ""
	}
	cand, why := h.cand.Load()
	if cand == nil {
		if cause := strings.TrimSpace(why); cause != "" {
			return "", "简历这一轮读不出来（" + cause + "）：这一轮不去生成，免得把「读不出来」当成「没有简历」，生成出一份不带附件的序列还判成已验证"
		}
		return "", ""
	}
	want := strings.TrimSpace(nodeCfgStr(resume.Config, "candidateId"))
	if want != "" && strings.TrimSpace(cand.ID) != want {
		return "", "简历节点指向的档案是 " + want + "，盘上那一份是 " + strings.TrimSpace(cand.ID) +
			"（引用对不上，这一轮不去生成，免得序列里上传一份没选过的文件）"
	}
	return strings.TrimSpace(cand.ResumePath), ""
}

// nodeCfgStr 读节点 config 里的一格文本（画布来自 JSON，非字符串一律当没填）。
func nodeCfgStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

// siteFlowJSON 把一份站点序列摊成回包。steps=false 时只给步数（列表页不需要把整份序列灌进每一行）。
func siteFlowJSON(f *applypilot.SiteFlow, withSteps bool, driftCause string) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", f.ID)
	o.Put("workflowId", f.WorkflowID)
	o.Put("nodeId", f.NodeID)
	o.Put("site", f.Site)
	o.Put("url", f.URL)
	o.Put("keywords", f.Keywords)
	o.Put("city", f.City)
	o.Put("status", f.Status)
	o.Put("cause", f.Cause)
	o.Put("jobUrl", f.JobURL)
	o.Put("resumePath", f.ResumePath)
	o.Put("stepCount", len(f.Steps))
	// 某一行步骤坏掉时点名到这一行：界面据此把这枚节点的角标画坏，而不是绿色的「已验证 0 步」。
	if strings.TrimSpace(f.StepsCause) != "" {
		o.Put("stepsCause", f.StepsCause)
	}
	o.Put("runCount", f.RunCount)
	// 指向核对结果是读时派生的（库里没这列）：界面据此画角标，执行体据同一枚谓词决定放不放行。
	o.Put("driftCause", driftCause)
	o.Put("createdAt", f.CreatedAt)
	o.Put("provenAt", f.ProvenAt)
	if withSteps {
		arr := jsonx.NewArray()
		for _, s := range f.Steps {
			args := jsonx.NewObject()
			for k, v := range s.Args {
				args.Put(k, v)
			}
			arr.Add(jsonx.NewObject().Put("tool", s.Tool).Put("summary", s.Summary).Put("args", args))
		}
		o.Put("steps", arr)
	}
	return o
}
