// Package impl 提供 IBackgroundStore 的进程内默认实现（对齐 Java InMemoryBackgroundStore）。
//
// 每条命令在独立 goroutine 中经 os/exec 执行，输出合并收集到内存；
// 支持前台阻塞等待（可取消 / 超时）与后台常驻（run_in_background=true 立即返回 id）。
package impl

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/bg/services"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

// outputCap 累积输出字符上限（对齐 Java 的 200_000）。
const outputCap = 200_000

// lineBufCap 单行缓冲上限：子进程输出不带换行的超长行时强制截断，防止 lineWriter.buf 无限增长。
const lineBufCap = 1 << 20 // 1MB

// bgStoreMaxRunningPerSession 每会话同时运行的后台任务上限，防止模型循环调用拉起无限进程。
const bgStoreMaxRunningPerSession = 16

// bgStoreMaxEntries 已结束任务在内存中的最大保留条数；超过则 reaper 按结束时间淘汰最旧的已结束任务。
const bgStoreMaxEntries = 2000

// bgStoreTTL 已结束任务的最短保留时长；结束超过该时长才会被 reaper 回收（供 get_task_output 查询）。
const bgStoreTTL = 10 * time.Minute

// bgStoreReapInterval reaper 扫描周期。
const bgStoreReapInterval = 30 * time.Second

// InMemoryBackgroundStore 进程内后台任务存储（默认实现）。
type InMemoryBackgroundStore struct {
	mu         sync.Mutex
	tasks      map[string]*entry
	seq        int64
	maxEntries int
	ttl        time.Duration
	reaperOnce sync.Once
	// eventBus web 事件总线：任务生命周期变化（创建/完成/kill）时通知 SSE 长连接即时推送，
	// 替代前端对 background-tasks 的定时轮询。为 nil 时静默跳过（兼容测试 / 老路径）。
	eventBus *common.WebEventBus
}

// NewInMemoryBackgroundStore 构造空存储，并启动后台回收 goroutine。
func NewInMemoryBackgroundStore() *InMemoryBackgroundStore {
	s := &InMemoryBackgroundStore{
		tasks:      make(map[string]*entry),
		maxEntries: bgStoreMaxEntries,
		ttl:        bgStoreTTL,
	}
	s.reaperOnce.Do(s.startReaper)
	return s
}

// SetEventBus 注入 web 事件总线（由 cmd/server 在装配点调用）。
func (s *InMemoryBackgroundStore) SetEventBus(bus *common.WebEventBus) {
	s.eventBus = bus
}

// publishChange 通知 web 事件总线「后台任务数据有变化」，由 StatusStreamHandler 经 SSE 推给浏览器，
// 替代前端对 background-tasks 的定时轮询。WorkerID 留空：后台任务按 sessionID 维度组织，
// 浏览器端按当前员工面板是否展开决定是否刷新，无需绑定具体 worker。
func (s *InMemoryBackgroundStore) publishChange() {
	if s.eventBus != nil {
		s.eventBus.Publish(common.WebEvent{Type: common.EventBackgroundTasks})
	}
}

type entry struct {
	id        string
	sessionID string
	command   string
	cwd       string
	env       []string // 额外环境变量（"K=V"），仅终端工具注入开发者环境 PATH 时非空

	mu       sync.Mutex
	status   string
	exitCode int
	out      strings.Builder
	cmd      *exec.Cmd
	done     chan struct{}
	doneAt   time.Time
	startedAt time.Time // 任务创建时间（用于计算运行时长）
}

