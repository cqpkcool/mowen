package kb

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// 本文件量「启动那一次要不要动手」这一族。全部拿替身管理器跑：真那一份要 86MB 的 qdrant.exe
// 和一个真端口，而这一族的失败形状全是判据走错分支（该拉时没拉、不该拉时去抢端口），
// 替身恰好把每一支都量得到——包括「Start 被叫了几次」这种只有记账才看得见的形状。

// stubLocal 是一台只记账的管理器：动词各数自己被叫了几次，读数由格子自己填。
// 六个跟这一族无关的动词照实返回零值——它们一旦被自动拉起这条路调到，测试自己会红。
type stubLocal struct {
	status      LocalReading
	statusErr   error
	start       LocalReading
	startErr    error
	statusCalls int
	startCalls  int
	otherCalls  []string
}

func (l *stubLocal) Status(context.Context) (LocalReading, error) {
	l.statusCalls++
	return l.status, l.statusErr
}

func (l *stubLocal) Owned() (int, bool) { return l.status.Pid, l.status.Owned }

func (l *stubLocal) Start(context.Context) (LocalReading, error) {
	l.startCalls++
	return l.start, l.startErr
}

func (l *stubLocal) Stop(context.Context) (LocalReading, error) {
	l.otherCalls = append(l.otherCalls, "Stop")
	return l.status, nil
}

func (l *stubLocal) StopAny(context.Context) (LocalReading, error) {
	l.otherCalls = append(l.otherCalls, "StopAny")
	return l.status, nil
}

func (l *stubLocal) DeleteCollection(context.Context, string) (LocalReading, error) {
	l.otherCalls = append(l.otherCalls, "DeleteCollection")
	return LocalReading{}, nil
}

func (l *stubLocal) CollectionDetail(context.Context, string) (CollectionDetail, error) {
	l.otherCalls = append(l.otherCalls, "CollectionDetail")
	return CollectionDetail{}, nil
}

func (l *stubLocal) CreateCollection(context.Context, string, int) (LocalReading, error) {
	l.otherCalls = append(l.otherCalls, "CreateCollection")
	return LocalReading{}, nil
}

func (l *stubLocal) ClearCollection(context.Context, string) (LocalReading, error) {
	l.otherCalls = append(l.otherCalls, "ClearCollection")
	return LocalReading{}, nil
}

func (l *stubLocal) DeletePoints(context.Context, string, []string) (int, error) {
	l.otherCalls = append(l.otherCalls, "DeletePoints")
	return 0, nil
}

func (l *stubLocal) Probe(context.Context, string) ProbeReading {
	l.otherCalls = append(l.otherCalls, "Probe")
	return ProbeReading{}
}

func (l *stubLocal) ScrollPoints(context.Context, string, string, int, string) (PointPage, error) {
	l.otherCalls = append(l.otherCalls, "ScrollPoints")
	return PointPage{}, nil
}

func TestIsLoopbackBaseURL(t *testing.T) {
	yes := []string{
		"http://127.0.0.1:6333",
		"https://127.0.0.1:6333",
		"  http://127.0.0.1:6333/  ",
		"127.0.0.1:6333", // 少写协议的常见手填形状（见 qdrant/local.go 那句同款实测）
		"http://localhost:6333",
		"LOCALHOST",
		"http://[::1]:6333",
		"http://127.0.0.53:6333", // 整段 127/8 都是回环，不是只有 .1
	}
	for _, s := range yes {
		if !isLoopbackBaseURL(s) {
			t.Errorf("isLoopbackBaseURL(%q) = false，期望 true：这一句判假就意味着启动不拉起，用户看到的是「连不上」", s)
		}
	}
	no := []string{
		"",
		"   ",
		"http://192.168.1.20:6333",
		"http://10.0.0.5:6333",
		"https://qdrant.example.com:6333",
		// 前缀判据在这一列上会放行，而它是一台外部主机：这一格是那条「别拿 HasPrefix」的理由。
		"http://127.0.0.1.evil.example:6333",
		// 带令牌＝云端实例的写法，本程序不该往任何机器上替它起进程。
		"http://user:token@127.0.0.1:6333",
		"unix:/tmp/qdrant.sock",
	}
	for _, s := range no {
		if isLoopbackBaseURL(s) {
			t.Errorf("isLoopbackBaseURL(%q) = true，期望 false：这一句判真就意味着本程序会去抢一个不属于它的端口", s)
		}
	}
}

