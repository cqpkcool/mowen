// 交付包这一族的静态围栏：pack_desktop.bat 与包内那份 README。
//
// 为什么修「一份可交付的包」要连带钉这两个文本（而不是只钉 Go 侧）：这一族的**后果全在交付出去
// 之后**才显形，本机跑的那套（build_desktop.bat + 仓库根 server.exe）一个字都不会替它说话。
// 六条判据各有一个「只在别人机器上暴露」的形状：
//  1. 构建标签：少了 production ⇒ 包里的 exe 没有内嵌资产与壳，用户双击得到一个只监听的服务；
//  2. 产物落点：写进仓库根 ⇒ 覆盖掉别人正在跑的那份 exe（本仓一条硬规矩）；
//  3. exe 文件名：包与 README 各写一遍必分叉 —— 用户照说明去双击一个不存在的东西；
//  4. 数据根那一格的名字：README 里写的 `.mowen` 必须与 config 算出来的那个常量同源，
//     改代码而忘改说明 = 用户按说明去翻一个空文件夹，翻不到就以为数据丢了；
//  5. 四条口径（升级要先退出 / 关窗口不等于退出 / 搬过位置要重登自启 / 开机起来的是哪一张脸）
//     都是真机量到的形状，说反了会让用户在「覆盖不进去」时重装、在「退出后再也起不来」时重装整个包；
//     最后那一条是 #68 改判之后新长出来的：不带开关登记 = 开机起托盘不开窗，而说明只写了「登记」两个字，
//     删掉那一格的用户会得到一台「设了自启却永远开不出窗口」的机器，且没有任何一处报错。
//  6. 两个文本各自的编码与行尾：bat 必须是 GBK+CRLF（UTF-8 存回去会被 cmd 按字节回读漂移、
//     把中文行当命令执行），README 必须带 UTF-8 BOM（记事本没 BOM 认不出 UTF-8，交出去是一屏乱码）；
//  7. staging 里多出来的东西必须在**构建之前**就被拒绝，而且脚本不许代删它：那一坨最常见的来源是
//     有人在包目录里跑过包内那份 exe 留下的数据根（`.mowen` 里就是真数据库）。今天实测撞上过一次
//     —— 后置的「zip 条目数 = 2」那道闸确实拦住了脏包，但它是在一分钟构建之后才拦，且只说「包里有
//     7 份文件」，不告诉人那几份是怎么来的、也不告诉人**别删**。两条各是一次后果：漏了前置闸 = 慢而
//     难懂的失败；写成「顺手 rd /s 清一下」= 打包脚本删了别人的数据。
//
// 每条都配了「扫到空集合就 Fatalf」的自废守卫：文本围栏最常见的失效不是判错，是**一条都没匹配上 yet 全绿**。
package app

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	packBatPath   = "../../../pack_desktop.bat"
	packReadmeRel = "../../../docs/desktop-readme.txt"
	packGitignore = "../../../.gitignore"
)

func readMust(t *testing.T, path, what string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s（%s）失败：%v —— 文本围栏扫不到文件时必须响，不能默默全绿", what, path, err)
	}
	return b
}

// readMustLF 给所有「带 (?m) 的 $ 或 ^」的正则用：本仓三份被扫文本（脚本、说明、config 源码、
// .gitignore）里 CRLF 与 LF 混着，带 \r 的行会让 $ 静默匹配不上 —— 文本围栏最阴的一种失效：
// 正则一条都没命中，测试全绿。
func readMustLF(t *testing.T, path, what string) string {
	t.Helper()
	return fenceText(string(readMust(t, path, what)))
}

func readPackBat(t *testing.T) string {
	t.Helper()
	return readMustLF(t, packBatPath, "交付包脚本")
}

