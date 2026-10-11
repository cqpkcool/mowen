package qdrant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// 这层测试只干一件事：把「打到 Qdrant 的请求长什么样、什么情况下重试」钉成契约。
//
// 为什么必须拿假服务端而不是真 qdrant.exe：这一族的失败形态全是「请求形状对不上」——
// 维度不符时静默截断、4xx 被重试三次、删除过滤器少一层 must 从而波及别人的文档。
// 这些在真机上要么看不出来（服务端替你把错的接受了），要么代价是一次整库重灌。

// fakeReply 一条排队的应答。
type fakeReply struct {
	code int
	body string
}

// capturedCall 服务端收到的一次请求（原样留着，断言要看未解码的体）。
type capturedCall struct {
	method string
	path   string // 含查询串
	body   string
	header http.Header
}

// fakeQdrant 是可按「METHOD 路径」脚本化的假 Qdrant。
type fakeQdrant struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	calls   []capturedCall
	scripts map[string][]fakeReply
}

func newFakeQdrant(t *testing.T) *fakeQdrant {
	t.Helper()
	f := &fakeQdrant{t: t, scripts: map[string][]fakeReply{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeQdrant) url() string { return f.srv.URL }

// script 给某个 METHOD+路径排一串应答；用完最后一条会一直重复（于是「一直 500」只要写一条）。
func (f *fakeQdrant) script(methodPath string, replies ...fakeReply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts[methodPath] = replies
}

func (f *fakeQdrant) handle(w http.ResponseWriter, req *http.Request) {
	key := req.Method + " " + req.URL.Path + optionalQuery(req.URL.RawQuery)
	raw, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.calls = append(f.calls, capturedCall{
		method: req.Method,
		path:   req.URL.Path + optionalQuery(req.URL.RawQuery),
		body:   string(raw),
		header: req.Header.Clone(),
	})
	queue := f.scripts[key]
	var rep fakeReply
	switch {
	case len(queue) > 1:
		rep = queue[0]
		f.scripts[key] = queue[1:]
	case len(queue) == 1:
		rep = queue[0]
	default:
		rep = fakeReply{code: http.StatusOK, body: `{"result":{}}`}
	}
	f.mu.Unlock()
	if rep.code == 0 {
		rep.code = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rep.code)
	_, _ = io.WriteString(w, rep.body)
}

func optionalQuery(q string) string {
	if q == "" {
		return ""
	}
	return "?" + q
}

// callsOf 取某个 METHOD+路径收到的请求（按到达顺序）。
func (f *fakeQdrant) callsOf(methodPath string) []capturedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []capturedCall
	for _, c := range f.calls {
		if c.method+" "+c.path == methodPath {
			out = append(out, c)
		}
	}
	return out
}

// n 某个 METHOD+路径的收到次数。
func (f *fakeQdrant) n(methodPath string) int { return len(f.callsOf(methodPath)) }

// total 服务端收到的全部请求数（用来证明「压根没发出去」）。
func (f *fakeQdrant) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// bodyJSON 把第 i 次某路径的请求体解成 map（越界即 Fatal，免得断言拿着零值自证）。
func (f *fakeQdrant) bodyJSON(methodPath string, i int) map[string]any {
	f.t.Helper()
	calls := f.callsOf(methodPath)
	if i >= len(calls) {
		f.t.Fatalf("%s 只收到 %d 次请求，取第 %d 次的体：%v", methodPath, len(calls), i, f.allCalls())
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(calls[i].body), &m); err != nil {
		f.t.Fatalf("%s 第 %d 次的请求体不是合法 JSON: %v（原文 %q）", methodPath, i, err, calls[i].body)
	}
	return m
}

func (f *fakeQdrant) allCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.method+" "+c.path)
	}
	return out
}

// newTestRest 造一个指向假服务端的 rest，跳过 /readyz（探测本身另有格子管）。
func newTestRest(t *testing.T, f *fakeQdrant, apiKey string) *rest {
	t.Helper()
	r, err := newRest(f.url(), apiKey)
	if err != nil {
		t.Fatalf("newRest(%q) = %v，期望构造成功", f.url(), err)
	}
	r.ready = true
	return r
}

func mustT(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s = %v，期望无错", what, err)
	}
}

// ---- 重试政策 ----

