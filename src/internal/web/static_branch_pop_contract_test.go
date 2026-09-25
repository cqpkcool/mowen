package web

// 分支管理弹层（#branchPop）的契约围栏。
//
// 路由/响应键的跨语言比对已由 static_workspace_contract_test.go 的三份围栏整体覆盖
// （workspaceGoSrc 含分支、init、工作目录与逐文件 diff 四个 handler，注册 9 条含弹层全部端点）。
// 这里只钉弹层自己独有的三条「静默失效/静默伤害」形状：
//   · 检出走错命令形态不是报错而是丢数据（G-1 的教训上到围栏层，behavior 层在 filesnap/worktree_test.go）；
//   · 零提交半截仓库在界面上必须有一条回路，否则 G-3 的后端重入能力没人能触发；
//   · 弹层文案是纯 textContent 渲染，markdown 星号会原样出现在用户面前。

import (
	"regexp"
	"strings"
	"testing"
)

// TestStaticCheckoutUsesAttachedBranchFormOnly 后端检出只许裸形态 `checkout <branch>` 一条命令。
//
// 两种历史弯路都在 git 2.39 探针里实测出伤害：
//   - `checkout -- <branch>`：脏同名文件被静默还原、分支不动、exit 0（丢用户改动）；
//   - `checkout refs/heads/<branch>`：成功即游离 HEAD（芯片显示 sha，用户以为在分支上）。
// 行为回归在 filesnap 层各钉了一格；这条静态钉防的是「没跑测试就把手改回去」。
func TestStaticCheckoutUsesAttachedBranchFormOnly(t *testing.T) {
	src := readGo(t, "../filesnap/worktree.go")
	fn := goFuncBody(t, src, "func (s *Snapshooter) CheckoutBranch(")
	for _, banned := range []string{`"checkout", "--"`, `"checkout", "refs/heads/"`} {
		if strings.Contains(fn, banned) {
			t.Fatalf("CheckoutBranch 里又出现了 %s：pathspec 形态丢改动、refs/heads 形态切游离，两条都被实测否决", banned)
		}
	}
	if !regexp.MustCompile(`ListBranches\(worktree\)`).MatchString(fn) {
		t.Fatal("CheckoutBranch 丢了零 spawn 的分支存在性预检：分支不存在时裸形态会退去匹配同名文件")
	}
}

// TestStaticBranchPopHasRepairPathForUnbornRepo 管理一支遇到零分支（= 半截仓库 / 上次初始化没跑完）
// 时必须给出去 init 一支的回路。前端不放行，后端的 apply 重入能力（补首次提交）就是摆设。
func TestStaticBranchPopHasRepairPathForUnbornRepo(t *testing.T) {
	app := readStatic(t, "app.js")
	manage := jsFn(t, app, "function renderBranchManage(pop) {")
	if !strings.Contains(manage, "d.branches") || !strings.Contains(manage, "branchPopMode = 'init'") {
		t.Fatal("renderBranchManage 不再给零提交仓库去「初始化」一支的回路：半截残局在界面上无路可走")
	}
}

// TestStaticBranchPopHintsHaveNoRawMarkdown 弹层的标题/提示走 el() 纯文本渲染，
// 星号加粗不会变粗，只会作为 `**追加**` 原样出现在用户面前。
func TestStaticBranchPopHintsHaveNoRawMarkdown(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, header := range []string{"function renderBranchManage(pop) {", "function renderBranchInit(pop) {", "function renderBranchDir(pop) {"} {
		body := jsFn(t, app, header)
		for _, line := range strings.Split(body, "\n") {
			if strings.Contains(line, "'bp-") && strings.Contains(line, "**") {
				t.Fatalf("弹层纯文本里出现 markdown 加粗（会原样显示星号）：%s", strings.TrimSpace(line))
			}
		}
	}
}