// TestHostOfBaseURLOutputIsTheGateInput 直接量 hostOfBaseURL 那一截的输出，含「认不出就说认不出」。
//
// 为什么上面那条通过判据量不到它：isLoopbackBaseURL 在下面还有一道 ParseIP / EqualFold，
// 任何带 '@' 的串在那一截本来就不成立 ⇒ 把这一句的 '@' 守卫删掉，上面那条照样绿。
// 但这一句的答案不是只喂给回环判断的：它是「地址那一截到底是什么」的唯一取法（空串、带令牌、
// 形状不认识都必须明说 ok=false），一旦哪天有别处拿它取主机来报地址，缺了这道守卫就是把
// "user:token@127.0.0.1" 当成主机名说出去——症状是一句把令牌端出去的地址。
// 所以这一族在这里钉死它的输出，而不是只钉下游的结论。
func TestHostOfBaseURLOutputIsTheGateInput(t *testing.T) {
	yes := []struct{ raw, host string }{
		{"http://127.0.0.1:6333", "127.0.0.1"},
		{"  http://127.0.0.1:6333/dashboard  ", "127.0.0.1"}, // 路径不属于主机那一截
		{"http://[::1]:6333", "::1"},
		{"127.0.0.1:6333", "127.0.0.1"},
		{"::1", "::1"}, // 裸 IPv6：SplitHostPort 认不出，落到按字面解那一支
		{"LOCALHOST", "LOCALHOST"},
	}
	for _, c := range yes {
		host, ok := hostOfBaseURL(c.raw)
		if !ok || host != c.host {
			t.Errorf("hostOfBaseURL(%q) = (%q, %v)，期望 (%q, true)", c.raw, host, ok, c.host)
		}
	}
	no := []string{"", "   ", "http://", "http://user:token@127.0.0.1:6333", "http://tok@localhost:6333"}
	for _, raw := range no {
		if host, ok := hostOfBaseURL(raw); ok {
			t.Errorf("hostOfBaseURL(%q) 仍然答 ok=true 且主机=%q：空串与带令牌的那两种写法必须说「认不出」，"+
				"下游的 ParseIP 恰好也不认它们，所以删掉守卫时上面那条判据不会红——这一条才会", raw, host)
		}
	}
}

func TestAutoStartPlanThreeGates(t *testing.T) {
	base := DefaultConfig()

	on := base // AutoStart 出厂为真、地址为本机回环
	do, why := autoStartPlan(on)
	if !do || why != "" {
		t.Errorf("出厂配置该放行，实得 do=%v why=%q", do, why)
	}

	off := base
	off.AutoStart = false
	do, why = autoStartPlan(off)
	if do || !strings.Contains(why, "ai.kb.autoStart=false") {
		t.Errorf("关掉旋钮后仍然动手或没点名键名：do=%v why=%q（不点名键名＝用户不知道该去哪儿关）", do, why)
	}

	// 顺序闸①：旋钮关着 + 外部地址 ⇒ 必须报「你关的」，不能报「不是本机」。
	offRemote := base
	offRemote.AutoStart = false
	offRemote.QdrantBaseURL = "http://10.0.0.5:6333"
	if _, why := autoStartPlan(offRemote); !strings.Contains(why, "ai.kb.autoStart=false") {
		t.Errorf("显式关掉的意图被后面那条闸盖过：why=%q", why)
	}

	// 顺序闸②（这一族最容易写歪的一支）：地址为空 ⇒ 必须说「整域关闭」，
	// 不能因为空串解不出主机就报「地址不是本机」——那是一句与用户填的东西无关的话。
	empty := base
	empty.QdrantBaseURL = ""
	do, why = autoStartPlan(empty)
	if do || !strings.Contains(why, "整域关闭") {
		t.Errorf("空地址没落到「域关闭」那一句：do=%v why=%q", do, why)
	}

	remote := base
	remote.QdrantBaseURL = "https://qdrant.example.com:6333"
	do, why = autoStartPlan(remote)
	if do || !strings.Contains(why, "不是本机回环") {
		t.Errorf("外部地址没被拦住：do=%v why=%q", do, why)
	}
	// 那句解释必须把地址原样带出来：用户改过这一行、改成了别的机器，看到的却是一句没有地址的
	// 「不是本机」，只能回头把配置再读一遍才知道程序说的是哪一台。
	if !strings.Contains(why, "qdrant.example.com") {
		t.Errorf("拦下时没报出那个地址：why=%q", why)
	}
}

func TestAutoStartLocalSkipsWhenAlreadyAnswering(t *testing.T) {
	cfg := DefaultConfig()
	l := &stubLocal{status: LocalReading{BaseURL: cfg.QdrantBaseURL, Reachable: true, Version: "1.19.2", Pid: 4321}}
	svc := NewServiceWithLocal(cfg, nil, l)
	msg, err := svc.AutoStartLocal(context.Background())
	if err != nil {
		t.Errorf("已在应答时不该报错：%v", err)
	}
	if l.startCalls != 0 {
		t.Errorf("向量库本来就在应答，还是叫了 Start（叫了 %d 次）：%s", l.startCalls, msg)
	}
	if !strings.Contains(msg, "不重复拉起") {
		t.Errorf("那句实话没出现：%q", msg)
	}
	// 「是不是我们起的」必须说清楚：这一句是用户判断「退出时它会不会跟着停」的唯一线索。
	if !strings.Contains(msg, "不是本程序起的") {
		t.Errorf("没说明应答者是别人起的：%q", msg)
	}
	if len(l.otherCalls) != 0 {
		t.Errorf("启动这一趟碰了别的动词（写侧动作）：%v", l.otherCalls)
	}
}

