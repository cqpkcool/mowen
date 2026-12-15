package handler

// 「AI 初始化仓库」两个端点的行为测试（N 组四条裁定的落地层）：
//   ① apply = init + 写清单 + 首次提交，三步都要真的发生在磁盘上；
//   ② plan 一个字节都不写 —— 断言的是磁盘，不是返回值；预览文本还要被 cleanGitignore 洗过；
//   ③ 已有 .gitignore 只追加：原文逐字节在前、去重、带分隔标记；
//   ④ 越闸不停工但必须报数（overGate 由真实量级算出）。
// 半成功重入（死在首次提交前的「零提交仓库」）也钉这里：那是用户第二次点「确认初始化」的现场。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/filesnap"
)

// assertUntouched 断言 plan 之后目录里没有多出 .git / .gitignore —— 「不写入任何文件」的落点。
func assertUntouched(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Fatal("plan 之后不许出现 .git")
	}
	if _, err := os.Stat(filepath.Join(dir, ".gitignore")); !os.IsNotExist(err) {
		t.Fatal("plan 之后不许出现 .gitignore")
	}
}

func TestWorkspaceInitPlanPreviewsWithoutWriting(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git：plan 也要过 requireGitBin 闸门")
	}
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stub := &stubLLMClient{Resp: &clientmodel.ChatResponse{
		Content: "```gitignore\nnode_modules\n*.log\n```",
	}}
	withStubLLM(t, stub)
	st, _, msg, d := callPOST(t, NewFileHandler(h).workspaceInitPlan, `{}`)
	if st != 200 {
		t.Fatalf("plan 应 200，实际 %d %q", st, msg)
	}
	if got := d.Str("gitignore"); got != "node_modules\n*.log" {
		t.Fatalf("markdown 围栏没被洗干净：%q", got)
	}
	if d.Int("fileCount") != 1 || d.Bool("truncated") || d.Bool("overGate") || d.Bool("hasIgnoreFile") {
		t.Fatalf("量级画像不对：%s", d.JSON())
	}
	if d.Int("gateFiles") != initGateFiles || d.Int("gateBytes") != int(initGateBytes) {
		t.Fatalf("闸门数值该随回包下发（前端警告语要引用）：%s", d.JSON())
	}
	// 提示词真的带了目录画像与规模：不然大模型只能凭空猜。
	p := lastPrompt(stub.CapturedReq)
	if !strings.Contains(p, "a.txt") || !strings.Contains(p, "1 个文件") {
		t.Fatalf("user prompt 缺目录画像：%s", p)
	}
	assertUntouched(t, work)
}

func TestWorkspaceInitPlanFeedsExistingIgnoreToModel(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git")
	}
	if err := os.WriteFile(filepath.Join(work, ".gitignore"), []byte("# 原始约定\nvendor\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stub := &stubLLMClient{Resp: &clientmodel.ChatResponse{Content: "dist\n"}}
	withStubLLM(t, stub)
	st, _, _, d := callPOST(t, NewFileHandler(h).workspaceInitPlan, `{}`)
	if st != 200 || !d.Bool("hasIgnoreFile") {
		t.Fatalf("已有 .gitignore 该报 hasIgnoreFile=true（前端据此承诺「只追加」），实际 %d %s", st, d.JSON())
	}
	if p := lastPrompt(stub.CapturedReq); !strings.Contains(p, "# 原始约定") {
		t.Fatal("已有清单没进提示词：模型会重复造已有的规则，追加段越滚越长")
	}
	// 已有清单的场景里「不写入」= 原文逐字节不动 + 不许冒出 .git。
	if _, err := os.Stat(filepath.Join(work, ".git")); !os.IsNotExist(err) {
		t.Fatal("plan 之后不许出现 .git")
	}
	if b, err := os.ReadFile(filepath.Join(work, ".gitignore")); err != nil || string(b) != "# 原始约定\nvendor\n" {
		t.Fatalf("plan 不许碰已有清单，实际 %q err=%v", b, err)
	}
}

func TestWorkspaceInitPlanRefusesRepoWithCommits(t *testing.T) {
	h, work := newSnapTestHandler(t)
	makeRealRepo(t, h, work) // 有提交的仓库：这才是「无需初始化」
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceInitPlan, `{}`)
	if st != 409 || !strings.Contains(msg, "已经是 git 仓库") {
		t.Fatalf("有提交的仓库该 409，实际 %d %q", st, msg)
	}
}

