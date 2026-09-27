// Package autostart 把「开机/登录时自动拉起 server」做成一行可查询、可撤销的登记。
//
// 为什么桌面版必须有它：PWA 装出来的图标只是浏览器快捷方式，点开的是
// http://127.0.0.1:8080 —— 没人监听就是一片「无法访问」。装完图标之后，
// 「服务在跑」仍然要靠用户每次手动双击 server.exe，那不是产品形态。
// 开机自启把这件事变成机器的默认状态，桌面图标才真的成立。
//
// 三平台登记形状完全不同（注册表一个字符串值 / launchd 一份 plist /
// XDG 一个 .desktop），所以本包把它拆成两半：
//   - BuildPlan 是纯字符串活，输入 Target+Entry、输出「该往哪写什么」，
//     在任何主机上都能对三个平台分别测（不需要 mac/linux 机器）；
//   - 真正落盘/写注册表的 store 按平台打构建标签，薄到只有十几行
//     （见 store_windows.go / store_unix.go），注册表那一半用可注入的
//     openRunKey 打桩测，测试期间绝不碰 HKCU\...\Run。
package autostart

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// Label 是登记名：注册表值名、launchd Label、.desktop 文件名都取自它。
const Label = "Mowen"

// plistLabel 是 LaunchAgent 的标识符（Apple 要求反向域名风格）。
const plistLabel = "com.mowen.server"

// 三种登记介质。Kind 决定用哪个 store 落地，也是状态输出里的可读来源。
const (
	KindRegistry     = "registry"      // windows：HKCU\...\Run 的一个字符串值
	KindLaunchAgent  = "launch-agent"  // darwin：~/Library/LaunchAgents/*.plist
	KindAutostartDir = "autostart-dir" // linux：$XDG_CONFIG_HOME/autostart/*.desktop
)

// Target 决定登记落在哪。Home/XdgConfig 由调用方注入而非在函数里现取，
// 这样三个平台的路径拼装在一台 Windows 机器上也能逐个断言。
type Target struct {
	GOOS      string
	Home      string
	XdgConfig string // 仅 linux 用；空则回落 Home/.config
}

// CurrentTarget 取本机形态。
func CurrentTarget() (Target, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Target{}, fmt.Errorf("取用户主目录失败: %w", err)
	}
	return Target{GOOS: runtime.GOOS, Home: home, XdgConfig: os.Getenv("XDG_CONFIG_HOME")}, nil
}

// Entry 是「开机后究竟要跑什么」。RootDir 单独成字段而不是混进 Args，
// 因为它是这项登记里最容易出事的一条：数据根一旦按当前工作目录解析，
// 开机时被拉起的实例就会在别人给它的工作目录里新建一个空库，
// 用户第二天看到的是一座「什么都没了」的工作区。
type Entry struct {
	ExePath string
	RootDir string
	Args    []string
}

// CurrentEntry 以「此刻这个进程」为登记对象：哪个 exe 在跑就登记哪个，
// 数据根取当前配置解析出来的那个（已是绝对路径，见 config.ResolveRootDir）。
// args 是除 --rootDir 外还要钉进登记项的参数（端口等），由调用方决定。
func CurrentEntry(rootDir string, args []string) (Entry, error) {
	exe, err := os.Executable()
	if err != nil {
		return Entry{}, fmt.Errorf("取当前可执行文件路径失败: %w", err)
	}
	return Entry{ExePath: exe, RootDir: rootDir, Args: args}, nil
}

// Plan 是待落地的登记项：介质、位置、内容，加上给人看的一句话。
type Plan struct {
	Kind     string
	Path     string // 注册表键路径，或文件绝对路径
	Value    string // 仅 registry 用（值名）
	Content  string // 要写入的值 / 文件正文
	Location string // 状态输出里的可读位置
	// Hint 是「写完还要做什么」。darwin 写 plist 并不会让本次登录就带上它，
	// 这条不提醒就等于让用户以为已经生效、重启才发现没起 —— 见 builder_file.go。
	Hint string
}

