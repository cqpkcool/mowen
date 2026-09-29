package config

import (
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 「配置加载完了」那一句在数据根建不出来时不许说「就绪」。
//
// 这一族的日志实测在仓库外：scratch/wailsdep/drive52.py 的 B/C/D 三组都会打出一串
// 「创建目录失败」，紧跟着中间那一句。旧写法是无条件 Info("配置就绪")，于是三句话里
// 唯一在报进度的那句是假话。日志走全局异步通道、在测试里抓不到，所以判据放在纯函数上。

func TestReadyLineNeverClaimsReadyWithoutARoot(t *testing.T) {
	level, msg := readyLine("D:/data/.mowen", nil)
	if level != "info" || !strings.Contains(msg, "配置就绪") || !strings.Contains(msg, "D:/data/.mowen") {
		t.Errorf("数据根能用时那一句该是就绪：%q / %s", msg, level)
	}

	// 造一条真实的「数据根建不出来」的错误：把一个普通文件当作中间目录来 mkdir。
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("这是一个文件，不是目录\n"), 0o644); err != nil {
		t.Fatalf("铺挡路文件失败：%v", err)
	}
	rootErr := os.MkdirAll(filepath.Join(blocker, "root"), 0o755)
	if rootErr == nil {
		t.Skip("这台机器上没能造出「数据根建不出来」那一条错误，这一格没跑成")
	}
	level, msg = readyLine("D:/data/.mowen", rootErr)
	if level != "error" {
		t.Errorf("数据根建不出来时级别还是 %s：读日志的人会以为配置这一步过了", level)
	}
	if strings.Contains(msg, "配置就绪") {
		t.Errorf("那一句仍然在说「就绪」：%q", msg)
	}
	if !strings.Contains(msg, "D:/data/.mowen") || !strings.Contains(msg, rootErr.Error()) {
		t.Errorf("那一句少了路径或系统原因：%q", msg)
	}
}

// TestReadyLineWiredToTheRealRootError 那句「就绪/没就绪」必须吃**真的**那一条数据根失败。
//
// 上面两条用例判的都是纯函数，而纯函数写得再对，调用点把它喂成 `readyLine(root, nil)` 就
// 全都没了 —— 编译过、两条用例绿，日志里那句假话原样回来。这正是同族登记过的那一层
// （「被调方收下不用」在这一族的对应物是「调用方把真值换成字面量」），所以只能静态钉：
// 解析自己这一份文件、剥掉注释，按语句顺序点名两条。
func TestReadyLineWiredToTheRealRootError(t *testing.T) {
	src := codeOfNoComments(t, "aimgmt.go")
	got := strings.Join(strings.Fields(src), "")
	take := strings.Index(got, "rootErr:=c.ensureDirs()")
	use := strings.Index(got, "readyLine(c.rootDir,rootErr)")
	if take < 0 || use < 0 {
		t.Fatalf("接线形状变了：取值=%d 用值=%d（这两句缺任何一句，那句播报就不再反映数据根）", take, use)
	}
	if take > use {
		t.Errorf("取值排在了用值之后（%d/%d）：播报读的是还没算出来的那份错", take, use)
	}
	// ensureDirs 只交出**数据根自己**那一条：子目录的失败仍然只 WARN。
	// 去掉 `p == c.rootDir` 那道过滤，三个子目录里任何一个建不出来都会把整轮启动判死，
	// 而那与这条改动的本意（数据根建不出来才是必死）正好相反。
	body := functionBody(t, src, "func (c *aiManagementConfig) ensureDirs() error {")
	if !strings.Contains(strings.Join(strings.Fields(body), ""), "ifp==c.rootDir{rootErr=err}") {
		t.Error("ensureDirs 不再只把数据根自己那条失败交出去：三条子目录的 WARN 会被升级成启动失败")
	}
	if strings.Contains(body, "return nil") {
		t.Error("ensureDirs 里出现无条件 return nil：那等于把这条判据整句删掉")
	}
}

// codeOfNoComments 把一份 .go 解析后重新打印，且不带任何注释。
//
// 收成一份为的是负例：判据读原文时，把「配置就绪」那句整句删掉再抄进紧邻的注释里，
// 围栏照样看得见那四个字 —— 同族在 M2 那格登记过同一个坑。
func codeOfNoComments(t *testing.T, path string) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	f.Comments = nil
	var sb strings.Builder
	if err := printer.Fprint(&sb, token.NewFileSet(), f); err != nil {
		t.Fatalf("打印 %s 失败：%v", path, err)
	}
	return sb.String()
}

// functionBody 取打印结果里那一个函数的体，从定位串一直取到行首的 `}`。
//
// 定位串由调用方给全（含接收者），所以改名等于找不到 —— 找不到必须当场红，
// 不许在空集上恒真。
func functionBody(t *testing.T, src, marker string) string {
	t.Helper()
	i := strings.Index(src, marker)
	if i < 0 {
		t.Fatalf("找不到 %s（实现换了名字或形状，判据要一起改）", marker)
	}
	body := src[i:]
	j := strings.Index(body, "\n}")
	if j < 0 {
		t.Fatalf("%s 认不出收尾", marker)
	}
	return body[:j]
}

// TestBlockedRootStillYieldsAUsableConfig 数据根建不出来时构造函数不许半路退出。
//
// 它要交出那一份**内存里的**配置：紧接着的启动失败由单实例锁那一句报（那里有路径与原因），
// 而中途 panic 或返回 nil 会让报错变成崩溃栈 —— 双击的人看到的还是什么都没说清的东西。
func TestBlockedRootStillYieldsAUsableConfig(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("这是一个文件，不是目录\n"), 0o644); err != nil {
		t.Fatalf("铺挡路文件失败：%v", err)
	}
	blocked := filepath.Join(blocker, "root")
	c := NewAiManagementConfig(blocked)
	if c == nil {
		t.Fatal("数据根建不出来时交出了 nil 配置")
	}
	if c.RootDir() == "" {
		t.Error("RootDir 空了：后面那句「创建数据目录 X 失败」就没有 X 可写了")
	}
	if c.Port() <= 0 {
		t.Errorf("内置默认没落到内存里（port=%d）：数据根不可写不等于配置全没了", c.Port())
	}
}
