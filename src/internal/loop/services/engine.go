package services

import (
	"errors"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopnodes "github.com/mowen/mowen-go/src/internal/loop/nodes"
)

var log = common.LogOf("AgentLoopEngine")

// ErrLoopDisabled 画布未启用 / 不存在 / 处于关闭模式。
//
// 历史语义是「调用方回退内置 loop（DefaultAgent.Run）」。内置 loop 已彻底移除：
// 引擎现在会为不可用的画布自动 seeds 默认图（见 ensureRunnableGraph），
// 因此正常路径不再返回本错误；仅保留定义以兼容既有引用与测试断言。
var ErrLoopDisabled = errors.New("worker agent loop 未启用")

// Params agent loop 引擎可调参数（集中定义数值）。
type Params struct {
	CallLimit    int   // 模型调用次数上限（兜底防死循环）
	TimeLimitMs  int64 // 总时长上限（毫秒）
	ExecLimit    int   // 节点执行次数熔断上限；0 = 由 runGraph 按画布宽度自动推导
	RunRetention int   // 每 worker 保留最近运行记录数
}

// DefaultParams 默认参数（兜底硬编码，运行时由 app/impl.go 按 ConfigService 的 48h 配置覆盖）。
// CallLimit/TimeLimitMs 直接对齐「24 小时以上长任务」默认：48h 时长上限 + 20000 次模型调用上限；
// ExecLimit 留 0，交给 runGraph 按「调用上限 × 每轮节点数」推导，避免宽画布还没跑够轮数就先撞熔断。
func DefaultParams() Params {
	return Params{CallLimit: 20000, TimeLimitMs: 48 * 60 * 60 * 1000, RunRetention: 20}
}

func (l *publishListener) OnEvent(e agentsvc.AgentEvent) {
	if l.fn != nil {
		l.fn(e)
	}
}

// Cancelled 非阻塞读取消通道；未接停止信号（nil）时恒为 false。
func (l *publishListener) Cancelled() bool { return cancelled(l.cancelCh) }

// cancelled 非阻塞判断取消通道是否已关闭（nil 视为未取消）。
func cancelled(cancelCh chan struct{}) bool {
	if cancelCh == nil {
		return false
	}
	select {
	case <-cancelCh:
		return true
	default:
		return false
	}
}

// Deps agent loop 引擎依赖（全部为既有模块）。
type Deps struct {
	Agent    agentsvc.Agent
	Workers  daosvc.IWorkersDao
	Sessions daosvc.IWorkerSessionDao
	Config   cfg.ConfigService
	Loops    loopdao.AgentLoopDao
	Nodes    loopdao.LoopNodeDao
	Edges    loopdao.LoopEdgeDao
	Runs     loopdao.LoopRunDao
	NodeRuns loopdao.LoopNodeRunDao
	// NotifyLoopStatus 画布展示态（running / idle）**落库后**的对外广播钩子，装配层用它发 SSE 的
	// agent_loops 事件。聊天主链路的 run 不经过 web 层 handler，原先没人替它广播，于是开着的画布
	// 弹窗会一直停在开窗那一刻的锁状态（「已停止却仍显示运行中」就是这条）。
	// 必须落库后再调：前端收到事件会立刻 GET 回读 status，先推后写会读到旧值。
	// 允许为 nil（测试、以及不需要 SSE 的独立二进制）。
	NotifyLoopStatus func(workerID, status string)
}