// BuildPlan 把 Entry 翻成该平台的具体登记项。纯函数：不碰注册表、不写文件、不 Stat。
func BuildPlan(t Target, e Entry) (Plan, error) {
	if err := e.validate(t.GOOS); err != nil {
		return Plan{}, err
	}
	switch t.GOOS {
	case "windows":
		return buildWindowsPlan(t, e)
	case "darwin":
		return buildDarwinPlan(t, e)
	case "linux":
		return buildLinuxPlan(t, e)
	default:
		return Plan{}, fmt.Errorf("平台 %s 不支持开机自启", t.GOOS)
	}
}

// Report 是状态查询的结果。Raw 非空但 Matches 为假是这里最有价值的一格：
// 说明登记项还在、但它指向的路径和现在不一样（换过安装目录/数据目录），
// 开机时要么起在旧目录上、要么干脆找不到文件 —— 图标变死的常见成因。
type Report struct {
	Plan       Plan
	Registered bool
	Raw        string
	Matches    bool
	// StaleExe：**登记原文里**那个可执行文件在盘上已不存在（被删或被搬走）。
	// 判的是登记指向的路径，不是当前进程自己的路径 —— 后者恒在盘上（我们正在跑它），
	// 拿它去判就等于这条警告永远不会响，而那正是本项功能要抓的死图标。
	StaleExe bool
}

// Describe 给 CLI 一行结论。Status/Enable/Disable 之后都可以拿它说话，
// 免得三处各写一遍「已启用/未启用」的措辞而口径分叉。
//
// 报的是库里「此刻的现值」（Raw），不是「我以为会写什么」—— 两者不一致时
// 用户更需要看见前者，那才是开机时真正会被执行的一条。
func (r Report) Describe() string {
	if !r.Registered {
		return "未登记：开机后不会自动启动"
	}
	line := "已登记：" + r.Plan.Location
	if d := displayLine(r.Plan.Kind, r.Raw); d != "" {
		line += " → " + d
	}
	if !r.Matches {
		line += "\n  与当前配置不一致（当前应为：" + displayLine(r.Plan.Kind, r.Plan.Content) + "）"
	}
	if r.StaleExe {
		line += "\n  警告：登记指向的可执行文件已不在盘上，开机不会起来"
	}
	return line
}

// Display 是这条登记里给人看的那一行：注册表的整条命令行，或 .desktop 的 Exec 值。
// plist 是整份 XML，塞进一行没法读，那种情况返回空串（界面据此只显示位置）。
func (p Plan) Display() string { return displayLine(p.Kind, p.Content) }

// displayLine 从一段登记内容里挑出给人看的那一行。plist 是整份 XML，
// 塞进一行结论里没法读，那种情况只报位置。
func displayLine(kind, content string) string {
	switch kind {
	case KindRegistry:
		return content
	case KindAutostartDir:
		for _, line := range strings.Split(content, "\n") {
			if strings.HasPrefix(line, "Exec=") {
				return strings.TrimPrefix(line, "Exec=")
			}
		}
	}
	return ""
}

// Status 读当前登记，不写任何东西。未登记时 Registered=false、err=nil。
func Status(t Target, e Entry) (Report, error) {
	plan, err := BuildPlan(t, e)
	if err != nil {
		return Report{}, err
	}
	raw, ok, err := useStore(plan.Kind).Lookup(plan)
	if err != nil {
		return Report{}, err
	}
	r := Report{Plan: plan, Registered: ok, Raw: raw, Matches: ok && raw == plan.Content}
	if ok {
		// 只判登记里读得出的路径：读不出来就当不知道（StaleExe=false），
		// 拿当前进程自己的 exe 去判是恒假警报 —— 那个文件当然在，我们正在跑它。
		if exe := registeredExe(plan.Kind, raw); exe != "" {
			r.StaleExe = !pathExists(exe)
		}
	}
	return r, nil
}

