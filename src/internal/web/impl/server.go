// Package impl web 层 HTTP 服务实现（对应 Java com.mowen.chatroom.web.impl.JdkWebServer）。
//
// Java 用 com.sun.net.httpserver.HttpServer；Go 侧等价替换为标准库 net/http + http.ServeMux。
//
// 注意线程模型：每条 SSE 连接会独占一个 goroutine 直到对话结束，因此 handler 内不得
// 用固定大小的 worker 池——net/http 默认按连接起 goroutine，天然满足「可扩张」要求。
package impl

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// Server 基于 net/http 的 HTTP 服务实现。
type Server struct {
	host   string
	port   int
	srv    *http.Server
	ln     net.Listener
	onStop func()
	mu     sync.Mutex
	// serveDone 在 Serve 那个协程返回后关闭。Stop 拿它做「HTTP 真的停了」的收据：
	// 只 Close 而不等，Stop 返回时可能还有一个协程挂在旧 listener 上，
	// 那时「已经调过 Stop」与「服务已停」不是一回事。
	serveDone chan struct{}
	// stopped 让 Stop 幂等。刻意不置空 ln：收尾之后 BaseURL() 仍要说得出刚才那个地址
	// （托盘菜单那一行收得很早，但「已停止」那句日志与任何晚到的状态读取都要用它）。
	stopped bool
}

const (
	// stopGrace 优雅关闭预算：给在飞请求一次收尾的机会。
	//
	// 这一档几乎总会被耗尽，原因是页面常驻一条 EventSource（/api/status-stream，全页生命周期），
	// 它永远不会 idle，而 Shutdown 等的是「所有连接变 idle 或关闭」。耗尽不是失败 ——
	// 兜底是 Stop 里紧跟的那句 Close。
	stopGrace = 2 * time.Second
	// stopServeWait 等 Serve 协程退出的上限。它通常立刻返回（Close 不 handler 的账），
	// 设上限是为了让 Stop 自己永远有界：一次卡住不该把整条退出链挂死。
	stopServeWait = 3 * time.Second
	// stopProbeWait / stopProbeEvery 端口复查：收完之后再问一次「这个口还有人应答吗」。
	// 这是整段里唯一一句**看得见**的判据 —— 前面几步都只是「该做的都做了」。
	stopProbeWait = 1 * time.Second
	stopProbeEvery = 100 * time.Millisecond
)

// New 构造。handler 通常为 web 层的 Router（实现 http.Handler）。
// onStop 为关闭钩子（可为 nil），对应 Java JdkWebServer 的 onStop（用于关闭 WorkerHandler 线程池）。
func New(host string, port int, handler http.Handler, onStop func()) *Server {
	return &Server{
		host: host,
		port: port,
		// 【安全】补齐服务端超时护栏。早期实现只设了 Handler，
		// 缺少 ReadHeaderTimeout 时 Slowloris 慢头攻击可长期占用连接直到耗尽资源。
		// 刻意**不设** WriteTimeout：SSE 是长连接流式响应，写超时会把它切断。
		srv: &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 15 * time.Second,
			ReadTimeout:       60 * time.Second,
			IdleTimeout:       180 * time.Second,
			MaxHeaderBytes:    1 << 20, // 1MB
		},
		onStop: onStop,
	}
}

// Start 绑定端口并在后台开始服务（非阻塞，对齐 Java HttpServer.start() 的语义）。
//
// 端口绑定是同步的：占用/权限错误立即返回，且返回后 Port() / BaseURL() 已可用。
// 端口取 0 时由系统分配。调用方需要阻塞驻留时自行等待信号（见 cmd/server）。
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", net.JoinHostPort(s.host, strconv.Itoa(s.port)))
	if err != nil {
		return common.WrapBizError("BIND_FAILED", "HTTP 服务启动失败，端口可能被占用: "+net.JoinHostPort(s.host, strconv.Itoa(s.port)), err)
	}
	s.mu.Lock()
	s.ln = ln
	s.serveDone = make(chan struct{})
	done := s.serveDone
	s.mu.Unlock()
	go func() {
		defer close(done)
		// Serve 在 Shutdown / Close 后返回 ErrServerClosed，属正常收尾，不记错。
		if err := s.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			common.LogOf("JdkWebServer").Warn("HTTP 服务异常退出: " + err.Error())
		}
	}()
	common.LogOf("JdkWebServer").Info("服务已启动: " + s.BaseURL())
	return nil
}

