package filesnap

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// Patch 那一条的用例：同样全部跑真 git。逐行差异这种东西，桩出来的字符串只能证明
// 「我以为 git 长这样」，证明不了前端拿到的那份能对上磁盘上的真实改动。

func TestPatchShowsOnlyThatFilesChanges(t *testing.T) {
	work, s := newTestSnap(t)
	write(t, work, "keep.txt", "keep me\n")
	write(t, work, "a.txt", "a1\na2\na3\n")
	write(t, work, "b.txt", "b1\n")
	from := mustCapture(t, s, work)
	// 一次改两个文件：Patch 只许给被点那一个，否则「点 index.html 看到 game.js 的行」。
	write(t, work, "a.txt", "a1\na2 changed\na3\n")
	write(t, work, "b.txt", "b1\nb2\n")
	to := mustCapture(t, s, work)

	patch, truncated, err := s.Patch(work, from, to, "a.txt")
	if err != nil {
		t.Fatalf("Patch 失败：%v", err)
	}
	if truncated {
		t.Fatal("这么点内容不该判截断")
	}
	if !strings.Contains(patch, "+a2 changed") || !strings.Contains(patch, "-a2\n") {
		t.Fatalf("a.txt 的增删行没出来：%q", patch)
	}
	if strings.Contains(patch, "b2") {
		t.Fatalf("串到了别的文件：%q", patch)
	}
	// 上下文行（未改动的那两行）必须在：只有 +/- 两份列表拼不出「改在哪一段」。
	if !strings.Contains(patch, " a1") || !strings.Contains(patch, " a3") {
		t.Fatalf("上下文行丢了：%q", patch)
	}
	if !strings.Contains(patch, "@@ ") {
		t.Fatalf("没有 hunk 头，前端算不出行号：%q", patch)
	}
}

func TestPatchOfDeletedFileStillShowsItsContent(t *testing.T) {
	work, s := newTestSnap(t)
	write(t, work, "gone.txt", "line one\nline two\n")
	from := mustCapture(t, s, work)
	remove(t, work, "gone.txt")
	to := mustCapture(t, s, work)

	// 这是「整份预览」那条路永远给不出的东西：文件已经不在磁盘上，内容只在 from 那张 tree 里。
	patch, _, err := s.Patch(work, from, to, "gone.txt")
	if err != nil {
		t.Fatalf("Patch 失败：%v", err)
	}
	if !strings.Contains(patch, "-line one") || !strings.Contains(patch, "-line two") {
		t.Fatalf("删除的文件应整份是减行：%q", patch)
	}
	if _, statErr := os.Stat(work + string(os.PathSeparator) + "gone.txt"); statErr == nil {
		t.Fatal("夹具没删掉文件，这条用例就白写了")
	}
}

func TestPatchOfAddedFileIsAllAdditions(t *testing.T) {
	work, s := newTestSnap(t)
	write(t, work, "seed.txt", "seed\n")
	from := mustCapture(t, s, work)
	write(t, work, "new.txt", "n1\nn2\n")
	to := mustCapture(t, s, work)

	patch, _, err := s.Patch(work, from, to, "new.txt")
	if err != nil {
		t.Fatalf("Patch 失败：%v", err)
	}
	if !strings.Contains(patch, "+n1") || !strings.Contains(patch, "+n2") {
		t.Fatalf("新增文件应整份是加行：%q", patch)
	}
}

func TestPatchEmptyForUntouchedFile(t *testing.T) {
	work, s := newTestSnap(t)
	write(t, work, "same.txt", "same\n")
	write(t, work, "other.txt", "o1\n")
	from := mustCapture(t, s, work)
	write(t, work, "other.txt", "o1\no2\n")
	to := mustCapture(t, s, work)

	// 没动的文件：空串、不报错。「空 diff」在这里是真的等于「这一轮它没变」，
	// 与「快照没记下来」是两件事 —— 后者由调用方（handler）用另一句话报出去。
	patch, _, err := s.Patch(work, from, to, "same.txt")
	if err != nil {
		t.Fatalf("Patch 失败：%v", err)
	}
	if patch != "" {
		t.Fatalf("未改动的文件应给空 diff：%q", patch)
	}
}

