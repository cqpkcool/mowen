package filesnap

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Branch 工作区当前所在的 git 分支，第二个返回值是「这里到底是不是个 git 工作树」。
//
// 两个返回值缺一不可，因为它们回答的是两个不同的问题，前端要给出两种不同的表现：
//   - 分支非空 → 显示分支名；
//   - 是仓库但分支读不出来（HEAD 缺失 / 内容看不懂）→ 空串 + true：宁可不显示，也不能说「这里没有分支」；
//   - 不是仓库 → 空串 + false：这时「没有可用的本地分支」是一句真话，可以显示出来。
//
// 为什么读 .git/HEAD 而不 exec `git rev-parse --abbrev-ref HEAD`：这枚芯片每次切会话都要问一次，
// Windows 上起一个子进程就是几十毫秒起步，而 HEAD 本来是个几十字节的文本文件；而且本机没装 git 时
// （整条影子快照按 Available() 降级）分支照样显示得出来。
// 代价是不感知 rebase / 冲突等中间态——这里要的是「在哪个分支上」，不是「git 状态机走到哪一步」。
func Branch(worktree string) (string, bool) {
	if strings.TrimSpace(worktree) == "" {
		return "", false
	}
	gitPath, ok := resolveGitDir(worktree)
	if !ok {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(gitPath, "HEAD"))
	if err != nil {
		return "", true
	}
	return parseHeadRef(string(b)), true
}

// ListBranches 工作区全部本地分支 + 当前所在分支，同样不 exec git（口径见 Branch 的注释：
// 分支弹层打开时才问一次，但读 refs 目录 + packed-refs 本来就够，且没装 git 的机器仍能看清单）。
//
// current 只在「HEAD 指向的那条 ref 真的存在」时给值：
//   - 刚 init、还没有任何提交的仓库 → 空列表 + current 为空（「没有分支」是真话）；
//   - detached HEAD → 空 current（不拿 sha 冒充分支名，弹层里没有一条该打勾）。
func ListBranches(worktree string) (names []string, current string, isRepo bool) {
	if strings.TrimSpace(worktree) == "" {
		return nil, "", false
	}
	gitPath, ok := resolveGitDir(worktree)
	if !ok {
		return nil, "", false
	}
	head, err := os.ReadFile(filepath.Join(gitPath, "HEAD"))
	if err != nil {
		return nil, "", true
	}
	set := map[string]bool{}
	// refs 读的是**公共目录**：linked worktree 的 gitdir 里没有 refs/heads，也没有 packed-refs
	// （git 2.39 实测：目录里只有 HEAD/index/commondir 等工作区级文件），分支真身全在
	// commondir 那一跳指向的主库 .git 里。只跟 `.git` 文件一跳的旧读法在这种工作区上清单恒空，
	// 连带三个假象：弹层误报「零提交」、检出被「分支不存在」误拒、init 守卫放行已有提交的库。
	// HEAD 则必须留在各自 gitdir——同一仓库的不同 worktree 此刻就在不同分支上。
	common := commonGitDir(gitPath)
	collectRefNames(set, filepath.Join(common, "refs", "heads"))
	collectPackedBranches(set, filepath.Join(common, "packed-refs"))
	names = make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	// set 里的键是裸分支名（refs/heads/ 之后的部分），HEAD 给的是全 ref，折成同键再查。
	if short, found := strings.CutPrefix(headFullRef(string(head)), "refs/heads/"); found && set[short] {
		current = short
	}
	return names, current, true
}

// headFullRef 取 HEAD 指向的完整 ref 名（refs/heads/x）；detached（裸 sha）返回空串。
// 与 parseHeadRef 的区别：这里要的是「和 refs 里同键」的完整名，用来判定当前分支是否存在。
func headFullRef(head string) string {
	line := firstNonEmptyLine(head)
	ref, found := strings.CutPrefix(line, "ref:")
	if !found {
		return ""
	}
	r := strings.TrimSpace(ref)
	if r == "" || !strings.HasPrefix(r, "refs/") {
		return ""
	}
	return r
}

// collectRefNames 递归收 refs/heads/ 下的分支名。子目录即命名空间（feature/x 是合法分支名），
// 所以 walk 到底、把相对路径整条折进来；单个子项读不到不影响其余分支的清单。
func collectRefNames(set map[string]bool, root string) {
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		if name := filepath.ToSlash(rel); name != "" && name != "." {
			set[name] = true
		}
		return nil
	})
}

// collectPackedBranches 收 packed-refs 里的 refs/heads/ 行。
// 格式 `<sha> refs/heads/<name>`；`^<sha>`  Peel 行与 tags 段一律跳过。
func collectPackedBranches(set map[string]bool, path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}
		sp := strings.Index(line, " ")
		if sp < 0 {
			continue
		}
		ref := strings.TrimSpace(line[sp+1:])
		if name, found := strings.CutPrefix(ref, "refs/heads/"); found && name != "" {
			set[name] = true
		}
	}
}

// commonGitDir refs 的落点：普通仓库/子模块的 gitdir 本来就是公共目录（没有 commondir 文件，
// 原地返回）；linked worktree 的 gitdir 里有 commondir 一行（相对 gitdir，也给绝对形态），
// 跟这一跳才是 refs/heads 与 packed-refs 的所在。指向坏掉时原地返回——宁可清单为空
// （各调用方本就按「读不出不显示」处理），不猜一个不存在的目录。
func commonGitDir(gitPath string) string {
	b, err := os.ReadFile(filepath.Join(gitPath, "commondir"))
	if err != nil {
		return gitPath
	}
	line := firstNonEmptyLine(string(b))
	if line == "" {
		return gitPath
	}
	if !filepath.IsAbs(line) {
		line = filepath.Join(gitPath, line)
	}
	if fi, serr := os.Stat(line); serr != nil || !fi.IsDir() {
		return gitPath
	}
	return line
}

// resolveGitDir 定位工作区的 git 目录。.git 是文件（linked worktree / 子模块）时跟一跳 `gitdir:`。
func resolveGitDir(worktree string) (string, bool) {
	gitPath := filepath.Join(worktree, ".git")
	fi, err := os.Lstat(gitPath)
	if err != nil {
		return "", false
	}
	if fi.IsDir() {
		return gitPath, true
	}
	b, err := os.ReadFile(gitPath)
	if err != nil {
		return "", false
	}
	line := firstNonEmptyLine(string(b))
	target, found := strings.CutPrefix(line, "gitdir:")
	if !found {
		return "", false
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(worktree, target)
	}
	return target, true
}

// parseHeadRef 把 HEAD 文本折成分支名：`ref: refs/heads/x` → x；裸 SHA（detached HEAD）→ 前 8 位；
// 其余（空文件、看不懂的格式）→ 空串，由调用方决定「不显示」而不是猜一个。
func parseHeadRef(head string) string {
	line := firstNonEmptyLine(head)
	if ref, found := strings.CutPrefix(line, "ref:"); found {
		r := strings.TrimSpace(ref)
		r = strings.TrimPrefix(r, "refs/heads/")
		r = strings.TrimPrefix(r, "refs/")
		return r
	}
	if isHexSha(line) {
		return line[:8]
	}
	return ""
}

func firstNonEmptyLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

func isHexSha(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}
