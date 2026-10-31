package common

// temp_test.go：公共工作目录（<数据根>/work）那一圈的三条判据——
// 回落形状、绑定形状、清扫年龄线，外加「危险根不许当圈」。
// 用例自己把 hubBind 置回（t.Cleanup），否则绑定会把同包其它用例的 TempRoot 改掉。

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// withWorkRoot 把公共工作目录临时绑到 workDir，用例结束还原。
func withWorkRoot(t *testing.T, workDir string) {
	t.Helper()
	hubMu.Lock()
	old := hubBind
	hubBind = workDir
	hubMu.Unlock()
	// 还原必须挂 t.Cleanup 而不是 defer：defer 在**本函数**返回那一刻就跑了，
	// 用例体拿到的 TempRoot 从来就没被绑过（probe 实测：clone 里绑定后立刻读是对的，
	// 出了 helper 就回落到 os.TempDir —— 整个 helper 静默退化成空操作）。
	t.Cleanup(func() {
		hubMu.Lock()
		hubBind = old
		hubMu.Unlock()
	})
}

// TestTempRootFallsBackToSystemTemp 未绑定时 TempRoot 必须逐字等于 os.TempDir()。
// 这条回落是装配不全的单测/独立工具链的活路：把它改成报错或返回空串，
// MkdirTemp 会建到当前目录下，正是这次改动要消灭的散写。
func TestTempRootFallsBackToSystemTemp(t *testing.T) {
	withWorkRoot(t, "")
	if got := TempRoot(); got != os.TempDir() {
		t.Errorf("未绑定时 TempRoot=%q，想要 os.TempDir()=%q", got, os.TempDir())
	}
}

// TestTempRootIsChildOfWorkRoot 绑定了公共工作目录后，暂存根必须是它下面那一棵 temp，
// 而不是数据根自己（这一条钉的是「三棵树同住一圈」的形状：文件工具只认 work 一枚圈，
// 暂存要是落在圈外，模型写进 work/temp 的路径就会与 MkdirTemp 给它的实际路径不是同一处）。
func TestTempRootIsChildOfWorkRoot(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	withWorkRoot(t, work)
	if got, want := TempRoot(), filepath.Join(work, "temp"); got != want {
		t.Errorf("TempRoot=%q，想要=%q", got, want)
	}
}

// TestBindWorkRootPutsThreeTreesInOneCircle 绑定后必须是 <数据根>/work，且它下面的
// temp 与 uploads 真存在（uploads 由绑定建，template 由模板库自己在首次释放出厂件时建）。
func TestBindWorkRootPutsThreeTreesInOneCircle(t *testing.T) {
	withWorkRoot(t, "") // 先清掉别处用例可能留下的绑定，Cleanup 由 helper 统一挂
	root := t.TempDir()
	p, err := BindWorkRoot(root)
	if err != nil {
		t.Fatalf("绑定失败：%v", err)
	}
	want := filepath.Join(root, "work")
	if p != want {
		t.Errorf("绑定结果=%q，想要=%q", p, want)
	}
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		t.Errorf("绑定后目录没真建出来：%v", err)
	}
	if TempRoot() != filepath.Join(want, "temp") {
		t.Errorf("绑定后 TempRoot=%q，想要=%q", TempRoot(), filepath.Join(want, "temp"))
	}
	if UploadsDirOf(root) != filepath.Join(want, "uploads") {
		t.Errorf("UploadsDirOf=%q，想要=%q", UploadsDirOf(root), filepath.Join(want, "uploads"))
	}
	if !Exists(UploadsDirOf(root)) {
		t.Error("绑定没把 uploads 那一棵建出来——上传处理器只会拿到一只不存在的路径")
	}
	// temp 这一棵必须在**这里**就存在：下面那句 MkdirTemp 自己会补建，
	// 把绑定清单里少建一枚的变异体吃得一干二净（实测存活），所以正面判据要走在它前面。
	if !Exists(filepath.Join(p, TempDirName)) {
		t.Error("绑定没把 temp 那一棵建出来——启动清扫与「圈里有哪些目录」的可见形状都缺一片")
	}
	d, err := MkdirTemp("probe-")
	if err != nil {
		t.Fatalf("MkdirTemp 失败：%v", err)
	}
	defer os.RemoveAll(d)
	if !IsWithin(want, d) {
		t.Errorf("一次性目录 %q 没落在公共工作目录 %q 里", d, want)
	}
}

