package autostart

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// --- 方案构造：纯字符串，三个平台在任何主机上都测得到 ---

func winEntry() Entry {
	return Entry{ExePath: `D:\Apps\Mowen\server.exe`, RootDir: `D:\Data\.mowen`}
}

func TestWindowsPlanIsRegistryValueWithQuotedExe(t *testing.T) {
	tg := Target{GOOS: "windows", Home: `C:\Users\alen`}
	p, err := BuildPlan(tg, winEntry())
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if p.Kind != KindRegistry || p.Value != Label {
		t.Errorf("介质/值名不对: kind=%s value=%s", p.Kind, p.Value)
	}
	if p.Path != runKeyPath {
		t.Errorf("键路径不对: %s", p.Path)
	}
	// exe 带引号（Program Files 一类空格目录），--rootDir 必须是绝对路径内联值
	if want := `"D:\Apps\Mowen\server.exe" --rootDir=D:\Data\.mowen`; p.Content != want {
		t.Errorf("命令行不对\n got = %s\nwant = %s", p.Content, want)
	}
	if !strings.Contains(p.Location, `HKCU\`) {
		t.Errorf("Location 缺 HKCU 前缀（用户要去注册表里核对）: %s", p.Location)
	}
}

func TestWindowsPlanQuotesOnlyWhatNeedsIt(t *testing.T) {
	e := winEntry()
	e.Args = []string{"--port=8080", `--tag=a b`, `--note=x"y`}
	p, err := BuildPlan(Target{GOOS: "windows"}, e)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if !strings.HasSuffix(p.Content, ` --port=8080 "--tag=a b" "--note=x\"y"`) {
		t.Errorf("参数引号不对: %s", p.Content)
	}
}

// 绝对数据根是这项登记里最要紧的一条：Run 键没有「工作目录」字段，
// 登录时系统给的 cwd 不确定，相对数据根会在那儿新建一座空库。
func TestRelativeInputsRejected(t *testing.T) {
	cases := []struct {
		name string
		e    Entry
		want string
	}{
		{"相对数据根", Entry{ExePath: `D:\a\server.exe`, RootDir: ".mowen"}, "数据根目录必须是绝对路径"},
		{"相对 exe", Entry{ExePath: `server.exe`, RootDir: `D:\Data\.mowen`}, "可执行文件路径必须是绝对路径"},
		{"空 exe", Entry{RootDir: `D:\Data\.mowen`}, "可执行文件路径为空"},
		{"空数据根", Entry{ExePath: `D:\a\server.exe`}, "数据根目录为空"},
	}
	for _, c := range cases {
		if _, err := BuildPlan(Target{GOOS: "windows"}, c.e); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 期望含 %q，实得 %v", c.name, c.want, err)
		}
	}
}

// isAbs 必须按「目标平台」判，不能用 filepath.IsAbs：
// 在 Windows 主机上生成 mac 方案时，后者会把 /Applications/... 判成相对路径。
func TestAbsCheckFollowsTargetPlatform(t *testing.T) {
	yes := []struct{ goos, p string }{
		{"darwin", "/Applications/Mowen/server"},
		{"linux", "/opt/mowen/server"},
		{"windows", `C:\Apps\server.exe`},
		{"windows", `D:/Apps/server.exe`},
		{"windows", `\\nas\share\server.exe`},
	}
	for _, c := range yes {
		if !isAbs(c.goos, c.p) {
			t.Errorf("%s 下 %s 应判绝对", c.goos, c.p)
		}
	}
	no := []struct{ goos, p string }{
		{"darwin", `C:\Apps\server.exe`},
		{"darwin", "Apps/server"},
		{"windows", "/server.exe"},
		{"windows", `C:server.exe`}, // 盘符当前目录，不是绝对路径
	}
	for _, c := range no {
		if isAbs(c.goos, c.p) {
			t.Errorf("%s 下 %s 不该判绝对", c.goos, c.p)
		}
	}
}

