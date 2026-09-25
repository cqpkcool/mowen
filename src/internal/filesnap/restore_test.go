package filesnap

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 回退这一族全部跑真 git。桩掉 ls-tree / cat-file 的输出只能证明解析器自洽，
// 证明不了「盘上那个文件真的换回了基准那份」——那才是本功能对用户的唯一承诺。

// restoreFixture 造一个「基准 → 任务改完之后」的工作区，返回基准 tree 与当前状态。
//
// 三个动作一次做齐：改一个、加一个、删一个 —— 回退要同时处置这三种，
// 少一种就会有条路径从没被 ls-tree 的命中/未命中分支走过。
func restoreFixture(t *testing.T, s *Snapshooter, work string) string {
	t.Helper()
	write(t, work, "keep.go", "a\nb\nc\n")
	write(t, work, "gone.txt", "x\ny\n")
	write(t, work, "sub/deep/含 空 格.md", "旧内容\n第二行\n")
	from := mustCapture(t, s, work)

	write(t, work, "keep.go", "a\nB2\nB3\nB4\n")
	write(t, work, "brand-new.js", "console.log(1)\n")
	remove(t, work, "gone.txt")
	write(t, work, "sub/deep/含 空 格.md", "新内容\n")
	return from
}

// strictResolve 一个最小沙箱：只认工作区之内的相对路径，越界的直接拒。
// 生产上这一层是 ToolContext.Resolve，测试里自己写一份同样判据的，
// 好让「解析被拒」这一格能真的打出来。
func strictResolve(work string) func(string) (string, error) {
	return func(rel string) (string, error) {
		abs := filepath.Join(work, filepath.FromSlash(rel))
		abs = filepath.Clean(abs)
		prefix := filepath.Clean(work) + string(os.PathSeparator)
		if !strings.HasPrefix(abs, prefix) {
			return "", errors.New("拒绝访问工作目录之外的路径: " + abs)
		}
		return abs, nil
	}
}

func planByPath(t *testing.T, plans []RestorePlan) map[string]RestorePlan {
	t.Helper()
	m := map[string]RestorePlan{}
	for _, p := range plans {
		if _, dup := m[p.Path]; dup {
			t.Fatalf("同一个路径出现两条处置，去重没生效：%s", p.Path)
		}
		m[p.Path] = p
	}
	return m
}

func mustRestore(t *testing.T, s *Snapshooter, work, tree string, paths []string) RestoreReport {
	t.Helper()
	plans, _, err := s.PlanRestore(work, tree, paths)
	if err != nil {
		t.Fatalf("PlanRestore 失败：%v", err)
	}
	rep, err := s.Restore(work, plans, strictResolve(work))
	if err != nil {
		t.Fatalf("Restore 失败：%v", err)
	}
	return rep
}

