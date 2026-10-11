package handler

// 本机向量库进程管理面（Qdrant 管理）的行为用例。
//
// 三枚端点全部用窄接口替身，不起真进程、不碰真端口：这一族要验的是 HTTP 语义
//（状态码映射、回包键名、以及面板那枚「停止」走的是 StopAny 而不是退出路径的 Stop），
// 而真起一个 86MB 的 qdrant.exe 只会把这格变成「看这台机器今天顺不顺」。
// 判「该不该停、能不能代停」的判据本身住在实现类里，它的用例在 kb/qdrant/local_test.go。
//
// 一条贯穿的判据：**没走到产品码的格子必须被数出来**（下面的 *Calls），
// 否则「失败是因为实现类拒绝、还是因为根本没递进去」在断言里分不开。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/kb"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// qdrantProbeKey 往请求上下文里塞一枚哨兵：三枚端点都必须把**请求那只 ctx** 递下去。
//
// 只判「非空 + 未取消」抓不到 context.Background()，而 Start 那条最要命：拉起与等就绪
// 加起来最长 20 秒，用户关掉面板/刷新页面时那只 ctx 会取消，实现类靠它中途收手。
type qdrantProbeKey struct{}

// qdrantLocalStub kb.Local 的替身：读数与错误都由格子自己设定，动作只记次数。
type qdrantLocalStub struct {
	reading kb.LocalReading
	err     error

	ownedPID  int
	ownedFlag bool

	statusCalls  int
	startCalls   int
	stopCalls    int
	stopAnyCalls int
	ownedCalls   int

	deleteCollectionCalls int
	deleteCollectionName  string
	deleteCollectionErr   error

	scrollCalls      int
	scrollCollection string
	scrollSamples    []kb.PointSample
	scrollErr        error

	lastCtx context.Context
}

func (s *qdrantLocalStub) Status(ctx context.Context) (kb.LocalReading, error) {
	s.statusCalls++
	s.lastCtx = ctx
	return s.reading, s.err
}

func (s *qdrantLocalStub) Owned() (int, bool) {
	s.ownedCalls++
	return s.ownedPID, s.ownedFlag
}

func (s *qdrantLocalStub) Start(ctx context.Context) (kb.LocalReading, error) {
	s.startCalls++
	s.lastCtx = ctx
	return s.reading, s.err
}

func (s *qdrantLocalStub) Stop(ctx context.Context) (kb.LocalReading, error) {
	s.stopCalls++
	s.lastCtx = ctx
	return s.reading, s.err
}

func (s *qdrantLocalStub) StopAny(ctx context.Context) (kb.LocalReading, error) {
	s.stopAnyCalls++
	s.lastCtx = ctx
	return s.reading, s.err
}

func (s *qdrantLocalStub) DeleteCollection(ctx context.Context, name string) (kb.LocalReading, error) {
	s.deleteCollectionCalls++
	s.deleteCollectionName = name
	s.lastCtx = ctx
	return s.reading, s.deleteCollectionErr
}

func (s *qdrantLocalStub) ScrollPoints(ctx context.Context, collection, q string, limit int) ([]kb.PointSample, error) {
	s.scrollCalls++
	s.scrollCollection = collection
	s.lastCtx = ctx
	return s.scrollSamples, s.scrollErr
}

var _ qdrantLocalFace = (*qdrantLocalStub)(nil)

func qdrantRouter(stub qdrantLocalFace) *services.Router {
	router := services.NewRouter()
	NewQdrantHandlerWithLocal(func() qdrantLocalFace { return stub }).Register(router)
	return router
}

// qdrantCall 打一次路由并拆信封；GET 不带体，POST 带一个空 JSON 体（两个动词都收）。
func qdrantCall(t *testing.T, router *services.Router, method, path string) (int, map[string]any, map[string]any) {
	t.Helper()
	var r *http.Request
	if method == http.MethodPost {
		r = httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r = r.WithContext(context.WithValue(r.Context(), qdrantProbeKey{}, "probe"))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	var env map[string]any
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s %s 响应不是合法 JSON code=%d body=%s：%v", method, path, w.Code, w.Body.String(), err)
		}
	}
	data, _ := env["data"].(map[string]any)
	return w.Code, env, data
}

