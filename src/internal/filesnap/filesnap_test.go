package filesnap

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 这些用例全部跑真 git（影子仓库 + 真 add/write-tree/diff）。
// 桩出来的 git 输出只能证明解析器自洽，证明不了「计数等于磁盘真实变化」——那才是本包的存在理由。

// newTestSnap 建（工作区, 快照器）对；影子根刻意与工作区同级但独立，便于断言互不污染。
func newTestSnap(t *testing.T) (string, *Snapshooter) {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "ws")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	return work, New(filepath.Join(base, "root"))
}

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, dir, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

func byPath(cs []Change) map[string]Change {
	m := map[string]Change{}
	for _, c := range cs {
		m[c.Path] = c
	}
	return m
}

// mustCapture 快照失败即测试失败：本包所有断言的前提是「这一轮真的拍了照」。
func mustCapture(t *testing.T, s *Snapshooter, work string) string {
	t.Helper()
	tree, err := s.Capture(work)
	if err != nil {
		t.Fatalf("Capture 失败：%v", err)
	}
	if tree == "" {
		t.Fatal("Capture 返回空 tree")
	}
	return tree
}

func TestDiffCountsNetChangesPerKind(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, "keep.go", "a\nb\nc\n")
	write(t, work, "gone.txt", "x\ny\n")
	from := mustCapture(t, s, work)

	write(t, work, "keep.go", "a\nB2\nB3\nB4\n") // a 保留，b/c 两行没了，加了 3 行：+3 -2
	write(t, work, "new.md", "1\n2\n")           // 新增 +2
	remove(t, work, "gone.txt")                  // 删除 -2

	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	m := byPath(cs)
	if len(cs) != 3 {
		t.Fatalf("应恰好 3 个文件，实际=%d %+v", len(cs), cs)
	}
	for _, tc := range []struct {
		path       string
		adds, dels int
		kind       string
	}{
		{"keep.go", 3, 2, KindModified},
		{"new.md", 2, 0, KindAdded},
		{"gone.txt", 0, 2, KindDeleted},
	} {
		c, ok := m[tc.path]
		if !ok {
			t.Fatalf("缺文件 %s（实到=%+v）", tc.path, cs)
		}
		if c.Additions != tc.adds || c.Deletions != tc.dels || c.Kind != tc.kind {
			t.Fatalf("%s 期望 +%d -%d %s，实际=+%d -%d %s",
				tc.path, tc.adds, tc.dels, tc.kind, c.Additions, c.Deletions, c.Kind)
		}
	}
}

// TestRepeatedEditsAreNotDoubleCounted 「同一文件本轮被改三次」只报净变化，
// 这是选择影子快照而不是在工具里累加计数的直接原因。
func TestRepeatedEditsAreNotDoubleCounted(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, "f.txt", "1\n2\n3\n")
	from := mustCapture(t, s, work)
	write(t, work, "f.txt", "1\n2\n3\n4\n")
	write(t, work, "f.txt", "1\n2\n3\n4\n5\n")
	write(t, work, "f.txt", "1\n2\n3\n4\n") // 最后一次又撤回来：净变化只有 +1
	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Additions != 1 || cs[0].Deletions != 0 {
		t.Fatalf("重复编辑被累加了：%+v（期望 1 个文件 +1 -0）", cs)
	}
}

// TestEditsOutsideToolCallsAreCaptured 命令行/外部进程直接写盘（不经任何工具入口）也必须被算进来。
// 这条挂了，整个「影子 git」方案相对「工具内累加」的取舍就失去意义。
func TestEditsOutsideToolCallsAreCaptured(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := mustCapture(t, s, work)
	// 等价于模型跑 `echo ... > out.txt`：没有任何工具调用记录。
	write(t, work, "out.txt", "made-by-shell\n")
	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Path != "out.txt" || cs[0].Additions != 1 {
		t.Fatalf("绕过工具的写盘没被捕获：%+v", cs)
	}
}

func TestChinesePathStaysLiteral(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := mustCapture(t, s, work)
	write(t, work, "说明文档.md", "第一行\n第二行\n")
	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Path != "说明文档.md" {
		t.Fatalf("中文名被转义或丢失：%+v", cs)
	}
}

