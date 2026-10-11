package config

// 本机开发环境探测：「开发环境」配置组那一枚「检测本机环境并填充」按钮的后半段。
//
// 为什么住在 config 包：mavenPath / goPath / pythonPath / javaPath / nodePath / envDesc
// 这一批「开发环境」概念（fields 表、DevEnvPaths、ResolveDevEnvBinDirs）都定义在这里，
// 探测结果要填的就是它们；handler 只做 HTTP 包装。
//
// 探测是**纯读**操作：LookPath、读环境变量、读系统版本，不写任何配置 ——
// 真正落库由用户点「保存」走既有的 PUT /api/ai/config，与界面其余字段同一条通道。
//
// 平台边界：文件本体不带构建约束（三档交叉编译都参与）；唯一平台相关的
// osVersionInfo() 收在 _windows / _other 两个小文件里。

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// DevEnvDetect 是一次本机探测的结果。路径字段为空串表示该工具链没找到。
type DevEnvDetect struct {
	OS         string `json:"os"`        // runtime.GOOS
	Arch       string `json:"arch"`      // runtime.GOARCH
	OSVersion  string `json:"osVersion"` // 人读的系统版本（Windows 10.0.19045）；非 Windows 为空
	PythonPath string `json:"pythonPath"`
	GoPath     string `json:"goPath"`
	JavaPath   string `json:"javaPath"`
	MavenPath  string `json:"mavenPath"`
	NodePath   string `json:"nodePath"`
	// EnvDesc 是「开发环境说明」那一格的成品文本：按本次探测结果整段生成，
	// 作为系统提示词的一部分提交给模型（字段语义见 fields 表里 envDesc 的 label）。
	EnvDesc    string `json:"envDesc"`
	DetectedAt string `json:"detectedAt"` // 探测时刻（本地时间）
}

// sysOps 收拢探测用到的全部系统入口：测试装一套假的，就能在没有这些工具链的机器上
// 把「找得到 / 找不到 / 环境变量回落」三条路都钉住。
type sysOps struct {
	lookPath func(string) (string, error)
	getenv   func(string) string
	stat     func(string) (os.FileInfo, error)
	osVer    func() string
}

func realSysOps() sysOps {
	return sysOps{
		lookPath: exec.LookPath,
		getenv:   os.Getenv,
		stat:     os.Stat,
		osVer:    osVersionInfo,
	}
}

// DetectDevEnv 探测本机：PATH 优先，常见环境变量（JAVA_HOME / MAVEN_HOME / M2_HOME）回落。
func DetectDevEnv() DevEnvDetect {
	return detectDevEnv(realSysOps())
}

func detectDevEnv(o sysOps) DevEnvDetect {
	d := DevEnvDetect{
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		OSVersion: o.osVer(),
	}
	// Go：PATH 上的 go；回落 %GOROOT%\bin。
	d.GoPath = lookFirst(o, "go")
	if d.GoPath == "" {
		d.GoPath = envBin(o, "GOROOT", "go")
	}
	// Java：PATH 上的 java；回落 %JAVA_HOME%\bin。
	d.JavaPath = lookFirst(o, "java")
	if d.JavaPath == "" {
		d.JavaPath = envBin(o, "JAVA_HOME", "java")
	}
	// Maven：mvn 在 PATH 上时通常经 mvn.cmd 包装；回落 %MAVEN_HOME% / %M2_HOME%。
	d.MavenPath = lookFirst(o, "mvn", "mvn.cmd")
	if d.MavenPath == "" {
		d.MavenPath = envBin(o, "MAVEN_HOME", "mvn", "mvn.cmd")
		if d.MavenPath == "" {
			d.MavenPath = envBin(o, "M2_HOME", "mvn", "mvn.cmd")
		}
	}
	// Python：Windows 上叫 python.exe（python3 反而不常见），py 启动器兜底。
	d.PythonPath = lookFirst(o, "python", "python3", "py")
	// Node.js：PATH 上的 node；%.ProgramFiles%\nodejs 兜底交给 LookPath 的常见安装即可，不另猜目录。
	d.NodePath = lookFirst(o, "node", "node.exe")
	d.DetectedAt = time.Now().Format("2006-01-02 15:04")
	d.EnvDesc = ComposeDevEnvDesc(d)
	return d
}

// lookFirst 依次在 PATH 上找，返回第一个命中的绝对路径；都没找到给空串。
func lookFirst(o sysOps, names ...string) string {
	for _, n := range names {
		if p, err := o.lookPath(n); err == nil && strings.TrimSpace(p) != "" {
			return p
		}
	}
	return ""
}

// envBin 从「安装根」环境变量推工具链可执行文件：先看 <root>\bin\<name>（标准布局），
// 再看 <root>\<name>（有些安装把 exe 直接放在根下）。都不存在给空串。
func envBin(o sysOps, homeVar string, names ...string) string {
	root := strings.TrimSpace(o.getenv(homeVar))
	if root == "" {
		return ""
	}
	for _, n := range names {
		for _, cand := range []string{filepath.Join(root, "bin", n), filepath.Join(root, n)} {
			if info, err := o.stat(cand); err == nil && !info.IsDir() {
				return cand
			}
		}
	}
	return ""
}

// ComposeDevEnvDesc 把探测结果整段翻成「开发环境说明」文本。
// 纯函数：同样的探测结果永远翻出同一份文本，判据在 devenv_detect_test.go。
//
// 口径照字段 label 那一句「按「参数→角色」描述本机」：操作系统一段、developer 配置本体
// （各工具链路径）一段、对 agent 的使用约定一段。
func ComposeDevEnvDesc(d DevEnvDetect) string {
	var b strings.Builder
	b.WriteString("本机开发环境说明（点击「检测本机环境」自动生成，保存后作为系统提示词的一部分提交给模型）。\n")
	b.WriteString("【操作系统】" + osDisplay(d) + "。\n")
	b.WriteString("【developer 配置本体】" + toolsLine(d) + "\n")
	b.WriteString("【agent 系统开发环境】上述工具链路径均来自本机实际探测，可直接在终端调用；未列出的工具链在本机未检测到，涉及它们的任务请先提示用户安装或手动补填路径，不要假设其存在。")
	return b.String()
}

func osDisplay(d DevEnvDetect) string {
	name := strings.TrimSpace(d.OSVersion)
	if name == "" {
		name = d.OS
	}
	return name + "（" + d.OS + "/" + d.Arch + "）"
}

func toolsLine(d DevEnvDetect) string {
	pairs := []struct {
		label string
		path  string
	}{
		{"Java", d.JavaPath},
		{"Maven", d.MavenPath},
		{"Python", d.PythonPath},
		{"Go", d.GoPath},
		{"Node.js", d.NodePath},
	}
	var found []string
	for _, p := range pairs {
		if strings.TrimSpace(p.path) != "" {
			found = append(found, p.label+"="+p.path)
		}
	}
	if len(found) == 0 {
		return "未检测到任何开发工具链（PATH 与常见环境变量里都没有 Java / Maven / Python / Go / Node.js）。"
	}
	return strings.Join(found, "；") + "。"
}
