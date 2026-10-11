package app

// 「命令行上没写 --window 时屏幕上要不要有一张窗」那一条默认的用例（#49 立、#68 改判、
// #95 托盘态改建隐藏窗、2026-10-06 按 wxbot 那个形状再改判一次：托盘态一张都不建、
// 2026-10-08 又改回「托盘+裸启动建隐藏窗」，让「打开主界面」能回到自定义无边框窗体）。
//
// 从 window_cli_test.go 分出来是因为这一族的判据要吃 desktop_flags.go 与 impl.go 两份源码，
// 与本包其余那些「递给壳怎么递」的用例不是一回事；而 1,000 行体量围栏只看文件长度，不分主题。
//
// 三层各钉一件事：readFlag 认得每一种写过的拼法（纯解析）、resolveWindowFace / planFaces
// 那张默认表（纯判据）、impl.go 把哪一份参数递给了谁（静态围栏 —— 前两层再绿也管不到接线）。

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// ── #49：命令行上没写 --window 时的那个默认 ──────────────────────────

// TestReadFlagSeesEveryWrittenSpelling 「写没写过」那一格的四条边界。
//
// 读错向量（拿摘之后的 rest）与读错语义（把「写了但取值为非法」当成没写）在真机上
// 是同一个表现：显式写了 `--window=false` 的人仍被开出窗口。所以「--window=false 算写过」
// 必须在这里就有正面用例，而不是只靠下面那条静态围栏。
func TestReadFlagSeesEveryWrittenSpelling(t *testing.T) {
	cases := []struct {
		args    []string
		want    flagValue
		wantErr bool
		name    string
	}{
		{[]string{"--window"}, flagValue{written: true, on: true}, false, "只写开关"},
		{[]string{"--window=false"}, flagValue{written: true, on: false}, false, "显式写否（这一格是整个默认的命门）"},
		{[]string{"--window=true"}, flagValue{written: true, on: true}, false, "显式写正"},
		// 写了空值这一格在 2026-09-28 换了处置：过去「写过」与「取值合法」分两趟读，
		// 所以它能算写过而由后面那一趟去报错；现在一趟做完，非法取值当场就是致命错误。
		// 结论没变：把一条写坏了的命令行按默认处置，等于替用户决定了一次。
		{[]string{"--window=", "--rootDir", "d:/x"}, flagValue{}, true, "写了空值 → 当场报错，不套默认"},
		{[]string{"--window=maybe"}, flagValue{}, true, "非 bool 取值 → 报错"},
		{[]string{"--tray"}, flagValue{}, false, "别的开关"},
		{[]string{"--windowx"}, flagValue{}, false, "名字更长的开关不算"},
		{[]string{"--rootDir", "d:/--window"}, flagValue{}, false, "取值里含这三个字不算"},
		{[]string{}, flagValue{}, false, "什么都没带"},
		// 否定拼法只有托盘有；窗口这一族把 --no-window 原样留给配置层去报错。
		{[]string{"--no-window"}, flagValue{}, false, "窗口没有否定拼法"},
	}
	for _, tc := range cases {
		got, _, err := readFlag(tc.args, windowFlag, "")
		if err != nil != tc.wantErr {
			t.Errorf("%s：报错=%v，期望=%v（得到 %v / %+v）", tc.name, err != nil, tc.wantErr, err, got)
			continue
		}
		if err != nil {
			continue
		}
		if got != tc.want {
			t.Errorf("%s：readFlag(%q) = %+v，期望 %+v", tc.name, tc.args, got, tc.want)
		}
	}
}

