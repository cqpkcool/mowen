package handler

// 桌面自启端点 /api/desktop/autostart 的用例。
//
// 这一族要钉的是「什么时候允许碰操作系统的登录项」，因为代价不对称：
// 少写一次用户只是要点一下开关，多写一次则是在他没同意的情况下改了机器的开机行为；
// 写坏了更糟 —— 登记指向一个不存在的 exe 或不监听的端口，图标开机就死，
// 而这正是这项功能声称要消灭的东西。
//
// 所以每个用例都先看计数：读写全走 autostartView 这个假口，真注册表在包测试里
// 一次都不该被碰到（本机 HKCU\...\Run 只有一个）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/autostart"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// fakeView 记录调用顺序 —— 「写完必回读」「GET 纯读」都是时序命题，只看次数看不出来。
type fakeView struct {
	target     autostart.Target
	targetErr  error
	entry      autostart.Entry
	entryErr   error
	report     autostart.Report
	statusErr  error
	enableErr  error
	disableErr error
	seq        []string
	gotEntries []autostart.Entry // 每次调用收到的 entry，用来验 --port 到底钉没钉进去
}

func (f *fakeView) view() autostartView {
	return autostartView{
		target: func() (autostart.Target, error) { return f.target, f.targetErr },
		entry: func(rootDir string, args []string) (autostart.Entry, error) {
			if f.entryErr != nil {
				return autostart.Entry{}, f.entryErr
			}
			e := f.entry
			// 只有本机平台才认这个注入：mac/linux 用例是在别的平台上跑，配置给的仍是
			// Windows 临时目录，按那个平台的规则不是绝对路径，会把夹具的 BuildPlan 卡死。
			if f.target.GOOS == "windows" {
				e.RootDir = rootDir
			}
			e.Args = args
			return e, nil
		},
		status: func(_ autostart.Target, e autostart.Entry) (autostart.Report, error) {
			f.seq = append(f.seq, "status")
			f.gotEntries = append(f.gotEntries, e)
			// 方案按「真正传进来的 Entry」现推：display/location 这些给人看的字段
			// 才有出处，否则测的是夹具编的字符串而不是接线结果（--port 就是这么漏掉的）。
			if f.report.Plan.Kind == "" {
				if p, err := autostart.BuildPlan(f.target, e); err == nil {
					f.report.Plan = p
				}
			}
			return f.report, f.statusErr
		},
		enable: func(_ autostart.Target, e autostart.Entry) error {
			f.seq = append(f.seq, "enable")
			f.gotEntries = append(f.gotEntries, e)
			return f.enableErr
		},
		disable: func(_ autostart.Target, e autostart.Entry) error {
			f.seq = append(f.seq, "disable")
			f.gotEntries = append(f.gotEntries, e)
			return f.disableErr
		},
	}
}

func (f *fakeView) calls(op string) int {
	n := 0
	for _, s := range f.seq {
		if s == op {
			n++
		}
	}
	return n
}

// newAutostartHandler 造一个只依赖假口的 handler。exe 与数据根用「像安装目录」的绝对路径，
// 但不 Stat —— 落不落盘由 autostart 包自己那套测试负责，这里只管路由决策。
func newAutostartHandler(t *testing.T, port int, f *fakeView) *DesktopAutostartHandler {
	t.Helper()
	if f.target.GOOS == "" {
		f.target = autostart.Target{GOOS: "windows", Home: `C:\Users\alen`}
	}
	// 夹具得按目标平台的绝对路径规则来（BuildPlan 会校验），否则 mac 用例拿 Windows 根去拼
	unix := f.target.GOOS != "windows"
	if f.entry.ExePath == "" {
		if unix {
			f.entry.ExePath = "/Applications/Mowen/server"
		} else {
			f.entry.ExePath = `C:\mowen\server.exe`
		}
	}
	if f.entry.RootDir == "" {
		if unix {
			f.entry.RootDir = "/Users/alen/mowen-data"
		} else {
			f.entry.RootDir = `D:\mowen\data`
		}
	}
	// 用例若自己给了 report.Plan（伪造一条指向别处的旧登记）就用它的；
	// 没给则由假口在 status 里按真 Entry 现推。
	return &DesktopAutostartHandler{
		config: config.NewAiManagementConfig(t.TempDir()),
		port:   port,
		api:    f.view(),
	}
}

