package schedule

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// WechatMessage 微信读取节点产出的消息（被 schedule 包内化为自己的结构，
// 由 app 装配层把 wechat.Client 适配进来，避免 schedule 与微信实现强耦合）。
type WechatMessage struct {
	PeerID   string
	PeerName string
	Content  string
	TS       int64
}

// WechatReader 微信读取能力的契约（wechat_read 节点的数据源）。为 nil 时该节点记「未配置，跳过」。
type WechatReader interface {
	Status() (ready bool, detail string, err error)
	ReadNew(sinceTS int64) ([]WechatMessage, error)
}

// Runner 派发目标 worker 画布的契约（notify 节点的下游）。复用 loop 引擎的 RunForWorkerAsync，
// 与微信自动回复同一条触发入口，符合「执行路径唯一：全走 agentloop 画布」红线。
type Runner interface {
	RunForWorkerAsync(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error)
}

// ExecutorDeps 执行画布所需的依赖（由 app 装配时注入）。
type ExecutorDeps struct {
	Runner Runner
	Wechat WechatReader
}

// Executor 任务画布执行器：从触发器出发，按边 BFS，逐节点执行直到汇合。
type Executor struct {
	Deps ExecutorDeps
	log  interface {
		Infof(string, ...any)
		Warnf(string, ...any)
	}
}

// NewExecutor 构造。
func NewExecutor(deps ExecutorDeps) *Executor {
	return &Executor{Deps: deps, log: common.LogOf("TaskExecutor")}
}

// ExecResult 一次执行的汇总（调度器据此落库）。
type ExecResult struct {
	Status      string
	Summary     string
	SinceTS     int64 // 微信游标推进值（读取后更新）
	Dispatched  []string
}

// Execute 执行一个任务的画布（触发 → 微信读取 → 通知）。reason 取 "schedule" 或 "manual"。
func (e *Executor) Execute(task *Task, reason string) ExecResult {
	// 找出所有触发器作为 BFS 起点。
	var starts []GraphNode
	adj := map[string][]string{}
	for _, n := range task.Graph.Nodes {
		if n.Type == NodeTypeTrigger {
			starts = append(starts, n)
		}
	}
	if len(starts) == 0 {
		return ExecResult{Status: RunStatusFailed, Summary: "任务缺少触发器节点，无法执行"}
	}
	for _, ed := range task.Graph.Edges {
		adj[ed.From] = append(adj[ed.From], ed.To)
	}

	var (
		messages   []WechatMessage
		sinceTS    = task.SinceTS
		dispatched []string
		hasNotify  bool
		errs       []string
		notes      []string
		visited    = map[string]bool{}
	)

	// BFS：每个触发器为独立起点，但整张图共享 messages / sinceTS 上下文。
	for _, start := range starts {
		queue := []string{start.ID}
		for len(queue) > 0 {
			id := queue[0]
			queue = queue[1:]
			if visited[id] {
				continue
			}
			visited[id] = true
			node := task.nodeByID(id)
			if node == nil {
				continue
			}
			if node.Type == NodeTypeWechatRead {
				msgs, newSince, skip := e.readWechat(sinceTS)
				if skip {
					notes = append(notes, "微信未配置或无新消息，未向下游派发")
					continue // 无新消息：本次分支空转结束（不继续下游）
				}
				messages = append(messages, msgs...)
				sinceTS = newSince
			} else if node.Type == NodeTypeNotify {
				hasNotify = true
				ws, es := e.dispatch(task, node, messages)
				dispatched = append(dispatched, ws...)
				errs = append(errs, es...)
			}
			// 触发器与已处理节点：继续下游
			for _, to := range adj[id] {
				if !visited[to] {
					queue = append(queue, to)
				}
			}
		}
	}

	res := ExecResult{SinceTS: sinceTS, Dispatched: dispatched}
	switch {
	case len(errs) > 0:
		res.Status = RunStatusFailed
		res.Summary = fmt.Sprintf("派发 %d 个 worker，%d 个失败：%s", len(dispatched), len(errs), strings.Join(errs, "; "))
	case len(dispatched) > 0:
		res.Status = RunStatusOK
		res.Summary = fmt.Sprintf("已派发 %d 个 worker：%s", len(dispatched), strings.Join(dispatched, ", "))
	case hasNotify:
		res.Status = RunStatusOK
		res.Summary = "通知节点执行完毕（无 worker 被派发）"
	default:
		res.Status = RunStatusOK
		res.Summary = "执行完毕（无通知节点被触发）"
	}
	if len(notes) > 0 {
		res.Summary += "；" + strings.Join(notes, "；")
	}
	return res
}