func TestPatchRejectsEscapingAndOptionLikePaths(t *testing.T) {
	work, s := newTestSnap(t)
	write(t, work, "a.txt", "a\n")
	from := mustCapture(t, s, work)
	write(t, work, "a.txt", "a2\n")
	to := mustCapture(t, s, work)

	for _, bad := range []string{"", ".", "../outside.txt", "/etc/passwd", "-p", "./../x", "a/../../b"} {
		_, _, err := s.Patch(work, from, to, bad)
		if err == nil {
			t.Fatalf("路径 %q 该被拒掉：它要么越出工作区，要么会被 git 当成选项", bad)
		}
		// 只断言「报错了」不够：把 -p 原样交给 git，它也会失败一句「未知选项」。
		// 那句里有 git，且要真的起一次子进程 —— 校验必须落在起进程之前。
		if strings.Contains(err.Error(), "git ") {
			t.Fatalf("路径 %q 是被 git 挡下的（%v），不是被形状校验挡下的", bad, err)
		}
	}
	// 反斜杠写法（Windows）与 ./ 前缀要能正常放行，否则前端每次点都会撞上面的拒绝。
	if _, _, err := s.Patch(work, from, to, "./a.txt"); err != nil {
		t.Fatalf("./ 前缀该被规范化：%v", err)
	}
	if _, _, err := s.Patch(work, from, to, `a.txt`); err != nil {
		t.Fatalf("普通相对路径该放行：%v", err)
	}
}

func TestPatchUnavailableWithoutTrees(t *testing.T) {
	work, s := newTestSnap(t)
	if _, _, err := s.Patch(work, "", "", "a.txt"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("没有 tree 该报 ErrUnavailable，实际=%v", err)
	}
}

func TestPatchTruncatesAtLineBoundary(t *testing.T) {
	work, s := newTestSnap(t)
	var old strings.Builder
	for i := 0; i < 30000; i++ {
		fmt.Fprintf(&old, "old line %d with enough padding to be a real line of code\n", i)
	}
	write(t, work, "big.txt", old.String())
	from := mustCapture(t, s, work)
	var neu strings.Builder
	for i := 0; i < 30000; i++ {
		fmt.Fprintf(&neu, "new line %d with enough padding to be a real line of code\n", i)
	}
	write(t, work, "big.txt", neu.String())
	to := mustCapture(t, s, work)

	patch, truncated, err := s.Patch(work, from, to, "big.txt")
	if err != nil {
		t.Fatalf("Patch 失败：%v", err)
	}
	if !truncated {
		t.Fatal("这么大的 diff 必须判截断，否则一次点击能把浏览器卡住")
	}
	if len(patch) > patchMaxBytes {
		t.Fatalf("截断没生效：%d 字节 > 上界 %d", len(patch), patchMaxBytes)
	}
	// 必须停在整行上：切在半行会让后面每个 @@ 头算出的行号整体错位，那比截断本身难查得多。
	if !strings.HasSuffix(patch, "\n") {
		t.Fatalf("截断切在半行上，结尾=%q", patch[len(patch)-20:])
	}
	if n := strings.Count(patch, "\n"); n < 1000 {
		t.Fatalf("截得太狠，只留了 %d 行", n)
	}
}

func TestPatchKeepsChinesePathLiteral(t *testing.T) {
	work, s := newTestSnap(t)
	write(t, work, "中文/说明.txt", "第一行\n")
	from := mustCapture(t, s, work)
	write(t, work, "中文/说明.txt", "第一行\n第二行\n")
	to := mustCapture(t, s, work)

	patch, _, err := s.Patch(work, from, to, "中文/说明.txt")
	if err != nil {
		t.Fatalf("Patch 失败：%v", err)
	}
	// core.quotePath=false 由 run() 统一带上：没带的话 git 会把中文名转成 "\344\270\255..."，
	// 前端标题栏与 hunk 头就一起变成一串八进制。
	if strings.Contains(patch, "\\34") {
		t.Fatalf("中文路径被 git 转义了：%q", patch)
	}
	if !strings.Contains(patch, "中文/说明.txt") {
		t.Fatalf("hunk 头里没有原样的中文路径：%q", patch)
	}
}

// TestPatchNeverTakesWorktreeLock 钉住「不拿工作区那把锁」这个取舍。
//
// 摘掉这条的后果不是报错，是**点了没反应**：拿锁会让一次单文件比对排在全树
// `git add -A`（上界 addTimeoutSec=60 秒）后面，用户等到的是下一个轮次结束。
// tree-to-tree 的比较只读对象库，不碰索引也不碰工作区，所以不拿锁是安全的。
func TestPatchNeverTakesWorktreeLock(t *testing.T) {
	src, err := os.ReadFile("patch.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	i := strings.Index(body, "func (s *Snapshooter) Patch(")
	if i < 0 {
		t.Fatal("Patch 被改名或删掉了")
	}
	j := strings.Index(body[i:], "\nfunc ")
	if j > 0 {
		body = body[i : i+j]
	} else {
		body = body[i:]
	}
	for _, banned := range []string{"s.lockOf(", "lock.Lock()"} {
		if strings.Contains(body, banned) {
			t.Fatalf("Patch 里不该出现 %s：它会排在一次全树捕获后面", banned)
		}
	}
}
