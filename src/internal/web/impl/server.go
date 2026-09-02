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
}

// New 构造。handler 通常为 web 层的 Router（实现 http.Handler）。
// onStop 为关闭钩子（可为 nil），对应 Java JdkWebServer 的 onStop（用于关闭 WorkerHandler 线程池）。
func New(host string, port int, handler http.Handler, onStop func()) *Server {
	return &Server{
		host:   host,
		port:   port,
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
	s.mu.Unlock()
	go func() {
		// Serve 在 Shutdown 后返回 ErrServerClosed，属正常收尾，不记错。
		if err := s.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			common.LogOf("JdkWebServer").Warn("HTTP 服务异常退出: " + err.Error())
		}
	}()
	common.LogOf("JdkWebServer").Info("服务已启动: " + s.BaseURL())
	return nil
}

// Stop 优雅关闭：先停 HTTP 接入，再执行 onStop 钩子（关闭任务线程池等）。
func (s *Server) Stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
	s.mu.Lock()
	ln := s.ln
	hook := s.onStop
	s.onStop = nil // 幂等：钩子只跑一次
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	if hook != nil {
		func() {
			defer func() { _ = recover() }() // 钩子异常不冒泡，保证 Stop 始终收尾
			hook()
		}()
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
