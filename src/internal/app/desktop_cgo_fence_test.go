// 本机那份桌面构建的静态围栏：build_desktop.bat 必须产出**带 cgo** 的那份 exe。
//
// 为什么这条只能钉在批处理文本上，代码里接不住它（内行话，别删）：知识库的本地嵌入引擎是
// `src/internal/kb/gemma` 那一对构建标签文件（`runner_cgo.go` 与 `runner_nocgo.go`）。
// `CGO_ENABLED=0` 时纯 Go 那份**照样编得过**、启动日志照样报「服务已就绪」，整条链只在用户点
// 面板上那颗「扫描这个目录并入库」时才报错 —— 报的还是「本二进制是 CGO_ENABLED=0 的纯 Go 构建」。
// 也就是说：这一处漂移没有任何 Go 侧运行期判据会响，Go 包内的单测又是在 CGO_ENABLED=1 下跑的
// （那边永远是绿的），所以唯一的出口就是钉构建入口自己写下的那一行。
//
// 四条判据各自的后果：
//  1. 那一行得是 `=1`，而且**必须排在 go build 之前** —— 排在后面就是一句没人读的赋值，
//     症状与写 `=0` 逐字相同（2026-10-09 15:18 用户撞上的那一次就是这么来的）；
//  2. 没 C 编译器时必须**在构建前**停下并把该装什么说清楚：少了这道闸，用户看到的是 cgo 那一长串
//     「you may need to install gcc」的原始报错，它不带「知识库」这个主语，极易被当成环境坏了；
//  3. 脚本提醒人放 dll 的那个相对路径，必须与 Go 侧真去找的那个同源（跨语言：bat 里的字面 ↔
//     `runner_cgo.go` 的 filepath.Join 参数）。两份各写一遍必分叉：说明把人指向一个没人在读的目录；
//  4. 前置闸不许把「目录存在」当成「库可用」—— Go 侧那条注释（判据必须是那枚 dll 在不在，
//     不是 `.mowen` 在不在）同一个道理，指目录会让一份空目录把警告整句吞掉。
//
// 编码那一族判据在这里**自持一份**（不复用 `desktop_pack_fence_test.go` 的 helper）：那份文件此刻在
// 另一个会话手里改，共用的话它一重构我就编译不过，而这两种失败看起来都不一样严重。
// 读源码一律先折行尾（本仓三份被扫文本里 CRLF 与 LF 混着，带 \r 的行会让 `(?m)$` 静默匹配不上）。
package app

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	cgoBatPath    = "../../../build_desktop.bat"
	cgoRunnerSrc  = "../kb/gemma/runner_cgo.go"
	cgoBuildStmt  = `go build -trimpath -ldflags "-H=windowsgui" -tags "%TAGS%" -o "%OUT%" ./src/cmd/server`
	cgoSetEnabled = `set "CGO_ENABLED=1"`
)

func cgoReadBatRaw(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(cgoBatPath)
	if err != nil {
		t.Fatalf("读 %s 失败：%v —— 文本围栏扫不到文件必须响，不能默默全绿", cgoBatPath, err)
	}
	return b
}

// cgoReadBat 给所有 ASCII 针用：那份文件是 GBK，中文针在字节层面根本匹配不上（本族老坑），
// 而这里的每一条判据都刻意只认 ASCII，所以只要行尾归一化成 LF 就够了。
func cgoReadBat(t *testing.T) string {
	t.Helper()
	return strings.ReplaceAll(string(cgoReadBatRaw(t)), "\r\n", "\n")
}

// cgoRunningLines 返回真在跑的行（丢掉 rem 注释与空行）。
// 需要它是因为「禁用清单」那类判据只要读到注释就会变假：脚本里正在讲「纯 Go 那份 =0」的 rem 行
// 本来就该出现 `CGO_ENABLED=0` 这个字面，把它当违规是假红；反过来，只判全文 Contains 的话，
// 有人把违规那行前加个 rem 就静默过关。
func cgoRunningLines(text string) []string {
	var out []string
	for _, ln := range strings.Split(text, "\n") {
		s := strings.TrimSpace(ln)
		if s == "" || strings.HasPrefix(s, "rem ") || s == "rem" {
			continue
		}
		out = append(out, s)
	}
	return out
}

