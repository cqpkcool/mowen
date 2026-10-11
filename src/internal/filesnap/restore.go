package filesnap

// 按影子快照回退工作区：把一组文件恢复成「某张 tree 里的那个样子」。
//
// 与 worktree.go 那一族真实仓库写操作的区别：这里**完全不碰用户 `.git`**，读的是影子库
// （filesnap.go 建的分离式 gitdir）里已经躺在对象库中的那些 blob，写的是磁盘上的工作文件。
// 所以工作区没建过仓库也能回退，回退也不会往用户历史里塞任何提交。
//
// 三条承重设计：
//
//  1. **裁判是 tree，不是 files_json.kind**。清单是某一轮 diff 出来的「当时相对当时」，
//     而回退要的是「这个路径在基准那张 tree 里到底有没有内容」。两者可以不一致
//     （清单被后续重构改过、kind 判错、库里对象被清过），一旦拿 kind 当依据，
//     「基准里其实有、清单说是 added」就会被执行成删除 —— 把用户本来就有的文件删了，
//     且报的是「回退成功」。所以先整棵 ls-tree 拿真值，命中才恢复、未命中才删。
//
//  2. **两次 spawn 拿全部内容**，不是 N 次。ls-tree 一次拿全树元数据（含每个路径的 blob
//     哈希与字节数），cat-file --batch 一条常驻进程按哈希逐个吐正文。Windows 上每次起
//     子进程几十毫秒起步，一轮改 300 个文件若逐个 cat-file 就是一个同步 HTTP 请求里
//     十几秒的进程风暴。喂给 batch 的是 ls-tree 给回来的 40 位十六进制哈希，
//     不是拼出来的 `<tree>:<路径>` —— 路径里出现 `:` 或任何 revparse 语法都不会改变含义。
//
//  3. **逐文件临时文件 + rename**，不原地截断重写。回退本身是「把内容换回去」这个动作里
//     最容易中途失败的一种（磁盘满 / 文件被编辑器锁住 / 进程被杀），原地截断的失败形态是
//     「文件还在、内容没了」，比失败本身糟得多。

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/subproc"
)

// ErrTreeGone 基准那张 tree 在影子库里读不出来了（影子库被手工清过 / 工作目录换过 ——
// 影子库按工作区绝对路径哈希分库，换了目录就是换了库）。
//
// 单独立一个哨兵而不是塞进 ErrUnavailable：这两句对用户是不同的出路，前者要说「回退不了了」，
// 后者要说「本机没有 git」。混成一句的话，装了 git 的人会以为要装 git。
var ErrTreeGone = errors.New("filesnap: 基准快照读不出来")

// RestoreAction 一个路径在回退里的处置。
type RestoreAction string

const (
	// ActionRestore 基准里有这个路径 → 把正文写回去。
	ActionRestore RestoreAction = "restore"
	// ActionDelete 基准里没有 → 这个文件是任务新增的，删掉。
	ActionDelete RestoreAction = "delete"
)

// RestorePlan 一个路径的处置决定。Reason 非空表示「不动它」，Action 届时空。
type RestorePlan struct {
	Path   string        `json:"path"`   // 工作区相对路径（斜杠分隔，来自 git 自己的输出）
	Action RestoreAction `json:"action"` // restore / delete / ""（跳过）
	Blob   string        `json:"-"`      // 基准里那个 blob 的哈希，仅 restore 有
	Size   int64         `json:"size"`   // 基准里的字节数；delete 为 0
	Mode   os.FileMode   `json:"-"`      // 基准里的权限位（Windows 上 git 一律给 644）
	Reason string        `json:"reason"` // 跳过原因（非空 = 不处置）
}

// RestoreReport 一次回退的账。四个集合互斥，且并起来等于传进来的 plan 数。
type RestoreReport struct {
	Restored []string          `json:"restored"` // 正文真的换回去了
	Deleted  []string          `json:"deleted"`  // 基准里没有、盘上确有，删掉了
	Absent   []string          `json:"absent"`   // 基准里没有、盘上也本来没有：无事可做，但不算失败
	Skipped  []Skip            `json:"skipped"`  // 一个字节都没动，附原因
	Failed   map[string]string `json:"failed"`   // 试图处置但失败：路径 → 原因（写坏/删不掉/锁不住）
}

// Skip 一条「按形状就该不动」的处置。
type Skip struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

