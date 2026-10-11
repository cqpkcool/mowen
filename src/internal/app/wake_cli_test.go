package app

// 第二个实例被单实例锁拒掉之后那一步的用例（wake_cli.go）。
//
// 这一族的代价与 open-url 那条不同：它自己不往屏幕上放东西，只是**问对面一句**。
// 于是判据只有两类：① 问的是对方自己写下的那个地址、按回话的三种形状各说一句人话；
// ② 接线要真的接上 —— 被拒分支里少了这一步，用户看到的仍是「双击了，什么都没发生」，
// 而 wake_cli 自己的用例全绿。

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/instancelock"
)

// recorder 记下假口这一次被问到的 URL，以及「交前台权」那一步的 pid 与先后。
type recorder struct {
	got      string
	grantPID int
	order    []string
}

func TestWakeRunningInstanceShapes(t *testing.T) {
	cases := []struct {
		name     string
		holder   string
		pid      int
		mode     string
		fg       bool
		postErr  error
		grantErr error
		wantURL  string
		wantIn   string
		wantNo   string
	}{
		{
			name: "对面有窗口，也抢到了前台", holder: "http://127.0.0.1:8788", pid: 4242, mode: "window", fg: true,
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "带回前台", wantNo: "前台锁",
		},
		{
			// #54 的正身：窗口显示出来了，但 Windows 没把前台交给它。这一格不许说「带回前台」，
			// 因为屏幕上什么都没变 —— 说了就是原来那个谎。
			name: "对面有窗口，但没抢到前台", holder: "http://127.0.0.1:8788", pid: 4242, mode: "window", fg: false,
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "没把前台交给它", wantNo: "带回前台",
		},
		{
			// 授权交不出去（用户已经切到别的窗口）不改变那句话：实情由对面的回执说，
			// 这里编不出更好的答案，编一个只会与对面那句打架。
			name: "授权失败也照实转述对面", holder: "http://127.0.0.1:8788", pid: 4242, mode: "window", fg: false,
			grantErr: errors.New("AllowSetForegroundWindow 被拒绝"),
			wantURL:  "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "没把前台交给它",
		},
		{
			name: "对面只有托盘", holder: "http://127.0.0.1:8788/", pid: 4242, mode: "browser",
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "默认浏览器",
		},
		{
			name: "对面是纯后端", holder: "http://127.0.0.1:8788", pid: 4242, mode: "none",
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "没开桌面入口",
		},
		{
			name: "回话读不懂", holder: "http://127.0.0.1:8788", pid: 4242, mode: "wat",
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "不认识的形状",
		},
		{
			// 尾斜杠要去掉再拼路径：留着它会请求 /foo//api/desktop/reveal，
			// 而路由表按精确路径匹配 —— 那是一条永远 404 的接线，日志里只看得见「没把界面带回来」。
			name: "身份里带尾斜杠", holder: "http://127.0.0.1:8788///", pid: 4242, mode: "window", fg: true,
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "带回前台",
		},
		{
			name: "对面没答上", holder: "http://127.0.0.1:8788", pid: 4242, postErr: errors.New("connection refused"),
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "没有把界面带回来",
		},
		{
			name: "身份里没有地址", holder: "", pid: 4242, mode: "window",
			wantURL: "", // 一次都不该发出去
			wantIn:  "没有服务地址",
		},
		{
			// 身份文件读不出 pid（旧版本写的）时不该去授权：0 不是进程 id，
			// 递进去只会白得一次失败，而那句话仍然照对面的回执说。
			name: "身份里没有 pid", holder: "http://127.0.0.1:8788", pid: 0, mode: "window", fg: true,
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "带回前台",
		},
	}
	for _, tc := range cases {
		rec := &recorder{}
		env := wakeEnv{
			post: func(url string) (string, bool, error) {
				rec.got = url
				rec.order = append(rec.order, "post")
				if tc.postErr != nil {
					return "", false, tc.postErr
				}
				return tc.mode, tc.fg, nil
			},
			grant: func(pid int) error {
				rec.grantPID = pid
				rec.order = append(rec.order, "grant")
				return tc.grantErr
			},
		}
		msg := wakeRunningInstance(env, tc.holder, tc.pid)
		if !strings.Contains(msg, tc.wantIn) {
			t.Errorf("%s：那句话里该有 %q，实际 %q", tc.name, tc.wantIn, msg)
		}
		if tc.wantNo != "" && strings.Contains(msg, tc.wantNo) {
			t.Errorf("%s：那句话里不该有 %q，实际 %q", tc.name, tc.wantNo, msg)
		}
		if rec.got != tc.wantURL {
			t.Errorf("%s：请求打到了 %q，期望 %q", tc.name, rec.got, tc.wantURL)
		}
		// 授权那一步：有 pid 就必须交，而且**排在发请求之前** —— 对面处理这条请求时就会去抢前台，
		// 权限晚到等于没交（那正是 #54 的形状）。没有 pid（或压根不发请求）时一次都不该调。
		if tc.pid > 0 && tc.holder != "" {
			if rec.grantPID != tc.pid {
				t.Errorf("%s：授权交给了 pid %d，期望 %d", tc.name, rec.grantPID, tc.pid)
			}
			if strings.Join(rec.order, ",") != "grant,post" {
				t.Errorf("%s：两步的先后是 %v，期望先授权再发请求", tc.name, rec.order)
			}
		} else if rec.grantPID != 0 {
			t.Errorf("%s：没有可授权的 pid，却调了 AllowForeground(%d)", tc.name, rec.grantPID)
		}
	}
}

