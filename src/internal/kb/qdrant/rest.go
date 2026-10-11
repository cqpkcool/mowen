package qdrant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// rest Qdrant REST 客户端的薄薄一层：拼 URL、发 JSON、拆信封、按状态码决定要不要重试。
type rest struct {
	base     string // 末尾不带斜杠
	apiKey   string
	client   *http.Client
	ready    bool
	readyWhy string
	// badURL 只在构造期地址就解析不成时非空：这一份永远发不出可用的请求。
	// 单独一列而不是塞进 readyWhy，是因为 readyWhy 会被每一次 probe 覆写，
	// 而「配置写错了」这句话必须一直说到用户把它改对为止。
	badURL string
}

const (
	// maxAttempts 单次请求的总尝试次数（含首次）。
	maxAttempts = 3
	// backoffCap 退避上限：三次全等满也只剩 1s + 2s = 3s，不让一次召回卡住整轮画布。
	backoffCap = 3 * time.Second
	// requestTimeout 单次请求超时（不含退避）。入库那批调用走它自己的 ctx，超时取更小值即可。
	requestTimeout = 15 * time.Second
)

// newRest 构造客户端。baseURL 非法时返回 error（工厂据此把它记成「候选不可用」的原因之一）。
func newRest(baseURL, apiKey string) (*rest, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		// 标准库在这条路径上最先报错的输入恰恰是「忘了写 http://」（127.0.0.1:6333 会被当成
		// 带冒号的路径），所以这句必须带上正确形状，否则用户拿到的是一句看不懂的 parse 错。
		return nil, fmt.Errorf("向量库地址无法解析: %s（%v）——应形如 http://127.0.0.1:6333", baseURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("向量库地址缺协议头: %s（应形如 http://127.0.0.1:6333）", baseURL)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("向量库地址缺主机名: %s", baseURL)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// 与 openai_compat.go 的 proxyFuncFor 同一口径：回环/私有地址强制直连，不穿环境代理。
	// 这条对知识库尤其要紧——默认地址就是 127.0.0.1:6333，一旦被本机 transit 代理接走，
	// 症状是「Qdrant 明明起着却连不上」。
	transport.Proxy = proxyFuncFor(baseURL)
	return &rest{
		base:   strings.TrimRight(u.String(), "/"),
		apiKey: strings.TrimSpace(apiKey),
		client: &http.Client{Timeout: requestTimeout, Transport: transport},
	}, nil
}

// probe 打一次 /readyz，把结果记在实例上（只在构造时探一次，不在每次调用上重复发网络请求）。
//
// 为什么必须探：Qdrant 没起时的默认表现是「连不上 → 重试 → 报错」，用户看见的是一串连接错误堆栈，
// 而不是「本机向量库没启动，请先跑 qdrant.exe」。前者没人会去修。
func (r *rest) probe(ctx context.Context) (bool, string) {
	ok, why := r.check(ctx)
	r.ready = ok
	r.readyWhy = why
	return ok, why
}

// check 与 probe 同一句探测、同一套文案，但**不写实例状态**。
//
// 单拆一层是因为「管理面板」要每次打开都现问一遍服务端答不答（一份缓存的 ready 会让用户按下
// 「已停止」的按钮去启动一个正在跑的实例），而 ready/readyWhy 是 Store 实例上的共享字段，
// 两个请求各写各的会互相盖。写状态的那一半留在构造期那一次调用上。
//
// badURL 非空时连拨都不必拨：地址解析不成，client.Do 报的是 stdlib 那句
// （parse "127.0.0.1:6333/readyz": first path segment in URL cannot contain colon），
// 它会把 newRest 那句带着正确形状的提示顶掉——而面板上要的恰恰是后者。
func (r *rest) check(ctx context.Context) (bool, string) {
	if r.badURL != "" {
		return false, r.badURL
	}
	code, body, err := r.do(ctx, http.MethodGet, "/readyz", nil, 1)
	if err != nil {
		if isConnErr(err) {
			// 连不上类错误只给人话，不糊 Go 原话（Get "…": dial tcp …: connectex:… 对
			// 用面板的人是纯噪音）。原始错误里真正有信息量的只有三件事：端口没人听、
			// 主机名认不出、等不到应答——connWhy 按形态归类，归不进这三类时才退回原话。
			why := "连不上向量库（" + r.base + "）"
			if h := connWhy(err); h != "" {
				why += "：" + h
			} else {
				why += "：" + err.Error()
			}
			why += "。先把 Qdrant 启动起来（知识库管理面板的「库信息」页有一枚启动钮），" +
				"启动方式见 docs/knowledge-base-embeddinggemma-qdrant.md"
			return false, why
		}
		return false, "连不上向量库（" + r.base + "）：" + err.Error()
	}
	if code != http.StatusOK {
		return false, fmt.Sprintf("向量库未就绪（%s/readyz 返回 %d：%s）", r.base, code, snippet(body))
	}
	return true, ""
}

// reason 返回上次探测失败的原因；从未探过（构造失败）时给一句兜底。
func (r *rest) reason() string {
	if strings.TrimSpace(r.readyWhy) != "" {
		return r.readyWhy
	}
	return "向量库未完成就绪探测: " + r.base
}

// get 发一次读请求，把响应体解进 out（out 为 nil 只关心状态码）。
func (r *rest) get(ctx context.Context, path string, out any) error {
	code, body, err := r.do(ctx, http.MethodGet, path, nil, maxAttempts)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return statusErr(http.MethodGet, path, code, body)
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

// getOnce 一次**不带重试**的 GET。
//
// 为什么状态面不能走 get：那张面板每打开一次要打好几发（/readyz、根信息、集合清单、逐个集合），
// 每发重试三次的话，一个刚刚停掉的实例会让面板卡十几秒才说出那句「没在跑」——
// 而它说的还是同一句话。读状态要的是立刻如实，写路径（入库/召回）才需要扛启动竞态。
func (r *rest) getOnce(ctx context.Context, path string, out any) error {
	code, body, err := r.do(ctx, http.MethodGet, path, nil, 1)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return statusErr(http.MethodGet, path, code, body)
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

// post 发一次写请求，请求体为 bodyJSON，响应解进 out（out 为 nil 忽略响应体）。
func (r *rest) post(ctx context.Context, path string, bodyJSON any, out any) error {
	raw, err := json.Marshal(bodyJSON)
	if err != nil {
		return fmt.Errorf("向量库请求体编码失败: %w", err)
	}
	code, respBody, err := r.do(ctx, http.MethodPost, path, raw, maxAttempts)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return statusErr(http.MethodPost, path, code, respBody)
	}
	if out != nil {
		return json.Unmarshal(respBody, out)
	}
	return nil
}

// put 发一次建集合/建索引请求。409 已由调用方按「已存在」处理，这里一律如实返回状态码。
func (r *rest) put(ctx context.Context, path string, bodyJSON any, out any) (int, []byte, error) {
	raw, err := json.Marshal(bodyJSON)
	if err != nil {
		return 0, nil, fmt.Errorf("向量库请求体编码失败: %w", err)
	}
	code, respBody, err := r.do(ctx, http.MethodPut, path, raw, maxAttempts)
	if err != nil {
		return code, respBody, err
	}
	if code >= 200 && code < 300 && out != nil {
		err = json.Unmarshal(respBody, out)
	}
	return code, respBody, err
}

// delete 发一次 DELETE。Qdrant 删集合返回 200 成功；404 视为「已经不在」——清理场景里
// 多删一次不该报错（与建集合靠 404 判存在同一档：4xx 绝不在 do 里重试）。
func (r *rest) delete(ctx context.Context, path string) (int, []byte, error) {
	return r.do(ctx, http.MethodDelete, path, nil, maxAttempts)
}

// do 执行请求并返回状态码 + 响应体。attempts 为总尝试次数上限。
//
// 重试只覆盖两类：连接层失败（Qdrant 没起/端口还没监听上，是启动竞态）与 5xx/429（服务端忙）。
// **4xx 一律不重试**——请求本身错了（集合名非法、维度不符、点 id 不是 UUID），重试三次只会
// 把一次失败拖成三秒卡顿，并把错误信息淹在日志噪声里。
func (r *rest) do(ctx context.Context, method, path string, body []byte, attempts int) (int, []byte, error) {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	var code int
	var resp []byte
	for i := 0; i < attempts; i++ {
		if i > 0 {
			if err := sleepBackoff(ctx, i); err != nil {
				return code, resp, err
			}
		}
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, r.base+path, reader)
		if err != nil {
			return 0, nil, err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if r.apiKey != "" {
			req.Header.Set("api-key", r.apiKey)
		}
		resp2, err := r.client.Do(req)
		if err != nil {
			// 传输层失败：ctx 还活着就按「服务端/端口还没就绪」重试一次；
			// ctx 已取消/超时则立刻把错误抛出去，不再拖满三次退避。
			lastErr = err
			if ctx.Err() != nil {
				return 0, nil, err
			}
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp2.Body, 8<<20))
		resp2.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		code, resp = resp2.StatusCode, data
		if retryableStatus(code) {
			lastErr = statusErr(method, path, code, resp)
			continue
		}
		return code, resp, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("向量库请求失败: %s %s", method, path)
	}
	return code, resp, lastErr
}

// retryableStatus 只把「服务端此刻接不住」算作可重试。
//
// 404 特意排除在外：建集合前的存在性探测就是靠它返回的，把它当可重试错误会让每次建集合白等三秒。
func retryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code >= 500
}

