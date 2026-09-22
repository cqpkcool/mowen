// Package filesnap 工作区影子快照：量出「一轮对话改了哪些文件、各多少行」。
//
// 为什么用影子 git 而不是在写文件的工具里累加计数：
//   - 累加会把同一文件改三次算成三份改动，而用户要的是「这轮之后这个文件净变化」；
//   - run_terminal_cmd / 后台进程改的文件根本不经过工具入口，累加永远漏；
//   - 净变化 = 轮次开始前的版本 与 结束后的版本 之差，这恰好就是 git 的 numstat。
//
// 影子仓库放在 <rootDir>/shadow/<工作区路径哈希>，gitdir 与 worktree 分离，
// 绝不往用户工作区里写任何东西，也不碰工作区自带的 .git（对标 opencode 的 snapshot 做法）。
package filesnap

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// ErrUnavailable 影子快照不可用（没有 git 二进制 / 快照失败 / 工作区取不到）。
// 调用方据此**跳过**改动芯片——宁可少显示，也不给一个伪造的计数。
var ErrUnavailable = errors.New("filesnap: 影子快照不可用")

const (
	// addTimeoutSec 首轮要把整个工作区入库（git add -A），给足余量；之后索引复用，实测远快于此。
	addTimeoutSec = 60
	// diffTimeoutSec 两个 tree 之间算差异只读对象库，秒级。
	diffTimeoutSec = 20
	// maxFiles 单轮改动文件数上限：超出只保留改动行数最多的若干条，
	// 防止一次失控的批量重写把 messages.files_json 撑成 MB 级行。
	maxFiles = 500
)

// Change 一个文件在本轮的净改动。
type Change struct {
	// Path 相对工作区的路径（git 输出即相对路径，且已关闭引号转义以保留中文名）。
	Path string `json:"path"`
	// Additions/Deletions 净增/净删行数。二进制文件为 0（git 给的是 "-"）。
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
	// Binary 该文件按二进制处理，行数不可信。
	Binary bool `json:"binary,omitempty"`
	// Kind added / modified / deleted。
	Kind string `json:"kind"`
}

// changed 改动行数（排序与截断口径）。
func (c Change) changed() int { return c.Additions + c.Deletions }

// 状态取值（与前端芯片的图标一一对应，改一处必须同步另一处）。
const (
	KindAdded    = "added"
	KindModified = "modified"
	KindDeleted  = "deleted"
)

// Snapshooter 影子快照器。零值不可用，必须经 New。
type Snapshooter struct {
	shadowRoot string

	once     sync.Once
	gitBin   string
	gitFound bool

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// New 创建快照器；shadowRoot 是影子仓库的存放根（传配置的 RootDir，即 .mowen 目录）。
func New(shadowRoot string) *Snapshooter {
	return &Snapshooter{shadowRoot: shadowRoot, locks: map[string]*sync.Mutex{}}
}

// resolveGit 定位 git 二进制：MOWEN_GIT_BIN 显式指定优先，其次 PATH。进程内只探一次。
//
// MOWEN_GIT_BIN=off（或 none）是显式关闭开关：本机没有 git 时功能会自动降级，
// 但装了 git 又不想让每轮跑快照的人需要一个明确的关法（也供测试钉降级路径）。
func (s *Snapshooter) resolveGit() {
	s.once.Do(func() {
		p := strings.ToLower(strings.TrimSpace(os.Getenv("MOWEN_GIT_BIN")))
		if p == "off" || p == "none" {
			return
		}
		if p != "" {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				s.gitBin, s.gitFound = p, true
				return
			}
		}
		if p, err := exec.LookPath("git"); err == nil {
			s.gitBin, s.gitFound = p, true
		}
	})
}

// Available 报告本机是否有 git。没有则整条改动统计功能静默关闭。
func (s *Snapshooter) Available() bool {
	s.resolveGit()
	return s.gitFound
}

// lockOf 取（或建）某工作区的串行锁。
//
// 同一工作区的影子仓库共享一个索引文件，两个并发轮次同时 `git add` 会互相踩索引；
// 不同工作区各有影子库，互不影响，所以锁按工作区粒度而不是全局。
func (s *Snapshooter) lockOf(worktree string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.locks[worktree]; ok {
		return l
	}
	l := &sync.Mutex{}
	s.locks[worktree] = l
	return l
}