// TestCRLFFileHasNoPhantomChurn CRLF 文件里只改一行，报的就必须是 +1 -1。
// 这里刻意**主动**造一份带 autocrlf=true 的全局配置塞进环境变量：光靠本机没设
// autocrlf 是假绿——换一台设了的机器就漏了，围栏也就白钉。
func TestCRLFFileHasNoPhantomChurn(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	plantGlobalConfig(t, "[core]\n\tautocrlf = true\n")
	crlf := "a\r\nb\r\nc\r\nd\r\ne\r\n"
	write(t, work, "win.txt", crlf)
	from := mustCapture(t, s, work)
	write(t, work, "win.txt", "a\r\nB\r\nc\r\nd\r\ne\r\n")
	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Additions != 1 || cs[0].Deletions != 1 {
		t.Fatalf("CRLF 文件出现幽灵改动：%+v（期望 1 个文件 +1 -1）", cs)
	}
}

// TestIndentationOnlyChangeStillCounts 只调了缩进也算真改动，必须 +1 -1 报出来。
// 钉的是「不许给 diff 加 -w / --ignore-all-space 之类的宽松口径」：
// 加上去以后 git 认为无差异，芯片就会理直气壮地说「没改」——而模型确实重写了那一行。
func TestIndentationOnlyChangeStillCounts(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, "ind.go", "func f() {\n\treturn 1\n}\n")
	from := mustCapture(t, s, work)
	write(t, work, "ind.go", "func f() {\n\t\treturn 1\n}\n")
	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Additions != 1 || cs[0].Deletions != 1 {
		t.Fatalf("纯缩进改动被吞了：%+v（期望 1 个文件 +1 -1）", cs)
	}
}

// TestRenameCountsAsDeletePlusAdd 钉住 --no-renames 的取舍：改名拆成「删 + 增」两条。
// 相似度猜测会把「A 删了、B 加了」说成一条 modified，猜错时比拆开的两条更难解释；
// 而且 numstat 对 R 只给一份行数，芯片上「+N -M」归属哪条会含糊。
func TestRenameCountsAsDeletePlusAdd(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	body := strings.Repeat("line\n", 40)
	write(t, work, "old.md", body)
	from := mustCapture(t, s, work)
	if err := os.Rename(filepath.Join(work, "old.md"), filepath.Join(work, "new.md")); err != nil {
		t.Fatal(err)
	}
	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	m := byPath(cs)
	if len(cs) != 2 {
		t.Fatalf("改名应拆成两条，实际=%+v", cs)
	}
	if got := m["old.md"]; got.Kind != KindDeleted || got.Deletions != 40 {
		t.Fatalf("旧路径应是 -40 的 deleted，实际=%+v", got)
	}
	if got := m["new.md"]; got.Kind != KindAdded || got.Additions != 40 {
		t.Fatalf("新路径应是 +40 的 added，实际=%+v", got)
	}
}

// TestGlobalExcludesFileDoesNotHideChanges 用户机器上的全局 excludesFile 不能把真实改动变没。
// 「芯片少报」比「少显示一个文件」严重得多：模型明明写了盘，UI 却说没改。
func TestGlobalExcludesFileDoesNotHideChanges(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	excludes := filepath.Join(t.TempDir(), "global-ignore")
	if err := os.WriteFile(excludes, []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plantGlobalConfig(t, "[core]\n\texcludesFile = "+filepath.ToSlash(excludes)+"\n")
	from := mustCapture(t, s, work)
	write(t, work, "run.log", "line\n")
	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Path != "run.log" {
		t.Fatalf("全局忽略规则吃掉了真实改动：%+v", cs)
	}
}

// plantGlobalConfig 往环境里塞一份全局 gitconfig，模拟「用户机器上就有这些配置」。
// exec() 会用影子库下的不存在路径覆盖 GIT_CONFIG_GLOBAL，所以下游 git 读不到它。
func plantGlobalConfig(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", p)
}

func TestBinaryFileIsMarkedNotCounted(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := mustCapture(t, s, work)
	bin := make([]byte, 0, 4096)
	for i := 0; i < 4096; i++ {
		bin = append(bin, byte(i%251))
	}
	if err := os.WriteFile(filepath.Join(work, "blob.bin"), bin, 0o644); err != nil {
		t.Fatal(err)
	}
	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 {
		t.Fatalf("二进制文件未单独成条：%+v", cs)
	}
	if !cs[0].Binary {
		t.Fatalf("二进制文件必须标 Binary，实际=%+v（0/0 会被前端当成空改动）", cs[0])
	}
	if files, adds, dels, binaries := Totals(cs); files != 1 || adds != 0 || dels != 0 || binaries != 1 {
		t.Fatalf("Totals 把二进制算进行数了：files=%d adds=%d dels=%d bin=%d", files, adds, dels, binaries)
	}
}

func TestNoChangeYieldsEmptyDiff(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, "a.txt", "1\n")
	from := mustCapture(t, s, work)
	to := mustCapture(t, s, work)
	if from != to {
		t.Fatalf("同一状态两次快照的 tree 不同（%s != %s），空轮次会假报改动", from, to)
	}
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 0 {
		t.Fatalf("无改动却有清单：%+v", cs)
	}
}

