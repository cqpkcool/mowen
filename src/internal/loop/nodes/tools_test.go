package nodes

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// fakeToolLoopSession 测试桩：固定返回预设的 ToolStep 结果。
type fakeToolLoopSession struct {
	stop   bool
	reason string
	err    error
}

func (f *fakeToolLoopSession) ModelStep(userText string) (*model.ChatResponse, error) {
	return nil, nil
}

func (f *fakeToolLoopSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	return f.stop, f.reason, f.err
}

func (f *fakeToolLoopSession) SessionID() string { return "fake-session" }

func (f *fakeToolLoopSession) Close() {}

func newToolTestContext(ls agentsvc.LoopSession, calls []model.ToolCall) *NodeContext {
	output := ""
	lastToolCalls := calls
	var callsCount int
	return &NodeContext{
		Node: &loopdao.LoopNode{},
		NodeRun: &loopdao.LoopNodeRun{
			RunID: "run-test",
		},
		Run: &loopdao.LoopRun{
			ID: "run-test",
		},
		LS:            ls,
		Req:           &agentsvc.AgentRequest{},
		LastOutput:    &output,
		LastToolCalls: &lastToolCalls,
		Calls:         &callsCount,
		NowMs:         func() int64 { return 0 },
		Persist:       false,
	}
}

// TestToolsExecutor_OtherStopReasonsStillStopped 护栏原因保持 stopped/aborted 行为（不被判死为 error）。
func TestToolsExecutor_OtherStopReasonsStillStopped(t *testing.T) {
	for _, reason := range []string{"loop_detected", "stagnation", "cancelled"} {
		ls := &fakeToolLoopSession{stop: true, reason: reason}
		ctx := newToolTestContext(ls, []model.ToolCall{
			{ID: "tc1", Name: "read_file", Arguments: `{"path":"x.txt"}`},
		})
		_, finish, err := (&ToolsExecutor{}).Execute(ctx)
		if err != nil {
			t.Fatalf("reason=%s 不应返回错误，got %v", reason, err)
		}
		if finish != "stopped" {
			t.Fatalf("reason=%s finish 应为 stopped，got %q", reason, finish)
		}
		if ctx.NodeRun.Status != loopdao.LoopStatusAborted {
			t.Fatalf("reason=%s NodeRun.Status 应为 aborted，got %q", reason, ctx.NodeRun.Status)
		}
	}
}

// TestToolsExecutor_Passed 无 stop 时正常 passed。
func TestToolsExecutor_Passed(t *testing.T) {
	ls := &fakeToolLoopSession{stop: false}
	ctx := newToolTestContext(ls, []model.ToolCall{
		{ID: "tc1", Name: "write_file", Arguments: `{"file_path":"a.html"}`},
	})
	out, finish, err := (&ToolsExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("不应返回错误，got %v", err)
	}
	if finish != "passed" {
		t.Fatalf("finish 应为 passed，got %q", finish)
	}
	if ctx.NodeRun.Status != loopdao.LoopStatusDone {
		t.Fatalf("NodeRun.Status 应为 done，got %q", ctx.NodeRun.Status)
	}
	_ = out
}

// TestToolsExecutor_NoCalls 无工具调用时直接 passed。
func TestToolsExecutor_NoCalls(t *testing.T) {
	ls := &fakeToolLoopSession{}
	ctx := newToolTestContext(ls, nil)
	_, finish, err := (&ToolsExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("不应返回错误，got %v", err)
	}
	if finish != "passed" {
		t.Fatalf("无工具调用时应 passed，got %q", finish)
	}
}

