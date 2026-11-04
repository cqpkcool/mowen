package workflow

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// 第 18 轮（Q-3/Q-4）：一个招聘源适配一份「在这个站上真跑通过」的浏览器操作序列。
//
// 口径（用户 2026-11-03 需求）：不走公开 API，全部由 agentloop 驱动浏览器干活；
// 生成出来的那份序列按 (workflow_id, node_id) 存进 ap_site_flows，回放时逐步喂给同一批工具。

// browserToolNames 生成与回放两条路上唯一合法的浏览器工具名。
//
// 为什么要一份名单而不是让模型自由发挥：① 提示词要告诉模型「只能用这些」，
// 否则它会编出 browser_fill_form 这种不存在的名字；② 判 ready 时要能认出
// 「这份序列根本没在驱动浏览器」（模型纯靠自述交了一份 JSON 也算跑通的话，就是假成功）。
// 名单取自 tool/nuphus 里常驻注册的那一族（factory.go 无条件注册），不是外部 MCP。
var browserToolNames = []string{
	"browser_navigate", "browser_snapshot", "browser_extract", "browser_screenshot",
	"browser_click", "browser_type", "browser_press", "browser_scroll",
	"browser_upload", "browser_wait_for", "browser_evaluate", "browser_exec",
	"browser_cookies_get", "browser_cookies_set", "browser_new_tab",
	"browser_list_tabs", "browser_switch_tab", "browser_back", "browser_forward",
}

// isBrowserTool 工具名是否在名单内。
func isBrowserTool(name string) bool {
	n := strings.TrimSpace(name)
	for _, b := range browserToolNames {
		if b == n {
			return true
		}
	}
	return false
}

// SiteFlowGeneratorDeps 装配依赖。Loop 复用 runner 那一份派发契约（同一个 loopsvc.Engine）。
type SiteFlowGeneratorDeps struct {
	Loop  loopDispatcher
	Flows applypilot.SiteFlowStore
	Log   runnerLog
}

// SiteFlowGenerator 招聘源节点的「生成工作流」执行体。
//
// 一次生成 = 落一行 generating → 异步派发绑定员工的 agentloop（带浏览器工具）→
// 完成回调里把最后一句输出解析成步骤序列 → 真达标才置 ready，否则置 failed 并写明病因。
type SiteFlowGenerator struct {
	loop  loopDispatcher
	flows applypilot.SiteFlowStore
	log   runnerLog
}

// NewSiteFlowGenerator 构造。
func NewSiteFlowGenerator(d SiteFlowGeneratorDeps) *SiteFlowGenerator {
	return &SiteFlowGenerator{loop: d.Loop, flows: d.Flows, log: d.Log}
}

// cfgStr 读节点 config 里的字符串项（画布存的是 JSON，数字会是 float64，这里只认字符串）。
func cfgStr(m map[string]any, key string) string {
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
	return strings.TrimSpace(s)
}

// GenerateInput 一次生成的输入：来自 wf_source 节点的那几格录入。
type GenerateInput struct {
	WorkflowID string
	NodeID     string
	Site       string
	URL        string
	Keywords   string
	City       string
	// ResumePath 简历节点上那份简历的盘上路径（回放时要上传它）；空 = 还没生成简历。
	ResumePath string
	// WorkerID 工作流绑定的员工；生成这一轮就派发给它（画布、模型、浏览器都归它）。
	WorkerID string
}