// TestPostRevealActuallyTalksToTheServer 真发那一段（默认口）不能被假口照不到：
// 方法必须是 POST（路由只挂 POST，发成 GET 是 405 → 用户那边永远是「没带回来」），
// 不许带 Origin（这条口的同源闸门认「无 Origin = 非浏览器的本机客户端」，
// 自己伪造一个 origin 等于把那句口径写歪），且要把对面的 mode 与前台那一格都读出来。
//
// 回执三格按「说了真 / 说了假 / 没说」排：第三格是**跨版本**的那一种（对面跑着旧 exe，
// 它的回执里压根没有 foreground 这个键），此时只能照它那一句话转述 —— 读成 false 会替对面
// 编一句更悲观的话，而那一句里还带着「任务栏图标在闪」这个它并没做的动作。
func TestPostRevealActuallyTalksToTheServer(t *testing.T) {
	cases := []struct {
		name string
		body string
		mode string
		fg   bool
	}{
		{"说了抢到前台", `{"ok":true,"data":{"mode":"window","foreground":true}}`, "window", true},
		{"说了没抢到前台", `{"ok":true,"data":{"mode":"window","foreground":false}}`, "window", false},
		{"旧版本没说这一格", `{"ok":true,"data":{"mode":"window"}}`, "window", true},
		{"没有窗口只有托盘", `{"ok":true,"data":{"mode":"browser"}}`, "browser", false},
	}
	for _, tc := range cases {
		var gotMethod, gotOrigin string
		var gotBodyLen int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotOrigin = r.Header.Get("Origin")
			b, _ := io.ReadAll(r.Body)
			gotBodyLen = int64(len(b))
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, tc.body)
		}))

		mode, fg, err := postReveal(srv.URL + revealPath)
		if err != nil {
			t.Fatalf("%s：请求本身失败了：%v", tc.name, err)
		}
		if mode != tc.mode {
			t.Errorf("%s：没读出对面的 mode，实际 %q", tc.name, mode)
		}
		if fg != tc.fg {
			t.Errorf("%s：foreground 读成了 %v，期望 %v", tc.name, fg, tc.fg)
		}
		if gotMethod != http.MethodPost {
			t.Errorf("%s：方法发成了 %s，路由只挂 POST", tc.name, gotMethod)
		}
		if gotOrigin != "" {
			t.Errorf("%s：偷带了 Origin=%q：这条口的闸门认的是「本机非浏览器客户端」", tc.name, gotOrigin)
		}
		if gotBodyLen != 0 {
			t.Errorf("%s：这条口不读请求体，却还是发出了 %d 字节（写成体就等于把语义交给对方去猜）", tc.name, gotBodyLen)
		}
		srv.Close()
	}
}