// TestToolsExecutor_MarkArtifactProduced 验证 R-18·A：执行「写文件 / 浏览器」类工具时置位产物标志，
// 供 e2e 节点零成本跳过无产物任务（如 hello）；只读 / 运行命令 / 无调用则不置位。
func TestToolsExecutor_MarkArtifactProduced(t *testing.T) {
	cases := []struct {
		name  string
		calls []model.ToolCall
		want  bool
	}{
		{"写文件工具置位", []model.ToolCall{{Name: "write_file", Arguments: `{"file_path":"a.html"}`}}, true},
		{"批量建文件置位", []model.ToolCall{{Name: "create_files"}}, true},
		{"替换内容置位", []model.ToolCall{{Name: "search_replace"}}, true},
		{"浏览器工具置位", []model.ToolCall{{Name: "browser_navigate"}}, true},
		{"只读工具不置位", []model.ToolCall{{Name: "read_file"}}, false},
		{"列出目录不置位", []model.ToolCall{{Name: "list_dir"}}, false},
		{"运行命令不置位", []model.ToolCall{{Name: "run_terminal_cmd"}}, false},
		{"无工具调用不置位", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ls := &fakeToolLoopSession{stop: false}
			art := false
			ctx := newToolTestContext(ls, c.calls)
			ctx.ArtifactsProduced = &art
			if _, _, err := (&ToolsExecutor{}).Execute(ctx); err != nil {
				t.Fatalf("不应返回错误，got %v", err)
			}
			if art != c.want {
				t.Fatalf("ArtifactsProduced 期望 %v，实际 %v（calls=%v）", c.want, art, c.calls)
			}
		})
	}
}

// ------------------------------------------------------------ 产出清单路径收集（缺陷①）

// TestArtifactPaths 逐条锁定「模型写出的参数名 → 收集到的路径」。
// 此前只认顶层 "path"，而 write_file / search_replace 的真实参数名是 file_path，
// 于是产出清单恒空、E2E 节点拿不到任何待测文件（只靠 file:// 兜底）。
func TestArtifactPaths(t *testing.T) {
	cases := []struct {
		name string
		call model.ToolCall
		want []string
	}{
		{"write_file 用 file_path", model.ToolCall{Name: "write_file", Arguments: `{"file_path":"site/index.html","content":"<h1>hi</h1>"}`}, []string{"site/index.html"}},
		{"write_file 用 target_file", model.ToolCall{Name: "write_file", Arguments: `{"target_file":"a.html","content":"x"}`}, []string{"a.html"}},
		{"search_replace 用驼峰 filePath", model.ToolCall{Name: "search_replace", Arguments: `{"filePath":"css/app.css","old_string":"a","new_string":"b"}`}, []string{"css/app.css"}},
		{"绝对路径 file_path", model.ToolCall{Name: "write_file", Arguments: `{"file_path":"D:/w/index.html","content":"x"}`}, []string{"D:/w/index.html"}},
		{"顶层 path 不回退（旧口径仍有效）", model.ToolCall{Name: "write_file", Arguments: `{"path":"keep.html","content":"x"}`}, []string{"keep.html"}},
		{"包裹引号与 file:// 前缀归一", model.ToolCall{Name: "write_file", Arguments: `{"file_path":"\"file:///D:/w/index.html\"","content":"x"}`}, []string{"/D:/w/index.html"}},
		{"create_files 的 paths 字符串数组", model.ToolCall{Name: "create_files", Arguments: `{"paths":["a.html","css/app.css"]}`}, []string{"a.html", "css/app.css"}},
		{"create_files 的 paths 对象数组", model.ToolCall{Name: "create_files", Arguments: `{"paths":[{"path":"a.html"},{"file_path":"b.css"}]}`}, []string{"a.html", "b.css"}},
		{"create_files 的 paths 被写成 JSON 文本", model.ToolCall{Name: "create_files", Arguments: `{"paths":"[\"a.html\",\"b.css\"]"}`}, []string{"a.html", "b.css"}},
		{"create_files 用别名 files", model.ToolCall{Name: "create_files", Arguments: `{"files":["x.html"]}`}, []string{"x.html"}},
		{"浏览器工具无路径", model.ToolCall{Name: "browser_navigate", Arguments: `{"url":"http://127.0.0.1:1/i.html"}`}, nil},
		{"参数为空不 panic", model.ToolCall{Name: "search_replace", Arguments: ``}, nil},
		{"非法 JSON 不 panic", model.ToolCall{Name: "write_file", Arguments: `{"file_path":`}, nil},
		{"只有内容没有路径", model.ToolCall{Name: "write_file", Arguments: `{"content":"x"}`}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := artifactPaths(c.call)
			if len(got) != len(c.want) {
				t.Fatalf("路径数不符：期望 %v，实际 %v（args=%s）", c.want, got, c.call.Arguments)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("第 %d 条路径不符：期望 %q，实际 %q（args=%s）", i, c.want[i], got[i], c.call.Arguments)
				}
			}
		})
	}
}