// TestWorkspaceInitPlanAllowsUnbornRepo 守卫生效的另一半：零提交 .git 不算「已是仓库」，
// plan 必须放行让用户能补预览——否则半截现场两头堵死，只能手动删 .git。
func TestWorkspaceInitPlanAllowsUnbornRepo(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git：plan 过 requireGitBin 闸门")
	}
	writeFileTree(t, work, "ref: refs/heads/main\n") // isRepo=true 且 branches 为空
	withStubLLM(t, &stubLLMClient{Resp: &clientmodel.ChatResponse{Content: "dist\n"}})
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceInitPlan, `{}`)
	if st != 200 {
		t.Fatalf("零提交仓库该放行出预览，实际 %d %q", st, msg)
	}
}

func TestWorkspaceInitPlanEmptyModelOutputIsRetryable(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git")
	}
	withStubLLM(t, &stubLLMClient{Resp: &clientmodel.ChatResponse{Content: "```\n\n```"}})
	st, code, msg, _ := callPOST(t, NewFileHandler(h).workspaceInitPlan, `{}`)
	if st < 500 || code == "OK" {
		t.Fatalf("模型空产出必须报错而不是回一份空预览：%d %q", st, code)
	}
	if !strings.Contains(msg, "未写入任何文件") {
		t.Fatalf("报错要给出路（可直接重试），实际 %q", msg)
	}
	assertUntouched(t, work)
}

func TestWorkspaceInitPlanWithoutGitBin(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	t.Setenv("MOWEN_GIT_BIN", "off")
	h.fileSnap = filesnap.New(t.TempDir())
	st, code, _, _ := callPOST(t, NewFileHandler(h).workspaceInitPlan, `{}`)
	if code != "GIT_UNAVAILABLE" || st < 400 {
		t.Fatalf("没 git 时 plan 连预览都提议不了，该 GIT_UNAVAILABLE，实际 %d %q", st, code)
	}
}

// ------------------------------------------------------------ POST /workspace/init-apply

func TestWorkspaceInitApplyBuildsRepoAndCommits(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git")
	}
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _, msg, d := callPOST(t, NewFileHandler(h).workspaceInitApply, `{"gitignore":"node_modules\n*.log"}`)
	if st != 200 {
		t.Fatalf("apply 应 200，实际 %d %q", st, msg)
	}
	if d.Str("branch") == "" {
		t.Fatalf("回包要带 init 后的分支名：%s", d.JSON())
	}
	names, current, isRepo := filesnap.ListBranches(work)
	if !isRepo || len(names) == 0 || current == "" {
		t.Fatalf("磁盘上没建成带提交的仓库：%v %q", names, current)
	}
	b, _ := os.ReadFile(filepath.Join(work, ".gitignore"))
	if strings.TrimSpace(string(b)) != "node_modules\n*.log" {
		t.Fatalf("落盘的清单不是请求里那份：%q", b)
	}
	// 第二次 apply：有提交了，必须拒（这正是 plan 的「有提交才拒」判据的另一半）。
	st, _, msg, _ = callPOST(t, NewFileHandler(h).workspaceInitApply, `{"gitignore":"x"}`)
	if st != 409 || !strings.Contains(msg, "已经是 git 仓库") {
		t.Fatalf("建成后再 apply 该 409，实际 %d %q", st, msg)
	}
}