func TestAutoStartLocalStartsExactlyOnce(t *testing.T) {
	cfg := DefaultConfig()
	l := &stubLocal{
		status: LocalReading{BaseURL: cfg.QdrantBaseURL, Reachable: false, Reason: "端口没人应答"},
		start: LocalReading{
			BaseURL: cfg.QdrantBaseURL, Reachable: true, Owned: true, Pid: 909, Version: "1.19.2",
			Collections: []CollectionInfo{{Name: "mowen_kb", PointsCount: 639}, {Name: "other", PointsCount: 11}},
		},
	}
	svc := NewServiceWithLocal(cfg, nil, l)
	msg, err := svc.AutoStartLocal(context.Background())
	if err != nil {
		t.Fatalf("拉起成功却返回了错误：%v（%s）", err, msg)
	}
	if l.startCalls != 1 {
		t.Fatalf("Start 被叫了 %d 次，期望恰好 1 次", l.startCalls)
	}
	if l.statusCalls != 1 {
		t.Errorf("Status 被叫了 %d 次，期望 1 次：先检测再动手是这一族的全部承诺", l.statusCalls)
	}
	for _, want := range []string{"已自动拉起", "909", "1.19.2", "集合 2 个", "向量点 650 条"} {
		if !strings.Contains(msg, want) {
			t.Errorf("那句日志少了 %q：%s", want, msg)
		}
	}
}

// TestAutoStartLocalOwningAfterStartMeansCloseReapsIt 起成功之后管理器必须留在句柄上——
// 用户拍的那条「跟着应用退出停掉」全靠这一步（Service.Close 只认构造过的 local）。
func TestAutoStartLocalOwningAfterStartMeansCloseReapsIt(t *testing.T) {
	cfg := DefaultConfig()
	l := &stubLocal{start: LocalReading{Owned: true, Pid: 1}}
	svc := NewServiceWithLocal(cfg, nil, l)
	if _, err := svc.AutoStartLocal(context.Background()); err != nil {
		t.Fatalf("%v", err)
	}
	if got := svc.Local(); got != Local(l) {
		t.Fatal("自动拉起用的不是句柄上那一份管理器：孩子会被记在第二份账上，退出时就收不回来")
	}
}

func TestAutoStartLocalFailureKeepsTheReason(t *testing.T) {
	cfg := DefaultConfig()
	l := &stubLocal{
		status: LocalReading{BaseURL: cfg.QdrantBaseURL},
		// 实现类那句原话的形状：盘上没有那份程序。
		startErr: errors.New("找不到本机 Qdrant 程序：X:/nope/qdrant.exe"),
	}
	svc := NewServiceWithLocal(cfg, nil, l)
	msg, err := svc.AutoStartLocal(context.Background())
	if err == nil {
		t.Fatal("拉起失败必须返回错误，否则日志里只会留下一句成功形状的话")
	}
	for _, want := range []string{"找不到本机 Qdrant 程序", "自动拉起本机向量库失败", "Qdrant 管理"} {
		if !strings.Contains(msg, want) {
			t.Errorf("那句失败的话少了 %q：%s（实现类的原话必须整段带出来，「启动失败」四个字不告诉用户为什么）", want, msg)
		}
	}
}

// TestAutoStartPlanBlockedNeverConstructsLocal 三条闸拦下来的那一路连管理器都不许构造：
// 构造过就等于退出时会走一次 Stop 的收回路径，而这一族承诺的是「不动向量库进程」。
func TestAutoStartPlanBlockedNeverConstructsLocal(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AutoStart = false
	svc := NewService(cfg, nil)
	msg, err := svc.AutoStartLocal(context.Background())
	if err != nil {
		t.Fatalf("关掉旋钮不是失败：%v（%s）", err, msg)
	}
	if svc.m.local != nil {
		t.Error("判据拦下却仍然构造了管理器：退出路径会跟着多走一次 Stop")
	}
	if !strings.Contains(msg, "ai.kb.autoStart=false") {
		t.Errorf("那句实话没出现：%q", msg)
	}
}

// TestAutoStartLocalNilService 未装配（nil 接收者）不许 panic，也不许报成败——
// 这一族的统一口径见 service.go 的 notAssembled。
func TestAutoStartLocalNilService(t *testing.T) {
	var svc *Service
	msg, err := svc.AutoStartLocal(context.Background())
	if err != nil {
		t.Errorf("未装配不该算拉起失败：%v", err)
	}
	if !strings.Contains(msg, notAssembled) {
		t.Errorf("没说「未装配」：%q", msg)
	}
}
