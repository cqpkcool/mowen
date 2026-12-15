package web

// 员工群聊前端链围栏（2026-11-19）。
//
// 这条链有四段，任何一段漂了都是「点了没反应」的安静故障：
//   ① 面板分片与三栏骨架；② 左下角菜单入口（运行时注入，因为 01-head-layout 已 999 行）；
//   ③ WORK_TABS 的 chat 标签（面板显隐唯一出口）；④ 状态流的 group_chat 事件转接。
// 这里全部读拼合后的产物，避免「分片写了但排序把它丢出 IIFE」那类只在实际 app.js 里现形的错。

import (
	"strings"
	"testing"
)

func TestGroupChatFrontendChain(t *testing.T) {
	html := lf(readStatic(t, "index.html"))
	js := lf(readStatic(t, "app.js"))
	css := lf(readStatic(t, "style.css"))

	for _, needle := range []string{
		`id="modalGroupChat"`, `id="gcGroupList"`, `id="gcStream"`,
		`id="gcInput"`, `id="gcAtMenu"`, `id="gcNewDlg"`,
	} {
		if !strings.Contains(html, needle) {
			t.Errorf("index.html 缺 %s：群聊面板骨架断了", needle)
		}
	}

	for _, needle := range []string{
		`key: 'chat'`, `sel: '#modalGroupChat'`,
		`onShow: function () { gcOnShow(); }`,
		`'tsMenuGroupChat'`, `#tsMenuGroupChat`,
		`workTabOpen('chat')`,
		`'/api/ai/groups'`, `'/lines'`, `'/post'`, `'/stop'`, `'/status'`,
		`function gcOnStream(payload)`,
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("app.js 缺 %s：菜单 → 标签 → 账本那一段没接上", needle)
		}
	}
	if strings.Contains(js, `$('#modalGroupChat').hidden`) {
		t.Error("有人绕过 WORK_TABS 直接改 #modalGroupChat.hidden：标签栏会留一枚点了没反应的 chat")
	}

	// 状态流那一半：事件名要进监听清单，还要真的把 payload 转给群聊面板。
	stream := readRepoFile(t, "static/split/app.js/03-roles-dir-session-render.js")
	if !strings.Contains(stream, "'group_chat'") || !strings.Contains(stream, "gcOnStream(payload || {})") {
		t.Error("03 没有把 group_chat 事件转给 gcOnStream：异步成员发言不会自己画到账本里")
	}

	// 本 app 没有全局 [hidden] 兜底；这三处自己写了 display，必须自带收起规则。
	for _, needle := range []string{
		`#modalGroupChat.modal.region.tabbed[hidden]`,
		`#gcNewDlg.modal.dialog-overlay[hidden]`,
		`.gc-at-menu[hidden]`,
		`.gc-composer[hidden]`,
	} {
		if !strings.Contains(css, needle) {
			t.Errorf("style.css 缺 %s：hidden 属性被作者侧 display 顶掉，关不掉的层会吃掉点击", needle)
		}
	}
}
