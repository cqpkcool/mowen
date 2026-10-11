package wechat

import (
	"fmt"
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
)

// Manager 微信监听管理器：全进程最多一个活跃监听（微信桌面端窗口是共享资源，
// 截屏/OCR/发送都锚定同一个窗口），由「worker 编辑窗 → 点启动」显式拉起，
// 点停止或被另一个 worker 的启动替换（新 Start 自动停掉旧监听）。
//
// Manager 自身实现 Client 接口（委托当前活跃 companion）：工具注册表拿它当 Client
// 注册一次即可，Start 按目标 worker 的 mode 重建 companion 后，工具自动跟随，
// 无需重注册。未启动监听时工具走装配时的全局默认 companion（保底可用）。
//
// 线程约定：Start/Stop/ListenerStatus 与 Client 四方法都可能被 HTTP 协程与
// adapter 轮询协程并发调用，全部经 mu 串行化（Client 委托是纯转发，锁开销可忽略）。
type Manager struct {
	mu         sync.Mutex
	defaultCfg Config   // 装配时的全局默认配置（未启动监听时工具走这份 companion）
	client     Client   // 当前活跃 companion（惰性创建）
	clientMode string   // client 对应的 mode（Start 时 mode 变化则重建）
	adapter    *Adapter // 当前监听；nil = 未启动
	workerID   string   // 拉起当前监听的 worker id
	log        interface {
		Infof(string, ...any)
		Warnf(string, ...any)
	}
}

// NewManager 创建管理器。defaultCfg 为全局默认微信配置（mode/pollInterval 等），
// 同时决定「未启动监听时」工具背后的兜底 companion。
func NewManager(defaultCfg Config) *Manager {
	cfg := defaultCfg.withDefaults()
	return &Manager{
		defaultCfg: cfg,
		clientMode: cfg.Mode,
		log:        common.LogOf("WeChatManager"),
	}
}

// ------------------------------------------------------------ Client 接口实现（委托活跃 companion）

// active 返回当前 companion；惰性创建兜底实例，创建失败返回 nil（调用方软失败）。
func (m *Manager) active() Client {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client == nil {
		cli, err := NewClient(m.defaultCfg)
		if err != nil {
			m.log.Warnf("[wechat] 兜底 companion 创建失败: %v", err)
			return nil
		}
		m.client = cli
		m.clientMode = m.defaultCfg.Mode
	}
	return m.client
}

// Status 委托当前 companion 的就绪状态。
func (m *Manager) Status() (ready bool, detail string, err error) {
	cli := m.active()
	if cli == nil {
		return false, "companion 不可用", fmt.Errorf("companion 不可用")
	}
	return cli.Status()
}

// ReadNew 委托当前 companion 拉取新消息。
func (m *Manager) ReadNew(sinceTS int64) ([]Message, error) {
	cli := m.active()
	if cli == nil {
		return nil, fmt.Errorf("companion 不可用")
	}
	return cli.ReadNew(sinceTS)
}

// Send 委托当前 companion 发送消息。
func (m *Manager) Send(peerID, text string) error {
	cli := m.active()
	if cli == nil {
		return fmt.Errorf("companion 不可用")
	}
	return cli.Send(peerID, text)
}

// History 委托当前 companion 查询历史。
func (m *Manager) History(peerID string, n int) ([]Message, error) {
	cli := m.active()
	if cli == nil {
		return nil, fmt.Errorf("companion 不可用")
	}
	return cli.History(peerID, n)
}

var _ Client = (*Manager)(nil)

// ------------------------------------------------------------ 监听生命周期

// Start 为 workerID 启动微信监听（隐式：先停掉已有监听——单窗口单监听）。
//
//	wc 的 TargetWorkerId 留空时回落为 workerID 本身（当前 worker 即回复目标）；
//	mode 与当前 companion 不一致时重建 companion（mock ↔ windows 切换）。
//	notify 为「会话有新内容」的通知出口（可为 nil）：微信触发的运行没有客户端 SSE 生产者，
//	没有它就只能在用户手动刷新前端时才看得到回复，见 SessionNotify 的说明。
//	persistUser 为「客户消息落库为用户消息」的出口（可为 nil）：注入后与前端发消息同契约
//	（先落库再调模型），前端重拉历史能看到客户消息的用户气泡；不注入则消息内嵌进任务文本。
func (m *Manager) Start(workerID string, wc Config, engine LoopRunner, notify SessionNotify, persistUser UserPersist) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if engine == nil {
		return fmt.Errorf("loop 引擎不可用，无法启动微信监听")
	}
	wc = wc.withDefaults()
	if wc.TargetWorkerId == "" {
		wc.TargetWorkerId = workerID
	}
	m.stopLocked()

	if m.client == nil || m.clientMode != wc.Mode {
		cli, err := NewClient(wc)
		if err != nil {
			return fmt.Errorf("创建 %s companion 失败: %w", wc.Mode, err)
		}
		m.client = cli
		m.clientMode = wc.Mode
	}
	a := StartAdapter(AdapterDeps{
		Client:         m.client,
		Engine:         engine,
		TargetWorkerId: wc.TargetWorkerId,
		Config:         wc,
		NotifySession:  notify,
		PersistUser:    persistUser,
	})
	if a == nil {
		return fmt.Errorf("adapter 启动失败（依赖缺失）")
	}
	m.adapter = a
	m.workerID = workerID
	m.log.Infof("[wechat] 监听已启动 worker=%s target=%s mode=%s dryRun=%v interval=%dms",
		workerID, wc.TargetWorkerId, wc.Mode, wc.DryRun, wc.PollIntervalMs)
	return nil
}

// Stop 停止当前监听（幂等；未启动时为空操作）。
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

// stopLocked 停止监听（持有 mu 时调用）。
func (m *Manager) stopLocked() {
	if m.adapter != nil {
		m.adapter.Stop()
		m.adapter = nil
		m.workerID = ""
		m.log.Infof("[wechat] 监听已停止")
	}
}

// ListenerStatus 当前监听状态：running=true 时 workerID 为拉起监听的 worker。
func (m *Manager) ListenerStatus() (workerID string, running bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.workerID, m.adapter != nil
}