func TestWorkspaceInitApplyAppendsOnly(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git")
	}
	orig := "# 原始约定\nvendor\n"
	if err := os.WriteFile(filepath.Join(work, ".gitignore"), []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _, _, d := callPOST(t, NewFileHandler(h).workspaceInitApply, `{"gitignore":"vendor\ndist\n"}`)
	if st != 200 || !d.Bool("appended") {
		t.Fatalf("有原文时该走追加路径（appended=true），实际 %d %s", st, d.JSON())
	}
	b, _ := os.ReadFile(filepath.Join(work, ".gitignore"))
	s := string(b)
	if !strings.HasPrefix(s, orig) {
		t.Fatalf("原文必须逐字节留在最前面，实际开头是 %q", s[:min(len(s), 40)])
	}
	if !strings.Contains(s, "由 mowen 仓库初始化补充") || !strings.Contains(s, "dist") {
		t.Fatalf("追加分缺标记或新规则：%q", s)
	}
	if strings.Count(s, "vendor") != 1 {
		t.Fatalf("与原文同名的条目没去重：%q", s)
	}
}

func TestWorkspaceInitApplyGuardsInputAndBusy(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git：空/超长校验排在 git 闸门之前，但重入用例需要可用二进制")
	}
	if st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceInitApply, `{}`); st != 400 ||
		!strings.Contains(msg, "忽略清单为空") {
		t.Fatalf("空清单该 400 并给出路，实际 %d %q", st, msg)
	}
	if st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceInitApply,
		`{"gitignore":"`+strings.Repeat("l", initIgnoreMaxBytes+1)+`"}`); st != 400 ||
		!strings.Contains(msg, "过长") {
		t.Fatalf("超长清单该 400，实际 %d %q", st, msg)
	}
	h.bus.StartProducing("w1", "sx")
	if st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceInitApply,
		`{"gitignore":"dist"}`); st != 409 || !strings.Contains(msg, "任务正在运行") {
		t.Fatalf("在飞轮次下 init+add -A 是灾难，该 409，实际 %d %q", st, msg)
	}
}

// TestWorkspaceInitApplyReentrantAfterHalfSuccess 模拟「上次死在 init 之后、首次提交之前」：
// 目录是零提交的 .git（这里用只有 HEAD 的残局，CommitAll 必失败）。判据两条：
//   · 不被「已经是 git 仓库」挡掉（零提交 = 重跑的现场）；
//   · 失败时如实分开报「仓库已初始化，但首次提交失败」，且 .gitignore 已先行落盘
//     （动作顺序清单→init→提交就是为了让重入永远可达）。
func TestWorkspaceInitApplyReentrantAfterHalfSuccess(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git")
	}
	writeFileTree(t, work, "ref: refs/heads/main\n") // 有 .git、无 refs ⇒ isRepo=true 且 names 为空
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceInitApply, `{"gitignore":"dist"}`)
	if !strings.Contains(msg, "仓库已初始化，但首次提交失败") || st != 500 {
		t.Fatalf("半成功要如实分开报（提交在残局 .git 上注定失败），实际 %d %q", st, msg)
	}
	if b, err := os.ReadFile(filepath.Join(work, ".gitignore")); err != nil || !strings.Contains(string(b), "dist") {
		t.Fatalf("清单该先落盘（重入不依赖上一步成败），实际 %q err=%v", b, err)
	}
}

// TestCleanGitignoreTakesFencedBlockAnywhere 围栏摘取按「块」而不是整段开头：模型常带前言/尾注，
// 旧写法（HasPrefix ```）会让「好的：」、裸 ```、「以上就是清单。」整行漏进落盘的规则。
func TestCleanGitignoreTakesFencedBlockAnywhere(t *testing.T) {
	cases := []struct{ in, want string }{
		{"```gitignore\nnode_modules\n*.log\n```", "node_modules\n*.log"},         // 规矩形态不许退化
		{"好的：\n```gitignore\nnode_modules\n```\n以上就是清单。", "node_modules"},         // 前言 + 尾注
		{"好的：```go\ndist\n```\n祝顺利", "dist"},                                      // 前言与开栏挤同一行
		{"说明如下\n```\ndist\n", "dist"},                                             // 忘闭合：内容照收
		{"dist\n", "dist"},                                                        // 没围栏
		{"\r\n```\r\nvendor\r\n```\r\n尾巴\r\n", "vendor"},                          // CRLF + 尾注
		{"node_modules\n.gitignore\n/.gitignore\n*.log\n", "node_modules\n*.log"}, // 自废规则：清单无视自己必被摘掉
	}
	for i, tc := range cases {
		if got := cleanGitignore(tc.in); got != tc.want {
			t.Errorf("第 %d 组：%q 洗成 %q，期望 %q", i+1, tc.in, got, tc.want)
		}
	}
}

