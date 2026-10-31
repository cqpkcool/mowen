package tplimport

// toolloop_test.go：这一族判据只管 2026-10-27 新加的那一维——**循环里真去调用工具**，
// 以及每一轮往来都从 SessionSink 递出去。
//
// 量的还是闸门而不是模型聪不聪明（假模型照剧本回话）：
//  1. 没接 ToolSet 时下发清单与循环形状必须与改动前**逐字相同**（那一维是可选的，
//     默认形状不许被顺手带歪——TestWithoutToolsKeepsSingleSpec 那条）；
//  2. 名单内才执行、执行过就必须应答，且一个 assistant 消息里**每一颗** tool_call
//     都要有一条 tool 消息对上号（少答一条，下一次请求就是 400）；
//  3. 被挡掉的那几颗（名单外 / 预算用尽）**不算真执行过**，否则模型编一颗不存在的工具
//     就能拿到一次免费的再问，把重问次数绕过去；
//  4. Attempts 报的是真烧掉的模型调用次数，不是轮数——接了工具之后两者不再相等。
//
// 三处循环（Run 整理、NameVars 起名、ToHTML 转稿）共用 dispatchTools/withTools，
// 所以每处都各有一条正面判据：只在其中一处测，另两处漂了测不出来。

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ───────────────────────────────────────────────────────── 夹具

// stubTools 按名单放行的假工具集（ToolSet 的测试替身）。
//
// 刻意不引真注册表：ToolSet 收窄到三个方法就是为了这一点——策略、沙箱、截断那些都在
// 装配那一层（web/handler 的适配器）另有判据，这一层只管「名单内才执行、执行结果回灌」。
type stubTools struct {
	// list 名单上的工具名（Specs 与 Allowed/Names 都由它推，免得两处夹具自相矛盾）
	list []string
	// out 每颗工具要回灌的文本
	out map[string]string
	// fail 非空＝这颗工具执行时报错（错误也要以文本回给模型，不许把整趟炸掉）
	fail map[string]error
	// invoked 真执行过的名字与次序
	invoked []string
}

// newStubTools 造一枚名单给定的假工具集，每颗都回「这是 〈名字〉 的产出内容」那种可辨认文本。
func newStubTools(list ...string) *stubTools {
	out := make(map[string]string, len(list))
	for _, n := range list {
		out[n] = "这是 " + n + " 的产出内容"
	}
	return &stubTools{list: list, out: out, fail: map[string]error{}}
}

// Specs 下发清单：每颗都做成 {type:function, function:{name,…}} 那层壳。
func (s *stubTools) Specs() jsonx.Array {
	arr := jsonx.NewArray()
	for _, n := range s.list {
		arr.Add(jsonx.NewObject().Put("type", "function").Put("function", jsonx.NewObject().
			Put("name", n).
			Put("description", "测试用的假工具 "+n).
			Put("parameters", jsonx.NewObject().Put("type", "object").Put("properties", jsonx.NewObject()))))
	}
	return arr
}

// Allowed 名单内才放行。
func (s *stubTools) Allowed(name string) bool {
	for _, n := range s.list {
		if n == name {
			return true
		}
	}
	return false
}

// Names 名单原文。
func (s *stubTools) Names() []string { return append([]string(nil), s.list...) }

// Invoke 记账后回给定文本。
func (s *stubTools) Invoke(name string, _ jsonx.Object) (string, error) {
	s.invoked = append(s.invoked, name)
	if err := s.fail[name]; err != nil {
		return "", err
	}
	return s.out[name], nil
}

// stubSink 把每一轮往来与每一枚产物按原样收进切片，供断言回看。
type stubSink struct {
	// turns 逐轮往来的原文
	turns []Turn
	// arts 逐枚产物的 "kind|名字|字节数"
	arts []string
}

// newStubSink 造一枚空档案出口。
func newStubSink() *stubSink { return &stubSink{} }