// TestRetriesOnlyServerSideStatuses 是 §5 里那条「4xx 绝不重试」的唯一执行者。
//
// 4xx 是「请求本身错了」（集合名非法、点 id 不是 UUID、维度不符），重试三次只会把一次失败
// 拖成三秒卡顿，还把人话错误淹在日志噪声里。而 5xx/429 是「此刻接不住」，值得再试。
func TestRetriesOnlyServerSideStatuses(t *testing.T) {
	cases := []struct {
		name      string
		code      int
		wantCalls int
		wantErr   bool
	}{
		{"503 之后转成功", http.StatusServiceUnavailable, 2, false},
		{"429 之后转成功", http.StatusTooManyRequests, 2, false},
		{"400 一次都不重试", http.StatusBadRequest, 1, true},
		{"404 一次都不重试（建集合靠它判存在）", http.StatusNotFound, 1, true},
		{"409 一次都不重试", http.StatusConflict, 1, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeQdrant(t)
			key := "POST /collections/anything"
			replies := []fakeReply{{c.code, `{"status":{"error":"坏掉了"}}`}}
			if !c.wantErr {
				replies = append(replies, fakeReply{http.StatusOK, `{"result":{}}`})
			}
			f.script(key, replies...)
			r := newTestRest(t, f, "")
			start := time.Now()
			err := r.post(context.Background(), "/collections/anything", map[string]any{"a": 1}, nil)
			if c.wantErr && err == nil {
				t.Fatalf("%d 被当成了可重试/可成功，期望返回错误", c.code)
			}
			if !c.wantErr && err != nil {
				t.Fatalf("%d 重试后应成功，得到 %v", c.code, err)
			}
			if got := f.n(key); got != c.wantCalls {
				t.Errorf("%d 的请求次数 = %d，期望 %d（maxAttempts=%d）", c.code, got, c.wantCalls, maxAttempts)
			}
			// 重试之间必须真的等过（只数次数看不出「零间隔重试」——那对正在重启的 Qdrant 是捶门）。
			// 只设下限不设上限：慢不会误判，快才是问题。
			if el := time.Since(start); !c.wantErr && el < 250*time.Millisecond {
				t.Errorf("%d 重试只隔了 %v，期望至少退避一次（300ms）", c.code, el)
			}
		})
	}
}

// TestRetryExhaustedReturnsLastServerError 三次都 500 时错误里要留着状态码与服务端原文——
// 只说「请求失败」用户不知道该不该重启 Qdrant。
func TestRetryExhaustedReturnsLastServerError(t *testing.T) {
	f := newFakeQdrant(t)
	key := "GET /collections/kb1"
	f.script(key, fakeReply{http.StatusInternalServerError, `{"status":{"error":"wal 坏了"}}`})
	r := newTestRest(t, f, "")
	err := r.get(context.Background(), "/collections/kb1", nil)
	if err == nil {
		t.Fatal("三次 500 之后期望报错")
	}
	if got := f.n(key); got != maxAttempts {
		t.Errorf("请求次数 = %d，期望 %d", got, maxAttempts)
	}
	for _, want := range []string{"500", "wal 坏了", "GET /collections/kb1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("错误文案少了 %q：%v", want, err)
		}
	}
}

