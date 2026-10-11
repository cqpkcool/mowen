package handler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// 本文件钉的是「节点执行明细里那枚来源标签到底从哪来」。
//
// 缺陷原形（2026-10-07 用户截图）：画布路径的「提交消息（51 条）」整列都是 other。画布不写
// round_traces 的那条标注链路，前端于是回退到 node_run.request_json —— 那份里压根没有 source
// 字段，整列被兜底成「other」，把「压缩刚造的台账块」和「模型上一轮的回复」混在同一格里。

const nrsFixtureRequest = `{"model":"glm-4.7","messages":[` +
	`{"role":"system","content":"你是一位开发员。"},` +
	`{"role":"system","content":"[工作台账] 已产出：\n- src/car.js | 新建 2 次"},` +
	`{"role":"system","content":"[已读文件] 本会话已读取过的文件：\n- src/config.js"},` +
	`{"role":"system","content":"[任务进度] 本会话最近一次任务清单：\n- [pending] 写 HUD"},` +
	`{"role":"system","content":"[长期记忆 · 本会话固定锚点]\n## 原始需求"},` +
	`{"role":"tool","content":"ok"},` +
	`{"role":"user","content":"做个赛车页面"},` +
	`{"role":"assistant","content":"好的","source":"session:history"}` +
	`]}`

// TestNodeRunObjectAnnotatesEachInjectedBlock 逐条点名：注入块各自拿到自己的标签，
// 而「只有位置才判得出」的 user 消息不许被瞎贴。
//
// 两种键名（requestJson / request_json）都要过一遍：实体序列化是各解析一份，不是同一棵树，
// 只补一边就会有一个消费端整列没标签。
func TestNodeRunObjectAnnotatesEachInjectedBlock(t *testing.T) {
	nr := &loopdao.LoopNodeRun{ID: "nr1", NodeType: "model", RequestJSON: nrsFixtureRequest}
	o := nodeRunObject(nr)
	if o == nil {
		t.Fatal("nodeRunObject 返回 nil")
	}
	want := []string{
		buildmessage.SrcSystemPrompt,
		buildmessage.SrcLedger,
		buildmessage.SrcReads,
		buildmessage.SrcTodo,
		buildmessage.SrcAnchor,
		buildmessage.SrcToolResult,
		"",                // user：位置才判得出，留空给前端兜底
		"session:history", // 已有的标注一字不动
	}
	for _, key := range []string{"requestJson", "request_json"} {
		msgs := o.Obj(key).Arr("messages")
		if msgs.Size() != len(want) {
			t.Fatalf("%s.messages 应为 %d 条，实际 %d", key, len(want), msgs.Size())
		}
		for i, w := range want {
			if got := msgs.Obj(i).Str("source"); got != w {
				t.Errorf("%s.messages[%d].source 应为 %q，实际 %q", key, i, w, got)
			}
		}
	}
}

// TestNodeRunObjectNilSafe 空实体与空快照都不许 panic：这是响应序列化路径，
// 一处 panic 会把整个「节点执行明细」接口打挂。
func TestNodeRunObjectNilSafe(t *testing.T) {
	if nodeRunObject(nil) != nil {
		t.Error("nil 实体应返回 nil")
	}
	if o := nodeRunObject(&loopdao.LoopNodeRun{ID: "x"}); o == nil || o.Obj("requestJson") != nil {
		t.Error("request_json 为空（解析出 nil）时必须原样放行，不得报错")
	}
	if o := nodeRunObject(&loopdao.LoopNodeRun{ID: "x", RequestJSON: `{"messages":"不是数组"}`}); o == nil {
		t.Error("messages 形状不对时也必须原样放行")
	}
}

// TestNodeRunToJSONHasSingleFunnel 「node_run 序列化只有 nodeRunObject 一条出口」这条承诺
// 必须按整类取证：只测那条 helper 本身，挡不住下一个消费端直接 nr.ToJSON()（它照样整列没标签）。
//
// 两条判据：
//   - nr.ToJSON() 在非测试源码里只出现 1 次，且就在 node_run_source.go 的漏斗里；
//   - annotateNodeRunSources 除定义外只被漏斗调用 1 次——新消费端必须走漏斗，不许自己抄一遍。
func TestNodeRunToJSONHasSingleFunnel(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("未能列出本包源文件：err=%v files=%d", err, len(files))
	}
	toJSONSites, annotateSites, funnelCalls := 0, 0, 0
	var where []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", f, err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if strings.Contains(line, "nr.ToJSON()") {
				toJSONSites++
				where = append(where, f+":nr.ToJSON")
			}
			if strings.Contains(line, "annotateNodeRunSources(") && !strings.HasPrefix(strings.TrimSpace(line), "func ") {
				annotateSites++
				where = append(where, f+":annotate")
			}
			if strings.Contains(line, "nodeRunObject(") {
				funnelCalls++
			}
		}
	}
	if toJSONSites != 1 {
		t.Fatalf("LoopNodeRun 的序列化必须只有一处（漏斗内），实际 %d 处：%v", toJSONSites, where)
	}
	if annotateSites != 1 {
		t.Fatalf("annotateNodeRunSources 只应被漏斗调用一次，实际 %d 处：%v"+
			"（新消费端请改用 nodeRunObject，别各抄一份标注）", annotateSites, where)
	}
	// 下限闸：定义 1 处 + 两个消费端各 1 处。少一个就说明某个面板又绕回去了。
	if funnelCalls < 3 {
		t.Fatalf("nodeRunObject 的引用只有 %d 处（定义 1 + 两个消费端各 1）："+
			"某个「节点执行明细」出口没走漏斗，那一屏的来源标签会整列缺席", funnelCalls)
	}
}
