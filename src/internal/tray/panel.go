package tray

import (
	"errors"
	"os"
	"os/exec"
	"sync"

	"github.com/mowen/mowen-go/src/internal/subproc"
)

// Proc 是被起起来的那个面板窗口（一个真实的浏览器进程）。
// 抽成接口的理由和 autostart 的 store 一样：真进程没法在 CI 里反复起，
// 而「第二次点击不许再起一个窗口」这条规矩恰恰只有靠假进程才钉得住。
type Proc interface {
	Pid() int
	Alive() bool
	Close() error
}

// ErrNoVisibleWindow 表示这个进程还活着，但它名下已经没有可见窗口。
//
// 调用方（Panel.Show）据此**忘掉这个进程并重起一张窗**，而不是把错误原样报给用户：
// 留着这个 pid，此后每一次点击都会落到同一次失败上 —— 菜单上明明写着「打开主界面」
// （或「状态面板」），按下去却永远什么都不出现，而日志里只有第一次那一行。
// 真机 2026-10-08：Edge 关窗后主进程 lingering，连续三次带回前台失败，此后主界面再也召不回来。
//
// 与「前台锁拒绝」严格区分：后者窗口还在（任务栏在闪），重起只会多出一扇窗，所以照旧报错。
var ErrNoVisibleWindow = errors.New("进程还活着，但它名下没有可见窗口")

// ProcessLauncher 起一个进程。默认实现用 os/exec；测试装一个记账的假实现。
type ProcessLauncher func(exe string, args []string) (Proc, error)

// PanelSpec 是「这一次要把窗口起在哪」的全部输入。面板与主界面窗共用这一份形状。
type PanelSpec struct {
	Exe        string
	URL        string
	ProfileDir string
	// ExtraArgs 是调用方追加在固定命令行之后的参数（主界面窗「居中」那一枚走在这一格）。
	// 挂在 spec 而不是塞进 command：command 管「这张窗是什么」，这里管「这一次开在哪」——
	// 复用既有窗口的那几趟根本不会用到它（不重起就没有位置可言）。
	ExtraArgs []string
}

// Panel 管一张 app 模式窗口的生命周期：**这个管理器手里最多只有一个**。
//
// 为什么必须自己管：那是一张独立配置目录的浏览器进程，托盘被连点五下就会得到五个窗口
// （每个都是一整个浏览器进程，几百 MB）。桌面应用的常识是「再点一次 = 把那个窗口带到前面」，
// 而这条常识需要一个地方记住「现在有没有、是哪个 pid」。
//
// 只配一个 Panel 实例：这张表的承诺是「一个管理器一个窗口」，主界面窗始终只有一张，
// 连点「打开主界面」只会把那一扇带到前台而不是再起一个进程。
type Panel struct {
	launch     ProcessLauncher
	foreground func(pid int) error
	// command 是「这一张窗该带哪些参数」那一份决定（主界面走 MainCommand）。
	// 挂在字段上而不是写死在 Show 里：构造器决定命令行，于是「主界面用了面板的尺寸」这种错在形状上就无处可犯。
	command func(exe, url, profileDir string) ([]string, error)

	mu  sync.Mutex
	cur Proc
}

// NewMainWindow 装配主界面窗的管理器。foreground 可以为 nil（本平台没有把窗口带到前台的手段），
// 此时对活着的进程**不做任何事**—— 不重开第二个，也不报错。
func NewMainWindow(launch ProcessLauncher, foreground func(pid int) error) *Panel {
	return &Panel{launch: launch, foreground: foreground, command: MainCommand}
}

