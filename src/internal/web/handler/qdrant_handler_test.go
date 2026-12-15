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
	"io"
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

	detailCalls      int
	detailName       string
	detail           kb.CollectionDetail
	detailErr        error
	createCalls      int
	createName       string
	createDim        int
	createErr        error
	clearCalls       int
	clearName        string
	clearErr         error
	deletePointsGot  []string
	deletePointsOut  int
	deletePointsErr  error
	probeCalls       int
	probeBase        string
	probe            kb.ProbeReading
	scrollOffsetWant string

	scrollCalls      int
	scrollCollection string
	scrollPage       kb.PointPage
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

func (s *qdrantLocalStub) CollectionDetail(ctx context.Context, name string) (kb.CollectionDetail, error) {
	s.detailCalls++
	s.detailName = name
	s.lastCtx = ctx
	return s.detail, s.detailErr
}

func (s *qdrantLocalStub) CreateCollection(ctx context.Context, name string, dim int) (kb.LocalReading, error) {
	s.createCalls++
	s.createName, s.createDim = name, dim
	s.lastCtx = ctx
	return s.reading, s.createErr
}

func (s *qdrantLocalStub) ClearCollection(ctx context.Context, name string) (kb.LocalReading, error) {
	s.clearCalls++
	s.clearName = name
	s.lastCtx = ctx
	return s.reading, s.clearErr
}

func (s *qdrantLocalStub) DeletePoints(ctx context.Context, collection string, ids []string) (int, error) {
	s.deletePointsGot = ids
	s.lastCtx = ctx
	// 集合名不进字段：这一格要验的是「点名原样递进去」，而 collection 与 name 同值，
	// 多记一份只会让断言多一个可以写错的地方。
	return s.deletePointsOut, s.deletePointsErr
}

func (s *qdrantLocalStub) Probe(_ context.Context, baseURL string) kb.ProbeReading {
	s.probeCalls++
	s.probeBase = baseURL
	return s.probe
}

func (s *qdrantLocalStub) ScrollPoints(ctx context.Context, collection, _ string, _ int, offset string) (kb.PointPage, error) {
	s.scrollCalls++
	s.scrollCollection = collection
	s.scrollOffsetWant = offset
	s.lastCtx = ctx
	return s.scrollPage, s.scrollErr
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
	if method == http.MethodPost {
		return qdrantPost(t, router, path, "{}")
	}
	return qdrantDo(t, router, method, path, nil)
}

// qdrantPost 带请求体的那一路：清空/删点/建集合/探测六条出口读的都在体里，
// 拿 qdrantCall 那个固定 "{}" 进去只会一律撞上「集合名为空」，把状态码判据测成空转。
func qdrantPost(t *testing.T, router *services.Router, path, body string) (int, map[string]any, map[string]any) {
	t.Helper()
	return qdrantDo(t, router, http.MethodPost, path, strings.NewReader(body))
}

func qdrantDo(t *testing.T, router *services.Router, method, path string, body io.Reader) (int, map[string]any, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, path, body)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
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

