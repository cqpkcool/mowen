package workflow

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// 第 18 轮 Q-5：两节点画布（简历 + 招聘源）的执行语义 = 回放「在这个站上真跑通过」的那份序列。
//
// 与 runApply 那条老路的区别必须说清，否则后来人会以为两条都在投简历：
//   - runApply 跑的是「抓职位 → 评分 → 决策」，抓取靠 boards.json 里那些公开 JSON 接口；
//     用户已裁定这条路不用（口径①：不碰任何招聘站的公开 API）。
//   - runSiteFlow 不问模型、也不抓职位列表：序列是上一轮由 agentloop 驱动浏览器摸索出来、
//     并且真的提交成功过的那一份，这里只按原文一步步交给 browser_* 工具重放（不再摸索，
//     因此不会出现「同一份流程这一趟走通、下一趟走歪」）。
//   - 「一个招聘源适配一份」的键是 (workflow_id, node_id)：一枚节点一行、一枚节点一次回放。

// siteFlowReceiptClip 站点回执在摘要里最多占这么多字节。
//
// 为什么截：browser_extract 的失败输出可能是半截页面文本（几百 KB），整段进摘要会把
// round_traces 与界面那一行淹掉；截断必须看得见，所以句尾自己带「（已截断）」。
const siteFlowReceiptClip = 160