// Turn 实现 SessionSink。
func (s *stubSink) Turn(t Turn) { s.turns = append(s.turns, t) }

// Artifact 实现 SessionSink。
func (s *stubSink) Artifact(kind, name string, data []byte) {
	s.arts = append(s.arts, kind+"|"+name+"|"+strconv.Itoa(len(data)))
}

// turnsWith 收进去的往来里某角色的那几条。
func (s *stubSink) turnsWith(role string) []Turn {
	var out []Turn
	for _, t := range s.turns {
		if t.Role == role {
			out = append(out, t)
		}
	}
	return out
}

// hasArtifact 档案里有没有这一枚产物（按 kind 与名字）。
func (s *stubSink) hasArtifact(kind, name string) bool {
	want := kind + "|" + name
	for _, a := range s.arts {
		if strings.HasPrefix(a, want+"|") {
			return true
		}
	}
	return false
}

// call 一颗工具调用（id 唯一，便于「每颗都有人应答」那条判据对号）。
func call(id, name string, args map[string]any) clientmodel.ToolCall {
	raw, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return clientmodel.ToolCall{ID: id, Type: "function", Name: name, Arguments: string(raw)}
}

// respCalls 一条 carrying 若干颗调用的响应。
func respCalls(calls ...clientmodel.ToolCall) clientmodel.ChatResponse {
	return clientmodel.ChatResponse{FinishReason: "tool_calls", ToolCalls: calls}
}

// goodImportResp 整理那一步的合格产出。
func goodImportResp() clientmodel.ChatResponse {
	return toolResp(toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()})
}

// namesResp 起名那一步的合格产出。
func namesResp(names map[string]any) clientmodel.ChatResponse {
	return toolResp(toolNameVars, map[string]any{"names": names})
}

// oneCand 起名那一步最小的入参：一位候选，够走到循环里。
func oneCand() []Candidate {
	return []Candidate{{Path: "fam1", Kind: "heading", Text: "第 1 章", Why: "各实例文本不同"}}
}

// specNamesIn 一次请求下发的工具清单里的名字（按清单次序）。
func specNamesIn(t *testing.T, req clientmodel.ChatRequest) []string {
	t.Helper()
	var names []string
	for i := range req.Tools {
		o := jsonx.ToObject(req.Tools[i])
		if o == nil {
			t.Fatalf("清单第 %d 项不是对象", i)
		}
		fn := o.Obj("function")
		if fn == nil {
			t.Fatalf("清单第 %d 项没有 function 段", i)
		}
		names = append(names, fn.Str("name"))
	}
	return names
}

// assertNoOrphanToolCall 逐条对号：每一条带 tool_calls 的 assistant 消息之后，
// 必须紧跟足够条数的 tool 消息把每一颗调用都应答掉。
//
// 这一道是这一族最要紧的判据：协议少答一条，下一次请求就是 400。
// 但**不能只数对不配对**——buildmessage 那一层会替我们把孤儿对补成
// 「[工具结果缺失，已由系统补齐]」（normalize.go:91），只查配对就会被它擦干净、永远绿。
// 所以这里两条都查：对不上号不行，靠系统补齐才对上号也不行（那正是本层漏应答的现场）。
func assertNoOrphanToolCall(t *testing.T, req clientmodel.ChatRequest) {
	t.Helper()
	pending := map[string]bool{}
	for i, m := range req.Messages {
		if m.Role == clientmodel.RoleTool {
			if strings.Contains(m.Content, "工具结果缺失") {
				t.Fatalf("第 %d 条 tool 消息是 buildmessage 补出来的孤儿桩，说明这一层漏应答了一颗调用：%q",
					i, clip(m.Content, 60))
			}
			if !pending[m.ToolCallID] {
				t.Fatalf("第 %d 条 tool 消息应答的 call id %q 没有对应的工具调用", i, m.ToolCallID)
			}
			delete(pending, m.ToolCallID)
			continue
		}
		if m.Role == clientmodel.RoleAssistant && len(m.ToolCalls) > 0 {
			if len(pending) > 0 {
				t.Fatalf("第 %d 条 assistant 消息还留着 %d 颗没人应答的调用", i, len(pending))
			}
			for _, c := range m.ToolCalls {
				pending[c.ID] = true
			}
		}
	}
	if len(pending) > 0 {
		t.Fatalf("最后一次请求里还有 %d 颗工具调用没有 tool 消息应答", len(pending))
	}
}