// TestToolsExecutor_CollectsEveryArtifactCall 一轮并行产出多个文件时清单必须收全：
// 此前循环里有 break，只有第一个 artifact 调用会贡献路径（首页拿到、样式与脚本全丢）。
func TestToolsExecutor_CollectsEveryArtifactCall(t *testing.T) {
	ls := &fakeToolLoopSession{stop: false}
	ctx := newToolTestContext(ls, []model.ToolCall{
		{ID: "t1", Name: "read_file", Arguments: `{"file_path":"README.md"}`},
		{ID: "t2", Name: "write_file", Arguments: `{"file_path":"site/index.html","content":"<h1>hi</h1>"}`},
		{ID: "t3", Name: "write_file", Arguments: `{"file_path":"site/css/app.css","content":"body{}"}`},
		{ID: "t4", Name: "search_replace", Arguments: `{"file_path":"site/js/app.js","old_string":"a","new_string":"b"}`},
		{ID: "t5", Name: "create_files", Arguments: `{"paths":["site/a.html","site/b.html"]}`},
		{ID: "t6", Name: "write_file", Arguments: `{"file_path":"site/index.html","content":"重写同一路径"}`},
	})
	art := false
	arts := []string{}
	ctx.ArtifactsProduced = &art
	ctx.Artifacts = &arts
	if _, _, err := (&ToolsExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("不应返回错误，got %v", err)
	}
	want := []string{"site/index.html", "site/css/app.css", "site/js/app.js", "site/a.html", "site/b.html"}
	if strings.Join(arts, "|") != strings.Join(want, "|") {
		t.Fatalf("产出清单不符（只收首个调用/漏项/重复计入均属回归）：期望 %v，实际 %v", want, arts)
	}
	if !art {
		t.Fatal("含写文件工具时 ArtifactsProduced 必须置位")
	}
}

// TestToolsExecutor_NoArtifactCallKeepsListEmpty 只读 / 命令类工具不得往清单里塞路径，
// 否则纯分析任务会被 E2E 的零成本闸门当成有产物而白跑一次模型调用。
func TestToolsExecutor_NoArtifactCallKeepsListEmpty(t *testing.T) {
	ls := &fakeToolLoopSession{stop: false}
	ctx := newToolTestContext(ls, []model.ToolCall{
		{ID: "t1", Name: "read_file", Arguments: `{"file_path":"site/index.html"}`},
		{ID: "t2", Name: "list_dir", Arguments: `{"target":"site"}`},
		{ID: "t3", Name: "run_terminal_cmd", Arguments: `{"command":"dir"}`},
	})
	art := false
	arts := []string{}
	ctx.ArtifactsProduced = &art
	ctx.Artifacts = &arts
	if _, _, err := (&ToolsExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("不应返回错误，got %v", err)
	}
	if art {
		t.Fatal("只读 / 命令类工具不应置位产物标志")
	}
	if len(arts) != 0 {
		t.Fatalf("只读 / 命令类工具不应写入产出清单，got %v", arts)
	}
}