// TestBindWorkRootRejectsBlank 数据根空白不绑、不改变现有回落（拿空串当根会把暂存建到盘符下）。
// 变异 F 的实证：只判「err 非空」杀不掉闸门的消失——空白路径会漏到 EnsureDir，
// 被 mkdir 以「路径不存在」顶回来，错误照样非空。所以两条各钉各的：
//  1. 错误必须是 ErrInvalid（闸门自己的哨兵）；
//  2. 盘上不许被造出名带空格的目录（漏闸那一支的真副作用，在临时 cwd 下量）。
func TestBindWorkRootRejectsBlank(t *testing.T) {
	withWorkRoot(t, "")
	before := TempRoot()
	cwd := t.TempDir()
	startWd, werr := os.Getwd()
	if werr != nil {
		t.Fatal(werr)
	}
	t.Cleanup(func() { _ = os.Chdir(startWd) })
	t.Chdir(cwd)
	if _, err := BindWorkRoot("   "); !errors.Is(err, os.ErrInvalid) {
		t.Errorf("空白数据根得到 err=%v，想要 os.ErrInvalid（闸门哨兵）", err)
	}
	if TempRoot() != before {
		t.Errorf("绑定失败后不该动全局：before=%q after=%q", before, TempRoot())
	}
	ents, _ := os.ReadDir(cwd)
	for _, e := range ents {
		if strings.TrimSpace(e.Name()) == "" {
			t.Errorf("漏闸把空白路径落成了盘上目录 %q——IsBlank 那道闸被绕过了", e.Name())
		}
	}
	// 成功分支也必须回校验绑定态（旧写法只判 err，全局被改而判据看不见）。
	if cerr := os.Chdir(startWd); cerr != nil {
		t.Fatalf("切回原 cwd 失败：%v", cerr)
	}
	root := t.TempDir()
	p, err := BindWorkRoot(root)
	if err != nil {
		t.Fatalf("合法数据根绑定失败：%v", err)
	}
	if TempRoot() != filepath.Join(p, "temp") {
		t.Errorf("绑定成功后 TempRoot=%q，想要=%q", TempRoot(), filepath.Join(p, "temp"))
	}
}

// TestBindWorkRootRejectsForbiddenRoot 命中危险目录判据的那一枚根不许绑成沙箱圈。
//
// 这一圈是**直接交给文件工具的**（ToolContext 的第二条前缀）：绑成盘根就等于把整块盘交出去。
// 判据与员工工作目录同一条（IsForbiddenWorkingDir），这里钉的是「绑定时真的跑了它，而且吃的是数据根自己」。
// 两个形状各挡一类："/" 在 unix 是文件系统根、在 Windows 经 AbsNorm 变成 "X:\" 那种盘符根；
// Windows 目录则专门验「判据必须吃拼接前的那一个」——拼上 work 之后按后缀就认不出来了。
func TestBindWorkRootRejectsForbiddenRoot(t *testing.T) {
	withWorkRoot(t, "")
	before := hubBind
	cases := []string{string(filepath.Separator)}
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		cases = append(cases, sysRoot) // 典型 C:\Windows
	}
	for _, root := range cases {
		if p, err := BindWorkRoot(root); err == nil {
			t.Errorf("危险根绑上了：%q（应当被 IsForbiddenWorkingDir 拦下）", p)
		}
		if hubBind != before {
			t.Errorf("绑定失败后不该动全局：before=%q after=%q", before, hubBind)
		}
	}
}