// ───────────────────────────────────────────────────────── 1. 那一维没开时形状不变

// TestWithoutToolsKeepsSingleSpec 没接 ToolSet：下发清单只有那颗输出工具，
// 而模型调了一颗「清单里没有的名字」时不执行、按「没交产出」重问（与改动前同形状）。
//
// 只有一处与改动前不同，且是刻意不同：那一条孤儿调用现在有人应答了，
// 念的是「它不在清单里」，而不是 buildmessage 补的那句「工具结果缺失，已由系统补齐」。
func TestWithoutToolsKeepsSingleSpec(t *testing.T) {
	sink := newStubSink()
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "read_file", map[string]any{"path": "a"})),
		goodImportResp(),
	}}
	req := convertReq()
	req.Sink = sink
	res := mustRun(t, st, req)
	if got := specNamesIn(t, st.reqs[0]); len(got) != 1 || got[0] != toolSaveTemplate {
		t.Fatalf("没接工具时清单应当只有那颗输出工具，实际 %v", got)
	}
	if res.Attempts != 2 {
		t.Errorf("Attempts 应为 2，实际 %d", res.Attempts)
	}
	if refused := sinkToolTexts(t, sink); !strings.Contains(refused, "不在清单里") ||
		strings.Contains(refused, "工具结果缺失") {
		t.Fatalf("那一颗应当被「不在清单里」挡掉而不是留成孤儿：%s", refused)
	}
	if nudge := st.lastMessageWithRole(clientmodel.RoleUser); !strings.Contains(nudge, "read_file") {
		t.Fatalf("重问那一句仍要点名那颗错名字：%q", clip(nudge, 120))
	}
	assertNoOrphanToolCall(t, st.last())
}

// ───────────────────────────────────────────────────────── 2. 名单内：真执行、真回灌

// TestListedToolIsInvokedAndAnswered 名单内的那颗真被执行，结果以 tool 消息回灌，
// 且下发清单是「输出工具 + 白名单」、输出工具排在第一。
func TestListedToolIsInvokedAndAnswered(t *testing.T) {
	tools := newStubTools("read_file")
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "read_file", map[string]any{"path": "draft.html"})),
		goodImportResp(),
	}}
	req := convertReq()
	req.Tools = tools
	req.Sink = newStubSink()
	res := mustRun(t, st, req)

	if len(tools.invoked) != 1 || tools.invoked[0] != "read_file" {
		t.Fatalf("read_file 应当被执行一次，实际 %v", tools.invoked)
	}
	if got := specNamesIn(t, st.reqs[0]); len(got) != 2 || got[0] != toolSaveTemplate || got[1] != "read_file" {
		t.Fatalf("下发清单应为「输出工具在前 + 白名单」，实际 %v", got)
	}
	if !strings.Contains(st.lastToolResult(), "这是 read_file 的产出内容") {
		t.Fatalf("工具产出没有以 tool 消息回灌，最后一条 tool：%s", st.lastToolResult())
	}
	if res.Attempts != 2 {
		t.Errorf("两次模型调用 ⇒ Attempts 应为 2，实际 %d", res.Attempts)
	}
	assertNoOrphanToolCall(t, st.last())
}