// TestCancelledContextStopsRetry 取消要立刻收场：退避是 300ms+600ms，
// 画布上一轮被用户中止时不该让关停多等三秒。
func TestCancelledContextStopsRetry(t *testing.T) {
	f := newFakeQdrant(t)
	f.script("POST /collections/never", fakeReply{http.StatusServiceUnavailable, `{}`})
	r := newTestRest(t, f, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := r.post(ctx, "/collections/never", map[string]any{}, nil); err == nil {
		t.Fatal("已取消的 ctx 里期望报错")
	}
	if el := time.Since(start); el > 200*time.Millisecond {
		t.Errorf("取消后等了 %v，期望立刻收场（没跑满退避）", el)
	}
}

// TestBackoffYieldsToContextDuringWait 退避**等待期间**取消也要立刻收场。
//
// 与上面那格分开的理由：那条在第一次尝试前就取消了，压根走不到 sleepBackoff。
// 真正会发生的是「画布跑到一半用户点了停止」——那时正卡在 300ms/600ms 的退避里。
// 退避若只 sleep 不看 ctx，停机要多等 900ms，三次全等满就是 3s。
func TestBackoffYieldsToContextDuringWait(t *testing.T) {
	f := newFakeQdrant(t)
	key := "POST /collections/kb1/points"
	f.script(key, fakeReply{http.StatusServiceUnavailable, `{}`})
	r := newTestRest(t, f, "")
	ctx, cancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := r.post(ctx, "/collections/kb1/points", map[string]any{"points": []any{}}, nil)
	el := time.Since(start)
	if err == nil {
		t.Fatal("退避期间超时却成功了")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("错误 = %v，期望是 ctx 的 DeadlineExceeded（调用方据此判「被中止」而不是「服务端坏了」）", err)
	}
	if n := f.n(key); n != 2 {
		t.Errorf("请求次数 = %d，期望 2（第 2 次的 600ms 退避该被取消打断）：%v", n, f.allCalls())
	}
	if el > 800*time.Millisecond {
		t.Errorf("等了 %v，退避没在取消时收场（300ms+600ms 全等满就是 900ms）", el)
	}
}

// ---- 就绪探测（R8 那条「用户忘了起 Qdrant」的出口）----

// TestProbeSuccessAndReasons 三种失败形态各自的文案：连不上（要教启动命令）、非 200、以及成功。
func TestProbeSuccessAndReasons(t *testing.T) {
	t.Run("readyz 200 才算就绪", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /readyz", fakeReply{http.StatusOK, `{"title":"qdrant","version":"1.19"}`})
		r, err := newRest(f.url(), "")
		mustT(t, "newRest", err)
		ok, why := r.probe(context.Background())
		if !ok || why != "" {
			t.Fatalf("probe = (%v,%q)，期望 (true,\"\")", ok, why)
		}
		if n := f.n("GET /readyz"); n != 1 {
			t.Errorf("探测发了 %d 次，期望 1 次（构造期不重试）", n)
		}
	})

	t.Run("readyz 非 200 报状态码和原文", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /readyz", fakeReply{http.StatusTeapot, `{"status":"error"}`})
		r, err := newRest(f.url(), "")
		mustT(t, "newRest", err)
		ok, why := r.probe(context.Background())
		if ok {
			t.Fatal("418 不该算就绪")
		}
		for _, want := range []string{"/readyz", "418", "status"} {
			if !strings.Contains(why, want) {
				t.Errorf("原因少了 %q：%s", want, why)
			}
		}
		if strings.Contains(why, "可能未启动") {
			t.Errorf("服务在、只是没就绪，文案不该教用户启动：%s", why)
		}
		if n := f.n("GET /readyz"); n != 1 {
			t.Errorf("未就绪时探测发了 %d 次，期望 1（构造期不重试，否则每次启动白等 900ms）：%v", n, f.allCalls())
		}
	})

	// 上一条量不到重试：418 落在 retryableStatus 之外，改成「探测也走满三次」照样只发一次。
	// 真正会被拖慢的是「Qdrant 正在启动、先回 503」这种可重试状态码——那才是构造期
	// 必须只发一次的判据（每次启动白等 250+500ms，用户看到的是界面卡住）。
	t.Run("readyz 503 也只发一次", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /readyz", fakeReply{http.StatusServiceUnavailable, `{"status":{"error":"集合还没建好"}}`})
		r, err := newRest(f.url(), "")
		mustT(t, "newRest", err)
		ok, why := r.probe(context.Background())
		if ok {
			t.Fatal("503 却报就绪")
		}
		if n := f.n("GET /readyz"); n != 1 {
			t.Errorf("可重试状态码下探测发了 %d 次，期望 1（构造期一次都不重试）：%v", n, f.allCalls())
		}
		if !strings.Contains(why, "503") {
			t.Errorf("原因没留状态码：%s", why)
		}
		if strings.Contains(why, "可能未启动") {
			t.Errorf("端口有人听、只是回了 503，文案不该教用户启动：%s", why)
		}
	})

	t.Run("端口没人听时点名启动方式", func(t *testing.T) {
		dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		deadURL := dead.URL
		dead.Close()
		r, err := newRest(deadURL, "")
		mustT(t, "newRest", err)
		ok, why := r.probe(context.Background())
		if ok {
			t.Fatal("连不上却报就绪")
		}
		// 2026-10-11 用户裁定：连不上只给人话，不糊 Go 原话（dial tcp/connectex 那串）。
		for _, want := range []string{
			"连不上向量库", "端口上没有人在听", "库信息", "docs/knowledge-base-embeddinggemma-qdrant.md",
		} {
			if !strings.Contains(why, want) {
				t.Errorf("原因少了 %q：%s", want, why)
			}
		}
		for _, noise := range []string{"dial tcp", "connectex", "Get \""} {
			if strings.Contains(why, noise) {
				t.Errorf("人话里不该带原始错误痕迹 %q：%s", noise, why)
			}
		}
		if n := len(r.reason()); n == 0 {
			t.Error("reason() 给了空串：降级文案的单一出处断了")
		}
	})

	t.Run("从未探测过也给得出原因", func(t *testing.T) {
		f := newFakeQdrant(t)
		r, err := newRest(f.url(), "")
		mustT(t, "newRest", err)
		if why := r.reason(); !strings.Contains(why, r.base) || strings.TrimSpace(why) == "" {
			t.Errorf("未探测的兜底原因 = %q，期望带上地址", why)
		}
	})
}