// TestQdrantAutoStartRidesEveryReadingResponse 「启动时自动拉起」那一格（ai.kb.autoStart 的现值）
// 必须跟着**每一包读数**回来，且出处是配置而不是读数。
//
// 两半各挡一种静默失败：
//   - 只在 statusRoute 投的话，用户按下「停止」之后 qdrantInfo 被动作的回包整个换掉，那一格会退回
//     「—」——配置一个字没变，界面却像跟着按钮变了。七个出口逐个打一遍才拦得住「漏了某一个」；
//   - 值必须从 kb.Config 读。LocalReading 里压根没有这一格（这正是单一出处的形状），所以这里
//     只能换掉 handler 那个未导出的查找器来量「旋钮关掉」的样子：拿真装配去量会把 nil 接收者
//     那条路（未装配 ⇒ 出厂默认）和这条混成一团。
func TestQdrantAutoStartRidesEveryReadingResponse(t *testing.T) {
	// 每条出口的请求体都得真能走到产品码：清空要逐字确认、删点要带 id，否则量到的是 400 而不是回包。
	cases := []struct{ method, path, body string }{
		{http.MethodGet, "/api/ai/qdrant/status", ""},
		{http.MethodPost, "/api/ai/qdrant/start", "{}"},
		{http.MethodPost, "/api/ai/qdrant/stop", "{}"},
		{http.MethodPost, "/api/ai/qdrant/collection-delete", `{"name":"scratch_col"}`},
		{http.MethodPost, "/api/ai/qdrant/collection-create", `{"name":"new_col","dim":768}`},
		{http.MethodPost, "/api/ai/qdrant/collection-clear", `{"name":"mowen_kb","confirm":"mowen_kb"}`},
		{http.MethodPost, "/api/ai/qdrant/points-delete", `{"name":"mowen_kb","ids":["1","2"]}`},
	}
	for _, knob := range []bool{true, false} {
		stub := &qdrantLocalStub{reading: qdrantFullReading(), deletePointsOut: 2}
		h := NewQdrantHandlerWithLocal(func() qdrantLocalFace { return stub })
		h.autoStart = func() bool { return knob }
		router := services.NewRouter()
		h.Register(router)
		for _, c := range cases {
			var in io.Reader
			if c.body != "" {
				in = strings.NewReader(c.body)
			}
			code, env, data := qdrantDo(t, router, c.method, c.path, in)
			if code != http.StatusOK {
				t.Fatalf("%s %s 状态码 = %d，期望 200：%s", c.method, c.path, code, qdrantMessage(env))
			}
			got, ok := data["autoStart"]
			if !ok {
				t.Errorf("%s %s 的回包里没有 autoStart：这一格在那一次往返之后会退回「—」", c.method, c.path)
				continue
			}
			if got != knob {
				t.Errorf("%s %s 的 autoStart = %#v，期望 %#v（旋钮的值没透出来，界面上那句就是反话）", c.method, c.path, got, knob)
			}
		}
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
// （推不出 qdrant.exe 在哪儿）——行为用例只会照抄那句合理的话并全绿。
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

// qdrantFullDetail 一格都有值的详情：与 qdrantFullReading 同一条理由——键名判据要在
// 「值不是零值」的状态下量，否则 Put("distance", "") 与整格漏掉在断言里长得一样。
func qdrantFullDetail() kb.CollectionDetail {
	return kb.CollectionDetail{
		Name: "mowen_kb", Status: "green", PointsCount: 80, VectorSize: 768,
		Distance: "Cosine", SegmentsCount: 2, IndexedVectors: 80,
		OptimizerStatus: "unoptimized", OnDiskPayload: true,
		PayloadFields: []kb.PayloadField{
			{Key: "source_name", DataType: "keyword", Points: 3},
			{Key: "chunk_idx", DataType: "integer", Points: 80},
		},
		Active: true,
	}
}

// TestQdrantDetailProjectsEveryKey 详情回包逐键点名，含 payloadFields 那两行。
//
// 这一条与 readingJSON 那张 key 集合围栏无关（详情走的是 detailJSON，另一张表）：
// 钉的是「点进集合后那几格读数真的有人投」，漏一格的症状是界面画「—」，
// 而用户会以为库里那一项就是空的。
//
// 键数钉死成 10 且不含 name：集合名在查询串里、界面那一格用的是集合表点进来的那一份，
// 再投一格就是「没人读的键」——前端那张「投影键 ↔ 界面读到的键」双向围栏只数得出有人读的，
// 多出来的这一格它会一路绿。（2026-10-12 起「新建集合」允许手填名字，这条更不是理论。）
func TestQdrantDetailProjectsEveryKey(t *testing.T) {
	stub := &qdrantLocalStub{detail: qdrantFullDetail()}
	code, _, data := qdrantCall(t, qdrantRouter(stub), http.MethodGet,
		"/api/ai/qdrant/collection-detail?name=mowen_kb")
	if code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", code)
	}
	if stub.detailName != "mowen_kb" {
		t.Errorf("递进实现类的名字 = %q，期望 mowen_kb", stub.detailName)
	}
	for key, want := range map[string]any{
		"status": "green", "distance": "Cosine", "vectorSize": float64(768),
		"optimizerStatus": "unoptimized", "onDiskPayload": true, "active": true,
		"segmentsCount": float64(2), "indexedVectors": float64(80), "pointsCount": float64(80),
	} {
		if got := data[key]; got != want {
			t.Errorf("键 %s = %#v，期望 %#v", key, got, want)
		}
	}
	if _, ok := data["name"]; ok {
		t.Errorf("详情回包投了 name 这一格（%#v），期望不投——它没有读者", data["name"])
	}
	fields, _ := data["payloadFields"].([]any)
	if len(fields) != 2 {
		t.Fatalf("payloadFields 有 %d 行，期望 2：%#v", len(fields), data["payloadFields"])
	}
	row, _ := fields[0].(map[string]any)
	if row["key"] != "source_name" || row["dataType"] != "keyword" || row["points"] != float64(3) {
		t.Errorf("payloadFields[0] = %#v，期望三格都在", row)
	}
}

// TestQdrantDetailMissingNameAndRefusal 空名与「集合不存在」各回一句能显示的话。
//
// 空名那一发**一次都不许递进实现类**：名字要拼进 REST 路径，放过去就是拿一个空串去撞服务端。
// 不存在那一句必须原样递出来：实现类写的是「可能刚被删掉，回上一页点刷新」，
// 翻成一句笼统的「读集合详情失败」就等于用户对着一个已经消失的集合反复刷新。
func TestQdrantDetailMissingNameAndRefusal(t *testing.T) {
	stub := &qdrantLocalStub{detailErr: kb.Refusal("向量库里没有集合 ghost——可能刚被删掉")}
	code, env, _ := qdrantCall(t, qdrantRouter(stub), http.MethodGet, "/api/ai/qdrant/collection-detail?name=ghost")
	if code != http.StatusBadRequest {
		t.Fatalf("实现类的拒绝应回 400，实得 %d（%s）", code, qdrantMessage(env))
	}
	if msg := qdrantMessage(env); !strings.Contains(msg, "可能刚被删掉") {
		t.Errorf("那句原话没递到界面：%s", msg)
	}

	other := &qdrantLocalStub{}
	code2, _, _ := qdrantCall(t, qdrantRouter(other), http.MethodGet, "/api/ai/qdrant/collection-detail")
	if code2 != http.StatusBadRequest {
		t.Errorf("空名 = %d，期望 400", code2)
	}
	if other.detailCalls != 0 {
		t.Errorf("空名却把请求递进了实现类 %d 次，期望 0（那道闸在前，一次都不该发）", other.detailCalls)
	}
}

// TestQdrantCreatePassesNameAndDimAndMapsRefusal 建集合的两格输入都得原样递下去，
// 而实现类三道闸里的任何一道都要以 400 + 原话收场。
//
// 「与在用集合同名」那道闸最容易写错形状：它由实现类报，handler 只认 kb.Refusal。
// 早前这里是按错误原文的子串认的，改个标点就会让 400 静默变 500、而单测塞的假错误照抄子串一路绿。
func TestQdrantCreatePassesNameAndDimAndMapsRefusal(t *testing.T) {
	stub := &qdrantLocalStub{reading: qdrantFullReading()}
	code, _, data := qdrantPost(t, qdrantRouter(stub), "/api/ai/qdrant/collection-create",
		`{"name":"scratch_col","dim":768}`)
	if code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", code)
	}
	if stub.createName != "scratch_col" || stub.createDim != 768 {
		t.Errorf("递进实现类的参数 = (%q, %d)，期望 (scratch_col, 768)", stub.createName, stub.createDim)
	}
	// 回包是动作之后的读数：新集合要立刻出现在表里，面板不必再 GET 一次
	if cols, _ := data["collections"].([]any); len(cols) != 2 {
		t.Errorf("建完的回包 collections 有 %d 行，期望 2（动作之后那份读数的行数）", len(cols))
	}

	for _, refused := range []error{
		kb.Refusal("向量库集合名含非法字符: \"a/b\"（只能用字母、数字、下划线与短横）"),
		kb.Refusal("向量维度必须是正整数（收到 0）"),
		kb.Refusal("集合 mowen_kb 是知识库当前在用的那一个，不能用建集合去撞它"),
	} {
		s := &qdrantLocalStub{createErr: refused}
		c, env, _ := qdrantPost(t, qdrantRouter(s), "/api/ai/qdrant/collection-create",
			`{"name":"mowen_kb","dim":768}`)
		if c != http.StatusBadRequest {
			t.Errorf("拒绝 %q 回 %d，期望 400", refused, c)
		}
		if msg := qdrantMessage(env); msg != refused.Error() {
			t.Errorf("拒绝的原话没逐字递出来：%q vs %q", msg, refused.Error())
		}
	}
}