// TestReadFileDoesNotConsumeRepairRound 一次执行 + 一次「交了但不合格」＝ 只烧掉一轮重问。
//
// 把「读了三份文件」计成三次整理失败，一份本来能成的文档会白白报死——这条判据守的就是它。
func TestReadFileDoesNotConsumeRepairRound(t *testing.T) {
	tools := newStubTools("read_file")
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "read_file", map[string]any{"path": "draft.html"})),
		toolResp(toolSaveTemplate, map[string]any{"template": brokenTemplate, "data": goodData()}),
		goodImportResp(),
	}}
	req := convertReq()
	req.Tools = tools
	req.MaxRepair = 1 // 只给一次重问：若「读文件」也计成一次，这里会在第 2 轮就报死
	mustRun(t, st, req)
	if st.calls() != 3 {
		t.Fatalf("应当恰好三次模型调用，实际 %d", st.calls())
	}
}

// TestToolErrorIsReturnedAsText 工具执行报错要以文本回灌给模型并继续跑，不许把整趟炸掉。
func TestToolErrorIsReturnedAsText(t *testing.T) {
	tools := newStubTools("read_file")
	tools.fail["read_file"] = errors.New("读不到那个文件")
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "read_file", map[string]any{"path": "nope"})),
		goodImportResp(),
	}}
	req := convertReq()
	req.Tools = tools
	mustRun(t, st, req)
	if !strings.Contains(st.lastToolResult(), "读不到那个文件") {
		t.Fatalf("报错没有以文本回灌，最后一条 tool：%s", st.lastToolResult())
	}
}

// ───────────────────────────────────────────────────────── 3. 被挡掉的两种

// TestToolNotInListIsRefusedButAnswered 名单外（多半是幻觉出来的一颗）：不执行，
// 但必须应答、必须把真名单念给它，而且**不置 invoked**——否则编一颗工具就成了免费再问一轮。
func TestToolNotInListIsRefusedButAnswered(t *testing.T) {
	tools := newStubTools("read_file")
	sink := newStubSink()
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "grep_code", map[string]any{"pattern": "x"})),
		goodImportResp(),
	}}
	req := convertReq()
	req.Tools = tools
	req.Sink = sink
	mustRun(t, st, req)

	if len(tools.invoked) != 0 {
		t.Fatalf("名单外的工具不许执行，实际执行了 %v", tools.invoked)
	}
	refused := sinkToolTexts(t, sink)
	if !strings.Contains(refused, "不在清单里") || !strings.Contains(refused, "read_file") {
		t.Fatalf("回灌必须点名「不在清单里」并念出可用名单，实际：%s", refused)
	}
	// 那一轮既没执行、也没交产出 ⇒ 计一次重问（消耗次数，不是免费）。
	if st.calls() != 2 {
		t.Fatalf("名单外那一轮应当消耗一次重问：两次调用后仍成功，实际 %d 次", st.calls())
	}
	assertNoOrphanToolCall(t, st.last())
}

// TestToolBudgetRefusesExtraCalls 预算用尽那一句要说清「上限到了」，同样不许置 invoked。
func TestToolBudgetRefusesExtraCalls(t *testing.T) {
	tools := newStubTools("read_file")
	sink := newStubSink()
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "read_file", map[string]any{"path": "a"})),
		respCalls(call("c2", "read_file", map[string]any{"path": "b"})),
		goodImportResp(),
	}}
	req := convertReq()
	req.Tools = tools
	req.Sink = sink
	req.MaxToolRounds = 1
	mustRun(t, st, req)
	if len(tools.invoked) != 1 {
		t.Fatalf("预算 1 次却执行了 %d 次：%v", len(tools.invoked), tools.invoked)
	}
	if got := sinkToolTexts(t, sink); !strings.Contains(got, "上限 1 次已经用完") {
		t.Fatalf("预算用尽那句没到位：%s", got)
	}
	assertNoOrphanToolCall(t, st.last())
}

