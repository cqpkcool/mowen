package web

// 工作目录那三处文案的「功能↔描述一致」围栏（2026-10-07 #64 的同批）。
//
// 起因：留空工作目录时应用派生的默认值过去按**进程 cwd** 解析，文案却写成 `.mowen/workspace/<拼音>`
// ——于是桌面版经登录项自启（cwd 由 Explorer 决定）时，那句话指到哪儿没人知道。
// 代码侧已改成一律按数据根重解，这里钉文案别再回到那个暗示 cwd 的写法。

import (
	"regexp"
	"strings"
	"testing"
)

// workdirCopySites 是三处用户看得见的默认目录说明（两处 index.html、一处 app.js 分片）。
var workdirCopySites = []string{
	"split/index.html/02-modal-worker-model",
	"split/app.js/03-roles-dir-session-render.js",
}

func TestStaticWorkdirCopyNamesTheAppDataDir(t *testing.T) {
	for _, name := range workdirCopySites {
		src := readStatic(t, name)
		n := len(regexp.MustCompile(`留空使用默认|留空时系统自动分配`).FindAllString(src, -1))
		if n == 0 {
			t.Fatalf("%s 里那句默认工作目录的说明不见了（三处文案是同一个承诺，少一处就是面板与实况不符）", name)
		}
		if !strings.Contains(src, "应用数据目录") {
			t.Fatalf("%s 的默认目录说明没写落点：必须点名「应用数据目录」，"+
				"只写相对形状就等于把落点交给进程 cwd", name)
		}
		if strings.Contains(src, ".mowen/workspace/") {
			t.Fatalf("%s 的文案里又出现那条相对路径形状——它是解析前的内部标记，不是用户看到的目录", name)
		}
	}
}
