package autostart

import (
	"strings"
)

// runKeyPath 是 Windows 的「当前用户登录时启动」注册表键。
// 用 HKCU 而非 HKLM：不需要管理员权限，也不会把自启强加给这台机器上的其他账户。
const runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`

// buildWindowsPlan 生成注册表项：值名 Mowen，数据是一条命令行。
//
// 命令行里必须带 --rootDir 的绝对路径：Run 键没有「工作目录」这个字段，
// 登录时系统拉起进程给的 cwd 是不确定的目录，相对数据根会在那儿新建一座空库。
func buildWindowsPlan(t Target, e Entry) (Plan, error) {
	return Plan{
		Kind:     KindRegistry,
		Path:     runKeyPath,
		Value:    Label,
		Content:  windowsCommandLine(e),
		Location: `HKCU\` + runKeyPath + ` 的「` + Label + `」值`,
	}, nil
}

// windowsCommandLine 拼出 CreateProcess 风格的命令行。
//
// exe 无条件加引号：安装目录带空格是最常见情形（Program Files 一类），
// 而且「现在没空格、以后搬到有空格的目录」是同一条登记项 —— 加引号对它恒无害。
// 参数只在确实需要时加，读起来更像人写的命令。
func windowsCommandLine(e Entry) string {
	var b strings.Builder
	b.WriteByte('"')
	b.WriteString(e.ExePath)
	b.WriteByte('"')
	for _, arg := range append([]string{rootDirArg(e)}, e.Args...) {
		b.WriteByte(' ')
		b.WriteString(quoteWindows(arg))
	}
	return b.String()
}

func quoteWindows(s string) string {
	if !needsQuote(s) {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func needsQuote(s string) bool {
	return strings.ContainsAny(s, " \t\"")
}

// rootDirArg 是所有平台共用的那一条参数写法。
func rootDirArg(e Entry) string { return "--rootDir=" + e.RootDir }