// TestDefaultToolBudgetIsEight 预算缺省值必须是那个说好了的 8：
// 写成 0 等于「接了工具但一次都不许用」，写成 300 会把这条没有压缩的循环撑爆。
func TestDefaultToolBudgetIsEight(t *testing.T) {
	if DefaultMaxToolRounds != 8 {
		t.Fatalf("DefaultMaxToolRounds 应为 8，实际 %d", DefaultMaxToolRounds)
	}
	tools := newStubTools("read_file")
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "read_file", map[string]any{"path": "a"})),
		respCalls(call("c2", "read_file", map[string]any{"path": "b"})),
		goodImportResp(),
	}}
	req := convertReq()
	req.Tools = tools // MaxToolRounds 留空＝走缺省
	mustRun(t, st, req)
	if len(tools.invoked) != 2 {
		t.Fatalf("缺省预算下两次读取都该放行，实际 %v", tools.invoked)
	}
}

// sinkToolTexts 档案里所有 tool 那半条的文本拼成一段（挡掉那两类都不发给模型，
// 只能从档案回看，所以这一族的断言都走这里而不是走 stubChat）。
func sinkToolTexts(t *testing.T, sink SessionSink) string {
	t.Helper()
	s, ok := sink.(*stubSink)
	if !ok {
		t.Fatalf("夹具的 sink 不是 *stubSink：%T", sink)
	}
	var parts []string
	for _, tn := range s.turnsWith(RoleTool) {
		parts = append(parts, tn.Name+"⇒"+tn.Text)
	}
	return strings.Join(parts, " || ")
}

// ───────────────────────────────────────────────────────── 4. 一轮里既读文件又交产出

// TestMixedRoundExecutesThenAccepts 同一轮里两颗（一颗读、一颗是输出工具）：
// 先执行那颗读的、再**当场**收下产出。这是模型最常见的形状。
//
// Attempts 必须是 1 而不是 2：那颗输出工具的参数过的是同一套闸，为「这一轮还读了文件」再问一次
// 就是白烧一次分钟级调用。改回「继续循环」会让这一条红，而那正是这条用例存在的理由。
func TestMixedRoundExecutesThenAccepts(t *testing.T) {
	tools := newStubTools("read_file")
	sink := newStubSink()
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(
			call("c1", "read_file", map[string]any{"path": "draft.html"}),
			call("c2", toolSaveTemplate, map[string]any{"template": goodTemplate, "data": goodData()}),
		),
		goodImportResp(),
	}}
	req := convertReq()
	req.Tools = tools
	req.Sink = sink
	res := mustRun(t, st, req)
	if res.Attempts != 1 || st.calls() != 1 {
		t.Errorf("同轮照收：Attempts=%d 模型调用=%d，想要都是 1（再问一次就是白烧一次分钟级调用）",
			res.Attempts, st.calls())
	}
	if len(tools.invoked) != 1 || tools.invoked[0] != "read_file" {
		t.Fatalf("只该执行 read_file 那颗（输出工具是产出容器，不是可执行工具），实际 %v", tools.invoked)
	}
	// 那颗读的仍要应答并记账：照收产出不能变成「顺手把读文件那半条丢了」。
	texts := sinkToolTexts(t, sink)
	if !strings.Contains(texts, "read_file⇒这是 read_file 的产出内容") {
		t.Errorf("档案里没有 read_file 那条回灌（工具执行了却没答给模型）：%q", texts)
	}
}

// ───────────────────────────────────────────────────────── 5. 起名那一步同一形状