const (
	// lsTreeTimeoutSec 整棵 tree 的元数据列举：只读对象库，与 Diff 同量级。
	lsTreeTimeoutSec = diffTimeoutSec
	// restoreBatchTimeoutSec 一条 cat-file --batch 进程写完整批的上限。
	//
	// 刻意比 ls-tree 宽一个量级：这一条进程要活到最后一个文件写完（临时文件 + rename 都在
	// 它的水位线之下），而 restoreTotalMaxBytes 允许几百 MB。给它 diff 那档 20s 的表现是
	// 「大文件回退必超时」，且超时之后文件已经写了一半。
	//
	// 读侧另有一段自己的静默上限（batchReadIdleMax，见 batchread.go 顶注）—— 这一格管不到它，
	// 因为 StdoutPipe 那条路读到 EOF 之前根本走不到 cmd.Wait()。
	restoreBatchTimeoutSec = 300
	// lsTreeFieldSep ls-tree -l -z 里 size 与路径之间那个制表符。
	lsTreeFieldSep = "\t"
)

// restoreTotalMaxBytes 一批 restore 的正文总量上界。
//
// 为什么必须有：这是一条用户点一下才发的同步 HTTP 请求，而影子库里存的是整个工作区 ——
// 一轮失控的「把 800MB 数据集拷进项目」之后点回退，没有上界就是浏览器转圈到超时。
// 超了不硬来，报出真实量级让用户自己先清。
//
// 是 var 不是 const：这一格的判据要能被测试真的打红（造一个 256MB 的文件进影子库，
// 会让整包测试慢到没人愿意跑，而「闸门没接上」在这种量级上是静默的）。
var restoreTotalMaxBytes int64 = 256 << 20

// PlanRestore 按基准 tree 给一组路径定处置：tree 里有 → restore，没有 → delete。
//
// 返回的切片顺序与入参一致（调用方按它画预览，顺序跳变会让人以为两次点开的不是同一批）。
// 第二个返回值是 restore 部分的总量字节数，供调用方在弹窗里先说一句「要写回 N MB」。
//
// relPaths 允许重复，内部去重（任务链里同一个文件常被好几轮改过，并集是必带重复的）。
func (s *Snapshooter) PlanRestore(worktree, tree string, relPaths []string) ([]RestorePlan, int64, error) {
	if !s.Available() {
		return nil, 0, ErrUnavailable
	}
	if strings.TrimSpace(tree) == "" || len(relPaths) == 0 {
		return nil, 0, fmt.Errorf("%w: 没有要回退的文件", ErrTreeGone)
	}
	meta, err := s.lsTree(s.gitDirOf(worktree), tree)
	if err != nil {
		return nil, 0, err
	}
	seen := make(map[string]bool, len(relPaths))
	plans := make([]RestorePlan, 0, len(relPaths))
	var total int64
	for _, raw := range relPaths {
		rel, why := normalizeSnapPath(raw)
		if why != "" {
			plans = append(plans, RestorePlan{Path: raw, Reason: why})
			continue
		}
		if seen[rel] {
			continue
		}
		seen[rel] = true
		m, ok := meta[rel]
		if !ok {
			plans = append(plans, RestorePlan{Path: rel, Action: ActionDelete})
			continue
		}
		if m.modeStr == "120000" {
			// 基准里是个符号链接。按正文写回去会把它变成一个内容等于链接目标的**普通文件**
			// —— 那是把用户的一个链接改成一坨文本，且看起来完全像回退成功了。
			plans = append(plans, RestorePlan{Path: rel, Reason: "基准里是符号链接，不按其内容覆盖"})
			continue
		}
		if m.modeStr == "160000" {
			plans = append(plans, RestorePlan{Path: rel, Reason: "基准里是子模块引用，本功能不处置子模块"})
			continue
		}
		plans = append(plans, RestorePlan{Path: rel, Action: ActionRestore, Blob: m.blob, Size: m.size, Mode: m.mode})
		total += m.size
	}
	if total > restoreTotalMaxBytes {
		return nil, total, fmt.Errorf("要写回的正文共 %s，超过单次回退上界 %s：先清掉大文件再回退",
			humanBytes(total), humanBytes(restoreTotalMaxBytes))
	}
	return plans, total, nil
}