// runSiteFlow 逐个招聘源节点回放它的已验证序列，并把每一枚节点的处境汇成一句摘要。
//
// 判据（口径②「降级必须点名病因」，五种坏法各说各话，绝不含并成一句「回放失败」）：
//   - 存储没装配 / 建表失败 → RunSkipped，句子里点明「这是库的问题，不是还没生成」；
//   - 库里没有这一行 → RunSkipped，说「还没生成工作流」并给出操作入口（右击输出接口）；
//   - 状态是 generating / failed → RunSkipped，把那一行自己那格 cause 原样带出来；
//   - 状态是 ready、节点那几格却已经改了 → 同样不回放，一句点名是哪格从什么改成什么（第 22 轮 N-9，
//     这一档既不是「还没生成」也不是「这一轮跑坏了」，抬头单独给一档计数）；
//   - 真的重放了却坏在某一步（含执行器没装配）→ RunFailed，用 ReplayFlow 那句原文。
//
// 只有至少一枚节点整份序列一步不落地跑完，才允许回 RunOK；摘要里那句「站点回执」是
// 最后一步工具给的文本，不是我们替站点下的结论。
func (r *ApplyPilotRunner) runSiteFlow(ctx context.Context, wf *Workflow) (string, string) {
	var sources []GraphNode
	for _, n := range wf.Graph.Nodes {
		if n.Type == NodeSource {
			sources = append(sources, n)
		}
	}
	if r.flows == nil {
		cause := strings.TrimSpace(r.flowsCause)
		if cause == "" {
			cause = "装配时没把站点工作流存储接进执行体"
		}
		return RunSkipped, "站点工作流不能用，跳过本轮：" + cause +
			"（这不是「还没生成」，是那张 ap_site_flows 现在读不到；" + itoa(len(sources)) +
			" 个招聘源一个都没回放）"
	}
	if len(sources) == 0 {
		// isSiteFlowWorkflow 保证了这一条不会走到；留着是为了判据不依赖调用点（后来人换分派顺序时，
		// 这里必须还说得清「没有可回放的节点」，而不是交出一句空摘要）。
		return RunSkipped, "画布上没有「招聘源」节点，这一轮一个节点都没回放"
	}

	// 执行器按工作流绑定的员工身份造：简历与截图那些文件参数是相对该员工的工作目录解析的。
	// nil 时把 nil 直接交给 ReplayFlow——「浏览器执行器未装配」那句话只有一个出处，不在这里重述一遍。
	var runner applypilot.StepRunner
	if r.stepRunnerFor != nil {
		runner = r.stepRunnerFor(strings.TrimSpace(wf.WorkerID))
	}

	// 本轮闸门：档案里显式写了 max_per_round 才限，0/负数不猜一个数去卡用户画出来的节点。
	// 不接这一格的话，界面上「每轮最多投几家」那个旋钮在新链路上是装饰品（用户裁定：旋钮要真生效）。
	capN := 0
	profileErrs := ""
	if r.candSrc != nil {
		cand, _, cause := r.candSrc()
		if cause != "" {
			profileErrs = cause
		}
		if cand != nil && cand.Preferences.MaxPerRound > 0 {
			capN = cand.Preferences.MaxPerRound
		}
	}

	applied, hard, gated, stale := 0, 0, 0, 0
	var notes []string
	var receipts []string
	for _, n := range sources {
		who := siteFlowNodeLabel(n)
		if capN > 0 && applied >= capN {
			gated++
			notes = append(notes, who+"：本轮没轮到它（档案 max_per_round="+itoa(capN)+
				" 已经用满），一次操作都没做")
			continue
		}
		f, found, err := r.flows.SiteFlowForNode(wf.ID, n.ID)
		if err != nil {
			hard++
			notes = append(notes, who+"：库里那一行读不出来（"+err.Error()+"），这一枚一步都没回放")
			continue
		}
		if !found {
			notes = append(notes, who+"：还没生成工作流（右击它右侧那枚输出接口选「生成工作流」，由 agentloop 对着这个站真的走一遍）")
			continue
		}
		switch f.Status {
		case applypilot.SiteFlowGenerating:
			msg := who + "：还在生成（这一轮不等它，跑完会自动把序列写回库里）"
			if c := strings.TrimSpace(f.Cause); c != "" {
				msg += "（进度原文：" + c + "）"
			}
			notes = append(notes, msg)
			continue
		case applypilot.SiteFlowFailed:
			// 生成那一次就没验证通过——不重放。这一档不算 hard：不是这一轮跑坏了，
			// 是那份序列本来就不可信，用户下一步是重新生成而不是查浏览器。
			notes = append(notes, who+"：上次生成没跑通（"+siteFlowCauseOf(f)+"），这份序列不回放")
			continue
		case applypilot.SiteFlowReady:
		default:
			hard++
			notes = append(notes, who+"：库里那行的状态是「"+f.Status+"」，不在能识别的取值里，"+
				"这一枚一步都没回放（要么是被别的写入方改坏，要么这一行还没写完）")
			continue
		}

		// 指向核对排在回放之前（第 22 轮 N-9）：状态是 ready 只说明「那一次在那个站上真跑通过」，
		// 不说明节点现在指的是那个站。这里必须拒跑而不是照跑再附一句提醒——后者交出去的是
		// 用户没选的那份申请，摘要里的「交出去 N」就成了假的。
		if drift := SiteFlowTargetDrift(n, f); drift != "" {
			stale++
			notes = append(notes, who+"："+drift+"，这一轮这一枚一步都没回放；"+
				"右击它右侧那枚输出接口重新生成，跑通后这句话自己消失")
			continue
		}
		res, rerr := applypilot.ReplayFlow(ctx, runner, f)
		if rerr != nil {
			hard++
			notes = append(notes, who+"：回放失败（"+rerr.Error()+"）")
			continue
		}
		applied++
		if out := clipSiteFlowText(res.Output); out != "" {
			receipts = append(receipts, who+"「"+out+"」")
		}
		// 记账：这份序列又被真跑通一次（界面据此说「已验证 N 次」）。写不回去不影响「这次投出去了」，
		// 但必须点名——否则下一轮读到的 run_count 还是旧的，界面上的「已验证次数」会一直不涨。
		f.RunCount++
		f.ProvenAt = time.Now().UnixMilli()
		if serr := r.flows.SaveSiteFlow(f); serr != nil {
			notes = append(notes, who+"：这次真的交出去了，但回放次数没写回库里（"+serr.Error()+"）")
		}
	}

	head := "站点工作流回放「" + wf.Name + "」：交出去 " + itoa(applied) +
		" / 回放中途坏 " + itoa(hard) +
		" / 本轮没轮到 " + itoa(gated) +
		" / 指向已改待重新生成 " + itoa(stale) +
		"（招聘源 " + itoa(len(sources)) + " 枚；按已验证序列重放，模型与招聘站公开 API 都没参与）"
	if len(receipts) > 0 {
		head += "；站点最后一步给的文本：" + strings.Join(receipts, "；")
	}
	if len(notes) > 0 {
		head += "；逐枚点名：" + strings.Join(notes, "｜")
	}
	if profileErrs != "" {
		// 档案读不出来时本轮的闸门按「没配」走了（不限），这句必须自己说，否则「没轮到 0」会被读成按数限过。
		head += "（本轮档案读不出来，max_per_round 那道闸门没生效：" + profileErrs + "）"
	}

	switch {
	case applied > 0:
		r.log.Infof("[workflow] 工作流「%s」站点回放：交出去 %d / 坏 %d / 没轮到 %d", wf.Name, applied, hard, gated)
		return RunOK, head
	case hard > 0:
		return RunFailed, head
	default:
		// 走到这儿就是「一枚都没跑成，也没有一枚是真跑坏的」——即每枚都卡在还没生成 /
		// 还在生成 / 上次生成没通过 / 指向已改 / 本轮没轮到。那是待操作，不是故障，判 skipped。
		return RunSkipped, head
	}
}