// TestSweepUnderAgeLine 清扫必须按年龄一刀两断：超龄的文件与目录整棵删掉，
// 未超龄的一根手指都不碰——那是并发第二枚进程正在用的活目录。
func TestSweepUnderAgeLine(t *testing.T) {
	root := t.TempDir()
	staleFile := filepath.Join(root, "old.json")
	if err := os.WriteFile(staleFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	staleDir := filepath.Join(root, "mowen-kernel-123")
	if err := os.MkdirAll(filepath.Join(staleDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(root, "mowen-tplsrc-999")
	if err := os.MkdirAll(fresh, 0o755); err != nil {
		t.Fatal(err)
	}
	young := time.Now()
	old := young.Add(-2 * maxTempSweepAge)
	for _, p := range []string{staleFile, staleDir} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatalf("造旧 %s：%v", p, err)
		}
	}
	n, err := sweepUnder(root, young.Add(-maxTempSweepAge))
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("删掉 %d 条，想要 2（一条旧文件 + 一棵旧目录）", n)
	}
	if Exists(staleFile) || Exists(staleDir) {
		t.Error("超龄残骸还活着")
	}
	if !Exists(fresh) {
		t.Error("未超龄的活目录被删了——并发第二枚进程的暂存会被抽走")
	}
}

// TestSweepTempRootUsesHourLine 走**产品那条整链**（SweepTempRoot → maxTempSweepAge），
// 年龄按一小时这个常量造：2 小时前的该删，30 分钟前的不该。
// TestSweepUnderAgeLine 是自己另造 cutoff 直接调判据本体的——那只钉得住「比较方向」，
// 把常量改成 100 年它照样绿（变异验证的等价体教训），这一条才钉得住常量本尊。
func TestSweepTempRootUsesHourLine(t *testing.T) {
	work := t.TempDir()
	tempDir := filepath.Join(work, "temp")
	if err := os.MkdirAll(filepath.Join(tempDir, "mowen-kernel-old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tempDir, "mowen-tplsrc-new"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	young := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(filepath.Join(tempDir, "mowen-kernel-old"), old, old); err != nil {
		t.Fatalf("造旧：%v", err)
	}
	if err := os.Chtimes(filepath.Join(tempDir, "mowen-tplsrc-new"), young, young); err != nil {
		t.Fatalf("造新：%v", err)
	}
	withWorkRoot(t, work)
	n, err := SweepTempRoot()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("删掉 %d 条，想要 1（只有 2 小时前那棵超线）", n)
	}
	if Exists(filepath.Join(tempDir, "mowen-kernel-old")) {
		t.Error("2 小时前的残骸没删——maxTempSweepAge 被改大的话就是这一条红")
	}
	if !Exists(filepath.Join(tempDir, "mowen-tplsrc-new")) {
		t.Error("30 分钟前的活目录被删了")
	}
}

// TestSweepTempRootMissingDirQuiet 根不存在时清扫必须回 (0, nil)：
// 回错误会让装配里那句「建不出来才 WARN」把一条正常路径念成故障。
func TestSweepTempRootMissingDirQuiet(t *testing.T) {
	withWorkRoot(t, filepath.Join(t.TempDir(), "no-such-work"))
	n, err := SweepTempRoot()
	if err != nil || n != 0 {
		t.Errorf("根不存在得到 (%d,%v)，想要 (0,nil)", n, err)
	}
}

// TestMkdirTempSelfHealsMissingRoot 绑定的那一棵暂存根被人删掉之后，MkdirTemp 必须当场补建并成功。
//
// 这条不是洁癖，是实测回来的：绑定是**进程级那一份**，而夹具的数据根是 t.TempDir（用例一结束
// 整棵就被回收）。旧形状（os.MkdirTemp(TempRoot(), ...) 直调）在这种时刻报
// 「GetFileAttributesEx …\work/temp: The system cannot find the path specified」，
// 症状却长在业务那一侧——一片「把这份文档转成 HTML 失败」，看起来像转格式的错，
// 实际上是暂存根没了。补建那一句的唯一判据就是这一条。
func TestMkdirTempSelfHealsMissingRoot(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	withWorkRoot(t, work)
	// 盘上根本没有 work 这一棵（夹具刚发下来），等价于「绑定之后那棵又被删了」。
	p, err := MkdirTemp("probe")
	if err != nil {
		t.Fatalf("暂存根不在时 MkdirTemp 报死了：%v", err)
	}
	t.Cleanup(func() { os.RemoveAll(p) })
	if !IsWithin(work, p) {
		t.Errorf("补建出来的暂存目录 %q 不在圈内 %q（回落系统临时目录＝散写又长回来一份）", p, work)
	}
}