// Generate 起一次生成并立刻返回那一行（status=generating）。
//
// 返回的 error 只表达「这一轮没能开始」：录入不合法、存储没装配、派发失败。
// 这三种都当场把行写成 failed 并带上病因（除非连行都写不进去），界面刷新就能看到，
// 不会出现「点了生成，界面上什么都没有」。
func (g *SiteFlowGenerator) Generate(in GenerateInput) (*applypilot.SiteFlow, error) {
	if g.flows == nil {
		return nil, applypilot.ErrSiteFlowStoreNil
	}
	if strings.TrimSpace(in.WorkflowID) == "" || strings.TrimSpace(in.NodeID) == "" {
		return nil, common.ErrBadRequest("生成站点工作流缺 workflow_id/node_id")
	}
	if in.URL == "" {
		return nil, common.ErrBadRequest("招聘源没填入口网址：先在节点里录入这个招聘站的地址（如 https://zhipin.com/…）")
	}
	if strings.TrimSpace(in.WorkerID) == "" {
		return nil, common.ErrBadRequest("工作流没绑定员工：生成这一轮要派给某个员工的 agentloop 去驱动浏览器，先去面板上选员工")
	}

	f := &applypilot.SiteFlow{
		WorkflowID: in.WorkflowID,
		NodeID:     in.NodeID,
		Site:       in.Site,
		URL:        in.URL,
		Keywords:   in.Keywords,
		City:       in.City,
		ResumePath: in.ResumePath,
		Status:     applypilot.SiteFlowGenerating,
		Cause:      "已交给员工 " + in.WorkerID + " 生成，正在用浏览器摸索这个站点的投递流程",
	}
	if err := g.flows.SaveSiteFlow(f); err != nil {
		return nil, err
	}
	if g.loop == nil {
		cause := "执行引擎未装配（agentloop 引擎没接进工作流），这一轮一个工具都没调用"
		if err := g.markFailed(f, cause); err != nil {
			return f, err
		}
		return f, common.ErrInternal(cause, nil)
	}

	task := siteFlowTask(in)
	// 会话 id 每次生成都换一枚：不能按 (工作流,节点) 定死复用同一枚。硬事实两条——
	// agent 起手的上下文就是 memory.LoadContext(sessionID)（internal/agent/impl/loop_session.go:199），
	// 而 WorkerSessionDao.Ensure 对同一个 id 返回已有会话。定死的 id 于是把上一轮那些浏览器工具调用
	// 整段带进这一轮，模型照着旧计划复述一遍、一次浏览器都不碰，这一轮照样 done 收尾并把旧序列覆盖
	// 上去、判成 ready（2026-11-04 e2e 实测：重新生成后模型问答没多一次、站点一份申请都没多收）。
	sid := "wfsrc-" + in.WorkflowID + "-" + in.NodeID + "-" + common.IDOf("g")
	wfID, nodeID := in.WorkflowID, in.NodeID
	done := f
	_, err := g.loop.RunForWorkerAsync(in.WorkerID, task, sid, loopsvc.RunOptions{
		OnComplete: func(run *loopdao.LoopRun) { g.finish(done, wfID, nodeID, run) },
	})
	if err != nil {
		cause := "派发给员工「" + in.WorkerID + "」失败：" + err.Error()
		if e2 := g.markFailed(f, cause); e2 != nil {
			return f, e2
		}
		return f, common.ErrInternal(cause, err)
	}
	if g.log != nil {
		g.log.Infof("[siteflow] 生成已派发 worker=%s wf=%s node=%s url=%s", in.WorkerID, in.WorkflowID, in.NodeID, in.URL)
	}
	return f, nil
}

// finish 异步完成回调：把这一轮的收尾换成站点工作流的状态与病因。
//
// 回调里绝不能抛：engine 的 OnComplete 是在跑循环的协程上直接调的，panic 会把那一轮
// 运行记录一起带走。所有失败只落库 + 打日志。
func (g *SiteFlowGenerator) finish(base *applypilot.SiteFlow, wfID, nodeID string, run *loopdao.LoopRun) {
	if g.flows == nil {
		return
	}
	f := base
	f.WorkflowID, f.NodeID = wfID, nodeID
	if run == nil {
		f.Status = applypilot.SiteFlowFailed
		f.Cause = "这一轮没有收尾记录（agentloop 的运行行是空的），所以不能当作已验证"
	} else {
		f.Steps, f.Status, f.Cause = judgeSiteFlowRun(run, f.ResumePath)
		if f.Status == applypilot.SiteFlowReady {
			f.ProvenAt = time.Now().UnixMilli()
			f.JobURL = lastNavigateURL(f.Steps)
		}
	}
	if err := g.saveSiteFlowRetrying(f); err != nil {
		if g.log != nil {
			g.log.Warnf("[siteflow] 收尾写库失败（已重试）wf=%s node=%s: %v", wfID, nodeID, err)
		}
		return
	}
	if g.log != nil {
		g.log.Infof("[siteflow] 收尾 wf=%s node=%s status=%s steps=%d cause=%s",
			wfID, nodeID, f.Status, len(f.Steps), f.Cause)
	}
}