func (s *InMemoryBackgroundStore) StartWithEnv(sessionID, command, cwd string, extraEnv []string) *services.BackgroundTask {
	s.mu.Lock()
	// 每会话并发上限：模型循环调用 run_in_background 可无限拉起常驻进程（每个还常驻输出缓冲），
	// 且这些 running 任务原先永不被 reap 回收。超限时拒绝启动并回一个已失败的任务记录，
	// 保证调用方（tool/impl/terminal_tools.go:171）拿到的 task 非 nil。
	if bgStoreMaxRunningPerSession > 0 {
		running := 0
		for _, x := range s.tasks {
			x.mu.Lock()
			if x.sessionID == sessionID && x.status == services.StatusRunning {
				running++
			}
			x.mu.Unlock()
		}
		if running >= bgStoreMaxRunningPerSession {
			s.seq++
			id := "task-rejected-" + strconv.FormatInt(s.seq, 16)
			e := &entry{
				id:        id,
				sessionID: sessionID,
				command:   command,
				cwd:       cwd,
				status:    services.StatusFailed,
				exitCode:  -1,
				done:      make(chan struct{}),
				doneAt:    time.Now(),
			}
			e.appendOutLocked(fmt.Sprintf(
				"[启动被拒绝] 会话 %s 的后台任务数已达上限 %d，请先 kill_task 结束不再需要的任务。\n",
				sessionID, bgStoreMaxRunningPerSession))
		s.tasks[id] = e
		s.mu.Unlock()
		close(e.done)
		s.publishChange()
		return s.snapshot(e)
	}
}
	s.seq++
	id := "task-" + strconv.FormatInt(time.Now().UnixNano(), 16) + "-" + strconv.FormatInt(s.seq, 16)
	e := &entry{
		id:        id,
		sessionID: sessionID,
		command:   command,
		cwd:       cwd,
		env:       extraEnv,
		status:    services.StatusRunning,
		exitCode:  -1,
		done:      make(chan struct{}),
		startedAt: time.Now(),
	}
	s.tasks[id] = e
	s.mu.Unlock()
	s.publishChange()

	// 确保工作目录：真正生效的是 cmd.Dir（OS 级，对所有子进程有效）+ cmd.exe /D（禁用 AutoRun），
	// cd 前缀仅为冗余保险。start / npm run dev 等派生的子进程会继承 cmd.exe 的工作目录，因此同样落在 cwd。
	// 注意：cd 前缀的语法是平台相关的（cmd 用 `cd /d "x" & cmd`，sh 用 `cd 'x' && cmd`），
	// 早期版本无条件拼 Windows 语法，导致 POSIX 上 cd 报错且 `&` 把命令丢进后台、实际跑在进程自身 cwd。
	execCmd := command
	if cwd != "" {
		execCmd = cdPrefix(cwd) + command
	}

	argv := shellArgv(execCmd)
	// 子进程属性由平台决定：Windows 自己组装原始命令行（引号归我们管），POSIX 建独立进程组。
	cmd := newShellCommand(argv)
	if cwd != "" {
		cmd.Dir = cwd // 双保险：exec.Cmd.Dir 对同进程命令生效
	}
	// 开发者环境注入：仅当调用方（终端工具）携带 extraEnv 时，将其覆盖进子进程环境
	// （只覆盖同名键，保留 SystemRoot / HOME 等其余变量），从而把工具链 bin 目录前置到 PATH。
	if len(e.env) > 0 {
		cmd.Env = mergeEnv(e.env)
	}
	cmd.Stdout = &lineWriter{e: e}
	cmd.Stderr = &lineWriter{e: e}
	e.mu.Lock()
	e.cmd = cmd
	e.mu.Unlock()

	// 同步启动进程：cmd.Start() 仅负责派生子进程、不阻塞等待退出，
	// 因此 e.cmd.Process 在 Start() 返回前已就绪，PID 可立即被 snapshot 捕获
	// （前端面板首屏即显示真实 PID，无需等首次轮询）。阻塞到退出的 cmd.Wait() 留在 goroutine。
	if err := cmd.Start(); err != nil {
		e.mu.Lock()
		e.status = services.StatusFailed
		e.exitCode = -1
		// 必须走 appendOutLocked：此处已持 e.mu，而 appendOut 会再次加锁 → sync.Mutex 不可重入，直接自死锁，
		// 连带 e.done 永不 close，之后 WaitFor/Get/Output/Kill 全部无限阻塞。
		e.appendOutLocked("[启动失败] " + err.Error() + "\n")
		e.doneAt = time.Now()
		e.mu.Unlock()
		close(e.done)
		return s.snapshot(e)
	}

	go func() {
		_ = cmd.Wait()
		e.mu.Lock()
		if e.status == services.StatusRunning {
			e.status = services.StatusDone
		}
		if e.exitCode == -1 && cmd.ProcessState != nil {
			e.exitCode = cmd.ProcessState.ExitCode()
		}
		// doneAt 必须在锁内赋值：reap() 在持 e.mu 时读它，锁外写会 data race。
		e.doneAt = time.Now()
		e.mu.Unlock()
		close(e.done)
		s.publishChange()
	}()

	return s.snapshot(e)
}

