package handler

import (
	"regexp"
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// 这一组是 T-22 的判据：轨迹行的**建行**从 r.mu 里挪进同一条异步写队列，
// RunChat 的收尾改成 defer 登记。四条各管一件事：
//
//	① TestTraceRowsAllGoThroughTheQueue —— 静态：锁内不许再出现任何 chat_events 写
//	② TestTraceRecorderCreateThenBackfillReachesFinalState —— 行为：建行+回填+置完成跑完是最终态
//	③ TestRunChatFinishesRecorderOnEveryReturnPath —— 静态：收尾登记在创建处，每条 return 都在它之后
//	④ TestTraceRecorderPanicPathClosesQueue —— 行为：panic 逃出时队列照样排空并关闭

// goFuncSig 匹配顶层函数/方法的签名行，取出函数名。
var goFuncSig = regexp.MustCompile(`^func (?:\([^)]*\) )?([A-Za-z0-9_]+)\(`)

// topLevelFuncs 把源码切成「顶层函数 → 正文」。
//
// 结尾取**第一列**的收尾花括号，而不是「下一个 func 之前」：两个函数之间那段注释会被算进
// 上一位的正文，而注释里恰好提到被禁的符号名（本文件就有一处）就是假红。
func topLevelFuncs(t *testing.T, src string) map[string]string {
	t.Helper()
	src = strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(src, "\n")
	out := map[string]string{}
	for i, ln := range lines {
		m := goFuncSig.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		var body []string
		for j := i + 1; j < len(lines); j++ {
			if lines[j] == "}" {
				out[m[1]] = strings.Join(body, "\n")
				break
			}
			body = append(body, lines[j])
		}
		if _, ok := out[m[1]]; !ok {
			t.Fatalf("顶层函数 %s 的正文没封口，本围栏的定位需要更新", m[1])
		}
	}
	if len(out) == 0 {
		t.Fatal("一个顶层函数都没切出来：定位方式失效了（空集真最容易骗过去）")
	}
	return out
}

// withoutComments 剥掉行注释，只留代码。
//
// 必须做这一步：这些围栏断言的正是「某符号不再出现在某处」，而解释这条决定的注释
// 天生就要提到那个符号（「建行以前是 AppendChatLogRow 同步做的」）。不剥注释，
// 写清楚为什么这么改的那句话自己就能把围栏打红。
func withoutComments(body string) string {
	var keep []string
	for _, ln := range strings.Split(body, "\n") {
		if t := strings.TrimSpace(ln); strings.HasPrefix(t, "//") {
			continue
		}
		if i := strings.Index(ln, "//"); i >= 0 {
			ln = ln[:i]
		}
		keep = append(keep, ln)
	}
	return strings.Join(keep, "\n")
}

// ① 静态围栏：chat_events 的三类写（建行 / 更新内容 / 回填思维链）在 trace_recorder.go 里
// 都只能有一处直接调 DAO 的出处 —— traceApplyTo，也就是消费协程执行的那一步。
//
// 为什么不能只靠行为用例：在 r.mu 里补一句同步 AppendChatLogRow 编译得过、用例也照样过
// （读之前都 awaitWrites 了），而那正是这次要拆掉的东西：单连接 SQLite 排队 +
// busy_timeout 期间，其它事件的 node_run / tool_end / delta 全被钉在那把锁上，
// 用户看到的是流式输出成串顿一下。
func TestTraceRowsAllGoThroughTheQueue(t *testing.T) {
	src := readSelf(t, "trace_recorder.go")
	funcs := topLevelFuncs(t, src)

	// 每条规则各自可判：先钉「谁还能直接写 chat_events」，再钉「持有那把锁的函数里不许有 I/O」。
	for name, body := range funcs {
		code := withoutComments(body)
		if strings.Contains(code, "AppendChatLogRow(") && name != "traceApplyTo" {
			t.Fatalf("%s 里还直接调了 AppendChatLogRow：建行必须在消费协程里做（T-22 判据①）", name)
		}
		if strings.Contains(code, "UpdateChatLogRow") && name != "traceApplyTo" {
			t.Fatalf("%s 里还直接调了 UpdateChatLogRow：更新必须排进队列", name)
		}
		holdsLock := strings.Contains(code, "r.mu.Lock()") || strings.HasSuffix(name, "Locked")
		if holdsLock {
			// 令牌都带前导点：`conv.` 会被 strconv.Itoa 撞中（本文件就有两处），
			// 那条假命中会把「锁内不碰 DAO」判成永远红，然后被人整条删掉。
			for _, io := range []string{".AppendChatLogRow(", ".UpdateChatLogRow("} {
				if strings.Contains(code, io) {
					t.Fatalf("%s 持有 r.mu 却直接碰 DAO（%s）：锁内做 SQLite I/O 就是这次要拆的形状", name, io)
				}
			}
		}
	}
	if n := strings.Count(src, "conv.AppendChatLogRow("); n != 1 {
		t.Fatalf("AppendChatLogRow 在 trace_recorder.go 出现 %d 次，应当只剩 traceApplyTo 里那 1 次", n)
	}
	for _, call := range []string{"conv.UpdateChatLogRow(", "conv.UpdateChatLogRowReasoning("} {
		if n := strings.Count(src, call); n != 1 {
			t.Fatalf("%s 在 trace_recorder.go 出现 %d 次，应当只剩 traceApplyTo 里那 1 次", call, n)
		}
	}
	// 输出子行的「建没建」必须看提交方自己的标志位：建行是异步的，读那一格必然读到空串，
	// 于是每一帧都重新建一行（同一次执行出现多条输出子行，前端树直接乱）。
	body := withoutComments(funcs["flushOutputLocked"])
	if !strings.Contains(body, "rec.outQueued") {
		t.Fatal("flushOutputLocked 不再用 outQueued 判建行：会重复建输出子行")
	}
	if strings.Contains(body, "rec.outRowID ==") {
		t.Fatal("flushOutputLocked 又在读 outRowID 判空：行号要到消费协程执行时才存在")
	}
}

// ② 行为用例：建行 → 尾段回填 → 置完成三步跑完之后，读回来的必须是最终态。
//
// 这一条盯的是「回填帧执行时才取行号」这个新前提。把它改回「提交时就取行号」，
// 提交回填的那一刻行号还是空串 ⇒ apply 判掉这一帧 ⇒ 节点行停在建出来那一版
// （status=1、reasoning 空、输出子行只有首帧内容），也就是刷新后节点一直「呼吸」。
//
// 闸门全程不开（零令牌），六帧全部排在消费协程后面再统一放行：
// 「提交时行号还不存在」这个前提于是是**必然**成立的事实，而不是碰巧抢得比消费协程快。
// 不这么做的话，这条判据在真 writer 上会时红时绿（消费协程只要抢跑成功，值传参也照样对）。
func TestTraceRecorderCreateThenBackfillReachesFinalState(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec, tap := newDBTappedRecorder(t, conv, sid)

	guid := nodeExecGuid("run-c", "n-model", 1)
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-c", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "running", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.REASONING, "text", "先看需求：",
		"nodeType", "model", "nodeId", "n-model", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", "前半句",
		"nodeType", "model", "nodeId", "n-model", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.REASONING, "text", "再定方案。",
		"nodeType", "model", "nodeId", "n-model", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", "后半句",
		"nodeType", "model", "nodeId", "n-model", "step", 1))
	stop := tap.releaseForever()
	defer stop()
	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", "run-c", "nodeId", "n-model", "nodeType", "model", "taskDesc", "模型思考",
		"status", "done", "step", 1, "hasToolCalls", false, "output", ""))
	rec.awaitWrites()

	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatalf("ListTraceRows 失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("一次节点执行应落 2 行（节点行 + 输出子行），实际 %d：%+v", len(rows), rows)
	}
	node, out := rows[0], rows[1]
	if node.Role != daosvc.RoleTraceNode || node.Guid != guid {
		t.Fatalf("第一行不是该次执行的节点行: %+v", node)
	}
	if node.Status != daosvc.TraceDone {
		t.Fatalf("节点行没走到最终态（还在呼吸）：status=%d", node.Status)
	}
	if node.Reasoning != "先看需求：再定方案。" {
		t.Fatalf("思维链的回填丢了：reasoning=%q", node.Reasoning)
	}
	if out.Role != daosvc.RoleTraceOutput || out.ParentID != guid {
		t.Fatalf("输出子行没挂到执行节点下: %+v", out)
	}
	if out.Status != daosvc.TraceDone || out.Content != "前半句后半句" {
		t.Fatalf("输出子行没走到最终态：status=%d content=%q", out.Status, out.Content)
	}
}