// saveSiteFlowRetrying 收尾只此一次落库机会：攒到这里的是「这一轮真在浏览器跑完」的终态，
// 写不进去这一轮就白跑。正常几乎不失败；唯一现实的一次性失败是 SQLite 写锁（导入大批量时会阻塞数秒，
// 见本仓 SQLite WAL 读写锁记录），所以退避重试几次——否则「生成明明成功、角标却永远挂着生成中」
// 就把一次成功说成了「没发生」（口径②：降级必须点名，绝不把成功洗成没生成）。
func (g *SiteFlowGenerator) saveSiteFlowRetrying(f *applypilot.SiteFlow) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := g.flows.SaveSiteFlow(f); err == nil {
			return nil
		} else {
			lastErr = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return lastErr
}

// markFailed 把一份行写成 failed 并带上病因（病因同时返给调用方，界面与 HTTP 文案一致）。
func (g *SiteFlowGenerator) markFailed(f *applypilot.SiteFlow, cause string) error {
	f.Status = applypilot.SiteFlowFailed
	f.Cause = cause
	return g.flows.SaveSiteFlow(f)
}

// judgeSiteFlowRun 按「这一轮真的用浏览器跑通了」这一条尺子裁一次运行。
//
// 五道闸，任一道不过就 failed 并点名是哪一道（口径②：降级必须说得出原因，绝不写「投递成功」）。
// 下面这个次序就是代码里的判定次序，不是按「读起来顺」排的：
//  1. 收尾状态必须是 done（error/aborted/limit/running 都说明这一轮没走完）；
//  2. 至少问过两轮模型（TotalCalls>=2）。这一格记的是「本轮模型问答次数」
//     （internal/loop/services/engine_run.go:575），不是工具调用次数：只问一次就把答案交了，
//     中间没有任何一轮在等浏览器工具回话，那份序列是模型自述编的，等于没碰过浏览器。
//  3. 最后一句输出里必须解析得出非空步骤序列，且步数不超过库里那一格的容量（MaxSiteFlowSteps）——
//     超了整份拒收：「跑通的那一段太长了」本身就是一种没跑通，不能靠截尾蒙过去；
//  4. 每一步的工具名必须在 browserToolNames 里（挡住模型自造工具、也挡住「纯文本交差」），
//     且序列里至少有一步是 browser_navigate——从没打开过任何页面的序列不可回放；
//  5. 这一轮钉住了简历（pinnedResume 非空 = 生成那一刻从档案里取到了原件路径），序列里就得有一步真的把
//     文件传上去：一份不带附件的序列就算每一步都成了，交出去的也不是一份简历，而用户点的是「投简历」。
//     pinnedResume 是空的就整道跳过——提示词那句「这一轮没有简历文件，附件那一步只做到定位到上传控件」
//     就是为它准备的，在这里再补一句只会和那一句分叉。
func judgeSiteFlowRun(run *loopdao.LoopRun, pinnedResume string) ([]applypilot.SiteStep, string, string) {
	if run.Status != loopdao.LoopStatusDone {
		msg := strings.TrimSpace(run.ErrorMsg)
		if msg == "" {
			msg = "没有错误详情"
		}
		return nil, applypilot.SiteFlowFailed,
			"这一轮以「" + run.Status + "」收尾，没跑完（" + msg + "）：这份序列不能算已验证"
	}
	if run.TotalCalls < 2 {
		return nil, applypilot.SiteFlowFailed,
			"这一轮只向模型问了 " + itoa(run.TotalCalls) + " 次就收尾（这一格记的是本轮模型问答次数，" +
				"见 internal/loop/services/engine_run.go:575「回写本轮实际模型调用次数」，不是工具调用次数）：" +
				"只问一次就把答案交了，中间没有任何一轮在等浏览器工具回话，等于没碰过浏览器。" +
				"多半是该员工的画布没放行 browser_* 工具，去能力配置里勾上浏览器工具再生成"
	}
	steps, err := parseSiteFlowSteps(run.LastOutput)
	if err != nil {
		return nil, applypilot.SiteFlowFailed, "这一轮跑完了但最后一句输出里没给出可用的步骤序列：" + err.Error() +
			"（要求输出一个 JSON 数组，每项形如 {\"tool\":\"browser_navigate\",\"summary\":\"…\",\"args\":{…}}）"
	}
	if len(steps) > applypilot.MaxSiteFlowSteps {
		// 步骤一律不交回（nil）：这一行要写成 failed，而 failed 行带着半截序列只会诱导人去点回放。
		return nil, applypilot.SiteFlowFailed,
			"这份序列有 " + itoa(len(steps)) + " 步，超过库里一格的容量 " + itoa(applypilot.MaxSiteFlowSteps) +
				" 步，整份没存（截成最后 60 步会让回放从一个从没打开过的页面中间开始）：" +
				"这一轮不算已验证，去把该员工的搜索/滚动步数收敛一点再生成一次"
	}
	for i, s := range steps {
		if !isBrowserTool(s.Tool) {
			return steps, applypilot.SiteFlowFailed, "第 " + itoa(i+1) + " 步的工具「" + s.Tool +
				"」不是本项目注册的浏览器工具，这份序列回放不了"
		}
	}
	var hasNav bool
	for _, s := range steps {
		if s.Tool == "browser_navigate" {
			hasNav = true
			break
		}
	}
	if !hasNav {
		return steps, applypilot.SiteFlowFailed, "这份序列里没有 browser_navigate（从没打开过任何页面），不能算在这个站上跑通过"
	}
	if pinnedResume != "" && !hasResumeUpload(steps) {
		return steps, applypilot.SiteFlowFailed,
			"这一轮没把简历传上去（钉住的那份是 " + clip(pinnedResume, 48) +
				"，可序列里没有一步带文件路径的 browser_upload）：这份序列交出去的申请不带简历，不能算已验证"
	}
	return steps, applypilot.SiteFlowReady, ""
}

