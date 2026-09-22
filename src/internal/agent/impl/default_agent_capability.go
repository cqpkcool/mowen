// Package impl agent 主循环实现。
//
// 一次 Run 覆盖「模型回复 → 工具执行 → 把工具结果回喂模型」的完整多轮过程，
// 直到模型不再请求工具、用户取消、判定打转，或达到最大轮数。
//
// 三条硬约束：
//  1. 绝不抛异常——任何失败都收敛成 success=false 的 *ChatResult，并派发 ERROR 事件；
//     SSE 通道必须始终收到 DONE 收尾，否则前端会一直转圈。
//  2. 先落库再调模型——用户消息在调用模型之前入库，模型挂掉也不会丢用户输入。
//  3. 截断不等于结束——finish_reason=length 时自动续写，参数被截断的工具调用直接丢弃并提示模型重来。
package impl

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// effectiveWorkerCapabilityConfig 仅按局部覆盖（worker.config 或画布节点覆盖）解析运行期
// 生效的能力配置，运行期不再读取全局 ai.worker.defaults。
//
// 解析结果以「拒绝清单」写入返回的 cfg.<cat>.disabled，供下游 PolicyFilter 直接使用：
//   - enabled=false：拒绝该类别所有已知工具。
//   - 含 selected 数组（白名单）：仅 selected 中的工具允许，其余（含注册表里存在但不在
//     selected 的工具）全部拒绝——实现「只按选中项注册」。
//   - 仅含 disabled 数组（兼容旧黑名单）：disabled 中的工具拒绝。
//   - 类别未配置（无 selected 且无 disabled）：全部允许（向后兼容已存在、未单独配置的 worker）。
//
// 白名单需要注册表才能把「未选中的已知工具」列入拒绝，故 tools 必须非 nil；为 nil 时退化：
// selected 存在但无法推导拒绝集，仅当 disabled 存在时按 disabled 拒绝。
//
// 工具类别判定与前端能力面板一致：
//   - tools：group 不为 "skill" / "mcp" 的内置工具；
//   - skills：group == "skill"；
//   - mcp：group == "mcp"。
//
// 条目粒度与前端能力面板一致：
//   - tools / skills：条目是工具名 / 技能名，精确匹配；
//   - mcp：条目是「服务器 id」（前端 MCP 面板按服务器勾选），匹配该服务器下的全部工具名
//     mcp__<serverId>__<toolName>；同时兼容直接写工具全名。
// mergeCapabilityConfig 把 worker.config 与「画布节点覆盖」里能力相关的三个键
// (tools/skills/mcp) 合成一份 override，供 effectiveWorkerCapabilityConfig 计算拒绝清单。
//
// 背景（线上真实故障）：worker 一旦启用 agentloop 画布，任务就走 loop 会话而非 DefaultAgent.Run。
// 画布每个节点都有自己的 work_config_json（上下文预算等运行参数），节点执行前会被整体注入为
// effConfig。若直接用节点 config 替代 worker.config，而节点并未声明 tools/skills/mcp，
// worker 能力面板勾选的 selected 就整体丢失 → effectiveWorkerCapabilityConfig 判定
// 「类别未配置」→ 全部允许 → 79 个工具全量注册给模型。
//
// 合并规则（按需注册，宁严不松）：
//   - 某能力键节点未声明（缺省或空对象）：保留 worker 的声明。
//   - 两者都声明：enabled 任一为 false 即 false；selected 取交集；旧 disabled 取并集。
func mergeCapabilityConfig(workerCfg, nodeCfg jsonx.Object) jsonx.Object {
	out := jsonx.NewObject()
	if workerCfg != nil {
		out = workerCfg.Copy()
	}
	if nodeCfg == nil || len(nodeCfg) == 0 {
		return out
	}
	for _, key := range []string{"tools", "skills", "mcp"} {
		nb := nodeCfg.Obj(key)
		if nb == nil || len(nb) == 0 {
			// 节点未声明该能力 → 保留 worker 的（关键修复点）
			continue
		}
		ob := out.Obj(key)
		if ob == nil || len(ob) == 0 {
			out.Put(key, nb.Copy())
			continue
		}
		out.Put(key, andCapability(ob, nb))
	}
	return out
}

// andCapability 合并两份能力声明，取更严格的一侧（按需注册语义）。
func andCapability(a, b jsonx.Object) jsonx.Object {
	out := jsonx.NewObject()

	// enabled：任一显式 false 即关闭。
	ea, okA := jsonx.TryBool(a.Get("enabled"))
	eb, okB := jsonx.TryBool(b.Get("enabled"))
	on := true
	if (okA && !ea) || (okB && !eb) {
		on = false
	}
	out.Put("enabled", on)

	names := func(o jsonx.Object, key string) []string {
		arr := o.Arr(key)
		if arr == nil {
			return nil
		}
		res := make([]string, 0, arr.Size())
		for i := 0; i < arr.Size(); i++ {
			if s := strings.TrimSpace(arr.Str(i)); s != "" {
				res = append(res, s)
			}
		}
		return res
	}

	// selected：白名单取交集（一方缺省时用另一方的完整集合）。
	hasA, hasB := a.Has("selected"), b.Has("selected")
	if hasA || hasB {
		selA, selB := names(a, "selected"), names(b, "selected")
		var inter []string
		switch {
		case hasA && hasB:
			setB := make(map[string]bool, len(selB))
			for _, n := range selB {
				setB[n] = true
			}
			for _, n := range selA {
				if setB[n] {
					inter = append(inter, n)
				}
			}
		case hasA:
			inter = selA
		default:
			inter = selB
		}
		arr := jsonx.NewArray()
		for _, n := range inter {
			arr.Add(n)
		}
		out.Put("selected", arr)
	}

	// disabled：兼容旧黑名单，取并集。
	if a.Has("disabled") || b.Has("disabled") {
		dis := jsonx.NewArray()
		seen := make(map[string]bool)
		for _, src := range [][]string{names(a, "disabled"), names(b, "disabled")} {
			for _, n := range src {
				if !seen[n] {
					seen[n] = true
					dis.Add(n)
				}
			}
		}
		out.Put("disabled", dis)
	}
	return out
}

