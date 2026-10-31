package app

// 「命令行上没写 --window 时屏幕上要不要有一张窗」那一条默认的用例（#49 立、#68 改判、
// #95 托盘态改建隐藏窗、2026-10-06 按 wxbot 那个形状再改判一次：托盘态一张都不建、
// 2026-10-08 又改回「托盘+裸启动建隐藏窗」、2026-10-23 第五次改判：裸启动一律建**看得见**的窗，
// 隐藏那一格整族删除 —— 双击图标这个动作本身就是在说「把这个应用给我看」）。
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
// 登记一条开机必然落空的窗口」，裸启动那几格管「`server.exe --rootDir …` 是有人在配置起进程，
// 不是双击图标要看界面的人」—— 判成 windowDefaulted 的人在开机桌面上会凭空多出一扇必须手动
// 关掉的窗，而那件事只在别人开机那天看得见；托盘那两格是 2026-10-23 改判的全部内容：
// 托盘挂不挂**不再参与**窗口这一格的判定（两张脸答的是两个问题：有没有常驻把手 / 要不要现在给我看）。
// 最后几格管「用户显式写下的那句话推翻默认」，这一条是「默认」这个词唯一还能成立的条件。
func TestResolveWindowFaceShape(t *testing.T) {
	on := hostFacts{shellBuilt: true, resides: true, bare: true}
	onWithTray := hostFacts{trayPossible: true, shellBuilt: true, resides: true, bare: true}
	noShell := hostFacts{shellBuilt: false, resides: true, bare: true}
	noBare := hostFacts{shellBuilt: true, resides: true, bare: false}
	cases := []struct {
		name              string
		written, explicit bool
		f                 hostFacts
		want              windowFace
	}{
		{"显式要窗口（带参数）", true, true, noBare, windowFlagged},
		{"显式要窗口（无壳构建也照写，让它在现场报错）", true, true, hostFacts{}, windowFlagged},
		{"显式要窗口，且托盘也开着 → 两张脸都要", true, true, onWithTray, windowFlagged},
		{"显式不要窗口 + 带壳裸启动 → 一张都不建", true, false, on, windowNone},
		{"带壳 + 裸启动 → 开一张看得见的窗（2026-10-23 的裁定）", false, false, on, windowDefaulted},
		{"托盘也按默认挂着，同样是看得见的窗（托盘不再参与这一格）", false, false, onWithTray, windowDefaulted},
		{"带壳但带了参数 → 不开（脚本 / 登录项那一种）", false, false, noBare, windowNone},
		{"裸启动但这次构建没壳 → 不开", false, false, noShell, windowNone},
		{"裸启动但不驻留（冒烟那一次）→ 不为一扇没人看见的窗付一份 WebView2",
			false, false, hostFacts{shellBuilt: true, bare: true}, windowNone},
		{"两个都不满足 → 不开", false, false, hostFacts{}, windowNone},
	}
	for _, tc := range cases {
		if got := resolveWindowFace(tc.written, tc.explicit, tc.f); got != tc.want {
			t.Errorf("%s：resolveWindowFace(%v, %v, %+v) = %v，期望 %v",
				tc.name, tc.written, tc.explicit, tc.f, got, tc.want)
		}
	}
}