// hasResumeUpload 这份序列里是否真有一步把文件送进了页面。
//
// 只认「browser_upload 那一格的 file_path 非空」，刻意不比对送的是不是钉住那一串字符：模型常把
// 绝对路径写成相对该员工工作目录的名字（回放时 browser_upload 就按那个目录解析，e2e 那一串就是这么跑的），
// 按相等判会把「真的传了」读成「没传」——编出来一句病因比没有病因更坏。
// 生成与回放合法的十九枚工具里，能把文件送进页面的只有 browser_upload 这一枚（见 browserToolNames），
// 所以这一条既不查漏，也不需要认路径写法。
func hasResumeUpload(steps []applypilot.SiteStep) bool {
	for _, s := range steps {
		if s.Tool == "browser_upload" && strings.TrimSpace(s.Args["file_path"]) != "" {
			return true
		}
	}
	return false
}

// parseSiteFlowSteps 从模型的最后一句输出里取出步骤 JSON 数组。
//
// 容错三样：markdown 代码围栏、数组前后那段解释文字、args 里的数字/布尔值（要转成字符串才进得去
// SiteStep.Args）。解析不出来就返回错误，交回 judgeSiteFlowRun 点名——不许回一个空数组当「跑通了」。
func parseSiteFlowSteps(out string) ([]applypilot.SiteStep, error) {
	raw := strings.TrimSpace(out)
	if raw == "" {
		return nil, common.ErrBadRequest("输出是空的")
	}
	if i := strings.Index(raw, "```"); i >= 0 {
		raw = raw[i+3:]
		if j := strings.IndexAny(raw, " \n"); j >= 0 && j < 12 {
			raw = raw[j:]
		}
	}
	a := strings.Index(raw, "[")
	b := strings.LastIndex(raw, "]")
	if a < 0 || b <= a {
		return nil, common.ErrBadRequest("里面没有 JSON 数组（拿到的是这段文字：" + clip(raw, 80) + "）")
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(raw[a:b+1]), &items); err != nil {
		return nil, common.ErrBadRequest("JSON 数组解析失败（" + err.Error() + "）")
	}
	if len(items) == 0 {
		return nil, common.ErrBadRequest("数组是空的，一步都没有")
	}
	steps := make([]applypilot.SiteStep, 0, len(items))
	for _, it := range items {
		s := applypilot.SiteStep{}
		s.Tool, _ = it["tool"].(string)
		s.Summary, _ = it["summary"].(string)
		s.Tool = strings.TrimSpace(s.Tool)
		s.Summary = strings.TrimSpace(s.Summary)
		if args, ok := it["args"].(map[string]any); ok {
			s.Args = stringifyArgs(args)
		}
		steps = append(steps, s)
	}
	return steps, nil
}

// stringifyArgs 把工具参数统一成字符串表（回放置入 map[string]string，JSON 里的数字/布尔要先转文本）。
func stringifyArgs(m map[string]any) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		switch x := v.(type) {
		case string:
			out[k] = x
		case bool:
			if x {
				out[k] = "true"
			} else {
				out[k] = "false"
			}
		case float64:
			out[k] = numText(x)
		default:
			b, err := json.Marshal(v)
			if err != nil {
				continue
			}
			out[k] = string(b)
		}
	}
	return out
}