// siteFlowNodeLabel 摘要里怎么称呼这一枚节点。
//
// 站点 + 入口网址一起给：用户认的是「zhipin.com 上那个职位页投出去了没」，节点 id 是库里的东西，
// 界面上看不见。只给站点在画布上只有一枚招聘源时够用，两枚指向同一个站的不同职位时，
// 「逐枚点名」就会出现两句一模一样的开头——「交出去 1」配上后面那句，读不出到底是哪一枚没投，
// 等于把一次退化洗成一堆同名的模糊话（第 29 轮 N-13，口径②：退化要点名到具体那一枚）。
// 站点没填就只给网址；两格都没填才退到节点名，再退到 id——一条都空时也要指得出是哪一格。
func siteFlowNodeLabel(n GraphNode) string {
	site := strings.TrimSpace(cfgStr(n.Config, "site"))
	url := cfgStr(n.Config, "url")
	switch {
	case site != "" && url != "":
		// 48 是与 showSiteFlowTarget 同一把尺（指向那句病因里的网址也按它截），两处截得一样长才对得上。
		return site + "「" + clip(url, 48) + "」"
	case site != "":
		return site
	case url != "":
		return "入口「" + clip(url, 48) + "」"
	}
	if name := strings.TrimSpace(n.Name); name != "" {
		return "节点「" + name + "」"
	}
	return "节点 " + n.ID
}

// siteFlowCauseOf 那一行自己躺着的病因。
//
// 空 cause 不能说成「没原因」：failed 状态却配一句空病因，是生成链自己没写全，
// 这里得替它把这件事讲出来，否则界面只显示「（）」，用户只会当成程序坏了。
func siteFlowCauseOf(f *applypilot.SiteFlow) string {
	c := strings.TrimSpace(f.Cause)
	if c != "" {
		return c
	}
	return "库里那行 failed 却没留下病因，只能重新一份一份生成"
}

// SiteFlowTargetDrift 核对「招聘源」节点现在的指向与那行序列生成时钉住的那几格。
//
// 为什么要核对（第 22 轮 N-9）：库里那行 ready 的序列，是 agentloop 对着当时的网站、入口网址、
// 关键词、城市真的走了一遍并把表单提交出去才成立的；序列里每一步的参数（browser_navigate 的 url、
// 搜索框里敲进去的词）都是那一趟的原文，且 ReplayFlow 一步不改地按原文重放。用户事后双击节点改了
// 指向，库里那行照旧写着 ready ⇒ 照旧回放就是在他已经不要的那个站上把旧表单交一次出去，
// 摘要还会说「交出去 1」、角标还画「已验证」——那是口径②里最坏的一种假成功。
//
// 返回一句能直接显示的病因（空串 = 对得上，含两边都空着那种）。执行体与界面共用这一枚谓词：
// 两边各写一份判断就会漂出两个真相，界面上说「对得上」而执行体拒跑（或反过来）都算这一族坏掉。
//
// 比较刻意分两档，混用会误伤：网站与入口网址先 TrimSpace 再忽略大小写和末尾斜杠
// （zhipin.com 与 ZHIPIN.COM/ 是同一个站，判成「改过」会逼用户白重生成一遍）；
// 关键词与城市按 TrimSpace 后的原文比——「北京」与「北京市」是两个搜索意图，不是同一件事的两种写法。
func SiteFlowTargetDrift(node GraphNode, f *applypilot.SiteFlow) string {
	if f == nil {
		return ""
	}
	var changed []string
	for _, p := range []struct {
		label string
		now   string
		then  string
		loose bool
	}{
		{"网站", cfgStr(node.Config, "site"), strings.TrimSpace(f.Site), true},
		{"入口网址", cfgStr(node.Config, "url"), strings.TrimSpace(f.URL), true},
		{"搜索关键词", cfgStr(node.Config, "keywords"), strings.TrimSpace(f.Keywords), false},
		{"城市", cfgStr(node.Config, "city"), strings.TrimSpace(f.City), false},
	} {
		if sameSiteFlowTarget(p.now, p.then, p.loose) {
			continue
		}
		changed = append(changed, p.label+"「"+showSiteFlowTarget(p.then)+"」→「"+showSiteFlowTarget(p.now)+"」")
	}
	if len(changed) == 0 {
		return ""
	}
	return "指向已改：" + strings.Join(changed, "、") + "（那份序列只按左边那份真跑通过）"
}

// sameSiteFlowTarget 一格指向算不算「没改」。loose 那两格先归一化大小写与末尾斜杠再比。
func sameSiteFlowTarget(now, then string, loose bool) bool {
	if loose {
		now = strings.TrimRight(strings.ToLower(now), "/")
		then = strings.TrimRight(strings.ToLower(then), "/")
	}
	return now == then
}

// showSiteFlowTarget 把一格的取值写成病因里读得出来的样子：空着就说空着（不说成「没有」），
// 太长只留前 48 个字——那串网址能把摘要那一行淹掉。
func showSiteFlowTarget(s string) string {
	if s == "" {
		return "（空着）"
	}
	return clip(s, 48)
}

// clipSiteFlowText 把工具输出截成能进摘要的一行，压掉换行（摘要是一行文本，不是日志文件）。
// 截断必须留痕：尾部加「…（已截断）」，否则半截回执读起来像站点就说这么多。
func clipSiteFlowText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	if len(s) <= siteFlowReceiptClip {
		return s
	}
	// 按字头回退，别把一个汉字的三字节切中间（界面渲染出 U+FFFD 会被读成正文坏了）。
	cut := siteFlowReceiptClip
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…（已截断）"
}
