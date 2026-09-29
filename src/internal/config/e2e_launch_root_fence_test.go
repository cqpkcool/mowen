package config

// e2e 启动点的根围栏。
//
// 为什么需要：产品的缺省数据根从前是「相对当前目录的 .mowen」，所以每个 e2e 套件都靠
// ( cd "$DATA_DIR" && exec server.exe ) 那个副作用顺带得到一份自己的数据根 —— 隔离是**碰巧**的。
// 缺省根改成钉在 exe 所在目录之后（见 defaultRootDir），同样的 cd 不再决定数据落在哪儿，
// 三十多个套件会并到 exe 旁边那一份 .mowen 上：既互相污染，也污染开发者自己的真数据。
// 更要紧的是这类失效**不报错**——服务照样起、端口照样监听、断言照样绿。
//
// 所以这里钉两件事：
//  1. e2e_start_server 自己把根递出去（不依赖 cwd）；
//  2. 任何绕过它、直接起 $E2E_BIN 的套件行，必须在那一条命令上带上 --rootDir。
//
// 注释会说谎（本文件写它之前，run_compaction_ledger.sh 的注释就还在讲 cwd），
// 所以判据只看真实的那一行调用。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// e2eRepoRoot 从 src/internal/config 向上三级到仓库根。
func e2eRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatalf("定位仓库根失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "e2e")); err != nil {
		t.Fatalf("仓库根定位不对（%s 下没有 e2e 目录）: %v", root, err)
	}
	return root
}