func doAutostart(t *testing.T, fn func(*services.Ctx) error, method, body string) (int, string, string, jsonx.Object) {
	t.Helper()
	const path = "/api/desktop/autostart"
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	c := services.NewCtx(rec, r, path, nil)
	var raw string
	func() {
		defer func() {
			if p := recover(); p != nil {
				be, ok := p.(*common.BizError)
				if !ok {
					t.Fatalf("端点 panic 了非 BizError 的值：%#v", p)
				}
				b, _ := json.Marshal(map[string]any{"ok": false, "code": be.Code, "message": be.Msg})
				raw = string(b)
			}
		}()
		if err := fn(c); err != nil {
			t.Fatalf("handler 不该返回 err：%v", err)
		}
		raw = rec.Body.String()
	}()
	var env struct {
		OK      bool           `json:"ok"`
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if e := json.Unmarshal([]byte(raw), &env); e != nil {
		t.Fatalf("响应不是 JSON：%s", raw)
	}
	status := rec.Code
	if !env.OK && rec.Code == 200 {
		status = common.HTTPStatus(env.Code)
	}
	if env.Data == nil {
		env.Data = map[string]any{}
	}
	return status, env.Code, env.Message, jsonx.Object(env.Data)
}

func getAutostart(t *testing.T, h *DesktopAutostartHandler) (int, string, string, jsonx.Object) {
	t.Helper()
	return doAutostart(t, h.statusRoute, http.MethodGet, "")
}

func postAutostart(t *testing.T, h *DesktopAutostartHandler, body string) (int, string, string, jsonx.Object) {
	t.Helper()
	return doAutostart(t, h.actionRoute, http.MethodPost, body)
}

// TestAutostartStatusIsPureRead GET 是界面每次打开菜单都要打的读请求，
// 它要是顺手写了一次，用户只是「看了一眼设置」就被改了开机行为。
func TestAutostartStatusIsPureRead(t *testing.T) {
	f := &fakeView{report: autostart.Report{Registered: true, Raw: `"C:\mowen\server.exe" --rootDir=D:\data --port=8080`, Matches: true}}
	h := newAutostartHandler(t, 8080, f)

	st, _, msg, data := getAutostart(t, h)
	if st != 200 {
		t.Fatalf("状态查询应 200，实际 %d（%s）", st, msg)
	}
	if strings.Join(f.seq, ",") != "status" {
		t.Fatalf("GET 只该调一次 status，实际调用序列 %v", f.seq)
	}
	for _, k := range []string{"platform", "supported", "canEnable", "canDisable", "exePath", "rootDir",
		"port", "registered", "matches", "staleExe", "location", "display", "hint", "summary"} {
		if !data.Has(k) {
			t.Errorf("回包缺 %s（界面按这些字段决定开关长什么样）", k)
		}
	}
	if data.Str("platform") != "windows" || !data.Bool("supported") {
		t.Errorf("平台判定错了：%s supported=%v", data.Str("platform"), data.Bool("supported"))
	}
	if !data.Bool("registered") || !data.Bool("matches") {
		t.Errorf("登记状态没照抄 report：%v", f.seq)
	}
	// display 是给用户核对的那一行原文，界面靠它回答「开机到底会跑什么」
	if !strings.Contains(data.Str("display"), "--port=8080") {
		t.Errorf("display 该是登记项里的命令行：%q", data.Str("display"))
	}
	if data.Str("location") == "" || data.Str("summary") == "" {
		t.Errorf("位置与结论都不该空：%q / %q", data.Str("location"), data.Str("summary"))
	}
	if data.Has("reason") {
		t.Errorf("可以登记的机器上不该有 reason：%q", data.Str("reason"))
	}
}

// TestAutostartPinsTheListeningPort 端口来自 portOf（进程真正监听的口），
// 且必须原样钉进登记项 —— 钉成 config.Port() 时图标指向 8080、服务其实在 8446。
func TestAutostartPinsTheListeningPort(t *testing.T) {
	f := &fakeView{}
	h := newAutostartHandler(t, 8446, f)
	getAutostart(t, h)
	if len(f.gotEntries) == 0 {
		t.Fatal("没拿到传给 autostart 的 Entry")
	}
	got := strings.Join(f.gotEntries[0].Args, " ")
	if !strings.Contains(got, "--port=8446") {
		t.Fatalf("登记参数没钉住监听端口：%q", got)
	}
	if f.gotEntries[0].RootDir != h.config.RootDir() {
		t.Fatalf("数据根没取当前配置：%q != %q", f.gotEntries[0].RootDir, h.config.RootDir())
	}
}

// TestAutostartRandomPortRefusesToRegister 冒烟/随机端口下端口每次开机都在变，
// 登记出来的地址开机必然没人听 —— 与其写一条必死的，不如不写并说清为什么。
func TestAutostartRandomPortRefusesToRegister(t *testing.T) {
	f := &fakeView{}
	h := newAutostartHandler(t, 0, f)

	if _, _, _, data := getAutostart(t, h); data.Bool("canEnable") {
		t.Error("随机端口下 canEnable 仍为真，界面会给出一个按了就白按的开关")
	}
	if _, _, _, data := getAutostart(t, h); !strings.Contains(data.Str("reason"), "随机端口") {
		t.Errorf("该把不能开的原因随包带出：%q", data.Str("reason"))
	}

	st, code, msg, _ := postAutostart(t, h, `{"action":"enable"}`)
	if st != 409 || code != "AUTOSTART_NOT_PINNABLE" {
		t.Fatalf("随机端口 enable 应 409 AUTOSTART_NOT_PINNABLE，实际 %d %s", st, code)
	}
	if !strings.Contains(msg, "随机端口") {
		t.Errorf("409 要给出拒的具体判据：%s", msg)
	}
	if f.calls("enable") != 0 {
		t.Fatalf("被拒的请求仍然写了登录项：%v", f.seq)
	}
}

// TestAutostartThrowawayBuildRefusal go run 的二进制在下一次开机前就没了。
// 两个入口共用 NotPinnable 这句话，界面与 CLI 不会一处拒、一处写。
func TestAutostartThrowawayBuildRefusal(t *testing.T) {
	temp := filepath.Join(t.TempDir(), "go-build3012", "b001", "exe", "server.exe")
	f := &fakeView{entry: autostart.Entry{ExePath: temp}}
	h := newAutostartHandler(t, 8080, f)

	st, code, msg, _ := postAutostart(t, h, `{"action":"enable"}`)
	if st != 409 || code != "AUTOSTART_NOT_PINNABLE" {
		t.Fatalf("临时构建 enable 应 409，实际 %d %s（%s）", st, code, msg)
	}
	if f.calls("enable") != 0 {
		t.Fatalf("临时构建仍然被登记了：%v", f.seq)
	}
	if _, _, _, data := getAutostart(t, h); !strings.Contains(data.Str("reason"), "临时构建") {
		t.Errorf("界面拿不到「为什么不能开」：%q", data.Str("reason"))
	}
	// disable 不受这条限制：撤销一条已经死了的登记永远是用户想要的
	if st, _, _, _ := postAutostart(t, h, `{"action":"disable"}`); st != 200 {
		t.Errorf("临时构建下 disable 应放行（撤销不该被判据挡住），实际 %d", st)
	}
	if w := autostart.NotPinnable(`C:\mowen\server.exe`); w != "" {
		t.Errorf("正常安装目录不该被拒：%s", w)
	}
}

func TestAutostartEnableWritesOnceThenReadsBack(t *testing.T) {
	f := &fakeView{}
	h := newAutostartHandler(t, 8080, f)
	f.report.Registered = true
	f.report.Matches = true

	st, _, msg, data := postAutostart(t, h, `{"action":"enable"}`)
	if st != 200 {
		t.Fatalf("enable 应 200，实际 %d（%s）", st, msg)
	}
	// 顺序比次数更要命：先写后读。写成 status→enable 的话，回包报的是「写之前」的状态，
	// 用户在界面上按了开关，屏幕上还写着「未登记」。
	if got := strings.Join(f.seq, ","); got != "enable,status" {
		t.Fatalf("调用序列应是 enable→status，实际 %s", got)
	}
	if !data.Bool("registered") {
		t.Errorf("回包该照抄回读到的登记状态：%v", data)
	}
}

func TestAutostartDisableWritesOnceThenReadsBack(t *testing.T) {
	f := &fakeView{report: autostart.Report{Registered: true, Matches: true}}
	h := newAutostartHandler(t, 8080, f)
	f.report.Registered = false // 撤销之后回读到的是「没了」

	st, _, _, data := postAutostart(t, h, `{"action":"disable"}`)
	if st != 200 {
		t.Fatalf("disable 应 200，实际 %d", st)
	}
	if got := strings.Join(f.seq, ","); got != "disable,status" {
		t.Fatalf("调用序列应是 disable→status，实际 %s", got)
	}
	if data.Bool("registered") {
		t.Error("撤销后回包仍报已登记")
	}
	if data.Bool("canDisable") {
		t.Error("已经没有登记项了，canDisable 该跟着变假")
	}
}

// TestAutostartWriteFailureNeverReadsBack Enable 报错时不能把「此刻的真实状态」
// 当成操作结果报给界面 —— 那会把一次失败写渲染成一次成功。
func TestAutostartWriteFailureNeverReadsBack(t *testing.T) {
	f := &fakeView{enableErr: stubErr, report: autostart.Report{Registered: true}}
	h := newAutostartHandler(t, 8080, f)

	st, code, msg, _ := postAutostart(t, h, `{"action":"enable"}`)
	if st != 500 || code != "AUTOSTART_WRITE_FAILED" {
		t.Fatalf("写失败应 500 AUTOSTART_WRITE_FAILED，实际 %d %s", st, code)
	}
	if !strings.Contains(msg, "注册表被拒") {
		t.Errorf("底层原因该原样带出：%s", msg)
	}
	if f.calls("status") != 0 {
		t.Errorf("写失败后还回读并把成功包络发出去：%v", f.seq)
	}
}

func TestAutostartReadBackFailureIsNotSuccess(t *testing.T) {
	f := &fakeView{statusErr: stubErr}
	h := newAutostartHandler(t, 8080, f)

	st, code, _, _ := postAutostart(t, h, `{"action":"enable"}`)
	if st != 500 || code != "AUTOSTART_UNREADABLE" {
		t.Fatalf("写完读不回应 500 AUTOSTART_UNREADABLE，实际 %d %s", st, code)
	}
}

func TestAutostartBadActionRejected(t *testing.T) {
	f := &fakeView{}
	h := newAutostartHandler(t, 8080, f)

	for _, body := range []string{`{}`, `{"action":""}`, `{"action":"restart"}`, `{"action":"ENABLE X"}`} {
		st, code, msg, _ := postAutostart(t, h, body)
		if st != 400 || code != "BAD_ACTION" {
			t.Errorf("%s 应 400 BAD_ACTION，实际 %d %s", body, st, code)
		}
		if msg == "" {
			t.Errorf("%s 被拒却没给原因", body)
		}
	}
	if len(f.seq) != 0 {
		t.Fatalf("非法动作连状态都不该去读：%v", f.seq)
	}
	// 大小写与空白要容得下：界面上一个 toggle 传 ENABLE 不该变成 400
	f2 := &fakeView{}
	if st, _, _, _ := postAutostart(t, newAutostartHandler(t, 8080, f2), `{"action":" Disable "}`); st != 200 {
		t.Errorf("大小写/空白内的动作应被认，实际 %d", st)
	}
}

func TestAutostartUnsupportedPlatformSaysSo(t *testing.T) {
	f := &fakeView{target: autostart.Target{GOOS: "freebsd", Home: "/home/alen"}}
	h := newAutostartHandler(t, 8080, f)

	_, _, _, data := getAutostart(t, h)
	if data.Bool("supported") || data.Bool("canEnable") || data.Bool("canDisable") {
		t.Errorf("没有自启形态的平台该三旗全假：%v", data)
	}
	st, code, _, _ := postAutostart(t, h, `{"action":"enable"}`)
	if st != 400 || code != "PLATFORM_UNSUPPORTED" {
		t.Fatalf("不支持的平台 enable 应 400 PLATFORM_UNSUPPORTED，实际 %d %s", st, code)
	}
	if f.calls("enable") != 0 {
		t.Fatalf("不支持的平台上仍然写了：%v", f.seq)
	}
}

// TestAutostartUnavailableOnProbeError 取不到主目录/可执行文件路径时不能回一个
// 「未登记」的 200 —— 界面会把它显示成「没开」，而实情是「没查出来」。
func TestAutostartUnavailableOnProbeError(t *testing.T) {
	f := &fakeView{targetErr: stubErr}
	h := newAutostartHandler(t, 8080, f)
	if st, _, msg, _ := getAutostart(t, h); st != 500 || !strings.Contains(msg, "注册表被拒") {
		t.Fatalf("target 失败应 500 带原因，实际 %d %s", st, msg)
	}
	if len(f.seq) != 0 {
		t.Fatalf("连目标都取不到还去读登记：%v", f.seq)
	}

	g := &fakeView{entryErr: stubErr}
	if st, code, _, _ := postAutostart(t, newAutostartHandler(t, 8080, g), `{"action":"enable"}`); st != 500 || code != "AUTOSTART_UNAVAILABLE" {
		t.Fatalf("entry 失败应 500 AUTOSTART_UNAVAILABLE，实际 %d %s", st, code)
	}
	if g.calls("enable") != 0 {
		t.Fatalf("拿不到登记对象仍然写了：%v", g.seq)
	}
}

// TestAutostartPayloadReportsDriftAndStale 三态要说得清：不一致（换过目录）与
// exe 已不在盘上，是图标变死的两种成因，界面得各自有话可说。
func TestAutostartPayloadReportsDriftAndStale(t *testing.T) {
	f := &fakeView{report: autostart.Report{
		Registered: true,
		Matches:    false,
		StaleExe:   true,
		Raw:        `"C:\old\server.exe" --rootDir=D:\old --port=8080`,
	}}
	h := newAutostartHandler(t, 8080, f)

	_, _, _, data := getAutostart(t, h)
	if data.Bool("matches") {
		t.Error("漂移没报出来")
	}
	if !data.Bool("staleExe") {
		t.Error("exe 已不在盘上没报出来")
	}
	if !strings.Contains(data.Str("summary"), "不在盘上") {
		t.Errorf("结论里该带上那句警告，光有 staleExe 旗子界面上读不出后果：%q", data.Str("summary"))
	}
	// 已登记 → 撤销可用；即便不能开（临时构建），也要能把旧的那条摘掉
	if !data.Bool("canDisable") {
		t.Error("有登记项时 canDisable 该为真")
	}
}

// TestAutostartDarwinHasHintNoDisplay plist 是整份 XML，塞进一行没法读，
// 所以 mac 上只报位置 + 「本次登录不会生效」那句提示。
func TestAutostartDarwinHasHintNoDisplay(t *testing.T) {
	f := &fakeView{
		target: autostart.Target{GOOS: "darwin", Home: "/Users/alen"},
		entry:  autostart.Entry{ExePath: "/Applications/Mowen/server"},
	}
	h := newAutostartHandler(t, 8080, f)
	f.report.Registered = true
	f.report.Matches = true

	_, _, _, data := getAutostart(t, h)
	if data.Str("display") != "" {
		t.Errorf("plist 不该整份塞进行文：%q", data.Str("display"))
	}
	if !strings.Contains(data.Str("location"), "LaunchAgents") {
		t.Errorf("mac 上位置该指向 LaunchAgents：%q", data.Str("location"))
	}
	if !strings.Contains(data.Str("hint"), "launchctl") {
		t.Errorf("mac 上必须带「本次登录不会生效」的出路：%q", data.Str("hint"))
	}
}

// TestAutostartRegisteredReflectsThePlatformNotTheIntent 交叉态：Enable 返回 nil
// 但回读出来仍然没登记（写到了别处 / 被组策略清了）。回包必须报「没登记」。
func TestAutostartRegisteredReflectsThePlatformNotTheIntent(t *testing.T) {
	f := &fakeView{}
	h := newAutostartHandler(t, 8080, f)
	f.report = autostart.Report{Plan: f.report.Plan, Registered: false}

	_, _, _, data := postAutostart(t, h, `{"action":"enable"}`)
	if data.Bool("registered") {
		t.Fatal("平台侧没登记，回包却报已登记")
	}
}

// TestAutostartPayloadAndVerdictAreTheSameSource 界面（HTTP 回包）与托盘（进程内 Verdict）
// 问的是同一个问题，就必须拿到同一份答案 —— 两边各折一遍判据时，分叉的表现是
// 「托盘菜单说已启用、设置里那个开关是灰的」，而用户无从知道该信谁。
//
// 逐字段对照而不是抽查：漏一支的代价是某一种状态（漂移 / 随机端口 / 不支持的平台）
// 恰好只在其中一面说话。
func TestAutostartPayloadAndVerdictAreTheSameSource(t *testing.T) {
	cases := []struct {
		name   string
		port   int
		target autostart.Target
		entry  autostart.Entry
		report autostart.Report
	}{
		{name: "正常登记", port: 8080, report: autostart.Report{Registered: true, Matches: true}},
		{name: "随机端口", port: 0},
		{name: "漂移且 exe 已没了", port: 8080, report: autostart.Report{Registered: true, Matches: false, StaleExe: true,
			Raw: `"C:\old\server.exe" --rootDir=D:\old --port=8080`}},
		{name: "临时构建", port: 8080, entry: autostart.Entry{
			ExePath: filepath.Join(t.TempDir(), "go-build777", "b004", "exe", "server.exe")}},
		{name: "未登记", port: 8080},
		{name: "mac", port: 8080, target: autostart.Target{GOOS: "darwin", Home: "/Users/alen"},
			entry:  autostart.Entry{ExePath: "/Applications/Mowen/server"},
			report: autostart.Report{Registered: true, Matches: true}},
		{name: "没有登录项形态的平台", port: 8080, target: autostart.Target{GOOS: "freebsd", Home: "/home/alen"}},
	}

	for _, tc := range cases {
		f := &fakeView{target: tc.target, entry: tc.entry, report: tc.report}
		h := newAutostartHandler(t, tc.port, f)

		_, _, _, data := getAutostart(t, h)
		v, err := h.Verdict()
		if err != nil {
			t.Fatalf("%s：Verdict 读取出错：%v", tc.name, err)
		}
		// Verdict 是给托盘用的，托盘每次刷新菜单都会调它 —— 一次都不许写。
		if got := strings.Join(f.seq, ","); strings.Contains(got, "enable") || strings.Contains(got, "disable") {
			t.Fatalf("%s：只读路径写了登录项：%s", tc.name, got)
		}

		eq := func(key string, got, want any) {
			if got != want {
				t.Errorf("%s：回包 %s=%v 与 Verdict %v 不一致", tc.name, key, got, want)
			}
		}
		eq("platform", data.Str("platform"), v.Platform)
		eq("supported", data.Bool("supported"), v.Supported)
		eq("canEnable", data.Bool("canEnable"), v.CanEnable)
		eq("canDisable", data.Bool("canDisable"), v.CanDisable)
		eq("reason", data.Str("reason"), v.Reason)
		eq("exePath", data.Str("exePath"), v.ExePath)
		eq("rootDir", data.Str("rootDir"), v.RootDir)
		eq("port", data.Int("port"), v.Port)
		eq("registered", data.Bool("registered"), v.Registered)
		eq("matches", data.Bool("matches"), v.Matches)
		eq("staleExe", data.Bool("staleExe"), v.StaleExe)
		eq("location", data.Str("location"), v.Location)
		eq("display", data.Str("display"), v.Display)
		eq("hint", data.Str("hint"), v.Hint)
		eq("summary", data.Str("summary"), v.Summary)
	}
}

var stubErr = &stubError{"注册表被拒"}

type stubError struct{ s string }

func (e *stubError) Error() string { return e.s }

func TestAutostartDefaultViewIsWired(t *testing.T) {
	// 默认装口真的直连 autostart 包：这条断言保证 defaultAutostartView 没被换成空壳，
	// 否则上面所有用例都在测一个线上不存在的假口。
	v := defaultAutostartView()
	if v.target == nil || v.entry == nil || v.status == nil || v.enable == nil || v.disable == nil {
		t.Fatal("默认装口有函数指针没接上")
	}
	tgt, err := v.target()
	if err != nil {
		t.Fatal(err)
	}
	if tgt.GOOS == "" || tgt.Home == "" {
		t.Errorf("CurrentTarget 返回了空形态：%+v", tgt)
	}
	if _, err := os.Executable(); err != nil {
		t.Skip("本机取不到可执行文件路径")
	}
}
