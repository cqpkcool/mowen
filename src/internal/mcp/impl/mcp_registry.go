package impl

import (
	"fmt"
	"sync"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
	"github.com/mowen/mowen-go/src/internal/mcp/spi"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// McpClientFactory 客户端工厂：给定服务器定义与超时，产出对应 McpClient。
// 对应 Java McpRegistry.McpClientFactory（BiFunction<McpServerDef, long[], McpClient>）。
type McpClientFactory func(def *model.McpServerDef, timeouts [2]int64) spi.McpClient

// ServerState 单个服务器的连接状态（注册表内部使用）。
type ServerState struct {
	def       *model.McpServerDef
	client    spi.McpClient
	tools     []*model.McpToolMeta
	toolsView []tsvc.Tool
	connected bool
	err       string
}

// McpRegistry MCP 服务器注册表（连接编排与生命周期管理），对应 Java McpRegistry。
//
// 职责：按定义批量建连并拉取工具；把每个 MCP 工具桥接为 tsvc.Tool 供 Agent 合并；
// 单台失败不影响其它（错误记录在状态里）；start/stop/reload 管理生命周期；status 供前端展示。
type McpRegistry struct {
	enabled          bool
	defs             []*model.McpServerDef
	factory          McpClientFactory
	connectTimeoutMs int64
	callTimeoutMs    int64

	mu      sync.Mutex
	states  map[string]*ServerState
	started bool
	// gen 连接代次：每次 Stop 自增。建连中的协程写回状态前先比对自己出发时的代次，
	// 不一致就直接把那条连接关掉 —— 见 Start 里的迟到者分支。
	gen uint64
}

// Of 构造注册表。对应 Java McpRegistry.of。
func Of(enabled bool, defs []*model.McpServerDef, factory McpClientFactory, connectTimeoutMs, callTimeoutMs int64) *McpRegistry {
	cp := make([]*model.McpServerDef, len(defs))
	copy(cp, defs)
	return &McpRegistry{
		enabled:          enabled,
		defs:             cp,
		factory:          factory,
		connectTimeoutMs: connectTimeoutMs,
		callTimeoutMs:    callTimeoutMs,
		states:           map[string]*ServerState{},
	}
}

// 编译期断言：*McpRegistry 满足 mcp.Registry 契约。
var _ mcp.Registry = (*McpRegistry)(nil)

// Enabled 是否启用。
func (r *McpRegistry) Enabled() bool { return r.enabled }

// Start 批量建连并拉取工具；单台失败仅记入状态，不阻断其它。对应 Java McpRegistry.start。
//
// 注意：本方法不返回错误，错误被吞掉并记录在状态里（对齐 Java 的 try/catch Throwable）。
func (r *McpRegistry) Start() {
	// 【可用性】早期实现全程持 r.mu 做 Connect + ListTools 网络 IO（每台可达数十秒），
	// 期间 AllTools / Status / Stop / ConnectedCount 全部阻塞。
	// 改为：锁内只做「状态判定 + 占位」，耗时 IO 全部放到锁外，逐台完成后再短临界区写回。
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return
	}
	if !r.enabled {
		r.started = true
		r.mu.Unlock()
		return
	}
	// 复制快照后在锁外遍历，避免持有锁做 IO
	defs := make([]*model.McpServerDef, 0, len(r.defs))
	for _, def := range r.defs {
		if def != nil && def.Enabled() {
			defs = append(defs, def)
		}
	}
	connectTimeout := r.connectTimeoutMs
	callTimeout := r.callTimeoutMs
	gen := r.gen
	// 先占位，标记已启动，避免并发二次 Start
	for _, def := range defs {
		r.states[def.ID()] = &ServerState{def: def}
	}
	r.started = true
	r.mu.Unlock()

	// 各 server 独立建连 + 拉取工具，失败仅记入各自状态；并行执行以缩短启动窗口
	// （每台 Connect/ListTools 受各自 connectTimeout/callTimeout 约束，互不阻塞）。
	// 注意：本函数仍「阻塞到全部完成」才返回 —— 代价是「最慢的那一台」（默认握手 30s×2 请求）。
	// 因此进程启动**不**在本函数上等待：见 app.Build 里的后台协程，只有 /api/mcp/reload 同步等。
	var wg sync.WaitGroup
	for _, def := range defs {
		def := def
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := &ServerState{def: def}
			client := r.factory(def, [2]int64{connectTimeout, callTimeout})
			st.client = client
			if err := client.Connect(); err != nil {
				st.err = errMsg(err)
				st.client.Close()
			} else if tools, err := client.ListTools(); err != nil {
				st.err = errMsg(err)
				st.client.Close()
			} else {
				st.tools = tools
				st.connected = true
			}
			// buildTools 只读取本 server 的 st，无需持锁；随后短临界区写回结果。
			if st.connected {
				st.toolsView = r.buildTools(st)
			}
			r.mu.Lock()
			if r.gen != gen {
				// 迟到者：这一代已经被 Stop 掉了（关机或 reload）。写回状态表等于往一个
				// 再也没人关的 map 里塞一条活连接 —— 子进程就这么漏在进程外。
				r.mu.Unlock()
				client.Close()
				return
			}
			r.states[def.ID()] = st
			r.mu.Unlock()
		}()
	}
	wg.Wait()
}

