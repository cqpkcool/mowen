package filesnap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// worktree.go 的写操作全家（Checkout/Create/Init/CommitAll）跑真 git。
// 与影子快照用例同一条理由：这些函数的失败方式是「git 自己给出的行为差异」，
// 桩一层 stdout/stderr 只能证明解析器自洽，证明不了检出没丢文件、没切游离。

func newGitRepo(t *testing.T) (string, *Snapshooter) {
	t.Helper()
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	return work, s
}

func readFile(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	return string(b)
}

func TestInitRepoThenCommitAllCreatesBranchWithCommit(t *testing.T) {
	work, s := newGitRepo(t)
	if err := s.InitRepo(work); err != nil {
		t.Fatalf("InitRepo：%v", err)
	}
	write(t, work, "a.txt", "1\n")
	if err := s.CommitAll(work, "chore: initialize repository"); err != nil {
		t.Fatalf("CommitAll：%v", err)
	}
	branch, isRepo := Branch(work)
	if !isRepo {
		t.Fatal("init+commit 后必须是仓库")
	}
	if branch != "main" {
		t.Fatalf("默认分支该由 init -b main 定为 main（不随本机 git 默认漂移），实际 %q", branch)
	}
	names, current, _ := ListBranches(work)
	if len(names) != 1 || names[0] != "main" || current != "main" {
		t.Fatalf("提交后分支清单该只有一条 main 且为当前：%v current=%q", names, current)
	}
}

func TestCommitAllUsesInjectedIdentity(t *testing.T) {
	work, s := newGitRepo(t)
	if err := s.InitRepo(work); err != nil {
		t.Fatal(err)
	}
	write(t, work, "a.txt", "1\n")
	if err := s.CommitAll(work, "init"); err != nil {
		t.Fatalf("新 init 的仓库没有 user.name/email，CommitAll 该自带临时身份，实际：%v", err)
	}
	// 作者必须是 mowen：这格断言的是「本机偏好不得决定仓库历史里的作者」。
	out, err := s.execGit(work, 30, "log", "--format=%an <%ae>", "-1")
	if err != nil {
		t.Fatalf("git log：%v", err)
	}
	if !strings.Contains(out, "mowen <mowen@localhost>") {
		t.Fatalf("提交作者该是注入的 mowen 身份，实际 %q", strings.TrimSpace(out))
	}
}

