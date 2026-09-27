package autostart

import (
	"fmt"
	"strings"
)

// buildDarwinPlan 生成 LaunchAgent：launchd 按 plist 在登录时拉起并（KeepAlive 缺席时）只管起跑。
//
// 刻意不写 StandardOutPath/StandardErrorPath：那两个键要求目录此刻已存在，
// 而 <rootDir>/log 是服务器起来之后才建的 —— 首次开机时写了它，job 反而起不来。
// 服务器自己就把日志镜像到 <rootDir>/log/server.log，不需要 launchd 再抄一份。
//
// WorkingDirectory 取数据根：RunAtLoad 拉起时的 cwd 由 launchd 定，
// 指到数据根后任何意外的相对路径都落在用户自己的数据目录里，不会在别人脚下建库。
func buildDarwinPlan(t Target, e Entry) (Plan, error) {
	if strings.TrimSpace(t.Home) == "" {
		return Plan{}, fmt.Errorf("主目录为空，无法定位 LaunchAgents 目录")
	}
	path := joinPath(t.GOOS, t.Home, "Library", "LaunchAgents", plistLabel+".plist")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	b.WriteString("<dict>\n")
	b.WriteString("\t<key>Label</key>\n\t<string>" + escapeXML(plistLabel) + "</string>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	b.WriteString("\t<key>WorkingDirectory</key>\n\t<string>" + escapeXML(e.RootDir) + "</string>\n")
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, tok := range append([]string{e.ExePath, rootDirArg(e)}, e.Args...) {
		b.WriteString("\t\t<string>" + escapeXML(tok) + "</string>\n")
	}
	b.WriteString("\t</array>\n")
	b.WriteString("</dict>\n")
	b.WriteString("</plist>\n")
	return Plan{
		Kind:     KindLaunchAgent,
		Path:     path,
		Content:  b.String(),
		Location: path,
		// 写文件只让它「下次登录生效」；launchd 另有 bootstrap 可以立刻带上，不说这句
		// 用户会以为已经装上并在重启才发现。
		Hint: "本次登录不会立刻生效；要现在就起：" + `launchctl bootstrap gui/$(id -u) ` + path,
	}, nil
}

// escapeXML 转义 plist 文本节点。顺序重要：& 必须最先换，否则把后来生成的 &lt; 又转一遍。
func escapeXML(s string) string {
	for _, pair := range [][2]string{{"&", "&amp;"}, {"<", "&lt;"}, {">", "&gt;"}, {`"`, "&quot;"}, {"'", "&apos;"}} {
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}

// buildLinuxPlan 生成 XDG autostart 的 .desktop 文件。
//
// Exec 行不能带 shell 语法（桌面环境按 argv 解析，不经 shell），所以路径空格用双引号包，
// 并按规范转义 " ` \ $ 四个字符。
func buildLinuxPlan(t Target, e Entry) (Plan, error) {
	if strings.TrimSpace(t.Home) == "" {
		return Plan{}, fmt.Errorf("主目录为空，无法定位 autostart 目录")
	}
	configDir := strings.TrimSpace(t.XdgConfig)
	if configDir == "" {
		configDir = joinPath(t.GOOS, t.Home, ".config")
	}
	path := joinPath(t.GOOS, configDir, "autostart", strings.ToLower(Label)+".desktop")
	execLine := desktopExec(e)
	content := strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=" + Label + " AI 工作台",
		"Comment=Mowen local AI workspace server",
		"Exec=" + execLine,
		"Terminal=false",
		"X-GNOME-Autostart-Phase=Applications",
		"X-GNOME-Autostart-Enabled=true",
		"NoDisplay=false",
		"", // 文件以换行结尾
	}, "\n")
	return Plan{
		Kind:     KindAutostartDir,
		Path:     path,
		Content:  content,
		Location: path,
		Hint:     "下次登录生效；登出前可直接跑一次上面那条命令",
	}, nil
}

// desktopExec 拼 Exec 行：exe + --rootDir + 额外参数，逐个按桌面规范加引号转义。
func desktopExec(e Entry) string {
	toks := append([]string{e.ExePath, rootDirArg(e)}, e.Args...)
	out := make([]string, 0, len(toks))
	for _, s := range toks {
		out = append(out, quoteDesktopToken(s))
	}
	return strings.Join(out, " ")
}

func quoteDesktopToken(s string) string {
	if !desktopTokenNeedsQuote(s) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '`', '\\', '$':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

// desktopTokenNeedsQuote 按桌面规范的「安全字符集」判：只要出现集合外的字符就整段加引号。
//
// 不能只按「含空格」判 —— 桌面环境的 Exec 不经 shell，但 `$` 与反引号会被解析器自己展开，
// 一个不带空格的 `--note=$HOME` 裸着写进去，开机时就变成展开后的值了。
func desktopTokenNeedsQuote(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("-_./:=", r):
		default:
			return true
		}
	}
	return false
}