// TestDesktopBuildCarriesCgoAndOrdering 钉第 1 条：`=1` 在场，且排在构建那句之前。
// 先后比较才是这条判据的本体：光 Contains 会放行「赋值搬到构建之后」，那仍然是纯 Go 的那份。
func TestDesktopBuildCarriesCgoAndOrdering(t *testing.T) {
	bat := cgoReadBat(t)
	build := strings.Index(bat, cgoBuildStmt)
	if build < 0 {
		t.Fatalf("找不到本机那份的构建语句：%s —— 先后比较没了分母（空集不算通过）。"+
			"若是那一行改了形状，本条与 TestDesktopBuildsAreGuiSubsystem 要同批改", cgoBuildStmt)
	}
	setIdx := strings.Index(bat, cgoSetEnabled)
	if setIdx < 0 {
		t.Errorf(`build_desktop.bat 少了 %s：这份 exe 里没有 ONNX Runtime，知识库节点一点就报`+
			`「本二进制是 CGO_ENABLED=0 的纯 Go 构建」，而构建本身完全成功、启动日志一切正常`, cgoSetEnabled)
	} else if setIdx > build {
		t.Errorf("build_desktop.bat 里 CGO 赋值排在构建之后（%d 对 %d）：那是一句没人读的赋值，产出的仍是纯 Go 的那份", setIdx, build)
	}
	// 反向：真在跑的行里不许出现 =0（注释里那句「纯 Go 那份是 =0」是在讲历史，不算违规）。
	for _, s := range cgoRunningLines(bat) {
		if strings.Contains(strings.ToUpper(s), `CGO_ENABLED=0`) {
			t.Errorf("build_desktop.bat 有一行真在跑的 CGO_ENABLED=0：%q —— 它会把上面那条 =1 顶掉，"+
				"而症状（构建成功、知识库报没有 ONNX）看着像环境没装好", s)
		}
	}
	// 自废守卫：脚本里必须真有一枚 CGO 赋值，否则上面两条判据都只是在验「找不到东西」。
	if !regexp.MustCompile(`(?m)^\s*set\s+"CGO_ENABLED=`).MatchString(bat) {
		t.Error(`build_desktop.bat 里解析不出任何一行 set "CGO_ENABLED=…"` + "：本条判据的靶子没了")
	}
}

// TestDesktopBuildChecksForCCompiler 钉第 2 条：缺 C 编译器要在构建前停下，且给出可执行的下一步。
func TestDesktopBuildChecksForCCompiler(t *testing.T) {
	bat := cgoReadBat(t)
	gate := strings.Index(bat, `where gcc`)
	if gate < 0 {
		t.Fatalf(`build_desktop.bat 少了 gcc 前置闸（where gcc）：没 C 编译器时用户只会看到 cgo 那一长串原始报错，`+
			`它不带「知识库」这个主语`)
	}
	build := strings.Index(bat, cgoBuildStmt)
	if build < 0 {
		t.Fatalf("找不到构建语句，无法判 gcc 闸的先后（空集不算通过）")
	}
	if gate > build {
		t.Errorf("gcc 闸排在构建之后（%d 对 %d）：先撞 cgo 原始报错，闸就成了马后炮", gate, build)
	}
	// 闸必须真的拦得住：那一块得带 exit /b 1，只 echo 一句警告等于没闸（照样往下编，产物仍是纯 Go 那份）。
	block := bat[gate:]
	end := strings.Index(block, "\n)")
	if end < 0 {
		t.Fatalf("gcc 闸那段没收口（找不到它那个 `)`）：判不出它是否拦住，宁可响")
	}
	block = block[:end+2]
	if !strings.Contains(block, `exit /b 1`) {
		t.Errorf("gcc 闸只警告不拦停：%q —— 缺编译器时构建仍会往下跑，用户拿到一份跑不了嵌入的 exe", block)
	}
	if !strings.Contains(block, "pause") {
		t.Error("gcc 闸那段没有 pause：双击 .bat 时窗口一闪而过，用户读不到该装什么")
	}
	// 说清去哪装：本条判据只认「MinGW」这个可执行的目标，措辞可以换、不能整格没了。
	if !strings.Contains(block, "MinGW") {
		t.Error("gcc 闸没提 MinGW：只说「需要一个 C 编译器」的用户会去装 Visual Studio，那个不带 mingw 的 gcc")
	}
}