// TestArtifactAliasTablesMatchToolLayer 从工具层源码派生别名表，断言产出清单侧全部覆盖。
//
// 为什么要跨包比对源码：工具层用 pathKeys / pathArgKeys 接受模型写出的参数名，
// nodes 侧收集产出时若只认其中一部分，真实写入的文件就会**静默**漏出清单（缺陷①的成因）。
// 两处没有任何编译期联系（loop 不 import tool），所以只能靠源码派生的契约测试钉住：
// 工具层加一个别名而忘记同步收集侧，本测试必须红。
func TestArtifactAliasTablesMatchToolLayer(t *testing.T) {
	scalar := goStrListAt(t, readToolImpl(t, "file_tools.go"), "var pathKeys = []string{")
	arr := goStrListAt(t, readToolImpl(t, "create_dirs_files_tool.go"), "var pathArgKeys = []string{")
	if len(scalar) == 0 || len(arr) == 0 {
		t.Fatalf("工具层别名表为空，派生逻辑已失效：scalar=%v arr=%v", scalar, arr)
	}

	inList := func(list []string, k string) bool {
		for _, v := range list {
			if v == k {
				return true
			}
		}
		return false
	}
	for _, k := range scalar {
		if !inList(artifactPathKeys, k) {
			t.Fatalf("工具层 pathKeys 新增别名 %q 未同步进 nodes 侧 artifactPathKeys ⇒ 该参数名写入的文件会漏出产出清单", k)
		}
	}
	for _, k := range arr {
		if !inList(artifactArrayKeys, k) && !inList(artifactPathKeys, k) {
			t.Fatalf("工具层 pathArgKeys 的数组参数名 %q 两侧别名表都不认 ⇒ create_files 用该名字时清单收不到文件", k)
		}
	}
	// 逐元素兜底：本轮修复的主因就是 file_path 缺席，单独钉一次，防止别名表整体被替换后仍「集合相同」。
	if !inList(artifactPathKeys, "file_path") {
		t.Fatal(`artifactPathKeys 必须含 "file_path"：write_file / search_replace 用的就是这个名字，缺了产出清单恒空`)
	}
	if !inList(artifactArrayKeys, "paths") {
		t.Fatal(`artifactArrayKeys 必须含 "paths"：create_files 的路径数组参数名`)
	}
}

// readToolImpl 读 tool/impl 下的兄弟包源码（跨包契约：loop 不 import tool，只能读源码比对）。
func readToolImpl(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join("..", "..", "tool", "impl", name)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读取工具层源码失败 %s：%v（文件改名/移动需同步本契约测试）", p, err)
	}
	return string(b)
}

// goStrListAt 从源码里定位 `header` 之后的那段字符串切片字面量，提取其中的字符串项。
// 定位不到即 Fatal —— 静默返回空列表会让契约测试假通过。
func goStrListAt(t *testing.T, src, header string) []string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("工具层源码里未定位到 %q（该别名表被改名或删除需同步本测试）", header)
	}
	rest := src[i+len(header):]
	j := strings.Index(rest, "}")
	if j < 0 {
		t.Fatalf("%q 之后未找到切片字面量结尾", header)
	}
	var out []string
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(rest[:j], -1) {
		out = append(out, m[1])
	}
	return out
}

// ------------------------------------------------------------ 观察写回数据通道（M2）

// obsToolSession 带观察读口的工具会话桩：实现 agentsvc.ToolObservationReader，
// 与生产 loopSessionState 同形状（探测走类型断言，不靠 LoopSession 主接口）。
type obsToolSession struct {
	fakeToolLoopSession
	obs string
}

func (o *obsToolSession) LastToolObservations() string { return o.obs }

const obsTwoTools = "[write_file]\nsite/index.html 已写入，内容 12 字节\n\n[read_file]\nline1\nline2"

