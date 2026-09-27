package instancelock

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestAcquireIsExclusivePerDirectory 钉住锁的粒度：同目录互斥、异目录互不影响。
//
// 反向那一半（异目录必须能同时持有）和正向一样重要：一旦有人把锁改成全局单例，
// 「一个机器上跑两套数据根（正式 + 冒烟）」就再也起不来，而 e2e 套件正是这么跑的。
func TestAcquireIsExclusivePerDirectory(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	a, err := Acquire(dirA)
	if err != nil {
		t.Fatalf("首次加锁失败: %v", err)
	}
	defer a.Release()

	if _, err := Acquire(dirA); !IsBusy(err) {
		t.Fatalf("同目录二次加锁错误=%v，期望 *BusyError", err)
	} else {
		var busy *BusyError
		if !errors.As(err, &busy) {
			t.Fatalf("IsBusy 与 errors.As 判定不一致: %v", err)
		}
		if busy.Holder.Pid != int64(os.Getpid()) {
			t.Fatalf("锁里读到的持有者 pid=%d，期望 %d", busy.Holder.Pid, os.Getpid())
		}
	}

	if b, err := Acquire(dirB); err != nil {
		t.Fatalf("异目录加锁被误拒: %v", err)
	} else {
		b.Release()
	}
}

// TestSetBaseURLVisibleToSecondInstance 钉住「第二个实例该报告哪个地址」这条链路。
//
// 抢锁发生在端口绑定之前，所以地址只能后补；后补的值若没真的落盘，
// 用户第二次双击图标时拿不到「去开 http://127.0.0.1:xxxx」，只会看到一句占用了。
func TestSetBaseURLVisibleToSecondInstance(t *testing.T) {
	dir := t.TempDir()
	l, err := Acquire(dir)
	if err != nil {
		t.Fatalf("加锁失败: %v", err)
	}
	defer l.Release()

	if id := readLockFile(t, dir); id.BaseURL != "" {
		t.Fatalf("刚加完锁就已有服务地址 %q：抢锁在端口绑定之前，此时不该有值", id.BaseURL)
	}
	l.SetBaseURL("http://127.0.0.1:8471")

	_, err = Acquire(dir)
	var busy *BusyError
	if !errors.As(err, &busy) {
		t.Fatalf("二次加锁错误=%v，期望 *BusyError", err)
	}
	if busy.Holder.BaseURL != "http://127.0.0.1:8471" {
		t.Fatalf("第二个实例读到的地址=%q", busy.Holder.BaseURL)
	}
	if !strings.Contains(busy.Error(), "8471") {
		t.Fatalf("错误文案没带服务地址: %s", busy.Error())
	}
}

func readLockFile(t *testing.T, dir string) Identity {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, InfoFileName))
	if err != nil {
		t.Fatalf("读身份文件失败: %v", err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return Identity{} // Release 之后身份就是被抹空的，这是期望状态而不是坏文件
	}
	var id Identity
	if err := json.Unmarshal(raw, &id); err != nil {
		t.Fatalf("身份文件不是合法 JSON %q: %v", raw, err)
	}
	return id
}

