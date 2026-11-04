package applypilot

import (
	"context"
	"fmt"
	"strings"
)

// StepRunner 执行一步浏览器操作（生产实现接 nuphus 的 chromedp 工具，测试用替身）。
//
// 为什么切在「一步」这一刀而不是「一份序列」：判据（跑了几步、第几步坏的、站点最后回了什么）
// 全部由 ReplayFlow 统一收，执行侧只对「这一个工具 + 这一组参数」负责，两条职责各自可测。
// 收成接口还有第二层用处——常驻 Chrome 进不了单测，而口径②「降级必须点名病因」恰恰要能在
// 没有浏览器的机器上钉住，否则那条规矩只剩真站点上跑一次才算数。
type StepRunner interface {
	// RunStep 执行一步；返回这一步的输出文本。失败必须回 error 且不许吞掉。
	//
	// 引擎没装配、工具名不认识、选择器在页面上找不到、Chrome 没起来——一律如实回 error。
	// 回一句空文本加 nil 等于替这一步说「成了」，而一份「每一步都成了」的序列就会被记成
	// 「申请已经交上去」——库里那条 applied 收不回来。
	RunStep(ctx context.Context, step SiteStep) (string, error)
}

// ReplayResult 一次确定性回放的结果。
//
// 一份结果只有一种读法：Applied 为真 <=> 整份序列一步不落地跑完了（见 ReplayFlow 的判据），
// 此时 Cause 为空；反之 Cause 必然非空且说得出停在哪、为什么。
type ReplayResult struct {
	// Applied 是否真的按这份序列把申请交出去了。false 永远带着 Cause，不存在「只是 false」。
	Applied bool
	// Output 停到哪儿时最后一步给出的文本：成功那次就是站点回执（界面上「投递成功」那句话的依据），
	// 失败那次可能是那一步吐出的半截页面文本——原样留着，不美化也不清空。
	Output string
	// Cause 没跑成的病因（Applied=true 时为空）。与 ReplayFlow 返回的 error 同一句话。
	Cause string
	// StepsRun 真跑完的步数：成功 = len(f.Steps)，失败 = 坏掉那一步之前跑完的那几条。
	StepsRun int
	// FailedAt 第几步失败（1 基，直接对上 SiteFlow.Steps 的下标 +1）；0 = 一步都没坏。
	FailedAt int
}