// shellLogicalLines 把物理行按行尾反斜杠拼成逻辑行。
//
// 必须拼：套件里常见的写法是把 --rootDir 折到下一行去，只按物理行判会把合规的调用读成缺参，
// 于是这条围栏第一次跑就红一片，接下来所有人都会去放宽它而不是去补参数 —— 那是最坏的结局。
func shellLogicalLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败: %v", path, err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	var out []string
	var pending string
	for _, ln := range strings.Split(src, "\n") {
		trimmed := strings.TrimRight(ln, " \t")
		if strings.HasSuffix(trimmed, `\`) {
			pending += strings.TrimSuffix(trimmed, `\`) + " "
			continue
		}
		out = append(out, pending+trimmed)
		pending = ""
	}
	if pending != "" {
		out = append(out, pending)
	}
	return out
}

// e2eLaunches 数出「这一行是把 server 起起来」的那几个引用处。
//
// 同一个 "$E2E_BIN" 在套件里还会出现在三种非调用位置，都得排除，否则围栏第一次跑就红在
// 无关行上，等着它的结局是被放宽而不是被遵守：
//   - 探测存在性：`if [ ! -f "$E2E_BIN" ]; then` —— 变量后面跟的是 ` ]`
//   - 当变量往外传：`MOWEN_E2E_BIN="$E2E_BIN" node ...` —— 前面紧贴 `=`，起的是 node
//   - 提示文案：`echo "... $E2E_BIN"` —— 引号在变量外面，形状本来就不同（不需要特判）
//
// 真·无参启动（`exec "$E2E_BIN"` 到行尾）恰恰是最该抓到的一种，按 exec 前缀认。
func e2eLaunches(line string) int {
	if s := strings.TrimSpace(line); strings.HasPrefix(s, "#") {
		return 0
	}
	const tok = `"$E2E_BIN"`
	n := 0
	for at := 0; ; {
		j := strings.Index(line[at:], tok)
		if j < 0 {
			return n
		}
		j += at
		before, after := line[:j], line[j+len(tok):]
		at = j + len(tok)
		if strings.HasSuffix(before, "=") {
			continue // 赋值右值，不是命令
		}
		if strings.TrimSpace(after) == "" {
			if strings.HasSuffix(strings.TrimSpace(before), "exec") {
				n++ // exec "$E2E_BIN" —— 一个参数都没带
			}
			continue
		}
		if strings.HasPrefix(strings.TrimLeft(after, " \t"), "]") {
			continue // [ -f "$E2E_BIN" ] 这一类探测
		}
		n++
	}
}

// 注入根的那一句是整套隔离的唯一支点，用正则而不是整行原文：换引号、换变量名都不影响后果，
// 判据要红的是「不注入了」，不是「排版变了」。
var e2eRootInjectRe = regexp.MustCompile(`--rootDir="\$[a-zA-Z_][a-zA-Z0-9_]*/\.mowen"`)

func TestE2eStartServerInjectsRootDir(t *testing.T) {
	lines := shellLogicalLines(t, filepath.Join(e2eRepoRoot(t), "e2e", "lib", "harness.sh"))
	start := -1
	for i, ln := range lines {
		if strings.HasPrefix(strings.TrimSpace(ln), "e2e_start_server()") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatal("harness.sh 里找不到 e2e_start_server，判据口径坏了")
	}
	// 只在函数体往后找：把注入挪到函数外面（文件顶、另一个 helper）等于每个套件都没有根，
	// 服务照样起得来，只是所有数据并到同一个根上 —— 那正是要防的静默失效。
	if !e2eRootInjectRe.MatchString(strings.Join(lines[start:], "\n")) {
		t.Fatal("e2e_start_server 不再显式递 --rootDir（所有套件会并到同一个数据根上，且一路绿）")
	}
}

func TestE2eLaunchSitesPinTheirRootDir(t *testing.T) {
	dir := filepath.Join(e2eRepoRoot(t), "e2e")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读 e2e 目录失败: %v", err)
	}
	launched := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "run_") || !strings.HasSuffix(e.Name(), ".sh") {
			continue
		}
		for i, line := range shellLogicalLines(t, filepath.Join(dir, e.Name())) {
			cnt := e2eLaunches(line)
			if cnt == 0 {
				continue
			}
			launched += cnt
			if cnt > 1 {
				t.Errorf("%s 第 %d 条命令里起了 %d 个实例，按行归因不了（拆成多行，每行各自的根才好核对）：%s",
					e.Name(), i+1, cnt, strings.TrimSpace(line))
				continue
			}
			n := strings.Count(line, "--rootDir")
			if n == 0 {
				t.Errorf("%s 第 %d 条命令直接起 $E2E_BIN 却没带 --rootDir（缺省根现在钉在 exe 目录，这一格会写到开发者自己的数据上）：%s",
					e.Name(), i+1, strings.TrimSpace(line))
				continue
			}
			// 同一条命令上给两次根：ResolveRootDir 只认第一个，写第二个的那个套件会以为自己
			// 换了根而实际没有 —— 判据读到的是另一份数据，红了也找不到原因。
			if n > 1 {
				t.Errorf("%s 第 %d 条命令给了 %d 个 --rootDir（只有第一个生效，后面的是假的）：%s",
					e.Name(), i+1, n, strings.TrimSpace(line))
			}
		}
	}
	// 空集会使本围栏静默全绿（改个变量名就能做到），所以先证明扫描真的扫到了东西。
	if launched < 8 {
		t.Fatalf("整套 e2e 只认出 %d 条 $E2E_BIN 调用，明显是识别口径坏了（别改阈值，改上面的 e2eLaunches）", launched)
	}
}

// e2eOneShot 认出「这一条命令活不到托盘那一段」。
//
// 两个一次性入口都在 runServe 之前 return —— --autostart= 是 app.impl.go 的
// autostartRequest 那一支（不开库、不监听，更不挂图标），--smoke 是冒烟分派那一支（它连
// trayOn 都只换来一句「在冒烟模式下不生效」）。托盘只在 runServe 里挂，所以这两种形状
// 不欠任何交代；把它们算进判据会得到九条假红，而九条假红的结局一定是围栏被放宽。
func e2eOneShot(line string) bool {
	return strings.Contains(line, "--autostart=") || strings.Contains(line, "--smoke")
}

// e2eTrayForwarders 是「起进程的那一条把参数原样往下递」的函数名，只允许 run_tray.sh 用。
//
// 只有判托盘的那一套件需要把 --tray / --no-tray 交到启动行手里（它的两段各要一种形状），
// 别的套件这么写等于把「这一格说不说托盘」推给看不见的调用点。名字写死成表而不是从启动行
// 现推：从 shell 里反推「这一行属于哪个函数」会把围栏变成解析器。
var e2eTrayForwarders = []string{"start_on"}

var e2eNoTrayInjectRe = regexp.MustCompile(`set\s+--\s+--no-tray\b`)

// TestE2eStartServerInjectsNoTray 钉住 helper 自己会把托盘摘掉：三十多个套件都从这一条路走，
// 少这一句就是开发者桌面上几十枚图标（每个套件一枚），而且一路绿。
func TestE2eStartServerInjectsNoTray(t *testing.T) {
	lines := shellLogicalLines(t, filepath.Join(e2eRepoRoot(t), "e2e", "lib", "harness.sh"))
	start := -1
	for i, ln := range lines {
		if strings.HasPrefix(strings.TrimSpace(ln), "e2e_start_server()") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatal("harness.sh 里找不到 e2e_start_server，判据口径坏了")
	}
	if !e2eNoTrayInjectRe.MatchString(strings.Join(lines[start:], "\n")) {
		t.Fatal("e2e_start_server 不再注入 --no-tray（跑一轮套件会在通知区域挂几十枚图标，一路绿）")
	}
}

// e2eSaysTray 是「这一格交代了托盘态度」。两种拼法都算：--tray（含 --tray=… 的显式值）与
// --no-tray。别只找 "--tray" 这个子串 —— 它并不出现在 "--no-tray" 里，那样写会把每条合规的
// --no-tray 读成缺参，围栏第一次跑就红在已经改对的行上。
func e2eSaysTray(line string) bool {
	return strings.Contains(line, "--tray") || strings.Contains(line, "--no-tray")
}

func TestE2eResidentLaunchesSayTheirTray(t *testing.T) {
	dir := filepath.Join(e2eRepoRoot(t), "e2e")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读 e2e 目录失败: %v", err)
	}
	resident, forwarded, callSites := 0, 0, 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "run_") || !strings.HasSuffix(e.Name(), ".sh") {
			continue
		}
		lines := shellLogicalLines(t, filepath.Join(dir, e.Name()))
		fwdHere := false
		for i, line := range lines {
			if e2eLaunches(line) == 0 || e2eOneShot(line) {
				continue
			}
			resident++
			if e2eSaysTray(line) {
				continue
			}
			if strings.Contains(line, `"$@"`) {
				if e.Name() != "run_tray.sh" {
					t.Errorf("%s 第 %d 行把托盘推给了 \"$@\"，可本套件不判托盘（该在调用点直接写 --no-tray）：%s",
						e.Name(), i+1, strings.TrimSpace(line))
					continue
				}
				fwdHere = true
				continue
			}
			t.Errorf("%s 第 %d 行直接起常驻 $E2E_BIN 却没交代托盘（自 #68 起不写就是开着的，这一格会在开发者桌面上挂出一枚图标）：%s",
				e.Name(), i+1, strings.TrimSpace(line))
		}
		if !fwdHere {
			continue
		}
		forwarded++
		// 转发本身不是违规，但它把判据从这一行挪到了调用点，所以调用点必须逐个补上：
		// 「有转发函数」与「所有调用点都说话」两格一起判，缺后者的那一版是空转。
		for i, line := range lines {
			s := strings.TrimSpace(line)
			if strings.HasPrefix(s, "#") {
				continue
			}
			for _, fn := range e2eTrayForwarders {
				if !strings.Contains(s, fn+" ") || strings.Contains(s, fn+"()") {
					continue
				}
				callSites++
				if !e2eSaysTray(s) {
					t.Errorf("%s 第 %d 行 %s 调用没说托盘态度（转发的启动行因此拿到一份没说过的参数）：%s",
						e.Name(), i+1, fn, s)
				}
			}
		}
	}
	// 三道空集自废：识别口径坏在哪个环节，本围栏就会静默全绿。
	if resident < 4 {
		t.Fatalf("只认出 %d 条常驻启动，识别口径坏了（别放宽阈值，改 e2eOneShot 或 e2eLaunches）", resident)
	}
	if forwarded < 1 || callSites < 2 {
		t.Fatalf("转发段没跑起来（转发启动行 %d、调用点 %d）：run_tray.sh 的 start_on 还在吗？", forwarded, callSites)
	}
}
