// Package impl 模型层实现：OpenAI 兼容协议客户端、DeepSeek 客户端、离线回声客户端、工厂。
package impl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// log 模块级 logger。
var log = common.LogOf("OpenAiCompatClient")

// RequestHook 请求发送前的供应商级归一化钩子（如 DeepSeek 的 reasoning_effort 取值收敛）。
type RequestHook func(req *model.ChatRequest)

// businessHttpError 4xx：请求本身有问题，重试无意义。
type businessHttpError struct{ msg string }

func (e *businessHttpError) Error() string { return e.msg }

// OpenAiCompatClient OpenAI 兼容协议客户端（DeepSeek / vLLM / Ollama / OpenAI 通用）基类。
//
// 覆盖三件容易踩坑的事：
//  1. reasoning_content：流式与非流式都单独提取，assistant 消息回传时原样带回，
//     否则 DeepSeek thinking 模式报 reasoning_content ... must be passed back。
//  2. tool_calls 增量合并：流式分片按 index 累积 name / arguments，不能按到达顺序拼接。
//  3. XML 兜底：部分本地后端不支持原生 function calling，会把工具调用写在正文里，
//     此时从 <tool_call>{...}</tool_call> 中解析补齐。
//
// 各供应商以独立构造器形式存在（如 NewDeepSeekClient），通过 kindValue / reqHook 注入差异，
// 避免把所有供应商塞进单一工厂类（对齐 mowen-core 架构）。
type OpenAiCompatClient struct {
	cfg       config.ModelConfig
	kindValue string
	reqHook   RequestHook
	client    *http.Client
}

// NewOpenAiCompatClient 构造 OpenAI 兼容客户端。
func NewOpenAiCompatClient(cfg config.ModelConfig) *OpenAiCompatClient {
	if strings.TrimSpace(cfg.Provider) == "" {
		cfg.Provider = "openai"
	}
	c := &OpenAiCompatClient{cfg: cfg, kindValue: "openai"}
	c.client = c.newHTTPClient()
	return c
}

// Kind 供应商标识。
func (c *OpenAiCompatClient) Kind() string { return c.kindValue }

// Model 当前使用的模型名。
func (c *OpenAiCompatClient) Model() string { return c.cfg.Model }

// Endpoint 调用端点（用于调用追踪 / 探活展示）。
func (c *OpenAiCompatClient) Endpoint() string { return c.cfg.Endpoint() }

// ------------------------------------------------------------ 非流式

func (c *OpenAiCompatClient) Chat(req *model.ChatRequest) (*model.ChatResponse, error) {
	if err := c.validateApiKey(); err != nil {
		return nil, err
	}
	c.applyDefaults(req)
	req.Stream = false
	t0 := time.Now()
	body, err := c.withRetry(nil, func() (string, error) {
		return c.postJson(c.cfg.Endpoint(), req.ToJSON().JSON(), false, nil)
	}, true)
	if err != nil {
		return nil, err
	}
	resp, err := parseFull(body)
	if err != nil {
		return nil, err
	}
	resp.LatencyMs = time.Since(t0).Milliseconds()
	salvageXmlToolCalls(resp)
	return resp, nil
}

// ------------------------------------------------------------ 流式

func (c *OpenAiCompatClient) ChatStream(req *model.ChatRequest, listener spi.StreamListener) (*model.ChatResponse, error) {
	if err := c.validateApiKey(); err != nil {
		return nil, err
	}
	c.applyDefaults(req)
	req.Stream = true
	if listener == nil {
		listener = spi.NopStreamListener{}
	}
	t0 := time.Now()
	acc := newStreamAccumulator(listener)
	// 传 acc.cancelled：重试间隙可被用户「停止」中断（早期实现会一路重试到底）
	_, err := c.withRetry(acc.cancelled, func() (string, error) {
		acc.reset()
		return c.postJson(c.cfg.Endpoint(), req.ToJSON().JSON(), true, acc)
	}, false)
	if err != nil {
		return nil, err
	}
	resp := acc.toResponse()
	resp.LatencyMs = time.Since(t0).Milliseconds()
	salvageXmlToolCalls(resp)
	return resp, nil
}