// TestCgoBatAndRunnerAgreeOnDllPath 钉第 3、4 条：脚本提醒人放的 dll 路径，要与 Go 真去找的那枚同源，
// 并且两边判的都是**那枚文件**而不是某个目录。
//
// 判据形状是「从 Go 源码里解析出那串 filepath.Join 参数，再拿它去要求脚本」—— 不是把路径抄进测试。
// 这样挪动 dll 摆放位置时两条判据会一起指到该改的地方；抄字面量的话，改了 Go 侧而脚本没跟上，
// 围栏照绿、说明照错。
func TestCgoBatAndRunnerAgreeOnDllPath(t *testing.T) {
	srcBytes, err := os.ReadFile(cgoRunnerSrc)
	if err != nil {
		t.Fatalf("读 %s 失败：%v —— 跨语言同源判据少了另一侧，不能默默全绿", cgoRunnerSrc, err)
	}
	src := strings.ReplaceAll(string(srcBytes), "\r\n", "\n")
	m := regexp.MustCompile(`filepath\.Join\((\w+),\s*"([^"]+)",\s*"([^"]+)",\s*"([^"]+)",\s*"([^"]+)"\)`).
		FindStringSubmatch(src)
	if len(m) != 6 {
		t.Fatalf(`解析不出 findOrtDllUpward 里那串 .mowen/onnxruntime/lib/onnxruntime.dll（形状变了要同批改本条判据）：%+v`, m)
	}
	rel := strings.Join(m[2:6], "/")
	if !strings.HasSuffix(rel, "onnxruntime.dll") {
		t.Fatalf("从 Go 侧解析出的那串不是以 dll 文件收尾（%s）：这条判据的前提是「它判的是那枚文件」", rel)
	}
	dllName := m[5]

	bat := cgoReadBat(t)
	// 脚本里那段提醒必须点名同一个相对路径（bat 用反斜杠，统一到正斜杠再比）。
	var found string
	for _, ln := range strings.Split(bat, "\n") {
		norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(ln)), "\\", "/")
		if strings.Contains(norm, rel) {
			found = strings.TrimSpace(ln)
			break
		}
	}
	if found == "" {
		t.Errorf("build_desktop.bat 里没有一处提到 Go 侧真去找的那个相对路径 %s：脚本会把人指向一个没人在读的目录"+
			"（Go 侧的出处：%s 里那串 filepath.Join）", rel, cgoRunnerSrc)
	}
	// 第 4 条：那句提醒的前置条件必须是「这枚文件不在」，不能是「这个目录不在」。
	// 空目录是真实形状（手动建了 lib 却没放 dll），指目录会让警告整句不响。
	// 取的是**那条点着 onnxruntime 目录的** if not exist，而不是文件里第一条（脚本里那句
	// `if not exist "%OUT%"` 也在这条判据的射程内，拿它当靶子就是假红）。
	var guard string
	for _, s := range cgoRunningLines(bat) {
		ln := strings.ReplaceAll(strings.ToLower(s), "\\", "/")
		if strings.HasPrefix(ln, "if not exist") && strings.Contains(ln, m[2]+"/"+m[3]) {
			guard = s
			break
		}
	}
	if guard == "" {
		t.Fatalf(`build_desktop.bat 里找不到那条点着 %s/%s 的 if not exist：第 4 条判据没了靶子（空集不算通过）`, m[2], m[3])
	}
	g := regexp.MustCompile(`"([^"]*)"`).FindStringSubmatch(guard)
	if len(g) != 2 {
		t.Fatalf("那条 if not exist 里解析不出被判的路径：%q", guard)
	}
	got := strings.ToLower(strings.ReplaceAll(g[1], "\\", "/"))
	// 那句 if not exist 探的必须是**同一个**相对路径：只判后缀（dll 文件名）会放行「探测 bin\ 却
	// 提醒人放 lib\」这种分叉 —— 两边各对一半，用户照说明放好了 dll，警告仍然每次都响。
	if !strings.Contains(got, rel) {
		t.Errorf("build_desktop.bat 的存在性前置探的是 %q，与 Go 侧真找的 %s 不是同一个位置："+
			"提醒与探测分叉时，用户把 dll 放到说明指的地方也照样解不开", g[1], rel)
	}
	if !strings.HasSuffix(got, dllName) {
		t.Errorf("build_desktop.bat 的存在性前置判的是 %q，不是那枚 %s：判目录会让一份空目录把警告整句吞掉"+
			`（Go 侧 findOrtDllUpward 的同一条口径写在它自己的注释上）`, g[1], dllName)
	}
	// 自废守卫：脚本里点名 dll 的行至少两处（echo 里那句 + if not exist 那句），单靠一处说明不了同源。
	if n := strings.Count(strings.ToLower(bat), strings.ToLower(dllName)); n < 2 {
		t.Errorf("build_desktop.bat 里 onnxruntime.dll 只出现 %d 次：提醒那一段大概被折成了一句「记得放库文件」", n)
	}
}

// TestCgoBatEncodingStaysGbkCRLF 钉这份新被改动的文本自己那半编码形状：GBK + 逐行 CRLF。
// 判据与 pack 那一族同形（bat 存成 UTF-8 会被 cmd 按字节回读漂移、把中文行当命令执行），
// 但这里必须独立有一份：本轮改动往脚本里加了五行中文，若只钉 pack 那份，本机这份就没人看着。
func TestCgoBatEncodingStaysGbkCRLF(t *testing.T) {
	raw := cgoReadBatRaw(t)
	var crlf, lf int
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\n' {
			lf++
			if i > 0 && raw[i-1] == '\r' {
				crlf++
			}
		}
	}
	if crlf != lf {
		t.Errorf("build_desktop.bat 有 %d 个换行但只有 %d 个是 CRLF：cmd 对 LF-only 批处理的行为不保证", lf, crlf)
	}
	var high bool
	for _, x := range raw {
		if x >= 0x80 {
			high = true
			break
		}
	}
	if !high {
		t.Error("build_desktop.bat 里没有一枚高位字节：中文行整批没了，这条判据也就没东西可判")
	}
	if utf8.Valid(raw) {
		t.Error("build_desktop.bat 现在是合法 UTF-8 —— 中文行被存成了 UTF-8，这份脚本交出去会被 cmd 按字节读漂")
	}
	if regexp.MustCompile(`(?m)^\s*chcp`).Match(raw) {
		t.Error("build_desktop.bat 里有一条真在跑的 chcp：那条路会把中文行当命令执行（头部注释里那句「别加 chcp」不算）")
	}
}