// TestPostRevealFailsLoudlyOnNon200 对面回了 403 也要成为一句能读的话。
// 回空 mode 会被上面那格当成「不认识的模式」，两种错混成一条就查不出是哪一道闸门拦的。
func TestPostRevealFailsLoudlyOnNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"ok":false,"code":"NOT_LOCAL"}`, http.StatusForbidden)
	}))
	defer srv.Close()
	_, _, err := postReveal(srv.URL + revealPath)
	if err == nil {
		t.Fatal("403 被当成了成功")
	}
	if !strings.Contains(err.Error(), "403") {
		t.Errorf("报错里该带上状态码，实际 %v", err)
	}
}

// TestPostRevealFailsLoudlyWhenThePeerSaysNo 200 但信封里 ok=false 同样是失败：
// 那一格是「对面自己说没做成」，读成成功会让用户拿到一句「已带回前台」。
func TestPostRevealFailsLoudlyWhenThePeerSaysNo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":false,"code":"OPEN_FAILED"}`)
	}))
	defer srv.Close()
	if _, _, err := postReveal(srv.URL + revealPath); err == nil {
		t.Fatal("ok=false 被当成了成功")
	}
}

func TestBusyHolderReadsIdentityURL(t *testing.T) {
	want := "http://127.0.0.1:8788"
	err := &instancelock.BusyError{Dir: "d:/x", Holder: instancelock.Identity{Pid: 7, BaseURL: want}}
	if got := busyHolder(err); got != want {
		t.Errorf("身份里的地址没读出来：%q", got)
	}
	if got := busyHolder(errors.New("别的错")); got != "" {
		t.Errorf("非 busy 错误不该读出地址：%q", got)
	}
	// 锁是实打实抢不到的，但身份文件可能读不出来（旧版本写的）：那种情况回空串，
	// 由 wakeRunningInstance 走那句「请从托盘找回」，而不是拼一条打到空地址的请求。
	if got := busyHolder(&instancelock.BusyError{Dir: "d:/x"}); got != "" {
		t.Errorf("身份缺失时该回空串：%q", got)
	}
}

// TestBusyHolderPIDReadsIdentityPID 授权那一步的入参只有这一个出处。
//
// 读不到时回 0 而不是回一个猜测值：AllowSetForegroundWindow(0) 不是「授权给谁」而是
// 一次白跑的调用，而 0 这个值本身在调用方那里就是「跳过这一步」的记号。
func TestBusyHolderPIDReadsIdentityPID(t *testing.T) {
	err := &instancelock.BusyError{Dir: "d:/x", Holder: instancelock.Identity{Pid: 4242, BaseURL: "http://x"}}
	if got := busyHolderPID(err); got != 4242 {
		t.Errorf("身份里的 pid 没读出来：%d", got)
	}
	if got := busyHolderPID(errors.New("别的错")); got != 0 {
		t.Errorf("非 busy 错误不该读出 pid：%d", got)
	}
	if got := busyHolderPID(&instancelock.BusyError{Dir: "d:/x"}); got != 0 {
		t.Errorf("身份缺失时该回 0：%d", got)
	}
}

