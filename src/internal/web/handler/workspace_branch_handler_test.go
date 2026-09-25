package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// 分支弹层三个端点的后端行为：列表（零 spawn）、检出、新建。
// 共同纪律：坏输入 / 忙 / 非仓库全部挡在 spawn 之前；spawn 之后 git 说了算，报错原样转 4xx。

// callPOST 直调一个写端点。两条错误路径在 HTTP 层汇成同一种包络，测试也按这个口径合流：
//   - panic(BizError) → 按 common.HTTPStatus 折算状态码；
//   - c.Fail(status, code, msg) → recorder 里的原样。
func callPOST(t *testing.T, fn func(*services.Ctx) error, body string) (int, string, string, jsonx.Object) {
	t.Helper()
	path := "/api/ai/workers/:id/workspace/x"
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := services.NewCtx(rec, r, path, map[string]string{"id": "w1"})
	var raw string
	func() {
		defer func() {
			if p := recover(); p != nil {
				be, ok := p.(*common.BizError)
				if !ok {
					t.Fatalf("端点 panic 了非 BizError 的值：%#v", p)
				}
				b, _ := json.Marshal(map[string]any{"ok": false, "code": be.Code, "message": be.Msg})
				raw = string(b)
			}
		}()
		if err := fn(c); err != nil {
			t.Fatalf("handler 不该返回 err：%v", err)
		}
		raw = rec.Body.String()
	}()
	var env struct {
		OK      bool           `json:"ok"`
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if e := json.Unmarshal([]byte(raw), &env); e != nil {
		t.Fatalf("响应不是 JSON：%s", raw)
	}
	status := rec.Code
	if !env.OK && rec.Code == 200 {
		// panic 路径没经过 recorder：用业务码折算出的状态码顶上。
		status = common.HTTPStatus(env.Code)
	}
	if env.Data == nil {
		env.Data = map[string]any{}
	}
	return status, env.Code, env.Message, jsonx.Object(env.Data)
}

// makeRealRepo 用被测函数自己建仓（init + 首次提交）：夹具与产品路径同源，
// 免得「夹具能建、产品建不出」这种平行世界。需要本机 git，缺则跳过。
func makeRealRepo(t *testing.T, h *WorkerHandler, dir string) {
	t.Helper()
	s := h.fileSnap
	if !s.Available() {
		t.Skip("本机无 git")
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.InitRepo(dir); err != nil {
		t.Fatalf("夹具 InitRepo：%v", err)
	}
	if err := s.CommitAll(dir, "chore: fixture init"); err != nil {
		t.Fatalf("夹具 CommitAll：%v", err)
	}
}

// ------------------------------------------------------------ validBranchName

func TestValidBranchName(t *testing.T) {
	ok := []string{"main", "v1.2-3_fix", "feature/x", "9lives", "rel/2.0", "x1"}
	bad := []string{
		"", " ", "-x", ".hidden", "a b", "a~b", "a^b", "a:b", "a?b", "a*b", `a\b`, "a[b", "@{u}",
		"a..b", // git 的 ref 在任何位置都禁连续点 —— 旧实现只查 '/' 后面，这格曾是漏网之鱼
		"a/..b", "a//b", "a/", "x.lock", "x.", "a\tb",
		"HEAD", // 保留符号：git 拒创建，但外来的 refs/heads/HEAD 会骗过磁盘式预检（见检出端用例）
		strings.Repeat("a", 201),
	}
	for _, s := range ok {
		if !validBranchName(s) {
			t.Errorf("应合法: %q", s)
		}
	}
	for _, s := range bad {
		if validBranchName(s) {
			t.Errorf("应非法: %q", s)
		}
	}
}

// ------------------------------------------------------------ GET /workspace/branches

// TestWorkspaceBranchesReadsRefsWithoutGit 清单只读 refs + packed-refs：
// 子目录命名空间（feature/x）要折进来、packed-refs 的分支要收、Peel 行(^sha)与 tags 跳过，
// current 按 HEAD 打勾。整条路不 exec git —— 没装 git 的机器照样列得出。
func TestWorkspaceBranchesReadsRefsWithoutGit(t *testing.T) {
	h, work := newSnapTestHandler(t)
	t.Setenv("MOWEN_GIT_BIN", "off")
	h.fileSnap = filesnap.New(t.TempDir()) // 新实例才吃得上上面的 env
	writeFileTree(t, work, "ref: refs/heads/dev\n")
	for _, f := range []string{"refs/heads/dev", "refs/heads/feature/x"} {
		p := filepath.Join(work, ".git", filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	packed := filepath.Join(work, ".git", "packed-refs")
	if err := os.WriteFile(packed, []byte(
		"# pack-refs with: peeled fully-peeled sorted \n"+
			"89abcdef0123456789abcdef0123456789abcd refs/heads/old\n"+
			"^0123456789abcdef0123456789abcdef01234567\n"+
			"0123456789abcdef0123456789abcdef01234567 refs/tags/v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := callJSON(t, NewFileHandler(h).workspaceBranches, "")
	if !d.Bool("repo") {
		t.Fatal("repo 该为 true")
	}
	if d.Bool("git") {
		t.Fatal("MOWEN_GIT_BIN=off 时 git 该报 false（前端据此禁用写操作）")
	}
	if d.Str("current") != "dev" {
		t.Fatalf("current 该是 dev，实际 %q", d.Str("current"))
	}
	got := map[string]bool{}
	cur := map[string]bool{}
	arr := d.Arr("branches")
	for i := 0; i < arr.Size(); i++ {
		got[arr.Obj(i).Str("name")] = true
		cur[arr.Obj(i).Str("name")] = arr.Obj(i).Bool("current")
	}
	for _, want := range []string{"dev", "feature/x", "old"} {
		if !got[want] {
			t.Fatalf("清单缺 %q：%s", want, d.JSON())
		}
	}
	if got["v1"] {
		t.Fatal("tags 不许混进分支清单")
	}
	if !cur["dev"] || cur["old"] {
		t.Fatalf("current 打勾只许给 HEAD 那条：%v", cur)
	}
}

// ------------------------------------------------------------ POST /workspace/checkout

func TestWorkspaceCheckoutRejectsBadNameBeforeAnythingElse(t *testing.T) {
	h, work := newSnapTestHandler(t)
	writeFileTree(t, work, "ref: refs/heads/main\n") // 连仓库形态都不用真：坏名该先被挡
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceCheckout, `{"branch":"a..b"}`)
	if st != 400 || !strings.Contains(msg, "分支名不合法") {
		t.Fatalf("非法分支名该 400 挡下，实际 %d %q", st, msg)
	}
}

func TestWorkspaceCheckoutRejectsWhileBusy(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	h.bus.StartProducing("w1", "sx") // busy 判据与状态流同源：producing 窗口也算忙
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceCheckout, `{"branch":"dev"}`)
	if st != 409 || !strings.Contains(msg, "任务正在运行") {
		t.Fatalf("在飞轮次下检出该 409 并给出路，实际 %d %q", st, msg)
	}
}

func TestWorkspaceCheckoutNonRepoIs409(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceCheckout, `{"branch":"dev"}`)
	if st != 409 || !strings.Contains(msg, "先初始化") {
		t.Fatalf("非仓库该 409 并指向初始化，实际 %d %q", st, msg)
	}
}

func TestWorkspaceCheckoutMissingBranchReportsNotExist(t *testing.T) {
	h, work := newSnapTestHandler(t)
	makeRealRepo(t, h, work)
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceCheckout, `{"branch":"ghost"}`)
	if st != 409 || !strings.Contains(msg, "不存在") {
		t.Fatalf("检出未知分支该报「不存在」，实际 %d %q", st, msg)
	}
}

func TestWorkspaceCheckoutSwitchesAndReportsBranch(t *testing.T) {
	h, work := newSnapTestHandler(t)
	makeRealRepo(t, h, work)
	fh := NewFileHandler(h)
	if err := h.fileSnap.CreateBranch(work, "dev"); err != nil {
		t.Fatalf("夹具建 dev：%v", err)
	}
	st, _, msg, d := callPOST(t, fh.workspaceCheckout, `{"branch":"dev"}`)
	if st != 200 || d.Str("branch") != "dev" {
		t.Fatalf("检出成功该 200 + 回读真分支，实际 %d %q %s", st, msg, d.JSON())
	}
	if b, _ := filesnap.Branch(work); b != "dev" {
		t.Fatalf("磁盘上 HEAD 没动：%q", b)
	}
	st, _, _, d = callPOST(t, fh.workspaceCheckout, `{"branch":"main"}`)
	if st != 200 || d.Str("branch") != "main" {
		t.Fatalf("切回 main 失败：%d %s", st, d.JSON())
	}
}

// TestWorkspaceCheckoutHeadReservedNameIsRejected 外来的 refs/heads/HEAD（手工拷库/别的工具）
// 会进磁盘式存在性预检的清单——先证这个前提，再证端点仍 400 且 HEAD 一字不动。
// 若无名字闸：`checkout HEAD` 按保留符号解析，原地不动 + exit 0，端点把「一步没走」报成成功。
func TestWorkspaceCheckoutHeadReservedNameIsRejected(t *testing.T) {
	h, work := newSnapTestHandler(t)
	makeRealRepo(t, h, work)
	shaB, err := os.ReadFile(filepath.Join(work, ".git", "refs", "heads", "main"))
	if err != nil {
		t.Fatal(err) // InitRepo 用 loose ref，这里不兜 packed-refs 的形态
	}
	if err := os.WriteFile(filepath.Join(work, ".git", "refs", "heads", "HEAD"), shaB, 0o644); err != nil {
		t.Fatal(err)
	}
	names, _, _ := filesnap.ListBranches(work)
	var listed bool
	for _, n := range names {
		if n == "HEAD" {
			listed = true
		}
	}
	if !listed {
		t.Fatal("前提不成立：refs/heads/HEAD 没进清单，名字闸的第二重理由（骗预检）不存在")
	}
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceCheckout, `{"branch":"HEAD"}`)
	if st != 400 || !strings.Contains(msg, "不合法") {
		t.Fatalf("HEAD 保留名该在名字校验就 400，实际 %d %q", st, msg)
	}
	if b, _ := filesnap.Branch(work); b != "main" {
		t.Fatalf("被拒的检出不许挪 HEAD：%q", b)
	}
}

func TestWorkspaceCheckoutWithoutGitBinIsUnavailable(t *testing.T) {
	h, work := newSnapTestHandler(t)
	writeFileTree(t, work, "ref: refs/heads/main\n")
	t.Setenv("MOWEN_GIT_BIN", "off")
	h.fileSnap = filesnap.New(t.TempDir())
	st, code, _, _ := callPOST(t, NewFileHandler(h).workspaceCheckout, `{"branch":"main"}`)
	if code != "GIT_UNAVAILABLE" || st < 400 {
		t.Fatalf("没 git 时写端点该报 GIT_UNAVAILABLE，实际 %d %q", st, code)
	}
}

// ------------------------------------------------------------ POST /workspace/branch-create

func TestWorkspaceBranchCreateMakesAndSwitches(t *testing.T) {
	h, work := newSnapTestHandler(t)
	makeRealRepo(t, h, work)
	st, _, _, d := callPOST(t, NewFileHandler(h).workspaceBranchCreate, `{"branch":"feat/one"}`)
	if st != 200 || d.Str("branch") != "feat/one" {
		t.Fatalf("新建该 200 且建完即切（回包 branch=feat/one），实际 %d %s", st, d.JSON())
	}
	names, current, _ := filesnap.ListBranches(work)
	if current != "feat/one" {
		t.Fatalf("磁盘上没切过去：%v current=%q", names, current)
	}
}

func TestWorkspaceBranchCreateDuplicateIs409(t *testing.T) {
	h, work := newSnapTestHandler(t)
	makeRealRepo(t, h, work)
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceBranchCreate, `{"branch":"main"}`)
	if st != 409 || !strings.Contains(msg, "已存在") {
		t.Fatalf("重名该 409「已存在」，实际 %d %q", st, msg)
	}
}