// Stop 关闭全部连接并清空状态。对应 Java McpRegistry.stop。
//
// 【可用性】Close 必须在锁外：stdio 传输的 Close 会等子进程真的退出
// （Kill 之后再 `<-readerDone`，见 stdio_transport.go 的 Close），举着 r.mu 等就是让
// AllTools / Status / ConnectedCount 在这几秒里全部排队 —— 面板上看到的是整个 MCP 冻住。
// 锁内只做「摘状态表 + 代次自增」，之后落地的连接由 Start 的迟到者分支自己关掉。
func (r *McpRegistry) Stop() {
	r.mu.Lock()
	targets := make([]spi.McpClient, 0, len(r.states))
	for _, st := range r.states {
		if st.client != nil {
			targets = append(targets, st.client)
		}
	}
	r.states = map[string]*ServerState{}
	r.started = false
	r.gen++
	r.mu.Unlock()

	// 仍在返回前关完：调用方（cleanup / reload）拿到的语义是「这一代的连接都断了」，
	// 只是等待期间不再霸占注册表的锁。
	for _, c := range targets {
		c.Close()
	}
}

// Reload 重建并重启。对应 Java McpRegistry.reload。
func (r *McpRegistry) Reload() {
	r.Stop()
	r.Start()
}

// AllTools 全部已桥接的 MCP 工具（合并进 Agent 的 ToolRegistry）。
func (r *McpRegistry) AllTools() []tsvc.Tool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []tsvc.Tool{}
	for _, st := range r.states {
		if st.toolsView != nil {
			out = append(out, st.toolsView...)
		}
	}
	return out
}

// ServerCount 已定义的（启用）服务器数量。
func (r *McpRegistry) ServerCount() int {
	n := 0
	for _, d := range r.defs {
		if d != nil && d.Enabled() {
			n++
		}
	}
	return n
}

// ConnectedCount 已成功连接并拉到工具的服务器数量。
func (r *McpRegistry) ConnectedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, st := range r.states {
		if st.connected {
			n++
		}
	}
	return n
}

// ToolCount 全部 MCP 工具数量。
func (r *McpRegistry) ToolCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, st := range r.states {
		n += len(st.tools)
	}
	return n
}

// Status 连接与工具清单状态（供 /api/mcp/servers 展示）。对应 Java McpRegistry.status。
func (r *McpRegistry) Status() jsonx.Object {
	r.mu.Lock()
	defer r.mu.Unlock()
	sc, cc, tc := 0, 0, 0
	for _, d := range r.defs {
		if d != nil && d.Enabled() {
			sc++
		}
	}
	for _, st := range r.states {
		if st.connected {
			cc++
		}
		tc += len(st.tools)
	}
	o := jsonx.NewObject().
		Put("enabled", r.enabled).
		Put("started", r.started).
		Put("serverCount", sc).
		Put("connectedCount", cc).
		Put("toolCount", tc)
	servers := jsonx.NewArray()
	for _, st := range r.states {
		servers.Add(st.toJson())
	}
	o.Put("servers", servers)
	return o
}

func (r *McpRegistry) buildTools(st *ServerState) []tsvc.Tool {
	if st.client == nil || st.tools == nil {
		return nil
	}
	out := []tsvc.Tool{}
	for _, m := range st.tools {
		out = append(out, NewMcpTool(st.def.ID(), m, st.client))
	}
	return out
}

func (st *ServerState) toJson() jsonx.Object {
	errStr := ""
	if st.err != "" {
		errStr = st.err
	}
	o := jsonx.NewObject().
		Put("id", st.def.ID()).
		Put("kind", st.def.Kind().String()).
		Put("enabled", st.def.Enabled()).
		Put("connected", st.connected).
		Put("toolCount", len(st.tools)).
		Put("error", errStr)
	ts := jsonx.NewArray()
	for _, m := range st.tools {
		ts.Add(jsonx.NewObject().
			Put("name", m.Name()).
			Put("title", m.Title()).
			Put("description", m.Description()))
	}
	o.Put("tools", ts)
	return o
}

// errMsg 取错误消息（对齐 Java t.getMessage() == null ? t.toString() : t.getMessage()）。
func errMsg(err error) string {
	if err == nil {
		return ""
	}
	if err.Error() != "" {
		return err.Error()
	}
	return fmt.Sprintf("%v", err)
}