func qdrantMessage(env map[string]any) string {
	s, _ := env["message"].(string)
	return s
}

// qdrantFullReading 一份每格都有值的读数：键名判据要在「值不是零值」的状态下量，
// 否则 Put("pid", 0) 与整格漏掉在断言里长得一样。
func qdrantFullReading() kb.LocalReading {
	return kb.LocalReading{
		BaseURL:     "http://127.0.0.1:6333",
		ExePath:     `D:\root\.mowen\qdrant\qdrant.exe`,
		ExePresent:  true,
		Reachable:   true,
		Version:     "1.19.2",
		Owned:       true,
		Pid:         4321,
		StartedAtMs: 1730000000000,
		Collections: []kb.CollectionInfo{
			{Name: "mowen_kb", Status: "green", PointsCount: 812, VectorSize: 768, Active: true},
			{Name: "scratch_col", Status: "yellow", PointsCount: 0, VectorSize: 0, Active: false},
		},
	}
}

// TestQdrantStatusProjectsEveryKey GET 的回包必须把整份读数逐键搬过去。
//
// 这条看着像「只是把字段列一遍」，但它钉的是前端那串裸字符串取值与投影表之间的唯一契约：
// 少 Put 一个键不会编译报错、不会测试红，只会在面板上安静地留一个空栏。
func TestQdrantStatusProjectsEveryKey(t *testing.T) {
	stub := &qdrantLocalStub{reading: qdrantFullReading()}
	code, _, data := qdrantCall(t, qdrantRouter(stub), http.MethodGet, "/api/ai/qdrant/status")
	if code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", code)
	}
	for key, want := range map[string]any{
		"baseUrl": "http://127.0.0.1:6333",
		"exePath": `D:\root\.mowen\qdrant\qdrant.exe`,
		"version": "1.19.2",
		"pid":     float64(4321),
	} {
		if got := data[key]; got != want {
			t.Errorf("键 %s = %#v，期望 %#v", key, got, want)
		}
	}
	for _, key := range []string{"baseUrl", "exePath", "exePresent", "reachable", "reason",
		"version", "owned", "pid", "startedAtMs", "exitReason", "collections"} {
		if _, ok := data[key]; !ok {
			t.Errorf("回包里没有键 %s —— 面板那侧会安静地留一格空", key)
		}
	}
	// 布尔与时间戳都得是真值，不是「缺席时的零值」
	if data["exePresent"] != true || data["reachable"] != true || data["owned"] != true {
		t.Errorf("三枚旗子 = %v/%v/%v，期望全 true", data["exePresent"], data["reachable"], data["owned"])
	}
	if data["startedAtMs"] != float64(1730000000000) {
		t.Errorf("startedAtMs = %#v，期望 1730000000000", data["startedAtMs"])
	}
	cols, _ := data["collections"].([]any)
	if len(cols) != 2 {
		t.Fatalf("collections 有 %d 行，期望 2：%#v", len(cols), data["collections"])
	}
	first, _ := cols[0].(map[string]any)
	for key, want := range map[string]any{"name": "mowen_kb", "status": "green",
		"pointsCount": float64(812), "vectorSize": float64(768), "active": true} {
		if got := first[key]; got != want {
			t.Errorf("collections[0] 的键 %s = %#v，期望 %#v", key, got, want)
		}
	}
	if stub.statusCalls != 1 {
		t.Errorf("Status 被调了 %d 次，期望 1 次", stub.statusCalls)
	}
}

// TestQdrantEveryVerbPassesRequestContext 三条端点都得把请求那只 ctx 递到实现类。
func TestQdrantEveryVerbPassesRequestContext(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		ours   bool
	}{
		{"status", http.MethodGet, "/api/ai/qdrant/status", true},
		{"start", http.MethodPost, "/api/ai/qdrant/start", true},
		{"stop", http.MethodPost, "/api/ai/qdrant/stop", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stub := &qdrantLocalStub{reading: qdrantFullReading(), ownedFlag: c.ours}
			code, _, _ := qdrantCall(t, qdrantRouter(stub), c.method, c.path)
			if code != http.StatusOK {
				t.Fatalf("状态码 = %d，期望 200", code)
			}
			if got, _ := stub.lastCtx.Value(qdrantProbeKey{}).(string); got != "probe" {
				t.Fatalf("%s 拿到的 ctx 里没有请求上那枚哨兵 —— 递的多半是 context.Background()", c.name)
			}
		})
	}
}

