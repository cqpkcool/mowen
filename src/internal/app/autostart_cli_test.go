package app

import (
	"os"
	"strings"
	"testing"
)

func mustReadAppFile(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读 %s 失败: %v", name, err)
	}
	// 折行尾只住在 fenceText 一处（见本包 fence_line_ending_test.go），这里只管读。
	return fenceText(string(src))
}

// autostartSwitchBlock 切出「按动作分派」那一个 switch 的整块（含它自己的收尾花括号）。
//
// 入参必须是 fenceText 折过行尾的正文（同族口径见 `internal/chat/chat_producing_window_test.go:399`
// 与 `internal/agent/impl/fence_line_ending_test.go`）。切不出来时回空串，由调用方判红。
func autostartSwitchBlock(src string) string {
	start := strings.Index(src, "switch mode {")
	if start < 0 {
		return ""
	}
	body := src[start:]
	end := strings.Index(body, "\n\t}\n")
	if end < 0 {
		return ""
	}
	return body[:end+len("\n\t}\n")]
}

// 开机自启的三条动作都必须在「不碰数据库、不抢单实例锁、不起监听」的前提下完成。
// 这条界限最值得钉：用户在服务开着的时候改登录项是最自然的用法，
// 一旦登记命令走了服务启动路径，就会被自己的锁挡回来，或被 ResumeAll 牵连去跑任务。
func TestAutostartCommandStaysOffTheServerPath(t *testing.T) {
	src := mustReadAppFile(t, "autostart_cli.go")
	for _, banned := range []string{
		"instancelock.",
		"Build(config",
		".Server.Start",
		// 走服务模式 = 开库、抢锁、驻留 —— 登记命令一条都不该碰。
		// 两种拼法都要禁：这个方法在自优化回合里从 RunServe 改成了未导出的 runServe，
		// 只钉大写的那一条从改名那天起就再没咬过任何东西（变异台账 AC5 把它照出来）。
		"RunServe(", "runServe(",
		"common.SetLogDir",
		"e2erun.SetDataRoot",
		"ResumeAll",
	} {
		if strings.Contains(src, banned) {
			t.Errorf("开机自启命令里不该出现 %s（它只是登记，不是起服务）", banned)
		}
	}
	for _, required := range []string{
		"autostart.CurrentTarget()",
		"autostart.CurrentEntry(",
		"autostart.Supported(target)",
		"autostart.Status(target, entry)",
		"config.RootDir()",
		"--port=",
		// 端口必须取 portOf（命令行 > MOWEN_PORT > 配置）。只写 config.Port() 时，
		// 带 --port 启动会登记成一个没人监听的口 —— e2e/run_autostart.sh 实测抓过这条。
		"portOf(args, config.Port())",
	} {
		if !strings.Contains(src, required) {
			t.Errorf("RunAutostart 缺 %s", required)
		}
	}
}

// 只有显式 enable/disable 才允许写注册表：status 与任何拼错的动作都必须一行都不写。
func TestAutostartWritesOnlyOnExplicitAction(t *testing.T) {
	src := mustReadAppFile(t, "autostart_cli.go")
	body := autostartSwitchBlock(src)
	if body == "" {
		t.Fatal("RunAutostart 里切不出按动作分派的那块（没有 switch mode，或收尾花括号不在预期形状上）")
	}
	for _, frag := range []string{`case "enable":`, "autostart.Enable(target, entry)", `case "disable":`, "autostart.Disable(target, entry)"} {
		if !strings.Contains(body, frag) {
			t.Errorf("动作分派块缺 %s", frag)
		}
	}
	if n := strings.Count(src, "autostart.Enable("); n != 1 {
		t.Errorf("Enable 只该被调用一次，实得 %d 次", n)
	}
	if n := strings.Count(src, "autostart.Disable("); n != 1 {
		t.Errorf("Disable 只该被调用一次，实得 %d 次", n)
	}
	// 三条动作都要回读后再报：Enable 返回 nil 不等于登记真的落上了
	if strings.Index(src, "switch mode {") > strings.Index(src, "autostart.Status(target, entry)") {
		t.Error("回读应在动作之后")
	}
}

func TestAutostartDispatchHappensBeforeServeModes(t *testing.T) {
	src := mustReadAppFile(t, "impl.go")
	i := strings.Index(src, "func (s *serverApp) Run(args []string) int {")
	if i < 0 {
		t.Fatal("找不到 Run")
	}
	run := src[i:]
	if end := strings.Index(run, "\n}\n"); end >= 0 {
		run = run[:end]
	}
	disp := strings.Index(run, "autostartRequest(args)")
	if disp < 0 {
		t.Fatal("Run 里没有 --autostart 分派")
	}
	// 必须在冒烟判定之前：--autostart 与 --smoke 同时出现时不该起任何服务
	smoke := strings.Index(run, "smoke := false")
	if smoke < 0 || disp > smoke {
		t.Error("--autostart 分派要放在 serve/smoke 分派之前")
	}
	if !strings.Contains(run, "s.RunAutostart(mode, rest)") {
		t.Error("分派后应把剩余参数交给 RunAutostart")
	}
}

func TestAutostartRequestParsing(t *testing.T) {
	cases := []struct {
		name string
		args []string
		mode string
		rest []string
		ok   bool
	}{
		{"没带开关", []string{"--port", "8080"}, "", []string{"--port", "8080"}, false},
		{"等号写法", []string{"--autostart=status"}, "status", nil, true},
		{"两截写法", []string{"--autostart", "disable"}, "disable", nil, true},
		{"其余参数原样留下", []string{"--rootDir=D:\\d", "--autostart=enable", "--port=9000"},
			"enable", []string{"--rootDir=D:\\d", "--port=9000"}, true},
		// 空值与缺值都不能被当成「没提这个开关」而滑去起服务：那是用户最不想看到的后果
		{"值留空", []string{"--autostart="}, "", nil, true},
		{"开关后没有值", []string{"--autostart"}, "", nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mode, rest, ok := autostartRequest(c.args)
			if ok != c.ok || mode != c.mode {
				t.Fatalf("mode=%q ok=%v，期望 mode=%q ok=%v", mode, ok, c.mode, c.ok)
			}
			if !sameArgs(rest, c.rest) {
				t.Errorf("剩余参数=%v，期望 %v", rest, c.rest)
			}
		})
	}
}

func sameArgs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// 拼错动作必须当场失败：静默什么都不做，用户会以为已经启用了。
func TestAutostartUnknownModeRejected(t *testing.T) {
	for _, m := range []string{"status", "enable", "disable"} {
		if !isAutostartMode(m) {
			t.Errorf("%q 该被认出来", m)
		}
	}
	for _, m := range []string{"", "Status", "enble", "all"} {
		if isAutostartMode(m) {
			t.Errorf("%q 不该被当成合法动作", m)
		}
	}
	if rc := (&serverApp{}).RunAutostart("enble", nil); rc == 0 {
		t.Error("拼错的动作不该返回成功码")
	}
}

// 真跑一次 status：只读，且必须成功返回（这条同时兜住「本机平台被误判成不支持」）。
func TestAutostartStatusRunsReadOnly(t *testing.T) {
	if rc := (&serverApp{}).RunAutostart("status", []string{"--rootDir=" + t.TempDir()}); rc != 0 {
		t.Errorf("status 应正常返回，退出码 %d", rc)
	}
}