// ---- 请求头与 URL 形状 ----

func TestAPIKeyHeaderAndContentType(t *testing.T) {
	f := newFakeQdrant(t)
	r := newTestRest(t, f, "  s3cret  ")
	mustT(t, "post", r.post(context.Background(), "/collections/kb1/points", map[string]any{"points": []any{}}, nil))
	mustT(t, "get", r.get(context.Background(), "/collections/kb1", nil))
	posts := f.callsOf("POST /collections/kb1/points")
	gets := f.callsOf("GET /collections/kb1")
	if len(posts) != 1 || len(gets) != 1 {
		t.Fatalf("请求次数 post=%d get=%d，期望各 1", len(posts), len(gets))
	}
	if got := posts[0].header.Get("api-key"); got != "s3cret" {
		t.Errorf("api-key = %q，期望去掉首尾空白后的原值（带空白会被服务端判非法）", got)
	}
	if got := gets[0].header.Get("api-key"); got != "s3cret" {
		t.Errorf("GET 没带 api-key：%q", got)
	}
	if got := posts[0].header.Get("Content-Type"); got != "application/json" {
		t.Errorf("写请求 Content-Type = %q", got)
	}
	if got := gets[0].header.Get("Content-Type"); got != "" {
		t.Errorf("读请求不该有 Content-Type：%q", got)
	}

	noKey := newTestRest(t, f, "")
	mustT(t, "get", noKey.get(context.Background(), "/collections/kb1", nil))
	last := f.callsOf("GET /collections/kb1")[1]
	if _, ok := last.header["Api-Key"]; ok {
		t.Error("没配 api-key 却发了这个头：某些服务端会把空头当成凭证错")
	}
}

// roundTripRecorder 在请求离开本进程之前把头部抄一份，然后照常交给真 transport。
type roundTripRecorder struct {
	next http.RoundTripper
	n    int
	last http.Header
}

func (rec *roundTripRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	rec.n++
	rec.last = req.Header.Clone()
	return rec.next.RoundTrip(req)
}

// TestAPIKeyIsTrimmedBeforeTheWire 钉住 newRest 里那次 TrimSpace 的落点。
//
// 服务端这一侧量不到：Go 的 textproto 读头时会替我们把首尾空白去掉，所以 httptest 收到的
// 永远是 "s3cret"，去掉 trim 的变异体照样绿。真正的风险在写侧——严格的网关/代理会把带空白的
// 头值当成非法框架拒掉，所以判据必须设在「交给 transport 的那一刻」。
func TestAPIKeyIsTrimmedBeforeTheWire(t *testing.T) {
	f := newFakeQdrant(t)
	r := newTestRest(t, f, "  s3cret\t")
	rec := &roundTripRecorder{next: r.client.Transport}
	r.client.Transport = rec
	mustT(t, "get", r.get(context.Background(), "/collections/kb1", nil))
	if rec.n != 1 {
		t.Fatalf("transport 收到 %d 次请求，期望 1", rec.n)
	}
	if got := rec.last.Get("api-key"); got != "s3cret" {
		t.Errorf("发出前 api-key = %q，期望首尾空白已去掉", got)
	}
}

func TestQueryPathAndTrailingSlash(t *testing.T) {
	f := newFakeQdrant(t)
	r := newTestRest(t, f, "")
	if got := r.base; strings.HasSuffix(got, "/") {
		t.Errorf("base 末尾留着斜杠：%q（拼出来的路径会有双斜杠）", got)
	}
	// 这里只验「查询串拼进路径后打到哪条调用键」，路径故意用一枚中性的 /probe：
	// 真正的写入口是 `PUT /collections/{name}/points`（真服务端上 POST 同一路径是按 id 读点），
	// 那一条的形状归 store_test.go 管，别在这格留下「POST /points 是写入」的错觉。
	mustT(t, "post", r.post(context.Background(), queryPath("/probe", map[string]string{"wait": "true"}), map[string]any{}, nil))
	if n := f.n("POST /probe?wait=true"); n != 1 {
		t.Errorf("带查询串的路径没打到位：%v", f.allCalls())
	}
	if got := queryPath("/points", nil); got != "/points" {
		t.Errorf("无参数时不该挂问号：%q", got)
	}
	// 参数多于一个时要稳定排序，否则「同一请求两种拼法」会让任何按路径的判据都在飘。
	got := queryPath("/p", map[string]string{"wait": "true", "exact": "false"})
	if got != "/p?exact=false&wait=true" {
		t.Errorf("查询串排序 = %q，期望按 key 排", got)
	}
}