// Restore 按计划落盘。resolve 把「工作区相对路径」换成「要写的绝对路径」，由调用方给
// —— 沙箱与符号链接逃逸的判据长在 tool 层（ToolContext.Resolve），这里不另立一套口径，
// 否则会出现「文件面板写不进、回退却写得进」这种两边判据不一致的洞。
//
// resolve 返回错误的那一条计入 Skipped（原因照抄），不影响其它文件：回退一批里的第 7 个
// 越界，正确表现是「6 个换回去了、第 7 个没动并说清为什么」，不是整批拒绝。
func (s *Snapshooter) Restore(worktree string, plans []RestorePlan, resolve func(relPath string) (string, error)) (RestoreReport, error) {
	rep := RestoreReport{Failed: map[string]string{}}
	if !s.Available() {
		return rep, ErrUnavailable
	}
	gitDir := s.gitDirOf(worktree)
	l := s.lockOf(worktree)
	l.Lock()
	defer l.Unlock()

	var toWrite []RestorePlan
	for _, p := range plans {
		switch {
		case p.Reason != "":
			rep.Skipped = append(rep.Skipped, Skip{Path: p.Path, Why: p.Reason})
		case p.Action == ActionDelete:
			deleteOne(p.Path, resolve, &rep)
		case p.Action == ActionRestore:
			if !isBlobHash(p.Blob) {
				// 哈希形状不对就不喂给 cat-file：这一条是「喂进去会 spawn 出一条没人预期的
				// 对象名」的形状闸门，正常路径下 ls-tree 给的一定是 40 位十六进制。
				rep.Skipped = append(rep.Skipped, Skip{Path: p.Path, Why: "基准里的对象哈希形状不对"})
				continue
			}
			toWrite = append(toWrite, p)
		default:
			rep.Skipped = append(rep.Skipped, Skip{Path: p.Path, Why: "既不在基准里也没有处置"})
		}
	}
	if len(toWrite) > 0 {
		if err := s.writeBlobs(gitDir, toWrite, resolve, &rep); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// deleteOne 删一个基准里不存在的路径。不存在 = Absent（无事发生，不算失败）；
// 是目录 = Skipped（清单里本不该有目录，真出现了宁可不动也不递归删）。
func deleteOne(rel string, resolve func(string) (string, error), rep *RestoreReport) {
	abs, why := resolveFor(rel, resolve)
	if why != "" {
		rep.Skipped = append(rep.Skipped, Skip{Path: rel, Why: why})
		return
	}
	fi, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		rep.Absent = append(rep.Absent, rel)
		return
	}
	if err != nil {
		rep.Failed[rel] = err.Error()
		return
	}
	if fi.IsDir() {
		rep.Skipped = append(rep.Skipped, Skip{Path: rel, Why: "盘上这一项是目录，不递归删"})
		return
	}
	if err := os.Remove(abs); err != nil {
		rep.Failed[rel] = err.Error()
		return
	}
	rep.Deleted = append(rep.Deleted, rel)
}

// writeBlobs 一条 cat-file --batch 进程取回全部正文，逐文件临时文件 + rename 落盘。
//
// 只有「进程本身起不来 / 读到一半断流 / 读侧到点没回话」才返回 error（整批作废，调用方如实报失败）；
// 单个文件写坏（被锁 / 磁盘满 / 那一条 missing）记进 report，其余文件照写完。
func (s *Snapshooter) writeBlobs(gitDir string, plans []RestorePlan, resolve func(string) (string, error), rep *RestoreReport) error {
	ctx, cancel := newGitCtx(restoreBatchTimeoutSec)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.gitBin, "--git-dir", gitDir, "cat-file", "--batch")
	subproc.NoConsole(cmd)
	cmd.WaitDelay = gitDrainWait
	cmd.Dir = gitDir
	cmd.Env = gitEnv(gitDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("%w: cat-file 输入管道接不上: %v", ErrUnavailable, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("%w: cat-file 输出管道接不上: %v", ErrUnavailable, err)
	}
	// 读侧的上限**不**在 cmd.WaitDelay，也不在 ctx：那两段都够不着「读到 EOF 之前」那一段。
	// 这一条 guard 才是 #93 的闸门，理由与「为什么搬进协程的只有取字节」都在 batchread.go 顶上。
	guard := newReadGuard(stdout)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%w: git cat-file 起不来: %v", ErrUnavailable, err)
	}
	go func() {
		for _, p := range plans {
			// 哈希形状已在调用方核过，这里的写错误只可能是「进程已经死了」—— 那会在读侧显形。
			_, _ = io.WriteString(stdin, p.Blob+"\n")
		}
		_ = stdin.Close()
	}()

	br := bufio.NewReader(guard)
	abortErr := consumeBatch(br, plans, resolve, rep)
	return finishBatch(br, cmd, &stderr, ctx.Err() != nil, abortErr)
}