// TestQdrantStartFailureMapsToVisibleCode 起不来必须分类：环境没就位是 400（用户换得起），
// 其余才是 500。两类混成一个码，用户就只能来问人。
func TestQdrantStartFailureMapsToVisibleCode(t *testing.T) {
	stub := &qdrantLocalStub{}
	stub.err = kb.Unavailable("%s", "本二进制是纯 Go 构建，没编进向量库实现类")
	code, env, _ := qdrantCall(t, qdrantRouter(stub), http.MethodPost, "/api/ai/qdrant/start")
	if code != http.StatusBadRequest {
		t.Fatalf("不可用应回 400，实得 %d（%s）", code, qdrantMessage(env))
	}
	if msg := qdrantMessage(env); !strings.Contains(msg, "纯 Go 构建") {
		t.Errorf("400 那句话里没带上原因，只回：%s", msg)
	}

	stub2 := &qdrantLocalStub{}
	stub2.err = errQdrantBoom
	code2, env2, _ := qdrantCall(t, qdrantRouter(stub2), http.MethodPost, "/api/ai/qdrant/start")
	if code2 != http.StatusInternalServerError {
		t.Fatalf("普通错误应回 500，实得 %d（%s）", code2, qdrantMessage(env2))
	}
}

// errQdrantBoom 一枚「不是不可用」的错误，用来对照上面那条分类的另一半。
var errQdrantBoom = &qdrantBoomError{}

type qdrantBoomError struct{}

func (e *qdrantBoomError) Error() string { return "拉起本机程序失败：exit status 3" }

// TestQdrantStopDelegatesEvenWhenNotOurs 2026-10-11 用户裁定「停止按下去就要真的停」之后，
// handler 不再按 Owned 先挡一道 409：代不停代、该不该动手的判据整体住在实现类 StopAny 里
// （netstat 反查 + tasklist 认映像名，是 Qdrant 才杀）。handler 这一格只验两件事：
// 不属于自己的也照样把请求递进 StopAny，实现类那句拒绝原话能一路递到面板。
func TestQdrantStopDelegatesEvenWhenNotOurs(t *testing.T) {
	stub := &qdrantLocalStub{reading: qdrantFullReading(), ownedFlag: false, ownedPID: 0}
	stub.err = errors.New("127.0.0.1:6333 上应答的是 chrome.exe（PID 99），不是 Qdrant——不代停")
	code, env, _ := qdrantCall(t, qdrantRouter(stub), http.MethodPost, "/api/ai/qdrant/stop")
	if code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d，期望 500（拒绝也是实现类的错，handler 不再自设 409）", code)
	}
	if stub.stopAnyCalls != 1 {
		t.Fatalf("StopAny 被调了 %d 次，期望 1 次（不是自己的也必须递进去，判据在实现类）", stub.stopAnyCalls)
	}
	if stub.stopCalls != 0 {
		t.Errorf("退出路径那个 Stop 被调了 %d 次，期望 0（面板动词是 StopAny，两条纪律不混）", stub.stopCalls)
	}
	if msg := qdrantMessage(env); !strings.Contains(msg, "不代停") {
		t.Errorf("错误原话没递到面板，只回：%s", msg)
	}
}