// TestNameVarsDispatchesListedTool NameVars 那一步接了工具也要真执行——它是结构化文档的主路，
// 只在 Run 上测，等于给「多数文档」留一处没测的洞。
func TestNameVarsDispatchesListedTool(t *testing.T) {
	tools := newStubTools("read_file")
	sink := newStubSink()
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "read_file", map[string]any{"path": "cands.txt"})),
		namesResp(map[string]any{"fam1": "章节"}),
	}}
	res, err := NameVars(st, NameVarsRequest{
		Fields: oneCand(), Model: "fake", Tools: tools, Sink: sink,
	})
	if err != nil {
		t.Fatalf("NameVars 出错：%v", err)
	}
	if len(tools.invoked) != 1 {
		t.Fatalf("read_file 应当被执行，实际 %v", tools.invoked)
	}
	if res.Attempts != 2 {
		t.Errorf("Attempts 应为 2（两次模型调用），实际 %d", res.Attempts)
	}
	if got := specNamesIn(t, st.reqs[0]); len(got) != 2 || got[0] != toolNameVars {
		t.Fatalf("清单应为「输出工具在前 + 白名单」，实际 %v", got)
	}
	for _, tn := range sink.turns {
		if tn.Phase != PhaseRename {
			t.Errorf("起名那一步的往来 phase 应当是 %s，实际 %q", PhaseRename, tn.Phase)
		}
	}
	assertNoOrphanToolCall(t, st.last())
}

// TestNameVarsRefusesUnlistedTool 起名那一步的名单外文案也必须通用——
// 「交完整的一份模板与数据」贴到这一步是胡话，它这一趟交的是一张名字表。
func TestNameVarsRefusesUnlistedTool(t *testing.T) {
	tools := newStubTools("read_file")
	sink := newStubSink()
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "write_file", map[string]any{"path": "x"})),
		namesResp(map[string]any{"fam1": "章节"}),
	}}
	res, err := NameVars(st, NameVarsRequest{
		Fields: oneCand(), Model: "fake", Tools: tools, Sink: sink,
	})
	if err != nil {
		t.Fatalf("NameVars 出错：%v", err)
	}
	if res.Mapping["fam1"] != "章节" {
		t.Fatalf("名单外那一颗不该影响产出，实际 %v", res.Mapping)
	}
	refused := sinkToolTexts(t, sink)
	if !strings.Contains(refused, "产出") || strings.Contains(refused, "模板与数据") {
		t.Fatalf("名单外文案必须通用（这一步交的是名字表），实际：%s", refused)
	}
}

// ───────────────────────────────────────────────────────── 6. 档案出口

// TestSinkSeesAssistantToolAndReject 整理那一步的三类往来都要进档案：模型的每一轮、
// 工具执行的结果、以及不合格清单那一条。少一类，失败那一趟的现场就不完整。
func TestSinkSeesAssistantToolAndReject(t *testing.T) {
	tools := newStubTools("read_file")
	sink := newStubSink()
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respCalls(call("c1", "read_file", map[string]any{"path": "draft.html"})),
		toolResp(toolSaveTemplate, map[string]any{"template": brokenTemplate, "data": goodData()}),
		goodImportResp(),
	}}
	req := convertReq()
	req.Tools = tools
	req.Sink = sink
	mustRun(t, st, req)

	if got := len(sink.turnsWith(RoleAssistant)); got != 3 {
		t.Errorf("每一轮模型都要记一条 assistant，实际 %d 条", got)
	}
	joined := sinkToolTexts(t, sink)
	if !strings.Contains(joined, "read_file⇒这是 read_file 的产出内容") {
		t.Errorf("工具结果没进档案：%s", joined)
	}
	if !strings.Contains(joined, toolSaveTemplate+"⇒没有收下") {
		t.Errorf("不合格清单没进档案：%s", joined)
	}
	for _, tn := range sink.turns {
		if tn.Phase != PhaseImport {
			t.Errorf("整理那一步的往来 phase 应当是 %s，实际 %q", PhaseImport, tn.Phase)
		}
	}
}

// respWithUsage 一条带读数与工具调用的响应。
func respWithUsage(prompt, completion, total int, c clientmodel.ToolCall) clientmodel.ChatResponse {
	r := respCalls(c)
	r.PromptTokens, r.CompletionTokens, r.TotalTokens = prompt, completion, total
	return r
}