// ------------------------------------------------------------ 探活

func (c *OpenAiCompatClient) ListModels() (jsonx.Object, error) {
	url := joinURL(c.cfg.BaseURL, "/models")
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.cfg.APIKey))
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, errors.New("HTTP " + strconv.Itoa(resp.StatusCode) + " " + snippet(string(b)))
	}
	o := jsonx.ParseObject(string(b))
	if o == nil {
		return jsonx.NewObject(), nil
	}
	return o, nil
}

// ------------------------------------------------------------ 请求执行

// validateApiKey 在发起请求前校验密钥状态：仅拦截掩码占位符（含 ****）这一被污染的非法状态，
// 提前返回明确错误，替代原先静默 401（根因 #1 的最后一道防线）。
// 注意：空串不拦截——无鉴权的本地服务（如本地 Ollama）本就合法，且单测依赖空 key 走真实 HTTP；
// 空串交由网络层返回真实错误即可。
func (c *OpenAiCompatClient) validateApiKey() error {
	k := strings.TrimSpace(c.cfg.APIKey)
	if strings.Contains(k, "****") {
		return fmt.Errorf("API Key 已被掩码占位符覆盖（当前值为 %s，不是真实密钥）：请在员工设置 → 模型配置中重新填写真实 API Key", config.MaskKey(k))
	}
	return nil
}

func (c *OpenAiCompatClient) applyDefaults(req *model.ChatRequest) {
	if req.Model == "" {
		req.Model = c.cfg.Model
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = c.cfg.MaxTokens
	}
	req.Thinking = req.Thinking || c.cfg.Thinking
	// 推理强度：请求未指定（空串）时继承默认模型配置
	if req.ReasoningEffort == "" {
		req.ReasoningEffort = c.cfg.ReasoningEffort
	}
	// 供应商级预处理钩子：此时 req 已完成「显式值 → 默认配置继承」解析，
	// 是归一化最终生效值的唯一可靠位置（显式值与继承值都覆盖）。
	if c.reqHook != nil {
		c.reqHook(req)
	}
}

// maxRetryAttemptsCap 重试总次数的硬上限。
//
// 早期实现直接取 `cfg.MaxRetries + 1` 且 pickPositive 无任何上限，
// 配 100 次重试时固定退避累计可阻塞约 25 分钟，期间用户点「停止」也无法中断。
const maxRetryAttemptsCap = 5

// maxRetryBackoffMs 单次退避上限，避免退避线性无封顶地增长。
const maxRetryBackoffMs = 3000

