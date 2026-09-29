package nuphus_test

// #90A 的真机判据：由 nuphus 拉起的 Chrome 在进程退出前**到底有没有真的被收掉**。
//
// 为什么这一格不能用假句柄验：包内那五条用例（manager_reap_test.go）判的是 close() 的语义
// —— 上限、幂等、空集早退、顺序。它们全绿也说明不了 OS 层面「cancel 分配器 = Chrome 真死」。
// chromedp 的取消到底 Kill 了什么、隔多久才从进程表里消失，只有本机量得出来。
//
// 默认**跳过**（不是失败）：CI 与没装 Chrome 的机器上没有这一格，判据不成立时不该把整包拖红。
// 要跑它：MOWEN_REAL_CHROME=1 go test -count=1 -run TestRealChromeReapedAtExit ./src/internal/tool/nuphus/
// 阴性对照（证明这条判据抓得住「没收尸」那个形状）：同一句再加 MOWEN_REAL_CHROME_KEEP=1，
// 那一臂**跳过收尸**、期望看到残留，然后自己把它们杀干净 —— 不留东西在本机桌面上。
//
// 探针出处：scratch/brkill/probea（10 个孤儿 chrome.exe 的那一次实测）。

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// chromePIDs 取当前所有 chrome.exe 的 PID。
// 两处 powershell 的坑（都是 probea 那一轮踩过的）：
//   - 判活不能拿 powershell 的退出码当证据：Get-Process 加了 -ErrorAction SilentlyContinue
//     之后找不到进程**也**返回 0，反过来「找不到任何匹配」时又能把退出码打成 1 ——
//     所以列表那一句结尾自己 `exit 0`，判活那一句改成显式的 if/else 出口。
//   - 输出里混着 \r，不归一就会拿 "1234\r" 去 Atoi（静默得到一个空集合 = 判据失明）。
func chromePIDs(t *testing.T) map[int]bool {
	t.Helper()
	out, err := exec.Command("powershell", "-NoProfile", "-Command",
		"Get-Process -Name chrome -ErrorAction SilentlyContinue | ForEach-Object { $_.Id }; exit 0").Output()
	if err != nil {
		t.Fatalf("列 chrome 进程失败：%v", err)
	}
	set := map[int]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if id, e := strconv.Atoi(line); e == nil {
				set[id] = true
			}
		}
	}
	return set
}

// pidAlive 单个 PID 是否还在（用退出码说话，不是输出）。
func pidAlive(id int) bool {
	return exec.Command("powershell", "-NoProfile", "-Command",
		"if (Get-Process -Id "+strconv.Itoa(id)+" -ErrorAction SilentlyContinue) { exit 0 } else { exit 1 }").Run() == nil
}

func newChrome(before map[int]bool, after map[int]bool) []int {
	var out []int
	for id := range after {
		if !before[id] {
			out = append(out, id)
		}
	}
	return out
}

func TestRealChromeReapedAtExit(t *testing.T) {
	if os.Getenv("MOWEN_REAL_CHROME") != "1" {
		t.Skip("真机格：需要本机有 Chrome，显式设 MOWEN_REAL_CHROME=1 才跑")
	}
	if _, err := os.Stat(os.Getenv("NUPHUS_CHROME_PATH")); err != nil && os.Getenv("NUPHUS_CHROME_PATH") != "" {
		t.Skipf("NUPHUS_CHROME_PATH 指不到可执行文件：%v", err)
	}
	keep := os.Getenv("MOWEN_REAL_CHROME_KEEP") == "1" // 阴性对照臂：不收尸，期望看到残留

	reg := tool.Create(nil, nil, nil, nil)
	nav := reg.Get("browser_navigate")
	if nav == nil {
		t.Fatal("注册表里没有 browser_navigate：这条真机判据的入口换了名字")
	}

	before := chromePIDs(t)
	t.Logf("跑之前已有 %d 个 chrome 进程（用户自己开的那些不算靶子）", len(before))

	// headless 起：判据量的是「进程收没收到」，与屏幕上有没有窗口无关，
	// 而 headless 不会在用户桌面上弹一个窗口挡住他正在做的事。
	t.Setenv("NUPHUS_HEADLESS", "1")
	// 必须是 services.Of(...) 而不是 &ToolContext{}：零值的 cancel 字段是 nil，
	// 而工具入口第一件事就是 ctx.Cancelled() —— 喂零值只会拿到一句 panic，量不到任何进程行为。
	if _, err := nav.Execute(jsonx.Object{"url": "about:blank"}, services.Of(t.TempDir())); err != nil {
		t.Fatalf("browser_navigate 失败，判据无从谈起：%v", err)
	}

	spawned := newChrome(before, chromePIDs(t))
	if len(spawned) == 0 {
		t.Fatal("跑完 browser_navigate 却没有新的 chrome 进程：这条判据在本机失明（没起来自浏览器）")
	}
	t.Logf("本工具族新起了 %d 个 chrome 进程：%v", len(spawned), spawned)

	// 无论哪一臂、无论断言走到哪里，都别让残留留在用户机器上。
	t.Cleanup(func() {
		for _, id := range spawned {
			if pidAlive(id) {
				_ = exec.Command("taskkill", "/F", "/PID", strconv.Itoa(id)).Run()
			}
		}
	})

	if keep {
		// 阴性对照臂：这一臂**不调** tool.ShutdownBrowser，量的是「没收尸」那个形状在进程表上长什么样。
		// 看不见残留的话，下面那条判红就没有区分力（真正的「删掉接线」形状由 app 那条 AST 围栏抓）。
		time.Sleep(2 * time.Second)
		alive := 0
		for _, id := range spawned {
			if pidAlive(id) {
				alive++
			}
		}
		if alive == 0 {
			t.Fatal("阴性对照不成立：没调用收尸，Chrome 也自己退干净了 —— 那下面那条判据抓不到任何形状")
		}
		t.Logf("对照臂（跳过 ShutdownBrowser）残留 %d/%d 个进程：这条判据确实有区分力", alive, len(spawned))
		return
	}

	// 被测的就是**这一句**：宿主收尾链上那一步（internal/tool/factory.go 的 ShutdownBrowser）。
	reapStart := time.Now()
	tool.ShutdownBrowser()

	deadline := time.Now().Add(15 * time.Second)
	for {
		alive := aliveCount(spawned)
		if alive == 0 {
			t.Logf("收尸后本批 %d 个 chrome 进程全部消失（用了 %s）", len(spawned), time.Since(reapStart).Round(time.Millisecond))
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("ShutdownBrowser 之后仍有 %d/%d 个 chrome 进程活着（>15s）："+
				"表现就是用户点了退出而屏幕上一排浏览器窗口还开着", alive, len(spawned))
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func aliveCount(ids []int) int {
	n := 0
	for _, id := range ids {
		if pidAlive(id) {
			n++
		}
	}
	return n
}