// Engine worker agent loop 编排引擎。
//
// 关键：引擎按画布节点/连线**逐步驱动** worker 的 agent loop——每个 model 节点调一次模型（不执行工具），
// 每个 tools 节点执行上一 model 节点产出的工具调用，branch 节点按规则（含 toolcalls 条件）控制走向。
// 这样「模型↔工具」的循环完全由画布描述，实现「每个 worker 按自己的画布流程执行」。
// 复用的底层能力是 DefaultAgent 暴露的 LoopSession（单步模型调用 / 工具执行），Run 路径保持不变作回退。
//
// 节点执行逻辑已下沉到 src/internal/loop/nodes：每种节点类型有独立实现类 + Factory。
type Engine struct {
	deps   Deps
	params Params
	mu     sync.Mutex
	cancel map[string]chan struct{}
	// workerCancel: workerID -> (runID -> cancelCh)，供按 worker 批量取消（对话区「停止」）。
	workerCancel map[string]map[string]chan struct{}
	// keyCancel: RunOptions.CancelKey -> (runID -> cancelCh)，供调用方按自己给的键取消。
	// 与上面两个索引一起由 e.mu 保护，close 只发生在 closeCancel 一处。
	keyCancel map[string]map[string]chan struct{}
	// workerRuns: workerID -> 在飞 run 数。agentloop_graphs.status 是**画布级**展示态，
	// 而一个 worker 可以同时在飞多个 run（对话 inbox 的 (worker,session) 单飞只管同一会话；
	// 手动「运行画布」与任务派发各开各的 run）。没有这个计数，先完成的 run 会把仍在运行的
	// 另一个 run 的画布状态覆盖成 idle。
	workerRuns map[string]int
	// inter: RunOptions.CancelKey -> 在飞 run 的运行态，供「插话」在 run 收尾前排话进去。
	// 与上面三个取消索引同为 e.mu 保护；登记的只有 runState 指针，写入仍需过 runState.extMu，
	// 因为 pendingInject 本身归 run 的 goroutine 独占（见 runState.extMu 的注释）。
	inter   map[string]*runState
	factory *loopnodes.Factory
}

// workspaceRoot 数据根下的工作区；deps.Config 未接（测试桩）时返回空串。
// 刻意不在这里编一个缺省目录：编出来的目录会让「没接数据根」这一态看起来像真有一个工作区。
func (e *Engine) workspaceRoot() string {
	if e.deps.Config == nil {
		return ""
	}
	return e.deps.Config.Workspace()
}

// dataRoot 数据根本身（<rootDir>）；deps.Config 未接（测试桩）时返回空串。
//
// 与 workspaceRoot 差一级：workspaceRoot 是 <rootDir>/workspace（员工工作目录的父目录），
// 而**全局简历模板库**在数据根下（<rootDir>/template/），不在工作区里——
// 两侧（面板上传 / 节点执行）必须都按这一只手解，见 nodes.resumeLibraryDir。
func (e *Engine) dataRoot() string {
	if e.deps.Config == nil {
		return ""
	}
	return e.deps.Config.RootDir()
}

// EnsureRunSession 导出 ensureSession：供「先落库再运行」的外部链路（微信自动回复）在触发
// run **之前**把会话行建好。记忆层对「会话行不存在」的消息是记 Warn 就跳过（不落库），
// 若不在落库用户消息前建会话，首条微信消息的用户气泡会静默丢失（第二消息起会话已被
// startRun 建出，反而看不出来 —— 恰是「第一条总是不渲染」这类间歇性问题的根）。
func (e *Engine) EnsureRunSession(sessionID, workerID string) error {
	_, err := e.ensureSession(sessionID, workerID)
	return err
}

// NodeRuns 返回节点运行 DAO（供外部查询用）。
func (e *Engine) NodeRuns() loopdao.LoopNodeRunDao {
	return e.deps.NodeRuns
}

// Nodes 返回画布节点 DAO（供外部按 worker 查询节点名等布局信息用）。
func (e *Engine) Nodes() loopdao.LoopNodeDao {
	return e.deps.Nodes
}

// Runs 返回运行记录 DAO（供外部按任务链查询运行及节点运行用）。
func (e *Engine) Runs() loopdao.LoopRunDao {
	return e.deps.Runs
}

