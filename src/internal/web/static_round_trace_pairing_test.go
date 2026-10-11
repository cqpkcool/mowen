package web

// 「节点执行明细」里 round_traces ↔ 画布 node_runs 配对形状的前后端契约围栏。
//
// 为什么钉这两条（2026-10-07，真库读数）：那两份列表之间**没有共享键**，前端只能按数组序配，
// 于是两件事都得有人看着：
//  1. 游标只能被「真的跑完了」的模型节点推进。trace 行是模型返回之后才落的（报错/取消的分支
//     在落 trace 之前就 return 了），而一次中断会在 agentloop_node_runs 里留下一条
//     status=running、request_json 为空的模型节点。它照样渲染、照样占一格游标，
//     从那一刻起这个会话面板的整条尾巴都往后错一位（实测 114 个模型节点 / 112 条 trace，
//     只有前 82 位对得上，跨 run 还会把上一个 run 的末轮配到下一个 run 的首轮 trace）。
//  2. 「提交消息」这一格只许显示真发出去那份（request_json.messages）。
//     round_traces.submitted_messages 记的是 s.messages（会话内存里的历史），不是组装完提交的那份：
//     本轮 attach 进去的系统块与压缩块都不在其中，实测同一轮差 1~2 条、压缩那几轮 rt 反而多 10~22 条，
//     且 112 条里有 26 条的第一条直接是 user（压根没有角色提示词与注入块）。
//     优先序反过来就是「面板安静地展示一份从没发出去的请求」。
//
// 两条都只能静态判（要造出「一条 running 夹在两个 done 中间」的库，得先把服务跑挂一次），
// 真行为判据在 e2e/verify_round_detail.js 的 A9/A10。

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// pairingShard 是被本围栏覆盖的前端分片（renderNodeTree 住在这里；readStatic 的路径相对 static/）。
const pairingShard = "split/app.js/10-timeline-node-tree.js"

// jsCodeWithoutLineComments 剥掉整行 // 注释，只留代码——
// 本围栏的两条判据都是「形状」，注释里复述禁令会把断言带绿（同 static_contract_test.go 的 <div> 计数那条坑）。
func jsCodeWithoutLineComments(src string) string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// TestStaticModelTraceCursorRequiresDone 钉第 1 条：取 trace 的那一句必须带「本节点跑完了」的判据。
func TestStaticModelTraceCursorRequiresDone(t *testing.T) {
	code := jsCodeWithoutLineComments(readStatic(t, pairingShard))

	const take = "rt = rtList[modelRtIdx]"
	idxs := allIndexes(code, take)
	// 下限闸兼唯一性：配对点只能有一处。两处就是两套游标，围栏钉的那一句未必是渲染用的那句。
	if len(idxs) != 1 {
		t.Fatalf("配对点 %q 在 %s 里出现 %d 次，要求恰好 1 次（0=配对整条被拆走却没人报警，>1=多份游标各配各的）",
			take, pairingShard, len(idxs))
	}
	guard := enclosingIfCondition(code, idxs[0])
	if guard == "" {
		t.Fatalf("配对点 %q 外面找不到包裹它的 if——它必须被条件罩住，不能被无条件执行", take)
	}
	if !strings.Contains(guard, "nr.status === 'done'") {
		t.Fatalf("推进游标的条件里没有「模型节点跑完了」的判据：%s\n"+
			"trace 行只在模型返回后落库，status=running/error 的模型节点没有 trace 可配；"+
			"少了这一判据，一条中断留下的 running 行就会把整条尾巴推歪一轮", guard)
	}
	// 判据必须挂在「模型节点」这一支上：只对别的节点类型加判据等于没加。
	if !strings.Contains(guard, "nodeType === 'model'") {
		t.Fatalf("推进游标的条件 %q 里没有 nodeType === 'model'——判据走错了节点类型分支", guard)
	}
}