// TestDefaultWakeEnvPointsAtTheRealThing 静态围栏：默认装配的两口必须指向真实现。
//
// 与 open-url 那族同一条理由：假口永远照不到默认口填错。这一格尤其照不到 ——
// grant 那一口若被写成 `func(int) error { return nil }`，全部用例仍然全绿，
// 而真机上「第二个实例把前台权交出去」这一步就此消失，用户拿到的仍是 #54 那个症状
// （只是那句话变诚实了）。字面闭包与裸函数值在形状上分不开，所以钉文本。
func TestDefaultWakeEnvPointsAtTheRealThing(t *testing.T) {
	src := codeOf(t, "wake_cli.go")
	i := strings.Index(src, "func defaultWakeEnv()")
	if i < 0 {
		t.Fatal("找不到 defaultWakeEnv")
	}
	body := src[i:]
	if j := strings.Index(body, "\n}"); j >= 0 {
		body = body[:j]
	}
	for _, need := range []string{"post: postReveal", "grant: tray.AllowForeground"} {
		if !strings.Contains(body, need) {
			t.Errorf("默认口里没有 %q：真机上这一步会由一个字面闭包代做，而它什么都不做\n%s", need, body)
		}
	}
}

// TestAllowForegroundActuallyHandsOverThePrivilege 默认口指向具名函数还不够 —— 那一个函数
// 本身若被改成什么都不做，上面那条围栏照样绿（本仓在 open-url 那一族上踩过同一格）。
//
// 这一格为什么只能静态钉：真调用动的是本机的前台权，测试里一次都不许碰（口径同「测试绝不弹
// 真浏览器、绝不写真 HKCU」）。三个失效方向各钉一条：
//   - 入参必须真的是那个 pid —— 换成 ASFW_ANY(-1) 等于把整台机器的前台锁关掉，
//     而这一族要的恰恰是「只授权给锁的持有者」；
//   - 返回值必须读，而且拒绝守卫要排在 return nil 之前 —— 不读的话「系统拒绝了」与
//     「授权成功」在唤醒那条路上长得一模一样（本函数没有别的调用方会去补救）；
//   - pid<=0 那道闸门必须排在调用之前 —— 否则「身份文件里没写 pid」会变成「授权给进程 0」，
//     而 0 在调用方那里是**跳过这一步**的记号。
func TestAllowForegroundActuallyHandsOverThePrivilege(t *testing.T) {
	body := funcBody(t, codeOf(t, "../tray/foreground_windows.go"), "AllowForeground")
	call := strings.Index(body, "procAllowSetForegroundWindow.Call(")
	guard := strings.Index(body, "if pid <= 0 {")
	refused := strings.Index(body, "if r1 == 0 {")
	nilAt := strings.Index(body, "return nil")
	if call < 0 {
		t.Fatal("找不到 AllowSetForegroundWindow 的调用点：这条围栏在空集上恒真")
	}
	callLine := body[call:]
	if nl := strings.Index(callLine, "\n"); nl >= 0 {
		callLine = strings.TrimSpace(callLine[:nl])
	}
	if !strings.Contains(callLine, "uintptr(pid)") {
		t.Errorf("调用没把入参 pid 递进去：%s", callLine)
	}
	if guard < 0 || refused < 0 || nilAt < 0 {
		t.Fatalf("形状认不出来（pid 闸门=%d 拒绝守卫=%d return nil=%d）", guard, refused, nilAt)
	}
	if !(guard < call && call < refused && refused < nilAt) {
		t.Errorf("顺序不对（pid 闸门=%d 调用=%d 拒绝守卫=%d return nil=%d）："+
			"闸门要在动手前，拒绝要在报成功前", guard, call, refused, nilAt)
	}
	// 桩那一份：非 Windows 构建里 app 包那句 tray.AllowForeground 要有东西可指。两份文件被互斥
	// 标签隔开，一次构建只编到其中一份，所以「少了桩」在本机是绿的、红在 linux 打包机上。
	if !strings.Contains(collapseWS(codeOf(t, "../tray/tray_other.go")), "funcAllowForeground(pidint)error{") {
		t.Error("tray_other.go 没有 AllowForeground 的桩：非 Windows 构建会在 app 包编译不过")
	}
}

