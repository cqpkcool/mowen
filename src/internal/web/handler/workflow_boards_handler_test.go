package handler

// 招聘源清单三条出口的判据（第 15 轮 C 段）。
//
// 这一族与档案那三条同一种坏法，所以钉的四件事也同形：
//   - 「文件在、读不出来」不许说成「没配」（404 / configured:false 会把用户推向覆盖那份原文）；
//   - 一次坏行不许把整批存下去（存下去下一轮就读成「没配招聘源」，正是这一轮要结束的形状）；
//   - 坏行要照原样画得出来（看不见就没法改）；
//   - 试抓走不通时把站点自己的话原样上交，换成「失败」两个字等于让用户对着猜不出形状的表单。
//
// 真抓取不在这一层：这里用 fakeBoardSvc 把三条出口的契约钉死，
// 真的敲一块看板那一条住在 applypilot 包（boards_source_test.go 的 ProbeBoard 那一条）。

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// fakeBoardSvc 招聘源服务桩：三支的返回值由字段给定，并记下最后一次保存与试抓收到的输入。
type fakeBoardSvc struct {
	specs   []applypilot.BoardSpec
	cause   string
	saved   []applypilot.BoardSpec
	saveErr error
	probeN  int
	probeEr error
	gotSpec applypilot.BoardSpec
	calls   int
}

func (f *fakeBoardSvc) Load() ([]applypilot.BoardSpec, string) { return f.specs, f.cause }

func (f *fakeBoardSvc) Save(s []applypilot.BoardSpec) error { f.saved = s; return f.saveErr }

func (f *fakeBoardSvc) Probe(_ context.Context, s applypilot.BoardSpec) (int, error) {
	f.calls++
	f.gotSpec = s
	return f.probeN, f.probeEr
}