// ③ 静态围栏：RunChat 的收尾登记在 recorder 创建之后**立即** defer，且函数体里不再有别处调它。
//
// 判「登记位置」而不是判「Finish 里排了空」：后者由 TestTraceRecorderFinishWaitsForWrites 钉着，
// 但那条排空只在 RunChat 真的走到那一行时才起作用 —— 放在函数中部就只有正常路径覆盖，
// ErrLoopDisabled / err / aborted / panic 四条返回路径上的轨迹会永久缺尾段。
func TestRunChatFinishesRecorderOnEveryReturnPath(t *testing.T) {
	body := testFuncBody(t, readSelf(t, "worker_handler.go"), "func (h *WorkerHandler) RunChat(")
	code := withoutComments(body)
	if n := strings.Count(code, "recorder.Finish()"); n != 1 {
		t.Fatalf("RunChat 里 recorder.Finish() 有 %d 处：收尾只能有一处，且必须是 defer", n)
	}
	if !strings.Contains(code, "defer recorder.Finish()") {
		t.Fatal("RunChat 的收尾不是 defer：panic 逃出时那条写库协程和队列里的轨迹行一起永久留着")
	}
	created := strings.Index(code, "newTraceRecorder(")
	registered := strings.Index(code, "defer recorder.Finish()")
	if created < 0 || registered < created {
		t.Fatal("defer recorder.Finish() 没有紧跟在 recorder 创建之后登记")
	}
	// 创建之后的第一条 return 必须排在登记之后：否则那条路径直接绕开了排空。
	if ret := strings.Index(code[created:], "return"); ret >= 0 && created+ret < registered {
		t.Fatalf("创建 recorder 之后先出现 return（偏移 %d）再出现收尾登记（偏移 %d）：那条路径不会排空",
			created+ret, registered)
	}
}