func TestDarwinPlanIsLaunchAgentPlist(t *testing.T) {
	tg := Target{GOOS: "darwin", Home: "/Users/alen"}
	e := Entry{ExePath: "/Applications/Mowen/server", RootDir: "/Users/alen/data/.mowen"}
	p, err := BuildPlan(tg, e)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if p.Path != "/Users/alen/Library/LaunchAgents/com.mowen.server.plist" {
		t.Errorf("plist 路径不对: %s", p.Path)
	}
	for _, frag := range []string{
		"<key>Label</key>",
		"<key>RunAtLoad</key>",
		"<true/>",
		"<string>/Applications/Mowen/server</string>",
		"<string>--rootDir=/Users/alen/data/.mowen</string>",
		"<key>WorkingDirectory</key>",
	} {
		if !strings.Contains(p.Content, frag) {
			t.Errorf("plist 缺 %q:\n%s", frag, p.Content)
		}
	}
	// 见 builder_file.go：那两个键要求目录此刻存在，首次开机反而起不来
	if strings.Contains(p.Content, "StandardOutPath") {
		t.Error("plist 不该设 StandardOutPath")
	}
	// 写文件不等于本次登录生效，必须给 launchctl 那句话
	if !strings.Contains(p.Hint, "launchctl bootstrap") {
		t.Errorf("plist 缺立即生效的提示: %s", p.Hint)
	}
}

func TestDarwinPlanEscapesXML(t *testing.T) {
	tg := Target{GOOS: "darwin", Home: "/Users/a<b"}
	e := Entry{ExePath: "/Applications/Mowen/server", RootDir: "/Users/a<b/data&x"}
	p, err := BuildPlan(tg, e)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if strings.Contains(p.Content, "<b") || !strings.Contains(p.Content, "&lt;b") {
		t.Errorf("路径里的尖括号没转义:\n%s", p.Content)
	}
	if !strings.Contains(p.Content, "data&amp;x") {
		t.Errorf("路径里的 & 没转义:\n%s", p.Content)
	}
	// & 必须先转，否则刚生成的 &lt; 会被二次转义
	if strings.Contains(p.Content, "&amp;lt;") {
		t.Error("转义顺序错了，出现双重转义")
	}
}

func TestLinuxPlanUsesXdgConfigAndQuotes(t *testing.T) {
	tg := Target{GOOS: "linux", Home: "/home/alen", XdgConfig: "/xdg/custom"}
	e := Entry{ExePath: "/opt/mowen app/server", RootDir: "/home/alen/my data/.mowen"}
	p, err := BuildPlan(tg, e)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if p.Path != "/xdg/custom/autostart/mowen.desktop" {
		t.Errorf("没优先用 XdgConfig: %s", p.Path)
	}
	if want := `Exec="/opt/mowen app/server" "--rootDir=/home/alen/my data/.mowen"`; !strings.Contains(p.Content, want) {
		t.Errorf("带空格的 exe/数据根没加引号\nwant 含: %s\ngot:\n%s", want, p.Content)
	}
	for _, frag := range []string{"[Desktop Entry]", "Type=Application", "Terminal=false", "X-GNOME-Autostart-Enabled=true"} {
		if !strings.Contains(p.Content, frag) {
			t.Errorf(".desktop 缺 %q:\n%s", frag, p.Content)
		}
	}
	// 桌面环境的 Exec 不经 shell，$ 与反引号要按规范转义，否则会被展开执行
	e2 := e
	e2.Args = []string{"--note=$HOME`id`"}
	p2, err := BuildPlan(tg, e2)
	if err != nil {
		t.Fatalf("BuildPlan(args): %v", err)
	}
	if !strings.Contains(p2.Content, `\$HOME\`+"`"+`id`) {
		t.Errorf("$ 或反引号没转义:\n%s", p2.Content)
	}
}