// TestResolveWindowFaceShape 「没写 --window」时屏幕上该不该有一张窗的那张表。
//
// 各格各有名字，因为它们各自的失效面不一样：带壳那两格管「无壳构建的裸启动会往登录项里
// 登记一条开机必然落空的窗口」，裸启动那两格管「`server.exe --rootDir …` 是有人在配置起进程，
// 不是双击图标要看界面的人」，托盘那三格是两次改判的全部内容 ——
// 2026-09-28 那条是「默认起托盘时不许凭空放出窗口」，2026-10-06 那条是「也不必替它养一扇
// 没人看见的窗，界面交给系统默认浏览器」：判成 windowShown 的人双击图标会凭空多出一扇窗，
// 退回 2026-09-29 那一格（建而不露面）则要为一扇从没露过面的窗付一整个 WebView2 进程组。
// 两种都编译得过、两种都不报错，只有这张表分得开。
// 最后几格管「用户显式写下的那句话推翻默认」，这一条是「默认」这个词唯一还能成立的条件。
func TestResolveWindowFaceShape(t *testing.T) {
	on := launchFacts{shellBuilt: true, resides: true, bare: true}
	noShell := launchFacts{shellBuilt: false, resides: true, bare: true}
	noBare := launchFacts{shellBuilt: true, resides: true, bare: false}
	withTray := launchFacts{shellBuilt: true, resides: true, bare: true, trayOn: true}
	cases := []struct {
		name              string
		written, explicit bool
		f                 launchFacts
		want              windowFace
	}{
		{"显式要窗口（带参数）", true, true, noBare, windowShown},
		{"显式要窗口（无壳构建也照写，让它在现场报错）", true, true, launchFacts{}, windowShown},
		{"显式要窗口，且托盘也开着 → 两张脸都要", true, true, withTray, windowShown},
		{"显式不要窗口 + 带壳裸启动 → 一张都不建", true, false, on, windowNone},
		{"没托盘：带壳 + 裸启动 → 开一张看得见的窗（旧形状，--no-tray 那条退路）", false, false, on, windowShown},
		{"没托盘：带壳但带了参数 → 不开", false, false, noBare, windowNone},
		{"没托盘：裸启动但这次构建没壳 → 不开", false, false, noShell, windowNone},
		{"两个都不满足 → 不开", false, false, launchFacts{}, windowNone},
		// 这一格是 2026-10-08 改判：托盘+裸启动时建一张隐藏窗，等用户点「打开主界面」再
		// 带回来；不建窗就只能 fallback 到浏览器/app 模式窗，看不到自定义无边框窗体。
		// 它必须排在裸启动那条之前才成立（裸启动今天默认就挂着托盘）。
		{"托盘开着 + 裸启动 → 建隐藏窗（点打开主界面时才露面）", false, false, withTray, windowHidden},
		{"托盘开着 + 没壳 + 裸 → 一张都建不出来", false, false, launchFacts{resides: true, bare: true, trayOn: true}, windowNone},
		{"托盘开着但不驻留（冒烟那一次）→ 不为一扇没人看见的窗付一份 WebView2",
			false, false, launchFacts{shellBuilt: true, bare: true, trayOn: true}, windowNone},
	}
	for _, tc := range cases {
		if got := resolveWindowFace(tc.written, tc.explicit, tc.f); got != tc.want {
			t.Errorf("%s：resolveWindowFace(%v, %v, %+v) = %v，期望 %v",
				tc.name, tc.written, tc.explicit, tc.f, got, tc.want)
		}
	}
}

// TestWindowFaceAccessorMarksOnlyTheVisibleFace 三个取值与谓词的对应关系。
//
// startsVisible() 决定登录项里写不写 `--window` 与屏幕上是否一开始就有一张脸；
// buildsWindow() 决定驻留等不等 Wails 的消息循环。托盘态那张隐藏窗不 startsVisible，
// 但要 buildsWindow —— 两者必须分家，否则隐藏窗那一路会塌成「不建窗」或「凭空露脸」。
func TestWindowFaceAccessorMarksOnlyTheVisibleFace(t *testing.T) {
	cases := []struct {
		face              windowFace
		wantStartsVisible bool
		wantBuilds        bool
	}{
		{windowNone, false, false},
		{windowShown, true, true},
		{windowHidden, false, true},
	}
	for _, tc := range cases {
		if got := tc.face.startsVisible(); got != tc.wantStartsVisible {
			t.Errorf("%v.startsVisible() = %v，期望 %v", tc.face, got, tc.wantStartsVisible)
		}
		if got := tc.face.buildsWindow(); got != tc.wantBuilds {
			t.Errorf("%v.buildsWindow() = %v，期望 %v", tc.face, got, tc.wantBuilds)
		}
	}
}