// TestSinkAssistantCarriesUsage token 读数从响应原样递出去。
//
// 这一条是上一条里那句「读数」承诺的正面半边：假剧本给的读数必须能在档案里读到，
// 否则 usageOf 收错了字段（比如把 completion 当 total）盘上什么都不会红。
func TestSinkAssistantCarriesUsage(t *testing.T) {
	sink := newStubSink()
	st := &stubChat{replies: []clientmodel.ChatResponse{
		respWithUsage(1234, 56, 1290, call("c1", toolSaveTemplate,
			map[string]any{"template": goodTemplate, "data": goodData()})),
	}}
	req := convertReq()
	req.Sink = sink
	mustRun(t, st, req)
	turn := sink.turnsWith(RoleAssistant)[0]
	if turn.Usage != (Usage{Prompt: 1234, Completion: 56, Total: 1290}) {
		t.Fatalf("读数没有原样递出去，实际 %+v", turn.Usage)
	}
	if turn.Name != toolSaveTemplate {
		t.Errorf("assistant 那一条要点名产出工具的名字，实际 %q", turn.Name)
	}
	if !strings.Contains(turn.Text, "{{.Basic.Name}}") {
		// 比的是参数里那一段引用而不是整份 goodTemplate：json.Marshal 会把 < > 转成
		// \u003c \u003e，整串比会把「档案记了参数原文」这件对的事判成错。
		t.Errorf("档案里最该看的这一段是工具参数原文，实际 %q", clip(turn.Text, 80))
	}
}

// TestSinkNilIsNotAnError sink 与 tools 都为 nil 时整趟照跑（接口在本包、存法在别处，
// nil 是常态而不是错误）。
func TestSinkNilIsNotAnError(t *testing.T) {
	st := &stubChat{replies: []clientmodel.ChatResponse{goodImportResp()}}
	mustRun(t, st, convertReq())
	if _, err := NameVars(&stubChat{replies: []clientmodel.ChatResponse{namesResp(map[string]any{"fam1": "章节"})}},
		NameVarsRequest{Fields: oneCand(), Model: "fake"}); err != nil {
		t.Fatalf("NameVars 不带 sink/tools 出错：%v", err)
	}
}

// TestNameVarsArchivesCandList 交给模型起名的那份候选清单必须进档案：
// 它是「为什么这一位叫 参数名称 而不叫 fieldName」的唯一现场，而它在盘上从来没有落过盘。
func TestNameVarsArchivesCandList(t *testing.T) {
	sink := newStubSink()
	st := &stubChat{replies: []clientmodel.ChatResponse{namesResp(map[string]any{"fam1": "章节"})}}
	if _, err := NameVars(st, NameVarsRequest{Fields: oneCand(), Model: "fake", Sink: sink}); err != nil {
		t.Fatalf("NameVars 出错：%v", err)
	}
	if !sink.hasArtifact(ArtifactCands, "cands.txt") {
		t.Fatalf("候选清单没进档案：%v", sink.arts)
	}
	for _, tn := range sink.turns {
		if strings.Contains(tn.Text, "fam1") && tn.Role != RoleAssistant {
			t.Errorf("清单本身只该作为产物落一份，不该被记成一条往来：%+v", tn)
		}
	}
}

// ───────────────────────────────────────────────────────── 7. 转 HTML 那一步的档案

// TestToHTMLArchivesDraftEveryRoute 四条路都要把 HTML 底稿递出去——包括 .html 那一条
// 直接 return 上传原文的（它连一个转换步骤都没有，最容易忘了报，而它恰恰是「模型看见了什么」的答案）。
//
// 后两条走不通的路顺带钉住反向半边：报死那一趟**不许**凭空递一份底稿，
// 否则档案里会有一页根本不存在的内容，而档案的全部价值就是「上面写的都真发生过」。
func TestToHTMLArchivesDraftEveryRoute(t *testing.T) {
	sink := newStubSink()
	res, err := ToHTML(&srcStub{}, ToHTMLRequest{Name: "a.html", Raw: []byte(plainHTML), Sink: sink})
	if err != nil {
		t.Fatalf("HTML 那一条本不该出错：%v", err)
	}
	if !sink.hasArtifact(ArtifactDraft, "draft.html") {
		t.Fatalf("底稿没进档案：%v", sink.arts)
	}
	if !strings.HasSuffix(sink.arts[0], "|"+strconv.Itoa(len(res.HTML))) {
		t.Fatalf("档案里那一份底稿的字节数应与转出的 HTML 一致：%v", sink.arts)
	}

	for _, name := range []string{"a.docx", "a.pptx"} {
		s := newStubSink()
		if _, err := ToHTML(&srcStub{}, ToHTMLRequest{Name: name, Raw: []byte("这不是一份真文档"), Sink: s}); err == nil {
			t.Fatalf("%s：那种字节本该报死", name)
		}
		if len(s.arts) != 0 {
			t.Errorf("%s：失败那一趟不该有产物：%v", name, s.arts)
		}
	}
}

