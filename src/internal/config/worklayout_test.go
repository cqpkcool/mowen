package config

// worklayout_test.go：公共工作目录那一圈的四条判据 —— 旧树搬得动、搬不动时不合并、
// accessor 都落在圈内，以及装配里「先搬再绑」那个次序。
//
// 次序那条是整批改动里唯一会**静默丢用户数据**的一格：绑定会预建 work/uploads 这只空目录，
// 而 Windows 的 os.Rename 对「目标目录已存在」一律失败（哪怕目标是空的）。
// 先绑定再搬迁，用户上传过的附件就永远留在旧位置 —— 编译、测试、日志三处都不说话。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
)

// mkdirFile 在 p 下建一枚文件（含父目录），返回文件绝对路径。
func mkdirFile(t *testing.T, p, name, body string) string {
	t.Helper()
	full := filepath.Join(p, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

// TestMigrateIntoWorkMovesThreeTrees 三棵旧树整棵进圈，旧位置不再存在，内容逐字跟着走。
func TestMigrateIntoWorkMovesThreeTrees(t *testing.T) {
	root := t.TempDir()
	tpl := mkdirFile(t, filepath.Join(root, "template"), filepath.Join("内置", "swiss.html"), "<h1>t</h1>")
	up := mkdirFile(t, filepath.Join(root, "uploads"), "up_1.pdf", "pdf")
	tmp := mkdirFile(t, filepath.Join(root, "temp"), "scratch.txt", "x")

	moved, err := migrateIntoWork(root)
	if err != nil {
		t.Fatalf("搬迁失败：%v", err)
	}
	if strings.Join(moved, ",") != "temp,template,uploads" {
		t.Errorf("搬动清单=%v，想要 temp、template、uploads 三棵都进", moved)
	}
	for _, pair := range [][2]string{{tpl, filepath.Join(root, "work", "template", "内置", "swiss.html")},
		{up, filepath.Join(root, "work", "uploads", "up_1.pdf")},
		{tmp, filepath.Join(root, "work", "temp", "scratch.txt")}} {
		if _, err := os.Stat(pair[0]); !os.IsNotExist(err) {
			t.Errorf("旧位置还留着：%s", pair[0])
		}
		b, err := os.ReadFile(pair[1])
		if err != nil {
			t.Errorf("新位置读不到 %s：%v", pair[1], err)
			continue
		}
		if len(b) == 0 {
			t.Errorf("新位置 %s 是空文件", pair[1])
		}
	}
}

// TestMigrateIntoWorkIsIdempotent 第二轮启动（旧位置已空）必须什么都不做且不报错。
func TestMigrateIntoWorkIsIdempotent(t *testing.T) {
	root := t.TempDir()
	keep := mkdirFile(t, filepath.Join(root, "work", "uploads"), "up_1.pdf", "pdf")
	if _, err := os.Stat(filepath.Join(root, "uploads")); !os.IsNotExist(err) {
		t.Fatalf("夹具不该预建旧位置：%v", err)
	}
	moved, err := migrateIntoWork(root)
	if err != nil {
		t.Fatalf("第二轮搬迁报错：%v", err)
	}
	if len(moved) != 0 {
		t.Errorf("第二轮搬了 %v，想要什么都不搬", moved)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("圈内已有的附件被碰过：%v", err)
	}
}

// TestMigrateIntoWorkNeverMergesIntoExistingTarget 目标已在＝上一轮搬过或第二枚进程抢先搬完，
// 此时旧位置有真东西就必须原样留着：宁可这一轮看不见，也不能把别人手里正用的文件抽走。
func TestMigrateIntoWorkNeverMergesIntoExistingTarget(t *testing.T) {
	root := t.TempDir()
	inCircle := mkdirFile(t, filepath.Join(root, "work", "uploads"), "new.pdf", "new")
	legacy := mkdirFile(t, filepath.Join(root, "uploads"), "old.pdf", "old")

	if _, err := migrateIntoWork(root); err != nil {
		t.Fatalf("搬迁失败：%v", err)
	}
	for _, p := range []string{inCircle, legacy} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("这份不该被动：%s（%v）", p, err)
		}
	}
}

