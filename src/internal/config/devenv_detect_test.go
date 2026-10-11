package config

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeOps 装一套「本机什么都有 / 什么都没有」的假系统：
// paths 列出 LookPath 该命中的命令名，envs 给环境变量，files 给 stat 该承认存在的文件。
func fakeOps(paths map[string]bool, envs map[string]string, files []string) sysOps {
	stat := func(p string) (os.FileInfo, error) {
		for _, f := range files {
			if f == p {
				return fakeFileInfo{}, nil
			}
		}
		return nil, errors.New("not found")
	}
	return sysOps{
		lookPath: func(name string) (string, error) {
			if paths[name] {
				return `C:\tools\` + name + `\` + name, nil
			}
			return "", errors.New("not in PATH")
		},
		getenv: func(k string) string { return envs[k] },
		stat:   stat,
		osVer:  func() string { return "Windows 10.0.19045" },
	}
}

type fakeFileInfo struct{}

func (fakeFileInfo) Name() string       { return "fake" }
func (fakeFileInfo) IsDir() bool        { return false }
func (fakeFileInfo) Size() int64        { return 1 }
func (fakeFileInfo) Mode() os.FileMode  { return 0 }
func (fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (fakeFileInfo) Sys() any           { return nil }

func TestDetectDevEnvPrefersPATHOverEnvVars(t *testing.T) {
	o := fakeOps(
		map[string]bool{"go": true, "java": true},
		map[string]string{"JAVA_HOME": `C:\jh`, "GOROOT": `C:\gr`},
		[]string{`C:\jh\bin\java`, `C:\gr\bin\go`},
	)
	d := detectDevEnv(o)
	if d.GoPath != `C:\tools\go\go` {
		t.Errorf("Go 路径该取 PATH 上的命中，得到 %q", d.GoPath)
	}
	if d.JavaPath != `C:\tools\java\java` {
		t.Errorf("Java 路径该取 PATH 上的命中，得到 %q", d.JavaPath)
	}
	if d.OSVersion != "Windows 10.0.19045" || d.OS == "" || d.Arch == "" {
		t.Errorf("系统身份没带上：%+v", d)
	}
}

func TestDetectDevEnvFallsBackToEnvVars(t *testing.T) {
	// PATH 上一无所有：JAVA_HOME / GOROOT 的 bin 布局兜底。
	o := fakeOps(nil,
		map[string]string{"JAVA_HOME": `C:\jh`, "GOROOT": `C:\gr`, "MAVEN_HOME": `C:\mh`},
		[]string{`C:\jh\bin\java`, `C:\gr\bin\go`, `C:\mh\bin\mvn`},
	)
	d := detectDevEnv(o)
	if d.JavaPath != `C:\jh\bin\java` {
		t.Errorf("Java 该回落 JAVA_HOME\\bin，得到 %q", d.JavaPath)
	}
	if d.GoPath != `C:\gr\bin\go` {
		t.Errorf("Go 该回落 GOROOT\\bin，得到 %q", d.GoPath)
	}
	if d.MavenPath != `C:\mh\bin\mvn` {
		t.Errorf("Maven 该回落 MAVEN_HOME\\bin，得到 %q", d.MavenPath)
	}
	if d.PythonPath != "" || d.NodePath != "" {
		t.Errorf("没找到的工具链必须是空串而不是半成品：%q / %q", d.PythonPath, d.NodePath)
	}
}

func TestDetectDevEnvMavenSecondHome(t *testing.T) {
	// MAVEN_HOME 空着时 M2_HOME 兜底：老安装布局里两变量都见过。
	o := fakeOps(nil,
		map[string]string{"M2_HOME": `C:\m2`},
		[]string{`C:\m2\bin\mvn`},
	)
	if got := detectDevEnv(o).MavenPath; got != `C:\m2\bin\mvn` {
		t.Errorf("Maven 该回落 M2_HOME\\bin，得到 %q", got)
	}
}

func TestDetectDevEnvOnABareMachine(t *testing.T) {
	d := detectDevEnv(fakeOps(nil, nil, nil))
	if d.GoPath != "" || d.JavaPath != "" || d.MavenPath != "" || d.PythonPath != "" || d.NodePath != "" {
		t.Fatalf("裸机不该找到任何工具链：%+v", d)
	}
	// 文本仍然要成立：明说没检测到，而不是留下「【developer 配置本体】」后面一片空白。
	if !strings.Contains(d.EnvDesc, "未检测到任何开发工具链") {
		t.Errorf("裸机的说明该明说没找到：%q", d.EnvDesc)
	}
}

func TestComposeDevEnvDescShape(t *testing.T) {
	d := DevEnvDetect{OS: "windows", Arch: "amd64", OSVersion: "Windows 10.0.19045",
		JavaPath: `C:\jh\bin\java.exe`, GoPath: `C:\gr\bin\go.exe`}
	got := ComposeDevEnvDesc(d)
	for _, want := range []string{
		"【操作系统】Windows 10.0.19045（windows/amd64）",
		"Java=C:\\jh\\bin\\java.exe",
		"Go=C:\\gr\\bin\\go.exe",
		"【developer 配置本体】",
		"【agent 系统开发环境】",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("说明文本缺 %q：\n%s", want, got)
		}
	}
	// 没找到的（Maven/Python/Node.js）不许以空值形式出现：空等号是给模型喂的脏信息。
	if strings.Contains(got, "Maven=") || strings.Contains(got, "Python=") || strings.Contains(got, "Node.js=") {
		t.Errorf("未检测到的工具链不该出现在说明里：\n%s", got)
	}
}