func TestLinuxPlanDefaultsToHomeConfig(t *testing.T) {
	tg := Target{GOOS: "linux", Home: "/home/alen"}
	e := Entry{ExePath: "/opt/mowen/server", RootDir: "/home/alen/.mowen"}
	p, err := BuildPlan(tg, e)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if p.Path != "/home/alen/.config/autostart/mowen.desktop" {
		t.Errorf("缺 XdgConfig 时应回落 ~/.config: %s", p.Path)
	}
	if !strings.Contains(p.Content, "Exec=/opt/mowen/server --rootDir=/home/alen/.mowen\n") {
		t.Errorf("无空格时不该加引号:\n%s", p.Content)
	}
}

func TestUnknownPlatformHasNoAutostartShape(t *testing.T) {
	e := Entry{ExePath: "/srv/server", RootDir: "/srv/data"}
	if _, err := BuildPlan(Target{GOOS: "plan9", Home: "/n"}, e); err == nil {
		t.Fatal("未知平台不该给出方案")
	}
	if Supported(Target{GOOS: "plan9"}) {
		t.Error("Supported 应如实说没有")
	}
	for _, goos := range []string{"windows", "darwin", "linux"} {
		if !Supported(Target{GOOS: goos}) {
			t.Errorf("%s 应支持", goos)
		}
	}
}

func TestFileBackedPlatformsNeedHome(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		_, err := BuildPlan(Target{GOOS: goos}, Entry{ExePath: "/srv/server", RootDir: "/srv/data"})
		if err == nil || !strings.Contains(err.Error(), "主目录为空") {
			t.Errorf("%s 空主目录应报错，实得 %v", goos, err)
		}
	}
}

// --- 状态/启用/撤销：对着假 store 测，一次都不碰真注册表 ---

func TestStatusAndEnableAgainstStore(t *testing.T) {
	fake := newFakeStore()
	swapStore(t, fake)
	tg, e := hostTarget(t), hostEntry(t)

	r, err := Status(tg, e)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Registered || r.Matches {
		t.Errorf("初始应未登记: %+v", r)
	}
	if !strings.Contains(r.Describe(), "未登记") {
		t.Errorf("未登记时的结论不对: %s", r.Describe())
	}
	if fake.writes != 0 {
		t.Errorf("Status 只读不写，写次数=%d", fake.writes)
	}

	if err := Enable(tg, e); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if fake.writes != 1 {
		t.Errorf("首次启用应写一次，实得 %d", fake.writes)
	}
	r, err = Status(tg, e)
	if err != nil || !r.Registered || !r.Matches {
		t.Fatalf("登记后应一致: %+v err=%v", r, err)
	}
	if err := Enable(tg, e); err != nil {
		t.Fatalf("重复 Enable: %v", err)
	}
	if fake.writes != 1 {
		t.Errorf("内容一致时不该再写，写次数=%d", fake.writes)
	}

	// 换安装目录后旧登记还在、指向别处：必须报成「已登记但与当前配置不一致」。
	// 这正是「没删旧自启项、开机起了个不存在的路径」那条死图标成因。
	moved := e
	moved.ExePath = filepath.Join(filepath.Dir(e.ExePath), "other.exe")
	moved.RootDir = filepath.Join(filepath.Dir(e.RootDir), "other-data")
	r, err = Status(tg, moved)
	if err != nil {
		t.Fatalf("Status(moved): %v", err)
	}
	if !r.Registered || r.Matches {
		t.Errorf("路径变更后应 Registered&&!Matches: %+v", r)
	}
	if !strings.Contains(r.Describe(), "不一致") {
		t.Errorf("结论该说不一致: %s", r.Describe())
	}
	// 老位置的 exe 此刻**还在盘上**：这只是一条指向旧目录的登记，开机照样起得来，
	// 所以绝不能报成「起不来」。上一版实现拿当前进程自己的 exe 去判，这里就会误报。
	if r.StaleExe {
		t.Errorf("%s 还在盘上，只该报不一致、不该报开机起不来: %+v", e.ExePath, r)
	}
	if strings.Contains(r.Describe(), "已不在盘上") {
		t.Errorf("结论里不该有「已不在盘上」这句: %s", r.Describe())
	}

	// 用户卸载/搬走程序却没清登录项：这时登记指向的文件真没了，才是「开机不会起来」。
	if err := os.Remove(e.ExePath); err != nil {
		t.Fatalf("删掉老位置的 exe: %v", err)
	}
	if r, err = Status(tg, moved); err != nil {
		t.Fatalf("Status(moved, 老 exe 已删): %v", err)
	}
	if !r.StaleExe {
		t.Errorf("登记指向的 %s 已被删，StaleExe 应为真: %+v", e.ExePath, r)
	}
	// 字段为真不算完：给用户看的那句警告必须在结论里，否则他只知道「不一致」，
	// 不知道开机那一刻根本起不来。
	if !strings.Contains(r.Describe(), "已不在盘上") {
		t.Errorf("结论该警告 exe 已不在盘上: %s", r.Describe())
	}

	// 真的把程序装到新位置之后，Enable 才该把它登记上
	if err := os.WriteFile(moved.ExePath, []byte("stub"), 0o644); err != nil {
		t.Fatalf("写新位置的 exe 桩: %v", err)
	}
	if err := Enable(tg, moved); err != nil {
		t.Fatalf("Enable(moved): %v", err)
	}
	if r, err = Status(tg, moved); err != nil || !r.Matches || r.StaleExe {
		t.Fatalf("换目录后应重新对齐: %+v err=%v", r, err)
	}

	if err := Disable(tg, moved); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if r, err = Status(tg, moved); err != nil || r.Registered {
		t.Fatalf("禁用后应未登记: %+v err=%v", r, err)
	}
	if err := Disable(tg, moved); err != nil {
		t.Errorf("重复禁用不该报错: %v", err)
	}
}

