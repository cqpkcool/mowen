package filesnap

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 这一组钉的是「三种捕获各自的取锁方式与超时」——它们是本轮消除卡顿的全部依据：
// 轮询侧排队 = 进度数字一动不动；开工侧给 60s = 点发送之后一分钟没反应。
// 三种都会编译、都会让既有那批「diff 算得对不对」的用例继续绿，所以只能单独钉。

// TestTryCaptureNeverQueues 影子锁被别人占着时，TryCapture 必须当场报忙，不排队。
//
// 判据是「等不到的那一边」：调用在锁还握着的时候就得返回。所以这里把锁握在测试手里，
// 把调用丢进协程，只给一次协程调度的余量 —— 真排了队就是 60s 的 git add 上限走一遍，
// 那条 select 分支必然先红。
func TestTryCaptureNeverQueues(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	lock := s.lockOf(work)
	lock.Lock()
	defer lock.Unlock()

	type res struct {
		err error
		d   time.Duration
	}
	ch := make(chan res, 1)
	go func() {
		t0 := time.Now()
		_, e := s.TryCapture(work)
		ch <- res{e, time.Since(t0)}
	}()
	select {
	case r := <-ch:
		if !errors.Is(r.err, ErrBusy) {
			t.Fatalf("撞锁该报 ErrBusy（调用方据此回旧值），实际 %v", r.err)
		}
		if r.d > 2*time.Second {
			t.Fatalf("报了忙但等了 %v：这就是排队，只是排队完失败了", r.d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("TryCapture 在锁被占用时排起了队 —— 4 秒一次的轮询会等一次全树 git add -A")
	}

	// 报忙是在建影子目录之前返回的：忙一次就在磁盘上留一个空壳，跑一万次轮询留一万次写。
	if _, err := os.Stat(s.gitDirOf(work)); err == nil {
		t.Fatal("撞锁的这次捕获仍然建了影子库目录")
	}
	// 失败的这一次没把测试握着的锁解掉：解掉了，下一次 Unlock 就是「解一把没上的锁」。
}

// TestCaptureWaitsForTheWorktreeLock Capture（block=true）必须真的排队等锁。
//
// 这条与上一条是一对：一个钉「轮询不许等」，一个钉「该等的必须等」——两个并发轮次同时
// git add 会互踩同一个索引文件，那已经不是慢，是数错。
func TestCaptureWaitsForTheWorktreeLock(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, "a.txt", "1\n2\n3\n")
	lock := s.lockOf(work)
	lock.Lock()

	done := make(chan error, 1)
	go func() {
		_, err := s.Capture(work)
		done <- err
	}()
	// 300ms 是「它有没有可能已经完成」的判据上限，不是「它至少要跑多久」：
	// 握锁方是测试自己，所以只要它守锁，这 300ms 里必然拿不到结果 —— 慢机器只会多等，不会假红。
	select {
	case err := <-done:
		lock.Unlock()
		t.Fatalf("锁还握着，Capture 就返回了（err=%v）：它没走 lock.Lock()", err)
	case <-time.After(300 * time.Millisecond):
	}
	lock.Unlock()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("等到锁之后捕获失败：%v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("释放锁之后 Capture 仍没醒")
	}
}

// TestCaptureSweepsStaleIndexLock 上一次捕获被打断后，这个工作区必须还能继续统计。
//
// 触发条件是真实存在的：exec 带超时 ⇒ 超时就是把 git add 杀掉，而 git 会留下
// 一具 0 字节的 index.lock。不扫掉的话，之后每一条 git 都是
// `Unable to create index.lock: File exists`（实测），这个工作区的改动芯片就**永久**没了 ——
// 静默、不可自愈，而且开工那张的短超时正好让这条路径从罕见变成常态。
func TestCaptureSweepsStaleIndexLock(t *testing.T) {
	work, s := newTestSnap(t)
	if !s.Available() {
		t.Skip("本机无 git")
	}
	write(t, work, "a.txt", "1\n")
	from, err := s.Capture(work)
	if err != nil {
		t.Fatal(err)
	}

	gitDir := s.gitDirOf(work)
	lock := filepath.Join(gitDir, "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	write(t, work, "b.txt", "2\n3\n")
	to, err := s.Capture(work)
	if err != nil {
		t.Fatalf("影子里躺着一具 index.lock 之后整条功能永久失败：%v", err)
	}
	cs, err := s.Diff(work, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Path != "b.txt" || cs[0].Additions != 2 {
		t.Fatalf("恢复之后的 diff 不对： %+v", cs)
	}
	// 残骸是真的被删掉了，不是「git 自己绕过去」——留着的话下一轮还得再赌一次。
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatal("index.lock 还躺在那里")
	}
}

// funcBodyOf 取出某个方法/函数的源码片段，用于钉「它把哪个常量传给了 capture」。
// 找的是签名行，不是调用行 —— 只看 Contains 会连注释里那句一起命中。
//
// 整段先归一行尾：本仓库工作树可能是 CRLF（autocrlf），裸 "\n}\n" 在 CRLF 文件里永远
// 找不到封口，而即便找到，正文里的 \r 也会让下游按 LF 书写的 Contains 假红
// （同 dao/memory 两处围栏的口径）。
func funcBodyOf(t *testing.T, src, sig string) string {
	t.Helper()
	src = strings.ReplaceAll(src, "\r\n", "\n")
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("源码里找不到 %q：本围栏的定位需要更新", sig)
	}
	rest := src[i:]
	j := strings.Index(rest, "\n}\n")
	if j < 0 {
		t.Fatalf("%s 的函数体没封口", sig)
	}
	return rest[:j]
}

// TestCaptureEntriesPassTheirOwnDeadlines 三个入口各自传的超时/取锁方式。
//
// 为什么不能只靠常量比较：CaptureForRoundStart 写成 `return s.Capture(worktree)` 就同时
// 丢掉了短超时和「这是开工那张」的身份，而两个常量仍然各有人用、仍然满足
// openAddTimeoutSec < addTimeoutSec —— 数字关系绿，行为已经反了。
func TestCaptureEntriesPassTheirOwnDeadlines(t *testing.T) {
	b, err := os.ReadFile("filesnap.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	cases := []struct {
		sig    string
		want   []string
		notWnt []string
	}{
		// 开工：短超时、可以排队（它必须有基线）
		{"func (s *Snapshooter) CaptureForRoundStart(", []string{"openAddTimeoutSec", "true"}, []string{"s.Capture("}},
		// 收尾：完整超时、可以排队
		{"func (s *Snapshooter) Capture(", []string{"addTimeoutSec", "true"}, nil},
		// 轮询：完整超时、不排队
		{"func (s *Snapshooter) TryCapture(", []string{"false"}, []string{"true"}},
	}
	for _, tc := range cases {
		body := funcBodyOf(t, src, tc.sig)
		for _, w := range tc.want {
			if !strings.Contains(body, w) {
				t.Fatalf("%s 的实现里没有 %s（它不该由别的入口代跑）：\n%s", tc.sig, w, body)
			}
		}
		for _, n := range tc.notWnt {
			if strings.Contains(body, n) {
				t.Fatalf("%s 不该出现 %s：\n%s", tc.sig, n, body)
			}
		}
	}
	if !(openAddTimeoutSec > 0 && openAddTimeoutSec < addTimeoutSec) {
		t.Fatalf("开工那张的超时必须明显短于通用值（%d vs %d）", openAddTimeoutSec, addTimeoutSec)
	}
}