// TestPlanFacesOrderTrayBeforeWindow 「窗口的默认吃的是托盘的结果」这一条必须是**先后**的。
//
// 反过来写（窗口先定、托盘后定）编译得过、resolveWindowFace 的表也照样绿，因为只有
// planFaces 里那一句的顺序决定「默认起托盘的那一次拿到的是 trayOn=true 那份事实，因而一张
// 窗都不建，而不是当空多出一扇」。2026-10-06 改判之后这一钉比原来更硬：先后写反的表现
// 从「多一扇看不见的窗」换成「多一扇看得见的窗」，直接推翻那条不许凭空放窗的裁定。
// 这就是本轮唯一一处「顺序错了没人说话」的接线，所以它得有自己的判据，
// 而不是夹在上面那张表里。
func TestPlanFacesOrderTrayBeforeWindow(t *testing.T) {
	body := funcBody(t, codeOf(t, "desktop_flags.go"), "planFaces")
	iTray := strings.Index(body, "resolveTrayFlag(")
	iWindow := strings.Index(body, "resolveWindowFace(")
	if iTray < 0 || iWindow < 0 {
		t.Fatalf("判据认不出：托盘=%d 窗口=%d", iTray, iWindow)
	}
	if iTray > iWindow {
		t.Error("窗口先于托盘定：托盘的默认没递进 launchFacts，裸启动会两张脸都开")
	}
	// 递进去的必须是刚算出来的那个**结果**，不是命令行上写没写过 --tray。
	if !regexp.MustCompile(`trayOn:\s*trayOn\b`).MatchString(body) {
		t.Errorf("launchFacts.trayOn 不吃托盘结果：%s", body)
	}
}