// Enable 不能登记一个此刻不在盘上的 exe：那种登记开机时不报错，只是安静地什么都不发生。
func TestEnableRefusesMissingExe(t *testing.T) {
	fake := newFakeStore()
	swapStore(t, fake)
	tg, e := hostTarget(t), hostEntry(t)
	e.ExePath = filepath.Join(filepath.Dir(e.ExePath), "gone.exe")
	if err := Enable(tg, e); err == nil {
		t.Fatal("exe 不存在时不该登记成功")
	}
	if fake.writes != 0 {
		t.Errorf("拒了就不该有写入: %d", fake.writes)
	}
}

func TestStoreErrorsPropagate(t *testing.T) {
	fake := newFakeStore()
	fake.lookupErr = errors.New("注册表读不了")
	swapStore(t, fake)
	tg, e := hostTarget(t), hostEntry(t)
	if _, err := Status(tg, e); err == nil {
		t.Fatal("读失败必须冒泡，不能当成「未登记」继续骗用户")
	}

	fake2 := newFakeStore()
	fake2.saveErr = errors.New("没权限")
	swapStore(t, fake2)
	if err := Enable(tg, e); err == nil {
		t.Fatal("写失败必须冒泡")
	}

	fake3 := newFakeStore()
	fake3.removeErr = errors.New("删不掉")
	swapStore(t, fake3)
	if err := Disable(tg, e); err == nil {
		t.Fatal("撤销失败必须冒泡")
	}
}

// 拿着别的平台的方案来落地要报错，而不是硬往本机写点什么。
func TestForeignKindRejectedOnThisHost(t *testing.T) {
	foreign := KindRegistry
	if runtime.GOOS == "windows" {
		foreign = KindLaunchAgent
	}
	p := Plan{Kind: foreign, Path: "whatever", Value: Label}
	if err := storeFor(p.Kind).Save(p); err == nil {
		t.Errorf("本平台不该写入 %s", p.Kind)
	}
	if _, ok, err := storeFor(p.Kind).Lookup(p); ok || err == nil {
		t.Errorf("本平台不该读取 %s（且要报错，不能当未登记）", p.Kind)
	}
}