// withRetry 网络类失败重试；4xx 业务错误不重试（重试也只会再错一次）。
// allowRetry=false 用于流式调用：一旦失败直接抛出，避免重试重复向前端推帧造成 token 错乱。
//
// stop 为可选取消探测（流式路径传 acc.cancelled）：每次重试前先检查，
// 用户点「停止」时能立刻跳出重试循环，而不是把整轮重试跑完。
func (c *OpenAiCompatClient) withRetry(stop func() bool, call func() (string, error), allowRetry bool) (string, error) {
	attempts := 1
	if allowRetry {
		attempts = maxInt(1, c.cfg.MaxRetries+1)
		// 重试总次数硬上限：默认 maxRetryAttemptsCap，模型可经 model.maxRetryAttemptsCap 覆盖（<=0 回落默认）。
		cap := c.cfg.MaxRetryAttemptsCap
		if cap <= 0 {
			cap = maxRetryAttemptsCap
		}
		if attempts > cap {
			attempts = cap
		}
	}
	var lastErr error
	// done 用于通知 stopWait 探针：withRetry 已结束（成功/失败/4xx），避免 goroutine 泄漏。
	done := make(chan struct{})
	defer close(done)
	for i := 0; i < attempts; i++ {
		if i > 0 && stop != nil && stop() {
			return "", errors.New("模型调用已取消")
		}
		out, err := call()
		if err == nil {
			return out, nil
		}
		var biz *businessHttpError
		if errors.As(err, &biz) {
			return "", err // 4xx，不重试
		}
		lastErr = err
		if i < attempts-1 {
			log.Warnf("模型调用失败，重试 %d/%d：%s", i+1, attempts-1, err.Error())
			// 指数退避并封顶：封顶值默认 maxRetryBackoffMs，模型可经 model.retryBackoffMs 覆盖（<=0 回落默认）。
			// 原实现为固定 300ms×i 线性增长、无封顶。
			backoff := 300 * time.Duration(i+1) * time.Millisecond
			backoffCap := c.cfg.RetryBackoffMs
			if backoffCap <= 0 {
				backoffCap = maxRetryBackoffMs
			}
			if backoff > time.Duration(backoffCap)*time.Millisecond {
				backoff = time.Duration(backoffCap) * time.Millisecond
			}
			select {
			case <-time.After(backoff):
			case <-c.stopWait(stop, done):
				return "", errors.New("模型调用已取消")
			}
		}
	}
	if lastErr == nil {
		return "", errors.New("模型调用失败")
	}
	return "", lastErr
}

// stopWait 把 stop 探测包装成 channel，便于与退避计时器一起 select。
// stop 为 nil 或 withRetry 已结束时（done 关闭），探针 goroutine 会立即退出，避免泄漏。
func (c *OpenAiCompatClient) stopWait(stop func() bool, done <-chan struct{}) <-chan struct{} {
	ch := make(chan struct{})
	if stop == nil {
		return ch
	}
	if stop() {
		close(ch)
		return ch
	}
	go func() {
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if stop() {
					close(ch)
					return
				}
			}
		}
	}()
	return ch
}

func (c *OpenAiCompatClient) postJson(url, payload string, stream bool, acc *streamAccumulator) (string, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if acc != nil {
		// 用户显式停止（acc.cancelled）时即时取消上游 HTTP 请求，避免传输层读协程在 body 未排空时滞留。
		// 与 readSSE 的取消信号保持一致，不改变任何对外行为。
		go func() {
			ticker := time.NewTicker(150 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if acc.cancelled() {
						cancel()
						return
					}
				}
			}
		}()
	}
	req, err := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.cfg.APIKey))
	}
	// 流式请求使用无总超时客户端（超时策略改为 readSSE 内的逐行无数据超时）
	httpClient := c.client
	if stream {
		httpClient = c.newStreamingHTTPClient()
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(resp.Body)
		msg := "HTTP " + strconv.Itoa(resp.StatusCode) + " " + snippet(string(errBody))
		if resp.StatusCode < 500 {
			return "", &businessHttpError{msg}
		}
		return "", errors.New(msg)
	}
	if !stream {
		b, e := io.ReadAll(resp.Body)
		return string(b), e
	}
	if acc == nil {
		return "", nil
	}
	// 流式空闲超时取值：sseIdleMs（内容感知，独立配置，对齐 grok-build 默认 idle_timeout_secs=300）。
	// 不回退 timeoutMs：timeoutMs 是「非流式总耗时上限」，流式 idle 是独立维度，混用会导致
	// 配了 120s timeoutMs 的 worker 在模型思考 >120s 时被误杀。
	idleTo := c.cfg.SseIdleMs
	if idleTo <= 0 {
		idleTo = 900000 // 兜底 900s（15min）无内容超时：容忍模型长思考 / 长工具结果，避免误杀多步长任务
	}
	// 线路静默看门狗：只要线路仍有任何字节（含 keepalive 心跳）就续命；仅当「整条连接
	// 彻底无字节」持续超时才判定死连接（TCP 半开 / 代理卡死 / 对端崩溃但连接未断）。
	// 默认 >= 内容超时 *3 且不低于 900s，避免误杀正常长思考；worker 可经 wireIdleMs 覆盖。
	wireTo := c.cfg.WireIdleMs
	if wireTo <= 0 {
		wireTo = idleTo * 3
		if wireTo < 900000 {
			wireTo = 900000
		}
	}
	if err := readSSE(resp.Body, acc, idleTo, wireTo, cancel); err != nil {
		return "", err
	}
	return "", nil
}

