package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// 输入框下方两枚芯片（工作区名 / git 分支）与运行中进度芯片（这一轮到现在的改动）的取数端点。
// 共同口径：问不出结果就给空，绝不给猜出来的值。
// workspace 一处例外：branch 为空必须同时给出 repo，让前端分得清「确定没有分支」和「不知道」。

// callJSON 直调一个只读 handler 方法，返回包络里的 data。
func callJSON(t *testing.T, fn func(*services.Ctx) error, query string) jsonx.Object {
	t.Helper()
	path := "/api/ai/workers/:id/workspace"
	r := httptest.NewRequest(http.MethodGet, path+query, nil)
	c := services.NewCtx(httptest.NewRecorder(), r, path, map[string]string{"id": "w1"})
	if err := fn(c); err != nil {
		t.Fatalf("handler 不该返回 err：%v", err)
	}
	body := c.W.(*httptest.ResponseRecorder).Body.String()
	var env struct {
		OK   bool           `json:"ok"`
		Data map[string]any `json:"data"`
	}
	if e := json.Unmarshal([]byte(body), &env); e != nil {
		t.Fatalf("响应不是 JSON：%s", body)
	}
	if !env.OK {
		t.Fatalf("包络 ok 应为 true：%s", body)
	}
	return jsonx.Object(env.Data)
}

// writeFileTree 在目录下造一个最小 .git（HEAD 内容自定义），不依赖本机装了 git。
func writeFileTree(t *testing.T, dir, head string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte(head), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceInfoReportsDirNameAndBranch(t *testing.T) {
	h, work := newSnapTestHandler(t)
	writeFileTree(t, work, "ref: refs/heads/qoder/agent\n")
	d := callJSON(t, NewFileHandler(h).workspaceInfo, "")
	if d.Str("branch") != "qoder/agent" {
		t.Fatalf("分支应取 HEAD 的 refs/heads/ 后缀，实际 %q", d.Str("branch"))
	}
	if !d.Bool("repo") {
		t.Fatal("有 .git 时 repo 必须为 true，否则前端会画出「没有可用的本地分支」")
	}
	// 芯片上显示的是目录名，且必须是后端解析出的生效目录（workingDir 为空时按 worker 名派生，前端拼不出来）。
	if !filepath.IsAbs(d.Str("dir")) {
		t.Fatalf("dir 该是绝对路径（与文件沙箱同一口径），实际 %q", d.Str("dir"))
	}
	if want := filepath.Base(work); d.Str("name") != want {
		t.Fatalf("工作区名应为生效目录的 basename %q，实际 %q", want, d.Str("name"))
	}
}

// TestWorkspaceInfoRepoFalseWhenNotARepo 目录确定不是 git 仓库：branch 空 + repo=false。
// 前端拿 repo=false 才画那颗「没有可用的本地分支」说明芯片 —— 这是个结论，不是缺数据。
func TestWorkspaceInfoRepoFalseWhenNotARepo(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	d := callJSON(t, NewFileHandler(h).workspaceInfo, "")
	if d.Str("branch") != "" {
		t.Fatalf("非仓库不该有分支：%q", d.Str("branch"))
	}
	if d.Bool("repo") {
		t.Fatal("非仓库时 repo 必须为 false")
	}
	if _, ok := d["repo"]; !ok {
		t.Fatal("repo 键必须在：前端靠它区分「没有分支」和「问不出来」，缺键会退化成不画")
	}
}

// TestWorkspaceInfoRepoTrueButBranchUnreadable 是仓库、HEAD 却读不出（内容看不懂的半截写入）：
// repo=true + branch 空 ⇒ 前端两不靠，芯片整枚缺席。这一格最要紧：把「不知道」画成「没有可用的本地分支」，
// 就等于替用户下了一个假结论，而假结论比缺信息更难被察觉。
func TestWorkspaceInfoRepoTrueButBranchUnreadable(t *testing.T) {
	h, work := newSnapTestHandler(t)
	writeFileTree(t, work, "一句不是 ref 也不是 SHA 的内容\n")
	d := callJSON(t, NewFileHandler(h).workspaceInfo, "")
	if d.Str("branch") != "" {
		t.Fatalf("读不出 HEAD 时不该给分支：%q", d.Str("branch"))
	}
	if !d.Bool("repo") {
		t.Fatal("仓库是确定的，只是分支读不出：repo 该为 true")
	}
}

// TestWorkspaceInfoGitKeyIndependentFromRepo `git` 与 `repo` 是两个各说一件事的键：
// 前者=这台机器有没有 git 二进制（不看目录），后者=这个目录是不是仓库（有 git 才谈得上）。
//
// 为什么单独钉这一格：这是「整类隐藏」的唯一数据来源。前端把 git=false 与 repo=false 混用的话，
// 没装 git 的机器会看到一颗「没有可用的本地分支」+「初始化仓库」的入口 —— 而那一步在这台机器上
// 永远做不成，芯片于是变成一句误导。两趟跑的是**同一个非仓库目录**，只有 git 变，
// 所以这里的 false/true 差别只可能来自 git 键本身。
func TestWorkspaceInfoGitKeyIndependentFromRepo(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git：这一格要的是「有 git 时 git=true」那一趟")
	}
	withGit := callJSON(t, NewFileHandler(h).workspaceInfo, "")
	if !withGit.Bool("git") {
		t.Fatal("本机有 git 时 git 必须为 true，否则整类入口会被错误地藏掉")
	}
	t.Setenv("MOWEN_GIT_BIN", "off")
	h.fileSnap = filesnap.New(t.TempDir())
	if h.fileSnap.HasGitBin() {
		t.Fatal("MOWEN_GIT_BIN=off 下不该还有 git 二进制")
	}
	noGit := callJSON(t, NewFileHandler(h).workspaceInfo, "")
	if _, ok := noGit["git"]; !ok {
		t.Fatal("git 键必须在：前端按 === false 判，缺键等于不隐藏")
	}
	if noGit.Bool("git") {
		t.Fatal("无 git 时 git 必须为 false")
	}
	if noGit.Bool("repo") {
		t.Fatal("夹具这个目录本来就不是仓库，repo 不该因 git 变化")
	}
	// 目录芯片不是 git 功能：git=false 时它必须照旧有值，否则「隐藏整类」会变成「芯片全没了」。
	if noGit.Str("dir") != withGit.Str("dir") || noGit.Str("name") != withGit.Str("name") || noGit.Str("dir") == "" {
		t.Fatalf("工作区目录芯片与 git 无关，两趟必须一样：%s | %s", withGit.JSON(), noGit.JSON())
	}
}