// TestWindowDefaultWiringFeedsBothArgVectors 静态围栏：那条默认必须吃到**摘之前**与
// **摘之后**两份参数，而且要排在冒烟分派之前。
//
// 这一格是整个功能里唯一「填错也编译得过、单测也照样绿」的接线：planFaces 是纯函数，
// 上面那张表怎么改它都能绿；只有 impl.go 把 args 与 rest 递反了，用户显式那句才会失效。
// 现在的形状比 #49 那一版少一个失效方向（written 与取值出自同一趟遍历，递错切片这件事
// 没有对应的代码形状了），剩下的三个仍然逐个钉：
//   - `currentHostFacts(len(rest) == 0)` —— 递 args 则桌面开关自己把自己挤成「带了参数」；
//   - `facts.resides = !smoke` —— 去掉它，冒烟模式会被套上默认脸，界面上多出一句谎；
//     留着它但**挪到 planFaces 之后**是同一句谎，而只有下面第五钉看得见先后；
//   - `planFaces(faceRequest{tray: trayReq, window: windowReq` —— 两个读数给反或给漏，
//     纯函数看不出来，屏幕上却是两张脸之一永远关不掉。
//
// 新增的第六钉是「判定只许有一处出处」的形状钉：那份判定结果必须**整体**递给 runServe，
// 而不是在 Run 里拆成两个 bool 再往下递。它原来那条行为失效面（拆了之后「隐藏」那一格在
// 传递路上丢了）随 2026-10-06 那次删格一起没了 —— 今天两种取值只有 startsVisible 一个读者，
// 拆开递与整体递在屏幕上没有区别。留着的理由是归属：一旦 runServe 手里没有 facePlan，
// 它要区分任何「这张脸与默认不同」的事就只能在本地重算，而 #82 那类事故（同一个问题两条
// 路径各算一遍）正是从这里开始的。台账里它记成一格**须绿**的结构性判据，不算行为覆盖面。
func TestWindowDefaultWiringFeedsBothArgVectors(t *testing.T) {
	src := codeOf(t, "impl.go")

	call := regexp.MustCompile(`plan\s*:=\s*planFaces\(`)
	if n := len(call.FindAllStringIndex(src, -1)); n != 1 {
		t.Fatalf("planFaces 的调用点是 %d 处，应为 1（两处赋默认迟早分叉）", n)
	}
	at := call.FindStringIndex(src)[0]
	// 只取这一条语句本身：跨行赋值按右括号收口，免得把紧邻的冒烟分支也圈进来。
	stmt := src[at:]
	if cut := strings.Index(stmt, "\n\t})\n"); cut > 0 {
		stmt = stmt[:cut]
	}

	for _, need := range []*regexp.Regexp{
		regexp.MustCompile(`tray:\s*trayReq\b`),
		regexp.MustCompile(`window:\s*windowReq\b`),
		regexp.MustCompile(`facts:\s*facts\b`),
	} {
		if !need.MatchString(stmt) {
			t.Errorf("那条默认里没有 %s：这一格错了，纯函数的用例全绿而真机行为相反", need)
		}
	}
	if !regexp.MustCompile(`facts\s*:=\s*currentHostFacts\(\s*len\(\s*rest\s*\)\s*==\s*0\s*\)`).MatchString(src) {
		t.Error("宿主事实不再用摘完之后的 rest 判裸：桌面开关会把自己挤成「带了参数」，双击以外的桌面形状全不开窗")
	}
	if !regexp.MustCompile(`facts\.resides\s*=\s*!smoke\b`).MatchString(src) {
		t.Error("冒烟模式没有被排除在默认之外：跑完就退的那一次会被算成要挂图标、要开窗")
	}
	// 反向：托盘的默认不能再从 args 读（rest 里已经没有 --tray 了）。
	if regexp.MustCompile(`currentHostFacts\(\s*len\(\s*args\b`).MatchString(src) {
		t.Error("「裸不裸」读的是摘之前的 args：桌面开关自己会把自己挤成「带了参数」")
	}
	// 默认只在 planFaces 这一处；谁再直接叫托盘/窗口那两张判据，两张脸的先后就分叉了。
	for _, direct := range []string{"resolveTrayFlag(", "resolveWindowFace("} {
		if strings.Contains(src, direct) {
			t.Errorf("impl.go 里出现了绕过 planFaces 的 %s：那张先后表要有第二份出处", direct)
		}
	}
	// 第六钉：判定结果**整体**往下递，中间不许被拆成两个裸 bool 再拼回去。
	if !regexp.MustCompile(`return s\.runServe\(rest,\s*plan\)`).MatchString(src) {
		t.Error("runServe 不再吃整份 facePlan：判定结果在传递路上被拆成了裸 bool，runServe 想要区分形状只能本地重算")
	}

	// 顺序五钉：摘开关 → 改冒烟那份事实 → 定默认 → 冒烟分派 → runServe。
	// 摘开关那一钉按**语句形状**取位置（不是 strings.Index 的原文匹配）：那条语句被 gofmt 拆行、
	// 或左边多一个变量，都不该让整格以「接线认不出」收场 —— 红的应该是「它吃错了切片」那句话。
	winStrip := regexp.MustCompile(`windowReq,\s*rest,\s*err\s*:=\s*windowRequest\(\s*rest\s*\)`).FindStringIndex(src)
	if winStrip == nil {
		t.Fatal("找不到「windowRequest 吃 rest」那一条：--tray 摘完之后没人再摘 --window，" +
			"残留的开关会跟着进配置层，而 rest 也不再是「摘完桌面开关的那一份」")
	}
	strip := winStrip[0]
	smoke := strings.Index(src, "if smoke {")
	serve := strings.Index(src, "return s.runServe(rest, plan)")
	if strip < 0 || smoke < 0 || serve < 0 {
		t.Fatalf("接线认不出：摘=%d 冒烟=%d runServe=%d", strip, smoke, serve)
	}
	if strip > at {
		t.Errorf("定默认排在摘开关之前（%d/%d）：windowReq 此刻还没有值", at, strip)
	}
	if at > smoke {
		t.Errorf("定默认排在冒烟分派之后（%d/%d）：冒烟那一支拿到的是没有默认的读数", at, smoke)
	}
	if at > serve {
		t.Errorf("定默认排在 runServe 之后：窗口开关早就被用掉了")
	}
	// 第五钉，也是搬家时漏掉的那一钉：`facts.resides = !smoke` 必须排在 planFaces **之前**。
	// 这两句现在挨着写，而先后交换在编译与纯函数用例里都看不出来 —— facts 照样填好、
	// planFaces 照样返回一张脸，只有冒烟那一次拿到的是 resides=true 的那份事实。
	// 表现是屏幕上多出两句用户一个字也没提过的「--tray / --window 在冒烟模式下不生效」。
	// #49 那一版这两句是被 `if !smoke {` 的括号包在一起的，括号一拆，先后就没人守了（台账 N5 实测）。
	res := regexp.MustCompile(`facts\.resides\s*=\s*!smoke`).FindStringIndex(src)
	if res == nil {
		t.Fatal("取不到 resides 那一格的位置：下面那条先后判据无从下手")
	}
	if res[0] > at {
		t.Errorf("resides 排在 planFaces 之后（%d/%d）：默认吃的是没被冒烟改过的那份事实", res[0], at)
	}
}