func statusErr(method, path string, code int, body []byte) error {
	return fmt.Errorf("向量库返回 %d（%s %s）：%s", code, method, path, snippet(body))
}

// snippet 截一段响应体用于错误信息。Qdrant 的错误信封很短，但 200 个点的批量写入
// 一旦回显整份 JSON 会把日志撑爆，所以一律限长。
func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) <= 400 {
		return s
	}
	return s[:400] + "…"
}

func sleepBackoff(ctx context.Context, attempt int) error {
	d := time.Duration(attempt) * 300 * time.Millisecond
	if d > backoffCap {
		d = backoffCap
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// isConnErr 判断是否为连接层错误（端口没上、进程没起、DNS 解析不了）。
//
// 单列一个判据是因为错误文案要分岔：连不上要教用户怎么启动 Qdrant，
// 而 4xx/5xx 是「服务在、请求不对」，那句话说出来就是误导。
func isConnErr(err error) bool {
	if err == nil {
		return false
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return true
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "connection refused") ||
		strings.Contains(s, "no such host") ||
		strings.Contains(s, "connectex") ||
		strings.Contains(s, "target machine actively refused")
}

// connWhy 把拨号失败翻译成一句人话，翻不出合适形态时回空串（调用方退回原始错误）。
// 三类覆盖了面板用户实际会撞上的绝大多数：拒连（Qdrant 没起）、主机名错、超时。
func connWhy(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if strings.Contains(s, "connection refused") ||
		strings.Contains(s, "connectex") ||
		strings.Contains(s, "target machine actively refused") {
		return "端口上没有人在听——本机 Qdrant 大概率没在运行"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "认不出这台主机名：" + dns.Name
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "等过了时限也没有应答"
	}
	return ""
}

// proxyFuncFor 与 client/impl 同名函数同一口径（回环/私有地址直连）。
// 之所以在这里再写一遍而不是复用：那是 internal/client/impl 的私有函数，
// 为一个代理判据把它导出，等于给客户端层加一个只为知识库存在的公共面。
func proxyFuncFor(baseURL string) func(*http.Request) (*url.URL, error) {
	if isPrivateOrLoopback(hostOf(baseURL)) {
		return nil
	}
	return http.ProxyFromEnvironment
}

func hostOf(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		if i := strings.Index(baseURL, "://"); i >= 0 {
			rest := baseURL[i+3:]
			if j := strings.IndexAny(rest, ":/"); j >= 0 {
				return rest[:j]
			}
			return rest
		}
		return baseURL
	}
	return u.Host
}

func isPrivateOrLoopback(host string) bool {
	h := strings.TrimSpace(host)
	if i := strings.LastIndex(h, ":"); i >= 0 && !strings.HasSuffix(h[:i], "]") {
		h = h[:i] // 去掉端口（IPv6 字面量的冒号在方括号内，不受这一步影响）
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" || h == "::1" || h == "" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
	}
	// 解析不成 IP 的主机名（内网域名）保守按私有处理，强制直连。
	return true
}

// queryPath 拼带查询参数的路径（wait=true 这类开关在 Qdrant 侧是查询参数，不是请求体字段）。
func queryPath(path string, params map[string]string) string {
	if len(params) == 0 {
		return path
	}
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	return path + "?" + q.Encode()
}