// consumeBatch 按 plans 的顺序逐条读响应、落盘，并把账记进 rep。
//
// 返回非 nil 表示整批作废（断流、或读侧被 #93 那道闸门判死）；单条失败只记 rep.Failed，
// 其余文件照写完 —— 这两种出口一直在同一处判，别在这里各写一遍。
//
// 单独成一段不只是为了好看：那条静默的流（回了一个头、之后一个字节都不吐）真 git 给不出形状，
// 用例只能拿一份**脚本好的** reader 来喂。把消费循环留在函数里，「判死之后不许再 rename 用户文件」
// 这一格就只能靠读代码信它。
func consumeBatch(br *bufio.Reader, plans []RestorePlan, resolve func(string) (string, error), rep *RestoreReport) error {
	for _, p := range plans {
		abs, why := resolveFor(p.Path, resolve)
		if why != "" {
			rep.Skipped = append(rep.Skipped, Skip{Path: p.Path, Why: why})
			// 即使不写这个文件，也必须把它那一段响应读干净 —— 否则下一条响应的正文
			// 会被当成这一条的头来解析，整批从这一格往后全部错位。
			if err := drainObject(br); err != nil {
				return err
			}
			continue
		}
		if _, err := readObject(br, func(r io.Reader, size int64) error {
			return writeFileFrom(abs, p.Mode, r, size)
		}); err != nil {
			if errors.Is(err, errObjectMissing) {
				rep.Skipped = append(rep.Skipped, Skip{Path: p.Path, Why: "基准里那份正文已经读不出来了（影子库被清理过）"})
				continue
			}
			// 读侧判死之后**立刻**返回：剩下的每一条都会撞上同一堵墙，
			// 把它们统统记成 Failed 只会让用户以为回退坏了 300 个文件。
			if errors.Is(err, errReadStalled) {
				return err
			}
			rep.Failed[p.Path] = err.Error()
			continue
		}
		rep.Restored = append(rep.Restored, p.Path)
	}
	return nil
}

// finishBatch 收口：残余响应读干净、等进程退出、超时与读侧判死各成一句人话。
//
// 等进程退出而不是直接返回：cat-file 还在往管道里写的话，进程会被 SIGKILL 在半路，
// 而我们刚 rename 完的那些文件已经是新内容了 —— 那种「一部分成功 + 退出码未知」的账
// 要落成一句人话，不能靠退出码猜。
//
// 超时单独成错（与 exec 同一纪律）： DeadlineExceeded 与「git 觉得没问题」不是一类事。
//
// 读侧被判死时先把进程带走：那条被放弃的读取还挂在管道上，让 git 继续握着它没有意义。
// Kill 之后 cmd.Wait() 会关掉管道读端 —— 那个协程一定会醒，不会越睡越多。
// 「判死之后 Copy 立刻返回」不需要额外闸门：guard 判死后每一次读取都当场回同一个错，
// 所以这一句 io.Copy 本身就受 #93 那道静默上限管（这正是它必须经过 guard 的原因，见 writeBlobs）。
func finishBatch(br *bufio.Reader, cmd *exec.Cmd, stderr *strings.Builder, ctxTimedOut bool, err error) error {
	_, drainErr := io.Copy(io.Discard, br)
	stalled := errors.Is(err, errReadStalled) || errors.Is(drainErr, errReadStalled)
	if stalled && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	switch {
	case stalled:
		return fmt.Errorf("%w: 读回快照正文到点没回话（%s 内管道一个字节都没动），已把 git 进程带走",
			ErrUnavailable, batchReadIdleMax)
	case ctxTimedOut:
		return fmt.Errorf("%w: 读回快照正文超时（%ds）", ErrUnavailable, restoreBatchTimeoutSec)
	case err != nil:
		return fmt.Errorf("%w: 读取快照正文中断: %v", ErrUnavailable, err)
	case waitErr != nil:
		return fmt.Errorf("%w: git cat-file 失败: %v%s", ErrUnavailable, waitErr, briefOut(stderr.String()))
	}
	return nil
}

// lsTreeEntry 基准 tree 里一个路径的元数据。
type lsTreeEntry struct {
	blob    string
	size    int64
	mode    os.FileMode
	modeStr string
}