// Enable 写入登记（幂等：内容已一致则原样留着，不重复写）。
//
// 拒绝登记一个此刻不存在的 exe —— 那条登记开机时不会报错，只会安静地什么都不发生。
func Enable(t Target, e Entry) error {
	plan, err := BuildPlan(t, e)
	if err != nil {
		return err
	}
	if !pathExists(e.ExePath) {
		return fmt.Errorf("可执行文件不存在，不予登记: %s", e.ExePath)
	}
	raw, ok, err := useStore(plan.Kind).Lookup(plan)
	if err != nil {
		return err
	}
	if ok && raw == plan.Content {
		return nil
	}
	return useStore(plan.Kind).Save(plan)
}

// Disable 撤销登记。本来就没有登记项时返回 nil（重复禁用不是错误）。
func Disable(t Target, e Entry) error {
	plan, err := BuildPlan(t, e)
	if err != nil {
		return err
	}
	return useStore(plan.Kind).Remove(plan)
}

// Supported 报告本机平台是否有开机自启形态（供 CLI 给出「本平台没有这项能力」的实话）。
func Supported(t Target) bool {
	switch t.GOOS {
	case "windows", "darwin", "linux":
		return true
	}
	return false
}

// store 是登记介质的读写口；实现按平台打标签，每个平台上只有本机那一种。
type store interface {
	Save(Plan) error
	Lookup(Plan) (string, bool, error)
	Remove(Plan) error
}

// useStore 是落盘口的可换装地点：Status/Enable/Disable 都经它，测试对着假 store
// 把三态与幂等测完，一次都不碰真注册表 / 真 LaunchAgents 目录。
var useStore = storeFor

// unsupportedStore：拿着别的平台的方案来落地时的实话。
// 走到这里说明调用方把 Target.GOOS 填错了 —— 静默写成文件反而更难查。
type unsupportedStore struct {
	kind string
	why  string
}

func (s unsupportedStore) Save(Plan) error {
	return fmt.Errorf("本平台无法写入 %s 类型的登记：%s", s.kind, s.why)
}

func (s unsupportedStore) Lookup(Plan) (string, bool, error) {
	return "", false, fmt.Errorf("本平台无法读取 %s 类型的登记：%s", s.kind, s.why)
}

func (s unsupportedStore) Remove(Plan) error {
	return fmt.Errorf("本平台无法撤销 %s 类型的登记：%s", s.kind, s.why)
}

func (e Entry) validate(goos string) error {
	if strings.TrimSpace(e.ExePath) == "" {
		return fmt.Errorf("可执行文件路径为空，无法登记开机自启")
	}
	if !isAbs(goos, e.ExePath) {
		return fmt.Errorf("可执行文件路径必须是绝对路径，当前为: %s", e.ExePath)
	}
	if strings.TrimSpace(e.RootDir) == "" {
		return fmt.Errorf("数据根目录为空，无法登记开机自启")
	}
	// 相对数据根在这里必须拦死：开机拉起时的工作目录由系统定，不在这个终端里。
	if !isAbs(goos, e.RootDir) {
		return fmt.Errorf("数据根目录必须是绝对路径，当前为: %s", e.RootDir)
	}
	return nil
}

// LooksLikeThrowawayBuild 判断这条路径是不是「跑完就没了」的构建产物：
// go run / go build 到临时目录或 go-build 缓存里的二进制，会在下一次开机之前消失。
// 登记它等于亲手制造一枚新的死图标 —— 那正是这项功能要消灭的东西，所以两个入口
// （--autostart CLI 与 /api/desktop/autostart）都先问它一句再拒。
func LooksLikeThrowawayBuild(exePath string) bool {
	p := pathKey(exePath)
	if p == "" {
		return true
	}
	if tmp := strings.TrimSuffix(pathKey(os.TempDir()), "/"); tmp != "" && strings.HasPrefix(p, tmp+"/") {
		return true
	}
	// go run / go build 的落点形如 …/go-build3012/b001/exe/server（或缓存目录 …/go-build/…），
	// 目录名后面跟着随机后缀，所以按「某一段以 go-build 开头」判，而不是匹配整串。
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, "go-build") {
			return true
		}
	}
	return false
}