func readStr(t *testing.T, work, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(work, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	return string(b)
}

func exists(work, rel string) bool {
	_, err := os.Lstat(filepath.Join(work, filepath.FromSlash(rel)))
	return err == nil
}

// TestPlanRestoreDecidesFromTree 处置由基准 tree 决定，不由清单声称的类型决定。
//
// 这一格是本功能的承重判据：如果哪天有人图省事拿 files_json 的 kind 当依据，
// 「kind=added 但基准里其实有」会被执行成删除 —— 把用户本来就有的文件删了，
// 还报「回退成功」。所以这里刻意把基准里就有的 gone.txt（本轮被删）与真正新增的
// brand-new.js 混在一起传进来，两者在清单里都长得像「本轮动过的文件」。
func TestPlanRestoreDecidesFromTree(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := restoreFixture(t, s, work)

	plans, total, err := s.PlanRestore(work, from, []string{
		"keep.go", "brand-new.js", "gone.txt", "sub/deep/含 空 格.md",
	})
	if err != nil {
		t.Fatal(err)
	}
	if total <= 0 {
		t.Fatalf("restore 总量应当是正数，实际=%d", total)
	}
	m := planByPath(t, plans)
	for path, want := range map[string]RestoreAction{
		"keep.go":           ActionRestore,
		"sub/deep/含 空 格.md": ActionRestore,
		"gone.txt":          ActionRestore, // 本轮删掉的：基准里有 → 恢复，不是删
		"brand-new.js":      ActionDelete,  // 本轮新增的：基准里没有 → 删
	} {
		got, ok := m[path]
		if !ok {
			t.Fatalf("缺这一条处置：%s（实到=%+v）", path, plans)
		}
		if got.Action != want {
			t.Fatalf("%s 期望 %s，实际=%s（原因=%q）", path, want, got.Action, got.Reason)
		}
	}
	if m["keep.go"].Blob == "" || m["keep.go"].Size != 6 {
		t.Fatalf("restore 那一条该带上基准的 blob 与字节数，实际=%+v", m["keep.go"])
	}
}

// TestRestoreWritesBaselineBytes 回退之后盘上内容与基准逐字节相同，含中文与空格路径。
func TestRestoreWritesBaselineBytes(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := restoreFixture(t, s, work)
	if readStr(t, work, "keep.go") == "a\nb\nc\n" {
		t.Fatal("夹具没真的改动工作区，这一格等于什么都没验")
	}

	rep := mustRestore(t, s, work, from, []string{"keep.go", "brand-new.js", "gone.txt", "sub/deep/含 空 格.md"})
	if len(rep.Failed) != 0 {
		t.Fatalf("不该有失败项：%+v", rep.Failed)
	}
	if len(rep.Skipped) != 0 {
		t.Fatalf("不该有跳过项：%+v", rep.Skipped)
	}
	if got := readStr(t, work, "keep.go"); got != "a\nb\nc\n" {
		t.Fatalf("keep.go 没换回基准：%q", got)
	}
	if got := readStr(t, work, "sub/deep/含 空 格.md"); got != "旧内容\n第二行\n" {
		t.Fatalf("中文空格路径没换回基准：%q", got)
	}
	if got := readStr(t, work, "gone.txt"); got != "x\ny\n" {
		t.Fatalf("本轮删掉的文件没重建：%q", got)
	}
	if exists(work, "brand-new.js") {
		t.Fatal("本轮新增的文件没被删掉")
	}
	if len(rep.Restored) != 3 || len(rep.Deleted) != 1 {
		t.Fatalf("账不对：restored=%d deleted=%d（%+v）", len(rep.Restored), len(rep.Deleted), rep)
	}
}

// TestRestoreLeavesUntouchedFilesAlone 范围口径：只动清单里那些，别的一概不碰。
// 用户在本轮之后手改的另一个文件必须原样留着 —— 「仅该任务改过的文件」这条裁定
// 的全部意义就在这格，整树 checkout 会把它一起抹掉。
func TestRestoreLeavesUntouchedFilesAlone(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := restoreFixture(t, s, work)
	write(t, work, "my-own-notes.md", "任务之后我自己写的，不该被动\n")

	mustRestore(t, s, work, from, []string{"keep.go", "brand-new.js", "gone.txt"})

	if got := readStr(t, work, "my-own-notes.md"); got != "任务之后我自己写的，不该被动\n" {
		t.Fatalf("清单外的文件被改动了：%q", got)
	}
	// 基准里根本没有这个文件，也不该被「恢复成不存在」以外的任何处置。
	if !exists(work, "my-own-notes.md") {
		t.Fatal("清单外的文件被删掉了")
	}
}

// TestRestoreCountsAbsentNotFailed 基准里没有、盘上也本来没有：无事可做，但不能算失败。
// 算失败的话，「任务加了 A 文件、用户后来自己删了」这种正常情形会报一片红。
func TestRestoreCountsAbsentNotFailed(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := restoreFixture(t, s, work)
	remove(t, work, "brand-new.js") // 用户自己删了

	rep := mustRestore(t, s, work, from, []string{"brand-new.js"})
	if len(rep.Failed) != 0 {
		t.Fatalf("不该记失败：%+v", rep.Failed)
	}
	if len(rep.Absent) != 1 || rep.Absent[0] != "brand-new.js" {
		t.Fatalf("应记一条 absent，实际=%+v", rep)
	}
}

// TestRestoreRejectsEscapingPaths 形状闸门：越界/绝对/以 - 开头的一律不处置，
// 且工作区之外那个文件必须一个字节都没变。
func TestRestoreRejectsEscapingPaths(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := restoreFixture(t, s, work)

	outside := filepath.Join(filepath.Dir(work), "outside.txt")
	if err := os.WriteFile(outside, []byte("do not touch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 往工作区外种一个真文件，再传一个能指到它的 ../ 路径：只靠「git 输出里不该有这种路径」
	// 是挡不住的（清单是从库里读出来的旧数据）。
	relOutside, err := filepath.Rel(work, outside)
	if err != nil {
		t.Fatal(err)
	}

	plans, _, err := s.PlanRestore(work, from, []string{
		filepath.ToSlash(relOutside), "/etc/passwd", "-c", "../keep.go", "keep.go",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range plans {
		if p.Path == "keep.go" {
			continue
		}
		if p.Action != "" || p.Reason == "" {
			t.Fatalf("坏路径没有被拒掉：%+v", p)
		}
	}
	rep, err := s.Restore(work, plans, strictResolve(work))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Skipped) != 4 {
		t.Fatalf("四条坏路径都该记 skip，实际=%+v", rep.Skipped)
	}
	if b, _ := os.ReadFile(outside); string(b) != "do not touch\n" {
		t.Fatalf("工作区之外的文件被动了：%q", b)
	}
	// ../keep.go 归一之后就是 keep.go：这一条必须照样恢复，而不是被当成越界挡掉。
	if got := readStr(t, work, "keep.go"); got != "a\nb\nc\n" {
		t.Fatalf("../ 前缀那条没恢复（说明归一没生效）：%q", got)
	}
}

// TestRestoreStaysAlignedWhenOnePathIsRefused 中间某条被沙箱拒掉时，后面的响应不能错位。
//
// cat-file --batch 是一条进程顺序吐 N 段响应，跳过某一段却不把它读干净，
// 下一条的正文就会被当成头来解析 —— 从那一格往后整批全部错乱，而且错得很像「内容就是这样的」。
func TestRestoreStaysAlignedWhenOnePathIsRefused(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := restoreFixture(t, s, work)
	paths := []string{"gone.txt", "sub/deep/含 空 格.md", "keep.go"}

	// 只放行第一条与第三条：中间那条被拒，正好落在批次正中。
	resolved := map[string]bool{}
	resolve := func(rel string) (string, error) {
		if rel == "sub/deep/含 空 格.md" {
			return "", errors.New("沙箱拒绝")
		}
		resolved[rel] = true
		p := filepath.Join(work, filepath.FromSlash(rel))
		return filepath.Clean(p), nil
	}
	plans, _, err := s.PlanRestore(work, from, paths)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := s.Restore(work, plans, resolve)
	if err != nil {
		t.Fatalf("中间一条被拒不该让整批失败：%v", err)
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0].Path != "sub/deep/含 空 格.md" {
		t.Fatalf("该只跳过被拒的那一条：%+v", rep.Skipped)
	}
	if got := readStr(t, work, "gone.txt"); got != "x\ny\n" {
		t.Fatalf("被拒之前的那条没写对：%q", got)
	}
	if got := readStr(t, work, "keep.go"); got != "a\nb\nc\n" {
		t.Fatalf("被拒之后的那条错位了（正文串到别的文件里）：%q", got)
	}
	if len(resolved) != 2 {
		t.Fatalf("批次顺序被打乱了：%+v", resolved)
	}
}

// TestPlanRestoreEmptyBaselineIsNotFailure 基准是空树（任务在一个空目录里建出第一批文件）
// 是合法读数：全部判成 delete，而不是报「快照读不出来」。
func TestPlanRestoreEmptyBaselineIsNotFailure(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	empty := mustCapture(t, s, work) // 一个文件都没有
	write(t, work, "a.txt", "1\n")
	write(t, work, "b/c.txt", "2\n")

	plans, total, err := s.PlanRestore(work, empty, []string{"a.txt", "b/c.txt"})
	if err != nil {
		t.Fatalf("空基准不该判成读不出来：%v", err)
	}
	if total != 0 {
		t.Fatalf("全是删除，restore 总量该为 0，实际=%d", total)
	}
	for _, p := range plans {
		if p.Action != ActionDelete {
			t.Fatalf("空基准里的路径都该删，实际=%+v", p)
		}
	}
	rep, err := s.Restore(work, plans, strictResolve(work))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Deleted) != 2 || exists(work, "a.txt") {
		t.Fatalf("没删干净：%+v", rep)
	}
}

// TestPlanRestoreTreeGone 基准 tree 不在库里（影子库被清过 / 换过工作目录 ——
// 影子库按工作区绝对路径哈希分库）必须报 ErrTreeGone，而不是空清单。
//
// 报空清单的表现是「点了回退、什么都没发生、还提示成功」，那是本功能最糟的一种失败。
func TestPlanRestoreTreeGone(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, "a.txt", "1\n")
	mustCapture(t, s, work)

	if _, _, err := s.PlanRestore(work, "0123456789abcdef0123456789abcdef01234567", []string{"a.txt"}); !errors.Is(err, ErrTreeGone) {
		t.Fatalf("坏 tree 应报 ErrTreeGone，实际=%v", err)
	}
	// 空 tree 串同样要走这一支：调用方拿到的是同一句话，而不是「没有要回退的文件」之外的故障。
	if _, _, err := s.PlanRestore(work, "", []string{"a.txt"}); !errors.Is(err, ErrTreeGone) {
		t.Fatalf("空 tree 应报 ErrTreeGone，实际=%v", err)
	}
}

// TestPlanRestoreSizeGate 总量闸门真的接在判据上（而不是只写了个常量）。
func TestPlanRestoreSizeGate(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := restoreFixture(t, s, work)

	old := restoreTotalMaxBytes
	restoreTotalMaxBytes = 1 // 基准里最小的文件也有 2 字节，必然越线
	defer func() { restoreTotalMaxBytes = old }()

	_, total, err := s.PlanRestore(work, from, []string{"keep.go"})
	if err == nil {
		t.Fatal("越线上界时必须报错")
	}
	if !strings.Contains(err.Error(), "超过单次回退上界") {
		t.Fatalf("报错要说清是量级越界，实际=%v", err)
	}
	if total <= 1 {
		t.Fatalf("要把真实量级报出来，实际=%d", total)
	}
}

// TestPlanRestoreDedupesPaths 任务链里同一个文件常被好几轮改过，并集必带重复；
// 重复不并掉的话会写两遍，且账上的数字比实际文件数大。
func TestPlanRestoreDedupesPaths(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := restoreFixture(t, s, work)
	plans, _, err := s.PlanRestore(work, from, []string{"keep.go", "keep.go", "gone.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 2 {
		t.Fatalf("去重后该剩 2 条，实际=%+v", plans)
	}
}

// TestRestoreWithoutGit 本机没有 git 时两条入口都返回 ErrUnavailable（整类功能静默关闭，
// 前端据此不给入口，见 static 契约与 docs/git-management.md）。
func TestRestoreWithoutGit(t *testing.T) {
	t.Setenv("MOWEN_GIT_BIN", "off")
	work, s := newTestSnap(t)
	if s.Available() {
		t.Fatal("MOWEN_GIT_BIN=off 必须显式关闭")
	}
	if _, _, err := s.PlanRestore(work, "whatever", []string{"a.txt"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("PlanRestore 应 ErrUnavailable，实际=%v", err)
	}
	if _, err := s.Restore(work, []RestorePlan{{Path: "a.txt", Action: ActionDelete}}, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Restore 应 ErrUnavailable，实际=%v", err)
	}
}

// TestRestoreLeavesNoTempFiles 临时文件必须收干净：落在用户工作区里的 .mowen-snap-*.tmp
// 会被下一轮快照当成「本轮新增的文件」，把回退的账污染成一次假改动。
func TestRestoreLeavesNoTempFiles(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	from := restoreFixture(t, s, work)
	mustRestore(t, s, work, from, []string{"keep.go", "brand-new.js", "gone.txt"})

	var left []string
	_ = filepath.Walk(work, func(p string, info os.FileInfo, err error) error {
		if err == nil && strings.HasPrefix(info.Name(), ".mowen-snap-") {
			left = append(left, p)
		}
		return nil
	})
	if len(left) != 0 {
		t.Fatalf("残留了临时文件：%v", left)
	}
}

// TestPlanRestoreRefusesLinkAndSubmoduleShapes 基准里是符号链接或子模块时，一条都不许动。
//
// 这两格的代价是反的：按正文写回符号链接会把「一个链接」变成「一个内容等于目标的普通文件」，
// 而把子模块当成「基准里没有」会直接删掉用户的 submodule 目录 —— 两者都会报「回退成功」。
// 判据长在 ls-tree 的 mode 位上，所以要真造出这两种树形才测得到（工作区里写不出来：
// Windows 上普通权限建不了符号链接，子模块更是要真仓库）。拿 update-index --cacheinfo
// 直接往影子索引里塞条目，再 write-tree，是唯一不依赖本机文件系统形状的做法。
func TestPlanRestoreRefusesLinkAndSubmoduleShapes(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, "keep.go", "a\nb\nc\n")
	base := mustCapture(t, s, work)
	gitDir := s.gitDirOf(work)

	meta, err := s.lsTree(gitDir, base)
	if err != nil {
		t.Fatal(err)
	}
	blob := meta["keep.go"].blob
	if !isBlobHash(blob) {
		t.Fatalf("ls-tree 没给出 keep.go 的 blob 哈希（解析器变了？）： %+v", meta)
	}
	// 随便一个 40 位哈希即可：write-tree 不校验 gitlink 指向的对象在不在本库里。
	const gitlinkCommit = "1111111111111111111111111111111111111111"
	out, err := s.run(work, gitDir, lsTreeTimeoutSec, "update-index", "--add",
		"--cacheinfo", "120000,"+blob+",mylink",
		"--cacheinfo", "160000,"+gitlinkCommit+",mymod")
	if err != nil {
		t.Fatalf("update-index 失败：%v%s", err, briefOut(out))
	}
	out, err = s.run(work, gitDir, lsTreeTimeoutSec, "write-tree")
	if err != nil {
		t.Fatalf("write-tree 失败：%v%s", err, briefOut(out))
	}
	tree := strings.TrimSpace(out)

	plans, total, err := s.PlanRestore(work, tree, []string{"mylink", "mymod", "keep.go"})
	if err != nil {
		t.Fatal(err)
	}
	m := planByPath(t, plans)
	if len(m) != 3 {
		t.Fatalf("应恰好 3 条处置，实际=%d", len(m))
	}
	if got := m["mylink"]; got.Action != "" || !strings.Contains(got.Reason, "符号链接") {
		t.Fatalf("符号链接必须跳过并说明原因，实际=%+v", got)
	}
	if got := m["mymod"]; got.Action != "" || !strings.Contains(got.Reason, "子模块") {
		t.Fatalf("子模块引用必须跳过并说明原因，实际=%+v", got)
	}
	if got := m["keep.go"]; got.Action != ActionRestore {
		t.Fatalf("同树里的普通文件不该被牵连，实际=%+v", got)
	}
	if total != m["keep.go"].Size || total <= 0 {
		t.Fatalf("总量应只统计 restore 那一条：%d vs %+v", total, m["keep.go"])
	}
}