func (s *InMemoryBackgroundStore) Get(id string) *services.BackgroundTask {
	s.mu.Lock()
	e := s.tasks[id]
	s.mu.Unlock()
	if e == nil {
		return nil
	}
	return s.snapshot(e)
}

func (s *InMemoryBackgroundStore) Output(id string) string {
	s.mu.Lock()
	e := s.tasks[id]
	s.mu.Unlock()
	if e == nil {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.out.String()
}

func (s *InMemoryBackgroundStore) Forget(id string) {
	s.mu.Lock()
	delete(s.tasks, id)
	s.mu.Unlock()
}

// startReaper 启动后台回收 goroutine：周期性淘汰已结束且超过 TTL 的任务，并在超过容量上限时淘汰最旧的已结束任务。
// running 状态的任务（含 run_in_background 常驻服务）永不被自动回收，保证 kill_task / get_task_output 在运行期始终可用。
func (s *InMemoryBackgroundStore) startReaper() {
	go func() {
		defer func() {
			// B8：reaper 是永久循环 goroutine，单点 panic 会终止整个进程并让回收器静默停摆，必须兜底
			if rec := recover(); rec != nil {
				log.Printf("[bg] reaper panic recovered: %v", rec)
			}
		}()
		t := time.NewTicker(bgStoreReapInterval)
		defer t.Stop()
		for range t.C {
			s.reap()
		}
	}()
}

func (s *InMemoryBackgroundStore) reap() {
	s.mu.Lock()
	defer s.mu.Unlock()
	type finished struct {
		id string
		at time.Time
	}
	var fin []finished
	for id, e := range s.tasks {
		e.mu.Lock()
		running := e.status == services.StatusRunning
		at := e.doneAt
		e.mu.Unlock()
		if !running {
			fin = append(fin, finished{id, at})
		}
	}
	now := time.Now()
	// TTL 淘汰：结束超过 ttl 的直接回收
	for _, f := range fin {
		if now.Sub(f.at) > s.ttl {
			delete(s.tasks, f.id)
		}
	}
	// 容量淘汰：仍超过上限时，按结束时间升序淘汰最旧的已结束任务（running 任务不在 fin 中，永不被删）
	if s.maxEntries > 0 && len(s.tasks) > s.maxEntries {
		sort.Slice(fin, func(i, j int) bool { return fin[i].at.Before(fin[j].at) })
		over := len(s.tasks) - s.maxEntries
		for i := 0; i < len(fin) && over > 0; i++ {
			if _, ok := s.tasks[fin[i].id]; ok {
				delete(s.tasks, fin[i].id)
				over--
			}
		}
	}
}

func (s *InMemoryBackgroundStore) WaitFor(id string, ms int64, cancelled func() bool) bool {
	s.mu.Lock()
	e := s.tasks[id]
	s.mu.Unlock()
	if e == nil {
		return true
	}
	deadline := int64(0)
	if ms > 0 {
		deadline = time.Now().UnixMilli() + ms
	}
	// 复用单个 Ticker：原实现每次迭代新建 time.After(150ms)，等 30s 会留下约 200 个 Timer 直到各自超时才回收。
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		e.mu.Lock()
		running := e.status == services.StatusRunning
		e.mu.Unlock()
		if !running {
			return true
		}
		if cancelled != nil && cancelled() {
			s.Kill(id)
			return false
		}
		if deadline != 0 && time.Now().UnixMilli() >= deadline {
			s.Kill(id)
			return false
		}
		select {
		case <-e.done:
			return true
		case <-ticker.C:
		}
	}
}

func (s *InMemoryBackgroundStore) Kill(id string) {
	s.mu.Lock()
	e := s.tasks[id]
	s.mu.Unlock()
	if e == nil {
		return
	}
	e.mu.Lock()
	proc := e.cmd
	if e.status == services.StatusRunning {
		e.status = services.StatusKilled
	}
	e.mu.Unlock()
	killTree(proc)
	s.publishChange()
}

func (s *InMemoryBackgroundStore) List(sessionID string) []*services.BackgroundTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	blank := sessionID == "" || strings.TrimSpace(sessionID) == ""
	out := make([]*services.BackgroundTask, 0, len(s.tasks))
	for _, e := range s.tasks {
		if blank || e.sessionID == sessionID {
			out = append(out, s.snapshot(e))
		}
	}
	return out
}