// TestWorktreeStaysClean 影子仓库必须落在工作区之外：
// 用户目录里凭空多出一个 .git/ 是本功能最不能接受的副作用。
func TestWorktreeStaysClean(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, "a.txt", "1\n")
	mustCapture(t, s, work)
	var found []string
	err := filepath.Walk(work, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		base := info.Name()
		if base == ".git" || base == "shadow" || strings.HasSuffix(base, ".git") {
			found = append(found, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("快照在工作区里留下了仓库目录：%v", found)
	}
}

// TestIgnoredFilesAreInvisible 钉住一条刻意的取舍：工作区自己的 .gitignore 生效，
// 被忽略的文件不进芯片。改这条判断时本测试必须一起改，不能悄悄漂移。
func TestIgnoredFilesAreInvisible(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, ".gitignore", "build/\n")
	from := mustCapture(t, s, work)
	write(t, work, "build/out.js", "console.log(1)\n")
	to := mustCapture(t, s, work)
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 0 {
		t.Fatalf(".gitignore 里的文件不该进芯片：%+v", cs)
	}
}

func TestUnavailableWithoutGit(t *testing.T) {
	t.Setenv("MOWEN_GIT_BIN", "off")
	work, s := newTestSnap(t)
	if s.Available() {
		t.Fatal("MOWEN_GIT_BIN=off 必须显式关闭快照")
	}
	if _, err := s.Capture(work); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("关闭后 Capture 应返回 ErrUnavailable，实际=%v", err)
	}
	if _, err := s.Diff(work, "a", "b"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("关闭后 Diff 应返回 ErrUnavailable，实际=%v", err)
	}
}

// TestCaptureOnMissingDir 工作区没建出来（worker 配了个不存在又建不了的目录）时不能 panic。
func TestCaptureOnMissingDir(t *testing.T) {
	s := New(t.TempDir())
	if !s.Available() {
		t.Skip("本机无 git")
	}
	if _, err := s.Capture(filepath.Join(t.TempDir(), "nope")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("缺目录应降级为 ErrUnavailable，实际=%v", err)
	}
}

// TestEncodeEmptyMeansNoChip 空清单编成空串而不是 "[]"：调用方据「空串」跳过写库，
// 前端据「没有这个字段」不显示芯片。落成 "[]" 会让下游分不清要不要渲染。
func TestEncodeEmptyMeansNoChip(t *testing.T) {
	if got := Encode(nil); got != "" {
		t.Fatalf("空清单应编成空串，实际=%q", got)
	}
	got := Encode([]Change{{Path: "a.go", Additions: 1, Kind: KindAdded}})
	if !strings.Contains(got, `"path":"a.go"`) || !strings.Contains(got, `"kind":"added"`) {
		t.Fatalf("落库 JSON 的键名会直接决定前端读不读得到：%s", got)
	}
	if strings.Contains(got, `"binary"`) {
		t.Fatalf("Binary=false 不该出现在 JSON 里（前端会当成显式 false 之外的第三种值）：%s", got)
	}
}

func TestNormalizeKindFallbacks(t *testing.T) {
	// 拿不到 name-status 行时不能 panic，也不能把删除说成新增。
	for in, want := range map[string]string{
		"A": KindAdded, "D": KindDeleted, "M": KindModified, "R100": KindModified, "": KindModified,
	} {
		if got := normalizeKind(in); got != want {
			t.Fatalf("normalizeKind(%q)=%s 期望 %s", in, got, want)
		}
	}
}