// TestWorkspaceDiffTracksLiveRun 在飞轮次：开工快照 → 中途写文件 → 端点当场报出这一轮的净改动。
// 收尾之后登记必须消失，否则下一轮/别的客户端会一直看到「还在改」。
func TestWorkspaceDiffTracksLiveRun(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	fh := NewFileHandler(h)
	q := "?sessionId=s1"

	before := callJSON(t, fh.workspaceDiff, q)
	if before.Bool("active") {
		t.Fatal("没在跑不该 active")
	}
	if before.Arr("files").Size() != 0 {
		t.Fatalf("没在跑不该有改动：%s", before.JSON())
	}

	finish := h.captureWorkspaceBefore("w1", "s1")
	if err := os.WriteFile(filepath.Join(work, "运行中新建.txt"), []byte("1\n2\n3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	during := callJSON(t, fh.workspaceDiff, q)
	if !during.Bool("active") {
		t.Fatalf("轮次在飞该报 active：%s", during.JSON())
	}
	fs := during.Arr("files")
	if fs.Size() != 1 || fs.Obj(0).Str("path") != "运行中新建.txt" || fs.Obj(0).Int("additions") != 3 {
		t.Fatalf("运行中就该看到这一轮的改动：%s", during.JSON())
	}

	finish()
	after := callJSON(t, fh.workspaceDiff, q)
	if after.Bool("active") {
		t.Fatal("轮次收尾后登记必须摘除，否则芯片永远停在「还在跑」")
	}
	if after.Arr("files").Size() != 0 {
		t.Fatalf("收尾后不该再报在飞改动：%s", after.JSON())
	}
}

// TestWorkspaceDiffSilentWithoutGit 本机无 git：开工快照压根拍不出来 ⇒ 不登记 ⇒ 端点答 active=false、
// files 空。运行中的芯片因此整体缺席，而不是显示一个假的 0。
func TestWorkspaceDiffSilentWithoutGit(t *testing.T) {
	h, work := newSnapTestHandler(t)
	t.Setenv("MOWEN_GIT_BIN", "off")
	h.fileSnap = filesnap.New(t.TempDir())
	if h.fileSnap.Available() {
		t.Fatal("MOWEN_GIT_BIN=off 下不该可用")
	}
	finish := h.captureWorkspaceBefore("w1", "s1")
	if err := os.WriteFile(filepath.Join(work, "x.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := callJSON(t, NewFileHandler(h).workspaceDiff, "?sessionId=s1")
	if d.Bool("active") || d.Arr("files").Size() != 0 {
		t.Fatalf("无 git 时不该报任何在飞改动：%s", d.JSON())
	}
	finish()
}

// TestWorkspaceDiffUnknownSessionIsInactive sessionId 缺失 / 不是当前在飞的那个会话：
// 一律 active=false（别的客户端切了会话，不该看到上一会话的数字）。
func TestWorkspaceDiffUnknownSessionIsInactive(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	finish := h.captureWorkspaceBefore("w1", "s1")
	if callJSON(t, NewFileHandler(h).workspaceDiff, "").Bool("active") {
		t.Fatal("缺 sessionId 不该算在飞")
	}
	if callJSON(t, NewFileHandler(h).workspaceDiff, "?sessionId=别的会话").Bool("active") {
		t.Fatal("别的会话不该继承这一轮的登记")
	}
	finish()
}