// TestMigrateIntoWorkDropsEmptyLegacyShell 旧位置只是枚空壳（上一轮搬完留下的残骸）时顺手收掉，
// 免得数据根下永久留一棵看得到、点进去却什么都没有的目录。
func TestMigrateIntoWorkDropsEmptyLegacyShell(t *testing.T) {
	root := t.TempDir()
	mkdirFile(t, filepath.Join(root, "work", "uploads"), "new.pdf", "new")
	shell := filepath.Join(root, "uploads")
	if err := os.MkdirAll(shell, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := migrateIntoWork(root); err != nil {
		t.Fatalf("搬迁失败：%v", err)
	}
	if _, err := os.Stat(shell); !os.IsNotExist(err) {
		t.Errorf("空壳旧目录没收掉：%s", shell)
	}
}

// TestPlanMoveIntoWorkRefusesPathsThatAreNotTrees 判据本体的四种「不该动」：
// 空白入参、源不在盘上、同名普通文件、源已经在圈内（装配把 work 自己当成了数据根）。
//
// 圈内那一条的夹具**必须是一棵树**：上一版这里写的是 mkdirFile(t, work, "template", ...)，
// 那句在 <work>/template 落的是普通文件（mkdirFile 的 name 含扩展名就是文件），
// 于是它先被「不是目录」那一道闸拦下，「已在圈内」那一道闸整格空转——
// 把圈内那道闸删掉的变异体实测存活（fail=0 pass=1）。名字里的「圈内的树」当时也没骗过任何人。
func TestPlanMoveIntoWorkRefusesPathsThatAreNotTrees(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	mkdirFile(t, root, "uploads", "不是目录") // 同名普通文件
	inCircle := mkdirFile(t, filepath.Join(work, "template"), "旧的一份.txt", "x")
	if !dirOf(t, filepath.Dir(inCircle)) {
		t.Fatalf("夹具没铺开：想要 <work>/template 是一棵树（拿它测「已在圈内」那条闸）")
	}

	if _, _, skip, _ := planMoveIntoWork("", work, "temp"); !skip {
		t.Error("空白数据根应当 skip")
	}
	if _, _, skip, _ := planMoveIntoWork(root, work, "temp"); !skip {
		t.Error("源不在盘上应当 skip（没东西可搬不是失败）")
	}
	if _, _, skip, _ := planMoveIntoWork(root, work, "uploads"); !skip {
		t.Error("同名普通文件应当 skip，绝不能被当成一棵树搬走")
	}
	if _, _, skip, _ := planMoveIntoWork(work, work, "template"); !skip {
		t.Error("源已在圈内应当 skip：搬它会得到「把目录塞进自己」")
	}
}

// dirOf 这一枚路径此刻是不是目录（夹具自证用：不是就当场 Fatalf，别让空转的格子冒充抓到）。
func dirOf(t *testing.T, p string) bool {
	t.Helper()
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// TestAccessorsAllInsideWorkCircle 附件 accessor 必须落在圈内；库文件与员工工作区必须在圈外。
//
// 圈外那两条是这次改动唯一「放大合法域」的边界：work 圈是直接交给文件工具的前缀，
// worker.db 一旦落进圈里，模型一只 write_file 就能把库写成半截。
func TestAccessorsAllInsideWorkCircle(t *testing.T) {
	root := t.TempDir()
	cfg := Create(root)
	work := filepath.Join(root, "work")
	if got := cfg.WorkDir(); got != work {
		t.Errorf("WorkDir=%q，想要=%q", got, work)
	}
	if got := cfg.UploadsDir(); got != filepath.Join(work, "uploads") {
		t.Errorf("UploadsDir=%q，想要=%q", got, filepath.Join(work, "uploads"))
	}
	for _, p := range []string{cfg.DBPath(), cfg.Workspace(), filepath.Join(root, "config.properties")} {
		if common.IsWithin(work, p) {
			t.Errorf("%q 竟然落在 work 圈内（沙箱第二圈绝不能含它）", p)
		}
	}
}

// TestFenceAssemblyMigratesBeforeBinding 装配里的次序围栏：先搬旧树、后绑圈。
//
// 这条围栏是这一批改动里唯一能抓住「顺序写反」的自动化：产品码在同一个函数里，
// 顺序反了编译照过、单测跑的是各自的本体（migrate / bind 都被单独测过）、日志那句 WARN 也不红。
// 真机上的后果是用户上传过的附件永久留在旧位置 —— 所以只能这样钉。
func TestFenceAssemblyMigratesBeforeBinding(t *testing.T) {
	b, err := os.ReadFile("aimgmt.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	mig := strings.Index(src, "migrateIntoWork(c.rootDir)")
	bind := strings.Index(src, "common.BindWorkRoot(c.rootDir)")
	if mig < 0 || bind < 0 {
		t.Fatalf("装配里找不到这两句（改名要先改本围栏）：migrate=%d bind=%d", mig, bind)
	}
	if mig > bind {
		t.Error("装配顺序写反了：绑定会预建 work/uploads 空目录，Windows 的 os.Rename 对已存在的目标一律失败，旧附件将永远留在旧位置")
	}
}

// TestSecondConfigRebindsWorkRoot 同进程里第二份配置必须把中枢**重绑**到自己的根上。
//
// 这条钉的是「装配里不许再用进程级 sync.Once」：绑定是全局那一份，Once 让第二份配置
// 带着第一份的死根走 —— 第一份的 t.TempDir 一被回收，`work/temp` 就不存在了，
// 实测症状是一片「把这份文档转成 HTML 失败：建临时目录失败：GetFileAttributesEx …\work/temp:
// The system cannot find the path specified」，看起来像转格式的错，其实是绑定陈旧。
func TestSecondConfigRebindsWorkRoot(t *testing.T) {
	first := Create(t.TempDir())
	second := Create(t.TempDir())
	if got, want := common.WorkRoot(), second.WorkDir(); got != want {
		t.Errorf("中枢仍绑在上一份配置的根上：%q，想要 %q（Once 又长回来了）", got, want)
	}
	// 第一份的根当作已被夹具回收：拿它的 WorkDir 建暂存目录必须照样成功（MkdirTemp 自己补建），
	// 但更根本的是它绝不能再是全局那一枚绑定。
	if common.WorkRoot() == first.WorkDir() {
		t.Error("全局绑定停在第一份配置上")
	}
}