// TestToHTMLPDFArchivesPagesAndConvert PDF 那一趟要把喂给模型的页面图逐张、按页序递进档案，
// 并把还原那一轮的 token 读数记上——它是这一趟唯一的现场。
//
// 这里刻意走真 MuPDF（其余用例都不碰，理由见 source_test.go 文件头）：页面图这一维只有在
// 真的转出图来时才测得到，用假图等于把「零页」那一支当成假想分支。
func TestToHTMLPDFArchivesPagesAndConvert(t *testing.T) {
	body := "<!doctype html><html><body><h1>" + tplName + "</h1></body></html>"
	sink := newStubSink()
	stub := &srcStub{body: "```html\n" + body + "\n```"}
	_, err := ToHTML(stub, ToHTMLRequest{
		Name: "简历.pdf", Raw: fixturePDF(t, 2),
		Model: "fake", SupportsImages: true, Sink: sink,
	})
	if err != nil {
		t.Fatalf("ToHTML 出错：%v", err)
	}
	if !sink.hasArtifact(ArtifactDraft, "draft.html") {
		t.Fatalf("PDF 那一趟的底稿没进档案：%v", sink.arts)
	}
	// 页序必须从 1 起且逐页给，否则档案里的「page-2.png」和真第 2 页对不上号。
	if !sink.hasArtifact(ArtifactPage, "pages/page-1.png") || !sink.hasArtifact(ArtifactPage, "pages/page-2.png") {
		t.Fatalf("页面图应当按 pages/page-N.png 逐页落：%v", sink.arts)
	}
	conv := sink.turnsWith(RoleAssistant)
	if len(conv) != 1 || conv[0].Phase != PhaseConvert {
		t.Fatalf("还原那一轮要记一条 convert 的 assistant，实际 %+v", conv)
	}
}

// fixturePDF 造 n 页真能逐页转图的 PDF 字节。
//
// 对象编号只有一种摆法（1 目录、2 页表、3..2+n 页、3+n..2+2n 内容流、最后字体），
// 与 docproc/impl 那族夹具同源；箭头指错会得到「stream not present」那种看着像被测逻辑坏了的报错。
// 每页都带一段文本：一页纯空白在某些 MuPDF 构建里根本不出图，页数读数就会假绿。
func fixturePDF(t *testing.T, n int) []byte {
	t.Helper()
	pageBase := 3 + n
	var objs []string
	kids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		kids = append(kids, strconv.Itoa(3+i)+" 0 R")
	}
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>")
	objs = append(objs, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	for i := 0; i < n; i++ {
		objs = append(objs, fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 240 240] /Contents %d 0 R "+
				"/Resources << /Font << /F1 %d 0 R >> >> >>", pageBase+i, pageBase+n))
	}
	for i := 0; i < n; i++ {
		s := "BT /F1 12 Tf 40 200 Td (page " + strconv.Itoa(i+1) + ") Tj ET"
		objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s), s))
	}
	objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs)+1)
	for i, o := range objs {
		offsets[i+1] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n", len(objs)+1)
	b.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objs); i++ {
		fmt.Fprintf(&b, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return []byte(b.String())
}
