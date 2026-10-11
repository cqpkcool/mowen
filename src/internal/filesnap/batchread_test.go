package filesnap

// #93 的行为判据：一条 cat-file --batch 的流「回了个头、之后一个字节都不吐」时，
// 这一族必须①在限内返回、②一个用户文件都不再改、③把那个进程带走。
//
// 为什么这一族必须拿**脚本好的**流来喂（而不是真 git）：真 git 给不出「半条响应之后永久静默」
// 那个形状 —— 它要么把正文吐完，要么整个断掉（那是上面已有的「断流」出口，早被 restore_test.go 覆盖）。
// 而 #93 的病灶恰好是第三种：进程活着、管道也活着、就是不说话。所以这里把消费循环（consumeBatch）
// 单独露出来，让它能吃一根 io.Pipe；生产那条路吃的是 cmd.StdoutPipe 套上 guard 之后的同一份判据。
//
// 刻意**不**在这几格里跑 git：靶子是「什么时候才算读完了」，装没装 git 判的是同一件事
// （与 waitdelay_test.go 同一条口径）。

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// withReadIdle 临时把静默上限调小，用例结束后原样放回（跨用例不串味）。
func withReadIdle(t *testing.T, d time.Duration) {
	t.Helper()
	old := batchReadIdleMax
	batchReadIdleMax = d
	t.Cleanup(func() { batchReadIdleMax = old })
}

// blob40 造一条形状对的哈希（consumeBatch 不看形状，Restore 才看；这里只求响应头读着像真的）。
func blob40(seed byte) string { return strings.Repeat(string(seed), 40) }

func objectLine(sha string, body string) string {
	return sha + " blob " + strconv.Itoa(len(body)) + "\n" + body + "\n"
}

// TestReadGuardTimesOutThenStaysDead 钉 guard 的两条性质：到点回错、且判死是**永久**的。
//
// 第二条比第一条要紧：只判一次的话，调用方后面每读一次都要再等满一个上限 ——
// 一条 300 个文件的批会被「每次都再等一遍」拖成 300 倍，那不是上限是乘法。
func TestReadGuardTimesOutThenStaysDead(t *testing.T) {
	withReadIdle(t, 200*time.Millisecond)
	pr, pw := io.Pipe() // 没人写：这就是那条「进程活着但不说话」的管道
	defer func() { _ = pw.Close() }()

	g := newReadGuard(pr)
	buf := make([]byte, 16)
	started := time.Now()
	n, err := g.Read(buf)
	if !errors.Is(err, errReadStalled) {
		t.Fatalf("静默的管道没被判死，返回 (%d,%v)", n, err)
	}
	if n != 0 {
		t.Errorf("判死那一次仍报告读到 %d 字节：调用方会把没落地的字节当成读到了", n)
	}
	if d := time.Since(started); d > 3*time.Second {
		t.Fatalf("等了 %s 才判死：上限没生效（期望 200ms 量级）", d)
	}

	// 判死之后再来一次：必须**当场**回同一个错，且不再起新的等待。
	again := time.Now()
	if _, err := g.Read(buf); !errors.Is(err, errReadStalled) {
		t.Fatalf("第二次读取没有立刻回判死：%v", err)
	}
	if d := time.Since(again); d > 100*time.Millisecond {
		t.Errorf("第二次读取等了 %s：判死不是永久的，300 条响应会把等待乘起来", d)
	}
}

// TestReadGuardForwardsBytesBeforeTheStall 是反证格：字节在动的时候不许当卡住。
// 少了这一格，「一律立刻判死」的实现能骗过上面那一条。
func TestReadGuardForwardsBytesBeforeTheStall(t *testing.T) {
	withReadIdle(t, 500*time.Millisecond)
	pr, pw := io.Pipe()
	go func() {
		_, _ = io.WriteString(pw, "hello")
		// 吐完五个字就闭嘴：下面第二次读才会撞上限。
	}()
	g := newReadGuard(pr)
	buf := make([]byte, 16)
	n, err := g.Read(buf)
	if err != nil || n != 5 || string(buf[:n]) != "hello" {
		t.Fatalf("正常字节没被递上去：%d,%q,%v", n, string(buf[:n]), err)
	}
	if _, err := g.Read(buf); !errors.Is(err, errReadStalled) {
		t.Errorf("之后再静默没被判死：%v", err)
	}
	_ = pw.Close()
}