func TestDisplayLinePicksTheReadablePart(t *testing.T) {
	if got := displayLine(KindRegistry, `"C:\s.exe" --rootDir=C:\d`); got != `"C:\s.exe" --rootDir=C:\d` {
		t.Errorf("注册表该整条报出: %s", got)
	}
	desktop := "[Desktop Entry]\nExec=/opt/mowen/server --rootDir=/d/.mowen\nTerminal=false\n"
	if got := displayLine(KindAutostartDir, desktop); got != "/opt/mowen/server --rootDir=/d/.mowen" {
		t.Errorf(".desktop 只该报 Exec: %s", got)
	}
	// plist 是整份 XML，塞进一行没法读 → 只报位置
	if got := displayLine(KindLaunchAgent, "<plist><dict>...</dict></plist>"); got != "" {
		t.Errorf("plist 不该塞进行文: %s", got)
	}
}

// Plan.Display 是界面那一行要显示的文本：从「这个平台该显示的那部分」里取，
// 而不是把整份 plist 甩进一行字里（界面上那行是给用户核对路径用的）。
func TestPlanDisplayFollowsThePlanKind(t *testing.T) {
	win, err := BuildPlan(Target{GOOS: "windows"}, winEntry())
	if err != nil {
		t.Fatalf("BuildPlan(windows): %v", err)
	}
	if got := win.Display(); got != win.Content {
		t.Errorf("注册表方案该整条命令行: %s", got)
	}
	desktop, err := BuildPlan(Target{GOOS: "linux", Home: "/home/a"},
		Entry{ExePath: "/opt/mowen/server", RootDir: "/home/a/.mowen"})
	if err != nil {
		t.Fatalf("BuildPlan(linux): %v", err)
	}
	if got := desktop.Display(); got != "/opt/mowen/server --rootDir=/home/a/.mowen" {
		t.Errorf(".desktop 方案该只报 Exec 的值: %s", got)
	}
	plist, err := BuildPlan(Target{GOOS: "darwin", Home: "/Users/a"},
		Entry{ExePath: "/Applications/Mowen/server", RootDir: "/Users/a/.mowen"})
	if err != nil {
		t.Fatalf("BuildPlan(darwin): %v", err)
	}
	if got := plist.Display(); got != "" {
		t.Errorf("plist 方案不该把整份 XML 塞进一行: %s", got)
	}
}

// registeredExe 是 StaleExe 的唯一出处：三种介质形状各异，读错了就等于
// 「明明开机起不来，却报一切正常」，或反过来把一条活着的登记说成死的。
func TestRegisteredExeParsesAllThreeMedia(t *testing.T) {
	cases := []struct {
		name string
		kind string
		raw  string
		want string
	}{
		{"注册表带引号", KindRegistry, `"D:\Program Files\Mowen\server.exe" --rootDir=D:\d --port=8080`, `D:\Program Files\Mowen\server.exe`},
		{"注册表不带引号", KindRegistry, `C:\Mowen\server.exe --rootDir=D:\d`, `C:\Mowen\server.exe`},
		{"desktop 的 Exec 行", KindAutostartDir, "[Desktop Entry]\nExec=/opt/mowen/server --rootDir=/d/.mowen\nTerminal=false\n", "/opt/mowen/server"},
		{"desktop 带引号的 Exec", KindAutostartDir, "Exec=\"/opt/my dir/server\" --rootDir=/d\n", "/opt/my dir/server"},
		{"plist 的首个 string", KindLaunchAgent, "<key>ProgramArguments</key>\n\t<array>\n\t\t<string>/Applications/Mowen/server</string>\n\t\t<string>--rootDir=/Users/a/.mowen</string>\n\t</array>", "/Applications/Mowen/server"},
		{"plist 转义过的路径", KindLaunchAgent, "<key>ProgramArguments</key><array><string>/Applications/A&amp;B/server</string></array>", "/Applications/A&B/server"},
		// 读不出来的几种：一律空串，调用方按「不知道」处理，绝不拿别的路径顶上
		{"只有前引号", KindRegistry, `"C:\broken\server.exe --rootDir=D:\d`, ""},
		{"空命令行", KindRegistry, "   ", ""},
		{"没有 Exec 行", KindAutostartDir, "[Desktop Entry]\nName=Mowen\n", ""},
		{"plist 缺 ProgramArguments", KindLaunchAgent, "<key>Label</key><string>com.mowen.server</string>", ""},
		{"未知介质", "whatever", "anything", ""},
	}
	for _, c := range cases {
		if got := registeredExe(c.kind, c.raw); got != c.want {
			t.Errorf("%s: registeredExe = %q，应为 %q", c.name, got, c.want)
		}
	}
}