// ④ panic 路径：事件处理途中炸出去，收尾照样发生。
//
// 判据取的是「关闭之后 submit 的所在地」这个外部可见的后果：
// 队列一旦 closed，后来的写入会在**调用方协程里就地执行**（见 traceWriter.submit 的兜底分支），
// 所以闸门上没有令牌时那一句 submit 必然卡住；队列还开着则只是入队，立刻返回。
// closed 只有 finish() 会置，而它先排空再关 ⇒ 「卡住」同时证明了排空真的发生过。
//
// 不用「读一下库里有没有收尾行」做判据：测试期间闸门是全开的，消费协程自己也会把那些行写进去，
// 红不红取决于时序 —— 那种偶发红最容易被当成环境噪声放过去。
func TestTraceRecorderPanicPathClosesQueue(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec, tap := newDBTappedRecorder(t, conv, sid)
	stop := tap.releaseForever() // 收尾要能走完，前提是这段时间一直放行

	escaped := func() (r any) {
		defer func() { r = recover() }()
		defer rec.Finish() // ← 复刻 worker_handler.RunChat 的登记点
		rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN, "runId", "r", "nodeId", "n1",
			"nodeType", "model", "taskDesc", "模型一", "status", "running", "step", 1))
		rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", "被 panic 打断的半句",
			"nodeType", "model", "nodeId", "n1", "step", 1))
		panic("引擎在两个节点之间抛了出来")
	}()
	if escaped == nil {
		t.Fatal("夹具没有 panic，这条判据现在是空转")
	}
	stop()
	tap.pause()                    // 此刻起不会再有人放行任何写入
	t.Cleanup(func() { tap.resume() })

	probe := conv.AppendChatLogRow(&daosvc.MessageRow{
		SessionID: sid, TaskID: "t", Role: daosvc.RoleTraceNode,
		Name: "闸门探针", Guid: "probe:after:finish", Status: daosvc.TraceRunning,
	})
	posted := make(chan struct{})
	go func() {
		rec.w.submit(traceWrite{rowID: probe, status: daosvc.TraceDone, content: ""})
		close(posted)
	}()
	stuck := false
	select {
	case <-posted:
	case <-time.After(300 * time.Millisecond):
		stuck = true
	}
	tap.resume() // 无论判定结果都放行：不给测试留一条永久卡在闸门上的协程
	select {
	case <-posted:
	case <-time.After(60 * time.Second):
		t.Fatal("放行之后 submit 仍不返回：就地写入那条兜底分支跑不通")
	}
	if !stuck {
		t.Fatal("收尾之后再提交的帧立刻返回了 ⇒ 队列还开着：panic 逃出时 Finish 没跑，" +
			"写库协程连同队列里的轨迹行一起永久留着")
	}

	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatal(err)
	}
	var sawTail, sawProbe bool
	for _, rw := range rows {
		switch rw.Guid {
		case "probe:after:finish":
			sawProbe = rw.Status == daosvc.TraceDone
		}
		if rw.Role == daosvc.RoleTraceOutput {
			sawTail = rw.Status == daosvc.TraceDone && rw.Content == "被 panic 打断的半句"
		}
		if rw.Role == daosvc.RoleTraceNode && rw.Name == "模型一" && rw.Status != daosvc.TraceDone {
			t.Fatalf("panic 逃出后节点行仍标记正在执行：status=%d", rw.Status)
		}
	}
	if !sawTail {
		t.Fatal("panic 逃出后没补齐尾段：收尾写入一行都没落地")
	}
	if !sawProbe {
		t.Fatal("就地执行的那一帧没落进库")
	}
}
