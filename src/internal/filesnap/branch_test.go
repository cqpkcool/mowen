package filesnap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeHead(t *testing.T, dir, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "HEAD")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBranchReadsHeadRef(t *testing.T) {
	work := t.TempDir()
	writeHead(t, filepath.Join(work, ".git"), "ref: refs/heads/qoder/agent\n")
	got, repo := Branch(work)
	if got != "qoder/agent" || !repo {
		t.Fatalf("分支名该保留 refs/heads/ 之后的全部斜杠，实际 %q repo=%v", got, repo)
	}
}

// TestBranchFollowsGitdirIndirection linked worktree / 子模块的 .git 是个文件，
// 真 HEAD 在它指向的目录里。不跟这一跳，这类工作区就永远显示不出分支。
func TestBranchFollowsGitdirIndirection(t *testing.T) {
	real := t.TempDir()
	writeHead(t, real, "ref: refs/heads/feature/wt\n")

	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, ".git"), []byte("gitdir: "+real+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, repo := Branch(work); got != "feature/wt" || !repo {
		t.Fatalf("该跟过 gitdir: 间接层，实际 %q repo=%v", got, repo)
	}
}

// TestBranchRelativeGitdirIsResolvedAgainstWorktree gitdir 允许是相对路径（相对 .git 文件所在目录）。
func TestBranchRelativeGitdirIsResolvedAgainstWorktree(t *testing.T) {
	work := t.TempDir()
	writeHead(t, filepath.Join(work, "main-git", "worktrees", "wt"), "ref: refs/heads/rel\n")
	if err := os.WriteFile(filepath.Join(work, ".git"), []byte("gitdir: main-git/worktrees/wt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := Branch(work); got != "rel" {
		t.Fatalf("相对 gitdir 该按工作区解析，实际 %q", got)
	}
}

// TestBranchDetachedHeadShowsShortSha 游离 HEAD 没有分支名，给短 SHA：芯片要能看出「不在任何分支上」，
// 而不是干脆不显示（不显示会让人以为这是个普通仓库的默认分支）。
func TestBranchDetachedHeadShowsShortSha(t *testing.T) {
	work := t.TempDir()
	writeHead(t, filepath.Join(work, ".git"), strings.Repeat("a", 40)+"\n")
	if got, _ := Branch(work); got != strings.Repeat("a", 8) {
		t.Fatalf("游离 HEAD 该给 8 位短 SHA，实际 %q", got)
	}
}

// TestBranchSilentWhenNotARepo 读不出来时一律给空串（不猜），但**第二个返回值要说清是哪种空**：
// 前端据此决定「什么都不画」还是「画一颗『没有可用的本地分支』」——把「不知道」写成「没有」是假话。
func TestBranchSilentWhenNotARepo(t *testing.T) {
	if got, repo := Branch(t.TempDir()); got != "" || repo {
		t.Fatalf("非仓库该是（空, false），实际 (%q, %v)", got, repo)
	}
	if got, repo := Branch(""); got != "" || repo {
		t.Fatalf("空目录不该 panic 或猜值，实际 (%q, %v)", got, repo)
	}
	// .git 是个文件但不认得里面写的东西：仓库定位失败，等同非仓库。
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, ".git"), []byte("什么东西\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, repo := Branch(work); got != "" || repo {
		t.Fatalf("看不懂 .git 文件时该是（空, false），实际 (%q, %v)", got, repo)
	}
	// HEAD 在、目录确实是仓库，但内容看不懂（半截写入 / 别的工具改过）：这是「读不出」而不是「没有分支」。
	work2 := t.TempDir()
	writeHead(t, filepath.Join(work2, ".git"), "garbage\n")
	if got, repo := Branch(work2); got != "" || !repo {
		t.Fatalf("仓库但 HEAD 读不出该是（空, true），实际 (%q, %v)", got, repo)
	}
	// gitdir 指向一个不存在的目录（worktree 被删 / 移动过）：`.git` 文件在，就仍算仓库，只是 HEAD 读不出。
	// 这里刻意不去判 gitdir 存在性来「升级」成非仓库：两种情况都不该显示分支，多一条判据只是多一个坑。
	work3 := t.TempDir()
	if err := os.WriteFile(filepath.Join(work3, ".git"),
		[]byte("gitdir: "+filepath.Join(work3, "nowhere")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, repo := Branch(work3); got != "" || !repo {
		t.Fatalf("gitdir 指向空处该是（空, true），实际 (%q, %v)", got, repo)
	}
}

// TestBranchDoesNotShellOut 静态围栏：整条分支读取不许起子进程。
// 芯片每次切会话都要问一次，exec git 在 Windows 上是几十毫秒起步，会把「切员工」的手感拖慢。
func TestBranchDoesNotShellOut(t *testing.T) {
	b, err := os.ReadFile("branch.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, banned := range []string{"os/exec", "exec.Command"} {
		if strings.Contains(s, banned) {
			t.Fatalf("branch.go 不该出现 %q：分支读取必须走文件，不起子进程", banned)
		}
	}
}
