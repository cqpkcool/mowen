package handler

// 第 5 轮 · A1：总线交给订阅回调的载荷是**共享对象**，emit 必须先浅拷贝再写键。
//
// 判据分两腿，缺一条都不算修好：
//   腿1（不外溢）emit 补进帧里的键（history / event / ms / result）只许落在**本连接**的那份拷贝上。
//        总线里那份 e.Data 出栈后必须与入栈时逐键相同——它同时还留在重放缓冲里，也已被其他订阅者
//        排进各自连接的泵队列，泵协程正在别的 goroutine 里序列化那张 map。原地 Put 撞上并发读
//        = fatal error: concurrent map read and map write：fatal 不是 panic，recover 拦不住，
//        整个桌面进程直接没。可见后果＝同一会话开两个标签页（或热重连重放到那条 DONE）时随机闪退。
//   腿2（不丢行为）拷贝之后前端依赖的那些键必须照旧出现在帧里——否则这条判据可以靠「干脆不补键」变绿。
//
// 第三条 TestEmitCopiesBeforeWriting 是静态围栏：前两腿在单连接下未必红得起来（原地写自己那张 map
// 没人抢），而围栏把「补键必须发生在 Copy 之后」这个形状直接钉死。

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// newEmitChatHandler 装配一条只到 history 那层的链路：
// emit 的 DONE 支只会走到 historyPageFrame，而那条路只依赖 conversations DAO（会话不存在时是空页），
// 不需要 agent 引擎、loop 引擎或记忆库。
func newEmitChatHandler(t *testing.T) *ChatHandler {
	t.Helper()
	dir := t.TempDir()
	factory, err := dao.NewFactory(filepath.Join(dir, "emit-isolation.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = factory.Close() })
	owner := NewWorkerHandler(nil, cfg.Create(dir), factory.ModelConfigs, factory.Workers, factory.Sessions,
		factory.Conversations, nil, nil, factory.Tasks, nil)
	return NewChatHandler(owner)
}

// newTestSse 真走 OpenSse：httptest.ResponseRecorder 实现了 http.Flusher，
// 于是 Send 的两条路径（同步内联落盘 / 入队给泵协程）都能在测试里跑，帧文本从 recorder 回读。
func newTestSse(t *testing.T) (*services.Sse, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	c := services.NewCtx(rec, httptest.NewRequest("GET", "/chat/stream", nil), "/chat/stream", nil)
	sse, err := services.OpenSse(c)
	if err != nil {
		t.Fatalf("OpenSse 未能接管连接: %v", err)
	}
	return sse, rec
}

// frameKeys 载荷的键集合快照（排序后拼成串，失败信息里能直接点名多了哪个键）。
func frameKeys(o jsonx.Object) string {
	ks := o.Keys()
	sort.Strings(ks)
	return strings.Join(ks, ",")
}

// TestEmitDone_LeavesBusFrameUntouched DONE 支：全量 history 只补进本连接的拷贝，总线那份一字不动。
func TestEmitDone_LeavesBusFrameUntouched(t *testing.T) {
	h := newEmitChatHandler(t)
	shared := jsonx.NewObject()
	shared.Put("sessionId", "s-emit-done")
	shared.Put("content", "本轮正文")
	before := frameKeys(shared)

	sse, rec := newTestSse(t)
	h.emit(sse, agentsvc.NewAgentEvent(agentsvc.DONE, shared))

	if got := frameKeys(shared); got != before {
		t.Fatalf("总线里那份 DONE 载荷被改写：进 emit 前 [%s]，出来 [%s]。" + 
			"同一份对象还留在重放缓冲里、也已被别的订阅者排进各自的泵队列，泵协程正在读这张 map。", before, got)
	}
	if frame := rec.Body.String(); !strings.Contains(frame, `"history"`) {
		t.Fatalf("history 没进这一条连接的帧，DONE 之后前端无从重建气泡：%q", frame)
	}
}

// TestEmitEvent_FramesAreIndependentPerConnection default 支：同一事件喂给两条连接（两个标签页 /
// 重连重放）时各自泵协程序列化各自的拷贝，共享载荷不被任何一方改写。
func TestEmitEvent_FramesAreIndependentPerConnection(t *testing.T) {
	h := newEmitChatHandler(t)
	shared := jsonx.NewObject()
	shared.Put("taskId", "t-emit")
	shared.Put("durationMs", 12)
	shared.Put("output", "工具输出")
	before := frameKeys(shared)

	sseA, recA := newTestSse(t)
	sseB, recB := newTestSse(t)
	sseA.StartPump()
	sseB.StartPump()

	e := agentsvc.NewAgentEvent(agentsvc.TOOL_END, shared)
	h.emit(sseA, e)
	h.emit(sseB, e)

	if got := frameKeys(shared); got != before {
		t.Fatalf("总线里那份 tool_end 载荷被 emit 改写：进之前 [%s]，之后 [%s]", before, got)
	}
	// StopPump 返回时写出协程已确定退出（见 sse.go 的收尾顺序注释），此后读 recorder 才不与泵并读并写。
	for _, pair := range []struct {
		name string
		sse  *services.Sse
		rec  *httptest.ResponseRecorder
	}{{"A", sseA, recA}, {"B", sseB, recB}} {
		if !pair.sse.StopPump(3 * time.Second) {
			t.Fatalf("连接 %s 的泵在 3s 内没排空——是测试夹具自己卡住，判决不作数", pair.name)
		}
		frame := pair.rec.Body.String()
		for key, want := range map[string]string{
			"event":  `"event":"tool_end"`,
			"ms":     `"ms":12`,
			"result": `"result":"工具输出"`,
		} {
			if !strings.Contains(frame, want) {
				t.Errorf("连接 %s 的帧缺键 %s（应为 %s）：%q", pair.name, key, want, frame)
			}
		}
	}
}

// TestEmitCopiesBeforeWriting 静态围栏：emit 的每一处补键都必须发生在 e.Data 的拷贝上。
func TestEmitCopiesBeforeWriting(t *testing.T) {
	b, err := os.ReadFile("chat_handler.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	i := strings.Index(src, "func (h *ChatHandler) emit(")
	if i < 0 {
		t.Fatal("找不到 emit：函数被改名或搬走，本围栏随即失效，必须同步更新")
	}
	rest := src[i+len("func (h *ChatHandler) emit("):]
	body := rest
	if j := strings.Index(rest, "\nfunc "); j >= 0 {
		body = rest[:j]
	}
	// 两个计数必须都等于 2：只把 .Copy() 改回原地赋值时 Copy 掉到 1，
	// 而新增一处不拷贝的补键会让 "data := e.Data" 涨到 3。
	if got := strings.Count(body, "data := e.Data.Copy()"); got != 2 {
		t.Fatalf("emit 里应有 2 处 data := e.Data.Copy()（DONE 支 + default 支），实得 %d", got)
	}
	if got := strings.Count(body, "data := e.Data"); got != 2 {
		t.Fatalf("emit 里出现第 3 处「从共享载荷取 data」（实得 %d）：那就是原地写总线那份 map", got)
	}
	for _, bad := range []string{"e.Data.Put", "e.Data.Remove", "e.Data.PutAll"} {
		if strings.Contains(body, bad) {
			t.Fatalf("emit 原地改总线载荷（%s）：那份对象还被泵协程读着", bad)
		}
	}
}