// TestReleaseAllowsNextAcquire 钉住正常收尾：Release 之后同目录能立刻再加锁。
func TestReleaseAllowsNextAcquire(t *testing.T) {
	dir := t.TempDir()
	l, err := Acquire(dir)
	if err != nil {
		t.Fatalf("加锁失败: %v", err)
	}
	l.SetBaseURL("http://127.0.0.1:1")
	if err := l.Release(); err != nil {
		t.Fatalf("Release 失败: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatalf("Release 不幂等，第二次失败: %v", err)
	}

	l2, err := Acquire(dir)
	if err != nil {
		t.Fatalf("Release 之后无法再加锁: %v", err)
	}
	defer l2.Release()
}

// TestReleaseClearsIdentity 钉住收尾时抹掉身份。
//
// 不抹的话：A 在 8080 上跑过并退出，B 随后起来还没补写地址，此刻第三次启动会读到
// A 留下的 http://127.0.0.1:8080 并让用户去开它 —— 指向一个已经不存在的实例。
func TestReleaseClearsIdentity(t *testing.T) {
	dir := t.TempDir()
	a, err := Acquire(dir)
	if err != nil {
		t.Fatalf("加锁失败: %v", err)
	}
	a.SetBaseURL("http://127.0.0.1:8080")
	if err := a.Release(); err != nil {
		t.Fatalf("Release 失败: %v", err)
	}
	if id := readLockFile(t, dir); id != (Identity{}) {
		t.Fatalf("Release 之后身份文件仍留旧值: %+v", id)
	}

	b, err := Acquire(dir)
	if err != nil {
		t.Fatalf("再加锁失败: %v", err)
	}
	defer b.Release()
	if _, err := Acquire(dir); !IsBusy(err) {
		t.Fatalf("二次加锁错误=%v，期望 *BusyError", err)
	}
	if id := readLockFile(t, dir); id.Pid != int64(os.Getpid()) || id.BaseURL != "" {
		t.Fatalf("当前持有者身份不对: %+v", id)
	}
}

// TestLockReleasedWhenProcessDies 是本包存在的核心理由：持锁进程被杀之后锁必须由内核收回。
//
// 这条直接判死了「pid 文件 + 看进程在不在」那种实现——它在 kill -9 / 蓝屏 / 断电之后
// 会留下永久残留，桌面版从此再也起不来，而用户唯一能想到的自救手段就是删数据目录。
// 子进程用 os.Exit 硬退（不走 defer），模拟崩溃。
func TestLockReleasedWhenProcessDies(t *testing.T) {
	if os.Getenv("MOWEN_LOCK_CHILD") == "1" {
		dir := os.Getenv("MOWEN_LOCK_DIR")
		l, err := Acquire(dir)
		if err != nil {
			os.Exit(90)
		}
		l.SetBaseURL("http://127.0.0.1:9")
		os.Exit(0) // 没有任何 defer：锁只能靠内核回收
	}

	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=TestLockReleasedWhenProcessDies")
	cmd.Env = append(os.Environ(), "MOWEN_LOCK_CHILD=1", "MOWEN_LOCK_DIR="+filepath.Clean(dir))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("子进程加锁失败: %v\n%s", err, out)
	}

	l, err := Acquire(dir)
	if err != nil {
		t.Fatalf("持锁进程已退出却仍加不上锁（内核没收回 / 实现是 pid 文件）: %v", err)
	}
	l.Release()
}

// TestAcquireCreatesMissingDir 钉住「数据根目录还不存在」这一开机首次运行的形状。
func TestAcquireCreatesMissingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-yet-created")
	l, err := Acquire(dir)
	if err != nil {
		t.Fatalf("目录不存在时加锁失败: %v", err)
	}
	defer l.Release()
	if fi, err := os.Stat(filepath.Join(dir, LockFileName)); err != nil || fi.Size() != 0 {
		t.Fatalf("锁文件应当存在且为空（身份走 instance.info）: err=%v info=%v", err, fi)
	}
	if id := readLockFile(t, dir); id.Pid != int64(os.Getpid()) {
		t.Fatalf("身份文件里的 pid=%d，期望 %d", id.Pid, os.Getpid())
	}
}

// TestAcquireRejectsEmptyDir 钉住空目录不是「随便找个地方加锁」：
// 数据根解析失败时必须报错，而不是悄悄落到进程工作目录去。
func TestAcquireRejectsEmptyDir(t *testing.T) {
	if _, err := Acquire(""); err == nil {
		t.Fatal("空目录加锁竟然成功：数据根解析失败会被掩盖")
	}
}

// TestStartedAtRecorded 钉住身份里带启动时间：两个实例同 pid（容器复用）时仍可分辨。
func TestStartedAtRecorded(t *testing.T) {
	dir := t.TempDir()
	before := time.Now().Add(-time.Second)
	l, err := Acquire(dir)
	if err != nil {
		t.Fatalf("加锁失败: %v", err)
	}
	defer l.Release()
	if l.identity.StartedAt.Before(before) {
		t.Fatalf("身份里的启动时间异常: %v", l.identity.StartedAt)
	}
}