func TestNewRestRejectsBadBaseURL(t *testing.T) {
	// 每一行都同时钉「判据分支」与「正确形状」：地址写错的人看不见后者就不知道该改成什么，
	// 而这两条分支（parse 失败 / 协议头不对）在真实输入里都走得到——忘了 http:// 是最常见的那一种。
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"127.0.0.1:6333", []string{"无法解析", "http://127.0.0.1:6333"}},
		{"localhost:6333", []string{"缺协议头", "http://127.0.0.1:6333"}},
		{"http://", []string{"缺主机名"}},
		{"%", []string{"无法解析"}},
	} {
		_, err := newRest(c.in, "")
		if err == nil {
			t.Fatalf("newRest(%q) 期望报错", c.in)
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("newRest(%q) 的文案少了 %q：%v", c.in, w, err)
			}
		}
	}
	if r, err := newRest("  http://127.0.0.1:6333/  ", ""); err != nil || r.base != "http://127.0.0.1:6333" {
		t.Errorf("首尾空白与末尾斜杠没被收拾干净：base=%q err=%v", r.base, err)
	}
}

// ---- 代理绕行（本机 Qdrant 最怕被 transit 代理接走）----

func TestLoopbackBypassesEnvironmentProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")

	for _, u := range []string{
		"http://127.0.0.1:6333",
		"http://localhost:6333",
		"http://[::1]:6333",
		"http://10.1.2.3:6333",
		"http://192.168.1.9:6333",
		"http://169.254.1.1:6333",
		"http://qdrant.internal:6333",
	} {
		if proxyFuncFor(u) != nil {
			t.Errorf("%s 该强制直连，却仍走环境代理（症状：Qdrant 明明起着却连不上）", u)
		}
	}
	if proxyFuncFor("https://8.8.8.8:6333") == nil {
		t.Error("公网 IP 不该也直连：代理是某些机器上唯一出得去的路")
	}
	// 刻意留的行为，不是漏网：域名解析不成 IP 时按私有处理，所以公网**域名**也直连。
	// v1 只有本机 qdrant.exe，走不走代理用不着猜；哪天接云端实例，这一格会先红着提醒要重新判。
	if proxyFuncFor("https://cloud.qdrant.io:6333") != nil {
		t.Error("域名按现口径应直连；改了这条就要同时改 isPrivateOrLoopback 的保守分支")
	}
}

func TestIsPrivateOrLoopbackShapes(t *testing.T) {
	for _, c := range []struct {
		host string
		want bool
	}{
		{"localhost", true},
		{"::1", true},
		{"", true},
		{"127.0.0.1", true},
		{"127.5.6.7", true},
		{"[::1]", true},
		{"10.0.0.1", true},
		{"172.16.0.1", true},
		{"172.32.0.1", false},
		{"8.8.8.8", false},
		{"1.1.1.1", false},
		{"intranet.local", true},
		{"example.com", true}, // 域名解析不成 IP 时保守按私有：宁可直连，不可把本机流量丢给代理
	} {
		if got := isPrivateOrLoopback(c.host); got != c.want {
			t.Errorf("isPrivateOrLoopback(%q) = %v，期望 %v", c.host, got, c.want)
		}
	}
}

func TestHostOfStripsPortAndScheme(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"http://127.0.0.1:6333", "127.0.0.1:6333"},
		{"http://localhost:6333/", "localhost:6333"},
		{"127.0.0.1:6333", "127.0.0.1:6333"},
		{"http://[::1]:6333", "[::1]:6333"},
		{"", ""},
	} {
		if got := hostOf(c.in); got != c.want {
			t.Errorf("hostOf(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// ---- 错误文案的长度闸门 ----

func TestSnippetCapsLongBodies(t *testing.T) {
	short := snippet([]byte("  很短  "))
	if short != "很短" {
		t.Errorf("短正文没去首尾空白：%q", short)
	}
	long := snippet([]byte(strings.Repeat("x", 401)))
	if !strings.HasSuffix(long, "…") || len([]rune(long)) != 401 {
		t.Errorf("超长正文没截断：%d 个 rune，结尾 %q（期望 400 字符 + 省略号）", len([]rune(long)), long[len(long)-3:])
	}
	exact := snippet([]byte(strings.Repeat("y", 400)))
	if strings.HasSuffix(exact, "…") {
		t.Error("刚好 400 的正文不该被截")
	}
}