// wfBoardServer 只装招聘源这一族（store/scheduler/ap/cand 全给 nil）：
// nil store 顺带证明「boards 字面段赢过 /:id 通配」——被吃掉的话代码会是 WORKFLOW_NOT_READY。
func wfBoardServer(t *testing.T, bs BoardService) *httptest.Server {
	t.Helper()
	router := services.NewRouter()
	NewWorkflowHandler(nil, nil, nil).withBoards(bs).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

// ① 未装配：三条出口统一 503，且这句属于招聘源那一族。
func TestBoardRoutes_NotAssembledDegradesTo503(t *testing.T) {
	srv := wfBoardServer(t, nil)
	cases := []struct {
		method, path string
		body         []byte
	}{
		{"GET", "/api/ai/workflows/boards", nil},
		{"PUT", "/api/ai/workflows/boards", []byte(`[]`)},
		{"POST", "/api/ai/workflows/boards/probe", []byte(`{"type":"greenhouse","token":"acme"}`)},
	}
	for _, cs := range cases {
		out := candRawCall(t, srv, cs.method, cs.path, "application/json", cs.body, 503)
		if candCode(t, out) != "BOARDS_NOT_READY" {
			t.Errorf("%s %s：未装配要报「招聘源模块未装配」，实得 %v", cs.method, cs.path, out)
		}
		if candCode(t, out) == "WORKFLOW_NOT_READY" {
			t.Errorf("boards 被 /:id 通配吃掉了：%v", out)
		}
	}
}

// ② GET 的三态：真没配 / 读不出来 / 读得出来（含坏行照原样交出）。
func TestGetBoards_ThreeStates(t *testing.T) {
	// (a) 文件不在 ⇒ 200 + configured:false（正常空态，页面画「还没配招聘源」）。
	srv := wfBoardServer(t, &fakeBoardSvc{})
	d := wfData(t, candRawCall(t, srv, "GET", "/api/ai/workflows/boards", "", nil, 200))
	if d["configured"] != false {
		t.Errorf("没配时 configured 应为 false，实得 %v", d)
	}

	// (b) 文件在却读不出来 ⇒ 500 + 病因（不许并进 (a)：那会把人推向覆盖那份还能救的原文）。
	cause := "boards.json 读不出来：unexpected end of JSON input"
	srv = wfBoardServer(t, &fakeBoardSvc{cause: cause})
	out := candRawCall(t, srv, "GET", "/api/ai/workflows/boards", "", nil, 500)
	if candCode(t, out) != "BOARDS_LOAD_FAILED" {
		t.Errorf("读不出来要单独一个码，实得 %v", out)
	}
	if msg, _ := out["message"].(string); !strings.Contains(msg, "unexpected end of JSON input") {
		t.Errorf("病因要原样跟着回包：%q", msg)
	}

	// (c) 读得出来 ⇒ 清单 + 能用的有几条 + 哪几条接不上（逐条点名，坏行也要在数组里）。
	srv = wfBoardServer(t, &fakeBoardSvc{specs: []applypilot.BoardSpec{
		{Type: "greenhouse", Token: "acme", Limit: 20},
		{Type: "workday", Token: "x", Limit: 5},
	}})
	d = wfData(t, candRawCall(t, srv, "GET", "/api/ai/workflows/boards", "", nil, 200))
	if d["configured"] != true {
		t.Fatalf("有条目时 configured 必须为 true：%v", d)
	}
	rows, _ := d["boards"].([]any)
	if len(rows) != 2 {
		t.Fatalf("坏行必须照原样画出来（看不见就没法改），实得 %v", d["boards"])
	}
	first, _ := rows[0].(map[string]any)
	if first["type"] != "greenhouse" || first["token"] != "acme" || first["base_url"] == nil {
		t.Errorf("清单没按 BoardSpec 的键名回：%v", first)
	}
	if d["usable"] != float64(1) {
		t.Errorf("usable 读数应为 1，实得 %v", d["usable"])
	}
	issues, _ := d["issues"].([]any)
	if len(issues) != 1 || !strings.Contains(issues[0].(string), "第 2 条") {
		t.Errorf("坏行要按行序点名，实得 %v", d["issues"])
	}
}

// ③ PUT 整批校验：有一条坏就不落盘，并点名第几条。
func TestSaveBoards_RejectsWholeBatchOnBadRow(t *testing.T) {
	svc := &fakeBoardSvc{}
	srv := wfBoardServer(t, svc)
	out := candRawCall(t, srv, "PUT", "/api/ai/workflows/boards", "application/json",
		[]byte(`[{"type":"greenhouse","token":"a"},{"type":"lever","token":""},{"type":"ashby","token":"c"}]`), 400)
	if candCode(t, out) != "BOARDS_BAD_ROW" {
		t.Errorf("坏行要单独一个码：%v", out)
	}
	if svc.saved != nil {
		t.Errorf("一条坏行却落了盘（保存=%+v）——下一轮就读成「没配招聘源」了", svc.saved)
	}
	msg, _ := out["message"].(string)
	if !strings.Contains(msg, "第 2 条") || !strings.Contains(msg, "一条都没落盘") {
		t.Errorf("要报第几条并说清整批没存：%q", msg)
	}
}

// ④ PUT 的入参闸门：条数上限、空体、以及「清空所有源」这一条合法输入。
func TestSaveBoards_CapAndEmptyBodyAndClear(t *testing.T) {
	svc := &fakeBoardSvc{}
	srv := wfBoardServer(t, svc)
	// 21 条：直接拒，不静默裁掉后面几条（裁了就是「界面上配了 21 家、每轮只敲 20 扇门」）。
	var many strings.Builder
	many.WriteString("[")
	for i := 0; i < boardsMaxRows+1; i++ {
		if i > 0 {
			many.WriteString(",")
		}
		many.WriteString(`{"type":"greenhouse","token":"t"}`)
	}
	many.WriteString("]")
	out := candRawCall(t, srv, "PUT", "/api/ai/workflows/boards", "application/json", []byte(many.String()), 400)
	if candCode(t, out) != "BOARDS_TOO_MANY" {
		t.Errorf("超上限要单独一个码：%v", out)
	}
	// 空体 ≠ 清空：拒收并指路那个 []，否则一次坏请求就替用户关掉了所有招聘源。
	for _, body := range []string{``, `   `, `[{"type":`} {
		out = candRawCall(t, srv, "PUT", "/api/ai/workflows/boards", "application/json", []byte(body), 400)
		if candCode(t, out) != "BOARDS_BAD_BODY" {
			t.Errorf("体 %q 要报坏请求体：%v", body, out)
		}
	}
	if svc.saved != nil {
		t.Error("坏体一次都不许落到保存那一步")
	}
	// 显式空数组是合法输入（用户就是要关掉所有源），回包要照实说 configured:false。
	d := wfData(t, candRawCall(t, srv, "PUT", "/api/ai/workflows/boards", "application/json", []byte(`[]`), 200))
	if d["configured"] != false || svc.saved == nil || len(svc.saved) != 0 {
		t.Errorf("清空所有源要真落盘并回 configured:false，实得 %v / %+v", d, svc.saved)
	}
	// 写盘失败：原因上交，界面才知道「已保存」那句没发生过。
	svc.saveErr = errors.New("磁盘只读")
	out = candRawCall(t, srv, "PUT", "/api/ai/workflows/boards", "application/json",
		[]byte(`[{"type":"greenhouse","token":"a"}]`), 500)
	if msg, _ := out["message"].(string); !strings.Contains(msg, "磁盘只读") {
		t.Errorf("写盘失败的原因要上交：%q", msg)
	}
}

// ⑤ PUT 成功那一支：归一化与抓取同一把尺（小写 / 去空白），回包带真正落下的那一份。
func TestSaveBoards_NormalizesAndEchoesSaved(t *testing.T) {
	svc := &fakeBoardSvc{}
	srv := wfBoardServer(t, svc)
	d := wfData(t, candRawCall(t, srv, "PUT", "/api/ai/workflows/boards", "application/json",
		[]byte(`[{"type":"Greenhouse ","token":" acme ","limit":0}]`), 200))
	if svc.saved[0].Type != "greenhouse" || svc.saved[0].Token != "acme" {
		t.Errorf("存下去的必须是归一化后的那一份：%+v", svc.saved[0])
	}
	if d["usable"] != float64(1) || d["configured"] != true {
		t.Errorf("回包读数不对：%v", d)
	}
	rows, _ := d["boards"].([]any)
	back, _ := rows[0].(map[string]any)
	if back["type"] != "greenhouse" {
		t.Errorf("回包要带服务端真正落下的那一行：%v", back)
	}
}

// ⑥ 试抓：坏行 400（不去敲网络）、站点报错 502 且原话上屏、通了就回报数（0 条也算通）。
func TestProbeBoard_ThreeExits(t *testing.T) {
	svc := &fakeBoardSvc{}
	srv := wfBoardServer(t, svc)
	out := candRawCall(t, srv, "POST", "/api/ai/workflows/boards/probe", "application/json",
		[]byte(`{"type":"greenhouse","token":""}`), 400)
	if candCode(t, out) != "BOARDS_BAD_ROW" {
		t.Errorf("用不了的行要先 400，不该去敲门：%v", out)
	}
	if svc.calls != 0 {
		t.Errorf("坏行却调了抓取（%d 次）", svc.calls)
	}

	// 站点那边的说法原样上屏，并带上「已经取回几条」——半通也是形状，界面要能分辨。
	svc.probeN, svc.probeEr = 3, errors.New("lever 取回职位失败：404 Not Found")
	out = candRawCall(t, srv, "POST", "/api/ai/workflows/boards/probe", "application/json",
		[]byte(`{"type":"lever","token":"acme"}`), 502)
	if candCode(t, out) != "BOARDS_PROBE_FAILED" {
		t.Errorf("抓取失败要单独一个码：%v", out)
	}
	msg, _ := out["message"].(string)
	if !strings.Contains(msg, "404") || !strings.Contains(msg, "已经取回 3 条") {
		t.Errorf("站点的原话与取回数都要上屏：%q", msg)
	}
	if svc.gotSpec.Type != "lever" || svc.gotSpec.Token != "acme" {
		t.Errorf("交给抓取的不是这一行：%+v", svc.gotSpec)
	}

	// 通了：取回 0 条不是失败（这家没挂职位是真的），界面照实说 0。
	svc.probeN, svc.probeEr = 0, nil
	d := wfData(t, candRawCall(t, srv, "POST", "/api/ai/workflows/boards/probe", "application/json",
		[]byte(`{"type":"ashby","token":"acme"}`), 200))
	if d["jobs"] != float64(0) {
		t.Errorf("0 条要回 200 + jobs:0，实得 %v", d)
	}
}