// TestQdrantClearIsGatedByTypedInConfirm 清空那一道输入闸：名字对不上时**一次请求都不发**。
//
// 这一格是整个 handler 里唯一由 HTTP 层自己设的闸（其余判据都在实现类），理由是它是
// 「界面确认够不够」而不是「这个动作安不安全」——ClearCollection 将来被命令行出口调用时，
// 那里没有输入框，不该被这道闸挡住。所以它必须被测成「挡住了」而不是「实现类报了错」。
func TestQdrantClearIsGatedByTypedInConfirm(t *testing.T) {
	for _, body := range []string{
		`{"name":"mowen_kb"}`,
		`{"name":"mowen_kb","confirm":"mowen"}`,
		`{"name":"mowen_kb","confirm":"  "}`,
	} {
		stub := &qdrantLocalStub{reading: qdrantFullReading()}
		code, env, _ := qdrantPost(t, qdrantRouter(stub), "/api/ai/qdrant/collection-clear", body)
		if code != http.StatusBadRequest {
			t.Errorf("体 %s 回 %d，期望 400（未确认的清空绝不发出去）", body, code)
		}
		if stub.clearCalls != 0 {
			t.Errorf("体 %s 却把清空递进了实现类 %d 次，期望 0", body, stub.clearCalls)
		}
		if msg := qdrantMessage(env); !strings.Contains(msg, "逐字打一遍") {
			t.Errorf("400 那句话没告诉用户怎么才放行：%s", msg)
		}
	}
	// 逐字打对了才真动手，并回动作之后的读数
	stub := &qdrantLocalStub{reading: qdrantFullReading()}
	code, _, data := qdrantPost(t, qdrantRouter(stub), "/api/ai/qdrant/collection-clear",
		`{"name":"mowen_kb","confirm":"mowen_kb"}`)
	if code != http.StatusOK {
		t.Fatalf("已确认的清空回 %d，期望 200", code)
	}
	if stub.clearCalls != 1 || stub.clearName != "mowen_kb" {
		t.Errorf("清空递进去的形状 = (%d, %q)，期望 (1, mowen_kb)", stub.clearCalls, stub.clearName)
	}
	if _, ok := data["collections"]; !ok {
		t.Error("清空完的回包没有 collections 那一列（点数得靠它落地）")
	}
}