// gitDirOf 工作区对应的影子 gitdir 路径（在影子根下，按绝对路径哈希命名）。
func (s *Snapshooter) gitDirOf(worktree string) string {
	sum := sha1.Sum([]byte(strings.ToLower(filepath.Clean(worktree))))
	return filepath.Join(s.shadowRoot, "shadow", hex.EncodeToString(sum[:]))
}

// Capture 给工作区当前状态拍一张快照，返回 tree 哈希（后续 Diff 的两个端点之一）。
//
// 只写对象库 + 索引，不产生 commit、不动任何 ref ⇒ 影子仓库永远只有对象在增长。
// 失败返回 ErrUnavailable（含工作区不存在的情况），调用方跳过本轮统计。
func (s *Snapshooter) Capture(worktree string) (string, error) {
	if !s.Available() {
		return "", ErrUnavailable
	}
	fi, err := os.Stat(worktree)
	if err != nil || !fi.IsDir() {
		return "", ErrUnavailable
	}
	gitDir := s.gitDirOf(worktree)
	lock := s.lockOf(worktree)
	lock.Lock()
	defer lock.Unlock()

	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		return "", fmt.Errorf("%w: 建影子仓库目录失败 %v", ErrUnavailable, err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "HEAD")); err != nil {
		// 建库这一步不能带 --work-tree：git 见了它就把 `init --bare` 当成「在已有工作区里
		// 重新初始化」，直接 128 退出。所以建库单独走裸命令。
		if out, err := s.runBare(addTimeoutSec, gitDir, "init", "--bare", "-q"); err != nil {
			return "", fmt.Errorf("%w: git init 失败 %v%s", ErrUnavailable, err, briefOut(out))
		}
	}
	if out, err := s.run(worktree, gitDir, addTimeoutSec, "add", "-A"); err != nil {
		return "", fmt.Errorf("%w: git add 失败 %v%s", ErrUnavailable, err, briefOut(out))
	}
	out, err := s.run(worktree, gitDir, diffTimeoutSec, "write-tree")
	if err != nil {
		return "", fmt.Errorf("%w: git write-tree 失败 %v%s", ErrUnavailable, err, briefOut(out))
	}
	tree := strings.TrimSpace(out)
	if tree == "" {
		return "", fmt.Errorf("%w: write-tree 返回空", ErrUnavailable)
	}
	return tree, nil
}