// Stop 停掉 HTTP 服务并执行 onStop 钩子（关闭任务线程池等）。
//
// 「停掉」是这一步的全部要义，所以收尾是三道而不是一道：
//  1. Shutdown —— 给在飞请求一次收尾的机会（有界：stopGrace）；
//  2. Close —— Shutdown 到点撒手时**不会**关掉还活着的连接，页面那条 SSE 就属于这一类。
//     只有 Close 会。少了这一句，「退出」在真机上的形状是：监听关了、连接还在，
//     于是每次退出都白等满 2s，而 HTTP 并没有真的停。
//  3. 等 Serve 协程返回 —— 拿到「没有协程再挂在这个 listener 上」的收据。
//
// 全程有界，且幂等（重复调用安全：第二次直接返回，钩子只跑一次）。
// stopped 不回退：http.Server 一旦 Shutdown 就不能再 Serve，Start→Stop→Start 不是
// 本进程支持的形状，留着这个闩正好让第二趟停变成一次空操作而不是「假装又收了一遍」。
func (s *Server) Stop() {
	addr := s.BaseURL() // 收尾日志里那句地址要在 Stop 之后仍读得出，故不置空 ln
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	hook := s.onStop
	s.onStop = nil // 幂等：钩子只跑一次
	ln := s.ln
	done := s.serveDone
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), stopGrace)
	graceErr := s.srv.Shutdown(ctx)
	cancel()
	// 无条件收一次：Shutdown 干净收完时 Close 是空操作，没收完时它就是那道兜底。
	_ = s.srv.Close()
	if ln != nil {
		_ = ln.Close()
	}

	if done != nil {
		select {
		case <-done:
		case <-time.After(stopServeWait):
			common.LogOf("JdkWebServer").Warnf("HTTP 服务协程在关闭后 %v 内仍未退出（%s）："+
				"还有请求卡在 handler 里没回来", stopServeWait, addr)
		}
	}

	if graceErr != nil {
		common.LogOf("JdkWebServer").Infof("HTTP 优雅关闭未在 %v 内收完，已强制结束剩余连接（%s）", stopGrace, addr)
	}
	if s.stillAnswering(addr) {
		common.LogOf("JdkWebServer").Warnf("HTTP 服务已收完，但 %s 仍在应答：这个口还被别的进程占着，"+
			"下一次启动会撞 BIND_FAILED", addr)
	}

	if hook != nil {
		func() {
			defer func() { _ = recover() }() // 钩子异常不冒泡，保证 Stop 始终收尾
			hook()
		}()
	}
	common.LogOf("JdkWebServer").Info("HTTP 服务已停止: " + addr)
}

// stillAnswering 问一次「这个地址还有人应答吗」。
//
// 只读：拨一下就被拒（或超时）才算真的没人听，因此绝不会给出假警报，
// 只在「服务绑的是某个具体网卡」那种形态下可能漏报（拨 127.0.0.1 本来就打不到它）——
// 漏报只是少一句警告，比每次退出都喊狼来了划算。
func (s *Server) stillAnswering(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "0" {
		return false
	}
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	target := net.JoinHostPort(host, port)
	deadline := time.Now().Add(stopProbeWait)
	for {
		c, err := net.DialTimeout("tcp", target, stopProbeEvery)
		if err == nil {
			_ = c.Close()
			return true // 还有人在听 —— 那不是我们了，是别人占着这个口
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(stopProbeEvery)
	}
}

// Port 实际监听端口（端口 0 时为系统分配值）。
func (s *Server) Port() int {
	s.mu.Lock()
	ln := s.ln
	s.mu.Unlock()
	if ln != nil {
		if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
			return tcp.Port
		}
	}
	return s.port
}

// BaseURL 服务基址。
func (s *Server) BaseURL() string {
	host := s.host
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%d", host, s.Port())
}

var _ services.WebServer = (*Server)(nil)