// TestToolsExecutor_WritesObservationBackToChannel M2 主断言：[执行工具] 把工具观察写回 lastOutput，
// 覆盖上游模型那句自述（「我先把文件写下来」）。此前工具结果只进会话历史，节点数据通道从不更新，
// 于是挂在工具下游的 [观察摘要] 永远拿到短句、够不上压缩阈值而空转。
func TestToolsExecutor_WritesObservationBackToChannel(t *testing.T) {
	ls := &obsToolSession{obs: obsTwoTools}
	ctx := newToolTestContext(ls, []model.ToolCall{
		{ID: "t1", Name: "write_file", Arguments: `{"file_path":"site/index.html","content":"<h1>hi</h1>"}`},
		{ID: "t2", Name: "read_file", Arguments: `{"file_path":"a.txt"}`},
	})
	ctx.SetLastOutput("我先把文件写下来，然后再读一遍")
	inject := ""
	ctx.PendingInject = &inject

	out, finish, err := (&ToolsExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("应正常通过，got finish=%q err=%v", finish, err)
	}
	if out != obsTwoTools {
		t.Fatalf("返回值应为工具观察本体，实际 %q", out)
	}
	if ctx.LastOutputVal() != obsTwoTools {
		t.Fatalf("lastOutput 应被观察覆盖（模型自述不得残留），实际 %q", ctx.LastOutputVal())
	}
	if ctx.NodeRun.Output != obsTwoTools {
		t.Fatalf("节点产出应落观察（供轨迹与下游），实际 %q", ctx.NodeRun.Output)
	}
	// 不重复回喂：进模型上下文的那一份在会话历史里，这里只走数据通道，绝不 Inject。
	if inject != "" {
		t.Fatalf("观察不得投递给下一次模型生成（会喂两次），实际 %q", inject)
	}
}

// TestToolsExecutor_MissingCapabilityFallsBack 探测不到读口（测试桩、或方法被改名）时回落旧口径：
// 原样透传上游输出，绝不因为读不到就把数据通道清空。
func TestToolsExecutor_MissingCapabilityFallsBack(t *testing.T) {
	cases := []struct {
		name string
		ls   agentsvc.LoopSession
	}{
		{"会话不实现读口", &fakeToolLoopSession{}},
		{"实现读口但本轮无观察", &obsToolSession{obs: ""}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := newToolTestContext(c.ls, []model.ToolCall{
				{ID: "t1", Name: "read_file", Arguments: `{"file_path":"a.txt"}`},
			})
			ctx.SetLastOutput("上游的产出")
			out, _, err := (&ToolsExecutor{}).Execute(ctx)
			if err != nil {
				t.Fatalf("Execute 出错：%v", err)
			}
			if out != "上游的产出" || ctx.LastOutputVal() != "上游的产出" {
				t.Fatalf("读不到观察应保持透传上游产出，got out=%q lastOutput=%q", out, ctx.LastOutputVal())
			}
		})
	}
}

// TestToolsExecutor_NoCallsKeepsChannel 无工具调用时走「透传」早退路径：
// 即便会话有观察读口也不得读取（那是上一轮留下的），数据通道必须原样不动。
func TestToolsExecutor_NoCallsKeepsChannel(t *testing.T) {
	ls := &obsToolSession{obs: obsTwoTools}
	ctx := newToolTestContext(ls, nil)
	ctx.SetLastOutput("模型这句就是最终答复")
	out, finish, err := (&ToolsExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("应正常通过，got finish=%q err=%v", finish, err)
	}
	if out != "模型这句就是最终答复" || ctx.LastOutputVal() != "模型这句就是最终答复" {
		t.Fatalf("无工具调用时不得改写数据通道，got out=%q lastOutput=%q", out, ctx.LastOutputVal())
	}
}

// TestToolsExecutor_ClipsObservation 一轮并行多个工具时观察总量有上界：
// 超长部分截断，不把 node_run 行与下游摘要输入推到数万字符。
func TestToolsExecutor_ClipsObservation(t *testing.T) {
	ls := &obsToolSession{obs: strings.Repeat("很长的工具输出", toolObsMaxChars)}
	ctx := newToolTestContext(ls, []model.ToolCall{{ID: "t1", Name: "read_file"}})
	out, _, err := (&ToolsExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("Execute 出错：%v", err)
	}
	r := []rune(out)
	if len(r) != toolObsMaxChars+1 || !strings.HasSuffix(out, "…") {
		t.Fatalf("超长观察应截断到 %d 字并带省略号，实际 %d 字", toolObsMaxChars, len(r))
	}
	if ctx.LastOutputVal() != out {
		t.Fatal("截断后的观察才是写回数据通道的那一份")
	}
}