// Show 显示窗口：活着就带到前台，死了或没有才重起一个。
func (p *Panel) Show(spec PanelSpec) error {
	if p.launch == nil {
		return errors.New("没有接线进程启动器，面板起不来")
	}
	args, err := p.command(spec.Exe, spec.URL, spec.ProfileDir)
	if err != nil {
		return err
	}
	// 追加参数排在固定命令行之后：浏览器对同类旗子一般取最后一个，调用方追加的
	// 「这一次开在哪」因此稳赢 command 里那份「这张窗是什么」。
	args = append(args, spec.ExtraArgs...)

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur != nil && p.cur.Alive() {
		if p.foreground == nil {
			return nil
		}
		if err := p.foreground(p.cur.Pid()); err == nil {
			return nil
		} else if !errors.Is(err, ErrNoVisibleWindow) {
			return err
		}
		// 带回前台失败，且对方名下已经没有可见窗口：窗口是真的没了（浏览器进程 lingering
		// 是已验证的形状，见 ErrNoVisibleWindow）。留着这个 pid，此后每一次点击都落空，
		// 所以忘掉它并重起一张；旧进程一并收掉 —— 无窗僵尸没有任何读者
		// （Shutdown 只收记账里的那一个，不收它就是每次点一次漏一个进程）。
		_ = p.cur.Close()
		p.cur = nil
	}
	// 走到这里说明上一个进程已经没了（用户自己关掉窗口 —— app 模式下关窗即退进程）。
	// 先把它忘掉再起新的：留着死 pid 会让下一次 Show 以为「还在」而什么都不做，
	// 于是面板变成一个再也召不回来的幽灵。
	p.cur = nil
	proc, err := p.launch(spec.Exe, args)
	if err != nil {
		return err
	}
	p.cur = proc
	return nil
}

// Close 收掉面板进程。托盘退出（= 宿主服务要退）时必须调它：
// 留一个指向已死端口的窗口在屏幕上，就是让用户明天去问「为什么它说连不上」。
func (p *Panel) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.cur
	p.cur = nil
	if cur == nil || !cur.Alive() {
		return nil
	}
	return cur.Close()
}

// Visible 报告面板此刻是否存在（测试与状态查询用）。
func (p *Panel) Visible() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cur != nil && p.cur.Alive()
}

// SpawnLauncher 是生产用的 ProcessLauncher。
//
// 刻意不在调用处 Wait：面板进程由 p.cur 记账，托盘退出时统一 Close。
// 也不隐藏窗口 —— 它本来就是要给人看的：subproc.NoConsole 只关掉「给子进程配一张控制台」，
// 对浏览器这种 GUI 子进程是空操作，藏不了它（会藏窗口的是 SysProcAttr.HideWindow，那份刻意没用）。
func SpawnLauncher(exe string, args []string) (Proc, error) {
	cmd := exec.Command(exe, args...)
	subproc.NoConsole(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &osProc{cmd: cmd, exited: make(chan struct{})}
	// 另起一个 goroutine 去等它退出。这一步是**必须**的，不是收尾礼节：
	// 直接在 Alive() 里 cmd.Wait() 会把调用线程挂到进程结束为止 ——
	// 而调用方是托盘那一条协程（每秒的刷新与每一行的点击都在那里），结果是整个托盘
	// 连同图标一起冻住。
	go func() {
		_ = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

type osProc struct {
	cmd    *exec.Cmd
	exited chan struct{}
}

func (o *osProc) Pid() int {
	if o.cmd.Process == nil {
		return 0
	}
	return o.cmd.Process.Pid
}

// Alive 只读一个已关闭的 channel，绝不阻塞。
//
// 判据不用 os.FindProcess（Windows 上它对不存在的 pid 也返回成功），也不看窗口标题
// （用户可能只是把窗口最小化，或者弹层还没画出来 —— 两种都会误判成「没了」）。
func (o *osProc) Alive() bool {
	select {
	case <-o.exited:
		return false
	default:
		return true
	}
}

func (o *osProc) Close() error {
	if !o.Alive() || o.cmd.Process == nil {
		return nil
	}
	return o.cmd.Process.Kill()
}

// FinderFromEnv 用真实环境装配一个 BrowserFinder。
//
// 为什么要这个构造器而不是让调用方手填三个钩子：漏填 Exists 的后果是
// 「本机明明有 Edge，却报找不到浏览器」，而这条只能靠运行时才发现 —— 所以默认值在这里补齐，
// 调用方只负责注入 AppPath 这一个平台相关项。
func FinderFromEnv() BrowserFinder {
	return BrowserFinder{
		Env:      envMap(),
		LookPath: exec.LookPath,
		Exists:   fileExists,
	}
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func envMap() map[string]string {
	out := map[string]string{}
	for _, kv := range os.Environ() {
		if i := indexOf(kv, '='); i > 0 {
			out[kv[:i]] = kv[i+1:]
		}
	}
	return out
}

func indexOf(s string, c byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return i
		}
	}
	return -1
}
