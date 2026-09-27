package autostart

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tempishExe 造一条「跑完就没了」的路径：go run / go build 的落点就是这个形状。
func tempishExe() string {
	return filepath.Join(os.TempDir(), "go-build3012", "b001", "exe", "server.exe")
}

// Judge 是三个入口（界面开关、--autostart CLI、系统托盘）唯一的一份判据。
// 这一格钉的就是它们**不会分叉**：分叉的表现不是报错，而是同一件事在两个地方说法不一样，
// 用户按屏幕上的话去做，命令行告诉他不行。

func goodEntry() Entry {
	return Entry{ExePath: `D:\mowen\mowen-server.exe`, RootDir: `D:\mowen\data`}
}

func TestJudgeEnableIsRefusedOnlyForAReason(t *testing.T) {
	cases := []struct {
		name       string
		port       int
		exe        string
		wantReason string // 空串 = 可以登记；非空 = 必须原样带出这一句
	}{
		{"固定端口 + 固定目录", 8080, `D:\mowen\mowen-server.exe`, ""},
		{"随机端口", 0, `D:\mowen\mowen-server.exe`, RandomPortReason},
		{"负端口", -1, `D:\mowen\mowen-server.exe`, RandomPortReason},
		{"go run 的临时构建", 8080, tempishExe(), "临时构建"},
	}
	for _, c := range cases {
		v := Judge(Target{GOOS: "windows"}, Entry{ExePath: c.exe, RootDir: `D:\mowen\data`}, Report{}, c.port)
		switch {
		case c.wantReason == "" && v.Reason != "":
			t.Errorf("%s：可以登记却给出了理由 %q", c.name, v.Reason)
		case c.wantReason != "" && v.Reason == "":
			t.Errorf("%s：不该登记，Judge 却说可以", c.name)
		case c.wantReason != "" && c.wantReason != RandomPortReason && !strings.Contains(v.Reason, c.wantReason):
			t.Errorf("%s：理由是 %q，应含 %q", c.name, v.Reason, c.wantReason)
		case c.wantReason != "" && c.wantReason == RandomPortReason && v.Reason != RandomPortReason:
			t.Errorf("%s：随机端口那句必须逐字一致（界面与 CLI 说同一句话）：%q", c.name, v.Reason)
		}
		if canEnable := v.Reason == ""; v.CanEnable != canEnable {
			t.Errorf("%s：CanEnable=%v 与 Reason=%q 不自洽", c.name, v.CanEnable, v.Reason)
		}
	}
}

// TestJudgeDisableIsAlwaysWorthDoing 是那一族里最容易被写错的一格：
// 「不能登记」不等于「不能撤销」。端口飘了、exe 是临时构建，恰恰是用户想把那条目摘掉的时候。
func TestJudgeDisableIsAlwaysWorthDoing(t *testing.T) {
	v := Judge(Target{GOOS: "windows"}, goodEntry(), Report{Registered: true}, 0)
	if v.CanEnable {
		t.Error("随机端口时 CanEnable 必须为假")
	}
	if !v.CanDisable {
		t.Error("随机端口时撤销仍然必须可做 —— 灰掉关闭按钮等于把用户困在一条坏登记里")
	}
	// 没登记时「关闭」没有对象，灰掉是对的。
	if v2 := Judge(Target{GOOS: "windows"}, goodEntry(), Report{}, 8080); v2.CanDisable {
		t.Error("未登记时 CanDisable 应为假")
	}
}

func TestJudgeUnsupportedPlatformRefusesBoth(t *testing.T) {
	v := Judge(Target{GOOS: "plan9"}, goodEntry(), Report{Registered: true}, 8080)
	if v.Supported {
		t.Fatal("plan9 不该被当成支持")
	}
	if v.CanEnable || v.CanDisable {
		t.Errorf("不支持的平台上两个动作都不该是活的：%v / %v", v.CanEnable, v.CanDisable)
	}
}

// TestJudgeCarriesTheFactsNotJustVerdicts 现值那一半必须照原样带出来：
// 漂移（登记着、但指向别处）与 exe 已不在盘上，是托盘角标与界面警告共同的依据。
func TestJudgeCarriesTheFactsNotJustVerdicts(t *testing.T) {
	r := Report{
		Plan:       Plan{Kind: KindRegistry, Location: `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, Content: `new`},
		Registered: true,
		Raw:        `old`,
		Matches:    false,
		StaleExe:   true,
	}
	v := Judge(Target{GOOS: "windows"}, goodEntry(), r, 8080)
	if v.Registered != true || v.Matches != false || v.StaleExe != true {
		t.Fatalf("三态没有照原样带出：%+v", v)
	}
	if v.Location == "" || v.Summary == "" {
		t.Error("Location/Summary 必须带给界面与 CLI，同一份措辞")
	}
	if v.Port != 8080 || v.ExePath != goodEntry().ExePath || v.RootDir != goodEntry().RootDir {
		t.Errorf("宿主身份没带出来：%+v", v)
	}
	if !strings.Contains(v.Summary, "不一致") {
		t.Errorf("漂移这件事必须写在一行结论里，CLI 与托盘都只念这一句：%s", v.Summary)
	}
}

func TestNotPinnableNowPrefersThePort(t *testing.T) {
	// 两个理由同时成立时先说端口：它是「这台机器此刻的状态」，
	// 换安装目录是「这台机器的形状」，用户能立刻照做的只有前一句。
	if got := NotPinnableNow(0, tempishExe()); got != RandomPortReason {
		t.Errorf("端口未定时应先说端口，得到 %q", got)
	}
	if got := NotPinnableNow(8080, goodEntry().ExePath); got != "" {
		t.Errorf("固定端口 + 固定目录不该有理由：%q", got)
	}
}