// Diff 两个快照之间「to 相对 from」的净改动。from==to 时返回空。
//
// --no-renames：改名按「删 + 增」两条计，不做相似度猜测（猜错的改名比拆开的两条更难解释）。
// 结果按路径排序，保证同一组改动在任何时候输出顺序一致（前端与测试都依赖这点）。
func (s *Snapshooter) Diff(worktree, from, to string) ([]Change, error) {
	if !s.Available() || from == "" || to == "" {
		return nil, ErrUnavailable
	}
	if from == to {
		return nil, nil
	}
	gitDir := s.gitDirOf(worktree)
	lock := s.lockOf(worktree)
	lock.Lock()
	defer lock.Unlock()

	numOut, err := s.run(worktree, gitDir, diffTimeoutSec, "diff", "--numstat", "--no-renames", from, to)
	if err != nil {
		return nil, fmt.Errorf("%w: git diff 失败 %v%s", ErrUnavailable, err, briefOut(numOut))
	}
	statusOut, _ := s.run(worktree, gitDir, diffTimeoutSec, "diff", "--name-status", "--no-renames", from, to)

	kinds := map[string]string{}
	for _, line := range strings.Split(statusOut, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) < 2 {
			continue
		}
		kinds[f[len(f)-1]] = normalizeKind(f[0])
	}

	var out []Change
	for _, line := range strings.Split(numOut, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		f := strings.SplitN(line, "\t", 3)
		if len(f) < 3 {
			continue
		}
		c := Change{Path: f[2], Kind: kinds[f[2]]}
		if c.Kind == "" {
			c.Kind = KindModified
		}
		// git 对二进制文件给 "-"：行数无意义，如实标出来而不是写成 0/0（0/0 会被当成空改动）。
		if f[0] == "-" || f[1] == "-" {
			c.Binary = true
		} else {
			c.Additions, _ = strconv.Atoi(f[0])
			c.Deletions, _ = strconv.Atoi(f[1])
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	if len(out) > maxFiles {
		// 截断口径：先按改动行数留最多的，再恢复路径序，避免每次刷新列出的都是不同的一批。
		sort.Slice(out, func(i, j int) bool { return out[i].changed() > out[j].changed() })
		kept := append([]Change(nil), out[:maxFiles]...)
		sort.Slice(kept, func(i, j int) bool { return kept[i].Path < kept[j].Path })
		common.LogOf("FileSnap").Warnf("本轮改动文件数 %d 超过上限 %d，只上报改动最多的 %d 条",
			len(out), maxFiles, len(kept))
		out = kept
	}
	return out, nil
}

// Encode 改动清单 → 落库 / 下发用的 JSON 数组。空清单返回空串：调用方据此跳过写入，
// 前端「没有这个字段」= 不显示芯片，而不是显示一个「0 个文件」的芯片。
func Encode(cs []Change) string {
	if len(cs) == 0 {
		return ""
	}
	b, err := json.Marshal(cs)
	if err != nil {
		return ""
	}
	return string(b)
}

// Totals 一组改动的汇总：文件数 / 净增行 / 净删行 / 二进制文件数。
func Totals(cs []Change) (files, adds, dels, binaries int) {
	for _, c := range cs {
		files++
		adds += c.Additions
		dels += c.Deletions
		if c.Binary {
			binaries++
		}
	}
	return
}

// run 跑一条带工作区的 git 命令：gitdir 与 worktree 全部显式传入，绝不依赖当前目录下的 .git。
//
// 刻意屏蔽用户的全局/系统 gitconfig（GIT_CONFIG_GLOBAL/SYSTEM 指向不存在的路径）：
// 计数只能由磁盘上的真实内容决定，不能由本机偏好决定。已被测试钉住的那一条是
// core.excludesFile —— 用户机器上的全局忽略规则会让模型刚写的文件从芯片里凭空消失
// （少报比不报更糟：UI 会理直气壮地说「没改」）。顺带也挡住了全局 [diff] 调优、
// core.ignorecase 之类让行数口径漂移的配置。
// 工作区自己的 .gitignore 仍然生效（那是项目语义，不是本机偏好）。
//
// core.bare=false：影子库是 `git init --bare` 建的（配置里 core.bare=true），而 add / write-tree
// 要对着工作区跑。命令行的 --work-tree 其实已经压过了它（去掉这条测试仍绿，本机 git 2.39），
// 但这正是「版本一变就全线静默失效」的形状 —— 留着，成本是一行参数。
func (s *Snapshooter) run(worktree, gitDir string, timeoutSec int, args ...string) (string, error) {
	return s.exec(timeoutSec, gitDir, worktree,
		append([]string{"-c", "core.quotePath=false", "-c", "core.bare=false",
			"--git-dir", gitDir, "--work-tree", worktree}, args...))
}

// runBare 建库专用：不带 --git-dir/--work-tree，在影子库目录里原地执行。
func (s *Snapshooter) runBare(timeoutSec int, gitDir string, args ...string) (string, error) {
	return s.exec(timeoutSec, gitDir, gitDir, args)
}

// exec 跑一条 git 命令。成功返回 stdout；失败返回 stderr（调用方 briefOut 一下就能进日志，
// 而出错时的 stdout 本来就是空的）。超时单独成错，别和「git 觉得没问题」混成一类。
func (s *Snapshooter) exec(timeoutSec int, gitDir, dir string, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.gitBin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+filepath.Join(gitDir, "no-such-global-config"),
		"GIT_CONFIG_SYSTEM="+filepath.Join(gitDir, "no-such-system-config"),
		"GIT_TERMINAL_PROMPT=0",
	)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return stdout.String(), fmt.Errorf("git %s 超时（%ds）", args[0], timeoutSec)
	}
	if err != nil {
		return stderr.String(), err
	}
	return stdout.String(), nil
}

// normalizeKind git 的 status 字母 → 我们的三类。R（改名）在 --no-renames 下不会出现，
// C（复制）按新增处理。空串（拿不到 status 行）回落 modified。
func normalizeKind(letter string) string {
	letter = strings.ToUpper(strings.TrimSpace(letter))
	if letter == "" {
		return KindModified
	}
	switch letter[:1] {
	case "A":
		return KindAdded
	case "D":
		return KindDeleted
	default:
		return KindModified
	}
}

// briefOut 把 git 的 stderr 尾巴收成一句可进日志的短文本。
func briefOut(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) > 160 {
		s = string(r[:160]) + "…"
	}
	return ": " + s
}