func TestCreateBranchSwitchesImmediately(t *testing.T) {
	work, s := newGitRepo(t)
	if err := s.InitRepo(work); err != nil {
		t.Fatal(err)
	}
	write(t, work, "a.txt", "1\n")
	if err := s.CommitAll(work, "init"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBranch(work, "feat/dev"); err != nil {
		t.Fatalf("CreateBranch：%v", err)
	}
	if b, _ := Branch(work); b != "feat/dev" {
		t.Fatalf("「新建分支」= 建完即切，实际停在 %q", b)
	}
	// 重名必须报错而不是静默成功（handler 层有前置判重，这一格钉的是 git 层兜底）。
	if err := s.CreateBranch(work, "feat/dev"); err == nil {
		t.Fatal("重复建同名分支该失败")
	}
}

// TestCheckoutBranchWithDirtySameNameFileFailsLoud 回归 G-1（探针实测过的数据丢失路径）：
// 分支 demo 与已跟踪文件 demo 同名、且该文件有未提交改动时——
//   - 旧实现第一步 `checkout -- demo`：-- 强制按 pathspec 解释，exit 0、静默丢弃 demo 的改动、
//     分支一步没动，调用方还把它当成「检出成功」；
//   - 现实现裸形态：git 拒绝（改动会被覆盖），改动原样留在盘上，错误回给调用方。
func TestCheckoutBranchWithDirtySameNameFileFailsLoud(t *testing.T) {
	work, s := newGitRepo(t)
	if err := s.InitRepo(work); err != nil {
		t.Fatal(err)
	}
	write(t, work, "demo", "main-version\n")
	write(t, work, "other.txt", "x\n")
	if err := s.CommitAll(work, "init"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBranch(work, "demo"); err != nil {
		t.Fatal(err)
	}
	write(t, work, "demo", "demo-version\n")
	if err := s.CommitAll(work, "demochange"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckoutBranch(work, "main"); err != nil {
		t.Fatalf("检出回 main：%v", err)
	}
	write(t, work, "demo", "DIRTY-UNCOMMITTED\n")

	err := s.CheckoutBranch(work, "demo")
	if err == nil {
		t.Fatal("脏同名文件下检出该分支必须报错；静默成功 = 旧实现的丢改动路径")
	}
	if got := readFile(t, work, "demo"); got != "DIRTY-UNCOMMITTED\n" {
		t.Fatalf("未提交改动被丢弃了（实际内容 %q）：检出绝不替用户丢东西", got)
	}
	if b, _ := Branch(work); b != "main" {
		t.Fatalf("失败时分支不该动，实际停在 %q", b)
	}
}

// TestCheckoutBranchCleanSwitchesAttached 干净工作区下的同名文件分支检出：
// 必须真正落在分支上（HEAD 是 ref: refs/heads/demo），而不是游离 sha ——
// 旧实现的重试形态 `checkout refs/heads/demo` 实测（git 2.39 探针）成功即 detached HEAD，
// 芯片从此显示 8 位 sha，用户以为切了分支其实是脱离了分支。
func TestCheckoutBranchCleanSwitchesAttached(t *testing.T) {
	work, s := newGitRepo(t)
	if err := s.InitRepo(work); err != nil {
		t.Fatal(err)
	}
	write(t, work, "demo", "main-version\n")
	if err := s.CommitAll(work, "init"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBranch(work, "demo"); err != nil {
		t.Fatal(err)
	}
	write(t, work, "demo", "demo-version\n")
	if err := s.CommitAll(work, "demochange"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckoutBranch(work, "main"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckoutBranch(work, "demo"); err != nil {
		t.Fatalf("干净树检出已存在的分支该成功：%v", err)
	}
	if b, _ := Branch(work); b != "demo" {
		t.Fatalf("检出后该停在分支 demo（不是游离 sha），实际 %q", b)
	}
	if got := readFile(t, work, "demo"); !strings.HasPrefix(got, "demo-version") {
		t.Fatalf("检出后文件内容该随分支变为 demo 版，实际 %q", got)
	}
}

// TestCheckoutBranchMissingBranchFailsBeforeSpawn 分支不存在：零 spawn 的 refs 预检就要拦下，
// 报错里说清「不存在」。这一格同时封掉裸形态唯一残余的歧义路径 —— 分支不存在时
// `checkout <name>` 会退去匹配同名文件（丢该文件的未提交改动），预检让它根本走不到 spawn。
func TestCheckoutBranchMissingBranchFailsBeforeSpawn(t *testing.T) {
	work, s := newGitRepo(t)
	if err := s.InitRepo(work); err != nil {
		t.Fatal(err)
	}
	write(t, work, "ghost", "1\n")
	if err := s.CommitAll(work, "init"); err != nil {
		t.Fatal(err)
	}
	write(t, work, "ghost", "DIRTY\n")
	err := s.CheckoutBranch(work, "ghost") // 与已跟踪文件同名，但不是分支
	if err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("不存在的分支该报「本地分支 ghost 不存在」，实际：%v", err)
	}
	if got := readFile(t, work, "ghost"); got != "DIRTY\n" {
		t.Fatalf("预检没拦住，文件的未提交改动被动了（实际 %q）", got)
	}
	// 非仓库目录同样在 spawn 前被拦。
	if err := s.CheckoutBranch(filepath.Join(work, "sub"), "main"); err == nil ||
		!strings.Contains(err.Error(), "不是 git 仓库") {
		t.Fatalf("非仓库该直接报「不是 git 仓库」，实际：%v", err)
	}
}

// TestListBranchesInLinkedWorktree linked worktree（.git 是文件、gitdir 里没有 refs/，
// 分支真身在 commondir 那一跳的公共目录——git 2.39 实测磁盘形状）：读数层必须跟这一跳，
// 否则清单恒空，连带弹层误报「零提交」、检出被「分支不存在」误拒、init 守卫放行已有提交的库。
// HEAD 仍按各自 gitdir 读：同一仓库的两个 worktree 此刻就在不同分支上，这条也不许坏。
func TestListBranchesInLinkedWorktree(t *testing.T) {
	work, s := newGitRepo(t)
	if err := s.InitRepo(work); err != nil {
		t.Fatal(err)
	}
	write(t, work, "a.txt", "1\n")
	if err := s.CommitAll(work, "init"); err != nil {
		t.Fatal(err)
	}
	if out, err := s.execGit(work, 30, "branch", "feature/x"); err != nil {
		t.Fatalf("git branch：%v%s", err, out)
	}
	wt := filepath.Join(t.TempDir(), "side-wt")
	if out, err := s.execGit(work, 30, "worktree", "add", "-b", "side", wt); err != nil {
		t.Fatalf("git worktree add：%v%s", err, out)
	}
	names, current, isRepo := ListBranches(wt)
	if !isRepo {
		t.Fatal("linked worktree 必须是仓库（.git 文件那一跳 resolveGitDir 要跟得住）")
	}
	want := map[string]bool{"main": false, "side": false, "feature/x": false}
	for _, n := range names {
		if _, ok := want[n]; ok {
			want[n] = true
		}
	}
	for n, seen := range want {
		if !seen {
			t.Fatalf("公共目录里的分支 %s 没进 linked worktree 的清单：%v", n, names)
		}
	}
	if current != "side" {
		t.Fatalf("linked worktree 的当前分支该读各自 gitdir 的 HEAD（=side），实际 %q", current)
	}
	// 检出预检不再误拒：feature/x 真实存在且没被别处占着，该切得动。
	if err := s.CheckoutBranch(wt, "feature/x"); err != nil {
		t.Fatalf("linked worktree 里检出该通过预检并成功，实际：%v", err)
	}
	if b, _ := Branch(wt); b != "feature/x" {
		t.Fatalf("检出后 linked worktree 该在 feature/x，实际 %q", b)
	}
	// 主仓库不受牵连：仍停在 main，且它的清单/当前值各读各的。
	if b, _ := Branch(work); b != "main" {
		t.Fatalf("动 linked worktree 不许改主仓库 HEAD，实际主仓库在 %q", b)
	}
}