func (c *OpenAiCompatClient) newHTTPClient() *http.Client {
	to := c.cfg.TimeoutMs
	if to <= 0 {
		to = 600000 // 兜底 600s：与 model.timeoutMs 默认保持一致（见 model-default-specs.properties）
	}
	// 私有/回环 LLM 端点强制直连，不穿代理：
	// 服务进程常从运行环境继承 HTTP_PROXY（如本机 transit 代理），
	// 把内网模型网关（192.168.x / 10.x / 127.x）误路由到代理后会间歇返回 404 Not Found。
	// 公网端点（api.openai.com 等）仍尊重环境代理，不改变既有行为。
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = proxyFuncFor(c.cfg.BaseURL)
	return &http.Client{Timeout: time.Duration(to) * time.Millisecond, Transport: transport}
}

// proxyFuncFor 返回一个 http.Transport 的 Proxy 函数：
// 目标为私有/回环地址时返回 nil（直连），否则沿用环境代理（http.ProxyFromEnvironment）。
func proxyFuncFor(baseURL string) func(*http.Request) (*url.URL, error) {
	host := hostOf(baseURL)
	if isPrivateOrLoopback(host) {
		return nil
	}
	return http.ProxyFromEnvironment
}

func hostOf(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		// 退化处理：直接取第一个 ':' 之前的主机部分
		if i := strings.Index(baseURL, "://"); i >= 0 {
			rest := baseURL[i+3:]
			if j := strings.IndexAny(rest, ":/"); j >= 0 {
				return rest[:j]
			}
			return rest
		}
		return baseURL
	}
	return u.Hostname()
}

// isPrivateOrLoopback 判断主机是否为私有/回环/链路本地地址（RFC1918、127/8、::1 等）。
// 这类内网 LLM 网关几乎不应经外部代理访问。
func isPrivateOrLoopback(host string) bool {
	h := strings.TrimSpace(host)
	if i := strings.LastIndex(h, ":"); i >= 0 {
		h = h[:i] // 去掉端口
	}
	if h == "localhost" || h == "::1" || h == "" {
		return true
	}
	ip := net.ParseIP(h)
	if ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
	}
	// 无法解析为 IP 的主机名（如内网域名）：保守地按私有处理，强制直连。
	return true
}

// newStreamingHTTPClient 创建无总超时的 HTTP 客户端（用于流式请求）。
// 流式模式使用「无数据超时」策略：只要持续收到数据就不算超时，
// 只有超过 idleTimeoutMs 没收到任何数据才触发超时（在 readSSE 中逐行重置 deadline）。
func (c *OpenAiCompatClient) newStreamingHTTPClient() *http.Client {
	return &http.Client{
		Timeout:   0,                  // 不限制总耗时
		Transport: c.client.Transport, // 复用同一 transport（连接池/TLS）
	}
}