// TestWorkspaceBranchCreateRejectsUnbornRepo 零提交仓库上 git 2.39 实测会**接受** checkout -b
// （只挪 unborn HEAD，refs/heads 不落盘）⇒ 闸门必须排在 spawn 之前，且 HEAD 一个字都不能动。
func TestWorkspaceBranchCreateRejectsUnbornRepo(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git：requireGitBin 之前的用例不需要它，这条要穿过那道闸")
	}
	writeFileTree(t, work, "ref: refs/heads/main\n")
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceBranchCreate, `{"branch":"feat/ghost"}`)
	if st != 409 || !strings.Contains(msg, "还没有任何提交") {
		t.Fatalf("零提交上新建该 409 给出路，实际 %d %q", st, msg)
	}
	b, err := os.ReadFile(filepath.Join(work, ".git", "HEAD"))
	if err != nil || string(b) != "ref: refs/heads/main\n" {
		t.Fatalf("被拒的 spawn 不许留下任何痕迹，HEAD 实际 %q err=%v", b, err)
	}
}

// 闸门顺序本身可测：坏名与「忙」都发生在任何 git 接触之前，所以夹具不需要真仓库、也不需要 git。
func TestWorkspaceBranchCreateRejectsWhileBusyAndBadName(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceBranchCreate, `{"branch":"bad name"}`)
	if st != 400 {
		t.Fatalf("坏名该 400，实际 %d %q", st, msg)
	}
	h.bus.StartProducing("w1", "sx")
	st, _, msg, _ = callPOST(t, NewFileHandler(h).workspaceBranchCreate, `{"branch":"feat/two"}`)
	if st != 409 || !strings.Contains(msg, "任务正在运行") {
		t.Fatalf("在飞新建该 409，实际 %d %q", st, msg)
	}
}
