package filesnap

// 工作区真实仓库的 git 操作：分支检出 / 新建 / init + 首次提交。
//
// 与影子快照（本包其余文件）的分工：影子库只读工作区、从不碰用户的 .git；
// 这一组是**用户亲手点了按钮才跑**的写操作，所以允许 spawn，但守三条纪律：
//  1. 与 Branch()/ListBranches() 分层——芯片那颗高频读数仍然零 spawn（branch.go 的
//     「不得出现 os/exec」围栏继续钉着那个文件），spawn 只发生在这里；
//  2. 沿用 execGit 屏蔽全局/系统 gitconfig（本机偏好不得决定仓库行为）；
//  3. 检出**绝不 --force**：脏工作区会被 git 自己拒绝，报错原文回给用户，
//     而不是替他丢掉未提交的改动。
//
// 全部走 lockOf(worktree) 与工作区影子捕获互斥：同一目录上两条 git 写路径
// 并发跑（比如轮次收尾 add -A 撞用户点检出）没有意义，排队比交错好。

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	// checkoutTimeoutSec 检出要重写工作区文件，比纯读操作宽、比全树入库窄。
	checkoutTimeoutSec = 60
	// commitTimeoutSec 首次提交 = 一次全树 add -A + commit，吃 add 的量级再加一档。
	commitTimeoutSec = 120
)

// execGit 在工作区目录里跑一条面向真实仓库的 git 命令。
// 与 run 的区别：不注入 --git-dir/--work-tree（让 git 自己发现 .git，linked worktree
// 的 gitdir 间接层因此天然正确），也不带影子库那套 core.bare 兜底。
func (s *Snapshooter) execGit(worktree string, timeoutSec int, args ...string) (string, error) {
	return s.exec(timeoutSec, filepath.Join(worktree, ".mowen-no-such-git-config"), worktree, args)
}

// gitFail 把失败的 stderr 收成一句能进 HTTP 响应的短文本。
func gitFail(verb string, out string, err error) error {
	return fmt.Errorf("git %s 失败%s: %w", verb, strings.TrimPrefix(briefOut(out), ": "), err)
}

// CheckoutBranch 把工作区检出到指定本地分支。分支不存在 / 未提交改动会被覆盖时，
// 原样返回 git 的拒绝（调用方转 4xx 给用户），不做任何强制。
//
// 命令形态只有这一种，两条弯路都被 git 2.39 实测否决（2026-09-25 探针）：
//   - `checkout -- <branch>`：`--` 强制按 pathspec 解释 —— 工作区里有与分支同名的已跟踪文件时，
//     它静默丢弃那个文件的未提交改动并 exit 0，分支一步没动，调用方还会报「检出成功」；
//   - `checkout refs/heads/<branch>`：按 commit-ish 解释，成功即游离 HEAD，芯片从此显示 sha。
//
// 裸形态 `checkout <branch>` 在分支存在时恒按分支解析（同名文件让位），脏了由 git 自己拒绝。
// 分支不存在时裸形态会退化去匹配同名文件，所以先用零 spawn 的 refs 读取确认分支真实存在，
// 这一步同时给出比 git stderr 可读得多的「分支不存在」。
func (s *Snapshooter) CheckoutBranch(worktree, branch string) error {
	if !s.Available() {
		return ErrUnavailable
	}
	names, _, isRepo := ListBranches(worktree)
	if !isRepo {
		return fmt.Errorf("该目录还不是 git 仓库")
	}
	found := false
	for _, n := range names {
		if n == branch {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("本地分支 %s 不存在", branch)
	}
	l := s.lockOf(worktree)
	l.Lock()
	defer l.Unlock()
	if out, err := s.execGit(worktree, checkoutTimeoutSec, "checkout", branch); err != nil {
		return gitFail("checkout", out, err)
	}
	return nil
}

// CreateBranch 新建分支并立即切过去（git checkout -b）。参照产品的「新建分支」就是这个动作：
// 建完还停在原分支上，用户下一步还是要切，不如一步到位。
func (s *Snapshooter) CreateBranch(worktree, branch string) error {
	if !s.Available() {
		return ErrUnavailable
	}
	l := s.lockOf(worktree)
	l.Lock()
	defer l.Unlock()
	out, err := s.execGit(worktree, checkoutTimeoutSec, "checkout", "-b", branch)
	if err != nil {
		return gitFail("checkout -b", out, err)
	}
	return nil
}

// InitRepo 把目录 init 成 git 仓库。先试 `-b main`（新仓库的默认分支名不该由本机 git
// 版本的历史默认决定）；老版本 git 不认这个开关时退回裸 init，默认分支叫什么由 git 定，
// 调用方 init 完会回读 HEAD，报的是真值而不是我们期望的名字。
func (s *Snapshooter) InitRepo(worktree string) error {
	if !s.Available() {
		return ErrUnavailable
	}
	l := s.lockOf(worktree)
	l.Lock()
	defer l.Unlock()
	if _, err := s.execGit(worktree, checkoutTimeoutSec, "init", "-b", "main"); err == nil {
		return nil
	}
	if _, err := s.execGit(worktree, checkoutTimeoutSec, "init"); err != nil {
		return gitFail("init", "", err)
	}
	return nil
}

// CommitAll 全量暂存并提交（首次提交用）。身份用 -c 临时注入：
// 新 init 的仓库没有 user.name/email，直接 commit 会失败；而读写用户的全局 gitconfig
// 既被 execGit 刻意屏蔽、也不该由本机偏好决定仓库历史里的作者。
func (s *Snapshooter) CommitAll(worktree, msg string) error {
	if !s.Available() {
		return ErrUnavailable
	}
	l := s.lockOf(worktree)
	l.Lock()
	defer l.Unlock()
	if out, err := s.execGit(worktree, commitTimeoutSec, "add", "-A"); err != nil {
		return gitFail("add", out, err)
	}
	if out, err := s.execGit(worktree, commitTimeoutSec,
		"-c", "user.name=mowen", "-c", "user.email=mowen@localhost", "commit", "-m", msg); err != nil {
		return gitFail("commit", out, err)
	}
	return nil
}

// HasGitBin 供 handler 层判断「能不能提供写操作」（只读列表不需要 git）。
func (s *Snapshooter) HasGitBin() bool { return s.Available() }