// DeleteByWorker 删除某 worker 的全部 agent loop 画布数据（画布元信息 + 节点 + 连线 + 运行记录）。
//
// 供「删除员工」整 worker 级联清理使用：画布是 worker 级数据，员工没了它就成了孤儿表行。
// 四个 DeleteByWorker 各自独立调用、逐个记错，单张表失败不影响其余表清理——
// 与「删除会话」逐表清理同口径（一张失败不应让整次删除回滚，也不该静默吞掉）。
// deps 中任一 DAO 为 nil 时跳过对应清理（降级不阻断），但本方法正常装配下不应为 nil。
func (e *Engine) DeleteByWorker(workerID string) error {
	if workerID == "" {
		return nil
	}
	var firstErr error
	record := func(err error, what string) {
		if err != nil {
			common.LogOf("Engine").Errorf("删除员工时清理 agentloop %s 失败 worker=%s: %v", what, workerID, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if e.deps.Loops != nil {
		record(e.deps.Loops.DeleteByWorker(workerID), "画布")
	}
	if e.deps.Nodes != nil {
		record(e.deps.Nodes.DeleteByWorker(workerID), "节点")
	}
	if e.deps.Edges != nil {
		record(e.deps.Edges.DeleteByWorker(workerID), "连线")
	}
	if e.deps.Runs != nil {
		if n, err := e.deps.Runs.DeleteByWorker(workerID); err != nil {
			record(err, "运行记录")
		} else if n > 0 {
			common.LogOf("Engine").Infof("删除员工时清理 agentloop 运行记录 worker=%s runs=%d", workerID, n)
		}
	}
	return firstErr
}

// NewEngine 构造。
func NewEngine(deps Deps, params Params) *Engine {
	return &Engine{deps: deps, params: params, cancel: map[string]chan struct{}{}, workerCancel: map[string]map[string]chan struct{}{}, keyCancel: map[string]map[string]chan struct{}{}, workerRuns: map[string]int{}, inter: map[string]*runState{}, factory: loopnodes.NewFactory()}
}

// RunForWorker 同步驱动某 worker 的 agent loop 画布（一次用户消息触发的整轮 loop）。
// 返回 (run, nil) 表示已按画布跑完；返回 (nil, ErrLoopDisabled) 表示画布未启用，调用方应回退内置 loop。
// 聊天主链路使用此同步版本（需要拿到最终 run 结果回填 ChatResult）。
func (e *Engine) RunForWorker(workerID, task, chatSessionID string, opts RunOptions) (*loopdao.LoopRun, error) {
	return e.startRun(workerID, task, chatSessionID, opts, true)
}

// RunForWorkerAsync 异步驱动画布：立即返回（status=running）的 run 句柄，真正的整轮 loop 在后台 goroutine 执行。
// 用于「手动运行」按钮——避免 HTTP 请求被整轮 LLM 调用长时间阻塞（长循环会超时/假死）。
// 运行完成后回调 opts.OnComplete（如发布 SSE 事件让前端刷新）。取消仍走 Engine.Cancel(runID)。
func (e *Engine) RunForWorkerAsync(workerID, task, chatSessionID string, opts RunOptions) (*loopdao.LoopRun, error) {
	return e.startRun(workerID, task, chatSessionID, opts, false)
}

// workerConfigOf 取 worker 配置，供默认图 seeds 时把 worker 的角色/模型/提示词/运行参数
// 复制到每个节点的干活配置（与 web 层「重置为内置默认画布」同口径）。
func (e *Engine) workerConfigOf(workerID string) loopdao.WorkerConfig {
	if e.deps.Workers == nil {
		return loopdao.WorkerConfig{}
	}
	w, err := e.deps.Workers.FindByID(workerID)
	if err != nil || w == nil {
		return loopdao.WorkerConfig{}
	}
	return loopdao.WorkerConfig{
		Role:          w.Role,
		SystemPrompt:  w.SystemPrompt,
		Mode:          w.Mode,
		ModelConfig:   w.ModelConfig,
		MemoryConfig:  w.MemoryConfig,
		Config:        w.Config,
		UserMemory:    w.UserMemory,
		ClientConfig:  w.ClientConfig,
		ReflectRole:   w.Role,
		ReflectPrompt: w.SystemPrompt,
		ReflectModel:  w.ModelConfig,
	}
}

func (e *Engine) newSession(workerID string) (string, error) {
	id := common.IDOf("ls")
	if _, err := e.ensureSession(id, workerID); err != nil {
		return "", err
	}
	return id, nil
}

// ensureSession 确保运行会话存在，并返回那一行（Ensure 本来就带着它，不必再查一遍）。
//
// 会话行插不进去时必须把错误交回调用方：没有会话行的"运行"不会留下任何消息记录
// （记忆层对「父会话行不存在」是记一条 Warn 就跳过），而成功看起来和真成功一模一样。
func (e *Engine) ensureSession(sessionID, workerID string) (*daosvc.WorkerSession, error) {
	s, err := e.deps.Sessions.Ensure(sessionID, workerID, "agent loop 运行会话", "loop_scratch")
	if err != nil {
		return nil, err
	}
	return s, nil
}

func nowMs() int64 { return time.Now().UnixMilli() }