// lsTree 整棵 tree 的元数据（一次 spawn）。
//
// 为什么整棵列而不带 pathspec：① 一次点开的清单可能上百个路径，Windows 命令行长度有上界，
// 拼 pathspec 要么分批 spawn（回到进程风暴）要么静默截断（少列一个就少回退一个，且报成功）；
// ② 整棵列举本身就只读对象库，与 Diff 同量级；③ 空输出天然是「这张 tree 不在库里」的证据，
// 带 pathspec 的「列不出来」分不清是 tree 没了还是路径没命中。
//
// -z 是必需的：不带它时 git 会把非 ASCII 路径 C 转义并加引号（实测 2.39：
// `"\345\220\253 \347\251\272 \346\240\274.txt"`），而带它时路径是原样 UTF-8 + NUL 结尾。
func (s *Snapshooter) lsTree(gitDir, tree string) (map[string]lsTreeEntry, error) {
	out, err := s.exec(lsTreeTimeoutSec, gitDir, gitDir,
		[]string{"--git-dir", gitDir, "ls-tree", "-r", "-l", "-z", tree})
	if err != nil {
		return nil, fmt.Errorf("%w: git ls-tree 读不到基准快照: %v%s", ErrTreeGone, err, briefOut(out))
	}
	m := map[string]lsTreeEntry{}
	for _, rec := range strings.SplitAfter(out, "\x00") {
		rec = strings.TrimSuffix(rec, "\x00")
		i := strings.Index(rec, lsTreeFieldSep)
		if i < 0 {
			continue
		}
		head := strings.Fields(rec[:i])
		path := rec[i+len(lsTreeFieldSep):]
		// 形状：mode SP type SP sha SP(size 右对齐补空格) TAB path。type 只有两种进得来：
		// blob，和子模块那条 gitlink（type 是 commit，size 给的是 "-"）—— 后者必须留在表里，
		// 否则「基准里其实有」会被看成未命中而判成删除，等于把用户的子模块删了。
		// `-r` 已把子树展开，所以不会出现 type=tree 的行。
		if len(head) != 4 || path == "" || (head[1] != "blob" && head[1] != "commit") {
			continue
		}
		size, _ := strconv.ParseInt(strings.TrimSpace(head[3]), 10, 64) // gitlink 的 "-" → 0
		mode, e := strconv.ParseUint(head[0], 8, 32)
		if e != nil {
			continue
		}
		m[path] = lsTreeEntry{
			blob:    head[2],
			size:    size,
			mode:    os.FileMode(uint32(mode) & 0o777),
			modeStr: head[0],
		}
	}
	// 空树是合法读数，不是失败：任务在一个空目录里建出第一批文件时，基准就是空的，
	// 此时全部路径都判成 delete 才对。真「读不出来」的那一种上面 exec 已经非零退出了
	// （实测 git 2.39 对坏哈希与对 blob 哈希都给 `fatal: not a tree object` + 128）。
	return m, nil
}

// errObjectMissing cat-file 对某一条回 `missing`：库里那个对象确实没了，与「读流出错」
// 必须分开 —— 前者的正确答复是「这一份快照已经读不出来」，后者是「回退中途失败」。
var errObjectMissing = errors.New("filesnap: 对象缺失")

// readObject 读一条 `sha SP type SP size LF <size 字节> LF`，正文交给 put 流式消费。
func readObject(br *bufio.Reader, put func(io.Reader, int64) error) (int64, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return 0, err
	}
	line = strings.TrimRight(line, "\n")
	if strings.HasSuffix(line, " missing") {
		return 0, errObjectMissing
	}
	f := strings.SplitN(line, " ", 3)
	if len(f) != 3 || f[1] != "blob" {
		return 0, fmt.Errorf("cat-file 响应形状不对: %q", line)
	}
	size, err := strconv.ParseInt(f[2], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("cat-file 给的 size 读不懂: %q", f[2])
	}
	if err := put(io.LimitReader(br, size), size); err != nil {
		return size, err
	}
	// 正文之后那一个 LF 是协议的一部分，必须吃掉。
	if b, err := br.ReadByte(); err != nil {
		return size, err
	} else if b != '\n' {
		return size, fmt.Errorf("cat-file 响应正文后不是换行，流已经错位")
	}
	return size, nil
}

// drainObject 把一条响应读干净但不落盘（跳过那一条时保序用）。
func drainObject(br *bufio.Reader) error {
	_, err := readObject(br, func(r io.Reader, _ int64) error {
		_, err := io.Copy(io.Discard, r)
		return err
	})
	return err
}