func effectiveWorkerCapabilityConfig(override jsonx.Object, tools tsvc.ToolRegistry) jsonx.Object {
	out := jsonx.NewObject()
	for _, key := range []string{"tools", "skills", "mcp"} {
		var cfg jsonx.Object
		if wo := override.Obj(key); wo != nil && len(wo) > 0 {
			cfg = wo.Copy()
		} else {
			cfg = jsonx.NewObject().Put("enabled", true).Put("disabled", jsonx.NewArray())
		}
		if !cfg.Has("enabled") {
			cfg.Put("enabled", true)
		}
		if cfg.Arr("disabled") == nil {
			cfg.Put("disabled", jsonx.NewArray())
		}

		denied := jsonx.NewArray()
		seen := make(map[string]bool)
		addDeny := func(n string) {
			n = strings.TrimSpace(n)
			if n != "" && !seen[n] {
				seen[n] = true
				denied.Add(n)
			}
		}

		// 注意 jsonx.TryBool 返回 (值, ok)：启用当且仅当「未配置」或「显式 true」。
		enVal, enOK := jsonx.TryBool(cfg.Get("enabled"))
		on := !enOK || enVal
		if !on {
			// 主开关关闭：拒绝该类别全部已知工具
			if tools != nil {
				for _, t := range tools.List() {
					if toolBelongsToCategory(t, key) {
						addDeny(t.Name())
					}
				}
			}
		} else {
			// 能力面板条目的粒度：tools/skills 为工具名 / 技能名；mcp 为「服务器 id」
			// （MCP 工具名为 mcp__<serverId>__<toolName>，见 mcp/impl.NewMcpTool）。
			entriesOf := func(arr jsonx.Array) []string {
				if arr == nil {
					return nil
				}
				out := make([]string, 0, arr.Size())
				for i := 0; i < arr.Size(); i++ {
					if s := strings.TrimSpace(arr.Str(i)); s != "" {
						out = append(out, s)
					}
				}
				return out
			}
			// matchEntry 判断条目是否覆盖工具 t：先精确匹配工具名；mcp 类别额外支持
			// 「服务器 id」粒度，否则勾选某 MCP 服务器后其工具仍会被全量误禁。
			matchEntry := func(entry string, t tsvc.Tool) bool {
				if entry == t.Name() {
					return true
				}
				return key == "mcp" && strings.HasPrefix(t.Name(), "mcp__"+entry+"__")
			}

			if cfg.Has("selected") {
				// 白名单（selected 键存在即生效；为空数组表示「未选中任何项」→ 全部拒绝）。
				allowed := entriesOf(cfg.Arr("selected"))
				if tools != nil {
					for _, t := range tools.List() {
						if !toolBelongsToCategory(t, key) {
							continue
						}
						ok := false
						for _, e := range allowed {
							if matchEntry(e, t) {
								ok = true
								break
							}
						}
						if !ok {
							addDeny(t.Name())
						}
					}
				}
			} else if dis := entriesOf(cfg.Arr("disabled")); len(dis) > 0 {
				// 兼容旧黑名单：条目本身一律拒绝（含未在注册表中的名字）。
				for _, e := range dis {
					addDeny(e)
				}
				// mcp 服务器 id 粒度：展开为该服务器下的全部工具名。
				if key == "mcp" && tools != nil {
					for _, t := range tools.List() {
						if !toolBelongsToCategory(t, key) {
							continue
						}
						for _, e := range dis {
							if matchEntry(e, t) {
								addDeny(t.Name())
								break
							}
						}
					}
				}
			}
			// 否则（无 selected 且无 disabled）：全部允许，denied 保持空
		}
		// 把解析出的拒绝清单写回 cfg（jsonx.Array 为值类型，Add 后必须写回）。
		cfg.Put("disabled", denied)
		out.Put(key, cfg)
	}
	return out
}

func toolBelongsToCategory(t tsvc.Tool, cat string) bool {
	switch cat {
	case "tools":
		return t.Group() != "skill" && t.Group() != "mcp"
	case "skills":
		return t.Group() == "skill"
	case "mcp":
		return t.Group() == "mcp"
	}
	return false
}

func arrayContainsStr(arr jsonx.Array, s string) bool {
	for i := 0; i < arr.Size(); i++ {
		if arr.Str(i) == s {
			return true
		}
	}
	return false
}