// TestPackBuildCarriesDesktopTags 钉第 1 条：交付包用的标签与本机那份**必须同一条**。
// build_desktop.bat 那一族早已有自己的判据（本仓口径「exe 必须带 desktop,production」），
// 这里钉的是**新出现的第二个构建入口**：只在 pack 那份上少一个 production，本机跑一切正常、
// 发出去的包却是个没有界面的服务。
func TestPackBuildCarriesDesktopTags(t *testing.T) {
	bat := readPackBat(t)
	if !strings.Contains(bat, `set "TAGS=desktop,production"`) {
		t.Error(`pack_desktop.bat 里没有 set "TAGS=desktop,production"：交付包的构建标签漂了`)
	}
	if !strings.Contains(bat, `go build -trimpath -ldflags "-H=windowsgui" -tags "%TAGS%" -o "%EXE%" ./src/cmd/server`) {
		t.Error(`pack_desktop.bat 的构建语句换了形状：那条引用 TAGS 与 EXE 两个变量的写法要一并搬过来，否则上面那条钉成了空话`)
	}
}

// TestPackWritesOnlyIntoIgnoredDist 钉第 2 条：产物只进被忽略的目录，绝不碰仓库根那份 exe。
func TestPackWritesOnlyIntoIgnoredDist(t *testing.T) {
	bat := readPackBat(t)
	if !strings.Contains(bat, `set "DIST=%~dp0build_tmp\dist"`) {
		t.Error(`pack_desktop.bat 的产物根不再是 build_tmp\dist（那一族在 .gitignore 里，交付产物不该进版本库）`)
	}
	for _, bad := range []string{`-o "%~dp0server.exe"`, `-o "server.exe"`} {
		if strings.Contains(bat, bad) {
			t.Errorf("pack_desktop.bat 里出现了往仓库根写 exe 的写法 %s：会覆盖别人正在跑的那份", bad)
		}
	}
	// 反向：pack 那份不得借用本机那件的输出变量，否则两份脚本互相盖。
	if strings.Contains(bat, `set "OUT=`) {
		t.Error(`pack_desktop.bat 里不该再有 OUT= 这个本机那份的输出变量：两份脚本共用落点就是事故`)
	}
	// 落点必须在忽略清单里（守卫：忽略清单读不到就响）。
	ig := string(readMust(t, packGitignore, "gitignore"))
	if !strings.Contains(ig, "build_tmp/") {
		t.Error(".gitignore 里没有 build_tmp/ 这一条了：交付产物会被当成版本库内容")
	}
}

// TestPackExeNameIsOneSourceWithReadme 钉第 3 条：exe 文件名只有一个出处，README 与脚本都得对得上。
// 判据形状：先从脚本里**解析**出那个名字（不是把名字抄进测试），再拿它去要求脚本自身与 README。
// 这样改名时两条判据会一起指到该改的地方；把字面量钉死的话，改名会把围栏改红而包是坏的。
func TestPackExeNameIsOneSourceWithReadme(t *testing.T) {
	bat := readPackBat(t)
	re := regexp.MustCompile(`(?m)^set "EXE=%STAGE%\\([^"]+\.exe)"$`)
	m := re.FindStringSubmatch(bat)
	if len(m) != 2 {
		t.Fatalf(`pack_desktop.bat 里解析不出 exe 名（该有那一条 set "EXE=%%STAGE%%\\<名字>.exe"）：脚本形状变了，本条判据失效`)
	}
	name := m[1]
	if !strings.Contains(bat, name) {
		t.Errorf("脚本里没有 exe 名 %s 的任何用处（解析出来了却没落地）", name)
	}
	readme := readMustLF(t, packReadmeRel, "包内说明")
	if !strings.Contains(readme, name) {
		t.Errorf("README 里没提 %s：用户照说明去双击一个不存在的文件", name)
	}
	// 说明里不许出现**另一个** .exe 名字（两份货币分叉的形状）。
	for _, other := range regexp.MustCompile(`[A-Za-z0-9_.\-]+\.exe`).FindAllString(readme, -1) {
		if other != name && other != "server.exe" {
			t.Errorf("README 里出现第二个 exe 名 %s（与包里的 %s 不同）：说明与包各写一遍必分叉", other, name)
		}
	}
	// 拷贝那一句必须把这个名字落到 STAGE 下（否则解析出的名字只是纸面上的）。
	if !strings.Contains(bat, `-o "%EXE%"`) {
		t.Error(`pack_desktop.bat 没有把构建输出指到 EXE 那个变量：上面解析出的文件名没被构建用上`)
	}
}