// TestQdrantDeletePointsCountsNamedNotSettled 删点回包里的 deleted 是**点名条数**。
//
// 这一格必须单独钉：Qdrant 的 delete 回包结构上没有「真删了几条」，实现类只能报点名的数。
// 测试若不锁住这个语义，将来有人把它当服务端落点数来用（界面那句就得从「已按点名删除」改成
// 「已删除」），而那是个没人能看出错的假话。
func TestQdrantDeletePointsCountsNamedNotSettled(t *testing.T) {
	stub := &qdrantLocalStub{reading: qdrantFullReading(), deletePointsOut: 2}
	code, _, data := qdrantPost(t, qdrantRouter(stub), "/api/ai/qdrant/points-delete",
		`{"name":"mowen_kb","ids":["a-1","b-2","c-3"]}`)
	if code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", code)
	}
	if len(stub.deletePointsGot) != 3 || stub.deletePointsGot[0] != "a-1" {
		t.Errorf("递给实现类的 ids = %#v，期望逐字三枚", stub.deletePointsGot)
	}
	if data["deleted"] != float64(2) {
		t.Errorf("deleted = %#v，期望 2（实现类报的那个数，不是 ids 的长度）", data["deleted"])
	}
	// 删完带整包读数：面板一次往返就把点数改掉，不必再 GET 一次
	if _, ok := data["collections"]; !ok {
		t.Error("删点的回包没有整包读数")
	}
}

// TestQdrantDeletePointsEmptyIsRefused 空 ids / 空名各回一句 400，且不发那一发写请求。
//
// 「空 ids 也报成功」是这一族最典型的假绿：回包 200 + deleted=0，界面一句「已删除 0 条」，
// 用户以为清掉了。判据住实现类，handler 只保证它被翻成 400 而不是 500。
func TestQdrantDeletePointsEmptyIsRefused(t *testing.T) {
	stub := &qdrantLocalStub{deletePointsErr: kb.Refusal("没有点名任何向量条，不发起删除")}
	code, env, _ := qdrantPost(t, qdrantRouter(stub), "/api/ai/qdrant/points-delete",
		`{"name":"mowen_kb","ids":[]}`)
	if code != http.StatusBadRequest {
		t.Fatalf("空 ids 回 %d，期望 400（%s）", code, qdrantMessage(env))
	}
	if stub.statusCalls != 0 {
		t.Errorf("删点失败之后还是去读了状态 %d 次，期望 0（拒绝时不该再补一发）", stub.statusCalls)
	}
	other := &qdrantLocalStub{}
	c2, _, _ := qdrantPost(t, qdrantRouter(other), "/api/ai/qdrant/points-delete", `{"name":"","ids":["x"]}`)
	if c2 != http.StatusBadRequest {
		t.Errorf("空集合名回 %d，期望 400", c2)
	}
	if len(other.deletePointsGot) != 0 {
		t.Errorf("空名却把删点递进去了：%#v", other.deletePointsGot)
	}
}