// TestConsumeBatchWritesNothingAfterTheStreamGoesQuiet 是这一族的正身：
// 静默**之后**一个用户文件都不许多出来。
//
// 这条性质就是 #93 登记时写下的那句「超时返回会让它在锁外继续 rename」的反面：
// 落盘与 rename 全留在调用方这一条协程上，被放弃的只有取字节那一段，所以放弃之后
// 结构上不可能再有人改名。这里量的就是「结构上不可能」那句实话。
func TestConsumeBatchWritesNothingAfterTheStreamGoesQuiet(t *testing.T) {
	withReadIdle(t, 250*time.Millisecond)
	work := t.TempDir()

	const first, second = "a.txt", "sub/b.txt"
	hashA, hashB := blob40('a'), blob40('b')

	pr, pw := io.Pipe()
	go func() {
		_, _ = io.WriteString(pw, objectLine(hashA, "AAA"))
		// 第二条：只给头，正文一个字节都不吐 —— 真 git 卡住时就是这个形状。
		_, _ = io.WriteString(pw, hashB+" blob 9\n")
	}()
	defer func() { _ = pw.Close() }()

	br := bufio.NewReader(newReadGuard(pr))
	rep := RestoreReport{Failed: map[string]string{}}
	plans := []RestorePlan{
		{Path: first, Action: ActionRestore, Blob: hashA, Size: 3},
		{Path: second, Action: ActionRestore, Blob: hashB, Size: 9},
	}
	err := consumeBatch(br, plans, strictResolve(work), &rep)
	if !errors.Is(err, errReadStalled) {
		t.Fatalf("静默没让整批作废，返回：%v", err)
	}
	if len(rep.Restored) != 1 || rep.Restored[0] != first {
		t.Errorf("Restored = %v，期望只有 %s", rep.Restored, first)
	}
	if _, e := os.Stat(filepath.Join(work, filepath.FromSlash(first))); e != nil {
		t.Errorf("静默之前那条应当已经写完：%v", e)
	} else if data, e := os.ReadFile(filepath.Join(work, filepath.FromSlash(first))); e != nil || string(data) != "AAA" {
		t.Errorf("第一个文件内容不对：%q,%v", data, e)
	}
	// 静默那一条：文件没建出来，临时文件也没留下（判死之后不许有半个文件落在盘上）。
	if _, e := os.Stat(filepath.Join(work, "sub", "b.txt")); e == nil {
		t.Error("读侧已经判死，第二个文件却还是被 rename 出来了 —— 那正是登记里写的那条坏法")
	}
	ents, e := os.ReadDir(filepath.Join(work, "sub"))
	if e == nil {
		for _, en := range ents {
			if strings.Contains(en.Name(), ".mowen-snap") {
				t.Errorf("判死之后留下了半个临时文件：%s", en.Name())
			}
		}
	}
	// 判死之后剩下的那一条不许记成 Failed（用户会看到「回退坏了 300 个文件」）。
	if _, bad := rep.Failed[second]; bad {
		t.Errorf("整批作废的一种静默被记成了单文件失败：%v", rep.Failed)
	}
}

// TestFinishReportsTheStallFoundByTheFinalDrain 收口那一句自己的静默也算数：
// 正文一条条都写完了，但管道迟迟不关（git 吐完就退、它拉起的东西还握着写端）。
//
// 为什么单列一格：这一种的 err 传进来是 **nil** —— 判死只出现在 finishBatch 里那一句
// io.Copy 的返回值上。把那一句的错误丢掉（`_, _ =`）的话，上面几格全绿，而这一格红：
// 调用方手里那句人话会退化成「git cat-file 失败」，甚至干脆等满 WaitDelay 报成功。
func TestFinishReportsTheStallFoundByTheFinalDrain(t *testing.T) {
	withReadIdle(t, 300*time.Millisecond)
	withDrainWait(t, time.Second)

	cmd := exec.Command(os.Args[0], helperArgs()...)
	cmd.Env = append(os.Environ(), waitDelayHelperEnv+"=sleeper")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("接管道失败：%v", err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("拉起占着管道的进程失败：%v", err)
	}
	br := bufio.NewReader(newReadGuard(stdout))

	at := time.Now()
	got := finishBatch(br, cmd, &stderr, false, nil) // err 是干净的 nil：卡住的那一句在收口里
	elapsed := time.Since(at)

	if got == nil || !strings.Contains(got.Error(), "到点没回话") {
		t.Errorf("收口那一句读侧判死没被认出来（返回 %v）：那份正文可能缺一整段，却被当成读完了", got)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("等了 %s 才收口：判死之后没把进程带走，调用方还吊在一个睡 8 秒的进程上", elapsed)
	}
}

// TestFinishBatchKillsTheProcessWhenTheReadStalled 钉「到点没回话」那一句之后进程真的被带走。
//
// 靶子是那个孙子自己会睡满 8 秒：不 Kill 的话 cmd.Wait() 就等满它，量到的耗时即判据。
// 这里用测试二进制自己当「起得来、但不说话、并且很久不退」的那条进程 —— 与用不用 git 无关。
func TestFinishBatchKillsTheProcessWhenTheReadStalled(t *testing.T) {
	withReadIdle(t, 300*time.Millisecond)
	withDrainWait(t, time.Second)

	cmd := exec.Command(os.Args[0], helperArgs()...)
	cmd.Env = append(os.Environ(), waitDelayHelperEnv+"=sleeper")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("接管道失败：%v", err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("拉起占着管道的进程失败：%v", err)
	}
	br := bufio.NewReader(newReadGuard(stdout))

	// 先让这一条读取判死（那条进程一个字都不会吐）。
	buf := make([]byte, 8)
	if _, err := br.Read(buf); !errors.Is(err, errReadStalled) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("读侧没判死：%v", err)
	}

	at := time.Now()
	got := finishBatch(br, cmd, &stderr, false, errReadStalled)
	elapsed := time.Since(at)

	if got == nil || !strings.Contains(got.Error(), "到点没回话") {
		t.Errorf("没有落成那句人话：%v", got)
	}
	if !errors.Is(got, ErrUnavailable) {
		t.Errorf("那句超时没包在 ErrUnavailable 里：%v", got)
	}
	// 那个进程自己会睡 8 秒；等到它退再返回的话就是「上限有了但人还吊在那里」。
	if elapsed > 5*time.Second {
		t.Fatalf("等了 %s 才收口：Kill 没生效，调用方仍握着工作区锁等一个睡 8 秒的进程", elapsed)
	}
}