// readSSE 逐行读取 SSE；listener.Cancelled() 为 true 时立刻中断。
//
// idleTimeoutMs: 流式「内容感知」空闲超时（毫秒）。只有收到真实内容分片时才刷新空闲计时，
// keepalive 心跳 / 空 data / 纯 role / usage 不刷新。这样模型若只发心跳而不吐 token，
// 超过 idleTimeoutMs 仍会判定超时（避免「假活」连接无限挂起）。
//
// wireIdleTimeoutMs: 流式「线路静默」看门狗超时（毫秒），与内容感知超时相互独立、并行计时。
// 只要线路上仍有任何字节流过（含 keepalive 心跳、注释行、空行），就刷新该计时；
// 仅当「整条连接彻底无字节」持续超过该值时才判定超时。用于兜底真正死掉的连接
// （如 TCP 半开、代理卡死、对端已崩溃但连接未断）——这类连接不会发心跳，
// 内容感知超时也永远不触发（因为压根没有分片），需要单独的、更宽松的线路静默看门狗收尸。
// wireIdleTimeoutMs 通常应 >= idleTimeoutMs 的 3 倍（默认 900000ms / 15min），
// 以免在「内容感知超时」仍在合理范围时被误杀。
//
// cancel: 超时的「后备」中断手段（内容感知 / 线路静默任一触发都会用）。当底层读取对象不支持
// SetReadDeadline（真实 HTTP 的 *http.body 即如此，其 deadlineSetter 恒为 nil）时，readSSE
// 启动定时器 goroutine，检测到任一时钟超时后调用 cancel 中断底层 HTTP 读取。
// 对于支持 SetReadDeadline 的连接（net.Conn / net.Pipe），优先使用 deadline 机制，定时器不启动。
// cancel 可为 nil（此时仅依赖 SetReadDeadline 路径，典型于单测）。
//
// 失败返回包含 "idle timeout"（内容感知）或 "wire idle timeout"（线路静默）的错误；
// 任一超时为 0 表示不启用对应时钟（由 http.Client.Timeout 控制总耗时）。
func readSSE(in io.ReadCloser, acc *streamAccumulator, idleTimeoutMs int, wireIdleTimeoutMs int, cancel context.CancelFunc) error {
	r := bufio.NewReader(in)
	// 尝试获取底层连接以设置读 deadline（net.Conn 等支持 SetReadDeadline 的类型）。
	var deadlineSetter interface {
		SetReadDeadline(t time.Time) error
	}
	if ds, ok := in.(interface{ SetReadDeadline(t time.Time) error }); ok {
		deadlineSetter = ds
	}

	var mu sync.Mutex
	lastContentAt := time.Now()
	touch := func() { mu.Lock(); lastContentAt = time.Now(); mu.Unlock() }
	peek := func() time.Time { mu.Lock(); defer mu.Unlock(); return lastContentAt }

	lastBytesAt := time.Now()
	touchBytes := func() { mu.Lock(); lastBytesAt = time.Now(); mu.Unlock() }
	peekBytes := func() time.Time { mu.Lock(); defer mu.Unlock(); return lastBytesAt }

	var idleTimedOut int32 // 内容感知空闲超时置位；readSSE 返回前据此区分超时类型
	var wireTimedOut int32 // 线路静默看门狗超时置位
	done := make(chan struct{})
	defer close(done)

	// 后备机制：底层不支持 SetReadDeadline（真实 HTTP 流式场景）时，启动定时器 goroutine
	// 监控两个时钟，任一超时则 cancel 中断底层 HTTP 读取，使 ReadString 返回错误。
	if deadlineSetter == nil {
		if idleTimeoutMs > 0 && cancel != nil {
			go func() {
				ticker := time.NewTicker(time.Duration(idleTimeoutMs/2) * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-done:
						return
					case <-ticker.C:
						if time.Since(peek()) >= time.Duration(idleTimeoutMs)*time.Millisecond {
							atomic.StoreInt32(&idleTimedOut, 1)
							cancel()
							return
						}
					}
				}
			}()
		}
		if wireIdleTimeoutMs > 0 && cancel != nil {
			wireTick := wireIdleTimeoutMs / 2
			if wireTick > 30000 {
				wireTick = 30000 // 看门狗粒度上限 30s，避免长超时下的无效高频 tick
			}
			go func() {
				ticker := time.NewTicker(time.Duration(wireTick) * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-done:
						return
					case <-ticker.C:
						if time.Since(peekBytes()) >= time.Duration(wireIdleTimeoutMs)*time.Millisecond {
							atomic.StoreInt32(&wireTimedOut, 1)
							cancel()
							return
						}
					}
				}
			}()
		}
	}

	for {
		if acc.cancelled() {
			log.Info("用户取消，中断读流")
			return nil
		}
		// 以「内容 / 线路」两个时钟中较早的 deadline 作为读 deadline：
		// - 内容时钟：上次真实内容时间 + idle（keepalive 不推后）
		// - 线路时钟：上次任何字节时间 + wire（keepalive 会推后）
		// 取两者更早者，确保任一时钟到期都能中断底层读取。
		if deadlineSetter != nil {
			var dl time.Time
			if idleTimeoutMs > 0 {
				dl = peek().Add(time.Duration(idleTimeoutMs) * time.Millisecond)
			}
			if wireIdleTimeoutMs > 0 {
				wdl := peekBytes().Add(time.Duration(wireIdleTimeoutMs) * time.Millisecond)
				if idleTimeoutMs <= 0 || wdl.Before(dl) {
					dl = wdl
				}
			}
			if !dl.IsZero() {
				_ = deadlineSetter.SetReadDeadline(dl)
			}
		}
		line, err := r.ReadString('\n')
		if len(line) > 0 {
			touchBytes() // 任何字节流过都刷新「线路静默」时钟（含 keepalive / 注释行 / 空行）
			trimmed := strings.TrimRight(line, "\r\n")
			if strings.HasPrefix(trimmed, "data:") {
				payload := strings.TrimSpace(trimmed[len("data:"):])
				if payload == "[DONE]" {
					return nil
				}
				if payload != "" {
					chunk := jsonx.ParseObject(payload)
					if chunk == nil {
						log.Warn("跳过无法解析的 SSE 分片：" + snippet(payload))
					} else {
						// accept 返回 true 表示本分片携带真实内容 → 刷新空闲计时
						if acc.accept(chunk) {
							touch()
						}
						// 服务端在分片里返回 error：以普通错误结束，交给上层按可重试错误处理
						// （早期实现在此 panic，会把整轮对话直接打成 ERROR）
						if e := acc.takeErr(); e != nil {
							return e
						}
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			// 后备定时器触发的超时：依据置位区分是内容感知还是线路静默
			if atomic.LoadInt32(&idleTimedOut) == 1 {
				since := time.Since(peek()).Milliseconds()
				return fmt.Errorf("stream idle timeout: no content chunk received for %dms (last content %dms ago; model may be sending keepalives only — consider increasing worker's sseIdleMs or timeoutMs)", idleTimeoutMs, since)
			}
			if atomic.LoadInt32(&wireTimedOut) == 1 {
				since := time.Since(peekBytes()).Milliseconds()
				return fmt.Errorf("stream wire idle timeout: no bytes received for %dms (last bytes %dms ago; connection may be dead — no keepalive either; check network/proxy or increase worker's wireIdleMs)", wireIdleTimeoutMs, since)
			}
			// SetReadDeadline 路径的超时（支持该接口的连接）：区分哪个时钟到期
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				if idleTimeoutMs > 0 && time.Since(peek()) >= time.Duration(idleTimeoutMs)*time.Millisecond {
					since := time.Since(peek()).Milliseconds()
					return fmt.Errorf("stream idle timeout: no content chunk received for %dms (last content %dms ago; model may be sending keepalives only — consider increasing worker's sseIdleMs or timeoutMs)", idleTimeoutMs, since)
				}
				if wireIdleTimeoutMs > 0 && time.Since(peekBytes()) >= time.Duration(wireIdleTimeoutMs)*time.Millisecond {
					since := time.Since(peekBytes()).Milliseconds()
					return fmt.Errorf("stream wire idle timeout: no bytes received for %dms (last bytes %dms ago; connection may be dead — no keepalive either; check network/proxy or increase worker's wireIdleMs)", wireIdleTimeoutMs, since)
				}
				// 落到此处说明 deadline 因边界抖动触发且两个时钟都未明确超界，保守按内容感知处理
				since := time.Since(peek()).Milliseconds()
				return fmt.Errorf("stream idle timeout: no content chunk received for %dms (last content %dms ago; model may be sending keepalives only — consider increasing worker's sseIdleMs or timeoutMs)", idleTimeoutMs, since)
			}
			return err
		}
	}
}

// ------------------------------------------------------------ 响应解析

func parseFull(body string) (*model.ChatResponse, error) {
	root := jsonx.ParseObject(body)
	if root == nil {
		return nil, errors.New("响应不是合法 JSON：" + snippet(body))
	}
	if err := root.Obj("error"); err != nil {
		return nil, errors.New("模型返回错误：" + err.Str("message"))
	}
	resp := &model.ChatResponse{}
	choices := root.Arr("choices")
	if len(choices) > 0 {
		c0 := choices.Obj(0)
		resp.FinishReason = c0.Str("finish_reason")
		msg := c0.Obj("message")
		if msg != nil {
			resp.Content = msg.Str("content")
			resp.Reasoning = firstNonBlank(msg.Str("reasoning_content"), msg.Str("reasoning"))
			tcs := msg.Arr("tool_calls")
			if tcs != nil {
				for _, o := range tcs.Objects() {
					resp.ToolCalls = append(resp.ToolCalls, model.ToolCallFromJSON(o))
				}
			}
		}
	}
	applyUsage(resp, root.Obj("usage"))
	return resp, nil
}

func applyUsage(resp *model.ChatResponse, usage jsonx.Object) {
	if usage == nil {
		return
	}
	resp.PromptTokens = usage.Int("prompt_tokens")
	resp.CompletionTokens = usage.Int("completion_tokens")
	resp.TotalTokens = usage.Int("total_tokens")
}

var xmlToolCallRe = regexp.MustCompile(`(?s)<tool_call>\s*(\{.*?})\s*</tool_call>`)

// salvageXmlToolCalls 无原生 tool_calls 时，从正文中解析 <tool_call>{"name":..,"arguments":{..}}</tool_call>。
// 命中后把这些片段从正文剔除，避免前端把内部指令当正文展示。
func salvageXmlToolCalls(resp *model.ChatResponse) {
	if resp.HasToolCalls() {
		return
	}
	if !strings.Contains(resp.Content, "<tool_call>") {
		return
	}
	matches := xmlToolCallRe.FindAllStringSubmatch(resp.Content, -1)
	if len(matches) == 0 {
		return
	}
	cleaned := resp.Content
	idx := 0
	for _, m := range matches {
		o := jsonx.ParseObject(m[1])
		if o == nil {
			continue
		}
		name := firstNonBlank(o.Str("name"), o.Str("tool"))
		if name == "" {
			continue
		}
		args := o.Get("arguments")
		if args == nil {
			args = o.Get("parameters")
		}
		argStr := "{}"
		if args != nil {
			argStr = jsonx.ToString(args)
		}
		resp.ToolCalls = append(resp.ToolCalls, model.ToolCall{
			ID:        "xml_" + strconv.Itoa(idx),
			Name:      name,
			Arguments: argStr,
		})
		idx++
		cleaned = strings.Replace(cleaned, m[0], "", 1)
	}
	if len(resp.ToolCalls) > 0 {
		resp.Content = strings.TrimSpace(cleaned)
		log.Info(fmt.Sprintf("从正文兜底解析出 %d 个工具调用", len(resp.ToolCalls)))
	}
}

// ------------------------------------------------------------ 工具方法

func joinURL(base, path string) string {
	b := strings.TrimRight(strings.TrimSpace(base), "/")
	return b + path
}

func snippet(s string) string {
	if s == "" {
		return ""
	}
	t := strings.Join(strings.Fields(s), " ")
	if len(t) <= 300 {
		return t
	}
	return t[:300] + "..."
}

func firstNonBlank(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func nz(s string) string { return s }

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