// NotPinnable 对这条 exe 给出「登记了也白登记」的实话，空串表示可以登记。
//
// 两个入口（--autostart CLI 与 /api/desktop/autostart）都问它同一句：一处改了措辞、
// 另一处还在说旧话，用户按屏幕上的话去做就发现命令行不认。
func NotPinnable(exePath string) string {
	if !LooksLikeThrowawayBuild(exePath) {
		return ""
	}
	return fmt.Sprintf("当前运行的是临时构建产物（%s），它会在下次开机前消失，不予登记；请先安装到固定目录", exePath)
}

// registeredExe 从一段登记原文里挑出「开机时会被执行的那个文件」。
// 三种介质各有各的形状（命令行 / Exec 行 / ProgramArguments 首个 string），
// 读不出来就返回空串，由调用方按「不知道」处理 —— 不许拿别的路径顶上。
func registeredExe(kind, raw string) string {
	switch kind {
	case KindRegistry:
		return firstExeToken(raw)
	case KindAutostartDir:
		for _, line := range strings.Split(raw, "\n") {
			if strings.HasPrefix(line, "Exec=") {
				return firstExeToken(strings.TrimPrefix(line, "Exec="))
			}
		}
	case KindLaunchAgent:
		// ProgramArguments 数组里的第一个 <string> 就是被拉起的程序
		rest := raw
		if i := strings.Index(rest, "<key>ProgramArguments</key>"); i >= 0 {
			rest = rest[i:]
		} else {
			return ""
		}
		if s := firstPlistString(rest); s != "" {
			return unescapeXML(s)
		}
	}
	return ""
}

// firstExeToken 取命令行的第一个词，尊重引号：带空格的路径整段都在引号里。
func firstExeToken(line string) string {
	s := strings.TrimSpace(line)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		if i := strings.Index(s[1:], `"`); i >= 0 {
			return s[1 : 1+i]
		}
		return "" // 只有前引号的残缺登记：读不出来，别硬猜
	}
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i]
	}
	return s
}

// firstPlistString 取一段 plist 里第一个 <string> 节点的内容。
func firstPlistString(s string) string {
	i := strings.Index(s, "<string>")
	if i < 0 {
		return ""
	}
	rest := s[i+len("<string>"):]
	j := strings.Index(rest, "</string>")
	if j < 0 {
		return ""
	}
	return rest[:j]
}

func unescapeXML(s string) string {
	for _, pair := range [][2]string{{"&lt;", "<"}, {"&gt;", ">"}, {"&quot;", `"`}, {"&apos;", "'"}, {"&amp;", "&"}} {
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}

// pathKey 把路径折成「可跨平台比较」的小写正斜杠形态（本机大小写不敏感，
// 且注册表里存的是反斜杠，比对前都得先归一）。
func pathKey(p string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
}

// isAbs 按「目标平台」的路径规则判断绝对性 —— 不能用 filepath.IsAbs：
// 在 Windows 主机上构造 mac/linux 的方案时，它会把 /Applications/... 判成相对路径。
func isAbs(goos, p string) bool {
	if goos == "windows" {
		if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
			return true
		}
		return strings.HasPrefix(p, `\\`) // UNC
	}
	return strings.HasPrefix(p, "/")
}

// joinPath 同上：按目标平台的分隔符拼路径，而不是本机 filepath.Join。
func joinPath(goos string, parts ...string) string {
	sep := "/"
	if goos == "windows" {
		sep = `\`
	}
	return strings.Join(parts, sep)
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
