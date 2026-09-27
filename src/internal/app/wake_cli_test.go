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

// recorder 记下假口这一次被问到的 URL。
type recorder struct {
	got string
}

func TestWakeRunningInstanceShapes(t *testing.T) {
	cases := []struct {
		name    string
		holder  string
		mode    string
		postErr error
		wantURL string
		wantIn  string
		wantNo  string
	}{
		{
			name: "对面有窗口", holder: "http://127.0.0.1:8788", mode: "window",
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "带回前台",
		},
		{
			name: "对面只有托盘", holder: "http://127.0.0.1:8788/", mode: "browser",
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "默认浏览器",
		},
		{
			name: "对面是纯后端", holder: "http://127.0.0.1:8788", mode: "none",
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "没开桌面入口",
		},
		{
			name: "回话读不懂", holder: "http://127.0.0.1:8788", mode: "wat",
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "不认识的形状",
		},
		{
			// 尾斜杠要去掉再拼路径：留着它会请求 /foo//api/desktop/reveal，
			// 而路由表按精确路径匹配 —— 那是一条永远 404 的接线，日志里只看得见「没把界面带回来」。
			name: "身份里带尾斜杠", holder: "http://127.0.0.1:8788///", mode: "window",
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "带回前台",
		},
		{
			name: "对面没答上", holder: "http://127.0.0.1:8788", postErr: errors.New("connection refused"),
			wantURL: "http://127.0.0.1:8788/api/desktop/reveal", wantIn: "没有把界面带回来",
		},
		{
			name: "身份里没有地址", holder: "", mode: "window",
			wantURL: "", // 一次都不该发出去
			wantIn:  "没有服务地址",
		},
	}
	for _, tc := range cases {
		rec := &recorder{}
		env := wakeEnv{post: func(url string) (string, error) {
			rec.got = url
			if tc.postErr != nil {
				return "", tc.postErr
			}
			return tc.mode, nil
		}}
		msg := wakeRunningInstance(env, tc.holder)
		if !strings.Contains(msg, tc.wantIn) {
			t.Errorf("%s：那句话里该有 %q，实际 %q", tc.name, tc.wantIn, msg)
		}
		if rec.got != tc.wantURL {
			t.Errorf("%s：请求打到了 %q，期望 %q", tc.name, rec.got, tc.wantURL)
		}
	}
}

// TestPostRevealActuallyTalksToTheServer 真发那一段（默认口）不能被假口照不到：
// 方法必须是 POST（路由只挂 POST，发成 GET 是 405 → 用户那边永远是「没带回来」），
// 不许带 Origin（这条口的同源闸门认「无 Origin = 非浏览器的本机客户端」，
// 自己伪造一个 origin 等于把那句口径写歪），且要把对面的 mode 读出来。
func TestPostRevealActuallyTalksToTheServer(t *testing.T) {
	var gotMethod, gotOrigin string
	var gotBodyLen int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotOrigin = r.Header.Get("Origin")
		b, _ := io.ReadAll(r.Body)
		gotBodyLen = int64(len(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"data":{"mode":"window"}}`)
	}))
	defer srv.Close()

	mode, err := postReveal(srv.URL + revealPath)
	if err != nil {
		t.Fatalf("请求本身失败了：%v", err)
	}
	if mode != "window" {
		t.Errorf("没读出对面的 mode，实际 %q", mode)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("方法发成了 %s，路由只挂 POST", gotMethod)
	}
	if gotOrigin != "" {
		t.Errorf("偷带了 Origin=%q：这条口的闸门认的是「本机非浏览器客户端」", gotOrigin)
	}
	if gotBodyLen != 0 {
		t.Errorf("这条口不读请求体，却还是发出了 %d 字节（写成体就等于把语义交给对方去猜）", gotBodyLen)
	}
}

// TestPostRevealFailsLoudlyOnNon200 对面回了 403 也要成为一句能读的话。
// 回空 mode 会被上面那格当成「不认识的模式」，两种错混成一条就查不出是哪一道闸门拦的。
func TestPostRevealFailsLoudlyOnNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"ok":false,"code":"NOT_LOCAL"}`, http.StatusForbidden)
	}))
	defer srv.Close()
	_, err := postReveal(srv.URL + revealPath)
	if err == nil {
		t.Fatal("403 被当成了成功")
	}
	if !strings.Contains(err.Error(), "403") {
		t.Errorf("报错里该带上状态码，实际 %v", err)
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

// TestWakeIsWiredOnlyBehindTheWindowFlag 静态围栏：被拒分支里那一步必须接上，
// 而且**只在 windowOn 为真的那一支里**。
//
// 两半各有一个不接的后果：整条不接 = 用户双击图标仍然什么都没发生（这一族开工前就是那样）；
// 两支都接 = 一个被计划任务拉起来的服务实例会往屏幕上放东西（浏览器或 z 序），
// 而它本来只该写日志。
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
	for _, need := range []string{"if windowOn {", "wakeRunningInstance(", "busyHolder(err)"} {
		if !strings.Contains(seg, need) {
			t.Fatalf("被拒分支里少了 %s：%s", need, seg)
		}
	}
	if strings.Index(seg, "windowOn") > strings.Index(seg, "wakeRunningInstance(") {
		t.Fatal("wakeRunningInstance 排到了 windowOn 判定之前：服务模式的那一次也会去动屏幕")
	}
	if !strings.Contains(seg, "wakeRunningInstance(defaultWakeEnv(), busyHolder(err))") {
		t.Fatalf("被拒分支没用默认口接上唤醒这一步（换装口与真口就此分叉）：\n%s", seg)
	}
	// 反向：不带 --window 那一支里不许出现这一步。
	elseBranch := seg[strings.Index(seg, "} else {"):]
	if strings.Contains(elseBranch, "wakeRunningInstance") {
		t.Fatal("不带 --window 的那一支也去唤醒了对面：命令行拉起来的服务不该碰屏幕")
	}
}