// itoa64 把 JSON 解出来的数字写成十进制文本（float64 直接 FormatFloat 会带小数点）。
func numText(f float64) string {
	b, err := json.Marshal(f)
	if err != nil {
		return "0"
	}
	return string(b)
}

// lastNavigateURL 取序列里最后一步 browser_navigate 打开的地址，作为「验证那一次实际看到的职位入口」。
func lastNavigateURL(steps []applypilot.SiteStep) string {
	url := ""
	for _, s := range steps {
		if s.Tool == "browser_navigate" {
			if u := strings.TrimSpace(s.Args["url"]); u != "" {
				url = u
			}
		}
	}
	return url
}

// clip 截短一段文本用于报错文案（病因要说得出拿到了什么，但不能把整篇输出灌进界面一行里）。
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// siteFlowTask 生成这一轮的任务文本。
//
// 三件事必须写死在提示词里：只做「摸清流程并真的走一遍」，不许凭记忆编工具名，
// 收尾必须交一份可回放的 JSON 数组。简历路径给出去是为了让 upload 那一步是真的（不是占位符）。
func siteFlowTask(in GenerateInput) string {
	var b strings.Builder
	b.WriteString("你现在要用浏览器摸清一家招聘站的「投递简历」流程，并把它记成一份可回放的步骤序列。\n\n")
	b.WriteString("招聘源：" + in.Site + "\n入口网址：" + in.URL + "\n")
	if in.Keywords != "" {
		b.WriteString("搜索关键词：" + in.Keywords + "\n")
	}
	if in.City != "" {
		b.WriteString("城市：" + in.City + "\n")
	}
	b.WriteString("\n请按下面要求真的执行，不要只描述：\n")
	b.WriteString("1) 用 browser_navigate 打开入口网址，用 browser_snapshot / browser_extract 看清页面；\n")
	b.WriteString("2) 找到某个具体职位的投递入口，打开投递表单页；\n")
	if in.ResumePath != "" {
		b.WriteString("3) 表单里要填的字段照实填（姓名/邮箱/电话等可用示例值），简历附件用 browser_upload 上传这个文件：" +
			in.ResumePath + "；\n")
	} else {
		b.WriteString("3) 表单里要填的字段照实填；这一轮没有简历文件，附件那一步只做到「定位到上传控件」，不要编造文件路径；\n")
	}
	b.WriteString("4) 最后一步用 browser_click 真的把表单提交出去，并用 browser_extract 确认站点给出了回执文案。\n\n")
	b.WriteString("只允许调用这些工具：")
	b.WriteString(strings.Join(browserToolNames, "、"))
	b.WriteString("。\n\n")
	b.WriteString("收尾必须只输出一个 JSON 数组（不要包在解释文字里），每一项形如\n")
	b.WriteString("{\"tool\":\"browser_navigate\",\"summary\":\"打开职位列表\",\"args\":{\"url\":\"…\"}}\n")
	b.WriteString("args 的键与浏览器工具的真实参数一致（url / selector / text / file_path / keys 等）。\n")
	b.WriteString("如果这个站点需要登录、扫码或有验证码挡住而无法真的提交，就照实说明卡在哪一步，不要编出成功。\n")
	return b.String()
}

// FlowInputFromNode 把 wf_source 节点 + 简历节点上的路径组装成一次生成的输入。
//
// 单独成函数是为了让 handler 只负责「取画布、找这两枚节点」，判读形状住在这里、可被单测钉住。
func FlowInputFromNode(wf *Workflow, node GraphNode) (GenerateInput, string) {
	in := GenerateInput{
		WorkflowID: wf.ID,
		NodeID:     node.ID,
		Site:       cfgStr(node.Config, "site"),
		URL:        cfgStr(node.Config, "url"),
		Keywords:   cfgStr(node.Config, "keywords"),
		City:       cfgStr(node.Config, "city"),
		WorkerID:   strings.TrimSpace(wf.WorkerID),
	}
	for _, n := range wf.Graph.Nodes {
		if n.Type == NodeResume {
			in.ResumePath = cfgStr(n.Config, "resumePath")
			break
		}
	}
	if in.URL == "" {
		return in, "招聘源节点没填入口网址"
	}
	if in.WorkerID == "" {
		return in, "工作流没绑定员工"
	}
	return in, ""
}