// TestQdrantProbeFourKeysAndNoWrite 探测出口只回四格、地址原样递进去，且「不通」也回 200。
//
// 「不通」是这一条的正常产出，不是错误：把它做成 500 会让前端走进 catch，
// 用户看到的是「请求失败」而不是「这个地址连不上，因为……」。
func TestQdrantProbeFourKeysAndNoWrite(t *testing.T) {
	stub := &qdrantLocalStub{probe: kb.ProbeReading{
		BaseURL: "http://127.0.0.1:6333", Reachable: true, Version: "1.19.2",
	}}
	code, _, data := qdrantPost(t, qdrantRouter(stub), "/api/ai/qdrant/probe",
		`{"baseUrl":"  http://127.0.0.1:6333  "}`)
	if code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", code)
	}
	if stub.probeBase != "http://127.0.0.1:6333" {
		t.Errorf("递给实现类的地址 = %q，期望已去首尾空格", stub.probeBase)
	}
	if len(data) != 4 {
		t.Errorf("探测回包有 %d 个键，期望恰好 4（多一格就是往那份只读的面上加了第二个读数）：%v", len(data), data)
	}
	for _, k := range []string{"baseUrl", "reachable", "version", "reason"} {
		if _, ok := data[k]; !ok {
			t.Errorf("回包缺键 %s", k)
		}
	}
	if data["reachable"] != true || data["version"] != "1.19.2" {
		t.Errorf("通的那一回 reachable/version = %#v / %#v", data["reachable"], data["version"])
	}
	// 不通：200 + reachable=false + 那句人话，且它住在 data 里而不是 message（信封那格会盖掉整包）
	off := &qdrantLocalStub{probe: kb.ProbeReading{BaseURL: "http://127.0.0.1:7000", Reason: "连不上向量库"}}
	c2, _, d2 := qdrantPost(t, qdrantRouter(off), "/api/ai/qdrant/probe", `{"baseUrl":"http://127.0.0.1:7000"}`)
	if c2 != http.StatusOK || d2["reachable"] != false || d2["reason"] != "连不上向量库" {
		t.Errorf("不通时回 %d / %#v，期望 200 + reachable=false + 那句原因", c2, d2)
	}
	// 地址空着：400 一句实话，一次都不探
	empty := &qdrantLocalStub{}
	c3, _, _ := qdrantPost(t, qdrantRouter(empty), "/api/ai/qdrant/probe", `{"baseUrl":"   "}`)
	if c3 != http.StatusBadRequest {
		t.Errorf("空地址回 %d，期望 400", c3)
	}
	if empty.probeCalls != 0 {
		t.Errorf("空地址却探了 %d 次，期望 0", empty.probeCalls)
	}
}

// TestQdrantCollectionPointsPagingCursor 翻页的三格计数与游标必须逐格出现在回包里。
//
// nextOffset 是「扫过的最后那一个点」而不是「下一页第一条」，这个语义前端无法自己推；
// 而 truncated 缺席时，界面那句「本页 20 条」会在库里其实有更多条时变成一句错话。
func TestQdrantCollectionPointsPagingCursor(t *testing.T) {
	stub := &qdrantLocalStub{scrollPage: kb.PointPage{
		Samples: []kb.PointSample{
			{ID: "p-1", SourceName: "a.md", ChunkIdx: 0, Text: "第一块", PayloadJSON: `{"source_name":"a.md"}`},
		},
		NextOffset: "p-1", Scanned: 37, Truncated: true,
	}}
	code, _, data := qdrantCall(t, qdrantRouter(stub), http.MethodGet,
		"/api/ai/qdrant/collection-points?name=mowen_kb&limit=20&offset=p-0")
	if code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", code)
	}
	if stub.scrollOffsetWant != "p-0" {
		t.Errorf("递给实现类的游标 = %q，期望 p-0（不许由前端按页码自己算）", stub.scrollOffsetWant)
	}
	if data["nextOffset"] != "p-1" || data["scanned"] != float64(37) || data["truncated"] != true {
		t.Errorf("三格计数 = %v / %v / %v，期望 p-1 / 37 / true",
			data["nextOffset"], data["scanned"], data["truncated"])
	}
	rows, _ := data["samples"].([]any)
	if len(rows) != 1 {
		t.Fatalf("samples 有 %d 行，期望 1", len(rows))
	}
	row, _ := rows[0].(map[string]any)
	if row["payloadJson"] != `{"source_name":"a.md"}` {
		t.Errorf("samples[0].payloadJson = %#v，期望原样那段 JSON（外来的集合只有这一格是实话）", row["payloadJson"])
	}
	// 翻到库尾：游标空串也要照投，前端靠它决定「下一页」画成灰的
	tail := &qdrantLocalStub{scrollPage: kb.PointPage{}}
	ct, tenv, d2 := qdrantCall(t, qdrantRouter(tail), http.MethodGet, "/api/ai/qdrant/collection-points?name=mowen_kb")
	if ct != http.StatusOK {
		t.Fatalf("库尾那一发回 %d（%v），期望 200", ct, tenv)
	}
	if v, ok := d2["nextOffset"]; !ok || v != "" {
		t.Errorf("库尾的 nextOffset = %#v（在场=%v），期望空串在场", v, ok)
	}
	if arr, ok := d2["samples"].([]any); !ok || len(arr) != 0 {
		t.Errorf("空页时 samples = %#v，期望空数组在场（前端 .length 会炸）", d2["samples"])
	}
}