// TestQdrantStopProjectsPostActionReading 停完直接回动作之后的读数，
// 面板一次往返就能把自己画对（不再补一次 GET，那一次会读到中间态）。
func TestQdrantStopProjectsPostActionReading(t *testing.T) {
	after := qdrantFullReading()
	after.Reachable = false
	after.Reason = "本机程序已不在应答"
	after.Owned = false
	after.Pid = 0
	after.Collections = nil
	stub := &qdrantLocalStub{reading: after, ownedFlag: true, ownedPID: 4321}
	code, _, data := qdrantCall(t, qdrantRouter(stub), http.MethodPost, "/api/ai/qdrant/stop")
	if code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", code)
	}
	if stub.stopAnyCalls != 1 {
		t.Fatalf("StopAny 被调了 %d 次，期望 1 次", stub.stopAnyCalls)
	}
	if stub.stopCalls != 0 {
		t.Errorf("退出路径那个 Stop 被调了 %d 次，期望 0（面板动词是 StopAny）", stub.stopCalls)
	}
	if data["reachable"] != false || data["owned"] != false {
		t.Errorf("停完旗子没落地：reachable=%#v owned=%#v", data["reachable"], data["owned"])
	}
	if data["reason"] != "本机程序已不在应答" {
		t.Errorf("停完没把原因带回来：%#v", data["reason"])
	}
	// 停完没有集合可读：这一格必须是空数组而不是 nil 缺席，否则前端 cols.length 会炸
	if cols, ok := data["collections"].([]any); !ok || len(cols) != 0 {
		t.Errorf("停完的 collections = %#v，期望空数组", data["collections"])
	}
}

// TestQdrantStatusWithoutAssemblyExplainsInsteadOfPanicking 知识域没装配时（config 没覆盖
// 知识域键、或装配根本没跑）这条路由要回一句能显示的话，而不是 panic 成 500 堆栈。
//
// 走的是真生产闭包（NewQdrantHandler），不是替身：要验的正是「kb.Shared() 是 nil 时这条路」。
func TestQdrantStatusWithoutAssemblyExplainsInsteadOfPanicking(t *testing.T) {
	prev := kb.Shared()
	kb.SetShared(nil)
	defer kb.SetShared(prev)

	router := services.NewRouter()
	NewQdrantHandler().Register(router)
	code, env, data := qdrantCall(t, router, http.MethodGet, "/api/ai/qdrant/status")
	if code != http.StatusOK {
		t.Fatalf("未装配时状态码 = %d，期望 200（那句话是给界面看的，不是给日志的）：%s", code, qdrantMessage(env))
	}
	if data == nil {
		t.Fatalf("未装配时回包没有 data：%s", qdrantMessage(env))
	}
	if data["reachable"] != false {
		t.Errorf("未装配却报 reachable=%#v", data["reachable"])
	}
	if reason, _ := data["reason"].(string); !strings.Contains(reason, "未装配") {
		t.Errorf("未装配时那句 reason = %q，要含「未装配」——面板直接照抄这句话", reason)
	}
}

// TestQdrantRoutesRegisteredInProductionFactory 装配点那一行必须真在 factory.go 里。
//
// 与 TestRouteTableSync 不重复：那条用的是测试自己拼的 nil 装配。于是「factory.go 里这行 Register
// 被删掉」在盘上的症状是菜单点开了却三枚端点全 404，而全部账面照绿。
func TestQdrantRoutesRegisteredInProductionFactory(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "factory.go"))
	if err != nil {
		t.Fatalf("读装配点失败：%v", err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	want := "\thandler.NewQdrantHandler().Register(router)\n"
	if n := strings.Count(src, want); n != 1 {
		t.Fatalf("装配点里那句向量库注册命中 %d 次（要恰好 1 次）：%s", n, want)
	}
}

// TestQdrantDataRootWiredInAssembly kbConf.DataRoot 必须真在 app 的装配里递上。
//
// 为什么静态判：数据根没递时实现类退化成「未装配」解释器，而它说的是**一句合理的话**
//（推不出 qdrant.exe 在哪儿）——行为用例只会照抄那句合理的话并全绿。
// 唯一能抓住「漏递」的就是直接扫装配点。
func TestQdrantDataRootWiredInAssembly(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "app", "impl.go"))
	if err != nil {
		t.Fatalf("读装配点失败：%v", err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	if n := strings.Count(src, "\tkbConf.DataRoot = config.RootDir()\n"); n != 1 {
		t.Fatalf("装配点里那句 DataRoot 递接命中 %d 次（要恰好 1 次）", n)
	}
	// 递接必须排在 NewService 之前：排后面等于把一份没接数据根的配置递进服务里
	i := strings.Index(src, "kbConf.DataRoot = config.RootDir()")
	j := strings.Index(src, "kbSvc = kb.NewService(kbConf")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("DataRoot 那一句（%d）没排在 kb.NewService（%d）之前——知识域配置会被当成没接数据根去构造", i, j)
	}
}