// writeFileFrom 临时文件 + rename 落一个文件。
//
// 临时文件落在**同一目录**：跨卷的 rename 会失败（Windows 上数据盘与工作区可能不同卷），
// 而 rename 失败退化成「复制 + 删临时文件」就等于回到原地截断重写。
func writeFileFrom(abs string, mode os.FileMode, r io.Reader, size int64) error {
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mowen-snap-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	written, err := io.Copy(tmp, r)
	if err != nil {
		cleanup()
		return err
	}
	if written != size {
		// 少读了字节 = 进程在正文中途断了。这时后面每一条响应的解析都会错位，
		// 所以调用方会整批作废；这一条更要留下「写短了」的原文而不是静默收口。
		cleanup()
		return fmt.Errorf("正文只读到 %d 字节，应为 %d", written, size)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if mode != 0 {
		_ = os.Chmod(tmpName, mode) // Windows 上权限位无意义，失败不影响内容正确
	}
	// os.Rename 在 Windows 上带 MOVEFILE_REPLACE_EXISTING，目标存在时直接覆盖；
	// POSIX 下本来就是替换语义。
	if err := os.Rename(tmpName, abs); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// newGitCtx 一条 git 命令的执行时限。与 exec 共用，别在 restore 里另立一套超时形状。
func newGitCtx(timeoutSec int) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
}

// gitDrainWait 是「git 进程已经没了、但 stdout 管道还被人握着」这段等待的上界。
//
// 不设它，超时的两句人话永远说不出口：exec.CommandContext 到点只 Kill 直接子进程，而
// 继承同一根管道的东西（凭据管理器、fsmonitor、任何被 git 拉起又没跟着走的 helper）还活着时
// cmd.Wait() 就收不到 EOF —— 调用方手里握着该 worker 的闸门和产出窗口，那一轮再也回不来。
// 写成 var 而不是常量：用例要把这一段调小来判「到点真的返回」，而不是真等满三秒。
// 与 newGitCtx / gitEnv 同一纪律：两条 spawn 路径（exec 与 cat-file --batch）共用一份，
// 各记着办就会一边超时一边不超时。
var gitDrainWait = 3 * time.Second

// gitEnv 屏蔽用户的全局/系统 gitconfig + 绝不等凭据。exec 与 cat-file --batch 共用一份，
// 免得两条 spawn 路径各自记着办 —— 少带一条，表现都是「本机偏好悄悄改了仓库行为」。
func gitEnv(gitDir string) []string {
	return append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+filepath.Join(gitDir, "no-such-global-config"),
		"GIT_CONFIG_SYSTEM="+filepath.Join(gitDir, "no-such-system-config"),
		"GIT_TERMINAL_PROMPT=0",
	)
}

// resolveFor 走调用方给的沙箱解析，把「拒绝」统一成一句原因。
func resolveFor(rel string, resolve func(string) (string, error)) (string, string) {
	if resolve == nil {
		return "", "调用方没给路径解析，不敢写盘"
	}
	abs, err := resolve(rel)
	if err != nil {
		return "", err.Error()
	}
	if strings.TrimSpace(abs) == "" {
		return "", "路径解析结果为空"
	}
	return abs, ""
}

// normalizeSnapPath 路径形状闸门：清单里的路径虽然由 git 产出，但它是从库里读出的旧数据，
// 形状不对的一律不处置（而不是「去掉 .. 之后接着写」）。
func normalizeSnapPath(raw string) (string, string) {
	rel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"), "./")
	if rel == "" || rel == "." {
		return "", "路径为空"
	}
	if strings.HasPrefix(rel, "/") || filepath.IsAbs(raw) {
		return "", "绝对路径"
	}
	if strings.HasPrefix(rel, "-") {
		return "", "以 - 开头（会被当成命令选项）"
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return "", "越出工作区"
		}
		if seg == "" {
			return "", "含空路径段"
		}
	}
	return rel, ""
}

// isBlobHash 40 位十六进制。形状闸门，理由见 Restore 里的注释。
func isBlobHash(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return true
}

// humanBytes 把字节数说成人话，给「超过单次回退上界」那一句用。
func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return strconv.FormatFloat(float64(n)/float64(1<<30), 'f', 1, 64) + " GB"
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/float64(1<<20), 'f', 1, 64) + " MB"
	default:
		return strconv.FormatInt(n, 10) + " B"
	}
}
