package web

// 「一次提炼生成 = 一条完整动作链、一个浏览器页面」的接线围栏（2026-11-09）。
//
// 这类故障是静默的：模型在提炼 agentloop 里调一次 verify 工具就真跑一遍浏览器，
// create 自己又真跑一遍，窗口攒出 4 个标签；复合命令 fill && click 让点击永久短路。
// 单元测试证明「此刻函数行为对」，这里再钉住「接线没被后人拆散」：
//   - 真试跑在生成链路里只有 verifyAndHeal 一处；
//   - 提炼阶段的 verify 工具走静态自检，不碰真试跑入口；
//   - 生成前归一必须包含拆复合动作；
//   - 浏览器开页成功要收拢重复业务标签，不能只收空白页。

import (
	"strings"
	"testing"
)

func TestStatic_ExperienceCreateHasExactlyOneRealTrialChain(t *testing.T) {
	h := readRepoFile(t, "handler/workflow_experience_handler.go")
	countNeedle(t, h, "x.refinePipelineWithLoop(refineInput{", 1)
	countNeedle(t, h, "x.verifyAndHeal(w, bp, p, ev)", 1)
	countNeedle(t, h, "真试跑**只在下面 verifyAndHeal 一处**", 1)

	loop := readRepoFile(t, "handler/workflow_experience_loop.go")
	countNeedle(t, loop, `if name == "experience_verify_pipeline"`, 1)
	countNeedle(t, loop, "staticVerifyRefineSteps(args, x, ctx)", 1)
	// 提炼循环这一片不许出现真试跑入口；它只该读轨迹 / 整理 / 静态自检。
	countNeedle(t, loop, "x.verifyRun", 0)
	countNeedle(t, loop, "return t.Execute(args, ctx)", 1)
	if !strings.Contains(loop, "静态自检次数已用完") ||
		!strings.Contains(loop, "真试跑由生成环节在你交稿后统一做一次") {
		t.Error("提炼提示词没告诉模型「这里不真跑」，模型会继续反复请求试跑")
	}

	// 全局注册那枚仍要真跑：管理工具面板 /api/tools/execute 与 e2e V4/V7 依赖它。
	tools := readRepoFile(t, "handler/workflow_experience_tools.go")
	countNeedle(t, tools, "x.verifyRun(w, entry)", 1)
	countNeedle(t, tools, "有真实副作用", 1)
}

func TestStatic_ExperienceActionChainAndTabCleanupAreWired(t *testing.T) {
	det := readRepoFile(t, "handler/workflow_experience_deterministic.go")
	countNeedle(t, det, "splitCompoundActionSteps(steps)", 1)
	countNeedle(t, det, "func splitActionCommandParts(", 1)
	countNeedle(t, det, "func splitCompoundActionSteps(", 1)
	countNeedle(t, det, "relocateExperienceRefsWith(renum, extraSnapshot)", 1)

	br := readRepoFile(t, "../tool/impl/terminal_browser_open.go")
	countNeedle(t, br, "cleanupExtraTabs(parsed.prefix, parsed.url, run)", 1)
	countNeedle(t, br, "duplicateTabRefs(out, target)", 1)
	countNeedle(t, br, "func cleanupExtraTabs(", 1)
	countNeedle(t, br, "func duplicateTabRefs(", 1)
	// 旧的只清空白页的函数不该再被调用，否则业务页又会累积。
	countNeedle(t, br, "cleanupBlankTabs(parsed.prefix, run)", 0)
}