// TestWakeIsWiredOnlyBehindTheWindowFlag 静态围栏：被拒分支里那一步必须接上，
// 而且**只在「这一次是来找界面的」那一支里**。
//
// 两半各有一个不接的后果：整条不接 = 用户双击图标仍然什么都没发生（这一族开工前就是那样）；
// 两支都接 = 一个被计划任务拉起来的服务实例会往屏幕上放东西（浏览器或 z 序），
// 而它本来只该写日志。
//
// 判据的形状跟着 #82 改了一次：那个合取式（`windowOn || (trayOn && bare)`）不再写在调用点上，
// 而是收成 desktop_flags.go 里的 faceWanted 一处。当年它有两条下游（这一支与「启动失败时把黑窗
// 留住」那一支），#68 那次改判只搬动了其中**一条** —— 另一条（黑窗保险）从此在出厂默认形状下
// 一次都没触发过，而全仓没有一格变红（真机读数见 drive82.py 的 A 格）。第二条下游已在
// 2026-10-07 随「藏控制台」整族退场（GUI 子系统下名下没有黑窗可留），而「判据只许有一份写法」
// 这条规矩留着。所以这里钉三件：闸门读的是那份现值、现值在分支之前算好、现值来自 faceWanted
// 那一个出处。
func TestWakeIsWiredOnlyBehindTheWindowFlag(t *testing.T) {
	src := readImplGo(t)
	i := strings.Index(src, "instancelock.IsBusy(err)")
	if i < 0 {
		t.Fatal("找不到 busy 分支")
	}
	rel := strings.Index(src[i:], "return exitAlreadyRunning")
	if rel < 0 {
		t.Fatal("busy 分支里没有专用退出码，无法界定要检的那一段")
	}
	seg := src[i : i+rel]
	// 闸门按去空白后的原文钉：这一条被 gofmt 拆成两行时不该算红，被划掉那一半时才该红
	// （只钉 `windowOn` 的话，改判整批静默失效）。
	gate := collapseWS("if wantsFace {")
	if !strings.Contains(collapseWS(seg), gate) {
		t.Fatalf("被拒分支的唤醒闸门不再读那份合起来的现值（wantsFace）：\n%s", seg)
	}
	// 现值必须在**这条分支之前**算出来，而且只有一个出处。写在分支里面就是下游各算一遍，
	// 也就是本轮那个缺陷的原样形状。
	head := collapseWS(src[:i])
	if !strings.Contains(head, collapseWS("wantsFace := faceWanted(windowOn, trayOn, bare)")) {
		t.Error("wantsFace 没在这条分支之前由 faceWanted 算出来：判据又分回两处了")
	}
	for _, need := range []string{"wakeRunningInstance(", "busyHolder(err)", "busyHolderPID(err)"} {
		if !strings.Contains(seg, need) {
			t.Fatalf("被拒分支里少了 %s：%s", need, seg)
		}
	}
	if strings.Index(seg, "wantsFace") > strings.Index(seg, "wakeRunningInstance(") {
		t.Fatal("wakeRunningInstance 排到了闸门判定之前：脚本拉起的那一次也会去动屏幕")
	}
	if !strings.Contains(seg, "wakeRunningInstance(defaultWakeEnv(), busyHolder(err), busyHolderPID(err))") {
		t.Fatalf("被拒分支没用默认口接上唤醒这一步（换装口与真口就此分叉）：\n%s", seg)
	}
	// 反向：既没要窗口、也不是「裸启动被默认托盘接住」的那一支里不许出现这一步。
	elseBranch := seg[strings.Index(seg, "} else {"):]
	if strings.Contains(elseBranch, "wakeRunningInstance") {
		t.Fatal("带参数拉起服务的那一支也去唤醒了对面：命令行用户不该被人替他往屏幕上放东西")
	}
}