// 临时目录 / go-build 缓存里的 exe 不许登记：它下一次开机前就没了，
// 登记了只会制造一枚新的死图标。两个入口（CLI 与 HTTP）都靠这一条判据先拒。
func TestThrowawayBuildPathsAreRecognised(t *testing.T) {
	throwaway := []string{
		filepath.Join(os.TempDir(), "go-build3012", "b001", "exe", "server.exe"),
		`C:\Users\alen\AppData\Local\go-build\ab\abcd1234\go-build3012\b001\exe\server.exe`,
		"/var/folders/zz/T/go-build12/b001/exe/server",
		"   ",
	}
	for _, p := range throwaway {
		if !LooksLikeThrowawayBuild(p) {
			t.Errorf("%s 该被认成跑完就没的构建产物", p)
		}
	}
	for _, p := range []string{`D:\Apps\Mowen\server.exe`, "/opt/mowen/server", `\\nas\tools\mowen\server.exe`} {
		if LooksLikeThrowawayBuild(p) {
			t.Errorf("%s 是正常安装路径，不该被拒", p)
		}
	}
}

// --- 脚手架 ---

// hostTarget/hostEntry 造的是「本机绝对路径 + 真在盘上的 exe」：
// 存在性检查用的是本机文件系统，所以这两半只能跟着宿主平台走；
// 三平台的方案形状由上面的纯字符串用例覆盖。
func hostTarget(t *testing.T) Target {
	t.Helper()
	home := t.TempDir()
	return Target{GOOS: runtime.GOOS, Home: home, XdgConfig: filepath.Join(home, "xdg")}
}

func hostEntry(t *testing.T) Entry {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "server")
	if err := os.WriteFile(exe, []byte("stub"), 0o644); err != nil {
		t.Fatalf("写 exe 桩: %v", err)
	}
	return Entry{ExePath: exe, RootDir: filepath.Join(dir, "data")}
}

type fakeStore struct {
	kv        map[string]string
	writes    int
	lookupErr error
	saveErr   error
	removeErr error
}

func newFakeStore() *fakeStore { return &fakeStore{kv: map[string]string{}} }

func (f *fakeStore) Save(p Plan) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.writes++
	f.kv[p.Path+"\x00"+p.Value] = p.Content
	return nil
}

func (f *fakeStore) Lookup(p Plan) (string, bool, error) {
	if f.lookupErr != nil {
		return "", false, f.lookupErr
	}
	v, ok := f.kv[p.Path+"\x00"+p.Value]
	return v, ok, nil
}

func (f *fakeStore) Remove(p Plan) error {
	if f.removeErr != nil {
		return f.removeErr
	}
	delete(f.kv, p.Path+"\x00"+p.Value)
	return nil
}

// swapStore 把落盘口接到假 store 上：真注册表 / 真用户目录在测试里一次都不碰。
func swapStore(t *testing.T, s store) {
	t.Helper()
	old := useStore
	useStore = func(string) store { return s }
	t.Cleanup(func() { useStore = old })
}