// TestShellBuiltPortIsUsedOnlyForTheDefault 反向围栏：`desktop.ShellBuilt()` 在本包只有一处
// 调用点，而且不在降级那一段里。
//
// 「这次的构建带不带壳」与「这次能不能真开出窗口」是两件事：后者由 openWindow 按
// ErrUnsupported / ErrNoWebView2 现场回答，而那句话只有在**真的尝试过**之后才说得出。
// 拿前者去短路后者，用户看到的就变成「什么都不发生」—— 而那正是 #48 要消掉的那一种。
//
// 扫的是整包而不是某个文件：这份事实自 #68 起由 desktop_flags.go 的 currentHostFacts 取
// （两个入口共用），钉死在 impl.go 上只会得到「搬家即红」。判「唯一出处」的围栏必须自带
// 扫描根，否则它守的是文件名而不是调用点。
func TestShellBuiltPortIsUsedOnlyForTheDefault(t *testing.T) {
	var hits []string
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("列不出本包文件，这一格扫不动（空集算红）：%v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if n := strings.Count(codeOf(t, name), "desktop.ShellBuilt()"); n > 0 {
			hits = append(hits, fmt.Sprintf("%s×%d", name, n))
		}
	}
	if len(hits) != 1 || hits[0] != "desktop_flags.go×1" {
		t.Errorf("desktop.ShellBuilt() 的调用点是 %v，应为 [desktop_flags.go×1]（唯一一份宿主事实的取处）", hits)
	}
	// 那一处必须真的在 currentHostFacts 里，而且**吃到收尾那个逗号**：只判「表达式在场」的话，
	// `shellBuilt: desktop.ShellBuilt() || true,` 这一种「看着还在、实际恒真」的改写照样绿 ——
	// 台账 N3 第一轮就是这么绿的（那时它写成常量 true，先炸的是编译器的未用导入）。
	body := funcBody(t, codeOf(t, "desktop_flags.go"), "currentHostFacts")
	if !regexp.MustCompile(`shellBuilt:\s*desktop\.ShellBuilt\(\),`).MatchString(body) {
		t.Error("currentHostFacts 里那一格不再是「只取 ShellBuilt」：构建形状被恒真式盖住，登记项里的默认会跟着错")
	}
	cli := codeOf(t, "window_cli.go")
	if strings.Contains(cli, "ShellBuilt") {
		t.Error("开窗那条路自己查起构建形状：开不出来时该说的是现场那句解释，不是构建标签")
	}
}