// TestWorkspaceInitApplyStripsSelfIgnoreRule 行为层的那一半（字符串层绿不代表死路被接通）：
// 模型回一份「无视自己」的清单、工作区又只有被忽略的产物时，若这一行漏进磁盘，
// add -A 空暂存 → 首次提交 "nothing to commit" rc=1（git 2.39 实测探针 gitprobe/r9）→
// 目录卡在零提交、重入永远失败。摘掉后清单本身恰好可提交，首提交必成。
func TestWorkspaceInitApplyStripsSelfIgnoreRule(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git")
	}
	if err := os.WriteFile(filepath.Join(work, "build.log"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceInitApply, `{"gitignore":"*.log\n.gitignore"}`)
	if st != 200 {
		t.Fatalf("自无视清单该被洗成可用形态而不是把提交打死，实际 %d %q", st, msg)
	}
	if _, current, isRepo := filesnap.ListBranches(work); !isRepo || current == "" {
		t.Fatalf("首提交该真的发生（当前分支有提交可查），实际 current=%q", current)
	}
	b, _ := os.ReadFile(filepath.Join(work, ".gitignore"))
	s := strings.TrimSpace(string(b))
	if s != "*.log" {
		t.Fatalf("落盘清单该只留可用规则，实际 %q", s)
	}
}

// TestMeasureWorkspaceCapCountsDirs 遍历上界数的是**所有条目**：只数文件的旧口径在
// 「巨量目录、零星文件」的树上永远是 0，弹窗会等一次全盘遍历。
func TestMeasureWorkspaceCapCountsDirs(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		if err := os.MkdirAll(filepath.Join(dir, n, "deep"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "one.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := measureWorkspaceCap(dir, 3) // 3 个条目就够判「大得别自动提议」
	if !st.truncated || st.err != nil {
		t.Fatalf("目录也该吃到上界账上（truncated=true），实际 %+v", st)
	}
	if st.files > 1 {
		t.Fatalf("files 只能是下限值里已数到的：%d", st.files)
	}
	full := measureWorkspaceCap(dir, 1000)
	if full.truncated || full.files != 1 {
		t.Fatalf("没到界的树该给精确账：files=%d truncated=%v", full.files, full.truncated)
	}
	// 默认入口必须把常量界接上（防止有人把 measureWorkspace 改成无界/小界）。
	def := measureWorkspace(dir)
	if def.truncated || def.files != 1 {
		t.Fatalf("默认界不该截断一棵 11 条目的树：%+v", def)
	}
}

// TestMeasureWorkspaceSkipsDotGitFile linked worktree/子模块工作区里 .git 是一行 gitdir
// **文件**（R10/G-10 的磁盘形状）：旧判据带 IsDir() 挡不住它——指针文件被数进量级、
// 进顶层清单还喂进提示词。文件与目录两种形态都必须整项跳过。
func TestMeasureWorkspaceSkipsDotGitFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /somewhere/main/.git/worktrees/wt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := measureWorkspace(dir)
	if st.err != nil {
		t.Fatal(st.err)
	}
	if st.files != 1 || st.bytes != 2 {
		t.Fatalf(".git 指针文件不该被数进量级：files=%d bytes=%d（期望 1/2，只有 a.txt）", st.files, st.bytes)
	}
	for _, s := range st.sample {
		if s == ".git" {
			t.Fatalf(".git 指针文件混进了顶层清单（会被喂进提示词）：%v", st.sample)
		}
	}
}