// TestStaticSubmittedMessagesPreferRequestJSON 钉第 2 条：提交消息的取数优先序。
func TestStaticSubmittedMessagesPreferRequestJSON(t *testing.T) {
	code := jsCodeWithoutLineComments(readStatic(t, pairingShard))

	m := regexp.MustCompile(`var effMsgs = ([^;]+);`)
	founds := m.FindAllStringSubmatch(code, -1)
	if len(founds) != 1 {
		t.Fatalf("effMsgs 的赋值在 %s 里出现 %d 次，要求恰好 1 次（多次=同一格有两个出处，判据失效）",
			pairingShard, len(founds))
	}
	rhs := founds[0][1]
	if !strings.Contains(rhs, "reqMsgs.length ? reqMsgs : rtMsgs") {
		t.Fatalf("「提交消息」的取数优先序不是「request_json 那份优先」，实际是：%s", rhs)
	}
	// 旧写法必须整条消失（反向断言）：把 rt 那份放回第一位就是本缺陷复发的那一刻。
	if strings.Contains(code, "rtMsgs.length ? rtMsgs :") {
		t.Fatalf("源码里仍有 `rtMsgs.length ? rtMsgs :` 的形状——rt 那份记的是会话内存历史（s.messages），" +
			"不是实发请求，它优先就等于面板展示一份从没发出去的请求")
	}
	// reqMsgs 必须真的取自 request_json，而不是随便一个同名的空数组。
	if !strings.Contains(code, "var reqMsgs = rtArray(modelReqJ.messages)") {
		t.Fatalf("reqMsgs 不是从 modelReqJ.messages 解析出来的——优先序判据就悬空了")
	}
}

// TestStaticNoFalseRoundTraceClaim 钉那条**让错位得以静默**的话：
// 「画布路径不写 round_traces」不成立（画布模型节点走的仍是 loopSessionState，
// recordRoundTrace 与 onModelSubmit 两条都写），谁再把它写回注释/文案，本围栏就红。
func TestStaticNoFalseRoundTraceClaim(t *testing.T) {
	const claim = "不写 round_traces"
	var hits []string
	for _, name := range appJSShardNames(t) {
		src := readStatic(t, name)
		if strings.Contains(src, claim) {
			hits = append(hits, name)
		}
	}
	if len(hits) == 0 {
		return
	}
	t.Fatalf("前端分片里又出现那句不成立的话（含 %q）：%s\n"+
		"画布路径同样写 round_traces（agent/impl/loop_session.go 的 recordRoundTrace），"+
		"把它写成「不写」正是位置配对错位能长期看不出来的原因", claim, strings.Join(hits, ", "))
}

// appJSShardNames 列出 app.js 全部分片（整类判据的靶子清单，漏一片就是漏判一类），
// 返回去掉 static/ 前缀后的路径，可直接喂给 readStatic。
func appJSShardNames(t *testing.T) []string {
	t.Helper()
	var names []string
	err := fs.WalkDir(staticFS, "static/split/app.js", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() || !strings.HasSuffix(p, ".js") {
			return nil
		}
		names = append(names, strings.TrimPrefix(p, "static/"))
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 app.js 分片失败：%v", err)
	}
	// 下限闸：清单漂到零命中时，上面那条「整类不得出现某句话」会一路绿灯。
	if len(names) < 10 {
		t.Fatalf("app.js 分片只数到 %d 片，明显不对（目录改名/清单漂了，本围栏会假绿）", len(names))
	}
	return names
}

// allIndexes 返回 needle 在 s 里出现的所有下标。
func allIndexes(s, needle string) []int {
	var out []int
	for i := 0; ; {
		j := strings.Index(s[i:], needle)
		if j < 0 {
			return out
		}
		out = append(out, i+j)
		i += j + len(needle)
	}
}

// enclosingIfCondition 从下标处往上找最近的一行 `if (...)`，返回其条件文本（单行形状）。
// 本围栏盯的两处都是单行 if（分片里那两条守卫式没有跨行写法）；真跨行了就报「找不到」，
// 而不是悄悄返回一个不相干的条件。
func enclosingIfCondition(code string, idx int) string {
	lines := strings.Split(code[:idx], "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		// 往上的第一行非空行若既不是 if 也不是配对本行，说明配对点没被单行 if 罩住。
		if strings.HasPrefix(trimmed, "if (") && strings.HasSuffix(trimmed, "{") {
			return strings.TrimSuffix(strings.TrimPrefix(trimmed, "if ("), "{")
		}
		if strings.Contains(trimmed, "rt = rtList[modelRtIdx]") {
			continue
		}
		return ""
	}
	return ""
}