// TestQdrantNewVerbsPassRequestContext 五新增动词都得把请求那只 ctx 递到实现类。
//
// Probe 不在表里：它的替身签名根本不接 ctx（那一条最长就是 requestTimeout 一发 HTTP），
// 拿它凑数只会让断言测到一处没人读的字段。
func TestQdrantNewVerbsPassRequestContext(t *testing.T) {
	cases := []struct {
		name, path, body string
	}{
		{"collection-detail", "/api/ai/qdrant/collection-detail?name=mowen_kb", ""},
		{"collection-points", "/api/ai/qdrant/collection-points?name=mowen_kb", ""},
		{"collection-create", "/api/ai/qdrant/collection-create", `{"name":"x","dim":4}`},
		{"collection-clear", "/api/ai/qdrant/collection-clear", `{"name":"x","confirm":"x"}`},
		{"points-delete", "/api/ai/qdrant/points-delete", `{"name":"x","ids":["1"]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stub := &qdrantLocalStub{reading: qdrantFullReading()}
			var code int
			if c.body == "" {
				code, _, _ = qdrantCall(t, qdrantRouter(stub), http.MethodGet, c.path)
			} else {
				code, _, _ = qdrantPost(t, qdrantRouter(stub), c.path, c.body)
			}
			if code != http.StatusOK {
				t.Fatalf("状态码 = %d，期望 200（%s）", code, c.body)
			}
			if got, _ := stub.lastCtx.Value(qdrantProbeKey{}).(string); got != "probe" {
				t.Fatalf("%s 拿到的 ctx 里没有请求上那枚哨兵 —— 递的多半是 context.Background()", c.name)
			}
		})
	}
}

// TestQdrantFailIsThreeWayAndTyped 三档状态码只认错误类型，一处也不认错误原文的字样。
//
// 这条是那段子串判据退场的验收单：以前删集合按「不能删除」这四个字认 400，
// 实现类把文案改成「删不得」就会让 400 静默变 500、而单测里的假错误照抄子串全绿。
// 现在三种错误各给一档，字样换成任何别的也必须照样分档。
func TestQdrantFailIsThreeWayAndTyped(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{kb.Refusal("集合 X 是知识库当前在用的，删不得"), "QD_REFUSED"},
		{kb.Unavailable("%s", "本机没有 qdrant.exe"), "QDRANT_UNAVAILABLE"},
		{errQdrantBoom, "QDRANT_FAILED"},
	} {
		stub := &qdrantLocalStub{deleteCollectionErr: c.err}
		_, env, _ := qdrantPost(t, qdrantRouter(stub), "/api/ai/qdrant/collection-delete", `{"name":"mowen_kb"}`)
		if env["code"] != c.code {
			t.Errorf("错误 %v 翻成 code=%#v，期望 %s", c.err, env["code"], c.code)
		}
		if c.code == "QD_REFUSED" {
			// 拒绝那句必须逐字出来，不套 prefix：那本来就是给人看的话，再包一层就成了两句
			if qdrantMessage(env) != c.err.Error() {
				t.Errorf("拒绝那句 = %q，期望原话 %q", qdrantMessage(env), c.err.Error())
			}
		}
	}
}
