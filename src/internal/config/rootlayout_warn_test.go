package config

// rootlayout_warn_test.go：启动时那条「数据根里有未登记的一级条目」的 WARN 文案。
//
// 这里验的是**接线与次序**，名单本身的判据在 common/rootlayout_fence_test.go。
// 次序是承重的：清单核对必须排在 migrateIntoWork 之后——老根第一层正躺着
// temp/template/uploads 这三枚（它们只该登记在 work 圈的二级形状里），
// 先报就每轮启动刷一条假红，把真残留埋掉。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mkRootWithDebris 造一枚「刚跑过几轮探针」的数据根：三棵旧形状 + 两枚垃圾。
//
// 垃圾刻意一枚是目录（bindprobe）、一枚是普通文件（wt1.json）：清单判的是名字，
// 但「只有目录会被漏报」这种形状漂移只在两型都在场时才现形。
func mkRootWithDebris(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{tempOld, templateOld, uploadsOld, "bindprobe"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"worker.db", "config.properties", "wt1.json"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// 旧形状那三棵在本文件里的别名。写死字面量而不是引用 common 的常量：
// 本文件要钉的就是「搬迁前它们还躺在第一层」这个盘上事实，跟着常量走就成了同义反复。
const (
	tempOld     = "temp"
	templateOld = "template"
	uploadsOld  = "uploads"
)

// TestUnregisteredRootWarningOrder 搬迁前报四枚（三棵旧形状 + bindprobe + wt1.json），
// 搬迁后只剩两枚垃圾——这条次序判据就是「WARN 为什么必须排在 migrateIntoWork 之后」。
func TestUnregisteredRootWarningOrder(t *testing.T) {
	root := mkRootWithDebris(t)
	before := unregisteredRootWarning(root)
	for _, need := range []string{tempOld, templateOld, uploadsOld, "bindprobe", "wt1.json"} {
		if !strings.Contains(before, need) {
			t.Errorf("搬迁前的文案没点名 %q：%s", need, before)
		}
	}
	if _, err := migrateIntoWork(root); err != nil {
		t.Fatalf("搬迁失败：%v", err)
	}
	after := unregisteredRootWarning(root)
	for _, need := range []string{"bindprobe", "wt1.json"} {
		if !strings.Contains(after, need) {
			t.Errorf("搬迁后的文案没点名残留 %q：%s", after, need)
		}
	}
	for _, gone := range []string{tempOld, templateOld, uploadsOld} {
		if strings.Contains(after, gone) {
			t.Errorf("已经搬进 work 的 %q 还在被报成未登记：%s", gone, after)
		}
	}
	// 搬完的三棵必须真在 work 圈里（否则上面那条「不再报它」是因为它消失了，而不是因为搬对了）。
	for _, name := range []string{tempOld, templateOld, uploadsOld} {
		if st, err := os.Stat(filepath.Join(root, "work", name)); err != nil || !st.IsDir() {
			t.Errorf("work/%s 没搬出来：%v", name, err)
		}
	}
}

// TestUnregisteredRootWarningIsSilentWhenClean 干净根（今天的出厂形状）不出声。
//
// 少这一格，「逢报必响」的变异体（把 UnregisteredWarning 的 len==0 反过来写）不会被抓到：
// 上一格只验了脏根有文案，没验干净根**不该有**。
func TestUnregisteredRootWarningIsSilentWhenClean(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"work", "mcp", "skills", "workspace", "log", "shadow", "models", "qdrant", "onnxruntime", "chrome-headless-shell-win64", "tray-profile-main", "kb-refine"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"worker.db", "config.properties", "instance.lock", "instance.info", "desktop-window.json"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if msg := unregisteredRootWarning(root); msg != "" {
		t.Errorf("干净根被报了未登记条目：%s", msg)
	}
}

// TestUnregisteredRootWarningRefusesToClean 文案里不许出现删除建议。
//
// 这条清单的授权只有「看见」，没有「打扫」：数据根是 gitignore 的运行期目录，
// 谁把自己项目的产物指到这儿来都可能，自动删＝用户数据丢失。
func TestUnregisteredRootWarningRefusesToClean(t *testing.T) {
	msg := unregisteredRootWarning(mkRootWithDebris(t))
	if msg == "" {
		t.Fatal("脏根没生成文案，下面那几条禁词就无从判起")
	}
	for _, ban := range []string{"删除", "清理", "RemoveAll", "rm "} {
		if strings.Contains(msg, ban) {
			t.Errorf("文案里出现了 %q（只报告、不打扫）：%s", ban, msg)
		}
	}
}

// TestUnregisteredRootWarningBlankAndUnreadable 空白根与读不出的根都回空串，不报错、不刷假红。
func TestUnregisteredRootWarningBlankAndUnreadable(t *testing.T) {
	if msg := unregisteredRootWarning("   "); msg != "" {
		t.Errorf("空白根生成了文案：%s", msg)
	}
	if msg := unregisteredRootWarning(""); msg != "" {
		t.Errorf("空串根生成了文案：%s", msg)
	}
	// 根不存在＝数据整条链路已经坏了，那条由启动路径自己报；这里必须闭嘴，别把根因盖掉。
	if msg := unregisteredRootWarning(filepath.Join(t.TempDir(), "还没建出来的根")); msg != "" {
		t.Errorf("读不出的根生成了文案：%s", msg)
	}
}

// TestWarnIsWiredAfterMigration 装配里这条次序是**源码级**判据：核对必须排在搬迁之后。
//
// 为什么不用行为测试钉它：上面那格已经证明「先报会多报三枚」，但产品码里若有人把两行
// 调换次序（或整行删掉），盘上没有任何东西会红——搬迁把三棵搬走后，先报后报的差值看不见。
// 所以这里直接读 aimgmt.go 的源码，比对两个调用的位置，并要求中间那句 log.Warn 在同一段里。
func TestWarnIsWiredAfterMigration(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("aimgmt.go"))
	if err != nil {
		t.Fatalf("读不出装配文件：%v", err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	mig := strings.Index(src, "migrateIntoWork(c.rootDir)")
	warn := strings.Index(src, "unregisteredRootWarning(c.rootDir)")
	bind := strings.Index(src, "common.BindWorkRoot(c.rootDir)")
	if mig < 0 || warn < 0 {
		t.Fatalf("装配里少了其中一条调用（搬迁=%d，清单核对=%d）", mig, warn)
	}
	if warn > bind {
		t.Errorf("清单核对排到了绑定之后（%d > %d）：绑定不是搬迁，不会把旧树挪进圈内", warn, bind)
	}
	if mig > warn {
		t.Errorf("清单核对排在搬迁之前（%d < %d）：老根第一层还躺着 temp/template/uploads，每轮启动都会刷三条假红", mig, warn)
	}
	if hits := strings.Count(src, "unregisteredRootWarning(c.rootDir)"); hits != 1 {
		t.Errorf("装配里出现 %d 次清单核对，想要 1 次", hits)
	}
}