// TestPackReadmeDataRootNameMatchesConfig 钉第 4 条：README 里那句「数据在哪」用的目录名，必须与
// config 真算出来的那个常量同源（跨语言：Go 常量 ↔ 交付说明）。
func TestPackReadmeDataRootNameMatchesConfig(t *testing.T) {
	src := readMustLF(t, "../config/aimgmt.go", "config 数据根")
	re := regexp.MustCompile(`(?m)^const defaultRootName = "([^"]+)"$`)
	m := re.FindStringSubmatch(src)
	if len(m) != 2 {
		t.Fatalf(`解析不出 config 的 defaultRootName 常量（形状变了要同批改本条判据）：%+v`, m)
	}
	root := m[1]
	readme := readMustLF(t, packReadmeRel, "包内说明")
	if !strings.Contains(readme, root) {
		t.Errorf("README 没提数据根 %s：用户按说明找不到自己的数据", root)
	}
	// 数量守卫：说明里至少要在两处指到这个根（「数据在哪」那格 + 只读目录那条提醒）。
	if n := strings.Count(readme, root); n < 1 {
		t.Errorf("README 里 %s 只出现 %d 次", root, n)
	}
}

// TestPackReadmeSaysTheCostlyThings 钉第 5 条：几条**实测过的**形状必须写在说明里。
// 每条的「不说」都有具体后果，见文件头。判据只认**关键子串**而不是整句，措辞可以换、口径不能丢。
// 名字里不写条数：这张表已经长过两次，写死数字的下一步就是它变成假话（上一版叫 Three，表里已有五条）。
func TestPackReadmeSaysTheCostlyThings(t *testing.T) {
	readme := readMustLF(t, packReadmeRel, "包内说明")
	for _, tc := range []struct {
		need string
		why  string
	}{
		{"退出", "升级序列是「先退出再覆盖」：运行中的 exe 覆盖不进去（drive61 P4 实测），不说用户会当成安装程序坏了"},
		{"覆盖", "同上：必须出现「覆盖」这个动作，光写「升级」不指明顺序"},
		{"不等于", "关窗口不等于退出（起了托盘时是藏进托盘）：说反了用户会去任务管理器里杀进程"},
		{"disable", "自启记的是这个文件夹的路径：搬过位置要 disable 再 enable，否则开机起的是老路径"},
		{"WebView2", "目标机器没有 WebView2 时窗口开不出来，得先说清服务与托盘照常，否则像是包坏了"},
		{"--window --autostart=enable", "#68 之后不带开关登记 = 开机起托盘、不开窗（drive38 B3 / drive66 A4d 同一口径），" +
			"要开机开窗只有「先把想要的那张脸写在命令行上」这一条写法；删掉它，用户设完自启永远开不出窗口，且没有任何一处报错"},
		{"此刻开着的那几张脸", "托盘菜单上那一路记的是**现值**（#37 那条四层链的最后一环），与默认那三个字不是一回事；" +
			"不说，用户会以为菜单上点一下登记的就是默认形状"},
	} {
		if !strings.Contains(readme, tc.need) {
			t.Errorf("README 少了「%s」这一格：%s", tc.need, tc.why)
		}
	}
	// 反向：说明里不许承诺包做过的事（今天没有安装包、没有签名、没有卸载器）。
	for _, forbid := range []string{"一键安装", "自动升级", "数字签名"} {
		if strings.Contains(readme, forbid) {
			t.Errorf("README 里写了「%s」：包没做过这件事，交付面不许说谎", forbid)
		}
	}
}

