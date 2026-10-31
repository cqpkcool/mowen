package kb

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

// 启动时自动拉起本机向量库（ai.kb.autoStart，2026-10-12 用户裁定：「程序启动时需要检测 Qdrant
// 是否启动。如果没有启动则启动 Qdrant」，同日拍定三条口径：默认开、只在本机回环地址才拉、
// 跟着应用退出停掉）。
//
// 为什么判据要收在这一层而不是装配点：三条闸全是「这台机器的地址与旋钮」的领域判断，
// 写进 internal/app 就等于把知识库的口径搬到消费方去，而那边既没有 Config 也没有 Local，
// 只能靠 handler 式的 nil 判断补一份——那正是本族一直在消灭的「两处各说一套」。
//
// 为什么退出侧不需要新代码：拉起走的是 Service.Local()，管理器一旦被构造过，
// Service.Close() 就会带着 5 秒上限去 Stop 那一份孩子（见 service.go 顶上那段口径），
// 而 Stop 只认 owned——「我们起的孩子我们收，用户自己起的那份绝不碰」是既有纪律，
// 这一族只是第一次让那条路在每次启动都走到。

// AutoStartBudget 启动那一次「检测＋拉起」的墙钟上限。
//
// 它必须**大于**实现类等就绪的上限（qdrant/local.go 的 startWait = 20 秒）：这一头先到点会把
// ctx 取消，正在等的 Start 于是报「没就绪」而那个孩子其实起来了——留下的正是一个
// 「日志说失败、端口却在应答」的对不上账。多给的那四十秒用在探测与慢盘上的冷启动。
const AutoStartBudget = 60 * time.Second

// isLoopbackBaseURL 判「这个地址说的是不是本机」。
//
// 只认字面量，不做 DNS 解析：解析一次就要联网（本机上一次 DNS 查询能到几百毫秒），
// 而把一个叫 qdrant 的内网主机名解成 127.0.0.1 再去起进程，得到的不是「用户在指本机」
// 而是「我们替他猜了一层」——猜错的代价是在别人那台机器旁边多了一个监听者。
//
// 必须逐段解析而不是拿前缀比：`http://127.0.0.1.example.com` 以 127.0.0.1 开头，
// 却完完全全是一台外部主机。字符串前缀在这一列上是错的判据，不是「还不够严」。
func isLoopbackBaseURL(raw string) bool {
	host, ok := hostOfBaseURL(raw)
	if !ok {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	// ParseIP 认不出带百分号的接口号（fe80::1%eth0 那种），它本来也不是回环。
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// hostOfBaseURL 从一份地址里取出主机那一截，取不出（空串、带令牌、形状不认识）就返回 ok=false。
//
// 带 userinfo 的那一种（`http://user:pass@host`）按「不认识」处理是刻意的：那一行是云端实例的
// 写法，本程序只该管本机那一份，不该因为目的地恰好解成回环就往那儿起一个本地进程。
func hostOfBaseURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	// 路径、查询串、锚点都不属于主机那一截。
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if strings.Contains(s, "@") || s == "" {
		return "", false
	}
	// 先按「带端口」拆：这一支同时认 `[::1]:6333` 与 `127.0.0.1:6333`，
	// 而裸 IPv6（`::1`，没有端口也没有方括号）在这里会报错，落到下面那一支按字面解。
	if host, _, err := net.SplitHostPort(s); err == nil {
		return host, true
	}
	return strings.Trim(strings.TrimSpace(s), "[]"), true
}

// autoStartPlan 三条闸，顺序是承重的：
//
//  1. 旋钮本身（用户的显式意图，最外层，必须先判）；
//  2. 地址为空＝整个知识库域关闭——它排在回环那一条**前面**，否则空地址会先撞上
//     「地址不是本机」，用户听到的是一句与自己填的东西无关的话（空串解不出主机，
//     hostOfBaseURL 给的是 false，而那不代表「这是一台别的机器」）；
//  3. 地址不是本机 ⇒ 本程序没有资格往这台机器上塞一个进程。
//
// 三条都只说「为什么不动」，不动手才是这一族的默认形状：任何一条判不准都当成不动。
func autoStartPlan(c Config) (do bool, why string) {
	if !c.AutoStart {
		return false, "已关掉自动拉起（ai.kb.autoStart=false），本次启动不动向量库进程"
	}
	base := strings.TrimSpace(c.QdrantBaseURL)
	if base == "" {
		return false, "未配置向量库地址（ai.kb.qdrantBaseUrl 为空），知识库整域关闭，没有要拉起的进程"
	}
	if !isLoopbackBaseURL(base) {
		return false, fmt.Sprintf("向量库地址 %s 不是本机回环——本程序只拉起随它一起装在这台机器上的那份向量库，"+
			"不会替别的机器起进程（要去别的机器上起，请回到那台机器上启动它）", base)
	}
	return true, ""
}

// autoStartLocal 是 AutoStartLocal 的实现体，拆出来只为让「起了之后说什么」能被替身量到
// （Service 那条路径要真管理器、真 86MB 程序，见 autostart_test.go 顶上那句）。
// 只在判据放行之后才被调用，所以它自己不再判三条闸。
func (s *Service) autoStartLocal(ctx context.Context, l Local) (string, error) {
	reading, statusErr := l.Status(ctx)
	if reading.Reachable {
		who := "不是本程序起的"
		if reading.Owned {
			who = "本程序起的"
		}
		return fmt.Sprintf("向量库 %s 已在应答（%s，PID %d，版本 %s），不重复拉起",
			reading.BaseURL, who, reading.Pid, reading.Version), statusErr
	}
	// 到这里才动手：Start 自己还有一道「端口上已经有人听 ⇒ 不拉第二个」的闸（见实现类），
	// 所以 Status 这一眼就算读错了也不会变成「起了两个」。
	started, err := l.Start(ctx)
	if err != nil {
		return fmt.Sprintf("自动拉起本机向量库失败：%v（地址 %s，手动启动的那一枚钮在「更多 → Qdrant 管理」里）",
			err, reading.BaseURL), err
	}
	return fmt.Sprintf("已自动拉起本机向量库：%s（PID %d，版本 %s，集合 %d 个，向量点 %d 条）",
		started.BaseURL, started.Pid, started.Version, len(started.Collections), totalPoints(started.Collections)), nil
}

// AutoStartLocal 启动时那一次「检测＋按需拉起」，返回一句能直接进日志的人话。
//
// 它必须跑在后台协程里（调用点见 app/impl.go 那句注释）：等就绪最长 20 秒，放在 Build() 上
// 就是「端口迟迟不建、界面开不出来」，而那二十秒本来就发生在用户看不见的地方。
//
// 返回值里的 error 只在「决定要拉且拉失败」时非空：三条闸拦下来的那种「不动」是本族按用户意图
// 的正常结果，把它做成 error 会让每次正常启动的日志都带一句失败。
func (s *Service) AutoStartLocal(ctx context.Context) (string, error) {
	if s == nil {
		return notAssembled + "，本次启动没有自动拉起向量库这一步", nil
	}
	do, why := autoStartPlan(s.m.rootCfg)
	if !do {
		// 连管理器都不构造：构造过就等于退出时会走一次 Stop 的收回路径，而这一路承诺的是「不动进程」。
		return why, nil
	}
	return s.autoStartLocal(ctx, s.Local())
}

func totalPoints(cols []CollectionInfo) int {
	n := 0
	for _, c := range cols {
		n += c.PointsCount
	}
	return n
}