// Start 启动一个后台命令（无额外环境），返回任务 id。委托 StartWithEnv（保持旧调用方契约）。
func (s *InMemoryBackgroundStore) Start(sessionID, command, cwd string) *services.BackgroundTask {
	return s.StartWithEnv(sessionID, command, cwd, nil)
}

// mergeEnv 把 extra（"K=V"）覆盖进当前进程环境副本，返回完整 env 列表。
// 仅覆盖同名键，其余环境变量（含 Windows 必需的 SystemRoot / HOME 等）原样保留，
// 避免子进程因丢失关键环境变量而启动失败。
func mergeEnv(extra []string) []string {
	m := map[string]string{}
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i >= 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	for _, kv := range extra {
		if i := strings.IndexByte(kv, '='); i >= 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

// ------------------------------------------------------------ 内部

func (s *InMemoryBackgroundStore) snapshot(e *entry) *services.BackgroundTask {
	e.mu.Lock()
	defer e.mu.Unlock()

	var pid int
	if e.cmd != nil && e.cmd.Process != nil {
		pid = e.cmd.Process.Pid
	}

	var durationMs int64
	if !e.startedAt.IsZero() {
		if e.status == services.StatusRunning {
			durationMs = time.Since(e.startedAt).Milliseconds()
		} else if !e.doneAt.IsZero() {
			durationMs = e.doneAt.Sub(e.startedAt).Milliseconds()
		}
	}

	port := detectPort(e.command)
	url := ""
	if port > 0 {
		url = fmt.Sprintf("http://localhost:%d", port)
	}

	return &services.BackgroundTask{
		ID:         e.id,
		SessionID:  e.sessionID,
		Command:    e.command,
		Cwd:        e.cwd,
		Status:     e.status,
		ExitCode:   e.exitCode,
		PID:        pid,
		StartedAt:  e.startedAt.Format(time.RFC3339),
		Port:       port,
		URL:        url,
		DurationMs: durationMs,
	}
}

func (e *entry) appendOut(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.appendOutLocked(s)
}

// appendOutLocked 写入输出缓冲（不加锁版本，约定调用方已持有 e.mu）。
func (e *entry) appendOutLocked(s string) {
	if e.out.Len() < outputCap {
		e.out.WriteString(s)
	}
}

// lineWriter 行缓冲写入器：把进程输出按行收集进 entry 缓冲（带 200K 上限），合并 stdout/stderr。
type lineWriter struct {
	e   *entry
	buf []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	// 行缓冲上限：子进程持续输出不带换行的超长行时，w.buf 会无限增长，
	// 使下游 entry 的 outputCap 保护完全失效。超过阈值强制截断并补一个换行使其落库。
	if len(w.buf) > lineBufCap {
		w.e.appendOut(string(w.buf[:lineBufCap]) + "\n[输出行过长已截断]\n")
		w.buf = w.buf[:0]
		return len(p), nil
	}
	for {
		idx := bytes.IndexByte(w.buf, '\n')
		if idx < 0 {
			break
		}
		line := string(w.buf[:idx])
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		w.e.appendOut(line + "\n")
		w.buf = w.buf[idx+1:]
	}
	return len(p), nil
}

// cdPrefix 构造「先切目录再执行命令」的 shell 前缀（平台相关）。
func cdPrefix(cwd string) string {
	if isWindows() {
		// /d 兼容跨盘符切换；& 连接下一条命令（cmd 语法，与 shellArgv 的 cmd.exe /c 匹配）。
		// 路径【加】引号：命令行现在由 shellCmdLine 原始拼装，引号原样下发（配合 /s），
		// 不再像 M1 之前那样被 Go 转义成 \"。实测 cmd 的 cd 会把行尾整段当参数，所以纯空格
		// 甚至括号目录不加引号也能切过去 —— 真正需要引号的是含 `&` 的目录名：
		// 不加就会被 cmd 当命令分隔符，cd 到截断的前半段、剩下半段被当成命令执行。
		// 真正的工作目录仍由 cmd.Dir（cmd.exe /D 已禁用 AutoRun）保证，这一句是给 `start`
		// 之类派生子进程看的：它们继承的是 cmd.exe 的当前目录。
		return `cd /d "` + cwd + `" & `
	}
	// POSIX：单引号包裹目录，&& 保证 cd 失败时不执行后续命令（避免跑在错误目录）。
	return "cd '" + strings.ReplaceAll(cwd, `'`, `'\''`) + "' && "
}

func isWindows() bool {
	return runtime.GOOS == "windows"
}

// shellArgv 构造平台 shell 命令参数。
func shellArgv(command string) []string {
	if isWindows() {
		// /D 禁用 Command Processor 的 AutoRun：用户机器上该注册表项常被设为 `cd /d <某目录>`，
		// 会导致每次 cmd.exe 启动都被强行切到 AutoRun 目录，覆盖下面的 cmd.Dir 与 cd 前缀，
		// 使 run_terminal_cmd 永远跑在错误目录、找不到 worker 工作区里的文件。
		// /s 让 cmd.exe 无条件剥掉 /c 后面首尾那一对引号（正是 shellCmdLine 补上的那一对），
		// 不必依赖它那四条「保留引号」判据。实测：本仓库的命令行形状（首字符必为我们补的引号、
		// 第三个字符不是引号）本来就走不到「保留」分支，去掉 /s 现有夹具依然绿 ——
		// 因此 /s 是**确定化**（把结果写成契约，而不是靠对判据的推演），不是 M1 的修法本身。
		// 真正的修法是 shellCmdLine 不再让 Go 把内部的 `"` 转义成 `\"`。
		return []string{"cmd.exe", "/D", "/s", "/c", command}
	}
	return []string{"/bin/sh", "-c", command}
}

// shellCmdLine 按 Windows 命令行规则拼出**原始**命令行，供 syscall.SysProcAttr.CmdLine 使用。
//
// argv 的最后一个元素是整条用户命令，它**不加转义**、只补一对最外层引号：Go 默认拼装会把里面的
// `"` 变成 `\"`，而 cmd.exe 不认 `\"` ⇒ `"C:/Program Files/node.exe" hello.js` 报
// 「不是内部或外部命令」（缺陷 M1）。最外层这一对是给 cmd.exe 剥的，内部引号则原样交给它自己解析。
// （`/s` 只是把这层解析变成无条件，实测去掉它这些用例照样绿 —— 挡 bug 的是「不转义」，不是 `/s`，
// 账见 shellArgv 的注释。）
func shellCmdLine(exePath string, argv []string) string {
	parts := append([]string{quoteCmdLiteral(exePath)}, argv[1:len(argv)-1]...)
	return strings.Join(parts, " ") + ` "` + argv[len(argv)-1] + `"`
}

// quoteCmdLiteral 只在含空白时补一对引号（可执行文件路径本身不含引号，故无需转义）。
func quoteCmdLiteral(s string) string {
	if !strings.ContainsAny(s, " \t") {
		return s
	}
	return `"` + s + `"`
}

// detectPort 从命令文本中自动检测端口号。
//
// 支持常见模式：-p 8080、--port=3000、:9090、server 8888 等。
// 多个端口匹配时取第一个；未匹配到返回 0。
var portDetectPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)-p\s+(\d+)`),                    // -p 8080
	regexp.MustCompile(`(?i)--port[=:]\s*(\d+)`),           // --port=3000 / --port:3000 / --port 3000
	regexp.MustCompile(`:(\d+)\s*$`),                       // cmd :9090 (末尾)
	regexp.MustCompile(`(?i)(?:server|listen|host)\s+(\d+)$`), // python -m SimpleHTTPServer 8888
	regexp.MustCompile(`(?i)\b(\d{4,5})\s*(?:$|["'\s])`), // 独立 4-5 位数字（兜底，低优先级）
}

func detectPort(command string) int {
	for _, re := range portDetectPatterns {
		m := re.FindStringSubmatch(command)
		if len(m) >= 2 {
			if p, err := strconv.Atoi(m[1]); err == nil && p > 0 && p <= 65535 {
				return p
			}
		}
	}
	return 0
}

// killTree 强杀进程树（先 SIGTERM 后由 kill 兜底 SIGKILL）。
//
// Windows 用 taskkill /T 递归结束整棵进程树；POSIX 用进程组信号。
func killTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if isWindows() {
		killer := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
		subproc.NoConsole(killer)
		_ = killer.Run()
		return
	}
	killer := exec.Command("kill", "-9", "-"+strconv.Itoa(pid))
	subproc.NoConsole(killer)
	_ = killer.Run()
	_ = cmd.Process.Kill()
}