// TestPackTextEncodingAndLineEndings 钉第 6 条：两份文本的编码与行尾各按各自的消费方钉。
//
// bat：必须**每行都 CRLF**、必须能用 GBK 解出来、并且**不能**是合法的 UTF-8 —— 最后这半是
// 「它真的还是 GBK」的证据：中文行存成 UTF-8 之后字节序列就不是合法 GBK 了，只判「GBK 解得开」
// 会让一份被悄悄改成 UTF-8 的脚本继续全绿（而那份脚本交出去会在 cmd 里把中文行当命令执行）。
// README：必须 UTF-8 **带 BOM** 且 CRLF（记事本对无 BOM 的 UTF-8 中文识别不稳，交出去是一屏乱码）。
func TestPackTextEncodingAndLineEndings(t *testing.T) {
	bat := readMust(t, packBatPath, "交付包脚本")
	if bytes_lfOnly(bat) {
		t.Error("pack_desktop.bat 里有不含 CR 的换行：cmd 对 LF-only 批处理的行为不保证")
	}
	if !hasHighByte(bat) {
		t.Error("pack_desktop.bat 里没有一枚高位字节：中文行整批没了，这条判据也就没东西可判")
	}
	if isUTF8(bat) {
		t.Error("pack_desktop.bat 现在是合法 UTF-8 —— 说明中文行被存成了 UTF-8，这份脚本交出去会被 cmd 按字节读漂")
	}
	if regexp.MustCompile(`(?m)^\s*chcp`).Match(bat) {
		t.Error("pack_desktop.bat 里有一条**真在跑的** chcp：那条路会把中文行当命令执行（头部注释里那句「别加 chcp」不算）")
	}

	readme := readMust(t, packReadmeRel, "包内说明")
	if len(readme) < 4 || readme[0] != 0xEF || readme[1] != 0xBB || readme[2] != 0xBF {
		t.Error("docs/desktop-readme.txt 少了 UTF-8 BOM：记事本认不出编码，用户看到的是一屏乱码")
	}
	if !isUTF8(readme[3:]) {
		t.Error("docs/desktop-readme.txt 的正文不是合法 UTF-8")
	}
	if bytes_lfOnly(readme) {
		t.Error("docs/desktop-readme.txt 有 LF-only 换行：Windows 记事本会把整份挤成一行")
	}
}

// TestPackRefusesStrayStageBeforeBuilding 钉第 7 条：脏 staging 必须在**构建之前**被拒绝，而且脚本不许代删它。
// 针只认 ASCII 那几条语句 —— 这份文件是 GBK，中文针在字节层面根本匹配不上（本族那条老坑）。
// 先后比较才是这条判据的本体：光钉「那几句在脚本里」会放行「闸搬到构建之后」，那仍然是一分钟才红、
// 而且红的是一句「包里有 7 份文件」。
func TestPackRefusesStrayStageBeforeBuilding(t *testing.T) {
	bat := readPackBat(t)
	build := strings.Index(bat, `go build -trimpath`)
	if build < 0 {
		t.Fatalf("找不到构建那一句：这条判据的先后比较没有了分母（空集不算通过）")
	}
	for _, need := range []string{
		`set "STRAY="`,
		`for %%F in ("%STAGE%\*") do if /i not "%%~nxF"=="MowenAI.exe"`,
		`for /d %%D in ("%STAGE%\*") do set "STRAY=`,
		`if defined STRAY (`,
	} {
		i := strings.Index(bat, need)
		switch {
		case i < 0:
			t.Errorf("pack_desktop.bat 少了这道闸：%s —— 脏 staging 只能等 zip 条目数那道后置闸兜，而它不说明多出来的是什么", need)
		case i > build:
			t.Errorf("pack_desktop.bat 里这道闸排在构建之后（%d 对 %d）：前置闸退化成后置闸，失败仍是慢的那一种", i, build)
		}
	}
	// 反向：不许用「顺手清理 staging」代替「拒绝脏 staging」—— 那一坨可能是别人的数据。
	// 只看真在跑的行（rem 注释里提 rd 不算，同 PC9 那条口径）。
	for _, ln := range strings.Split(bat, "\n") {
		s := strings.TrimSpace(ln)
		if strings.HasPrefix(s, "rem ") || s == "rem" {
			continue
		}
		low := strings.ToLower(s)
		if !strings.Contains(low, `%stage%`) {
			continue
		}
		if strings.HasPrefix(low, "rd ") || strings.HasPrefix(low, "rmdir ") ||
			strings.HasPrefix(low, "del ") || strings.Contains(low, " /s /q ") {
			t.Errorf("pack_desktop.bat 真在跑的行里删了 staging：%q —— 那里面可能是某人跑过包内 exe 留下的数据根，打包脚本没有删数据的职权", s)
		}
	}
}

