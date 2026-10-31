package handler

// 「AI 新建角色预设」的画布一致性闸。
//
// 为什么必须有这道闸（这是整条链路上唯一会造成静默废角色的地方）：
// 运行期某个节点能不能调某颗工具，取的是 **worker 勾选 ∩ 画布节点声明** 的交集
// （agent/impl 的 mergeCapabilityConfig → andCapability）。于是这两格单独看都「合法」的组合，
// 交集是空集：
//
//	预设 defaultTools = [read_file, write_file]  +  画布 = ps-designer（节点只放行 15 枚图片/PSD 工具）
//	⇒ 交集为空 ⇒ 这个角色一个工具都调不动，而维护列表那一格写着「2 个」。
//
// 模型不会自己想到这一层：它只知道「这个角色用得上哪些工具」，不知道那张画布在节点上另写了一份名单。
// 所以补交集这件事必须由服务端做，并把补了哪几枚如实报回去。
//
// 判据的唯一出处是 loop/dao 的画布工具契约表（CanvasToolContractOf），本文件不复制任何名单——
// 那张表已经被「逐类铺真图对账」的测试钉住，再抄一份就是给分叉留第二个落点。

import (
	"sort"
	"strings"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// presetCanvasAlignment 过完闸之后关于「画布 ↔ 工具」的全部结论，逐字段进 HTTP 响应给前端点名。
type presetCanvasAlignment struct {
	// Tools 对齐后的白名单。闸没动手时就是入参原值（含 nil：不限制）。
	Tools []string
	// Added 闸补进去的工具名：画布节点白名单里有、模型却没给、且当前注册表确实注册了。
	Added []string
	// Unmet 画布节点白名单里、但当前注册表没有的工具名。
	// 典型是 wechat-reply 的 wechat_send_message（companion 未注册）。不静默吞掉：
	// 这张画布此刻确实跑不起来，用户有权知道是「少了一个引擎」而不是「AI 配错了」。
	Unmet []string
	// DisabledNote 所选画布把 function calling 整条关掉了（simple / peer-debate / codeact / knowledge-qa），
	// 而这份白名单却给了工具。只报数、不改写，理由见 alignPresetToolsToCanvas 的第三条口径。
	DisabledNote int
}

// alignPresetToolsToCanvas 把预设的工具白名单对齐到所选画布的工具契约。
//
// 三条口径：
//  1. 白名单型画布（e2e-test / ps-designer / word-doc / wechat-reply）：把节点白名单里
//     「注册表有、模型没给」的那些补进 kept。只在 present=true（预设真的表过态）时补——
//     不限制的预设本来就把决定权交给员工自己的勾选，运行期照样会取交集，
//     此刻替它写一份名单等于把「不限制」悄悄改成「限制」，那是另一种静默。
//  2. 补进来的名字必须是注册表里真有的（走 catalog 求交）。画布模板写死了一枚已被摘掉的工具时，
//     补进去只会得到一个「AI 给了个不存在的工具名」的旧问题，那件事交给 Unmet 如实报。
//  3. 关工具型画布**不**把白名单抹成零工具。defaultTools 是「这个角色的能力」，画布是「这一轮怎么跑」：
//     用户把员工的画布从 simple 换回 standard 时，他期望那几枚勾选照旧生效，
//     而不是发现这个角色被一张他早已换掉的画布削成了零工具。这里只报 DisabledNote。
func alignPresetToolsToCanvas(loopType string, kept []string, present bool, catalog []presetToolEntry) presetCanvasAlignment {
	out := presetCanvasAlignment{Tools: kept, Added: []string{}, Unmet: []string{}}
	contract := loopdao.CanvasToolContractOf(loopType)
	switch contract.Stance {
	case loopdao.CanvasToolsDisabled:
		if present {
			out.DisabledNote = len(kept)
		}
		return out
	case loopdao.CanvasToolsFollow:
		return out
	case loopdao.CanvasToolsWhitelist:
		// 先分清「画布要的哪几枚注册表根本没有」——这一步与 present 无关，
		// 一张不表态的预设也可能撞上「这张画布当前跑不起来」。
		known := make(map[string]bool, len(catalog))
		for _, e := range catalog {
			known[e.Name] = true
		}
		have := make(map[string]bool, len(kept))
		for _, n := range kept {
			have[strings.TrimSpace(n)] = true
		}
		for _, want := range contract.Required {
			if !known[want] {
				out.Unmet = append(out.Unmet, want)
				continue
			}
			if !present || have[want] {
				continue // 不限制的预设不代写名单；模型已经给过的不重复补
			}
			out.Added = append(out.Added, want)
		}
		if len(out.Added) == 0 {
			return out
		}
		merged := append([]string{}, kept...)
		merged = append(merged, out.Added...)
		sort.Strings(merged)
		out.Tools = merged
		return out
	}
	return out
}

// parsePresetLoopTypeArg 收模型给的 loopType。
//
// 认不出的非空值不落成 standard、也不报错打断这次生成：落成空串（不表态）+ 把原值报回去。
// 回落 standard 是替用户做了一个他没做过的决定；整单失败则让他等完十秒只得到一句「重来」。
// 不表态是这里唯一两边都不骗的落点，而 prompt 与前端都会看见 droppedLoopType 那句话。
func parsePresetLoopTypeArg(raw string) (kept string, rejected string) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", ""
	}
	if !loopdao.IsValidLoopType(v) {
		return "", v
	}
	return v, ""
}