// ReplayFlow 把一份「在这个站上真跑通过」的序列按顺序喂给浏览器执行，全程没有模型参与。
//
// 这是 Q-5 的那条确定性回路：第 18 轮生成时由 agentloop 驱动浏览器摸索出序列（见
// workflow/site_flow_gen.go），回放时只按那份原文重放——不再问模型，因此不会再出现
// 「同一份流程这一趟走通、下一趟走歪」。序列里的每一步都只经 StepRunner 落到 browser_* 那一族
// 真浏览器工具上（口径①：不碰任何招聘站公开 API）。
//
// 判据与返回形状（口径②：任何降级都点得出原因）：
//   - 返回的 *ReplayResult 恒不为 nil，且每一格都读得出来；不 Applied 的形状一律有 Cause，
//     四种「还没开始跑」的形状（没有序列 / 序列空 / 状态不是 ready / 没有执行器）各说各话，
//     绝不含并成一句「回放失败」。
//   - error 与 Cause 同一句话，因此 Applied == (err == nil)：只检查 err 的调用方不可能把
//     降级读成成功；想知道「为什么」就读 Cause。
//   - 「状态不是 ready」那一档把这一行自己的 Cause 一起带出来（generating/failed 那格躺着生成链
//     写下的真病因）：只报「状态不对」等于把为什么没验证成功抹掉，界面与日志都只剩一句废话。
//   - 执行侧那句错误用 %w 接进来，所以调用方还能按哨兵分档（context.Canceled 是我们收的手，
//     其余是引擎或站点那一步真没做成）。
//   - 中途某步失败就停在那儿：不回滚、不重试、不跳过继续。已经点下去的那一步撤不回来，
//     接着往下点只会把一张填了一半的表单交出去。
//
// RunCount / ProvenAt 那笔账刻意不在这里记：这一条要保持纯（不碰存储、不碰时钟），
// 单测才钉得住判据本身；记账由调用方在 Applied=true 那次做（见 SiteFlowStore.SaveSiteFlow）。
func ReplayFlow(ctx context.Context, runner StepRunner, f *SiteFlow) (*ReplayResult, error) {
	res := &ReplayResult{}
	if f == nil {
		// 「这个节点没有序列」与「有序列但还没验证」是两句话：前者要去生成，后者要等它跑完。
		return res, res.failf("没有拿到站点工作流（这一份根本不存在），回放一步都没跑")
	}
	if len(f.Steps) == 0 {
		return res, res.failf("站点工作流 %s 里一步都没有，回放一步都没跑", flowName(f))
	}
	if f.Status != SiteFlowReady {
		own := strings.TrimSpace(f.Cause)
		if own != "" {
			// 这一格躺着生成链写下的真病因（为什么没验证成功），这里替它编一句就是抹掉它。
			return res, res.failf("站点工作流 %s 的状态是「%s」，不是 ready，不能回放（它自己那句病因：%s）",
				flowName(f), f.Status, own)
		}
		return res, res.failf("站点工作流 %s 的状态是「%s」，不是 ready，不能回放", flowName(f), f.Status)
	}
	if runner == nil {
		return res, res.failf("浏览器执行器未装配（回放要真的驱动 Chrome，不走任何招聘站公开 API），%s 的 %d 步一步都没跑",
			flowName(f), len(f.Steps))
	}
	for i, st := range f.Steps {
		// 一长串浏览器操作要能被「停止」和整轮时限打断：钟到了就收手，并且说清是我们要收手，
		// 不是站点拒了这份申请（否则审核队列里会多出一条假「投递失败」）。
		if cerr := ctx.Err(); cerr != nil {
			res.StepsRun = i
			res.FailedAt = i + 1
			return res, res.failf("第 %d 步（%s）没开始：这一轮先被停止或超时：%w", i+1, st.Tool, cerr)
		}
		out, err := runner.RunStep(ctx, st)
		if err != nil {
			// err 的原文一个字都不改地并进病因，并用 %w 保住这条链：那句「启动 Chrome 失败
			// （请确认已安装 Chrome…）」或「找不到选择器」才是人能下一步处理的东西，
			// 而调用方还要分得出这是引擎坏了、不是站点拒了投递。
			if strings.TrimSpace(out) != "" {
				res.Output = out
			}
			res.StepsRun = i
			res.FailedAt = i + 1
			return res, res.failf("第 %d 步（%s）失败：%w", i+1, st.Tool, err)
		}
		res.StepsRun = i + 1
		res.Output = out
	}
	res.Applied = true
	return res, nil
}

// failf 把「没跑成」写成一处，不留第二种读法：Cause 与返回的 error 恒为同一句话
// （Cause 就是 err.Error()），Applied 保持它的缺省 false——没有任何一条降级路径能把它翻成真。
// 传进去的格式串里带 %w 时那条链一并留住，调用方还能按哨兵错误分档。
func (r *ReplayResult) failf(format string, args ...any) error {
	err := fmt.Errorf(format, args...)
	r.Cause = err.Error()
	return err
}

// flowName 一份序列的可读名字（报错文案要用它指着那一行说话，而不是让用户去猜是哪枚节点）。
// 优先给 id，id 没填（生成链刚 new 出来那一段）就退到「节点 <node_id>」。
func flowName(f *SiteFlow) string {
	if id := strings.TrimSpace(f.ID); id != "" {
		return id
	}
	return "节点 " + strings.TrimSpace(f.NodeID)
}