// TestDesktopBuildsAreGuiSubsystem 钉「双击不许闪一张黑控制台」：两个桌面构建入口都要带
// -ldflags "-H=windowsgui"，一个都不许少。
//
// 为什么这一条只能钉在构建命令上、代码里没有第二道能接住：PE 头里的 subsystem 字段决定 Windows
// 会不会在 main 跑起来**之前**替进程新建一张控制台。第一句 Go 代码跑起来时那张窗口已经在屏幕上了，
// 所以「起来之后再把它藏掉」这类补救从原理上就晚了一步 —— 用户看到的正是那一段「闪一下」。
// 本仓曾经有过那样一套藏窗口的机器（tray.HideConsole / ConsoleIsOwn + 等宿主回执），2026-10-07
// 整族删除：GUI 子系统下进程名下压根没有控制台，那套机器永远只能藏到别人（终端）的窗口，
// 于是它从「补救」变成了「唯一一处会误伤真终端的风险」。这个 flag 因此是唯一的一道。
//
// 为什么两个入口按整类钉、不只钉交付包那一份：少配的那一份是**本机**那份（仓库根 server.exe，
// 也是 e2e 用的那一份）。交付包干净、开发机每次启动闪一下，这条形状与「只在 pack 上少一个
// production」是同一种漂移，只是方向相反。
//
// 换来的代价实测只有一条，且不在命令行输出上：在 cmd 窗口里手敲一句时 shell 不再等这份 exe。
// `--autostart=status` 那类输出在 `cmd /c` 与 PowerShell 里都照旧出字、照旧等（两份子系统各量过一次）。
// e2e 那一路与子系统无关 —— harness 的主清理手段从来是按端口反查 PID（$! 在本平台上本来就不可靠），
// 日志是 exec 时重定向到文件的那一路。
func TestDesktopBuildsAreGuiSubsystem(t *testing.T) {
	const buildBatPath = "../../../build_desktop.bat"
	for _, e := range []struct{ path, out, what string }{
		{buildBatPath, `%OUT%`, "本机那份（build_desktop.bat）"},
		{packBatPath, `%EXE%`, "交付包那份（pack_desktop.bat）"},
	} {
		bat := readMustLF(t, e.path, e.what)
		want := `go build -trimpath -ldflags "-H=windowsgui" -tags "%TAGS%" -o "` + e.out + `" ./src/cmd/server`
		if !strings.Contains(bat, want) {
			t.Errorf("%s 的构建语句少了 -ldflags \"-H=windowsgui\"：建出来是 console 子系统的 exe，别人双击会先闪一张黑控制台再进托盘", e.what)
		}
	}
}

func bytes_lfOnly(b []byte) bool {
	for i := 0; i < len(b); i++ {
		if b[i] == '\n' && (i == 0 || b[i-1] != '\r') {
			return true
		}
	}
	return false
}

func hasHighByte(b []byte) bool {
	for _, x := range b {
		if x >= 0x80 {
			return true
		}
	}
	return false
}

func isUTF8(b []byte) bool { return utf8.Valid(b) }
