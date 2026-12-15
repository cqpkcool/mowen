package web

// 调试详情弹窗（n8n 深色风格）布局围栏（2026-11-12 用户截图两处异常）。
//
// ① 右上「测试 / 复杂 / 复制」三枚两字按钮被挤成竖排 —— .n8n-debug-toolbar 不是
//    一条 38px 工具条，只是 .n8n-debug-head 里的按钮组，不许进 37 的③清单。
// ② 展开消息区后「提交配置」空白、「提交工具」只剩一条细线 —— .n8n-debug-body 是
//    flex column + overflow-y:auto，子项默认 flex-shrink:1，浏览器压缩所有子项而非
//    让容器滚动；.n8n-debug-sec 又 overflow:hidden，内容被裁光。
//    真机量数：配置区 201→29px、工具区 60→10px、消息区 2640→355px。

import (
	"strings"
	"testing"
)

func TestStatic_DebugModalToolbarIsButtonGroup(t *testing.T) {
	skin := readSplitShard(t, "static/split/style.css/37-control-skin.css")
	start := strings.Index(skin, ":is(.modal-head,")
	if start < 0 {
		t.Fatal("37 的 38px 工具条清单找不到了（形状改了？）")
	}
	rel := strings.Index(skin[start:], ") {")
	if rel < 0 {
		t.Fatal("37 的 38px 工具条清单收尾找不到了")
	}
	list := skin[start : start+rel]
	if strings.Contains(list, "n8n-debug-toolbar") {
		t.Errorf("37 又把 .n8n-debug-toolbar 列进 38px 工具条：按钮组会被 flex-basis 锁成 34px，两个汉字竖排")
	}

	fix := readSplitShard(t, "static/split/style.css/39-debug-modal.css")
	for _, needle := range []string{
		".n8n-debug-toolbar {",          // 按钮组自己的 auto 几何
		"flex: 0 0 auto !important",     // 不被头部 flex 压缩
		"white-space: nowrap !important", // 两字按钮不折行
	} {
		if !strings.Contains(fix, needle) {
			t.Errorf("39 少了 %s：调试弹窗右上三枚按钮会重新挤成竖排", needle)
		}
	}
}

func TestStatic_DebugModalSectionsDoNotShrink(t *testing.T) {
	base := readSplitShard(t, "static/split/style.css/04-tasks-modals-trace.css")
	if !strings.Contains(base, "overflow-y: auto") {
		t.Errorf("04 的 .n8n-debug-body 不再纵向滚动：先确认新布局，再决定 39 的 flex-shrink 是否还需要")
	}
	css := readSplitShard(t, "static/split/style.css/39-debug-modal.css")
	for _, needle := range []string{
		".n8n-debug-body > * { flex-shrink: 0 !important; }",
		".n8n-debug-sec { flex-shrink: 0 !important; }",
	} {
		if !strings.Contains(css, needle) {
			t.Errorf("39 少了 %s：消息区一展开，配置/工具区会被 flex 压成空白与细线", needle)
		}
	}
}