// TestWindowFacePredicatesSplitScreenFromRegistration 三个取值与两个谓词的对应关系。
//
// startsVisible() 决定屏幕上是否一开始就有一张脸（以及驻留要不要泵 Wails 消息循环）；
// registers() 决定登录项里写不写 `--window`。两者必须分家：裸启动那张脸要在屏幕上，
// 却**不许**进登记项 —— 开机那条命令行不裸，把它钉进注册表就是往别人的开机桌面上放一扇窗。
// 合成一个谓词的话，两种坏法各有一边会红，而另一边静默：要么双击看不到界面，要么开机多一扇窗。
func TestWindowFacePredicatesSplitScreenFromRegistration(t *testing.T) {
	cases := []struct {
		face                     windowFace
		wantVisible, wantRegisters bool
	}{
		{windowNone, false, false},
		{windowFlagged, true, true},
		{windowDefaulted, true, false},
	}
	for _, tc := range cases {
		if got := tc.face.startsVisible(); got != tc.wantVisible {
			t.Errorf("%v.startsVisible() = %v，期望 %v", tc.face, got, tc.wantVisible)
		}
		if got := tc.face.registers(); got != tc.wantRegisters {
			t.Errorf("%v.registers() = %v，期望 %v", tc.face, got, tc.wantRegisters)
		}
	}
}

// TestRegistrationViewNeverCarriesTheBareFace 钉住「裸启动那张脸不进登记项」这一条在
// facePlan 那一层的形状 —— 上面那张表判的是 resolveWindowFace，这一格判的是它的下游读者。
//
// 为什么值得单列：registrationView 曾经递 startsVisible()，而那一版在**改判之前**是对的
// （那时托盘态压根不建窗，两张表恰好同值）。改判之后两个谓词第一次分家，抄旧的那一格
// 编译得过、上面那张表也照样绿，唯一的后果在别人的开机那天：桌面上多出一扇必须手动关掉的窗。
func TestRegistrationViewNeverCarriesTheBareFace(t *testing.T) {
	bare := planFaces(faceRequest{facts: hostFacts{trayPossible: true, shellBuilt: true, resides: true, bare: true}})
	if !bare.window.startsVisible() {
		t.Fatal("裸启动这一趟屏幕上没有窗：这一格的另一半（不登记）就成了空判据")
	}
	if got := bare.registrationView()[windowFlag]; got {
		t.Error("裸启动那张脸被算进了登记项：开机那条命令行不裸，登录项会替用户多开一扇窗")
	}
	if got := bare.registrationView()[trayFlag]; !got {
		t.Error("托盘那一格没进登记项：它与窗口那一张脸不是一回事，默认挂着就该照常登记")
	}
	flagged := planFaces(faceRequest{window: flagValue{written: true, on: true},
		facts: hostFacts{trayPossible: true, shellBuilt: true, resides: true, bare: false}})
	if got := flagged.registrationView()[windowFlag]; !got {
		t.Error("明写的 --window 没进登记项：用户写下的那一面必须被记住")
	}
}

// TestPlanFacesReadsBothFacesFromTheSameRequest 两张脸都由 planFaces 一处定，且各读各的事实。
//
// 曾经这里钉的是**先后**（窗口的默认要吃托盘的结果），2026-10-23 之后窗口不再看托盘，
// 那条接线连同它的围栏一起删了。留下来这一格钉的是另一件事：两张脸都必须出自同一个
// faceRequest —— 少递一半（例如窗口那格吃一份就地拼出来的事实）编译得过、纯函数表也照样绿，
// 而表现是「命令行上写的那一句在某一张脸上不生效」。
func TestPlanFacesReadsBothFacesFromTheSameRequest(t *testing.T) {
	body := funcBody(t, codeOf(t, "desktop_flags.go"), "planFaces")
	for _, need := range []*regexp.Regexp{
		regexp.MustCompile(`resolveTrayFlag\(r\.tray\.written, r\.tray\.on, r\.facts\)`),
		regexp.MustCompile(`resolveWindowFace\(r\.window\.written, r\.window\.on, r\.facts\)`),
	} {
		if !need.MatchString(body) {
			t.Errorf("planFaces 里没有 %s：两张脸不再吃同一份请求", need)
		}
	}
	// 反向：窗口那一格不许再从托盘的结果里取值（那正是被删掉的那条接线）。
	if strings.Contains(body, "trayOn") {
		t.Errorf("planFaces 里又出现了 trayOn：窗口那张脸重新去看托盘的结果了（%s）", body)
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