// readWechat 执行微信读取节点：复用注入的微信读取能力；未配置时返回 skip=true。
func (e *Executor) readWechat(sinceTS int64) (msgs []WechatMessage, newSince int64, skip bool) {
	if e.Deps.Wechat == nil {
		return nil, sinceTS, true
	}
	ready, detail, err := e.Deps.Wechat.Status()
	if err != nil || !ready {
		e.log.Warnf("[schedule] 微信读取节点跳过：未就绪（%s, err=%v）", detail, err)
		return nil, sinceTS, true
	}
	got, err := e.Deps.Wechat.ReadNew(sinceTS)
	if err != nil {
		e.log.Warnf("[schedule] 微信读取失败：%v", err)
		return nil, sinceTS, true
	}
	for _, m := range got {
		if m.TS > newSince {
			newSince = m.TS
		}
	}
	if len(got) == 0 {
		return nil, sinceTS, true
	}
	return got, newSince, false
}

// dispatch 执行通知节点：把任务文本（含微信消息）投给配置的目标 worker。
func (e *Executor) dispatch(task *Task, node *GraphNode, messages []WechatMessage) (dispatched, errs []string) {
	if e.Deps.Runner == nil {
		return nil, []string{"运行引擎未注入"}
	}
	workerIDs := configStringList(node.Config, "workerIds")
	if len(workerIDs) == 0 {
		return nil, []string{"通知节点未配置目标 worker"}
	}
	tmpl := configString(node.Config, "promptTemplate")
	prompt := renderPrompt(tmpl, task, messages)

	for _, wid := range workerIDs {
		wid = strings.TrimSpace(wid)
		if wid == "" {
			continue
		}
		sessionID := common.IDOf("cron")
		if task.SessionStrategy == StrategyReuse {
			sessionID = "cron-" + task.ID
		}
		_, err := e.Deps.Runner.RunForWorkerAsync(wid, prompt, sessionID, loopsvc.RunOptions{})
		if err != nil {
			e.log.Warnf("[schedule] 派发 worker=%s 失败：%v", wid, err)
			errs = append(errs, wid+": "+err.Error())
			continue
		}
		dispatched = append(dispatched, wid)
	}
	return dispatched, errs
}

// renderPrompt 把模板渲染成派发给 worker 的任务文本。
// 支持占位符：{{messages}} 微信消息列表、{{time}} 触发时刻、{{task}} 任务名。
// 没有 {{messages}} 占位时，若有消息则追加在末尾，保证内容不丢。
func renderPrompt(tmpl string, task *Task, messages []WechatMessage) string {
	now := time.Now().Format(time.RFC3339)
	if tmpl == "" {
		tmpl = "请执行任务：{{task}}"
	}
	msgText := formatMessages(messages)
	out := strings.ReplaceAll(tmpl, "{{task}}", task.Name)
	out = strings.ReplaceAll(out, "{{time}}", now)
	if strings.Contains(out, "{{messages}}") {
		out = strings.ReplaceAll(out, "{{messages}}", msgText)
	} else if msgText != "" {
		out += "\n\n微信消息：\n" + msgText
	}
	return out
}

func formatMessages(messages []WechatMessage) string {
	if len(messages) == 0 {
		return ""
	}
	// 按时间排序，便于 worker 按顺序理解上下文
	sorted := append([]WechatMessage(nil), messages...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].TS < sorted[j].TS })
	var b strings.Builder
	for _, m := range sorted {
		fmt.Fprintf(&b, "- %s：%s\n", m.PeerName, m.Content)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (t *Task) nodeByID(id string) *GraphNode {
	for i := range t.Graph.Nodes {
		if t.Graph.Nodes[i].ID == id {
			return &t.Graph.Nodes[i]
		}
	}
	return nil
}

func configString(cfg map[string]any, key string) string {
	if cfg == nil {
		return ""
	}
	if v, ok := cfg[key].(string); ok {
		return v
	}
	return ""
}

func configStringList(cfg map[string]any, key string) []string {
	if cfg == nil {
		return nil
	}
	switch v := cfg[key].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, it := range v {
			if s, ok := it.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
